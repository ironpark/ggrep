//go:build windows

package index

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

type batchRefreshResult struct {
	dirsChecked   int
	filesChecked  int
	changedDirs   []string
	deletedDirs   []string
	modifiedIDs   []uint32
	modifiedPaths []string
	removedIDs    []uint32
}

// refreshDirsAndFilesBatch enumerates every directory in DirTable once via
// os.Open + f.Stat + f.ReadDir(-1) (which uses FileIdBothDirectoryInfo on Windows),
// avoiding tens of thousands of individual GetFileAttributesEx calls during RefreshStrict.
// Returns handled=false if a directory read fails transiently so the caller can fall back
// to the per-file lstat path safely.
func refreshDirsAndFilesBatch(
	ctx context.Context,
	p *parsedIdx,
	absRoot string,
	rootBase string,
	deletedOverlay map[uint32]struct{},
	workers int,
) (batchRefreshResult, bool, error) {
	var res batchRefreshResult
	dirCount := int(p.hdr.DirCount)
	fileCount := int(p.hdr.FileCount)
	if dirCount == 0 {
		return res, false, nil
	}

	hasDeleted := len(deletedOverlay) > 0
	var seen []atomic.Bool
	if fileCount > 0 {
		seen = make([]atomic.Bool, fileCount)
	}

	dw := min(workers, dirCount)
	dChunk := (dirCount + dw - 1) / dw
	var (
		mu         sync.Mutex
		wg         sync.WaitGroup
		dirsCheck  atomic.Int64
		filesCheck atomic.Int64
		abortBatch atomic.Bool
		firstErr   atomic.Pointer[error]
	)

	for w := range dw {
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
			relBuf := make([]byte, 0, 256)

			var (
				localDirsChecked  int64
				localFilesChecked int64
				localChangedDirs  []string
				localDeletedDirs  []string
				localModIDs       []uint32
				localModPaths     []string
				localRemIDs       []uint32
			)

			gerr := withFaultGuard(func() error {
				for i := startI; i < endI; i++ {
					if ctx.Err() != nil || abortBatch.Load() {
						return nil
					}
					pb, perr := p.dirPathBytes(uint32(i))
					if perr != nil {
						return perr
					}
					localDirsChecked++
					isRoot := len(pb) == 0 || (len(pb) == 1 && pb[0] == '.')
					var disk string
					if isRoot {
						disk = absRoot
					} else {
						pathBuf = append(pathBuf[:baseLen], pb...)
						for k := baseLen; k < len(pathBuf); k++ {
							if pathBuf[k] == '/' {
								pathBuf[k] = os.PathSeparator
							}
						}
						disk = string(pathBuf)
					}

					f, oerr := os.Open(disk)
					if oerr != nil {
						localDeletedDirs = append(localDeletedDirs, strings.Clone(string(pb)))
						continue
					}
					fi, serr := f.Stat()
					if serr != nil || !fi.IsDir() {
						_ = f.Close()
						localDeletedDirs = append(localDeletedDirs, strings.Clone(string(pb)))
						continue
					}
					mtimeNs, ctimeNs, dev, ino := p.dirMetaRaw(uint32(i))
					dm := extractFileMeta(fi)
					racyDir := isRacyTimestamp(mtimeNs, p.hdr.BuiltAtUnixNs)
					if racyDir || dm.MtimeNs != mtimeNs || dm.CtimeNs != ctimeNs || dm.Ino != ino || dm.Dev != dev {
						localChangedDirs = append(localChangedDirs, strings.Clone(string(pb)))
					}

					entries, rerr := f.ReadDir(-1)
					_ = f.Close()
					if rerr != nil {
						abortBatch.Store(true)
						return nil
					}
					if fileCount == 0 {
						continue
					}

					relPrefixLen := 0
					if !isRoot {
						relBuf = append(relBuf[:0], pb...)
						relBuf = append(relBuf, '/')
						relPrefixLen = len(relBuf)
					}

					for _, ent := range entries {
						if ent.IsDir() {
							continue
						}
						relBuf = append(relBuf[:relPrefixLen], ent.Name()...)
						uid, ok := p.lookupFileIDBytes(relBuf)
						if !ok {
							continue
						}
						seen[uid].Store(true)
						if hasDeleted {
							if _, del := deletedOverlay[uid]; del {
								continue
							}
						}
						size, fmtimeNs, fctimeNs, fdev, fino, flags := p.fileMetaRaw(uid)
						if (flags & (FlagDeleted | FlagSymlink)) != 0 {
							continue
						}
						localFilesChecked++
						efi, ierr := ent.Info()
						if ierr != nil {
							abortBatch.Store(true)
							return nil
						}
						fm := extractFileMeta(efi)
						if fm.IsDir {
							localRemIDs = append(localRemIDs, uid)
							continue
						}
						racy := (flags & FlagRacyClean) != 0
						if racy || fm.Size != size || fm.MtimeNs != fmtimeNs ||
							fm.CtimeNs != fctimeNs || fm.Ino != fino || fm.Dev != fdev {
							localModIDs = append(localModIDs, uid)
							localModPaths = append(localModPaths, strings.Clone(string(relBuf)))
						}
					}
				}
				return nil
			})

			dirsCheck.Add(localDirsChecked)
			filesCheck.Add(localFilesChecked)
			if len(localChangedDirs) > 0 || len(localDeletedDirs) > 0 || len(localModIDs) > 0 || len(localRemIDs) > 0 {
				mu.Lock()
				res.changedDirs = append(res.changedDirs, localChangedDirs...)
				res.deletedDirs = append(res.deletedDirs, localDeletedDirs...)
				res.modifiedIDs = append(res.modifiedIDs, localModIDs...)
				res.modifiedPaths = append(res.modifiedPaths, localModPaths...)
				res.removedIDs = append(res.removedIDs, localRemIDs...)
				mu.Unlock()
			}
			if gerr != nil {
				firstErr.CompareAndSwap(nil, &gerr)
			}
		}(startI, endI)
	}
	wg.Wait()

	if ep := firstErr.Load(); ep != nil {
		return res, true, *ep
	}
	if err := ctx.Err(); err != nil {
		return res, true, err
	}
	if abortBatch.Load() {
		return res, false, nil
	}

	// Any live base FileTable entry not seen in its parent directory listing was removed.
	var extraChecked int64
	if fileCount > 0 {
		err := withFaultGuard(func() error {
			for id := range fileCount {
				if seen[id].Load() {
					continue
				}
				uid := uint32(id)
				if hasDeleted {
					if _, del := deletedOverlay[uid]; del {
						continue
					}
				}
				_, _, _, _, _, flags := p.fileMetaRaw(uid)
				if (flags & (FlagDeleted | FlagSymlink)) != 0 {
					continue
				}
				extraChecked++
				res.removedIDs = append(res.removedIDs, uid)
			}
			return nil
		})
		if err != nil {
			return res, true, err
		}
	}

	res.dirsChecked = int(dirsCheck.Load())
	res.filesChecked = int(filesCheck.Load() + extraChecked)
	return res, true, nil
}
