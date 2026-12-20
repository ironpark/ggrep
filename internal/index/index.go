package index

import (
	"bytes"
	"context"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ironpark/ggrep/internal/walker"
)

// RefreshMode controls how an Index detects filesystem changes before searching.
type RefreshMode int

const (
	// RefreshStrict runs incremental metadata verification before each search (default).
	RefreshStrict RefreshMode = iota
	// RefreshManual relies on explicit Refresh() or Invalidate(paths...) calls.
	RefreshManual
)

// OpenConfig configures opening or building an Index.
type OpenConfig struct {
	Root                string
	IndexPath           string // optional custom .idx path
	CacheDir            string // optional override for GGREP_CACHE_DIR / UserCacheDir/ggrep/v1
	Scope               Scope
	MaxTrigramsPerFile  int
	MaxIndexFileSize    int64
	MaxCacheBytes       int64 // 0 = GGREP_CACHE_MAX_SIZE or DefaultMaxCacheBytes (1 GiB); < 0 disables LRU eviction
	RefreshMode         RefreshMode
	TrustExistingOnOpen bool
	OpenExistingOnly    bool // fail instead of building a new index when no valid .idx exists on disk
	ForceRebuild        bool
	Threads             int
}

// Stats summarizes the current state of an Index.
type Stats struct {
	Root         string
	IndexPath    string
	FileCount    int
	DirCount     int
	TrigramCount int
	DirtyCount   int
	DeletedCount int
	IndexBytes   int64
	BuiltAt      time.Time
}

// RefreshStats reports what changed during a Refresh call.
type RefreshStats struct {
	DirsChecked    int
	FilesChecked   int
	AddedOrUpdated int
	Deleted        int
	IgnoreChanged  bool
	Rebuilt        bool
	Duration       time.Duration
}

// CandidateOptions controls optional flags during candidate resolution.
type CandidateOptions struct {
	IncludeBinary bool // true for -a, --binary, -uuu, or maxBytes < 8192
	Subpaths      []string
}

type dirtyOverlay struct {
	deletedIDs map[uint32]struct{} // tombstones applied to BOTH indexed & FlagUnindexed entries
	dirtyPaths map[string]struct{} // repo-relative slash paths treated as always-candidates
}

func (o *dirtyOverlay) clone() *dirtyOverlay {
	if o == nil {
		return &dirtyOverlay{
			deletedIDs: make(map[uint32]struct{}),
			dirtyPaths: make(map[string]struct{}),
		}
	}
	cp := &dirtyOverlay{
		deletedIDs: make(map[uint32]struct{}, len(o.deletedIDs)),
		dirtyPaths: make(map[string]struct{}, len(o.dirtyPaths)),
	}
	for k := range o.deletedIDs {
		cp.deletedIDs[k] = struct{}{}
	}
	for k := range o.dirtyPaths {
		cp.dirtyPaths[k] = struct{}{}
	}
	return cp
}

// mappingRef shares a single *mappedFile safely across overlay snapshots until the last
// snapshot referencing it is released.
type mappingRef struct {
	refs atomic.Int64
	mf   *mappedFile
}

func newMappingRef(mf *mappedFile) *mappingRef {
	mr := &mappingRef{mf: mf}
	mr.refs.Store(1)
	return mr
}

func (m *mappingRef) retain() {
	m.refs.Add(1)
}

func (m *mappingRef) release() {
	if m == nil {
		return
	}
	if m.refs.Add(-1) == 0 {
		_ = m.mf.Close()
	}
}

type liveSnapshot struct {
	refs           atomic.Int64
	gen            uint64
	mref           *mappingRef
	parsed         *parsedIdx
	overlay        *dirtyOverlay
	unindexedIDs   []uint32
	binaryIDs      []uint32
	specialFoldIDs []uint32
}

func newLiveSnapshot(gen uint64, mref *mappingRef, p *parsedIdx, ov *dirtyOverlay) (*liveSnapshot, error) {
	// Zero-alloc open: do NOT build a 79k-entry pathToID map or clone any path strings!
	// Just scan the 32-bit Flags field per entry (~0.3 ms for 79k files).
	var unindexed, binary, specialFold []uint32
	for id := range p.hdr.FileCount {
		flags := p.fileFlags(id)
		if (flags & FlagUnindexed) != 0 {
			unindexed = append(unindexed, id)
		}
		if (flags & FlagBinary) != 0 {
			binary = append(binary, id)
		}
		if (flags & FlagSpecialFold) != 0 {
			specialFold = append(specialFold, id)
		}
	}
	if ov == nil {
		ov = &dirtyOverlay{
			deletedIDs: make(map[uint32]struct{}),
			dirtyPaths: make(map[string]struct{}),
		}
	}
	s := &liveSnapshot{
		gen:            gen,
		mref:           mref,
		parsed:         p,
		overlay:        ov,
		unindexedIDs:   unindexed,
		binaryIDs:      binary,
		specialFoldIDs: specialFold,
	}
	s.refs.Store(1)
	return s, nil
}

func (s *liveSnapshot) cloneWithOverlay(gen uint64, ov *dirtyOverlay) *liveSnapshot {
	s.mref.retain()
	ns := &liveSnapshot{
		gen:            gen,
		mref:           s.mref,
		parsed:         s.parsed,
		overlay:        ov,
		unindexedIDs:   s.unindexedIDs,
		binaryIDs:      s.binaryIDs,
		specialFoldIDs: s.specialFoldIDs,
	}
	ns.refs.Store(1)
	return ns
}

// tombstonePrefix marks every FileID whose repo-relative path starts with prefix as deleted.
func (s *liveSnapshot) tombstonePrefix(ov *dirtyOverlay, prefix string) int {
	n := 0
	pbPrefix := []byte(prefix)
	for id := range s.parsed.hdr.FileCount {
		if len(pbPrefix) == 0 {
			ov.deletedIDs[id] = struct{}{}
			n++
			continue
		}
		pb, err := s.parsed.filePathBytes(id)
		if err == nil && bytes.HasPrefix(pb, pbPrefix) {
			ov.deletedIDs[id] = struct{}{}
			n++
		}
	}
	return n
}

func (s *liveSnapshot) release() {
	if s == nil {
		return
	}
	if s.refs.Add(-1) == 0 {
		s.mref.release()
	}
}

// Index is a goroutine-safe, mmap-backed incremental trigram index for a repository root.
type Index struct {
	absRoot   string
	indexPath string
	cfg       OpenConfig
	scopeHash [32]byte

	mu            sync.Mutex // serializes snapshot swaps, refresh, invalidate, close
	cur           *liveSnapshot
	closed        bool
	gen           uint64
	compactActive atomic.Bool
	// Pending invalidations recorded while a background compaction is running
	pendingInval []string
}

// DefaultCacheDir returns GGREP_CACHE_DIR when set, then [cache].dir from the
// ggrep config file, or otherwise the default repository-external cache directory:
//   - macOS: $XDG_CACHE_HOME/ggrep/v1 or ~/.cache/ggrep/v1
//   - Linux: $XDG_CACHE_HOME/ggrep/v1 or ~/.cache/ggrep/v1
//   - Windows: %LOCALAPPDATA%\ggrep\v1
func DefaultCacheDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv(EnvCacheDir)); dir != "" {
		return expandHome(dir), nil
	}
	if cfg := LoadConfig(); cfg.Cache.Dir != "" {
		return cfg.Cache.Dir, nil
	}
	if runtime.GOOS == "darwin" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
			return filepath.Join(xdg, "ggrep", "v1"), nil
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".cache", "ggrep", "v1"), nil
		}
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ggrep", "v1"), nil
}

// Open opens an existing mmap index for cfg.Root or builds it on first use.
func Open(ctx context.Context, cfg OpenConfig) (*Index, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Root == "" {
		cfg.Root = "."
	}
	absRoot, err := filepath.Abs(cfg.Root)
	if err != nil {
		return nil, err
	}
	absRoot = filepath.Clean(absRoot)
	fi, err := os.Stat(absRoot)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("index root %q is not a directory", absRoot)
	}

	idxPath := cfg.IndexPath
	if idxPath == "" {
		cacheDir := cfg.CacheDir
		if cacheDir == "" {
			cacheDir, err = DefaultCacheDir()
			if err != nil {
				return nil, err
			}
		}
		idxPath = DefaultIndexPath(cacheDir, absRoot, cfg.Scope)
	}
	idxPath, err = filepath.Abs(idxPath)
	if err != nil {
		return nil, err
	}

	scopeHash := ComputeRootScopeHash(absRoot, cfg.Scope)
	idx := &Index{
		absRoot:   absRoot,
		indexPath: idxPath,
		cfg:       cfg,
		scopeHash: scopeHash,
	}

	rebuilt := false
	if cfg.ForceRebuild {
		if err := idx.buildAndLoad(ctx); err != nil {
			return nil, err
		}
		rebuilt = true
	} else {
		if err := idx.loadExisting(); err != nil {
			if cfg.OpenExistingOnly {
				return nil, err
			}
			if err := idx.buildAndLoad(ctx); err != nil {
				return nil, err
			}
			rebuilt = true
		}
	}

	// In RefreshManual mode, perform one initial refresh on reopening an existing index
	// unless TrustExistingOnOpen was explicitly set. (RefreshStrict already refreshes on search.)
	if !rebuilt && cfg.RefreshMode == RefreshManual && !cfg.TrustExistingOnOpen {
		if _, err := idx.Refresh(ctx); err != nil {
			_ = idx.Close()
			return nil, err
		}
	}

	return idx, nil
}

func (idx *Index) buildConfig() BuildConfig {
	return BuildConfig{
		Root:               idx.absRoot,
		IndexPath:          idx.indexPath,
		Scope:              idx.cfg.Scope,
		MaxTrigramsPerFile: idx.cfg.MaxTrigramsPerFile,
		MaxIndexFileSize:   idx.cfg.MaxIndexFileSize,
		MaxCacheBytes:      idx.cfg.MaxCacheBytes,
		Threads:            idx.cfg.Threads,
	}
}

func (idx *Index) loadExisting() error {
	mf, err := openMappedFile(idx.indexPath)
	if err != nil {
		return err
	}
	var parsed *parsedIdx
	err = withFaultGuard(func() error {
		var perr error
		parsed, perr = parseMappedIndex(mf.data, idx.scopeHash, true)
		return perr
	})
	if err != nil {
		_ = mf.Close()
		return err
	}
	mref := newMappingRef(mf)
	var snap *liveSnapshot
	err = withFaultGuard(func() error {
		var serr error
		snap, serr = newLiveSnapshot(0, mref, parsed, nil)
		return serr
	})
	if err != nil {
		mref.release()
		return err
	}

	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		snap.release()
		return ErrIndexClosed
	}
	old := idx.cur
	idx.gen++
	snap.gen = idx.gen
	idx.cur = snap
	idx.mu.Unlock()
	if old != nil {
		old.release()
		cleanupSupersededIndex(idx.indexPath)
	}
	touchIndexLRU(idx.indexPath)
	return nil
}

func (idx *Index) buildAndLoad(ctx context.Context) error {
	if err := BuildIndex(ctx, idx.buildConfig()); err != nil {
		return err
	}
	return idx.loadExisting()
}

func (idx *Index) pin() (*liveSnapshot, error) {
	idx.mu.Lock()
	if idx.closed || idx.cur == nil {
		idx.mu.Unlock()
		return nil, ErrIndexClosed
	}
	snap := idx.cur
	snap.refs.Add(1)
	idx.mu.Unlock()
	return snap, nil
}

// Root returns the cleaned absolute root path of this index.
func (idx *Index) Root() string { return idx.absRoot }

// Scope returns the traversal Scope baked into this index.
func (idx *Index) Scope() Scope { return idx.cfg.Scope }

// RefreshMode returns the configured RefreshMode.
func (idx *Index) RefreshMode() RefreshMode { return idx.cfg.RefreshMode }

// Close marks the Index closed and releases its reference immediately without blocking.
// Any in-flight concurrent searches continue safely on their pinned snapshot until they finish,
// at which point the underlying mmap is unmapped. Close is idempotent.
func (idx *Index) Close() error {
	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return nil
	}
	idx.closed = true
	old := idx.cur
	idx.cur = nil
	idx.mu.Unlock()
	if old != nil {
		old.release()
	}
	return nil
}

// Stats returns current metadata and dirty-overlay counts for this Index.
func (idx *Index) Stats() Stats {
	snap, err := idx.pin()
	if err != nil {
		return Stats{Root: idx.absRoot, IndexPath: idx.indexPath}
	}
	defer snap.release()
	var bytesLen int64
	if snap.mref != nil && snap.mref.mf != nil {
		bytesLen = int64(len(snap.mref.mf.data))
	}
	return Stats{
		Root:         idx.absRoot,
		IndexPath:    idx.indexPath,
		FileCount:    int(snap.parsed.hdr.FileCount),
		DirCount:     int(snap.parsed.hdr.DirCount),
		TrigramCount: int(snap.parsed.hdr.TrigramCount),
		DirtyCount:   len(snap.overlay.dirtyPaths),
		DeletedCount: len(snap.overlay.deletedIDs),
		IndexBytes:   bytesLen,
		BuiltAt:      time.Unix(0, snap.parsed.hdr.BuiltAtUnixNs),
	}
}

// Verify checks all per-section CRC32C checksums in the underlying mapped index.
func (idx *Index) Verify(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	snap, err := idx.pin()
	if err != nil {
		return err
	}
	defer snap.release()
	return withFaultGuard(func() error {
		return snap.parsed.VerifyAllSections()
	})
}

func (idx *Index) normalizeRelPath(p string) (rel string, disk string, inside bool) {
	if filepath.IsAbs(p) {
		disk = filepath.Clean(p)
	} else {
		disk = filepath.Clean(filepath.Join(idx.absRoot, p))
	}
	r, err := filepath.Rel(idx.absRoot, disk)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(os.PathSeparator)) {
		return "", disk, false
	}
	return filepath.ToSlash(r), disk, true
}

func isIgnoreFileName(base string) bool {
	return base == ".gitignore" || base == ".ignore" || base == ".rgignore" || base == "exclude"
}

// Invalidate marks one or more paths dirty in O(1) without walking the tree.
// Paths may be absolute or relative to Root; directories invalidate their subtree;
// deleted paths tombstone their FileID; ignore file edits trigger a full refresh.
func (idx *Index) Invalidate(paths ...string) error {
	if len(paths) == 0 {
		return nil
	}
	idx.mu.Lock()
	if idx.closed || idx.cur == nil {
		idx.mu.Unlock()
		return ErrIndexClosed
	}
	if idx.compactActive.Load() {
		idx.pendingInval = append(idx.pendingInval, paths...)
	}
	snap := idx.cur
	ov := snap.overlay.clone()
	needsFullRefresh := false

	for _, raw := range paths {
		rel, disk, inside := idx.normalizeRelPath(raw)
		if !inside {
			// External ignore file (e.g. ~/.gitconfig or ancestor .gitignore)
			if isIgnoreFileName(filepath.Base(disk)) {
				needsFullRefresh = true
			}
			continue
		}
		if isIgnoreFileName(filepath.Base(disk)) || rel == ".git" || strings.HasPrefix(rel, ".git/") {
			needsFullRefresh = true
			continue
		}

		fi, statErr := os.Lstat(disk)
		if statErr != nil {
			// Deleted file or directory
			if id, ok := snap.parsed.lookupFileID(rel); ok {
				ov.deletedIDs[id] = struct{}{}
			}
			delete(ov.dirtyPaths, rel)
			// Also tombstone any children if rel was a directory
			prefix := rel + "/"
			snap.tombstonePrefix(ov, prefix)
			for p := range ov.dirtyPaths {
				if strings.HasPrefix(p, prefix) {
					delete(ov.dirtyPaths, p)
				}
			}
			continue
		}

		if fi.IsDir() {
			// Rewalk this directory subtree under scope
			prefix := rel + "/"
			if rel == "." {
				prefix = ""
			}
			snap.tombstonePrefix(ov, prefix)
			for p := range ov.dirtyPaths {
				if prefix == "" || strings.HasPrefix(p, prefix) {
					delete(ov.dirtyPaths, p)
				}
			}
			wCfg := walkerConfigFromScope(disk, idx.cfg.Scope, 1)
			walker.WalkFast(wCfg, func(_ int, ent *walker.FileEntry) bool {
				if r, _, ok := idx.normalizeRelPath(ent.DiskPath()); ok && r != "." {
					ov.dirtyPaths[r] = struct{}{}
				}
				return true
			})
			continue
		}

		// Single regular file: tombstone existing ID (if any) and mark dirty only if in scope
		if id, ok := snap.parsed.lookupFileID(rel); ok {
			ov.deletedIDs[id] = struct{}{}
		}
		if fi.Mode().IsRegular() && walker.IsFileInScope(idx.cfg.Root, rel, walkerConfigFromScope(idx.cfg.Root, idx.cfg.Scope, 1)) {
			ov.dirtyPaths[rel] = struct{}{}
		} else {
			delete(ov.dirtyPaths, rel)
		}
	}

	idx.gen++
	next := snap.cloneWithOverlay(idx.gen, ov)
	idx.cur = next
	idx.mu.Unlock()
	snap.release()

	if needsFullRefresh {
		_, err := idx.Refresh(context.Background())
		return err
	}
	idx.maybeStartBackgroundCompact(len(ov.dirtyPaths)+len(ov.deletedIDs), int(next.parsed.hdr.FileCount))
	return nil
}

func (idx *Index) statWorkers() int {
	n := idx.cfg.Threads
	if n <= 0 {
		n = runtime.GOMAXPROCS(0)
	}
	if runtime.GOOS == "darwin" {
		return min(n, 4) // empirical optimum on macOS APFS VFS
	}
	if runtime.GOOS == "windows" {
		return min(n, 16) // empirical optimum for batch ReadDir RefreshStrict on NTFS
	}
	return min(n, 8)
}

// Refresh incrementally synchronizes the index against the filesystem.
func (idx *Index) Refresh(ctx context.Context) (RefreshStats, error) {
	return idx.refreshScoped(ctx, nil)
}

func (idx *Index) refreshScoped(ctx context.Context, subpaths []string) (RefreshStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	snap, err := idx.pin()
	if err != nil {
		return RefreshStats{}, err
	}
	defer snap.release()

	var stats RefreshStats
	p := snap.parsed

	// 1. Check all IgnoreTable entries (content SHA-256 + presence)
	ignoreChanged := false
	err = withFaultGuard(func() error {
		for i := range p.hdr.IgnoreCount {
			rec, rerr := p.ignoreRecord(i)
			if rerr != nil {
				return rerr
			}
			isDir := rec.Kind == IgnoreKindGitDir
			pres, sum := hashIgnoreInput(rec.Path, isDir)
			if pres != rec.Present || (pres && !isDir && sum != rec.SHA256) {
				ignoreChanged = true
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return stats, err
	}
	if ignoreChanged {
		stats.IgnoreChanged = true
		if err := idx.buildAndLoad(ctx); err != nil {
			return stats, err
		}
		stats.Rebuilt = true
		stats.Duration = time.Since(start)
		return stats, nil
	}

	// Zero-alloc helper matching raw slash-separated relative bytes against optional subpath prefixes
	var prefixBytes [][]byte
	for _, sp := range subpaths {
		if rel, _, inside := idx.normalizeRelPath(sp); inside && rel != "." && rel != "" {
			prefixBytes = append(prefixBytes, []byte(rel))
		}
	}
	inSubpathsBytes := func(rel []byte) bool {
		if len(prefixBytes) == 0 {
			return true
		}
		for _, pref := range prefixBytes {
			if len(rel) == len(pref) && bytes.Equal(rel, pref) {
				return true
			}
			if len(rel) > len(pref) && rel[len(pref)] == '/' && bytes.HasPrefix(rel, pref) {
				return true
			}
		}
		return false
	}

	rootBase := idx.absRoot
	if !strings.HasSuffix(rootBase, string(os.PathSeparator)) {
		rootBase += string(os.PathSeparator)
	}

	// 2. Check DirTable + FileTable (batched per-directory ReadDir on Windows; parallel lstat elsewhere)
	workers := idx.statWorkers()
	dirCount := int(p.hdr.DirCount)
	fileCount := int(p.hdr.FileCount)
	hasDeleted := len(snap.overlay.deletedIDs) > 0
	var changedDirs []string
	var deletedDirs []string
	var modifiedIDs []uint32
	var modifiedPaths []string
	var removedIDs []uint32

	batchHandled := false
	if len(prefixBytes) == 0 && dirCount > 0 {
		bres, handled, berr := refreshDirsAndFilesBatch(ctx, p, idx.absRoot, rootBase, snap.overlay.deletedIDs, workers)
		if berr != nil {
			return stats, berr
		}
		if handled {
			batchHandled = true
			stats.DirsChecked = bres.dirsChecked
			stats.FilesChecked = bres.filesChecked
			changedDirs = bres.changedDirs
			deletedDirs = bres.deletedDirs
			modifiedIDs = bres.modifiedIDs
			modifiedPaths = bres.modifiedPaths
			removedIDs = bres.removedIDs
		}
	}

	if !batchHandled {
		var dirMu sync.Mutex
		var dirsChecked atomic.Int64

		if dirCount > 0 {
			dw := min(workers, dirCount)
			dChunk := (dirCount + dw - 1) / dw
			var dwg sync.WaitGroup
			var dirErr atomic.Pointer[error]
			for w := range dw {
				startI := w * dChunk
				if startI >= dirCount {
					break
				}
				endI := min(startI+dChunk, dirCount)
				dwg.Add(1)
				go func(startI, endI int) {
					defer dwg.Done()
					pathBuf := make([]byte, 0, len(rootBase)+256)
					pathBuf = append(pathBuf, rootBase...)
					baseLen := len(pathBuf)
					var checked int64

					gerr := withFaultGuard(func() error {
						for i := startI; i < endI; i++ {
							if ctx.Err() != nil {
								return nil
							}
							pb, perr := p.dirPathBytes(uint32(i))
							if perr != nil {
								return perr
							}
							isRoot := len(pb) == 1 && pb[0] == '.'
							if len(prefixBytes) > 0 && !isRoot && !inSubpathsBytes(pb) {
								continue
							}
							checked++
							var disk string
							if isRoot || len(pb) == 0 {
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
							mtimeNs, ctimeNs, dev, ino := p.dirMetaRaw(uint32(i))
							m, ok := lstatFast(disk)
							if !ok || !m.IsDir {
								relCopy := strings.Clone(string(pb))
								dirMu.Lock()
								deletedDirs = append(deletedDirs, relCopy)
								dirMu.Unlock()
								continue
							}
							racy := isRacyTimestamp(mtimeNs, p.hdr.BuiltAtUnixNs)
							if racy || m.MtimeNs != mtimeNs || m.CtimeNs != ctimeNs || m.Ino != ino || m.Dev != dev {
								relCopy := strings.Clone(string(pb))
								dirMu.Lock()
								changedDirs = append(changedDirs, relCopy)
								dirMu.Unlock()
							}
						}
						return nil
					})
					dirsChecked.Add(checked)
					if gerr != nil {
						dirErr.CompareAndSwap(nil, &gerr)
					}
				}(startI, endI)
			}
			dwg.Wait()
			if ep := dirErr.Load(); ep != nil {
				return stats, *ep
			}
			if err := ctx.Err(); err != nil {
				return stats, err
			}
		}
		stats.DirsChecked = int(dirsChecked.Load())
	}

	// If any changed directory now has a newly created ignore file (.gitignore/.ignore/.rgignore/.git),
	// trigger a full rebuild so newly ignored/unignored subtrees are reconciled.
	if !idx.cfg.Scope.NoIgnore && len(changedDirs) > 0 {
		for _, cd := range changedDirs {
			disk := idx.absRoot
			if cd != "." && cd != "" {
				disk = filepath.Join(idx.absRoot, filepath.FromSlash(cd))
			}
			for _, name := range []string{".gitignore", ".ignore", ".rgignore", ".git"} {
				if _, serr := os.Lstat(filepath.Join(disk, name)); serr == nil {
					// Check if it was already tracked in IgnoreTable? Simplest safe path:
					// if any changed dir contains an ignore file, rebuild cleanly.
					stats.IgnoreChanged = true
					if err := idx.buildAndLoad(ctx); err != nil {
						return stats, err
					}
					stats.Rebuilt = true
					stats.Duration = time.Since(start)
					return stats, nil
				}
			}
		}
	}

	// 3. Zero-alloc parallel lstat on FileTable (when batch path didn't handle it)
	if !batchHandled {
		var fMu sync.Mutex
		var filesChecked atomic.Int64

		if fileCount > 0 {
			fw := min(workers, fileCount)
			fChunk := (fileCount + fw - 1) / fw
			var fwg sync.WaitGroup
			var fileErr atomic.Pointer[error]
			for w := range fw {
				startI := w * fChunk
				if startI >= fileCount {
					break
				}
				endI := min(startI+fChunk, fileCount)
				fwg.Add(1)
				go func(startI, endI int) {
					defer fwg.Done()
					pathBuf := make([]byte, 0, len(rootBase)+256)
					pathBuf = append(pathBuf, rootBase...)
					baseLen := len(pathBuf)
					var checked int64

					var localModIDs []uint32
					var localModPaths []string
					var localRemIDs []uint32

					gerr := withFaultGuard(func() error {
						for id := startI; id < endI; id++ {
							if ctx.Err() != nil {
								return nil
							}
							uid := uint32(id)
							if hasDeleted {
								if _, del := snap.overlay.deletedIDs[uid]; del {
									continue
								}
							}
							size, mtimeNs, ctimeNs, dev, ino, flags := p.fileMetaRaw(uid)
							if (flags & (FlagDeleted | FlagSymlink)) != 0 {
								continue
							}
							pb, perr := p.filePathBytes(uid)
							if perr != nil {
								return perr
							}
							if len(prefixBytes) > 0 && !inSubpathsBytes(pb) {
								continue
							}
							checked++
							pathBuf = append(pathBuf[:baseLen], pb...)
							if os.PathSeparator != '/' {
								for k := baseLen; k < len(pathBuf); k++ {
									if pathBuf[k] == '/' {
										pathBuf[k] = os.PathSeparator
									}
								}
							}
							disk := unsafe.String(&pathBuf[0], len(pathBuf))
							m, ok := lstatFast(disk)
							if !ok || m.IsDir {
								localRemIDs = append(localRemIDs, uid)
								continue
							}
							racy := (flags & FlagRacyClean) != 0
							if racy || m.Size != size || m.MtimeNs != mtimeNs ||
								m.CtimeNs != ctimeNs || m.Ino != ino || m.Dev != dev {
								localModIDs = append(localModIDs, uid)
								localModPaths = append(localModPaths, strings.Clone(string(pb)))
							}
						}
						return nil
					})
					filesChecked.Add(checked)
					if len(localModIDs) > 0 || len(localRemIDs) > 0 {
						fMu.Lock()
						modifiedIDs = append(modifiedIDs, localModIDs...)
						modifiedPaths = append(modifiedPaths, localModPaths...)
						removedIDs = append(removedIDs, localRemIDs...)
						fMu.Unlock()
					}
					if gerr != nil {
						fileErr.CompareAndSwap(nil, &gerr)
					}
				}(startI, endI)
			}
			fwg.Wait()
			if ep := fileErr.Load(); ep != nil {
				return stats, *ep
			}
			if err := ctx.Err(); err != nil {
				return stats, err
			}
		}
		stats.FilesChecked = int(filesChecked.Load())
	}

	// Re-verify existing dirtyPaths (prune any that were deleted)
	var prunedDirty []string
	for dp := range snap.overlay.dirtyPaths {
		if len(prefixBytes) > 0 && !inSubpathsBytes([]byte(dp)) {
			continue
		}
		disk := filepath.Join(idx.absRoot, filepath.FromSlash(dp))
		if fi, serr := os.Lstat(disk); serr != nil || fi.IsDir() {
			prunedDirty = append(prunedDirty, dp)
		}
	}

	// Discover newly added files in changed directories (respecting Scope!)
	var discoveredPaths []string
	if len(changedDirs) > 0 {
		// Walk changed subtrees cleanly using walkerConfigFromScope
		// (deduplicate nested changedDirs by sorting and skipping descendants)
		sort.Strings(changedDirs)
		var topChanged []string
		for _, cd := range changedDirs {
			if len(topChanged) > 0 {
				prev := topChanged[len(topChanged)-1]
				if prev == "." || strings.HasPrefix(cd, prev+"/") {
					continue
				}
			}
			topChanged = append(topChanged, cd)
		}
		var discMu sync.Mutex
		for _, cd := range topChanged {
			disk := idx.absRoot
			if cd != "." && cd != "" {
				disk = filepath.Join(idx.absRoot, filepath.FromSlash(cd))
			}
			wCfg := walkerConfigFromScope(disk, idx.cfg.Scope, workers)
			walker.WalkFast(wCfg, func(_ int, ent *walker.FileEntry) bool {
				if ctx.Err() != nil {
					return false
				}
				rel, _, inside := idx.normalizeRelPath(ent.DiskPath())
				if !inside || rel == "." {
					return true
				}
				// Only mark as newly discovered if not already cleanly tracked in base FileTable
				if id, ok := snap.parsed.lookupFileID(rel); ok {
					if _, del := snap.overlay.deletedIDs[id]; !del {
						return true
					}
				}
				discMu.Lock()
				discoveredPaths = append(discoveredPaths, rel)
				discMu.Unlock()
				return true
			})
		}
	}

	if len(deletedDirs) == 0 && len(removedIDs) == 0 && len(modifiedIDs) == 0 &&
		len(discoveredPaths) == 0 && len(prunedDirty) == 0 {
		stats.Duration = time.Since(start)
		return stats, nil
	}

	// Publish updated overlay snapshot
	idx.mu.Lock()
	if idx.closed || idx.cur == nil {
		idx.mu.Unlock()
		return stats, ErrIndexClosed
	}
	curSnap := idx.cur
	ov := curSnap.overlay.clone()
	for _, dd := range deletedDirs {
		prefix := dd + "/"
		if dd == "." || dd == "" {
			prefix = ""
		}
		stats.Deleted += curSnap.tombstonePrefix(ov, prefix)
		for dp := range ov.dirtyPaths {
			if prefix == "" || strings.HasPrefix(dp, prefix) {
				delete(ov.dirtyPaths, dp)
			}
		}
	}
	for _, id := range removedIDs {
		ov.deletedIDs[id] = struct{}{}
		stats.Deleted++
	}
	for i, id := range modifiedIDs {
		ov.deletedIDs[id] = struct{}{}
		ov.dirtyPaths[modifiedPaths[i]] = struct{}{}
		stats.AddedOrUpdated++
	}
	for _, dp := range discoveredPaths {
		ov.dirtyPaths[dp] = struct{}{}
		stats.AddedOrUpdated++
	}
	for _, dp := range prunedDirty {
		delete(ov.dirtyPaths, dp)
		stats.Deleted++
	}

	idx.gen++
	next := curSnap.cloneWithOverlay(idx.gen, ov)
	idx.cur = next
	idx.mu.Unlock()
	curSnap.release()

	stats.Duration = time.Since(start)
	idx.maybeStartBackgroundCompact(len(ov.dirtyPaths)+len(ov.deletedIDs), int(next.parsed.hdr.FileCount))
	return stats, nil
}

func (idx *Index) maybeStartBackgroundCompact(dirtyCount, fileCount int) {
	threshold := max(64, fileCount/100)
	if dirtyCount <= threshold {
		return
	}
	if !idx.compactActive.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer idx.compactActive.Store(false)
		_ = idx.compactInternal(context.Background())
	}()
}

// Compact rebuilds the on-disk .idx atomically and replays any invalidations that
// arrived while compaction was running.
func (idx *Index) Compact(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	idx.compactActive.Store(true)
	defer idx.compactActive.Store(false)
	return idx.compactInternal(ctx)
}

func (idx *Index) compactInternal(ctx context.Context) error {
	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return ErrIndexClosed
	}
	idx.pendingInval = nil
	idx.mu.Unlock()

	if err := idx.buildAndLoad(ctx); err != nil {
		return err
	}

	idx.mu.Lock()
	replay := idx.pendingInval
	idx.pendingInval = nil
	idx.mu.Unlock()

	if len(replay) > 0 {
		return idx.Invalidate(replay...)
	}
	return nil
}

// Candidates evaluates q against the index (running Refresh first in RefreshStrict mode)
// and returns heap-copied repo-relative slash paths that could match q, plus whether
// trigram pruning narrowed the candidate set.
func (idx *Index) Candidates(ctx context.Context, q *Query, opts CandidateOptions) ([]string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if idx.cfg.RefreshMode == RefreshStrict {
		if _, err := idx.refreshScoped(ctx, opts.Subpaths); err != nil {
			return nil, false, err
		}
	}

	snap, err := idx.pin()
	if err != nil {
		return nil, false, err
	}
	defer snap.release()

	var prefixes []string
	for _, sp := range opts.Subpaths {
		if rel, _, inside := idx.normalizeRelPath(sp); inside && rel != "." && rel != "" {
			prefixes = append(prefixes, rel)
		}
	}
	matchSubpath := func(rel string) bool {
		if len(prefixes) == 0 {
			return true
		}
		for _, pref := range prefixes {
			if rel == pref || strings.HasPrefix(rel, pref+"/") {
				return true
			}
		}
		return false
	}

	var out []string
	pruned := false

	err = withFaultGuard(func() error {
		baseIDs, didPrune, qerr := evaluateQuery(snap.parsed, q)
		if qerr != nil {
			return qerr
		}
		pruned = didPrune

		seenPaths := make(map[string]struct{})
		addID := func(id uint32) error {
			if _, del := snap.overlay.deletedIDs[id]; del {
				return nil
			}
			flags := snap.parsed.fileFlags(id)
			if (flags & (FlagDeleted | FlagSymlink)) != 0 {
				return nil
			}
			if (flags&FlagBinary) != 0 && !opts.IncludeBinary {
				return nil
			}
			rec, rerr := snap.parsed.fileRecord(id)
			if rerr != nil {
				return rerr
			}
			if !matchSubpath(rec.Path) {
				return nil
			}
			if _, dup := seenPaths[rec.Path]; dup {
				return nil
			}
			seenPaths[rec.Path] = struct{}{}
			out = append(out, rec.Path)
			return nil
		}

		if pruned {
			for _, id := range baseIDs {
				if err := addID(id); err != nil {
					return err
				}
			}
			// Always union FlagUnindexed files (respecting tombstones)
			for _, id := range snap.unindexedIDs {
				if err := addID(id); err != nil {
					return err
				}
			}
			// Always union FlagSpecialFold files when folded query has 'k'/'s'
			if q != nil && q.NeedsSpecialFoldKS {
				for _, id := range snap.specialFoldIDs {
					if err := addID(id); err != nil {
						return err
					}
				}
			}
			// Always union FlagBinary files when binary search is enabled
			if opts.IncludeBinary {
				for _, id := range snap.binaryIDs {
					if err := addID(id); err != nil {
						return err
					}
				}
			}
		} else {
			for id := range snap.parsed.hdr.FileCount {
				if err := addID(id); err != nil {
					return err
				}
			}
		}

		// Always union dirty overlay paths
		for dp := range snap.overlay.dirtyPaths {
			if !matchSubpath(dp) {
				continue
			}
			if _, dup := seenPaths[dp]; dup {
				continue
			}
			seenPaths[dp] = struct{}{}
			out = append(out, strings.Clone(dp))
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	slices.Sort(out)
	return out, pruned, nil
}

// Files returns an iterator over all live repo-relative paths tracked by this index
// (heap-copied strings; safe across concurrent Close/Compact).
func (idx *Index) Files(ctx context.Context) iter.Seq[string] {
	return func(yield func(string) bool) {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		if idx.cfg.RefreshMode == RefreshStrict {
			if _, err := idx.Refresh(ctx); err != nil {
				return
			}
		}
		snap, err := idx.pin()
		if err != nil {
			return
		}
		defer snap.release()

		var paths []string
		err = withFaultGuard(func() error {
			seen := make(map[string]struct{}, int(snap.parsed.hdr.FileCount)+len(snap.overlay.dirtyPaths))
			paths = make([]string, 0, int(snap.parsed.hdr.FileCount)+len(snap.overlay.dirtyPaths))
			for id := range snap.parsed.hdr.FileCount {
				if _, del := snap.overlay.deletedIDs[id]; del {
					continue
				}
				if (snap.parsed.fileFlags(id) & (FlagDeleted | FlagSymlink)) != 0 {
					continue
				}
				rec, rerr := snap.parsed.fileRecord(id)
				if rerr != nil {
					return rerr
				}
				seen[rec.Path] = struct{}{}
				paths = append(paths, rec.Path)
			}
			for dp := range snap.overlay.dirtyPaths {
				if _, ok := seen[dp]; !ok {
					paths = append(paths, strings.Clone(dp))
				}
			}
			return nil
		})
		if err != nil {
			return
		}
		slices.Sort(paths)
		for _, p := range paths {
			if ctx != nil && ctx.Err() != nil {
				return
			}
			if !yield(p) {
				return
			}
		}
	}
}
