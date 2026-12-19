// Package ggrep provides a fast, SIMD-accelerated drop-in ripgrep library for Go 1.27+ (GOEXPERIMENT=simd).
//
// It supports literal search (SIMD Memmem), multi-pattern search (SIMD Teddy & Aho-Corasick),
// AST-prefiltered regular expressions, a pure-Go UTF-8 byte-level Lazy DFA for literal-free regexes,
// zero-copy mmap I/O, parallel directory traversal, and full .gitignore / glob / file-type filtering.
//
// Basic usage:
//
//	matches, err := ggrep.Search(ctx, "TODO|FIXME", []string{"./src"})
//	if err != nil {
//	    log.Fatal(err)
//	}
//	for _, m := range matches {
//	    fmt.Printf("%s:%d:%s\n", m.Path, m.LineNumber, m.Line)
//	}
//
// For repeated searches, compile an *Engine once and reuse it concurrently across goroutines:
//
//	eng, err := ggrep.Compile(`func [A-Za-z_]+\(`, ggrep.WithTypes("go"), ggrep.WithIgnoreCase())
//	if err != nil {
//	    log.Fatal(err)
//	}
//	err = eng.SearchFunc(ctx, []string{"."}, func(m ggrep.Match) bool {
//	    fmt.Println(m.Path, m.LineNumber, m.Line)
//	    return true
//	})
package ggrep

import (
	"context"
	"io"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/cli"
	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/index"
	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/searcher"
	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/types"
	"github.com/ironpark/ggrep/internal/walker"
)

const binarySniffLen = 8192

// Span represents a [Start, End) byte offset range within a matching line.
type Span struct {
	Start int
	End   int
}

// ContextLine represents a non-matching line immediately before or after a Match.
type ContextLine struct {
	LineNumber int
	ByteOffset int64
	Text       string
}

// Match represents a single matching line (or multiline match).
type Match struct {
	Path       string        // File path (empty for SearchBytes / SearchString)
	LineNumber int           // 1-based line number
	Column     int           // 1-based byte column of the first submatch (0 if invert-match)
	ByteOffset int64         // 0-based byte offset of the line start in the file or buffer
	Line       string        // Matching line text without trailing line terminator
	Submatches []Span        // All [Start, End) match byte spans within Line
	Before     []ContextLine // Context lines before this match (when WithBeforeContext/WithContext is set)
	After      []ContextLine // Context lines after this match (when WithAfterContext/WithContext is set)
}

// Engine is a compiled, reusable, goroutine-safe search engine.
type Engine struct {
	opts         options
	matcher      *matcher.Matcher
	globFilter   *ignore.CLIGlobFilter
	typeFilter   *types.Matcher
	threads      int
	triQueryOnce sync.Once
	triQuery     *index.Query
}

func (e *Engine) trigramQuery() *index.Query {
	e.triQueryOnce.Do(func() {
		if e.opts.invertMatch {
			return // nil => unpruned (cannot prune invert-match)
		}
		e.triQuery = index.CompileMatcherQuery(e.matcher)
	})
	return e.triQuery
}

// Compile compiles a single pattern (regex or fixed string with WithFixedStrings) into a reusable Engine.
func Compile(pattern string, opts ...Option) (*Engine, error) {
	return CompileMulti([]string{pattern}, opts...)
}

// CompileMulti compiles one or more patterns (combined as alternation / SIMD Teddy) into a reusable Engine.
func CompileMulti(patterns []string, opts ...Option) (*Engine, error) {
	o := applyOptions(opts)

	m, err := matcher.Compile(matcher.Config{
		Patterns:        patterns,
		FixedStrings:    o.fixedStrings,
		IgnoreCase:      o.ignoreCase,
		SmartCase:       o.smartCase,
		WordRegexp:      o.wordRegexp,
		LineRegexp:      o.lineRegexp,
		Multiline:       o.multiline,
		MultilineDotall: o.multilineDotall,
		CRLF:            o.crlf,
		NullData:        o.nullData,
		NoUnicode:       o.noUnicode,
		Replace:         o.replace,
	})
	if err != nil {
		return nil, err
	}

	typeFilter, err := buildTypeFilter(o)
	if err != nil {
		return nil, err
	}

	globFilter := ignore.NewCLIGlobFilter(o.globs, o.iglobs, o.globNots, o.globCaseInsensitive)

	threads := resolveThreads(o.threads)

	return &Engine{
		opts:       o,
		matcher:    m,
		globFilter: globFilter,
		typeFilter: typeFilter,
		threads:    threads,
	}, nil
}

// Search is a convenience wrapper that compiles pattern with opts and searches paths in parallel.
// If paths is empty, searches the current working directory (".").
func Search(ctx context.Context, pattern string, paths []string, opts ...Option) ([]Match, error) {
	eng, err := Compile(pattern, opts...)
	if err != nil {
		return nil, err
	}
	return eng.Search(ctx, paths...)
}

// SearchBytes compiles pattern with opts and searches an in-memory byte slice.
func SearchBytes(pattern string, data []byte, opts ...Option) ([]Match, error) {
	eng, err := Compile(pattern, opts...)
	if err != nil {
		return nil, err
	}
	return eng.SearchBytes(data), nil
}

// SearchString compiles pattern with opts and searches an in-memory string.
func SearchString(pattern, text string, opts ...Option) ([]Match, error) {
	return SearchBytes(pattern, []byte(text), opts...)
}

// SearchReader compiles pattern with opts and searches an io.Reader.
func SearchReader(ctx context.Context, pattern string, r io.Reader, opts ...Option) ([]Match, error) {
	eng, err := Compile(pattern, opts...)
	if err != nil {
		return nil, err
	}
	return eng.SearchReader(ctx, r)
}

// Files walks paths respecting .gitignore, hidden, glob, and file-type filters, returning matching file paths.
// If WithFS was provided, traverses that io/fs.FS instead of the OS filesystem.
func Files(ctx context.Context, paths []string, opts ...Option) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	o := applyOptions(opts)
	if o.fsys != nil {
		return FilesFS(ctx, o.fsys, paths, opts...)
	}
	typeFilter, err := buildTypeFilter(o)
	if err != nil {
		return nil, err
	}
	globFilter := ignore.NewCLIGlobFilter(o.globs, o.iglobs, o.globNots, o.globCaseInsensitive)
	wCfg := buildWalkerConfig(o, paths, resolveThreads(o.threads), globFilter, typeFilter)

	var mu sync.Mutex
	var files []string
	walker.Walk(wCfg, func(_ int, _, displayPath string) bool {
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

// RunCLI runs ggrep's drop-in ripgrep command-line interface programmatically,
// returning a ripgrep-compatible exit code (0 = match found, 1 = no match, 2 = error).
func RunCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return cli.Run(args, stdin, stdout, stderr)
}

// Strategy returns the active search strategy selected for this Engine
// (e.g. "simd-memmem", "simd-teddy", "simd-memmem+regex", "lazy-dfa").
func (e *Engine) Strategy() string {
	return e.matcher.StrategyName()
}

// Backend returns the active hardware SIMD backend ("arm64-neon", "amd64-avx2", or "portable-simd").
func (e *Engine) Backend() string {
	return simdsearch.SIMDBackend
}

// HasMatch reports whether data contains at least one match (fast-path SIMD / Lazy DFA check).
func (e *Engine) HasMatch(data []byte) bool {
	if !e.opts.invertMatch {
		return e.matcher.HasAnyMatch(data)
	}
	pos := 0
	for pos < len(data) {
		ls, le, ok := e.matcher.FindNextMatchingLine(data, pos)
		if !ok || ls > pos {
			return true
		}
		if le < len(data) {
			pos = le + 1
		} else {
			break
		}
	}
	return false
}

// Count returns the number of matching lines in data.
func (e *Engine) Count(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	lt := e.matcher.LineTerm()
	if e.opts.invertMatch {
		cnt := 0
		pos := 0
		for pos < len(data) {
			ls, le, ok := e.matcher.FindNextMatchingLine(data, pos)
			if !ok {
				rem := simdsearch.CountByte(data[pos:], lt)
				if data[len(data)-1] != lt {
					rem++
				}
				cnt += rem
				break
			}
			if ls > pos {
				cnt += simdsearch.CountByte(data[pos:ls], lt)
			}
			if le < len(data) {
				pos = le + 1
			} else {
				break
			}
		}
		return cnt
	}

	cnt := 0
	pos := 0
	for pos < len(data) {
		_, le, ok := e.matcher.FindNextMatchingLine(data, pos)
		if !ok {
			break
		}
		cnt++
		if e.opts.maxCount > 0 && cnt >= e.opts.maxCount {
			break
		}
		if le < len(data) {
			pos = le + 1
		} else {
			break
		}
	}
	return cnt
}

// MatchLine returns (start, end, true) for the first match in a single line (without trailing newline).
func (e *Engine) MatchLine(line []byte) (start, end int, ok bool) {
	return e.matcher.MatchLine(line)
}

// FindAllLine returns all non-overlapping match spans within a single line.
func (e *Engine) FindAllLine(line []byte) []Span {
	raw := e.matcher.FindAllLineMatches(line, nil)
	if len(raw) == 0 {
		return nil
	}
	out := make([]Span, len(raw))
	for i, sp := range raw {
		out[i] = Span{Start: sp[0], End: sp[1]}
	}
	return out
}

// ReplaceLine applies the replacement configured with WithReplace to line.
func (e *Engine) ReplaceLine(line []byte) []byte {
	return e.matcher.ReplaceLine(line)
}

// Walk traverses paths using this Engine's ignore, hidden, glob, and file-type filters.
// If WithFS was configured on this Engine, traverses that io/fs.FS instead of the OS filesystem.
// Calls to fn are serialized so fn does not need external synchronization.
// Returning false from fn stops traversal early.
func (e *Engine) Walk(ctx context.Context, paths []string, fn func(path string) bool) error {
	if e.opts.fsys != nil {
		return e.WalkFS(ctx, e.opts.fsys, paths, fn)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	wCfg := buildWalkerConfig(e.opts, paths, e.threads, e.globFilter, e.typeFilter)
	var mu sync.Mutex
	var stopped atomic.Bool

	walker.Walk(wCfg, func(_ int, _, displayPath string) bool {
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

// Search searches paths in parallel (defaults to "." when paths is empty) and returns all matches.
// If WithFS was configured on this Engine, searches that io/fs.FS instead of the OS filesystem.
func (e *Engine) Search(ctx context.Context, paths ...string) ([]Match, error) {
	var results []Match
	err := e.SearchFunc(ctx, paths, func(m Match) bool {
		results = append(results, m)
		return true
	})
	return results, err
}

// SearchFunc searches paths in parallel and invokes fn for each Match.
// If WithFS was configured on this Engine, searches that io/fs.FS instead of the OS filesystem.
// Calls to fn are serialized per file so fn does not need external synchronization.
// Returning false from fn stops the search early.
func (e *Engine) SearchFunc(ctx context.Context, paths []string, fn func(Match) bool) error {
	if e.opts.fsys != nil {
		return e.SearchFSFunc(ctx, e.opts.fsys, paths, fn)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	wCfg := buildWalkerConfig(e.opts, paths, e.threads, e.globFilter, e.typeFilter)
	scratches := make([][]byte, e.threads)
	for i := range scratches {
		scratches[i] = make([]byte, 64*1024)
	}

	var emitMu sync.Mutex
	var stopped atomic.Bool

	walker.Walk(wCfg, func(workerID int, diskPath, displayPath string) bool {
		if stopped.Load() || ctx.Err() != nil {
			return false
		}
		if workerID < 0 || workerID >= len(scratches) {
			workerID = 0
		}

		var fileMatches []Match
		_, readErr := searcher.WithFileBytes(diskPath, e.opts.useMmap, e.opts.maxBytes, e.opts.searchZip, &scratches[workerID], func(data []byte) bool {
			if len(data) == 0 {
				return true
			}
			if !e.opts.binaryText {
				sniff := min(len(data), binarySniffLen)
				if simdsearch.ContainsZeroByte(data[:sniff]) {
					return true
				}
			}
			e.scanBuffer(data, displayPath, func(m Match) bool {
				if stopped.Load() || ctx.Err() != nil {
					return false
				}
				fileMatches = append(fileMatches, m)
				return true
			})
			return true
		})

		if readErr != nil && e.opts.errHandler != nil {
			emitMu.Lock()
			e.opts.errHandler(displayPath, readErr)
			emitMu.Unlock()
		}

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

// SearchFile searches a single file on disk and returns all matches.
func (e *Engine) SearchFile(path string) ([]Match, error) {
	var out []Match
	err := e.SearchFileFunc(path, func(m Match) bool {
		out = append(out, m)
		return true
	})
	return out, err
}

// SearchFileFunc searches a single file on disk (or inside the bound io/fs.FS if WithFS was set)
// and streams each Match to fn.
func (e *Engine) SearchFileFunc(path string, fn func(Match) bool) error {
	if e.opts.fsys != nil {
		return e.SearchFileFSFunc(e.opts.fsys, path, fn)
	}
	_, err := searcher.WithFileBytes(path, e.opts.useMmap, e.opts.maxBytes, e.opts.searchZip, nil, func(data []byte) bool {
		if len(data) == 0 {
			return true
		}
		if !e.opts.binaryText {
			sniff := min(len(data), binarySniffLen)
			if simdsearch.ContainsZeroByte(data[:sniff]) {
				return true
			}
		}
		return e.scanBuffer(data, path, fn)
	})
	return err
}

// SearchBytes searches an in-memory byte slice and returns all matches.
func (e *Engine) SearchBytes(data []byte) []Match {
	var out []Match
	e.SearchBytesFunc(data, func(m Match) bool {
		out = append(out, m)
		return true
	})
	return out
}

// SearchBytesFunc searches an in-memory byte slice and invokes fn for each Match.
// Returning false stops the search early and returns false.
func (e *Engine) SearchBytesFunc(data []byte, fn func(Match) bool) bool {
	return e.scanBuffer(data, "", fn)
}

// SearchReader searches an io.Reader and returns all matches.
func (e *Engine) SearchReader(ctx context.Context, r io.Reader) ([]Match, error) {
	var out []Match
	err := e.SearchReaderFunc(ctx, r, func(m Match) bool {
		out = append(out, m)
		return true
	})
	return out, err
}

// SearchReaderFunc searches an io.Reader and invokes fn for each Match.
// For single-line searches without context lines, streams in line-aligned chunks with bounded memory.
func (e *Engine) SearchReaderFunc(ctx context.Context, r io.Reader, fn func(Match) bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.opts.maxBytes > 0 {
		r = io.LimitReader(r, e.opts.maxBytes)
	}

	// Multiline or context modes require buffering the stream.
	if e.matcher.IsMultiline() || e.opts.beforeContext > 0 || e.opts.afterContext > 0 {
		data, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		e.scanBuffer(data, "", func(m Match) bool {
			if ctx.Err() != nil {
				return false
			}
			return fn(m)
		})
		return ctx.Err()
	}

	// Stream in 256KB line-aligned chunks so multi-GB readers use O(1) memory.
	const chunkSize = 256 * 1024
	buf := make([]byte, chunkSize)
	lt := e.matcher.LineTerm()
	carry := 0
	lineNum := 1
	absOffset := int64(0)
	matchedTotal := 0
	checkedBinary := false

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if carry == len(buf) {
			nb := make([]byte, len(buf)*2)
			copy(nb, buf)
			buf = nb
		}
		n, rerr := r.Read(buf[carry:])
		total := carry + n
		if total == 0 && rerr != nil {
			if rerr == io.EOF {
				break
			}
			return rerr
		}

		if !checkedBinary && total > 0 {
			checkedBinary = true
			if !e.opts.binaryText {
				sniff := min(total, binarySniffLen)
				if simdsearch.ContainsZeroByte(buf[:sniff]) {
					return ctx.Err()
				}
			}
		}

		processEnd := total
		if rerr == nil {
			lastNL := simdsearch.LastIndexByte(buf[:total], lt)
			if lastNL >= 0 {
				processEnd = lastNL + 1
			} else {
				carry = total
				continue
			}
		}

		chunk := buf[:processEnd]
		stopped := false
		remMax := 0
		if e.opts.maxCount > 0 {
			remMax = e.opts.maxCount - matchedTotal
			if remMax <= 0 {
				break
			}
		}
		e.scanBufferOffset(chunk, "", lineNum, absOffset, remMax, func(m Match) bool {
			if ctx.Err() != nil {
				stopped = true
				return false
			}
			matchedTotal++
			if !fn(m) {
				stopped = true
				return false
			}
			return true
		})
		if stopped || (e.opts.maxCount > 0 && matchedTotal >= e.opts.maxCount) {
			break
		}

		lineNum += simdsearch.CountByte(chunk, lt)
		absOffset += int64(processEnd)
		carry = total - processEnd
		if carry > 0 {
			copy(buf[:carry], buf[processEnd:total])
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return rerr
		}
	}
	return ctx.Err()
}

// scanBuffer scans data and emits Match structs to fn.
func (e *Engine) scanBuffer(data []byte, path string, fn func(Match) bool) bool {
	return e.scanBufferOffset(data, path, 1, 0, e.opts.maxCount, fn)
}

func (e *Engine) scanBufferOffset(data []byte, path string, startLineNum int, baseOffset int64, maxCount int, fn func(Match) bool) bool {
	if len(data) == 0 {
		return true
	}
	m := e.matcher
	lt := m.LineTerm()

	if m.IsMultiline() {
		return e.scanMultiline(data, path, fn)
	}

	if e.opts.invertMatch {
		return e.scanInvertedOffset(data, path, startLineNum, baseOffset, maxCount, fn)
	}

	lineNum := startLineNum
	lastCounted := 0
	pos := 0
	matched := 0
	var spansBuf [][2]int

	for pos < len(data) {
		ls, le, ok := m.FindNextMatchingLine(data, pos)
		if !ok {
			break
		}
		lineNum += simdsearch.CountByte(data[lastCounted:ls], lt)
		lastCounted = ls

		lineBytes := data[ls:le]
		spansBuf = m.FindAllLineMatches(lineBytes, spansBuf)
		spans := make([]Span, len(spansBuf))
		col := 0
		for i, sp := range spansBuf {
			spans[i] = Span{Start: sp[0], End: sp[1]}
		}
		if len(spans) > 0 {
			col = spans[0].Start + 1
		}

		res := Match{
			Path:       path,
			LineNumber: lineNum,
			Column:     col,
			ByteOffset: baseOffset + int64(ls),
			Line:       string(lineBytes),
			Submatches: spans,
		}
		if e.opts.beforeContext > 0 {
			res.Before = extractBeforeContext(data, ls, lineNum, e.opts.beforeContext, lt)
		}
		if e.opts.afterContext > 0 {
			res.After = extractAfterContext(data, le, lineNum, e.opts.afterContext, lt)
		}

		if !fn(res) {
			return false
		}
		matched++
		if maxCount > 0 && matched >= maxCount {
			break
		}
		if le < len(data) {
			pos = le + 1
		} else {
			break
		}
	}
	return true
}

func (e *Engine) scanInvertedOffset(data []byte, path string, startLineNum int, baseOffset int64, maxCount int, fn func(Match) bool) bool {
	m := e.matcher
	lt := m.LineTerm()
	pos := 0
	lineNum := startLineNum
	matched := 0

	for pos < len(data) {
		ls, le, ok := m.FindNextMatchingLine(data, pos)
		end := len(data)
		if ok {
			end = ls
		}
		cur := pos
		for cur < end {
			cle := findLineEnd(data, cur, lt)
			res := Match{
				Path:       path,
				LineNumber: lineNum,
				ByteOffset: baseOffset + int64(cur),
				Line:       string(data[cur:cle]),
			}
			if e.opts.beforeContext > 0 {
				res.Before = extractBeforeContext(data, cur, lineNum, e.opts.beforeContext, lt)
			}
			if e.opts.afterContext > 0 {
				res.After = extractAfterContext(data, cle, lineNum, e.opts.afterContext, lt)
			}
			if !fn(res) {
				return false
			}
			matched++
			if maxCount > 0 && matched >= maxCount {
				return true
			}
			lineNum++
			if cle < len(data) {
				cur = cle + 1
			} else {
				cur = len(data)
			}
		}
		if !ok {
			break
		}
		lineNum++
		if le < len(data) {
			pos = le + 1
		} else {
			break
		}
	}
	return true
}

func (e *Engine) scanMultiline(data []byte, path string, fn func(Match) bool) bool {
	m := e.matcher
	lt := m.LineTerm()
	locs := m.FindAllMultiline(data)
	if len(locs) == 0 {
		return true
	}

	lineNum := 1
	lastPos := 0
	matched := 0
	for _, loc := range locs {
		ms, me := loc[0], loc[1]
		ls := 0
		if prev := simdsearch.LastIndexByte(data[:ms], lt); prev >= 0 {
			ls = prev + 1
		}
		le := findLineEnd(data, me, lt)
		if ls >= lastPos {
			lineNum += simdsearch.CountByte(data[lastPos:ls], lt)
			lastPos = ls
		} else {
			lineNum = 1 + simdsearch.CountByte(data[:ls], lt)
			lastPos = ls
		}

		res := Match{
			Path:       path,
			LineNumber: lineNum,
			Column:     ms - ls + 1,
			ByteOffset: int64(ls),
			Line:       string(data[ls:le]),
			Submatches: []Span{{Start: ms - ls, End: me - ls}},
		}
		if !fn(res) {
			return false
		}
		matched++
		if e.opts.maxCount > 0 && matched >= e.opts.maxCount {
			break
		}
	}
	return true
}

func extractBeforeContext(data []byte, ls, lineNum, count int, lt byte) []ContextLine {
	if count <= 0 || ls <= 0 {
		return nil
	}
	cur := ls
	var starts []int
	for k := 0; k < count && cur > 0; k++ {
		prevEnd := cur - 1 // byte before '\n'
		prevNL := simdsearch.LastIndexByte(data[:prevEnd], lt)
		prevStart := 0
		if prevNL >= 0 {
			prevStart = prevNL + 1
		}
		starts = append(starts, prevStart)
		cur = prevStart
	}
	out := make([]ContextLine, len(starts))
	for i := 0; i < len(starts); i++ {
		s := starts[len(starts)-1-i]
		e := findLineEnd(data, s, lt)
		out[i] = ContextLine{
			LineNumber: lineNum - len(starts) + i,
			ByteOffset: int64(s),
			Text:       string(data[s:e]),
		}
	}
	return out
}

func extractAfterContext(data []byte, le, lineNum, count int, lt byte) []ContextLine {
	if count <= 0 || le >= len(data) {
		return nil
	}
	cur := le + 1
	var out []ContextLine
	for k := 0; k < count && cur < len(data); k++ {
		e := findLineEnd(data, cur, lt)
		out = append(out, ContextLine{
			LineNumber: lineNum + 1 + k,
			ByteOffset: int64(cur),
			Text:       string(data[cur:e]),
		})
		if e < len(data) {
			cur = e + 1
		} else {
			break
		}
	}
	return out
}

func findLineEnd(data []byte, pos int, lt byte) int {
	if pos >= len(data) {
		return len(data)
	}
	if idx := simdsearch.IndexByte(data[pos:], lt); idx >= 0 {
		return pos + idx
	}
	return len(data)
}

func buildTypeFilter(o options) (*types.Matcher, error) {
	if len(o.types) == 0 && len(o.typesNot) == 0 && len(o.typeAdd) == 0 && len(o.typeClear) == 0 {
		return nil, nil
	}
	reg := types.NewRegistry()
	for _, clr := range o.typeClear {
		delete(reg, clr)
	}
	for _, spec := range o.typeAdd {
		if err := types.ApplyTypeAdd(reg, spec); err != nil {
			return nil, err
		}
	}
	return types.Build(reg, o.types, o.typesNot)
}

func buildWalkerConfig(o options, paths []string, threads int, globFilter *ignore.CLIGlobFilter, typeFilter *types.Matcher) walker.Config {
	return walker.Config{
		Paths:                paths,
		Threads:              threads,
		Hidden:               o.hidden,
		FollowSymlinks:       o.followSymlinks,
		MaxDepth:             o.maxDepth,
		MaxFilesize:          o.maxFilesize,
		OneFileSystem:        o.oneFileSystem,
		NoIgnore:             o.noIgnore,
		NoIgnoreDot:          o.noIgnoreDot,
		NoIgnoreVCS:          o.noIgnoreVCS,
		NoIgnoreParent:       o.noIgnoreParent,
		NoIgnoreGlobal:       o.noIgnoreGlobal,
		NoIgnoreExclude:      o.noIgnoreExclude,
		NoRequireGit:         o.noRequireGit,
		IgnoreFileCaseInsens: o.ignoreFileCaseInsens,
		ExtraIgnoreFiles:     o.extraIgnoreFiles,
		GlobFilter:           globFilter,
		TypeFilter:           typeFilter,
		SortBy:               o.sortBy,
		SortReverse:          o.sortReverse,
		NoMessages:           true,
	}
}

func resolveThreads(n int) int {
	if n > 0 {
		return n
	}
	return max(min(runtime.GOMAXPROCS(0), 20), 1)
}
