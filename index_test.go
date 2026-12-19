package ggrep_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"

	"github.com/ironpark/ggrep"
)

func matchSet(matches []ggrep.Match, root string) []string {
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		p := m.Path
		if filepath.IsAbs(p) {
			if rel, err := filepath.Rel(root, p); err == nil {
				p = filepath.ToSlash(rel)
			}
		} else {
			p = filepath.ToSlash(p)
		}
		out = append(out, p+":"+string(rune('0'+m.LineNumber%10))+":"+m.Line)
	}
	slices.Sort(out)
	return out
}

func TestPublicIndexAPIScopeAndReentrantCallbacks(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cacheDir := t.TempDir()

	_ = os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(repo, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("*.log\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\nfunc NeedleAlpha() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "sub", "helper.go"), []byte("package sub\nfunc NeedleBeta() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "debug.log"), []byte("NeedleAlpha in log\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "trunc.bin"), []byte("key\x00abc\n"), 0o644)

	idx, err := ggrep.OpenIndex(ctx, repo,
		ggrep.WithIndexCacheDir(cacheDir),
		ggrep.WithRefreshMode(ggrep.RefreshManual),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	// SearchIn subpath
	ms, err := idx.SearchIn(ctx, "Needle", []string{"sub"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Path != "sub/helper.go" {
		t.Fatalf("SearchIn(sub) = %+v, want [sub/helper.go]", ms)
	}

	// Positive glob returns ErrIndexScopeMismatch by default
	if _, err := idx.Search(ctx, "Needle", ggrep.WithGlobs("*.log")); !errors.Is(err, ggrep.ErrIndexScopeMismatch) {
		t.Fatalf("expected ErrIndexScopeMismatch for positive glob, got %v", err)
	}

	// Negative glob works directly
	ms, err = idx.Search(ctx, "Needle", ggrep.WithGlobs("!sub/**"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Path != "main.go" {
		t.Fatalf("negative glob = %+v, want [main.go]", ms)
	}

	// --max-bytes 3 on key\x00abc must still find "key" (FlagBinary included when maxBytes < 8192!)
	ms, err = idx.Search(ctx, "key", ggrep.WithMaxBytes(3))
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Path != "trunc.bin" {
		t.Fatalf("maxBytes=3 on binary file = %+v, want [trunc.bin]", ms)
	}

	// Re-entrant Invalidate inside SearchFunc must NOT deadlock!
	called := false
	err = idx.SearchFunc(ctx, "NeedleAlpha", func(m ggrep.Match) bool {
		called = true
		if ierr := idx.Invalidate(m.Path); ierr != nil {
			t.Errorf("re-entrant Invalidate failed: %v", ierr)
		}
		return false
	})
	if err != nil || !called {
		t.Fatalf("SearchFunc re-entrant Invalidate: err=%v called=%v", err, called)
	}

	// Re-entrant Close inside SearchFunc must NOT deadlock or crash!
	err = idx.SearchFunc(ctx, "NeedleBeta", func(m ggrep.Match) bool {
		_ = idx.Close()
		return false
	})
	if err != nil {
		t.Fatalf("SearchFunc re-entrant Close: err=%v", err)
	}

	// WithScopeMismatchFallback handles positive globs seamlessly
	idx2, err := ggrep.OpenIndex(ctx, repo,
		ggrep.WithIndexCacheDir(cacheDir),
		ggrep.WithScopeMismatchFallback(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer idx2.Close()
	ms, err = idx2.Search(ctx, "NeedleAlpha", ggrep.WithGlobs("*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || !strings.HasSuffix(ms[0].Path, "debug.log") {
		t.Fatalf("WithScopeMismatchFallback positive glob = %+v, want debug.log", ms)
	}

	// Files iterator
	var listed []string
	for p := range idx2.Files(ctx) {
		listed = append(listed, p)
	}
	if !slices.Contains(listed, "main.go") || !slices.Contains(listed, "sub/helper.go") {
		t.Fatalf("Files() missing expected entries: %v", listed)
	}
}

func TestCLICacheParity(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	aPath := filepath.Join(repo, "a.go")
	bPath := filepath.Join(repo, "b.go")
	_ = os.WriteFile(aPath, []byte("package main\nfunc CacheTarget() {}\n"), 0o644)
	_ = os.WriteFile(bPath, []byte("package main\nfunc OtherFunc() {}\n"), 0o644)
	// Age fixture mtimes past filesystem clock granularity (e.g. Windows NTFS ~15.6ms ticks)
	// so racy-clean does not force b.go dirty on immediate RefreshStrict.
	past := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(aPath, past, past)
	_ = os.Chtimes(bPath, past, past)

	var outUncached, errUncached bytes.Buffer
	c1 := ggrep.RunCLI([]string{"-n", "--sort=path", "CacheTarget", repo}, nil, &outUncached, &errUncached)

	var outCached, errCached bytes.Buffer
	c2 := ggrep.RunCLI([]string{"--cache", "--cache-dir=" + cacheDir, "--debug", "-n", "--sort=path", "CacheTarget", repo}, nil, &outCached, &errCached)

	if c1 != 0 || c2 != 0 {
		t.Fatalf("exit codes: uncached=%d cached=%d stderr=%s", c1, c2, errCached.String())
	}
	if outUncached.String() != outCached.String() {
		t.Fatalf("CLI cache output mismatch:\nuncached: %q\ncached:   %q", outUncached.String(), outCached.String())
	}
	if !strings.Contains(errCached.String(), "DEBUG: index candidates=1/2") {
		t.Fatalf("expected index debug telemetry, got %q", errCached.String())
	}
}

func TestHomunIndexVsUncachedParity(t *testing.T) {
	patPool := gen.OneOf(
		"AlphaNeedle",
		"BetaToken",
		"AlphaNeedle|BetaToken",
		"start",
		"\u017ftart",
		"kelvin",
		"\u212aelvin",
		"ab",
		`[a-z]{4}[0-9]{2}`,
		`func\s+[A-Za-z_]+`,
		"key",
	)
	contentPool := gen.OneOf(
		"package main\nfunc AlphaNeedle() {}\n",
		"hello BetaToken world 1234\n",
		"prefix \u017ftart and \u212aelvin end\n",
		"abcd12 xyz\n",
		"key\x00binary_payload\n",
		"",
		"line1\nline2\nBetaToken\n",
	)

	homun.Check(t, func(t *homun.T) {
		ctx := context.Background()
		repo := t.TempDir()
		cacheDir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
		_ = os.MkdirAll(filepath.Join(repo, "sub"), 0o755)

		nFiles := t.Draw("nFiles", gen.IntRange(2, 6))
		names := []string{"a.go", "b.txt", "sub/c.go", "sub/d.txt", "e.bin", "f.go"}
		for i := range nFiles {
			c := t.Draw("initContent", contentPool)
			_ = os.WriteFile(filepath.Join(repo, filepath.FromSlash(names[i])), []byte(c), 0o644)
		}

		// Open index with strict refresh + small trigram cap to also exercise FlagUnindexed!
		maxTri := t.Draw("maxTri", gen.OneOf(10, 30000))
		idx, err := ggrep.OpenIndex(ctx, repo,
			ggrep.WithIndexCacheDir(cacheDir),
			ggrep.WithMaxTrigramsPerFile(maxTri),
			ggrep.WithRefreshMode(ggrep.RefreshStrict),
			ggrep.WithScopeMismatchFallback(),
		)
		if err != nil {
			t.Fatalf("OpenIndex failed: %v", err)
		}
		defer idx.Close()

		// Apply a random mutation (edit, create, delete, or .gitignore change)
		mut := t.Draw("mut", gen.IntRange(0, 4))
		switch mut {
		case 1:
			_ = os.WriteFile(filepath.Join(repo, "a.go"), []byte(t.Draw("edit", contentPool)), 0o644)
		case 2:
			_ = os.WriteFile(filepath.Join(repo, "sub", "new.go"), []byte(t.Draw("new", contentPool)), 0o644)
		case 3:
			_ = os.Remove(filepath.Join(repo, "b.txt"))
		case 4:
			_ = os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("*.txt\n"), 0o644)
		}

		pat := t.Draw("pat", patPool)
		ci := t.Draw("ci", gen.Bool())
		fixed := t.Draw("fixed", gen.Bool())
		inv := t.Draw("inv", gen.Bool())
		asText := t.Draw("asText", gen.Bool())
		onlyGo := t.Draw("onlyGo", gen.Bool())

		var opts []ggrep.Option
		if ci {
			opts = append(opts, ggrep.WithIgnoreCase())
		}
		if fixed {
			opts = append(opts, ggrep.WithFixedStrings())
		}
		if inv {
			opts = append(opts, ggrep.WithInvertMatch())
		}
		if asText {
			opts = append(opts, ggrep.WithText())
		}
		if onlyGo {
			opts = append(opts, ggrep.WithTypes("go"))
		}

		want, err := ggrep.Search(ctx, pat, []string{repo}, opts...)
		if err != nil {
			t.Fatalf("uncached Search failed: %v", err)
		}
		got, err := idx.Search(ctx, pat, opts...)
		if err != nil {
			t.Fatalf("indexed Search failed: %v", err)
		}

		wantSet := matchSet(want, repo)
		gotSet := matchSet(got, repo)
		t.Cover("has_matches", 10.0, len(wantSet) > 0)
		t.Cover("mutated", 10.0, mut > 0)
		if !slices.Equal(wantSet, gotSet) {
			t.Fatalf("parity mismatch (pat=%q ci=%v fixed=%v inv=%v text=%v go=%v mut=%d maxTri=%d):\nwant=%v\ngot =%v",
				pat, ci, fixed, inv, asText, onlyGo, mut, maxTri, wantSet, gotSet)
		}
	}, homun.WithChecks(150))
}
