package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ggrep-cli-test-cache-*")
	if err == nil {
		prevCache := os.Getenv("GGREP_CACHE_DIR")
		prevCfg := os.Getenv("GGREP_CONFIG_PATH")
		prevMode := os.Getenv("GGREP_MODE")
		prevTrust := os.Getenv("GGREP_TRUST_INDEX")
		prevBG := os.Getenv("GGREP_CACHE_BG")
		_ = os.Setenv("GGREP_CACHE_DIR", dir)
		_ = os.Setenv("GGREP_CONFIG_PATH", filepath.Join(dir, "nonexistent-config"))
		_ = os.Setenv("GGREP_MODE", "")
		_ = os.Setenv("GGREP_TRUST_INDEX", "")
		_ = os.Setenv("GGREP_CACHE_BG", "0")
		code := m.Run()
		_ = os.Setenv("GGREP_CACHE_DIR", prevCache)
		_ = os.Setenv("GGREP_CONFIG_PATH", prevCfg)
		_ = os.Setenv("GGREP_MODE", prevMode)
		_ = os.Setenv("GGREP_TRUST_INDEX", prevTrust)
		_ = os.Setenv("GGREP_CACHE_BG", prevBG)
		_ = os.RemoveAll(dir)
		os.Exit(code)
	}
	os.Exit(m.Run())
}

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
	if code := Run([]string{"--no-cache", "--sort", "path", "-n", "needleA", "."}, nil, &rawOut, &rawErr); code != 0 {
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
	if code := Run([]string{"--no-cache", "--sort", "path", "-n", "needleA"}, nil, &rawOut, &rawErr); code != 0 {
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
	if code := Run([]string{"--no-cache", "--no-heading", "--sort", "path", "-C", "1", "-n", "needle", "."}, nil, &rawOut, &rawErr); code != 0 {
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

func TestCacheEnvDirAndClear(t *testing.T) {
	repo := t.TempDir()
	envCache := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("env_cache_needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GGREP_CACHE_DIR", envCache)

	var out, errBuf bytes.Buffer
	if code := Run([]string{"--cache", "env_cache_needle", repo}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("gg --cache failed: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "env_cache_needle") {
		t.Fatalf("unexpected output: %q", out.String())
	}

	removed, _, dir, err := clearCache("")
	if err != nil {
		t.Fatalf("clearCache failed: %v", err)
	}
	if dir != envCache || removed == 0 {
		t.Fatalf("clearCache() = (removed=%d, dir=%q), want removed>0 dir=%q", removed, dir, envCache)
	}
}

func TestResolveCacheEnabledDefaultAndOverrides(t *testing.T) {
	t.Setenv("GGREP_CACHE", "")
	if enabled, explicit := resolveCacheEnabled(nil, false); !enabled || explicit {
		t.Fatalf("default resolveCacheEnabled(nil, false) = (%v, %v), want (true, false)", enabled, explicit)
	}
	for _, offVal := range []string{"0", "false", "FALSE", "no", "off"} {
		t.Setenv("GGREP_CACHE", offVal)
		if enabled, explicit := resolveCacheEnabled(nil, false); enabled || explicit {
			t.Fatalf("GGREP_CACHE=%q resolveCacheEnabled(nil, false) = (%v, %v), want (false, false)", offVal, enabled, explicit)
		}
	}
	for _, onVal := range []string{"1", "true", "TRUE", "yes", "on"} {
		t.Setenv("GGREP_CACHE", onVal)
		if enabled, explicit := resolveCacheEnabled(nil, false); !enabled || explicit {
			t.Fatalf("GGREP_CACHE=%q resolveCacheEnabled(nil, false) = (%v, %v), want (true, false)", onVal, enabled, explicit)
		}
	}
	t.Setenv("GGREP_CACHE", "0")
	on := true
	if enabled, explicit := resolveCacheEnabled(&on, false); !enabled || !explicit {
		t.Fatalf("explicit --cache should override GGREP_CACHE=0, got (%v, %v)", enabled, explicit)
	}
	t.Setenv("GGREP_CACHE", "1")
	off := false
	if enabled, explicit := resolveCacheEnabled(&off, false); enabled || !explicit {
		t.Fatalf("explicit --no-cache should override GGREP_CACHE=1, got (%v, %v)", enabled, explicit)
	}
}

func TestConfigFileIntegration(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config")
	cfgCacheDir := filepath.Join(t.TempDir(), "cfg-cache")
	content := "[cache]\nenabled = false\ndir = \"" + filepath.ToSlash(cfgCacheDir) + "\"\n\n[rg]\nsmart-case = true\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GGREP_CONFIG_PATH", cfgPath)
	t.Setenv("GGREP_CACHE", "")
	t.Setenv("GGREP_CACHE_DIR", "")

	// [cache].enabled = false applies when env & flag are unset.
	if enabled, explicit := resolveCacheEnabled(nil, false); enabled || explicit {
		t.Fatalf("expected config enabled=false, got (%v, %v)", enabled, explicit)
	}
	// --no-config ignores [cache].enabled = false.
	if enabled, explicit := resolveCacheEnabled(nil, true); !enabled || explicit {
		t.Fatalf("expected --no-config to fall back to default true, got (%v, %v)", enabled, explicit)
	}
	// GGREP_CACHE=1 overrides config enabled=false.
	t.Setenv("GGREP_CACHE", "1")
	if enabled, explicit := resolveCacheEnabled(nil, false); !enabled || explicit {
		t.Fatalf("expected GGREP_CACHE=1 to override config, got (%v, %v)", enabled, explicit)
	}

	// [rg].smart-case = true applies via ParseArgs unless --no-config is set.
	opts, err := ParseArgs([]string{"needle"})
	if err != nil {
		t.Fatalf("ParseArgs failed: %v", err)
	}
	if !opts.SmartCase {
		t.Fatalf("expected [rg] smart-case=true from config file")
	}

	optsNoCfg, err := ParseArgs([]string{"--no-config", "needle"})
	if err != nil {
		t.Fatalf("ParseArgs(--no-config) failed: %v", err)
	}
	if optsNoCfg.SmartCase {
		t.Fatalf("expected --no-config to ignore [rg] smart-case=true")
	}
}

func TestFilesCacheParityAndFreshness(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	for rel, body := range map[string]string{
		"a.go":             "package main\n",
		"sub/b.go":         "package sub\n",
		"sub/deep/c.txt":   "hello\n",
		"sub/deep/bin.dat": "\x00\x01\x02binary",
	} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sortedLines := func(s string) []string {
		var out []string
		for line := range strings.SplitSeq(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
			if line != "" {
				out = append(out, line)
			}
		}
		slices.Sort(out)
		return out
	}

	// Build v3 index explicitly via --cache --files.
	var buildOut, buildErr bytes.Buffer
	if code := Run([]string{"--cache", "--cache-dir", cacheDir, "--files", repo}, nil, &buildOut, &buildErr); code != 0 {
		t.Fatalf("initial cached --files failed: code=%d err=%s", code, buildErr.String())
	}

	// Compare cached vs uncached --files across filter combinations.
	queries := [][]string{
		{"--files", repo},
		{"--files", "-t", "go", repo},
		{"--files", "-g", "!**/deep/**", repo},
		{"--files", "-g", "!sub/deep/**", repo},
		{"--files", "--max-depth", "2", repo},
	}
	for _, q := range queries {
		var rawOut, rawErr, cacOut, cacErr bytes.Buffer
		rc1 := Run(append([]string{"--no-cache"}, q...), nil, &rawOut, &rawErr)
		rc2 := Run(append([]string{"--cache", "--cache-dir", cacheDir}, q...), nil, &cacOut, &cacErr)
		if rc1 != rc2 {
			t.Fatalf("query %v exit code mismatch: raw=%d cache=%d", q, rc1, rc2)
		}
		gotRaw := sortedLines(rawOut.String())
		gotCac := sortedLines(cacOut.String())
		if !slices.Equal(gotRaw, gotCac) {
			t.Fatalf("query %v mismatch:\nraw  =%v\ncache=%v", q, gotRaw, gotCac)
		}
	}

	// Adding a new file must be visible immediately (WalkCachedTree falls back to live walk).
	if err := os.WriteFile(filepath.Join(repo, "sub", "brand_new.go"), []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var freshOut, freshErr bytes.Buffer
	if code := Run([]string{"--cache", "--cache-dir", cacheDir, "--files", repo}, nil, &freshOut, &freshErr); code != 0 {
		t.Fatalf("fresh --files failed: code=%d err=%s", code, freshErr.String())
	}
	if !strings.Contains(freshOut.String(), "brand_new.go") {
		t.Fatalf("expected brand_new.go in cached --files output, got:\n%s", freshOut.String())
	}
}

func TestTrustIndexAcrossModesAndConfig(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "alpha.txt"), []byte("initial_trust_token\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Build base indexes explicitly for both default (rg/fd) and hidden+no-ignore (grep/find) scopes.
	var out, errBuf bytes.Buffer
	if code := Run([]string{"--cache", "--cache-dir", cacheDir, "initial_trust_token", repo}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("initial rg build failed: code=%d err=%s", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"--grep", "--cache", "--cache-dir", cacheDir, "-r", "initial_trust_token", repo}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("initial grep build failed: code=%d err=%s", code, errBuf.String())
	}

	// Add a brand new file after the indexes were built.
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(repo, "brand_new.txt"), []byte("unseen_under_trust_token\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Default strict mode must immediately find the new file (and persist delta for both scopes).
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"--cache", "--cache-dir", cacheDir, "unseen_under_trust_token", repo}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("strict rg mode failed to find new file: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "brand_new.txt") {
		t.Fatalf("expected brand_new.txt in strict rg search, got: %s", out.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"--grep", "--cache", "--cache-dir", cacheDir, "-r", "unseen_under_trust_token", repo}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("strict grep mode failed to find new file: code=%d err=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "brand_new.txt") {
		t.Fatalf("expected brand_new.txt in strict grep search, got: %s", out.String())
	}

	// Add another file AFTER the strict run persisted delta.
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(repo, "post_delta.txt"), []byte("skipped_by_trust_mode\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. --trust-index skips refresh, so post_delta.txt is NOT seen yet across gg, --files, --grep, --find, --fd.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"rg", []string{"--cache", "--trust-index", "--cache-dir", cacheDir, "skipped_by_trust_mode", repo}},
		{"grep", []string{"--grep", "--cache", "--trust-index", "--cache-dir", cacheDir, "-r", "skipped_by_trust_mode", repo}},
	} {
		out.Reset()
		errBuf.Reset()
		code := Run(tc.args, nil, &out, &errBuf)
		if code == 0 || strings.Contains(out.String(), "post_delta.txt") {
			t.Fatalf("%s --trust-index unexpectedly saw unindexed post_delta.txt (code=%d out=%q)", tc.name, code, out.String())
		}
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"files", []string{"--cache", "--trust-index", "--cache-dir", cacheDir, "--files", repo}},
		{"fd", []string{"--fd", "--cache", "--trust-index", "--cache-dir", cacheDir, ".", repo}},
		{"find", []string{"--find", "--cache", "--trust-index", "--cache-dir", cacheDir, repo}},
	} {
		out.Reset()
		errBuf.Reset()
		code := Run(tc.args, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("%s --trust-index failed: code=%d err=%s", tc.name, code, errBuf.String())
		}
		if strings.Contains(out.String(), "post_delta.txt") {
			t.Fatalf("%s --trust-index unexpectedly listed post_delta.txt: %s", tc.name, out.String())
		}
		if !strings.Contains(out.String(), "brand_new.txt") {
			t.Fatalf("%s --trust-index missed delta entry brand_new.txt: %s", tc.name, out.String())
		}
	}

	// 3. GGREP_TRUST_INDEX=1 and [cache].trust = true resolution.
	t.Setenv("GGREP_TRUST_INDEX", "1")
	if !resolveTrustIndex(false, false) {
		t.Fatalf("expected resolveTrustIndex=true for GGREP_TRUST_INDEX=1")
	}
	t.Setenv("GGREP_TRUST_INDEX", "")
	cfgPath := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(cfgPath, []byte("[cache]\ntrust = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GGREP_CONFIG_PATH", cfgPath)
	if !resolveTrustIndex(false, false) {
		t.Fatalf("expected resolveTrustIndex=true for [cache].trust=true")
	}
	if resolveTrustIndex(false, true) {
		t.Fatalf("expected resolveTrustIndex=false with --no-config")
	}
}

func TestDetachedBackgroundIndexBuildEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real binary background build test in -short mode")
	}
	binName := "gg"
	if runtime.GOOS == "windows" {
		binName = "gg.exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, "../../cmd/gg")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build cmd/gg failed: %v\n%s", err, string(out))
	}

	repo := t.TempDir()
	cacheDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("detached_bg_magic_needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := append(os.Environ(),
		"GGREP_CACHE=1",
		"GGREP_CACHE_BG=1",
		"GGREP_CACHE_DIR="+cacheDir,
		"GGREP_TRUST_INDEX=0",
		"GGREP_CONFIG_PATH="+filepath.Join(t.TempDir(), "missing-config"),
	)

	// 1. Cold run: must return match immediately without hanging on stdout/stderr pipe,
	//    while spawning a detached background builder.
	cmd := exec.Command(binPath, "-n", "detached_bg_magic_needle", repo)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("cold bg search failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "detached_bg_magic_needle") {
		t.Fatalf("cold bg search missed needle: %s", string(out))
	}

	// 2. Poll until detached background builder publishes the .idx file.
	deadline := time.Now().Add(10 * time.Second)
	foundIdx := false
	for time.Now().Before(deadline) {
		ents, _ := os.ReadDir(cacheDir)
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".idx") {
				foundIdx = true
				break
			}
		}
		if foundIdx {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !foundIdx {
		t.Fatalf("detached background builder did not produce .idx in %s within timeout", cacheDir)
	}

	// 3. Second run must hit the background-built index cleanly.
	cmd2 := exec.Command(binPath, "--debug", "-n", "detached_bg_magic_needle", repo)
	cmd2.Env = env
	out2, err := cmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("warm search failed: %v\n%s", err, string(out2))
	}
	if !strings.Contains(string(out2), "detached_bg_magic_needle") {
		t.Fatalf("warm search missed needle: %s", string(out2))
	}
	if strings.Contains(string(out2), "spawned background index builder") {
		t.Fatalf("warm search should have hit existing .idx without respawning bg builder:\n%s", string(out2))
	}
}
