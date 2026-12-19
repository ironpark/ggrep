package simdsearch

import (
	"regexp"
	"strings"
	"testing"
)

// Edge cases of the escape bucket: lead bytes of different-length case variants that
// the scan cannot see because they sit before lane 0's offset, after its last
// candidate, or after a fixed-layout match that ends the scan early.
func TestTeddyUnicodeFoldEscapeEdges(t *testing.T) {
	filler := strings.Repeat("и в не на и ", 20) // long enough for the SIMD loops
	cases := []struct {
		name     string
		patterns []string
		hay      string
	}{
		{"variant at haystack start", []string{"окно"}, "\u1c82КНО" + filler},
		{"variant at haystack end", []string{"кот"}, filler + "ко\u1c84"},
		{"variant in last bytes after a near miss", []string{"сок"}, filler + "со" + filler[:7] + "\u1c83ок"},
		{"variant after a later fixed match", []string{"абвгдо", "вгд"}, "абвгд\u1c82" + filler},
		{"fixed match only", []string{"абвгдо", "вгд"}, filler + "ВГД" + filler},
		{"no match", []string{"кот", "дом"}, filler + "\u1c84" + filler},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			td := NewTeddyUnicodeFold(c.patterns)
			if td == nil {
				t.Fatal("NewTeddyUnicodeFold returned nil")
			}
			if td.escapeBit == 0 {
				t.Fatal("expected an escape bucket for these patterns")
			}
			quoted := make([]string, len(c.patterns))
			for i, p := range c.patterns {
				quoted[i] = regexp.QuoteMeta(p)
			}
			re := regexp.MustCompile("(?i)" + strings.Join(quoted, "|"))
			wantPos, wantLen := -1, 0
			if loc := re.FindStringIndex(c.hay); loc != nil {
				wantPos, wantLen = loc[0], loc[1]-loc[0]
			}
			pos, n := td.Find([]byte(c.hay))
			if pos != wantPos || (pos >= 0 && n != wantLen) {
				t.Fatalf("Find = (%d, %d), want (%d, %d); lane offsets %v", pos, n, wantPos, wantLen, td.fpOff)
			}
		})
	}
}
