package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/walker"
)

const (
	defaultMaxTrigramsPerFile = 30000
	binarySniffLen            = 8192
	numBuildShards            = 64
	staleTempAge              = time.Hour
)

// isRacyTimestamp implements Git's exact racy-clean rule:
// on 1-second coarse filesystems (sub-second == 0), any entry whose mtime falls in
// the same second as builtAt (or newer) is suspect; on nanosecond filesystems, any
// entry with mtime >= builtAt is suspect (a write occurring concurrently with build
// could share the same tick).
func isRacyTimestamp(mtimeNs, builtAtNs int64) bool {
	if mtimeNs%int64(time.Second) == 0 {
		builtSec := (builtAtNs / int64(time.Second)) * int64(time.Second)
		return mtimeNs >= builtSec
	}
	return mtimeNs >= builtAtNs
}

// BuildConfig controls how an index is built on disk.
type BuildConfig struct {
	Root               string
	IndexPath          string
	Scope              Scope
	MaxTrigramsPerFile int
	MaxIndexFileSize   int64 // 0 = unlimited
	MaxCacheBytes      int64 // 0 = DefaultMaxCacheBytes (1 GiB); < 0 disables LRU eviction
	Threads            int
}

type rawIgnoreInput struct {
	Path    string
	Kind    uint32
	Present bool
	SHA256  [32]byte
}

type builtFileInfo struct {
	RelPath  string
	DiskPath string
	Meta     fileMeta
	Flags    uint32
}

type builtDirInfo struct {
	RelPath string
	Meta    fileMeta
}

type triPair struct {
	tri    uint32
	fileID uint32
}

// flatTriSet is a reusable open-addressed uint32 set with O(1) generation-stamped reset.
// Used per worker during index building to replace Go map[uint32]struct{} (~10x faster).
type flatTriSet struct {
	keys []uint32
	gens []uint32
	gen  uint32
	mask uint32
}

func newFlatTriSet(capPow2 int) *flatTriSet {
	if capPow2 < 1024 {
		capPow2 = 1024
	}
	// Round up to power of 2
	p := 1
	for p < capPow2 {
		p <<= 1
	}
	return &flatTriSet{
		keys: make([]uint32, p),
		gens: make([]uint32, p),
		gen:  1,
		mask: uint32(p - 1),
	}
}

func (s *flatTriSet) reset() {
	s.gen++
	if s.gen == 0 {
		clear(s.gens)
		s.gen = 1
	}
}

// add inserts tri and returns true if it was newly added.
func (s *flatTriSet) add(tri uint32) bool {
	h := ((tri * 0x9E3779B1) >> 16) & s.mask
	for {
		if s.gens[h] != s.gen {
			s.gens[h] = s.gen
			s.keys[h] = tri
			return true
		}
		if s.keys[h] == tri {
			return false
		}
		h = (h + 1) & s.mask
	}
}

// foldASCIITable maps every byte to its ASCII-lowercased uint32 value branchlessly.
var foldASCIITable = func() [256]uint32 {
	var t [256]uint32
	for i := range 256 {
		if i >= 'A' && i <= 'Z' {
			t[i] = uint32(i | 0x20)
		} else {
			t[i] = uint32(i)
		}
	}
	return t
}()

func foldASCIIByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b | 0x20
	}
	return b
}

// extractFileTrigrams scans raw contiguous bytes for unique ASCII-folded 3-byte trigrams
// and detects UTF-8 U+212A (0xE2 0x84 0xAA) or U+017F (0xC5 0xBF) special-fold runes.
// Returns (trigrams, specialFold, exceededCap).
func extractFileTrigrams(data []byte, maxTrigrams int, seen *flatTriSet, out []uint32) ([]uint32, bool, bool) {
	seen.reset()
	out = out[:0]
	specialFold := false
	n := len(data)
	if n < 3 {
		for i := range n {
			if data[i] == 0xC5 && i+1 < n && data[i+1] == 0xBF {
				specialFold = true
			}
		}
		return out, specialFold, false
	}

	// Maintain rolling 16-bit prefix for 1 table lookup per byte in the hot loop.
	b0 := foldASCIITable[data[0]]
	b1 := foldASCIITable[data[1]]
	if data[0] == 0xC5 && data[1] == 0xBF {
		specialFold = true
	}
	rolling := (b0 << 8) | b1

	for i := 2; i < n; i++ {
		raw := data[i]
		if raw == 0xBF && data[i-1] == 0xC5 {
			specialFold = true // U+017F (ſ)
		} else if raw == 0xAA && data[i-1] == 0x84 && data[i-2] == 0xE2 {
			specialFold = true // U+212A (K)
		}
		rolling = ((rolling << 8) | foldASCIITable[raw]) & 0xFFFFFF
		if seen.add(rolling) {
			out = append(out, rolling)
			if maxTrigrams > 0 && len(out) > maxTrigrams {
				return out[:0], specialFold, true
			}
		}
	}
	return out, specialFold, false
}

// hashFileIfPresent returns (present, sha256) for a path (regular file or directory presence).
func hashIgnoreInput(path string, isDirPresence bool) (bool, [32]byte) {
	var zero [32]byte
	fi, err := os.Lstat(path)
	if err != nil {
		return false, zero
	}
	if isDirPresence {
		return true, zero
	}
	if fi.IsDir() {
		return false, zero
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, zero
	}
	return true, sha256.Sum256(data)
}

func collectGlobalAndAncestorIgnores(absRoot string, scope Scope) []rawIgnoreInput {
	if scope.NoIgnore {
		return nil
	}
	var out []rawIgnoreInput
	addFile := func(p string, kind uint32, isDir bool) {
		present, sum := hashIgnoreInput(p, isDir)
		out = append(out, rawIgnoreInput{Path: p, Kind: kind, Present: present, SHA256: sum})
	}

	// Global gitignore & ~/.gitconfig
	if !scope.NoIgnoreVCS && !scope.NoIgnoreGlobal {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			addFile(filepath.Join(home, ".gitconfig"), IgnoreKindGitConfig, false)
			if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
				addFile(filepath.Join(xdg, "git", "ignore"), IgnoreKindGlobal, false)
			} else {
				addFile(filepath.Join(home, ".config", "git", "ignore"), IgnoreKindGlobal, false)
			}
		}
	}

	// Ancestor ignore files above absRoot
	if !scope.NoIgnoreParent {
		cur := filepath.Dir(absRoot)
		for {
			if cur == "" || cur == filepath.Dir(cur) {
				break
			}
			if !scope.NoIgnoreVCS {
				addFile(filepath.Join(cur, ".git"), IgnoreKindGitDir, true)
				addFile(filepath.Join(cur, ".gitignore"), IgnoreKindAncestor, false)
				addFile(filepath.Join(cur, ".git", "info", "exclude"), IgnoreKindExclude, false)
			}
			if !scope.NoIgnoreDot {
				addFile(filepath.Join(cur, ".ignore"), IgnoreKindAncestor, false)
				addFile(filepath.Join(cur, ".rgignore"), IgnoreKindAncestor, false)
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}

	// Extra ignore files
	for _, ef := range scope.ExtraIgnoreFiles {
		addFile(ef, IgnoreKindExtra, false)
	}
	return out
}

func walkerConfigFromScope(root string, scope Scope, threads int) walker.Config {
	return walker.Config{
		Paths:                []string{root},
		Threads:              threads,
		Hidden:               scope.Hidden,
		IncludeGitDir:        scope.IncludeGitDir,
		NoIgnore:             scope.NoIgnore,
		NoIgnoreDot:          scope.NoIgnoreDot,
		NoIgnoreVCS:          scope.NoIgnoreVCS,
		NoIgnoreParent:       scope.NoIgnoreParent,
		NoIgnoreGlobal:       scope.NoIgnoreGlobal,
		NoIgnoreExclude:      scope.NoIgnoreExclude,
		NoRequireGit:         scope.NoRequireGit,
		IgnoreFileCaseInsens: scope.IgnoreFileCaseInsens,
		ExtraIgnoreFiles:     scope.ExtraIgnoreFiles,
		NoMessages:           true,
	}
}

// BuildIndex walks cfg.Root, extracts trigrams in parallel, and atomically writes the
// v1 binary index to cfg.IndexPath (acquiring its sidecar writer lock unless already locked).
func BuildIndex(ctx context.Context, cfg BuildConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	absRoot, err := filepath.Abs(cfg.Root)
	if err != nil {
		return err
	}
	absRoot = filepath.Clean(absRoot)

	idxDir := filepath.Dir(cfg.IndexPath)
	if err := os.MkdirAll(idxDir, 0o700); err != nil {
		return err
	}

	lock, ok, err := acquireFileLock(cfg.IndexPath+".lock", false)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("failed to acquire index writer lock")
	}
	defer lock.Unlock()

	return buildIndexLocked(ctx, absRoot, cfg)
}

func buildIndexLocked(ctx context.Context, absRoot string, cfg BuildConfig) error {
	builtAt := time.Now().UnixNano()
	threads := cfg.Threads
	if threads <= 0 {
		threads = min(runtime.GOMAXPROCS(0), 16)
	}
	if threads < 1 {
		threads = 1
	}
	maxTri := cfg.MaxTrigramsPerFile
	if maxTri <= 0 {
		maxTri = defaultMaxTrigramsPerFile
	}

	var mu sync.Mutex
	var fileDiskPaths []string
	symlinkSet := make(map[string]struct{})
	dirSet := make(map[string]struct{})
	dirSet[absRoot] = struct{}{}
	var walkErr error

	wCfg := walkerConfigFromScope(absRoot, cfg.Scope, threads)
	wCfg.OnDir = func(diskPath string) {
		mu.Lock()
		dirSet[filepath.Clean(diskPath)] = struct{}{}
		mu.Unlock()
	}
	wCfg.OnSymlink = func(diskPath string) {
		mu.Lock()
		symlinkSet[diskPath] = struct{}{}
		fileDiskPaths = append(fileDiskPaths, diskPath)
		mu.Unlock()
	}
	wCfg.OnErr = func(path string, err error) {
		mu.Lock()
		if walkErr == nil {
			walkErr = fmt.Errorf("%s: %w", path, err)
		}
		mu.Unlock()
	}

	walker.WalkFast(wCfg, func(_ int, ent *walker.FileEntry) bool {
		if ctx.Err() != nil {
			return false
		}
		dp := ent.DiskPath()
		mu.Lock()
		fileDiskPaths = append(fileDiskPaths, dp)
		mu.Unlock()
		return true
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	if walkErr != nil {
		return walkErr
	}

	// Deterministic slash-separated relative-path order for stable FileIDs, DirTable,
	// and binary search in lookupFileIDBytes (on Windows '\' (92) sorts differently from '/' (47)).
	dirPaths := make([]string, 0, len(dirSet))
	for d := range dirSet {
		dirPaths = append(dirPaths, d)
	}
	if os.PathSeparator != '/' {
		cmpSlash := func(a, b string) int {
			n := min(len(a), len(b))
			for i := range n {
				ca, cb := a[i], b[i]
				if ca == os.PathSeparator {
					ca = '/'
				}
				if cb == os.PathSeparator {
					cb = '/'
				}
				if ca != cb {
					if ca < cb {
						return -1
					}
					return 1
				}
			}
			if len(a) < len(b) {
				return -1
			}
			if len(a) > len(b) {
				return 1
			}
			return 0
		}
		slices.SortFunc(fileDiskPaths, cmpSlash)
		slices.SortFunc(dirPaths, cmpSlash)
	} else {
		sort.Strings(fileDiskPaths)
		sort.Strings(dirPaths)
	}

	// Record directory metadata + per-directory ignore inputs (including absence!)
	dirs := make([]builtDirInfo, 0, len(dirPaths))
	ignores := collectGlobalAndAncestorIgnores(absRoot, cfg.Scope)
	for _, dp := range dirPaths {
		dm, ok := lstatFast(dp)
		if !ok {
			continue
		}
		rel, err := filepath.Rel(absRoot, dp)
		if err != nil {
			rel = "."
		}
		rel = filepath.ToSlash(rel)
		dirs = append(dirs, builtDirInfo{
			RelPath: rel,
			Meta:    dm,
		})
		if !cfg.Scope.NoIgnore {
			if !cfg.Scope.NoIgnoreVCS {
				if present, sum := hashIgnoreInput(filepath.Join(dp, ".git"), true); present {
					ignores = append(ignores, rawIgnoreInput{Path: filepath.Join(dp, ".git"), Kind: IgnoreKindGitDir, Present: true, SHA256: sum})
					if !cfg.Scope.NoIgnoreExclude {
						ep := filepath.Join(dp, ".git", "info", "exclude")
						epPres, epSum := hashIgnoreInput(ep, false)
						ignores = append(ignores, rawIgnoreInput{Path: ep, Kind: IgnoreKindExclude, Present: epPres, SHA256: epSum})
					}
				}
				if giPres, giSum := hashIgnoreInput(filepath.Join(dp, ".gitignore"), false); giPres {
					ignores = append(ignores, rawIgnoreInput{Path: filepath.Join(dp, ".gitignore"), Kind: IgnoreKindGitIgnore, Present: true, SHA256: giSum})
				}
			}
			if !cfg.Scope.NoIgnoreDot {
				if diPres, diSum := hashIgnoreInput(filepath.Join(dp, ".ignore"), false); diPres {
					ignores = append(ignores, rawIgnoreInput{Path: filepath.Join(dp, ".ignore"), Kind: IgnoreKindDotIgnore, Present: true, SHA256: diSum})
				}
				if riPres, riSum := hashIgnoreInput(filepath.Join(dp, ".rgignore"), false); riPres {
					ignores = append(ignores, rawIgnoreInput{Path: filepath.Join(dp, ".rgignore"), Kind: IgnoreKindRgIgnore, Present: true, SHA256: riSum})
				}
			}
		}
	}

	files := make([]builtFileInfo, len(fileDiskPaths))
	blooms := make([][]byte, len(fileDiskPaths))
	bloomLog2s := make([]uint16, len(fileDiskPaths))
	var shardMu [numBuildShards]sync.Mutex
	var shards [numBuildShards][]triPair

	// Parallel file reading + trigram extraction (contiguous slices, no chan overhead)
	rootPrefix := absRoot
	if !strings.HasSuffix(rootPrefix, string(os.PathSeparator)) {
		rootPrefix += string(os.PathSeparator)
	}
	setCap := max(maxTri*2, 4096)
	var wg sync.WaitGroup
	totalFiles := len(fileDiskPaths)
	workerCount := min(threads, max(totalFiles, 1))
	chunkSize := (totalFiles + workerCount - 1) / workerCount

	for w := range workerCount {
		start := w * chunkSize
		if start >= totalFiles {
			break
		}
		end := min(start+chunkSize, totalFiles)
		wg.Add(1)
		go func(start, end int) {
			defer wg.Done()
			seen := newFlatTriSet(setCap)
			localTris := make([]uint32, 0, 4096)
			var localShards [numBuildShards][]triPair
			var readBuf bytes.Buffer
			var bloomScratch []byte

			flushLocal := func() {
				for s := range numBuildShards {
					if len(localShards[s]) == 0 {
						continue
					}
					shardMu[s].Lock()
					shards[s] = append(shards[s], localShards[s]...)
					shardMu[s].Unlock()
					localShards[s] = localShards[s][:0]
				}
			}

			for idx := start; idx < end; idx++ {
				if ctx.Err() != nil {
					break
				}
				dp := fileDiskPaths[idx]
				var rel string
				if strings.HasPrefix(dp, rootPrefix) {
					rel = dp[len(rootPrefix):]
					if os.PathSeparator != '/' {
						rel = filepath.ToSlash(rel)
					}
				} else if r, err := filepath.Rel(absRoot, dp); err == nil {
					rel = filepath.ToSlash(r)
				} else {
					rel = dp
				}

				rec := builtFileInfo{
					RelPath:  rel,
					DiskPath: dp,
				}
				if _, isSym := symlinkSet[dp]; isSym {
					if lm, lok := lstatFast(dp); lok {
						rec.Meta = lm
						rec.Flags = FlagSymlink
						if isRacyTimestamp(rec.Meta.MtimeNs, builtAt) {
							rec.Flags |= FlagRacyClean
						}
					} else {
						rec.Flags = FlagSymlink | FlagDeleted
					}
					files[idx] = rec
					continue
				}
				data, meta, flags, ok := readFileStable(dp, cfg.MaxIndexFileSize, builtAt, &readBuf)
				rec.Meta = meta
				rec.Flags = flags
				if !ok {
					rec.Flags |= FlagUnindexed | FlagRacyClean
					files[idx] = rec
					continue
				}
				if (flags & (FlagBinary | FlagUnindexed)) == 0 && len(data) >= 3 {
					var specialFold, exceeded bool
					localTris, specialFold, exceeded = extractFileTrigrams(data, maxTri, seen, localTris)
					if specialFold {
						rec.Flags |= FlagSpecialFold
					}
					if exceeded {
						rec.Flags |= FlagUnindexed
					} else {
						fid := uint32(idx)
						for _, tri := range localTris {
							s := (tri >> 18) & (numBuildShards - 1)
							localShards[s] = append(localShards[s], triPair{tri: tri, fileID: fid})
						}
						if len(data) >= bloomMinFileSize {
							if bl, lg := build4GramBloom(data, &bloomScratch, seen); lg > 0 {
								cp := make([]byte, len(bl))
								copy(cp, bl)
								blooms[idx] = cp
								bloomLog2s[idx] = lg
							}
						}
					}
				}
				files[idx] = rec

				if (idx-start)&255 == 255 {
					flushLocal()
				}
			}
			flushLocal()
		}(start, end)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}

	// Build binary sections
	fileCount := uint32(len(files))
	var pathBlob bytes.Buffer
	addPath := func(p string) (uint32, uint32) {
		off := uint32(pathBlob.Len())
		pathBlob.WriteString(p)
		return off, uint32(len(p))
	}

	// Section 0: FileTable
	fileTable := make([]byte, len(files)*FileEntrySize)
	for i, f := range files {
		pOff, pLen := addPath(f.RelPath)
		off := i * FileEntrySize
		binary.LittleEndian.PutUint32(fileTable[off:off+4], pOff)
		binary.LittleEndian.PutUint32(fileTable[off+4:off+8], pLen)
		binary.LittleEndian.PutUint64(fileTable[off+8:off+16], uint64(f.Meta.Size))
		binary.LittleEndian.PutUint64(fileTable[off+16:off+24], uint64(f.Meta.MtimeNs))
		binary.LittleEndian.PutUint64(fileTable[off+24:off+32], uint64(f.Meta.CtimeNs))
		binary.LittleEndian.PutUint64(fileTable[off+32:off+40], f.Meta.Dev)
		binary.LittleEndian.PutUint64(fileTable[off+40:off+48], f.Meta.Ino)
		binary.LittleEndian.PutUint32(fileTable[off+48:off+52], f.Flags)
	}

	// Section 2: DirTable
	dirTable := make([]byte, len(dirs)*DirEntrySize)
	for i, d := range dirs {
		pOff, pLen := addPath(d.RelPath)
		off := i * DirEntrySize
		binary.LittleEndian.PutUint32(dirTable[off:off+4], pOff)
		binary.LittleEndian.PutUint32(dirTable[off+4:off+8], pLen)
		binary.LittleEndian.PutUint64(dirTable[off+8:off+16], uint64(d.Meta.MtimeNs))
		binary.LittleEndian.PutUint64(dirTable[off+16:off+24], uint64(d.Meta.CtimeNs))
		binary.LittleEndian.PutUint64(dirTable[off+24:off+32], d.Meta.Dev)
		binary.LittleEndian.PutUint64(dirTable[off+32:off+40], d.Meta.Ino)
	}

	// Section 3: IgnoreTable
	ignoreTable := make([]byte, len(ignores)*IgnoreEntrySize)
	for i, ig := range ignores {
		pOff, pLen := addPath(ig.Path)
		off := i * IgnoreEntrySize
		binary.LittleEndian.PutUint32(ignoreTable[off:off+4], pOff)
		binary.LittleEndian.PutUint32(ignoreTable[off+4:off+8], pLen)
		binary.LittleEndian.PutUint32(ignoreTable[off+8:off+12], ig.Kind)
		if ig.Present {
			binary.LittleEndian.PutUint32(ignoreTable[off+12:off+16], 1)
		}
		copy(ignoreTable[off+16:off+48], ig.SHA256[:])
	}

	// Sections 4, 5, 6: PrefixJumpTable, TrigramDir, PostingBlob
	// Sort shards in parallel, then emit in ascending trigram order (shard 0..63 is already partitioned by top 6 bits!).
	var sortWG sync.WaitGroup
	shardSem := make(chan struct{}, threads)
	for s := range numBuildShards {
		if len(shards[s]) == 0 {
			continue
		}
		sortWG.Add(1)
		shardSem <- struct{}{}
		go func(s int) {
			defer sortWG.Done()
			defer func() { <-shardSem }()
			slices.SortFunc(shards[s], func(a, b triPair) int {
				if a.tri != b.tri {
					if a.tri < b.tri {
						return -1
					}
					return 1
				}
				if a.fileID < b.fileID {
					return -1
				}
				if a.fileID > b.fileID {
					return 1
				}
				return 0
			})
		}(s)
	}
	sortWG.Wait()

	var trigramDir bytes.Buffer
	var postingBlob bytes.Buffer
	var prefixCounts [65536]uint32
	var encScratch []byte
	var idScratch []uint32
	var entryBuf [TrigramEntrySize]byte
	var trigramCount uint32

	for s := range numBuildShards {
		pairs := shards[s]
		for i := 0; i < len(pairs); {
			tri := pairs[i].tri
			idScratch = idScratch[:0]
			for i < len(pairs) && pairs[i].tri == tri {
				fid := pairs[i].fileID
				if len(idScratch) == 0 || idScratch[len(idScratch)-1] != fid {
					idScratch = append(idScratch, fid)
				}
				i++
			}
			encBytes, encKind := encodePostings(idScratch, fileCount, encScratch)
			encScratch = encBytes
			postOff := uint64(postingBlob.Len())
			postingBlob.Write(encBytes)

			binary.LittleEndian.PutUint32(entryBuf[0:4], tri)
			binary.LittleEndian.PutUint32(entryBuf[4:8], encKind)
			binary.LittleEndian.PutUint64(entryBuf[8:16], postOff)
			binary.LittleEndian.PutUint32(entryBuf[16:20], uint32(len(encBytes)))
			binary.LittleEndian.PutUint32(entryBuf[20:24], uint32(len(idScratch)))
			trigramDir.Write(entryBuf[:])

			prefixCounts[(tri>>8)&0xFFFF]++
			trigramCount++
		}
		// Release shard memory eagerly
		shards[s] = nil
	}

	prefixJump := make([]byte, PrefixJumpSize)
	var acc uint32
	for p := range 65536 {
		binary.LittleEndian.PutUint32(prefixJump[p*4:p*4+4], acc)
		acc += prefixCounts[p]
	}
	binary.LittleEndian.PutUint32(prefixJump[65536*4:65536*4+4], acc)

	// Sections 7 & 8: BloomDir and BloomBlob (4-gram Bloom filters for files >= 32 KB)
	bloomDir := make([]byte, len(files)*bloomEntrySize)
	var bloomBlob bytes.Buffer
	for i := range files {
		if bloomLog2s[i] > 0 && (files[i].Flags&(FlagBinary|FlagUnindexed)) == 0 {
			off := uint32(bloomBlob.Len())
			bloomBlob.Write(blooms[i])
			encodeBloomEntry(bloomDir[i*bloomEntrySize:], off, bloomLog2s[i])
		}
		blooms[i] = nil
	}

	// Assemble 8-byte aligned file atomically via CreateTemp + fsync + rename
	sectionData := [NumSections][]byte{
		fileTable,
		pathBlob.Bytes(),
		dirTable,
		ignoreTable,
		prefixJump,
		trigramDir.Bytes(),
		postingBlob.Bytes(),
		bloomDir,
		bloomBlob.Bytes(),
	}

	hdr := fileHeader{
		Version:       FormatVersion,
		Flags:         HeaderFlagASCIIFold,
		FileCount:     fileCount,
		DirCount:      uint32(len(dirs)),
		IgnoreCount:   uint32(len(ignores)),
		TrigramCount:  trigramCount,
		BuiltAtUnixNs: builtAt,
		RootScopeHash: ComputeRootScopeHash(absRoot, cfg.Scope),
	}

	cursor := uint64(HeaderSize)
	for i := range NumSections {
		cursor = align8(cursor)
		data := sectionData[i]
		hdr.Sections[i] = sectionDesc{
			Type:   uint32(i),
			Offset: cursor,
			Length: uint64(len(data)),
			CRC32C: crc32.Checksum(data, crc32cTable),
		}
		cursor += uint64(len(data))
	}
	hdrBytes := encodeHeader(&hdr)

	idxDir := filepath.Dir(cfg.IndexPath)
	cleanStaleTemps(idxDir)

	tmp, err := os.CreateTemp(idxDir, ".ggrep-idx-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}

	if _, err := tmp.Write(hdrBytes[:]); err != nil {
		return err
	}
	written := uint64(HeaderSize)
	var zeroPad [8]byte
	for i := range NumSections {
		pad := hdr.Sections[i].Offset - written
		if pad > 0 {
			if _, err := tmp.Write(zeroPad[:pad]); err != nil {
				return err
			}
			written += pad
		}
		if len(sectionData[i]) > 0 {
			if _, err := tmp.Write(sectionData[i]); err != nil {
				return err
			}
			written += uint64(len(sectionData[i]))
		}
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := publishIndexFile(tmpPath, cfg.IndexPath); err != nil {
		return err
	}
	_ = os.Remove(cfg.IndexPath + ".delta")
	syncDir(idxDir)
	evictCacheLRU(idxDir, cfg.IndexPath, cfg.MaxCacheBytes)
	success = true
	return nil
}

// readFileStable opens path, fstats before and after reading, sniffs binary NULs,
// enforces optional maxFileSize, and applies Git's racy-clean rule.
func readFileStable(path string, maxFileSize int64, builtAt int64, buf *bytes.Buffer) ([]byte, fileMeta, uint32, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fileMeta{}, 0, false
	}
	defer f.Close()

	m1, ok1 := fstatFast(f)
	if !ok1 || m1.IsDir {
		return nil, fileMeta{}, 0, false
	}

	var flags uint32
	if isRacyTimestamp(m1.MtimeNs, builtAt) {
		flags |= FlagRacyClean
	}
	if m1.Size == 0 {
		return nil, m1, flags, true
	}

	// Sniff first 8 KB for binary NUL byte before reading full file.
	var sniff [binarySniffLen]byte
	sn, serr := io.ReadFull(f, sniff[:min(int64(binarySniffLen), m1.Size)])
	if serr != nil && serr != io.EOF && serr != io.ErrUnexpectedEOF {
		return nil, m1, flags, false
	}
	if simdsearch.ContainsZeroByte(sniff[:sn]) {
		return nil, m1, flags | FlagBinary, true
	}
	if maxFileSize > 0 && m1.Size > maxFileSize {
		return nil, m1, flags | FlagUnindexed, true
	}

	buf.Reset()
	if int64(buf.Cap()) < m1.Size {
		buf.Grow(int(m1.Size))
	}
	buf.Write(sniff[:sn])
	if _, err := io.Copy(buf, f); err != nil {
		return nil, m1, flags, false
	}

	// fstat again to detect concurrent modification during read
	m2, ok2 := fstatFast(f)
	if !ok2 {
		return nil, m1, flags | FlagRacyClean, false
	}
	if m1.Size != m2.Size || m1.MtimeNs != m2.MtimeNs || m1.CtimeNs != m2.CtimeNs || m1.Ino != m2.Ino || int64(buf.Len()) != m2.Size {
		flags |= FlagRacyClean | FlagUnindexed
		return nil, m2, flags, true
	}
	return buf.Bytes(), m2, flags, true
}

func cleanStaleTemps(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleTempAge)
	for _, e := range ents {
		name := e.Name()
		isTmp := (strings.HasPrefix(name, ".ggrep-idx-") || strings.HasPrefix(name, ".ggrep-delta-")) &&
			strings.HasSuffix(name, ".tmp")
		if !isTmp {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}
