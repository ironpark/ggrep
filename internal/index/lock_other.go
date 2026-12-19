//go:build !(darwin || linux || freebsd || netbsd || openbsd || dragonfly || windows)

package index

type fileLock struct{}

func acquireFileLock(_ string, _ bool) (*fileLock, bool, error) {
	return &fileLock{}, true, nil
}

func (l *fileLock) Unlock() {}
