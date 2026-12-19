//go:build !(darwin || linux || freebsd || netbsd || openbsd || dragonfly || windows)

package index

import (
	"fmt"
	"os"
)

type mappedFile struct {
	data []byte
}

// On Windows and non-Unix platforms, read the index into a heap slice and close the handle
// immediately so atomic file replacement is never blocked by an active file mapping.
func openMappedFile(path string) (*mappedFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty index file", ErrIndexCorrupt)
	}
	return &mappedFile{data: data}, nil
}

func (m *mappedFile) Close() error {
	if m != nil {
		m.data = nil
	}
	return nil
}

func withFaultGuard(fn func() error) error {
	return fn()
}

func syncDir(_ string) {}

func publishIndexFile(tmpPath, indexPath string) error {
	return os.Rename(tmpPath, indexPath)
}

func cleanupSupersededIndex(_ string) {}
