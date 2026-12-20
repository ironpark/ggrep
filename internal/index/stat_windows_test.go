//go:build windows

package index

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ironpark/ggrep/internal/matcher"
)

// TestWindowsSameSizeSameMtimeOverwriteDetected verifies that NTFS ChangeTime (CtimeNs)
// detects an in-place overwrite whose size and LastWriteTime are restored to identical values.
func TestWindowsSameSizeSameMtimeOverwriteDetected(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	p := filepath.Join(repo, "a.txt")

	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.WriteFile(p, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	// Sleep briefly so NTFS ChangeTime advances cleanly past build time.
	time.Sleep(30 * time.Millisecond)

	idx, err := Open(context.Background(), OpenConfig{
		Root:        repo,
		CacheDir:    cacheDir,
		RefreshMode: RefreshStrict,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()

	// Overwrite with identical 11-byte size and restore identical mtime.
	time.Sleep(30 * time.Millisecond)
	if err := os.WriteFile(p, []byte("needle here"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}

	// Re-open or refresh strictly: NTFS ChangeTime changed, so "needle" must not be pruned!
	m, err := matcher.Compile(matcher.Config{Patterns: []string{"needle"}, FixedStrings: true})
	if err != nil {
		t.Fatalf("matcher.Compile: %v", err)
	}
	cands, _, err := idx.Candidates(context.Background(), CompileMatcherQuery(m), CandidateOptions{})
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !slices.Contains(cands, "a.txt") {
		t.Fatalf("expected a.txt to be detected via NTFS ChangeTime on same-size same-mtime overwrite, got candidates=%v", cands)
	}
}
