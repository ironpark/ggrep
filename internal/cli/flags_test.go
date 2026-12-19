package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ironpark/ggrep/internal/cli"
)

func TestGenerateFlag(t *testing.T) {
	kinds := []struct {
		kind   string
		expect string
	}{
		{"man", ".TH GG 1"},
		{"complete-bash", "complete -F _gg gg"},
		{"complete-zsh", "#compdef gg"},
		{"complete-fish", "complete -c gg"},
		{"complete-powershell", "Register-ArgumentCompleter -Native -CommandName 'gg'"},
		{"complete-nushell", "export extern gg"},
	}
	for _, tc := range kinds {
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--generate", tc.kind}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("--generate %s: exit=%d stderr=%s", tc.kind, code, errBuf.String())
		}
		if !strings.Contains(out.String(), tc.expect) {
			t.Fatalf("--generate %s: expected %q in output:\n%s", tc.kind, tc.expect, out.String())
		}
	}

	var out, errBuf bytes.Buffer
	if code := cli.Run([]string{"--generate", "bogus"}, nil, &out, &errBuf); code != 2 {
		t.Fatalf("--generate bogus: expected exit 2, got %d", code)
	}
}

func TestPCRE2VersionFlag(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := cli.Run([]string{"--pcre2-version"}, nil, &out, &errBuf)
	if code != 1 {
		t.Fatalf("--pcre2-version: expected exit 1, got %d", code)
	}
	if !strings.Contains(errBuf.String(), "PCRE2 is not available") {
		t.Fatalf("--pcre2-version: unexpected stderr %q", errBuf.String())
	}
}

func TestHyperlinkFormatAndHostnameBin(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(f, []byte("alpha\nbeta needle\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Built-in vscode alias with --color=always -Hn
	var out, errBuf bytes.Buffer
	code := cli.Run([]string{"--color=always", "--hyperlink-format=vscode", "-Hn", "needle", f}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("vscode hyperlink exit=%d stderr=%s", code, errBuf.String())
	}
	got := out.String()
	slashPath := filepath.ToSlash(f)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	wantPrefix := "\x1b]8;;vscode://file" + slashPath + ":2:"
	if !strings.Contains(got, wantPrefix) || !strings.Contains(got, "\x1b]8;;\x1b\\") {
		t.Fatalf("missing OSC 8 vscode hyperlink in output: %q", got)
	}

	// Heading mode emits separate hyperlinks for heading and line number
	out.Reset()
	code = cli.Run([]string{"--color=always", "--hyperlink-format=vscode", "--heading", "-Hn", "needle", f}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("heading hyperlink exit=%d", code)
	}
	if strings.Count(out.String(), "\x1b]8;;vscode://file") != 2 {
		t.Fatalf("expected 2 OSC 8 links in heading mode (path + line), got %q", out.String())
	}

	// --color=never suppresses hyperlinks
	out.Reset()
	code = cli.Run([]string{"--color=never", "--hyperlink-format=vscode", "-Hn", "needle", f}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("color=never exit=%d", code)
	}
	if strings.Contains(out.String(), "\x1b]8;;") {
		t.Fatalf("expected no OSC 8 hyperlinks with --color=never, got %q", out.String())
	}

	// --hostname-bin with file format (Unix script)
	if runtime.GOOS != "windows" {
		hostScript := filepath.Join(dir, "myhost.sh")
		if err := os.WriteFile(hostScript, []byte("#!/bin/sh\necho custom-host.local\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		code = cli.Run([]string{"--color=always", "--hyperlink-format=file", "--hostname-bin", hostScript, "-Hn", "needle", f}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("hostname-bin exit=%d stderr=%s", code, errBuf.String())
		}
		wantHost := "\x1b]8;;file://custom-host.local" + filepath.ToSlash(f) + "\x1b\\"
		if !strings.Contains(out.String(), wantHost) {
			t.Fatalf("expected %q in output, got %q", wantHost, out.String())
		}
	}
}

func TestPreAndPreGlob(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script test")
	}
	dir := t.TempDir()
	// Create a preprocessor that uppercases file contents.
	preScript := filepath.Join(dir, "upper.sh")
	if err := os.WriteFile(preScript, []byte("#!/bin/sh\ntr '[:lower:]' '[:upper:]' < \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "data")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.doc"), []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "b.txt"), []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// --pre with --pre-glob '*.doc': only a.doc is uppercased to HELLO, b.txt stays lowercase.
	var out, errBuf bytes.Buffer
	code := cli.Run([]string{"--pre", preScript, "--pre-glob", "*.doc", "-l", "HELLO", sub}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("--pre --pre-glob exit=%d stderr=%s", code, errBuf.String())
	}
	got := strings.TrimSpace(out.String())
	if !strings.HasSuffix(got, "a.doc") || strings.Contains(got, "b.txt") {
		t.Fatalf("expected only a.doc to match HELLO, got %q", got)
	}

	// --no-pre cancels --pre
	out.Reset()
	code = cli.Run([]string{"--pre", preScript, "--no-pre", "-l", "HELLO", sub}, nil, &out, &errBuf)
	if code != 1 {
		t.Fatalf("--no-pre expected exit 1 (no match), got %d out=%q", code, out.String())
	}
}

func TestNegatedFlagsParse(t *testing.T) {
	opts, err := cli.ParseArgs([]string{
		"--json", "--no-json",
		"--stats", "--no-stats",
		"--include-zero", "--no-include-zero",
		"--max-columns-preview", "--no-max-columns-preview",
		"--one-file-system", "--no-one-file-system",
		"--sort-files", "--no-sort-files",
		"--line-buffered", "--no-line-buffered",
		"--block-buffered", "--no-block-buffered",
		"--encoding=utf-8", "--no-encoding",
		"--pre=cat", "--no-pre",
		"--auto-hybrid-regex", "--no-auto-hybrid-regex",
		"--pcre2-unicode", "--no-pcre2-unicode",
		"pattern",
	})
	if err != nil {
		t.Fatalf("ParseArgs failed on negated flags: %v", err)
	}
	if opts.JSON || opts.Stats || opts.IncludeZero || opts.MaxColumnsPreview ||
		opts.OneFileSystem || opts.SortBy != "" || opts.LineBuffered ||
		opts.BlockBuffered || opts.Pre != "" {
		t.Fatalf("expected all negated flags to reset to zero values: %+v", opts)
	}
}

func TestCacheClearFlag(t *testing.T) {
	cacheDir := t.TempDir()
	keep := filepath.Join(cacheDir, "unrelated.txt")
	idxFile := filepath.Join(cacheDir, "abc123.idx")
	headFile := filepath.Join(cacheDir, "abc123.idx.head")
	lockFile := filepath.Join(cacheDir, "abc123.idx.lock")
	tmpFile := filepath.Join(cacheDir, ".ggrep-idx-123.tmp")
	for _, p := range []string{keep, idxFile, headFile, lockFile, tmpFile} {
		if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var out, errBuf bytes.Buffer
	code := cli.Run([]string{"--cache-clear", "--cache-dir", cacheDir}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("--cache-clear exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "cleared 4 cache file(s)") {
		t.Fatalf("unexpected output: %q", out.String())
	}
	for _, p := range []string{idxFile, headFile, lockFile, tmpFile} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted", p)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("expected unrelated file %s to remain: %v", keep, err)
	}
}
