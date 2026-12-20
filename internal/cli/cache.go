package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/index"
	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/searcher"
	"github.com/ironpark/ggrep/internal/types"
)

func resolveCacheEnabled(flag *bool, noConfig bool) (enabled bool, explicit bool) {
	if flag != nil {
		return *flag, true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GGREP_CACHE"))) {
	case "0", "false", "no", "off":
		return false, false
	case "1", "true", "yes", "on":
		return true, false
	}
	if !noConfig {
		if cfg := index.LoadConfig(); cfg.Cache.Enabled != nil {
			return *cfg.Cache.Enabled, false
		}
	}
	// Enabled by default; explicit stays false so root/$HOME auto-index guards apply.
	return true, false
}

func cacheEnabled(opts Options) (enabled bool, explicit bool) {
	return resolveCacheEnabled(opts.UseCache, opts.NoConfig)
}

func canUseCLICache(opts Options, fsPaths []string, explicit bool) (rootArg string, reason string, ok bool) {
	if opts.FollowSymlinks {
		return "", "follow-symlinks", false
	}
	if opts.SearchZip {
		return "", "search-zip", false
	}
	if opts.Pre != "" {
		return "", "preprocessor", false
	}
	if opts.Encoding != "" {
		if enc, ok := searcher.ParseEncoding(opts.Encoding); !ok || (enc != searcher.EncodingAuto && enc != searcher.EncodingNone && enc != searcher.EncodingUTF8) {
			return "", "encoding", false
		}
	}
	if opts.OneFileSystem {
		return "", "one-file-system", false
	}
	if opts.InvertMatch || opts.FilesWithoutMatch || opts.Passthru || opts.Stats || opts.JSON ||
		((opts.Count || opts.CountMatches) && opts.IncludeZero) {
		return "", "full-scan-mode", false
	}
	if len(opts.IGlobs) > 0 {
		return "", "positive-iglob", false
	}
	for _, g := range opts.Globs {
		if !strings.HasPrefix(g, "!") {
			return "", "positive-glob", false
		}
	}
	if len(fsPaths) > 1 {
		return "", "multiple-roots", false
	}
	root := "."
	if len(fsPaths) == 1 {
		root = fsPaths[0]
	}
	fi, err := os.Stat(root)
	if err != nil || !fi.IsDir() {
		return "", "not-a-directory", false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", "abs-error", false
	}
	absRoot = filepath.Clean(absRoot)
	if !explicit {
		if filepath.Dir(absRoot) == absRoot {
			return "", "refuse-auto-index-root", false
		}
		if home, herr := os.UserHomeDir(); herr == nil && absRoot == filepath.Clean(home) {
			return "", "refuse-auto-index-home", false
		}
	}
	return root, "", true
}

// clearCache removes ggrep index files (.idx, .idx.lock, .ggrep-idx-*.tmp) from cacheDir
// (or index.DefaultCacheDir() when empty). Leaves unrelated files untouched.
func clearCache(cacheDir string) (removed int, bytesFreed int64, dir string, err error) {
	dir = cacheDir
	if dir == "" {
		dir, err = index.DefaultCacheDir()
		if err != nil {
			return 0, 0, "", err
		}
	}
	ents, rerr := os.ReadDir(dir)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return 0, 0, dir, nil
		}
		return 0, 0, dir, rerr
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		isCacheFile := strings.HasSuffix(name, ".idx") ||
			strings.HasSuffix(name, ".idx.lock") ||
			strings.HasSuffix(name, ".idx.head") ||
			(strings.HasPrefix(name, ".ggrep-idx-") && strings.HasSuffix(name, ".tmp"))
		if !isCacheFile {
			continue
		}
		p := filepath.Join(dir, name)
		var sz int64
		if fi, ierr := e.Info(); ierr == nil {
			sz = fi.Size()
		}
		if rmErr := os.Remove(p); rmErr != nil && !os.IsNotExist(rmErr) {
			return removed, bytesFreed, dir, rmErr
		}
		removed++
		bytesFreed += sz
	}
	return removed, bytesFreed, dir, nil
}

// trySearchWithIndex attempts to satisfy a CLI directory search using the persistent
// mmap trigram index. Returns true if the search was handled, or false to fall back
// transparently to walker.WalkFast.
func trySearchWithIndex(
	opts Options,
	fsPaths []string,
	m *matcher.Matcher,
	s *searcher.Searcher,
	threads int,
	globFilter *ignore.CLIGlobFilter,
	typeFilter *types.Matcher,
	stderr io.Writer,
) bool {
	enabled, explicit := cacheEnabled(opts)
	if !enabled {
		return false
	}
	rootArg, reason, ok := canUseCLICache(opts, fsPaths, explicit)
	if !ok {
		if opts.Debug && stderr != nil {
			fmt.Fprintf(stderr, "DEBUG: index bypassed (%s)\n", reason)
		}
		return false
	}

	scope := index.Scope{
		Hidden:               opts.Hidden,
		NoIgnore:             opts.NoIgnore,
		NoIgnoreDot:          opts.NoIgnoreDot,
		NoIgnoreVCS:          opts.NoIgnoreVCS,
		NoIgnoreParent:       opts.NoIgnoreParent,
		NoIgnoreGlobal:       opts.NoIgnoreGlobal,
		NoIgnoreExclude:      opts.NoIgnoreExclude,
		NoRequireGit:         opts.NoRequireGit,
		IgnoreFileCaseInsens: opts.IgnoreFileCaseInsens,
		ExtraIgnoreFiles:     opts.ExtraIgnoreFiles,
	}

	idx, err := index.Open(context.Background(), index.OpenConfig{
		Root:         rootArg,
		CacheDir:     opts.CacheDir,
		Scope:        scope,
		RefreshMode:  index.RefreshStrict,
		ForceRebuild: opts.CacheRebuild,
		Threads:      threads,
	})
	if err != nil {
		if opts.Debug && stderr != nil {
			fmt.Fprintf(stderr, "DEBUG: index open failed, falling back (%v)\n", err)
		}
		return false
	}
	defer idx.Close()

	q := index.CompileMatcherQuery(m)
	incBin := opts.Text || opts.Binary || (opts.MaxBytes > 0 && opts.MaxBytes < 8192)
	cands, pruned, err := idx.Candidates(context.Background(), q, index.CandidateOptions{
		IncludeBinary: incBin,
	})
	if err != nil {
		if opts.Debug && stderr != nil {
			fmt.Fprintf(stderr, "DEBUG: index query failed, falling back (%v)\n", err)
		}
		return false
	}

	// Post-filter by types, negative globs, maxDepth
	filtered := make([]string, 0, len(cands))
	for _, rel := range cands {
		if opts.MaxDepth > 0 && strings.Count(rel, "/")+1 > opts.MaxDepth {
			continue
		}
		base := rel
		if slash := strings.LastIndexByte(rel, '/'); slash >= 0 {
			base = rel[slash+1:]
		}
		if typeFilter != nil && !typeFilter.Match(base) {
			continue
		}
		if globFilter != nil {
			excluded := false
			for i := 0; i < len(rel); i++ {
				if rel[i] == '/' {
					dirRel := rel[:i]
					dirBase := dirRel
					if sl := strings.LastIndexByte(dirRel, '/'); sl >= 0 {
						dirBase = dirRel[sl+1:]
					}
					if globFilter.Match(dirRel, dirBase, true) == ignore.Ignored {
						excluded = true
						break
					}
				}
			}
			if excluded || globFilter.Match(rel, base, false) == ignore.Ignored {
				continue
			}
		}
		filtered = append(filtered, rel)
	}

	if opts.Debug && stderr != nil {
		st := idx.Stats()
		fmt.Fprintf(stderr, "DEBUG: index candidates=%d/%d pruned=%v dirty=%d\n",
			len(filtered), st.FileCount, pruned, st.DirtyCount)
	}

	if len(filtered) == 0 {
		return true
	}

	absRoot := idx.Root()
	displayPrefix := ""
	if len(fsPaths) > 0 && rootArg != "" {
		trimmed := strings.TrimRight(rootArg, string(os.PathSeparator))
		if trimmed == "" && strings.HasPrefix(rootArg, string(os.PathSeparator)) {
			trimmed = string(os.PathSeparator)
		} else if vol := filepath.VolumeName(rootArg); vol != "" && trimmed == vol && strings.HasPrefix(rootArg[len(vol):], string(os.PathSeparator)) {
			trimmed = vol + string(os.PathSeparator)
		}
		displayPrefix = trimmed
	}
	sep := opts.PathSeparator

	formatDisplay := func(rel string) string {
		disp := filepath.FromSlash(rel)
		if displayPrefix != "" {
			if strings.HasSuffix(displayPrefix, string(os.PathSeparator)) {
				disp = displayPrefix + disp
			} else {
				disp = displayPrefix + string(os.PathSeparator) + disp
			}
		}
		if sep != "" && sep != string(os.PathSeparator) {
			disp = strings.ReplaceAll(disp, string(os.PathSeparator), sep)
		}
		return disp
	}

	// Respect --sort / --sortr (filtered is already sorted ascending by rel path)
	if opts.SortBy == "path" && opts.SortReverse {
		for i, j := 0, len(filtered)-1; i < j; i, j = i+1, j-1 {
			filtered[i], filtered[j] = filtered[j], filtered[i]
		}
	}

	workers := min(threads, len(filtered))
	if opts.SortBy != "" {
		workers = 1 // deterministic order when sorting requested
	}
	if workers < 1 {
		workers = 1
	}

	jobs := make(chan string, min(len(filtered), 512))
	var stopped atomic.Bool
	var wg sync.WaitGroup
	for wid := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for rel := range jobs {
				if stopped.Load() {
					continue
				}
				diskPath := filepath.Join(absRoot, filepath.FromSlash(rel))
				if opts.MaxFilesize > 0 {
					if fi, serr := os.Stat(diskPath); serr == nil && fi.Size() > opts.MaxFilesize {
						continue
					}
				}
				if !s.SearchFile(workerID, diskPath, formatDisplay(rel)) {
					stopped.Store(true)
				}
			}
		}(wid)
	}
	for _, rel := range filtered {
		if stopped.Load() {
			break
		}
		jobs <- rel
	}
	close(jobs)
	wg.Wait()
	return true
}
