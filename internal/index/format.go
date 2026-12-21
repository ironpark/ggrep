package index

import (
	"crypto/sha256"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"sort"
	"strings"
)

var (
	// ErrIndexClosed is returned when an operation is attempted on a closed Index.
	ErrIndexClosed = errors.New("ggrep: index is closed")
	// ErrIndexCorrupt is returned when an on-disk index fails header, bounds, or checksum validation.
	ErrIndexCorrupt = errors.New("ggrep: index file is corrupt")
	// ErrIndexScopeMismatch is returned when query options widen scope beyond the built index.
	ErrIndexScopeMismatch = errors.New("ggrep: query options widen scope beyond index")
)

const (
	FormatMagic       = "GGRPIDX\x00"
	FormatVersion     = uint32(3)
	EndianMagic       = uint32(0x01020304)
	HeaderSize        = 384
	SectionDescSize   = 32
	NumSections       = 9
	FileEntrySize     = 56
	DirEntrySize      = 40
	IgnoreEntrySize   = 48
	PrefixJumpEntries = 65537
	PrefixJumpSize    = PrefixJumpEntries * 4 // 262,148 bytes (padded to 8B = 262,152)
	TrigramEntrySize  = 24
)

// Header flags
const (
	HeaderFlagASCIIFold uint32 = 1 << 0
)

// Section types
const (
	SecFileTable   uint32 = 0
	SecPathBlob    uint32 = 1
	SecDirTable    uint32 = 2
	SecIgnoreTable uint32 = 3
	SecPrefixJump  uint32 = 4
	SecTrigramDir  uint32 = 5
	SecPostingBlob uint32 = 6
	SecBloomDir    uint32 = 7
	SecBloomBlob   uint32 = 8
)

// FileEntry flags
const (
	FlagBinary      uint32 = 1 << 0 // NUL in first 8 KB; 0 postings
	FlagUnindexed   uint32 = 1 << 1 // exceeded trigram/size cap; 0 postings; always candidate
	FlagSpecialFold uint32 = 1 << 2 // contains UTF-8 U+212A (K) or U+017F (ſ)
	FlagRacyClean   uint32 = 1 << 3 // mtime >= BuiltAt - granularity at build time
	FlagDeleted     uint32 = 1 << 4 // tombstone bit
	FlagSymlink     uint32 = 1 << 5 // symlink entry (0 postings; excluded from content search, used by fd/tree queries)
)

// IgnoreEntry kinds
const (
	IgnoreKindGitIgnore uint32 = 1
	IgnoreKindDotIgnore uint32 = 2
	IgnoreKindRgIgnore  uint32 = 3
	IgnoreKindExclude   uint32 = 4
	IgnoreKindGitDir    uint32 = 5
	IgnoreKindGlobal    uint32 = 6
	IgnoreKindGitConfig uint32 = 7
	IgnoreKindAncestor  uint32 = 8
	IgnoreKindExtra     uint32 = 9
)

// TrigramEntry encoding flags
const (
	EncVarint uint32 = 0
	EncBitset uint32 = 1
)

var crc32cTable = crc32.MakeTable(crc32.Castagnoli)

// Scope defines the explicit traversal scope baked into an index.
type Scope struct {
	Hidden               bool
	IncludeGitDir        bool
	NoIgnore             bool
	NoIgnoreDot          bool
	NoIgnoreVCS          bool
	NoIgnoreParent       bool
	NoIgnoreGlobal       bool
	NoIgnoreExclude      bool
	NoRequireGit         bool
	IgnoreFileCaseInsens bool
	ExtraIgnoreFiles     []string
}

// ComputeRootScopeHash computes the 32-byte identity hash tying an index to
// (formatVersion, absRoot, Scope).
func ComputeRootScopeHash(absRoot string, scope Scope) [32]byte {
	h := sha256.New()
	var buf [8]byte
	binary.LittleEndian.PutUint32(buf[:4], FormatVersion)
	h.Write(buf[:4])
	h.Write([]byte(filepath.Clean(absRoot)))
	h.Write([]byte{0})
	boolByte := func(b bool) byte {
		if b {
			return 1
		}
		return 0
	}
	h.Write([]byte{
		boolByte(scope.Hidden),
		boolByte(scope.NoIgnore),
		boolByte(scope.NoIgnoreDot),
		boolByte(scope.NoIgnoreVCS),
		boolByte(scope.NoIgnoreParent),
		boolByte(scope.NoIgnoreGlobal),
		boolByte(scope.NoIgnoreExclude),
		boolByte(scope.NoRequireGit),
		boolByte(scope.IgnoreFileCaseInsens),
	})
	if scope.IncludeGitDir {
		h.Write([]byte{1, 'G'})
	}
	extras := append([]string(nil), scope.ExtraIgnoreFiles...)
	sort.Strings(extras)
	for _, e := range extras {
		h.Write([]byte{0})
		h.Write([]byte(e))
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// DefaultIndexPath returns the repo-external cache file path for absRoot and scope.
func DefaultIndexPath(cacheDir, absRoot string, scope Scope) string {
	sum := ComputeRootScopeHash(absRoot, scope)
	return filepath.Join(cacheDir, fmt.Sprintf("%x.idx", sum[:16]))
}

type sectionDesc struct {
	Type   uint32
	Flags  uint32
	Offset uint64
	Length uint64
	CRC32C uint32
	Pad    uint32
}

type fileHeader struct {
	Version       uint32
	Flags         uint32
	FileCount     uint32
	DirCount      uint32
	IgnoreCount   uint32
	TrigramCount  uint32
	BuiltAtUnixNs int64
	RootScopeHash [32]byte
	HeaderCRC32C  uint32
	Sections      [NumSections]sectionDesc
}

func align8(n uint64) uint64 {
	return (n + 7) &^ 7
}

func encodeHeader(h *fileHeader) [HeaderSize]byte {
	var buf [HeaderSize]byte
	copy(buf[0:8], FormatMagic)
	binary.LittleEndian.PutUint32(buf[8:12], h.Version)
	binary.LittleEndian.PutUint32(buf[12:16], EndianMagic)
	binary.LittleEndian.PutUint32(buf[16:20], h.Flags)
	binary.LittleEndian.PutUint32(buf[20:24], 0)
	binary.LittleEndian.PutUint32(buf[24:28], h.FileCount)
	binary.LittleEndian.PutUint32(buf[28:32], h.DirCount)
	binary.LittleEndian.PutUint32(buf[32:36], h.IgnoreCount)
	binary.LittleEndian.PutUint32(buf[36:40], h.TrigramCount)
	binary.LittleEndian.PutUint64(buf[40:48], uint64(h.BuiltAtUnixNs))
	copy(buf[48:80], h.RootScopeHash[:])
	// [80:84] = HeaderCRC32C, [84:88] = Pad
	binary.LittleEndian.PutUint32(buf[88:92], NumSections)
	binary.LittleEndian.PutUint32(buf[92:96], 0)
	for i := range NumSections {
		off := 96 + i*SectionDescSize
		s := h.Sections[i]
		binary.LittleEndian.PutUint32(buf[off:off+4], s.Type)
		binary.LittleEndian.PutUint32(buf[off+4:off+8], s.Flags)
		binary.LittleEndian.PutUint64(buf[off+8:off+16], s.Offset)
		binary.LittleEndian.PutUint64(buf[off+16:off+24], s.Length)
		binary.LittleEndian.PutUint32(buf[off+24:off+28], s.CRC32C)
		binary.LittleEndian.PutUint32(buf[off+28:off+32], 0)
	}
	c := crc32.Update(0, crc32cTable, buf[0:80])
	c = crc32.Update(c, crc32cTable, buf[88:HeaderSize])
	h.HeaderCRC32C = c
	binary.LittleEndian.PutUint32(buf[80:84], c)
	return buf
}

// parsedIdx holds validated read-only slice views directly into the mmap buffer.
type parsedIdx struct {
	hdr        fileHeader
	fileTable  []byte
	pathBlob   []byte
	dirTable   []byte
	ignoreTbl  []byte
	prefixJump []byte
	trigramDir []byte
	postingBlb []byte
	bloomDir   []byte
	bloomBlob  []byte
}

func parseMappedIndex(data []byte, expectedHash [32]byte, checkHash bool) (*parsedIdx, error) {
	if len(data) < HeaderSize {
		return nil, fmt.Errorf("%w: file too small (%d bytes)", ErrIndexCorrupt, len(data))
	}
	if string(data[0:8]) != FormatMagic {
		return nil, fmt.Errorf("%w: bad magic", ErrIndexCorrupt)
	}
	ver := binary.LittleEndian.Uint32(data[8:12])
	if ver != FormatVersion {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrIndexCorrupt, ver)
	}
	if binary.LittleEndian.Uint32(data[12:16]) != EndianMagic {
		return nil, fmt.Errorf("%w: endianness mismatch", ErrIndexCorrupt)
	}
	wantCRC := binary.LittleEndian.Uint32(data[80:84])
	gotCRC := crc32.Update(0, crc32cTable, data[0:80])
	gotCRC = crc32.Update(gotCRC, crc32cTable, data[88:HeaderSize])
	if wantCRC != gotCRC {
		return nil, fmt.Errorf("%w: header CRC32C mismatch", ErrIndexCorrupt)
	}
	secCount := binary.LittleEndian.Uint32(data[88:92])
	if secCount != NumSections {
		return nil, fmt.Errorf("%w: unexpected section count %d", ErrIndexCorrupt, secCount)
	}

	p := &parsedIdx{}
	p.hdr = fileHeader{
		Version:       ver,
		Flags:         binary.LittleEndian.Uint32(data[16:20]),
		FileCount:     binary.LittleEndian.Uint32(data[24:28]),
		DirCount:      binary.LittleEndian.Uint32(data[28:32]),
		IgnoreCount:   binary.LittleEndian.Uint32(data[32:36]),
		TrigramCount:  binary.LittleEndian.Uint32(data[36:40]),
		BuiltAtUnixNs: int64(binary.LittleEndian.Uint64(data[40:48])),
		HeaderCRC32C:  wantCRC,
	}
	copy(p.hdr.RootScopeHash[:], data[48:80])
	if checkHash && p.hdr.RootScopeHash != expectedHash {
		return nil, fmt.Errorf("%w: root/scope hash mismatch", ErrIndexCorrupt)
	}

	fileLen := uint64(len(data))
	for i := range NumSections {
		off := 96 + i*SectionDescSize
		s := sectionDesc{
			Type:   binary.LittleEndian.Uint32(data[off : off+4]),
			Flags:  binary.LittleEndian.Uint32(data[off+4 : off+8]),
			Offset: binary.LittleEndian.Uint64(data[off+8 : off+16]),
			Length: binary.LittleEndian.Uint64(data[off+16 : off+24]),
			CRC32C: binary.LittleEndian.Uint32(data[off+24 : off+28]),
		}
		if s.Type != uint32(i) {
			return nil, fmt.Errorf("%w: section %d has type %d", ErrIndexCorrupt, i, s.Type)
		}
		if s.Offset < HeaderSize || s.Offset > fileLen || s.Length > fileLen-s.Offset {
			return nil, fmt.Errorf("%w: section %d out of bounds", ErrIndexCorrupt, i)
		}
		p.hdr.Sections[i] = s
	}

	sliceSec := func(idx int) []byte {
		s := p.hdr.Sections[idx]
		return data[s.Offset : s.Offset+s.Length]
	}
	p.fileTable = sliceSec(int(SecFileTable))
	p.pathBlob = sliceSec(int(SecPathBlob))
	p.dirTable = sliceSec(int(SecDirTable))
	p.ignoreTbl = sliceSec(int(SecIgnoreTable))
	p.prefixJump = sliceSec(int(SecPrefixJump))
	p.trigramDir = sliceSec(int(SecTrigramDir))
	p.postingBlb = sliceSec(int(SecPostingBlob))
	p.bloomDir = sliceSec(int(SecBloomDir))
	p.bloomBlob = sliceSec(int(SecBloomBlob))

	// Validate table lengths against header counts
	if uint64(len(p.fileTable)) != uint64(p.hdr.FileCount)*FileEntrySize {
		return nil, fmt.Errorf("%w: fileTable size mismatch", ErrIndexCorrupt)
	}
	if uint64(len(p.dirTable)) != uint64(p.hdr.DirCount)*DirEntrySize {
		return nil, fmt.Errorf("%w: dirTable size mismatch", ErrIndexCorrupt)
	}
	if uint64(len(p.ignoreTbl)) != uint64(p.hdr.IgnoreCount)*IgnoreEntrySize {
		return nil, fmt.Errorf("%w: ignoreTable size mismatch", ErrIndexCorrupt)
	}
	if len(p.prefixJump) != PrefixJumpSize {
		return nil, fmt.Errorf("%w: prefixJump size mismatch", ErrIndexCorrupt)
	}
	if uint64(len(p.trigramDir)) != uint64(p.hdr.TrigramCount)*TrigramEntrySize {
		return nil, fmt.Errorf("%w: trigramDir size mismatch", ErrIndexCorrupt)
	}
	if uint64(len(p.bloomDir)) != uint64(p.hdr.FileCount)*bloomEntrySize {
		return nil, fmt.Errorf("%w: bloomDir size mismatch", ErrIndexCorrupt)
	}

	return p, nil
}

// fileBloom returns the 4-gram Bloom filter bytes for fileID, or nil if none is stored.
func (p *parsedIdx) fileBloom(id uint32) []byte {
	if id >= p.hdr.FileCount || len(p.bloomDir) == 0 {
		return nil
	}
	b := p.bloomDir[uint64(id)*bloomEntrySize:]
	off := uint64(binary.LittleEndian.Uint32(b[0:4]))
	log2 := binary.LittleEndian.Uint16(b[4:6])
	if log2 == 0 {
		return nil
	}
	length := uint64(1) << log2
	if off > uint64(len(p.bloomBlob)) || length > uint64(len(p.bloomBlob))-off {
		return nil
	}
	return p.bloomBlob[off : off+length]
}

// VerifyAllSections verifies CRC32C checksums for every section in the mapped index.
func (p *parsedIdx) VerifyAllSections() error {
	secs := [NumSections][]byte{
		p.fileTable, p.pathBlob, p.dirTable, p.ignoreTbl,
		p.prefixJump, p.trigramDir, p.postingBlb, p.bloomDir, p.bloomBlob,
	}
	for i, s := range secs {
		if crc32.Checksum(s, crc32cTable) != p.hdr.Sections[i].CRC32C {
			return fmt.Errorf("%w: section %d CRC32C mismatch", ErrIndexCorrupt, i)
		}
	}
	return nil
}

type fileRec struct {
	Path    string // heap-copied string (never aliases mmap)
	Size    int64
	MtimeNs int64
	CtimeNs int64
	Dev     uint64
	Ino     uint64
	Flags   uint32
}

func (p *parsedIdx) readPathCopy(off, length uint32) (string, error) {
	if uint64(off)+uint64(length) > uint64(len(p.pathBlob)) {
		return "", fmt.Errorf("%w: path offset out of bounds", ErrIndexCorrupt)
	}
	// Explicit heap copy via strings.Clone / string([]byte) so caller never aliases mmap memory.
	return strings.Clone(string(p.pathBlob[off : off+length])), nil
}

func (p *parsedIdx) fileRecord(id uint32) (fileRec, error) {
	if id >= p.hdr.FileCount {
		return fileRec{}, fmt.Errorf("%w: fileID %d out of range", ErrIndexCorrupt, id)
	}
	b := p.fileTable[uint64(id)*FileEntrySize:]
	pOff := binary.LittleEndian.Uint32(b[0:4])
	pLen := binary.LittleEndian.Uint32(b[4:8])
	path, err := p.readPathCopy(pOff, pLen)
	if err != nil {
		return fileRec{}, err
	}
	return fileRec{
		Path:    path,
		Size:    int64(binary.LittleEndian.Uint64(b[8:16])),
		MtimeNs: int64(binary.LittleEndian.Uint64(b[16:24])),
		CtimeNs: int64(binary.LittleEndian.Uint64(b[24:32])),
		Dev:     binary.LittleEndian.Uint64(b[32:40]),
		Ino:     binary.LittleEndian.Uint64(b[40:48]),
		Flags:   binary.LittleEndian.Uint32(b[48:52]),
	}, nil
}

func (p *parsedIdx) filePathBytes(id uint32) ([]byte, error) {
	if id >= p.hdr.FileCount {
		return nil, fmt.Errorf("%w: fileID %d out of range", ErrIndexCorrupt, id)
	}
	b := p.fileTable[uint64(id)*FileEntrySize:]
	off := binary.LittleEndian.Uint32(b[0:4])
	length := binary.LittleEndian.Uint32(b[4:8])
	if uint64(off)+uint64(length) > uint64(len(p.pathBlob)) {
		return nil, fmt.Errorf("%w: path offset out of bounds", ErrIndexCorrupt)
	}
	return p.pathBlob[off : off+length], nil
}

func (p *parsedIdx) dirPathBytes(idx uint32) ([]byte, error) {
	if idx >= p.hdr.DirCount {
		return nil, fmt.Errorf("%w: dirIdx %d out of range", ErrIndexCorrupt, idx)
	}
	b := p.dirTable[uint64(idx)*DirEntrySize:]
	off := binary.LittleEndian.Uint32(b[0:4])
	length := binary.LittleEndian.Uint32(b[4:8])
	if uint64(off)+uint64(length) > uint64(len(p.pathBlob)) {
		return nil, fmt.Errorf("%w: path offset out of bounds", ErrIndexCorrupt)
	}
	return p.pathBlob[off : off+length], nil
}

// lookupFileID performs a zero-allocation binary search over the sorted FileTable.
func (p *parsedIdx) lookupFileID(relPath string) (uint32, bool) {
	return p.lookupFileIDBytes([]byte(relPath))
}

func (p *parsedIdx) lookupFileIDBytes(target []byte) (uint32, bool) {
	lo, hi := uint32(0), p.hdr.FileCount
	for lo < hi {
		mid := lo + (hi-lo)/2
		pb, err := p.filePathBytes(mid)
		if err != nil {
			return 0, false
		}
		cmp := bytes.Compare(pb, target)
		if cmp < 0 {
			lo = mid + 1
		} else if cmp > 0 {
			hi = mid
		} else {
			return mid, true
		}
	}
	return 0, false
}

// hasDir checks whether relPath exists in the sorted DirTable (root "." is at index 0).
func (p *parsedIdx) hasDir(relPath string) bool {
	if p.hdr.DirCount == 0 {
		return false
	}
	if relPath == "." || relPath == "" {
		pb, err := p.dirPathBytes(0)
		return err == nil && len(pb) == 1 && pb[0] == '.'
	}
	target := []byte(relPath)
	lo := uint32(0)
	if pb, err := p.dirPathBytes(0); err == nil && len(pb) == 1 && pb[0] == '.' {
		lo = 1
	}
	hi := p.hdr.DirCount
	for lo < hi {
		mid := lo + (hi-lo)/2
		pb, err := p.dirPathBytes(mid)
		if err != nil {
			return false
		}
		cmp := bytes.Compare(pb, target)
		if cmp < 0 {
			lo = mid + 1
		} else if cmp > 0 {
			hi = mid
		} else {
			return true
		}
	}
	return false
}

func (p *parsedIdx) fileMetaRaw(id uint32) (size, mtimeNs, ctimeNs int64, dev, ino uint64, flags uint32) {
	b := p.fileTable[uint64(id)*FileEntrySize:]
	size = int64(binary.LittleEndian.Uint64(b[8:16]))
	mtimeNs = int64(binary.LittleEndian.Uint64(b[16:24]))
	ctimeNs = int64(binary.LittleEndian.Uint64(b[24:32]))
	dev = binary.LittleEndian.Uint64(b[32:40])
	ino = binary.LittleEndian.Uint64(b[40:48])
	flags = binary.LittleEndian.Uint32(b[48:52])
	return
}

func (p *parsedIdx) dirMetaRaw(idx uint32) (mtimeNs, ctimeNs int64, dev, ino uint64) {
	b := p.dirTable[uint64(idx)*DirEntrySize:]
	mtimeNs = int64(binary.LittleEndian.Uint64(b[8:16]))
	ctimeNs = int64(binary.LittleEndian.Uint64(b[16:24]))
	dev = binary.LittleEndian.Uint64(b[24:32])
	ino = binary.LittleEndian.Uint64(b[32:40])
	return
}

func (p *parsedIdx) fileFlags(id uint32) uint32 {
	b := p.fileTable[uint64(id)*FileEntrySize:]
	return binary.LittleEndian.Uint32(b[48:52])
}

type dirRec struct {
	Path    string
	MtimeNs int64
	CtimeNs int64
	Dev     uint64
	Ino     uint64
}

func (p *parsedIdx) dirRecord(idx uint32) (dirRec, error) {
	if idx >= p.hdr.DirCount {
		return dirRec{}, fmt.Errorf("%w: dirIdx %d out of range", ErrIndexCorrupt, idx)
	}
	b := p.dirTable[uint64(idx)*DirEntrySize:]
	path, err := p.readPathCopy(binary.LittleEndian.Uint32(b[0:4]), binary.LittleEndian.Uint32(b[4:8]))
	if err != nil {
		return dirRec{}, err
	}
	return dirRec{
		Path:    path,
		MtimeNs: int64(binary.LittleEndian.Uint64(b[8:16])),
		CtimeNs: int64(binary.LittleEndian.Uint64(b[16:24])),
		Dev:     binary.LittleEndian.Uint64(b[24:32]),
		Ino:     binary.LittleEndian.Uint64(b[32:40]),
	}, nil
}

type ignoreRec struct {
	Path    string
	Kind    uint32
	Present bool
	SHA256  [32]byte
}

func (p *parsedIdx) ignoreRecord(idx uint32) (ignoreRec, error) {
	if idx >= p.hdr.IgnoreCount {
		return ignoreRec{}, fmt.Errorf("%w: ignoreIdx %d out of range", ErrIndexCorrupt, idx)
	}
	b := p.ignoreTbl[uint64(idx)*IgnoreEntrySize:]
	path, err := p.readPathCopy(binary.LittleEndian.Uint32(b[0:4]), binary.LittleEndian.Uint32(b[4:8]))
	if err != nil {
		return ignoreRec{}, err
	}
	rec := ignoreRec{
		Path:    path,
		Kind:    binary.LittleEndian.Uint32(b[8:12]),
		Present: binary.LittleEndian.Uint32(b[12:16]) != 0,
	}
	copy(rec.SHA256[:], b[16:48])
	return rec, nil
}

type trigramMeta struct {
	Trigram    uint32
	Encoding   uint32 // EncVarint or EncBitset
	PostingOff uint64
	PostingLen uint32
	DocFreq    uint32
}

// lookupTrigram performs an O(1)-prefix + tiny binary search directly on the mmap TrigramDir.
func (p *parsedIdx) lookupTrigram(tri uint32) (trigramMeta, bool, error) {
	prefix := (tri >> 8) & 0xFFFF
	lo := binary.LittleEndian.Uint32(p.prefixJump[prefix*4 : prefix*4+4])
	hi := binary.LittleEndian.Uint32(p.prefixJump[(prefix+1)*4 : (prefix+1)*4+4])
	if lo > hi || hi > p.hdr.TrigramCount {
		return trigramMeta{}, false, fmt.Errorf("%w: corrupt prefix jump table", ErrIndexCorrupt)
	}
	for lo < hi {
		mid := lo + (hi-lo)/2
		off := uint64(mid) * TrigramEntrySize
		v := binary.LittleEndian.Uint32(p.trigramDir[off : off+4])
		if v < tri {
			lo = mid + 1
		} else if v > tri {
			hi = mid
		} else {
			meta := trigramMeta{
				Trigram:    v,
				Encoding:   binary.LittleEndian.Uint32(p.trigramDir[off+4 : off+8]),
				PostingOff: binary.LittleEndian.Uint64(p.trigramDir[off+8 : off+16]),
				PostingLen: binary.LittleEndian.Uint32(p.trigramDir[off+16 : off+20]),
				DocFreq:    binary.LittleEndian.Uint32(p.trigramDir[off+20 : off+24]),
			}
			if meta.PostingOff > uint64(len(p.postingBlb)) || uint64(meta.PostingLen) > uint64(len(p.postingBlb))-meta.PostingOff {
				return trigramMeta{}, false, fmt.Errorf("%w: posting slice out of bounds", ErrIndexCorrupt)
			}
			return meta, true, nil
		}
	}
	return trigramMeta{}, false, nil
}

func (p *parsedIdx) postingBytes(meta trigramMeta) []byte {
	return p.postingBlb[meta.PostingOff : meta.PostingOff+uint64(meta.PostingLen)]
}
