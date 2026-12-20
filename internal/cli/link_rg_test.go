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

func TestStableGGExecutableHomebrew(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink layout test")
	}
	prefix := t.TempDir()
	if real, err := filepath.EvalSymlinks(prefix); err == nil {
		prefix = real
	}
	cellarBin := filepath.Join(prefix, "Cellar", "ggrep", "0.8.2", "bin")
	brewBin := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(cellarBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(brewBin, 0o755); err != nil {
		t.Fatal(err)
	}
	realGG := filepath.Join(cellarBin, "gg")
	if err := os.WriteFile(realGG, []byte("fake-brew-gg"), 0o755); err != nil {
		t.Fatal(err)
	}
	stableGG := filepath.Join(brewBin, "gg")
	if err := os.Symlink(filepath.Join("..", "Cellar", "ggrep", "0.8.2", "bin", "gg"), stableGG); err != nil {
		t.Fatal(err)
	}

	// 1. Invoked via /prefix/bin/gg -> preserves /prefix/bin/gg and marks isBrew=true
	got, isBrew := stableGGExecutable(stableGG)
	if !isBrew || got != stableGG {
		t.Fatalf("stableGGExecutable(%q) = (%q, %v), want (%q, true)", stableGG, got, isBrew, stableGG)
	}

	// 2. Invoked via resolved Cellar path (like Linux /proc/self/exe) -> maps back to /prefix/bin/gg
	got2, isBrew2 := stableGGExecutable(realGG)
	if !isBrew2 || got2 != stableGG {
		t.Fatalf("stableGGExecutable(%q) = (%q, %v), want (%q, true)", realGG, got2, isBrew2, stableGG)
	}
}

func TestMultiToolLinkUnlinkAndStatus(t *testing.T) {
	dir := t.TempDir()
	ggName := "gg"
	if runtime.GOOS == "windows" {
		ggName = "gg.exe"
	}
	ggExe := filepath.Join(dir, ggName)
	if err := os.WriteFile(ggExe, []byte("fake-gg-multi"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Link all tools (with duplicate entries to verify deduplication)
	var out bytes.Buffer
	if err := linkTools(ggExe, append([]string{"rg", "fd"}, allLinkTools...), dir, false, &out); err != nil {
		t.Fatalf("linkTools(all) failed: %v", err)
	}
	for _, tool := range allLinkTools {
		p := filepath.Join(dir, toolBinaryName(tool))
		if !isLinkedToGG(p, ggExe) {
			t.Fatalf("expected %s to be linked to %s", p, ggExe)
		}
	}

	// 2. Status reports every tool as linked -> gg
	out.Reset()
	if err := linkStatus(ggExe, dir, &out); err != nil {
		t.Fatalf("linkStatus failed: %v", err)
	}
	statusStr := out.String()
	for _, tool := range allLinkTools {
		if !strings.Contains(statusStr, tool) || !strings.Contains(statusStr, "linked -> gg") {
			t.Fatalf("unexpected linkStatus output:\n%s", statusStr)
		}
	}

	// 3. Unlink subset (grep, find) while leaving others intact
	out.Reset()
	if err := unlinkTools(ggExe, []string{"grep", "find"}, dir, &out); err != nil {
		t.Fatalf("unlinkTools(grep,find) failed: %v", err)
	}
	for _, removed := range []string{"grep", "find"} {
		if _, err := os.Lstat(filepath.Join(dir, toolBinaryName(removed))); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, err=%v", removed, err)
		}
	}
	for _, kept := range []string{"rg", "egrep", "fgrep", "fd"} {
		if !isLinkedToGG(filepath.Join(dir, toolBinaryName(kept)), ggExe) {
			t.Fatalf("expected %s to remain linked", kept)
		}
	}

	// 4. Refuse to overwrite an unrelated fd binary unless force=true
	fdPath := filepath.Join(dir, toolBinaryName("fd"))
	if err := os.Remove(fdPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fdPath, []byte("real-fd-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkTools(ggExe, []string{"fd"}, dir, false, &out); err == nil || !strings.Contains(err.Error(), "--force-link") {
		t.Fatalf("expected conflict error mentioning --force-link, got: %v", err)
	}
	// Status reports "other binary" for fd
	out.Reset()
	if err := linkStatus(ggExe, dir, &out); err != nil {
		t.Fatalf("linkStatus failed: %v", err)
	}
	if !strings.Contains(out.String(), "other binary") {
		t.Fatalf("expected 'other binary' in status:\n%s", out.String())
	}

	// 5. Force-link replaces fd, then unlink-all cleans up everything
	if err := linkTools(ggExe, []string{"fd"}, dir, true, &out); err != nil {
		t.Fatalf("force linkTools(fd) failed: %v", err)
	}
	if err := unlinkTools(ggExe, allLinkTools, dir, &out); err != nil {
		t.Fatalf("unlinkTools(all) failed: %v", err)
	}
	for _, tool := range allLinkTools {
		if _, err := os.Lstat(filepath.Join(dir, toolBinaryName(tool))); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed after unlink-all, err=%v", tool, err)
		}
	}
}

func TestMultiToolLinkFlagsParse(t *testing.T) {
	opts, err := ParseArgs([]string{"--link-grep", "--link-find", "--link-fd=/tmp/bin", "--force-link"})
	if err != nil {
		t.Fatalf("ParseArgs failed: %v", err)
	}
	if len(opts.LinkTools) != 3 || opts.LinkTools[0] != "grep" || opts.LinkTools[1] != "find" || opts.LinkTools[2] != "fd" {
		t.Fatalf("unexpected LinkTools: %v", opts.LinkTools)
	}
	if opts.LinkRgDir != "/tmp/bin" || !opts.ForceRg {
		t.Fatalf("unexpected LinkRgDir=%q ForceRg=%v", opts.LinkRgDir, opts.ForceRg)
	}

	opts, err = ParseArgs([]string{"--link=rg,fd,grep", "--link-dir", "/tmp/mybin"})
	if err != nil {
		t.Fatalf("ParseArgs(--link=...) failed: %v", err)
	}
	if len(opts.LinkTools) != 3 || opts.LinkRgDir != "/tmp/mybin" {
		t.Fatalf("unexpected opts: %+v", opts)
	}

	opts, err = ParseArgs([]string{"--link-all"})
	if err != nil || len(opts.LinkTools) != len(allLinkTools) {
		t.Fatalf("ParseArgs(--link-all) = %v, err=%v", opts.LinkTools, err)
	}

	opts, err = ParseArgs([]string{"--unlink=rg,fd", "--link-status=/tmp/mybin"})
	if err != nil || len(opts.UnlinkTools) != 2 || !opts.LinkStatus || opts.LinkRgDir != "/tmp/mybin" {
		t.Fatalf("ParseArgs(--unlink=..., --link-status) = %+v, err=%v", opts, err)
	}

	if _, err := ParseArgs([]string{"--link=unknown"}); err == nil {
		t.Fatal("expected error for unsupported link target")
	}

	var out, errBuf bytes.Buffer
	if code := Run([]string{"--link-fd", "--unlink-grep"}, nil, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 when combining --link* and --unlink*, got %d", code)
	}
}
