package searcher

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Encoding selects how input bytes are decoded to UTF-8 before searching.
type Encoding int

const (
	EncodingAuto        Encoding = iota // default: UTF-8 + automatic UTF-16LE/BE BOM detection
	EncodingNone                        // raw bytes, no BOM transcoding
	EncodingUTF8                        // UTF-8 (strip optional UTF-8 BOM)
	EncodingUTF16                       // UTF-16 (BOM-detected endianness, default LE)
	EncodingUTF16LE                     // explicit UTF-16 Little Endian
	EncodingUTF16BE                     // explicit UTF-16 Big Endian
	EncodingLatin1                      // ISO-8859-1
	EncodingWindows1252                 // CP1252 / Windows-1252
)

// ParseEncoding parses a ripgrep --encoding / -E value.
func ParseEncoding(name string) (Encoding, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "auto":
		return EncodingAuto, true
	case "none":
		return EncodingNone, true
	case "utf-8", "utf8":
		return EncodingUTF8, true
	case "utf-16", "utf16":
		return EncodingUTF16, true
	case "utf-16le", "utf16le":
		return EncodingUTF16LE, true
	case "utf-16be", "utf16be":
		return EncodingUTF16BE, true
	case "latin1", "latin-1", "iso-8859-1", "iso8859-1":
		return EncodingLatin1, true
	case "windows-1252", "cp1252", "win1252":
		return EncodingWindows1252, true
	default:
		return EncodingAuto, false
	}
}

// decodeEncoding transcodes data to UTF-8 if needed according to enc.
// Returns (decodedBytes, wasTranscoded). On normal UTF-8 files without BOM,
// this is a 2-byte check with zero allocations.
func decodeEncoding(data []byte, enc Encoding) ([]byte, bool) {
	if len(data) == 0 || enc == EncodingNone {
		return data, false
	}
	switch enc {
	case EncodingAuto:
		if len(data) >= 2 {
			if data[0] == 0xFF && data[1] == 0xFE {
				return decodeUTF16(data[2:], true), true
			}
			if data[0] == 0xFE && data[1] == 0xFF {
				return decodeUTF16(data[2:], false), true
			}
		}
		return data, false
	case EncodingUTF8:
		if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
			return data[3:], true
		}
		return data, false
	case EncodingUTF16:
		if len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF {
			return decodeUTF16(data[2:], false), true
		}
		if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
			return decodeUTF16(data[2:], true), true
		}
		return decodeUTF16(data, true), true
	case EncodingUTF16LE:
		if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
			data = data[2:]
		}
		return decodeUTF16(data, true), true
	case EncodingUTF16BE:
		if len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF {
			data = data[2:]
		}
		return decodeUTF16(data, false), true
	case EncodingLatin1:
		return decodeLatin1(data), true
	case EncodingWindows1252:
		return decodeWindows1252(data), true
	default:
		return data, false
	}
}

func decodeUTF16(data []byte, littleEndian bool) []byte {
	nUnits := len(data) / 2
	// Single-pass UTF-16 -> UTF-8 decode: avoids intermediate []uint16 and []rune allocations.
	// Worst-case UTF-8 expansion is 1.5x of UTF-16 byte length (BMP 3-byte runes from 2-byte units).
	out := make([]byte, 0, nUnits*2)
	for i := 0; i < nUnits; i++ {
		var u uint16
		if littleEndian {
			u = binary.LittleEndian.Uint16(data[2*i:])
		} else {
			u = binary.BigEndian.Uint16(data[2*i:])
		}
		if u < 0x80 {
			out = append(out, byte(u))
			continue
		}
		if u >= 0xD800 && u <= 0xDBFF && i+1 < nUnits {
			var u2 uint16
			if littleEndian {
				u2 = binary.LittleEndian.Uint16(data[2*(i+1):])
			} else {
				u2 = binary.BigEndian.Uint16(data[2*(i+1):])
			}
			if u2 >= 0xDC00 && u2 <= 0xDFFF {
				out = utf8.AppendRune(out, utf16.DecodeRune(rune(u), rune(u2)))
				i++
				continue
			}
			out = utf8.AppendRune(out, utf8.RuneError)
			continue
		}
		if u >= 0xD800 && u <= 0xDFFF {
			out = utf8.AppendRune(out, utf8.RuneError)
			continue
		}
		out = utf8.AppendRune(out, rune(u))
	}
	return out
}

func decodeLatin1(data []byte) []byte {
	// Worst-case expansion is 2x; count high bytes once for exact single-alloc sizing.
	extra := 0
	for _, b := range data {
		if b >= 0x80 {
			extra++
		}
	}
	out := make([]byte, 0, len(data)+extra)
	for _, b := range data {
		if b < 0x80 {
			out = append(out, b)
		} else {
			out = utf8.AppendRune(out, rune(b))
		}
	}
	return out
}

// cp1252Extra maps Windows-1252 bytes 0x80..0x9F to Unicode code points.
var cp1252Extra = [32]rune{
	0x20AC, 0x0081, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x008D, 0x017D, 0x008F,
	0x0090, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x009D, 0x017E, 0x0178,
}

func decodeWindows1252(data []byte) []byte {
	extra := 0
	for _, b := range data {
		if b >= 0x80 {
			if b < 0xA0 {
				extra += 2 // CP1252 0x80..0x9F may encode up to 3 UTF-8 bytes (e.g. € = 3B)
			} else {
				extra++
			}
		}
	}
	out := make([]byte, 0, len(data)+extra)
	for _, b := range data {
		if b < 0x80 {
			out = append(out, b)
		} else if b < 0xA0 {
			out = utf8.AppendRune(out, cp1252Extra[b-0x80])
		} else {
			out = utf8.AppendRune(out, rune(b))
		}
	}
	return out
}
