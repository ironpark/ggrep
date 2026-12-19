//go:build !goexperiment.simd

package simdsearch

import "bytes"

const (
	// SIMDBackend describes the active search backend when built without GOEXPERIMENT=simd.
	SIMDBackend = "pure-go"
)

// IndexByte returns the index of the first instance of c in haystack, or -1 if not present.
func IndexByte(haystack []byte, c byte) int {
	return bytes.IndexByte(haystack, c)
}

// IndexByte2 returns the index of the first instance of either c1 or c2 in haystack, or -1.
func IndexByte2(haystack []byte, c1, c2 byte) int {
	for i, b := range haystack {
		if b == c1 || b == c2 {
			return i
		}
	}
	return -1
}

// IndexByte3 returns the index of the first instance of c1, c2, or c3 in haystack, or -1.
func IndexByte3(haystack []byte, c1, c2, c3 byte) int {
	for i, b := range haystack {
		if b == c1 || b == c2 || b == c3 {
			return i
		}
	}
	return -1
}

// LastIndexByte returns the index of the last instance of c in haystack, or -1 if not present.
func LastIndexByte(haystack []byte, c byte) int {
	return bytes.LastIndexByte(haystack, c)
}

// CountByte counts all occurrences of byte c in haystack.
func CountByte(haystack []byte, c byte) int {
	return bytes.Count(haystack, []byte{c})
}

// IndexRange returns the first index of a byte in [lo, hi] (inclusive), or -1.
func IndexRange(haystack []byte, lo, hi byte) int {
	span := hi - lo
	for i, b := range haystack {
		if b-lo <= span {
			return i
		}
	}
	return -1
}

// IndexNonASCII returns the index of the first byte >= 0x80 in haystack, or -1 if all bytes are ASCII.
func IndexNonASCII(haystack []byte) int {
	for i, b := range haystack {
		if b >= 0x80 {
			return i
		}
	}
	return -1
}

func indexASCIISetSIMD(haystack []byte, loLUT *[16]byte) int {
	for i, b := range haystack {
		if b < 128 && (loLUT[b&0x0F]&(1<<(b>>4))) != 0 {
			return i
		}
	}
	return -1
}

func memmemSIMD(haystack, needle []byte, rare1Idx, rare2Idx int) int {
	return bytes.Index(haystack, needle)
}

func memmemCaseFoldSIMD(haystack, needleLower []byte, rare1Idx, rare2Idx int) int {
	nLen := len(needleLower)
	hLen := len(haystack)
	if nLen == 0 {
		return 0
	}
	if hLen < nLen {
		return -1
	}
	if nLen == 1 {
		b := needleLower[0]
		if b >= 'a' && b <= 'z' {
			return IndexByte2(haystack, b, b&^0x20)
		}
		return IndexByte(haystack, b)
	}
	r1 := needleLower[rare1Idx]
	r2 := needleLower[rare2Idx]
	end := hLen - nLen + 1
	for i := range end {
		if toLowerASCII(haystack[i+rare1Idx]) == r1 && toLowerASCII(haystack[i+rare2Idx]) == r2 {
			if equalFoldASCII(haystack[i:i+nLen], needleLower) {
				return i
			}
		}
	}
	return -1
}

func (t *Teddy) find1SIMD(haystack []byte) (int, int) {
	return t.findScalar(haystack, 0)
}

func (t *Teddy) find2SIMD(haystack []byte) (int, int) {
	return t.findScalar(haystack, 0)
}

func (t *Teddy) find3SIMD(haystack []byte) (int, int) {
	return t.findScalar(haystack, 0)
}
