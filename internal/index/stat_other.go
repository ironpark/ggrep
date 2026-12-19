//go:build !darwin && !linux

package index

import "os"

type fileMeta struct {
	Size    int64
	MtimeNs int64
	CtimeNs int64
	Dev     uint64
	Ino     uint64
	IsDir   bool
}

func extractFileMeta(fi os.FileInfo) fileMeta {
	return fileMeta{
		Size:    fi.Size(),
		MtimeNs: fi.ModTime().UnixNano(),
		CtimeNs: fi.ModTime().UnixNano(),
		IsDir:   fi.IsDir(),
	}
}

func lstatFast(path string) (fileMeta, bool) {
	fi, err := os.Lstat(path)
	if err != nil {
		return fileMeta{}, false
	}
	return extractFileMeta(fi), true
}
