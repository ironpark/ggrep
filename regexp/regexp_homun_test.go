package regexp_test

import (
	"bytes"
	"reflect"
	stdregexp "regexp"
	"strings"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"

	ggregexp "github.com/ironpark/ggrep/regexp"
)

func TestHomunRegexpParity(t *testing.T) {
	litPool := gen.OneOf(
		"a", "ab", "foo", "bar", "baz",
		"start", "\u017ftart", "kelvin", "\u212aelvin",
		"TODO", "FIXME", "123", "αβ", ",",
	)
	fixedPatPool := gen.OneOf(
		`[a-z]{3}[0-9]{2}`,
		`\w{3}\s+\w{2}`,
		`\w{4}\s+\w{3}\s+\w{2}`,
		`[0-9]+\.[0-9]+ms`,
		`[0-9]{1,2}\.[0-9]{1,3}ms`,
		`user=[a-z]+`,
		`func [A-Za-z_]+\(`,
		`[A-Za-z]+ Holmes`,
		`[0-9a-f]{4}`,
		`\p{Greek}+`,
		`(?s)a.*b`,
		`(?m)^[a-z]+`,
		`\bfoo\b`,
		`a*`,
		`.?`,
		`\x{FFFD}`,
	)
	tokPool := gen.OneOf(
		[]byte("foo"), []byte("bar"), []byte("baz"),
		[]byte("ab"), []byte("a"), []byte("TODO: fix"),
		[]byte("FIXME 12"), []byte("start"), []byte("\u017ftart"),
		[]byte("kelvin"), []byte("\u212aelvin"),
		[]byte("abc12"), []byte("12.34ms"), []byte("0.5ms"), []byte("user=alice"),
		[]byte("func Foo_1("), []byte("Sherlock Holmes"),
		[]byte("deadbeef"), []byte("αβγ"),
		[]byte("\n"), []byte(" "), []byte(","),
		[]byte{0xff, 0xfe, 'a', 'b'},
	)
	replPool := gen.OneOf("X", "[$0]", "${1}!", "$$")

	homun.Check(t, func(t *homun.T) {
		kind := t.Draw("kind", gen.IntRange(0, 7))
		var pat string
		switch kind {
		case 0:
			pat = t.Draw("lit", litPool)
		case 1:
			pat = "(?i)" + t.Draw("lit", litPool)
		case 2:
			pat = t.Draw("a", litPool) + "|" + t.Draw("b", litPool)
		case 3:
			pat = "(?i)" + t.Draw("a", litPool) + "|" + t.Draw("b", litPool) + "|" + t.Draw("c", litPool)
		case 4:
			pat = t.Draw("lit", litPool) + `[a-z0-9_]+`
		case 5:
			pat = `([a-z]+)` + t.Draw("lit", litPool) + `([0-9]*)`
		case 6:
			pat = "(" + t.Draw("a", litPool) + "|" + t.Draw("b", litPool) + `):?\s*\w+`
		default:
			pat = t.Draw("fixedPat", fixedPatPool)
		}

		nParts := t.Draw("nParts", gen.IntRange(0, 14))
		var buf bytes.Buffer
		for range nParts {
			if t.Draw("raw", gen.IntRange(0, 9)) == 0 {
				buf.Write(t.Draw("bytes", gen.Bytes(0, 6)))
			} else {
				buf.Write(t.Draw("tok", tokPool))
			}
		}
		input := buf.Bytes()
		longest := t.Draw("longest", gen.Bool())
		n := t.Draw("n", gen.IntRange(-1, 5))
		repl := t.Draw("repl", replPool)

		stdRE, stdErr := stdregexp.Compile(pat)
		ggRE, ggErr := ggregexp.Compile(pat)
		if (stdErr != nil) != (ggErr != nil) {
			t.Fatalf("Compile(%q): stdErr=%v ggErr=%v", pat, stdErr, ggErr)
		}
		if stdErr != nil {
			return
		}
		if longest {
			stdRE.Longest()
			ggRE.Longest()
		}

		s := string(input)
		t.Cover("match_hit", 5.0, stdRE.Match(input))
		t.Cover("longest", 20.0, longest)
		t.Cover("has_newline", 10.0, bytes.IndexByte(input, '\n') >= 0)

		if stdRE.Match(input) != ggRE.Match(input) {
			t.Fatalf("Match(%q, %q): std=%v gg=%v", pat, input, stdRE.Match(input), ggRE.Match(input))
		}
		if stdRE.MatchString(s) != ggRE.MatchString(s) {
			t.Fatalf("MatchString(%q, %q) mismatch", pat, s)
		}
		if !reflect.DeepEqual(stdRE.FindIndex(input), ggRE.FindIndex(input)) {
			t.Fatalf("FindIndex(%q, %q): std=%v gg=%v", pat, input, stdRE.FindIndex(input), ggRE.FindIndex(input))
		}
		if !reflect.DeepEqual(stdRE.FindSubmatchIndex(input), ggRE.FindSubmatchIndex(input)) {
			t.Fatalf("FindSubmatchIndex(%q, %q): std=%v gg=%v", pat, input, stdRE.FindSubmatchIndex(input), ggRE.FindSubmatchIndex(input))
		}
		if !reflect.DeepEqual(stdRE.FindAllIndex(input, n), ggRE.FindAllIndex(input, n)) {
			t.Fatalf("FindAllIndex(%q, %q, %d): std=%v gg=%v", pat, input, n, stdRE.FindAllIndex(input, n), ggRE.FindAllIndex(input, n))
		}
		if !reflect.DeepEqual(stdRE.FindAllSubmatchIndex(input, n), ggRE.FindAllSubmatchIndex(input, n)) {
			t.Fatalf("FindAllSubmatchIndex(%q, %q, %d): std=%v gg=%v", pat, input, n, stdRE.FindAllSubmatchIndex(input, n), ggRE.FindAllSubmatchIndex(input, n))
		}
		if !reflect.DeepEqual(stdRE.Split(s, n), ggRE.Split(s, n)) {
			t.Fatalf("Split(%q, %q, %d): std=%#v gg=%#v", pat, s, n, stdRE.Split(s, n), ggRE.Split(s, n))
		}
		if stdRE.ReplaceAllString(s, repl) != ggRE.ReplaceAllString(s, repl) {
			t.Fatalf("ReplaceAllString(%q, %q, %q): std=%q gg=%q",
				pat, s, repl, stdRE.ReplaceAllString(s, repl), ggRE.ReplaceAllString(s, repl))
		}
		if stdRE.ReplaceAllLiteralString(s, repl) != ggRE.ReplaceAllLiteralString(s, repl) {
			t.Fatalf("ReplaceAllLiteralString(%q, %q, %q): std=%q gg=%q",
				pat, s, repl, stdRE.ReplaceAllLiteralString(s, repl), ggRE.ReplaceAllLiteralString(s, repl))
		}
		fn := func(in string) string { return strings.ToUpper(in) }
		if stdRE.ReplaceAllStringFunc(s, fn) != ggRE.ReplaceAllStringFunc(s, fn) {
			t.Fatalf("ReplaceAllStringFunc(%q, %q) mismatch", pat, s)
		}
	}, homun.WithChecks(1000))
}
