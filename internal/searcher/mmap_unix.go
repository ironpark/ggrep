//go:build unix

package searcher

import (
	"compress/bzip2"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/ironpark/ggrep/internal/printer"
	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/walker"
)

// searchFileEntryPlatform is the zero-allocation hot path for directory-walked files:
// uses openat (Linux) / reusable pathBuf (Darwin), read-first (zero fstat for <128KB DT_REG files),
// and lazy displayPath materialization (zero path string allocs on non-matching files).
func (s *Searcher) searchFileEntryPlatform(w *workerState, ent *walker.FileEntry) bool {
	if ent.Explicit || !ent.KnownReg || s.cfg.UseMmap || s.cfg.MaxBytes > 0 {
		return s.searchFilePlatform(w, ent.DiskPath(), ent.DisplayPath())
	}

	fd, err := openEntryRO(w, ent)
	if err != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", ent.DiskPath(), err)
		}
		return true
	}

	// Read-first into 128KB per-worker buffer: skips syscall.Fstat completely for 99%+ of source files!
	buf := w.readBuf
	var n int
	for {
		var rerr error
		n, rerr = syscall.Read(fd, buf)
		if rerr == syscall.EINTR {
			continue
		}
		if rerr != nil {
			_ = syscall.Close(fd)
			if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
				fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", ent.DiskPath(), rerr)
			}
			return true
		}
		break
	}

	if n == 0 {
		_ = syscall.Close(fd)
		w.searches++
		if s.cfg.Printer.Mode == printer.ModeFilesWithoutMatch || s.cfg.Printer.IncludeZero {
			return s.handleEmptyFile(w, ent.DisplayPath())
		}
		return true
	}

	var data []byte
	if n < len(buf) {
		_ = syscall.Close(fd)
		data = buf[:n]
	} else {
		// File is >= len(buf) (128KB): fstat once to get exact size and read remainder.
		var st syscall.Stat_t
		if ferr := syscall.Fstat(fd, &st); ferr != nil {
			_ = syscall.Close(fd)
			return true
		}
		size := int(st.Size)
		if s.cfg.SearchZip && size > maxInMemCompressed {
			_ = syscall.Close(fd)
			return s.searchFileStd(w, ent.DiskPath(), ent.DisplayPath())
		}
		if size <= n {
			_ = syscall.Close(fd)
			data = buf[:n]
		} else {
			if cap(w.readBuf) < size {
				nb := make([]byte, size)
				copy(nb, buf[:n])
				w.readBuf = nb
			}
			full := w.readBuf[:size]
			total := n
			for total < size {
				m, rerr := syscall.Read(fd, full[total:])
				if m > 0 {
					total += m
				}
				if rerr != nil {
					if rerr == syscall.EINTR {
						continue
					}
					break
				}
				if m == 0 {
					break
				}
			}
			_ = syscall.Close(fd)
			data = full[:total]
		}
	}

	if s.cfg.SearchZip && (isGzipMagic(data) || isBzip2Magic(data)) {
		return s.searchCompressedData(w, data, ent.DisplayPath())
	}

	// Fast zero-alloc reject path for non-matching files (99.9%+ of files in code search):
	// avoids displayPath allocation, time.Now(), and output buffer setup!
	needsDecode := (s.cfg.Encoding != EncodingAuto && s.cfg.Encoding != EncodingNone && s.cfg.Encoding != EncodingUTF8) ||
		(s.cfg.Encoding == EncodingAuto && len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)))
	mode := s.cfg.Printer.Mode
	if !needsDecode && !s.cfg.InvertMatch && !s.cfg.Passthru && !s.cfg.Printer.IncludeZero && mode != printer.ModeFilesWithoutMatch {
		if s.cfg.Binary != BinaryText {
			sniffLen := min(len(data), binarySniff)
			if simdsearch.ContainsZeroByte(data[:sniffLen]) && s.cfg.Binary == BinarySkip {
				w.searches++
				w.bytesSearched += int64(len(data))
				return true
			}
		}
		if !s.cfg.Matcher.HasAnyMatch(data) {
			w.searches++
			w.bytesSearched += int64(len(data))
			return true
		}
	}

	return s.searchBuffer(w, data, ent.DisplayPath())
}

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
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", diskPath, err)
		}
		return true
	}

	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", diskPath, err)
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
		return s.searchReaderWithWorker(w, f, displayPath)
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
				fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", diskPath, rerr)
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

	data, rerr := io.ReadAll(f)
	if rerr != nil {
		return true
	}
	return s.searchBuffer(w, data, displayPath)
}
