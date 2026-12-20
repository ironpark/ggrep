package ggrep_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ironpark/ggrep"
)

func ExampleOpenIndex() {
	ctx := context.Background()

	// Create a temporary repository and cache directory for the example.
	repoDir, err := os.MkdirTemp("", "ggrep-example-repo-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(repoDir)
	cacheDir, err := os.MkdirTemp("", "ggrep-example-cache-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(cacheDir)

	_ = os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\nfunc HandleAuth() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "util.go"), []byte("package main\nfunc Helper() {}\n"), 0o644)

	idx, err := ggrep.OpenIndex(ctx, repoDir,
		ggrep.WithIndexCacheDir(cacheDir),
		ggrep.WithRefreshMode(ggrep.RefreshManual),
	)
	if err != nil {
		panic(err)
	}
	defer idx.Close()

	matches, err := idx.Search(ctx, "HandleAuth")
	if err != nil {
		panic(err)
	}
	for _, m := range matches {
		fmt.Printf("%s:%d:%s\n", m.Path, m.LineNumber, m.Line)
	}
	// Output:
	// main.go:2:func HandleAuth() {}
}
