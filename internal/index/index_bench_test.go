package index

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ironpark/ggrep/internal/matcher"
)

func BenchmarkPostingEncodeDecode(b *testing.B) {
	const fileCount = 80000
	sparse := make([]uint32, 2000)
	for i := range sparse {
		sparse[i] = uint32(i * 37)
	}
	dense := make([]uint32, 20000)
	for i := range dense {
		dense[i] = uint32(i * 4)
	}

	b.Run("Encode_Varint_2k", func(b *testing.B) {
		var dst []byte
		b.ReportAllocs()
		for b.Loop() {
			dst, _ = encodePostings(sparse, fileCount, dst)
		}
	})
	b.Run("Decode_Varint_2k", func(b *testing.B) {
		blob, enc := encodePostings(sparse, fileCount, nil)
		var dst []uint32
		b.ReportAllocs()
		for b.Loop() {
			var err error
			dst, err = decodePostings(blob, enc, fileCount, dst)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Encode_Bitset_20k", func(b *testing.B) {
		var dst []byte
		b.ReportAllocs()
		for b.Loop() {
			dst, _ = encodePostings(dense, fileCount, dst)
		}
	})
	b.Run("Decode_Bitset_20k", func(b *testing.B) {
		blob, enc := encodePostings(dense, fileCount, nil)
		var dst []uint32
		b.ReportAllocs()
		for b.Loop() {
			var err error
			dst, err = decodePostings(blob, enc, fileCount, dst)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkBloom4Gram64KB(b *testing.B) {
	data := bytes.Repeat([]byte("static int acpi_suspend_lowlevel(void) { return pm_resume_dev(); }\n"), 1024)
	var scratch []byte

	b.Run("Build_64KB", func(b *testing.B) {
		b.SetBytes(int64(len(data)))
		b.ReportAllocs()
		for b.Loop() {
			_, _ = build4GramBloom(data, &scratch, nil)
		}
	})

	bloom, _ := build4GramBloom(data, &scratch, nil)
	grams := []uint32{
		('p' << 24) | ('m' << 16) | ('_' << 8) | 'r',
		('m' << 24) | ('_' << 16) | ('r' << 8) | 'e',
		('_' << 24) | ('r' << 16) | ('e' << 8) | 's',
	}
	b.Run("Probe_3Grams", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !bloomMayContainAll(bloom, grams) {
				b.Fatal("expected hit")
			}
		}
	})
}

func BenchmarkIndexCandidatesManual(b *testing.B) {
	ctx := context.Background()
	repo := b.TempDir()
	cacheDir := b.TempDir()
	for i := range 200 {
		var body string
		if i == 42 || i == 137 {
			body = "package p\nfunc AcpiSuspendLowlevel() { PM_RESUME() }\n"
		} else {
			body = fmt.Sprintf("package p\nfunc helper_%03d(x int) int { return x + %d }\n", i, i)
		}
		if err := os.WriteFile(filepath.Join(repo, fmt.Sprintf("file_%03d.go", i)), []byte(body), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	idx, err := Open(ctx, OpenConfig{
		Root:         repo,
		CacheDir:     cacheDir,
		RefreshMode:  RefreshManual,
		ForceRebuild: true,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer idx.Close()

	m, err := matcher.Compile(matcher.Config{Patterns: []string{"PM_RESUME"}})
	if err != nil {
		b.Fatal(err)
	}
	q := CompileMatcherQuery(m)

	b.ReportAllocs()
	for b.Loop() {
		cands, pruned, err := idx.Candidates(ctx, q, CandidateOptions{})
		if err != nil || !pruned || len(cands) != 2 {
			b.Fatalf("unexpected candidates: len=%d pruned=%v err=%v", len(cands), pruned, err)
		}
	}
}
