package simdsearch

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"
)

func TestIndexByte(t *testing.T) {
	sizes := []int{0, 1, 2, 7, 15, 16, 17, 31, 32, 33, 63, 64, 65, 127, 128, 129, 255, 513, 4097}
	for _, sz := range sizes {
		buf := bytes.Repeat([]byte{'a'}, sz)
		if got := IndexByte(buf, 'z'); got != -1 {
			t.Fatalf("size=%d: expected -1, got %d", sz, got)
		}
		for _, pos := range []int{0, sz / 2, sz - 1} {
			if pos < 0 || pos >= sz {
				continue
			}
			buf[pos] = 'z'
			if got := IndexByte(buf, 'z'); got != pos {
				t.Fatalf("size=%d pos=%d: expected %d, got %d", sz, pos, pos, got)
			}
			buf[pos] = 'a'
		}
	}
}

func TestIndexByte2And3(t *testing.T) {
	sizes := []int{0, 1, 15, 16, 31, 32, 64, 65, 200}
	for _, sz := range sizes {
		buf := bytes.Repeat([]byte{'x'}, sz)
		if got := IndexByte2(buf, 'a', 'b'); got != -1 {
			t.Fatalf("IndexByte2 size=%d: got %d", sz, got)
		}
		if got := IndexByte3(buf, 'a', 'b', 'c'); got != -1 {
			t.Fatalf("IndexByte3 size=%d: got %d", sz, got)
		}
		for pos := range sz {
			buf[pos] = 'b'
			if got := IndexByte2(buf, 'a', 'b'); got != pos {
				t.Fatalf("IndexByte2 size=%d pos=%d: got %d", sz, pos, got)
			}
			buf[pos] = 'c'
			if got := IndexByte3(buf, 'a', 'b', 'c'); got != pos {
				t.Fatalf("IndexByte3 size=%d pos=%d: got %d", sz, pos, got)
			}
			buf[pos] = 'x'
		}
	}
}

func TestLastIndexByte(t *testing.T) {
	sizes := []int{0, 1, 5, 15, 16, 17, 31, 32, 63, 64, 65, 129, 300}
	for _, sz := range sizes {
		buf := bytes.Repeat([]byte{'a'}, sz)
		if got := LastIndexByte(buf, '\n'); got != -1 {
			t.Fatalf("size=%d: expected -1, got %d", sz, got)
		}
		for pos := range sz {
			buf[pos] = '\n'
			if got := LastIndexByte(buf, '\n'); got != pos {
				t.Fatalf("size=%d pos=%d: got %d", sz, pos, got)
			}
			if pos > 0 {
				buf[0] = '\n'
				if got := LastIndexByte(buf, '\n'); got != pos {
					t.Fatalf("size=%d multi pos=%d: got %d", sz, pos, got)
				}
				buf[0] = 'a'
			}
			buf[pos] = 'a'
		}
	}
}

func TestCountByte(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	sizes := []int{0, 1, 15, 16, 17, 63, 64, 65, 1000, 20000, 100000}
	for _, sz := range sizes {
		buf := make([]byte, sz)
		for i := range buf {
			if rng.Intn(7) == 0 {
				buf[i] = '\n'
			} else {
				buf[i] = 'a'
			}
		}
		want := bytes.Count(buf, []byte{'\n'})
		got := CountByte(buf, '\n')
		if got != want {
			t.Fatalf("size=%d: want %d, got %d", sz, want, got)
		}
	}
	// All matching bytes (tests accumulator overflow boundary > 255*64)
	allNL := bytes.Repeat([]byte{'\n'}, 40000)
	if got := CountByte(allNL, '\n'); got != 40000 {
		t.Fatalf("allNL: want 40000, got %d", got)
	}
}

func TestMemmem(t *testing.T) {
	haystack := []byte(strings.Repeat("The quick brown fox jumps over the lazy dog.\n", 200) + "UNIQUE_TARGET_12345\n" + strings.Repeat("abcdef", 50))
	cases := []string{
		"U",
		"UN",
		"UNI",
		"UNIQUE_TARGET_12345",
		"lazy dog",
		"The quick",
		"abcdef",
		"NON_EXISTENT_NEEDLE",
		"aaaa",
	}
	for _, needle := range cases {
		m := NewMemmem([]byte(needle), false)
		want := bytes.Index(haystack, []byte(needle))
		got := m.Find(haystack)
		if got != want {
			t.Fatalf("needle=%q: want %d, got %d", needle, want, got)
		}
	}

	// Test every possible match position in a small-to-medium buffer.
	for sz := 1; sz <= 140; sz++ {
		buf := bytes.Repeat([]byte{'a'}, sz)
		needle := []byte("xyz")
		m := NewMemmem(needle, false)
		for pos := 0; pos+len(needle) <= sz; pos++ {
			copy(buf[pos:], needle)
			if got := m.Find(buf); got != pos {
				t.Fatalf("sz=%d pos=%d: got %d", sz, pos, got)
			}
			copy(buf[pos:], "aaa")
		}
	}
}

func TestMemmemCaseFold(t *testing.T) {
	haystack := []byte(strings.Repeat("the quick brown fox jumps over the lazy dog.\n", 50) + "uNiQuE_TaRgEt_12345\n")
	cases := []struct {
		needle string
		want   int
	}{
		{"unique_target_12345", bytes.Index(haystack, []byte("uNiQuE_TaRgEt_12345"))},
		{"UNIQUE_TARGET_12345", bytes.Index(haystack, []byte("uNiQuE_TaRgEt_12345"))},
		{"LAZY DOG", bytes.Index(haystack, []byte("lazy dog"))},
		{"missing", -1},
		{"u", bytes.IndexByte(haystack, 'u')},
	}
	for _, tc := range cases {
		m := NewMemmem([]byte(tc.needle), true)
		got := m.Find(haystack)
		if got != tc.want {
			t.Fatalf("casefold needle=%q: want %d, got %d", tc.needle, tc.want, got)
		}
	}
}

func TestTeddy(t *testing.T) {
	haystack := []byte(strings.Repeat("some filler text without matches here 0123456789\n", 100) + "found FIXME: right here\nmore text TODO: later\n")

	// 3-byte fingerprint Teddy
	td3 := NewTeddy([][]byte{[]byte("TODO"), []byte("FIXME"), []byte("HACK")}, false)
	pos, ln := td3.Find(haystack)
	wantPos := bytes.Index(haystack, []byte("FIXME"))
	if pos != wantPos || ln != 5 {
		t.Fatalf("Teddy3: want (%d, 5), got (%d, %d)", wantPos, pos, ln)
	}

	// 2-byte fingerprint Teddy
	td2 := NewTeddy([][]byte{[]byte("TO"), []byte("FI"), []byte("HA")}, false)
	pos, ln = td2.Find(haystack)
	if pos != wantPos || ln != 2 {
		t.Fatalf("Teddy2: want (%d, 2), got (%d, %d)", wantPos, pos, ln)
	}

	// 1-byte fingerprint Teddy
	td1 := NewTeddy([][]byte{[]byte("Z"), []byte("F"), []byte("Q")}, false)
	pos, ln = td1.Find(haystack)
	if pos != wantPos || ln != 1 {
		t.Fatalf("Teddy1: want (%d, 1), got (%d, %d)", wantPos, pos, ln)
	}

	// Case-insensitive Teddy
	tdCI := NewTeddy([][]byte{[]byte("todo"), []byte("fixme"), []byte("hack")}, true)
	pos, ln = tdCI.Find(haystack)
	if pos != wantPos || ln != 5 {
		t.Fatalf("TeddyCI: want (%d, 5), got (%d, %d)", wantPos, pos, ln)
	}
}

func TestIndexRangeAndASCIISet(t *testing.T) {
	buf := append(bytes.Repeat([]byte{'a'}, 137), '7', 'b', 'c')
	if got := IndexRange(buf, '0', '9'); got != 137 {
		t.Fatalf("IndexRange: want 137, got %d", got)
	}
	set := NewASCIISet([]byte("0123456789ABCDEF"))
	buf2 := append(bytes.Repeat([]byte{'z'}, 141), 'E', 'z')
	if got := set.Find(buf2); got != 141 {
		t.Fatalf("ASCIISet: want 141, got %d", got)
	}
	// Ensure non-ASCII bytes (>= 0x80) do not falsely trigger ASCIISet.
	utf8Buf := append(bytes.Repeat([]byte{0xC3, 0xA9}, 50), 'F')
	if got := set.Find(utf8Buf); got != 100 {
		t.Fatalf("ASCIISet utf8: want 100, got %d", got)
	}
}

func TestAhoCorasick(t *testing.T) {
	ac := NewAhoCorasick([][]byte{[]byte("alpha"), []byte("beta"), []byte("gamma")}, true)
	buf := []byte("hello world GAMMA beta")
	pos, ln := ac.Find(buf)
	if pos != 12 || ln != 5 {
		t.Fatalf("AC: want (12, 5), got (%d, %d)", pos, ln)
	}
}

func BenchmarkIndexByte1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog "), 24000)
	buf[len(buf)-1] = '\x00'
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if IndexByte(buf, '\x00') < 0 {
			b.Fatal("not found")
		}
	}
}

func BenchmarkStdBytesIndexByte1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog "), 24000)
	buf[len(buf)-1] = '\x00'
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if bytes.IndexByte(buf, '\x00') < 0 {
			b.Fatal("not found")
		}
	}
}

func BenchmarkIndexByte2_1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog "), 24000)
	buf[len(buf)-1] = '\x00'
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if IndexByte2(buf, '\x00', '\x01') < 0 {
			b.Fatal("not found")
		}
	}
}

func BenchmarkIndexByte3_1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog "), 24000)
	buf[len(buf)-1] = '\x00'
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if IndexByte3(buf, '\x00', '\x01', '\x02') < 0 {
			b.Fatal("not found")
		}
	}
}

func BenchmarkCountByte1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog\n"), 24000)
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if CountByte(buf, '\n') != 24000 {
			b.Fatal("bad count")
		}
	}
}

func BenchmarkIndexNonASCII1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog\n"), 24000)
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if IndexNonASCII(buf) != -1 {
			b.Fatal("unexpected non-ascii")
		}
	}
}

func BenchmarkASCIISet1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog\n"), 24000)
	set := NewASCIISet([]byte("0123456789"))
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if set.Find(buf) != -1 {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkMemmem1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog\n"), 24000)
	needle := []byte("nonexistent_pattern_xyz")
	m := NewMemmem(needle, false)
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if m.Find(buf) != -1 {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkMemmemCaseFold1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog\n"), 24000)
	needle := []byte("NonExistent_Pattern_XYZ")
	m := NewMemmem(needle, true)
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if m.Find(buf) != -1 {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkTeddy1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog\n"), 24000)
	td := NewTeddy([][]byte{[]byte("TODO"), []byte("FIXME"), []byte("HACK"), []byte("BUGFIX")}, false)
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if pos, _ := td.Find(buf); pos != -1 {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkAhoCorasick1MB(b *testing.B) {
	buf := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog\n"), 24000)
	pats := make([][]byte, 70)
	for i := range pats {
		pats[i] = []byte("PAT_" + string(rune('A'+i/26)) + string(rune('A'+i%26)) + "_XYZ")
	}
	ac := NewAhoCorasick(pats, false)
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for b.Loop() {
		if pos, _ := ac.Find(buf); pos != -1 {
			b.Fatal("unexpected match")
		}
	}
}
