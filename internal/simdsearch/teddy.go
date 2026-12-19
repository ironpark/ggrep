package simdsearch

import (
	"math/bits"
	"unicode"
	"unicode/utf8"
)

type teddyEntry struct {
	lit       []byte       // exact or ASCII-lowercased bytes
	utf8Fold  []rune       // non-nil for Unicode case-folded verification
	utf8First int          // pre-matched prefix bytes (optional optimization)
	fold      *foldPattern // non-nil: fixed-layout case-insensitive pattern (see teddy_fold.go)
}

// Teddy implements Slim Teddy (1-byte, 2-byte, and 3-byte fingerprint SIMD multi-pattern search)
// modeled after BurntSushi's aho-corasick Teddy implementation.
// It assigns up to 64 patterns into 8 buckets, chooses the most selective byte offsets
// (automatically skipping repetitive UTF-8 lead bytes like Cyrillic 0xD0/0xD1), and uses
// 16-byte nibble lookup tables (ARM64 NEON TBL / AMD64 AVX2 VPSHUFB).
type Teddy struct {
	buckets         [8][]teddyEntry
	loMasks         [3][16]byte
	hiMasks         [3][16]byte
	fpOff           [3]int // byte offsets within pattern for each fingerprint lane
	maxFPOff        int
	fingerprintLen  int // 1, 2, or 3
	minLen          int
	caseInsensitive bool // ASCII case-folding
	unicodeFold     bool // full UTF-8 SimpleFold verification

	// Fixed-layout Unicode case folding (teddy_fold.go). When foldPats is set, the
	// nibble tables accept every same-length case variant and verification compares
	// bytes; variants of a different UTF-8 length are found via oddLeads.
	foldPats    []*foldPattern
	escapeBit   byte      // bucket bit reserved for different-length variants, or 0
	oddLead     [256]bool // lead bytes of different-length variants
	maxPatBytes int       // longest possible match in bytes
}

// pickTeddyOffsets selects up to fpLen byte offsets in [0, minLen) that maximize
// byte diversity across all patterns (automatically avoiding shared UTF-8 lead bytes
// such as 0xD0/0xD1 in Cyrillic or 0xCE/0xCF in Greek).
func pickTeddyOffsets(patterns [][]byte, minLen, fpLen int, asciiCI bool) [3]int {
	var offs [3]int
	if minLen <= fpLen {
		for i := range fpLen {
			offs[i] = i
		}
		return offs
	}

	// Score every position 0..minLen-1 (cap scan window to first 16 bytes)
	limit := min(minLen, 16)
	type posScore struct {
		pos   int
		score int
	}
	scores := make([]posScore, limit)
	for pos := range limit {
		var seen [256]bool
		distinct := 0
		leadBytes := 0
		commonSum := 0
		for _, p := range patterns {
			b := p[pos]
			if asciiCI {
				b = toLowerASCII(b)
			}
			if !seen[b] {
				seen[b] = true
				distinct++
			}
			// Penalize 2-byte/3-byte UTF-8 lead bytes (0xC2..0xEF) which repeat on every char of a script!
			if b >= 0xC2 && b <= 0xEF {
				leadBytes++
			}
			commonSum += int(byteFreq[b])
		}
		// Higher score = more selective
		sc := distinct*200 - (leadBytes*500)/len(patterns) - (commonSum / len(patterns))
		scores[pos] = posScore{pos: pos, score: sc}
	}

	// Pick top fpLen positions (simple selection sort for tiny fpLen <= 3)
	used := make([]bool, limit)
	for k := range fpLen {
		bestIdx := -1
		bestSc := -1 << 30
		for i := range limit {
			if used[i] {
				continue
			}
			if scores[i].score > bestSc {
				bestSc = scores[i].score
				bestIdx = i
			}
		}
		used[bestIdx] = true
		offs[k] = bestIdx
	}

	// Sort selected offsets ascending for sequential memory access
	for i := range fpLen {
		for j := i + 1; j < fpLen; j++ {
			if offs[j] < offs[i] {
				offs[i], offs[j] = offs[j], offs[i]
			}
		}
	}
	return offs
}

// NewTeddy constructs a Slim Teddy matcher for the given non-empty patterns.
// Returns nil if patterns is empty, contains an empty pattern, or exceeds 64 patterns.
func NewTeddy(patterns [][]byte, caseInsensitive bool) *Teddy {
	if len(patterns) == 0 || len(patterns) > 64 {
		return nil
	}

	minLen := len(patterns[0])
	for _, p := range patterns {
		if len(p) == 0 {
			return nil
		}
		if len(p) < minLen {
			minLen = len(p)
		}
	}

	fpLen := min(minLen, 3)

	fpOff := pickTeddyOffsets(patterns, minLen, fpLen, caseInsensitive)
	maxOff := 0
	for i := range fpLen {
		if fpOff[i] > maxOff {
			maxOff = fpOff[i]
		}
	}

	t := &Teddy{
		fpOff:           fpOff,
		maxFPOff:        maxOff,
		fingerprintLen:  fpLen,
		minLen:          minLen,
		caseInsensitive: caseInsensitive,
	}

	for idx, raw := range patterns {
		p := make([]byte, len(raw))
		if caseInsensitive {
			for i, b := range raw {
				p[i] = toLowerASCII(b)
			}
		} else {
			copy(p, raw)
		}
		bucket := idx & 7
		bit := byte(1 << bucket)
		t.buckets[bucket] = append(t.buckets[bucket], teddyEntry{lit: p})

		for lane := range fpLen {
			b := p[fpOff[lane]]
			t.loMasks[lane][b&0x0F] |= bit
			t.hiMasks[lane][b>>4] |= bit
			if caseInsensitive && b >= 'a' && b <= 'z' {
				u := b &^ 0x20
				t.loMasks[lane][u&0x0F] |= bit
				t.hiMasks[lane][u>>4] |= bit
			}
		}
	}
	return t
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

// matchFoldUTF8Prefix checks whether s starts with patRunes under Unicode SimpleFold.
// Returns the exact matched byte length in s, or -1 if no match.
func matchFoldUTF8Prefix(s []byte, patRunes []rune) int {
	off := 0
	for _, pr := range patRunes {
		if off >= len(s) {
			return -1
		}
		b := s[off]
		if b < 128 {
			r := rune(b)
			if r != pr && !runesFoldEqual(r, pr) {
				return -1
			}
			off++
			continue
		}
		r, sz := utf8.DecodeRune(s[off:])
		if r != pr && !runesFoldEqual(r, pr) {
			return -1
		}
		off += sz
	}
	return off
}

func runesFoldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	if a < 128 && b < 128 {
		return toLowerASCII(byte(a)) == toLowerASCII(byte(b))
	}
	for f := unicode.SimpleFold(a); f != a; f = unicode.SimpleFold(f) {
		if f == b {
			return true
		}
	}
	return false
}

// Find returns (startIndex, matchLen) of the leftmost match in haystack, or (-1, 0) if none.
func (t *Teddy) Find(haystack []byte) (int, int) {
	if t.escapeBit != 0 {
		return t.findWithEscape(haystack)
	}
	return t.findFixed(haystack)
}

func (t *Teddy) findFixed(haystack []byte) (int, int) {
	if len(haystack) < t.minLen {
		return -1, 0
	}
	switch t.fingerprintLen {
	case 3:
		return t.find3SIMD(haystack)
	case 2:
		return t.find2SIMD(haystack)
	default:
		return t.find1SIMD(haystack)
	}
}

// verifyBuckets checks the candidate buckets bmask at pos and returns the match start
// and length, or (-1, 0). The start differs from pos only for the escape bucket
// (teddy_fold.go), which is the highest bucket and so is tried last.
func (t *Teddy) verifyBuckets(haystack []byte, pos int, bmask byte) (int, int) {
	rem := len(haystack) - pos
	for bmask != 0 {
		bucket := bits.TrailingZeros8(bmask)
		if byte(1<<bucket) == t.escapeBit {
			return t.verifyEscape(haystack, pos)
		}
		for _, ent := range t.buckets[bucket] {
			if ent.fold != nil {
				if ml := ent.fold.matchFixed(haystack[pos:]); ml >= 0 {
					return pos, ml
				}
				continue
			}
			if t.unicodeFold {
				if ml := matchFoldUTF8Prefix(haystack[pos:], ent.utf8Fold); ml >= 0 {
					return pos, ml
				}
				continue
			}
			p := ent.lit
			if len(p) <= rem {
				if t.caseInsensitive {
					if equalFoldASCII(haystack[pos:pos+len(p)], p) {
						return pos, len(p)
					}
				} else {
					if bytesEqual(haystack[pos:pos+len(p)], p) {
						return pos, len(p)
					}
				}
			}
		}
		bmask &= bmask - 1
	}
	return -1, 0
}

func (t *Teddy) findScalar(haystack []byte, start int) (int, int) {
	n := len(haystack)
	limit := n - t.minLen + 1
	if maxLimit := n - t.maxFPOff; maxLimit < limit {
		limit = maxLimit
	}
	off0, off1, off2 := t.fpOff[0], t.fpOff[1], t.fpOff[2]
	for i := start; i < limit; i++ {
		b0 := haystack[i+off0]
		mask := t.loMasks[0][b0&0x0F] & t.hiMasks[0][b0>>4]
		if mask == 0 {
			continue
		}
		if t.fingerprintLen >= 2 {
			b1 := haystack[i+off1]
			mask &= t.loMasks[1][b1&0x0F] & t.hiMasks[1][b1>>4]
			if mask == 0 {
				continue
			}
		}
		if t.fingerprintLen >= 3 {
			b2 := haystack[i+off2]
			mask &= t.loMasks[2][b2&0x0F] & t.hiMasks[2][b2>>4]
			if mask == 0 {
				continue
			}
		}
		if mp, patLen := t.verifyBuckets(haystack, i, mask); mp >= 0 {
			return mp, patLen
		}
	}
	return -1, 0
}
