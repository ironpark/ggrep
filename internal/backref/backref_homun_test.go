package backref_test

import (
	stdregexp "regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"

	"github.com/ironpark/ggrep/internal/backref"
	"github.com/ironpark/ggrep/internal/matcher"
)

// oracleLookbehindFindAll computes exact leftmost non-overlapping matches of
// `(?<=lb)tail` (positive=true) or `(?<!lb)tail` (positive=false) using Go stdlib regexp.
func oracleLookbehindFindAll(lbRE, tailRE *stdregexp.Regexp, positive bool, text []byte) [][]int {
	// Anchor lbRE to end of slice and tailRE to start of slice.
	lbEnd := stdregexp.MustCompile(`(?:` + lbRE.String() + `)\z`)
	tailStart := stdregexp.MustCompile(`\A(?:` + tailRE.String() + `)`)

	var out [][]int
	pos := 0
	for pos <= len(text) {
		found := false
		for s := pos; s <= len(text); s++ {
			lbHit := lbEnd.Match(text[:s])
			if lbHit != positive {
				continue
			}
			loc := tailStart.FindIndex(text[s:])
			if loc != nil {
				start, end := s, s+loc[1]
				out = append(out, []int{start, end})
				if end > start {
					pos = end
				} else {
					pos = end + 1
				}
				found = true
				break
			}
		}
		if !found {
			break
		}
	}
	return out
}

func TestHomunLookbehindFixedVariableAndUnicodeOracle(t *testing.T) {
	type lbCase struct {
		lb   string
		tail string
		ci   bool
	}
	cases := []lbCase{
		{lb: `foo|bar`, tail: `[0-9]+`, ci: false},
		{lb: `[a-z]{3}_`, tail: `[0-9]{2}`, ci: false},
		{lb: `k`, tail: `ey`, ci: true},         // SimpleFold multi-byte trap: k / K / U+212A (Kelvin)
		{lb: `s`, tail: `tar`, ci: true},        // SimpleFold multi-byte trap: s / S / U+017F (long s)
		{lb: `한글:`, tail: `[a-z]+`, ci: false},  // Fixed-length multi-byte UTF-8
		{lb: `a+b`, tail: `[0-9]+`, ci: false},  // Variable-length lookbehind
	}
	toks := gen.OneOf(
		"foo", "bar", "baz", "abc_", "xyz_", "k", "K", "\u212a", "s", "S", "\u017f",
		"ey", "EY", "tar", "TAR", "한글:", "aab", "ab", "12", "345", " ", "x",
	)

	homun.Check(t, func(t *homun.T) {
		tc := cases[t.Draw("caseIdx", gen.IntRange(0, len(cases)-1))]
		positive := t.Draw("positive", gen.Bool())
		nToks := t.Draw("nToks", gen.IntRange(1, 14))
		var sb strings.Builder
		for range nToks {
			sb.WriteString(t.Draw("tok", toks))
		}
		text := []byte(sb.String())

		op := "(?<="
		if !positive {
			op = "(?<!"
		}
		ciPrefix := ""
		if tc.ci {
			ciPrefix = "(?i)"
		}
		fullPat := ciPrefix + op + tc.lb + ")" + tc.tail

		br, err := backref.Compile(fullPat)
		if err != nil {
			t.Fatalf("backref.Compile(%q): %v", fullPat, err)
		}
		lbStd := stdregexp.MustCompile(ciPrefix + tc.lb)
		tailStd := stdregexp.MustCompile(ciPrefix + tc.tail)

		want := oracleLookbehindFindAll(lbStd, tailStd, positive, text)
		got := br.FindAllIndex(text, -1)

		if len(got) != len(want) {
			t.Fatalf("FindAllIndex(%q, %q):\ngot =%v\nwant=%v", fullPat, string(text), got, want)
		}
		for i := range want {
			if got[i][0] != want[i][0] || got[i][1] != want[i][1] {
				t.Fatalf("FindAllIndex[%d](%q, %q): got %v, want %v", i, fullPat, string(text), got, want)
			}
		}

		// Also verify matcher.Compile (with SIMD prefiltering) agrees on HasAnyMatch!
		m, err := matcher.Compile(matcher.Config{Patterns: []string{fullPat}})
		if err != nil {
			t.Fatalf("matcher.Compile(%q): %v", fullPat, err)
		}
		if m.HasAnyMatch(text) != (len(want) > 0) {
			t.Fatalf("matcher.HasAnyMatch(%q, %q) = %v, want %v (strat=%s)",
				fullPat, string(text), m.HasAnyMatch(text), len(want) > 0, m.StrategyName())
		}

		t.Cover("has_match", 15.0, len(want) > 0)
		t.Cover("no_match", 15.0, len(want) == 0)
		t.Cover("positive_lb", 20.0, positive)
		t.Cover("negative_lb", 20.0, !positive)
	}, homun.WithChecks(300))
}

func TestHomunLookaheadAndAtomicGroupsOracle(t *testing.T) {
	// 1. Positive & negative lookahead parity against stdlib two-step oracle
	toks := gen.OneOf("foo", "bar", "baz", "123", "_", " ", "a", "aa", "b")
	homun.Check(t, func(t *homun.T) {
		positive := t.Draw("positive", gen.Bool())
		nToks := t.Draw("nToks", gen.IntRange(1, 14))
		var sb strings.Builder
		for range nToks {
			sb.WriteString(t.Draw("tok", toks))
		}
		text := []byte(sb.String())

		pat := `foo(?=bar)`
		if !positive {
			pat = `foo(?!bar)`
		}
		br, err := backref.Compile(pat)
		if err != nil {
			t.Fatal(err)
		}

		// Independent oracle: find every non-overlapping "foo" followed (or not) by "bar"
		var want [][]int
		s := string(text)
		for i := 0; i+3 <= len(s); {
			if s[i:i+3] == "foo" {
				followedByBar := strings.HasPrefix(s[i+3:], "bar")
				if followedByBar == positive {
					want = append(want, []int{i, i + 3})
					i += 3
					continue
				}
			}
			i++
		}

		got := br.FindAllIndex(text, -1)
		if len(got) != len(want) {
			t.Fatalf("lookahead %q on %q: got=%v want=%v", pat, s, got, want)
		}
		for i := range want {
			if !slices.Equal(got[i], want[i]) {
				t.Fatalf("lookahead %q on %q [%d]: got=%v want=%v", pat, s, i, got, want)
			}
		}

		// 2. Atomic group invariant: `(?>a+)a` must NEVER match any string of 'a's & 'b's,
		// while `(?>a+)b` must match iff there is at least one 'a' immediately followed by 'b'!
		atomicNoMatch, err := backref.Compile(`(?>a+)a`)
		if err != nil {
			t.Fatal(err)
		}
		if atomicNoMatch.Match(text) {
			t.Fatalf("atomic (?>a+)a must never backtrack to match %q", s)
		}

		atomicAB, err := backref.Compile(`(?>a+)b`)
		if err != nil {
			t.Fatal(err)
		}
		wantAB := strings.Contains(s, "ab")
		if atomicAB.Match(text) != wantAB {
			t.Fatalf("atomic (?>a+)b on %q = %v, want %v", s, atomicAB.Match(text), wantAB)
		}

		t.Cover("la_match", 10.0, len(want) > 0)
		t.Cover("atomic_ab_match", 10.0, wantAB)
	}, homun.WithChecks(200))
}
