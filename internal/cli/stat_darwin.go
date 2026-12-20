//go:build darwin

package cli

import (
	"os"
	"syscall"
	"time"
)

type extFileStat struct {
	UID    uint32
	GID    uint32
	Ino    uint64
	Nlink  uint64
	Blocks int64 // 512-byte blocks
	Atime  time.Time
	Ctime  time.Time
	HasSys bool
}

func extractExtStat(fi os.FileInfo) extFileStat {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		mt := fi.ModTime()
		return extFileStat{Atime: mt, Ctime: mt, Nlink: 1}
	}
	return extFileStat{
		UID:    st.Uid,
		GID:    st.Gid,
		Ino:    st.Ino,
		Nlink:  uint64(st.Nlink),
		Blocks: st.Blocks,
		Atime:  time.Unix(st.Atimespec.Sec, st.Atimespec.Nsec),
		Ctime:  time.Unix(st.Ctimespec.Sec, st.Ctimespec.Nsec),
		HasSys: true,
	}
}
