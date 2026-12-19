//go:build amd64 && goexperiment.simd

package simdsearch

import (
	"bytes"
	"math/bits"
	"simd/archsimd"
	"unsafe"
)

const (
	// SIMDBackend describes the active hardware SIMD backend.
	SIMDBackend = "amd64-avx2"
)

var (
	hasAVX2   = archsimd.X86.AVX2()
	hasAVX512 = archsimd.X86.AVX512() // F && CD && BW && DQ && VL
)

// IndexByte returns the index of the first instance of c in haystack, or -1 if not present.
// Uses runtime AVX-512 when available, falling back to stdlib bytes.IndexByte (AVX2/SSE2 asm).
func IndexByte(haystack []byte, c byte) int {
	n := len(haystack)
	if hasAVX512 && n >= 64 {
		vc := archsimd.BroadcastUint8x64(c)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+128 <= n {
			v0 := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			v1 := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+64)))
			if b0 := v0.Equal(vc).ToBits(); b0 != 0 {
				return i + bits.TrailingZeros64(b0)
			}
			if b1 := v1.Equal(vc).ToBits(); b1 != 0 {
				return i + 64 + bits.TrailingZeros64(b1)
			}
			i += 128
		}
		for i+64 <= n {
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			if b := v.Equal(vc).ToBits(); b != 0 {
				return i + bits.TrailingZeros64(b)
			}
			i += 64
		}
		if i < n {
			tail := n - 64
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, tail)))
			if b := v.Equal(vc).ToBits(); b != 0 {
				return tail + bits.TrailingZeros64(b)
			}
		}
		return -1
	}
	return bytes.IndexByte(haystack, c)
}

// IndexByte2 returns the index of the first instance of either c1 or c2 in haystack, or -1.
func IndexByte2(haystack []byte, c1, c2 byte) int {
	n := len(haystack)
	if n == 0 {
		return -1
	}
	if hasAVX512 && n >= 64 {
		vc1 := archsimd.BroadcastUint8x64(c1)
		vc2 := archsimd.BroadcastUint8x64(c2)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+64 <= n {
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			if b := v.Equal(vc1).Or(v.Equal(vc2)).ToBits(); b != 0 {
				return i + bits.TrailingZeros64(b)
			}
			i += 64
		}
		if i < n {
			tail := n - 64
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, tail)))
			if b := v.Equal(vc1).Or(v.Equal(vc2)).ToBits(); b != 0 {
				return tail + bits.TrailingZeros64(b)
			}
		}
		return -1
	}
	if hasAVX2 && n >= 32 {
		vc1 := archsimd.BroadcastUint8x32(c1)
		vc2 := archsimd.BroadcastUint8x32(c2)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+32 <= n {
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i)))
			if b := v.Equal(vc1).Or(v.Equal(vc2)).ToBits(); b != 0 {
				return i + bits.TrailingZeros32(b)
			}
			i += 32
		}
		if i < n {
			tail := n - 32
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, tail)))
			if b := v.Equal(vc1).Or(v.Equal(vc2)).ToBits(); b != 0 {
				return tail + bits.TrailingZeros32(b)
			}
		}
		return -1
	}
	for i := 0; i < n; i++ {
		if haystack[i] == c1 || haystack[i] == c2 {
			return i
		}
	}
	return -1
}

// IndexByte3 returns the index of the first instance of c1, c2, or c3 in haystack, or -1.
func IndexByte3(haystack []byte, c1, c2, c3 byte) int {
	n := len(haystack)
	if n == 0 {
		return -1
	}
	if hasAVX512 && n >= 64 {
		vc1 := archsimd.BroadcastUint8x64(c1)
		vc2 := archsimd.BroadcastUint8x64(c2)
		vc3 := archsimd.BroadcastUint8x64(c3)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+64 <= n {
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			if b := v.Equal(vc1).Or(v.Equal(vc2)).Or(v.Equal(vc3)).ToBits(); b != 0 {
				return i + bits.TrailingZeros64(b)
			}
			i += 64
		}
		if i < n {
			tail := n - 64
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, tail)))
			if b := v.Equal(vc1).Or(v.Equal(vc2)).Or(v.Equal(vc3)).ToBits(); b != 0 {
				return tail + bits.TrailingZeros64(b)
			}
		}
		return -1
	}
	if hasAVX2 && n >= 32 {
		vc1 := archsimd.BroadcastUint8x32(c1)
		vc2 := archsimd.BroadcastUint8x32(c2)
		vc3 := archsimd.BroadcastUint8x32(c3)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+32 <= n {
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i)))
			if b := v.Equal(vc1).Or(v.Equal(vc2)).Or(v.Equal(vc3)).ToBits(); b != 0 {
				return i + bits.TrailingZeros32(b)
			}
			i += 32
		}
		if i < n {
			tail := n - 32
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, tail)))
			if b := v.Equal(vc1).Or(v.Equal(vc2)).Or(v.Equal(vc3)).ToBits(); b != 0 {
				return tail + bits.TrailingZeros32(b)
			}
		}
		return -1
	}
	for i := 0; i < n; i++ {
		b := haystack[i]
		if b == c1 || b == c2 || b == c3 {
			return i
		}
	}
	return -1
}

// LastIndexByte returns the index of the last instance of c in haystack, or -1 if not present.
func LastIndexByte(haystack []byte, c byte) int {
	n := len(haystack)
	if n == 0 {
		return -1
	}
	if hasAVX512 && n >= 64 {
		vc := archsimd.BroadcastUint8x64(c)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := n
		for i >= 64 {
			i -= 64
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			if b := v.Equal(vc).ToBits(); b != 0 {
				return i + 63 - bits.LeadingZeros64(b)
			}
		}
		for j := i - 1; j >= 0; j-- {
			if haystack[j] == c {
				return j
			}
		}
		return -1
	}
	if hasAVX2 && n >= 32 {
		vc := archsimd.BroadcastUint8x32(c)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := n
		for i >= 32 {
			i -= 32
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i)))
			if b := v.Equal(vc).ToBits(); b != 0 {
				return i + 31 - bits.LeadingZeros32(b)
			}
		}
		for j := i - 1; j >= 0; j-- {
			if haystack[j] == c {
				return j
			}
		}
		return -1
	}
	for i := n - 1; i >= 0; i-- {
		if haystack[i] == c {
			return i
		}
	}
	return -1
}

// CountByte counts all occurrences of byte c in haystack.
// Uses runtime AVX-512 when available, falling back to stdlib bytes.Count (AVX2/POPCNT asm).
func CountByte(haystack []byte, c byte) int {
	n := len(haystack)
	if hasAVX512 && n >= 64 {
		vc := archsimd.BroadcastUint8x64(c)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		total := 0
		i := 0
		for i+128 <= n {
			v0 := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			v1 := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+64)))
			total += bits.OnesCount64(v0.Equal(vc).ToBits()) + bits.OnesCount64(v1.Equal(vc).ToBits())
			i += 128
		}
		for i+64 <= n {
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			total += bits.OnesCount64(v.Equal(vc).ToBits())
			i += 64
		}
		for ; i < n; i++ {
			if haystack[i] == c {
				total++
			}
		}
		return total
	}
	return bytes.Count(haystack, []byte{c})
}

// IndexRange returns the first index of a byte in [lo, hi] (inclusive), or -1.
func IndexRange(haystack []byte, lo, hi byte) int {
	n := len(haystack)
	if n == 0 {
		return -1
	}
	span := hi - lo
	if hasAVX512 && n >= 64 {
		vLo := archsimd.BroadcastUint8x64(lo)
		vSpan := archsimd.BroadcastUint8x64(span)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+64 <= n {
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			if b := v.Sub(vLo).LessEqual(vSpan).ToBits(); b != 0 {
				return i + bits.TrailingZeros64(b)
			}
			i += 64
		}
		if i < n {
			tail := n - 64
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, tail)))
			if b := v.Sub(vLo).LessEqual(vSpan).ToBits(); b != 0 {
				return tail + bits.TrailingZeros64(b)
			}
		}
		return -1
	}
	if hasAVX2 && n >= 32 {
		vLo := archsimd.BroadcastUint8x32(lo)
		vSpan := archsimd.BroadcastUint8x32(span)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+32 <= n {
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i)))
			if b := v.Sub(vLo).LessEqual(vSpan).ToBits(); b != 0 {
				return i + bits.TrailingZeros32(b)
			}
			i += 32
		}
		if i < n {
			tail := n - 32
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, tail)))
			if b := v.Sub(vLo).LessEqual(vSpan).ToBits(); b != 0 {
				return tail + bits.TrailingZeros32(b)
			}
		}
		return -1
	}
	for i := 0; i < n; i++ {
		if haystack[i]-lo <= span {
			return i
		}
	}
	return -1
}

// IndexNonASCII returns the index of the first byte >= 0x80 in haystack, or -1 if all bytes are ASCII.
func IndexNonASCII(haystack []byte) int {
	n := len(haystack)
	if n == 0 {
		return -1
	}
	if hasAVX512 && n >= 64 {
		v80 := archsimd.BroadcastUint8x64(0x80)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+64 <= n {
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			if b := v.GreaterEqual(v80).ToBits(); b != 0 {
				return i + bits.TrailingZeros64(b)
			}
			i += 64
		}
		if i < n {
			tail := n - 64
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, tail)))
			if b := v.GreaterEqual(v80).ToBits(); b != 0 {
				return tail + bits.TrailingZeros64(b)
			}
		}
		return -1
	}
	if hasAVX2 && n >= 32 {
		v80 := archsimd.BroadcastUint8x32(0x80)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+32 <= n {
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i)))
			if b := v.GreaterEqual(v80).ToBits(); b != 0 {
				return i + bits.TrailingZeros32(b)
			}
			i += 32
		}
		if i < n {
			tail := n - 32
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, tail)))
			if b := v.GreaterEqual(v80).ToBits(); b != 0 {
				return tail + bits.TrailingZeros32(b)
			}
		}
		return -1
	}
	for i := 0; i < n; i++ {
		if haystack[i] >= 0x80 {
			return i
		}
	}
	return -1
}

var asciiHiBitLUT32 = [32]byte{
	1, 2, 4, 8, 16, 32, 64, 128, 0, 0, 0, 0, 0, 0, 0, 0,
	1, 2, 4, 8, 16, 32, 64, 128, 0, 0, 0, 0, 0, 0, 0, 0,
}

var asciiHiBitLUT64 = [64]byte{
	1, 2, 4, 8, 16, 32, 64, 128, 0, 0, 0, 0, 0, 0, 0, 0,
	1, 2, 4, 8, 16, 32, 64, 128, 0, 0, 0, 0, 0, 0, 0, 0,
	1, 2, 4, 8, 16, 32, 64, 128, 0, 0, 0, 0, 0, 0, 0, 0,
	1, 2, 4, 8, 16, 32, 64, 128, 0, 0, 0, 0, 0, 0, 0, 0,
}

func dup16To32(src *[16]byte) [32]byte {
	var dst [32]byte
	copy(dst[:16], src[:])
	copy(dst[16:], src[:])
	return dst
}

func dup16To64(src *[16]byte) [64]byte {
	var dst [64]byte
	copy(dst[0:16], src[:])
	copy(dst[16:32], src[:])
	copy(dst[32:48], src[:])
	copy(dst[48:64], src[:])
	return dst
}

func indexASCIISetSIMD(haystack []byte, loLUT *[16]byte) int {
	n := len(haystack)
	if hasAVX512 && n >= 64 {
		lo64 := dup16To64(loLUT)
		vLoLUT := archsimd.LoadUint8x64Array(&lo64)
		vHiLUT := archsimd.LoadUint8x64Array(&asciiHiBitLUT64)
		v0F := archsimd.BroadcastUint8x64(0x0F)
		vZero := archsimd.BroadcastUint8x64(0)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+64 <= n {
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i)))
			loNib := v.And(v0F).BitsToInt8()
			hiNib := v.AsUint16x32().ShiftAllRight(4).AsUint8x64().And(v0F).BitsToInt8()
			h := vLoLUT.PermuteOrZeroGrouped(loNib).And(vHiLUT.PermuteOrZeroGrouped(hiNib))
			if b := h.NotEqual(vZero).ToBits(); b != 0 {
				return i + bits.TrailingZeros64(b)
			}
			i += 64
		}
		for ; i < n; i++ {
			b := haystack[i]
			if b < 128 && (loLUT[b&0x0F]&(1<<(b>>4))) != 0 {
				return i
			}
		}
		return -1
	}
	if hasAVX2 && n >= 32 {
		lo32 := dup16To32(loLUT)
		vLoLUT := archsimd.LoadUint8x32Array(&lo32)
		vHiLUT := archsimd.LoadUint8x32Array(&asciiHiBitLUT32)
		v0F := archsimd.BroadcastUint8x32(0x0F)
		vZero := archsimd.BroadcastUint8x32(0)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+32 <= n {
			v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i)))
			loNib := v.And(v0F).BitsToInt8()
			hiNib := v.AsUint16x16().ShiftAllRight(4).AsUint8x32().And(v0F).BitsToInt8()
			h := vLoLUT.PermuteOrZeroGrouped(loNib).And(vHiLUT.PermuteOrZeroGrouped(hiNib))
			if b := h.NotEqual(vZero).ToBits(); b != 0 {
				return i + bits.TrailingZeros32(b)
			}
			i += 32
		}
		for ; i < n; i++ {
			b := haystack[i]
			if b < 128 && (loLUT[b&0x0F]&(1<<(b>>4))) != 0 {
				return i
			}
		}
		return -1
	}
	for i := 0; i < n; i++ {
		b := haystack[i]
		if b < 128 && (loLUT[b&0x0F]&(1<<(b>>4))) != 0 {
			return i
		}
	}
	return -1
}

func memmemSIMD(haystack, needle []byte, rare1Idx, rare2Idx int) int {
	nLen := len(needle)
	hLen := len(haystack)
	if nLen == 0 {
		return 0
	}
	if hLen < nLen {
		return -1
	}
	if nLen == 1 {
		return IndexByte(haystack, needle[0])
	}

	maxRare := rare1Idx
	if rare2Idx > maxRare {
		maxRare = rare2Idx
	}
	end := hLen - nLen + 1
	i := 0

	if hasAVX512 && end >= 64 {
		vR1 := archsimd.BroadcastUint8x64(needle[rare1Idx])
		vR2 := archsimd.BroadcastUint8x64(needle[rare2Idx])
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		for i+64 <= end && i+maxRare+64 <= hLen {
			a := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+rare1Idx)))
			b := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+rare2Idx)))
			mask := a.Equal(vR1).And(b.Equal(vR2)).ToBits()
			for mask != 0 {
				off := bits.TrailingZeros64(mask)
				pos := i + off
				if bytesEqual(haystack[pos:pos+nLen], needle) {
					return pos
				}
				mask &= mask - 1
			}
			i += 64
		}
	} else if hasAVX2 && end >= 32 {
		vR1 := archsimd.BroadcastUint8x32(needle[rare1Idx])
		vR2 := archsimd.BroadcastUint8x32(needle[rare2Idx])
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		for i+32 <= end && i+maxRare+32 <= hLen {
			a := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+rare1Idx)))
			b := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+rare2Idx)))
			mask := a.Equal(vR1).And(b.Equal(vR2)).ToBits()
			for mask != 0 {
				off := bits.TrailingZeros32(mask)
				pos := i + off
				if bytesEqual(haystack[pos:pos+nLen], needle) {
					return pos
				}
				mask &= mask - 1
			}
			i += 32
		}
	}

	r1 := needle[rare1Idx]
	r2 := needle[rare2Idx]
	for ; i < end; i++ {
		if haystack[i+rare1Idx] == r1 && haystack[i+rare2Idx] == r2 {
			if bytesEqual(haystack[i:i+nLen], needle) {
				return i
			}
		}
	}
	return -1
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
	r1Letter := r1 >= 'a' && r1 <= 'z'
	r2Letter := r2 >= 'a' && r2 <= 'z'
	maxRare := rare1Idx
	if rare2Idx > maxRare {
		maxRare = rare2Idx
	}
	end := hLen - nLen + 1
	i := 0

	if hasAVX512 && end >= 64 {
		vR1 := archsimd.BroadcastUint8x64(r1)
		vR2 := archsimd.BroadcastUint8x64(r2)
		v20 := archsimd.BroadcastUint8x64(0x20)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		for i+64 <= end && i+maxRare+64 <= hLen {
			a := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+rare1Idx)))
			b := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+rare2Idx)))
			if r1Letter {
				a = a.Or(v20)
			}
			if r2Letter {
				b = b.Or(v20)
			}
			mask := a.Equal(vR1).And(b.Equal(vR2)).ToBits()
			for mask != 0 {
				off := bits.TrailingZeros64(mask)
				pos := i + off
				if equalFoldASCII(haystack[pos:pos+nLen], needleLower) {
					return pos
				}
				mask &= mask - 1
			}
			i += 64
		}
	} else if hasAVX2 && end >= 32 {
		vR1 := archsimd.BroadcastUint8x32(r1)
		vR2 := archsimd.BroadcastUint8x32(r2)
		v20 := archsimd.BroadcastUint8x32(0x20)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		for i+32 <= end && i+maxRare+32 <= hLen {
			a := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+rare1Idx)))
			b := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+rare2Idx)))
			if r1Letter {
				a = a.Or(v20)
			}
			if r2Letter {
				b = b.Or(v20)
			}
			mask := a.Equal(vR1).And(b.Equal(vR2)).ToBits()
			for mask != 0 {
				off := bits.TrailingZeros32(mask)
				pos := i + off
				if equalFoldASCII(haystack[pos:pos+nLen], needleLower) {
					return pos
				}
				mask &= mask - 1
			}
			i += 32
		}
	}

	for ; i < end; i++ {
		if toLowerASCII(haystack[i+rare1Idx]) == r1 && toLowerASCII(haystack[i+rare2Idx]) == r2 {
			if equalFoldASCII(haystack[i:i+nLen], needleLower) {
				return i
			}
		}
	}
	return -1
}

func (t *Teddy) find1SIMD(haystack []byte) (int, int) {
	n := len(haystack)
	off0 := t.fpOff[0]
	if hasAVX512 && n >= off0+64 {
		lo64 := dup16To64(&t.loMasks[0])
		hi64 := dup16To64(&t.hiMasks[0])
		lo0 := archsimd.LoadUint8x64Array(&lo64)
		hi0 := archsimd.LoadUint8x64Array(&hi64)
		v0F := archsimd.BroadcastUint8x64(0x0F)
		vZero := archsimd.BroadcastUint8x64(0)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+off0+64 <= n {
			v := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+off0)))
			loNib := v.And(v0F).BitsToInt8()
			hiNib := v.AsUint16x32().ShiftAllRight(4).AsUint8x64().And(v0F).BitsToInt8()
			c := lo0.PermuteOrZeroGrouped(loNib).And(hi0.PermuteOrZeroGrouped(hiNib))
			if b := c.NotEqual(vZero).ToBits(); b != 0 {
				if pos, patLen := t.verifyVec64(haystack, i, c, b); pos >= 0 {
					return pos, patLen
				}
			}
			i += 64
		}
		return t.findScalar(haystack, i)
	}
	if !hasAVX2 || n < off0+32 {
		return t.findScalar(haystack, 0)
	}
	lo32 := dup16To32(&t.loMasks[0])
	hi32 := dup16To32(&t.hiMasks[0])
	lo0 := archsimd.LoadUint8x32Array(&lo32)
	hi0 := archsimd.LoadUint8x32Array(&hi32)
	v0F := archsimd.BroadcastUint8x32(0x0F)
	vZero := archsimd.BroadcastUint8x32(0)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0
	for i+off0+32 <= n {
		v := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+off0)))
		loNib := v.And(v0F).BitsToInt8()
		hiNib := v.AsUint16x16().ShiftAllRight(4).AsUint8x32().And(v0F).BitsToInt8()
		c := lo0.PermuteOrZeroGrouped(loNib).And(hi0.PermuteOrZeroGrouped(hiNib))
		if b := c.NotEqual(vZero).ToBits(); b != 0 {
			if pos, patLen := t.verifyVec32(haystack, i, c, b); pos >= 0 {
				return pos, patLen
			}
		}
		i += 32
	}
	return t.findScalar(haystack, i)
}

func (t *Teddy) find2SIMD(haystack []byte) (int, int) {
	n := len(haystack)
	off0, off1 := t.fpOff[0], t.fpOff[1]
	maxOff := t.maxFPOff
	if hasAVX512 && n >= maxOff+64 {
		lo0Arr, hi0Arr := dup16To64(&t.loMasks[0]), dup16To64(&t.hiMasks[0])
		lo1Arr, hi1Arr := dup16To64(&t.loMasks[1]), dup16To64(&t.hiMasks[1])
		lo0, hi0 := archsimd.LoadUint8x64Array(&lo0Arr), archsimd.LoadUint8x64Array(&hi0Arr)
		lo1, hi1 := archsimd.LoadUint8x64Array(&lo1Arr), archsimd.LoadUint8x64Array(&hi1Arr)
		v0F := archsimd.BroadcastUint8x64(0x0F)
		vZero := archsimd.BroadcastUint8x64(0)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+maxOff+64 <= n {
			va := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+off0)))
			vb := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+off1)))
			loA := va.And(v0F).BitsToInt8()
			hiA := va.AsUint16x32().ShiftAllRight(4).AsUint8x64().And(v0F).BitsToInt8()
			loB := vb.And(v0F).BitsToInt8()
			hiB := vb.AsUint16x32().ShiftAllRight(4).AsUint8x64().And(v0F).BitsToInt8()
			c := lo0.PermuteOrZeroGrouped(loA).And(hi0.PermuteOrZeroGrouped(hiA)).
				And(lo1.PermuteOrZeroGrouped(loB).And(hi1.PermuteOrZeroGrouped(hiB)))
			if b := c.NotEqual(vZero).ToBits(); b != 0 {
				if pos, patLen := t.verifyVec64(haystack, i, c, b); pos >= 0 {
					return pos, patLen
				}
			}
			i += 64
		}
		return t.findScalar(haystack, i)
	}
	if !hasAVX2 || n < maxOff+32 {
		return t.findScalar(haystack, 0)
	}
	lo0Arr, hi0Arr := dup16To32(&t.loMasks[0]), dup16To32(&t.hiMasks[0])
	lo1Arr, hi1Arr := dup16To32(&t.loMasks[1]), dup16To32(&t.hiMasks[1])
	lo0, hi0 := archsimd.LoadUint8x32Array(&lo0Arr), archsimd.LoadUint8x32Array(&hi0Arr)
	lo1, hi1 := archsimd.LoadUint8x32Array(&lo1Arr), archsimd.LoadUint8x32Array(&hi1Arr)
	v0F := archsimd.BroadcastUint8x32(0x0F)
	vZero := archsimd.BroadcastUint8x32(0)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0
	for i+maxOff+32 <= n {
		va := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+off0)))
		vb := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+off1)))
		loA := va.And(v0F).BitsToInt8()
		hiA := va.AsUint16x16().ShiftAllRight(4).AsUint8x32().And(v0F).BitsToInt8()
		loB := vb.And(v0F).BitsToInt8()
		hiB := vb.AsUint16x16().ShiftAllRight(4).AsUint8x32().And(v0F).BitsToInt8()
		c := lo0.PermuteOrZeroGrouped(loA).And(hi0.PermuteOrZeroGrouped(hiA)).
			And(lo1.PermuteOrZeroGrouped(loB).And(hi1.PermuteOrZeroGrouped(hiB)))
		if b := c.NotEqual(vZero).ToBits(); b != 0 {
			if pos, patLen := t.verifyVec32(haystack, i, c, b); pos >= 0 {
				return pos, patLen
			}
		}
		i += 32
	}
	return t.findScalar(haystack, i)
}

func (t *Teddy) find3SIMD(haystack []byte) (int, int) {
	n := len(haystack)
	off0, off1, off2 := t.fpOff[0], t.fpOff[1], t.fpOff[2]
	maxOff := t.maxFPOff
	if hasAVX512 && n >= maxOff+64 {
		lo0Arr, hi0Arr := dup16To64(&t.loMasks[0]), dup16To64(&t.hiMasks[0])
		lo1Arr, hi1Arr := dup16To64(&t.loMasks[1]), dup16To64(&t.hiMasks[1])
		lo2Arr, hi2Arr := dup16To64(&t.loMasks[2]), dup16To64(&t.hiMasks[2])
		lo0, hi0 := archsimd.LoadUint8x64Array(&lo0Arr), archsimd.LoadUint8x64Array(&hi0Arr)
		lo1, hi1 := archsimd.LoadUint8x64Array(&lo1Arr), archsimd.LoadUint8x64Array(&hi1Arr)
		lo2, hi2 := archsimd.LoadUint8x64Array(&lo2Arr), archsimd.LoadUint8x64Array(&hi2Arr)
		v0F := archsimd.BroadcastUint8x64(0x0F)
		vZero := archsimd.BroadcastUint8x64(0)
		base := unsafe.Pointer(unsafe.SliceData(haystack))
		i := 0
		for i+maxOff+64 <= n {
			va := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+off0)))
			vb := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+off1)))
			vc := archsimd.LoadUint8x64Array((*[64]byte)(unsafe.Add(base, i+off2)))
			c := lo0.PermuteOrZeroGrouped(va.And(v0F).BitsToInt8()).
				And(hi0.PermuteOrZeroGrouped(va.AsUint16x32().ShiftAllRight(4).AsUint8x64().And(v0F).BitsToInt8())).
				And(lo1.PermuteOrZeroGrouped(vb.And(v0F).BitsToInt8())).
				And(hi1.PermuteOrZeroGrouped(vb.AsUint16x32().ShiftAllRight(4).AsUint8x64().And(v0F).BitsToInt8())).
				And(lo2.PermuteOrZeroGrouped(vc.And(v0F).BitsToInt8())).
				And(hi2.PermuteOrZeroGrouped(vc.AsUint16x32().ShiftAllRight(4).AsUint8x64().And(v0F).BitsToInt8()))
			if b := c.NotEqual(vZero).ToBits(); b != 0 {
				if pos, patLen := t.verifyVec64(haystack, i, c, b); pos >= 0 {
					return pos, patLen
				}
			}
			i += 64
		}
		return t.findScalar(haystack, i)
	}
	if !hasAVX2 || n < maxOff+32 {
		return t.findScalar(haystack, 0)
	}
	lo0Arr, hi0Arr := dup16To32(&t.loMasks[0]), dup16To32(&t.hiMasks[0])
	lo1Arr, hi1Arr := dup16To32(&t.loMasks[1]), dup16To32(&t.hiMasks[1])
	lo2Arr, hi2Arr := dup16To32(&t.loMasks[2]), dup16To32(&t.hiMasks[2])
	lo0, hi0 := archsimd.LoadUint8x32Array(&lo0Arr), archsimd.LoadUint8x32Array(&hi0Arr)
	lo1, hi1 := archsimd.LoadUint8x32Array(&lo1Arr), archsimd.LoadUint8x32Array(&hi1Arr)
	lo2, hi2 := archsimd.LoadUint8x32Array(&lo2Arr), archsimd.LoadUint8x32Array(&hi2Arr)
	v0F := archsimd.BroadcastUint8x32(0x0F)
	vZero := archsimd.BroadcastUint8x32(0)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0
	for i+maxOff+32 <= n {
		va := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+off0)))
		vb := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+off1)))
		vc := archsimd.LoadUint8x32Array((*[32]byte)(unsafe.Add(base, i+off2)))
		c := lo0.PermuteOrZeroGrouped(va.And(v0F).BitsToInt8()).
			And(hi0.PermuteOrZeroGrouped(va.AsUint16x16().ShiftAllRight(4).AsUint8x32().And(v0F).BitsToInt8())).
			And(lo1.PermuteOrZeroGrouped(vb.And(v0F).BitsToInt8())).
			And(hi1.PermuteOrZeroGrouped(vb.AsUint16x16().ShiftAllRight(4).AsUint8x32().And(v0F).BitsToInt8())).
			And(lo2.PermuteOrZeroGrouped(vc.And(v0F).BitsToInt8())).
			And(hi2.PermuteOrZeroGrouped(vc.AsUint16x16().ShiftAllRight(4).AsUint8x32().And(v0F).BitsToInt8()))
		if b := c.NotEqual(vZero).ToBits(); b != 0 {
			if pos, patLen := t.verifyVec32(haystack, i, c, b); pos >= 0 {
				return pos, patLen
			}
		}
		i += 32
	}
	return t.findScalar(haystack, i)
}

func (t *Teddy) verifyVec32(haystack []byte, base int, cand archsimd.Uint8x32, bitmask uint32) (int, int) {
	var buf [32]byte
	cand.StoreArray(&buf)
	for bitmask != 0 {
		off := bits.TrailingZeros32(bitmask)
		if mp, patLen := t.verifyBuckets(haystack, base+off, buf[off]); mp >= 0 {
			return mp, patLen
		}
		bitmask &= bitmask - 1
	}
	return -1, 0
}

func (t *Teddy) verifyVec64(haystack []byte, base int, cand archsimd.Uint8x64, bitmask uint64) (int, int) {
	var buf [64]byte
	cand.StoreArray(&buf)
	for bitmask != 0 {
		off := bits.TrailingZeros64(bitmask)
		if mp, patLen := t.verifyBuckets(haystack, base+off, buf[off]); mp >= 0 {
			return mp, patLen
		}
		bitmask &= bitmask - 1
	}
	return -1, 0
}
