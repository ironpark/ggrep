package regexp

import (
	"bytes"
	"regexp/syntax"

	"github.com/ironpark/ggrep/internal/simdsearch"
)

type concatPieceKind uint8

const (
	pieceLit concatPieceKind = iota
	pieceClass
)

type concatPiece struct {
	kind  concatPieceKind
	lit   []byte
	litCI bool
	mask  [256]bool // exact byte set for pieceClass (all bytes < 128)
	min   int       // >= 1
	max   int       // -1 = unbounded
}

// fastConcat executes anchor-driven zero-backtracking ASCII concat patterns
// (e.g. `user=[a-z]+`, `func [A-Za-z_]+\(`, `[0-9]+\.[0-9]+ms`, `[A-Za-z]+ Holmes`)
// directly in Go without invoking stdlib regexp.
type fastConcat struct {
	pieces    []concatPiece
	anchorIdx int
	useStdIdx bool // true when !litCI and first byte is rare (105 GB/s bytes.Index)
	memmem    *simdsearch.Memmem
}

func tryCompileFastConcat(re *syntax.Regexp) *fastConcat {
	// Reject if any anchor, replacement char, or non-greedy quantifier exists.
	if hasReplacementChar(re) || astHasAnyAnchor(re) || astHasNonGreedy(re) {
		return nil
	}
	re = re.Simplify()
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op != syntax.OpConcat || len(re.Sub) < 2 {
		return nil
	}

	pieces := make([]concatPiece, 0, len(re.Sub))
	for _, sub := range re.Sub {
		p, ok := lowerConcatPiece(sub)
		if !ok {
			return nil
		}
		// Merge adjacent compatible literals
		if p.kind == pieceLit && len(pieces) > 0 && pieces[len(pieces)-1].kind == pieceLit &&
			pieces[len(pieces)-1].litCI == p.litCI {
			pieces[len(pieces)-1].lit = append(pieces[len(pieces)-1].lit, p.lit...)
			continue
		}
		pieces = append(pieces, p)
	}
	if len(pieces) < 2 {
		return nil
	}

	// Pick the highest-scoring literal piece as anchor.
	anchorIdx := -1
	bestScore := -1
	for i := range pieces {
		if pieces[i].kind != pieceLit {
			continue
		}
		sc := scoreLiteral(pieces[i].lit, pieces[i].litCI)
		if i == 0 {
			sc += 20 // prefer prefix anchor when tied
		}
		if sc > bestScore {
			bestScore = sc
			anchorIdx = i
		}
	}
	if anchorIdx < 0 {
		return nil
	}

	// Verify strict disjointness invariants so backward/forward matching has zero ambiguity:
	// 1. Every piece before anchorIdx must have min >= 1, be disjoint from anchor's first byte(s),
	//    and be disjoint from its adjacent neighbor when variable-length.
	anchorFirst := pieceFirstByteSet(&pieces[anchorIdx])
	for i := 0; i < anchorIdx; i++ {
		if pieces[i].min < 1 {
			return nil
		}
		curSet := pieceAllBytesSet(&pieces[i])
		if setsOverlap(&curSet, &anchorFirst) {
			return nil
		}
		// Must be disjoint from next piece's first byte(s) so backward scan has unique boundary.
		nextFirst := pieceFirstByteSet(&pieces[i+1])
		if pieces[i].min != pieces[i].max && setsOverlap(&curSet, &nextFirst) {
			return nil
		}
		// And if next piece (when i+1 < anchorIdx) is variable-length, cur's last byte(s) must be disjoint from next.
		if i+1 < anchorIdx && pieces[i+1].min != pieces[i+1].max {
			curLast := pieceLastByteSet(&pieces[i])
			nextSet := pieceAllBytesSet(&pieces[i+1])
			if setsOverlap(&curLast, &nextSet) {
				return nil
			}
		}
	}

	// 2. Every piece after anchorIdx must have min >= 1, and if variable-length (min != max)
	//    and not the final piece, must be disjoint from the next piece's first byte(s).
	for i := anchorIdx + 1; i < len(pieces); i++ {
		if pieces[i].min < 1 {
			return nil
		}
		if i+1 < len(pieces) && pieces[i].min != pieces[i].max {
			curSet := pieceAllBytesSet(&pieces[i])
			nextFirst := pieceFirstByteSet(&pieces[i+1])
			if setsOverlap(&curSet, &nextFirst) {
				return nil
			}
		}
	}

	anc := &pieces[anchorIdx]
	fc := &fastConcat{
		pieces:    pieces,
		anchorIdx: anchorIdx,
	}
	if !anc.litCI && simdsearch.ByteFreqRank(anc.lit[0]) <= 180 {
		fc.useStdIdx = true
	} else {
		fc.memmem = simdsearch.NewMemmem(anc.lit, anc.litCI)
	}
	return fc
}

func astHasNonGreedy(re *syntax.Regexp) bool {
	if (re.Flags & syntax.NonGreedy) != 0 {
		return true
	}
	for _, sub := range re.Sub {
		if astHasNonGreedy(sub) {
			return true
		}
	}
	return false
}

func lowerConcatPiece(re *syntax.Regexp) (concatPiece, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		b, ci, ok := extractExactLiteral(re)
		if !ok || len(b) == 0 || !isASCIIBytes(b) {
			return concatPiece{}, false
		}
		return concatPiece{kind: pieceLit, lit: b, litCI: ci, min: 1, max: 1}, true

	case syntax.OpCharClass:
		mask, ok := asciiClassMask(re)
		if !ok {
			return concatPiece{}, false
		}
		return concatPiece{kind: pieceClass, mask: mask, min: 1, max: 1}, true

	case syntax.OpPlus:
		if len(re.Sub) != 1 {
			return concatPiece{}, false
		}
		mask, ok := asciiSingleByteMask(re.Sub[0])
		if !ok {
			return concatPiece{}, false
		}
		return concatPiece{kind: pieceClass, mask: mask, min: 1, max: -1}, true

	case syntax.OpRepeat:
		if len(re.Sub) != 1 || re.Min < 1 {
			return concatPiece{}, false
		}
		mask, ok := asciiSingleByteMask(re.Sub[0])
		if !ok {
			return concatPiece{}, false
		}
		return concatPiece{kind: pieceClass, mask: mask, min: re.Min, max: re.Max}, true
	}
	return concatPiece{}, false
}

func asciiSingleByteMask(re *syntax.Regexp) ([256]bool, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpCharClass:
		return asciiClassMask(re)
	case syntax.OpLiteral:
		b, ci, ok := extractExactLiteral(re)
		if !ok || len(b) != 1 || b[0] >= 128 {
			return [256]bool{}, false
		}
		var m [256]bool
		m[b[0]] = true
		if ci {
			if b[0] >= 'a' && b[0] <= 'z' {
				m[b[0]&^0x20] = true
			} else if b[0] >= 'A' && b[0] <= 'Z' {
				m[b[0]|0x20] = true
			}
		}
		return m, true
	}
	return [256]bool{}, false
}

func asciiClassMask(re *syntax.Regexp) ([256]bool, bool) {
	if re.Op != syntax.OpCharClass || len(re.Rune) == 0 {
		return [256]bool{}, false
	}
	var m [256]bool
	for i := 0; i < len(re.Rune); i += 2 {
		lo, hi := re.Rune[i], re.Rune[i+1]
		if lo >= 128 || hi >= 128 {
			return [256]bool{}, false
		}
		for r := lo; r <= hi; r++ {
			m[byte(r)] = true
		}
	}
	return m, true
}

func byteSetForLitByte(b byte, ci bool) [256]bool {
	var m [256]bool
	m[b] = true
	if ci {
		if b >= 'a' && b <= 'z' {
			m[b&^0x20] = true
		} else if b >= 'A' && b <= 'Z' {
			m[b|0x20] = true
		}
	}
	return m
}

func pieceFirstByteSet(p *concatPiece) [256]bool {
	if p.kind == pieceClass {
		return p.mask
	}
	return byteSetForLitByte(p.lit[0], p.litCI)
}

func pieceLastByteSet(p *concatPiece) [256]bool {
	if p.kind == pieceClass {
		return p.mask
	}
	return byteSetForLitByte(p.lit[len(p.lit)-1], p.litCI)
}

func pieceAllBytesSet(p *concatPiece) [256]bool {
	if p.kind == pieceClass {
		return p.mask
	}
	var m [256]bool
	for _, b := range p.lit {
		bm := byteSetForLitByte(b, p.litCI)
		for k := range 128 {
			if bm[k] {
				m[k] = true
			}
		}
	}
	return m
}

func setsOverlap(a, b *[256]bool) bool {
	for i := range 128 {
		if a[i] && b[i] {
			return true
		}
	}
	return false
}

func (fc *fastConcat) findAnchor(b []byte) int {
	if fc.useStdIdx {
		return bytes.Index(b, fc.pieces[fc.anchorIdx].lit)
	}
	return fc.memmem.Find(b)
}

// findAt returns the exact leftmost match [start, end] in b starting at or after from,
// or (-1, -1) if none exists.
func (fc *fastConcat) findAt(b []byte, from int) (int, int) {
	ancLit := fc.pieces[fc.anchorIdx].lit
	ancLen := len(ancLit)
	searchPos := from
	n := len(b)

	for searchPos <= n-ancLen {
		rel := fc.findAnchor(b[searchPos:])
		if rel < 0 {
			return -1, -1
		}
		p := searchPos + rel

		// 1. Match pieces before anchorIdx backwards from p (bounded by from).
		start := p
		ok := true
		for i := fc.anchorIdx - 1; i >= 0; i-- {
			pc := &fc.pieces[i]
			if pc.kind == pieceLit {
				l := len(pc.lit)
				if start-l < from {
					ok = false
					break
				}
				seg := b[start-l : start]
				if pc.litCI {
					if !equalFoldASCII(seg, pc.lit) {
						ok = false
						break
					}
				} else if !bytes.Equal(seg, pc.lit) {
					ok = false
					break
				}
				start -= l
			} else {
				// pieceClass backward scan
				limit := from
				if i == 0 && pc.max > 0 && start-pc.max > limit {
					limit = start - pc.max
				}
				cnt := 0
				for start > limit && pc.mask[b[start-1]] {
					start--
					cnt++
				}
				if cnt < pc.min || (i > 0 && pc.max > 0 && cnt > pc.max) {
					ok = false
					break
				}
			}
		}
		if !ok {
			searchPos = p + 1
			continue
		}

		// 2. Match pieces after anchorIdx forwards from p+ancLen.
		end := p + ancLen
		for i := fc.anchorIdx + 1; i < len(fc.pieces); i++ {
			pc := &fc.pieces[i]
			if pc.kind == pieceLit {
				l := len(pc.lit)
				if end+l > n {
					ok = false
					break
				}
				seg := b[end : end+l]
				if pc.litCI {
					if !equalFoldASCII(seg, pc.lit) {
						ok = false
						break
					}
				} else if !bytes.Equal(seg, pc.lit) {
					ok = false
					break
				}
				end += l
			} else {
				limit := n
				if i == len(fc.pieces)-1 && pc.max > 0 && end+pc.max < limit {
					limit = end + pc.max
				}
				cnt := 0
				for end < limit && pc.mask[b[end]] {
					end++
					cnt++
				}
				if cnt < pc.min || (i < len(fc.pieces)-1 && pc.max > 0 && cnt > pc.max) {
					ok = false
					break
				}
			}
		}
		if ok {
			return start, end
		}
		searchPos = p + 1
	}
	return -1, -1
}
