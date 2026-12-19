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
		{"regex prefix", Config{Patterns: []string{`func [A-Za-z_]+\(`}}, "simd-memmem+regex"},
		{"regex inner literal", Config{Patterns: []string{`[a-z]+_handler\(`}}, "simd-memmem+regex"},
		{"regex alt prefix", Config{Patterns: []string{`(TODO|FIXME|HACK):\s+`}}, "simd-teddy+regex"},
		{"regex digit class", Config{Patterns: []string{`[0-9]{4}`}}, "simd-asciiset+regex"},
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
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ok := m.FindNextMatchingLine(buf, 0); ok {
			b.Fatal("unexpected match")
		}
	}
}
