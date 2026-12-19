package regexp

import (
	"bytes"
	"regexp/syntax"
	"slices"
	"unicode/utf8"

	"github.com/ironpark/ggrep/internal/simdsearch"
)

type strategy uint8

const (
	stratStdlib strategy = iota
	stratLiteral
	stratMultiLiteral
	stratFastConcat
	stratPrefilter
	stratLazyDFA
	stratLazyDFAFull
)

type prefilterKind uint8

const (
	prefNone prefilterKind = iota
	prefSingle
	prefMulti
	prefASCIISet
	prefNonASCII
)

type compiledPlan struct {
	strat strategy

	// stratLiteral
	lit   []byte
	litCI bool

	// stratMultiLiteral
	lits             [][]byte
	litsCI           bool
	hasPrefixOverlap bool

	// stratPrefilter
	prefKind     prefilterKind
	prefLit      []byte
	prefLits     [][]byte
	prefCI       bool
	prefASCIISet []byte
	prefIsPrefix bool

	// Pattern properties controlling safe fast-path boundaries
	canMatchNewline bool
	hasAnyAnchor    bool
	hasLeftContext  bool
	asciiOnly       bool
	hasUFFFD        bool
}

func analyzePattern(re *syntax.Regexp) compiledPlan {
	// Keep raw parsed AST for alternation branch ordering before Simplify()
	// reorders or factors branches.
	if hasReplacementChar(re) {
		return compiledPlan{strat: stratStdlib, hasUFFFD: true}
	}

	canNL := astCanMatchNewline(re)
	anyAnchor := astHasAnyAnchor(re)
	leftCtx := astHasLeftContext(re)
	asciiOnly := astIsASCIIOnly(re)

	base := compiledPlan{
		strat:           stratStdlib,
		canMatchNewline: canNL,
		hasAnyAnchor:    anyAnchor,
		hasLeftContext:  leftCtx,
		asciiOnly:       asciiOnly,
	}

	// 1. Pure single literal (no anchors)
	if !anyAnchor {
		if lit, ci, ok := extractExactLiteral(re); ok && len(lit) > 0 {
			base.strat = stratLiteral
			base.lit = lit
			base.litCI = ci
			return base
		}
	}

	// 2. Pure literal alternation in exact declaration order (no anchors)
	if !anyAnchor {
		if lits, ci, ok := extractOrderedAltLiterals(re, 64); ok && len(lits) >= 2 {
			base.strat = stratMultiLiteral
			base.lits = lits
			base.litsCI = ci
			base.hasPrefixOverlap = checkPrefixOverlap(lits, ci)
			return base
		}
	}

	simp := re.Simplify()

	// 3. Required literal / alternation / ASCII set / non-ASCII prefilter.
	// Only extract prefilters when every match must be non-empty and contain the prefilter.
	if lit, ci, isPrefix, ok := extractBestPrefilterLiteral(simp); ok && len(lit) > 0 {
		// Prefer multi-literal alternation over a weak 1-byte literal (e.g. `(TODO|FIXME):\s+`).
		if len(lit) == 1 {
			if altLits, altCI, altPrefix, okAlt := extractAltPrefilterLiterals(simp); okAlt && minByteLen(altLits) >= 2 {
				base.strat = stratPrefilter
				base.prefKind = prefMulti
				base.prefLits = altLits
				base.prefCI = altCI
				base.prefIsPrefix = altPrefix
				return base
			}
			// A common 1-byte literal (e.g. ' ', 'e', 'a', ':') hits almost every line and
			// triggers stdlib regex repeatedly; Lazy DFA is 15-20x faster for single-line patterns.
			if !canNL && !anyAnchor && simdsearch.ByteFreqRank(lit[0]) >= 180 {
				base.strat = stratLazyDFA
				return base
			}
		}
		base.strat = stratPrefilter
		base.prefKind = prefSingle
		base.prefLit = lit
		base.prefCI = ci
		base.prefIsPrefix = isPrefix
		return base
	}

	if altLits, altCI, altPrefix, ok := extractAltPrefilterLiterals(simp); ok && len(altLits) >= 2 && len(altLits) <= 64 {
		base.strat = stratPrefilter
		base.prefKind = prefMulti
		base.prefLits = altLits
		base.prefCI = altCI
		base.prefIsPrefix = altPrefix
		return base
	}

	if chars, ok := extractLeadingASCIISet(simp); ok && len(chars) > 0 && len(chars) <= 20 {
		base.strat = stratPrefilter
		base.prefKind = prefASCIISet
		base.prefASCIISet = chars
		base.prefIsPrefix = true
		return base
	}

	if astRequiresNonASCII(simp) {
		base.strat = stratPrefilter
		base.prefKind = prefNonASCII
		base.prefIsPrefix = false
		return base
	}

	// 4. Literal-free unanchored pattern -> candidate for Byte-Level Lazy DFA
	// Single-line uses line-oriented LazyDFA; multiline (e.g. \s+) uses full-buffer CompileFull.
	if !anyAnchor {
		if !canNL {
			base.strat = stratLazyDFA
		} else {
			base.strat = stratLazyDFAFull
		}
		return base
	}

	return base
}

func isSpecialASCIIFold(r rune) bool {
	return r == 'k' || r == 'K' || r == 's' || r == 'S'
}

func hasSpecialASCIIFold(rs []rune) bool {
	for _, r := range rs {
		if isSpecialASCIIFold(r) {
			return true
		}
	}
	return false
}

func runesToASCII(rs []rune) ([]byte, bool) {
	out := make([]byte, 0, len(rs))
	for _, r := range rs {
		if r >= 128 {
			return nil, false
		}
		out = append(out, byte(r))
	}
	return out, true
}

func runesToUTF8(rs []rune) []byte {
	var tmp [utf8.UTFMax]byte
	out := make([]byte, 0, len(rs))
	for _, r := range rs {
		n := utf8.EncodeRune(tmp[:], r)
		out = append(out, tmp[:n]...)
	}
	return out
}

func hasASCIILetter(b []byte) bool {
	for _, c := range b {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

func isASCIIBytes(b []byte) bool {
	for _, c := range b {
		if c >= 128 {
			return false
		}
	}
	return true
}

func minByteLen(lits [][]byte) int {
	if len(lits) == 0 {
		return 0
	}
	m := len(lits[0])
	for _, b := range lits[1:] {
		if len(b) < m {
			m = len(b)
		}
	}
	return m
}

// hasReplacementChar reports whether re mentions U+FFFD (which Go regexp matches
// against any invalid UTF-8 byte sequence).
func hasReplacementChar(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpLiteral:
		return slices.Contains(re.Rune, utf8.RuneError)
	case syntax.OpCharClass:
		for i := 0; i < len(re.Rune); i += 2 {
			if re.Rune[i] <= utf8.RuneError && utf8.RuneError <= re.Rune[i+1] {
				return true
			}
		}
		return false
	default:
		for _, sub := range re.Sub {
			if hasReplacementChar(sub) {
				return true
			}
		}
		return false
	}
}

func astCanMatchNewline(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpAnyChar:
		return true
	case syntax.OpLiteral:
		return slices.Contains(re.Rune, '\n')
	case syntax.OpCharClass:
		for i := 0; i < len(re.Rune); i += 2 {
			if re.Rune[i] <= '\n' && '\n' <= re.Rune[i+1] {
				return true
			}
		}
		return false
	default:
		for _, sub := range re.Sub {
			if astCanMatchNewline(sub) {
				return true
			}
		}
		return false
	}
}

func astHasAnyAnchor(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return true
	default:
		for _, sub := range re.Sub {
			if astHasAnyAnchor(sub) {
				return true
			}
		}
		return false
	}
}

func astHasLeftContext(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginLine, syntax.OpBeginText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return true
	default:
		for _, sub := range re.Sub {
			if astHasLeftContext(sub) {
				return true
			}
		}
		return false
	}
}

func astIsASCIIOnly(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return false
	case syntax.OpLiteral:
		ci := (re.Flags & syntax.FoldCase) != 0
		for _, r := range re.Rune {
			if r >= 128 || (ci && isSpecialASCIIFold(r)) {
				return false
			}
		}
		return true
	case syntax.OpCharClass:
		for i := 0; i < len(re.Rune); i += 2 {
			if re.Rune[i] >= 128 || re.Rune[i+1] >= 128 {
				return false
			}
		}
		return true
	default:
		for _, sub := range re.Sub {
			if !astIsASCIIOnly(sub) {
				return false
			}
		}
		return true
	}
}

func extractExactLiteral(re *syntax.Regexp) ([]byte, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return nil, false, false
		}
		ci := (re.Flags & syntax.FoldCase) != 0
		if ci {
			b, ok := runesToASCII(re.Rune)
			if !ok || hasSpecialASCIIFold(re.Rune) {
				return nil, false, false
			}
			return b, true, true
		}
		return runesToUTF8(re.Rune), false, true

	case syntax.OpConcat:
		var out []byte
		firstCI := false
		for idx, sub := range re.Sub {
			b, ci, ok := extractExactLiteral(sub)
			if !ok {
				return nil, false, false
			}
			if idx == 0 {
				firstCI = ci
			} else if ci != firstCI {
				if !hasASCIILetter(b) {
					// ok
				} else if !hasASCIILetter(out) {
					firstCI = ci
				} else {
					return nil, false, false
				}
			}
			out = append(out, b...)
		}
		if len(out) == 0 {
			return nil, false, false
		}
		return out, firstCI, true
	}
	return nil, false, false
}

// extractOrderedAltLiterals extracts a pure literal alternation preserving exact
// Perl leftmost-first branch order (never expanding factored branches that could reorder).
func extractOrderedAltLiterals(re *syntax.Regexp, maxCount int) ([][]byte, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op != syntax.OpAlternate || len(re.Sub) < 2 || len(re.Sub) > maxCount {
		return nil, false, false
	}
	out := make([][]byte, 0, len(re.Sub))
	anyCI := false
	allCI := true
	for _, sub := range re.Sub {
		b, ci, ok := extractExactLiteral(sub)
		if !ok || len(b) == 0 {
			return nil, false, false
		}
		if ci {
			anyCI = true
		} else if hasASCIILetter(b) {
			allCI = false
		}
		out = append(out, b)
	}
	if anyCI && !allCI {
		return nil, false, false
	}
	if anyCI {
		for _, b := range out {
			if !isASCIIBytes(b) {
				return nil, false, false
			}
		}
	}
	return out, anyCI, true
}

func checkPrefixOverlap(lits [][]byte, ci bool) bool {
	norm := make([][]byte, len(lits))
	for i, b := range lits {
		if ci {
			norm[i] = bytes.ToLower(b)
		} else {
			norm[i] = b
		}
	}
	for i := range norm {
		for j := range norm {
			if i != j && bytes.HasPrefix(norm[j], norm[i]) {
				return true
			}
		}
	}
	return false
}

func scoreLiteral(lit []byte, ci bool) int {
	if len(lit) == 0 {
		return -1
	}
	minFreq := 256
	for _, b := range lit {
		f := simdsearch.ByteFreqRank(b)
		if ci && ((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')) {
			f += 40
		}
		if f < minFreq {
			minFreq = f
		}
	}
	return (260 - minFreq) + min(len(lit), 16)*25
}

// extractBestPrefilterLiteral returns (lit, ci, isPrefix, ok) where every match of re
// must contain lit, and if isPrefix is true every match must start with lit.
func extractBestPrefilterLiteral(re *syntax.Regexp) ([]byte, bool, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		if b, ci, ok := extractExactLiteral(re); ok && len(b) > 0 {
			return b, ci, true, true
		}
		if (re.Flags & syntax.FoldCase) != 0 {
			var best []byte
			bestScore := -1
			bestStart := -1
			var cur []byte
			curStart := 0
			flush := func() {
				if len(cur) > 0 {
					if sc := scoreLiteral(cur, true); sc > bestScore {
						bestScore = sc
						best = append([]byte(nil), cur...)
						bestStart = curStart
					}
					cur = cur[:0]
				}
			}
			for i, r := range re.Rune {
				if r < 128 && !isSpecialASCIIFold(r) {
					if len(cur) == 0 {
						curStart = i
					}
					cur = append(cur, byte(r))
				} else {
					flush()
				}
			}
			flush()
			if len(best) > 0 {
				return best, true, bestStart == 0, true
			}
		}
		return nil, false, false, false

	case syntax.OpPlus:
		if len(re.Sub) == 1 {
			return extractBestPrefilterLiteral(re.Sub[0])
		}
		return nil, false, false, false

	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return extractBestPrefilterLiteral(re.Sub[0])
		}
		return nil, false, false, false

	case syntax.OpConcat:
		var bestLit []byte
		bestCI := false
		bestIsPrefix := false
		bestScore := -1

		var curRun []byte
		curCI := false
		curAtStart := true
		atStart := true
		flushRun := func() {
			if len(curRun) > 0 {
				sc := scoreLiteral(curRun, curCI)
				if curAtStart {
					sc += 15 // mild preference for prefix literals
				}
				if sc > bestScore {
					bestScore = sc
					bestLit = append([]byte(nil), curRun...)
					bestCI = curCI
					bestIsPrefix = curAtStart
				}
				curRun = curRun[:0]
			}
		}

		for _, sub := range re.Sub {
			switch sub.Op {
			case syntax.OpBeginLine, syntax.OpBeginText, syntax.OpEndLine, syntax.OpEndText,
				syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpEmptyMatch:
				continue
			}
			if b, ci, ok := extractExactLiteral(sub); ok && len(b) > 0 {
				if len(curRun) == 0 {
					curRun = append(curRun, b...)
					curCI = ci
					curAtStart = atStart
				} else if ci == curCI || !hasASCIILetter(b) {
					curRun = append(curRun, b...)
				} else if !hasASCIILetter(curRun) {
					curRun = append(curRun, b...)
					curCI = ci
				} else {
					flushRun()
					curRun = append(curRun, b...)
					curCI = ci
					curAtStart = false
				}
				atStart = false
				continue
			}
			flushRun()
			if b, ci, subPrefix, ok := extractBestPrefilterLiteral(sub); ok && len(b) > 0 {
				sc := scoreLiteral(b, ci)
				isPref := atStart && subPrefix
				if isPref {
					sc += 15
				}
				if sc > bestScore {
					bestScore = sc
					bestLit = b
					bestCI = ci
					bestIsPrefix = isPref
				}
			}
			atStart = false
		}
		flushRun()
		if bestScore >= 0 {
			return bestLit, bestCI, bestIsPrefix, true
		}
		return nil, false, false, false
	}
	return nil, false, false, false
}

func extractAltPrefilterLiterals(re *syntax.Regexp) ([][]byte, bool, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op == syntax.OpConcat {
		atStart := true
		for _, sub := range re.Sub {
			switch sub.Op {
			case syntax.OpBeginLine, syntax.OpBeginText, syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpEmptyMatch:
				continue
			}
			if lits, ci, isPref, ok := extractAltPrefilterLiterals(sub); ok {
				return lits, ci, atStart && isPref, true
			}
			atStart = false
		}
		return nil, false, false, false
	}
	if re.Op != syntax.OpAlternate || len(re.Sub) < 2 || len(re.Sub) > 64 {
		return nil, false, false, false
	}
	var lits [][]byte
	anyCI := false
	allPrefix := true
	for _, sub := range re.Sub {
		b, ci, isPref, ok := extractBestPrefilterLiteral(sub)
		if !ok || len(b) == 0 {
			return nil, false, false, false
		}
		if !isPref {
			allPrefix = false
		}
		if ci {
			if !isASCIIBytes(b) {
				return nil, false, false, false
			}
			anyCI = true
		}
		lits = append(lits, b)
	}
	if anyCI {
		for _, b := range lits {
			if !isASCIIBytes(b) {
				return nil, false, false, false
			}
		}
	}
	return lits, anyCI, allPrefix, true
}

func extractLeadingASCIISet(re *syntax.Regexp) ([]byte, bool) {
	var seen [128]bool
	if !collectLeadingASCII(re, &seen) {
		return nil, false
	}
	var out []byte
	for b := range 128 {
		if seen[b] {
			out = append(out, byte(b))
		}
	}
	if len(out) == 0 || len(out) > 64 {
		return nil, false
	}
	return out, true
}

func collectLeadingASCII(re *syntax.Regexp, seen *[128]bool) bool {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 || re.Rune[0] >= 128 {
			return false
		}
		r := re.Rune[0]
		if (re.Flags & syntax.FoldCase) != 0 {
			if isSpecialASCIIFold(r) {
				return false
			}
			if r >= 'a' && r <= 'z' {
				seen[byte(r&^0x20)] = true
			} else if r >= 'A' && r <= 'Z' {
				seen[byte(r|0x20)] = true
			}
		}
		seen[byte(r)] = true
		return true

	case syntax.OpCharClass:
		if len(re.Rune) == 0 {
			return false
		}
		for i := 0; i < len(re.Rune); i += 2 {
			lo, hi := re.Rune[i], re.Rune[i+1]
			if lo >= 128 || hi >= 128 {
				return false
			}
			for r := lo; r <= hi; r++ {
				seen[byte(r)] = true
			}
		}
		return true

	case syntax.OpPlus:
		return len(re.Sub) == 1 && collectLeadingASCII(re.Sub[0], seen)
	case syntax.OpRepeat:
		return re.Min >= 1 && len(re.Sub) == 1 && collectLeadingASCII(re.Sub[0], seen)
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			switch sub.Op {
			case syntax.OpBeginLine, syntax.OpBeginText, syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpEmptyMatch:
				continue
			}
			return collectLeadingASCII(sub, seen)
		}
		return false
	case syntax.OpAlternate:
		for _, sub := range re.Sub {
			if !collectLeadingASCII(sub, seen) {
				return false
			}
		}
		return len(re.Sub) > 0
	}
	return false
}

func astRequiresNonASCII(re *syntax.Regexp) bool {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		for _, r := range re.Rune {
			if r >= 128 {
				return true
			}
		}
		return false
	case syntax.OpCharClass:
		if len(re.Rune) == 0 {
			return false
		}
		for i := 0; i < len(re.Rune); i += 2 {
			if re.Rune[i] < 128 {
				return false
			}
		}
		return true
	case syntax.OpPlus:
		return len(re.Sub) == 1 && astRequiresNonASCII(re.Sub[0])
	case syntax.OpRepeat:
		return re.Min >= 1 && len(re.Sub) == 1 && astRequiresNonASCII(re.Sub[0])
	case syntax.OpConcat:
		return slices.ContainsFunc(re.Sub, astRequiresNonASCII)
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return false
		}
		for _, sub := range re.Sub {
			if !astRequiresNonASCII(sub) {
				return false
			}
		}
		return true
	}
	return false
}
