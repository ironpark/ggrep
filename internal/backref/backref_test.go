package backref_test

import (
	"bytes"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"

	"github.com/ironpark/ggrep/internal/backref"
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
