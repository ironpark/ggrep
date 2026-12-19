package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsReadableStdin(t *testing.T) {
	dir := t.TempDir()

	regular, err := os.Create(filepath.Join(dir, "f.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Close()

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	dirFile, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer dirFile.Close()

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()

	closed, err := os.Open(filepath.Join(dir, "f.txt"))
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()

	cases := []struct {
		name string
		r    any
		want bool
	}{
		{"regular file", regular, true},
		{"pipe", pr, true},
		{"directory", dirFile, false},
		{"/dev/null", devNull, false},
		{"closed file", closed, false},
		{"non-file reader", strings.NewReader("x"), true},
		{"nil", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got bool
			switch r := c.r.(type) {
			case *os.File:
				got = isReadableStdin(r)
			case *strings.Reader:
				got = isReadableStdin(r)
			default:
				got = isReadableStdin(nil)
			}
			if got != c.want {
				t.Fatalf("isReadableStdin = %v, want %v", got, c.want)
			}
		})
	}
}

// With -f -, stdin holds the patterns, so the current directory is searched
// (ripgrep does the same) instead of the already-drained stdin.
func TestPatternFileFromStdinSearchesCwd(t *testing.T) {
	dir := setupCorpus(t)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pw.WriteString("HelloWorld\n"); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	defer pr.Close()

	oldStdin := os.Stdin
	os.Stdin = pr
	defer func() { os.Stdin = oldStdin }()

	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origDir)

	var out, errBuf bytes.Buffer
	code := Run([]string{"--no-config", "--no-heading", "-f", "-"}, pr, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errBuf.String())
	}
	if want := "a.go:func HelloWorld() {\n"; out.String() != want {
		t.Fatalf("output %q, want %q", out.String(), want)
	}
}
