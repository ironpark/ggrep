package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func setupCorpus(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	write := func(rel string, content []byte) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Create .git dir so .gitignore is respected (just like ripgrep)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	write(".gitignore", []byte("*.log\n!keep.log\nignored_dir/\n"))
	write("a.go", []byte("package main\n\nfunc HelloWorld() {\n\t// TODO: greet\n\tprintln(\"hello world\")\n}\n"))
	write("b.rs", []byte("fn main() {\n    // FIXME: add args\n    println!(\"Hello, world!\");\n    let foo = 1234;\n    let foobar = 5678;\n}\n"))
	write("sub/c.py", []byte("def greet(name):\n    print('hello ' + name)\n    # HACK: temp\n    return 2026\n"))
	write("sub/d.txt", []byte("alpha\nbeta\ngamma\ndelta\nepsilon\nzeta\n"))
	write("skip.log", []byte("hello from ignored log\n"))
	write("keep.log", []byte("hello from kept log\n"))
	write("ignored_dir/secret.txt", []byte("hello from ignored dir\n"))
	write(".hidden.txt", []byte("hello from hidden file\n"))
	write("bin.dat", []byte("hello\x00binary\x00data\n"))

	return dir
}

func runRG(t *testing.T, dir string, args []string, stdin string) (string, int) {
	t.Helper()
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg not installed")
	}
	if ver, verr := exec.Command(rgPath, "--version").Output(); verr != nil || !strings.HasPrefix(string(ver), "ripgrep ") {
		t.Skipf("installed rg is not ripgrep (%q)", strings.TrimSpace(string(ver)))
	}
	cmd := exec.Command(rgPath, append([]string{"--no-config"}, args...)...)
	cmd.Dir = dir
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err = cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("rg failed: %v", err)
		}
	}
	return out.String(), code
}

func runGGrep(t *testing.T, dir string, args []string, stdin string) (string, int) {
	t.Helper()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origDir)

	var out, errBuf bytes.Buffer
	var inR *strings.Reader
	if stdin != "" {
		inR = strings.NewReader(stdin)
	}
	var code int
	if inR != nil {
		code = Run(append([]string{"--no-config"}, args...), inR, &out, &errBuf)
	} else {
		code = Run(append([]string{"--no-config"}, args...), nil, &out, &errBuf)
	}
	return out.String(), code
}

func sortLines(s string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

func TestParityWithRipgrep(t *testing.T) {
	dir := setupCorpus(t)

	cases := []struct {
		name      string
		args      []string
		stdin     string
		exactOrd  bool // require exact line order (e.g. single file, --sort=path, context)
	}{
		{"simple literal", []string{"hello"}, "", false},
		{"ignore case -i", []string{"-i", "hello"}, "", false},
		{"smart case lowercase", []string{"-S", "hello"}, "", false},
		{"smart case mixed", []string{"-S", "Hello"}, "", false},
		{"fixed strings -F", []string{"-F", "println!(\"Hello"}, "", false},
		{"line numbers -n", []string{"-n", "hello"}, "", false},
		{"word regexp -w", []string{"-w", "foo"}, "", false},
		{"line regexp -x", []string{"-x", "beta"}, "", false},
		{"multi -e patterns", []string{"-e", "TODO", "-e", "FIXME", "-e", "HACK"}, "", false},
		{"regex alternation", []string{"TODO|FIXME|HACK"}, "", false},
		{"regex prefix", []string{`func [A-Za-z]+\(\)`}, "", false},
		{"regex digits", []string{`[0-9]{4}`}, "", false},
		{"count -c", []string{"-c", "hello"}, "", false},
		{"count-matches", []string{"--count-matches", "l"}, "", false},
		{"files with matches -l", []string{"-l", "hello"}, "", false},
		{"files without match", []string{"--files-without-match", "TODO"}, "", false},
		{"only matching -o", []string{"-o", "-n", `TODO|FIXME|HACK`}, "", false},
		{"replace -r", []string{"-r", "REPLACED", "hello"}, "", false},
		{"invert match -v single file", []string{"-v", "gamma", "sub/d.txt"}, "", true},
		{"context -C1 single file", []string{"-C1", "-n", "gamma", "sub/d.txt"}, "", true},
		{"context -C1 multi-file sorted", []string{"--sort=path", "-C1", "-n", "hello"}, "", true},
		{"before/after -B1 -A2", []string{"-B1", "-A2", "-n", "gamma", "sub/d.txt"}, "", true},
		{"column and byte-offset", []string{"--column", "-b", "gamma", "sub/d.txt"}, "", true},
		{"vimgrep", []string{"--vimgrep", "hello", "a.go"}, "", true},
		{"max-count -m1", []string{"-m1", "-n", "e", "sub/d.txt"}, "", true},
		{"type filter -t go", []string{"-t", "go", "hello"}, "", false},
		{"type-not -T go", []string{"-T", "go", "hello"}, "", false},
		{"glob -g *.rs", []string{"-g", "*.rs", "println"}, "", false},
		{"glob exclude -g !*.rs", []string{"-g", "!*.rs", "hello"}, "", false},
		{"hidden -.", []string{"-.", "hello"}, "", false},
		{"unrestricted -u", []string{"-u", "hello"}, "", false},
		{"unrestricted -uu", []string{"-uu", "hello"}, "", false},
		{"files list --files", []string{"--files"}, "", false},
		{"sort path", []string{"--sort=path", "-n", "hello"}, "", true},
		{"quiet match -q", []string{"-q", "hello"}, "", true},
		{"quiet nomatch -q", []string{"-q", "DOES_NOT_EXIST_999"}, "", true},
		{"no match exit 1", []string{"DOES_NOT_EXIST_999"}, "", true},
		{"stdin piped", []string{"-n", "world"}, "hello\nhello world\nbye\n", true},
		{"multiline -U", []string{"-U", "-n", `alpha\nbeta`, "sub/d.txt"}, "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rgOut, rgCode := runRG(t, dir, tc.args, tc.stdin)
			ggOut, ggCode := runGGrep(t, dir, tc.args, tc.stdin)

			if ggCode != rgCode {
				t.Fatalf("exit code mismatch: rg=%d ggrep=%d\nrg out:\n%s\nggrep out:\n%s", rgCode, ggCode, rgOut, ggOut)
			}
			if tc.exactOrd {
				if ggOut != rgOut {
					t.Fatalf("output mismatch (exact):\n--- rg ---\n%s\n--- ggrep ---\n%s", rgOut, ggOut)
				}
			} else {
				if sortLines(ggOut) != sortLines(rgOut) {
					t.Fatalf("output mismatch (sorted):\n--- rg ---\n%s\n--- ggrep ---\n%s", sortLines(rgOut), sortLines(ggOut))
				}
			}
		})
	}
}

func TestTypeListParityWithRG16(t *testing.T) {
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg not installed")
	}
	verOut, err := exec.Command(rgPath, "--version").Output()
	if err != nil || !strings.HasPrefix(string(verOut), "ripgrep 16.") {
		t.Skipf("skipping exact --type-list parity: installed rg is %q (not ripgrep 16.x)", strings.TrimSpace(string(verOut)))
	}
	dir := t.TempDir()
	rgOut, rgCode := runRG(t, dir, []string{"--type-list"}, "")
	ggOut, ggCode := runGGrep(t, dir, []string{"--type-list"}, "")
	if rgCode != 0 || ggCode != 0 {
		t.Fatalf("unexpected exit codes: rg=%d gg=%d", rgCode, ggCode)
	}
	if ggOut != rgOut {
		t.Fatalf("--type-list mismatch vs ripgrep 16:\n--- ggrep ---\n%s\n--- rg ---\n%s", ggOut, rgOut)
	}
}
