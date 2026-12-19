package dfa

import (
	"bytes"
	"regexp"
	"regexp/syntax"
	"strings"
	"testing"
)

func compileBoth(t *testing.T, pat string) (*LazyDFA, *regexp.Regexp) {
	t.Helper()
	synRE, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		t.Fatalf("syntax.Parse(%q): %v", pat, err)
	}
	d, err := Compile(synRE, '\n')
	if err != nil {
		t.Fatalf("dfa.Compile(%q): %v", pat, err)
	}
	re := regexp.MustCompile("(?m)" + pat)
	return d, re
}

func TestLazyDFAAccuracy(t *testing.T) {
	corpus := []byte(strings.Join([]string{
		"hello world this is a simple test line",
		"alpha1 beta22 gamma3 delta4 epsil5",
		"abcde fghij klmno pqrst uvwxy",
		"12345   67890   abcde   fghij   klmno",
		"приве мирры слово тестт буква",
		"anchored_start middle end_anchor",
		"not_anchored_start middle end_anchor",
		"prefix_only",
		"only_suffix",
		"Greek αβγδ here",
		"caseInsensitive FoObAr test",
		"last line without newline end_anchor",
	}, "\n"))

	patterns := []string{
		`\w{5}\s+\w{5}\s+\w{5}\s+\w{5}\s+\w{5}`,
		`[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}`,
		`^anchored_start`,
		`end_anchor$`,
		`^anchored_start.*end_anchor$`,
		`\p{Greek}+`,
		`(?i)foobar`,
		`[0-9]{5}\s+[0-9]{5}`,
		`alpha[0-9]|gamma[0-9]`,
	}

	for _, pat := range patterns {
		t.Run(pat, func(t *testing.T) {
			d, re := compileBoth(t, pat)

			// Collect lines matched by LazyDFA
			var gotLines []string
			pos := 0
			for pos < len(corpus) {
				ls, le, ok, fb := d.FindNextMatchingLine(corpus, pos)
				if fb {
					t.Fatalf("unexpected fallback")
				}
				if !ok {
					break
				}
				gotLines = append(gotLines, string(corpus[ls:le]))
				pos = le + 1
			}

			// Collect lines matched by stdlib regexp
			var wantLines []string
			for _, line := range bytes.Split(corpus, []byte{'\n'}) {
				if re.Match(line) {
					wantLines = append(wantLines, string(line))
				}
			}

			if strings.Join(gotLines, "\n") != strings.Join(wantLines, "\n") {
				t.Fatalf("mismatch for %q:\n--- want (%d) ---\n%s\n--- got (%d) ---\n%s",
					pat, len(wantLines), strings.Join(wantLines, "\n"),
					len(gotLines), strings.Join(gotLines, "\n"))
			}
		})
	}
}

func BenchmarkLazyDFA_NoLiteral_ASCII_1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog 1234 abcd\n"), 20000)
	synRE, _ := syntax.Parse(`\w{5}\s+\w{5}\s+\w{5}\s+\w{5}\s+\w{5}`, syntax.Perl)
	d, err := Compile(synRE, '\n')
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("ASCII no_literal: %d NFA states, %d byte classes", d.NumNFAStates(), d.NumClasses())
	b.SetBytes(int64(len(buf)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ok, _ := d.FindNextMatchingLine(buf, 0); ok {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkLazyDFA_NoLiteral_Unicode_1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog 1234 abcd\n"), 20000)
	pat := `[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}\s+[\p{L}\p{M}\p{Nd}\p{Pc}]{5}`
	synRE, _ := syntax.Parse(pat, syntax.Perl)
	d, err := Compile(synRE, '\n')
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("Unicode no_literal: %d NFA states, %d byte classes", d.NumNFAStates(), d.NumClasses())
	b.SetBytes(int64(len(buf)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ok, _ := d.FindNextMatchingLine(buf, 0); ok {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkStdRegexp_NoLiteral_ASCII_1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog 1234 abcd\n"), 20000)
	re := regexp.MustCompile(`(?m)\w{5}\s+\w{5}\s+\w{5}\s+\w{5}\s+\w{5}`)
	b.SetBytes(int64(len(buf)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if re.Match(buf) {
			b.Fatal("unexpected match")
		}
	}
}
