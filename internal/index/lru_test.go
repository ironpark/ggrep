package index

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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

func TestParseCacheSize(t *testing.T) {
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"", 0, false},
		{"  0  ", 0, false},
		{"-1", -1, false},
		{"unlimited", -1, false},
		{"OFF", -1, false},
		{"none", -1, false},
		{"disabled", -1, false},
		{"4096", 4096, false},
		{"1024B", 1024, false},
		{"64K", 64 << 10, false},
		{"64kb", 64 << 10, false},
		{"64KiB", 64 << 10, false},
		{"512M", 512 << 20, false},
		{"2G", 2 << 30, false},
		{"2GiB", 2 << 30, false},
		{"1TB", 1 << 40, false},
		{"bad", 0, true},
		{"-5", 0, true},
		{"999999999TB", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseCacheSize(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseCacheSize(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if err == nil && got != tc.want {
			t.Errorf("ParseCacheSize(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestCacheEnvOverrides(t *testing.T) {
	customDir := t.TempDir()
	t.Setenv(EnvCacheDir, customDir)
	gotDir, err := DefaultCacheDir()
	if err != nil || gotDir != customDir {
		t.Fatalf("DefaultCacheDir() with %s = (%q, %v), want (%q, nil)", EnvCacheDir, gotDir, err, customDir)
	}

	makeRepo := func(body string) string {
		r := t.TempDir()
		if err := os.WriteFile(filepath.Join(r, "main.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return r
	}
	repo1 := makeRepo("package p\nconst A = \"EnvCapOne_111111\"\n")
	repo2 := makeRepo("package p\nconst B = \"EnvCapTwo_222222\"\n")

	// With GGREP_CACHE_MAX_SIZE=1 (1 byte), building repo2 must evict repo1.
	t.Setenv(EnvCacheMaxSize, "1")
	idx1, err := Open(context.Background(), OpenConfig{Root: repo1})
	if err != nil {
		t.Fatalf("open repo1: %v", err)
	}
	path1 := idx1.indexPath
	_ = idx1.Close()

	if filepath.Dir(path1) != customDir {
		t.Fatalf("expected index in %s, got %s", customDir, path1)
	}

	idx2, err := Open(context.Background(), OpenConfig{Root: repo2})
	if err != nil {
		t.Fatalf("open repo2: %v", err)
	}
	path2 := idx2.indexPath
	_ = idx2.Close()

	if _, err := os.Stat(resolveIndexPathForTest(path1)); !os.IsNotExist(err) {
		t.Fatalf("expected repo1 to be evicted under %s=1, stat err=%v", EnvCacheMaxSize, err)
	}
	if _, err := os.Stat(resolveIndexPathForTest(path2)); err != nil {
		t.Fatalf("expected newly built repo2 to remain: %v", err)
	}

	// With GGREP_CACHE_MAX_SIZE=unlimited, building repo1 again must keep repo2.
	t.Setenv(EnvCacheMaxSize, "unlimited")
	idx1b, err := Open(context.Background(), OpenConfig{Root: repo1})
	if err != nil {
		t.Fatalf("reopen repo1: %v", err)
	}
	_ = idx1b.Close()
	if _, err := os.Stat(resolveIndexPathForTest(path2)); err != nil {
		t.Fatalf("expected repo2 to be retained under %s=unlimited: %v", EnvCacheMaxSize, err)
	}

	// Invalid value safely falls back to DefaultMaxCacheBytes (1 GiB).
	t.Setenv(EnvCacheMaxSize, "not-a-size")
	if got := resolveMaxCacheBytes(0); got != DefaultMaxCacheBytes {
		t.Fatalf("invalid %s resolved to %d, want DefaultMaxCacheBytes (%d)", EnvCacheMaxSize, got, DefaultMaxCacheBytes)
	}
}

func TestDefaultCacheDirDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only default cache path")
	}
	t.Setenv(EnvConfigPath, filepath.Join(t.TempDir(), "nonexistent-config"))
	t.Setenv(EnvCacheDir, "")
	t.Setenv("XDG_CACHE_HOME", "")

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".cache", "ggrep", "v1")
	got, err := DefaultCacheDir()
	if err != nil || got != want {
		t.Fatalf("DefaultCacheDir() = (%q, %v), want (%q, nil)", got, err, want)
	}

	xdg := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", xdg)
	wantXDG := filepath.Join(xdg, "ggrep", "v1")
	gotXDG, err := DefaultCacheDir()
	if err != nil || gotXDG != wantXDG {
		t.Fatalf("DefaultCacheDir() with XDG_CACHE_HOME = (%q, %v), want (%q, nil)", gotXDG, err, wantXDG)
	}
}
