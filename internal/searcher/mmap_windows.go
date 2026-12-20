//go:build windows

package searcher

import (
	"compress/bzip2"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"syscall"
	"unsafe"

	"github.com/ironpark/ggrep/internal/walker"
)

const (
	// Cap each ReadFile call below math.MaxUint32 for very large files when mmap is disabled or fails.
	maxWinReadChunk = 64 << 20
	// Windows cannot mmap files over the searcher threshold guard (matching Unix mmap_unix.go).
	maxWinMmapSize = 1 << 38
)

func (s *Searcher) searchFileEntryPlatform(w *workerState, ent *walker.FileEntry) bool {
	return s.searchFilePlatform(w, ent.DiskPath(), ent.DisplayPath())
}

// openReadOnlyWin opens diskPath for reading while allowing concurrent readers, writers, and deletes.
// FILE_FLAG_BACKUP_SEMANTICS allows opening directory handles so callers can inspect FileAttributes.
func openReadOnlyWin(diskPath string) (syscall.Handle, error) {
	p, err := syscall.UTF16PtrFromString(diskPath)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	return syscall.CreateFile(
		p,
		syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
}

func mmapFileReadOnly(h syscall.Handle, size int64) ([]byte, error) {
	mh, err := syscall.CreateFileMapping(h, nil, syscall.PAGE_READONLY, 0, 0, nil)
	if err != nil {
		return nil, err
	}
	addr, err := syscall.MapViewOfFile(mh, syscall.FILE_MAP_READ, 0, 0, uintptr(size))
	// On Windows, the mapped view retains its own reference to the section and file.
	_ = syscall.CloseHandle(mh)
	if err != nil {
		return nil, err
	}
	// MapViewOfFile returns an unmanaged OS virtual address outside the Go heap.
	// Load through *unsafe.Pointer so `go vet -unsafeptr` accepts the conversion.
	base := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	return unsafe.Slice((*byte)(base), int(size)), nil
}

func unmapFileReadOnly(data []byte) {
	if len(data) == 0 {
		return
	}
	_ = syscall.UnmapViewOfFile(uintptr(unsafe.Pointer(unsafe.SliceData(data))))
}

func readAllHandle(h syscall.Handle, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		end := len(buf)
		if end-total > maxWinReadChunk {
			end = total + maxWinReadChunk
		}
		var n uint32
		err := syscall.ReadFile(h, buf[total:end], &n, nil)
		total += int(n)
		if err != nil {
			if err == syscall.ERROR_HANDLE_EOF || err == syscall.ERROR_BROKEN_PIPE {
				return total, nil
			}
			return total, err
		}
		if n == 0 {
			break
		}
	}
	return total, nil
}

// WithFileBytes opens diskPath using Windows syscalls (read-only MapViewOfFile for files >= mmapThreshold,
// reusable scratch buffer read otherwise) and passes its contents to fn.
// The byte slice is only valid for the duration of fn.
func WithFileBytes(diskPath string, useMmap bool, maxBytes int64, searchZip bool, scratch *[]byte, fn func(data []byte) bool) (bool, error) {
	if searchZip {
		return withFileBytesStdWin(diskPath, maxBytes, true, fn)
	}

	h, err := openReadOnlyWin(diskPath)
	if err != nil {
		return true, err
	}

	ft, ftErr := syscall.GetFileType(h)
	if ftErr != nil {
		_ = syscall.CloseHandle(h)
		return true, ftErr
	}
	if ft != syscall.FILE_TYPE_DISK {
		f := os.NewFile(uintptr(h), diskPath)
		defer f.Close()
		var r io.Reader = f
		if maxBytes > 0 {
			r = io.LimitReader(r, maxBytes)
		}
		data, rerr := io.ReadAll(r)
		if rerr != nil {
			return true, rerr
		}
		return fn(data), nil
	}

	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		_ = syscall.CloseHandle(h)
		return true, err
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = syscall.CloseHandle(h)
		return true, nil
	}

	size := (int64(info.FileSizeHigh) << 32) | int64(info.FileSizeLow)
	if maxBytes > 0 && size > maxBytes {
		size = maxBytes
	}
	if size == 0 {
		_ = syscall.CloseHandle(h)
		return fn(nil), nil
	}

	if useMmap && size >= mmapThreshold && size <= maxWinMmapSize {
		mapped, merr := mmapFileReadOnly(h, size)
		if merr == nil {
			_ = syscall.CloseHandle(h)
			defer unmapFileReadOnly(mapped)
			return fn(mapped), nil
		}
	}

	need := int(size)
	var buf []byte
	if scratch != nil {
		if cap(*scratch) < need {
			*scratch = make([]byte, need)
		}
		buf = (*scratch)[:need]
	} else {
		buf = make([]byte, need)
	}

	total, rerr := readAllHandle(h, buf)
	_ = syscall.CloseHandle(h)
	if rerr != nil {
		return true, rerr
	}
	return fn(buf[:total]), nil
}

func withFileBytesStdWin(diskPath string, maxBytes int64, searchZip bool, fn func(data []byte) bool) (bool, error) {
	f, err := os.Open(diskPath)
	if err != nil {
		return true, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return true, err
	}
	if fi.Size() == 0 {
		return fn(nil), nil
	}

	var r io.Reader = f
	if searchZip {
		var magic [3]byte
		n, _ := f.ReadAt(magic[:], 0)
		if n >= 2 && magic[0] == 0x1f && magic[1] == 0x8b {
			if gz, gerr := gzip.NewReader(f); gerr == nil {
				defer gz.Close()
				r = gz
			}
		} else if n >= 3 && magic[0] == 'B' && magic[1] == 'Z' && magic[2] == 'h' {
			r = bzip2.NewReader(f)
		}
	}
	if maxBytes > 0 {
		r = io.LimitReader(r, maxBytes)
	}
	data, rerr := io.ReadAll(r)
	if rerr != nil {
		return true, rerr
	}
	return fn(data), nil
}

func (s *Searcher) searchFilePlatform(w *workerState, diskPath, displayPath string) bool {
	if s.cfg.SearchZip {
		return s.searchFileStdWin(w, diskPath, displayPath)
	}

	h, err := openReadOnlyWin(diskPath)
	if err != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", diskPath, err)
		}
		return true
	}

	ft, ftErr := syscall.GetFileType(h)
	if ftErr != nil {
		_ = syscall.CloseHandle(h)
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", diskPath, ftErr)
		}
		return true
	}
	if ft != syscall.FILE_TYPE_DISK {
		f := os.NewFile(uintptr(h), diskPath)
		defer f.Close()
		return s.searchReaderWithWorker(w, f, displayPath)
	}

	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		_ = syscall.CloseHandle(h)
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", diskPath, err)
		}
		return true
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = syscall.CloseHandle(h)
		return true
	}

	size := (int64(info.FileSizeHigh) << 32) | int64(info.FileSizeLow)
	if s.cfg.MaxBytes > 0 && size > s.cfg.MaxBytes {
		size = s.cfg.MaxBytes
	}
	if size == 0 {
		_ = syscall.CloseHandle(h)
		s.stats.Searches.Add(1)
		return s.handleEmptyFile(w, displayPath)
	}

	if s.cfg.UseMmap && size >= mmapThreshold && size <= maxWinMmapSize {
		mapped, merr := mmapFileReadOnly(h, size)
		if merr == nil {
			_ = syscall.CloseHandle(h)
			defer unmapFileReadOnly(mapped)
			return s.searchBuffer(w, mapped, displayPath)
		}
	}

	need := int(size)
	if cap(w.readBuf) < need {
		w.readBuf = make([]byte, need)
	}
	buf := w.readBuf[:need]
	total, rerr := readAllHandle(h, buf)
	_ = syscall.CloseHandle(h)
	if rerr != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", diskPath, rerr)
		}
		return true
	}
	return s.searchBuffer(w, buf[:total], displayPath)
}

func (s *Searcher) searchFileStdWin(w *workerState, diskPath, displayPath string) bool {
	f, err := os.Open(diskPath)
	if err != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", diskPath, err)
		}
		return true
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return true
	}
	if fi.Size() == 0 {
		s.stats.Searches.Add(1)
		return s.handleEmptyFile(w, displayPath)
	}

	var magic [3]byte
	n, _ := f.ReadAt(magic[:], 0)
	if n >= 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		if fi.Size() <= maxInMemCompressed {
			need := int(fi.Size())
			if cap(w.readBuf) < need {
				w.readBuf = make([]byte, need)
			}
			buf := w.readBuf[:need]
			got, rerr := io.ReadFull(f, buf)
			if rerr == nil || rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
				return s.searchCompressedData(w, buf[:got], displayPath)
			}
			return true
		}
		return s.searchGzipReader(w, f, nil, displayPath)
	} else if n >= 3 && magic[0] == 'B' && magic[1] == 'Z' && magic[2] == 'h' {
		return s.searchDecompressedReader(w, bzip2.NewReader(f), displayPath)
	}

	var r io.Reader = f
	if s.cfg.MaxBytes > 0 {
		r = io.LimitReader(r, s.cfg.MaxBytes)
	}
	data, rerr := io.ReadAll(r)
	if rerr != nil {
		return true
	}
	return s.searchBuffer(w, data, displayPath)
}
