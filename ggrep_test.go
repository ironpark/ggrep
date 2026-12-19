package ggrep_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/ironpark/ggrep"
)

func ExampleSearchString() {
	text := "package main\n// TODO: refactor\nfunc main() {}\n// FIXME: handle err\n"
	matches, err := ggrep.SearchString("TODO|FIXME", text)
	if err != nil {
		panic(err)
	}
	for _, m := range matches {
		fmt.Printf("L%d:%d %s\n", m.LineNumber, m.Column, m.Line)
	}
	// Output:
	// L2:4 // TODO: refactor
	// L4:4 // FIXME: handle err
}

func ExampleCompile() {
	eng, err := ggrep.Compile("hello", ggrep.WithIgnoreCase(), ggrep.WithWordRegexp())
	if err != nil {
		panic(err)
	}
	fmt.Println(eng.Strategy(), eng.HasMatch([]byte("say HELLO world")), eng.Count([]byte("hello\nhelloWorld\nHELLO\n")))
	// Output:
	// simd-memmem true 2
}

func setupTestTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(".gitignore", "*.log\n")
	write("a.go", "package a\n// TODO: alpha\nfunc Foo() {}\n")
	write("b.rs", "fn main() {\n    // FIXME: beta\n    println!(\"hi\");\n}\n")
	write("skip.log", "// TODO: ignored log\n")
	write(".hidden.go", "// TODO: hidden\n")
	write("bin.dat", "TODO\x00binary\n")
	return dir
}

func TestPackageSearchAndFilters(t *testing.T) {
	dir := setupTestTree(t)
	ctx := context.Background()

	// Default respects .gitignore, skips hidden & binary
	matches, err := ggrep.Search(ctx, "TODO|FIXME", []string{dir}, ggrep.WithSort("path", false))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %d: %+v", len(matches), matches)
	}
	if !strings.HasSuffix(matches[0].Path, "a.go") || matches[0].LineNumber != 2 || matches[0].Column != 4 {
		t.Fatalf("unexpected first match: %+v", matches[0])
	}
	if len(matches[0].Submatches) != 1 || matches[0].Line[matches[0].Submatches[0].Start:matches[0].Submatches[0].End] != "TODO" {
		t.Fatalf("unexpected submatches: %+v", matches[0].Submatches)
	}

	// File type filter (-t go)
	goMatches, err := ggrep.Search(ctx, "TODO|FIXME", []string{dir}, ggrep.WithTypes("go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(goMatches) != 1 || !strings.HasSuffix(goMatches[0].Path, "a.go") {
		t.Fatalf("expected 1 go match, got %+v", goMatches)
	}

	// Unrestricted (-uuu) finds ignored, hidden, and binary files
	allMatches, err := ggrep.Search(ctx, "TODO|FIXME", []string{dir}, ggrep.WithUnrestricted(3))
	if err != nil {
		t.Fatal(err)
	}
	if len(allMatches) != 5 {
		t.Fatalf("expected 5 matches with unrestricted=3, got %d: %+v", len(allMatches), allMatches)
	}

	// Files listing
	files, err := ggrep.Files(ctx, []string{dir}, ggrep.WithTypes("go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !strings.HasSuffix(files[0], "a.go") {
		t.Fatalf("expected [a.go], got %v", files)
	}
}

func TestEngineContextInvertMultilineReplace(t *testing.T) {
	data := []byte("line1\nline2\nMATCH_ME here\nline4\nline5\n")

	// Context lines (-C 1)
	eng, err := ggrep.Compile("MATCH_ME", ggrep.WithContext(1))
	if err != nil {
		t.Fatal(err)
	}
	ms := eng.SearchBytes(data)
	if len(ms) != 1 {
		t.Fatalf("expected 1 match, got %d", len(ms))
	}
	if len(ms[0].Before) != 1 || ms[0].Before[0].Text != "line2" || ms[0].Before[0].LineNumber != 2 {
		t.Fatalf("unexpected before context: %+v", ms[0].Before)
	}
	if len(ms[0].After) != 1 || ms[0].After[0].Text != "line4" || ms[0].After[0].LineNumber != 4 {
		t.Fatalf("unexpected after context: %+v", ms[0].After)
	}

	// Invert match (-v)
	inv, err := ggrep.Compile("MATCH_ME", ggrep.WithInvertMatch())
	if err != nil {
		t.Fatal(err)
	}
	if got := inv.Count(data); got != 4 {
		t.Fatalf("expected 4 inverted lines, got %d", got)
	}

	// Multiline (-U)
	ml, err := ggrep.Compile(`line2\nMATCH_ME`, ggrep.WithMultiline())
	if err != nil {
		t.Fatal(err)
	}
	mlMatches := ml.SearchBytes(data)
	if len(mlMatches) != 1 || mlMatches[0].LineNumber != 2 {
		t.Fatalf("unexpected multiline matches: %+v", mlMatches)
	}

	// Replace
	rep, err := ggrep.Compile(`(\w+)_ME`, ggrep.WithReplace("${1}_DONE"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(rep.ReplaceLine([]byte("MATCH_ME here"))); got != "MATCH_DONE here" {
		t.Fatalf("unexpected replace: %q", got)
	}
}

func TestEngineConcurrencyAndCancel(t *testing.T) {
	eng, err := ggrep.Compile(`\w{5}\s+\w{5}`)
	if err != nil {
		t.Fatal(err)
	}
	if eng.Strategy() != "lazy-dfa" {
		t.Fatalf("expected lazy-dfa strategy, got %s", eng.Strategy())
	}

	// Concurrent SearchBytes across goroutines (verified with -race)
	buf := []byte(strings.Repeat("abcde fghij\nhello world\n", 100))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if cnt := eng.Count(buf); cnt != 200 {
				t.Errorf("expected 200, got %d", cnt)
			}
		})
	}
	wg.Wait()

	// SearchReader + early cancel
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ggrep.SearchReader(ctx, "hello", strings.NewReader("hello\nworld\n"))
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestRunCLI(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := ggrep.RunCLI([]string{"--no-config", "-n", "world"}, strings.NewReader("hello\nworld\n"), &out, &errBuf)
	if code != 0 || out.String() != "2:world\n" {
		t.Fatalf("RunCLI code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}

func TestStreamingSearchReaderAndErrorHandler(t *testing.T) {
	// Build a >600KB multi-chunk stream crossing the 256KB streaming chunk boundary
	line := strings.Repeat("a", 99) + "\n" // 100 bytes per line
	var sb strings.Builder
	for i := 1; i <= 6500; i++ {
		if i == 10 || i == 2561 || i == 6499 {
			sb.WriteString("TARGET_LINE_HERE\n")
		} else {
			sb.WriteString(line)
		}
	}
	data := []byte(sb.String())

	eng, err := ggrep.Compile("TARGET_LINE_HERE")
	if err != nil {
		t.Fatal(err)
	}
	want := eng.SearchBytes(data)
	got, err := eng.SearchReader(context.Background(), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) || len(got) != 3 {
		t.Fatalf("streaming SearchReader count got=%d want=%d", len(got), len(want))
	}
	for i := range want {
		if got[i].LineNumber != want[i].LineNumber || got[i].ByteOffset != want[i].ByteOffset || got[i].Line != want[i].Line {
			t.Fatalf("streaming SearchReader[%d] mismatch:\ngot =%+v\nwant=%+v", i, got[i], want[i])
		}
	}

	// WithErrorHandler on an unreadable file
	dir := t.TempDir()
	unreadable := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(unreadable, []byte("needle\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(unreadable, 0o644)

	if runtime.GOOS != "windows" && os.Geteuid() != 0 { // Windows ignores POSIX chmod 0000; skip if root
		var gotErrs []string
		_, _ = ggrep.Search(context.Background(), "needle", []string{dir}, ggrep.WithErrorHandler(func(path string, err error) {
			gotErrs = append(gotErrs, path)
		}))
		if len(gotErrs) != 1 {
			t.Fatalf("expected 1 error callback for unreadable file, got %v", gotErrs)
		}
	}
}
