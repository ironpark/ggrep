//go:build windows

package index

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	fileBasicInfoClass           = 0
	fileIdBothDirectoryInfoClass = 10
	fileReadAttributes           = 0x0080
	fileFlagBackupSemantics      = 0x02000000
	fileFlagOpenReparsePoint     = 0x00200000
	winErrorNoMoreFiles          = syscall.Errno(18)
)

var (
	kernel32Stat                     = syscall.NewLazyDLL("kernel32.dll")
	procGetFileInformationByHandleEx = kernel32Stat.NewProc("GetFileInformationByHandleEx")
)

type fileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

type fileMeta struct {
	Size    int64
	MtimeNs int64
	CtimeNs int64
	Dev     uint64
	Ino     uint64
	IsDir   bool
}

func filetimeToUnixNano(ft int64) int64 {
	if ft == 0 {
		return 0
	}
	f := syscall.Filetime{
		LowDateTime:  uint32(ft),
		HighDateTime: uint32(ft >> 32),
	}
	return f.Nanoseconds()
}

func statHandle(h syscall.Handle) (fileMeta, bool) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return fileMeta{}, false
	}
	mtime := info.LastWriteTime.Nanoseconds()
	m := fileMeta{
		Size:    int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow),
		MtimeNs: mtime,
		CtimeNs: mtime,
		Dev:     uint64(info.VolumeSerialNumber),
		Ino:     uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
		IsDir:   (info.FileAttributes & syscall.FILE_ATTRIBUTE_DIRECTORY) != 0,
	}

	var basic fileBasicInfo
	r1, _, _ := procGetFileInformationByHandleEx.Call(
		uintptr(h),
		uintptr(fileBasicInfoClass),
		uintptr(unsafe.Pointer(&basic)),
		uintptr(unsafe.Sizeof(basic)),
	)
	if r1 != 0 {
		if basic.LastWriteTime != 0 {
			m.MtimeNs = filetimeToUnixNano(basic.LastWriteTime)
		}
		if basic.ChangeTime != 0 {
			m.CtimeNs = filetimeToUnixNano(basic.ChangeTime)
		} else {
			m.CtimeNs = m.MtimeNs
		}
	}
	return m, true
}

func extractFileMeta(fi os.FileInfo) fileMeta {
	return fileMeta{
		Size:    fi.Size(),
		MtimeNs: fi.ModTime().UnixNano(),
		CtimeNs: fi.ModTime().UnixNano(),
		IsDir:   fi.IsDir(),
	}
}

func fstatFast(f *os.File) (fileMeta, bool) {
	h := syscall.Handle(f.Fd())
	m, ok := statHandle(h)
	runtime.KeepAlive(f)
	if ok {
		return m, true
	}
	fi, err := f.Stat()
	if err != nil {
		return fileMeta{}, false
	}
	return extractFileMeta(fi), true
}

// lstatFast queries NTFS ChangeTime, LastWriteTime, Size, VolumeSerialNumber (Dev),
// and 64-bit FileIndex (Ino) without following reparse points/symlinks.
func lstatFast(path string) (fileMeta, bool) {
	p, err := syscall.UTF16PtrFromString(path)
	if err == nil {
		h, cerr := syscall.CreateFile(
			p,
			fileReadAttributes,
			syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
			nil,
			syscall.OPEN_EXISTING,
			fileFlagBackupSemantics|fileFlagOpenReparsePoint,
			0,
		)
		if cerr == nil {
			m, ok := statHandle(h)
			_ = syscall.CloseHandle(h)
			if ok {
				return m, true
			}
		}
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return fileMeta{}, false
	}
	return extractFileMeta(fi), true
}
