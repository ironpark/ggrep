package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ironpark/ggrep/internal/matcher"
)

func literalQuery(t *testing.T, lit string) *Query {
	t.Helper()
	m, err := matcher.Compile(matcher.Config{Patterns: []string{lit}, FixedStrings: true})
	if err != nil {
		t.Fatalf("matcher.Compile(%q) failed: %v", lit, err)
	}
	return CompileMatcherQuery(m)
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func collectFiles(t *testing.T, idx *Index) []string {
	t.Helper()
	var out []string
	for p := range idx.Files(context.Background()) {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func TestDeltaSegmentPersistenceAndPruning(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	ctx := context.Background()

	// Seed 20 files in base index, plus .git and .gitignore in root (real git repo layout).
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, repo, ".gitignore", "*.ignored\n")
	for i := range 20 {
		writeTestFile(t, repo, fmt.Sprintf("pkg/file%02d.txt", i), fmt.Sprintf("common_base_token line_%02d\n", i))
	}

	openIdx := func(trust bool) *Index {
		mode := RefreshStrict
		if trust {
			mode = RefreshManual
		}
		idx, err := Open(ctx, OpenConfig{
			Root:                    repo,
			CacheDir:                cacheDir,
			RefreshMode:             mode,
			TrustExistingOnOpen:     trust,
			DisableInProcessCompact: true,
		})
		if err != nil {
			t.Fatalf("Open(trust=%v) failed: %v", trust, err)
		}
		return idx
	}

	idx := openIdx(false)
	st := idx.Stats()
	if st.FileCount != 20 || st.DeltaCount != 0 {
		t.Fatalf("initial stats = %+v, want FileCount=20 DeltaCount=0", st)
	}
	idxPath := st.IndexPath
	deltaPath := idxPath + ".delta"

	// Wait slightly so timestamps advance cleanly beyond racy window.
	time.Sleep(15 * time.Millisecond)

	// 1. Modify 1 base file, add 1 root file, add 1 nested subdir file, delete 1 base file.
	writeTestFile(t, repo, "pkg/file03.txt", "modified_unique_needle_alpha\n")
	writeTestFile(t, repo, "root_added.txt", "added_root_needle_beta\n")
	writeTestFile(t, repo, "newsub/deep/added.txt", "nested_subdir_needle_gamma\n")
	if err := os.Remove(filepath.Join(repo, "pkg", "file07.txt")); err != nil {
		t.Fatal(err)
	}

	// Trigger RefreshStrict via Candidates for alpha token.
	cands, pruned, err := idx.Candidates(ctx, literalQuery(t, "modified_unique_needle_alpha"), CandidateOptions{})
	if err != nil {
		t.Fatalf("Candidates(alpha) failed: %v", err)
	}
	if !pruned || !slices.Equal(cands, []string{"pkg/file03.txt"}) {
		t.Fatalf("Candidates(alpha) = (%v, pruned=%v), want ([pkg/file03.txt], true)", cands, pruned)
	}

	// Delta must be persisted on disk and overlay must be empty.
	if _, err := os.Stat(deltaPath); err != nil {
		t.Fatalf("expected persisted delta at %s: %v", deltaPath, err)
	}
	st = idx.Stats()
	if st.DeltaCount != 3 || st.DirtyCount != 0 {
		t.Fatalf("after delta refresh stats = %+v, want DeltaCount=3 DirtyCount=0", st)
	}
	if idx.NeedsCompaction() {
		t.Fatalf("small delta (3 files) should not trigger compaction")
	}

	// Verify trigram pruning on the other delta entries too (must return ONLY the 1 matching file).
	cands, pruned, err = idx.Candidates(ctx, literalQuery(t, "nested_subdir_needle_gamma"), CandidateOptions{})
	if err != nil || !pruned || !slices.Equal(cands, []string{"newsub/deep/added.txt"}) {
		t.Fatalf("Candidates(gamma) = (%v, pruned=%v, err=%v), want ([newsub/deep/added.txt], true, nil)", cands, pruned, err)
	}
	// Deleted file's old token should not include pkg/file07.txt.
	cands, _, err = idx.Candidates(ctx, literalQuery(t, "line_07"), CandidateOptions{})
	if err != nil || len(cands) != 0 {
		t.Fatalf("Candidates(line_07) after delete = (%v, %v), want empty", cands, err)
	}
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Simulate a brand-new CLI process opening the index: delta must load from disk!
	idx2 := openIdx(false)
	st2 := idx2.Stats()
	if st2.DeltaCount != 3 || st2.DirtyCount != 0 {
		t.Fatalf("reopened stats = %+v, want DeltaCount=3 DirtyCount=0", st2)
	}
	cands, pruned, err = idx2.Candidates(ctx, literalQuery(t, "added_root_needle_beta"), CandidateOptions{})
	if err != nil || !pruned || !slices.Equal(cands, []string{"root_added.txt"}) {
		t.Fatalf("reopened Candidates(beta) = (%v, pruned=%v, err=%v), want ([root_added.txt], true, nil)", cands, pruned, err)
	}

	// 3. Add a second file inside the brand-new nested subdir (tests delta.dirs tracking!).
	time.Sleep(15 * time.Millisecond)
	writeTestFile(t, repo, "newsub/deep/added2.txt", "second_nested_needle_delta\n")
	cands, pruned, err = idx2.Candidates(ctx, literalQuery(t, "second_nested_needle_delta"), CandidateOptions{})
	if err != nil || !pruned || !slices.Equal(cands, []string{"newsub/deep/added2.txt"}) {
		t.Fatalf("Candidates(delta) = (%v, pruned=%v, err=%v), want ([newsub/deep/added2.txt], true, nil)", cands, pruned, err)
	}

	// 4. Recreate previously deleted base file pkg/file07.txt and verify it is discovered!
	time.Sleep(15 * time.Millisecond)
	writeTestFile(t, repo, "pkg/file07.txt", "reborn_base_file_epsilon\n")
	cands, pruned, err = idx2.Candidates(ctx, literalQuery(t, "reborn_base_file_epsilon"), CandidateOptions{})
	if err != nil || !pruned || !slices.Equal(cands, []string{"pkg/file07.txt"}) {
		t.Fatalf("Candidates(epsilon) = (%v, pruned=%v, err=%v), want ([pkg/file07.txt], true, nil)", cands, pruned, err)
	}

	// 5. Delete the entire newsub directory and verify both nested delta files vanish.
	time.Sleep(15 * time.Millisecond)
	if err := os.RemoveAll(filepath.Join(repo, "newsub")); err != nil {
		t.Fatal(err)
	}
	cands, _, err = idx2.Candidates(ctx, literalQuery(t, "nested_subdir_needle_gamma"), CandidateOptions{})
	if err != nil || len(cands) != 0 {
		t.Fatalf("Candidates(gamma) after RemoveAll = (%v, %v), want empty", cands, err)
	}
	files := collectFiles(t, idx2)
	if slices.Contains(files, "newsub/deep/added.txt") || slices.Contains(files, "newsub/deep/added2.txt") {
		t.Fatalf("deleted newsub files still present in Files(): %v", files)
	}
	if !slices.Contains(files, "pkg/file07.txt") || !slices.Contains(files, "root_added.txt") {
		t.Fatalf("expected recreated & root files in Files(): %v", files)
	}

	// 6. Verify WalkCachedTree in trust (RefreshManual) mode reflects delta entries & tombstones.
	if err := idx2.Close(); err != nil {
		t.Fatal(err)
	}
	idxTrust := openIdx(true)
	var walked []string
	used, err := idxTrust.WalkCachedTree(ctx, 1, func(_ int, rel string, kind CachedEntryKind) bool {
		if kind == EntryFile {
			walked = append(walked, rel)
		}
		return true
	})
	if err != nil || !used {
		t.Fatalf("WalkCachedTree(trust) = (used=%v, err=%v), want (true, nil)", used, err)
	}
	slices.Sort(walked)
	if !slices.Equal(walked, files) {
		t.Fatalf("WalkCachedTree(trust) mismatch:\ngot =%v\nwant=%v", walked, files)
	}
	_ = idxTrust.Close()
}

func TestDeltaCorruptAndStaleIgnored(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	ctx := context.Background()

	writeTestFile(t, repo, "a.txt", "alpha_token_one\n")
	writeTestFile(t, repo, "b.txt", "beta_token_two\n")

	idx, err := Open(ctx, OpenConfig{Root: repo, CacheDir: cacheDir, DisableInProcessCompact: true})
	if err != nil {
		t.Fatal(err)
	}
	deltaPath := idx.Stats().IndexPath + ".delta"
	_ = idx.Close()

	// Write corrupt garbage to .idx.delta
	if err := os.WriteFile(deltaPath, []byte("corrupt-delta-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	writeTestFile(t, repo, "b.txt", "fresh_token_after_corrupt\n")

	idx2, err := Open(ctx, OpenConfig{Root: repo, CacheDir: cacheDir, DisableInProcessCompact: true})
	if err != nil {
		t.Fatalf("Open with corrupt .idx.delta failed: %v", err)
	}
	defer idx2.Close()

	cands, _, err := idx2.Candidates(ctx, literalQuery(t, "fresh_token_after_corrupt"), CandidateOptions{})
	if err != nil || !slices.Equal(cands, []string{"b.txt"}) {
		t.Fatalf("Candidates after corrupt delta = (%v, %v), want [b.txt]", cands, err)
	}
}

func TestDeltaCompactionRemovesSidecar(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	ctx := context.Background()

	writeTestFile(t, repo, "a.txt", "base_alpha\n")
	idx, err := Open(ctx, OpenConfig{Root: repo, CacheDir: cacheDir, DisableInProcessCompact: true})
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	deltaPath := idx.Stats().IndexPath + ".delta"
	time.Sleep(15 * time.Millisecond)
	writeTestFile(t, repo, "b.txt", "delta_beta\n")
	if _, err := idx.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(deltaPath); err != nil {
		t.Fatalf("expected .idx.delta before compaction: %v", err)
	}

	if err := idx.Compact(ctx); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	if _, err := os.Stat(deltaPath); !os.IsNotExist(err) {
		t.Fatalf("expected .idx.delta to be removed after compaction, stat err=%v", err)
	}
	st := idx.Stats()
	if st.DeltaCount != 0 || st.FileCount != 2 {
		t.Fatalf("post-compact stats = %+v, want DeltaCount=0 FileCount=2", st)
	}
}

func TestBuildIndexBackgroundDeduplication(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	ctx := context.Background()

	writeTestFile(t, repo, "main.go", "package main\nfunc uniqueBGToken() {}\n")
	absRoot, idxPath, err := ResolveIndexPath(repo, cacheDir, Scope{})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an already-running background builder holding .bg.lock.
	bgLockPath := idxPath + ".bg.lock"
	lk, locked, err := acquireFileLock(bgLockPath, true)
	if err != nil || !locked {
		t.Fatalf("acquire .bg.lock failed: locked=%v err=%v", locked, err)
	}
	if !IsBackgroundBuildActive(idxPath) {
		lk.Unlock()
		t.Fatalf("expected IsBackgroundBuildActive=true while lock is held")
	}
	// Deduplicated call must return nil immediately without building .idx.
	if err := BuildIndexBackground(ctx, BuildConfig{Root: absRoot, IndexPath: idxPath}); err != nil {
		lk.Unlock()
		t.Fatalf("deduplicated BuildIndexBackground returned err: %v", err)
	}
	if idx, err := Open(ctx, OpenConfig{Root: absRoot, IndexPath: idxPath, OpenExistingOnly: true}); err == nil {
		_ = idx.Close()
		lk.Unlock()
		t.Fatalf("expected deduplicated BuildIndexBackground to skip building .idx")
	}
	lk.Unlock()
	_ = os.Remove(bgLockPath)

	// Now real BuildIndexBackground should succeed and clean up .bg.lock.
	if err := BuildIndexBackground(ctx, BuildConfig{Root: absRoot, IndexPath: idxPath}); err != nil {
		t.Fatalf("BuildIndexBackground failed: %v", err)
	}
	idx, err := Open(ctx, OpenConfig{Root: absRoot, IndexPath: idxPath, OpenExistingOnly: true})
	if err != nil {
		t.Fatalf("expected valid published index after BuildIndexBackground: %v", err)
	}
	_ = idx.Close()
	if IsBackgroundBuildActive(idxPath) {
		t.Fatalf("expected IsBackgroundBuildActive=false after completion")
	}
}
