package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCanUseCLICacheRootGuard(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Dir(dir)
	for filepath.Dir(root) != root {
		root = filepath.Dir(root)
	}

	if _, reason, ok := canUseCLICache(Options{}, []string{root}, false); ok || reason != "refuse-auto-index-root" {
		t.Fatalf("expected auto-index to refuse filesystem root %q, got ok=%v reason=%q", root, ok, reason)
	}
	if _, _, ok := canUseCLICache(Options{}, []string{root}, true); !ok {
		t.Fatalf("expected explicit --cache to allow root %q", root)
	}
	if _, _, ok := canUseCLICache(Options{}, []string{dir}, false); !ok {
		t.Fatalf("expected auto-index to allow non-root temp dir %q", dir)
	}
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(dir)
		driveRoot := vol + `\`
		if _, reason, ok := canUseCLICache(Options{}, []string{driveRoot}, false); ok || reason != "refuse-auto-index-root" {
			t.Fatalf("expected auto-index to refuse Windows drive root %q, got ok=%v reason=%q", driveRoot, ok, reason)
		}
	}
}

func TestCacheExplicitDotPathPrefixAndContextSepParity(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "a.md"), []byte("line1\nneedleA\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "b.md"), []byte("top\nneedleB\nbottom\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	// 1. Explicit "." must produce identical "./docs/..." (or ".\docs\..." on Windows) prefix with and without --cache.
	var rawOut, rawErr, cacheOut, cacheErr bytes.Buffer
	if code := Run([]string{"--sort", "path", "-n", "needleA", "."}, nil, &rawOut, &rawErr); code != 0 {
		t.Fatalf("uncached run failed: code=%d err=%s", code, rawErr.String())
	}
	if code := Run([]string{"--cache", "--cache-dir", cacheDir, "--sort", "path", "-n", "needleA", "."}, nil, &cacheOut, &cacheErr); code != 0 {
		t.Fatalf("cached run failed: code=%d err=%s", code, cacheErr.String())
	}
	wantPrefix := "." + string(os.PathSeparator) + "docs" + string(os.PathSeparator) + "a.md:"
	if !strings.HasPrefix(rawOut.String(), wantPrefix) {
		t.Fatalf("uncached output %q missing expected prefix %q", rawOut.String(), wantPrefix)
	}
	if rawOut.String() != cacheOut.String() {
		t.Fatalf("cached vs uncached explicit '.' mismatch:\nraw  =%q\ncache=%q", rawOut.String(), cacheOut.String())
	}

	// 2. Implicit "." (no path arg) must omit the leading "./" in both modes.
	rawOut.Reset()
	cacheOut.Reset()
	if code := Run([]string{"--sort", "path", "-n", "needleA"}, nil, &rawOut, &rawErr); code != 0 {
		t.Fatalf("implicit uncached run failed: code=%d", code)
	}
	if code := Run([]string{"--cache", "--cache-dir", cacheDir, "--sort", "path", "-n", "needleA"}, nil, &cacheOut, &cacheErr); code != 0 {
		t.Fatalf("implicit cached run failed: code=%d", code)
	}
	if rawOut.String() != cacheOut.String() || strings.HasPrefix(cacheOut.String(), "."+string(os.PathSeparator)) {
		t.Fatalf("implicit '.' mismatch:\nraw  =%q\ncache=%q", rawOut.String(), cacheOut.String())
	}

	// 3. Inter-file "--" context separator in non-heading mode with -C 1 across two files.
	rawOut.Reset()
	cacheOut.Reset()
	if code := Run([]string{"--no-heading", "--sort", "path", "-C", "1", "-n", "needle", "."}, nil, &rawOut, &rawErr); code != 0 {
		t.Fatalf("-C 1 uncached run failed: code=%d err=%s", code, rawErr.String())
	}
	if code := Run([]string{"--cache", "--cache-dir", cacheDir, "--no-heading", "--sort", "path", "-C", "1", "-n", "needle", "."}, nil, &cacheOut, &cacheErr); code != 0 {
		t.Fatalf("-C 1 cached run failed: code=%d err=%s", code, cacheErr.String())
	}
	if !strings.Contains(rawOut.String(), "\n--\n") {
		t.Fatalf("expected inter-file '--' context separator between docs/a.md and docs/b.md, got:\n%s", rawOut.String())
	}
	if rawOut.String() != cacheOut.String() {
		t.Fatalf("-C 1 cached vs uncached mismatch:\nraw  =%q\ncache=%q", rawOut.String(), cacheOut.String())
	}
}
