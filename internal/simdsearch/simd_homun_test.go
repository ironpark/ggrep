package simdsearch

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func TestHomunIndexByteDiff(t *testing.T) {
	type input struct {
		Haystack []byte
		C1       byte
		C2       byte
		C3       byte
	}
	inGen := homun.Custom(func(s *homun.Source) input {
		// Bias lengths around SIMD boundaries (0, 15, 16, 31, 32, 63, 64, 128+)
		buf := s.Draw(gen.OneOfGen(
			gen.Bytes(0, 20),
			gen.Bytes(15, 70),
			gen.Bytes(64, 300),
		))
		return input{
			Haystack: buf,
			C1:       s.Draw(gen.Byte()),
			C2:       s.Draw(gen.Byte()),
			C3:       s.Draw(gen.Byte()),
		}
	})

	homun.Check(t, func(t *homun.T) {
		in := t.Draw("in", inGen)
		h := in.Haystack

		// IndexByte vs bytes.IndexByte
		got1 := IndexByte(h, in.C1)
		want1 := bytes.IndexByte(h, in.C1)
		if got1 != want1 {
			t.Fatalf("IndexByte len=%d c=%d: got=%d want=%d", len(h), in.C1, got1, want1)
		}
		t.Cover("index_byte_found", 10, want1 >= 0)
		t.Cover("index_byte_missing", 10, want1 < 0)

		// LastIndexByte vs bytes.LastIndexByte
		gotLast := LastIndexByte(h, in.C1)
		wantLast := bytes.LastIndexByte(h, in.C1)
		if gotLast != wantLast {
			t.Fatalf("LastIndexByte len=%d c=%d: got=%d want=%d", len(h), in.C1, gotLast, wantLast)
		}

		// IndexByte2 vs scalar oracle
		want2 := -1
		for i, b := range h {
			if b == in.C1 || b == in.C2 {
				want2 = i
				break
			}
		}
		if got2 := IndexByte2(h, in.C1, in.C2); got2 != want2 {
			t.Fatalf("IndexByte2: got=%d want=%d", got2, want2)
		}

		// IndexByte3 vs scalar oracle
		want3 := -1
		for i, b := range h {
			if b == in.C1 || b == in.C2 || b == in.C3 {
				want3 = i
				break
			}
		}
		if got3 := IndexByte3(h, in.C1, in.C2, in.C3); got3 != want3 {
			t.Fatalf("IndexByte3: got=%d want=%d", got3, want3)
		}

		// CountByte vs bytes.Count
		if gotCnt, wantCnt := CountByte(h, in.C1), bytes.Count(h, []byte{in.C1}); gotCnt != wantCnt {
			t.Fatalf("CountByte: got=%d want=%d", gotCnt, wantCnt)
		}

		// IndexNonASCII vs scalar oracle
		wantNonASCII := -1
		for i, b := range h {
			if b >= 0x80 {
				wantNonASCII = i
				break
			}
		}
		if gotNonASCII := IndexNonASCII(h); gotNonASCII != wantNonASCII {
			t.Fatalf("IndexNonASCII: got=%d want=%d", gotNonASCII, wantNonASCII)
		}

		// IndexRange vs scalar oracle
		lo, hi := in.C1, in.C2
		if lo > hi {
			lo, hi = hi, lo
		}
		wantRange := -1
		for i, b := range h {
			if b >= lo && b <= hi {
				wantRange = i
				break
			}
		}
		if gotRange := IndexRange(h, lo, hi); gotRange != wantRange {
			t.Fatalf("IndexRange [%d,%d]: got=%d want=%d", lo, hi, gotRange, wantRange)
		}
	}, homun.WithChecks(400), homun.WithPropID("simd_index_bytes"))
}

func TestHomunASCIISetDiff(t *testing.T) {
	homun.Check(t, func(t *homun.T) {
		chars := t.Draw("chars", gen.SliceOf(gen.UintRange[byte](0, 127), 0, 32))
		haystack := t.Draw("haystack", gen.Bytes(0, 260))

		set := NewASCIISet(chars)
		got := set.Find(haystack)

		var wantSet [128]bool
		for _, c := range chars {
			wantSet[c] = true
		}
		want := -1
		for i, b := range haystack {
			if b < 128 && wantSet[b] {
				want = i
				break
			}
		}
		if got != want {
			t.Fatalf("ASCIISet got=%d want=%d", got, want)
		}
		t.Cover("ascii_set_hit", 15, want >= 0)
		t.Cover("ascii_set_miss", 10, want < 0)
	}, homun.WithChecks(300), homun.WithPropID("simd_ascii_set"))
}

func TestHomunMemmemDiff(t *testing.T) {
	type input struct {
		Haystack []byte
		Needle   []byte
		CI       bool
	}
	asciiByte := gen.UintRange[byte](0x20, 0x7E)
	inGen := homun.Custom(func(s *homun.Source) input {
		ci := s.Draw(gen.Bool())
		var h, n []byte
		if ci {
			h = s.Draw(gen.SliceOf(asciiByte, 0, 200))
			n = s.Draw(gen.SliceOf(asciiByte, 1, 20))
		} else {
			h = s.Draw(gen.Bytes(0, 200))
			n = s.Draw(gen.Bytes(1, 20))
		}
		// Inject needle half the time so hits are well-covered across all alignments
		if s.Draw(gen.Bool()) && len(h) >= len(n) {
			pos := s.Draw(gen.IntRange(0, len(h)-len(n)))
			ins := slices.Clone(n)
			if ci {
				for i, b := range ins {
					if b >= 'a' && b <= 'z' && s.Draw(gen.Bool()) {
						ins[i] = b &^ 0x20
					} else if b >= 'A' && b <= 'Z' && s.Draw(gen.Bool()) {
						ins[i] = b | 0x20
					}
				}
			}
			copy(h[pos:], ins)
		}
		return input{Haystack: h, Needle: n, CI: ci}
	})

	homun.CheckDiff(t, homun.DiffSpec[input, int]{
		Gen: inGen,
		Clone: func(in input) input {
			return input{
				Haystack: slices.Clone(in.Haystack),
				Needle:   slices.Clone(in.Needle),
				CI:       in.CI,
			}
		},
		Reference: func(in input) (int, error) {
			if !in.CI {
				return bytes.Index(in.Haystack, in.Needle), nil
			}
			hl := strings.ToLower(string(in.Haystack))
			nl := strings.ToLower(string(in.Needle))
			return strings.Index(hl, nl), nil
		},
		Candidate: func(in input) (int, error) {
			m := NewMemmem(in.Needle, in.CI)
			return m.Find(in.Haystack), nil
		},
		Equal: func(a, b int) bool { return a == b },
	}, homun.WithChecks(500), homun.WithPropID("simd_memmem_diff"))
}

func TestHomunTeddyAndACDiff(t *testing.T) {
	asciiByte := gen.UintRange[byte](0x20, 0x7E)
	homun.Check(t, func(t *homun.T) {
		ci := t.Draw("ci", gen.Bool())
		numPats := t.Draw("numPats", gen.IntRange(1, 12))
		pats := make([][]byte, numPats)
		for i := range numPats {
			if ci {
				pats[i] = t.Draw("pat", gen.SliceOf(asciiByte, 1, 10))
			} else {
				pats[i] = t.Draw("pat", gen.Bytes(1, 10))
			}
		}
		var h []byte
		if ci {
			h = t.Draw("haystack", gen.SliceOf(asciiByte, 0, 220))
		} else {
			h = t.Draw("haystack", gen.Bytes(0, 220))
		}
		if t.Draw("inject", gen.Bool()) {
			p := pats[t.Draw("pick", gen.IntRange(0, numPats-1))]
			if len(h) >= len(p) {
				pos := t.Draw("pos", gen.IntRange(0, len(h)-len(p)))
				copy(h[pos:], p)
			}
		}

		// Reference: leftmost start index where ANY pattern matches
		wantPos := -1
		for i := range len(h) {
			for _, p := range pats {
				if i+len(p) > len(h) {
					continue
				}
				matched := false
				if ci {
					matched = strings.EqualFold(string(h[i:i+len(p)]), string(p))
				} else {
					matched = bytes.Equal(h[i:i+len(p)], p)
				}
				if matched {
					wantPos = i
					break
				}
			}
			if wantPos >= 0 {
				break
			}
		}

		td := NewTeddy(pats, ci)
		gotPos, gotLen := td.Find(h)
		if gotPos != wantPos {
			t.Fatalf("Teddy pos got=%d want=%d ci=%v", gotPos, wantPos, ci)
		}
		if gotPos >= 0 {
			valid := false
			for _, p := range pats {
				if len(p) == gotLen && gotPos+gotLen <= len(h) {
					if ci {
						valid = strings.EqualFold(string(h[gotPos:gotPos+gotLen]), string(p))
					} else {
						valid = bytes.Equal(h[gotPos:gotPos+gotLen], p)
					}
					if valid {
						break
					}
				}
			}
			if !valid {
				t.Fatalf("Teddy invalid span [%d:%d]", gotPos, gotPos+gotLen)
			}
		}

		ac := NewAhoCorasick(pats, ci)
		acPos, acLen := ac.Find(h)
		if (acPos >= 0) != (wantPos >= 0) {
			t.Fatalf("AC presence got=%d want=%d", acPos, wantPos)
		}
		if acPos >= 0 {
			valid := false
			for _, p := range pats {
				if len(p) == acLen && acPos+acLen <= len(h) {
					if ci {
						valid = strings.EqualFold(string(h[acPos:acPos+acLen]), string(p))
					} else {
						valid = bytes.Equal(h[acPos:acPos+acLen], p)
					}
					if valid {
						break
					}
				}
			}
			if !valid {
				t.Fatalf("AC invalid span [%d:%d]", acPos, acPos+acLen)
			}
		}

		t.Cover("teddy_hit", 20, wantPos >= 0)
		t.Cover("teddy_miss", 15, wantPos < 0)
	}, homun.WithChecks(400), homun.WithPropID("simd_teddy_ac_diff"))
}

func TestHomunTeddyUnicodeFoldDiff(t *testing.T) {
	alphabet := []rune("abABxyXYШерлокХолмсДжонИренαβγδεΑΒΓΔΕ ")
	runeGen := gen.OneOf(alphabet...)

	homun.Check(t, func(t *homun.T) {
		numPats := t.Draw("numPats", gen.IntRange(1, 5))
		pats := make([]string, numPats)
		for i := range numPats {
			rs := t.Draw("pat", gen.SliceOf(runeGen, 2, 8))
			pats[i] = string(rs)
		}
		hRunes := t.Draw("haystack", gen.SliceOf(runeGen, 0, 80))
		haystack := []byte(string(hRunes))
		if t.Draw("inject", gen.Bool()) {
			p := []rune(pats[t.Draw("pick", gen.IntRange(0, numPats-1))])
			flipped := make([]rune, len(p))
			for i, r := range p {
				if t.Draw("flip", gen.Bool()) {
					flipped[i] = unicode.SimpleFold(r)
				} else {
					flipped[i] = r
				}
			}
			haystack = append(haystack, []byte(string(flipped))...)
		}

		wantPos := -1
		for off := 0; off < len(haystack); {
			for _, pat := range pats {
				if matchFoldRef(haystack[off:], []rune(pat)) >= 0 {
					wantPos = off
					break
				}
			}
			if wantPos >= 0 {
				break
			}
			_, sz := utf8.DecodeRune(haystack[off:])
			if sz <= 0 {
				sz = 1
			}
			off += sz
		}

		td := NewTeddyUnicodeFold(pats)
		if td == nil {
			return
		}
		gotPos, gotLen := td.Find(haystack)
		if gotPos != wantPos {
			t.Fatalf("TeddyUnicodeFold got=%d want=%d pats=%q", gotPos, wantPos, pats)
		}
		if gotPos >= 0 && (gotLen <= 0 || gotPos+gotLen > len(haystack)) {
			t.Fatalf("TeddyUnicodeFold invalid len=%d at pos=%d (len=%d)", gotLen, gotPos, len(haystack))
		}
		t.Cover("unicode_teddy_hit", 20, wantPos >= 0)
		t.Cover("unicode_teddy_miss", 10, wantPos < 0)
	}, homun.WithChecks(300), homun.WithPropID("simd_teddy_unicode_fold"))
}

func matchFoldRef(s []byte, pat []rune) int {
	off := 0
	for _, pr := range pat {
		if off >= len(s) {
			return -1
		}
		r, sz := utf8.DecodeRune(s[off:])
		if !runesFoldEqual(r, pr) {
			return -1
		}
		off += sz
	}
	return off
}
