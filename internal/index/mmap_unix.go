//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package index

import (
	"fmt"
	"os"
	"runtime/debug"
	"syscall"
)

type mappedFile struct {
	data   []byte
	mapped bool
}

func openMappedFile(path string) (*mappedFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	sz := fi.Size()
	if sz <= 0 {
		return nil, fmt.Errorf("%w: empty index file", ErrIndexCorrupt)
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, int(sz), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	return &mappedFile{data: data, mapped: true}, nil
}

func (m *mappedFile) Close() error {
	if m == nil || !m.mapped || m.data == nil {
		return nil
	}
	data := m.data
	m.data = nil
	m.mapped = false
	return syscall.Munmap(data)
}

// withFaultGuard converts OS SIGBUS/SIGSEGV faults (e.g. an externally truncated mmap file)
// into ErrIndexCorrupt instead of crashing the process.
func withFaultGuard(fn func() error) (err error) {
	prev := debug.SetPanicOnFault(true)
	defer func() {
		debug.SetPanicOnFault(prev)
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: mmap fault (%v)", ErrIndexCorrupt, r)
		}
	}()
	return fn()
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

func publishIndexFile(tmpPath, indexPath string) error {
	return os.Rename(tmpPath, indexPath)
}

func cleanupSupersededIndex(_ string) {}
