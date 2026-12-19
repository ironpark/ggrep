package index_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ironpark/ggrep/internal/index"
	"github.com/ironpark/ggrep/internal/matcher"
)

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func activeIndexFile(t *testing.T, idxPath string) string {
	t.Helper()
	raw, err := os.ReadFile(idxPath + ".head")
	if err != nil {
		return idxPath
	}
	name := string(raw)
	for len(name) > 0 && (name[len(name)-1] == '\n' || name[len(name)-1] == '\r') {
		name = name[:len(name)-1]
	}
	if name == "" {
		return idxPath
	}
	return filepath.Join(filepath.Dir(idxPath), name)
}

func TestIndexBuildVerifyAndCorruptionRecovery(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cacheDir := t.TempDir()

	mustWriteFile(t, filepath.Join(repo, "a.go"), "package main\nfunc AlphaNeedle() {}\n")
	mustWriteFile(t, filepath.Join(repo, "b.go"), "package main\nfunc BetaOther() {}\n")
	mustWriteFile(t, filepath.Join(repo, "empty.txt"), "")
	mustWriteFile(t, filepath.Join(repo, "bin.dat"), "header\x00binary_needle\n")
	if err := os.MkdirAll(filepath.Join(repo, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}

	idxPath := filepath.Join(cacheDir, "test.idx")
	idx, err := index.Open(ctx, index.OpenConfig{
		Root:                repo,
		IndexPath:           idxPath,
		RefreshMode:         index.RefreshManual,
		TrustExistingOnOpen: true,
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := idx.Verify(ctx); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	st := idx.Stats()
	if st.FileCount != 4 {
		t.Fatalf("FileCount = %d, want 4 (including empty.txt and bin.dat)", st.FileCount)
	}
	if st.DirCount < 2 {
		t.Fatalf("DirCount = %d, want >= 2 (root + emptydir)", st.DirCount)
	}

	// Trigram query narrows to a.go only
	m, err := matcher.Compile(matcher.Config{Patterns: []string{"AlphaNeedle"}})
	if err != nil {
		t.Fatal(err)
	}
	cands, pruned, err := idx.Candidates(ctx, index.CompileMatcherQuery(m), index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !pruned || !slices.Equal(cands, []string{"a.go"}) {
		t.Fatalf("Candidates = %v (pruned=%v), want [a.go] (pruned=true)", cands, pruned)
	}

	// Binary inclusion returns bin.dat too
	candsBin, _, err := idx.Candidates(ctx, index.CompileMatcherQuery(m), index.CandidateOptions{IncludeBinary: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(candsBin, "bin.dat") {
		t.Fatalf("expected bin.dat when IncludeBinary=true, got %v", candsBin)
	}
	_ = idx.Close()

	// Corrupt header byte and verify Open automatically rebuilds cleanly
	backingPath := activeIndexFile(t, idxPath)
	raw, err := os.ReadFile(backingPath)
	if err != nil {
		t.Fatal(err)
	}
	raw[24] ^= 0xFF
	if err := os.WriteFile(backingPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	idx2, err := index.Open(ctx, index.OpenConfig{
		Root:      repo,
		IndexPath: idxPath,
	})
	if err != nil {
		t.Fatalf("Open after corruption failed: %v", err)
	}
	defer idx2.Close()
	if err := idx2.Verify(ctx); err != nil {
		t.Fatalf("Verify after rebuild failed: %v", err)
	}

	// Truncated file also recovers cleanly
	backingPath2 := activeIndexFile(t, idxPath)
	_ = idx2.Close()
	if err := os.WriteFile(backingPath2, raw[:32], 0o600); err != nil {
		t.Fatal(err)
	}
	idx3, err := index.Open(ctx, index.OpenConfig{Root: repo, IndexPath: idxPath})
	if err != nil {
		t.Fatalf("Open after truncation failed: %v", err)
	}
	_ = idx3.Close()
}

func TestIndexSpecialFoldBinaryAndIgnoreUpdates(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cacheDir := t.TempDir()

	// Initialize .git dir so .gitignore is respected
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(repo, ".gitignore"), "ignored.txt\n")
	mustWriteFile(t, filepath.Join(repo, "ignored.txt"), "secret_token_xyz\n")
	mustWriteFile(t, filepath.Join(repo, "special_s.txt"), "prefix \u017ftart suffix\n")
	mustWriteFile(t, filepath.Join(repo, "special_k.txt"), "prefix \u212aelvin suffix\n")
	mustWriteFile(t, filepath.Join(repo, "plain.txt"), "nothing here\n")
	mustWriteFile(t, filepath.Join(repo, "bin_to_text.dat"), "ab\x00cd\n")

	idx, err := index.Open(ctx, index.OpenConfig{
		Root:        repo,
		CacheDir:    cacheDir,
		RefreshMode: index.RefreshStrict,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	// SpecialFold: `-i start` must include special_s.txt; `-i kelvin` must include special_k.txt
	mStart, _ := matcher.Compile(matcher.Config{Patterns: []string{"start"}, IgnoreCase: true})
	cands, _, err := idx.Candidates(ctx, index.CompileMatcherQuery(mStart), index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cands, "special_s.txt") {
		t.Fatalf("expected special_s.txt for -i start, got %v", cands)
	}

	mKelvin, _ := matcher.Compile(matcher.Config{Patterns: []string{"kelvin"}, IgnoreCase: true})
	cands, _, err = idx.Candidates(ctx, index.CompileMatcherQuery(mKelvin), index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cands, "special_k.txt") {
		t.Fatalf("expected special_k.txt for -i kelvin, got %v", cands)
	}

	// Overwrite binary file in place with text -> RefreshStrict must detect it!
	mustWriteFile(t, filepath.Join(repo, "bin_to_text.dat"), "now plain text AlphaNeedle\n")
	mAlpha, _ := matcher.Compile(matcher.Config{Patterns: []string{"AlphaNeedle"}})
	cands, _, err = idx.Candidates(ctx, index.CompileMatcherQuery(mAlpha), index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cands, "bin_to_text.dat") {
		t.Fatalf("expected bin_to_text.dat after binary->text overwrite, got %v", cands)
	}

	// Edit .gitignore to un-ignore ignored.txt -> RefreshStrict must detect ignore hash change!
	mustWriteFile(t, filepath.Join(repo, ".gitignore"), "")
	mSecret, _ := matcher.Compile(matcher.Config{Patterns: []string{"secret_token_xyz"}})
	cands, _, err = idx.Candidates(ctx, index.CompileMatcherQuery(mSecret), index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cands, "ignored.txt") {
		t.Fatalf("expected ignored.txt after .gitignore edit, got %v", cands)
	}
}

func TestIndexConcurrentCloseCompactSafety(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cacheDir := t.TempDir()
	for i := range 20 {
		mustWriteFile(t, filepath.Join(repo, "f"+string(rune('a'+i))+".txt"), "hello world needle_pattern\n")
	}

	idx, err := index.Open(ctx, index.OpenConfig{
		Root:        repo,
		CacheDir:    cacheDir,
		RefreshMode: index.RefreshManual,
	})
	if err != nil {
		t.Fatal(err)
	}

	m, _ := matcher.Compile(matcher.Config{Patterns: []string{"needle_pattern"}})
	q := index.CompileMatcherQuery(m)

	var retained []string
	var retMu sync.Mutex
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				cands, _, err := idx.Candidates(ctx, q, index.CandidateOptions{})
				if errors.Is(err, index.ErrIndexClosed) {
					return
				}
				if err != nil {
					t.Errorf("unexpected error: %v", err)
					return
				}
				retMu.Lock()
				retained = append(retained, cands...)
				retMu.Unlock()
			}
		}()
	}

	_ = idx.Invalidate("fa.txt")
	_ = idx.Compact(ctx)
	_ = idx.Close()
	_ = idx.Close() // idempotent
	wg.Wait()

	// All retained path strings must remain valid heap copies after Close/munmap!
	for _, p := range retained {
		if len(p) == 0 {
			t.Fatal("empty retained path")
		}
	}

	if _, _, err := idx.Candidates(ctx, q, index.CandidateOptions{}); !errors.Is(err, index.ErrIndexClosed) {
		t.Fatalf("expected ErrIndexClosed after Close, got %v", err)
	}
}

func TestIndex4GramBloomPruning(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cacheDir := t.TempDir()

	// Create a >32 KB file that contains all 3-grams of "pm_resume" scattered separately
	// ("pm_", "m_r", "_re", "res", "esu", "sum", "ume") so 3-gram matches,
	// but does NOT contain any 4-gram of "pm_resume" ("pm_r", "m_re", etc.).
	var fpBuf []byte
	filler := []byte("alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu\n")
	for len(fpBuf) < 40*1024 {
		fpBuf = append(fpBuf, filler...)
	}
	fpBuf = append(fpBuf, []byte("pm_ m_r _re res esu sum ume\n")...)
	fpPath := filepath.Join(repo, "false_pos.c")
	mustWriteFile(t, fpPath, string(fpBuf))

	// Create a >32 KB file with the actual literal "PM_RESUME".
	var tpBuf []byte
	for len(tpBuf) < 40*1024 {
		tpBuf = append(tpBuf, filler...)
	}
	tpBuf = append(tpBuf, []byte("void call(void) { PM_RESUME; }\n")...)
	tpPath := filepath.Join(repo, "true_pos.c")
	mustWriteFile(t, tpPath, string(tpBuf))

	// Age fixture mtimes past filesystem clock granularity (e.g. Windows NTFS ~15.6ms ticks)
	// so Git's racy-clean rule does not mark freshly created files dirty before Bloom pruning runs.
	past := time.Now().Add(-5 * time.Second)
	for _, p := range []string{fpPath, tpPath} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	idx, err := index.Open(ctx, index.OpenConfig{
		Root:      repo,
		CacheDir:  cacheDir,
		ForceRebuild: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	if err := idx.Verify(ctx); err != nil {
		t.Fatalf("Verify v2 failed: %v", err)
	}

	m, err := matcher.Compile(matcher.Config{Patterns: []string{"PM_RESUME"}})
	if err != nil {
		t.Fatal(err)
	}
	cands, pruned, err := idx.Candidates(ctx, index.CompileMatcherQuery(m), index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !pruned {
		t.Fatal("expected pruned=true")
	}
	if !slices.Equal(cands, []string{"true_pos.c"}) {
		t.Fatalf("expected 4-gram Bloom to prune false_pos.c and keep only [true_pos.c], got %v", cands)
	}
}

func TestIndexSlashOrderSiblingDirsRefresh(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	cacheDir := t.TempDir()

	// Sibling prefixes where ASCII '6' (54) and '_' (95) sit on opposite sides of '/' (47) and '\' (92).
	// Sorting by backslash-separated disk path puts arch/arm64 before arch/arm, breaking binary search on '/'.
	files := []string{
		"arch/arm/a.c",
		"arch/arm64/b.c",
		"arch/arm_extra/c.c",
		"arch/arm-old/d.c",
	}
	for _, rel := range files {
		mustWriteFile(t, filepath.Join(repo, filepath.FromSlash(rel)), "int sentinel_sym = 1;\n")
	}

	idx, err := index.Open(ctx, index.OpenConfig{
		Root:        repo,
		CacheDir:    cacheDir,
		RefreshMode: index.RefreshStrict,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	rs, err := idx.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Note: rs.AddedOrUpdated may be >0 when files were written within the same NTFS
	// clock tick (racy-clean), so assert zero false deletions and exact candidate list.
	if rs.Deleted != 0 {
		t.Fatalf("expected zero deleted files after build, got added=%d deleted=%d", rs.AddedOrUpdated, rs.Deleted)
	}

	m, _ := matcher.Compile(matcher.Config{Patterns: []string{"sentinel_sym"}})
	cands, _, err := idx.Candidates(ctx, index.CompileMatcherQuery(m), index.CandidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"arch/arm-old/d.c", "arch/arm/a.c", "arch/arm64/b.c", "arch/arm_extra/c.c"}
	if !slices.Equal(cands, want) {
		t.Fatalf("Candidates = %v, want %v", cands, want)
	}
}
