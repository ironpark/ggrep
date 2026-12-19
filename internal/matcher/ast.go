package matcher

import (
	"regexp/syntax"
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/ironpark/ggrep/internal/simdsearch"
)

type prefilterKind int

const (
	prefilterNone prefilterKind = iota
	prefilterSingle
	prefilterMulti
	prefilterASCIISet
	prefilterNonASCII
)

type astAnalysis struct {
	// Pure exact literal(s) (no regex needed if true)
	isPureLiteral   bool
	exactLiterals   [][]byte
	exactFoldCI     bool
	unicodeFoldLits []string // non-empty when pure Unicode case-folded literal(s)

	// Otherwise, SIMD prefilter extracted from AST
	prefKind     prefilterKind
	prefLiteral  []byte
	prefLiterals [][]byte
	prefFoldCI   bool
	prefASCIISet []byte
}

func isASCIIBytes(b []byte) bool {
	for _, c := range b {
		if c >= 128 {
			return false
		}
	}
	return true
}

func runesToASCIIBytes(rs []rune) ([]byte, bool) {
	out := make([]byte, 0, len(rs))
	for _, r := range rs {
		if r >= 128 {
			return nil, false
		}
		out = append(out, byte(r))
	}
	return out, true
}

func runesToUTF8Bytes(rs []rune) []byte {
	var buf [utf8.UTFMax]byte
	out := make([]byte, 0, len(rs))
	for _, r := range rs {
		n := utf8.EncodeRune(buf[:], r)
		out = append(out, buf[:n]...)
	}
	return out
}

// analyzeRegex inspects a parsed regexp/syntax AST to determine whether the pattern
// can bypass Go's regexp engine entirely or use a SIMD prefilter.
func analyzeRegex(re *syntax.Regexp) astAnalysis {
	re = re.Simplify()

	// Unwrap top-level capture group(s)
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}

	// 1. Check for pure single literal
	if lit, ci, ok := extractPureLiteral(re); ok && len(lit) > 0 {
		return astAnalysis{
			isPureLiteral: true,
			exactLiterals: [][]byte{lit},
			exactFoldCI:   ci,
		}
	}

	// 2. Check for pure alternation of literals (e.g. foo|bar|baz)
	if lits, ci, ok := extractPureAltLiterals(re); ok && len(lits) > 0 {
		return astAnalysis{
			isPureLiteral: true,
			exactLiterals: lits,
			exactFoldCI:   ci,
		}
	}

	// 2b. Check for pure Unicode case-folded literal or alternation of literals (e.g. -i 'Шерлок Холмс|Джон Уотсон')
	if uLits, ok := extractPureUnicodeFoldLiterals(re); ok && len(uLits) > 0 && len(uLits) <= 16 {
		// For a single ASCII-canonicalized literal (which only bypassed step 1 due to
		// 'k'/'s' folding to U+212A/U+017F), prefer a 36 GB/s MemmemCaseFold prefilter
		// on a strong non-k/s ASCII substring (e.g. "herloc" in "Sherlock Holmes")
		// over slower 3-byte Teddy when available.
		if len(uLits) == 1 && isASCIIString(uLits[0]) {
			if bestLit, bestCI, hasLit := extractBestRequiredLiteral(re); hasLit && len(bestLit) >= 3 {
				return astAnalysis{
					prefKind:    prefilterSingle,
					prefLiteral: bestLit,
					prefFoldCI:  bestCI,
				}
			}
		}
		return astAnalysis{
			isPureLiteral:   true,
			unicodeFoldLits: uLits,
		}
	}

	// 3 & 4. Compare best single required literal vs alternation required literals.
	// Prefer Teddy alternation over a weak 1-byte single literal (e.g. `(TODO|FIXME|HACK):\s+`
	// where `:` is common while TODO/FIXME/HACK are 4-5 byte rare prefixes).
	bestLit, bestLitCI, hasLit := extractBestRequiredLiteral(re)
	altLits, altCI, hasAlt := extractAltRequiredLiterals(re)

	if hasLit && hasAlt && len(bestLit) == 1 && minSliceLen(altLits) >= 2 {
		return astAnalysis{
			prefKind:     prefilterMulti,
			prefLiterals: altLits,
			prefFoldCI:   altCI,
		}
	}
	if hasLit && len(bestLit) > 0 {
		return astAnalysis{
			prefKind:    prefilterSingle,
			prefLiteral: bestLit,
			prefFoldCI:  bestLitCI,
		}
	}
	if hasAlt && len(altLits) >= 2 && len(altLits) <= 64 {
		return astAnalysis{
			prefKind:     prefilterMulti,
			prefLiterals: altLits,
			prefFoldCI:   altCI,
		}
	}

	// 5. Extract selective ASCII leading byte class (e.g. [0-9]{4}, [0-9A-Fa-f]{8}).
	// Larger classes (like ASCII \w = 63 chars) fire on almost every line, so Lazy DFA is far faster.
	if chars, ok := extractLeadingASCIISet(re); ok && len(chars) > 0 && len(chars) <= 20 {
		return astAnalysis{
			prefKind:     prefilterASCIISet,
			prefASCIISet: chars,
		}
	}

	// 6. Expand Unicode case-folded literal(s) into exact UTF-8 Teddy prefixes (e.g. -i 'Шерлок Холмс')
	if lits, ok := extractUnicodeFoldPrefixes(re, 32); ok && len(lits) >= 2 && len(lits) <= 64 {
		return astAnalysis{
			prefKind:     prefilterMulti,
			prefLiterals: lits,
			prefFoldCI:   false, // already exact UTF-8 byte sequences!
		}
	}

	// 7. Check if every possible match MUST contain a non-ASCII UTF-8 byte (e.g. \p{Greek})
	if requiresNonASCII(re) {
		return astAnalysis{
			prefKind: prefilterNonASCII,
		}
	}

	return astAnalysis{prefKind: prefilterNone}
}

// extractPureLiteral returns (bytes, caseInsensitive, true) if re matches ONLY a literal string.
// For case-insensitive literals, requires pure ASCII so ASCII case folding is exact.
func extractPureLiteral(re *syntax.Regexp) ([]byte, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		ci := (re.Flags & syntax.FoldCase) != 0
		if ci {
			b, ok := runesToASCIIBytes(re.Rune)
			if !ok {
				return nil, false, false
			}
			// ASCII 'k'/'K' folds to U+212A (Kelvin sign 'K') and 's'/'S' folds to U+017F
			// (long s 'ſ') under Unicode SimpleFold. Because regexp/syntax canonicalizes
			// U+212A -> 'K' and U+017F -> 'S', treating folded literals containing 'k'/'s'
			// as ASCII-only misses both `ggrep -i 'ſtart'` and `ggrep -i 'start'` on `ſtart`.
			if hasSpecialASCIIFoldRune(re.Rune) {
				return nil, false, false
			}
			return b, true, true
		}
		return runesToUTF8Bytes(re.Rune), false, true

	case syntax.OpConcat:
		var out []byte
		firstCI := false
		for idx, sub := range re.Sub {
			b, ci, ok := extractPureLiteral(sub)
			if !ok {
				return nil, false, false
			}
			if idx == 0 {
				firstCI = ci
			} else if ci != firstCI {
				// Mixed case-sensitivity within concat: cannot represent with single flag
				// unless the non-matching side has no ASCII letters.
				if !hasASCIILetter(b) {
					// safe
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

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}

// isSpecialASCIIFoldRune reports whether r is an ASCII letter whose Unicode SimpleFold
// orbit contains a non-ASCII rune: 'K'/'k' <-> U+212A ('K') and 'S'/'s' <-> U+017F ('ſ').
func isSpecialASCIIFoldRune(r rune) bool {
	return r == 'k' || r == 'K' || r == 's' || r == 'S'
}

func hasSpecialASCIIFoldRune(rs []rune) bool {
	for _, r := range rs {
		if isSpecialASCIIFoldRune(r) {
			return true
		}
	}
	return false
}

func hasSpecialASCIIFoldByte(b []byte) bool {
	for _, c := range b {
		if c == 'k' || c == 'K' || c == 's' || c == 'S' {
			return true
		}
	}
	return false
}

func hasASCIILetter(b []byte) bool {
	for _, c := range b {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

func minSliceLen(lits [][]byte) int {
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

// expandFiniteLiterals expands a regex AST that matches a small finite set of literal strings
// (including Go syntax.Parse's factored OpAlternate / OpConcat / small OpCharClass forms like `ba[rz]`).
// Returns up to maxCount expanded literals, caseInsensitive flag, and ok.
func expandFiniteLiterals(re *syntax.Regexp, maxCount int) ([][]byte, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		b, ci, ok := extractPureLiteral(re)
		if !ok || len(b) == 0 {
			return nil, false, false
		}
		return [][]byte{b}, ci, true

	case syntax.OpCharClass:
		// Expand small single-byte character classes (e.g. [rz] from factored bar|baz)
		total := 0
		for i := 0; i < len(re.Rune); i += 2 {
			lo, hi := re.Rune[i], re.Rune[i+1]
			if lo >= 128 || hi >= 128 {
				return nil, false, false
			}
			total += int(hi-lo) + 1
			if total > maxCount {
				return nil, false, false
			}
		}
		if total == 0 {
			return nil, false, false
		}
		out := make([][]byte, 0, total)
		for i := 0; i < len(re.Rune); i += 2 {
			for r := re.Rune[i]; r <= re.Rune[i+1]; r++ {
				out = append(out, []byte{byte(r)})
			}
		}
		return out, false, true

	case syntax.OpConcat:
		acc := [][]byte{{}}
		anyCI := false
		for _, sub := range re.Sub {
			parts, ci, ok := expandFiniteLiterals(sub, maxCount)
			if !ok {
				return nil, false, false
			}
			if len(acc)*len(parts) > maxCount {
				return nil, false, false
			}
			if ci {
				anyCI = true
			}
			next := make([][]byte, 0, len(acc)*len(parts))
			for _, a := range acc {
				for _, p := range parts {
					comb := make([]byte, len(a)+len(p))
					copy(comb, a)
					copy(comb[len(a):], p)
					next = append(next, comb)
				}
			}
			acc = next
		}
		if len(acc) == 0 || len(acc[0]) == 0 {
			return nil, false, false
		}
		if anyCI {
			for _, b := range acc {
				if !isASCIIBytes(b) {
					return nil, false, false
				}
			}
		}
		return acc, anyCI, true

	case syntax.OpAlternate:
		var out [][]byte
		anyCI := false
		allCI := true
		for _, sub := range re.Sub {
			parts, ci, ok := expandFiniteLiterals(sub, maxCount-len(out))
			if !ok {
				return nil, false, false
			}
			if len(out)+len(parts) > maxCount {
				return nil, false, false
			}
			if ci {
				anyCI = true
			} else {
				if slices.ContainsFunc(parts, hasASCIILetter) {
					allCI = false
				}
			}
			out = append(out, parts...)
		}
		if len(out) < 2 {
			return nil, false, false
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
	return nil, false, false
}

func extractPureAltLiterals(re *syntax.Regexp) ([][]byte, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op != syntax.OpAlternate && re.Op != syntax.OpConcat {
		return nil, false, false
	}
	lits, ci, ok := expandFiniteLiterals(re, 64)
	if !ok || len(lits) < 2 {
		return nil, false, false
	}
	return lits, ci, true
}

// scoreLiteral rates a candidate prefilter literal (higher is better = longer & rarer).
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
	// Favor longer literals (up to 16 bytes) and rarer bytes.
	l := min(len(lit), 16)
	return (260 - minFreq) + l*25
}

// extractBestRequiredLiteral finds the highest-scoring literal that MUST appear in every match of re.
func extractBestRequiredLiteral(re *syntax.Regexp) ([]byte, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		if b, ci, ok := extractPureLiteral(re); ok && len(b) > 0 {
			return b, ci, true
		}
		// For case-folded literals that contain 'k'/'s' (which also fold to U+212A/U+017F)
		// or mixed ASCII/non-ASCII runes, extract the highest-scoring contiguous ASCII
		// run that has no non-ASCII fold equivalents (e.g. "herloc" from "Sherlock Holmes",
		// "tart" from "ſtart", "elvin" from "Kelvin").
		if (re.Flags & syntax.FoldCase) != 0 {
			var best []byte
			bestScore := -1
			var cur []byte
			flush := func() {
				if len(cur) > 0 {
					if sc := scoreLiteral(cur, true); sc > bestScore {
						bestScore = sc
						best = append([]byte(nil), cur...)
					}
					cur = cur[:0]
				}
			}
			for _, r := range re.Rune {
				if r < 128 && !isSpecialASCIIFoldRune(r) {
					cur = append(cur, byte(r))
				} else {
					flush()
				}
			}
			flush()
			if len(best) > 0 {
				return best, true, true
			}
		}
		return nil, false, false

	case syntax.OpPlus:
		// x+ requires at least one x
		if len(re.Sub) == 1 {
			return extractBestRequiredLiteral(re.Sub[0])
		}
		return nil, false, false

	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return extractBestRequiredLiteral(re.Sub[0])
		}
		return nil, false, false

	case syntax.OpConcat:
		// First merge adjacent pure literals into maximal contiguous literal runs,
		// and also inspect sub-expressions recursively.
		var bestLit []byte
		bestCI := false
		bestScore := -1

		var curRun []byte
		curCI := false
		flushRun := func() {
			if len(curRun) > 0 {
				sc := scoreLiteral(curRun, curCI)
				if sc > bestScore {
					bestScore = sc
					bestLit = append([]byte(nil), curRun...)
					bestCI = curCI
				}
				curRun = curRun[:0]
			}
		}

		for _, sub := range re.Sub {
			if b, ci, ok := extractPureLiteral(sub); ok && len(b) > 0 {
				if len(curRun) == 0 {
					curRun = append(curRun, b...)
					curCI = ci
				} else if ci == curCI || !hasASCIILetter(b) {
					curRun = append(curRun, b...)
				} else if !hasASCIILetter(curRun) {
					curRun = append(curRun, b...)
					curCI = ci
				} else {
					flushRun()
					curRun = append(curRun, b...)
					curCI = ci
				}
				continue
			}
			flushRun()
			if b, ci, ok := extractBestRequiredLiteral(sub); ok && len(b) > 0 {
				sc := scoreLiteral(b, ci)
				if sc > bestScore {
					bestScore = sc
					bestLit = b
					bestCI = ci
				}
			}
		}
		flushRun()
		if bestScore >= 0 {
			return bestLit, bestCI, true
		}
		return nil, false, false
	}
	return nil, false, false
}

// extractAltRequiredLiterals extracts one required literal per branch of a top-level Alternate
// (or an Alternate inside a Concat when no single required literal was found).
func extractAltRequiredLiterals(re *syntax.Regexp) ([][]byte, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op == syntax.OpConcat {
		// Look for an Alternate child with required literals.
		for _, sub := range re.Sub {
			if lits, ci, ok := extractAltRequiredLiterals(sub); ok {
				return lits, ci, true
			}
		}
		return nil, false, false
	}
	if re.Op != syntax.OpAlternate || len(re.Sub) < 2 || len(re.Sub) > 64 {
		return nil, false, false
	}
	var lits [][]byte
	anyCI := false
	for _, sub := range re.Sub {
		b, ci, ok := extractBestRequiredLiteral(sub)
		if !ok || len(b) == 0 {
			return nil, false, false
		}
		if ci {
			if !isASCIIBytes(b) {
				return nil, false, false
			}
			anyCI = true
		}
		lits = append(lits, b)
	}
	// If any branch is case-insensitive, fold all branches as ASCII case-insensitive for prefiltering
	// (a prefilter is allowed to have false positives, which the regex verifier rejects!).
	if anyCI {
		for _, b := range lits {
			if !isASCIIBytes(b) {
				return nil, false, false
			}
		}
	}
	return lits, anyCI, true
}

// extractLeadingASCIISet extracts the exact set of possible first ASCII bytes of any match of re,
// returning false if any non-ASCII byte could start a match or if the set is empty/unbounded.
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
		if len(re.Rune) == 0 {
			return false
		}
		r := re.Rune[0]
		if r >= 128 {
			return false
		}
		seen[byte(r)] = true
		if (re.Flags & syntax.FoldCase) != 0 {
			if isSpecialASCIIFoldRune(r) {
				return false
			}
			if r >= 'a' && r <= 'z' {
				seen[byte(r&^0x20)] = true
			} else if r >= 'A' && r <= 'Z' {
				seen[byte(r|0x20)] = true
			}
		}
		return true

	case syntax.OpCharClass:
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
		if len(re.Sub) == 1 {
			return collectLeadingASCII(re.Sub[0], seen)
		}
		return false

	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return collectLeadingASCII(re.Sub[0], seen)
		}
		return false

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
		return true
	}
	return false
}

func extractPureUnicodeFoldLiterals(re *syntax.Regexp) ([]string, bool) {
	return expandUnicodeFoldLiterals(re, 16)
}

func expandUnicodeFoldLiterals(re *syntax.Regexp, maxCount int) ([]string, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return nil, false
		}
		if (re.Flags & syntax.FoldCase) == 0 {
			// Still allow non-folded punctuation/spaces inside a folded concat
			if slices.ContainsFunc(re.Rune, unicode.IsLetter) {
				return nil, false
			}
		}
		return []string{string(re.Rune)}, true

	case syntax.OpConcat:
		acc := []string{""}
		for _, sub := range re.Sub {
			parts, ok := expandUnicodeFoldLiterals(sub, maxCount)
			if !ok {
				return nil, false
			}
			if len(acc)*len(parts) > maxCount {
				return nil, false
			}
			next := make([]string, 0, len(acc)*len(parts))
			for _, a := range acc {
				for _, p := range parts {
					next = append(next, a+p)
				}
			}
			acc = next
		}
		if len(acc) == 0 || len(acc[0]) == 0 {
			return nil, false
		}
		return acc, true

	case syntax.OpAlternate:
		if len(re.Sub) < 2 || len(re.Sub) > maxCount {
			return nil, false
		}
		var out []string
		for _, sub := range re.Sub {
			parts, ok := expandUnicodeFoldLiterals(sub, maxCount-len(out))
			if !ok {
				return nil, false
			}
			if len(out)+len(parts) > maxCount {
				return nil, false
			}
			out = append(out, parts...)
		}
		return out, len(out) > 0
	}
	return nil, false
}

// runeCaseFoldings returns all distinct runes equivalent to r under Unicode simple case folding.
func runeCaseFoldings(r rune) []rune {
	out := []rune{r}
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		out = append(out, f)
		if len(out) >= 6 {
			break
		}
	}
	return out
}

// extractUnicodeFoldPrefixes expands case-folded Unicode literal(s) (like `-i 'Шерлок Холмс'`
// or `-i 'Шерлок Холмс|Джон Уотсон|...'`) into exact UTF-8 byte prefixes for SIMD Teddy prefiltering.
func extractUnicodeFoldPrefixes(re *syntax.Regexp, maxTotal int) ([][]byte, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return nil, false
		}
		if (re.Flags & syntax.FoldCase) == 0 {
			return [][]byte{runesToUTF8Bytes(re.Rune)}, true
		}
		// Expand as many leading runes as fit within maxTotal combinations.
		// Even 2 Cyrillic runes (4 UTF-8 bytes) = 4 combinations -> 3-byte Teddy!
		acc := [][]byte{{}}
		var tmp [utf8.UTFMax]byte
		for _, r := range re.Rune {
			folds := runeCaseFoldings(r)
			if len(acc)*len(folds) > maxTotal {
				break
			}
			next := make([][]byte, 0, len(acc)*len(folds))
			for _, prefix := range acc {
				for _, fr := range folds {
					n := utf8.EncodeRune(tmp[:], fr)
					comb := make([]byte, len(prefix)+n)
					copy(comb, prefix)
					copy(comb[len(prefix):], tmp[:n])
					next = append(next, comb)
				}
			}
			acc = next
			if len(acc[0]) >= 4 {
				break // 4+ UTF-8 bytes is plenty for 3-byte SIMD Teddy!
			}
		}
		if len(acc) == 0 || len(acc[0]) == 0 {
			return nil, false
		}
		return acc, true

	case syntax.OpConcat:
		// Look for a case-folded literal child (preferring longest rune run)
		var best [][]byte
		for _, sub := range re.Sub {
			if lits, ok := extractUnicodeFoldPrefixes(sub, maxTotal); ok && len(lits) > 0 {
				if len(best) == 0 || len(lits[0]) > len(best[0]) {
					best = lits
				}
			}
		}
		if len(best) > 0 {
			return best, true
		}
		return nil, false

	case syntax.OpAlternate:
		if len(re.Sub) < 2 || len(re.Sub) > 16 {
			return nil, false
		}
		perBranch := max(maxTotal/len(re.Sub), 2)
		var out [][]byte
		for _, sub := range re.Sub {
			lits, ok := extractUnicodeFoldPrefixes(sub, perBranch)
			if !ok || len(lits) == 0 {
				return nil, false
			}
			out = append(out, lits...)
			if len(out) > 64 {
				return nil, false
			}
		}
		return out, len(out) >= 2
	}
	return nil, false
}

// requiresNonASCII returns true if every possible match of re MUST start with (or contain) a rune >= 128.
func requiresNonASCII(re *syntax.Regexp) bool {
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
		return len(re.Sub) == 1 && requiresNonASCII(re.Sub[0])
	case syntax.OpRepeat:
		return re.Min >= 1 && len(re.Sub) == 1 && requiresNonASCII(re.Sub[0])
	case syntax.OpConcat:
		return slices.ContainsFunc(re.Sub, requiresNonASCII)
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return false
		}
		for _, sub := range re.Sub {
			if !requiresNonASCII(sub) {
				return false
			}
		}
		return true
	}
	return false
}
