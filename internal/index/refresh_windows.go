//go:build windows

package index

import (
	"context"
	"encoding/binary"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode/utf16"
	"unsafe"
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
// GetFileInformationByHandleEx(FileIdBothDirectoryInfo), reading Size, LastWriteTime,
// NTFS ChangeTime (CtimeNs), and 64-bit FileId (Ino) for every entry in one syscall
// per directory with zero per-entry heap allocations.
// Returns handled=false if a directory read fails transiently so the caller can fall back
// to the per-file lstatFast path safely.
func refreshDirsAndFilesBatch(
	ctx context.Context,
	p *parsedIdx,
	delta *deltaSegment,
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
			dirInfoBuf := make([]byte, 64*1024)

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
						if delta != nil {
							if dd, ok := delta.dirByPath[string(pb)]; ok && dd.Deleted {
								continue
							}
						}
						localDeletedDirs = append(localDeletedDirs, strings.Clone(string(pb)))
						continue
					}
					dm, dok := fstatFast(f)
					if !dok || !dm.IsDir {
						_ = f.Close()
						if delta != nil {
							if dd, ok := delta.dirByPath[string(pb)]; ok && dd.Deleted {
								continue
							}
						}
						localDeletedDirs = append(localDeletedDirs, strings.Clone(string(pb)))
						continue
					}
					if delta != nil {
						if dd, ok := delta.dirByPath[string(pb)]; ok {
							if dd.Deleted || isRacyTimestamp(dd.Meta.MtimeNs, delta.builtAtNs) ||
								dm.MtimeNs != dd.Meta.MtimeNs || dm.CtimeNs != dd.Meta.CtimeNs ||
								dm.Ino != dd.Meta.Ino || dm.Dev != dd.Meta.Dev {
								localChangedDirs = append(localChangedDirs, strings.Clone(string(pb)))
							}
						} else {
							mtimeNs, ctimeNs, dev, ino := p.dirMetaRaw(uint32(i))
							racyDir := isRacyTimestamp(mtimeNs, p.hdr.BuiltAtUnixNs)
							if racyDir || dm.MtimeNs != mtimeNs || dm.CtimeNs != ctimeNs || dm.Ino != ino || dm.Dev != dev {
								localChangedDirs = append(localChangedDirs, strings.Clone(string(pb)))
							}
						}
					} else {
						mtimeNs, ctimeNs, dev, ino := p.dirMetaRaw(uint32(i))
						racyDir := isRacyTimestamp(mtimeNs, p.hdr.BuiltAtUnixNs)
						if racyDir || dm.MtimeNs != mtimeNs || dm.CtimeNs != ctimeNs || dm.Ino != ino || dm.Dev != dev {
							localChangedDirs = append(localChangedDirs, strings.Clone(string(pb)))
						}
					}

					if fileCount == 0 {
						_ = f.Close()
						continue
					}

					relPrefixLen := 0
					if !isRoot {
						relBuf = append(relBuf[:0], pb...)
						relBuf = append(relBuf, '/')
						relPrefixLen = len(relBuf)
					}

					h := syscall.Handle(f.Fd())
					for {
						r1, _, callErr := procGetFileInformationByHandleEx.Call(
							uintptr(h),
							uintptr(fileIdBothDirectoryInfoClass),
							uintptr(unsafe.Pointer(&dirInfoBuf[0])),
							uintptr(len(dirInfoBuf)),
						)
						if r1 == 0 {
							if callErr == winErrorNoMoreFiles {
								break
							}
							abortBatch.Store(true)
							break
						}

						off := 0
						for off+104 <= len(dirInfoBuf) {
							nextOff := int(binary.LittleEndian.Uint32(dirInfoBuf[off : off+4]))
							lastWrite := int64(binary.LittleEndian.Uint64(dirInfoBuf[off+24 : off+32]))
							changeTime := int64(binary.LittleEndian.Uint64(dirInfoBuf[off+32 : off+40]))
							endOfFile := int64(binary.LittleEndian.Uint64(dirInfoBuf[off+40 : off+48]))
							attrs := binary.LittleEndian.Uint32(dirInfoBuf[off+56 : off+60])
							nameLen := int(binary.LittleEndian.Uint32(dirInfoBuf[off+60 : off+64]))
							fileID := binary.LittleEndian.Uint64(dirInfoBuf[off+96 : off+104])

							if nameLen > 0 && nameLen%2 == 0 && off+104+nameLen <= len(dirInfoBuf) {
								if (attrs & (syscall.FILE_ATTRIBUTE_DIRECTORY | syscall.FILE_ATTRIBUTE_REPARSE_POINT)) == 0 {
									nameBytes := dirInfoBuf[off+104 : off+104+nameLen]
									allASCII := true
									for k := 0; k < nameLen; k += 2 {
										if nameBytes[k+1] != 0 || nameBytes[k] >= 0x80 {
											allASCII = false
											break
										}
									}
									relBuf = relBuf[:relPrefixLen]
									if allASCII {
										for k := 0; k < nameLen; k += 2 {
											relBuf = append(relBuf, nameBytes[k])
										}
									} else {
										nUnits := nameLen / 2
										u16 := make([]uint16, nUnits)
										for k := range nUnits {
											u16[k] = binary.LittleEndian.Uint16(nameBytes[k*2 : k*2+2])
										}
										relBuf = append(relBuf, string(utf16.Decode(u16))...)
									}

									if uid, ok := p.lookupFileIDBytes(relBuf); ok {
										seen[uid].Store(true)
										if !hasDeleted {
											// fast path
										} else if _, del := deletedOverlay[uid]; del {
											goto nextEntry
										}
										size, fmtimeNs, fctimeNs, fdev, fino, flags := p.fileMetaRaw(uid)
										if (flags & (FlagDeleted | FlagSymlink)) != 0 {
											goto nextEntry
										}
										localFilesChecked++
										fmMtime := filetimeToUnixNano(lastWrite)
										fmCtime := filetimeToUnixNano(changeTime)
										if fmCtime == 0 {
											fmCtime = fmMtime
										}
										racy := (flags & FlagRacyClean) != 0
										if racy || endOfFile != size || fmMtime != fmtimeNs ||
											fmCtime != fctimeNs || fileID != fino || dm.Dev != fdev {
											localModIDs = append(localModIDs, uid)
											localModPaths = append(localModPaths, strings.Clone(string(relBuf)))
										}
									}
								}
							}

						nextEntry:
							if nextOff == 0 {
								break
							}
							off += nextOff
						}
					}
					runtime.KeepAlive(f)
					_ = f.Close()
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
