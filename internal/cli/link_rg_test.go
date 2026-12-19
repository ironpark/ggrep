package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLinkAndUnlinkRgLifecycle(t *testing.T) {
	dir := t.TempDir()
	ggName := "gg"
	if runtime.GOOS == "windows" {
		ggName = "gg.exe"
	}
	ggExe := filepath.Join(dir, ggName)
	if err := os.WriteFile(ggExe, []byte("fake-gg-binary-content"), 0o755); err != nil {
		t.Fatal(err)
	}
	rgPath := filepath.Join(dir, rgBinaryName())

	// 1. Fresh link succeeds
	var out bytes.Buffer
	if err := linkRg(ggExe, dir, false, &out); err != nil {
		t.Fatalf("linkRg failed: %v", err)
	}
	if !isLinkedToGG(rgPath, ggExe) {
		t.Fatalf("expected %s to be linked to %s", rgPath, ggExe)
	}

	// 2. Re-linking is idempotent without --force-rg
	out.Reset()
	if err := linkRg(ggExe, dir, false, &out); err != nil {
		t.Fatalf("idempotent linkRg failed: %v", err)
	}

	// 3. Unlinking removes the link cleanly
	out.Reset()
	if err := unlinkRg(ggExe, dir, &out); err != nil {
		t.Fatalf("unlinkRg failed: %v", err)
	}
	if _, err := os.Lstat(rgPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, stat err=%v", rgPath, err)
	}

	// 4. Second unlink is idempotent
	out.Reset()
	if err := unlinkRg(ggExe, dir, &out); err != nil {
		t.Fatalf("idempotent unlinkRg failed: %v", err)
	}

	// 5. Refuse to overwrite an unrelated real rg binary unless force=true
	if err := os.WriteFile(rgPath, []byte("real-ripgrep-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkRg(ggExe, dir, false, &out); err == nil || !strings.Contains(err.Error(), "--force-rg") {
		t.Fatalf("expected conflict error mentioning --force-rg, got: %v", err)
	}

	// 6. Refuse to unlink an unrelated real rg binary
	if err := unlinkRg(ggExe, dir, &out); err == nil || !strings.Contains(err.Error(), "not linked to gg") {
		t.Fatalf("expected unlink refusal for unrelated rg, got: %v", err)
	}

	// 7. force=true replaces the unrelated rg binary
	out.Reset()
	if err := linkRg(ggExe, dir, true, &out); err != nil {
		t.Fatalf("force linkRg failed: %v", err)
	}
	if !isLinkedToGG(rgPath, ggExe) {
		t.Fatalf("expected %s to be linked to %s after force", rgPath, ggExe)
	}

	// 8. Clean unlink after forced replace
	if err := unlinkRg(ggExe, dir, &out); err != nil {
		t.Fatalf("final unlinkRg failed: %v", err)
	}
}

func TestLinkRgFlagsParse(t *testing.T) {
	opts, err := ParseArgs([]string{"--link-rg"})
	if err != nil || !opts.LinkRg || opts.LinkRgDir != "" {
		t.Fatalf("ParseArgs(--link-rg) = %+v, err=%v", opts, err)
	}

	opts, err = ParseArgs([]string{"--link-rg=/tmp/custom-bin", "--force-rg"})
	if err != nil || !opts.LinkRg || opts.LinkRgDir != "/tmp/custom-bin" || !opts.ForceRg {
		t.Fatalf("ParseArgs(--link-rg=..., --force-rg) = %+v, err=%v", opts, err)
	}

	opts, err = ParseArgs([]string{"--unlink-rg=/tmp/custom-bin"})
	if err != nil || !opts.UnlinkRg || opts.LinkRgDir != "/tmp/custom-bin" {
		t.Fatalf("ParseArgs(--unlink-rg=...) = %+v, err=%v", opts, err)
	}

	var out, errBuf bytes.Buffer
	if code := Run([]string{"--link-rg", "--unlink-rg"}, nil, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 when combining --link-rg and --unlink-rg, got %d", code)
	}
}

func TestLinkRgCrossDirAndSelfGuard(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	ggName := "gg"
	if runtime.GOOS == "windows" {
		ggName = "gg.exe"
	}
	ggExe := filepath.Join(srcDir, ggName)
	if err := os.WriteFile(ggExe, []byte("fake-gg-binary-crossdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := linkRg(ggExe, dstDir, false, &out); err != nil {
		t.Fatalf("cross-dir linkRg failed: %v", err)
	}
	rgPath := filepath.Join(dstDir, rgBinaryName())
	if !isLinkedToGG(rgPath, ggExe) {
		t.Fatalf("expected cross-dir %s linked to %s", rgPath, ggExe)
	}
	if err := unlinkRg(ggExe, dstDir, &out); err != nil {
		t.Fatalf("cross-dir unlinkRg failed: %v", err)
	}

	// Self-link guard: if the executable itself were named rg, refuse to link/unlink onto itself.
	selfRg := filepath.Join(srcDir, rgBinaryName())
	if err := os.WriteFile(selfRg, []byte("self-rg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkRg(selfRg, srcDir, true, &out); err == nil || !strings.Contains(err.Error(), "onto itself") {
		t.Fatalf("expected self-link refusal, got: %v", err)
	}
	if err := unlinkRg(selfRg, srcDir, &out); err == nil || !strings.Contains(err.Error(), "active gg executable") {
		t.Fatalf("expected self-unlink refusal, got: %v", err)
	}
}
