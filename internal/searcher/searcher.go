package searcher

import (
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/printer"
	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/walker"
)

const (
	mmapThreshold = 64 * 1024  // 64KB: avoid mmap/munmap TLB overhead on small files
	readBufInit   = 128 * 1024 // 128KB: read-first buffer covers 99%+ of source files in 1 syscall
	binarySniff   = 8192       // ripgrep checks first 8KB for NUL bytes
)

// BinaryMode controls how binary files (containing NUL bytes) are handled.
type BinaryMode int

const (
	BinarySkip BinaryMode = iota // default for recursive search: silently skip binary files
	BinaryText                   // -a / --text / -uuu: search binary files as plain text
	BinaryAuto                   // --binary: search, report "binary file matches" if NUL detected
)

// Config configures the file & buffer searcher.
type Config struct {
	Matcher *matcher.Matcher
	Printer printer.Config
	Threads int
	// IntraFileThreads caps the goroutines that split one large buffer into
	// line-aligned chunks; <= 0 means GOMAXPROCS.
	IntraFileThreads int
	UseMmap           bool
	Binary            BinaryMode
	Encoding          Encoding
	GrepBinaryMessage bool // format binary matches as "Binary file <path> matches" (GNU/BSD grep)
	InvertMatch       bool
	Passthru         bool
	BeforeContext    int
	AfterContext     int
	MaxCount         int // -m, 0 = unlimited
	MaxBytes         int64
	StopOnNonMatch   bool
	SearchZip        bool
	Pre              string
	PreMatcher       func(path string) bool
	LineBuffered     bool
	Stats            bool
	NoMessages       bool
	OutWriter        io.Writer
	ErrWriter        io.Writer
}

// Stats aggregates atomic search statistics for --stats and --json summary.
type Stats struct {
	Searches          atomic.Int64
	SearchesWithMatch atomic.Int64
	MatchedLines      atomic.Int64
	Matches           atomic.Int64
	BytesSearched     atomic.Int64
	BytesPrinted      atomic.Int64
	StartTime         time.Time
}

type workerState struct {
	readBuf       []byte
	streamBuf     []byte
	pathBuf       []byte
	outBuf        bytes.Buffer
	spans         [][2]int
	gzReader      *gzip.Reader
	gzBytesReader bytes.Reader
	searches      int64
	bytesSearched int64
	_pad          [40]byte // prevent false sharing across workerState entries
}

// Searcher executes parallel, zero-copy SIMD searches over files and readers.
type Searcher struct {
	cfg           Config
	workers       []workerState
	outMu         sync.Mutex
	hasPrintedAny bool
	foundAny      atomic.Bool
	stats         Stats
}

// New creates a Searcher with dedicated per-worker scratch buffers.
func New(cfg Config) *Searcher {
	n := max(cfg.Threads, 1)
	workers := make([]workerState, n)
	for i := range workers {
		workers[i].readBuf = make([]byte, readBufInit)
		workers[i].pathBuf = make([]byte, 0, 256)
		workers[i].outBuf.Grow(4096)
		workers[i].spans = make([][2]int, 0, 16)
	}
	return &Searcher{
		cfg:     cfg,
		workers: workers,
		stats:   Stats{StartTime: time.Now()},
	}
}

// FoundAny returns true if at least one match was found across all searched inputs.
func (s *Searcher) FoundAny() bool {
	return s.foundAny.Load()
}

// StatsSnapshot returns a pointer to the searcher's Stats.
func (s *Searcher) Stats() *Stats {
	return &s.stats
}

func (s *Searcher) totalSearchesAndBytes() (int64, int64) {
	searches := s.stats.Searches.Load()
	bytesSearched := s.stats.BytesSearched.Load()
	for i := range s.workers {
		searches += s.workers[i].searches
		bytesSearched += s.workers[i].bytesSearched
	}
	return searches, bytesSearched
}

// WriteSummary writes --json summary or --stats output to OutWriter.
func (s *Searcher) WriteSummary() {
	elapsed := time.Since(s.stats.StartTime)
	searches, bytesSearched := s.totalSearchesAndBytes()
	if s.cfg.Printer.Mode == printer.ModeJSON {
		var buf bytes.Buffer
		printer.WriteJSONSummary(
			&buf,
			elapsed,
			searches,
			s.stats.SearchesWithMatch.Load(),
			bytesSearched,
			s.stats.BytesPrinted.Load(),
			s.stats.MatchedLines.Load(),
			s.stats.Matches.Load(),
		)
		s.outMu.Lock()
		_, _ = s.cfg.OutWriter.Write(buf.Bytes())
		s.outMu.Unlock()
		return
	}
	if s.cfg.Stats {
		var buf bytes.Buffer
		if s.hasPrintedAny {
			buf.WriteByte('\n')
		}
		fmt.Fprintf(&buf, "%d matches\n", s.stats.Matches.Load())
		fmt.Fprintf(&buf, "%d matched lines\n", s.stats.MatchedLines.Load())
		fmt.Fprintf(&buf, "%d files contained matches\n", s.stats.SearchesWithMatch.Load())
		fmt.Fprintf(&buf, "%d files searched\n", searches)
		fmt.Fprintf(&buf, "%d bytes printed\n", s.stats.BytesPrinted.Load())
		fmt.Fprintf(&buf, "%d bytes searched\n", bytesSearched)
		fmt.Fprintf(&buf, "%.6f seconds spent searching\n", elapsed.Seconds())
		s.outMu.Lock()
		_, _ = s.cfg.OutWriter.Write(buf.Bytes())
		s.outMu.Unlock()
	}
}

// SearchFile opens and searches diskPath, printing results under displayPath.
// Returns false if searching should stop immediately (e.g. -q found a match).
func (s *Searcher) SearchFile(workerID int, diskPath, displayPath string) bool {
	if workerID < 0 || workerID >= len(s.workers) {
		workerID = 0
	}
	w := &s.workers[workerID]
	if s.cfg.Pre != "" && (s.cfg.PreMatcher == nil || s.cfg.PreMatcher(diskPath)) {
		return s.searchPreprocessed(w, diskPath, displayPath)
	}
	return s.searchFilePlatform(w, diskPath, displayPath)
}

// SearchFileEntry opens and searches a walker.FileEntry with zero-alloc fast paths.
func (s *Searcher) SearchFileEntry(workerID int, ent *walker.FileEntry) bool {
	if workerID < 0 || workerID >= len(s.workers) {
		workerID = 0
	}
	w := &s.workers[workerID]
	if s.cfg.Pre != "" {
		diskPath := ent.DiskPath()
		if s.cfg.PreMatcher == nil || s.cfg.PreMatcher(diskPath) {
			return s.searchPreprocessed(w, diskPath, ent.DisplayPath())
		}
	}
	return s.searchFileEntryPlatform(w, ent)
}

func (s *Searcher) searchPreprocessed(w *workerState, diskPath, displayPath string) bool {
	cmd := exec.Command(s.cfg.Pre, diskPath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: preprocessor %s: %v\n", displayPath, s.cfg.Pre, err)
		}
		return true
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: preprocessor %s: %v\n", displayPath, s.cfg.Pre, err)
		}
		return true
	}
	cont := s.searchReaderWithWorker(w, stdout, displayPath)
	if !cont {
		// Drain or stop child process cleanly on early exit (e.g. -q).
		_ = stdout.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return false
	}
	if err := cmd.Wait(); err != nil {
		if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg != "" {
				fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: preprocessor %s failed: %s\n", displayPath, s.cfg.Pre, msg)
			} else {
				fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: preprocessor %s failed: %v\n", displayPath, s.cfg.Pre, err)
			}
		}
	}
	return true
}

func (s *Searcher) handleEmptyFile(w *workerState, displayPath string) bool {
	if s.cfg.Printer.Mode == printer.ModeFilesWithoutMatch {
		w.outBuf.Reset()
		s.cfg.Printer.WritePathLine(&w.outBuf, displayPath)
		s.flushOutput(&w.outBuf, false)
	} else if (s.cfg.Printer.Mode == printer.ModeCount || s.cfg.Printer.Mode == printer.ModeCountMatches) && s.cfg.Printer.IncludeZero {
		w.outBuf.Reset()
		s.cfg.Printer.WriteCountLine(&w.outBuf, displayPath, 0)
		s.flushOutput(&w.outBuf, false)
	}
	return true
}

// SearchReader searches a stream (stdin, pipe, or decompressed stream) in large line-aligned chunks.
func (s *Searcher) SearchReader(r io.Reader, displayPath string) bool {
	return s.searchReaderWithWorker(&s.workers[0], r, displayPath)
}

func (s *Searcher) searchReaderWithWorker(w *workerState, r io.Reader, displayPath string) bool {
	if s.cfg.MaxBytes > 0 {
		r = io.LimitReader(r, s.cfg.MaxBytes)
	}

	// For multiline, files-with/without-match, or small streams, read whole input (or stream chunks for standard/count).
	if s.cfg.Matcher.IsMultiline() ||
		s.cfg.InvertMatch ||
		s.cfg.Passthru ||
		(s.cfg.Encoding != EncodingAuto && s.cfg.Encoding != EncodingNone) ||
		(s.cfg.GrepBinaryMessage && s.cfg.Binary == BinaryAuto) ||
		s.cfg.Printer.Mode == printer.ModeFilesWithMatches ||
		s.cfg.Printer.Mode == printer.ModeFilesWithoutMatch ||
		s.cfg.BeforeContext > 0 || s.cfg.AfterContext > 0 {
		data, err := io.ReadAll(r)
		if err != nil {
			if !s.cfg.NoMessages && s.cfg.ErrWriter != nil {
				fmt.Fprintf(s.cfg.ErrWriter, "gg: %s: %v\n", displayPath, err)
			}
			return true
		}
		if len(data) == 0 {
			s.stats.Searches.Add(1)
			return s.handleEmptyFile(w, displayPath)
		}
		return s.searchBuffer(w, data, displayPath)
	}

	// Streaming chunked reader (256KB chunks preserving line boundaries, O(1) memory for GB pipes!)
	const chunkSize = 256 * 1024
	if cap(w.streamBuf) < chunkSize {
		w.streamBuf = make([]byte, chunkSize)
	}
	buf := w.streamBuf[:chunkSize]
	lt := s.cfg.Matcher.LineTerm()
	carry := 0
	lineNum := 1
	absOffset := int64(0)
	matchedLines := 0
	totalMatches := 0
	checkedBinary := false
	s.stats.Searches.Add(1)

	for {
		if carry == len(buf) {
			// Single line larger than current buffer; grow buffer.
			nb := make([]byte, len(buf)*2)
			copy(nb, buf)
			w.streamBuf = nb
			buf = nb
		}
		n, err := r.Read(buf[carry:])
		total := carry + n
		if total == 0 && err != nil {
			break
		}

		if !checkedBinary && total > 0 {
			checkedBinary = true
			if s.cfg.Binary == BinarySkip {
				sniff := min(total, binarySniff)
				if simdsearch.ContainsZeroByte(buf[:sniff]) {
					return true
				}
			}
		}

		processEnd := total
		if err == nil {
			lastNL := simdsearch.LastIndexByte(buf[:total], lt)
			if lastNL >= 0 {
				processEnd = lastNL + 1
			} else {
				carry = total
				continue
			}
		}

		chunk := buf[:processEnd]
		s.stats.BytesSearched.Add(int64(len(chunk)))

		if s.cfg.Printer.Mode == printer.ModeQuiet {
			if s.hasMatch(chunk) {
				s.foundAny.Store(true)
				return false
			}
		} else if s.cfg.Printer.Mode == printer.ModeCount || s.cfg.Printer.Mode == printer.ModeCountMatches {
			ml, tm := s.countChunk(chunk)
			matchedLines += ml
			totalMatches += tm
		} else {
			w.outBuf.Reset()
			ml, tm, nextLine, stop := s.searchStandardChunk(w, chunk, displayPath, lineNum, absOffset, matchedLines)
			matchedLines += ml
			totalMatches += tm
			lineNum = nextLine
			if w.outBuf.Len() > 0 {
				s.flushOutput(&w.outBuf, false)
			}
			if stop {
				break
			}
		}

		absOffset += int64(processEnd)
		carry = total - processEnd
		if carry > 0 {
			copy(buf[:carry], buf[processEnd:total])
		}
		if err != nil {
			break
		}
	}

	if matchedLines > 0 {
		s.foundAny.Store(true)
		s.stats.SearchesWithMatch.Add(1)
		s.stats.MatchedLines.Add(int64(matchedLines))
		s.stats.Matches.Add(int64(totalMatches))
	}

	if s.cfg.Printer.Mode == printer.ModeCount {
		if matchedLines > 0 || s.cfg.Printer.IncludeZero {
			w.outBuf.Reset()
			s.cfg.Printer.WriteCountLine(&w.outBuf, displayPath, matchedLines)
			s.flushOutput(&w.outBuf, false)
		}
	} else if s.cfg.Printer.Mode == printer.ModeCountMatches {
		if totalMatches > 0 || s.cfg.Printer.IncludeZero {
			w.outBuf.Reset()
			s.cfg.Printer.WriteCountLine(&w.outBuf, displayPath, totalMatches)
			s.flushOutput(&w.outBuf, false)
		}
	}
	return true
}

const maxInMemCompressed = 4 * 1024 * 1024

func isGzipMagic(b []byte) bool {
	return len(b) >= 2 && b[0] == 0x1f && b[1] == 0x8b
}

func isBzip2Magic(b []byte) bool {
	return len(b) >= 3 && b[0] == 'B' && b[1] == 'Z' && b[2] == 'h'
}

// searchCompressedData decompresses gzip or bzip2 data already in memory (typically w.readBuf),
// reusing per-worker gzip.Reader, bytes.Reader, and 256KB streamBuf to avoid per-file allocations.
func (s *Searcher) searchCompressedData(w *workerState, compressed []byte, displayPath string) bool {
	if isGzipMagic(compressed) {
		w.gzBytesReader.Reset(compressed)
		return s.searchGzipReader(w, &w.gzBytesReader, compressed, displayPath)
	}
	if isBzip2Magic(compressed) {
		w.gzBytesReader.Reset(compressed)
		return s.searchDecompressedReader(w, bzip2.NewReader(&w.gzBytesReader), displayPath)
	}
	return s.searchBuffer(w, compressed, displayPath)
}

func (s *Searcher) searchGzipReader(w *workerState, src io.Reader, fallbackRaw []byte, displayPath string) bool {
	if w.gzReader == nil {
		gz, err := gzip.NewReader(src)
		if err != nil {
			if fallbackRaw != nil {
				return s.searchBuffer(w, fallbackRaw, displayPath)
			}
			return true
		}
		w.gzReader = gz
	} else if err := w.gzReader.Reset(src); err != nil {
		if fallbackRaw != nil {
			return s.searchBuffer(w, fallbackRaw, displayPath)
		}
		return true
	}
	cont := s.searchDecompressedReader(w, w.gzReader, displayPath)
	_ = w.gzReader.Close()
	return cont
}

// searchDecompressedReader reads a decompressed stream into w.streamBuf first; if the entire
// stream fits in 256KB (99%+ of compressed source files), it runs the full-buffer SIMD path
// directly with zero extra allocations, otherwise seamlessly spills to streaming chunks.
func (s *Searcher) searchDecompressedReader(w *workerState, r io.Reader, displayPath string) bool {
	if s.cfg.MaxBytes > 0 {
		r = io.LimitReader(r, s.cfg.MaxBytes)
	}
	const fastCap = 256 * 1024
	if cap(w.streamBuf) < fastCap {
		w.streamBuf = make([]byte, fastCap)
	}
	buf := w.streamBuf[:fastCap]
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err == io.EOF {
			if total == 0 {
				s.stats.Searches.Add(1)
				return s.handleEmptyFile(w, displayPath)
			}
			return s.searchBuffer(w, buf[:total], displayPath)
		}
		if err != nil {
			if total > 0 {
				return s.searchBuffer(w, buf[:total], displayPath)
			}
			return true
		}
	}
	// Larger than 256KB decompressed: spill to streaming chunked reader.
	prefix := make([]byte, total)
	copy(prefix, buf[:total])
	return s.searchReaderWithWorker(w, io.MultiReader(bytes.NewReader(prefix), r), displayPath)
}

func (s *Searcher) searchBuffer(w *workerState, data []byte, displayPath string) bool {
	var startTime time.Time
	if s.cfg.Printer.Mode == printer.ModeJSON {
		startTime = time.Now()
	}
	w.searches++
	w.bytesSearched += int64(len(data))

	// Transcode UTF-16 (with BOM auto-detection) / Latin-1 / Windows-1252 before binary sniffing.
	if decoded, changed := decodeEncoding(data, s.cfg.Encoding); changed {
		data = decoded
	}

	// Binary check via SIMD ContainsZeroByte on first 8KB
	isBinary := false
	if s.cfg.Binary != BinaryText {
		sniffLen := min(len(data), binarySniff)
		if simdsearch.ContainsZeroByte(data[:sniffLen]) {
			if s.cfg.Binary == BinarySkip {
				return true
			}
			isBinary = true
		}
	}

	mode := s.cfg.Printer.Mode
	parallel := s.canSearchParallel(data)
	hasMatch := s.hasMatch
	if parallel {
		hasMatch = s.hasMatchParallel
	}

	// Ultra-fast path: Quiet (-q)
	if mode == printer.ModeQuiet {
		if hasMatch(data) {
			s.foundAny.Store(true)
			s.stats.SearchesWithMatch.Add(1)
			return false
		}
		return true
	}

	// Ultra-fast path: Files with matches (-l)
	if mode == printer.ModeFilesWithMatches {
		if hasMatch(data) {
			s.foundAny.Store(true)
			s.stats.SearchesWithMatch.Add(1)
			w.outBuf.Reset()
			s.cfg.Printer.WritePathLine(&w.outBuf, displayPath)
			s.flushOutput(&w.outBuf, false)
		}
		return true
	}

	// Ultra-fast path: Files without match (--files-without-match)
	if mode == printer.ModeFilesWithoutMatch {
		if !hasMatch(data) {
			s.foundAny.Store(true)
			w.outBuf.Reset()
			s.cfg.Printer.WritePathLine(&w.outBuf, displayPath)
			s.flushOutput(&w.outBuf, false)
		}
		return true
	}

	// Fast path: Count (-c) / CountMatches (--count-matches)
	if mode == printer.ModeCount || mode == printer.ModeCountMatches {
		var ml, tm int
		if parallel {
			ml, tm = s.countChunkParallel(data)
		} else {
			ml, tm = s.countChunk(data)
		}
		if s.cfg.MaxCount > 0 && ml > s.cfg.MaxCount {
			ml = s.cfg.MaxCount
		}
		cnt := ml
		if mode == printer.ModeCountMatches {
			cnt = tm
		}
		if ml > 0 {
			s.foundAny.Store(true)
			s.stats.SearchesWithMatch.Add(1)
			s.stats.MatchedLines.Add(int64(ml))
			s.stats.Matches.Add(int64(tm))
		}
		if cnt > 0 || s.cfg.Printer.IncludeZero {
			w.outBuf.Reset()
			s.cfg.Printer.WriteCountLine(&w.outBuf, displayPath, cnt)
			s.flushOutput(&w.outBuf, false)
		}
		return true
	}

	// Binary --binary warning path
	if isBinary && s.cfg.Binary == BinaryAuto {
		if s.hasMatch(data) {
			s.foundAny.Store(true)
			s.stats.SearchesWithMatch.Add(1)
			w.outBuf.Reset()
			if s.cfg.GrepBinaryMessage {
				label := displayPath
				if label == "" {
					label = "(standard input)"
				}
				fmt.Fprintf(&w.outBuf, "Binary file %s matches\n", label)
			} else if s.cfg.Printer.WithFilename && displayPath != "" {
				fmt.Fprintf(&w.outBuf, "%s: binary file matches (found \"\\0\" byte)\n", displayPath)
			} else {
				w.outBuf.WriteString("binary file matches (found \"\\0\" byte)\n")
			}
			s.flushOutput(&w.outBuf, false)
		}
		return true
	}

	// Multiline (-U) path
	if s.cfg.Matcher.IsMultiline() {
		return s.searchMultiline(w, data, displayPath, startTime)
	}

	// Large files: scan line-aligned chunks on all cores, output stitched in order.
	if parallel && !isBinary {
		matchedLines, totalMatches := s.searchStandardParallel(data, displayPath)
		if matchedLines > 0 {
			s.foundAny.Store(true)
			s.stats.SearchesWithMatch.Add(1)
			s.stats.MatchedLines.Add(int64(matchedLines))
			s.stats.Matches.Add(int64(totalMatches))
		}
		return true
	}

	// Standard / Context / Vimgrep / JSON path
	w.outBuf.Reset()
	var matchedLines, totalMatches int
	if s.cfg.InvertMatch || s.cfg.Passthru {
		matchedLines, totalMatches = s.searchInvertedOrPassthru(w, data, displayPath)
	} else if s.cfg.BeforeContext > 0 || s.cfg.AfterContext > 0 {
		matchedLines, totalMatches = s.searchWithContext(w, data, displayPath)
	} else {
		matchedLines, totalMatches, _, _ = s.searchStandardChunk(w, data, displayPath, 1, 0, 0)
	}

	if matchedLines > 0 {
		s.foundAny.Store(true)
		s.stats.SearchesWithMatch.Add(1)
		s.stats.MatchedLines.Add(int64(matchedLines))
		s.stats.Matches.Add(int64(totalMatches))
		if mode == printer.ModeJSON {
			printer.WriteJSONEnd(&w.outBuf, displayPath, time.Since(startTime), int64(len(data)), int64(w.outBuf.Len()), int64(matchedLines), int64(totalMatches))
		}
		s.flushOutput(&w.outBuf, mode == printer.ModeStandard)
	} else if s.cfg.Passthru && w.outBuf.Len() > 0 {
		s.flushOutput(&w.outBuf, false)
	}
	return true
}

func (s *Searcher) hasMatch(data []byte) bool {
	if !s.cfg.InvertMatch {
		return s.cfg.Matcher.HasAnyMatch(data)
	}
	// Invert match: true if ANY line does NOT match
	pos := 0
	for pos < len(data) {
		ls, le, ok := s.cfg.Matcher.FindNextMatchingLine(data, pos)
		if !ok {
			return true // remaining lines do not match
		}
		if ls > pos {
			return true // at least one line before ls did not match
		}
		if le < len(data) {
			pos = le + 1
		} else {
			break
		}
	}
	return false
}

func (s *Searcher) countChunk(data []byte) (matchedLines int, totalMatches int) {
	m := s.cfg.Matcher
	lt := m.LineTerm()

	if m.IsMultiline() {
		locs := m.FindAllMultiline(data)
		if !s.cfg.InvertMatch {
			totalMatches = len(locs)
			// Count unique lines touched
			lastLineEnd := -1
			for _, loc := range locs {
				if loc[0] > lastLineEnd {
					matchedLines++
					if le := simdsearch.IndexByte(data[loc[1]:], lt); le >= 0 {
						lastLineEnd = loc[1] + le
					} else {
						lastLineEnd = len(data)
					}
				}
			}
			return matchedLines, totalMatches
		}
	}

	if s.cfg.InvertMatch {
		pos := 0
		for pos < len(data) {
			ls, le, ok := m.FindNextMatchingLine(data, pos)
			if !ok {
				// Count all remaining lines in data[pos:]
				cnt := simdsearch.CountByte(data[pos:], lt)
				if data[len(data)-1] != lt {
					cnt++
				}
				matchedLines += cnt
				break
			}
			if ls > pos {
				matchedLines += simdsearch.CountByte(data[pos:ls], lt)
			}
			if le < len(data) {
				pos = le + 1
			} else {
				break
			}
		}
		return matchedLines, matchedLines
	}

	// Normal (non-inverted) count: jump directly from matching line to matching line!
	needPerMatch := s.cfg.Printer.Mode == printer.ModeCountMatches || s.cfg.Stats
	var spans [][2]int
	pos := 0
	for pos < len(data) {
		ls, le, ok := m.FindNextMatchingLine(data, pos)
		if !ok {
			break
		}
		matchedLines++
		if needPerMatch {
			spans = m.FindAllLineMatches(data[ls:le], spans)
			if len(spans) == 0 {
				totalMatches++
			} else {
				totalMatches += len(spans)
			}
		} else {
			totalMatches++
		}
		if s.cfg.MaxCount > 0 && matchedLines >= s.cfg.MaxCount {
			break
		}
		if le < len(data) {
			pos = le + 1
		} else {
			break
		}
	}
	return matchedLines, totalMatches
}

// searchStandardChunk scans data jumping straight from matching line to matching line via SIMD!
func (s *Searcher) searchStandardChunk(
	w *workerState,
	data []byte,
	displayPath string,
	startLineNum int,
	baseOffset int64,
	alreadyMatched int,
) (matchedLines int, totalMatches int, nextLineNum int, reachedMax bool) {
	m := s.cfg.Matcher
	p := &s.cfg.Printer
	lt := m.LineTerm()
	needLineNum := p.LineNumber || p.Mode == printer.ModeJSON || p.Mode == printer.ModeVimgrep
	needSpans := p.Color || p.Column || p.OnlyMatching || p.Mode == printer.ModeJSON || p.Mode == printer.ModeVimgrep || s.cfg.Stats

	lineNum := startLineNum
	lastCountedPos := 0
	pos := 0
	wroteHeader := alreadyMatched > 0

	for pos < len(data) {
		ls, le, ok := m.FindNextMatchingLine(data, pos)
		if !ok {
			break
		}
		if s.cfg.StopOnNonMatch && ls > pos {
			break
		}

		if needLineNum {
			lineNum += simdsearch.CountByte(data[lastCountedPos:ls], lt)
			lastCountedPos = ls
		}

		if !wroteHeader {
			if p.Mode == printer.ModeJSON {
				printer.WriteJSONBegin(&w.outBuf, displayPath)
			} else if p.Mode == printer.ModeStandard {
				p.WriteHeading(&w.outBuf, displayPath)
			}
			wroteHeader = true
		}

		line := data[ls:le]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			// Strip \r for display if CRLF
			if m.LineTerm() == '\n' {
				// Keep raw unless CRLF configured; Wait: ripgrep strips trailing \r only when --crlf or \r\n
			}
		}

		var spans [][2]int
		if needSpans {
			w.spans = m.FindAllLineMatches(line, w.spans)
			spans = w.spans
		}

		matchedLines++
		if len(spans) > 0 {
			totalMatches += len(spans)
		} else {
			totalMatches++
		}

		s.emitMatchingLine(&w.outBuf, displayPath, data, ls, le, lineNum, baseOffset+int64(ls), spans)

		if s.cfg.MaxCount > 0 && alreadyMatched+matchedLines >= s.cfg.MaxCount {
			reachedMax = true
			break
		}
		if le < len(data) {
			pos = le + 1
		} else {
			break
		}
	}

	if needLineNum {
		nextLineNum = lineNum + simdsearch.CountByte(data[lastCountedPos:], lt)
	}
	return matchedLines, totalMatches, nextLineNum, reachedMax
}

func (s *Searcher) emitMatchingLine(
	out *bytes.Buffer,
	displayPath string,
	data []byte,
	ls, le int,
	lineNum int,
	absOffset int64,
	spans [][2]int,
) {
	p := &s.cfg.Printer
	m := s.cfg.Matcher
	line := data[ls:le]

	switch p.Mode {
	case printer.ModeJSON:
		endWithNL := le
		if endWithNL < len(data) && data[endWithNL] == m.LineTerm() {
			endWithNL++
		}
		printer.WriteJSONLine(out, "match", displayPath, data[ls:endWithNL], lineNum, absOffset, spans)
		return

	case printer.ModeVimgrep:
		if len(spans) == 0 {
			if p.WithFilename && displayPath != "" {
				out.WriteString(displayPath)
				out.WriteByte(':')
			}
			fmt.Fprintf(out, "%d:1:", lineNum)
			out.Write(line)
			out.WriteByte('\n')
			return
		}
		for _, sp := range spans {
			if p.WithFilename && displayPath != "" {
				out.WriteString(displayPath)
				out.WriteByte(':')
			}
			fmt.Fprintf(out, "%d:%d:", lineNum, sp[0]+1)
			out.Write(line)
			out.WriteByte('\n')
		}
		return
	}

	if p.OnlyMatching {
		for _, sp := range spans {
			rep := m.ReplaceMatch(line, sp[0], sp[1])
			p.WritePrefix(out, displayPath, lineNum, sp[0]+1, absOffset+int64(sp[0]), true)
			if p.Color && p.Colors.Match != "" {
				out.WriteString(p.Colors.Match)
				out.Write(rep)
				out.WriteString(p.Colors.Reset)
			} else {
				out.Write(rep)
			}
			out.WriteByte('\n')
		}
		return
	}

	col := 0
	if p.Column && len(spans) > 0 {
		col = spans[0][0] + 1
	}
	p.WritePrefix(out, displayPath, lineNum, col, absOffset, true)

	if m.HasReplace() {
		replaced := m.ReplaceLine(line)
		out.Write(replaced)
		out.WriteByte('\n')
		return
	}
	p.WriteHighlightedLine(out, line, spans)
}

func (s *Searcher) emitContextLine(
	out *bytes.Buffer,
	displayPath string,
	data []byte,
	ls, le int,
	lineNum int,
	absOffset int64,
) {
	p := &s.cfg.Printer
	m := s.cfg.Matcher
	line := data[ls:le]

	if p.Mode == printer.ModeJSON {
		endWithNL := le
		if endWithNL < len(data) && data[endWithNL] == m.LineTerm() {
			endWithNL++
		}
		printer.WriteJSONLine(out, "context", displayPath, data[ls:endWithNL], lineNum, absOffset, nil)
		return
	}
	p.WritePrefix(out, displayPath, lineNum, 0, absOffset, false)
	p.WriteHighlightedLine(out, line, nil)
}

func (s *Searcher) searchWithContext(w *workerState, data []byte, displayPath string) (matchedLines, totalMatches int) {
	m := s.cfg.Matcher
	p := &s.cfg.Printer
	lt := m.LineTerm()
	needLineNum := p.LineNumber || p.Mode == printer.ModeJSON || p.Mode == printer.ModeVimgrep
	needSpans := p.Color || p.Column || p.OnlyMatching || p.Mode == printer.ModeJSON || p.Mode == printer.ModeVimgrep || s.cfg.Stats

	pos := 0
	lastEmittedEnd := -1 // end offset (after newline) of last emitted line
	lastLineNum := 1
	lastCountedPos := 0
	wroteHeader := false

	// Helper to advance lineNum to byte offset target
	lineNumAt := func(target int) int {
		if !needLineNum {
			return 0
		}
		if target >= lastCountedPos {
			lastLineNum += simdsearch.CountByte(data[lastCountedPos:target], lt)
			lastCountedPos = target
			return lastLineNum
		}
		return 1 + simdsearch.CountByte(data[:target], lt)
	}

	// Pending after-context state: emit lines [afterStart .. ) up to afterRem lines
	afterPos := 0
	afterRem := 0

	flushAfterUntil := func(stopAt int) {
		for afterRem > 0 && afterPos < stopAt && afterPos < len(data) {
			le := findLineEnd(data, afterPos, lt)
			ln := lineNumAt(afterPos)
			s.emitContextLine(&w.outBuf, displayPath, data, afterPos, le, ln, int64(afterPos))
			if le < len(data) {
				afterPos = le + 1
			} else {
				afterPos = len(data)
			}
			lastEmittedEnd = afterPos
			afterRem--
		}
	}

	for pos < len(data) {
		ls, le, ok := m.FindNextMatchingLine(data, pos)
		if !ok {
			break
		}

		// Flush any pending after-context lines strictly before this match!
		if afterRem > 0 {
			flushAfterUntil(ls)
		}

		if !wroteHeader {
			if p.Mode == printer.ModeJSON {
				printer.WriteJSONBegin(&w.outBuf, displayPath)
			} else if p.Mode == printer.ModeStandard {
				p.WriteHeading(&w.outBuf, displayPath)
			}
			wroteHeader = true
		}

		// Compute before-context start position (up to BeforeContext lines before ls, not overlapping lastEmittedEnd)
		minBefore := max(lastEmittedEnd, 0)
		beforeStart := ls
		if s.cfg.BeforeContext > 0 && ls > minBefore {
			cur := ls
			for k := 0; k < s.cfg.BeforeContext && cur > minBefore; k++ {
				// cur-1 is the newline terminating the previous line
				prevNL := simdsearch.LastIndexByte(data[minBefore:cur-1], lt)
				if prevNL < 0 {
					cur = minBefore
					break
				}
				cur = minBefore + prevNL + 1
			}
			beforeStart = cur
		}

		// Emit context separator "--" if there is a gap after previously emitted lines
		if lastEmittedEnd >= 0 && beforeStart > lastEmittedEnd && p.Mode == printer.ModeStandard {
			p.WriteContextSep(&w.outBuf)
		}

		// Emit before-context lines
		cur := beforeStart
		for cur < ls {
			cle := findLineEnd(data, cur, lt)
			ln := lineNumAt(cur)
			s.emitContextLine(&w.outBuf, displayPath, data, cur, cle, ln, int64(cur))
			if cle < len(data) {
				cur = cle + 1
			} else {
				cur = len(data)
			}
			lastEmittedEnd = cur
		}

		// Emit the matching line itself
		ln := lineNumAt(ls)
		var spans [][2]int
		if needSpans {
			w.spans = m.FindAllLineMatches(data[ls:le], w.spans)
			spans = w.spans
		}
		matchedLines++
		if len(spans) > 0 {
			totalMatches += len(spans)
		} else {
			totalMatches++
		}
		s.emitMatchingLine(&w.outBuf, displayPath, data, ls, le, ln, int64(ls), spans)

		if le < len(data) {
			pos = le + 1
		} else {
			pos = len(data)
		}
		lastEmittedEnd = pos

		// Schedule after-context
		afterPos = pos
		afterRem = s.cfg.AfterContext

		if s.cfg.MaxCount > 0 && matchedLines >= s.cfg.MaxCount {
			break
		}
	}

	// Flush remaining after-context at end of file
	if afterRem > 0 {
		flushAfterUntil(len(data))
	}

	return matchedLines, totalMatches
}

func (s *Searcher) searchInvertedOrPassthru(w *workerState, data []byte, displayPath string) (matchedLines, totalMatches int) {
	m := s.cfg.Matcher
	p := &s.cfg.Printer
	lt := m.LineTerm()
	needSpans := s.cfg.Passthru && (p.Color || p.Column || p.OnlyMatching || p.Mode == printer.ModeJSON)

	pos := 0
	lineNum := 1
	wroteHeader := false

	emitHeader := func() {
		if !wroteHeader {
			if p.Mode == printer.ModeJSON {
				printer.WriteJSONBegin(&w.outBuf, displayPath)
			} else if p.Mode == printer.ModeStandard {
				p.WriteHeading(&w.outBuf, displayPath)
			}
			wroteHeader = true
		}
	}

	for pos < len(data) {
		ls, le, ok := m.FindNextMatchingLine(data, pos)

		// Emit all non-matching lines in data[pos:ls] (or until EOF if !ok)
		nonMatchEnd := len(data)
		if ok {
			nonMatchEnd = ls
		}

		cur := pos
		for cur < nonMatchEnd {
			cle := findLineEnd(data, cur, lt)
			if s.cfg.InvertMatch {
				emitHeader()
				matchedLines++
				totalMatches++
				s.emitMatchingLine(&w.outBuf, displayPath, data, cur, cle, lineNum, int64(cur), nil)
				if s.cfg.MaxCount > 0 && matchedLines >= s.cfg.MaxCount {
					return matchedLines, totalMatches
				}
			} else if s.cfg.Passthru {
				emitHeader()
				s.emitContextLine(&w.outBuf, displayPath, data, cur, cle, lineNum, int64(cur))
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

		// Handle the matching line [ls:le]
		if s.cfg.Passthru && !s.cfg.InvertMatch {
			emitHeader()
			var spans [][2]int
			if needSpans {
				w.spans = m.FindAllLineMatches(data[ls:le], w.spans)
				spans = w.spans
			}
			matchedLines++
			if len(spans) > 0 {
				totalMatches += len(spans)
			} else {
				totalMatches++
			}
			s.emitMatchingLine(&w.outBuf, displayPath, data, ls, le, lineNum, int64(ls), spans)
		}

		lineNum++
		if le < len(data) {
			pos = le + 1
		} else {
			break
		}
	}
	return matchedLines, totalMatches
}

func (s *Searcher) searchMultiline(w *workerState, data []byte, displayPath string, startTime time.Time) bool {
	m := s.cfg.Matcher
	p := &s.cfg.Printer
	lt := m.LineTerm()

	locs := m.FindAllMultiline(data)
	if len(locs) == 0 {
		return true
	}

	w.outBuf.Reset()
	if p.Mode == printer.ModeJSON {
		printer.WriteJSONBegin(&w.outBuf, displayPath)
	} else if p.Mode == printer.ModeStandard {
		p.WriteHeading(&w.outBuf, displayPath)
	}

	lineNum := 1
	lastPos := 0
	matchedLines := 0
	totalMatches := len(locs)

	for _, loc := range locs {
		ms, me := loc[0], loc[1]
		// Expand to full enclosing line(s)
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

		// Emit each line inside the multiline match block
		matchedLines++
		if p.OnlyMatching {
			p.WritePrefix(&w.outBuf, displayPath, lineNum, ms-ls+1, int64(ms), true)
			w.outBuf.Write(data[ms:me])
			w.outBuf.WriteByte('\n')
		} else {
			// Print every line covered by [ls:le] with proper line numbers
			cur := ls
			curLineNum := lineNum
			for cur <= le {
				cle := findLineEnd(data, cur, lt)
				var spans [][2]int
				// Compute overlap of [ms, me] with [cur, cle]
				ovS := max(ms, cur)
				ovE := min(me, cle)
				if ovS < ovE {
					spans = [][2]int{{ovS - cur, ovE - cur}}
				}
				s.emitMatchingLine(&w.outBuf, displayPath, data, cur, cle, curLineNum, int64(cur), spans)
				curLineNum++
				if cle >= le || cle >= len(data) {
					break
				}
				cur = cle + 1
			}
		}

		if s.cfg.MaxCount > 0 && matchedLines >= s.cfg.MaxCount {
			break
		}
	}

	s.foundAny.Store(true)
	s.stats.SearchesWithMatch.Add(1)
	s.stats.MatchedLines.Add(int64(matchedLines))
	s.stats.Matches.Add(int64(totalMatches))
	if p.Mode == printer.ModeJSON {
		printer.WriteJSONEnd(&w.outBuf, displayPath, time.Since(startTime), int64(len(data)), int64(w.outBuf.Len()), int64(matchedLines), int64(totalMatches))
	}
	s.flushOutput(&w.outBuf, p.Mode == printer.ModeStandard)
	return true
}

func (s *Searcher) flushOutput(buf *bytes.Buffer, standardFile bool) {
	if buf.Len() == 0 {
		return
	}
	s.outMu.Lock()
	if standardFile && s.hasPrintedAny {
		if s.cfg.Printer.Heading {
			_, _ = s.cfg.OutWriter.Write([]byte{'\n'})
			s.stats.BytesPrinted.Add(1)
		} else if (s.cfg.BeforeContext > 0 || s.cfg.AfterContext > 0) && !s.cfg.Passthru && !s.cfg.Printer.NoContextSeparator {
			sep := s.cfg.Printer.ContextSeparator + "\n"
			n, _ := io.WriteString(s.cfg.OutWriter, sep)
			s.stats.BytesPrinted.Add(int64(n))
		}
	}
	n, _ := s.cfg.OutWriter.Write(buf.Bytes())
	s.stats.BytesPrinted.Add(int64(n))
	s.hasPrintedAny = true
	if s.cfg.LineBuffered {
		if fl, ok := s.cfg.OutWriter.(interface{ Flush() error }); ok {
			_ = fl.Flush()
		}
	}
	s.outMu.Unlock()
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
