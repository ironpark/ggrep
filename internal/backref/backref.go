// Package backref implements a zero-dependency, thread-safe backtracking regex VM
// supporting backreferences (\1..\9, \k<name>, (?P=name)), lookahead ((?=...), (?!...)),
// lookbehind ((?<=...), (?<!...)), and atomic groups ((?>...)) alongside Go regexp/syntax
// Unicode features.
//
// Patterns that do not use these extended features never enter this package;
// internal/matcher routes only patterns where NeedsVM(pattern) is true here, while
// still using WildcardAST() to attach SIMD Memmem/Teddy prefilters and trigram queries.
package backref

import (
	"bytes"
	"fmt"
	"regexp/syntax"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const defaultMaxSteps = 500_000

func stepBudget(inputLen int) int {
	return defaultMaxSteps + inputLen*32
}

type extKind uint8

const (
	extBackrefNum extKind = iota
	extBackrefName
	extPosLookahead
	extNegLookahead
	extPosLookbehind
	extNegLookbehind
	extAtomic
)

type extItem struct {
	kind extKind
	num  int    // extBackrefNum (1..9)
	name string // extBackrefName
	sub  string // inner pattern for lookaround / atomic
}

// HasBackref reports whether pat uses backreferences or extended PCRE features
// (lookahead, lookbehind, atomic groups, named backrefs) requiring the VM.
func HasBackref(pat string) bool {
	return NeedsVM(pat)
}

// NeedsVM reports whether pat contains any construct unsupported by Go's RE2 engine
// (\1..\9, \k<name>, (?P=name), (?=...), (?!...), (?<=...), (?<!...), (?>...)).
func NeedsVM(pat string) bool {
	// Fast reject when neither '\' nor "(?" appears.
	if !strings.ContainsRune(pat, '\\') && !strings.Contains(pat, "(?") {
		return false
	}
	_, _, items, err := rewriteExtended(pat)
	return err != nil || len(items) > 0
}

// pickSentinelBase picks a contiguous block of `count` unused Unicode scalar values
// in Plane 16 PUA (U+100000..U+10FFFD) that do not appear anywhere in pat.
func pickSentinelBase(pat string, count int) rune {
	stride := rune(max(count, 16))
	for base := rune(0x10F000); base+stride <= 0x10FFFD; base += stride {
		collision := false
		for k := range stride {
			if strings.ContainsRune(pat, base+k) {
				collision = true
				break
			}
		}
		if !collision {
			return base
		}
	}
	for base := rune(0x100000); base+stride <= 0x10EFE0; base += stride {
		collision := false
		for k := range stride {
			if strings.ContainsRune(pat, base+k) {
				collision = true
				break
			}
		}
		if !collision {
			return base
		}
	}
	return 0x10F000
}

// findMatchingParen finds the index of the ')' matching the '(' at pat[openIdx],
// respecting nested parentheses, [...] character classes, \x escapes, and \Q...\E.
func findMatchingParen(pat string, openIdx int) int {
	depth := 0
	inClass := false
	classStart := 0
	inQuote := false
	for i := openIdx; i < len(pat); i++ {
		c := pat[i]
		if inQuote {
			if c == '\\' && i+1 < len(pat) && pat[i+1] == 'E' {
				i++
				inQuote = false
			}
			continue
		}
		if inClass {
			if c == '\\' && i+1 < len(pat) {
				i++
				continue
			}
			if c == '[' && i+1 < len(pat) && (pat[i+1] == ':' || pat[i+1] == '.' || pat[i+1] == '=') {
				delim := pat[i+1]
				i += 2
				for i < len(pat) {
					if pat[i] == delim && i+1 < len(pat) && pat[i+1] == ']' {
						i++
						break
					}
					i++
				}
				continue
			}
			if c == ']' {
				isFirst := i == classStart+1 || (i == classStart+2 && pat[classStart+1] == '^')
				if !isFirst {
					inClass = false
				}
			}
			continue
		}
		if c == '[' {
			inClass = true
			classStart = i
			continue
		}
		if c == '\\' && i+1 < len(pat) {
			if pat[i+1] == 'Q' {
				inQuote = true
			}
			i++
			continue
		}
		if c == '(' {
			depth++
		} else if c == ')' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// rewriteExtended replaces extended constructs outside [...] and \Q...\E with
// Plane-16 PUA sentinel runes [base .. base+len(items)-1].
func rewriteExtended(pat string) (rewritten string, sentinelBase rune, items []extItem, err error) {
	if !strings.ContainsRune(pat, '\\') && !strings.Contains(pat, "(?") {
		return pat, 0, nil, nil
	}

	// Reserve up to 256 sentinels per pattern level.
	base := pickSentinelBase(pat, 256)

	var b strings.Builder
	b.Grow(len(pat) + 16)

	inClass := false
	classStart := 0
	inQuote := false

	emitItem := func(it extItem) error {
		if len(items) >= 256 {
			return fmt.Errorf("too many extended regex constructs (max 256 per level)")
		}
		idx := len(items)
		items = append(items, it)
		b.WriteRune(base + rune(idx))
		return nil
	}

	for i := 0; i < len(pat); i++ {
		c := pat[i]
		if inQuote {
			if c == '\\' && i+1 < len(pat) && pat[i+1] == 'E' {
				b.WriteString(`\E`)
				i++
				inQuote = false
				continue
			}
			b.WriteByte(c)
			continue
		}

		if inClass {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(pat) {
				i++
				b.WriteByte(pat[i])
				continue
			}
			if c == '[' && i+1 < len(pat) && (pat[i+1] == ':' || pat[i+1] == '.' || pat[i+1] == '=') {
				delim := pat[i+1]
				b.WriteByte(delim)
				i += 2
				for i < len(pat) {
					b.WriteByte(pat[i])
					if pat[i] == delim && i+1 < len(pat) && pat[i+1] == ']' {
						i++
						b.WriteByte(']')
						break
					}
					i++
				}
				continue
			}
			if c == ']' {
				isFirst := i == classStart+1 || (i == classStart+2 && pat[classStart+1] == '^')
				if !isFirst {
					inClass = false
				}
			}
			continue
		}

		if c == '[' {
			inClass = true
			classStart = i
			b.WriteByte('[')
			continue
		}

		if c == '\\' && i+1 < len(pat) {
			next := pat[i+1]
			if next == 'Q' {
				b.WriteString(`\Q`)
				i++
				inQuote = true
				continue
			}
			if next >= '1' && next <= '9' {
				if e := emitItem(extItem{kind: extBackrefNum, num: int(next - '0')}); e != nil {
					return "", 0, nil, e
				}
				i++
				continue
			}
			if next == 'k' && i+2 < len(pat) && pat[i+2] == '<' {
				end := strings.IndexByte(pat[i+3:], '>')
				if end > 0 {
					name := pat[i+3 : i+3+end]
					if e := emitItem(extItem{kind: extBackrefName, name: name}); e != nil {
						return "", 0, nil, e
					}
					i = i + 3 + end
					continue
				}
			}
			b.WriteByte('\\')
			b.WriteByte(next)
			i++
			continue
		}

		if c == '(' && i+1 < len(pat) && pat[i+1] == '?' {
			rest := pat[i+2:]
			var kind extKind
			prefixLen := 0
			switch {
			case strings.HasPrefix(rest, "="):
				kind = extPosLookahead
				prefixLen = 3
			case strings.HasPrefix(rest, "!"):
				kind = extNegLookahead
				prefixLen = 3
			case strings.HasPrefix(rest, "<="):
				kind = extPosLookbehind
				prefixLen = 4
			case strings.HasPrefix(rest, "<!"):
				kind = extNegLookbehind
				prefixLen = 4
			case strings.HasPrefix(rest, ">"):
				kind = extAtomic
				prefixLen = 3
			case strings.HasPrefix(rest, "P="):
				closeIdx := strings.IndexByte(rest[2:], ')')
				if closeIdx <= 0 {
					return "", 0, nil, fmt.Errorf("invalid named backreference (?P=...)")
				}
				name := rest[2 : 2+closeIdx]
				if e := emitItem(extItem{kind: extBackrefName, name: name}); e != nil {
					return "", 0, nil, e
				}
				i = i + 4 + closeIdx
				continue
			}

			if prefixLen > 0 {
				closeIdx := findMatchingParen(pat, i)
				if closeIdx < 0 {
					return "", 0, nil, fmt.Errorf("missing closing ')' in lookaround/atomic group")
				}
				sub := pat[i+prefixLen : closeIdx]
				if e := emitItem(extItem{kind: kind, sub: sub}); e != nil {
					return "", 0, nil, e
				}
				i = closeIdx
				continue
			}
		}

		b.WriteByte(c)
	}

	if len(items) == 0 {
		return pat, 0, nil, nil
	}
	return b.String(), base, items, nil
}

type opCode uint8

const (
	opMatch opCode = iota
	opJmp
	opSplit
	opRune
	opASCIILit
	opClass
	opAnyNotNL
	opAny
	opEmpty
	opCap
	opBackref
	opLoopEnter
	opLoopCheck
	opLookahead
	opLookbehind
	opAtomic
)

type inst struct {
	op        opCode
	arg       int       // jump target, cap slot, backref group, loop slot, or EmptyOp
	arg2      int       // secondary target for opSplit (first branch)
	r         rune      // opRune
	fold      bool      // opRune / opBackref case-folding; or neg flag for opLookahead / opLookbehind
	asciiOnly bool      // opClass: true when all matched runes are < 0x80
	asciiBits [2]uint64 // opClass: precomputed 128-bit ASCII membership mask
	lit       []byte    // opASCIILit: contiguous non-folded ASCII literal (len >= 2)
	runes     []rune    // opClass sorted [lo, hi] inclusive pairs
	sub       []inst    // sub-program for opLookahead / opLookbehind / opAtomic
}

// Regexp is a compiled regex with backreference, lookaround, and atomic group support,
// safe for concurrent use.
type Regexp struct {
	prog           []inst
	numCaps        int // 2 * (maxCap + 1)
	maxCap         int
	numLoops       int
	names          []string
	wildcardAST    *syntax.Regexp
	leadLookbehind []byte
	hasStartASCII  bool
	startASCII     [2]uint64
	pool           sync.Pool
}

// Compile compiles pattern using syntax.Perl flags.
func Compile(pattern string) (*Regexp, error) {
	return CompileWithFlags(pattern, syntax.Perl)
}

// CompileWithFlags compiles pattern with the specified regexp/syntax flags.
func CompileWithFlags(pattern string, flags syntax.Flags) (*Regexp, error) {
	return CompileMultiWithFlags([]string{pattern}, flags)
}

type backrefRef struct {
	prog    *[]inst
	instIdx int
	num     int    // 1-based within branch (0 if named)
	name    string // non-empty for named backref
	branch  int
}

// CompileMultiWithFlags compiles one or more independent patterns into a single
// alternation Regexp where each pattern's backreferences (\1..\9, \k<name>) resolve
// against that pattern's own capture groups.
func CompileMultiWithFlags(patterns []string, flags syntax.Flags) (*Regexp, error) {
	if len(patterns) == 0 {
		return nil, fmt.Errorf("no patterns provided")
	}

	sc := &sharedCompile{
		names:      []string{""}, // group 0 = full match
		baseFlags:  flags,
		branchCaps: make([]int, len(patterns)),
		branchBase: make([]int, len(patterns)),
	}

	wildSubs := make([]*syntax.Regexp, 0, len(patterns))
	branchProgs := make([][]inst, len(patterns))

	for bi, pattern := range patterns {
		sc.curBranch = bi
		sc.branchBase[bi] = len(sc.names) - 1

		c := &compiler{shared: sc}
		wild, err := c.compilePattern(pattern, flags)
		if err != nil {
			return nil, err
		}
		sc.branchCaps[bi] = (len(sc.names) - 1) - sc.branchBase[bi]
		branchProgs[bi] = c.prog
		wildSubs = append(wildSubs, wild)
	}

	// Resolve and validate all backreferences now that all capture groups & names are assigned.
	for _, ref := range sc.refs {
		base := sc.branchBase[ref.branch]
		count := sc.branchCaps[ref.branch]
		if ref.name != "" {
			resolved := -1
			for idx := base + 1; idx <= base+count; idx++ {
				if sc.names[idx] == ref.name {
					resolved = idx
					break
				}
			}
			if resolved < 0 {
				return nil, fmt.Errorf("invalid named backreference %q (no such capture group)", ref.name)
			}
			(*ref.prog)[ref.instIdx].arg = resolved
		} else {
			if ref.num < 1 || ref.num > count {
				return nil, fmt.Errorf("invalid backreference \\%d (only %d capture groups)", ref.num, count)
			}
			(*ref.prog)[ref.instIdx].arg = base + ref.num
		}
	}

	// Assemble top-level program wrapping all branches in capture group 0.
	var top []inst
	top = append(top, inst{op: opCap, arg: 0})
	if len(branchProgs) == 1 {
		top = appendShifted(top, branchProgs[0])
	} else {
		jmps := make([]int, 0, len(branchProgs)-1)
		for i, bp := range branchProgs {
			if i < len(branchProgs)-1 {
				splitPC := len(top)
				top = append(top, inst{op: opSplit})
				top[splitPC].arg2 = len(top)
				top = appendShifted(top, bp)
				jmps = append(jmps, len(top))
				top = append(top, inst{op: opJmp})
				top[splitPC].arg = len(top)
			} else {
				top = appendShifted(top, bp)
			}
		}
		endPC := len(top)
		for _, j := range jmps {
			top[j].arg = endPC
		}
	}
	top = append(top, inst{op: opCap, arg: 1})
	top = append(top, inst{op: opMatch})

	var wildAST *syntax.Regexp
	if len(wildSubs) == 1 {
		wildAST = wildSubs[0]
	} else {
		wildAST = &syntax.Regexp{Op: syntax.OpAlternate, Sub: wildSubs}
	}

	totalCaps := len(sc.names) - 1
	startBits, hasStart := computeStartASCII(top)
	re := &Regexp{
		prog:           top,
		numCaps:        2 * (totalCaps + 1),
		maxCap:         totalCaps,
		numLoops:       sc.numLoops,
		names:          sc.names,
		wildcardAST:    wildAST,
		leadLookbehind: extractLeadLookbehind(top),
		hasStartASCII:  hasStart,
		startASCII:     startBits,
	}
	re.pool.New = func() any {
		return &vmState{
			caps:    make([]int, re.numCaps),
			loopPos: make([]int, max(re.numLoops, 1)),
			frames:  make([]vmFrame, 0, 64),
			capUndo: make([]undoEntry, 0, 64),
			lpUndo:  make([]undoEntry, 0, 32),
		}
	}
	return re, nil
}

// appendShifted appends sub instructions to dst, adjusting internal jump/split PCs by offset.
func appendShifted(dst, sub []inst) []inst {
	off := len(dst)
	for _, ins := range sub {
		switch ins.op {
		case opJmp:
			ins.arg += off
		case opSplit:
			ins.arg += off
			ins.arg2 += off
		}
		dst = append(dst, ins)
	}
	return dst
}

// WildcardAST returns a conservative regexp/syntax AST where backreferences become .*
// and lookarounds become empty matches, safe for SIMD prefiltering and trigram pruning.
func (r *Regexp) WildcardAST() *syntax.Regexp {
	return r.wildcardAST
}

// NumSubexp returns the number of parenthesized subexpressions.
func (r *Regexp) NumSubexp() int {
	return r.maxCap
}

type sharedCompile struct {
	names      []string
	baseFlags  syntax.Flags
	curBranch  int
	branchBase []int
	branchCaps []int
	numLoops   int
	refs       []backrefRef
}

type compiler struct {
	shared       *sharedCompile
	prog         []inst
	sentinelBase rune
	items        []extItem
	capMap       []int // maps local syntax.Regexp.Cap (1..MaxCap) -> global capture index
	fixedByteLen int   // >= 0 if compiled pattern has exact fixed UTF-8 byte length, else -1
}

func (c *compiler) emit(ins inst) int {
	idx := len(c.prog)
	c.prog = append(c.prog, ins)
	return idx
}

func (c *compiler) compilePattern(pattern string, flags syntax.Flags) (*syntax.Regexp, error) {
	rewritten, base, items, err := rewriteExtended(pattern)
	if err != nil {
		return nil, err
	}
	synRE, err := syntax.Parse(rewritten, flags)
	if err != nil {
		return nil, err
	}

	c.sentinelBase = base
	c.items = items
	c.capMap = make([]int, synRE.MaxCap()+1)
	if n, ok := fixedUTF8ByteLen(synRE, base, len(items)); ok {
		c.fixedByteLen = n
	} else {
		c.fixedByteLen = -1
	}

	// Build conservative WildcardAST before compiling.
	wild := c.buildWildcardAST(synRE)

	simplified := synRE.Simplify()
	if err := c.compileNode(simplified); err != nil {
		return nil, err
	}
	return wild, nil
}

// fixedUTF8ByteLen computes the exact UTF-8 byte length matched by re if constant
// across all possible matches (including Unicode SimpleFold variants), enabling O(1) lookbehind.
func fixedUTF8ByteLen(re *syntax.Regexp, sentinelBase rune, numItems int) (int, bool) {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine,
		syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return 0, true
	case syntax.OpLiteral:
		fold := re.Flags&syntax.FoldCase != 0
		total := 0
		for _, r := range re.Rune {
			if numItems > 0 && r >= sentinelBase && r < sentinelBase+rune(numItems) {
				return 0, false
			}
			w := utf8.RuneLen(r)
			if w < 0 {
				return 0, false
			}
			if fold {
				for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
					if utf8.RuneLen(f) != w {
						return 0, false
					}
				}
			}
			total += w
		}
		return total, true
	case syntax.OpCharClass:
		if len(re.Rune) < 2 {
			return 0, false
		}
		w := utf8.RuneLen(re.Rune[0])
		if w < 0 {
			return 0, false
		}
		for i := 0; i < len(re.Rune); i += 2 {
			if utf8.RuneLen(re.Rune[i]) != w || utf8.RuneLen(re.Rune[i+1]) != w {
				return 0, false
			}
		}
		return w, true
	case syntax.OpCapture:
		if len(re.Sub) != 1 {
			return 0, false
		}
		return fixedUTF8ByteLen(re.Sub[0], sentinelBase, numItems)
	case syntax.OpConcat:
		total := 0
		for _, s := range re.Sub {
			n, ok := fixedUTF8ByteLen(s, sentinelBase, numItems)
			if !ok {
				return 0, false
			}
			total += n
		}
		return total, true
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return 0, true
		}
		first, ok := fixedUTF8ByteLen(re.Sub[0], sentinelBase, numItems)
		if !ok {
			return 0, false
		}
		for _, s := range re.Sub[1:] {
			n, ok := fixedUTF8ByteLen(s, sentinelBase, numItems)
			if !ok || n != first {
				return 0, false
			}
		}
		return first, true
	case syntax.OpRepeat:
		if re.Min != re.Max || len(re.Sub) != 1 {
			return 0, false
		}
		n, ok := fixedUTF8ByteLen(re.Sub[0], sentinelBase, numItems)
		if !ok {
			return 0, false
		}
		return re.Min * n, true
	default:
		return 0, false
	}
}

func (c *compiler) buildWildcardAST(re *syntax.Regexp) *syntax.Regexp {
	return c.buildWildcardASTDepth(re, 0)
}

func (c *compiler) buildWildcardASTDepth(re *syntax.Regexp, depth int) *syntax.Regexp {
	if re.Op == syntax.OpLiteral && len(c.items) > 0 {
		hasSent := false
		for _, r := range re.Rune {
			if r >= c.sentinelBase && r < c.sentinelBase+rune(len(c.items)) {
				hasSent = true
				break
			}
		}
		if !hasSent {
			cp := *re
			return &cp
		}
		anyStar := func() *syntax.Regexp {
			return &syntax.Regexp{
				Op:  syntax.OpStar,
				Sub: []*syntax.Regexp{{Op: syntax.OpAnyChar}},
			}
		}
		var parts []*syntax.Regexp
		var cur []rune
		flush := func() {
			if len(cur) > 0 {
				parts = append(parts, &syntax.Regexp{
					Op:    syntax.OpLiteral,
					Flags: re.Flags,
					Rune:  append([]rune(nil), cur...),
				})
				cur = cur[:0]
			}
		}
		for _, r := range re.Rune {
			if r >= c.sentinelBase && r < c.sentinelBase+rune(len(c.items)) {
				flush()
				it := c.items[int(r-c.sentinelBase)]
				switch it.kind {
				case extPosLookahead, extPosLookbehind:
					// Positive lookaround asserts its sub-expression MUST match in the
					// searched text/line. Wrap with .* guards so literals inside sub are
					// extracted for SIMD prefiltering & trigram pruning without ever
					// gluing across the zero-width assertion boundary.
					if subWild := c.wildcardSubAST(it.sub, re.Flags, depth+1); subWild != nil {
						parts = append(parts, anyStar(), subWild, anyStar())
					} else {
						parts = append(parts, &syntax.Regexp{Op: syntax.OpEmptyMatch})
					}
				case extNegLookahead, extNegLookbehind:
					// Negative zero-width assertion: omit conservatively.
					parts = append(parts, &syntax.Regexp{Op: syntax.OpEmptyMatch})
				case extAtomic:
					// Atomic group (?>sub) consumes bytes like (?:sub).
					if subWild := c.wildcardSubAST(it.sub, re.Flags, depth+1); subWild != nil {
						parts = append(parts, subWild)
					} else {
						parts = append(parts, anyStar())
					}
				default:
					// Backref: conservative wildcard .*.
					parts = append(parts, anyStar())
				}
			} else {
				cur = append(cur, r)
			}
		}
		flush()
		if len(parts) == 1 {
			return parts[0]
		}
		return &syntax.Regexp{Op: syntax.OpConcat, Sub: parts}
	}

	cp := *re
	if len(re.Sub) > 0 {
		cp.Sub = make([]*syntax.Regexp, len(re.Sub))
		for i, s := range re.Sub {
			cp.Sub[i] = c.buildWildcardASTDepth(s, depth)
		}
	}
	return &cp
}

func (c *compiler) wildcardSubAST(sub string, nodeFlags syntax.Flags, depth int) *syntax.Regexp {
	if depth > 8 {
		return nil
	}
	subFlags := c.shared.baseFlags
	if nodeFlags&syntax.FoldCase != 0 {
		subFlags |= syntax.FoldCase
	} else {
		subFlags &^= syntax.FoldCase
	}
	rewritten, base, items, err := rewriteExtended(sub)
	if err != nil {
		return nil
	}
	synSub, err := syntax.Parse(rewritten, subFlags)
	if err != nil {
		return nil
	}
	subC := &compiler{
		shared:       c.shared,
		sentinelBase: base,
		items:        items,
	}
	return subC.buildWildcardASTDepth(synSub, depth)
}

func makeClassInst(runes []rune) inst {
	cp := append([]rune(nil), runes...)
	var bits [2]uint64
	asciiOnly := true
	for i := 0; i+1 < len(cp); i += 2 {
		lo, hi := cp[i], cp[i+1]
		if hi >= 0x80 {
			asciiOnly = false
		}
		if lo < 0x80 {
			end := min(hi, 0x7F)
			for r := lo; r <= end; r++ {
				bits[r>>6] |= 1 << uint(r&63)
			}
		}
	}
	return inst{
		op:        opClass,
		asciiOnly: asciiOnly,
		asciiBits: bits,
		runes:     cp,
	}
}

func nodeMustConsume(re *syntax.Regexp, sentinelBase rune, items []extItem) bool {
	switch re.Op {
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return true
	case syntax.OpLiteral:
		for _, r := range re.Rune {
			if len(items) > 0 && r >= sentinelBase && r < sentinelBase+rune(len(items)) {
				continue
			}
			return true
		}
		return false
	case syntax.OpCapture, syntax.OpPlus:
		return len(re.Sub) == 1 && nodeMustConsume(re.Sub[0], sentinelBase, items)
	case syntax.OpConcat:
		for _, s := range re.Sub {
			if nodeMustConsume(s, sentinelBase, items) {
				return true
			}
		}
		return false
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return false
		}
		for _, s := range re.Sub {
			if !nodeMustConsume(s, sentinelBase, items) {
				return false
			}
		}
		return true
	case syntax.OpRepeat:
		return re.Min > 0 && len(re.Sub) == 1 && nodeMustConsume(re.Sub[0], sentinelBase, items)
	default:
		return false
	}
}

func (c *compiler) compileNode(re *syntax.Regexp) error {
	switch re.Op {
	case syntax.OpNoMatch:
		c.emit(makeClassInst(nil))
	case syntax.OpEmptyMatch:
		// Nothing to emit
	case syntax.OpLiteral:
		fold := re.Flags&syntax.FoldCase != 0
		var asciiBuf []byte
		flushASCII := func() {
			if len(asciiBuf) >= 2 {
				lit := append([]byte(nil), asciiBuf...)
				c.emit(inst{op: opASCIILit, lit: lit})
			} else if len(asciiBuf) == 1 {
				c.emit(inst{op: opRune, r: rune(asciiBuf[0]), fold: false})
			}
			asciiBuf = asciiBuf[:0]
		}
		for _, r := range re.Rune {
			if len(c.items) > 0 && r >= c.sentinelBase && r < c.sentinelBase+rune(len(c.items)) {
				flushASCII()
				it := c.items[int(r-c.sentinelBase)]
				if err := c.compileExtItem(it, re.Flags); err != nil {
					return err
				}
			} else if !fold && r >= 0 && r < 0x80 {
				asciiBuf = append(asciiBuf, byte(r))
			} else {
				flushASCII()
				c.emit(inst{op: opRune, r: r, fold: fold})
			}
		}
		flushASCII()
	case syntax.OpCharClass:
		c.emit(makeClassInst(re.Rune))
	case syntax.OpAnyCharNotNL:
		c.emit(inst{op: opAnyNotNL})
	case syntax.OpAnyChar:
		c.emit(inst{op: opAny})
	case syntax.OpBeginLine:
		c.emit(inst{op: opEmpty, arg: int(syntax.EmptyBeginLine)})
	case syntax.OpEndLine:
		c.emit(inst{op: opEmpty, arg: int(syntax.EmptyEndLine)})
	case syntax.OpBeginText:
		c.emit(inst{op: opEmpty, arg: int(syntax.EmptyBeginText)})
	case syntax.OpEndText:
		c.emit(inst{op: opEmpty, arg: int(syntax.EmptyEndText)})
	case syntax.OpWordBoundary:
		c.emit(inst{op: opEmpty, arg: int(syntax.EmptyWordBoundary)})
	case syntax.OpNoWordBoundary:
		c.emit(inst{op: opEmpty, arg: int(syntax.EmptyNoWordBoundary)})
	case syntax.OpCapture:
		capIdx := 0
		if re.Cap > 0 && re.Cap < len(c.capMap) && c.capMap[re.Cap] != 0 {
			capIdx = c.capMap[re.Cap]
		} else {
			capIdx = len(c.shared.names)
			c.shared.names = append(c.shared.names, re.Name)
			if re.Cap > 0 && re.Cap < len(c.capMap) {
				c.capMap[re.Cap] = capIdx
			}
		}
		c.emit(inst{op: opCap, arg: 2 * capIdx})
		for _, s := range re.Sub {
			if err := c.compileNode(s); err != nil {
				return err
			}
		}
		c.emit(inst{op: opCap, arg: 2*capIdx + 1})
	case syntax.OpConcat:
		for _, s := range re.Sub {
			if err := c.compileNode(s); err != nil {
				return err
			}
		}
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return nil
		}
		if len(re.Sub) == 1 {
			return c.compileNode(re.Sub[0])
		}
		jmps := make([]int, 0, len(re.Sub)-1)
		for i, s := range re.Sub {
			if i < len(re.Sub)-1 {
				splitPC := c.emit(inst{op: opSplit})
				c.prog[splitPC].arg2 = len(c.prog)
				if err := c.compileNode(s); err != nil {
					return err
				}
				jmps = append(jmps, c.emit(inst{op: opJmp}))
				c.prog[splitPC].arg = len(c.prog)
			} else {
				if err := c.compileNode(s); err != nil {
					return err
				}
			}
		}
		endPC := len(c.prog)
		for _, j := range jmps {
			c.prog[j].arg = endPC
		}
	case syntax.OpQuest:
		splitPC := c.emit(inst{op: opSplit})
		bodyPC := len(c.prog)
		if err := c.compileNode(re.Sub[0]); err != nil {
			return err
		}
		endPC := len(c.prog)
		if re.Flags&syntax.NonGreedy != 0 {
			c.prog[splitPC].arg2 = endPC
			c.prog[splitPC].arg = bodyPC
		} else {
			c.prog[splitPC].arg2 = bodyPC
			c.prog[splitPC].arg = endPC
		}
	case syntax.OpStar:
		needsGuard := !nodeMustConsume(re.Sub[0], c.sentinelBase, c.items)
		loopID := 0
		if needsGuard {
			loopID = c.shared.numLoops
			c.shared.numLoops++
		}
		splitPC := c.emit(inst{op: opSplit})
		bodyPC := len(c.prog)
		if needsGuard {
			c.emit(inst{op: opLoopEnter, arg: loopID})
		}
		if err := c.compileNode(re.Sub[0]); err != nil {
			return err
		}
		if needsGuard {
			c.emit(inst{op: opLoopCheck, arg: loopID})
		}
		c.emit(inst{op: opJmp, arg: splitPC})
		endPC := len(c.prog)
		if re.Flags&syntax.NonGreedy != 0 {
			c.prog[splitPC].arg2 = endPC
			c.prog[splitPC].arg = bodyPC
		} else {
			c.prog[splitPC].arg2 = bodyPC
			c.prog[splitPC].arg = endPC
		}
	case syntax.OpPlus:
		needsGuard := !nodeMustConsume(re.Sub[0], c.sentinelBase, c.items)
		loopID := 0
		if needsGuard {
			loopID = c.shared.numLoops
			c.shared.numLoops++
		}
		bodyPC := len(c.prog)
		if needsGuard {
			c.emit(inst{op: opLoopEnter, arg: loopID})
		}
		if err := c.compileNode(re.Sub[0]); err != nil {
			return err
		}
		splitPC := c.emit(inst{op: opSplit})
		checkPC := len(c.prog)
		if needsGuard {
			c.emit(inst{op: opLoopCheck, arg: loopID})
		}
		c.emit(inst{op: opJmp, arg: bodyPC})
		endPC := len(c.prog)
		if re.Flags&syntax.NonGreedy != 0 {
			c.prog[splitPC].arg2 = endPC
			c.prog[splitPC].arg = checkPC
		} else {
			c.prog[splitPC].arg2 = checkPC
			c.prog[splitPC].arg = endPC
		}
	}
	return nil
}

func (c *compiler) compileExtItem(it extItem, nodeFlags syntax.Flags) error {
	fold := nodeFlags&syntax.FoldCase != 0
	switch it.kind {
	case extBackrefNum:
		idx := c.emit(inst{op: opBackref, fold: fold})
		c.shared.refs = append(c.shared.refs, backrefRef{
			prog:    &c.prog,
			instIdx: idx,
			num:     it.num,
			branch:  c.shared.curBranch,
		})
	case extBackrefName:
		idx := c.emit(inst{op: opBackref, fold: fold})
		c.shared.refs = append(c.shared.refs, backrefRef{
			prog:    &c.prog,
			instIdx: idx,
			name:    it.name,
			branch:  c.shared.curBranch,
		})
	case extPosLookahead, extNegLookahead, extPosLookbehind, extNegLookbehind, extAtomic:
		subFlags := c.shared.baseFlags
		if fold {
			subFlags |= syntax.FoldCase
		} else {
			subFlags &^= syntax.FoldCase
		}
		subC := &compiler{shared: c.shared}
		if _, err := subC.compilePattern(it.sub, subFlags); err != nil {
			return err
		}
		subC.emit(inst{op: opMatch})
		switch it.kind {
		case extPosLookahead:
			c.emit(inst{op: opLookahead, fold: false, sub: subC.prog})
		case extNegLookahead:
			c.emit(inst{op: opLookahead, fold: true, sub: subC.prog})
		case extPosLookbehind:
			c.emit(inst{op: opLookbehind, arg: subC.fixedByteLen, fold: false, sub: subC.prog})
		case extNegLookbehind:
			c.emit(inst{op: opLookbehind, arg: subC.fixedByteLen, fold: true, sub: subC.prog})
		case extAtomic:
			c.emit(inst{op: opAtomic, sub: subC.prog})
		}
	}
	return nil
}

type vmFrame struct {
	pc        int
	pos       int
	capUndoN  int
	loopUndoN int
}

type undoEntry struct {
	slot int
	prev int
}

type vmState struct {
	caps    []int
	loopPos []int
	frames  []vmFrame
	capUndo []undoEntry
	lpUndo  []undoEntry
}

func (st *vmState) unwind(capUndoN, loopUndoN int) {
	for len(st.capUndo) > capUndoN {
		u := st.capUndo[len(st.capUndo)-1]
		st.capUndo = st.capUndo[:len(st.capUndo)-1]
		st.caps[u.slot] = u.prev
	}
	for len(st.lpUndo) > loopUndoN {
		u := st.lpUndo[len(st.lpUndo)-1]
		st.lpUndo = st.lpUndo[:len(st.lpUndo)-1]
		st.loopPos[u.slot] = u.prev
	}
}

func (r *Regexp) runAt(b []byte, startPos int, st *vmState, steps *int, maxSteps int) bool {
	for i := range st.caps {
		st.caps[i] = -1
	}
	for i := range st.loopPos {
		st.loopPos[i] = -1
	}
	st.frames = st.frames[:0]
	st.capUndo = st.capUndo[:0]
	st.lpUndo = st.lpUndo[:0]

	ok, _ := runProg(b, startPos, r.prog, -1, st, steps, maxSteps)
	return ok
}

// runProg executes prog on b starting at startPos.
// If requireEnd >= 0, opMatch succeeds only when pos == requireEnd (used for lookbehind).
func runProg(b []byte, startPos int, prog []inst, requireEnd int, st *vmState, steps *int, maxSteps int) (bool, int) {
	baseFrames := len(st.frames)
	pc := 0
	pos := startPos

	backtrack := func() bool {
		if len(st.frames) <= baseFrames {
			return false
		}
		f := st.frames[len(st.frames)-1]
		st.frames = st.frames[:len(st.frames)-1]
		st.unwind(f.capUndoN, f.loopUndoN)
		pc = f.pc
		pos = f.pos
		return true
	}

	for {
		*steps++
		if *steps > maxSteps {
			st.frames = st.frames[:baseFrames]
			return false, 0
		}
		ins := &prog[pc]
		switch ins.op {
		case opMatch:
			if requireEnd >= 0 && pos != requireEnd {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			st.frames = st.frames[:baseFrames]
			return true, pos
		case opJmp:
			pc = ins.arg
		case opSplit:
			st.frames = append(st.frames, vmFrame{
				pc:        ins.arg,
				pos:       pos,
				capUndoN:  len(st.capUndo),
				loopUndoN: len(st.lpUndo),
			})
			pc = ins.arg2
		case opCap:
			slot := ins.arg
			st.capUndo = append(st.capUndo, undoEntry{slot: slot, prev: st.caps[slot]})
			st.caps[slot] = pos
			pc++
		case opLoopEnter:
			slot := ins.arg
			st.lpUndo = append(st.lpUndo, undoEntry{slot: slot, prev: st.loopPos[slot]})
			st.loopPos[slot] = pos
			pc++
		case opLoopCheck:
			if pos == st.loopPos[ins.arg] {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			pc++
		case opASCIILit:
			if !bytes.HasPrefix(b[pos:], ins.lit) {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			pos += len(ins.lit)
			pc++
		case opRune:
			if pos >= len(b) {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			if c := b[pos]; c < 0x80 && ins.r < 0x80 {
				ok := c == byte(ins.r)
				if !ok && ins.fold {
					cLo := c
					if cLo >= 'A' && cLo <= 'Z' {
						cLo += 'a' - 'A'
					}
					rLo := byte(ins.r)
					if rLo >= 'A' && rLo <= 'Z' {
						rLo += 'a' - 'A'
					}
					ok = cLo == rLo
				}
				if !ok {
					if !backtrack() {
						return false, 0
					}
					continue
				}
				pos++
				pc++
				continue
			}
			rn, width := utf8.DecodeRune(b[pos:])
			ok := rn == ins.r
			if !ok && ins.fold {
				ok = foldEqual(rn, ins.r)
			}
			if !ok {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			pos += width
			pc++
		case opClass:
			if pos >= len(b) {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			if c := b[pos]; c < 0x80 {
				if (ins.asciiBits[c>>6] & (1 << uint(c&63))) == 0 {
					if !backtrack() {
						return false, 0
					}
					continue
				}
				pos++
				pc++
				continue
			}
			if ins.asciiOnly {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			rn, width := utf8.DecodeRune(b[pos:])
			if !inRuneClass(rn, ins.runes) {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			pos += width
			pc++
		case opAnyNotNL:
			if pos >= len(b) {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			if c := b[pos]; c < 0x80 {
				if c == '\n' {
					if !backtrack() {
						return false, 0
					}
					continue
				}
				pos++
				pc++
				continue
			}
			_, width := utf8.DecodeRune(b[pos:])
			pos += width
			pc++
		case opAny:
			if pos >= len(b) {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			if b[pos] < 0x80 {
				pos++
				pc++
				continue
			}
			_, width := utf8.DecodeRune(b[pos:])
			pos += width
			pc++
		case opEmpty:
			if !matchEmptyOp(b, pos, syntax.EmptyOp(ins.arg)) {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			pc++
		case opBackref:
			k := ins.arg
			s, e := st.caps[2*k], st.caps[2*k+1]
			if s < 0 || e < 0 || e < s {
				if !backtrack() {
					return false, 0
				}
				continue
			}
			captured := b[s:e]
			if !ins.fold {
				if !bytes.HasPrefix(b[pos:], captured) {
					if !backtrack() {
						return false, 0
					}
					continue
				}
				pos += len(captured)
			} else {
				matchedLen, ok := matchFoldPrefix(b[pos:], captured)
				if !ok {
					if !backtrack() {
						return false, 0
					}
					continue
				}
				pos += matchedLen
			}
			pc++
		case opLookahead:
			savedCap := len(st.capUndo)
			savedLp := len(st.lpUndo)
			matched, _ := runProg(b, pos, ins.sub, -1, st, steps, maxSteps)
			if ins.fold { // negative lookahead (?!...)
				st.unwind(savedCap, savedLp)
				if matched {
					if !backtrack() {
						return false, 0
					}
					continue
				}
			} else { // positive lookahead (?=...)
				if !matched {
					st.unwind(savedCap, savedLp)
					if !backtrack() {
						return false, 0
					}
					continue
				}
			}
			pc++
		case opLookbehind:
			savedCap := len(st.capUndo)
			savedLp := len(st.lpUndo)
			matched := false
			if ins.arg >= 0 {
				// O(1) fixed-byte-length lookbehind fast path
				start := pos - ins.arg
				if start >= 0 {
					if ok, _ := runProg(b, start, ins.sub, pos, st, steps, maxSteps); ok {
						matched = true
					}
				}
			} else {
				for scan := pos; ; {
					subCap := len(st.capUndo)
					subLp := len(st.lpUndo)
					if ok, _ := runProg(b, scan, ins.sub, pos, st, steps, maxSteps); ok {
						matched = true
						break
					}
					st.unwind(subCap, subLp)
					if scan == 0 || *steps > maxSteps {
						break
					}
					_, w := utf8.DecodeLastRune(b[:scan])
					scan -= w
				}
			}
			if ins.fold { // negative lookbehind (?<!...)
				st.unwind(savedCap, savedLp)
				if matched {
					if !backtrack() {
						return false, 0
					}
					continue
				}
			} else { // positive lookbehind (?<=...)
				if !matched {
					st.unwind(savedCap, savedLp)
					if !backtrack() {
						return false, 0
					}
					continue
				}
			}
			pc++
		case opAtomic:
			savedCap := len(st.capUndo)
			savedLp := len(st.lpUndo)
			matched, endPos := runProg(b, pos, ins.sub, -1, st, steps, maxSteps)
			if !matched {
				st.unwind(savedCap, savedLp)
				if !backtrack() {
					return false, 0
				}
				continue
			}
			pos = endPos
			pc++
		}
	}
}

func foldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	if a < 128 && b < 128 {
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		return a == b
	}
	for r := unicode.SimpleFold(b); r != b; r = unicode.SimpleFold(r) {
		if r == a {
			return true
		}
	}
	return false
}

func matchFoldPrefix(haystack, needle []byte) (int, bool) {
	hi, ni := 0, 0
	for ni < len(needle) {
		if hi >= len(haystack) {
			return 0, false
		}
		nr, nw := utf8.DecodeRune(needle[ni:])
		hr, hw := utf8.DecodeRune(haystack[hi:])
		if !foldEqual(hr, nr) {
			return 0, false
		}
		ni += nw
		hi += hw
	}
	return hi, true
}

func inRuneClass(r rune, pairs []rune) bool {
	lo, hi := 0, len(pairs)/2
	for lo < hi {
		mid := lo + (hi-lo)/2
		if r < pairs[2*mid] {
			hi = mid
		} else if r > pairs[2*mid+1] {
			lo = mid + 1
		} else {
			return true
		}
	}
	return false
}

func matchEmptyOp(b []byte, pos int, op syntax.EmptyOp) bool {
	var r1, r2 rune = -1, -1
	if pos > 0 {
		r1, _ = utf8.DecodeLastRune(b[:pos])
	}
	if pos < len(b) {
		r2, _ = utf8.DecodeRune(b[pos:])
	}
	return (syntax.EmptyOpContext(r1, r2) & op) != 0
}

func extractLeadLookbehind(top []inst) []byte {
	if len(top) < 2 || top[0].op != opCap || top[0].arg != 0 {
		return nil
	}
	lb := top[1]
	if lb.op != opLookbehind || lb.fold || lb.arg <= 0 || len(lb.sub) != 2 || lb.sub[1].op != opMatch {
		return nil
	}
	switch lb.sub[0].op {
	case opASCIILit:
		if len(lb.sub[0].lit) == lb.arg {
			return lb.sub[0].lit
		}
	case opRune:
		if !lb.sub[0].fold && lb.sub[0].r >= 0 && lb.sub[0].r < 0x80 && lb.arg == 1 {
			return []byte{byte(lb.sub[0].r)}
		}
	}
	return nil
}

func computeStartASCII(prog []inst) ([2]uint64, bool) {
	var bits [2]uint64
	visited := make([]bool, len(prog))
	stack := []int{0}
	for len(stack) > 0 {
		pc := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if pc < 0 || pc >= len(prog) {
			return [2]uint64{}, false
		}
		if visited[pc] {
			continue
		}
		visited[pc] = true
		ins := &prog[pc]
		switch ins.op {
		case opCap, opEmpty, opLoopEnter, opLoopCheck, opLookahead, opLookbehind:
			stack = append(stack, pc+1)
		case opJmp:
			stack = append(stack, ins.arg)
		case opSplit:
			stack = append(stack, ins.arg, ins.arg2)
		case opASCIILit:
			c := ins.lit[0]
			bits[c>>6] |= 1 << uint(c&63)
		case opRune:
			if ins.r < 0 || ins.r >= 0x80 {
				return [2]uint64{}, false
			}
			c := byte(ins.r)
			if !ins.fold {
				bits[c>>6] |= 1 << uint(c&63)
			} else {
				// 'k'/'K' fold to U+212A (non-ASCII); 's'/'S' fold to U+017F (non-ASCII).
				if c == 'k' || c == 'K' || c == 's' || c == 'S' {
					return [2]uint64{}, false
				}
				lo, hi := c, c
				if c >= 'a' && c <= 'z' {
					hi = c - ('a' - 'A')
				} else if c >= 'A' && c <= 'Z' {
					lo = c + ('a' - 'A')
				}
				bits[lo>>6] |= 1 << uint(lo&63)
				bits[hi>>6] |= 1 << uint(hi&63)
			}
		case opClass:
			if !ins.asciiOnly {
				return [2]uint64{}, false
			}
			bits[0] |= ins.asciiBits[0]
			bits[1] |= ins.asciiBits[1]
		default:
			return [2]uint64{}, false
		}
	}
	if bits[0] == 0 && bits[1] == 0 {
		return [2]uint64{}, false
	}
	return bits, true
}

func (r *Regexp) nextCandidatePos(b []byte, scan int) int {
	if len(r.leadLookbehind) > 0 {
		lbLen := len(r.leadLookbehind)
		for {
			searchFrom := max(0, scan-lbLen)
			if searchFrom+lbLen > len(b) {
				return -1
			}
			rel := bytes.Index(b[searchFrom:], r.leadLookbehind)
			if rel < 0 {
				return -1
			}
			pos := searchFrom + rel + lbLen
			if r.hasStartASCII {
				if pos >= len(b) || b[pos] >= 0x80 || (r.startASCII[b[pos]>>6]&(1<<uint(b[pos]&63))) == 0 {
					scan = pos + 1
					continue
				}
			}
			return pos
		}
	}
	if r.hasStartASCII {
		for scan < len(b) {
			c := b[scan]
			if c < 0x80 && (r.startASCII[c>>6]&(1<<uint(c&63))) != 0 {
				return scan
			}
			scan++
		}
		return -1
	}
	if scan > len(b) {
		return -1
	}
	return scan
}

func (r *Regexp) advanceScan(b []byte, pos int) int {
	if len(r.leadLookbehind) > 0 || r.hasStartASCII {
		return pos + 1
	}
	if pos >= len(b) {
		return len(b) + 1
	}
	if b[pos] < 0x80 {
		return pos + 1
	}
	_, w := utf8.DecodeRune(b[pos:])
	return pos + w
}

// Match reports whether b contains any match of the regular expression.
func (r *Regexp) Match(b []byte) bool {
	st := r.pool.Get().(*vmState)
	defer r.pool.Put(st)
	steps := 0
	maxSteps := stepBudget(len(b))
	for scan := 0; ; {
		pos := r.nextCandidatePos(b, scan)
		if pos < 0 {
			return false
		}
		if r.runAt(b, pos, st, &steps, maxSteps) {
			return true
		}
		if steps > maxSteps {
			return false
		}
		scan = r.advanceScan(b, pos)
	}
}

// FindIndex returns a two-element slice defining the location of the leftmost match in b.
func (r *Regexp) FindIndex(b []byte) []int {
	st := r.pool.Get().(*vmState)
	defer r.pool.Put(st)
	steps := 0
	maxSteps := stepBudget(len(b))
	for scan := 0; ; {
		pos := r.nextCandidatePos(b, scan)
		if pos < 0 {
			return nil
		}
		if r.runAt(b, pos, st, &steps, maxSteps) {
			return []int{st.caps[0], st.caps[1]}
		}
		if steps > maxSteps {
			return nil
		}
		scan = r.advanceScan(b, pos)
	}
}

// FindSubmatchIndex returns the index pairs identifying the leftmost match and its submatches.
func (r *Regexp) FindSubmatchIndex(b []byte) []int {
	st := r.pool.Get().(*vmState)
	defer r.pool.Put(st)
	steps := 0
	maxSteps := stepBudget(len(b))
	for scan := 0; ; {
		pos := r.nextCandidatePos(b, scan)
		if pos < 0 {
			return nil
		}
		if r.runAt(b, pos, st, &steps, maxSteps) {
			out := make([]int, len(st.caps))
			copy(out, st.caps)
			return out
		}
		if steps > maxSteps {
			return nil
		}
		scan = r.advanceScan(b, pos)
	}
}

// FindAllIndex returns up to n non-overlapping matches in b (n < 0 means all).
func (r *Regexp) FindAllIndex(b []byte, n int) [][]int {
	if n == 0 {
		return nil
	}
	st := r.pool.Get().(*vmState)
	defer r.pool.Put(st)

	var out [][]int
	steps := 0
	maxSteps := stepBudget(len(b))
	pos := 0
	for {
		matched := false
		for scan := pos; ; {
			cand := r.nextCandidatePos(b, scan)
			if cand < 0 {
				break
			}
			if r.runAt(b, cand, st, &steps, maxSteps) {
				out = append(out, []int{st.caps[0], st.caps[1]})
				if n > 0 && len(out) >= n {
					return out
				}
				if st.caps[1] > st.caps[0] {
					pos = st.caps[1]
				} else {
					if st.caps[1] >= len(b) {
						return out
					}
					_, w := utf8.DecodeRune(b[st.caps[1]:])
					pos = st.caps[1] + w
				}
				matched = true
				break
			}
			if steps > maxSteps {
				break
			}
			scan = r.advanceScan(b, cand)
		}
		if !matched {
			break
		}
	}
	return out
}

// ReplaceAll replaces all matches in src with repl (expanding $0, $1, ${1}, ${name}, $$).
func (r *Regexp) ReplaceAll(src, repl []byte) []byte {
	st := r.pool.Get().(*vmState)
	defer r.pool.Put(st)

	var out []byte
	steps := 0
	maxSteps := stepBudget(len(src))
	lastEnd := 0
	pos := 0
	for {
		matched := false
		for scan := pos; ; {
			cand := r.nextCandidatePos(src, scan)
			if cand < 0 {
				break
			}
			if r.runAt(src, cand, st, &steps, maxSteps) {
				out = append(out, src[lastEnd:st.caps[0]]...)
				out = r.Expand(out, repl, src, st.caps)
				lastEnd = st.caps[1]
				if st.caps[1] > st.caps[0] {
					pos = st.caps[1]
				} else {
					if st.caps[1] >= len(src) {
						out = append(out, src[lastEnd:]...)
						return out
					}
					_, w := utf8.DecodeRune(src[st.caps[1]:])
					pos = st.caps[1] + w
				}
				matched = true
				break
			}
			if steps > maxSteps {
				break
			}
			scan = r.advanceScan(src, cand)
		}
		if !matched {
			break
		}
	}
	if lastEnd == 0 {
		return append([]byte(nil), src...)
	}
	out = append(out, src[lastEnd:]...)
	return out
}

// Expand appends template to dst, substituting $0, $1..$9, ${1}, ${name}, and $$.
func (r *Regexp) Expand(dst, template, src []byte, match []int) []byte {
	for i := 0; i < len(template); i++ {
		if template[i] != '$' || i+1 >= len(template) {
			dst = append(dst, template[i])
			continue
		}
		next := template[i+1]
		if next == '$' {
			dst = append(dst, '$')
			i++
			continue
		}
		var name string
		if next == '{' {
			end := bytes.IndexByte(template[i+2:], '}')
			if end < 0 {
				dst = append(dst, '$')
				continue
			}
			name = string(template[i+2 : i+2+end])
			i += 2 + end
		} else {
			start := i + 1
			j := start
			for j < len(template) && (template[j] == '_' || (template[j] >= '0' && template[j] <= '9') ||
				(template[j] >= 'a' && template[j] <= 'z') || (template[j] >= 'A' && template[j] <= 'Z')) {
				j++
			}
			if j == start {
				dst = append(dst, '$')
				continue
			}
			name = string(template[start:j])
			i = j - 1
		}
		idx := -1
		if num, err := strconv.Atoi(name); err == nil && num >= 0 && 2*num+1 < len(match) {
			idx = num
		} else {
			for k, n := range r.names {
				if n == name && 2*k+1 < len(match) {
					idx = k
					break
				}
			}
		}
		if idx >= 0 && match[2*idx] >= 0 && match[2*idx+1] >= 0 {
			dst = append(dst, src[match[2*idx]:match[2*idx+1]]...)
		}
	}
	return dst
}
