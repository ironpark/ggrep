//go:build linux

package walker

import (
	"syscall"
	"unsafe"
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

// readDirRaw reads all directory entries from diskPath using raw syscall.Getdents
// into per-worker reusable buffers (zero *os.File, zero unixDirent, zero string allocations).
func readDirRaw(diskPath string, dirBuf *[]byte, ents *[]rawDirent) (int, error) {
	fd, err := openDirRO(diskPath)
	if err != nil {
		return -1, err
	}

	if cap(*dirBuf) < 32*1024 {
		*dirBuf = make([]byte, 32*1024)
	}
	buf := *dirBuf
	used := 0

	for {
		if len(buf)-used < 8*1024 {
			nb := make([]byte, len(buf)*2)
			copy(nb, buf[:used])
			buf = nb
			*dirBuf = buf
		}
		n, gerr := syscall.Getdents(fd, buf[used:])
		if gerr != nil {
			if gerr == syscall.EINTR {
				continue
			}
			_ = syscall.Close(fd)
			return -1, gerr
		}
		if n <= 0 {
			break
		}
		used += n
	}

	out := (*ents)[:0]
	const nameFieldOff = int(unsafe.Offsetof(syscall.Dirent{}.Name))
	off := 0
	for off+nameFieldOff <= used {
		d := (*syscall.Dirent)(unsafe.Pointer(&buf[off]))
		reclen := int(d.Reclen)
		if reclen <= 0 || off+reclen > used {
			break
		}
		if d.Ino != 0 {
			nOff := off + nameFieldOff
			// Find NUL terminator of Name
			maxLen := reclen - nameFieldOff
			nlen := 0
			for nlen < maxLen && buf[nOff+nlen] != 0 {
				nlen++
			}
			if nlen > 0 && !(nlen == 1 && buf[nOff] == '.') && !(nlen == 2 && buf[nOff] == '.' && buf[nOff+1] == '.') {
				var kind uint8
				switch d.Type {
				case syscall.DT_REG:
					kind = entReg
				case syscall.DT_DIR:
					kind = entDir
				case syscall.DT_LNK:
					kind = entSymlink
				case syscall.DT_UNKNOWN:
					kind = entUnknown
				default:
					kind = entOther
				}
				out = append(out, rawDirent{
					nameOff: nOff,
					nameLen: nlen,
					kind:    kind,
				})
			}
		}
		off += reclen
	}
	*ents = out
	return fd, nil
}

func openDirRO(path string) (int, error) {
	for {
		fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
		if err == syscall.EINTR {
			continue
		}
		return fd, err
	}
}

func closeDirFD(fd int) {
	if fd >= 0 {
		_ = syscall.Close(fd)
	}
}
