//go:build windows

package index

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

type mappedFile struct {
	data   []byte
	mapped bool
}

var winGenSeq atomic.Uint64

func indexHeadPath(indexPath string) string {
	return indexPath + ".head"
}

func isGenerationFile(name, base string) bool {
	return strings.HasPrefix(name, base+".g") && strings.HasSuffix(name, ".idx")
}

// resolveIndexPath returns the active immutable generation path recorded in <indexPath>.head
// when present and valid, otherwise falling back to indexPath directly.
func resolveIndexPath(indexPath string) string {
	raw, err := os.ReadFile(indexHeadPath(indexPath))
	if err != nil {
		return indexPath
	}
	genName := strings.TrimSpace(string(raw))
	base := filepath.Base(indexPath)
	if genName == "" || filepath.Base(genName) != genName || !isGenerationFile(genName, base) {
		return indexPath
	}
	return filepath.Join(filepath.Dir(indexPath), genName)
}

// openMappedFile maps the active index generation read-only via CreateFileMapping/MapViewOfFile.
// Retries briefly if a concurrent writer rotates and prunes the generation between reading .head
// and opening the file.
func openMappedFile(indexPath string) (*mappedFile, error) {
	var lastErr error
	for range 5 {
		target := resolveIndexPath(indexPath)
		mf, err := openSingleMappedFile(target)
		if err == nil {
			return mf, nil
		}
		lastErr = err
		if target != indexPath && errors.Is(err, os.ErrNotExist) {
			time.Sleep(time.Millisecond)
			continue
		}
		return nil, err
	}
	return nil, lastErr
}

func openSingleMappedFile(path string) (*mappedFile, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(
		p,
		syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		_ = syscall.CloseHandle(h)
		return nil, err
	}
	sz := (int64(info.FileSizeHigh) << 32) | int64(info.FileSizeLow)
	if sz <= 0 {
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("%w: empty index file", ErrIndexCorrupt)
	}
	mh, err := syscall.CreateFileMapping(h, nil, syscall.PAGE_READONLY, 0, 0, nil)
	if err != nil {
		_ = syscall.CloseHandle(h)
		return nil, err
	}
	addr, err := syscall.MapViewOfFile(mh, syscall.FILE_MAP_READ, 0, 0, uintptr(sz))
	// On Windows, the mapped view retains its own reference to the section and file.
	_ = syscall.CloseHandle(mh)
	_ = syscall.CloseHandle(h)
	if err != nil {
		return nil, err
	}
	// MapViewOfFile returns an unmanaged OS virtual address outside the Go heap.
	// Load through *unsafe.Pointer so `go vet -unsafeptr` accepts the conversion.
	base := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	return &mappedFile{
		data:   unsafe.Slice((*byte)(base), int(sz)),
		mapped: true,
	}, nil
}

func (m *mappedFile) Close() error {
	if m == nil || !m.mapped || m.data == nil {
		return nil
	}
	addr := uintptr(unsafe.Pointer(unsafe.SliceData(m.data)))
	m.data = nil
	m.mapped = false
	return syscall.UnmapViewOfFile(addr)
}

func withFaultGuard(fn func() error) error {
	return fn()
}

func syncDir(_ string) {}

func renameWithRetry(src, dst string) error {
	var err error
	delay := time.Millisecond
	for attempt := range 16 {
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
		if attempt == 15 {
			break
		}
		time.Sleep(delay)
		if delay < 8*time.Millisecond {
			delay *= 2
		}
	}
	return err
}

// publishIndexFile installs tmpPath as a new immutable generation file and atomically swings
// <indexPath>.head to point at it, so existing mapped views never block index replacement on Windows.
func publishIndexFile(tmpPath, indexPath string) error {
	idxDir := filepath.Dir(indexPath)
	base := filepath.Base(indexPath)
	genName := fmt.Sprintf("%s.g%d-%d.idx", base, time.Now().UnixNano(), winGenSeq.Add(1))
	genPath := filepath.Join(idxDir, genName)

	if err := os.Rename(tmpPath, genPath); err != nil {
		return err
	}

	headTmp, err := os.CreateTemp(idxDir, ".ggrep-idx-head-*.tmp")
	if err != nil {
		_ = os.Remove(genPath)
		return err
	}
	headTmpPath := headTmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = headTmp.Close()
			_ = os.Remove(headTmpPath)
			_ = os.Remove(genPath)
		}
	}()
	if err := headTmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := headTmp.WriteString(genName + "\n"); err != nil {
		return err
	}
	if err := headTmp.Sync(); err != nil {
		return err
	}
	if err := headTmp.Close(); err != nil {
		return err
	}
	if err := renameWithRetry(headTmpPath, indexHeadPath(indexPath)); err != nil {
		return err
	}
	ok = true
	pruneOldGenerations(idxDir, base, indexPath, genName)
	return nil
}

func cleanupSupersededIndex(indexPath string) {
	raw, err := os.ReadFile(indexHeadPath(indexPath))
	if err != nil {
		return
	}
	genName := strings.TrimSpace(string(raw))
	base := filepath.Base(indexPath)
	if genName == "" || filepath.Base(genName) != genName || !isGenerationFile(genName, base) {
		return
	}
	pruneOldGenerations(filepath.Dir(indexPath), base, indexPath, genName)
}

func pruneOldGenerations(idxDir, base, indexPath, keepName string) {
	ents, err := os.ReadDir(idxDir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name != keepName && isGenerationFile(name, base) {
			_ = os.Remove(filepath.Join(idxDir, name))
		}
	}
	// Remove any legacy non-generation file at indexPath so old bytes aren't retained.
	_ = os.Remove(indexPath)
}
