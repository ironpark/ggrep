//go:build unix

package searcher

import (
	"compress/bzip2"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"syscall"
)

// searchFilePlatform uses raw Unix syscalls (open/fstat/read/mmap/close) with
// stack-allocated Stat_t and per-worker reusable buffers to eliminate *os.File
// heap allocations and GC finalizer overhead on every file.
func (s *Searcher) searchFilePlatform(w *workerState, diskPath, displayPath string) bool {
	// If -z / --search-zip is enabled, use *os.File for gzip/bzip2 streaming readers.
	if s.cfg.SearchZip {
		return s.searchFileStd(w, diskPath, displayPath)
	}

	fd, err := openRO(diskPath)
	if err != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "ggrep: %s: %v\n", diskPath, err)
		}
		return true
	}

	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "ggrep: %s: %v\n", diskPath, err)
		}
		return true
	}

	modeType := st.Mode & syscall.S_IFMT
	if modeType == syscall.S_IFDIR {
		_ = syscall.Close(fd)
		return true
	}
	if modeType != syscall.S_IFREG {
		// FIFO / character device / process substitution (/dev/fd/N)
		f := os.NewFile(uintptr(fd), diskPath)
		defer f.Close()
		return s.SearchReader(f, displayPath)
	}

	size := st.Size
	if s.cfg.MaxBytes > 0 && size > s.cfg.MaxBytes {
		size = s.cfg.MaxBytes
	}

	if size == 0 {
		_ = syscall.Close(fd)
		s.stats.Searches.Add(1)
		return s.handleEmptyFile(w, displayPath)
	}

	// Zero-copy mmap for files >= mmapThreshold
	if s.cfg.UseMmap && size >= mmapThreshold && size <= (1<<38) {
		mapped, merr := syscall.Mmap(fd, 0, int(size), syscall.PROT_READ, syscall.MAP_SHARED)
		if merr == nil {
			// On Unix, the mapping stays valid after closing the fd immediately!
			_ = syscall.Close(fd)
			defer func() { _ = syscall.Munmap(mapped) }()
			return s.searchBuffer(w, mapped, displayPath)
		}
	}

	// Read into per-worker reusable buffer (zero heap allocations for files <= cap(w.readBuf)).
	need := int(size)
	if cap(w.readBuf) < need {
		w.readBuf = make([]byte, need)
	}
	buf := w.readBuf[:need]
	total := 0
	for total < need {
		n, rerr := syscall.Read(fd, buf[total:])
		if n > 0 {
			total += n
		}
		if rerr != nil {
			if rerr == syscall.EINTR {
				continue
			}
			_ = syscall.Close(fd)
			if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
				fmt.Fprintf(s.cfg.ErrWriter, "ggrep: %s: %v\n", diskPath, rerr)
			}
			return true
		}
		if n == 0 {
			break
		}
	}
	_ = syscall.Close(fd)

	return s.searchBuffer(w, buf[:total], displayPath)
}

// WithFileBytes opens diskPath using raw Unix syscalls (mmap for files >= 64KB,
// direct read otherwise) and passes the file contents to fn. The byte slice is only
// valid for the duration of fn.
func WithFileBytes(diskPath string, useMmap bool, maxBytes int64, searchZip bool, scratch *[]byte, fn func(data []byte) bool) (bool, error) {
	if searchZip {
		return withFileBytesStd(diskPath, maxBytes, true, fn)
	}

	fd, err := openRO(diskPath)
	if err != nil {
		return true, err
	}

	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		return true, err
	}

	modeType := st.Mode & syscall.S_IFMT
	if modeType == syscall.S_IFDIR {
		_ = syscall.Close(fd)
		return true, nil
	}
	if modeType != syscall.S_IFREG {
		f := os.NewFile(uintptr(fd), diskPath)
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

	size := st.Size
	if maxBytes > 0 && size > maxBytes {
		size = maxBytes
	}
	if size == 0 {
		_ = syscall.Close(fd)
		return fn(nil), nil
	}

	if useMmap && size >= mmapThreshold && size <= (1<<38) {
		mapped, merr := syscall.Mmap(fd, 0, int(size), syscall.PROT_READ, syscall.MAP_SHARED)
		if merr == nil {
			_ = syscall.Close(fd)
			defer func() { _ = syscall.Munmap(mapped) }()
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

	total := 0
	for total < need {
		n, rerr := syscall.Read(fd, buf[total:])
		if n > 0 {
			total += n
		}
		if rerr != nil {
			if rerr == syscall.EINTR {
				continue
			}
			_ = syscall.Close(fd)
			return true, rerr
		}
		if n == 0 {
			break
		}
	}
	_ = syscall.Close(fd)
	return fn(buf[:total]), nil
}

func withFileBytesStd(diskPath string, maxBytes int64, searchZip bool, fn func(data []byte) bool) (bool, error) {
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

func openRO(path string) (int, error) {
	for {
		fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err == syscall.EINTR {
			continue
		}
		return fd, err
	}
}

func (s *Searcher) searchFileStd(w *workerState, diskPath, displayPath string) bool {
	f, err := os.Open(diskPath)
	if err != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "ggrep: %s: %v\n", diskPath, err)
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
		if gz, gerr := gzip.NewReader(f); gerr == nil {
			defer gz.Close()
			return s.SearchReader(gz, displayPath)
		}
	} else if n >= 3 && magic[0] == 'B' && magic[1] == 'Z' && magic[2] == 'h' {
		return s.SearchReader(bzip2.NewReader(f), displayPath)
	}

	data, rerr := io.ReadAll(f)
	if rerr != nil {
		return true
	}
	return s.searchBuffer(w, data, displayPath)
}
