package simdsearch

import (
	"math/bits"
	"unicode"
	"unicode/utf8"
)

type teddyEntry struct {
	lit       []byte // exact or ASCII-lowercased bytes
	utf8Fold  []rune // non-nil for Unicode case-folded verification
	utf8First int    // pre-matched prefix bytes (optional optimization)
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
}

// pickTeddyOffsets selects up to fpLen byte offsets in [0, minLen) that maximize
// byte diversity across all patterns (automatically avoiding shared UTF-8 lead bytes
// such as 0xD0/0xD1 in Cyrillic or 0xCE/0xCF in Greek).
func pickTeddyOffsets(patterns [][]byte, minLen, fpLen int, asciiCI bool) [3]int {
	var offs [3]int
	if minLen <= fpLen {
		for i := 0; i < fpLen; i++ {
			offs[i] = i
		}
		return offs
	}

	// Score every position 0..minLen-1 (cap scan window to first 16 bytes)
	limit := minLen
	if limit > 16 {
		limit = 16
	}
	type posScore struct {
		pos   int
		score int
	}
	scores := make([]posScore, limit)
	for pos := 0; pos < limit; pos++ {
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
		sc := distinct*200 - (leadBytes*500)/len(patterns) - (commonSum/len(patterns))
		scores[pos] = posScore{pos: pos, score: sc}
	}

	// Pick top fpLen positions (simple selection sort for tiny fpLen <= 3)
	used := make([]bool, limit)
	for k := 0; k < fpLen; k++ {
		bestIdx := -1
		bestSc := -1 << 30
		for i := 0; i < limit; i++ {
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
	for i := 0; i < fpLen; i++ {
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

	fpLen := minLen
	if fpLen > 3 {
		fpLen = 3
	}

	fpOff := pickTeddyOffsets(patterns, minLen, fpLen, caseInsensitive)
	maxOff := 0
	for i := 0; i < fpLen; i++ {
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

		for lane := 0; lane < fpLen; lane++ {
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

// NewTeddyUnicodeFold constructs a Slim Teddy matcher for Unicode case-insensitive literal(s).
// It expands the leading runes of each pattern into exact UTF-8 byte fingerprints (selecting
// non-lead continuation bytes automatically), and verifies full matches directly with
// unicode.SimpleFold without invoking regexp.
func NewTeddyUnicodeFold(patterns []string) *Teddy {
	if len(patterns) == 0 || len(patterns) > 16 {
		return nil
	}

	// Determine how many combinations per pattern we can expand (up to 64 total variants).
	perPatLimit := 64 / len(patterns)
	if perPatLimit < 2 {
		return nil
	}

	type variant struct {
		prefix   []byte
		fullRune []rune
		patIdx   int
	}

	var variants []variant
	var allPrefixes [][]byte
	minPrefixLen := 1 << 30
	minByteLen := 1 << 30

	for patIdx, pat := range patterns {
		runes := []rune(pat)
		if len(runes) == 0 {
			return nil
		}
		// Compute minimum possible UTF-8 byte length for this pattern under case folding.
		patMinBytes := 0
		for _, r := range runes {
			minR := utf8.RuneLen(r)
			for _, f := range runeSimpleFolds(r) {
				if l := utf8.RuneLen(f); l < minR {
					minR = l
				}
			}
			patMinBytes += minR
		}
		if patMinBytes < minByteLen {
			minByteLen = patMinBytes
		}

		// Expand leading runes up to perPatLimit combinations (or 8 bytes).
		acc := [][]byte{{}}
		var tmp [utf8.UTFMax]byte
		for _, r := range runes {
			folds := runeSimpleFolds(r)
			if len(acc)*len(folds) > perPatLimit {
				break
			}
			next := make([][]byte, 0, len(acc)*len(folds))
			for _, pfx := range acc {
				for _, fr := range folds {
					n := utf8.EncodeRune(tmp[:], fr)
					comb := make([]byte, len(pfx)+n)
					copy(comb, pfx)
					copy(comb[len(pfx):], tmp[:n])
					next = append(next, comb)
				}
			}
			acc = next
			if len(acc[0]) >= 8 {
				break
			}
		}
		if len(acc) == 0 || len(acc[0]) == 0 {
			return nil
		}
		for _, pfx := range acc {
			if len(pfx) < minPrefixLen {
				minPrefixLen = len(pfx)
			}
			variants = append(variants, variant{prefix: pfx, fullRune: runes, patIdx: patIdx})
			allPrefixes = append(allPrefixes, pfx)
		}
	}

	if len(variants) == 0 || len(variants) > 64 {
		return nil
	}

	fpLen := minPrefixLen
	if fpLen > 3 {
		fpLen = 3
	}
	fpOff := pickTeddyOffsets(allPrefixes, minPrefixLen, fpLen, false)
	maxOff := 0
	for i := 0; i < fpLen; i++ {
		if fpOff[i] > maxOff {
			maxOff = fpOff[i]
		}
	}

	t := &Teddy{
		fpOff:          fpOff,
		maxFPOff:       maxOff,
		fingerprintLen: fpLen,
		minLen:         minByteLen,
		unicodeFold:    true,
	}

	// Assign each original pattern to a bucket (mod 8) so verification only checks the pattern once!
	patAdded := make([]bool, len(patterns))
	for _, v := range variants {
		bucket := v.patIdx & 7
		bit := byte(1 << bucket)
		for lane := 0; lane < fpLen; lane++ {
			b := v.prefix[fpOff[lane]]
			t.loMasks[lane][b&0x0F] |= bit
			t.hiMasks[lane][b>>4] |= bit
		}
		if !patAdded[v.patIdx] {
			patAdded[v.patIdx] = true
			t.buckets[bucket] = append(t.buckets[bucket], teddyEntry{utf8Fold: v.fullRune})
		}
	}

	return t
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

func (t *Teddy) verifyBuckets(haystack []byte, pos int, bmask byte) int {
	rem := len(haystack) - pos
	for bmask != 0 {
		bucket := bits.TrailingZeros8(bmask)
		for _, ent := range t.buckets[bucket] {
			if t.unicodeFold {
				if ml := matchFoldUTF8Prefix(haystack[pos:], ent.utf8Fold); ml >= 0 {
					return ml
				}
				continue
			}
			p := ent.lit
			if len(p) <= rem {
				if t.caseInsensitive {
					if equalFoldASCII(haystack[pos:pos+len(p)], p) {
						return len(p)
					}
				} else {
					if bytesEqual(haystack[pos:pos+len(p)], p) {
						return len(p)
					}
				}
			}
		}
		bmask &= bmask - 1
	}
	return -1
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
		if patLen := t.verifyBuckets(haystack, i, mask); patLen >= 0 {
			return i, patLen
		}
	}
	return -1, 0
}
