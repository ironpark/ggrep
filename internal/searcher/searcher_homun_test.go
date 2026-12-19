package searcher

import (
	"bytes"
	"testing"

	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/printer"
	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func TestHomunParallelVsSequentialDiff(t *testing.T) {
	// Shrink chunk thresholds so small property-generated buffers exercise multi-chunk stitching.
	origMinSize, origMinChunk := parallelMinSize, parallelMinChunk
	parallelMinSize = 32
	parallelMinChunk = 16
	defer func() {
		parallelMinSize = origMinSize
		parallelMinChunk = origMinChunk
	}()

	patGen := gen.OneOf(
		"needle",
		"foo|bar|baz",
		`[a-z]{3}_[0-9]{2}`,
		`[a-z]{4}\s+[a-z]{4}`,
		"Шерлок",
	)
	tokGen := gen.OneOf(
		"needle", "NEEDLE", "foo", "bar", "baz", "abc_12", "abcd efgh",
		"Шерлок", "hello", "world", " ", "x", "",
	)
	modeGen := gen.OneOf(
		printer.ModeStandard,
		printer.ModeCount,
		printer.ModeCountMatches,
		printer.ModeFilesWithMatches,
		printer.ModeFilesWithoutMatch,
		printer.ModeVimgrep,
	)

	// Pin homun.WithWorkers(1) because this test temporarily adjusts package-level chunk thresholds.
	homun.Check(t, func(t *homun.T) {
		pat := t.Draw("pat", patGen)
		ci := t.Draw("ci", gen.Bool())
		mode := t.Draw("mode", modeGen)
		lineNum := t.Draw("lineNum", gen.Bool())
		col := t.Draw("col", gen.Bool())
		byteOff := t.Draw("byteOff", gen.Bool())
		onlyMatch := t.Draw("onlyMatch", gen.Weighted(gen.Weight(2, gen.Const(true)), gen.Weight(8, gen.Const(false))))
		inv := t.Draw("inv", gen.Weighted(gen.Weight(2, gen.Const(true)), gen.Weight(8, gen.Const(false))))
		workers := t.Draw("workers", gen.IntRange(2, 6))

		nLines := t.Draw("nLines", gen.IntRange(1, 30))
		var buf bytes.Buffer
		for i := range nLines {
			if i > 0 {
				buf.WriteByte('\n')
			}
			nToks := t.Draw("nToks", gen.IntRange(0, 6))
			for range nToks {
				buf.WriteString(t.Draw("tok", tokGen))
			}
		}
		if t.Draw("trailNL", gen.Bool()) {
			buf.WriteByte('\n')
		}
		data := buf.Bytes()

		m, err := matcher.Compile(matcher.Config{
			Patterns:   []string{pat},
			IgnoreCase: ci,
		})
		if err != nil {
			t.Fatalf("Compile(%q): %v", pat, err)
		}

		pCfg := printer.Config{
			Mode:         mode,
			WithFilename: true,
			LineNumber:   lineNum,
			Column:       col,
			ByteOffset:   byteOff,
			OnlyMatching: onlyMatch,
			LineTerm:     '\n',
		}

		var seqOut, parOut bytes.Buffer
		seqS := New(Config{
			Matcher:          m,
			Printer:          pCfg,
			Threads:          1,
			IntraFileThreads: 1,
			InvertMatch:      inv,
			OutWriter:        &seqOut,
		})
		parS := New(Config{
			Matcher:          m,
			Printer:          pCfg,
			Threads:          workers,
			IntraFileThreads: workers,
			InvertMatch:      inv,
			OutWriter:        &parOut,
		})

		seqS.searchBuffer(&seqS.workers[0], data, "test.txt")
		parS.searchBuffer(&parS.workers[0], data, "test.txt")

		if seqS.FoundAny() != parS.FoundAny() {
			t.Fatalf("FoundAny mismatch: seq=%v par=%v (mode=%v pat=%q)", seqS.FoundAny(), parS.FoundAny(), mode, pat)
		}
		if !bytes.Equal(seqOut.Bytes(), parOut.Bytes()) {
			t.Fatalf("output mismatch (mode=%v pat=%q workers=%d):\n--- seq ---\n%s\n--- par ---\n%s",
				mode, pat, workers, seqOut.String(), parOut.String())
		}

		t.Cover("parallel_active", 25, parS.canSearchParallel(data))
		t.Cover("found_match", 25, seqS.FoundAny())
	}, homun.WithChecks(300), homun.WithWorkers(1), homun.WithPropID("searcher_parallel_vs_seq"))
}
