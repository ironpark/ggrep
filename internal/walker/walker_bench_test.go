package walker

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkDirSlabReadDir(b *testing.B) {
	dir := b.TempDir()
	for i := range 64 {
		name := fmt.Sprintf("file_%02d.go", i)
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			b.Fatal(err)
		}
	}

	b.Run("DirSlab", func(b *testing.B) {
		var slab DirSlab
		// Warm slab buffers once
		if _, err := slab.ReadDir(dir); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			n, err := slab.ReadDir(dir)
			if err != nil || n != 64 {
				b.Fatalf("ReadDir: n=%d err=%v", n, err)
			}
			for i := range n {
				_ = slab.Name(i)
				_ = slab.Kind(i)
			}
		}
	})

	b.Run("Stdlib_OpenReadDir", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			f, err := os.Open(dir)
			if err != nil {
				b.Fatal(err)
			}
			ents, err := f.ReadDir(-1)
			_ = f.Close()
			if err != nil || len(ents) != 64 {
				b.Fatalf("ReadDir: n=%d err=%v", len(ents), err)
			}
		}
	})
}
