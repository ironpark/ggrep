//go:build windows

package index_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/ggrep/internal/index"
	"github.com/ironpark/ggrep/internal/matcher"
)

func TestWindowsIndexMmapGenerationRotation(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cacheDir := t.TempDir()
	mustWriteFile(t, filepath.Join(repo, "alpha.txt"), "hello AlphaNeedle\n")

	idxPath := filepath.Join(cacheDir, "rot.idx")
	idx1, err := index.Open(ctx, index.OpenConfig{
		Root:        repo,
		IndexPath:   idxPath,
		RefreshMode: index.RefreshManual,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer idx1.Close()

	// Open a second reader mapping generation 1 while idx1 compacts into generation 2.
	idx2, err := index.Open(ctx, index.OpenConfig{
		Root:                repo,
		IndexPath:           idxPath,
		RefreshMode:         index.RefreshManual,
		TrustExistingOnOpen: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	mustWriteFile(t, filepath.Join(repo, "beta.txt"), "hello AlphaNeedle\n")
	if err := idx1.Compact(ctx); err != nil {
		t.Fatalf("Compact with active concurrent mapped reader failed: %v", err)
	}

	m, _ := matcher.Compile(matcher.Config{Patterns: []string{"AlphaNeedle"}})
	q := index.CompileMatcherQuery(m)

	// idx1 sees both files on generation 2.
	c1, _, err := idx1.Candidates(ctx, q, index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c1, []string{"alpha.txt", "beta.txt"}) {
		t.Fatalf("idx1 candidates = %v, want [alpha.txt beta.txt]", c1)
	}

	// idx2 still safely serves generation 1 while mapped.
	c2, _, err := idx2.Candidates(ctx, q, index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c2, []string{"alpha.txt"}) {
		t.Fatalf("idx2 candidates = %v, want [alpha.txt]", c2)
	}
	_ = idx2.Close()

	// After a subsequent Compact with no stale reader pinning generation 1, only 1 generation remains.
	if err := idx1.Compact(ctx); err != nil {
		t.Fatalf("second Compact failed: %v", err)
	}
	ents, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	var gens []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "rot.idx.g") && strings.HasSuffix(e.Name(), ".idx") {
			gens = append(gens, e.Name())
		}
	}
	if len(gens) != 1 {
		t.Fatalf("expected 1 live generation after prune, got %d: %v", len(gens), gens)
	}
}
