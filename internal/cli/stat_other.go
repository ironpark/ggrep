//go:build !darwin && !linux

package cli

import (
	"os"
	"time"
)

type extFileStat struct {
	UID    uint32
	GID    uint32
	Ino    uint64
	Nlink  uint64
	Blocks int64
	Atime  time.Time
	Ctime  time.Time
	HasSys bool
}

func extractExtStat(fi os.FileInfo) extFileStat {
	mt := fi.ModTime()
	blocks := (fi.Size() + 511) / 512
	return extFileStat{
		Nlink:  1,
		Blocks: blocks,
		Atime:  mt,
		Ctime:  mt,
		HasSys: false,
	}
}
