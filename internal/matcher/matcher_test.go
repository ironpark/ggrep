package matcher

import (
	"bytes"
	"strings"
	"testing"
)

func TestStrategies(t *testing.T) {
	tests := []struct {
		name     string
		cfg      Config
		wantStrat string
	}{
		{"single literal", Config{Patterns: []string{"hello"}}, "simd-memmem"},
		{"fixed literal", Config{Patterns: []string{"foo.bar"}, FixedStrings: true}, "simd-memmem"},
		{"alt literals", Config{Patterns: []string{"foo|bar|baz"}}, "simd-teddy"},
		{"multi -e fixed", Config{Patterns: []string{"alpha", "beta", "gamma"}, FixedStrings: true}, "simd-teddy"},
		{"regex prefix", Config{Patterns: []string{`func [A-Za-z_]+\(`}}, "simd-memmem+dfa"},
		{"regex inner literal", Config{Patterns: []string{`[a-z]+_handler\(`}}, "simd-memmem+dfa"},
		{"regex alt prefix", Config{Patterns: []string{`(TODO|FIXME|HACK):\s+`}}, "simd-teddy+dfa"},
		{"regex digit class", Config{Patterns: []string{`[0-9]{4}`}}, "simd-asciiset+dfa"},
		{"regex fallback", Config{Patterns: []string{`.*`}}, "regex"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Compile(tc.cfg)
			if err != nil {
				t.Fatalf("Compile failed: %v", err)
			}
			if got := m.StrategyName(); got != tc.wantStrat {
				t.Fatalf("want strategy %q, got %q", tc.wantStrat, got)
			}
		})
	}
}

func TestSmartCase(t *testing.T) {
	m, err := Compile(Config{Patterns: []string{`hello\s+world`}, SmartCase: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := m.MatchLine([]byte("HELLO   WORLD")); !ok {
		t.Fatal("smart case should match uppercase when pattern is lowercase")
	}

	m2, err := Compile(Config{Patterns: []string{`Hello`}, SmartCase: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := m2.MatchLine([]byte("hello")); ok {
		t.Fatal("smart case should be case-sensitive when pattern has uppercase")
	}

	// \S is an escape, not an uppercase literal -> should stay case-insensitive!
	m3, err := Compile(Config{Patterns: []string{`hello\S+`}, SmartCase: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := m3.MatchLine([]byte("HELLO123")); !ok {
		t.Fatal(`smart case with \S escape should remain case-insensitive`)
	}
}

func TestWordAndLineRegexp(t *testing.T) {
	buf := []byte("foobar\nfoo bar\nbar foo\nfoo\n_foo_\n")

	mw, err := Compile(Config{Patterns: []string{"foo"}, WordRegexp: true})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	pos := 0
	for {
		ls, le, ok := mw.FindNextMatchingLine(buf, pos)
		if !ok {
			break
		}
		got = append(got, string(buf[ls:le]))
		pos = le + 1
	}
	want := []string{"foo bar", "bar foo", "foo"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("-w want %v, got %v", want, got)
	}

	mx, err := Compile(Config{Patterns: []string{"foo"}, LineRegexp: true})
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	pos = 0
	for {
		ls, le, ok := mx.FindNextMatchingLine(buf, pos)
		if !ok {
			break
		}
		got = append(got, string(buf[ls:le]))
		pos = le + 1
	}
	if len(got) != 1 || got[0] != "foo" {
		t.Fatalf("-x want [foo], got %v", got)
	}
}

func TestPrefilterRegexAccuracy(t *testing.T) {
	buf := []byte(strings.Repeat("nothing interesting here at all\n", 500) +
		"func main() {\n" +
		"  // TODO: fix this\n" +
		"  call my_handler(42)\n" +
		"  year 2026\n" +
		"}\n")

	patterns := []struct {
		pat  string
		want string
	}{
		{`func [a-z]+\(\)`, "func main() {"},
		{`[a-z]+_handler\(\d+\)`, "  call my_handler(42)"},
		{`(TODO|FIXME):\s+\w+`, "  // TODO: fix this"},
		{`[0-9]{4}`, "  year 2026"},
	}

	for _, tc := range patterns {
		m, err := Compile(Config{Patterns: []string{tc.pat}})
		if err != nil {
			t.Fatal(err)
		}
		ls, le, ok := m.FindNextMatchingLine(buf, 0)
		if !ok {
			t.Fatalf("pattern %q: expected match", tc.pat)
		}
		if got := string(buf[ls:le]); got != tc.want {
			t.Fatalf("pattern %q: want %q, got %q", tc.pat, tc.want, got)
		}
	}
}

func BenchmarkPrefilterRegex1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog\n"), 24000)
	m, err := Compile(Config{Patterns: []string{`func [A-Za-z_]+\(`}})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if _, _, ok := m.FindNextMatchingLine(buf, 0); ok {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkMatcherStrategies1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog 1234\n"), 22000)
	cases := []struct {
		name string
		cfg  Config
	}{
		{"Literal", Config{Patterns: []string{"NONEXISTENT_NEEDLE"}}},
		{"CaseFold", Config{Patterns: []string{"NonExistent_Needle"}, IgnoreCase: true}},
		{"Teddy", Config{Patterns: []string{"TODO|FIXME|HACK|BUGFIX"}}},
		{"BackrefPrefilter", Config{Patterns: []string{`([a-z]+) === \1`}}},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			m, err := Compile(tc.cfg)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(buf)))
			b.ReportAllocs()
			for b.Loop() {
				if _, _, ok := m.FindNextMatchingLine(buf, 0); ok {
					b.Fatal("unexpected match")
				}
			}
		})
	}
}

func TestUnicodeSpecialFoldKS(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		hay     string
		wantHit bool
	}{
		{
			name:    "long-s pattern matches long-s text",
			cfg:     Config{Patterns: []string{"\u017ftart"}, IgnoreCase: true},
			hay:     "begin \u017ftart end\n",
			wantHit: true,
		},
		{
			name:    "long-s pattern matches ascii start",
			cfg:     Config{Patterns: []string{"\u017ftart"}, IgnoreCase: true},
			hay:     "begin START end\n",
			wantHit: true,
		},
		{
			name:    "ascii start matches long-s text",
			cfg:     Config{Patterns: []string{"start"}, IgnoreCase: true},
			hay:     "begin \u017ftart end\n",
			wantHit: true,
		},
		{
			name:    "kelvin pattern matches kelvin text",
			cfg:     Config{Patterns: []string{"\u212aelvin"}, IgnoreCase: true},
			hay:     "temp 300 \u212aelvin\n",
			wantHit: true,
		},
		{
			name:    "ascii kelvin matches kelvin sign",
			cfg:     Config{Patterns: []string{"kelvin"}, IgnoreCase: true},
			hay:     "temp 300 \u212aelvin\n",
			wantHit: true,
		},
		{
			name:    "fixed-strings -F -i start matches long-s",
			cfg:     Config{Patterns: []string{"start"}, FixedStrings: true, IgnoreCase: true},
			hay:     "begin \u017ftart end\n",
			wantHit: true,
		},
		{
			name:    "fixed-strings -F -i kelvin matches kelvin sign",
			cfg:     Config{Patterns: []string{"kelvin"}, FixedStrings: true, IgnoreCase: true},
			hay:     "temp 300 \u212aelvin\n",
			wantHit: true,
		},
		{
			name:    "single rune -i s matches long-s",
			cfg:     Config{Patterns: []string{"s"}, IgnoreCase: true},
			hay:     "only \u017f here\n",
			wantHit: true,
		},
		{
			name:    "single rune -i k matches kelvin sign",
			cfg:     Config{Patterns: []string{"k"}, IgnoreCase: true},
			hay:     "only \u212a here\n",
			wantHit: true,
		},
		{
			name:    "short ks -i matches long-s and kelvin",
			cfg:     Config{Patterns: []string{"sk"}, IgnoreCase: true},
			hay:     "a \u017f\u212a b\n",
			wantHit: true,
		},
		{
			name:    "alternation -i matches long-s and kelvin",
			cfg:     Config{Patterns: []string{"start|kelvin"}, IgnoreCase: true},
			hay:     "a \u017ftart b\n",
			wantHit: true,
		},
		{
			name:    "regex with k/s prefix matches kelvin",
			cfg:     Config{Patterns: []string{`kelvin\d+`}, IgnoreCase: true},
			hay:     "x \u212aelvin42 y\n",
			wantHit: true,
		},
		{
			name:    "single rune -i s does not match unrelated",
			cfg:     Config{Patterns: []string{"s"}, IgnoreCase: true},
			hay:     "abc def 123\n",
			wantHit: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Compile(tc.cfg)
			if err != nil {
				t.Fatalf("Compile(%+v) error: %v", tc.cfg, err)
			}
			got := m.HasAnyMatch([]byte(tc.hay))
			if got != tc.wantHit {
				t.Fatalf("strategy=%s HasAnyMatch=%v want %v", m.StrategyName(), got, tc.wantHit)
			}
			_, _, foundLine := m.FindNextMatchingLine([]byte(tc.hay), 0)
			if foundLine != tc.wantHit {
				t.Fatalf("strategy=%s FindNextMatchingLine=%v want %v", m.StrategyName(), foundLine, tc.wantHit)
			}
		})
	}
}

func TestReplaceLineCRLF(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	cases := []struct {
		name string
		cfg  Config
		line string
		want string
	}{
		{
			name: "regex end anchor on CRLF line",
			cfg:  Config{Patterns: []string{"$"}, CRLF: true, Replace: strPtr("!")},
			line: "alpha\r",
			want: "alpha!\r",
		},
		{
			name: "regex end anchor on LF line with CRLF enabled",
			cfg:  Config{Patterns: []string{"$"}, CRLF: true, Replace: strPtr("!")},
			line: "alpha",
			want: "alpha!",
		},
		{
			name: "fixed literal replace preserves trailing CR",
			cfg:  Config{Patterns: []string{"world"}, FixedStrings: true, CRLF: true, Replace: strPtr("WORLD")},
			line: "hello world\r",
			want: "hello WORLD\r",
		},
		{
			name: "regex literal replace preserves trailing CR",
			cfg:  Config{Patterns: []string{"world$"}, CRLF: true, Replace: strPtr("WORLD")},
			line: "hello world\r",
			want: "hello WORLD\r",
		},
		{
			name: "fixed literal replace with no match preserves line",
			cfg:  Config{Patterns: []string{"missing"}, FixedStrings: true, CRLF: true, Replace: strPtr("X")},
			line: "hello world\r",
			want: "hello world\r",
		},
		{
			name: "disabled CRLF leaves CR untouched",
			cfg:  Config{Patterns: []string{"$"}, CRLF: false, Replace: strPtr("!")},
			line: "alpha\r",
			want: "alpha\r!",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Compile(tc.cfg)
			if err != nil {
				t.Fatalf("Compile error: %v", err)
			}
			got := string(m.ReplaceLine([]byte(tc.line)))
			if got != tc.want {
				t.Fatalf("ReplaceLine(%q) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

func TestPrefilterDFAAndLookaroundStrategies(t *testing.T) {
	// 1. Common 1-byte literal '-' with \b promotes to lazy-dfa+regex and respects \b strictly.
	mDate, err := Compile(Config{Patterns: []string{`\b[0-9]{4}-[0-9]{2}-[0-9]{2}\b`}})
	if err != nil {
		t.Fatal(err)
	}
	if mDate.StrategyName() != "lazy-dfa+regex" {
		t.Fatalf("date regex strategy = %q, want lazy-dfa+regex", mDate.StrategyName())
	}
	hay := []byte("no match - here\nx2025-01-02y\ndate: 2025-01-02.\nend\n")
	ls, le, ok := mDate.FindNextMatchingLine(hay, 0)
	if !ok || string(hay[ls:le]) != "date: 2025-01-02." {
		t.Fatalf("FindNextMatchingLine(date) = (%q, %v), want 'date: 2025-01-02.'", string(hay[ls:le]), ok)
	}

	// 2. Literal-prefiltered regex uses Lazy DFA verifier (simd-memmem+dfa).
	mLitDFA, err := Compile(Config{Patterns: []string{`[A-Z][a-z]+ Holmes`}})
	if err != nil {
		t.Fatal(err)
	}
	if mLitDFA.StrategyName() != "simd-memmem+dfa" {
		t.Fatalf("lit+dfa strategy = %q, want simd-memmem+dfa", mLitDFA.StrategyName())
	}
	if mLitDFA.HasAnyMatch([]byte("just Holmes without prefix\n")) {
		t.Fatalf("unexpected match on 'just Holmes'")
	}
	if !mLitDFA.HasAnyMatch([]byte("Mr Sherlock Holmes!\n")) {
		t.Fatalf("expected match on 'Mr Sherlock Holmes!'")
	}

	// 3. -w wrapped regexes use Lazy DFA prefilter (either simd-asciiset+dfa+regex or lazy-dfa+regex).
	mWord, err := Compile(Config{Patterns: []string{`[0-9]{4}`}, WordRegexp: true})
	if err != nil {
		t.Fatal(err)
	}
	if mWord.StrategyName() != "simd-asciiset+dfa+regex" {
		t.Fatalf("-w digit regex strategy = %q, want simd-asciiset+dfa+regex", mWord.StrategyName())
	}
	if mWord.HasAnyMatch([]byte("abc1234def\n")) {
		t.Fatalf("unexpected -w match on abc1234def")
	}
	if !mWord.HasAnyMatch([]byte("year 2026!\n")) {
		t.Fatalf("expected -w match on year 2026!")
	}
	mWordAlpha, err := Compile(Config{Patterns: []string{`[a-z]{6}`}, WordRegexp: true})
	if err != nil {
		t.Fatal(err)
	}
	if mWordAlpha.StrategyName() != "lazy-dfa+regex" {
		t.Fatalf("-w alpha regex strategy = %q, want lazy-dfa+regex", mWordAlpha.StrategyName())
	}
	if mWordAlpha.HasAnyMatch([]byte("123abcdef456\n")) {
		t.Fatalf("unexpected -w alpha match")
	}
	if !mWordAlpha.HasAnyMatch([]byte("hello abcdef world\n")) {
		t.Fatalf("expected -w alpha match")
	}

	// 4. Positive lookahead / lookbehind / atomic groups extract SIMD prefilters.
	for _, pat := range []string{
		`[a-z_]+(?=_init\()`,
		`(?<=EXPORT_SYMBOL\()[a-z0-9_]+`,
		`(?>atomic_token)`,
	} {
		m, err := Compile(Config{Patterns: []string{pat}})
		if err != nil {
			t.Fatalf("Compile(%q): %v", pat, err)
		}
		if m.StrategyName() != "simd-memmem+backref" {
			t.Fatalf("Compile(%q) strategy = %q, want simd-memmem+backref", pat, m.StrategyName())
		}
	}
}
