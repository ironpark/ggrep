package dfa

import (
	"bytes"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func genRegexAtom() homun.Gen[string] {
	return gen.OneOf(
		"a", "b", "ab", "foo", "bar", "0", "9",
		"[a-z]", "[A-Z]", "[0-9]", "[a-f0-9]", "[^0-9\n]",
		`\w`, `\d`, `\s`, `.`,
		`\p{Greek}`, `[\p{L}\p{Nd}_]`, "Шер", "αβ",
	)
}

func genRegexPattern() homun.Gen[string] {
	atom := genRegexAtom()
	quant := gen.OneOf("", "", "+", "*", "?", "{2}", "{2,4}")
	return homun.Custom(func(s *homun.Source) string {
		nParts := s.Draw(gen.IntRange(1, 4))
		var sb strings.Builder
		if s.Draw(gen.Bool()) {
			sb.WriteString("(?i)")
		}
		if s.Draw(gen.Weighted(gen.Weight(7, gen.Const(false)), gen.Weight(3, gen.Const(true)))) {
			sb.WriteByte('^')
		}
		for i := range nParts {
			if i > 0 && s.Draw(gen.Weighted(gen.Weight(8, gen.Const(false)), gen.Weight(2, gen.Const(true)))) {
				// Avoid anchoring only one branch unless wrapped; use inner alternation
				sb.WriteString("(?:")
				sb.WriteString(s.Draw(atom))
				sb.WriteByte('|')
				sb.WriteString(s.Draw(atom))
				sb.WriteByte(')')
				continue
			}
			a := s.Draw(atom)
			q := s.Draw(quant)
			if len(a) > 1 && a[0] != '[' && a[0] != '\\' && q != "" {
				sb.WriteString("(?:")
				sb.WriteString(a)
				sb.WriteByte(')')
				sb.WriteString(q)
			} else {
				sb.WriteString(a)
				sb.WriteString(q)
			}
		}
		if s.Draw(gen.Weighted(gen.Weight(7, gen.Const(false)), gen.Weight(3, gen.Const(true)))) {
			sb.WriteByte('$')
		}
		return sb.String()
	})
}

func genMultilineText() homun.Gen[[]byte] {
	toks := gen.OneOf(
		"a", "b", "ab", "foo", "BAR", "123", " ", "\t", "_", "-",
		"Шерлок", "αβγ", "ΑΒΓ", "hello", "world", "",
	)
	return homun.Custom(func(s *homun.Source) []byte {
		nLines := s.Draw(gen.IntRange(0, 14))
		var buf bytes.Buffer
		for i := range nLines {
			if i > 0 {
				buf.WriteByte('\n')
			}
			nToks := s.Draw(gen.IntRange(0, 8))
			for range nToks {
				buf.WriteString(s.Draw(toks))
			}
		}
		if nLines > 0 && s.Draw(gen.Bool()) {
			buf.WriteByte('\n')
		}
		return buf.Bytes()
	})
}

func TestHomunLazyDFAVsRegexp(t *testing.T) {
	patGen := genRegexPattern()
	txtGen := genMultilineText()

	homun.Check(t, func(t *homun.T) {
		pat := t.Draw("pat", patGen)
		buf := t.Draw("buf", txtGen)

		synRE, err := syntax.Parse(pat, syntax.Perl)
		if err != nil {
			t.Assume(false)
			return
		}
		d, err := Compile(synRE, '\n')
		if err != nil {
			// Nullable or unsupported constructs cleanly return ErrUnsupported
			t.Classify("unsupported", true)
			return
		}
		t.Classify("compiled", true)

		re, err := regexp.Compile("(?m)" + pat)
		if err != nil {
			t.Assume(false)
			return
		}

		// Collect all matching lines from LazyDFA
		var gotLines []string
		pos := 0
		for pos < len(buf) {
			ls, le, ok, fb := d.FindNextMatchingLine(buf, pos)
			if fb {
				t.Classify("fallback", true)
				return
			}
			if !ok {
				break
			}
			gotLines = append(gotLines, string(buf[ls:le]))
			if le < len(buf) {
				pos = le + 1
			} else {
				break
			}
		}

		// Reference oracle: split lines respecting trailing newline (empty trailing segment after final \n is NOT a line)
		var wantLines []string
		cur := 0
		for cur < len(buf) {
			nl := bytes.IndexByte(buf[cur:], '\n')
			var le int
			if nl < 0 {
				le = len(buf)
			} else {
				le = cur + nl
			}
			if re.Match(buf[cur:le]) {
				wantLines = append(wantLines, string(buf[cur:le]))
			}
			if nl < 0 {
				break
			}
			cur = le + 1
		}

		if !slices.Equal(gotLines, wantLines) {
			t.Fatalf("LazyDFA mismatch for pat=%q buf=%q:\nwant=%q\ngot =%q", pat, string(buf), wantLines, gotLines)
		}

		t.Cover("dfa_matched", 25, len(wantLines) > 0)
		t.Cover("dfa_unmatched", 10, len(wantLines) == 0)
	}, homun.WithChecks(500), homun.WithPropID("dfa_vs_regexp"))
}
