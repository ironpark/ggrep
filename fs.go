package ggrep

import (
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"io"
	"io/fs"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/walker"
)

// SearchFS compiles pattern with opts and searches paths inside fsys (such as embed.FS,
// testing/fstest.MapFS, zip.Reader, or os.DirFS) in parallel.
// If paths is empty, searches the root (".").
func SearchFS(ctx context.Context, fsys fs.FS, pattern string, paths []string, opts ...Option) ([]Match, error) {
	eng, err := Compile(pattern, opts...)
	if err != nil {
		return nil, err
	}
	return eng.SearchFS(ctx, fsys, paths...)
}

// FilesFS walks paths inside fsys respecting .gitignore, .ignore, .rgignore, hidden, glob,
// and file-type filters, returning all matching file paths.
func FilesFS(ctx context.Context, fsys fs.FS, paths []string, opts ...Option) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	o := applyOptions(opts)
	typeFilter, err := buildTypeFilter(o)
	if err != nil {
		return nil, err
	}
	globFilter := ignore.NewCLIGlobFilter(o.globs, o.iglobs, o.globNots, o.globCaseInsensitive)
	wCfg := buildWalkerConfig(o, paths, resolveThreads(o.threads), globFilter, typeFilter)

	var mu sync.Mutex
	var files []string
	walker.WalkFS(fsys, wCfg, func(_ int, _, displayPath string) bool {
		if ctx.Err() != nil {
			return false
		}
		mu.Lock()
		files = append(files, displayPath)
		mu.Unlock()
		return true
	})
	if err := ctx.Err(); err != nil {
		return files, err
	}
	return files, nil
}

// WalkFS traverses paths within fsys using this Engine's ignore, hidden, glob, and file-type filters.
// Calls to fn are serialized so fn does not need external synchronization.
// Returning false from fn stops traversal early.
func (e *Engine) WalkFS(ctx context.Context, fsys fs.FS, paths []string, fn func(path string) bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	wCfg := buildWalkerConfig(e.opts, paths, e.threads, e.globFilter, e.typeFilter)
	var mu sync.Mutex
	var stopped atomic.Bool

	walker.WalkFS(fsys, wCfg, func(_ int, _, displayPath string) bool {
		if stopped.Load() || ctx.Err() != nil {
			return false
		}
		mu.Lock()
		cont := true
		if !stopped.Load() && ctx.Err() == nil {
			cont = fn(displayPath)
			if !cont {
				stopped.Store(true)
			}
		}
		mu.Unlock()
		return cont
	})
	return ctx.Err()
}

// SearchFS searches paths inside fsys in parallel (defaults to "." when paths is empty)
// and returns all matches.
func (e *Engine) SearchFS(ctx context.Context, fsys fs.FS, paths ...string) ([]Match, error) {
	var results []Match
	err := e.SearchFSFunc(ctx, fsys, paths, func(m Match) bool {
		results = append(results, m)
		return true
	})
	return results, err
}

// SearchFSFunc searches paths inside fsys in parallel and invokes fn for each Match.
// Calls to fn are serialized per file so fn does not need external synchronization.
// Returning false from fn stops the search early.
func (e *Engine) SearchFSFunc(ctx context.Context, fsys fs.FS, paths []string, fn func(Match) bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	wCfg := buildWalkerConfig(e.opts, paths, e.threads, e.globFilter, e.typeFilter)

	var emitMu sync.Mutex
	var stopped atomic.Bool

	walker.WalkFS(fsys, wCfg, func(_ int, fsPath, displayPath string) bool {
		if stopped.Load() || ctx.Err() != nil {
			return false
		}

		data, err := readFSFileBytes(fsys, fsPath, e.opts.maxBytes, e.opts.searchZip)
		if err != nil {
			if e.opts.errHandler != nil {
				emitMu.Lock()
				e.opts.errHandler(displayPath, err)
				emitMu.Unlock()
			}
			return !stopped.Load() && ctx.Err() == nil
		}
		if len(data) == 0 {
			return !stopped.Load() && ctx.Err() == nil
		}

		if !e.opts.binaryText {
			sniff := min(len(data), binarySniffLen)
			if simdsearch.ContainsZeroByte(data[:sniff]) {
				return !stopped.Load() && ctx.Err() == nil
			}
		}

		var fileMatches []Match
		e.scanBuffer(data, displayPath, func(m Match) bool {
			if stopped.Load() || ctx.Err() != nil {
				return false
			}
			fileMatches = append(fileMatches, m)
			return true
		})

		if len(fileMatches) == 0 {
			return !stopped.Load() && ctx.Err() == nil
		}

		emitMu.Lock()
		cont := true
		for i := range fileMatches {
			if stopped.Load() || ctx.Err() != nil {
				cont = false
				break
			}
			if !fn(fileMatches[i]) {
				stopped.Store(true)
				cont = false
				break
			}
		}
		emitMu.Unlock()
		return cont
	})

	return ctx.Err()
}

// SearchFileFS searches a single file inside fsys and returns all matches.
func (e *Engine) SearchFileFS(fsys fs.FS, name string) ([]Match, error) {
	var out []Match
	err := e.SearchFileFSFunc(fsys, name, func(m Match) bool {
		out = append(out, m)
		return true
	})
	return out, err
}

// SearchFileFSFunc searches a single file inside fsys and streams each Match to fn.
func (e *Engine) SearchFileFSFunc(fsys fs.FS, name string, fn func(Match) bool) error {
	data, err := readFSFileBytes(fsys, name, e.opts.maxBytes, e.opts.searchZip)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	if !e.opts.binaryText {
		sniff := min(len(data), binarySniffLen)
		if simdsearch.ContainsZeroByte(data[:sniff]) {
			return nil
		}
	}
	e.scanBuffer(data, name, fn)
	return nil
}

func readFSFileBytes(fsys fs.FS, name string, maxBytes int64, searchZip bool) ([]byte, error) {
	// Fast path: fs.ReadFileFS (embed.FS, fstest.MapFS, etc.) when no limit/decompression is needed.
	if !searchZip && maxBytes <= 0 {
		if rfs, ok := fsys.(fs.ReadFileFS); ok {
			return rfs.ReadFile(name)
		}
	}

	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var r io.Reader = f
	if searchZip {
		var magic [3]byte
		n, rerr := io.ReadFull(f, magic[:])
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return nil, rerr
		}
		prefix := magic[:n]
		fullReader := io.MultiReader(bytes.NewReader(prefix), f)
		if n >= 2 && prefix[0] == 0x1f && prefix[1] == 0x8b {
			gz, gerr := gzip.NewReader(fullReader)
			if gerr == nil {
				defer gz.Close()
				r = gz
			} else {
				r = fullReader
			}
		} else if n >= 3 && prefix[0] == 'B' && prefix[1] == 'Z' && prefix[2] == 'h' {
			r = bzip2.NewReader(fullReader)
		} else {
			r = fullReader
		}
	}

	if maxBytes > 0 {
		r = io.LimitReader(r, maxBytes)
	}
	return io.ReadAll(r)
}
