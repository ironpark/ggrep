package backref_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"

	"github.com/ironpark/ggrep/internal/backref"
	"github.com/ironpark/ggrep/internal/index"
	"github.com/ironpark/ggrep/internal/matcher"
)

func TestBackrefBasicAndEdgeCases(t *testing.T) {
	cases := []struct {
		pat      string
		flags    syntax.Flags
		input    string
		wantHit  bool
		wantText string
	}{
		// Repeated word
		{`(\w+)\s+\1`, syntax.Perl, "the the quick", true, "the the"},
		{`(\w+)\s+\1`, syntax.Perl, "the quick brown", false, ""},
		// Matching HTML/XML tags
		{`<([a-z]+)>.*?</\1>`, syntax.Perl, "prefix <div>hello</div> suffix", true, "<div>hello</div>"},
		{`<([a-z]+)>.*?</\1>`, syntax.Perl, "<div>hello</span>", false, ""},
		// Multiple capture groups + nested groups
		{`(([a-z])([0-9]))-\1-\3\2`, syntax.Perl, "xx a5-a5-5a yy", true, "a5-a5-5a"},
		{`(([a-z])([0-9]))-\1-\3\2`, syntax.Perl, "xx a5-a5-a5 yy", false, ""},
		// Case-insensitive backref
		{`(?i)([a-z]+)-\1`, syntax.Perl, "Foo-fOO", true, "Foo-fOO"},
		{`([a-z]+)-\1`, syntax.Perl | syntax.FoldCase, "AbC-aBc", true, "AbC-aBc"},
		// Unicode backref (Cyrillic & Korean)
		{`([\p{L}]+) = \1`, syntax.Perl, "привет = привет", true, "привет = привет"},
		{`([\p{L}]+) = \1`, syntax.Perl, "안녕 = 안녕!", true, "안녕 = 안녕"},
		{`(?i)([\p{L}]+) = \1`, syntax.Perl, "Привет = пРиВеТ", true, "Привет = пРиВеТ"},
		// Uncaptured optional group fails backref
		{`(a)?b\1`, syntax.Perl, "b", false, ""},
		{`(a)?b\1`, syntax.Perl, "aba", true, "aba"},
		// Backtracking into group 1 so \1 succeeds
		{`(\w+)\1`, syntax.Perl, "banana", true, "anan"},
		{`^(.+)\1$`, syntax.Perl, "abab", true, "abab"},
		{`^(.+)\1$`, syntax.Perl, "ababa", false, ""},
		// Zero-width repetition must terminate cleanly without infinite loop
		{`(a*)*\1`, syntax.Perl, "aaa", true, "aaa"},
		// \1 inside character class is NOT a backref (HasBackref returns false)
		{`([a-z]+)\1`, syntax.Perl, "xx", true, "xx"},
	}

	for _, tc := range cases {
		re, err := backref.CompileWithFlags(tc.pat, tc.flags)
		if err != nil {
			t.Fatalf("Compile(%q) error: %v", tc.pat, err)
		}
		got := re.Match([]byte(tc.input))
		if got != tc.wantHit {
			t.Fatalf("Match(%q, %q) = %v, want %v", tc.pat, tc.input, got, tc.wantHit)
		}
		loc := re.FindIndex([]byte(tc.input))
		if tc.wantHit {
			if loc == nil {
				t.Fatalf("FindIndex(%q, %q) = nil, want %q", tc.pat, tc.input, tc.wantText)
			}
			if gotText := tc.input[loc[0]:loc[1]]; gotText != tc.wantText {
				t.Fatalf("FindIndex(%q, %q) = %q, want %q", tc.pat, tc.input, gotText, tc.wantText)
			}
		} else if loc != nil {
			t.Fatalf("FindIndex(%q, %q) = %v, want nil", tc.pat, tc.input, loc)
		}
	}
}

func TestBackrefValidationAndEscapes(t *testing.T) {
	if backref.HasBackref(`[a\1b]`) {
		t.Fatal("HasBackref should be false inside character class")
	}
	if backref.HasBackref(`\Q\1\E`) {
		t.Fatal("HasBackref should be false inside \\Q...\\E")
	}
	if backref.HasBackref(`\\1`) {
		t.Fatal("HasBackref should be false for escaped backslash before 1")
	}
	if !backref.HasBackref(`(a)\1`) {
		t.Fatal("HasBackref should be true for (a)\\1")
	}
	if _, err := backref.Compile(`(a)\2`); err == nil {
		t.Fatal("expected error for out-of-range backreference \\2")
	}
}

func TestBackrefFindAllReplaceAndConcurrency(t *testing.T) {
	re, err := backref.Compile(`\b([a-z]+) \1\b`)
	if err != nil {
		t.Fatal(err)
	}
	in := []byte("go go fast fast and clean clean")
	locs := re.FindAllIndex(in, -1)
	if len(locs) != 3 {
		t.Fatalf("FindAllIndex len = %d, want 3 (%v)", len(locs), locs)
	}
	replaced := re.ReplaceAll(in, []byte("[$1]"))
	want := "[go] [fast] and [clean]"
	if string(replaced) != want {
		t.Fatalf("ReplaceAll = %q, want %q", string(replaced), want)
	}

	// Concurrent reuse across goroutines (race-checked)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				if !re.Match(in) {
					t.Errorf("concurrent Match failed")
				}
				if got := string(re.ReplaceAll(in, []byte("$1"))); got != "go fast and clean" {
					t.Errorf("concurrent ReplaceAll = %q", got)
				}
			}
		}()
	}
	wg.Wait()
}

func TestMatcherBackrefWithSIMDPrefilter(t *testing.T) {
	repl := "$1"
	m, err := matcher.Compile(matcher.Config{
		Patterns: []string{`([a-z]+) === \1`},
		Replace:  &repl,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.StrategyName(), "simd-memmem+backref") {
		t.Fatalf("expected simd-memmem+backref strategy, got %q", m.StrategyName())
	}

	buf := []byte("foo === bar\nhello === hello\nxyz === abc\n")
	if !m.HasAnyMatch(buf) {
		t.Fatal("expected match in buf")
	}
	start, end, ok := m.FindNextMatchingLine(buf, 0)
	if !ok || string(buf[start:end]) != "hello === hello" {
		t.Fatalf("FindNextMatchingLine = %q (ok=%v), want %q", string(buf[start:end]), ok, "hello === hello")
	}
	if got := string(m.ReplaceLine(buf[start:end])); got != "hello" {
		t.Fatalf("ReplaceLine = %q, want %q", got, "hello")
	}
}

// Differential PBT: for non-backref patterns, backref.Regexp must match Go stdlib regexp identically!
func TestHomunBackrefVsStdlibParity(t *testing.T) {
	pats := gen.OneOf(
		`foo|bar`,
		`[a-z]+[0-9]+`,
		`(?i)hello`,
		`^ab+c$`,
		`\b[a-z]{2,4}\b`,
		`a.*?b`,
		`(foo|bar)+[0-9]?`,
		`\w+\s+\w+`,
	)
	tokens := gen.SliceOf(gen.OneOf("a", "b", "c", "1", "2", " ", "\n", "foo", "bar", "HeLLo"), 0, 12)

	homun.Check(t, func(t *homun.T) {
		pat := t.Draw("pat", pats)
		text := []byte(strings.Join(t.Draw("tokens", tokens), ""))

		std := regexp.MustCompile("(?m)" + pat)
		br, err := backref.CompileWithFlags(pat, syntax.Perl&^syntax.OneLine)
		if err != nil {
			t.Fatalf("backref compile %q: %v", pat, err)
		}

		wantMatch := std.Match(text)
		gotMatch := br.Match(text)
		if gotMatch != wantMatch {
			t.Fatalf("Match(%q, %q): got %v want %v", pat, string(text), gotMatch, wantMatch)
		}

		wantLoc := std.FindIndex(text)
		gotLoc := br.FindIndex(text)
		if !bytes.Equal(fmtInts(gotLoc), fmtInts(wantLoc)) {
			t.Fatalf("FindIndex(%q, %q): got %v want %v", pat, string(text), gotLoc, wantLoc)
		}

		wantAll := std.FindAllIndex(text, -1)
		gotAll := br.FindAllIndex(text, -1)
		if len(gotAll) != len(wantAll) {
			t.Fatalf("FindAllIndex(%q, %q): got %v want %v", pat, string(text), gotAll, wantAll)
		}
		for i := range wantAll {
			if gotAll[i][0] != wantAll[i][0] || gotAll[i][1] != wantAll[i][1] {
				t.Fatalf("FindAllIndex[%d](%q, %q): got %v want %v", i, pat, string(text), gotAll, wantAll)
			}
		}
	}, homun.WithChecks(300), homun.WithPropID("backref_vs_stdlib_parity"))
}

func fmtInts(v []int) []byte {
	if len(v) == 0 {
		return nil
	}
	var b bytes.Buffer
	for _, x := range v {
		b.WriteByte(byte(x))
		b.WriteByte(',')
	}
	return b.Bytes()
}

func TestBackrefSentinelCollisionAndReDoSGuard(t *testing.T) {
	// Pattern literally contains U+10F001 (first default Plane-16 sentinel) alongside \1:
	// rewriteBackrefs must automatically pick a non-colliding sentinel block.
	pat := "(\U0010F001[a-z]+)-\\1"
	re, err := backref.Compile(pat)
	if err != nil {
		t.Fatalf("Compile with literal PUA rune failed: %v", err)
	}
	hit := "\U0010F001abc-\U0010F001abc"
	miss := "\U0010F001abc-\U0010F001xyz"
	if !re.Match([]byte(hit)) {
		t.Fatalf("expected match on %q", hit)
	}
	if re.Match([]byte(miss)) {
		t.Fatalf("expected non-match on %q", miss)
	}

	// Catastrophic backtracking pattern must terminate quickly via step budget without hanging.
	redos, err := backref.Compile(`(a+)+b\1`)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_ = redos.Match([]byte(strings.Repeat("a", 40) + "c"))
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("ReDoS guard took too long: %v", d)
	}
}

func TestBackrefNamedCapturesWordLineAndMultiline(t *testing.T) {
	// Named capture expansion ${tag}
	re, err := backref.Compile(`<(?P<tag>[a-z]+)>([^<]*)</\1>`)
	if err != nil {
		t.Fatal(err)
	}
	got := string(re.ReplaceAll([]byte("<b>hi</b> <i>there</i>"), []byte("${tag}=$2")))
	if got != "b=hi i=there" {
		t.Fatalf("named expand = %q, want %q", got, "b=hi i=there")
	}

	// WordRegexp (-w) and LineRegexp (-x) through internal/matcher
	mw, err := matcher.Compile(matcher.Config{
		Patterns:   []string{`([a-z]+)\1`},
		WordRegexp: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if mw.HasAnyMatch([]byte("xababy")) {
		t.Fatal("word-regexp backref should not match inside xababy")
	}
	if !mw.HasAnyMatch([]byte("hello abab world")) {
		t.Fatal("word-regexp backref should match whole word abab")
	}

	mx, err := matcher.Compile(matcher.Config{
		Patterns:   []string{`([a-z]+):\1`},
		LineRegexp: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if mx.HasAnyMatch([]byte("prefix foo:foo")) {
		t.Fatal("line-regexp backref should not match partial line")
	}
	if !mx.HasAnyMatch([]byte("foo:foo")) {
		t.Fatal("line-regexp backref should match full line")
	}

	// Multiline (-U) backref matching across newline
	mu, err := matcher.Compile(matcher.Config{
		Patterns:  []string{`([a-z]+)\n\1`},
		Multiline: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !mu.HasAnyMatch([]byte("alpha\nbeta\nbeta\ngamma\n")) {
		t.Fatal("multiline backref should match repeated lines")
	}
	if mu.HasAnyMatch([]byte("alpha\nbeta\ngamma\n")) {
		t.Fatal("multiline backref should not match distinct lines")
	}
}

func TestBackrefTrigramIndexPruningParity(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cacheDir := t.TempDir()

	files := map[string]string{
		"match.txt":   "alpha === alpha\n",
		"nomatch.txt": "alpha === beta\n",
		"other.txt":   "completely unrelated content\n",
	}
	past := time.Now().Add(-5 * time.Second)
	for name, body := range files {
		p := filepath.Join(repo, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, past, past)
	}

	idx, err := index.Open(ctx, index.OpenConfig{
		Root:         repo,
		CacheDir:     cacheDir,
		ForceRebuild: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	m, err := matcher.Compile(matcher.Config{Patterns: []string{`([a-z]+) === \1`}})
	if err != nil {
		t.Fatal(err)
	}
	q := index.CompileMatcherQuery(m)
	cands, pruned, err := idx.Candidates(ctx, q, index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !pruned {
		t.Fatal("expected trigram index to prune using literal ' === ' from WildcardAST")
	}
	if slices.Contains(cands, "other.txt") {
		t.Fatalf("expected other.txt pruned by trigram index, got %v", cands)
	}
	if !slices.Contains(cands, "match.txt") {
		t.Fatalf("match.txt must be in candidates (zero false negatives), got %v", cands)
	}
}

func TestBackrefMultiPatternGroupOffsets(t *testing.T) {
	// Each -e pattern uses its own \1 / \2 capture indices without colliding across branches.
	m, err := matcher.Compile(matcher.Config{
		Patterns: []string{
			`([a-z]+):([0-9]+):\2`,
			`([A-Z]+)===\1`,
		},
	})
	if err != nil {
		t.Fatalf("multi-pattern backref compile failed: %v", err)
	}

	if !m.HasAnyMatch([]byte("key:42:42\n")) {
		t.Fatal("expected branch 1 match on key:42:42")
	}
	if m.HasAnyMatch([]byte("key:42:99\n")) {
		t.Fatal("expected branch 1 non-match on key:42:99")
	}
	if !m.HasAnyMatch([]byte("FOO===FOO\n")) {
		t.Fatal("expected branch 2 match on FOO===FOO")
	}
	if m.HasAnyMatch([]byte("FOO===BAR\n")) {
		t.Fatal("expected branch 2 non-match on FOO===BAR")
	}
}

func TestLookaroundAtomicAndNamedBackref(t *testing.T) {
	cases := []struct {
		pat      string
		input    string
		wantHit  bool
		wantText string
	}{
		// Positive & negative lookahead
		{`foo(?=bar)`, "foobar", true, "foo"},
		{`foo(?=bar)`, "foobaz", false, ""},
		{`foo(?!bar)`, "foobaz", true, "foo"},
		{`foo(?!bar)`, "foobar", false, ""},
		// Positive & negative lookbehind (fixed & variable length!)
		{`(?<=foo)bar`, "foobar", true, "bar"},
		{`(?<=foo)bar`, "bazbar", false, ""},
		{`(?<=foo|hello)bar`, "hellobar", true, "bar"},
		{`(?<!foo)bar`, "bazbar", true, "bar"},
		{`(?<!foo)bar`, "foobar", false, ""},
		// Multi-lookahead password validation
		{`^(?=.*[a-z])(?=.*[A-Z])(?=.*[0-9]).{6,}$`, "Abc123", true, "Abc123"},
		{`^(?=.*[a-z])(?=.*[A-Z])(?=.*[0-9]).{6,}$`, "abcdef", false, ""},
		// Capture inside positive lookahead referenced by \2
		{`(a)(?=(b))\2`, "ab", true, "ab"},
		{`(a)(?=(b))\2`, "ac", false, ""},
		// Atomic group prevents backtracking into a+
		{`(?>a+)a`, "aaa", false, ""},
		{`(?>a+)b`, "aaab", true, "aaab"},
		// Named backreferences \k<name> and (?P=name)
		{`(?P<tag>[a-z]+)=\k<tag>`, "key=key", true, "key=key"},
		{`(?P<tag>[a-z]+)=\k<tag>`, "key=val", false, ""},
		{`(?P<w>[a-z]+)-(?P=w)`, "go-go", true, "go-go"},
		// Repeated capture group (Simplify duplicates OpCapture)
		{`(a|b){2}\1`, "abb", true, "abb"},
		{`(a|b){2}\1`, "aba", false, ""},
		// Fixed-length lookbehind with alternation & quantifiers + Unicode fold-width safety (k / U+212A Kelvin)
		{`(?<=foo|bar)123`, "xxbar123yy", true, "123"},
		{`(?<=[0-9]{4}-)[a-z]+`, "2026-ggrep", true, "ggrep"},
		{`(?i)(?<=k)ey`, "\u212aey", true, "ey"},
	}
	for _, tc := range cases {
		re, err := backref.Compile(tc.pat)
		if err != nil {
			t.Fatalf("Compile(%q) error: %v", tc.pat, err)
		}
		loc := re.FindIndex([]byte(tc.input))
		if tc.wantHit {
			if loc == nil {
				t.Fatalf("FindIndex(%q, %q) = nil, want %q", tc.pat, tc.input, tc.wantText)
			}
			if got := tc.input[loc[0]:loc[1]]; got != tc.wantText {
				t.Fatalf("FindIndex(%q, %q) = %q, want %q", tc.pat, tc.input, got, tc.wantText)
			}
		} else if loc != nil {
			t.Fatalf("FindIndex(%q, %q) = %q, want nil", tc.pat, tc.input, tc.input[loc[0]:loc[1]])
		}
	}

	// Verify SIMD Memmem prefilter attaches to lookaround pattern with required literal
	m, err := matcher.Compile(matcher.Config{Patterns: []string{`needle(?=123)`}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.StrategyName(), "simd-memmem+backref") {
		t.Fatalf("expected simd-memmem+backref for lookahead with literal, got %q", m.StrategyName())
	}
	if !m.HasAnyMatch([]byte("xx needle123 yy\n")) || m.HasAnyMatch([]byte("xx needle999 yy\n")) {
		t.Fatal("lookahead matcher prefilter mismatch")
	}
}

// Reference oracle PBT: verify backref.Regexp + SIMD-prefiltered matcher against an
// independent pure-Go oracle for repeated words, paired tags, and nested captures.
func TestHomunBackrefOracleAndSIMDPrefilterParity(t *testing.T) {
	wordGen := gen.OneOf("a", "ab", "foo", "Bar", "BAZ", "x1", "안", "пр")
	sepGen := gen.OneOf(" ", " === ", "-", ":")

	homun.Check(t, func(t *homun.T) {
		ci := t.Draw("ci", gen.Bool())
		nLines := t.Draw("nLines", gen.IntRange(1, 8))
		var lines []string
		for range nLines {
			w1 := t.Draw("w1", wordGen)
			sep := t.Draw("sep", sepGen)
			w2 := t.Draw("w2", wordGen)
			lines = append(lines, w1+sep+w2)
		}
		buf := []byte(strings.Join(lines, "\n") + "\n")

		// Pattern with a required literal " === " so matcher uses simd-memmem+backref
		pat := `^([^\s=]+) === \1$`
		flags := syntax.Perl &^ syntax.OneLine
		if ci {
			flags |= syntax.FoldCase
		}
		raw, err := backref.CompileWithFlags(pat, flags)
		if err != nil {
			t.Fatal(err)
		}
		m, err := matcher.Compile(matcher.Config{
			Patterns:   []string{pat},
			IgnoreCase: ci,
		})
		if err != nil {
			t.Fatal(err)
		}

		// Independent oracle: check each line directly
		var wantLines []string
		for _, line := range lines {
			lhs, rhs, ok := strings.Cut(line, " === ")
			if !ok || lhs == "" {
				continue
			}
			eq := lhs == rhs
			if ci {
				eq = strings.EqualFold(lhs, rhs)
			}
			if eq {
				wantLines = append(wantLines, line)
			}
		}

		// Compare raw backref VM line-by-line against oracle
		var rawLines []string
		for _, line := range lines {
			if raw.Match([]byte(line)) {
				rawLines = append(rawLines, line)
			}
		}
		if !slices.Equal(rawLines, wantLines) {
			t.Fatalf("raw backref mismatch (ci=%v):\nlines=%q\ngot=%q\nwant=%q", ci, lines, rawLines, wantLines)
		}

		// Compare SIMD-prefiltered matcher against oracle
		var gotLines []string
		off := 0
		for off < len(buf) {
			s, e, found := m.FindNextMatchingLine(buf, off)
			if !found {
				break
			}
			gotLines = append(gotLines, string(buf[s:e]))
			off = e + 1
		}
		if !slices.Equal(gotLines, wantLines) {
			t.Fatalf("SIMD+backref matcher mismatch (strat=%s, ci=%v):\nlines=%q\ngot=%q\nwant=%q",
				m.StrategyName(), ci, lines, gotLines, wantLines)
		}

		t.Classify("has_match", len(wantLines) > 0)
		t.Classify("no_match", len(wantLines) == 0)
	}, homun.WithChecks(300), homun.WithPropID("backref_oracle_and_simd_prefilter_parity"))
}

func BenchmarkLookbehind(b *testing.B) {
	// 512-byte line with a lookbehind target near the end.
	buf := append(bytes.Repeat([]byte("alpha beta gamma delta 0123456789 "), 15), []byte("prefix_12345")...)
	b.Run("FixedLength_O1_Match", func(b *testing.B) {
		re, err := backref.Compile(`(?<=prefix_)[0-9]+`)
		if err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(len(buf)))
		b.ReportAllocs()
		for b.Loop() {
			if !re.Match(buf) {
				b.Fatal("expected match")
			}
		}
	})
	b.Run("FixedLength_O1_FindIndex", func(b *testing.B) {
		re, err := backref.Compile(`(?<=prefix_)[0-9]+`)
		if err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(len(buf)))
		b.ReportAllocs()
		for b.Loop() {
			if re.FindIndex(buf) == nil {
				b.Fatal("expected match")
			}
		}
	})
	b.Run("VariableLength_FindIndex", func(b *testing.B) {
		re, err := backref.Compile(`(?<=prefi[a-z]+_)[0-9]+`)
		if err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(len(buf)))
		b.ReportAllocs()
		for b.Loop() {
			if re.FindIndex(buf) == nil {
				b.Fatal("expected match")
			}
		}
	})
	b.Run("Backref_Match", func(b *testing.B) {
		re, err := backref.Compile(`([a-z]+)_\1`)
		if err != nil {
			b.Fatal(err)
		}
		line := append(bytes.Repeat([]byte("alpha beta gamma "), 15), []byte("tok_tok")...)
		b.SetBytes(int64(len(line)))
		b.ReportAllocs()
		for b.Loop() {
			if !re.Match(line) {
				b.Fatal("expected match")
			}
		}
	})
}

func TestLookaroundFastPathsAndWildcardAST(t *testing.T) {
	// 1. Overlapping leadLookbehind literal: (?<=aa)a on "aaaa" matches index 2 and 3.
	reOverlap, err := backref.Compile(`(?<=aa)a`)
	if err != nil {
		t.Fatal(err)
	}
	gotAll := reOverlap.FindAllIndex([]byte("aaaa"), -1)
	if len(gotAll) != 2 || gotAll[0][0] != 2 || gotAll[0][1] != 3 || gotAll[1][0] != 3 || gotAll[1][1] != 4 {
		t.Fatalf("(?<=aa)a FindAllIndex = %v, want [[2 3] [3 4]]", gotAll)
	}

	// 2. Zero-width match at end of input after leadLookbehind: (?<=foo)$ on "xxfoo".
	reEnd, err := backref.Compile(`(?<=foo)$`)
	if err != nil {
		t.Fatal(err)
	}
	if idx := reEnd.FindIndex([]byte("xxfoo")); idx == nil || idx[0] != 5 || idx[1] != 5 {
		t.Fatalf("(?<=foo)$ on xxfoo = %v, want [5 5]", idx)
	}

	// 3. Lead lookbehind across non-ASCII prefix: (?<=EXPORT_SYMBOL\()[a-z0-9_]+
	reUTF8, err := backref.Compile(`(?<=EXPORT_SYMBOL\()[a-z0-9_]+`)
	if err != nil {
		t.Fatal(err)
	}
	in := []byte("/* 한국어 주석 */ EXPORT_SYMBOL(init_task);")
	idx := reUTF8.FindIndex(in)
	if idx == nil || string(in[idx[0]:idx[1]]) != "init_task" {
		t.Fatalf("EXPORT_SYMBOL lookbehind after UTF-8 = %v", idx)
	}

	// 4. Case-folded 'k' / 's' must still match Unicode Kelvin (U+212A) and Long S (U+017F).
	reKelvin, err := backref.Compile(`(?i)k(?=x)`)
	if err != nil {
		t.Fatal(err)
	}
	if !reKelvin.Match([]byte("\u212Ax")) {
		t.Fatalf("(?i)k(?=x) failed to match Kelvin sign U+212A")
	}
	reLongS, err := backref.Compile(`(?i)s(?=x)`)
	if err != nil {
		t.Fatal(err)
	}
	if !reLongS.Match([]byte("\u017Fx")) {
		t.Fatalf("(?i)s(?=x) failed to match Long S U+017F")
	}

	// 5. Overlapping positive lookahead: (?=foo)fo matches "foo" even though WildcardAST has .* guards.
	reOverlapLA, err := backref.Compile(`(?=foo)fo`)
	if err != nil {
		t.Fatal(err)
	}
	if idx := reOverlapLA.FindIndex([]byte("xxfoo")); idx == nil || string("xxfoo"[idx[0]:idx[1]]) != "fo" {
		t.Fatalf("(?=foo)fo = %v, want fo", idx)
	}

	// 6. Optional lookaround inside OpStar: ((?=foo)a)*b must still match "b" without "foo".
	reOptLA, err := backref.Compile(`((?=foo)a)*b`)
	if err != nil {
		t.Fatal(err)
	}
	if !reOptLA.Match([]byte("zzb")) {
		t.Fatalf("((?=foo)a)*b failed to match zzb")
	}
}
