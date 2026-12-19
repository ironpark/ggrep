package dfa

import (
	"errors"
	"regexp/syntax"
	"slices"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrUnsupported is returned when a regex uses constructs not handled by the Lazy DFA
	// (e.g. word boundaries \b/\B, nullable empty matches, or excessive NFA size).
	ErrUnsupported = errors.New("pattern unsupported by lazy dfa")
)

const (
	maxNFAStates = 131072
)

type nfaOp uint8

const (
	opByteRange nfaOp = iota // matches byte in [lo, hi], transitions to out
	opSplit                  // epsilon split to out and out1
	opMatch                  // accepting state
	opEndLine                // zero-width assertion matching before lineTerm or EOF, transitions to out
)

type nfaInst struct {
	op   nfaOp
	lo   byte
	hi   byte
	out  uint32
	out1 uint32
}

type byteNFA struct {
	insts       []nfaInst
	start       uint32
	anchored    bool // true if pattern starts with ^ (BeginLine / BeginText)
	hasEndLine  bool // true if pattern uses $ (EndLine / EndText)
	noLineReset bool // true for full-buffer matching (CompileFull): lineTerm does not reset state
	lineTerm    byte
	classes     ByteClasses
}

// ByteClasses maps each of the 256 byte values to a compact equivalence class ID [0..numClasses-1].
type ByteClasses struct {
	table      [256]uint8
	numClasses int
	nlClass    uint8
}

type nfaBuilder struct {
	insts      []nfaInst
	lineTerm   byte
	hasEndLine bool
	// Dedup caches for compact minimal UTF-8 byte DAGs
	byteMemo  map[uint64]uint32
	splitMemo map[uint64]uint32
}

func (b *nfaBuilder) add(inst nfaInst) (uint32, error) {
	if len(b.insts) >= maxNFAStates {
		return 0, ErrUnsupported
	}
	id := uint32(len(b.insts))
	b.insts = append(b.insts, inst)
	return id, nil
}

func (b *nfaBuilder) addByteRange(lo, hi byte, out uint32) (uint32, error) {
	key := (uint64(out) << 16) | (uint64(lo) << 8) | uint64(hi)
	if id, ok := b.byteMemo[key]; ok {
		return id, nil
	}
	id, err := b.add(nfaInst{op: opByteRange, lo: lo, hi: hi, out: out})
	if err != nil {
		return 0, err
	}
	b.byteMemo[key] = id
	return id, nil
}

func (b *nfaBuilder) addSplit(out, out1 uint32) (uint32, error) {
	key := (uint64(out) << 32) | uint64(out1)
	if id, ok := b.splitMemo[key]; ok {
		return id, nil
	}
	id, err := b.add(nfaInst{op: opSplit, out: out, out1: out1})
	if err != nil {
		return 0, err
	}
	b.splitMemo[key] = id
	return id, nil
}

// compileByteNFA compiles a parsed syntax.Regexp into a byte-level NFA.
func compileByteNFA(re *syntax.Regexp, lineTerm byte) (*byteNFA, error) {
	re = re.Simplify()

	// Unwrap top-level capture
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}

	// Detect leading ^ anchor (OpBeginLine / OpBeginText) at top level
	anchored := false
	if re.Op == syntax.OpConcat && len(re.Sub) > 0 {
		first := re.Sub[0]
		for first.Op == syntax.OpCapture && len(first.Sub) == 1 {
			first = first.Sub[0]
		}
		if first.Op == syntax.OpBeginLine || first.Op == syntax.OpBeginText {
			anchored = true
			rest := re.Sub[1:]
			if len(rest) == 0 {
				return nil, ErrUnsupported
			}
			if len(rest) == 1 {
				re = rest[0]
			} else {
				cp := *re
				cp.Sub = rest
				re = &cp
			}
		}
	}

	// Quick reject if pattern can match empty string or contains unsupported ops
	if err := validateAST(re); err != nil {
		return nil, err
	}

	b := &nfaBuilder{
		insts:     make([]nfaInst, 0, 128),
		lineTerm:  lineTerm,
		byteMemo:  make(map[uint64]uint32, 256),
		splitMemo: make(map[uint64]uint32, 256),
	}

	matchID, _ := b.add(nfaInst{op: opMatch})
	startID, err := b.compile(re, matchID)
	if err != nil {
		return nil, err
	}

	// Reject patterns where start can epsilon-reach match immediately (nullable patterns like `.*`, `a*`)
	nfa := &byteNFA{
		insts:      b.insts,
		start:      startID,
		anchored:   anchored,
		hasEndLine: b.hasEndLine,
		lineTerm:   lineTerm,
	}
	if nfa.isNullable() {
		return nil, ErrUnsupported
	}

	nfa.classes = computeByteClasses(nfa.insts, lineTerm)
	return nfa, nil
}

// compileByteNFAFull compiles an unanchored, anchor-free syntax.Regexp for full-buffer
// matching where newlines do not reset DFA state (e.g. patterns with \s or (?s)).
func compileByteNFAFull(re *syntax.Regexp) (*byteNFA, error) {
	re = re.Simplify()
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if err := validateASTFull(re); err != nil {
		return nil, err
	}
	b := &nfaBuilder{
		insts:     make([]nfaInst, 0, 128),
		lineTerm:  '\n',
		byteMemo:  make(map[uint64]uint32, 256),
		splitMemo: make(map[uint64]uint32, 256),
	}
	matchID, _ := b.add(nfaInst{op: opMatch})
	startID, err := b.compile(re, matchID)
	if err != nil {
		return nil, err
	}
	nfa := &byteNFA{
		insts:       b.insts,
		start:       startID,
		noLineReset: true,
		lineTerm:    '\n',
	}
	if nfa.isNullable() {
		return nil, ErrUnsupported
	}
	nfa.classes = computeByteClasses(nfa.insts, '\n')
	return nfa, nil
}

func validateASTFull(re *syntax.Regexp) error {
	switch re.Op {
	case syntax.OpNoMatch, syntax.OpEmptyMatch,
		syntax.OpBeginLine, syntax.OpBeginText,
		syntax.OpEndLine, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return ErrUnsupported
	case syntax.OpLiteral, syntax.OpCharClass, syntax.OpAnyCharNotNL, syntax.OpAnyChar:
		return nil
	case syntax.OpCapture, syntax.OpStar, syntax.OpPlus, syntax.OpQuest:
		if len(re.Sub) != 1 {
			return ErrUnsupported
		}
		return validateASTFull(re.Sub[0])
	case syntax.OpConcat, syntax.OpAlternate:
		for _, sub := range re.Sub {
			if err := validateASTFull(sub); err != nil {
				return err
			}
		}
		return nil
	default:
		return ErrUnsupported
	}
}

func validateAST(re *syntax.Regexp) error {
	switch re.Op {
	case syntax.OpNoMatch, syntax.OpEmptyMatch:
		return ErrUnsupported
	case syntax.OpBeginLine, syntax.OpBeginText:
		// Interior ^ is unsupported (leading ^ was already stripped)
		return ErrUnsupported
	case syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return ErrUnsupported
	case syntax.OpEndLine, syntax.OpEndText:
		return nil
	case syntax.OpLiteral, syntax.OpCharClass, syntax.OpAnyCharNotNL, syntax.OpAnyChar:
		return nil
	case syntax.OpCapture, syntax.OpStar, syntax.OpPlus, syntax.OpQuest:
		if len(re.Sub) != 1 {
			return ErrUnsupported
		}
		return validateAST(re.Sub[0])
	case syntax.OpConcat, syntax.OpAlternate:
		for _, sub := range re.Sub {
			if err := validateAST(sub); err != nil {
				return err
			}
		}
		return nil
	default:
		return ErrUnsupported
	}
}

func (b *nfaBuilder) compile(re *syntax.Regexp, next uint32) (uint32, error) {
	switch re.Op {
	case syntax.OpCapture:
		return b.compile(re.Sub[0], next)

	case syntax.OpEndLine, syntax.OpEndText:
		b.hasEndLine = true
		return b.add(nfaInst{op: opEndLine, out: next})

	case syntax.OpLiteral:
		cur := next
		ci := (re.Flags & syntax.FoldCase) != 0
		for _, r := range slices.Backward(re.Rune) {

			if ci {
				folds := simpleFolds(r)
				if len(folds) > 1 {
					pairs := make([]rune, 0, len(folds)*2)
					for _, fr := range folds {
						pairs = append(pairs, fr, fr)
					}
					var err error
					cur, err = b.compileRuneRanges(pairs, cur)
					if err != nil {
						return 0, err
					}
					continue
				}
			}
			var tmp [utf8.UTFMax]byte
			n := utf8.EncodeRune(tmp[:], r)
			for j := n - 1; j >= 0; j-- {
				var err error
				cur, err = b.addByteRange(tmp[j], tmp[j], cur)
				if err != nil {
					return 0, err
				}
			}
		}
		return cur, nil

	case syntax.OpCharClass:
		if len(re.Rune) == 0 {
			return 0, ErrUnsupported
		}
		return b.compileRuneRanges(re.Rune, next)

	case syntax.OpAnyCharNotNL:
		// Any valid UTF-8 codepoint except lineTerm
		if b.lineTerm == '\n' {
			return b.compileRuneRanges([]rune{0, '\n' - 1, '\n' + 1, utf8.MaxRune}, next)
		}
		return b.compileRuneRanges([]rune{1, utf8.MaxRune}, next)

	case syntax.OpAnyChar:
		return b.compileRuneRanges([]rune{0, utf8.MaxRune}, next)

	case syntax.OpConcat:
		cur := next
		for _, v := range slices.Backward(re.Sub) {
			var err error
			cur, err = b.compile(v, cur)
			if err != nil {
				return 0, err
			}
		}
		return cur, nil

	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return 0, ErrUnsupported
		}
		cur, err := b.compile(re.Sub[len(re.Sub)-1], next)
		if err != nil {
			return 0, err
		}
		for i := len(re.Sub) - 2; i >= 0; i-- {
			branch, err := b.compile(re.Sub[i], next)
			if err != nil {
				return 0, err
			}
			cur, err = b.addSplit(branch, cur)
			if err != nil {
				return 0, err
			}
		}
		return cur, nil

	case syntax.OpQuest:
		body, err := b.compile(re.Sub[0], next)
		if err != nil {
			return 0, err
		}
		return b.addSplit(body, next)

	case syntax.OpStar:
		splitID, err := b.add(nfaInst{op: opSplit, out1: next})
		if err != nil {
			return 0, err
		}
		body, err := b.compile(re.Sub[0], splitID)
		if err != nil {
			return 0, err
		}
		b.insts[splitID].out = body
		return splitID, nil

	case syntax.OpPlus:
		splitID, err := b.add(nfaInst{op: opSplit, out1: next})
		if err != nil {
			return 0, err
		}
		body, err := b.compile(re.Sub[0], splitID)
		if err != nil {
			return 0, err
		}
		b.insts[splitID].out = body
		return body, nil
	}

	return 0, ErrUnsupported
}

func simpleFolds(r rune) []rune {
	out := []rune{r}
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		out = append(out, f)
	}
	return out
}

// --- UTF-8 Rune-Range -> Compact Byte-Range Automaton (Russ Cox / BurntSushi algorithm) ---

type byteSeq struct {
	n  int
	lo [4]byte
	hi [4]byte
}

func (b *nfaBuilder) compileRuneRanges(pairs []rune, next uint32) (uint32, error) {
	// Convert all [rLo, rHi] pairs into UTF-8 byte sequences (length 1..4), then merge
	// identical suffixes via byteMemo so huge Unicode classes like \w stay tiny (<150 states)!
	var seqs []byteSeq
	for i := 0; i < len(pairs); i += 2 {
		lo, hi := pairs[i], pairs[i+1]
		seqs = appendUTF8Sequences(seqs, lo, hi)
	}
	if len(seqs) == 0 {
		return 0, ErrUnsupported
	}

	// Build a prefix-merged tree by grouping sequences sharing the same first byte range [lo0, hi0],
	// while addByteRange deduplicates identical suffixes automatically!
	return b.compileByteSeqs(seqs, 0, next)
}

func (b *nfaBuilder) compileByteSeqs(seqs []byteSeq, depth int, next uint32) (uint32, error) {
	// Collect all distinct outgoing edges (lo, hi -> target)
	type edge struct {
		lo, hi byte
		target uint32
	}
	var edges []edge

	// Separate sequences ending at this depth vs continuing
	i := 0
	for i < len(seqs) {
		lo, hi := seqs[i].lo[depth], seqs[i].hi[depth]
		if seqs[i].n == depth+1 {
			// Merge adjacent single-byte ranges pointing to `next`
			j := i + 1
			for j < len(seqs) && seqs[j].n == depth+1 && seqs[j].lo[depth] <= hi+1 {
				if seqs[j].hi[depth] > hi {
					hi = seqs[j].hi[depth]
				}
				j++
			}
			edges = append(edges, edge{lo: lo, hi: hi, target: next})
			i = j
			continue
		}

		// Group consecutive sequences with identical [lo, hi] at this depth (and n > depth+1)
		j := i + 1
		for j < len(seqs) && seqs[j].n > depth+1 && seqs[j].lo[depth] == lo && seqs[j].hi[depth] == hi {
			j++
		}
		target, err := b.compileByteSeqs(seqs[i:j], depth+1, next)
		if err != nil {
			return 0, err
		}
		edges = append(edges, edge{lo: lo, hi: hi, target: target})
		i = j
	}

	// Merge consecutive edges that point to the EXACT SAME target state and have adjacent/overlapping byte ranges!
	merged := edges[:0]
	for _, e := range edges {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if last.target == e.target && e.lo <= last.hi+1 {
				if e.hi > last.hi {
					last.hi = e.hi
				}
				continue
			}
		}
		merged = append(merged, e)
	}

	// Emit NFA nodes for merged edges
	cur, err := b.addByteRange(merged[len(merged)-1].lo, merged[len(merged)-1].hi, merged[len(merged)-1].target)
	if err != nil {
		return 0, err
	}
	for k := len(merged) - 2; k >= 0; k-- {
		node, err := b.addByteRange(merged[k].lo, merged[k].hi, merged[k].target)
		if err != nil {
			return 0, err
		}
		cur, err = b.addSplit(node, cur)
		if err != nil {
			return 0, err
		}
	}
	return cur, nil
}

// appendUTF8Sequences splits [start, end] (inclusive Unicode scalar values) into
// minimal contiguous UTF-8 byte-range sequences.
func appendUTF8Sequences(dst []byteSeq, start, end rune) []byteSeq {
	if start > end {
		return dst
	}
	// Exclude UTF-16 surrogate range 0xD800..0xDFFF
	if start <= 0xDFFF && end >= 0xD800 {
		if start < 0xD800 {
			dst = appendUTF8Sequences(dst, start, 0xD7FF)
		}
		if end > 0xDFFF {
			dst = appendUTF8Sequences(dst, 0xE000, end)
		}
		return dst
	}

	type scalarRange struct{ lo, hi rune }
	stack := []scalarRange{{start, end}}

	for len(stack) > 0 {
		r := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		// Split across UTF-8 byte-length boundaries
		if r.lo <= 0x7F && r.hi > 0x7F {
			stack = append(stack, scalarRange{0x80, r.hi}, scalarRange{r.lo, 0x7F})
			continue
		}
		if r.lo <= 0x7FF && r.hi > 0x7FF {
			stack = append(stack, scalarRange{0x800, r.hi}, scalarRange{r.lo, 0x7FF})
			continue
		}
		if r.lo <= 0xFFFF && r.hi > 0xFFFF {
			stack = append(stack, scalarRange{0x10000, r.hi}, scalarRange{r.lo, 0xFFFF})
			continue
		}

		var a, z [utf8.UTFMax]byte
		n := utf8.EncodeRune(a[:], r.lo)
		utf8.EncodeRune(z[:], r.hi)

		// Check if all trailing bytes after the first differing byte form a full range [0x80..0xBF]
		if n == 1 {
			dst = append(dst, byteSeq{n: 1, lo: [4]byte{a[0]}, hi: [4]byte{z[0]}})
			continue
		}

		// Try splitting from LSB upward to align to 6-bit (0x3F) UTF-8 continuation boundaries
		splitDone := false
		for shift := uint(6); shift <= uint((n-1)*6); shift += 6 {
			mask := rune((1 << shift) - 1)
			// If lo is not aligned to mask boundary and (lo | mask) < hi, split off lower unaligned tail
			if (r.lo&mask) != 0 && (r.lo|mask) < r.hi {
				mid := r.lo | mask
				stack = append(stack, scalarRange{mid + 1, r.hi}, scalarRange{r.lo, mid})
				splitDone = true
				break
			}
			// If hi is not aligned to mask boundary and (hi &^ mask) > lo, split off upper unaligned tail
			if (r.hi&mask) != mask && (r.hi&^mask) > r.lo {
				mid := r.hi &^ mask
				stack = append(stack, scalarRange{mid, r.hi}, scalarRange{r.lo, mid - 1})
				splitDone = true
				break
			}
		}
		if splitDone {
			continue
		}

		// Now [a[:n], z[:n]] is a single aligned rectangular UTF-8 byte range!
		var seq byteSeq
		seq.n = n
		copy(seq.lo[:], a[:n])
		copy(seq.hi[:], z[:n])
		dst = append(dst, seq)
	}

	return dst
}

// isNullable checks if the start state can reach opMatch via epsilon transitions alone.
func (n *byteNFA) isNullable() bool {
	visited := make([]bool, len(n.insts))
	stack := []uint32{n.start}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if visited[id] {
			continue
		}
		visited[id] = true
		inst := n.insts[id]
		switch inst.op {
		case opMatch:
			return true
		case opSplit:
			stack = append(stack, inst.out, inst.out1)
		}
	}
	return false
}

// computeByteClasses partitions [0..255] into the minimum set of equivalence classes
// needed by all opByteRange instructions plus lineTerm.
func computeByteClasses(insts []nfaInst, lineTerm byte) ByteClasses {
	// boundary[b] = true means b is the LAST byte of its equivalence class.
	var boundary [256]bool
	boundary[255] = true

	// Isolate lineTerm into its own singleton equivalence class!
	boundary[lineTerm] = true
	if lineTerm > 0 {
		boundary[lineTerm-1] = true
	}

	for _, inst := range insts {
		if inst.op != opByteRange {
			continue
		}
		if inst.lo > 0 {
			boundary[inst.lo-1] = true
		}
		boundary[inst.hi] = true
	}

	var bc ByteClasses
	cls := 0
	for b := range 256 {
		bc.table[b] = uint8(cls)
		if boundary[b] {
			cls++
		}
	}
	bc.numClasses = cls
	bc.nlClass = bc.table[lineTerm]
	return bc
}
