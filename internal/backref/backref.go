// Package backref implements a zero-dependency, thread-safe backtracking regex VM
// supporting backreferences (\1..\9) alongside Go regexp/syntax Unicode features.
//
// Patterns without backreferences should never enter this package; internal/matcher
// routes only patterns where HasBackref(pattern) is true here, while still using
// WildcardAST() to attach SIMD Memmem prefilters and trigram index queries.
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

const defaultMaxSteps = 1_000_000

// HasBackref reports whether pat contains an unescaped backreference (\1..\9)
// outside bracket character classes [...] and \Q...\E literal quotes.
func HasBackref(pat string) bool {
	_, _, found := rewriteBackrefs(pat)
	return found
}

// rewriteBackrefs replaces unescaped \1..\9 outside [...] and \Q...\E with
// contiguous Plane-16 PUA sentinel runes [base+1 .. base+9] that do not appear in pat.
func rewriteBackrefs(pat string) (rewritten string, sentinelBase rune, found bool) {
	// Quick scan: if there is no backslash followed by 1..9 anywhere, return early.
	quick := false
	for i := 0; i+1 < len(pat); i++ {
		if pat[i] == '\\' && pat[i+1] >= '1' && pat[i+1] <= '9' {
			quick = true
			break
		}
	}
	if !quick {
		return pat, 0, false
	}

	// Pick an unused 16-rune block in Plane 16 PUA (U+10F000..U+10FFF0).
	base := rune(0x10F000)
	for base <= 0x10FFE0 {
		collision := false
		for k := rune(1); k <= 9; k++ {
			if strings.ContainsRune(pat, base+k) {
				collision = true
				break
			}
		}
		if !collision {
			break
		}
		base += 16
	}

	var b strings.Builder
	b.Grow(len(pat) + 16)

	inClass := false
	classStart := 0
	inQuote := false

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
				found = true
				k := rune(next - '0')
				b.WriteRune(base + k)
				i++
				continue
			}
			b.WriteByte('\\')
			b.WriteByte(next)
			i++
			continue
		}

		b.WriteByte(c)
	}

	if !found {
		return pat, 0, false
	}
	return b.String(), base, true
}

type opCode uint8

const (
	opMatch opCode = iota
	opJmp
	opSplit
	opRune
	opClass
	opAnyNotNL
	opAny
	opEmpty
	opCap
	opBackref
	opLoopEnter
	opLoopCheck
)

type inst struct {
	op    opCode
	arg   int       // jump target, cap slot, backref group, loop slot, or EmptyOp
	arg2  int       // secondary target for opSplit (first branch)
	r     rune      // opRune
	fold  bool      // opRune / opBackref case-folding
	runes []rune    // opClass sorted [lo, hi] inclusive pairs
}

// Regexp is a compiled regex with backreference support, safe for concurrent use.
type Regexp struct {
	prog        []inst
	numCaps     int // 2 * (maxCap + 1)
	maxCap      int
	numLoops    int
	names       []string
	wildcardAST *syntax.Regexp
	pool        sync.Pool
}

// Compile compiles pattern using syntax.Perl flags.
func Compile(pattern string) (*Regexp, error) {
	return CompileWithFlags(pattern, syntax.Perl)
}

// CompileWithFlags compiles pattern with the specified regexp/syntax flags.
func CompileWithFlags(pattern string, flags syntax.Flags) (*Regexp, error) {
	return CompileMultiWithFlags([]string{pattern}, flags)
}

// CompileMultiWithFlags compiles one or more independent patterns into a single
// alternation Regexp where each pattern's backreferences (\1..\9) resolve against
// that pattern's own capture groups (no cross-pattern group-number collisions).
func CompileMultiWithFlags(patterns []string, flags syntax.Flags) (*Regexp, error) {
	if len(patterns) == 0 {
		return nil, fmt.Errorf("no patterns provided")
	}

	type parsedBranch struct {
		simplified   *syntax.Regexp
		wildAST      *syntax.Regexp
		sentinelBase rune
		hasSentinels bool
		capOffset    int
		maxCap       int
	}

	branches := make([]parsedBranch, 0, len(patterns))
	totalCaps := 0
	names := []string{""} // group 0 = full match

	for _, pattern := range patterns {
		rewritten, base, found := rewriteBackrefs(pattern)
		synRE, err := syntax.Parse(rewritten, flags)
		if err != nil {
			return nil, err
		}
		mc := synRE.MaxCap()
		if found {
			if err := validateSentinels(synRE, base, mc); err != nil {
				return nil, err
			}
		}
		branchNames := make([]string, mc+1)
		collectCapNames(synRE, branchNames)
		names = append(names, branchNames[1:]...)

		wild := synRE
		if found {
			wild = replaceSentinelsWithWildcard(synRE, base)
		}
		branches = append(branches, parsedBranch{
			simplified:   synRE.Simplify(),
			wildAST:      wild,
			sentinelBase: base,
			hasSentinels: found,
			capOffset:    totalCaps,
			maxCap:       mc,
		})
		totalCaps += mc
	}

	var wildAST *syntax.Regexp
	if len(branches) == 1 {
		wildAST = branches[0].wildAST
	} else {
		subs := make([]*syntax.Regexp, len(branches))
		for i, b := range branches {
			subs[i] = b.wildAST
		}
		wildAST = &syntax.Regexp{Op: syntax.OpAlternate, Sub: subs}
	}

	c := &compiler{}
	c.emit(inst{op: opCap, arg: 0})
	if len(branches) == 1 {
		b := branches[0]
		c.sentinelBase = b.sentinelBase
		c.hasSentinels = b.hasSentinels
		c.capOffset = b.capOffset
		c.compileNode(b.simplified)
	} else {
		jmps := make([]int, 0, len(branches)-1)
		for i, b := range branches {
			c.sentinelBase = b.sentinelBase
			c.hasSentinels = b.hasSentinels
			c.capOffset = b.capOffset
			if i < len(branches)-1 {
				splitPC := c.emit(inst{op: opSplit})
				c.prog[splitPC].arg2 = len(c.prog)
				c.compileNode(b.simplified)
				jmps = append(jmps, c.emit(inst{op: opJmp}))
				c.prog[splitPC].arg = len(c.prog)
			} else {
				c.compileNode(b.simplified)
			}
		}
		endPC := len(c.prog)
		for _, j := range jmps {
			c.prog[j].arg = endPC
		}
	}
	c.emit(inst{op: opCap, arg: 1})
	c.emit(inst{op: opMatch})

	re := &Regexp{
		prog:        c.prog,
		numCaps:     2 * (totalCaps + 1),
		maxCap:      totalCaps,
		numLoops:    c.numLoops,
		names:       names,
		wildcardAST: wildAST,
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

// WildcardAST returns a conservative regexp/syntax AST where every backreference
// is replaced by .* (OpStar(OpAnyChar)), safe for SIMD literal prefilter and trigram extraction.
func (r *Regexp) WildcardAST() *syntax.Regexp {
	return r.wildcardAST
}

// NumSubexp returns the number of parenthesized subexpressions.
func (r *Regexp) NumSubexp() int {
	return r.maxCap
}

func collectCapNames(re *syntax.Regexp, names []string) {
	if re.Op == syntax.OpCapture && re.Cap > 0 && re.Cap < len(names) && re.Name != "" {
		names[re.Cap] = re.Name
	}
	for _, sub := range re.Sub {
		collectCapNames(sub, names)
	}
}

func validateSentinels(re *syntax.Regexp, base rune, maxCap int) error {
	if re.Op == syntax.OpLiteral {
		for _, r := range re.Rune {
			if r >= base+1 && r <= base+9 {
				k := int(r - base)
				if k > maxCap {
					return fmt.Errorf("invalid backreference \\%d (only %d capture groups)", k, maxCap)
				}
			}
		}
	}
	for _, sub := range re.Sub {
		if err := validateSentinels(sub, base, maxCap); err != nil {
			return err
		}
	}
	return nil
}

func replaceSentinelsWithWildcard(re *syntax.Regexp, base rune) *syntax.Regexp {
	if re.Op == syntax.OpLiteral {
		hasSent := false
		for _, r := range re.Rune {
			if r >= base+1 && r <= base+9 {
				hasSent = true
				break
			}
		}
		if !hasSent {
			cp := *re
			return &cp
		}
		// Split literal into chunks separated by .* wildcards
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
			if r >= base+1 && r <= base+9 {
				flush()
				parts = append(parts, &syntax.Regexp{
					Op:  syntax.OpStar,
					Sub: []*syntax.Regexp{{Op: syntax.OpAnyChar}},
				})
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
			cp.Sub[i] = replaceSentinelsWithWildcard(s, base)
		}
	}
	return &cp
}

type compiler struct {
	prog         []inst
	sentinelBase rune
	hasSentinels bool
	capOffset    int
	numLoops     int
}

func (c *compiler) emit(ins inst) int {
	idx := len(c.prog)
	c.prog = append(c.prog, ins)
	return idx
}

func (c *compiler) compileNode(re *syntax.Regexp) {
	switch re.Op {
	case syntax.OpNoMatch:
		// Unmatchable empty class
		c.emit(inst{op: opClass, runes: nil})
	case syntax.OpEmptyMatch:
		// Nothing to emit
	case syntax.OpLiteral:
		fold := re.Flags&syntax.FoldCase != 0
		for _, r := range re.Rune {
			if c.hasSentinels && r >= c.sentinelBase+1 && r <= c.sentinelBase+9 {
				k := int(r-c.sentinelBase) + c.capOffset
				c.emit(inst{op: opBackref, arg: k, fold: fold})
			} else {
				c.emit(inst{op: opRune, r: r, fold: fold})
			}
		}
	case syntax.OpCharClass:
		runes := append([]rune(nil), re.Rune...)
		c.emit(inst{op: opClass, runes: runes})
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
		capIdx := re.Cap + c.capOffset
		c.emit(inst{op: opCap, arg: 2 * capIdx})
		for _, s := range re.Sub {
			c.compileNode(s)
		}
		c.emit(inst{op: opCap, arg: 2*capIdx + 1})
	case syntax.OpConcat:
		for _, s := range re.Sub {
			c.compileNode(s)
		}
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return
		}
		if len(re.Sub) == 1 {
			c.compileNode(re.Sub[0])
			return
		}
		jmps := make([]int, 0, len(re.Sub)-1)
		for i, s := range re.Sub {
			if i < len(re.Sub)-1 {
				splitPC := c.emit(inst{op: opSplit})
				c.prog[splitPC].arg2 = len(c.prog)
				c.compileNode(s)
				jmps = append(jmps, c.emit(inst{op: opJmp}))
				c.prog[splitPC].arg = len(c.prog)
			} else {
				c.compileNode(s)
			}
		}
		endPC := len(c.prog)
		for _, j := range jmps {
			c.prog[j].arg = endPC
		}
	case syntax.OpQuest:
		splitPC := c.emit(inst{op: opSplit})
		bodyPC := len(c.prog)
		c.compileNode(re.Sub[0])
		endPC := len(c.prog)
		if re.Flags&syntax.NonGreedy != 0 {
			c.prog[splitPC].arg2 = endPC
			c.prog[splitPC].arg = bodyPC
		} else {
			c.prog[splitPC].arg2 = bodyPC
			c.prog[splitPC].arg = endPC
		}
	case syntax.OpStar:
		loopID := c.numLoops
		c.numLoops++
		splitPC := c.emit(inst{op: opSplit})
		bodyPC := len(c.prog)
		c.emit(inst{op: opLoopEnter, arg: loopID})
		c.compileNode(re.Sub[0])
		c.emit(inst{op: opLoopCheck, arg: loopID})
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
		loopID := c.numLoops
		c.numLoops++
		bodyPC := len(c.prog)
		c.emit(inst{op: opLoopEnter, arg: loopID})
		c.compileNode(re.Sub[0])
		splitPC := c.emit(inst{op: opSplit})
		checkPC := len(c.prog)
		c.emit(inst{op: opLoopCheck, arg: loopID})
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

func (r *Regexp) runAt(b []byte, startPos int, st *vmState) bool {
	for i := range st.caps {
		st.caps[i] = -1
	}
	for i := range st.loopPos {
		st.loopPos[i] = -1
	}
	st.frames = st.frames[:0]
	st.capUndo = st.capUndo[:0]
	st.lpUndo = st.lpUndo[:0]

	prog := r.prog
	pc := 0
	pos := startPos
	steps := 0

	backtrack := func() bool {
		if len(st.frames) == 0 {
			return false
		}
		f := st.frames[len(st.frames)-1]
		st.frames = st.frames[:len(st.frames)-1]
		for len(st.capUndo) > f.capUndoN {
			u := st.capUndo[len(st.capUndo)-1]
			st.capUndo = st.capUndo[:len(st.capUndo)-1]
			st.caps[u.slot] = u.prev
		}
		for len(st.lpUndo) > f.loopUndoN {
			u := st.lpUndo[len(st.lpUndo)-1]
			st.lpUndo = st.lpUndo[:len(st.lpUndo)-1]
			st.loopPos[u.slot] = u.prev
		}
		pc = f.pc
		pos = f.pos
		return true
	}

	for {
		steps++
		if steps > defaultMaxSteps {
			return false
		}
		ins := &prog[pc]
		switch ins.op {
		case opMatch:
			return true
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
					return false
				}
				continue
			}
			pc++
		case opRune:
			if pos >= len(b) {
				if !backtrack() {
					return false
				}
				continue
			}
			rn, width := utf8.DecodeRune(b[pos:])
			ok := rn == ins.r
			if !ok && ins.fold {
				ok = foldEqual(rn, ins.r)
			}
			if !ok {
				if !backtrack() {
					return false
				}
				continue
			}
			pos += width
			pc++
		case opClass:
			if pos >= len(b) {
				if !backtrack() {
					return false
				}
				continue
			}
			rn, width := utf8.DecodeRune(b[pos:])
			if !inRuneClass(rn, ins.runes) {
				if !backtrack() {
					return false
				}
				continue
			}
			pos += width
			pc++
		case opAnyNotNL:
			if pos >= len(b) {
				if !backtrack() {
					return false
				}
				continue
			}
			rn, width := utf8.DecodeRune(b[pos:])
			if rn == '\n' {
				if !backtrack() {
					return false
				}
				continue
			}
			pos += width
			pc++
		case opAny:
			if pos >= len(b) {
				if !backtrack() {
					return false
				}
				continue
			}
			_, width := utf8.DecodeRune(b[pos:])
			pos += width
			pc++
		case opEmpty:
			if !matchEmptyOp(b, pos, syntax.EmptyOp(ins.arg)) {
				if !backtrack() {
					return false
				}
				continue
			}
			pc++
		case opBackref:
			k := ins.arg
			s, e := st.caps[2*k], st.caps[2*k+1]
			if s < 0 || e < 0 || e < s {
				if !backtrack() {
					return false
				}
				continue
			}
			captured := b[s:e]
			if !ins.fold {
				if !bytes.HasPrefix(b[pos:], captured) {
					if !backtrack() {
						return false
					}
					continue
				}
				pos += len(captured)
			} else {
				matchedLen, ok := matchFoldPrefix(b[pos:], captured)
				if !ok {
					if !backtrack() {
						return false
					}
					continue
				}
				pos += matchedLen
			}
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
	// Binary search over sorted [lo, hi] inclusive pairs.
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

// Match reports whether b contains any match of the regular expression.
func (r *Regexp) Match(b []byte) bool {
	st := r.pool.Get().(*vmState)
	defer r.pool.Put(st)
	for pos := 0; ; {
		if r.runAt(b, pos, st) {
			return true
		}
		if pos >= len(b) {
			return false
		}
		_, w := utf8.DecodeRune(b[pos:])
		pos += w
	}
}

// FindIndex returns a two-element slice defining the location of the leftmost match in b.
func (r *Regexp) FindIndex(b []byte) []int {
	st := r.pool.Get().(*vmState)
	defer r.pool.Put(st)
	for pos := 0; ; {
		if r.runAt(b, pos, st) {
			return []int{st.caps[0], st.caps[1]}
		}
		if pos >= len(b) {
			return nil
		}
		_, w := utf8.DecodeRune(b[pos:])
		pos += w
	}
}

// FindSubmatchIndex returns the index pairs identifying the leftmost match and its submatches.
func (r *Regexp) FindSubmatchIndex(b []byte) []int {
	st := r.pool.Get().(*vmState)
	defer r.pool.Put(st)
	for pos := 0; ; {
		if r.runAt(b, pos, st) {
			out := make([]int, len(st.caps))
			copy(out, st.caps)
			return out
		}
		if pos >= len(b) {
			return nil
		}
		_, w := utf8.DecodeRune(b[pos:])
		pos += w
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
	pos := 0
	for {
		matched := false
		for scan := pos; ; {
			if r.runAt(b, scan, st) {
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
			if scan >= len(b) {
				break
			}
			_, w := utf8.DecodeRune(b[scan:])
			scan += w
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
	lastEnd := 0
	pos := 0
	for {
		matched := false
		for scan := pos; ; {
			if r.runAt(src, scan, st) {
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
			if scan >= len(src) {
				break
			}
			_, w := utf8.DecodeRune(src[scan:])
			scan += w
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
