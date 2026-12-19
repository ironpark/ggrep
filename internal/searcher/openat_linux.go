//go:build linux

package searcher

import (
	"syscall"
	"unsafe"

	"github.com/ironpark/ggrep/internal/walker"
)

// openEntryRO opens a directory entry using raw SYS_OPENAT with the in-place
// NUL-terminated dirent.Name pointer (zero path concatenation, zero BytePtrFromString alloc,
// zero VFS parent-directory re-walk).
func openEntryRO(w *workerState, ent *walker.FileEntry) (int, error) {
	if !ent.Explicit && ent.DirFD >= 0 && len(ent.NameBytes) > 0 {
		for {
			fd, _, errno := syscall.Syscall6(
				syscall.SYS_OPENAT,
				uintptr(ent.DirFD),
				uintptr(unsafe.Pointer(&ent.NameBytes[0])),
				uintptr(syscall.O_RDONLY|syscall.O_CLOEXEC),
				0, 0, 0,
			)
			if errno == 0 {
				return int(fd), nil
			}
			if errno == syscall.EINTR {
				continue
			}
			return -1, errno
		}
	}
	return openRO(ent.DiskPath())
}
