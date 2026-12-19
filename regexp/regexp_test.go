package regexp_test

import (
	"bytes"
	"reflect"
	stdregexp "regexp"
	"strings"
	"testing"

	ggregexp "github.com/ironpark/ggrep/regexp"
)

func assertParity(t *testing.T, expr string, inputs []string, longest bool) {
	t.Helper()
	stdRE, stdErr := stdregexp.Compile(expr)
	ggRE, ggErr := ggregexp.Compile(expr)
	if (stdErr != nil) != (ggErr != nil) {
		t.Fatalf("Compile(%q): stdErr=%v ggErr=%v", expr, stdErr, ggErr)
	}
	if stdErr != nil {
		return
	}
	if longest {
		stdRE.Longest()
		ggRE.Longest()
	}

	if stdRE.String() != ggRE.String() {
		t.Fatalf("String mismatch: %q vs %q", stdRE.String(), ggRE.String())
	}
	if stdRE.NumSubexp() != ggRE.NumSubexp() {
		t.Fatalf("NumSubexp mismatch: %d vs %d", stdRE.NumSubexp(), ggRE.NumSubexp())
	}
	if !reflect.DeepEqual(stdRE.SubexpNames(), ggRE.SubexpNames()) {
		t.Fatalf("SubexpNames mismatch")
	}
	sp, sc := stdRE.LiteralPrefix()
	gp, gc := ggRE.LiteralPrefix()
	if sp != gp || sc != gc {
		t.Fatalf("LiteralPrefix mismatch: (%q,%v) vs (%q,%v)", sp, sc, gp, gc)
	}

	for _, s := range inputs {
		b := []byte(s)

		if stdRE.Match(b) != ggRE.Match(b) {
			t.Fatalf("expr=%q input=%q: Match std=%v gg=%v", expr, s, stdRE.Match(b), ggRE.Match(b))
		}
		if stdRE.MatchString(s) != ggRE.MatchString(s) {
			t.Fatalf("expr=%q input=%q: MatchString mismatch", expr, s)
		}
		if !reflect.DeepEqual(stdRE.FindIndex(b), ggRE.FindIndex(b)) {
			t.Fatalf("expr=%q input=%q: FindIndex std=%v gg=%v", expr, s, stdRE.FindIndex(b), ggRE.FindIndex(b))
		}
		if !reflect.DeepEqual(stdRE.Find(b), ggRE.Find(b)) {
			t.Fatalf("expr=%q input=%q: Find std=%q gg=%q", expr, s, stdRE.Find(b), ggRE.Find(b))
		}
		if stdRE.FindString(s) != ggRE.FindString(s) {
			t.Fatalf("expr=%q input=%q: FindString std=%q gg=%q", expr, s, stdRE.FindString(s), ggRE.FindString(s))
		}
		if !reflect.DeepEqual(stdRE.FindSubmatchIndex(b), ggRE.FindSubmatchIndex(b)) {
			t.Fatalf("expr=%q input=%q: FindSubmatchIndex std=%v gg=%v", expr, s, stdRE.FindSubmatchIndex(b), ggRE.FindSubmatchIndex(b))
		}
		if !reflect.DeepEqual(stdRE.FindStringSubmatch(s), ggRE.FindStringSubmatch(s)) {
			t.Fatalf("expr=%q input=%q: FindStringSubmatch std=%v gg=%v", expr, s, stdRE.FindStringSubmatch(s), ggRE.FindStringSubmatch(s))
		}

		for _, n := range []int{-1, 0, 1, 2, 5} {
			if !reflect.DeepEqual(stdRE.FindAllIndex(b, n), ggRE.FindAllIndex(b, n)) {
				t.Fatalf("expr=%q input=%q n=%d: FindAllIndex std=%v gg=%v", expr, s, n, stdRE.FindAllIndex(b, n), ggRE.FindAllIndex(b, n))
			}
			if !reflect.DeepEqual(stdRE.FindAllString(s, n), ggRE.FindAllString(s, n)) {
				t.Fatalf("expr=%q input=%q n=%d: FindAllString std=%v gg=%v", expr, s, n, stdRE.FindAllString(s, n), ggRE.FindAllString(s, n))
			}
			if !reflect.DeepEqual(stdRE.FindAllSubmatchIndex(b, n), ggRE.FindAllSubmatchIndex(b, n)) {
				t.Fatalf("expr=%q input=%q n=%d: FindAllSubmatchIndex std=%v gg=%v", expr, s, n, stdRE.FindAllSubmatchIndex(b, n), ggRE.FindAllSubmatchIndex(b, n))
			}
			if !reflect.DeepEqual(stdRE.Split(s, n), ggRE.Split(s, n)) {
				t.Fatalf("expr=%q input=%q n=%d: Split std=%#v gg=%#v", expr, s, n, stdRE.Split(s, n), ggRE.Split(s, n))
			}
		}

		for _, repl := range []string{"X", "[$0]", "${1}-ok", "$$"} {
			if stdRE.ReplaceAllString(s, repl) != ggRE.ReplaceAllString(s, repl) {
				t.Fatalf("expr=%q input=%q repl=%q: ReplaceAllString std=%q gg=%q",
					expr, s, repl, stdRE.ReplaceAllString(s, repl), ggRE.ReplaceAllString(s, repl))
			}
			if stdRE.ReplaceAllLiteralString(s, repl) != ggRE.ReplaceAllLiteralString(s, repl) {
				t.Fatalf("expr=%q input=%q repl=%q: ReplaceAllLiteralString std=%q gg=%q",
					expr, s, repl, stdRE.ReplaceAllLiteralString(s, repl), ggRE.ReplaceAllLiteralString(s, repl))
			}
			if !bytes.Equal(stdRE.ReplaceAll(b, []byte(repl)), ggRE.ReplaceAll(b, []byte(repl))) {
				t.Fatalf("expr=%q input=%q repl=%q: ReplaceAll mismatch", expr, s, repl)
			}
		}
	}
}

func TestDropInParityCurated(t *testing.T) {
	inputs := []string{
		"",
		"a",
		"ab",
		"foobar foobaz foo",
		"TODO: fix\nFIXME: now\nHACK: later\n",
		"func main() {}\nfunc Helper_1(x int) {}\n",
		"begin \u017ftart and \u212aelvin end\n",
		"hello\nworld\nfoo\nbar\n",
		"abc12345 def67890 ghi11111",
		"prefix \xff\xfe bad utf8 \x80 suffix",
		"Ελληνικά text here",
		"a,b,,c,",
	}

	patterns := []string{
		`foo`,
		`(?i)hello`,
		`(?i)start`,
		`(?i)` + "\u017ftart",
		`(?i)kelvin`,
		`foo|bar|baz`,
		`a|ab`,
		`ab|a`,
		`foo|foobar|foobaz`,
		`(TODO|FIXME|HACK):\s+`,
		`func\s+([A-Za-z_][A-Za-z0-9_]*)\(`,
		`(?P<word>[a-z]+)(?P<num>[0-9]+)`,
		`[0-9]{4}`,
		`\w{5}\s+\w{5}`,
		`\p{Greek}+`,
		`(?s)hello.*bar`,
		`(?m)^func\s+\w+`,
		`^hello`,
		`suffix$`,
		`\bfoo\b`,
		`a*`,
		`,`,
		``,
		`\x{FFFD}+`,
		`[invalid`,
	}

	for _, pat := range patterns {
		assertParity(t, pat, inputs, false)
		assertParity(t, pat, inputs, true)
	}
}

func TestMarshalCopyPOSIXReader(t *testing.T) {
	re := ggregexp.MustCompile(`(?P<k>\w+)=(?P<v>\d+)`)
	if re.SubexpIndex("v") != 2 {
		t.Fatalf("SubexpIndex(v) = %d, want 2", re.SubexpIndex("v"))
	}
	txt, err := re.MarshalText()
	if err != nil || string(txt) != re.String() {
		t.Fatalf("MarshalText = %q, %v", txt, err)
	}
	var re2 ggregexp.Regexp
	if err := re2.UnmarshalText(txt); err != nil {
		t.Fatalf("UnmarshalText error: %v", err)
	}
	if !re2.MatchString("x=42") {
		t.Fatal("unmarshaled regexp did not match")
	}
	cp := re.Copy()
	cp.Longest()
	if !cp.MatchReader(strings.NewReader("a=123")) {
		t.Fatal("MatchReader failed")
	}
	if idx := cp.FindReaderIndex(strings.NewReader("foo a=123")); !reflect.DeepEqual(idx, []int{4, 9}) {
		t.Fatalf("FindReaderIndex = %v, want [4 9]", idx)
	}
	posix := ggregexp.MustCompilePOSIX(`a|ab`)
	if got := posix.FindString("ab"); got != "ab" {
		t.Fatalf("CompilePOSIX FindString = %q, want %q", got, "ab")
	}
}

// --- Benchmarks: ggrep/regexp vs stdlib regexp ---

func makeBenchBuf() []byte {
	line := []byte("2026-12-19T12:00:00Z INFO server/handler.go:142 request handled cleanly in 1.2ms user=alice\n")
	buf := bytes.Repeat(line, 11000) // ~1 MB
	buf = append(buf, []byte("2026-12-19T12:00:01Z ERROR func HandleFatalCrash(ctx) Sherlock Holmes\n")...)
	return buf
}

func BenchmarkMatch_Literal(b *testing.B) {
	buf := makeBenchBuf()
	pat := `Sherlock Holmes`
	stdRE := stdregexp.MustCompile(pat)
	ggRE := ggregexp.MustCompile(pat)

	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !stdRE.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !ggRE.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
}

func BenchmarkFindIndex_Alternation(b *testing.B) {
	buf := makeBenchBuf()
	pat := `PANIC|FATAL|ERROR|CRASH`
	stdRE := stdregexp.MustCompile(pat)
	ggRE := ggregexp.MustCompile(pat)

	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if stdRE.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if ggRE.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
}

func BenchmarkFindIndex_PrefilterRegex(b *testing.B) {
	buf := makeBenchBuf()
	pat := `func [A-Za-z_]+\(`
	stdRE := stdregexp.MustCompile(pat)
	ggRE := ggregexp.MustCompile(pat)

	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if stdRE.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if ggRE.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
}

func BenchmarkMatch_CaseInsensitiveLiteral(b *testing.B) {
	buf := makeBenchBuf()
	pat := `(?i)Sherlock Holmes`
	stdRE := stdregexp.MustCompile(pat)
	ggRE := ggregexp.MustCompile(pat)

	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !stdRE.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !ggRE.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
}

func BenchmarkFindIndex_InnerLiteral(b *testing.B) {
	buf := makeBenchBuf()
	pat := `[A-Za-z]+ Holmes`
	stdRE := stdregexp.MustCompile(pat)
	ggRE := ggregexp.MustCompile(pat)

	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if stdRE.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if ggRE.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
}

func BenchmarkMatch_LiteralFree_LazyDFA(b *testing.B) {
	buf := makeBenchBuf()
	pat := `[A-Z]{5} [a-z]{4} [A-Za-z]{16}`
	stdRE := stdregexp.MustCompile(pat)
	ggRE := ggregexp.MustCompile(pat)

	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !stdRE.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !ggRE.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
}
