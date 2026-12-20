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

func sortedNonEmptyLines(s string) []string {
	raw := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	for _, line := range raw {
		if line != "" {
			out = append(out, line)
		}
	}
	slices.Sort(out)
	return out
}

func makeModeFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		".git/HEAD":               "ref: refs/heads/main\n",
		".gitignore":              "ignored.log\nbuild/\n",
		".hidden.txt":             "secret hidden line\nneedle_hidden\n",
		"alpha.go":                "package main\n// foo bar\nfunc AlphaHandler() {}\nfoo123bar\n",
		"beta.txt":                "Hello World\nhello world\nfoo+bar (literal)\n",
		"empty.txt":               "",
		"ignored.log":             "needle_ignored\n",
		"build/out.txt":           "needle_build\n",
		"sub/nested.go":           "package sub\nfunc NestedHandler() {}\n",
		"sub/deep/leaf.md":        "# Leaf\nneedle_leaf\n",
		"vendor/dep.go":           "package dep\nfunc VendorHandler() {}\n",
		"sub/empty_dir/.keep_del": "",
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Make sub/empty_dir actually empty
	_ = os.Remove(filepath.Join(dir, "sub", "empty_dir", ".keep_del"))
	return dir
}

func TestGrepModeAndParity(t *testing.T) {
	dir := makeModeFixture(t)

	// 1. Stdin default (no paths, no -r) + BRE literal '+' and '('
	{
		var out, errBuf bytes.Buffer
		in := strings.NewReader("foo+bar (literal)\nfoobar\n")
		code := cli.Run([]string{"--grep", "foo+bar (literal)"}, in, &out, &errBuf)
		if code != 0 || out.String() != "foo+bar (literal)\n" {
			t.Fatalf("grep BRE stdin: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 2. BRE escaped meta \( \), \+, \|
	{
		var out, errBuf bytes.Buffer
		in := strings.NewReader("cat\ndog\nbird\nfoo123bar\n")
		code := cli.Run([]string{"--grep", `cat\|foo[0-9]\+bar`}, in, &out, &errBuf)
		if code != 0 || out.String() != "cat\nfoo123bar\n" {
			t.Fatalf("grep BRE meta: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 3. Recursive grep searches dotfiles & gitignored files (unlike rg!), respects --include/--exclude-dir
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--grep", "-rn", "needle_", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("grep -rn exit=%d err=%q", code, errBuf.String())
		}
		got := out.String()
		for _, wantSub := range []string{"needle_hidden", "needle_ignored", "needle_build", "needle_leaf"} {
			if !strings.Contains(got, wantSub) {
				t.Fatalf("grep -rn expected %q in output:\n%s", wantSub, got)
			}
		}
	}

	// 4. --include and --exclude-dir
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--grep", "-rl", "--include=*.go", "--exclude-dir=vendor", "Handler", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("grep --include/--exclude-dir exit=%d err=%q", code, errBuf.String())
		}
		got := out.String()
		if !strings.Contains(got, "alpha.go") || !strings.Contains(got, "nested.go") {
			t.Fatalf("expected alpha.go and nested.go, got:\n%s", got)
		}
		if strings.Contains(got, "vendor") {
			t.Fatalf("expected vendor excluded, got:\n%s", got)
		}
	}

	// 5. -c prints 0 for non-matching files (GNU/BSD grep behavior)
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--grep", "-c", "AlphaHandler", filepath.Join(dir, "alpha.go"), filepath.Join(dir, "beta.txt")}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("grep -c exit=%d err=%q", code, errBuf.String())
		}
		if !strings.Contains(out.String(), ":1\n") || !strings.Contains(out.String(), ":0\n") {
			t.Fatalf("grep -c expected both :1 and :0 counts, got:\n%s", out.String())
		}
	}

	// 6. Directory without -r returns exit 2
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--grep", "Alpha", dir}, nil, &out, &errBuf)
		if code != 2 {
			t.Fatalf("grep on dir without -r: expected exit 2, got %d", code)
		}
	}

	// 6b. Newline-separated patterns in -e, empty -f pattern file, and --label on stdin
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--grep", "-e", "Hello World\nfoo+bar (literal)", filepath.Join(dir, "beta.txt")}, nil, &out, &errBuf)
		if code != 0 || out.String() != "Hello World\nfoo+bar (literal)\n" {
			t.Fatalf("grep newline -e: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--grep", "-f", filepath.Join(dir, "empty.txt"), filepath.Join(dir, "alpha.go")}, nil, &out, &errBuf)
		if code != 1 || out.Len() != 0 || errBuf.Len() != 0 {
			t.Fatalf("grep empty -f: expected exit 1 & no output, got code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--grep", "-H", "--label=stream", "hit"}, strings.NewReader("hit line\nmiss\n"), &out, &errBuf)
		if code != 0 || out.String() != "stream:hit line\n" {
			t.Fatalf("grep --label: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// BRE backreference \1 and default gg ERE backreference \1
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--grep", `\([a-z]\+\) \1`}, strings.NewReader("hello hello\nhello world\nfoo foo\n"), &out, &errBuf)
		if code != 0 || out.String() != "hello hello\nfoo foo\n" {
			t.Fatalf("grep BRE backref: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--no-config", `([a-z]+) = \1`}, strings.NewReader("x = y\nval = val\n"), &out, &errBuf)
		if code != 0 || out.String() != "val = val\n" {
			t.Fatalf("gg ERE backref: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// Multi-pattern -e with independent \1 backrefs
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--grep", "-E", "-e", `([a-z]+)=\1`, "-e", `([0-9]+)-\1`}, strings.NewReader("ab=cd\nab=ab\n12-34\n55-55\n"), &out, &errBuf)
		if code != 0 || out.String() != "ab=ab\n55-55\n" {
			t.Fatalf("grep multi -e backref: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// GNU BRE \{,2\} (omitted lower bound -> {0,2})
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--grep", `^foo[0-9]\{,2\}bar$`}, strings.NewReader("foobar\nfoo1bar\nfoo12bar\nfoo123bar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foobar\nfoo1bar\nfoo12bar\n" {
			t.Fatalf("grep BRE {,2}: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// GNU/BSD grep binary file match message
		binFile := filepath.Join(dir, "sample.bin")
		if err := os.WriteFile(binFile, []byte("abc\x00needle_bin\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--grep", "needle_bin", binFile}, nil, &out, &errBuf)
		wantBin := "Binary file " + binFile + " matches\n"
		if code != 0 || out.String() != wantBin {
			t.Fatalf("grep binary msg: code=%d out=%q want=%q", code, out.String(), wantBin)
		}
		_ = os.Remove(binFile)
	}

	// 7. Parity check against system grep on Unix
	if runtime.GOOS != "windows" {
		if grepBin, err := exec.LookPath("grep"); err == nil {
			alpha := filepath.Join(dir, "alpha.go")
			beta := filepath.Join(dir, "beta.txt")
			cases := [][]string{
				{"-n", "AlphaHandler", alpha},
				{"-i", "-n", "hello", beta},
				{"-E", "-o", "foo[0-9]+bar", alpha},
				{"-F", "foo+bar (literal)", beta},
				{"-v", "-n", "World", beta},
				{"-c", "AlphaHandler", alpha, beta},
				{"-h", "Handler", alpha, filepath.Join(dir, "sub", "nested.go")},
				{"-L", "AlphaHandler", alpha, beta},
			}
			for _, args := range cases {
				cmd := exec.Command(grepBin, args...)
				wantBytes, wantErr := cmd.Output()
				wantCode := 0
				if wantErr != nil {
					if ee, ok := wantErr.(*exec.ExitError); ok {
						wantCode = ee.ExitCode()
					}
				}
				var gotOut, gotErr bytes.Buffer
				gotCode := cli.Run(append([]string{"--grep"}, args...), nil, &gotOut, &gotErr)
				if gotCode != wantCode || gotOut.String() != string(wantBytes) {
					t.Fatalf("grep parity mismatch for %v:\nwant (code=%d): %q\ngot  (code=%d): %q (err=%q)",
						args, wantCode, string(wantBytes), gotCode, gotOut.String(), gotErr.String())
				}
			}
		}
	}
}

func TestFindModeAndParity(t *testing.T) {
	dir := makeModeFixture(t)

	// 1. -name, -type f, -o, parentheses, !/-not
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "-type", "f", "(", "-name", "*.go", "-o", "-name", "*.md", ")", "!", "-path", "*/vendor/*"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("find exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		want := []string{
			filepath.Join(dir, "alpha.go"),
			filepath.Join(dir, "sub", "deep", "leaf.md"),
			filepath.Join(dir, "sub", "nested.go"),
		}
		slices.Sort(want)
		if !slices.Equal(lines, want) {
			t.Fatalf("find got %v, want %v", lines, want)
		}
	}

	// 2. -prune skips vendor and .git
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "(", "-name", ".git", "-o", "-name", "vendor", ")", "-prune", "-o", "-name", "*.go", "-print"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("find -prune exit=%d err=%q", code, errBuf.String())
		}
		if strings.Contains(out.String(), "vendor") {
			t.Fatalf("expected vendor pruned, got:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "alpha.go") || !strings.Contains(out.String(), "nested.go") {
			t.Fatalf("expected alpha.go & nested.go, got:\n%s", out.String())
		}
	}

	// 3. -empty finds empty.txt and sub/empty_dir
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "-empty"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("find -empty exit=%d err=%q", code, errBuf.String())
		}
		got := out.String()
		if !strings.Contains(got, "empty.txt") || !strings.Contains(got, "empty_dir") {
			t.Fatalf("find -empty expected empty.txt & empty_dir, got:\n%s", got)
		}
	}

	// 4. -maxdepth & -mindepth
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "-mindepth", "1", "-maxdepth", "1", "-type", "f", "-name", "*.go"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("find depth exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		want := []string{filepath.Join(dir, "alpha.go")}
		if !slices.Equal(lines, want) {
			t.Fatalf("find depth got %v, want %v", lines, want)
		}
	}

	// 5. -print0
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "-name", "alpha.go", "-print0"}, nil, &out, &errBuf)
		if code != 0 || out.String() != filepath.Join(dir, "alpha.go")+"\x00" {
			t.Fatalf("find -print0: code=%d out=%q", code, out.String())
		}
	}

	// 5b. -exec {} ; and -exec {} + (Unix echo) and -delete
	if runtime.GOOS != "windows" {
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "-name", "alpha.go", "-exec", "echo", "HIT:{}", ";"}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != "HIT:"+filepath.Join(dir, "alpha.go") {
			t.Fatalf("find -exec ;: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--find", dir, "-name", "*.md", "-exec", "echo", "BATCH", "{}", "+"}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != "BATCH "+filepath.Join(dir, "sub", "deep", "leaf.md") {
			t.Fatalf("find -exec +: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}
	{
		victim := filepath.Join(dir, "delete_me.tmp")
		if err := os.WriteFile(victim, []byte("bye"), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "-name", "delete_me.tmp", "-delete"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("find -delete: code=%d err=%q", code, errBuf.String())
		}
		if _, err := os.Stat(victim); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted, err=%v", victim, err)
		}
	}

	// 5c. Future mtime file must NOT match -mtime 0
	{
		fut := filepath.Join(dir, "future.txt")
		if err := os.WriteFile(fut, []byte("future"), 0o644); err != nil {
			t.Fatal(err)
		}
		ft := time.Now().Add(2 * time.Hour)
		if err := os.Chtimes(fut, ft, ft); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "-name", "future.txt", "-mtime", "0"}, nil, &out, &errBuf)
		if code != 0 || strings.Contains(out.String(), "future.txt") {
			t.Fatalf("find -mtime 0 should not match future file, got code=%d out=%q", code, out.String())
		}
		_ = os.Remove(fut)
	}

	// 6. Parity check against system find on Unix
	if runtime.GOOS != "windows" {
		if findBin, err := exec.LookPath("find"); err == nil {
			cases := [][]string{
				{dir, "-type", "f", "-name", "*.go"},
				{dir, "-maxdepth", "2", "-type", "d"},
				{dir, "-name", "vendor", "-prune", "-o", "-type", "f", "-name", "*.go", "-print"},
				{dir, "-type", "f", "-size", "+0c", "-name", "*.txt"},
			}
			for _, args := range cases {
				wantBytes, err := exec.Command(findBin, args...).Output()
				if err != nil {
					t.Fatalf("system find %v failed: %v", args, err)
				}
				var gotOut, gotErr bytes.Buffer
				code := cli.Run(append([]string{"--find"}, args...), nil, &gotOut, &gotErr)
				if code != 0 {
					t.Fatalf("gg --find %v exit=%d err=%q", args, code, gotErr.String())
				}
				wantLines := sortedNonEmptyLines(string(wantBytes))
				gotLines := sortedNonEmptyLines(gotOut.String())
				if !slices.Equal(gotLines, wantLines) {
					t.Fatalf("find parity mismatch for %v:\nwant: %v\ngot:  %v", args, wantLines, gotLines)
				}
			}
		}
	}
}

func TestFdMode(t *testing.T) {
	dir := makeModeFixture(t)

	// 1. Default respects .gitignore & skips hidden dotfiles/dirs
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd default exit=%d err=%q", code, errBuf.String())
		}
		got := out.String()
		if strings.Contains(got, ".hidden.txt") || strings.Contains(got, "ignored.log") || strings.Contains(got, "build") {
			t.Fatalf("fd default should skip hidden & gitignored files, got:\n%s", got)
		}
		if !strings.Contains(got, "alpha.go") || !strings.Contains(got, "leaf.md") {
			t.Fatalf("fd default missing expected files:\n%s", got)
		}
	}

	// 2. -u (--unrestricted) includes hidden & gitignored files
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-u", "hidden|ignored", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd -u exit=%d err=%q", code, errBuf.String())
		}
		got := out.String()
		if !strings.Contains(got, ".hidden.txt") || !strings.Contains(got, "ignored.log") {
			t.Fatalf("fd -u expected hidden & ignored files, got:\n%s", got)
		}
	}

	// 2b. .gitignore whitelist (e.g. !.gitignore, !.env) overrides hidden skip (matches fd/rg)
	{
		wlDir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(wlDir, ".git"), 0o755)
		_ = os.WriteFile(filepath.Join(wlDir, ".gitignore"), []byte(".*\n!.gitignore\n!.env\n"), 0o644)
		_ = os.WriteFile(filepath.Join(wlDir, ".env"), []byte("K=V\n"), 0o644)
		_ = os.WriteFile(filepath.Join(wlDir, ".secret"), []byte("nope\n"), 0o644)
		_ = os.WriteFile(filepath.Join(wlDir, "visible.txt"), []byte("ok\n"), 0o644)
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", ".", wlDir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd whitelist exit=%d err=%q", code, errBuf.String())
		}
		got := out.String()
		if !strings.Contains(got, ".gitignore") || !strings.Contains(got, ".env") || !strings.Contains(got, "visible.txt") {
			t.Fatalf("fd whitelist missing whitelisted dotfiles:\n%s", got)
		}
		if strings.Contains(got, ".secret") || strings.Contains(got, ".git\n") {
			t.Fatalf("fd whitelist should still skip non-whitelisted dotfiles:\n%s", got)
		}
	}

	// 3. -e extension, -E exclude, -t f, smart-case
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-e", "go", "-E", "vendor", "-t", "f", "nested", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd -e/-E/-t exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		want := []string{filepath.Join(dir, "sub", "nested.go")}
		if !slices.Equal(lines, want) {
			t.Fatalf("fd -e/-E/-t got %v, want %v", lines, want)
		}
	}

	// 4. --changed-within filters out old files
	{
		oldFile := filepath.Join(dir, "beta.txt")
		oldTime := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-t", "f", "--changed-within", "1h", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd --changed-within exit=%d err=%q", code, errBuf.String())
		}
		if strings.Contains(out.String(), "beta.txt") {
			t.Fatalf("expected old beta.txt excluded by --changed-within 1h, got:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "alpha.go") {
			t.Fatalf("expected recent alpha.go included, got:\n%s", out.String())
		}
	}

	// 5. -1 / --max-results stops after 1 match
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-1", "-t", "f", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd -1 exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		if len(lines) != 1 {
			t.Fatalf("fd -1 expected 1 result, got %d: %v", len(lines), lines)
		}
	}

	// 6. -x exec placeholder expansion (Unix echo)
	if runtime.GOOS != "windows" {
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-e", "md", "", dir, "-x", "echo", "{/.}", "{/}"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd -x exit=%d err=%q", code, errBuf.String())
		}
		if strings.TrimSpace(out.String()) != "leaf leaf.md" {
			t.Fatalf("fd -x placeholders got %q, want %q", strings.TrimSpace(out.String()), "leaf leaf.md")
		}
	}

	// 7. -t f -t e (AND composition: only empty files, not non-empty files or empty dirs)
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-t", "f", "-t", "e", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd -t f -t e exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		want := []string{filepath.Join(dir, "empty.txt")}
		if !slices.Equal(lines, want) {
			t.Fatalf("fd -t f -t e got %v, want %v", lines, want)
		}
	}

	// 8. Ancestor .gitignore respected when searching a subdirectory (repo/sub)
	{
		ignoredSub := filepath.Join(dir, "sub", "ignored.log")
		if err := os.WriteFile(ignoredSub, []byte("ignored inside sub\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "", filepath.Join(dir, "sub")}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd subdir ancestor gitignore exit=%d err=%q", code, errBuf.String())
		}
		if strings.Contains(out.String(), "ignored.log") {
			t.Fatalf("expected parent .gitignore to exclude sub/ignored.log, got:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "nested.go") {
			t.Fatalf("expected sub/nested.go included, got:\n%s", out.String())
		}
	}

	// 9. --and requires all patterns to match
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "sub", "--full-path", "--and", `\.go$`, dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd --and exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		want := []string{filepath.Join(dir, "sub", "nested.go")}
		if !slices.Equal(lines, want) {
			t.Fatalf("fd --and got %v, want %v", lines, want)
		}
	}
}

func TestMultiCallArgv0Dispatch(t *testing.T) {
	dir := makeModeFixture(t)

	// argv[0] = grep -> BRE stdin
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("/usr/local/bin/grep", []string{"foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foo+bar\n" {
			t.Fatalf("argv0 grep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// argv[0] = egrep -> ERE stdin
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("egrep", []string{"foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foooobar\n" {
			t.Fatalf("argv0 egrep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// argv[0] = fgrep -> fixed strings stdin
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("fgrep.exe", []string{"a.*b"}, strings.NewReader("a.*b\naxxxb\n"), &out, &errBuf)
		if code != 0 || out.String() != "a.*b\n" {
			t.Fatalf("argv0 fgrep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// argv[0] = find -> POSIX find mode
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("/usr/local/bin/find", []string{dir, "-name", "alpha.go"}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != filepath.Join(dir, "alpha.go") {
			t.Fatalf("argv0 find: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// argv[0] = fd -> fd mode
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("fd.exe", []string{"-e", "md", "", dir}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != filepath.Join(dir, "sub", "deep", "leaf.md") {
			t.Fatalf("argv0 fd: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}
}

func TestFdComprehensiveFlags(t *testing.T) {
	dir := makeModeFixture(t)

	// Add .fdignore, .git/info/exclude, executable script, and sized files
	if err := os.WriteFile(filepath.Join(dir, ".fdignore"), []byte("fd_ignored.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fd_ignored.txt"), []byte("skip me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "exclude"), []byte("info_excluded.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "info_excluded.txt"), []byte("skip via git/info/exclude"), 0o644); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte("A"), 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// .fdignore & .git/info/exclude are both respected by default
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd default exit=%d err=%q", code, errBuf.String())
		}
		if strings.Contains(out.String(), "fd_ignored.txt") || strings.Contains(out.String(), "info_excluded.txt") {
			t.Fatalf("expected .fdignore and .git/info/exclude respected, got:\n%s", out.String())
		}
	}

	// --no-ignore-vcs ignores .gitignore and .git/info/exclude, but still respects .fdignore
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "--no-ignore-vcs", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd --no-ignore-vcs exit=%d err=%q", code, errBuf.String())
		}
		got := out.String()
		if !strings.Contains(got, "ignored.log") || !strings.Contains(got, "info_excluded.txt") {
			t.Fatalf("expected gitignored files included with --no-ignore-vcs, got:\n%s", got)
		}
		if strings.Contains(got, "fd_ignored.txt") {
			t.Fatalf("expected .fdignore still respected with --no-ignore-vcs, got:\n%s", got)
		}
	}

	// -t d -t e finds ONLY empty directories (sub/empty_dir), not empty.txt or non-empty dirs
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-t", "d", "-t", "e", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd -t d -t e exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		want := []string{filepath.Join(dir, "sub", "empty_dir")}
		if !slices.Equal(lines, want) {
			t.Fatalf("fd -t d -t e got %v, want %v", lines, want)
		}
	}

	// -t f -t x finds executable files on Unix
	if runtime.GOOS != "windows" {
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-t", "f", "-t", "x", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd -t f -t x exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		want := []string{filepath.Join(dir, "run.sh")}
		if !slices.Equal(lines, want) {
			t.Fatalf("fd -t f -t x got %v, want %v", lines, want)
		}
	}

	// -S size range (+1k) matches big.bin only
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-t", "f", "-S", "+1k", "", dir}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("fd -S +1k exit=%d err=%q", code, errBuf.String())
		}
		lines := sortedNonEmptyLines(out.String())
		want := []string{bigFile}
		if !slices.Equal(lines, want) {
			t.Fatalf("fd -S +1k got %v, want %v", lines, want)
		}
	}

	// -g glob, -F fixed-strings, -s case-sensitive, -0 print0, -q quiet, --exact-depth, -a absolute
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-g", "*.md", dir}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != filepath.Join(dir, "sub", "deep", "leaf.md") {
			t.Fatalf("fd -g *.md: code=%d out=%q", code, out.String())
		}

		out.Reset()
		code = cli.Run([]string{"--fd", "-F", "alpha.go", "-0", dir}, nil, &out, &errBuf)
		if code != 0 || out.String() != filepath.Join(dir, "alpha.go")+"\x00" {
			t.Fatalf("fd -F -0: code=%d out=%q", code, out.String())
		}

		out.Reset()
		code = cli.Run([]string{"--fd", "-s", "ALPHA", dir}, nil, &out, &errBuf)
		if code != 0 || out.Len() != 0 {
			t.Fatalf("fd -s ALPHA expected no matches, got code=%d out=%q", code, out.String())
		}

		out.Reset()
		code = cli.Run([]string{"--fd", "-q", "alpha", dir}, nil, &out, &errBuf)
		if code != 0 || out.Len() != 0 {
			t.Fatalf("fd -q hit expected code=0 empty out, got code=%d out=%q", code, out.String())
		}

		out.Reset()
		code = cli.Run([]string{"--fd", "-q", "definitely_not_present_xyz", dir}, nil, &out, &errBuf)
		if code != 1 {
			t.Fatalf("fd -q miss expected code=1, got %d", code)
		}

		out.Reset()
		code = cli.Run([]string{"--fd", "--exact-depth", "3", "-t", "f", "", dir}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != filepath.Join(dir, "sub", "deep", "leaf.md") {
			t.Fatalf("fd --exact-depth 3: code=%d out=%q", code, out.String())
		}

		out.Reset()
		code = cli.Run([]string{"--fd", "-a", "alpha.go", dir}, nil, &out, &errBuf)
		if code != 0 || !filepath.IsAbs(strings.TrimSpace(out.String())) {
			t.Fatalf("fd -a expected absolute path, got code=%d out=%q", code, out.String())
		}
	}

	// -X batch exec (Unix)
	if runtime.GOOS != "windows" {
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "-e", "md", "", dir, "-X", "echo", "ALL:"}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != "ALL: "+filepath.Join(dir, "sub", "deep", "leaf.md") {
			t.Fatalf("fd -X batch: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// -L symlink cycle protection: loop -> .. must terminate cleanly without infinite recursion
		loopLink := filepath.Join(dir, "sub", "loop")
		if err := os.Symlink(dir, loopLink); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(loopLink)

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--fd", "-L", "alpha.go", dir}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "alpha.go") {
			t.Fatalf("fd -L symlink cycle: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}
}

// Differential PBT against system /usr/bin/grep across BRE, ERE, fixed strings, and backreferences.
func TestHomunGrepVsSystemGrepParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("system grep parity PBT runs on Unix")
	}
	grepBin, err := exec.LookPath("grep")
	if err != nil {
		t.Skip("system grep not found in PATH")
	}

	brePats := gen.OneOf(
		`foo`,
		`^foo`,
		`bar$`,
		`foo+bar`,
		`[a-z][0-9]`,
		`\(foo\|bar\)`,
		`\([a-z][a-z]\) \1`,
		`foo.*bar`,
	)
	erePats := gen.OneOf(
		`foo|bar`,
		`[a-z]+[0-9]+`,
		`(ab)+`,
		`^hello`,
		`world$`,
	)
	fixedPats := gen.OneOf(`foo+bar`, `(literal)`, `[a-z]`, `hello`)
	lineTok := gen.OneOf("foo", "bar", "FOO", "foo+bar", "ab", "ab ab", "aa aa", "a1", "hello", "world", "(literal)", "[a-z]", " ")

	homun.Check(t, func(t *homun.T) {
		mode := t.Draw("mode", gen.OneOf("bre", "ere", "fixed"))
		ci := t.Draw("ci", gen.Bool())
		inv := t.Draw("inv", gen.Bool())
		lineNum := t.Draw("n", gen.Bool())
		countOnly := t.Draw("c", gen.Bool())

		var pat string
		var args []string
		switch mode {
		case "bre":
			pat = t.Draw("brePat", brePats)
		case "ere":
			pat = t.Draw("erePat", erePats)
			args = append(args, "-E")
		case "fixed":
			pat = t.Draw("fixedPat", fixedPats)
			args = append(args, "-F")
		}
		if ci {
			args = append(args, "-i")
		}
		if inv {
			args = append(args, "-v")
		}
		if lineNum {
			args = append(args, "-n")
		}
		if countOnly {
			args = append(args, "-c")
		}
		args = append(args, "--", pat)

		nLines := t.Draw("nLines", gen.IntRange(1, 8))
		var input strings.Builder
		for range nLines {
			nTok := t.Draw("nTok", gen.IntRange(1, 4))
			for j := range nTok {
				if j > 0 {
					input.WriteByte(' ')
				}
				input.WriteString(t.Draw("tok", lineTok))
			}
			input.WriteByte('\n')
		}
		text := input.String()

		cmd := exec.Command(grepBin, args...)
		cmd.Stdin = strings.NewReader(text)
		wantOut, wantErr := cmd.Output()
		wantCode := 0
		if wantErr != nil {
			if ee, ok := wantErr.(*exec.ExitError); ok {
				wantCode = ee.ExitCode()
			} else {
				t.Fatalf("exec grep failed: %v", wantErr)
			}
		}

		var gotOut, gotErr bytes.Buffer
		gotCode := cli.Run(append([]string{"--grep"}, args...), strings.NewReader(text), &gotOut, &gotErr)
		if gotCode != wantCode || gotOut.String() != string(wantOut) {
			t.Fatalf("grep parity mismatch args=%v input=%q:\nwant (code=%d): %q\ngot  (code=%d): %q (err=%q)",
				args, text, wantCode, string(wantOut), gotCode, gotOut.String(), gotErr.String())
		}

		t.Classify("mode:"+mode, true)
		t.Classify("matched", wantCode == 0)
	}, homun.WithChecks(100), homun.WithPropID("grep_vs_system_grep_parity"))
}

// Differential PBT against system /usr/bin/find over random POSIX boolean expressions.
func TestHomunFindVsSystemFindParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("system find parity PBT runs on Unix")
	}
	findBin, err := exec.LookPath("find")
	if err != nil {
		t.Skip("system find not found in PATH")
	}
	if ver, _ := exec.Command(findBin, "--version").CombinedOutput(); strings.Contains(string(ver), "ggrep") {
		if _, err := os.Stat("/usr/bin/find"); err == nil {
			findBin = "/usr/bin/find"
		} else {
			t.Skip("find in PATH points to ggrep and /usr/bin/find is unavailable")
		}
	}

	dir := makeModeFixture(t)
	termGen := gen.OneOf(
		[]string{"-name", "*.go"},
		[]string{"-name", "*.txt"},
		[]string{"-iname", "*ALPHA*"},
		[]string{"-type", "f"},
		[]string{"-type", "d"},
		[]string{"-empty"},
		[]string{"-size", "+0c"},
		[]string{"-size", "0c"},
	)

	homun.Check(t, func(t *homun.T) {
		maxDepth := t.Draw("maxdepth", gen.OneOf(-1, 1, 2, 3))
		minDepth := t.Draw("mindepth", gen.OneOf(0, 1))
		neg1 := t.Draw("neg1", gen.Bool())
		useOr := t.Draw("useOr", gen.Bool())
		t1 := t.Draw("t1", termGen)
		t2 := t.Draw("t2", termGen)

		args := []string{dir}
		if maxDepth >= 0 {
			args = append(args, "-maxdepth", string(rune('0'+maxDepth)))
		}
		if minDepth > 0 {
			args = append(args, "-mindepth", string(rune('0'+minDepth)))
		}
		args = append(args, "(")
		if neg1 {
			args = append(args, "!")
		}
		args = append(args, t1...)
		if useOr {
			args = append(args, "-o")
		} else {
			args = append(args, "-a")
		}
		args = append(args, t2...)
		args = append(args, ")")

		wantOut, err := exec.Command(findBin, args...).Output()
		if err != nil {
			t.Fatalf("system find %v failed: %v", args, err)
		}
		var gotOut, gotErr bytes.Buffer
		gotCode := cli.Run(append([]string{"--find"}, args...), nil, &gotOut, &gotErr)
		if gotCode != 0 {
			t.Fatalf("gg --find %v exit=%d err=%q", args, gotCode, gotErr.String())
		}
		wantLines := sortedNonEmptyLines(string(wantOut))
		gotLines := sortedNonEmptyLines(gotOut.String())
		if !slices.Equal(gotLines, wantLines) {
			t.Fatalf("find parity mismatch args=%v:\nwant: %v\ngot:  %v", args, wantLines, gotLines)
		}

		t.Classify("has_results", len(wantLines) > 0)
		t.Classify("or_expr", useOr)
	}, homun.WithChecks(80), homun.WithPropID("find_vs_system_find_parity"))
}

func TestExtendedFindFdGrepAndEncodingParity(t *testing.T) {
	dir := makeModeFixture(t)

	// 1. find -printf, -ls, -perm, -inum, -samefile, -daystart, -execdir
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--find", dir, "-name", "alpha.go", "-printf", "%f:%y:%d\\n"}, nil, &out, &errBuf)
		if code != 0 || out.String() != "alpha.go:f:1\n" {
			t.Fatalf("find -printf: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--find", dir, "-name", "alpha.go", "-ls"}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "alpha.go") {
			t.Fatalf("find -ls: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		alpha := filepath.Join(dir, "alpha.go")
		code = cli.Run([]string{"--find", dir, "-samefile", alpha}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != alpha {
			t.Fatalf("find -samefile: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		if runtime.GOOS != "windows" {
			execFile := filepath.Join(dir, "exec_test.sh")
			if err := os.WriteFile(execFile, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			errBuf.Reset()
			code = cli.Run([]string{"--find", dir, "-type", "f", "-perm", "-u+x"}, nil, &out, &errBuf)
			if code != 0 || strings.TrimSpace(out.String()) != execFile {
				t.Fatalf("find -perm -u+x: code=%d out=%q err=%q", code, out.String(), errBuf.String())
			}

			out.Reset()
			errBuf.Reset()
			code = cli.Run([]string{"--find", dir, "-name", "leaf.md", "-execdir", "echo", "INDIR:{}", ";"}, nil, &out, &errBuf)
			if code != 0 || strings.TrimSpace(out.String()) != "INDIR:./leaf.md" {
				t.Fatalf("find -execdir: code=%d out=%q err=%q", code, out.String(), errBuf.String())
			}
		}
	}

	// 2. fd --base-directory, --format, --prune, --ignore-file, -l, --strip-cwd-prefix=never, --batch-size
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--fd", "--base-directory", dir, "-e", "md"}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != filepath.Join("sub", "deep", "leaf.md") {
			t.Fatalf("fd --base-directory: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--fd", "--base-directory", dir, "--strip-cwd-prefix=never", "-e", "md"}, nil, &out, &errBuf)
		wantRel := "." + string(filepath.Separator) + filepath.Join("sub", "deep", "leaf.md")
		if code != 0 || strings.TrimSpace(out.String()) != wantRel {
			t.Fatalf("fd --strip-cwd-prefix=never: code=%d out=%q want=%q", code, out.String(), wantRel)
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--fd", "--base-directory", dir, "--format", "{/.}=>{/}", "-e", "md"}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != "leaf=>leaf.md" {
			t.Fatalf("fd --format: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--fd", "--base-directory", dir, "--prune", "sub"}, nil, &out, &errBuf)
		if code != 0 || strings.TrimSpace(out.String()) != "sub" {
			t.Fatalf("fd --prune: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		customIg := filepath.Join(t.TempDir(), "custom.ignore")
		if err := os.WriteFile(customIg, []byte("*.md\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--fd", "--base-directory", dir, "--ignore-file", customIg, "-e", "md"}, nil, &out, &errBuf)
		if code != 0 || out.Len() != 0 {
			t.Fatalf("fd --ignore-file: expected empty, got code=%d out=%q", code, out.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--fd", "--base-directory", dir, "-l", "alpha.go"}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "alpha.go") {
			t.Fatalf("fd -l: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 3. grep -T (--initial-tab) and -P (lookahead + lookbehind)
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--grep", "-nT", "AlphaHandler", filepath.Join(dir, "alpha.go")}, nil, &out, &errBuf)
		if code != 0 || out.String() != "3:\tfunc AlphaHandler() {}\n" {
			t.Fatalf("grep -nT: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--grep", "-Po", `(?<=func )[A-Za-z]+(?=Handler)`}, strings.NewReader("func AlphaHandler() {}\nfunc BetaOther() {}\n"), &out, &errBuf)
		if code != 0 || out.String() != "Alpha\n" {
			t.Fatalf("grep -Po lookaround: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 4. gg encoding support: UTF-16LE BOM auto-detection, explicit -E utf-16le, -E latin1, -E windows-1252
	{
		encDir := t.TempDir()
		// UTF-16LE with BOM: "hello utf16\n"
		utf16BOM := []byte{0xFF, 0xFE}
		for _, ch := range "hello utf16\n" {
			utf16BOM = append(utf16BOM, byte(ch), 0x00)
		}
		u16Path := filepath.Join(encDir, "bom.txt")
		if err := os.WriteFile(u16Path, utf16BOM, 0o644); err != nil {
			t.Fatal(err)
		}

		// Auto-detect UTF-16LE BOM without passing -E!
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--no-config", "utf16", u16Path}, nil, &out, &errBuf)
		if code != 0 || out.String() != "hello utf16\n" {
			t.Fatalf("gg auto UTF-16LE BOM: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// Latin-1 "caf\xe9\n" -> UTF-8 "café\n"
		latPath := filepath.Join(encDir, "latin1.txt")
		if err := os.WriteFile(latPath, []byte("caf\xe9\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--no-config", "-E", "latin1", "café", latPath}, nil, &out, &errBuf)
		if code != 0 || out.String() != "café\n" {
			t.Fatalf("gg -E latin1: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// Windows-1252 "\x80100\n" -> UTF-8 "€100\n"
		winPath := filepath.Join(encDir, "cp1252.txt")
		if err := os.WriteFile(winPath, []byte("\x80100\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--no-config", "-E", "windows-1252", "€100", winPath}, nil, &out, &errBuf)
		if code != 0 || out.String() != "€100\n" {
			t.Fatalf("gg -E windows-1252: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}
}

func TestConfigurableDefaultMode(t *testing.T) {
	dir := makeModeFixture(t)
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config")
	t.Setenv("GGREP_CONFIG_PATH", cfgPath)
	t.Setenv("GGREP_MODE", "")

	// 1. Config file sets default mode to grep (BRE: '+' is literal).
	if err := os.WriteFile(cfgPath, []byte("mode = \"grep\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("/usr/local/bin/gg", []string{"foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foo+bar\n" {
			t.Fatalf("config mode=grep BRE: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 2. --no-config ignores config file mode and falls back to ripgrep (ERE: '+' is quantifier).
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("gg", []string{"--no-config", "foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foooobar\n" {
			t.Fatalf("--no-config fallback to rg: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 3. Explicit --rg overrides config mode=grep (and GGREP_MODE=grep).
	t.Setenv("GGREP_MODE", "grep")
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("gg", []string{"--rg", "foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foooobar\n" {
			t.Fatalf("explicit --rg override: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 4. Symlink argv[0]="rg" always stays in ripgrep mode even when GGREP_MODE=grep.
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("/opt/homebrew/bin/rg", []string{"foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foooobar\n" {
			t.Fatalf("argv[0]=rg ignores GGREP_MODE: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 5. GGREP_MODE overrides config file for egrep, fgrep, find, fd.
	t.Setenv("GGREP_MODE", "egrep")
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foooobar\n" {
			t.Fatalf("GGREP_MODE=egrep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	t.Setenv("GGREP_MODE", "fgrep")
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"a.*b"}, strings.NewReader("a.*b\naxxxb\n"), &out, &errBuf)
		if code != 0 || out.String() != "a.*b\n" {
			t.Fatalf("GGREP_MODE=fgrep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	t.Setenv("GGREP_MODE", "find")
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{dir, "-name", "alpha.go"}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "alpha.go") {
			t.Fatalf("GGREP_MODE=find: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	t.Setenv("GGREP_MODE", "fd")
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"-e", "md", "", dir}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "leaf.md") {
			t.Fatalf("GGREP_MODE=fd: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 6. Explicit --egrep and --fgrep leading flags override GGREP_MODE=fd.
	{
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--egrep", "foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foooobar\n" {
			t.Fatalf("explicit --egrep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--fgrep", "a.*b"}, strings.NewReader("a.*b\naxxxb\n"), &out, &errBuf)
		if code != 0 || out.String() != "a.*b\n" {
			t.Fatalf("explicit --fgrep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 7. gg management commands (--cache-clear, --link-status) keep working even when GGREP_MODE=grep.
	t.Setenv("GGREP_MODE", "grep")
	{
		cacheDir := t.TempDir()
		var out, errBuf bytes.Buffer
		code := cli.Run([]string{"--cache-dir", cacheDir, "--cache-clear"}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "cleared 0 cache file(s)") {
			t.Fatalf("management --cache-clear under GGREP_MODE=grep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
		out.Reset()
		errBuf.Reset()
		code = cli.Run([]string{"--link-status=" + t.TempDir()}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "rg") {
			t.Fatalf("management --link-status under GGREP_MODE=grep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}
}

func TestSetModeCLI(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "ggrep", "config")
	t.Setenv("GGREP_CONFIG_PATH", cfgPath)
	t.Setenv("GGREP_MODE", "")

	// 1. Space-separated: gg --set-mode grep
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("gg", []string{"--set-mode", "grep"}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "default mode set to grep") {
			t.Fatalf("--set-mode grep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
		// Subsequent invocation uses grep BRE semantics ('+' is literal).
		out.Reset()
		errBuf.Reset()
		code = cli.RunWithProgram("gg", []string{"foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foo+bar\n" {
			t.Fatalf("after --set-mode grep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 2. Switching back while default mode is grep: gg --set-mode=rg
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("gg", []string{"--set-mode=rg"}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "default mode set to rg") {
			t.Fatalf("--set-mode=rg while default=grep: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
		// Subsequent invocation uses ripgrep ERE semantics ('+' is quantifier).
		out.Reset()
		errBuf.Reset()
		code = cli.RunWithProgram("gg", []string{"foo+bar"}, strings.NewReader("foo+bar\nfoooobar\n"), &out, &errBuf)
		if code != 0 || out.String() != "foooobar\n" {
			t.Fatalf("after --set-mode=rg: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}

	// 3. Note printed when GGREP_MODE overrides the newly saved config mode.
	t.Setenv("GGREP_MODE", "find")
	{
		var out, errBuf bytes.Buffer
		code := cli.RunWithProgram("gg", []string{"--set-mode=grep"}, nil, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "GGREP_MODE=find") {
			t.Fatalf("--set-mode with GGREP_MODE override note: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	}
	t.Setenv("GGREP_MODE", "")

	// 4. Error cases: missing value, empty value, invalid mode.
	for _, argv := range [][]string{
		{"--set-mode"},
		{"--set-mode="},
		{"--set-mode=bogus"},
	} {
		var out, errBuf bytes.Buffer
		if code := cli.RunWithProgram("gg", argv, nil, &out, &errBuf); code != 2 || errBuf.Len() == 0 {
			t.Fatalf("expected exit 2 + error for %v, got code=%d out=%q err=%q", argv, code, out.String(), errBuf.String())
		}
	}
}
