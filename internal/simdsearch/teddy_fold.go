package simdsearch

import (
	"unicode"
	"unicode/utf8"
)

// Case-insensitive Teddy for non-ASCII literals without expanding case variants.
//
// The old construction expanded the first few runes of each pattern into every
// case combination and fingerprinted those prefixes. For Cyrillic that leaves only
// ~4 bytes to fingerprint, so a lane always lands on the shared lead byte 0xD0/0xD1
// and candidates are frequent. Instead, as Hyperscan's Teddy does for ASCII nocase,
// every same-length case variant of a rune is ORed into the nibble tables at its byte
// position, so the pattern keeps one fixed byte layout and the lanes can sit on
// selective continuation bytes anywhere in it. Verification compares those bytes.
//
// Variants whose UTF-8 length differs from the pattern's rune (for example Cyrillic
// о and U+1C82, or s and U+017F) would shift the layout, so they are left out of the
// pattern tables. A match using one must contain one of their lead bytes, which are
// rare in practice. Bucket 7 is reserved as an escape: lane 0 accepts only those lead
// bytes and the other lanes accept anything, so the same SIMD scan also flags every
// lead byte at offset fpOff[0] from a candidate, at no extra cost per byte. An escape
// hit is checked with full fold-aware matching (verifyEscape).

// foldRune lists the encodings, all n bytes long, that one pattern rune may take.
type foldRune struct {
	n    int
	encs []uint32 // little-endian packed UTF-8 encodings
}

type foldPattern struct {
	runes    []foldRune
	fixedLen int
	all      []rune // original runes, for full fold-aware matching
}

func packUTF8(b []byte) uint32 {
	var v uint32
	for i, c := range b {
		v |= uint32(c) << (8 * i)
	}
	return v
}

// matchFixed reports the match length if s starts with the pattern using only
// same-length case variants, or -1.
func (fp *foldPattern) matchFixed(s []byte) int {
	if len(s) < fp.fixedLen {
		return -1
	}
	off := 0
	for i := range fp.runes {
		r := &fp.runes[i]
		v := packUTF8(s[off : off+r.n])
		ok := false
		for _, e := range r.encs {
			if e == v {
				ok = true
				break
			}
		}
		if !ok {
			return -1
		}
		off += r.n
	}
	return off
}

// NewTeddyUnicodeFold constructs a Slim Teddy matcher for Unicode case-insensitive literals.
func NewTeddyUnicodeFold(patterns []string) *Teddy {
	if len(patterns) == 0 || len(patterns) > 64 {
		return nil
	}
	var oddLead [256]bool
	hasOdd := false
	pats := make([]*foldPattern, len(patterns))
	minFixed, maxBytes := 1<<30, 0
	var enc [utf8.UTFMax]byte

	for pi, pat := range patterns {
		runes := []rune(pat)
		if len(runes) == 0 {
			return nil
		}
		fp := &foldPattern{all: runes}
		maxLen := 0
		for _, r := range runes {
			n := utf8.RuneLen(r)
			if n < 0 {
				return nil
			}
			fr := foldRune{n: n}
			rMax := n
			for _, f := range runeSimpleFolds(r) {
				fn := utf8.EncodeRune(enc[:], f)
				if fn == n {
					fr.encs = append(fr.encs, packUTF8(enc[:fn]))
					continue
				}
				rMax = max(rMax, fn)
				oddLead[enc[0]] = true
				hasOdd = true
			}
			fp.runes = append(fp.runes, fr)
			fp.fixedLen += n
			maxLen += rMax
		}
		pats[pi] = fp
		minFixed = min(minFixed, fp.fixedLen)
		maxBytes = max(maxBytes, maxLen)
	}

	// Allowed bytes for each pattern at each byte offset of its fixed layout.
	limit := min(minFixed, 16)
	allowed := make([][][256]bool, len(pats))
	for pi, fp := range pats {
		allowed[pi] = make([][256]bool, limit)
		off := 0
		for _, r := range fp.runes {
			for k := 0; k < r.n && off+k < limit; k++ {
				for _, e := range r.encs {
					allowed[pi][off+k][byte(e>>(8*k))] = true
				}
			}
			off += r.n
		}
	}

	fpLen := min(minFixed, 3)
	offs := pickFoldOffsets(allowed, limit, fpLen)
	maxOff := 0
	for i := range fpLen {
		maxOff = max(maxOff, offs[i])
	}
	t := &Teddy{
		fpOff:          offs,
		maxFPOff:       maxOff,
		fingerprintLen: fpLen,
		minLen:         minFixed,
		unicodeFold:    true,
		foldPats:       pats,
		oddLead:        oddLead,
		maxPatBytes:    maxBytes,
	}
	numBuckets := 8
	if hasOdd {
		numBuckets = 7
		t.escapeBit = 1 << 7
		for b := range 256 {
			if oddLead[b] {
				t.loMasks[0][b&0x0F] |= t.escapeBit
				t.hiMasks[0][b>>4] |= t.escapeBit
			}
		}
		for lane := 1; lane < fpLen; lane++ {
			for k := range 16 {
				t.loMasks[lane][k] |= t.escapeBit
				t.hiMasks[lane][k] |= t.escapeBit
			}
		}
	}
	for pi, fp := range pats {
		bucket := pi % numBuckets
		bit := byte(1 << bucket)
		t.buckets[bucket] = append(t.buckets[bucket], teddyEntry{fold: fp})
		for lane := range fpLen {
			for b := range 256 {
				if allowed[pi][offs[lane]][b] {
					t.loMasks[lane][b&0x0F] |= bit
					t.hiMasks[lane][b>>4] |= bit
				}
			}
		}
	}
	return t
}

// foldByteCost estimates how often a byte occurs in text: UTF-8 lead bytes repeat on
// every character of a script, continuation bytes are spread over a script's letters.
func foldByteCost(b byte) int {
	switch {
	case b < 0x80:
		return int(byteFreq[b])
	case b < 0xC0:
		return int(contByteCost[b])
	default:
		return 400
	}
}

// contByteCost ranks UTF-8 continuation bytes, on the same scale as byteFreq. Most
// scripts get a flat low cost; Cyrillic, whose letters all share the lead bytes
// 0xD0/0xD1, is weighted by approximate Russian letter frequency so that lanes avoid
// the second bytes of о, е, а and prefer those of rare letters.
var contByteCost = func() (c [256]uint16) {
	for b := 0x80; b < 0xC0; b++ {
		c[b] = 10
	}
	// Approximate Russian letter frequencies, in hundredths of a percent.
	freq := map[rune]int{
		'о': 1097, 'е': 845, 'а': 801, 'и': 735, 'н': 670, 'т': 626, 'с': 547, 'р': 473,
		'в': 454, 'л': 440, 'к': 349, 'м': 321, 'д': 298, 'п': 281, 'у': 262, 'я': 201,
		'ы': 190, 'ь': 174, 'г': 170, 'з': 165, 'б': 159, 'ч': 144, 'й': 121, 'х': 97,
		'ж': 94, 'ш': 73, 'ю': 64, 'ц': 48, 'щ': 36, 'э': 32, 'ф': 26, 'ъ': 4, 'ё': 4,
	}
	var enc [utf8.UTFMax]byte
	for r, f := range freq {
		utf8.EncodeRune(enc[:], r)
		c[enc[1]] += uint16(f / 5) // lowercase: 'о' adds ~220
		utf8.EncodeRune(enc[:], unicode.ToUpper(r))
		c[enc[1]] += uint16(f / 100) // capitals are far rarer
	}
	return c
}()

// pickFoldOffsets picks the fpLen byte offsets whose allowed byte sets are rarest.
func pickFoldOffsets(allowed [][][256]bool, limit, fpLen int) [3]int {
	cost := make([]int, limit)
	for o := range limit {
		for pi := range allowed {
			for b := range 256 {
				if allowed[pi][o][b] {
					cost[o] += foldByteCost(byte(b))
				}
			}
		}
	}
	var offs [3]int
	used := make([]bool, limit)
	for k := range fpLen {
		best := -1
		for o := range limit {
			if !used[o] && (best < 0 || cost[o] < cost[best]) {
				best = o
			}
		}
		used[best] = true
		offs[k] = best
	}
	for i := range fpLen {
		for j := i + 1; j < fpLen; j++ {
			if offs[j] < offs[i] {
				offs[i], offs[j] = offs[j], offs[i]
			}
		}
	}
	return offs
}

// genericAt returns the length of a full fold-aware match of any pattern at s, or -1.
// Patterns are tried in order, as verifyBuckets does.
func (t *Teddy) genericAt(h []byte, s int) int {
	for _, fp := range t.foldPats {
		if ml := matchFoldUTF8Prefix(h[s:], fp.all); ml >= 0 {
			return ml
		}
	}
	return -1
}

// verifyEscape handles an escape-bucket candidate at pos: the byte at e = pos+fpOff[0]
// may lead a different-length variant, so any match containing it starts in
// [e-maxPatBytes+1, e]. Every position before pos has already been ruled out and
// genericAt finds fixed-layout matches too, so the first hit scanning that range in
// order is the leftmost match.
func (t *Teddy) verifyEscape(h []byte, pos int) (int, int) {
	e := pos + t.fpOff[0]
	if e >= len(h) || !t.oddLead[h[e]] {
		return -1, 0 // nibble false positive
	}
	for s := max(0, e-t.maxPatBytes+1); s <= e; s++ {
		if ml := t.genericAt(h, s); ml >= 0 {
			return s, ml
		}
	}
	return -1, 0
}

// findWithEscape is Find when an escape bucket is in use. The SIMD and scalar scans see
// lead bytes only at candidate+fpOff[0], so lead bytes before fpOff[0] and after the
// last candidate position are checked here.
func (t *Teddy) findWithEscape(h []byte) (int, int) {
	n := len(h)
	o := t.fpOff[0]
	if n < t.minLen+o {
		// Too short for the scan to see any lead byte: check every start.
		for s := range n {
			if ml := t.genericAt(h, s); ml >= 0 {
				return s, ml
			}
		}
		return -1, 0
	}
	for e := range o {
		if t.oddLead[h[e]] {
			for s := 0; s <= e; s++ {
				if ml := t.genericAt(h, s); ml >= 0 {
					return s, ml
				}
			}
		}
	}
	p, pl := t.findFixed(h)
	// Lead bytes the scan did not see: past its last candidate n-minLen if it found
	// nothing, or past the match p if it stopped there. A match containing one starts
	// at most maxPatBytes-1 bytes before it, and only starts before p matter.
	from, to := n-t.minLen+o+1, n
	if p >= 0 {
		from, to = p+o+1, min(n, p+t.maxPatBytes)
	}
	for e := from; e < to; e++ {
		if !t.oddLead[h[e]] {
			continue
		}
		for s := max(0, e-t.maxPatBytes+1); s <= e && (p < 0 || s < p); s++ {
			if ml := t.genericAt(h, s); ml >= 0 {
				return s, ml
			}
		}
	}
	return p, pl
}
