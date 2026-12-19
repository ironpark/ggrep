package ggrep_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"

	"github.com/ironpark/ggrep"
)

func ExampleSearchFS() {
	fsys := fstest.MapFS{
		"main.go":    &fstest.MapFile{Data: []byte("package main\n// TODO: ship it\n")},
		"sub/app.go": &fstest.MapFile{Data: []byte("package sub\n// FIXME: edge case\n")},
		"notes.txt":  &fstest.MapFile{Data: []byte("nothing here\n")},
	}
	matches, err := ggrep.SearchFS(context.Background(), fsys, "TODO|FIXME", nil,
		ggrep.WithSort("path", false),
	)
	if err != nil {
		panic(err)
	}
	for _, m := range matches {
		fmt.Printf("%s:%d: %s\n", m.Path, m.LineNumber, m.Line)
	}
	// Output:
	// main.go:2: // TODO: ship it
	// sub/app.go:2: // FIXME: edge case
}

func TestSearchFSMapFS(t *testing.T) {
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write([]byte("compressed TODO inside gzip\n"))
	_ = gzw.Close()

	fsys := fstest.MapFS{
		".git":             &fstest.MapFile{Mode: fs.ModeDir | 0o755},
		".gitignore":       &fstest.MapFile{Data: []byte("*.log\nignored_dir/\n")},
		"a.go":             &fstest.MapFile{Data: []byte("package a\n// TODO: one\n")},
		"sub/b.rs":         &fstest.MapFile{Data: []byte("// FIXME: two\nfn main() {}\n")},
		"skip.log":         &fstest.MapFile{Data: []byte("TODO: skipped by gitignore\n")},
		"ignored_dir/c.go": &fstest.MapFile{Data: []byte("TODO: skipped dir\n")},
		".hidden.go":       &fstest.MapFile{Data: []byte("TODO: hidden\n")},
		"bin.dat":          &fstest.MapFile{Data: []byte("TODO\x00binary\n")},
		"archive.txt.gz":   &fstest.MapFile{Data: gzBuf.Bytes()},
	}

	ctx := context.Background()

	// Default SearchFS respects .gitignore, skips hidden & binary
	matches, err := ggrep.SearchFS(ctx, fsys, "TODO|FIXME", nil, ggrep.WithSort("path", false))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 || matches[0].Path != "a.go" || matches[1].Path != "sub/b.rs" {
		t.Fatalf("unexpected SearchFS matches: %+v", matches)
	}

	// Search subdirectory path inside FS
	subMatches, err := ggrep.SearchFS(ctx, fsys, "FIXME", []string{"sub"})
	if err != nil {
		t.Fatal(err)
	}
	if len(subMatches) != 1 || subMatches[0].Path != "sub/b.rs" {
		t.Fatalf("unexpected sub matches: %+v", subMatches)
	}

	// WithFS option routes Search / SearchFile / Walk / Files seamlessly to fs.FS
	eng, err := ggrep.Compile("TODO|FIXME", ggrep.WithFS(fsys), ggrep.WithTypes("go"), ggrep.WithSort("path", false))
	if err != nil {
		t.Fatal(err)
	}
	goMatches, err := eng.Search(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(goMatches) != 1 || goMatches[0].Path != "a.go" {
		t.Fatalf("WithFS Search expected [a.go], got %+v", goMatches)
	}

	single, err := eng.SearchFile("a.go")
	if err != nil || len(single) != 1 || single[0].LineNumber != 2 {
		t.Fatalf("WithFS SearchFile unexpected: %+v, err=%v", single, err)
	}

	files, err := ggrep.Files(ctx, nil, ggrep.WithFS(fsys), ggrep.WithSort("path", false))
	if err != nil {
		t.Fatal(err)
	}
	// a.go, archive.txt.gz, bin.dat, sub/b.rs (binary check happens at search time, not file listing)
	if len(files) != 4 {
		t.Fatalf("Files with WithFS expected 4 files, got %v", files)
	}

	// Search gzipped file inside MapFS with WithSearchZip
	zipMatches, err := ggrep.SearchFS(ctx, fsys, "compressed TODO", []string{"archive.txt.gz"}, ggrep.WithSearchZip())
	if err != nil {
		t.Fatal(err)
	}
	if len(zipMatches) != 1 || zipMatches[0].Line != "compressed TODO inside gzip" {
		t.Fatalf("WithSearchZip on fs.FS failed: %+v", zipMatches)
	}

	// Unrestricted(3) searches ignored, hidden, and binary files (excluding .gz)
	allMatches, err := ggrep.SearchFS(ctx, fsys, "TODO|FIXME", nil,
		ggrep.WithUnrestricted(3),
		ggrep.WithGlobs("!*.gz"),
		ggrep.WithSort("path", false),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(allMatches) != 6 {
		t.Fatalf("expected 6 matches with Unrestricted(3), got %d: %+v", len(allMatches), allMatches)
	}
}

func TestSearchFSZipAndDirFS(t *testing.T) {
	// 1. Search directly inside an in-memory archive/zip.Reader (implements fs.FS!)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f1, _ := zw.Create("src/hello.go")
	_, _ = f1.Write([]byte("package src\nfunc Hello() string { return \"needle\" }\n"))
	f2, _ := zw.Create("src/other.txt")
	_, _ = f2.Write([]byte("no match here\n"))
	_ = zw.Close()

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}

	matches, err := ggrep.SearchFS(context.Background(), zr, "needle", nil, ggrep.WithTypes("go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].Path != "src/hello.go" || matches[0].LineNumber != 2 {
		t.Fatalf("zip.Reader SearchFS unexpected: %+v", matches)
	}

	// 2. Search os.DirFS
	dir := setupTestTree(t)
	dirMatches, err := ggrep.SearchFS(context.Background(), os.DirFS(dir), "TODO|FIXME", nil, ggrep.WithSort("path", false))
	if err != nil {
		t.Fatal(err)
	}
	if len(dirMatches) != 2 || dirMatches[0].Path != "a.go" || dirMatches[1].Path != "b.rs" {
		t.Fatalf("os.DirFS SearchFS unexpected: %+v", dirMatches)
	}
}
