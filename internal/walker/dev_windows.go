//go:build windows

package walker

import (
	"os"
	"syscall"
)

// getDeviceID returns the target volume's serial number for --one-file-system.
// Intentionally omits FILE_FLAG_OPEN_REPARSE_POINT so cross-volume mount points
// and directory junctions report the target volume's serial rather than the parent's.
func getDeviceID(path string, _ os.FileInfo) (uint64, bool) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	h, err := syscall.CreateFile(
		p,
		0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return 0, false
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return 0, false
	}
	return uint64(info.VolumeSerialNumber), true
}
