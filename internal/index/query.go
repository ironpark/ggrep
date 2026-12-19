package index

import (
	"regexp/syntax"
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/ironpark/ggrep/internal/matcher"
)

type queryOp uint8

const (
	qAll queryOp = iota
	qNone
	qTri
	qAnd
	qOr
)

const (
	maxCharClassExpand    = 16
	maxWindowFoldExpand   = 16
	earlyStopCandCount    = 32
	selectivityCutoffPct  = 40
)

// Query is a compiled boolean trigram prefilter query derived from a matcher's
// normalized AST or fixed-string plan.
type Query struct {
	op                 queryOp
	tri                uint32
	subs               []*Query
	NeedsSpecialFoldKS bool
	RequiredGrams4     []uint32 // optional guaranteed ASCII-folded 4-grams for Bloom post-pruning
}

var (
	queryAll  = &Query{op: qAll}
	queryNone = &Query{op: qNone}
)

// CanPrune reports whether this query can narrow candidate files below the full file set.
func (q *Query) CanPrune() bool {
	return q != nil && q.op != qAll
}

// CompileMatcherQuery compiles a trigram prefilter Query directly from a compiled Matcher
// (sharing its smart-case, (?-u)/(?u), and \w normalization without re-parsing).
func CompileMatcherQuery(m *matcher.Matcher) *Query {
	if m == nil {
		return queryAll
	}
	cfg := m.Config()
	if cfg.FixedStrings {
		q := compileFixedStringsQuery(cfg.Patterns, cfg.IgnoreCase, cfg.NoUnicode)
		if len(cfg.Patterns) == 1 && (!cfg.IgnoreCase || cfg.NoUnicode || isASCIIOnlyRunes([]rune(cfg.Patterns[0]))) {
			q.RequiredGrams4 = extractGrams4FromBytes([]byte(cfg.Patterns[0]), cfg.IgnoreCase && !cfg.NoUnicode)
		}
		return q
	}
	ast := m.SyntaxAST()
	if ast == nil {
		return queryAll
	}
	q := compileASTQuery(ast.Simplify(), cfg.NoUnicode)
	if q.op != qAll && q.op != qNone {
		q.RequiredGrams4 = collectRequiredGrams4(ast.Simplify(), cfg.NoUnicode)
	}
	return q
}

func extractGrams4FromBytes(b []byte, skipKS bool) []uint32 {
	if len(b) < 4 {
		return nil
	}
	var out []uint32
	seen := make(map[uint32]struct{}, len(b)-3)
	for i := 0; i+3 < len(b); i++ {
		if skipKS && hasKSByte(b[i:i+4]) {
			continue
		}
		g := (foldASCIITable[b[i]] << 24) |
			(foldASCIITable[b[i+1]] << 16) |
			(foldASCIITable[b[i+2]] << 8) |
			foldASCIITable[b[i+3]]
		if _, ok := seen[g]; ok {
			continue
		}
		seen[g] = struct{}{}
		out = append(out, g)
	}
	return out
}

func collectRequiredGrams4(re *syntax.Regexp, noUnicode bool) []uint32 {
	if re == nil {
		return nil
	}
	switch re.Op {
	case syntax.OpCapture, syntax.OpPlus:
		if len(re.Sub) == 1 {
			return collectRequiredGrams4(re.Sub[0], noUnicode)
		}
	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return collectRequiredGrams4(re.Sub[0], noUnicode)
		}
	case syntax.OpLiteral:
		if len(re.Rune) < 4 {
			return nil
		}
		ci := (re.Flags & syntax.FoldCase) != 0
		var out []uint32
		// Split on U+FFFD (wildcard) and non-ASCII runes when case-folded
		start := 0
		flush := func(end int) {
			if end-start < 4 {
				return
			}
			b := runesToUTF8Bytes(re.Rune[start:end])
			out = append(out, extractGrams4FromBytes(b, ci && !noUnicode)...)
		}
		for i, r := range re.Rune {
			if r == utf8.RuneError || (ci && r >= 128) {
				flush(i)
				start = i + 1
			}
		}
		flush(len(re.Rune))
		return out
	case syntax.OpConcat:
		var out []uint32
		for _, sub := range re.Sub {
			out = append(out, collectRequiredGrams4(sub, noUnicode)...)
		}
		return out
	}
	return nil
}

func compileFixedStringsQuery(patterns []string, ignoreCase, noUnicode bool) *Query {
	if len(patterns) == 0 {
		return queryAll
	}
	subs := make([]*Query, 0, len(patterns))
	for _, p := range patterns {
		if len(p) < 3 {
			return queryAll
		}
		if ignoreCase && !noUnicode {
			q := compileFoldedRunesQuery([]rune(p), false)
			if q.op == qAll {
				return queryAll
			}
			subs = append(subs, q)
		} else {
			subs = append(subs, literalBytesToQuery([]byte(p), false))
		}
	}
	return makeOr(subs)
}

func literalBytesToQuery(b []byte, needsKS bool) *Query {
	if len(b) < 3 {
		return queryAll
	}
	seen := make(map[uint32]struct{}, len(b)-2)
	subs := make([]*Query, 0, len(b)-2)
	for i := 0; i+2 < len(b); i++ {
		t := (uint32(foldASCIIByte(b[i])) << 16) |
			(uint32(foldASCIIByte(b[i+1])) << 8) |
			uint32(foldASCIIByte(b[i+2]))
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		subs = append(subs, &Query{op: qTri, tri: t, NeedsSpecialFoldKS: needsKS})
	}
	return makeAnd(subs)
}

func hasKSByte(b []byte) bool {
	for _, c := range b {
		if c == 'k' || c == 'K' || c == 's' || c == 'S' {
			return true
		}
	}
	return false
}

func isASCIIOnlyRunes(rs []rune) bool {
	for _, r := range rs {
		if r >= 128 {
			return false
		}
	}
	return true
}

func runesToUTF8Bytes(rs []rune) []byte {
	var tmp [utf8.UTFMax]byte
	out := make([]byte, 0, len(rs))
	for _, r := range rs {
		n := utf8.EncodeRune(tmp[:], r)
		out = append(out, tmp[:n]...)
	}
	return out
}

func runeSimpleFolds(r rune) []rune {
	out := []rune{r}
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		out = append(out, f)
		if len(out) >= 6 {
			break
		}
	}
	return out
}

// compileFoldedRunesQuery compiles a case-folded rune sequence into a safe trigram query:
// - U+FFFD acts as a wildcard (breaks contiguous runs because Go regexp matches it against any invalid UTF-8 byte).
// - Pure ASCII runes use ASCII-folded trigrams and set NeedsSpecialFoldKS when 'k'/'s' appear under Unicode fold.
// - Non-ASCII folded runes expand per short rune window (<= 16 byte variants) so 6-letter Cyrillic words still prune.
func compileFoldedRunesQuery(rs []rune, noUnicode bool) *Query {
	// Split on U+FFFD (wildcard for invalid UTF-8 bytes)
	var runs [][]rune
	start := 0
	for i, r := range rs {
		if r == utf8.RuneError {
			if i > start {
				runs = append(runs, rs[start:i])
			}
			start = i + 1
		}
	}
	if start < len(rs) {
		runs = append(runs, rs[start:])
	}

	var andSubs []*Query
	for _, run := range runs {
		if isASCIIOnlyRunes(run) {
			b := make([]byte, len(run))
			for i, r := range run {
				b[i] = byte(r)
			}
			if len(b) >= 3 {
				needsKS := !noUnicode && hasKSByte(b)
				andSubs = append(andSubs, literalBytesToQuery(b, needsKS))
			}
			continue
		}
		// Non-ASCII folded run: slide a 2- or 3-rune window whose UTF-8 length >= 3 bytes,
		// expanding each window independently (<= maxWindowFoldExpand combinations).
		for i := 0; i < len(run); i++ {
			acc := [][]byte{{}}
			var tmp [utf8.UTFMax]byte
			minLen := 0
			for j := i; j < len(run) && minLen < 3; j++ {
				folds := runeSimpleFolds(run[j])
				if len(acc)*len(folds) > maxWindowFoldExpand {
					acc = nil
					break
				}
				next := make([][]byte, 0, len(acc)*len(folds))
				nextMin := 1 << 30
				for _, pref := range acc {
					for _, fr := range folds {
						n := utf8.EncodeRune(tmp[:], fr)
						comb := make([]byte, len(pref)+n)
						copy(comb, pref)
						copy(comb[len(pref):], tmp[:n])
						next = append(next, comb)
						if len(comb) < nextMin {
							nextMin = len(comb)
						}
					}
				}
				acc = next
				minLen = nextMin
			}
			if len(acc) > 0 && minLen >= 3 {
				orSubs := make([]*Query, 0, len(acc))
				for _, variant := range acc {
					orSubs = append(orSubs, literalBytesToQuery(variant, false))
				}
				andSubs = append(andSubs, makeOr(orSubs))
			}
		}
	}
	return makeAnd(andSubs)
}

func compileASTQuery(re *syntax.Regexp, noUnicode bool) *Query {
	if re == nil {
		return queryAll
	}
	switch re.Op {
	case syntax.OpNoMatch:
		return queryNone

	case syntax.OpEmptyMatch, syntax.OpAnyCharNotNL, syntax.OpAnyChar,
		syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpStar, syntax.OpQuest:
		return queryAll

	case syntax.OpCapture:
		if len(re.Sub) == 1 {
			return compileASTQuery(re.Sub[0], noUnicode)
		}
		return queryAll

	case syntax.OpPlus:
		if len(re.Sub) == 1 {
			return compileASTQuery(re.Sub[0], noUnicode)
		}
		return queryAll

	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return compileASTQuery(re.Sub[0], noUnicode)
		}
		return queryAll

	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return queryAll
		}
		if (re.Flags & syntax.FoldCase) != 0 {
			return compileFoldedRunesQuery(re.Rune, noUnicode)
		}
		// Exact case-sensitive literal: split on U+FFFD
		var subs []*Query
		start := 0
		for i, r := range re.Rune {
			if r == utf8.RuneError {
				if i > start {
					if q := literalBytesToQuery(runesToUTF8Bytes(re.Rune[start:i]), false); q.op != qAll {
						subs = append(subs, q)
					}
				}
				start = i + 1
			}
		}
		if start < len(re.Rune) {
			if q := literalBytesToQuery(runesToUTF8Bytes(re.Rune[start:]), false); q.op != qAll {
				subs = append(subs, q)
			}
		}
		return makeAnd(subs)

	case syntax.OpCharClass:
		// Single rune class cannot produce a 3-byte trigram by itself (unless non-ASCII 3-byte UTF-8, handled in concat)
		return queryAll

	case syntax.OpConcat:
		// Build AND of all child queries PLUS contiguous boundary trigrams ONLY across
		// directly adjacent guaranteed literals/small char classes (never bridging across ?, *, .*).
		var andSubs []*Query
		var adjStrings [][]byte
		adjFoldKS := false
		flushAdj := func() {
			if len(adjStrings) > 0 {
				var orSubs []*Query
				allLong := true
				for _, s := range adjStrings {
					if len(s) < 3 {
						allLong = false
						break
					}
					orSubs = append(orSubs, literalBytesToQuery(s, adjFoldKS))
				}
				if allLong && len(orSubs) > 0 {
					andSubs = append(andSubs, makeOr(orSubs))
				}
				adjStrings = nil
				adjFoldKS = false
			}
		}

		for _, sub := range re.Sub {
			// Zero-width assertions do not break adjacency for raw byte content
			switch sub.Op {
			case syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
				syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpEmptyMatch:
				continue
			}

			// Try to extend guaranteed adjacent literal/small-class strings
			parts, foldKS, ok := expandSmallGuaranteedBytes(sub, maxCharClassExpand, noUnicode)
			if ok && len(parts) > 0 {
				if adjStrings == nil {
					adjStrings = parts
					adjFoldKS = foldKS
				} else if len(adjStrings)*len(parts) <= maxCharClassExpand {
					next := make([][]byte, 0, len(adjStrings)*len(parts))
					for _, a := range adjStrings {
						for _, p := range parts {
							c := make([]byte, len(a)+len(p))
							copy(c, a)
							copy(c[len(a):], p)
							next = append(next, c)
						}
					}
					adjStrings = next
					adjFoldKS = adjFoldKS || foldKS
				} else {
					flushAdj()
					adjStrings = parts
					adjFoldKS = foldKS
				}
				continue
			}

			flushAdj()
			if q := compileASTQuery(sub, noUnicode); q.op != qAll {
				andSubs = append(andSubs, q)
			}
		}
		flushAdj()
		return makeAnd(andSubs)

	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return queryNone
		}
		subs := make([]*Query, 0, len(re.Sub))
		for _, sub := range re.Sub {
			q := compileASTQuery(sub, noUnicode)
			if q.op == qAll {
				return queryAll
			}
			if q.op == qNone {
				continue
			}
			subs = append(subs, q)
		}
		return makeOr(subs)
	}
	return queryAll
}

// expandSmallGuaranteedBytes expands a single AST node into up to maxCount guaranteed
// ASCII-folded byte strings (used to build cross-boundary trigrams in OpConcat like `ba[rz]`).
func expandSmallGuaranteedBytes(re *syntax.Regexp, maxCount int, noUnicode bool) ([][]byte, bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 || slices.Contains(re.Rune, utf8.RuneError) {
			return nil, false, false
		}
		if (re.Flags & syntax.FoldCase) != 0 {
			if !isASCIIOnlyRunes(re.Rune) {
				return nil, false, false
			}
			b := make([]byte, len(re.Rune))
			for i, r := range re.Rune {
				b[i] = byte(r)
			}
			return [][]byte{b}, !noUnicode && hasKSByte(b), true
		}
		return [][]byte{runesToUTF8Bytes(re.Rune)}, false, true

	case syntax.OpCharClass:
		total := 0
		for i := 0; i < len(re.Rune); i += 2 {
			lo, hi := re.Rune[i], re.Rune[i+1]
			if lo <= utf8.RuneError && utf8.RuneError <= hi {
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
		var tmp [utf8.UTFMax]byte
		for i := 0; i < len(re.Rune); i += 2 {
			for r := re.Rune[i]; r <= re.Rune[i+1]; r++ {
				n := utf8.EncodeRune(tmp[:], r)
				b := make([]byte, n)
				copy(b, tmp[:n])
				out = append(out, b)
			}
		}
		return out, false, true
	}
	return nil, false, false
}

func makeAnd(subs []*Query) *Query {
	var flat []*Query
	needsKS := false
	for _, s := range subs {
		if s == nil || s.op == qAll {
			continue
		}
		if s.op == qNone {
			return queryNone
		}
		if s.NeedsSpecialFoldKS {
			needsKS = true
		}
		if s.op == qAnd {
			flat = append(flat, s.subs...)
		} else {
			flat = append(flat, s)
		}
	}
	if len(flat) == 0 {
		return queryAll
	}
	if len(flat) == 1 {
		if needsKS && !flat[0].NeedsSpecialFoldKS {
			cp := *flat[0]
			cp.NeedsSpecialFoldKS = true
			return &cp
		}
		return flat[0]
	}
	return &Query{op: qAnd, subs: flat, NeedsSpecialFoldKS: needsKS}
}

func makeOr(subs []*Query) *Query {
	var flat []*Query
	needsKS := false
	for _, s := range subs {
		if s == nil || s.op == qNone {
			continue
		}
		if s.op == qAll {
			return queryAll
		}
		if s.NeedsSpecialFoldKS {
			needsKS = true
		}
		if s.op == qOr {
			flat = append(flat, s.subs...)
		} else {
			flat = append(flat, s)
		}
	}
	if len(flat) == 0 {
		return queryNone
	}
	if len(flat) == 1 {
		if needsKS && !flat[0].NeedsSpecialFoldKS {
			cp := *flat[0]
			cp.NeedsSpecialFoldKS = true
			return &cp
		}
		return flat[0]
	}
	return &Query{op: qOr, subs: flat, NeedsSpecialFoldKS: needsKS}
}

// evaluateQuery evaluates q against parsedIdx p, returning (sortedFileIDs, pruned, err).
// If pruned is false, the caller should treat all live files as candidates.
func evaluateQuery(p *parsedIdx, q *Query) ([]uint32, bool, error) {
	if q == nil || q.op == qAll {
		return nil, false, nil
	}
	if q.op == qNone {
		return nil, true, nil
	}
	if p.hdr.FileCount == 0 {
		return nil, true, nil
	}

	switch q.op {
	case qTri:
		meta, ok, err := p.lookupTrigram(q.tri)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, true, nil
		}
		ids, err := decodePostings(p.postingBytes(meta), meta.Encoding, p.hdr.FileCount, nil)
		if err != nil {
			return nil, false, err
		}
		return ids, true, nil

	case qAnd:
		// Separate direct trigram children (sorted rarest-first by DocFreq) from nested compound children.
		type triChild struct {
			meta trigramMeta
		}
		var tris []triChild
		var others []*Query
		for _, sub := range q.subs {
			if sub.op == qTri {
				meta, ok, err := p.lookupTrigram(sub.tri)
				if err != nil {
					return nil, false, err
				}
				if !ok {
					return nil, true, nil // impossible in base index
				}
				tris = append(tris, triChild{meta: meta})
			} else {
				others = append(others, sub)
			}
		}

		// Sort trigram children ascending by DocFreq (rarest first!)
		slices.SortFunc(tris, func(a, b triChild) int {
			if a.meta.DocFreq < b.meta.DocFreq {
				return -1
			}
			if a.meta.DocFreq > b.meta.DocFreq {
				return 1
			}
			return 0
		})

		var cur []uint32
		hasCur := false

		for i, tc := range tris {
			blob := p.postingBytes(tc.meta)
			if !hasCur {
				var err error
				cur, err = decodePostings(blob, tc.meta.Encoding, p.hdr.FileCount, nil)
				if err != nil {
					return nil, false, err
				}
				hasCur = true
			} else {
				if tc.meta.Encoding == EncBitset {
					cur = intersectWithBitset(cur, blob)
				} else {
					var err error
					cur, err = intersectWithVarint(cur, blob, p.hdr.FileCount)
					if err != nil {
						return nil, false, err
					}
				}
			}
			if len(cur) == 0 {
				return nil, true, nil
			}
			if i > 0 && len(cur) <= earlyStopCandCount {
				break
			}
		}

		for _, sub := range others {
			if hasCur && len(cur) <= earlyStopCandCount {
				break
			}
			subIDs, subPruned, err := evaluateQuery(p, sub)
			if err != nil {
				return nil, false, err
			}
			if !subPruned {
				continue // broad OR sibling does not discard selective AND sibling!
			}
			if !hasCur {
				cur = subIDs
				hasCur = true
			} else {
				cur = intersectSorted(cur, subIDs)
			}
			if len(cur) == 0 {
				return nil, true, nil
			}
		}

		if !hasCur {
			return nil, false, nil
		}
		if len(q.RequiredGrams4) > 0 && len(p.bloomDir) > 0 {
			filtered := cur[:0]
			for _, id := range cur {
				if bl := p.fileBloom(id); bl != nil && !bloomMayContainAll(bl, q.RequiredGrams4) {
					continue
				}
				filtered = append(filtered, id)
			}
			cur = filtered
		}
		return cur, true, nil

	case qOr:
		cutoff := int(uint64(p.hdr.FileCount) * selectivityCutoffPct / 100)
		if cutoff < 64 {
			cutoff = int(p.hdr.FileCount)
		}
		var acc []uint32
		for _, sub := range q.subs {
			subIDs, subPruned, err := evaluateQuery(p, sub)
			if err != nil {
				return nil, false, err
			}
			if !subPruned {
				return nil, false, nil
			}
			acc = unionSorted(acc, subIDs)
			if len(acc) > cutoff {
				return nil, false, nil
			}
		}
		return acc, true, nil
	}
	return nil, false, nil
}
