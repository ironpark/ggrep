package walker

import (
	"io/fs"
	"unsafe"
)

// DirEntryKind mirrors the raw dirent file type returned by the OS without calling Lstat.
type DirEntryKind uint8

const (
	KindUnknown DirEntryKind = DirEntryKind(entUnknown)
	KindReg     DirEntryKind = DirEntryKind(entReg)
	KindDir     DirEntryKind = DirEntryKind(entDir)
	KindSymlink DirEntryKind = DirEntryKind(entSymlink)
	KindOther   DirEntryKind = DirEntryKind(entOther)
)

// DirSlab is a per-worker reusable byte slab and dirent slice for low-allocation
// directory traversal. On Linux it reads raw syscall.Getdents directly into buf
// (0 *os.File, 0 unixDirent, 0 filename string allocations). On macOS/Windows/other
// it fills the slab via unsorted f.ReadDir(-1).
//
// Name views returned by Name(i) are only valid until the next ReadDir call on
// the same DirSlab; callers must copy any name that outlives the current directory.
type DirSlab struct {
	buf  []byte
	ents []rawDirent
}

// ReadDir populates the slab with all entries of diskPath (excluding "." and "..").
// Returns the number of entries read.
func (s *DirSlab) ReadDir(diskPath string) (int, error) {
	fd, err := readDirRaw(diskPath, &s.buf, &s.ents)
	if fd >= 0 {
		closeDirFD(fd)
	}
	if err != nil {
		s.ents = s.ents[:0]
		return 0, err
	}
	return len(s.ents), nil
}

// Name returns a zero-copy string view of entry i's basename inside the slab.
// Valid only until the next ReadDir call on this DirSlab.
func (s *DirSlab) Name(i int) string {
	e := s.ents[i]
	if e.nameLen == 0 {
		return ""
	}
	return unsafe.String(&s.buf[e.nameOff], e.nameLen)
}

// Kind returns the raw OS file kind for entry i.
func (s *DirSlab) Kind(i int) DirEntryKind {
	return DirEntryKind(s.ents[i].kind)
}

// Hidden reports platform-specific hidden attributes (e.g. FILE_ATTRIBUTE_HIDDEN on Windows).
func (s *DirSlab) Hidden(i int) bool {
	return s.ents[i].hidden
}

// FileMode returns (mode, known) for entry i without issuing Lstat.
// When known is false (DT_UNKNOWN or special device/fifo/socket), callers needing
// exact mode bits should fall back to os.Lstat.
func (s *DirSlab) FileMode(i int) (fs.FileMode, bool) {
	switch s.ents[i].kind {
	case entReg:
		return 0, true
	case entDir:
		return fs.ModeDir, true
	case entSymlink:
		return fs.ModeSymlink, true
	default:
		return 0, false
	}
}
