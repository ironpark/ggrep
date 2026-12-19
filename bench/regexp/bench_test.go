package regexp_bench

import (
	"bytes"
	"reflect"
	stdregexp "regexp"
	"testing"

	"github.com/coregx/coregex"
	"github.com/dlclark/regexp2"
	grafanaregexp "github.com/grafana/regexp"
	ggregexp "github.com/ironpark/ggrep/regexp"
	gore2 "github.com/wasilibs/go-re2"
)

func makeLog1MB() []byte {
	line := []byte("2026-12-19T12:00:00Z INFO server/handler.go:142 request handled cleanly in 1.2ms user=alice\n")
	buf := bytes.Repeat(line, 11000) // ~1.01 MB
	buf = append(buf, []byte("2026-12-19T12:00:01Z ERROR func HandleFatalCrash(ctx) Sherlock Holmes alpha bravo charl delta 99.9ms user=bob\n")...)
	return buf
}

func makeLog100KB() []byte {
	line := []byte("2026-12-19T12:00:00Z INFO server/handler.go:142 request handled cleanly in 1.2ms user=alice\n")
	return bytes.Repeat(line, 1100) // ~101 KB
}

func TestAllLibrariesParity(t *testing.T) {
	buf := makeLog1MB()
	pats := []string{
		`Sherlock Holmes`,
		`(?i)Sherlock Holmes`,
		`PANIC|FATAL|ERROR|CRASH`,
		`func [A-Za-z_]+\(`,
		`[A-Za-z]+ Holmes`,
		`[A-Z]{5} [a-z]{4} [A-Za-z]{16}`,
		`\w{5}\s+\w{5}\s+\w{5}\s+\w{5}`,
		`ERROR func ([A-Za-z_]+)\(([^)]+)\)`,
	}
	for _, pat := range pats {
		std := stdregexp.MustCompile(pat)
		gg := ggregexp.MustCompile(pat)
		cg := coregex.MustCompile(pat)
		gf := grafanaregexp.MustCompile(pat)
		re2 := gore2.MustCompile(pat)
		r2 := regexp2.MustCompile(pat, regexp2.RE2)

		want := std.FindIndex(buf)
		if want == nil {
			t.Fatalf("pattern %q did not match benchmark buffer", pat)
		}
		if got := gg.FindIndex(buf); !reflect.DeepEqual(got, want) {
			t.Fatalf("ggrep FindIndex(%q) = %v, want %v", pat, got, want)
		}
		if got := cg.FindIndex(buf); !reflect.DeepEqual(got, want) {
			t.Fatalf("coregex FindIndex(%q) = %v, want %v", pat, got, want)
		}
		if got := gf.FindIndex(buf); !reflect.DeepEqual(got, want) {
			t.Fatalf("grafana FindIndex(%q) = %v, want %v", pat, got, want)
		}
		if got := re2.FindIndex(buf); !reflect.DeepEqual(got, want) {
			t.Fatalf("go-re2 FindIndex(%q) = %v, want %v", pat, got, want)
		}
		if ok, err := r2.MatchString(string(buf)); err != nil || !ok {
			t.Fatalf("regexp2 MatchString(%q) = %v, %v", pat, ok, err)
		}
	}
}

func benchMatch(b *testing.B, pat string, buf []byte) {
	str := string(buf)
	std := stdregexp.MustCompile(pat)
	gg := ggregexp.MustCompile(pat)
	cg := coregex.MustCompile(pat)
	gf := grafanaregexp.MustCompile(pat)
	re2 := gore2.MustCompile(pat)
	r2 := regexp2.MustCompile(pat, regexp2.RE2)

	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !gg.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
	b.Run("coregex", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !cg.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
	b.Run("go-re2", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !re2.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
	b.Run("grafana", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !gf.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if !std.Match(buf) {
				b.Fatal("no match")
			}
		}
	})
	b.Run("regexp2", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			ok, _ := r2.MatchString(str)
			if !ok {
				b.Fatal("no match")
			}
		}
	})
}

func benchFindIndex(b *testing.B, pat string, buf []byte) {
	str := string(buf)
	std := stdregexp.MustCompile(pat)
	gg := ggregexp.MustCompile(pat)
	cg := coregex.MustCompile(pat)
	gf := grafanaregexp.MustCompile(pat)
	re2 := gore2.MustCompile(pat)
	r2 := regexp2.MustCompile(pat, regexp2.RE2)

	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if gg.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("coregex", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if cg.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("go-re2", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if re2.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("grafana", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if gf.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if std.FindIndex(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("regexp2", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			m, _ := r2.FindStringMatch(str)
			if m == nil {
				b.Fatal("no match")
			}
		}
	})
}

func Benchmark01_Match_Literal(b *testing.B) {
	benchMatch(b, `Sherlock Holmes`, makeLog1MB())
}

func Benchmark02_Match_CaseInsensitive(b *testing.B) {
	benchMatch(b, `(?i)Sherlock Holmes`, makeLog1MB())
}

func Benchmark03_FindIndex_Alternation(b *testing.B) {
	benchFindIndex(b, `PANIC|FATAL|ERROR|CRASH`, makeLog1MB())
}

func Benchmark04_FindIndex_PrefixedRegex(b *testing.B) {
	benchFindIndex(b, `func [A-Za-z_]+\(`, makeLog1MB())
}

func Benchmark05_FindIndex_InnerLiteral(b *testing.B) {
	benchFindIndex(b, `[A-Za-z]+ Holmes`, makeLog1MB())
}

func Benchmark06_Match_LiteralFree_SingleLine(b *testing.B) {
	benchMatch(b, `[A-Z]{5} [a-z]{4} [A-Za-z]{16}`, makeLog1MB())
}

func Benchmark07_Match_LiteralFree_SlashS(b *testing.B) {
	benchMatch(b, `\w{5}\s+\w{5}\s+\w{5}\s+\w{5}`, makeLog1MB())
}

func Benchmark08_FindSubmatch_LogParse(b *testing.B) {
	buf := makeLog1MB()
	str := string(buf)
	pat := `ERROR func ([A-Za-z_]+)\(([^)]+)\)`
	std := stdregexp.MustCompile(pat)
	gg := ggregexp.MustCompile(pat)
	cg := coregex.MustCompile(pat)
	gf := grafanaregexp.MustCompile(pat)
	re2 := gore2.MustCompile(pat)
	r2 := regexp2.MustCompile(pat, regexp2.RE2)

	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if gg.FindSubmatch(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("coregex", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if cg.FindSubmatch(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("go-re2", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if re2.FindSubmatch(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("grafana", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if gf.FindSubmatch(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if std.FindSubmatch(buf) == nil {
				b.Fatal("no match")
			}
		}
	})
	b.Run("regexp2", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			m, _ := r2.FindStringMatch(str)
			if m == nil {
				b.Fatal("no match")
			}
		}
	})
}

func Benchmark09_FindAllIndex_Dense100KB(b *testing.B) {
	buf := makeLog100KB()
	pat := `[0-9]+\.[0-9]+ms`
	std := stdregexp.MustCompile(pat)
	gg := ggregexp.MustCompile(pat)
	cg := coregex.MustCompile(pat)
	gf := grafanaregexp.MustCompile(pat)
	re2 := gore2.MustCompile(pat)

	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if len(gg.FindAllIndex(buf, -1)) != 1100 {
				b.Fatal("wrong count")
			}
		}
	})
	b.Run("coregex", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if len(cg.FindAllIndex(buf, -1)) != 1100 {
				b.Fatal("wrong count")
			}
		}
	})
	b.Run("go-re2", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if len(re2.FindAllIndex(buf, -1)) != 1100 {
				b.Fatal("wrong count")
			}
		}
	})
	b.Run("grafana", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if len(gf.FindAllIndex(buf, -1)) != 1100 {
				b.Fatal("wrong count")
			}
		}
	})
	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(buf)))
		for b.Loop() {
			if len(std.FindAllIndex(buf, -1)) != 1100 {
				b.Fatal("wrong count")
			}
		}
	})
}

func Benchmark10_ReplaceAllString_100KB(b *testing.B) {
	s := string(makeLog100KB())
	pat := `user=[a-z]+`
	repl := `user=REDACTED`
	std := stdregexp.MustCompile(pat)
	gg := ggregexp.MustCompile(pat)
	cg := coregex.MustCompile(pat)
	gf := grafanaregexp.MustCompile(pat)
	re2 := gore2.MustCompile(pat)

	b.Run("ggrep", func(b *testing.B) {
		b.SetBytes(int64(len(s)))
		for b.Loop() {
			_ = gg.ReplaceAllString(s, repl)
		}
	})
	b.Run("coregex", func(b *testing.B) {
		b.SetBytes(int64(len(s)))
		for b.Loop() {
			_ = cg.ReplaceAllString(s, repl)
		}
	})
	b.Run("go-re2", func(b *testing.B) {
		b.SetBytes(int64(len(s)))
		for b.Loop() {
			_ = re2.ReplaceAllString(s, repl)
		}
	})
	b.Run("grafana", func(b *testing.B) {
		b.SetBytes(int64(len(s)))
		for b.Loop() {
			_ = gf.ReplaceAllString(s, repl)
		}
	})
	b.Run("stdlib", func(b *testing.B) {
		b.SetBytes(int64(len(s)))
		for b.Loop() {
			_ = std.ReplaceAllString(s, repl)
		}
	})
}
