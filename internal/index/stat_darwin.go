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
