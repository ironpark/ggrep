package cli

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ironpark/ggrep/internal/index"
)

func findCacheEnabled(opts *findGlobalOpts) (enabled bool, explicit bool) {
	if opts.UseCache != nil {
		return *opts.UseCache, true
	}
	v := strings.TrimSpace(os.Getenv("GGREP_CACHE"))
	return v == "1" || strings.EqualFold(v, "true"), false
}

func canUseFindCache(opts *findGlobalOpts, explicit bool) (root string, absRoot string, ok bool) {
	if opts.DepthFirst || opts.HasQuit || opts.HasSeqExec || opts.HasPrune ||
		opts.SymlinkMode == findSymlinkAll || opts.XDev {
		return "", "", false
	}
	if len(opts.Paths) != 1 {
		return "", "", false
	}
	root = opts.Paths[0]
	var fi os.FileInfo
	var err error
	if opts.SymlinkMode == findSymlinkCmd {
		fi, err = os.Stat(root)
	} else {
		fi, err = os.Lstat(root)
	}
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

// tryRunFindWithCache attempts to serve a `gg --find` query from the shared persistent
// mmap index (`--cache` or `GGREP_CACHE=1`, using Scope{Hidden: true, NoIgnore: true, IncludeGitDir: true}
// shared with `gg --grep --cache`). Returns true if handled completely, or false to
// fall back transparently to runFindParallel with zero side effects.
func tryRunFindWithCache(
	opts *findGlobalOpts,
	expr findExpr,
	refNow time.Time,
	bw *bufio.Writer,
	outMu *sync.Mutex,
	stderr io.Writer,
	hadErr *atomic.Bool,
	batchExecs []*findBatchExec,
) bool {
	enabled, explicit := findCacheEnabled(opts)
	if !enabled {
		return false
	}
	root, absRoot, ok := canUseFindCache(opts, explicit)
	if !ok {
		return false
	}

	threads := runtime.GOMAXPROCS(0)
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

	pathSep := string(filepath.Separator)
	prefix := root
	if !strings.HasSuffix(prefix, pathSep) && !strings.HasSuffix(prefix, "/") {
		prefix += pathSep
	}

	workers := min(max(threads, 1), 8)
	type findWorkerCtx struct {
		out   strings.Builder
		bw    *bufio.Writer
		outMu sync.Mutex
		st    *findEvalState
	}
	wctxs := make([]findWorkerCtx, workers)
	for i := range wctxs {
		wctxs[i].out.Grow(16 * 1024)
		wctxs[i].bw = bufio.NewWriterSize(&wctxs[i].out, 16*1024)
		wctxs[i].st = &findEvalState{
			now:       refNow,
			follow:    false,
			stdout:    wctxs[i].bw,
			outMu:     &wctxs[i].outMu,
			stderr:    stderr,
			batchExec: batchExecs,
		}
	}
	flushWorker := func(wid int) {
		wc := &wctxs[wid]
		_ = wc.bw.Flush()
		if wc.out.Len() > 0 {
			outMu.Lock()
			_, _ = bw.WriteString(wc.out.String())
			outMu.Unlock()
			wc.out.Reset()
		}
		if wc.st.hadError {
			hadErr.Store(true)
			wc.st.hadError = false
		}
	}

	usedCache, werr := idx.WalkCachedTree(context.Background(), threads, func(wid int, rel string, kind index.CachedEntryKind) bool {
		depth := strings.Count(rel, "/") + 1
		if depth < opts.MinDepth {
			return true
		}
		if opts.MaxDepth >= 0 && depth > opts.MaxDepth {
			return true
		}

		name := rel
		if slash := strings.LastIndexByte(rel, '/'); slash >= 0 {
			name = rel[slash+1:]
		}
		relOS := rel
		if os.PathSeparator != '/' {
			relOS = filepath.FromSlash(rel)
		}
		childPath := prefix + relOS

		var mode fs.FileMode
		switch kind {
		case index.EntryDir:
			mode = fs.ModeDir
		case index.EntrySymlink:
			mode = fs.ModeSymlink
		default:
			mode = 0
		}

		ent := findEntry{
			root:    root,
			path:    childPath,
			name:    name,
			depth:   depth,
			mode:    mode,
			loaded:  false,
			hasType: true,
			isDir:   kind == index.EntryDir,
			isLink:  kind == index.EntrySymlink,
		}

		wc := &wctxs[wid]
		wc.st.pruned = false
		_ = expr.eval(&ent, wc.st)
		if wc.out.Len() >= 24*1024 {
			flushWorker(wid)
		}
		return true
	})
	if werr != nil || !usedCache {
		return false
	}

	for i := range wctxs {
		flushWorker(i)
	}

	// Evaluate depth-0 root entry only after WalkCachedTree confirmed cache hit.
	if opts.MinDepth <= 0 {
		var fi os.FileInfo
		var serr error
		if opts.SymlinkMode == findSymlinkCmd {
			fi, serr = os.Stat(root)
		} else {
			fi, serr = os.Lstat(root)
		}
		if serr == nil {
			ent := findEntry{
				root:    root,
				path:    root,
				name:    filepath.Base(root),
				depth:   0,
				mode:    fi.Mode(),
				fi:      fi,
				loaded:  true,
				hasType: true,
				isDir:   fi.IsDir(),
				isLink:  fi.Mode()&fs.ModeSymlink != 0,
			}
			rootState := &findEvalState{
				now:       refNow,
				follow:    false,
				stdout:    bw,
				outMu:     outMu,
				stderr:    stderr,
				batchExec: batchExecs,
			}
			_ = expr.eval(&ent, rootState)
			if rootState.hadError {
				hadErr.Store(true)
			}
		}
	}

	return true
}
