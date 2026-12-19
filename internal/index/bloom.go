package index

import (
	"encoding/binary"
	"math/bits"
)

const (
	// bloomEntrySize is the fixed byte size of each per-file descriptor in SecBloom.
	bloomEntrySize = 8
	// bloomMinFileSize skips Bloom filters for small files where 3-gram false positives are cheap.
	bloomMinFileSize = 32 * 1024
	// bloomMaxLog2Bytes caps a single file's Bloom filter at 64 KiB (524,288 bits).
	bloomMaxLog2Bytes = 16
	// bloomMinLog2Bytes is the minimum Bloom filter size (1 KiB = 8,192 bits).
	bloomMinLog2Bytes = 10
)

// bloomHash1 / bloomHash2 compute two independent bit positions inside a power-of-2 bitset.
func bloomHash1(g uint32, bitMask uint32) uint32 {
	return (g * 0x9E3779B1) & bitMask
}

func bloomHash2(g uint32, bitMask uint32) uint32 {
	x := g ^ (g >> 16)
	return (x * 0x85EBCA6B) & bitMask
}

// build4GramBloom builds a compact power-of-2-byte 4-gram Bloom filter for raw file bytes
// using ASCII-folded 4-byte grams. Returns (bloomBytes, log2Bytes).
// For files smaller than bloomMinFileSize, returns (nil, 0).
func build4GramBloom(data []byte, scratch *[]byte, seen *flatTriSet) ([]byte, uint16) {
	if len(data) < bloomMinFileSize || len(data) < 4 {
		return nil, 0
	}
	// Target ~6-8 bits per unique 4-gram (empirical on Linux kernel: ~0.068 uniq4/srcByte),
	// so len(data)/16 bytes gives ~7.3 bits/uniq4 (~2-3% FPR per 4-gram, ~0.01% across 4+ grams).
	targetBytes := len(data) / 16
	if targetBytes < 1<<bloomMinLog2Bytes {
		targetBytes = 1 << bloomMinLog2Bytes
	}
	log2 := bits.Len(uint(targetBytes - 1))
	if log2 < bloomMinLog2Bytes {
		log2 = bloomMinLog2Bytes
	}
	if log2 > bloomMaxLog2Bytes {
		log2 = bloomMaxLog2Bytes
	}
	nBytes := 1 << log2
	if cap(*scratch) < nBytes {
		*scratch = make([]byte, nBytes)
	}
	bloom := (*scratch)[:nBytes]
	clear(bloom)
	bitMask := uint32(nBytes*8 - 1)

	var g uint32
	g = (foldASCIITable[data[0]] << 16) | (foldASCIITable[data[1]] << 8) | foldASCIITable[data[2]]
	for i := 3; i < len(data); i++ {
		g = (g << 8) | foldASCIITable[data[i]]
		h1 := bloomHash1(g, bitMask)
		bloom[h1>>3] |= 1 << (h1 & 7)
		h2 := bloomHash2(g, bitMask)
		bloom[h2>>3] |= 1 << (h2 & 7)
	}
	_ = seen
	return bloom, uint16(log2)
}

// bloomMayContainAll returns false if any required 4-gram is provably absent from bloom.
func bloomMayContainAll(bloom []byte, grams4 []uint32) bool {
	if len(bloom) == 0 || len(grams4) == 0 {
		return true
	}
	bitMask := uint32(len(bloom)*8 - 1)
	for _, g := range grams4 {
		h1 := bloomHash1(g, bitMask)
		if (bloom[h1>>3] & (1 << (h1 & 7))) == 0 {
			return false
		}
		h2 := bloomHash2(g, bitMask)
		if (bloom[h2>>3] & (1 << (h2 & 7))) == 0 {
			return false
		}
	}
	return true
}

// encodeBloomEntry packs (offset, log2Bytes) into an 8-byte Bloom directory record.
func encodeBloomEntry(dst []byte, off uint32, log2 uint16) {
	binary.LittleEndian.PutUint32(dst[0:4], off)
	binary.LittleEndian.PutUint16(dst[4:6], log2)
	binary.LittleEndian.PutUint16(dst[6:8], 0)
}
