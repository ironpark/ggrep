package simdsearch

import "bytes"

// ContainsZeroByte returns true if buf contains a NUL byte (0x00).
// Used for fast ripgrep-compatible binary file detection.
func ContainsZeroByte(buf []byte) bool {
	return IndexByte(buf, 0) >= 0
}

// bytesEqual compares two equal-length byte slices quickly.
func bytesEqual(a, b []byte) bool {
	return bytes.Equal(a, b)
}

// equalFoldASCII compares a against bLower (where bLower already has ASCII letters lowercased).
// Caller guarantees len(a) == len(bLower).
func equalFoldASCII(a, bLower []byte) bool {
	for i := 0; i < len(bLower); i++ {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c |= 0x20
		}
		if c != bLower[i] {
			return false
		}
	}
	return true
}

// Memmem is a precomputed SIMD substring searcher using the two-rarest-bytes algorithm.
type Memmem struct {
	needle          []byte
	rare1Idx        int
	rare2Idx        int
	caseInsensitive bool
}

// NewMemmem compiles a SIMD substring searcher for needle.
// If caseInsensitive is true, needle must be pure ASCII (or ASCII-folded matching is desired).
func NewMemmem(needle []byte, caseInsensitive bool) *Memmem {
	n := make([]byte, len(needle))
	if caseInsensitive {
		for i, b := range needle {
			n[i] = toLowerASCII(b)
		}
	} else {
		copy(n, needle)
	}
	m := &Memmem{
		needle:          n,
		caseInsensitive: caseInsensitive,
	}
	if len(n) >= 2 {
		m.rare1Idx, m.rare2Idx = pickRareBytes(n, caseInsensitive)
	}
	return m
}

// Find returns the index of the first occurrence of the needle in haystack, or -1.
func (m *Memmem) Find(haystack []byte) int {
	if len(m.needle) == 0 {
		return 0
	}
	if m.caseInsensitive {
		return memmemCaseFoldSIMD(haystack, m.needle, m.rare1Idx, m.rare2Idx)
	}
	return memmemSIMD(haystack, m.needle, m.rare1Idx, m.rare2Idx)
}

// NeedleLen returns the byte length of the needle.
func (m *Memmem) NeedleLen() int {
	return len(m.needle)
}

// ASCIISet represents an arbitrary set of ASCII bytes (0..127) accelerated by SIMD TBL/VPSHUFB.
type ASCIISet struct {
	loLUT   [16]byte
	isRange bool
	lo, hi  byte
	single  bool
	c1, c2  byte
	count   int
}

// NewASCIISet builds a SIMD-accelerated searcher for the given ASCII bytes.
func NewASCIISet(chars []byte) *ASCIISet {
	s := &ASCIISet{}
	var seen [128]bool
	minB, maxB := byte(127), byte(0)
	for _, b := range chars {
		if b >= 128 {
			continue
		}
		if !seen[b] {
			seen[b] = true
			s.count++
			if s.count == 1 {
				s.c1 = b
			} else if s.count == 2 {
				s.c2 = b
			}
			if b < minB {
				minB = b
			}
			if b > maxB {
				maxB = b
			}
			s.loLUT[b&0x0F] |= 1 << (b >> 4)
		}
	}
	if s.count == 1 {
		s.single = true
	} else if s.count > 2 && int(maxB-minB)+1 == s.count {
		s.isRange = true
		s.lo = minB
		s.hi = maxB
	}
	return s
}

// Find returns the index of the first byte in haystack belonging to the set, or -1.
func (s *ASCIISet) Find(haystack []byte) int {
	switch {
	case s.count == 0:
		return -1
	case s.single:
		return IndexByte(haystack, s.c1)
	case s.count == 2:
		return IndexByte2(haystack, s.c1, s.c2)
	case s.isRange:
		return IndexRange(haystack, s.lo, s.hi)
	default:
		return indexASCIISetSIMD(haystack, &s.loLUT)
	}
}
