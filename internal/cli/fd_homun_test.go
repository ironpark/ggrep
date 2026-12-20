package cli_test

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

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"

	"github.com/ironpark/ggrep/internal/cli"
)

func normalizeFdLines(out string) []string {
	var lines []string
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		line = filepath.ToSlash(line)
		line = strings.TrimSuffix(line, "/")
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return lines
}

func TestHomunFdParityAndInvariants(t *testing.T) {
	fdBin, hasSystemFd := "", false
	if p, err := exec.LookPath("fd"); err == nil {
		// Verify it's actually sharkdp/fd (not another tool named fd)
		if ver, verr := exec.Command(p, "--version").Output(); verr == nil && strings.HasPrefix(string(ver), "fd ") {
			fdBin = p
			hasSystemFd = true
		}
	}

	// Build a rich shared fixture once so every check runs quickly against real files + .gitignore.
	root := t.TempDir()
	mustWrite := func(rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_ = os.MkdirAll(filepath.Join(root, ".git"), 0o755)
	mustWrite(".gitignore", "*.log\n!keep.log\nbuild/\n.*\n!.gitignore\n!.env\n")
	mustWrite(".env", "APP=1\n")
	mustWrite(".secret", "hidden\n")
	mustWrite("alpha.go", "package main\n")
	mustWrite("beta_test.go", strings.Repeat("x", 120))
	mustWrite("notes.txt", "hello")
	mustWrite("drop.log", "ignored log")
	mustWrite("keep.log", "kept log")
	mustWrite("build/out.go", "ignored dir file")
	mustWrite("sub/gamma.go", "package sub\n")
	mustWrite("sub/delta.md", strings.Repeat("m", 64))
	mustWrite("sub/.hidden_sub", "sub hidden")
	mustWrite("sub/deep/omega.go", "package deep\n")
	mustWrite("sub/deep/empty.txt", "")

	patGen := gen.OneOf(".", "go", "alpha|gamma", "sub", "log")
	typeGen := gen.OneOf("", "f", "d")
	extGen := gen.OneOf("", "go", "txt", "log")
	depthGen := gen.OneOf(0, 1, 2, 3)
	exclGen := gen.OneOf("", "sub", "*.md")

	homun.Check(t, func(t *homun.T) {
		pat := t.Draw("pat", patGen)
		hidden := t.Draw("hidden", gen.Bool())
		noIgnore := t.Draw("noIgnore", gen.Bool())
		typ := t.Draw("type", typeGen)
		ext := t.Draw("ext", extGen)
		maxDepth := t.Draw("maxDepth", depthGen)
		excl := t.Draw("excl", exclGen)
		fullPath := t.Draw("fullPath", gen.Bool())

		var args []string
		if hidden {
			args = append(args, "-H")
		}
		if noIgnore {
			args = append(args, "-I")
		}
		if typ != "" {
			args = append(args, "-t", typ)
		}
		if ext != "" {
			args = append(args, "-e", ext)
		}
		if maxDepth > 0 {
			args = append(args, "-d", string(rune('0'+maxDepth)))
		}
		if excl != "" {
			args = append(args, "-E", excl)
		}
		if fullPath {
			args = append(args, "-p")
		}
		// Always exclude .git when -H is set for deterministic parity with fd
		// (fd excludes .git even under -H unless -HI is set; keep test focused on user tree).
		if hidden {
			args = append(args, "-E", ".git")
		}
		args = append(args, pat, root)

		var out, errBuf bytes.Buffer
		code := cli.Run(append([]string{"--fd"}, args...), nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("gg --fd %v exited %d: %s", args, code, errBuf.String())
		}
		got := normalizeFdLines(out.String())

		// Universal invariants (run on every OS even without system fd):
		rootSlash := filepath.ToSlash(root)
		for _, p := range got {
			if !strings.HasPrefix(p, rootSlash+"/") {
				t.Fatalf("output path %q escapes root %q (args=%v)", p, rootSlash, args)
			}
			rel := strings.TrimPrefix(p, rootSlash+"/")
			if maxDepth > 0 {
				depth := strings.Count(rel, "/") + 1
				if depth > maxDepth {
					t.Fatalf("path %q depth %d exceeds -d %d (args=%v)", rel, depth, maxDepth, args)
				}
			}
			if ext != "" && !strings.HasSuffix(strings.ToLower(rel), "."+ext) {
				t.Fatalf("path %q violates -e %s (args=%v)", rel, ext, args)
			}
			if !hidden && !noIgnore && strings.HasSuffix(rel, ".secret") {
				t.Fatalf("non-whitelisted hidden file %q leaked (args=%v)", rel, args)
			}
			if !noIgnore && strings.HasSuffix(rel, "drop.log") {
				t.Fatalf("gitignored file %q leaked (args=%v)", rel, args)
			}
		}

		// Monotonicity check: adding -I (no-ignore) must produce a superset of results.
		if !noIgnore {
			var wideOut, wideErr bytes.Buffer
			wideArgs := append([]string{"--fd", "-I"}, args...)
			if wcode := cli.Run(wideArgs, nil, &wideOut, &wideErr); wcode != 0 {
				t.Fatalf("gg --fd -I %v exited %d: %s", args, wcode, wideErr.String())
			}
			wide := normalizeFdLines(wideOut.String())
			wideSet := make(map[string]struct{}, len(wide))
			for _, w := range wide {
				wideSet[w] = struct{}{}
			}
			for _, p := range got {
				if _, ok := wideSet[p]; !ok {
					// Exception: !.env / !.gitignore whitelist only exists when .gitignore is active!
					base := filepath.Base(p)
					if !hidden && strings.HasPrefix(base, ".") {
						continue
					}
					t.Fatalf("monotonicity violated: %q in default output but missing with -I (args=%v)", p, args)
				}
			}
		}

		// Differential parity against real system fd when available.
		if hasSystemFd {
			wantBytes, err := exec.Command(fdBin, args...).Output()
			if err != nil {
				t.Fatalf("system fd %v failed: %v", args, err)
			}
			want := normalizeFdLines(string(wantBytes))
			if !slices.Equal(got, want) {
				t.Fatalf("gg --fd vs system fd mismatch for %v:\ngot =%v\nwant=%v", args, got, want)
			}
		}

		t.Cover("non_empty", 20.0, len(got) > 0)
		t.Cover("hidden_flag", 20.0, hidden)
		t.Cover("no_ignore_flag", 20.0, noIgnore)
	}, homun.WithChecks(120))
}

func TestFdCacheParitySymlinksEnvAndStaleness(t *testing.T) {
	root := t.TempDir()
	cacheDir := t.TempDir()
	mustWrite := func(rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_ = os.MkdirAll(filepath.Join(root, ".git"), 0o755)
	mustWrite(".gitignore", "*.log\n!keep.log\n.*\n!.gitignore\n!.env\n")
	mustWrite(".env", "K=1\n")
	mustWrite(".secret", "nope\n")
	mustWrite("alpha.go", "package main\nfunc Alpha() {}\n")
	mustWrite("drop.log", "ignored\n")
	mustWrite("keep.log", "kept\n")
	mustWrite("sub/beta.go", "package sub\nfunc Beta() {}\n")
	mustWrite("sub/deep/gamma.txt", strings.Repeat("z", 200))
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "alpha.go"), filepath.Join(root, "link_alpha.go")); err != nil {
			t.Fatal(err)
		}
	}

	// Age timestamps into the past so dir mtimes are not racy-clean on coarse/NTFS clocks.
	past := time.Now().Add(-5 * time.Second)
	_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error {
		_ = os.Chtimes(p, past, past)
		return nil
	})

	// Build cache once explicitly
	var buildOut, buildErr bytes.Buffer
	if code := cli.Run([]string{"--fd", "--cache", "--cache-dir", cacheDir, ".", root}, nil, &buildOut, &buildErr); code != 0 {
		t.Fatalf("fd --cache build exit=%d err=%q", code, buildErr.String())
	}

	// Compare cached vs uncached across diverse queries (including symlinks, excludes, sizes, depths)
	queries := [][]string{
		{".", root},
		{"-e", "go", "-t", "f", ".", root},
		{"-t", "d", ".", root},
		{"-t", "l", ".", root},
		{"-E", "sub", ".", root},
		{"-d", "2", ".", root},
		{"-p", "sub/.*\\.go$", root},
		{"-t", "f", "-S", "+100b", ".", root},
	}
	for _, q := range queries {
		var wantOut, wantErr, gotOut, gotErr bytes.Buffer
		if code := cli.Run(append([]string{"--fd", "--no-cache"}, q...), nil, &wantOut, &wantErr); code != 0 {
			t.Fatalf("uncached %v exit=%d err=%q", q, code, wantErr.String())
		}
		if code := cli.Run(append([]string{"--fd", "--cache", "--cache-dir", cacheDir}, q...), nil, &gotOut, &gotErr); code != 0 {
			t.Fatalf("cached %v exit=%d err=%q", q, code, gotErr.String())
		}
		want := normalizeFdLines(wantOut.String())
		got := normalizeFdLines(gotOut.String())
		if !slices.Equal(got, want) {
			t.Fatalf("fd --cache mismatch for %v:\ngot =%v\nwant=%v", q, got, want)
		}
	}

	// Verify GGREP_CACHE=1 activates cache automatically (and --no-cache overrides it)
	t.Setenv("GGREP_CACHE", "1")
	{
		var out, errBuf bytes.Buffer
		if code := cli.Run([]string{"--fd", "--cache-dir", cacheDir, "alpha", root}, nil, &out, &errBuf); code != 0 {
			t.Fatalf("GGREP_CACHE=1 fd exit=%d err=%q", code, errBuf.String())
		}
		if !strings.Contains(out.String(), "alpha.go") {
			t.Fatalf("GGREP_CACHE=1 missing alpha.go: %q", out.String())
		}
	}

	// Content search `gg --cache` must NOT search symlinks (FlagSymlink excluded from content search)
	if runtime.GOOS != "windows" {
		var ggOut, ggErr bytes.Buffer
		code := cli.Run([]string{"--cache", "--cache-dir", cacheDir, "-l", "func Alpha", root}, nil, &ggOut, &ggErr)
		if code != 0 {
			t.Fatalf("gg --cache exit=%d err=%q", code, ggErr.String())
		}
		if strings.Contains(ggOut.String(), "link_alpha.go") {
			t.Fatalf("gg --cache must exclude symlinks from content search, got:\n%s", ggOut.String())
		}
		if !strings.Contains(ggOut.String(), "alpha.go") {
			t.Fatalf("gg --cache missing alpha.go, got:\n%s", ggOut.String())
		}
	}

	// Staleness check: creating a new file must be visible immediately (0% stale!)
	mustWrite("sub/brand_new.go", "package sub\n")
	var freshOut, freshErr bytes.Buffer
	if code := cli.Run([]string{"--fd", "--cache", "--cache-dir", cacheDir, "brand_new", root}, nil, &freshOut, &freshErr); code != 0 {
		t.Fatalf("fd --cache after create exit=%d err=%q", code, freshErr.String())
	}
	if !strings.Contains(freshOut.String(), "brand_new.go") {
		t.Fatalf("fd --cache missed newly created file: %q", freshOut.String())
	}
}

func TestFindAndGrepCacheParityAndStaleness(t *testing.T) {
	root := t.TempDir()
	cacheDir := t.TempDir()
	mustWrite := func(rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(".git/HEAD", "ref: refs/heads/main\n")
	mustWrite(".gitignore", "*.log\n")
	mustWrite(".hidden", "NEEDLE_TOKEN in hidden\n")
	mustWrite("main.go", "package main\n// NEEDLE_TOKEN here\n")
	mustWrite("app.log", "NEEDLE_TOKEN in gitignored log\n")
	mustWrite("sub/util.go", "package sub\n// other line\n")
	mustWrite("sub/big.txt", strings.Repeat("A", 200)+"\n")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "main.go"), filepath.Join(root, "sym.go")); err != nil {
			t.Fatal(err)
		}
	}

	past := time.Now().Add(-5 * time.Second)
	_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error {
		_ = os.Chtimes(p, past, past)
		return nil
	})

	// Build shared (Hidden+NoIgnore+IncludeGitDir) cache via --find --cache
	var out, errBuf bytes.Buffer
	if code := cli.Run([]string{"--find", "--cache", "--cache-dir", cacheDir, root}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("find --cache build exit=%d err=%q", code, errBuf.String())
	}

	// 1. Verify gg --find --cache matches uncached gg --find across queries (including .git, hidden, symlinks, size)
	findQueries := [][]string{
		{root},
		{root, "-name", "*.go", "-type", "f"},
		{root, "-type", "d"},
		{root, "-type", "l"},
		{root, "-maxdepth", "2", "-type", "f"},
		{root, "-type", "f", "-size", "+100c"},
	}
	for _, q := range findQueries {
		var wantOut, wantErr, gotOut, gotErr bytes.Buffer
		if code := cli.Run(append([]string{"--find", "--no-cache"}, q...), nil, &wantOut, &wantErr); code != 0 {
			t.Fatalf("find uncached %v exit=%d err=%q", q, code, wantErr.String())
		}
		if code := cli.Run(append([]string{"--find", "--cache", "--cache-dir", cacheDir}, q...), nil, &gotOut, &gotErr); code != 0 {
			t.Fatalf("find cached %v exit=%d err=%q", q, code, gotErr.String())
		}
		want := normalizeFdLines(wantOut.String())
		got := normalizeFdLines(gotOut.String())
		if !slices.Equal(got, want) {
			t.Fatalf("find --cache mismatch for %v:\ngot =%v\nwant=%v", q, got, want)
		}
	}

	// 2. Verify gg --grep --cache reuses the exact same cache & matches uncached gg --grep
	grepQueries := [][]string{
		{"-rn", "NEEDLE_TOKEN", root},
		{"-rni", "needle_token", root},
		{"-rl", "NEEDLE_TOKEN", root},
		{"-rn", "--include=*.go", "NEEDLE_TOKEN", root},
		{"-rn", "--exclude=*.log", "NEEDLE_TOKEN", root},
	}
	for _, q := range grepQueries {
		var wantOut, wantErr, gotOut, gotErr bytes.Buffer
		if code := cli.Run(append([]string{"--grep", "--no-cache"}, q...), nil, &wantOut, &wantErr); code != 0 {
			t.Fatalf("grep uncached %v exit=%d err=%q", q, code, wantErr.String())
		}
		if code := cli.Run(append([]string{"--grep", "--cache", "--cache-dir", cacheDir}, q...), nil, &gotOut, &gotErr); code != 0 {
			t.Fatalf("grep cached %v exit=%d err=%q", q, code, gotErr.String())
		}
		want := normalizeFdLines(wantOut.String())
		got := normalizeFdLines(gotOut.String())
		if !slices.Equal(got, want) {
			t.Fatalf("grep --cache mismatch for %v:\ngot =%v\nwant=%v", q, got, want)
		}
	}

	// 3. Verify GGREP_CACHE=1 works for both --find and --grep, and staleness is 0% on new files
	t.Setenv("GGREP_CACHE", "1")
	mustWrite("sub/fresh.go", "package sub\n// NEEDLE_TOKEN fresh\n")

	var fOut, fErr bytes.Buffer
	if code := cli.Run([]string{"--find", "--cache-dir", cacheDir, root, "-name", "fresh.go"}, nil, &fOut, &fErr); code != 0 {
		t.Fatalf("GGREP_CACHE=1 find exit=%d err=%q", code, fErr.String())
	}
	if !strings.Contains(fOut.String(), "fresh.go") {
		t.Fatalf("GGREP_CACHE=1 find missed newly created file: %q", fOut.String())
	}

	var gOut, gErr bytes.Buffer
	if code := cli.Run([]string{"--grep", "--cache-dir", cacheDir, "-rl", "NEEDLE_TOKEN", root}, nil, &gOut, &gErr); code != 0 {
		t.Fatalf("GGREP_CACHE=1 grep exit=%d err=%q", code, gErr.String())
	}
	if !strings.Contains(gOut.String(), "fresh.go") {
		t.Fatalf("GGREP_CACHE=1 grep missed newly created file: %q", gOut.String())
	}
}
