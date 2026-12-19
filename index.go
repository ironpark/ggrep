package ggrep

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/index"
	"github.com/ironpark/ggrep/internal/searcher"
	"github.com/ironpark/ggrep/internal/simdsearch"
)

// Index errors.
var (
	ErrIndexClosed        = index.ErrIndexClosed
	ErrIndexCorrupt       = index.ErrIndexCorrupt
	ErrIndexScopeMismatch = index.ErrIndexScopeMismatch
)

// RefreshMode controls how an Index detects filesystem changes before searching.
type RefreshMode = index.RefreshMode

const (
	// RefreshStrict runs incremental metadata verification before each search (default).
	RefreshStrict = index.RefreshStrict
	// RefreshManual relies on explicit Refresh() or Invalidate(paths...) calls.
	RefreshManual = index.RefreshManual
)

// IndexScope explicitly defines the repository traversal scope baked into an Index.
type IndexScope = index.Scope

// IndexStats summarizes the current state of an Index.
type IndexStats = index.Stats

// RefreshStats reports what changed during a Refresh call.
type RefreshStats = index.RefreshStats

// Index is a goroutine-safe, mmap-backed incremental trigram index for a repository root.
type Index struct {
	raw             *index.Index
	fallbackOnScope bool
}

// IndexOption configures OpenIndex.
type IndexOption func(*indexOptions)

type indexOptions struct {
	indexPath           string
	cacheDir            string
	scope               IndexScope
	maxTrigramsPerFile  int
	maxIndexFileSize    int64
	refreshMode         RefreshMode
	trustExistingOnOpen bool
	forceRebuild        bool
	fallbackOnScope     bool
	threads             int
}

// WithIndexPath overrides the default UserCacheDir .idx file path.
func WithIndexPath(path string) IndexOption {
	return func(o *indexOptions) { o.indexPath = path }
}

// WithIndexCacheDir overrides the default cache directory used to store .idx files.
func WithIndexCacheDir(dir string) IndexOption {
	return func(o *indexOptions) { o.cacheDir = dir }
}

// WithIndexScope sets the explicit repository traversal scope baked into the index.
func WithIndexScope(scope IndexScope) IndexOption {
	return func(o *indexOptions) { o.scope = scope }
}

// WithMaxTrigramsPerFile sets the per-file unique trigram cap (default 30,000).
// Files exceeding the cap are marked unindexed and always verified on disk.
func WithMaxTrigramsPerFile(n int) IndexOption {
	return func(o *indexOptions) { o.maxTrigramsPerFile = n }
}

// WithMaxIndexFileSize sets an optional per-file byte limit (default 0 = unlimited).
// Files exceeding the limit are marked unindexed and always verified on disk.
func WithMaxIndexFileSize(bytes int64) IndexOption {
	return func(o *indexOptions) { o.maxIndexFileSize = bytes }
}

// WithRefreshMode selects RefreshStrict (default) or RefreshManual.
func WithRefreshMode(mode RefreshMode) IndexOption {
	return func(o *indexOptions) { o.refreshMode = mode }
}

// WithTrustExistingOnOpen skips the initial Refresh when reopening an existing .idx file
// in RefreshManual mode.
func WithTrustExistingOnOpen() IndexOption {
	return func(o *indexOptions) { o.trustExistingOnOpen = true }
}

// WithForceRebuild forces a fresh index build on OpenIndex.
func WithForceRebuild() IndexOption {
	return func(o *indexOptions) { o.forceRebuild = true }
}

// WithScopeMismatchFallback transparently falls back to an uncached search when a query
// uses scope-widening options (e.g. positive globs, WithHidden, WithFollowSymlinks) instead
// of returning ErrIndexScopeMismatch.
func WithScopeMismatchFallback() IndexOption {
	return func(o *indexOptions) { o.fallbackOnScope = true }
}

// WithIndexThreads sets worker concurrency for index builds and stat refreshes.
func WithIndexThreads(n int) IndexOption {
	return func(o *indexOptions) { o.threads = n }
}

// OpenIndex opens an existing mmap trigram index for root, building it on first use.
func OpenIndex(ctx context.Context, root string, opts ...IndexOption) (*Index, error) {
	var o indexOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	raw, err := index.Open(ctx, index.OpenConfig{
		Root:                root,
		IndexPath:           o.indexPath,
		CacheDir:            o.cacheDir,
		Scope:               o.scope,
		MaxTrigramsPerFile:  o.maxTrigramsPerFile,
		MaxIndexFileSize:    o.maxIndexFileSize,
		RefreshMode:         o.refreshMode,
		TrustExistingOnOpen: o.trustExistingOnOpen,
		ForceRebuild:        o.forceRebuild,
		Threads:             o.threads,
	})
	if err != nil {
		return nil, err
	}
	return &Index{
		raw:             raw,
		fallbackOnScope: o.fallbackOnScope,
	}, nil
}

// Root returns the cleaned absolute root path of this Index.
func (idx *Index) Root() string { return idx.raw.Root() }

// Scope returns the IndexScope baked into this Index.
func (idx *Index) Scope() IndexScope { return idx.raw.Scope() }

// Refresh incrementally synchronizes the index against the filesystem.
func (idx *Index) Refresh(ctx context.Context) (RefreshStats, error) {
	return idx.raw.Refresh(ctx)
}

// Invalidate marks one or more paths dirty in O(1) without walking the tree.
// Paths may be absolute or relative to Root; directories invalidate their subtree;
// deleted paths tombstone their FileID; ignore file edits trigger a full refresh.
func (idx *Index) Invalidate(paths ...string) error {
	return idx.raw.Invalidate(paths...)
}

// Compact atomically rebuilds the on-disk .idx and replays concurrent invalidations.
func (idx *Index) Compact(ctx context.Context) error {
	return idx.raw.Compact(ctx)
}

// Verify checks all per-section CRC32C checksums of the underlying mapped index.
func (idx *Index) Verify(ctx context.Context) error {
	return idx.raw.Verify(ctx)
}

// Stats returns current metadata and overlay counts for this Index.
func (idx *Index) Stats() IndexStats {
	return idx.raw.Stats()
}

// Close marks the Index closed and releases its snapshot reference without blocking.
// In-flight concurrent searches continue safely until they complete. Close is idempotent.
func (idx *Index) Close() error {
	return idx.raw.Close()
}

// Files returns an iterator over all live repo-relative paths tracked by this Index.
func (idx *Index) Files(ctx context.Context) iter.Seq[string] {
	return idx.raw.Files(ctx)
}

// Search compiles pattern with opts and searches the indexed repository root.
func (idx *Index) Search(ctx context.Context, pattern string, opts ...Option) ([]Match, error) {
	return idx.SearchIn(ctx, pattern, nil, opts...)
}

// SearchIn compiles pattern with opts and searches restricted to subpaths within the root.
func (idx *Index) SearchIn(ctx context.Context, pattern string, subpaths []string, opts ...Option) ([]Match, error) {
	eng, err := Compile(pattern, opts...)
	if err != nil {
		return nil, err
	}
	var results []Match
	err = idx.SearchEngine(ctx, eng, subpaths, func(m Match) bool {
		results = append(results, m)
		return true
	})
	return results, err
}

// SearchFunc compiles pattern with opts and streams matches to fn.
func (idx *Index) SearchFunc(ctx context.Context, pattern string, fn func(Match) bool, opts ...Option) error {
	eng, err := Compile(pattern, opts...)
	if err != nil {
		return err
	}
	return idx.SearchEngine(ctx, eng, nil, fn)
}

// Candidates compiles pattern with opts and returns repo-relative candidate paths that
// could match, along with whether trigram pruning narrowed the set.
func (idx *Index) Candidates(ctx context.Context, pattern string, opts ...Option) ([]string, bool, error) {
	eng, err := Compile(pattern, opts...)
	if err != nil {
		return nil, false, err
	}
	if err := idx.checkScopeCompatibility(eng.opts, nil); err != nil {
		return nil, false, err
	}
	incBin := eng.opts.binaryText || (eng.opts.maxBytes > 0 && eng.opts.maxBytes < binarySniffLen)
	cands, pruned, err := idx.raw.Candidates(ctx, eng.trigramQuery(), index.CandidateOptions{
		IncludeBinary: incBin,
	})
	if err != nil {
		return nil, false, err
	}
	filtered := filterCandidatePaths(cands, eng)
	return filtered, pruned, nil
}

// SearchEngine searches the indexed repository using a precompiled Engine and streams matches to fn.
// Locks are never held while invoking fn.
func (idx *Index) SearchEngine(ctx context.Context, eng *Engine, subpaths []string, fn func(Match) bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := idx.checkScopeCompatibility(eng.opts, subpaths); err != nil {
		if idx.fallbackOnScope {
			paths := idx.resolveFallbackPaths(subpaths)
			return eng.SearchFunc(ctx, paths, fn)
		}
		return err
	}

	incBin := eng.opts.binaryText || (eng.opts.maxBytes > 0 && eng.opts.maxBytes < binarySniffLen)
	cands, _, err := idx.raw.Candidates(ctx, eng.trigramQuery(), index.CandidateOptions{
		IncludeBinary: incBin,
		Subpaths:      subpaths,
	})
	if err != nil {
		return err
	}
	cands = filterCandidatePaths(cands, eng)
	if len(cands) == 0 {
		return ctx.Err()
	}

	root := idx.raw.Root()
	threads := min(eng.threads, len(cands))
	if threads < 1 {
		threads = 1
	}

	jobs := make(chan string, min(len(cands), 512))
	var emitMu sync.Mutex
	var stopped atomic.Bool
	var wg sync.WaitGroup

	for range threads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scratch := make([]byte, 64*1024)
			for rel := range jobs {
				if stopped.Load() || ctx.Err() != nil {
					continue
				}
				diskPath := filepath.Join(root, filepath.FromSlash(rel))
				if eng.opts.maxFilesize > 0 {
					if fi, serr := os.Stat(diskPath); serr == nil && fi.Size() > eng.opts.maxFilesize {
						continue
					}
				}
				var fileMatches []Match
				_, readErr := searcher.WithFileBytes(diskPath, eng.opts.useMmap, eng.opts.maxBytes, eng.opts.searchZip, &scratch, func(data []byte) bool {
					if len(data) == 0 {
						return true
					}
					if !eng.opts.binaryText {
						sniff := min(len(data), binarySniffLen)
						if simdsearch.ContainsZeroByte(data[:sniff]) {
							return true
						}
					}
					eng.scanBuffer(data, rel, func(m Match) bool {
						if stopped.Load() || ctx.Err() != nil {
							return false
						}
						fileMatches = append(fileMatches, m)
						return true
					})
					return true
				})
				if readErr != nil && eng.opts.errHandler != nil {
					emitMu.Lock()
					eng.opts.errHandler(rel, readErr)
					emitMu.Unlock()
				}
				if len(fileMatches) == 0 {
					continue
				}
				emitMu.Lock()
				for i := range fileMatches {
					if stopped.Load() || ctx.Err() != nil {
						break
					}
					if !fn(fileMatches[i]) {
						stopped.Store(true)
						break
					}
				}
				emitMu.Unlock()
			}
		}()
	}

	for _, rel := range cands {
		if stopped.Load() || ctx.Err() != nil {
			break
		}
		jobs <- rel
	}
	close(jobs)
	wg.Wait()
	return ctx.Err()
}

func (idx *Index) checkScopeCompatibility(o options, subpaths []string) error {
	if o.fsys != nil || o.followSymlinks || o.searchZip || o.oneFileSystem {
		return ErrIndexScopeMismatch
	}
	// Positive globs override .gitignore and hidden filters, widening scope beyond the index.
	if len(o.iglobs) > 0 {
		return ErrIndexScopeMismatch
	}
	for _, g := range o.globs {
		if !strings.HasPrefix(g, "!") {
			return ErrIndexScopeMismatch
		}
	}
	sc := idx.raw.Scope()
	if (o.hidden && !sc.Hidden) ||
		(o.noIgnore && !sc.NoIgnore) ||
		(o.noIgnoreDot && !sc.NoIgnoreDot) ||
		(o.noIgnoreVCS && !sc.NoIgnoreVCS) ||
		(o.noIgnoreParent && !sc.NoIgnoreParent) ||
		(o.noIgnoreGlobal && !sc.NoIgnoreGlobal) ||
		(o.noIgnoreExclude && !sc.NoIgnoreExclude) ||
		(o.noRequireGit && !sc.NoRequireGit) ||
		len(o.extraIgnoreFiles) > 0 {
		return ErrIndexScopeMismatch
	}
	// Subpaths outside root or explicitly naming a file/ignored dir widen scope.
	root := idx.raw.Root()
	for _, sp := range subpaths {
		disk := sp
		if !filepath.IsAbs(disk) {
			disk = filepath.Join(root, disk)
		}
		disk = filepath.Clean(disk)
		rel, err := filepath.Rel(root, disk)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return ErrIndexScopeMismatch
		}
		// Explicit hidden subpath when index skips hidden files
		if !sc.Hidden && rel != "." {
			for seg := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
				if strings.HasPrefix(seg, ".") && seg != "." {
					return ErrIndexScopeMismatch
				}
			}
		}
	}
	return nil
}

func (idx *Index) resolveFallbackPaths(subpaths []string) []string {
	root := idx.raw.Root()
	if len(subpaths) == 0 {
		return []string{root}
	}
	out := make([]string, len(subpaths))
	for i, sp := range subpaths {
		if filepath.IsAbs(sp) {
			out[i] = sp
		} else {
			out[i] = filepath.Join(root, sp)
		}
	}
	return out
}

func filterCandidatePaths(cands []string, eng *Engine) []string {
	if eng.typeFilter == nil && eng.globFilter == nil && eng.opts.maxDepth <= 0 {
		return cands
	}
	out := make([]string, 0, len(cands))
	for _, rel := range cands {
		if eng.opts.maxDepth > 0 {
			depth := strings.Count(rel, "/") + 1
			if depth > eng.opts.maxDepth {
				continue
			}
		}
		base := rel
		if idx := strings.LastIndexByte(rel, '/'); idx >= 0 {
			base = rel[idx+1:]
		}
		if eng.typeFilter != nil && !eng.typeFilter.Match(base) {
			continue
		}
		if eng.globFilter != nil {
			// Also apply directory-level negative globs to ancestor directories
			excluded := false
			for i := 0; i < len(rel); i++ {
				if rel[i] == '/' {
					dirRel := rel[:i]
					dirBase := dirRel
					if slash := strings.LastIndexByte(dirRel, '/'); slash >= 0 {
						dirBase = dirRel[slash+1:]
					}
					if eng.globFilter.Match(dirRel, dirBase, true) == ignore.Ignored {
						excluded = true
						break
					}
				}
			}
			if excluded || eng.globFilter.Match(rel, base, false) == ignore.Ignored {
				continue
			}
		}
		out = append(out, rel)
	}
	return out
}
