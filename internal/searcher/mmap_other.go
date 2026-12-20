//go:build !unix && !windows

package searcher

import (
	"compress/bzip2"
	"compress/gzip"
	"fmt"
	"io"
	"os"

	"github.com/ironpark/ggrep/internal/walker"
)

func (s *Searcher) searchFileEntryPlatform(w *workerState, ent *walker.FileEntry) bool {
	return s.searchFilePlatform(w, ent.DiskPath(), ent.DisplayPath())
}

// WithFileBytes opens diskPath and passes its contents to fn.
func WithFileBytes(diskPath string, _ bool, maxBytes int64, searchZip bool, scratch *[]byte, fn func(data []byte) bool) (bool, error) {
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
	size := fi.Size()
	if s.cfg.MaxBytes > 0 && size > s.cfg.MaxBytes {
		size = s.cfg.MaxBytes
	}
	if size == 0 {
		s.stats.Searches.Add(1)
		return s.handleEmptyFile(w, displayPath)
	}
	if s.cfg.SearchZip {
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
	}

	need := int(size)
	if cap(w.readBuf) < need {
		w.readBuf = make([]byte, need)
	}
	buf := w.readBuf[:need]
	total := 0
	for total < need {
		n, rerr := f.Read(buf[total:])
		total += n
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return true
		}
	}
	return s.searchBuffer(w, buf[:total], displayPath)
}
