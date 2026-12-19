//go:build unix && !linux

package searcher

import (
	"path/filepath"
	"unsafe"

	"github.com/ironpark/ggrep/internal/walker"
)

// openEntryRO opens a directory entry building the path inside the worker's reusable
// pathBuf to avoid per-file Go string allocations.
func openEntryRO(w *workerState, ent *walker.FileEntry) (int, error) {
	if ent.Explicit {
		return openRO(ent.DiskDir)
	}
	dir := ent.DiskDir
	if dir == "" || dir == "." {
		return openRO(ent.Name)
	}
	w.pathBuf = append(w.pathBuf[:0], dir...)
	if w.pathBuf[len(w.pathBuf)-1] != filepath.Separator {
		w.pathBuf = append(w.pathBuf, filepath.Separator)
	}
	w.pathBuf = append(w.pathBuf, ent.NameBytes...)
	return openRO(unsafe.String(&w.pathBuf[0], len(w.pathBuf)))
}
