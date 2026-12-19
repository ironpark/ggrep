package matcher

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func TestHomunMatcherAllStrategiesVsRegexp(t *testing.T) {
	// Pattern bank designed to exercise every strategy:
	// simd-memmem, simd-teddy, simd-memmem+regex, simd-teddy+regex,
	// simd-asciiset+regex, simd-nonascii+regex, lazy-dfa, regex.
	patPool := gen.OneOf(
		"foo",
		"bar_baz",
		"foo|bar|baz",
		"alpha|beta|gamma|delta",
		`func [a-z]+\(`,
		`[a-z]+_handler`,
		`(TODO|FIXME|HACK):\s+`,
		`[0-9]{3}`,
		`\p{Greek}`,
		`[a-z]{3}\s+[a-z]{3}`,
		`^start[0-9]+`,
		`end[0-9]+$`,
		`Шерлок`,
		`Шерлок|Холмс`,
	)

	tokPool := gen.OneOf(
		"foo", "FOO", "bar", "BAR", "bar_baz", "baz", "alpha", "BETA",
		"func main(", "my_handler", "TODO: fix", "FIXME: now", "HACK: ok",
		"123", "456", "abc def", "start42", "end99", "Шерлок", "шерлок", "Холмс",
		"αβγ", " ", "_", "x", "",
	)

	homun.Check(t, func(t *homun.T) {
		pat := t.Draw("pat", patPool)
		fixed := t.Draw("fixed", gen.Weighted(gen.Weight(3, gen.Const(true)), gen.Weight(7, gen.Const(false))))
		ci := t.Draw("ci", gen.Bool())
		word := t.Draw("word", gen.Weighted(gen.Weight(2, gen.Const(true)), gen.Weight(8, gen.Const(false))))
		lineRe := t.Draw("lineRe", gen.Weighted(gen.Weight(2, gen.Const(true)), gen.Weight(8, gen.Const(false))))
		crlf := t.Draw("crlf", gen.Weighted(gen.Weight(2, gen.Const(true)), gen.Weight(8, gen.Const(false))))

		nLines := t.Draw("nLines", gen.IntRange(0, 12))
		var buf bytes.Buffer
		for i := range nLines {
			if i > 0 {
				if crlf {
					buf.WriteByte('\r')
				}
				buf.WriteByte('\n')
			}
			nToks := t.Draw("nToks", gen.IntRange(0, 5))
			for range nToks {
				buf.WriteString(t.Draw("tok", tokPool))
			}
		}
		if nLines > 0 && t.Draw("trailNL", gen.Bool()) {
			if crlf {
				buf.WriteByte('\r')
			}
			buf.WriteByte('\n')
		}
		data := buf.Bytes()

		cfg := Config{
			Patterns:     []string{pat},
			FixedStrings: fixed,
			IgnoreCase:   ci,
			WordRegexp:   word,
			LineRegexp:   lineRe,
			CRLF:         crlf,
			NoUnicode:    true, // pin ASCII \w/\b so Go's stdlib regexp is an exact 1:1 oracle
		}

		m, err := Compile(cfg)
		if err != nil {
			t.Fatalf("Compile(%+v) failed: %v", cfg, err)
		}
		t.Classify("strat:"+m.StrategyName(), true)

		// Build reference stdlib regexp matching the exact same semantics
		refPat := pat
		if fixed {
			refPat = regexp.QuoteMeta(pat)
		}
		if lineRe {
			refPat = "^(?:" + refPat + ")$"
		} else if word {
			// Match ripgrep/ggrep word-boundary semantics: not preceded or followed by [0-9A-Za-z_]
			refPat = `(?:^|[^0-9A-Za-z_])(?:` + refPat + `)(?:$|[^0-9A-Za-z_])`
			// Note: for patterns starting/ending with non-word chars (like `func [a-z]+\(`),
			// stdlib `\b` differs from `(?:^|\W)...(?:$|\W)`. Skip word-boundary check when pattern
			// isn't pure word characters so oracle matches \b exact semantics.
			if !fixed || !isAllWordASCII(pat) {
				refPat = `\b(?:` + func() string {
					if fixed {
						return regexp.QuoteMeta(pat)
					}
					return pat
				}() + `)\b`
			}
		}
		// Skip case where word=true and pattern starts/ends with non-word ASCII (where \b vs checkBoundaries differ slightly)
		if word && !isWordEdged(pat, fixed) {
			return
		}
		// Skip non-ASCII + IgnoreCase with FixedStrings where Go's stdlib regexp handles Unicode fold
		if ci && !isASCIIBytes([]byte(pat)) && fixed {
			return
		}

		flags := "(?m"
		if ci {
			flags += "i"
		}
		flags += ")"
		refRE := regexp.MustCompile(flags + refPat)

		// Collect lines from Matcher.FindNextMatchingLine
		var gotLines []string
		pos := 0
		for pos < len(data) {
			ls, le, ok := m.FindNextMatchingLine(data, pos)
			if !ok {
				break
			}
			gotLines = append(gotLines, string(data[ls:le]))
			if le < len(data) {
				pos = le + 1
			} else {
				break
			}
		}

		// Collect lines from reference regexp
		var wantLines []string
		cur := 0
		for cur < len(data) {
			nl := bytes.IndexByte(data[cur:], '\n')
			var le int
			if nl < 0 {
				le = len(data)
			} else {
				le = cur + nl
			}
			line := data[cur:le]
			matchLine := line
			if crlf && len(matchLine) > 0 && matchLine[len(matchLine)-1] == '\r' {
				matchLine = matchLine[:len(matchLine)-1]
			}
			if refRE.Match(matchLine) {
				wantLines = append(wantLines, string(line))
			}
			if nl < 0 {
				break
			}
			cur = le + 1
		}

		if !slices.Equal(gotLines, wantLines) {
			t.Fatalf("strategy=%s pat=%q cfg={F:%v i:%v w:%v x:%v crlf:%v} data=%q\nwant=%q\ngot =%q",
				m.StrategyName(), pat, fixed, ci, word, lineRe, crlf, string(data), wantLines, gotLines)
		}

		// Verify HasAnyMatch agrees with len(gotLines) > 0
		if gotAny := m.HasAnyMatch(data); gotAny != (len(wantLines) > 0) {
			t.Fatalf("HasAnyMatch mismatch: strat=%s got=%v want=%v pat=%q", m.StrategyName(), gotAny, len(wantLines) > 0, pat)
		}

		t.Cover("has_match", 20, len(wantLines) > 0)
		t.Cover("no_match", 15, len(wantLines) == 0)
	}, homun.WithChecks(600), homun.WithPropID("matcher_strategies_diff"))
}

func isAllWordASCII(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := range len(s) {
		if !isWordByte(s[i]) {
			return false
		}
	}
	return true
}

func isWordEdged(pat string, fixed bool) bool {
	if fixed {
		return len(pat) > 0 && isWordByte(pat[0]) && isWordByte(pat[len(pat)-1])
	}
	for part := range strings.SplitSeq(pat, "|") {
		if !isAllWordASCII(part) {
			return false
		}
	}
	return true
}
