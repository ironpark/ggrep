package index

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

// CachedEntryKind identifies the entry type stored in a cached index tree.
type CachedEntryKind uint8

const (
	EntryFile    CachedEntryKind = iota
	EntryDir
	EntrySymlink
)

// WalkCachedTree streams every live file, directory, and symlink recorded in the mmap
// index in parallel across worker goroutines.
//
// In RefreshStrict mode, it performs a fast directory-only & ignore-file staleness check
// (~3-5 ms for 5,130 directories on the Linux kernel tree, avoiding 79k per-file lstat
// syscalls). If any ignore input changed, any directory mtime/ctime/inode changed (or is
// racy-clean), or the dirty overlay is non-empty, WalkCachedTree returns (false, nil) so
// the caller can transparently fall back to a live filesystem walk with zero stale results.
//
// The relPath string passed to visit is a zero-copy view into the mmap PathBlob valid
// only for the duration of the visit call (slash-separated, relative to root).
// Returning false from visit stops traversal early.
func (idx *Index) WalkCachedTree(
	ctx context.Context,
	threads int,
	visit func(workerID int, relPath string, kind CachedEntryKind) bool,
) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}

	snap, err := idx.pin()
	if err != nil {
		return false, err
	}
	defer snap.release()

	if len(snap.overlay.dirtyPaths) > 0 || len(snap.overlay.deletedIDs) > 0 || len(snap.overlay.deletedDeltaIDs) > 0 {
		return false, nil
	}
	hasDelta := snap.delta != nil && !snap.delta.isEmpty()
	if hasDelta && idx.cfg.RefreshMode == RefreshStrict {
		return false, nil
	}

	if threads <= 0 {
		threads = runtime.GOMAXPROCS(0)
	}
	if threads < 1 {
		threads = 1
	}

	p := snap.parsed

	// Verify directory tree + ignore inputs in RefreshStrict mode (zero per-file lstat!).
	if idx.cfg.RefreshMode == RefreshStrict {
		clean, verr := idx.verifyDirsAndIgnoresClean(ctx, p, threads)
		if verr != nil || !clean {
			return false, verr
		}
	}

	fileCount := int(p.hdr.FileCount)
	dirCount := int(p.hdr.DirCount)
	workers := min(threads, 8)
	if workers < 1 {
		workers = 1
	}

	var stopped atomic.Bool
	var firstErr atomic.Pointer[error]
	var wg sync.WaitGroup

	// Parallel scan of FileTable (files + symlinks) and DirTable (directories) directly from mmap.
	fChunk := (fileCount + workers - 1) / workers
	dChunk := (dirCount + workers - 1) / workers

	for w := range workers {
		fStart := w * fChunk
		fEnd := min(fStart+fChunk, fileCount)
		dStart := w * dChunk
		dEnd := min(dStart+dChunk, dirCount)
		if fStart >= fEnd && dStart >= dEnd {
			continue
		}
		wg.Add(1)
		go func(wid, fStart, fEnd, dStart, dEnd int) {
			defer wg.Done()
			gerr := withFaultGuard(func() error {
				for id := fStart; id < fEnd; id++ {
					if stopped.Load() || ctx.Err() != nil {
						return nil
					}
					uid := uint32(id)
					if hasDelta {
						if _, tomb := snap.delta.tombstones[uid]; tomb {
							continue
						}
					}
					flags := p.fileFlags(uid)
					if (flags & FlagDeleted) != 0 {
						continue
					}
					pb, perr := p.filePathBytes(uid)
					if perr != nil {
						return perr
					}
					if len(pb) == 0 {
						continue
					}
					kind := EntryFile
					if (flags & FlagSymlink) != 0 {
						kind = EntrySymlink
					}
					rel := unsafe.String(&pb[0], len(pb))
					if !visit(wid, rel, kind) {
						stopped.Store(true)
						return nil
					}
				}
				for id := dStart; id < dEnd; id++ {
					if stopped.Load() || ctx.Err() != nil {
						return nil
					}
					pb, perr := p.dirPathBytes(uint32(id))
					if perr != nil {
						return perr
					}
					// Skip root "." entry (fd does not print the starting root directory itself).
					if len(pb) == 0 || (len(pb) == 1 && pb[0] == '.') {
						continue
					}
					if hasDelta {
						if dd, ok := snap.delta.dirByPath[string(pb)]; ok && dd.Deleted {
							continue
						}
					}
					rel := unsafe.String(&pb[0], len(pb))
					if !visit(wid, rel, EntryDir) {
						stopped.Store(true)
						return nil
					}
				}
				return nil
			})
			if gerr != nil {
				firstErr.CompareAndSwap(nil, &gerr)
				stopped.Store(true)
			}
		}(w, fStart, fEnd, dStart, dEnd)
	}
	wg.Wait()

	// Emit delta entries & newly added delta directories in RefreshManual (--trust-index) mode.
	if hasDelta && !stopped.Load() && firstErr.Load() == nil && ctx.Err() == nil {
		for _, e := range snap.delta.entries {
			if stopped.Load() || ctx.Err() != nil {
				break
			}
			if (e.Flags & FlagDeleted) != 0 {
				continue
			}
			kind := EntryFile
			if (e.Flags & FlagSymlink) != 0 {
				kind = EntrySymlink
			}
			if !visit(0, e.RelPath, kind) {
				stopped.Store(true)
				break
			}
		}
		for _, d := range snap.delta.dirs {
			if stopped.Load() || ctx.Err() != nil {
				break
			}
			if d.Deleted || d.RelPath == "." || d.RelPath == "" || p.hasDir(d.RelPath) {
				continue
			}
			if !visit(0, d.RelPath, EntryDir) {
				stopped.Store(true)
				break
			}
		}
	}

	if ep := firstErr.Load(); ep != nil {
		return false, *ep
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return true, nil
}

// verifyDirsAndIgnoresClean validates every IgnoreTable input and DirTable entry in parallel
// without stating any regular files. Returns true iff the directory tree & ignore rules
// match the snapshot exactly (zero creates, deletes, renames, or ignore edits).
func (idx *Index) verifyDirsAndIgnoresClean(ctx context.Context, p *parsedIdx, threads int) (bool, error) {
	// 1. Check IgnoreTable (tiny: global, ancestor, per-dir .gitignore/.ignore/.rgignore/.git)
	var ignoreDirty bool
	err := withFaultGuard(func() error {
		for i := range p.hdr.IgnoreCount {
			rec, rerr := p.ignoreRecord(i)
			if rerr != nil {
				return rerr
			}
			isDir := rec.Kind == IgnoreKindGitDir
			present, sum := hashIgnoreInput(rec.Path, isDir)
			if present != rec.Present || (present && sum != rec.SHA256) {
				ignoreDirty = true
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if ignoreDirty {
		return false, nil
	}

	// 2. Parallel lstatFast of DirTable (5,130 dirs on Linux kernel -> ~3-5 ms on macOS)
	dirCount := int(p.hdr.DirCount)
	if dirCount == 0 {
		return true, nil
	}
	workers := min(threads, dirCount)
	if runtime.GOOS == "darwin" {
		workers = min(workers, 8)
	}
	if workers < 1 {
		workers = 1
	}

	rootBase := idx.absRoot
	if !strings.HasSuffix(rootBase, string(os.PathSeparator)) {
		rootBase += string(os.PathSeparator)
	}
	builtAt := p.hdr.BuiltAtUnixNs

	var dirty atomic.Bool
	var firstErr atomic.Pointer[error]
	var wg sync.WaitGroup
	dChunk := (dirCount + workers - 1) / workers

	for w := range workers {
		startI := w * dChunk
		if startI >= dirCount {
			break
		}
		endI := min(startI+dChunk, dirCount)
		wg.Add(1)
		go func(startI, endI int) {
			defer wg.Done()
			pathBuf := make([]byte, 0, len(rootBase)+256)
			pathBuf = append(pathBuf, rootBase...)
			baseLen := len(pathBuf)

			gerr := withFaultGuard(func() error {
				for i := startI; i < endI; i++ {
					if dirty.Load() || ctx.Err() != nil {
						return nil
					}
					pb, perr := p.dirPathBytes(uint32(i))
					if perr != nil {
						return perr
					}
					var disk string
					if len(pb) == 0 || (len(pb) == 1 && pb[0] == '.') {
						disk = idx.absRoot
					} else {
						pathBuf = append(pathBuf[:baseLen], pb...)
						if os.PathSeparator != '/' {
							for k := baseLen; k < len(pathBuf); k++ {
								if pathBuf[k] == '/' {
									pathBuf[k] = os.PathSeparator
								}
							}
						}
						disk = unsafe.String(&pathBuf[0], len(pathBuf))
					}
					m, ok := lstatFast(disk)
					if !ok || !m.IsDir {
						dirty.Store(true)
						return nil
					}
					mtimeNs, ctimeNs, dev, ino := p.dirMetaRaw(uint32(i))
					if isRacyTimestamp(mtimeNs, builtAt) ||
						m.MtimeNs != mtimeNs || m.CtimeNs != ctimeNs ||
						m.Ino != ino || m.Dev != dev {
						dirty.Store(true)
						return nil
					}
				}
				return nil
			})
			if gerr != nil {
				firstErr.CompareAndSwap(nil, &gerr)
				dirty.Store(true)
			}
		}(startI, endI)
	}
	wg.Wait()

	if ep := firstErr.Load(); ep != nil {
		return false, *ep
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return !dirty.Load(), nil
}
