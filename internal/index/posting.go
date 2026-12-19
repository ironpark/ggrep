package index

import (
	"encoding/binary"
	"fmt"
	"math/bits"
)

// encodePostings encodes sorted unique fileIDs using either delta-varint (sparse)
// or a raw bitset (dense: DocFreq > fileCount/8).
func encodePostings(ids []uint32, fileCount uint32, dst []byte) (out []byte, enc uint32) {
	if fileCount > 0 && uint64(len(ids))*8 > uint64(fileCount) {
		nBytes := int((uint64(fileCount) + 7) / 8)
		if cap(dst) < nBytes {
			dst = make([]byte, nBytes)
		} else {
			dst = dst[:nBytes]
			clear(dst)
		}
		for _, id := range ids {
			if id < fileCount {
				dst[id>>3] |= 1 << (id & 7)
			}
		}
		return dst, EncBitset
	}

	dst = dst[:0]
	var prev uint32
	var tmp [binary.MaxVarintLen32]byte
	for i, id := range ids {
		delta := id
		if i > 0 {
			delta = id - prev
		}
		prev = id
		n := binary.PutUvarint(tmp[:], uint64(delta))
		dst = append(dst, tmp[:n]...)
	}
	return dst, EncVarint
}

// decodePostings decodes a posting list (EncVarint or EncBitset) into sorted unique fileIDs.
func decodePostings(blob []byte, enc uint32, fileCount uint32, dst []uint32) ([]uint32, error) {
	dst = dst[:0]
	switch enc {
	case EncBitset:
		for byteIdx, b := range blob {
			for b != 0 {
				bit := bits.TrailingZeros8(b)
				id := uint32(byteIdx*8 + bit)
				if id < fileCount {
					dst = append(dst, id)
				}
				b &= b - 1
			}
		}
		return dst, nil

	case EncVarint:
		var prev uint32
		pos := 0
		first := true
		for pos < len(blob) {
			delta, n := binary.Uvarint(blob[pos:])
			if n <= 0 {
				return nil, fmt.Errorf("%w: corrupt varint in posting list", ErrIndexCorrupt)
			}
			pos += n
			var id uint32
			if first {
				if delta >= uint64(fileCount) {
					return nil, fmt.Errorf("%w: fileID out of range", ErrIndexCorrupt)
				}
				id = uint32(delta)
				first = false
			} else {
				next := uint64(prev) + delta
				if delta == 0 || next >= uint64(fileCount) {
					return nil, fmt.Errorf("%w: non-monotonic or out-of-range fileID", ErrIndexCorrupt)
				}
				id = uint32(next)
			}
			prev = id
			dst = append(dst, id)
		}
		return dst, nil

	default:
		return nil, fmt.Errorf("%w: unknown posting encoding %d", ErrIndexCorrupt, enc)
	}
}

// intersectWithBitset filters sorted cur in-place to IDs whose bit is set in bitset.
// Runs in O(len(cur)) without decoding the dense bitset.
func intersectWithBitset(cur []uint32, bitset []byte) []uint32 {
	out := cur[:0]
	for _, id := range cur {
		bi := int(id >> 3)
		if bi < len(bitset) && (bitset[bi]&(1<<(id&7))) != 0 {
			out = append(out, id)
		}
	}
	return out
}

// intersectWithVarint intersects sorted cur with a delta-varint posting list into out.
func intersectWithVarint(cur []uint32, blob []byte, fileCount uint32) ([]uint32, error) {
	if len(cur) == 0 || len(blob) == 0 {
		return cur[:0], nil
	}
	out := cur[:0]
	ci := 0
	var prev uint32
	pos := 0
	first := true
	for pos < len(blob) && ci < len(cur) {
		delta, n := binary.Uvarint(blob[pos:])
		if n <= 0 {
			return nil, fmt.Errorf("%w: corrupt varint in posting list", ErrIndexCorrupt)
		}
		pos += n
		var id uint32
		if first {
			if delta >= uint64(fileCount) {
				return nil, fmt.Errorf("%w: fileID out of range", ErrIndexCorrupt)
			}
			id = uint32(delta)
			first = false
		} else {
			next := uint64(prev) + delta
			if delta == 0 || next >= uint64(fileCount) {
				return nil, fmt.Errorf("%w: non-monotonic fileID", ErrIndexCorrupt)
			}
			id = uint32(next)
		}
		prev = id
		for ci < len(cur) && cur[ci] < id {
			ci++
		}
		if ci < len(cur) && cur[ci] == id {
			out = append(out, id)
			ci++
		}
	}
	return out, nil
}

// intersectSorted intersects two sorted uint32 slices.
func intersectSorted(a, b []uint32) []uint32 {
	out := make([]uint32, 0, min(len(a), len(b)))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i] < b[j] {
			i++
		} else if a[i] > b[j] {
			j++
		} else {
			out = append(out, a[i])
			i++
			j++
		}
	}
	return out
}

// unionSorted merges two sorted uint32 slices without duplicates.
func unionSorted(a, b []uint32) []uint32 {
	if len(a) == 0 {
		return append([]uint32(nil), b...)
	}
	if len(b) == 0 {
		return append([]uint32(nil), a...)
	}
	out := make([]uint32, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i] < b[j] {
			out = append(out, a[i])
			i++
		} else if a[i] > b[j] {
			out = append(out, b[j])
			j++
		} else {
			out = append(out, a[i])
			i++
			j++
		}
	}
	out = append(out, a[i:]...)
	out = append(out, b[j:]...)
	return out
}
