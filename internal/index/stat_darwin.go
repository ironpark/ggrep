//go:build darwin

package index

import (
	"os"
	"syscall"
)

type fileMeta struct {
	Size    int64
	MtimeNs int64
	CtimeNs int64
	Dev     uint64
	Ino     uint64
	IsDir   bool
}

func extractFileMeta(fi os.FileInfo) fileMeta {
	m := fileMeta{
		Size:    fi.Size(),
		MtimeNs: fi.ModTime().UnixNano(),
		CtimeNs: fi.ModTime().UnixNano(),
		IsDir:   fi.IsDir(),
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		m.Dev = uint64(st.Dev)
		m.Ino = st.Ino
		m.MtimeNs = st.Mtimespec.Nano()
		m.CtimeNs = st.Ctimespec.Nano()
	}
	return m
}

// fstatFast performs a zero-FileInfo-allocation fstat on an open file descriptor.
func fstatFast(f *os.File) (fileMeta, bool) {
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return fileMeta{}, false
	}
	return fileMeta{
		Size:    st.Size,
		MtimeNs: st.Mtimespec.Nano(),
		CtimeNs: st.Ctimespec.Nano(),
		Dev:     uint64(st.Dev),
		Ino:     st.Ino,
		IsDir:   (st.Mode & syscall.S_IFMT) == syscall.S_IFDIR,
	}, true
}

// lstatFast performs a zero-FileInfo-allocation lstat using a stack-allocated Stat_t.
func lstatFast(path string) (fileMeta, bool) {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return fileMeta{}, false
	}
	return fileMeta{
		Size:    st.Size,
		MtimeNs: st.Mtimespec.Nano(),
		CtimeNs: st.Ctimespec.Nano(),
		Dev:     uint64(st.Dev),
		Ino:     st.Ino,
		IsDir:   (st.Mode & syscall.S_IFMT) == syscall.S_IFDIR,
	}, true
}
