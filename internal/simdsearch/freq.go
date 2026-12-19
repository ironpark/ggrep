package simdsearch

// byteFreq assigns an approximate relative frequency rank (0 = rarest, 255 = most common)
// for each byte value in typical English text and source code, modeled after
// BurntSushi's memchr/teddy frequency heuristic.
var byteFreq = [256]uint8{
	// 0x00 - 0x0F (control bytes, \t=0x09, \n=0x0A, \r=0x0D)
	5, 1, 1, 1, 1, 1, 1, 1, 1, 200, 240, 1, 1, 150, 1, 1,
	// 0x10 - 0x1F
	1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	// 0x20 - 0x2F (' ' .. '/')
	255, 40, 120, 45, 35, 30, 55, 90, 145, 145, 95, 65, 165, 130, 175, 125,
	// 0x30 - 0x3F ('0' .. '?')
	140, 135, 120, 105, 100, 98, 95, 90, 95, 92, 135, 130, 85, 135, 85, 35,
	// 0x40 - 0x4F ('@' .. 'O')
	25, 125, 80, 110, 95, 130, 85, 75, 75, 120, 35, 45, 100, 95, 105, 105,
	// 0x50 - 0x5F ('P' .. '_')
	100, 20, 110, 120, 125, 80, 55, 65, 40, 50, 20, 95, 60, 95, 25, 175,
	// 0x60 - 0x6F ('`' .. 'o')
	25, 225, 155, 195, 195, 250, 175, 165, 185, 230, 60, 110, 210, 185, 230, 225,
	// 0x70 - 0x7F ('p' .. DEL)
	190, 45, 225, 230, 245, 195, 135, 150, 115, 150, 55, 120, 55, 120, 30, 1,
	// 0x80 - 0xFF (non-ASCII UTF-8 / binary)
	10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
	10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
	10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
	10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
	10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
	10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
	10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
	10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func toLowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b | 0x20
	}
	return b
}

func rankByte(b byte, caseInsensitive bool) int {
	if caseInsensitive && isASCIILetter(b) {
		lo := b | 0x20
		hi := lo &^ 0x20
		return int(byteFreq[lo]) + int(byteFreq[hi])
	}
	return int(byteFreq[b])
}

// pickRareBytes chooses two distinct byte positions in needle with the lowest
// frequency rank (preferring distinct byte values as well to maximize SIMD filter selectivity).
// Requires len(needle) >= 2.
func pickRareBytes(needle []byte, caseInsensitive bool) (rare1Idx, rare2Idx int) {
	rare1Idx = 0
	r1Rank := rankByte(needle[0], caseInsensitive)
	for i := 1; i < len(needle); i++ {
		r := rankByte(needle[i], caseInsensitive)
		if r < r1Rank {
			r1Rank = r
			rare1Idx = i
		}
	}

	b1 := needle[rare1Idx]
	if caseInsensitive {
		b1 = toLowerASCII(b1)
	}

	// Pick rare2 preferring a byte value different from rare1.
	rare2Idx = -1
	r2Rank := 1 << 30
	for i := 0; i < len(needle); i++ {
		if i == rare1Idx {
			continue
		}
		bi := needle[i]
		if caseInsensitive {
			bi = toLowerASCII(bi)
		}
		if bi == b1 {
			continue
		}
		r := rankByte(needle[i], caseInsensitive)
		if r < r2Rank {
			r2Rank = r
			rare2Idx = i
		}
	}

	// If all bytes in the needle have the same value (e.g. "aaaa"), pick the farthest index.
	if rare2Idx == -1 {
		if rare1Idx == 0 {
			rare2Idx = len(needle) - 1
		} else {
			rare2Idx = 0
		}
	}
	return rare1Idx, rare2Idx
}

// ByteFreqRank returns a relative frequency score for a byte (lower = rarer).
func ByteFreqRank(b byte) int {
	return int(byteFreq[b])
}
