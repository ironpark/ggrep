//go:build amd64 && goexperiment.simd

package simdsearch

import (
	"bytes"
	"testing"
)

func TestAMD64DispatchTiersMatch(t *testing.T) {
	origAVX512, origAVX2 := hasAVX512, hasAVX2
	t.Cleanup(func() {
		hasAVX512, hasAVX2 = origAVX512, origAVX2
	})

	tiers := []struct {
		name   string
		avx512 bool
		avx2   bool
	}{
		{"scalar", false, false},
		{"avx2", false, origAVX2},
	}
	if origAVX512 {
		tiers = append(tiers, struct {
			name   string
			avx512 bool
			avx2   bool
		}{"avx512", true, origAVX2})
	}

	mm := NewMemmem([]byte("Sherlock"), false)
	mmFold := NewMemmem([]byte("Sherlock"), true)
	td1 := NewTeddy([][]byte{[]byte("a"), []byte("z")}, false)
	td2 := NewTeddy([][]byte{[]byte("ab"), []byte("yz")}, false)
	td3 := NewTeddy([][]byte{[]byte("TODO"), []byte("FIXME"), []byte("HACK"), []byte("BUGFIX")}, false)
	set := NewASCIISet([]byte("QXZ"))

	for _, tier := range tiers {
		t.Run(tier.name, func(t *testing.T) {
			hasAVX512, hasAVX2 = tier.avx512, tier.avx2

			for _, size := range []int{0, 1, 31, 32, 33, 63, 64, 65, 127, 128, 129, 255} {
				base := bytes.Repeat([]byte("m"), size)
				if got := IndexByte(base, 'X'); got != -1 {
					t.Fatalf("size=%d IndexByte miss=%d", size, got)
				}
				if got := IndexByte2(base, 'X', 'Y'); got != -1 {
					t.Fatalf("size=%d IndexByte2 miss=%d", size, got)
				}
				if got := IndexByte3(base, 'X', 'Y', 'Z'); got != -1 {
					t.Fatalf("size=%d IndexByte3 miss=%d", size, got)
				}
				if got := LastIndexByte(base, 'X'); got != -1 {
					t.Fatalf("size=%d LastIndexByte miss=%d", size, got)
				}
				if got := CountByte(base, 'm'); got != size {
					t.Fatalf("size=%d CountByte=%d want %d", size, got, size)
				}
				if got := IndexRange(base, '0', '9'); got != -1 {
					t.Fatalf("size=%d IndexRange miss=%d", size, got)
				}
				if got := IndexNonASCII(base); got != -1 {
					t.Fatalf("size=%d IndexNonASCII miss=%d", size, got)
				}
				if got := set.Find(base); got != -1 {
					t.Fatalf("size=%d ASCIISet miss=%d", size, got)
				}
				if size == 0 {
					continue
				}
				for _, pos := range []int{0, size / 2, size - 1} {
					b := append([]byte(nil), base...)
					b[pos] = 'Y'
					if got := IndexByte(b, 'Y'); got != pos {
						t.Fatalf("size=%d pos=%d IndexByte=%d", size, pos, got)
					}
					if got := IndexByte2(b, 'X', 'Y'); got != pos {
						t.Fatalf("size=%d pos=%d IndexByte2=%d", size, pos, got)
					}
					if got := IndexByte3(b, 'X', 'W', 'Y'); got != pos {
						t.Fatalf("size=%d pos=%d IndexByte3=%d", size, pos, got)
					}
					if got := LastIndexByte(b, 'Y'); got != pos {
						t.Fatalf("size=%d pos=%d LastIndexByte=%d", size, pos, got)
					}
					b[pos] = '7'
					if got := IndexRange(b, '0', '9'); got != pos {
						t.Fatalf("size=%d pos=%d IndexRange=%d", size, pos, got)
					}
					b[pos] = 0x90
					if got := IndexNonASCII(b); got != pos {
						t.Fatalf("size=%d pos=%d IndexNonASCII=%d", size, pos, got)
					}
					b[pos] = 'Z'
					if got := set.Find(b); got != pos {
						t.Fatalf("size=%d pos=%d ASCIISet=%d", size, pos, got)
					}
				}
			}

			// Memmem & Teddy across boundary offsets
			hay := bytes.Repeat([]byte("the quick brown fox jumps "), 12) // 312 bytes
			for _, off := range []int{0, 30, 31, 32, 62, 63, 64, 127, 128, len(hay) - 8} {
				b := append([]byte(nil), hay...)
				copy(b[off:], "Sherlock")
				if got := mm.Find(b); got != off {
					t.Fatalf("off=%d Memmem=%d", off, got)
				}
				copy(b[off:], "sHeRlOcK")
				if got := mmFold.Find(b); got != off {
					t.Fatalf("off=%d MemmemCaseFold=%d", off, got)
				}
				b2 := append([]byte(nil), hay...)
				copy(b2[off:], "TODO")
				if pos, pl := td3.Find(b2); pos != off || pl != 4 {
					t.Fatalf("off=%d td3=(%d,%d)", off, pos, pl)
				}
			}
			b1 := append([]byte(nil), hay...)
			b1[199] = 'z'
			if pos, pl := td1.Find(b1); pos != 199 || pl != 1 {
				t.Fatalf("td1=(%d,%d)", pos, pl)
			}
			b2 := append([]byte(nil), hay...)
			copy(b2[199:], "yz")
			if pos, pl := td2.Find(b2); pos != 199 || pl != 2 {
				t.Fatalf("td2=(%d,%d)", pos, pl)
			}
		})
	}
}
