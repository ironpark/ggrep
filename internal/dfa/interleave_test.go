package dfa

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"regexp"
	"regexp/syntax"
	"testing"
)

// genText builds varied lines: ASCII words, Cyrillic, Greek, digits, long and empty
// lines, so window and half boundaries fall in many different places.
func genText(seed uint64, lines int, trailingNL bool) []byte {
	r := rand.New(rand.NewPCG(seed, seed*31+7))
	words := []string{"alpha", "beta", "gamma", "delta", "abcde", "fghij", "12345", "x",
		"приве", "мирры", "αβγδε", "end_anchor", "anchored_start", "foo_bar", "  ", "\t"}
	var b bytes.Buffer
	for i := range lines {
		n := r.IntN(12)
		if r.IntN(50) == 0 {
			n = 200 // long line
		}
		for j := range n {
			if j > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(words[r.IntN(len(words))])
		}
		if i < lines-1 || trailingNL {
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}

// dfaLines collects matching lines the way the matcher does, including its
// regexp fallback when the DFA gives up.
func dfaLines(d *LazyDFA, re *regexp.Regexp, buf []byte) []string {
	var out []string
	pos := 0
	for pos < len(buf) {
		ls, le, ok, fb := d.FindNextMatchingLine(buf, pos)
		if fb {
			for pos < len(buf) {
				le := bytes.IndexByte(buf[pos:], '\n')
				if le < 0 {
					le = len(buf)
				} else {
					le += pos
				}
				if re.Match(buf[pos:le]) {
					out = append(out, string(buf[pos:le]))
				}
				pos = le + 1
			}
			break
		}
		if !ok {
			break
		}
		out = append(out, string(buf[ls:le]))
		pos = le + 1
	}
	return out
}

func wantLines(re *regexp.Regexp, buf []byte) []string {
	var out []string
	for _, line := range bytes.Split(buf, []byte{'\n'}) {
		if re.Match(line) {
			out = append(out, string(line))
		}
	}
	if len(buf) > 0 && buf[len(buf)-1] == '\n' && len(out) > 0 && out[len(out)-1] == "" && !re.Match(nil) {
		out = out[:len(out)-1]
	}
	return out
}

func TestInterleavedMatchesRegexp(t *testing.T) {
	patterns := []string{
		`\w{5}\s+\w{5}\s+\w{5}`,
		`[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}`,
		`^anchored_start`,
		`end_anchor$`,
		`^alpha.*beta$`,
		`\p{Greek}+\s+\p{Cyrillic}+`,
		`(?i)FOO_BAR`,
		`[0-9]{5}\s+[a-z]{5}`,
		`x x x`,
		`(alpha|gamma) (beta|delta) [a-z]{5}`,
	}
	type knobs struct {
		window, minRemaining int
		states               uint32
	}
	settings := []knobs{
		{256 << 10, 16 << 10, defaultMaxStates}, // production
		{512, 64, defaultMaxStates},             // tiny windows: many A/B boundaries
		{97, 1, defaultMaxStates},               // odd sizes, always paired
		{512, 64, 12},                           // constant cache flushes (and fallback)
		{4096, 64, 40},
	}
	oldW, oldM, oldS := pairWindow, pairMinRemaining, maxStates
	t.Cleanup(func() { pairWindow, pairMinRemaining, maxStates = oldW, oldM, oldS })

	for seed := uint64(1); seed <= 3; seed++ {
		for _, trailingNL := range []bool{true, false} {
			buf := genText(seed, 4000, trailingNL)
			for _, k := range settings {
				pairWindow, pairMinRemaining, maxStates = k.window, k.minRemaining, k.states
				for _, pat := range patterns {
					name := fmt.Sprintf("seed%d/nl=%v/w%d/s%d/%s", seed, trailingNL, k.window, k.states, pat)
					t.Run(name, func(t *testing.T) {
						synRE, err := syntax.Parse(pat, syntax.Perl)
						if err != nil {
							t.Fatal(err)
						}
						d, err := Compile(synRE, '\n')
						if err != nil {
							t.Skipf("unsupported by dfa: %v", err)
						}
						re := regexp.MustCompile(pat)
						got, want := dfaLines(d, re, buf), wantLines(re, buf)
						if len(got) != len(want) {
							t.Fatalf("got %d lines, want %d", len(got), len(want))
						}
						for i := range got {
							if got[i] != want[i] {
								t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
							}
						}
					})
				}
			}
		}
	}
}
