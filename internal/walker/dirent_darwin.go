//go:build darwin

package walker

import "os"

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

// On Darwin, syscall.Getdirentries is emulated in Go stdlib via Seek + openat(".") + fdopendir + closedir
// on every call, making os.Open + f.ReadDir(-1) significantly faster (single fdopendir/readdir_r/closedir).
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
		out = append(out, rawDirent{nameOff: off, nameLen: len(name), kind: kind})
	}
	*dirBuf = buf
	*ents = out
	return -1, nil
}

func closeDirFD(fd int) {}
