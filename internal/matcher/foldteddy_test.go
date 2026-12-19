package matcher

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
)

// TestUnicodeFoldTeddyMatchesRegexp compares case-insensitive non-ASCII literal
// alternations (the fold-aware Teddy path) with Go's regexp on text that mixes case
// variants, including variants of a different UTF-8 length (о/U+1C82, s/U+017F,
// k/U+212A) that the fingerprint tables leave to the odd-lead-byte path.
func TestUnicodeFoldTeddyMatchesRegexp(t *testing.T) {
	patternSets := [][]string{
		{"Шерлок Холмс", "Джон Уотсон", "Ирен Адлер", "инспектор Лестрейд", "профессор Мориарти"},
		{"холмс"},
		{"Ωμέγα", "σοφία"},
		{"Straße", "Kafka", "Größe"},
		{"мост", "кот", "сок", "дом"},
		{"Ко", "оК"},
		{"абвгдо", "вгд"}, // odd variant late in a match that starts before a fixed match
	}
	// Pieces of text: words in different cases, odd-length variants, filler.
	variantsOf := func(s string) []string {
		up := strings.ToUpper(s)
		lo := strings.ToLower(s)
		mixed := []rune(lo)
		for i := range mixed {
			if i%2 == 0 {
				mixed[i] = []rune(strings.ToUpper(string(mixed[i])))[0]
			}
		}
		odd := strings.NewReplacer("о", "\u1c82", "с", "\u1c83", "т", "\u1c84", "s", "\u017f", "k", "\u212a", "K", "\u212a").Replace(lo)
		return []string{s, up, lo, string(mixed), odd}
	}
	filler := []string{"и", "в", "не", "на", "the", "a", " ", " ", "—", "…", "«", "»", "ω", "ß", "\u1c82", "\u212a", "x"}

	for si, pats := range patternSets {
		var pieces []string
		for _, p := range pats {
			pieces = append(pieces, variantsOf(p)...)
			r := []rune(p)
			pieces = append(pieces, string(r[:len(r)/2]), string(r[len(r)/2:])) // near-misses
		}
		pieces = append(pieces, filler...)

		var quoted []string
		for _, p := range pats {
			quoted = append(quoted, regexp.QuoteMeta(p))
		}
		re := regexp.MustCompile("(?i)" + strings.Join(quoted, "|"))
		m, err := Compile(Config{Patterns: []string{strings.Join(quoted, "|")}, IgnoreCase: true})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(m.StrategyName(), "teddy") {
			t.Fatalf("set %d: strategy %s, want teddy", si, m.StrategyName())
		}

		for seed := uint64(1); seed <= 20; seed++ {
			r := rand.New(rand.NewPCG(seed, uint64(si)))
			var b strings.Builder
			for range 400 {
				n := r.IntN(10)
				for range n {
					b.WriteString(pieces[r.IntN(len(pieces))])
					if r.IntN(3) == 0 {
						b.WriteByte(' ')
					}
				}
				b.WriteByte('\n')
			}
			buf := []byte(b.String())

			var got, want []string
			pos := 0
			for pos < len(buf) {
				ls, le, ok := m.FindNextMatchingLine(buf, pos)
				if !ok {
					break
				}
				line := buf[ls:le]
				got = append(got, fmt.Sprintf("%q %v", line, m.FindAllLineMatches(line, nil)))
				pos = le + 1
			}
			for _, line := range strings.Split(strings.TrimSuffix(string(buf), "\n"), "\n") {
				if locs := re.FindAllStringIndex(line, -1); locs != nil {
					spans := make([][2]int, len(locs))
					for i, l := range locs {
						spans[i] = [2]int{l[0], l[1]}
					}
					want = append(want, fmt.Sprintf("%q %v", line, spans))
				}
			}
			if len(got) != len(want) {
				t.Fatalf("set %d seed %d: got %d matching lines, want %d", si, seed, len(got), len(want))
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("set %d seed %d line %d:\n got  %s\n want %s", si, seed, i, got[i], want[i])
				}
			}
		}
	}
}

// A match whose different-length variant lies after a later fixed-layout match must
// still win: here "абвгдо" (with о as U+1C82) starts at 0, "вгд" at byte 4.
func TestUnicodeFoldTeddyOddVariantBeforeFixedMatch(t *testing.T) {
	m, err := Compile(Config{Patterns: []string{"абвгдо|вгд"}, IgnoreCase: true})
	if err != nil {
		t.Fatal(err)
	}
	line := []byte("абвгд\u1c82")
	got := m.FindAllLineMatches(line, nil)
	want := regexp.MustCompile("(?i)абвгдо|вгд").FindAllIndex(line, -1)
	if len(got) != len(want) || got[0][0] != want[0][0] || got[0][1] != want[0][1] {
		t.Fatalf("got %v, want %v", got, want)
	}
}
