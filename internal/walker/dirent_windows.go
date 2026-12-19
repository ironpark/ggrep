//go:build windows

package walker

import (
	"os"
	"syscall"
)

const (
	entUnknown uint8 = 0
	entReg     uint8 = 1
	entDir     uint8 = 2
	entSymlink uint8 = 3
	entOther   uint8 = 4
)

type rawDirent struct {
	nameOff int
	nameLen int
	kind    uint8
	hidden  bool
}

// readDirRaw uses os.Open + ReadDir(-1), which on Windows calls GetFileInformationByHandleEx
// (FileIdBothDirectoryInfo) and caches Win32FileAttributeData on each entry with no extra syscalls.
// This lets us inspect FILE_ATTRIBUTE_HIDDEN and directory junctions (FILE_ATTRIBUTE_REPARSE_POINT)
// at zero syscall cost.
func readDirRaw(diskPath string, dirBuf *[]byte, ents *[]rawDirent) (int, error) {
	f, err := os.Open(diskPath)
	if err != nil {
		return -1, err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return -1, err
	}

	buf := (*dirBuf)[:0]
	out := (*ents)[:0]
	for _, ent := range entries {
		name := ent.Name()
		off := len(buf)
		buf = append(buf, name...)
		buf = append(buf, 0)
		t := ent.Type()
		var kind uint8
		switch {
		case t.IsRegular():
			kind = entReg
		case t.IsDir():
			kind = entDir
		case t&os.ModeSymlink != 0:
			kind = entSymlink
		case t == 0:
			kind = entUnknown
		default:
			kind = entOther
		}
		var hidden bool
		if fi, ierr := ent.Info(); ierr == nil {
			if w, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
				hidden = w.FileAttributes&syscall.FILE_ATTRIBUTE_HIDDEN != 0
				// Directory junctions / mount points have ModeIrregular (not ModeSymlink) in Go stdlib.
				// Classify them as entSymlink so default walks skip them and -L follows them with cycle checks.
				if w.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 &&
					w.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
					kind = entSymlink
				}
			}
		}
		out = append(out, rawDirent{nameOff: off, nameLen: len(name), kind: kind, hidden: hidden})
	}
	*dirBuf = buf
	*ents = out
	return -1, nil
}

func closeDirFD(fd int) {}
