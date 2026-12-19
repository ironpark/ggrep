package cli

import (
	"path/filepath"
	"runtime"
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
