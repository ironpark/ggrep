package cli_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
