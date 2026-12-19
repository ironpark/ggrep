package searcher

import (
	"bytes"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/printer"
	"github.com/ironpark/ggrep/internal/simdsearch"
)

// Variables rather than constants so tests can force tiny chunks.
var (
	// parallelMinSize is the smallest buffer split across cores. Below it the
	// goroutine fan-out costs more than it saves.
	parallelMinSize = 8 << 20
	// parallelMinChunk bounds how small a chunk may get, so that per-chunk
	// overhead stays negligible next to the scan itself.
	parallelMinChunk = 1 << 20
)

// chunksPerWorker oversplits the buffer so fast and slow regions (and
// performance vs. efficiency cores) even out through work stealing.
const chunksPerWorker = 4

// intraFileWorkers returns how many goroutines may search one buffer.
func (s *Searcher) intraFileWorkers() int {
	n := s.cfg.IntraFileThreads
	if n <= 0 {
		n = runtime.GOMAXPROCS(0)
	}
	return n
}

// canSearchParallel reports whether data may be split into line-aligned chunks that are
// searched independently and stitched back together without changing the output.
func (s *Searcher) canSearchParallel(data []byte) bool {
	if len(data) < parallelMinSize || s.intraFileWorkers() < 2 {
		return false
	}
	if s.cfg.Matcher.IsMultiline() || s.cfg.MaxCount > 0 || s.cfg.StopOnNonMatch {
		return false
	}
	switch s.cfg.Printer.Mode {
	case printer.ModeQuiet, printer.ModeFilesWithMatches, printer.ModeFilesWithoutMatch:
		return true
	case printer.ModeCount, printer.ModeCountMatches:
		return true
	case printer.ModeStandard, printer.ModeVimgrep:
		return !s.cfg.InvertMatch && !s.cfg.Passthru && s.cfg.BeforeContext == 0 && s.cfg.AfterContext == 0
	}
	return false
}

// splitLines cuts data into roughly equal chunks that each end just after a line
// terminator (or at the end of data), so every chunk starts at a line start.
func splitLines(data []byte, lt byte, workers int) [][2]int {
	target := len(data) / (workers * chunksPerWorker)
	if target < parallelMinChunk {
		target = parallelMinChunk
	}
	chunks := make([][2]int, 0, len(data)/target+1)
	start := 0
	for start < len(data) {
		end := start + target
		if end >= len(data) {
			end = len(data)
		} else if idx := simdsearch.IndexByte(data[end:], lt); idx >= 0 {
			end += idx + 1
		} else {
			end = len(data)
		}
		chunks = append(chunks, [2]int{start, end})
		start = end
	}
	return chunks
}

// runChunks calls fn(i) for each chunk index on up to workers goroutines, handing
// out chunks in ascending order. fn returning false stops further chunks from starting.
func runChunks(n, workers int, fn func(i int) bool) {
	if workers > n {
		workers = n
	}
	var next atomic.Int64
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for !stop.Load() {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				if !fn(i) {
					stop.Store(true)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// hasMatchParallel is hasMatch over line-aligned chunks, stopping at the first hit.
func (s *Searcher) hasMatchParallel(data []byte) bool {
	workers := s.intraFileWorkers()
	chunks := splitLines(data, s.cfg.Matcher.LineTerm(), workers)
	var found atomic.Bool
	runChunks(len(chunks), workers, func(i int) bool {
		c := chunks[i]
		if s.hasMatch(data[c[0]:c[1]]) {
			found.Store(true)
			return false
		}
		return true
	})
	return found.Load()
}

// countChunkParallel is countChunk over line-aligned chunks, summed.
func (s *Searcher) countChunkParallel(data []byte) (matchedLines, totalMatches int) {
	workers := s.intraFileWorkers()
	chunks := splitLines(data, s.cfg.Matcher.LineTerm(), workers)
	var ml, tm atomic.Int64
	runChunks(len(chunks), workers, func(i int) bool {
		c := chunks[i]
		a, b := s.countChunk(data[c[0]:c[1]])
		ml.Add(int64(a))
		tm.Add(int64(b))
		return true
	})
	return int(ml.Load()), int(tm.Load())
}

// searchStandardParallel prints the matching lines of data like searchStandardChunk,
// but scans line-aligned chunks on all cores. Each chunk renders into its own buffer
// with absolute line numbers and byte offsets; the buffers are then written in order
// under one output lock, so the result is byte-identical to the sequential path.
func (s *Searcher) searchStandardParallel(data []byte, displayPath string) (matchedLines, totalMatches int) {
	p := &s.cfg.Printer
	lt := s.cfg.Matcher.LineTerm()
	workers := s.intraFileWorkers()
	chunks := splitLines(data, lt, workers)
	needLineNum := p.LineNumber || p.Mode == printer.ModeVimgrep

	// Line number at the start of each chunk: count terminators per chunk in parallel,
	// then prefix-sum. CountByte runs at memory bandwidth, so this costs little next
	// to the search and it pre-faults mapped pages on every core.
	startLines := make([]int, len(chunks))
	if needLineNum {
		counts := make([]int, len(chunks))
		runChunks(len(chunks), workers, func(i int) bool {
			c := chunks[i]
			counts[i] = simdsearch.CountByte(data[c[0]:c[1]], lt)
			return true
		})
		line := 1
		for i := range chunks {
			startLines[i] = line
			line += counts[i]
		}
	}

	type result struct {
		out    bytes.Buffer
		ml, tm int
	}
	results := make([]result, len(chunks))
	runChunks(len(chunks), workers, func(i int) bool {
		c := chunks[i]
		w := workerState{}
		// alreadyMatched=1 suppresses the per-file heading; it is written once below.
		// It does not affect anything else because MaxCount is 0 on this path.
		ml, tm, _, _ := s.searchStandardChunk(&w, data[c[0]:c[1]], displayPath, startLines[i], int64(c[0]), 1)
		results[i].out = w.outBuf
		results[i].ml, results[i].tm = ml, tm
		return true
	})

	parts := make([][]byte, 0, len(chunks)+1)
	var heading bytes.Buffer
	for i := range results {
		matchedLines += results[i].ml
		totalMatches += results[i].tm
	}
	if matchedLines == 0 {
		return 0, 0
	}
	if p.Mode == printer.ModeStandard {
		p.WriteHeading(&heading, displayPath)
		if heading.Len() > 0 {
			parts = append(parts, heading.Bytes())
		}
	}
	for i := range results {
		if results[i].out.Len() > 0 {
			parts = append(parts, results[i].out.Bytes())
		}
	}
	s.flushOutputParts(parts, p.Heading && p.Mode == printer.ModeStandard)
	return matchedLines, totalMatches
}

// flushOutputParts writes parts contiguously under the output lock, like flushOutput.
func (s *Searcher) flushOutputParts(parts [][]byte, prependBlankIfNotFirst bool) {
	if len(parts) == 0 {
		return
	}
	s.outMu.Lock()
	if prependBlankIfNotFirst && s.hasPrintedAny {
		_, _ = s.cfg.OutWriter.Write([]byte{'\n'})
		s.stats.BytesPrinted.Add(1)
	}
	for _, part := range parts {
		n, _ := s.cfg.OutWriter.Write(part)
		s.stats.BytesPrinted.Add(int64(n))
	}
	s.hasPrintedAny = true
	s.outMu.Unlock()
}
