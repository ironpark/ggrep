package cli

import (
	"bufio"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/index"
)

func fdCacheEnabled(opts fdOptions) (enabled bool, explicit bool) {
	if opts.UseCache != nil {
		return *opts.UseCache, true
	}
	v := strings.TrimSpace(os.Getenv("GGREP_CACHE"))
	return v == "1" || strings.EqualFold(v, "true"), false
}

func canUseFdCache(opts fdOptions, explicit bool) (diskRoot, absRoot, display string, ok bool) {
	if opts.Follow || opts.OneFS || opts.Prune || len(opts.IgnoreFiles) > 0 {
		return "", "", "", false
	}
	if len(opts.Paths) != 1 {
		return "", "", "", false
	}
	root := opts.Paths[0]
	diskRoot = root
	if opts.BaseDirectory != "" && !filepath.IsAbs(root) {
		if baseAbs, err := filepath.Abs(opts.BaseDirectory); err == nil {
			diskRoot = filepath.Join(baseAbs, root)
		}
	}
	fi, err := os.Stat(diskRoot)
	if err != nil || !fi.IsDir() {
		return "", "", "", false
	}
	absRoot, err = filepath.Abs(diskRoot)
	if err != nil {
		return "", "", "", false
	}
	absRoot = filepath.Clean(absRoot)
	if !explicit {
		if filepath.Dir(absRoot) == absRoot {
			return "", "", "", false
		}
		if home, herr := os.UserHomeDir(); herr == nil && absRoot == filepath.Clean(home) {
			return "", "", "", false
		}
	}
	// Bypass cache if root uses .fdignore (not tracked by shared gg index).
	if !opts.NoIgnore {
		if _, serr := os.Lstat(filepath.Join(absRoot, ".fdignore")); serr == nil {
			return "", "", "", false
		}
	}
	display = root
	if root == "." {
		if opts.StripCwdPrefix == "never" {
			display = "."
		} else {
			display = ""
		}
	} else {
		display = strings.TrimRight(root, "/\\")
	}
	return diskRoot, absRoot, display, true
}

// matchExcludeWithAncestors mirrors recursive directory pruning for -E / --exclude
// on flat slash-separated paths from the cached index.
func matchExcludeWithAncestors(ef *ignore.CLIGlobFilter, dispPrefixSlash, rel string, isDir bool) bool {
	if ef == nil {
		return false
	}
	// Check every ancestor directory prefix first (so `-E drivers` excludes `drivers/gpu/a.c`).
	for i := 0; i < len(rel); i++ {
		if rel[i] != '/' {
			continue
		}
		dirRel := rel[:i]
		base := dirRel
		if prev := strings.LastIndexByte(dirRel, '/'); prev >= 0 {
			base = dirRel[prev+1:]
		}
		dirDisp := dirRel
		if dispPrefixSlash != "" {
			dirDisp = dispPrefixSlash + dirRel
		}
		if ef.Match(dirDisp, base, true) == ignore.Ignored {
			return true
		}
	}
	base := rel
	if prev := strings.LastIndexByte(rel, '/'); prev >= 0 {
		base = rel[prev+1:]
	}
	fullDisp := rel
	if dispPrefixSlash != "" {
		fullDisp = dispPrefixSlash + rel
	}
	return ef.Match(fullDisp, base, isDir) == ignore.Ignored
}

// tryRunFdWithCache attempts to serve a `gg --fd` query from the shared persistent
// mmap index (`--cache` or `GGREP_CACHE=1`). Returns true if handled completely,
// or false to fall back transparently to the live parallel directory walker.
func tryRunFdWithCache(
	opts fdOptions,
	matchFn func(string) bool,
	excludeFilter *ignore.CLIGlobFilter,
	threads int,
	fastPrint bool,
	typeNeedsInfo bool,
	needInfo bool,
	needChildDiskAlways bool,
	stop *atomic.Bool,
	bw *bufio.Writer,
	outMu *sync.Mutex,
	writeFormatted func(dst *strings.Builder, diskPath, displayPath string, mode fs.FileMode, fi os.FileInfo),
	emitMatch func(diskPath, displayPath string, mode fs.FileMode, fi os.FileInfo),
) bool {
	enabled, explicit := fdCacheEnabled(opts)
	if !enabled {
		return false
	}
	_, absRoot, display, ok := canUseFdCache(opts, explicit)
	if !ok {
		return false
	}

	scope := index.Scope{
		Hidden:         opts.Hidden,
		NoIgnore:       opts.NoIgnore,
		NoIgnoreVCS:    opts.NoIgnoreVCS,
		NoIgnoreParent: opts.NoIgnoreParent,
	}

	idx, err := index.Open(context.Background(), index.OpenConfig{
		Root:         absRoot,
		CacheDir:     opts.CacheDir,
		Scope:        scope,
		RefreshMode:  index.RefreshStrict,
		ForceRebuild: opts.CacheRebuild,
		Threads:      threads,
	})
	if err != nil {
		return false
	}
	defer idx.Close()

	pathSep := string(filepath.Separator)
	diskPrefix := absRoot
	if !strings.HasSuffix(diskPrefix, pathSep) && !strings.HasSuffix(diskPrefix, "/") {
		diskPrefix += pathSep
	}
	dispPrefix := ""
	dispPrefixSlash := ""
	if display != "" {
		dispPrefix = display + pathSep
		dispPrefixSlash = filepath.ToSlash(display) + "/"
	}

	workers := min(max(threads, 1), 8)
	localOuts := make([]strings.Builder, workers)
	for i := range localOuts {
		localOuts[i].Grow(16 * 1024)
	}

	flushWorker := func(wid int) {
		if localOuts[wid].Len() > 0 {
			outMu.Lock()
			_, _ = bw.WriteString(localOuts[wid].String())
			outMu.Unlock()
			localOuts[wid].Reset()
		}
	}

	usedCache, werr := idx.WalkCachedTree(context.Background(), threads, func(wid int, rel string, kind index.CachedEntryKind) bool {
		if stop.Load() {
			return false
		}
		depth := strings.Count(rel, "/") + 1
		if depth < opts.MinDepth {
			return true
		}
		if opts.MaxDepth > 0 && depth > opts.MaxDepth {
			return true
		}

		isDir := kind == index.EntryDir
		var dType fs.FileMode
		switch kind {
		case index.EntryDir:
			dType = fs.ModeDir
		case index.EntrySymlink:
			dType = fs.ModeSymlink
		default:
			dType = 0
		}

		// Extract basename slice (zero-alloc)
		name := rel
		if slash := strings.LastIndexByte(rel, '/'); slash >= 0 {
			name = rel[slash+1:]
		}

		// Extension filter
		if len(opts.Extensions) > 0 {
			if isDir {
				return true
			}
			dot := strings.LastIndexByte(name, '.')
			if dot < 0 || dot == len(name)-1 {
				return true
			}
			ext := name[dot+1:]
			matchedExt := false
			for _, want := range opts.Extensions {
				if strings.EqualFold(ext, want) {
					matchedExt = true
					break
				}
			}
			if !matchedExt {
				return true
			}
		}

		// Cheap d_type filter before regex / exclude / Lstat
		if opts.Types != nil && !typeNeedsInfo {
			if !matchFdType("", name, dType, nil, opts.Types) {
				return true
			}
		}

		// Exclude filter (including ancestor directory exclusions)
		if excludeFilter != nil {
			if matchExcludeWithAncestors(excludeFilter, dispPrefixSlash, rel, isDir) {
				return true
			}
		}

		// Pattern / regex / glob matcher
		if matchFn != nil {
			target := name
			if opts.FullPath {
				if dispPrefixSlash == "" {
					target = rel
				} else {
					target = dispPrefixSlash + rel
				}
			}
			if !matchFn(target) {
				return true
			}
		}

		var childDisk string
		var fi os.FileInfo
		if needInfo {
			childDisk = diskPrefix + filepath.FromSlash(rel)
			fi, _ = os.Lstat(childDisk)
		}
		if typeNeedsInfo {
			if childDisk == "" {
				childDisk = diskPrefix + filepath.FromSlash(rel)
			}
			if !matchFdType(childDisk, name, dType, fi, opts.Types) {
				return true
			}
		}
		if opts.Owner != nil {
			if fi == nil || !matchFdOwner(extractExtStat(fi), opts.Owner) {
				return true
			}
		}
		if len(opts.Sizes) > 0 {
			if fi == nil || fi.IsDir() {
				return true
			}
			sz := fi.Size()
			for _, sf := range opts.Sizes {
				if !compareInt64(sz, sf.op, sf.bytes) {
					return true
				}
			}
		}
		if !opts.ChangedWithin.IsZero() && (fi == nil || fi.ModTime().Before(opts.ChangedWithin)) {
			return true
		}
		if !opts.ChangedBefore.IsZero() && (fi == nil || fi.ModTime().After(opts.ChangedBefore)) {
			return true
		}

		relOS := rel
		if os.PathSeparator != '/' {
			relOS = filepath.FromSlash(rel)
		}
		childDisplay := relOS
		if dispPrefix != "" {
			childDisplay = dispPrefix + relOS
		}
		if needChildDiskAlways && childDisk == "" {
			childDisk = diskPrefix + relOS
		}

		if fastPrint {
			writeFormatted(&localOuts[wid], childDisk, childDisplay, dType, fi)
			if localOuts[wid].Len() >= 24*1024 {
				flushWorker(wid)
			}
		} else {
			if childDisk == "" {
				childDisk = diskPrefix + relOS
			}
			ownedDisp := childDisplay
			if dispPrefix == "" && os.PathSeparator == '/' {
				ownedDisp = strings.Clone(rel)
			}
			emitMatch(childDisk, ownedDisp, dType, fi)
		}
		return !stop.Load()
	})
	if werr != nil || !usedCache {
		return false
	}

	for i := range localOuts {
		flushWorker(i)
	}
	return true
}
