package searcher

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/printer"
)

// genCorpus builds text whose matches land on, before and after chunk boundaries,
// with empty lines, CRLF lines, Unicode and (optionally) no trailing newline.
func genCorpus(seed uint64, lines int, trailingNL bool) []byte {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	words := []string{"Sherlock", "Holmes", "watson", "the", "Шерлок", "Холмс", "a", "", "foo_bar", "PM_RESUME", "λx"}
	var b bytes.Buffer
	for i := range lines {
		n := r.IntN(8)
		for j := range n {
			if j > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(words[r.IntN(len(words))])
		}
		if r.IntN(17) == 0 {
			b.WriteByte('\r')
		}
		if i < lines-1 || trailingNL {
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}

func runSearch(t *testing.T, data []byte, mcfg matcher.Config, pcfg printer.Config, mutate func(*Config), intra int) (string, bool) {
	t.Helper()
	m, err := matcher.Compile(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	pcfg.LineTerm = m.LineTerm()
	pcfg.Colors = printer.DefaultColorSpec()
	var out bytes.Buffer
	cfg := Config{
		Matcher:          m,
		Printer:          pcfg,
		Threads:          1,
		IntraFileThreads: intra,
		Binary:           BinaryText,
		OutWriter:        &out,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	s := New(cfg)
	s.searchBuffer(&s.workers[0], data, "f.txt")
	return out.String(), s.FoundAny()
}

func TestParallelMatchesSequential(t *testing.T) {
	oldSize, oldChunk := parallelMinSize, parallelMinChunk
	parallelMinSize, parallelMinChunk = 1, 64
	t.Cleanup(func() { parallelMinSize, parallelMinChunk = oldSize, oldChunk })

	type tc struct {
		name   string
		mcfg   matcher.Config
		pcfg   printer.Config
		mutate func(*Config)
	}
	pat := func(p ...string) matcher.Config { return matcher.Config{Patterns: p} }
	std := printer.Config{Mode: printer.ModeStandard}
	cases := []tc{
		{"literal", pat("Holmes"), std, nil},
		{"literal-n", pat("Holmes"), printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"literal-nb-col", pat("Holmes"), printer.Config{Mode: printer.ModeStandard, LineNumber: true, ByteOffset: true, Column: true}, nil},
		{"heading", pat("the"), printer.Config{Mode: printer.ModeStandard, LineNumber: true, Heading: true, WithFilename: true}, nil},
		{"filename", pat("the"), printer.Config{Mode: printer.ModeStandard, WithFilename: true}, nil},
		{"color", pat("Holmes|the"), printer.Config{Mode: printer.ModeStandard, LineNumber: true, Color: true}, nil},
		{"only-matching", pat(`[A-Z]\w+`), printer.Config{Mode: printer.ModeStandard, LineNumber: true, OnlyMatching: true}, nil},
		{"vimgrep", pat("Holmes"), printer.Config{Mode: printer.ModeVimgrep, LineNumber: true, Column: true, WithFilename: true}, nil},
		{"casei-unicode", matcher.Config{Patterns: []string{"шерлок холмс"}, IgnoreCase: true}, printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"alternation", pat("Sherlock|watson|Холмс|PM_RESUME"), printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"word", matcher.Config{Patterns: []string{"the"}, WordRegexp: true}, printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"line", matcher.Config{Patterns: []string{"Holmes"}, LineRegexp: true}, printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"anchors", pat(`^the|Holmes\r?$`), printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"empty-lines", pat(`^$`), printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"lazy-dfa", pat(`\w{3}\s+\w{4}`), printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"no-match", pat("zzzqqq"), printer.Config{Mode: printer.ModeStandard, LineNumber: true}, nil},
		{"count", pat("the"), printer.Config{Mode: printer.ModeCount}, nil},
		{"count-matches", pat("the|a"), printer.Config{Mode: printer.ModeCountMatches}, nil},
		{"count-invert", pat("the"), printer.Config{Mode: printer.ModeCount}, func(c *Config) { c.InvertMatch = true }},
		{"files-with-matches", pat("Холмс"), printer.Config{Mode: printer.ModeFilesWithMatches, WithFilename: true}, nil},
		{"files-without-match", pat("zzzqqq"), printer.Config{Mode: printer.ModeFilesWithoutMatch, WithFilename: true}, nil},
		{"quiet", pat("PM_RESUME"), printer.Config{Mode: printer.ModeQuiet}, nil},
		{"quiet-invert", pat("."), printer.Config{Mode: printer.ModeQuiet}, func(c *Config) { c.InvertMatch = true }},
	}

	for seed := uint64(1); seed <= 4; seed++ {
		for _, trailingNL := range []bool{true, false} {
			data := genCorpus(seed, 3000, trailingNL)
			for _, c := range cases {
				t.Run(fmt.Sprintf("%s/seed%d/nl=%v", c.name, seed, trailingNL), func(t *testing.T) {
					seqOut, seqFound := runSearch(t, data, c.mcfg, c.pcfg, c.mutate, 1)
					parOut, parFound := runSearch(t, data, c.mcfg, c.pcfg, c.mutate, 8)
					if seqFound != parFound {
						t.Fatalf("found: sequential=%v parallel=%v", seqFound, parFound)
					}
					if seqOut != parOut {
						t.Fatalf("output differs\nsequential (%d bytes): %q\nparallel (%d bytes): %q",
							len(seqOut), head(seqOut), len(parOut), head(parOut))
					}
				})
			}
		}
	}
}

func head(s string) string {
	if i := strings.IndexByte(s[min(len(s), 400):], '\n'); i >= 0 {
		return s[:min(len(s), 400)+i]
	}
	return s
}

func TestSplitLines(t *testing.T) {
	oldChunk := parallelMinChunk
	parallelMinChunk = 1
	t.Cleanup(func() { parallelMinChunk = oldChunk })

	for _, data := range [][]byte{
		[]byte("a\nbb\nccc\n"),
		[]byte("a\nbb\nccc"),
		[]byte("no newline at all"),
		[]byte("\n\n\n\n"),
		genCorpus(7, 500, false),
	} {
		for workers := 1; workers <= 9; workers++ {
			chunks := splitLines(data, '\n', workers)
			pos := 0
			for _, c := range chunks {
				if c[0] != pos || c[1] <= c[0] {
					t.Fatalf("bad chunk %v at pos %d (workers=%d, data=%q)", c, pos, workers, data)
				}
				if c[1] < len(data) && data[c[1]-1] != '\n' {
					t.Fatalf("chunk %v does not end after a newline", c)
				}
				pos = c[1]
			}
			if pos != len(data) {
				t.Fatalf("chunks cover %d of %d bytes", pos, len(data))
			}
		}
	}
}
