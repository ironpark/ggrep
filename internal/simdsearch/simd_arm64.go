//go:build arm64

package simdsearch

import (
	"math/bits"
	"simd/archsimd"
	"unsafe"
)

const (
	// SIMDBackend describes the active hardware SIMD backend.
	SIMDBackend = "arm64-neon"
)

// firstNonZeroLane returns the index (0..15) of the first non-zero byte in u.
// Caller must ensure u has at least one non-zero byte.
func firstNonZeroLane(u archsimd.Uint8x16) int {
	q := u.ReshapeToUint64s()
	if lo := q.GetElem(0); lo != 0 {
		return bits.TrailingZeros64(lo) >> 3
	}
	return 8 + (bits.TrailingZeros64(q.GetElem(1)) >> 3)
}

// lastNonZeroLane returns the index (0..15) of the last non-zero byte in u.
// Caller must ensure u has at least one non-zero byte.
func lastNonZeroLane(u archsimd.Uint8x16) int {
	q := u.ReshapeToUint64s()
	if hi := q.GetElem(1); hi != 0 {
		return 15 - (bits.LeadingZeros64(hi) >> 3)
	}
	return 7 - (bits.LeadingZeros64(q.GetElem(0)) >> 3)
}

// IndexByte returns the index of the first instance of c in haystack, or -1 if not present.
func IndexByte(haystack []byte, c byte) int {
	n := len(haystack)
	if n == 0 {
		return -1
	}
	if n < 16 {
		for i := 0; i < n; i++ {
			if haystack[i] == c {
				return i
			}
		}
		return -1
	}

	vc := archsimd.BroadcastUint8x16(c)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	// 4x unrolled (64 bytes per iteration) NEON loop.
	for i+64 <= n {
		v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16)))
		v2 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+32)))
		v3 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+48)))

		m0 := v0.Equal(vc)
		m1 := v1.Equal(vc)
		m2 := v2.Equal(vc)
		m3 := v3.Equal(vc)

		any := m0.Or(m1).Or(m2).Or(m3)
		if any.ToInt8x16().ToBits().ReduceMax() != 0 {
			if u0 := m0.ToInt8x16().ToBits(); u0.ReduceMax() != 0 {
				return i + firstNonZeroLane(u0)
			}
			if u1 := m1.ToInt8x16().ToBits(); u1.ReduceMax() != 0 {
				return i + 16 + firstNonZeroLane(u1)
			}
			if u2 := m2.ToInt8x16().ToBits(); u2.ReduceMax() != 0 {
				return i + 32 + firstNonZeroLane(u2)
			}
			return i + 48 + firstNonZeroLane(m3.ToInt8x16().ToBits())
		}
		i += 64
	}

	for i+16 <= n {
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		u := v.Equal(vc).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return i + firstNonZeroLane(u)
		}
		i += 16
	}

	// Overlapping final 16-byte load (safe since n >= 16).
	if i < n {
		tail := n - 16
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, tail)))
		u := v.Equal(vc).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return tail + firstNonZeroLane(u)
		}
	}
	return -1
}

// IndexByte2 returns the index of the first instance of either c1 or c2 in haystack, or -1.
func IndexByte2(haystack []byte, c1, c2 byte) int {
	n := len(haystack)
	if n == 0 {
		return -1
	}
	if n < 16 {
		for i := 0; i < n; i++ {
			b := haystack[i]
			if b == c1 || b == c2 {
				return i
			}
		}
		return -1
	}

	vc1 := archsimd.BroadcastUint8x16(c1)
	vc2 := archsimd.BroadcastUint8x16(c2)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	for i+64 <= n {
		v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16)))
		v2 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+32)))
		v3 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+48)))

		m0 := v0.Equal(vc1).Or(v0.Equal(vc2))
		m1 := v1.Equal(vc1).Or(v1.Equal(vc2))
		m2 := v2.Equal(vc1).Or(v2.Equal(vc2))
		m3 := v3.Equal(vc1).Or(v3.Equal(vc2))

		if m0.Or(m1).Or(m2).Or(m3).ToInt8x16().ToBits().ReduceMax() != 0 {
			if u0 := m0.ToInt8x16().ToBits(); u0.ReduceMax() != 0 {
				return i + firstNonZeroLane(u0)
			}
			if u1 := m1.ToInt8x16().ToBits(); u1.ReduceMax() != 0 {
				return i + 16 + firstNonZeroLane(u1)
			}
			if u2 := m2.ToInt8x16().ToBits(); u2.ReduceMax() != 0 {
				return i + 32 + firstNonZeroLane(u2)
			}
			return i + 48 + firstNonZeroLane(m3.ToInt8x16().ToBits())
		}
		i += 64
	}

	for i+16 <= n {
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		u := v.Equal(vc1).Or(v.Equal(vc2)).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return i + firstNonZeroLane(u)
		}
		i += 16
	}

	if i < n {
		tail := n - 16
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, tail)))
		u := v.Equal(vc1).Or(v.Equal(vc2)).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return tail + firstNonZeroLane(u)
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
	if n < 16 {
		for i := 0; i < n; i++ {
			b := haystack[i]
			if b == c1 || b == c2 || b == c3 {
				return i
			}
		}
		return -1
	}

	vc1 := archsimd.BroadcastUint8x16(c1)
	vc2 := archsimd.BroadcastUint8x16(c2)
	vc3 := archsimd.BroadcastUint8x16(c3)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	for i+32 <= n {
		v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16)))

		m0 := v0.Equal(vc1).Or(v0.Equal(vc2)).Or(v0.Equal(vc3))
		m1 := v1.Equal(vc1).Or(v1.Equal(vc2)).Or(v1.Equal(vc3))

		if m0.Or(m1).ToInt8x16().ToBits().ReduceMax() != 0 {
			if u0 := m0.ToInt8x16().ToBits(); u0.ReduceMax() != 0 {
				return i + firstNonZeroLane(u0)
			}
			return i + 16 + firstNonZeroLane(m1.ToInt8x16().ToBits())
		}
		i += 32
	}

	for i+16 <= n {
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		u := v.Equal(vc1).Or(v.Equal(vc2)).Or(v.Equal(vc3)).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return i + firstNonZeroLane(u)
		}
		i += 16
	}

	if i < n {
		tail := n - 16
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, tail)))
		u := v.Equal(vc1).Or(v.Equal(vc2)).Or(v.Equal(vc3)).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return tail + firstNonZeroLane(u)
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
	if n < 16 {
		for i := n - 1; i >= 0; i-- {
			if haystack[i] == c {
				return i
			}
		}
		return -1
	}

	vc := archsimd.BroadcastUint8x16(c)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := n

	for i >= 64 {
		i -= 64
		v3 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+48)))
		v2 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+32)))
		v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16)))
		v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))

		m3 := v3.Equal(vc)
		m2 := v2.Equal(vc)
		m1 := v1.Equal(vc)
		m0 := v0.Equal(vc)

		if m3.Or(m2).Or(m1).Or(m0).ToInt8x16().ToBits().ReduceMax() != 0 {
			if u3 := m3.ToInt8x16().ToBits(); u3.ReduceMax() != 0 {
				return i + 48 + lastNonZeroLane(u3)
			}
			if u2 := m2.ToInt8x16().ToBits(); u2.ReduceMax() != 0 {
				return i + 32 + lastNonZeroLane(u2)
			}
			if u1 := m1.ToInt8x16().ToBits(); u1.ReduceMax() != 0 {
				return i + 16 + lastNonZeroLane(u1)
			}
			return i + lastNonZeroLane(m0.ToInt8x16().ToBits())
		}
	}

	for i >= 16 {
		i -= 16
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		u := v.Equal(vc).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return i + lastNonZeroLane(u)
		}
	}

	if i > 0 {
		v := archsimd.LoadUint8x16Array((*[16]byte)(base))
		u := v.Equal(vc).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			pos := lastNonZeroLane(u)
			if pos < i {
				return pos
			}
			for j := i - 1; j >= 0; j-- {
				if haystack[j] == c {
					return j
				}
			}
		}
	}
	return -1
}

// CountByte counts all occurrences of byte c in haystack using 4x unrolled NEON accumulators.
func CountByte(haystack []byte, c byte) int {
	n := len(haystack)
	if n == 0 {
		return 0
	}
	if n < 16 {
		cnt := 0
		for i := 0; i < n; i++ {
			if haystack[i] == c {
				cnt++
			}
		}
		return cnt
	}

	vc := archsimd.BroadcastUint8x16(c)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	total := 0
	i := 0

	// Each of acc0..acc3 accumulates up to 255 iterations (255 * 64 = 16320 bytes)
	// without uint8 lane overflow.
	for i+64 <= n {
		var acc0, acc1, acc2, acc3 archsimd.Uint8x16
		limit := i + 255*64
		if limit > n-63 {
			limit = n - 63
		}
		for i < limit {
			v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
			v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16)))
			v2 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+32)))
			v3 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+48)))

			// Mask lanes are 0xFF (-1 mod 256) on match, so subtracting adds +1 per match.
			acc0 = acc0.Sub(v0.Equal(vc).ToInt8x16().ToBits())
			acc1 = acc1.Sub(v1.Equal(vc).ToInt8x16().ToBits())
			acc2 = acc2.Sub(v2.Equal(vc).ToInt8x16().ToBits())
			acc3 = acc3.Sub(v3.Equal(vc).ToInt8x16().ToBits())
			i += 64
		}

		s0 := acc0.ExtendLo8ToUint16().Add(acc0.HiToLo().ExtendLo8ToUint16())
		s1 := acc1.ExtendLo8ToUint16().Add(acc1.HiToLo().ExtendLo8ToUint16())
		s2 := acc2.ExtendLo8ToUint16().Add(acc2.HiToLo().ExtendLo8ToUint16())
		s3 := acc3.ExtendLo8ToUint16().Add(acc3.HiToLo().ExtendLo8ToUint16())
		total += int(s0.Add(s1).Add(s2).Add(s3).ReduceSum())
	}

	var acc archsimd.Uint8x16
	for i+16 <= n {
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		acc = acc.Sub(v.Equal(vc).ToInt8x16().ToBits())
		i += 16
	}
	s := acc.ExtendLo8ToUint16().Add(acc.HiToLo().ExtendLo8ToUint16())
	total += int(s.ReduceSum())

	for ; i < n; i++ {
		if haystack[i] == c {
			total++
		}
	}
	return total
}

// IndexRange returns the first index of a byte in [lo, hi] (inclusive), or -1.
func IndexRange(haystack []byte, lo, hi byte) int {
	n := len(haystack)
	if n == 0 {
		return -1
	}
	span := hi - lo
	if n < 16 {
		for i := 0; i < n; i++ {
			if haystack[i]-lo <= span {
				return i
			}
		}
		return -1
	}

	vLo := archsimd.BroadcastUint8x16(lo)
	vSpan := archsimd.BroadcastUint8x16(span)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	for i+64 <= n {
		v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16)))
		v2 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+32)))
		v3 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+48)))

		m0 := v0.Sub(vLo).LessEqual(vSpan)
		m1 := v1.Sub(vLo).LessEqual(vSpan)
		m2 := v2.Sub(vLo).LessEqual(vSpan)
		m3 := v3.Sub(vLo).LessEqual(vSpan)

		if m0.Or(m1).Or(m2).Or(m3).ToInt8x16().ToBits().ReduceMax() != 0 {
			if u0 := m0.ToInt8x16().ToBits(); u0.ReduceMax() != 0 {
				return i + firstNonZeroLane(u0)
			}
			if u1 := m1.ToInt8x16().ToBits(); u1.ReduceMax() != 0 {
				return i + 16 + firstNonZeroLane(u1)
			}
			if u2 := m2.ToInt8x16().ToBits(); u2.ReduceMax() != 0 {
				return i + 32 + firstNonZeroLane(u2)
			}
			return i + 48 + firstNonZeroLane(m3.ToInt8x16().ToBits())
		}
		i += 64
	}

	for i+16 <= n {
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		u := v.Sub(vLo).LessEqual(vSpan).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return i + firstNonZeroLane(u)
		}
		i += 16
	}

	if i < n {
		tail := n - 16
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, tail)))
		u := v.Sub(vLo).LessEqual(vSpan).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			return tail + firstNonZeroLane(u)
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
	if n < 16 {
		for i := 0; i < n; i++ {
			if haystack[i] >= 0x80 {
				return i
			}
		}
		return -1
	}

	v80 := archsimd.BroadcastUint8x16(0x80)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	// 4x unrolled (64 bytes/iter): OR all 4 vectors and check if max byte >= 0x80.
	for i+64 <= n {
		v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16)))
		v2 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+32)))
		v3 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+48)))

		if v0.Or(v1).Or(v2).Or(v3).ReduceMax() >= 0x80 {
			if m := v0.And(v80); m.ReduceMax() != 0 {
				return i + firstNonZeroLane(m)
			}
			if m := v1.And(v80); m.ReduceMax() != 0 {
				return i + 16 + firstNonZeroLane(m)
			}
			if m := v2.And(v80); m.ReduceMax() != 0 {
				return i + 32 + firstNonZeroLane(m)
			}
			return i + 48 + firstNonZeroLane(v3.And(v80))
		}
		i += 64
	}

	for i+16 <= n {
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		if m := v.And(v80); m.ReduceMax() != 0 {
			return i + firstNonZeroLane(m)
		}
		i += 16
	}

	if i < n {
		tail := n - 16
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, tail)))
		if m := v.And(v80); m.ReduceMax() != 0 {
			return tail + firstNonZeroLane(m)
		}
	}
	return -1
}

// asciiHiBitLUT maps high nibble 0..7 to bit 1<<h, and 8..15 to 0 (rejecting non-ASCII bytes >= 0x80).
var asciiHiBitLUT = [16]byte{1, 2, 4, 8, 16, 32, 64, 128, 0, 0, 0, 0, 0, 0, 0, 0}

// indexASCIISetSIMD finds the first byte matching an arbitrary ASCII byte set encoded as
// loLUT[b & 0x0F] & (1 << (b >> 4)) != 0 (for b < 128).
func indexASCIISetSIMD(haystack []byte, loLUT *[16]byte) int {
	n := len(haystack)
	if n < 16 {
		for i := 0; i < n; i++ {
			b := haystack[i]
			if b < 128 && (loLUT[b&0x0F]&(1<<(b>>4))) != 0 {
				return i
			}
		}
		return -1
	}

	vLoLUT := archsimd.LoadUint8x16Array(loLUT)
	vHiLUT := archsimd.LoadUint8x16Array(&asciiHiBitLUT)
	v0F := archsimd.BroadcastUint8x16(0x0F)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	for i+32 <= n {
		v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16)))

		h0 := vLoLUT.LookupOrZero(v0.And(v0F)).And(vHiLUT.LookupOrZero(v0.ShiftAllRight(4)))
		h1 := vLoLUT.LookupOrZero(v1.And(v0F)).And(vHiLUT.LookupOrZero(v1.ShiftAllRight(4)))

		if h0.Or(h1).ReduceMax() != 0 {
			if h0.ReduceMax() != 0 {
				return i + firstNonZeroLane(h0)
			}
			return i + 16 + firstNonZeroLane(h1)
		}
		i += 32
	}

	for i+16 <= n {
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i)))
		h := vLoLUT.LookupOrZero(v.And(v0F)).And(vHiLUT.LookupOrZero(v.ShiftAllRight(4)))
		if h.ReduceMax() != 0 {
			return i + firstNonZeroLane(h)
		}
		i += 16
	}

	if i < n {
		tail := n - 16
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, tail)))
		h := vLoLUT.LookupOrZero(v.And(v0F)).And(vHiLUT.LookupOrZero(v.ShiftAllRight(4)))
		if h.ReduceMax() != 0 {
			return tail + firstNonZeroLane(h)
		}
	}
	return -1
}

// memmemSIMD executes the two-rare-bytes SIMD substring search on ARM64 NEON.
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
	vR1 := archsimd.BroadcastUint8x16(needle[rare1Idx])
	vR2 := archsimd.BroadcastUint8x16(needle[rare2Idx])
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	// 4x unrolled (64 candidate positions per iteration).
	for i+64 <= end && i+maxRare+64 <= hLen {
		a0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+rare1Idx)))
		b0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+rare2Idx)))
		m0 := a0.Equal(vR1).And(b0.Equal(vR2))

		a1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+rare1Idx)))
		b1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+rare2Idx)))
		m1 := a1.Equal(vR1).And(b1.Equal(vR2))

		a2 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+32+rare1Idx)))
		b2 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+32+rare2Idx)))
		m2 := a2.Equal(vR1).And(b2.Equal(vR2))

		a3 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+48+rare1Idx)))
		b3 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+48+rare2Idx)))
		m3 := a3.Equal(vR1).And(b3.Equal(vR2))

		if m0.Or(m1).Or(m2).Or(m3).ToInt8x16().ToBits().ReduceMax() != 0 {
			if u0 := m0.ToInt8x16().ToBits(); u0.ReduceMax() != 0 {
				if pos := verifyMaskExact(haystack, needle, i, u0); pos >= 0 {
					return pos
				}
			}
			if u1 := m1.ToInt8x16().ToBits(); u1.ReduceMax() != 0 {
				if pos := verifyMaskExact(haystack, needle, i+16, u1); pos >= 0 {
					return pos
				}
			}
			if u2 := m2.ToInt8x16().ToBits(); u2.ReduceMax() != 0 {
				if pos := verifyMaskExact(haystack, needle, i+32, u2); pos >= 0 {
					return pos
				}
			}
			if u3 := m3.ToInt8x16().ToBits(); u3.ReduceMax() != 0 {
				if pos := verifyMaskExact(haystack, needle, i+48, u3); pos >= 0 {
					return pos
				}
			}
		}
		i += 64
	}

	for i+16 <= end && i+maxRare+16 <= hLen {
		a := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+rare1Idx)))
		b := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+rare2Idx)))
		u := a.Equal(vR1).And(b.Equal(vR2)).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			if pos := verifyMaskExact(haystack, needle, i, u); pos >= 0 {
				return pos
			}
		}
		i += 16
	}

	// Scalar tail (< 16 candidate positions remaining).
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

// verifyMaskExact checks every lane set in u (0xFF) against needle at haystack[base+lane:].
func verifyMaskExact(haystack, needle []byte, base int, u archsimd.Uint8x16) int {
	nLen := len(needle)
	q := u.ReshapeToUint64s()
	if lo := q.GetElem(0) & 0x0101010101010101; lo != 0 {
		for lo != 0 {
			off := bits.TrailingZeros64(lo) >> 3
			pos := base + off
			if bytesEqual(haystack[pos:pos+nLen], needle) {
				return pos
			}
			lo &= lo - 1
		}
	}
	if hi := q.GetElem(1) & 0x0101010101010101; hi != 0 {
		for hi != 0 {
			off := 8 + (bits.TrailingZeros64(hi) >> 3)
			pos := base + off
			if bytesEqual(haystack[pos:pos+nLen], needle) {
				return pos
			}
			hi &= hi - 1
		}
	}
	return -1
}

// memmemCaseFoldSIMD executes ASCII case-insensitive two-rare-bytes SIMD search on ARM64 NEON.
// needleLower must already have all ASCII letters lowercased.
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
	vR1 := archsimd.BroadcastUint8x16(r1)
	vR2 := archsimd.BroadcastUint8x16(r2)
	v20 := archsimd.BroadcastUint8x16(0x20)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	for i+32 <= end && i+maxRare+32 <= hLen {
		a0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+rare1Idx)))
		b0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+rare2Idx)))
		if r1Letter {
			a0 = a0.Or(v20)
		}
		if r2Letter {
			b0 = b0.Or(v20)
		}
		m0 := a0.Equal(vR1).And(b0.Equal(vR2))

		a1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+rare1Idx)))
		b1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+rare2Idx)))
		if r1Letter {
			a1 = a1.Or(v20)
		}
		if r2Letter {
			b1 = b1.Or(v20)
		}
		m1 := a1.Equal(vR1).And(b1.Equal(vR2))

		if m0.Or(m1).ToInt8x16().ToBits().ReduceMax() != 0 {
			if u0 := m0.ToInt8x16().ToBits(); u0.ReduceMax() != 0 {
				if pos := verifyMaskCaseFold(haystack, needleLower, i, u0); pos >= 0 {
					return pos
				}
			}
			if u1 := m1.ToInt8x16().ToBits(); u1.ReduceMax() != 0 {
				if pos := verifyMaskCaseFold(haystack, needleLower, i+16, u1); pos >= 0 {
					return pos
				}
			}
		}
		i += 32
	}

	for i+16 <= end && i+maxRare+16 <= hLen {
		a := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+rare1Idx)))
		b := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+rare2Idx)))
		if r1Letter {
			a = a.Or(v20)
		}
		if r2Letter {
			b = b.Or(v20)
		}
		u := a.Equal(vR1).And(b.Equal(vR2)).ToInt8x16().ToBits()
		if u.ReduceMax() != 0 {
			if pos := verifyMaskCaseFold(haystack, needleLower, i, u); pos >= 0 {
				return pos
			}
		}
		i += 16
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

func verifyMaskCaseFold(haystack, needleLower []byte, base int, u archsimd.Uint8x16) int {
	nLen := len(needleLower)
	q := u.ReshapeToUint64s()
	if lo := q.GetElem(0) & 0x0101010101010101; lo != 0 {
		for lo != 0 {
			off := bits.TrailingZeros64(lo) >> 3
			pos := base + off
			if equalFoldASCII(haystack[pos:pos+nLen], needleLower) {
				return pos
			}
			lo &= lo - 1
		}
	}
	if hi := q.GetElem(1) & 0x0101010101010101; hi != 0 {
		for hi != 0 {
			off := 8 + (bits.TrailingZeros64(hi) >> 3)
			pos := base + off
			if equalFoldASCII(haystack[pos:pos+nLen], needleLower) {
				return pos
			}
			hi &= hi - 1
		}
	}
	return -1
}

// teddy1SIMD runs 1-byte fingerprint Slim Teddy on ARM64 NEON using LookupOrZero (TBL).
func (t *Teddy) find1SIMD(haystack []byte) (int, int) {
	n := len(haystack)
	off0 := t.fpOff[0]
	if n < off0+16 {
		return t.findScalar(haystack, 0)
	}

	lo0 := archsimd.LoadUint8x16Array(&t.loMasks[0])
	hi0 := archsimd.LoadUint8x16Array(&t.hiMasks[0])
	v0F := archsimd.BroadcastUint8x16(0x0F)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	for i+off0+32 <= n {
		v0 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off0)))
		v1 := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off0+16)))

		c0 := lo0.LookupOrZero(v0.And(v0F)).And(hi0.LookupOrZero(v0.ShiftAllRight(4)))
		c1 := lo0.LookupOrZero(v1.And(v0F)).And(hi0.LookupOrZero(v1.ShiftAllRight(4)))

		if c0.Or(c1).ReduceMax() != 0 {
			if c0.ReduceMax() != 0 {
				if pos, patLen := t.verifyVec16(haystack, i, c0); pos >= 0 {
					return pos, patLen
				}
			}
			if c1.ReduceMax() != 0 {
				if pos, patLen := t.verifyVec16(haystack, i+16, c1); pos >= 0 {
					return pos, patLen
				}
			}
		}
		i += 32
	}

	for i+off0+16 <= n {
		v := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off0)))
		c := lo0.LookupOrZero(v.And(v0F)).And(hi0.LookupOrZero(v.ShiftAllRight(4)))
		if c.ReduceMax() != 0 {
			if pos, patLen := t.verifyVec16(haystack, i, c); pos >= 0 {
				return pos, patLen
			}
		}
		i += 16
	}

	return t.findScalar(haystack, i)
}

// teddy2SIMD runs 2-byte fingerprint Slim Teddy on ARM64 NEON.
func (t *Teddy) find2SIMD(haystack []byte) (int, int) {
	n := len(haystack)
	off0, off1 := t.fpOff[0], t.fpOff[1]
	maxOff := t.maxFPOff
	if n < maxOff+16 {
		return t.findScalar(haystack, 0)
	}

	lo0 := archsimd.LoadUint8x16Array(&t.loMasks[0])
	hi0 := archsimd.LoadUint8x16Array(&t.hiMasks[0])
	lo1 := archsimd.LoadUint8x16Array(&t.loMasks[1])
	hi1 := archsimd.LoadUint8x16Array(&t.hiMasks[1])
	v0F := archsimd.BroadcastUint8x16(0x0F)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	for i+maxOff+32 <= n {
		v0a := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off0)))
		v0b := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off1)))
		c0 := lo0.LookupOrZero(v0a.And(v0F)).And(hi0.LookupOrZero(v0a.ShiftAllRight(4))).
			And(lo1.LookupOrZero(v0b.And(v0F)).And(hi1.LookupOrZero(v0b.ShiftAllRight(4))))

		v1a := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+off0)))
		v1b := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+off1)))
		c1 := lo0.LookupOrZero(v1a.And(v0F)).And(hi0.LookupOrZero(v1a.ShiftAllRight(4))).
			And(lo1.LookupOrZero(v1b.And(v0F)).And(hi1.LookupOrZero(v1b.ShiftAllRight(4))))

		if c0.Or(c1).ReduceMax() != 0 {
			if c0.ReduceMax() != 0 {
				if pos, patLen := t.verifyVec16(haystack, i, c0); pos >= 0 {
					return pos, patLen
				}
			}
			if c1.ReduceMax() != 0 {
				if pos, patLen := t.verifyVec16(haystack, i+16, c1); pos >= 0 {
					return pos, patLen
				}
			}
		}
		i += 32
	}

	for i+maxOff+16 <= n {
		va := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off0)))
		vb := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off1)))
		c := lo0.LookupOrZero(va.And(v0F)).And(hi0.LookupOrZero(va.ShiftAllRight(4))).
			And(lo1.LookupOrZero(vb.And(v0F)).And(hi1.LookupOrZero(vb.ShiftAllRight(4))))
		if c.ReduceMax() != 0 {
			if pos, patLen := t.verifyVec16(haystack, i, c); pos >= 0 {
				return pos, patLen
			}
		}
		i += 16
	}

	return t.findScalar(haystack, i)
}

// teddy3SIMD runs 3-byte fingerprint Slim Teddy on ARM64 NEON.
func (t *Teddy) find3SIMD(haystack []byte) (int, int) {
	n := len(haystack)
	off0, off1, off2 := t.fpOff[0], t.fpOff[1], t.fpOff[2]
	maxOff := t.maxFPOff
	if n < maxOff+16 {
		return t.findScalar(haystack, 0)
	}

	lo0 := archsimd.LoadUint8x16Array(&t.loMasks[0])
	hi0 := archsimd.LoadUint8x16Array(&t.hiMasks[0])
	lo1 := archsimd.LoadUint8x16Array(&t.loMasks[1])
	hi1 := archsimd.LoadUint8x16Array(&t.hiMasks[1])
	lo2 := archsimd.LoadUint8x16Array(&t.loMasks[2])
	hi2 := archsimd.LoadUint8x16Array(&t.hiMasks[2])
	v0F := archsimd.BroadcastUint8x16(0x0F)
	base := unsafe.Pointer(unsafe.SliceData(haystack))
	i := 0

	for i+maxOff+32 <= n {
		v0a := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off0)))
		v0b := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off1)))
		v0c := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off2)))

		c0 := lo0.LookupOrZero(v0a.And(v0F)).And(hi0.LookupOrZero(v0a.ShiftAllRight(4))).
			And(lo1.LookupOrZero(v0b.And(v0F)).And(hi1.LookupOrZero(v0b.ShiftAllRight(4)))).
			And(lo2.LookupOrZero(v0c.And(v0F)).And(hi2.LookupOrZero(v0c.ShiftAllRight(4))))

		v1a := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+off0)))
		v1b := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+off1)))
		v1c := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+16+off2)))

		c1 := lo0.LookupOrZero(v1a.And(v0F)).And(hi0.LookupOrZero(v1a.ShiftAllRight(4))).
			And(lo1.LookupOrZero(v1b.And(v0F)).And(hi1.LookupOrZero(v1b.ShiftAllRight(4)))).
			And(lo2.LookupOrZero(v1c.And(v0F)).And(hi2.LookupOrZero(v1c.ShiftAllRight(4))))

		if c0.Or(c1).ReduceMax() != 0 {
			if c0.ReduceMax() != 0 {
				if pos, patLen := t.verifyVec16(haystack, i, c0); pos >= 0 {
					return pos, patLen
				}
			}
			if c1.ReduceMax() != 0 {
				if pos, patLen := t.verifyVec16(haystack, i+16, c1); pos >= 0 {
					return pos, patLen
				}
			}
		}
		i += 32
	}

	for i+maxOff+16 <= n {
		va := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off0)))
		vb := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off1)))
		vc := archsimd.LoadUint8x16Array((*[16]byte)(unsafe.Add(base, i+off2)))

		c := lo0.LookupOrZero(va.And(v0F)).And(hi0.LookupOrZero(va.ShiftAllRight(4))).
			And(lo1.LookupOrZero(vb.And(v0F)).And(hi1.LookupOrZero(vb.ShiftAllRight(4)))).
			And(lo2.LookupOrZero(vc.And(v0F)).And(hi2.LookupOrZero(vc.ShiftAllRight(4))))

		if c.ReduceMax() != 0 {
			if pos, patLen := t.verifyVec16(haystack, i, c); pos >= 0 {
				return pos, patLen
			}
		}
		i += 16
	}

	return t.findScalar(haystack, i)
}

func (t *Teddy) verifyVec16(haystack []byte, base int, cand archsimd.Uint8x16) (int, int) {
	q := cand.ReshapeToUint64s()
	if lo := q.GetElem(0); lo != 0 {
		for off := 0; off < 8; off++ {
			bmask := byte(lo >> (off * 8))
			if bmask != 0 {
				if patLen := t.verifyBuckets(haystack, base+off, bmask); patLen >= 0 {
					return base + off, patLen
				}
			}
		}
	}
	if hi := q.GetElem(1); hi != 0 {
		for off := 0; off < 8; off++ {
			bmask := byte(hi >> (off * 8))
			if bmask != 0 {
				if patLen := t.verifyBuckets(haystack, base+8+off, bmask); patLen >= 0 {
					return base + 8 + off, patLen
				}
			}
		}
	}
	return -1, 0
}
