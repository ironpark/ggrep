package index

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCacheLRUEvictionRespectsCapAndTouches(t *testing.T) {
	cacheDir := t.TempDir()

	// Create 3 separate repos sharing the same cacheDir.
	makeRepo := func(body string) string {
		r := t.TempDir()
		if err := os.WriteFile(filepath.Join(r, "main.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return r
	}
	repo1 := makeRepo("package p\nconst A = \"AlphaPayload_111111\"\n")
	repo2 := makeRepo("package p\nconst B = \"BetaPayload__222222\"\n")
	repo3 := makeRepo("package p\nconst C = \"GammaPayload_333333\"\n")

	// Build repo1 & repo2 with eviction disabled first so we can inspect single-index size.
	idx1, err := Open(context.Background(), OpenConfig{Root: repo1, CacheDir: cacheDir, MaxCacheBytes: -1})
	if err != nil {
		t.Fatalf("open repo1: %v", err)
	}
	path1 := idx1.indexPath
	size1 := idx1.Stats().IndexBytes
	_ = idx1.Close()

	idx2, err := Open(context.Background(), OpenConfig{Root: repo2, CacheDir: cacheDir, MaxCacheBytes: -1})
	if err != nil {
		t.Fatalf("open repo2: %v", err)
	}
	path2 := idx2.indexPath
	_ = idx2.Close()

	// Make repo1 older than repo2 so repo1 would be evicted first unless touched.
	tOld := time.Now().Add(-10 * time.Minute)
	tMid := time.Now().Add(-5 * time.Minute)
	for _, p := range []string{path1, path1 + ".lock", path1 + ".head"} {
		_ = os.Chtimes(p, tOld, tOld)
	}
	for _, p := range []string{path2, path2 + ".lock", path2 + ".head"} {
		_ = os.Chtimes(p, tMid, tMid)
	}

	// Re-opening repo1 triggers touchIndexLRU (> 60s old), making repo1 NEWER than repo2!
	idx1Again, err := Open(context.Background(), OpenConfig{Root: repo1, CacheDir: cacheDir, MaxCacheBytes: -1})
	if err != nil {
		t.Fatalf("reopen repo1: %v", err)
	}
	_ = idx1Again.Close()

	// Create an unrelated file in cacheDir to ensure eviction never touches non-ggrep files.
	keepUserFile := filepath.Join(cacheDir, "notes.txt")
	if err := os.WriteFile(keepUserFile, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Now build repo3 with a cap that holds ~2 indexes (size1*2 + 512 bytes) -> repo2 (oldest) should be evicted, repo1 + repo3 kept!
	capBytes := size1*2 + 512
	idx3, err := Open(context.Background(), OpenConfig{Root: repo3, CacheDir: cacheDir, MaxCacheBytes: capBytes})
	if err != nil {
		t.Fatalf("open repo3: %v", err)
	}
	path3 := idx3.indexPath
	_ = idx3.Close()

	if _, err := os.Stat(keepUserFile); err != nil {
		t.Fatalf("unrelated file should never be evicted: %v", err)
	}
	if _, err := os.Stat(resolveIndexPathForTest(path1)); err != nil {
		t.Fatalf("recently touched repo1 should be retained: %v", err)
	}
	if _, err := os.Stat(resolveIndexPathForTest(path3)); err != nil {
		t.Fatalf("newly built repo3 should be retained: %v", err)
	}
	if _, err := os.Stat(resolveIndexPathForTest(path2)); !os.IsNotExist(err) {
		t.Fatalf("oldest repo2 should have been evicted under cap %d, stat err=%v", capBytes, err)
	}
}

func resolveIndexPathForTest(indexPath string) string {
	if _, err := os.Stat(indexPath + ".head"); err == nil {
		return indexPath + ".head"
	}
	return indexPath
}
