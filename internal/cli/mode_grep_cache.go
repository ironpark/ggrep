package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/index"
	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/searcher"
)

func grepCacheEnabled(opts grepOptions) (enabled bool, explicit bool) {
	if opts.UseCache != nil {
		return *opts.UseCache, true
	}
	v := strings.TrimSpace(os.Getenv("GGREP_CACHE"))
	return v == "1" || strings.EqualFold(v, "true"), false
}

func canUseGrepCache(opts grepOptions, filePaths []string, explicit bool) (rootArg string, absRoot string, ok bool) {
	if !opts.Recursive || opts.FollowSymlinks || opts.InvertMatch || opts.FilesNoMatch || opts.Count {
		return "", "", false
	}
	if len(filePaths) != 1 {
		return "", "", false
	}
	root := filePaths[0]
	fi, err := os.Stat(root)
	if err != nil || !fi.IsDir() {
		return "", "", false
	}
	absRoot, err = filepath.Abs(root)
	if err != nil {
		return "", "", false
	}
	absRoot = filepath.Clean(absRoot)
	if !explicit {
		if filepath.Dir(absRoot) == absRoot {
			return "", "", false
		}
		if home, herr := os.UserHomeDir(); herr == nil && absRoot == filepath.Clean(home) {
			return "", "", false
		}
	}
	return root, absRoot, true
}

// tryRunGrepWithCache attempts to satisfy a recursive `gg --grep -r` search from the
// shared persistent mmap trigram index (`--cache` or `GGREP_CACHE=1`, using
// Scope{Hidden: true, NoIgnore: true, IncludeGitDir: true} shared with `gg --find --cache`).
// Returns true if handled completely, or false to fall back transparently to walker.WalkFast.
func tryRunGrepWithCache(
	opts grepOptions,
	filePaths []string,
	m *matcher.Matcher,
	s *searcher.Searcher,
	threads int,
	globFilter *ignore.CLIGlobFilter,
) bool {
	enabled, explicit := grepCacheEnabled(opts)
	if !enabled {
		return false
	}
	rootArg, absRoot, ok := canUseGrepCache(opts, filePaths, explicit)
	if !ok {
		return false
	}

	scope := index.Scope{
		Hidden:        true,
		IncludeGitDir: true,
		NoIgnore:      true,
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

	q := index.CompileMatcherQuery(m)
	incBin := opts.BinaryMode != searcher.BinarySkip
	cands, _, err := idx.Candidates(context.Background(), q, index.CandidateOptions{
		IncludeBinary: incBin,
	})
	if err != nil {
		return false
	}

	dispRoot := strings.TrimRight(rootArg, "/\\")
	dispPrefixSlash := ""
	if dispRoot != "" && dispRoot != "." {
		dispPrefixSlash = filepath.ToSlash(dispRoot) + "/"
	}

	filtered := make([]string, 0, len(cands))
	for _, rel := range cands {
		if globFilter != nil {
			if matchExcludeWithAncestors(globFilter, dispPrefixSlash, rel, false) {
				continue
			}
			// Positive --include globs also require matching the file itself (handled by matchExcludeWithAncestors
			// when globFilter.hasPositive is true, since non-matching files return Ignored).
		}
		filtered = append(filtered, rel)
	}

	if len(filtered) == 0 {
		return true
	}

	workers := min(max(threads, 1), len(filtered))
	var nextIdx atomic.Int64
	var stopped atomic.Bool
	var wg sync.WaitGroup

	pathSep := string(filepath.Separator)
	diskPrefix := absRoot
	if !strings.HasSuffix(diskPrefix, pathSep) && !strings.HasSuffix(diskPrefix, "/") {
		diskPrefix += pathSep
	}
	dispPrefix := ""
	if dispRoot != "" {
		dispPrefix = dispRoot + pathSep
	}

	for wid := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for {
				if stopped.Load() || (opts.Quiet && s.FoundAny()) {
					return
				}
				i := int(nextIdx.Add(1) - 1)
				if i >= len(filtered) {
					return
				}
				rel := filtered[i]
				relOS := rel
				if os.PathSeparator != '/' {
					relOS = filepath.FromSlash(rel)
				}
				diskPath := diskPrefix + relOS
				dispPath := relOS
				if dispPrefix != "" {
					dispPath = dispPrefix + relOS
				}
				if !s.SearchFile(workerID, diskPath, dispPath) || (opts.Quiet && s.FoundAny()) {
					stopped.Store(true)
					return
				}
			}
		}(wid)
	}
	wg.Wait()
	return true
}
