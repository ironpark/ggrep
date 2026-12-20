package walker

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/types"
)

func TestTrimDisplayRootAndJoin(t *testing.T) {
	if runtime.GOOS == "windows" {
		cases := []struct {
			root string
			name string
			want string
		}{
			{`C:\`, "foo.txt", `C:\foo.txt`},
			{`C:\\`, "foo.txt", `C:\foo.txt`},
			{`C:\proj\`, "foo.txt", `C:\proj\foo.txt`},
			{`C:\proj`, "foo.txt", `C:\proj\foo.txt`},
			{`\\server\share\`, "foo.txt", `\\server\share\foo.txt`},
			{`sub\`, "foo.txt", `sub\foo.txt`},
		}
		for _, tc := range cases {
			gotRoot := trimDisplayRoot(tc.root)
			got := joinDisplay(gotRoot, tc.name, "")
			if got != tc.want {
				t.Errorf("root=%q name=%q: trim=%q join=%q, want %q", tc.root, tc.name, gotRoot, got, tc.want)
			}
		}
		return
	}

	cases := []struct {
		root string
		name string
		want string
	}{
		{"/", "foo.txt", "/foo.txt"},
		{"///", "foo.txt", "/foo.txt"},
		{"/tmp/proj/", "foo.txt", "/tmp/proj/foo.txt"},
		{"sub/", "foo.txt", "sub/foo.txt"},
	}
	for _, tc := range cases {
		gotRoot := trimDisplayRoot(tc.root)
		got := joinDisplay(gotRoot, tc.name, "")
		if got != tc.want {
			t.Errorf("root=%q name=%q: trim=%q join=%q, want %q", tc.root, tc.name, gotRoot, got, tc.want)
		}
	}
}

func collectWalk(cfg Config) []string {
	var mu sync.Mutex
	var out []string
	Walk(cfg, func(_ int, _, displayPath string) bool {
		mu.Lock()
		out = append(out, filepath.ToSlash(displayPath))
		mu.Unlock()
		return true
	})
	slices.Sort(out)
	return out
}

func TestWalkIgnoreHiddenDepthSizeFiltersAndSorting(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Mark as git repo so .gitignore is respected.
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(".gitignore", "*.log\n!keep.log\nbuild/\n")
	mustWrite(".rgignore", "*.tmp\n")
	pKeep := mustWrite("keep.log", "keep")
	mustWrite("drop.log", "drop")
	mustWrite("scratch.tmp", "tmp")
	pMain := mustWrite("main.go", "package main\n")
	mustWrite("big.txt", strings.Repeat("x", 2048))
	mustWrite(".secret", "hidden")
	mustWrite(".hiddendir/nested.txt", "hidden dir")
	mustWrite("build/out.txt", "ignored dir")
	mustWrite("sub/a.go", "package sub\n")
	mustWrite("sub/deep/b.go", "package deep\n")

	// Set deterministic mtimes for SortBy("modified")
	tOld := time.Now().Add(-2 * time.Hour)
	tNew := time.Now().Add(-1 * time.Hour)
	_ = os.Chtimes(pKeep, tOld, tOld)
	_ = os.Chtimes(pMain, tNew, tNew)

	rel := func(paths []string) []string {
		out := make([]string, len(paths))
		prefix := filepath.ToSlash(root) + "/"
		for i, p := range paths {
			out[i] = strings.TrimPrefix(p, prefix)
		}
		return out
	}

	// 1. Default walk respects .gitignore, .rgignore, and hides dotfiles.
	got := rel(collectWalk(Config{Paths: []string{root}, Threads: 2}))
	want := []string{"big.txt", "keep.log", "main.go", "sub/a.go", "sub/deep/b.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("default walk:\n got=%v\nwant=%v", got, want)
	}

	// 2. Hidden: true includes .secret, .hiddendir/nested.txt, .gitignore, .rgignore (not .git)
	gotHidden := rel(collectWalk(Config{Paths: []string{root}, Hidden: true, Threads: 2}))
	if !slices.Contains(gotHidden, ".secret") || !slices.Contains(gotHidden, ".hiddendir/nested.txt") {
		t.Fatalf("Hidden walk missing dotfiles: %v", gotHidden)
	}
	if slices.Contains(gotHidden, "drop.log") || slices.Contains(gotHidden, "build/out.txt") {
		t.Fatalf("Hidden walk should still respect .gitignore: %v", gotHidden)
	}

	// 3. NoIgnore includes ignored files.
	gotNoIg := rel(collectWalk(Config{Paths: []string{root}, NoIgnore: true, Threads: 2}))
	if !slices.Contains(gotNoIg, "drop.log") || !slices.Contains(gotNoIg, "scratch.tmp") || !slices.Contains(gotNoIg, "build/out.txt") {
		t.Fatalf("NoIgnore walk missing ignored files: %v", gotNoIg)
	}

	// 4. MaxDepth: 2 visits root files (depth 1) and sub/* (depth 2), excluding sub/deep/* (depth 3).
	gotDepth := rel(collectWalk(Config{Paths: []string{root}, MaxDepth: 2, Threads: 2}))
	if slices.Contains(gotDepth, "sub/deep/b.go") || !slices.Contains(gotDepth, "sub/a.go") {
		t.Fatalf("MaxDepth=2 unexpected: %v", gotDepth)
	}

	// 5. MaxFilesize excludes big.txt (2048B)
	gotSize := rel(collectWalk(Config{Paths: []string{root}, MaxFilesize: 1024, Threads: 2}))
	if slices.Contains(gotSize, "big.txt") || !slices.Contains(gotSize, "main.go") {
		t.Fatalf("MaxFilesize=1024 unexpected: %v", gotSize)
	}

	// 6. TypeFilter: go only
	tm, err := types.Build(types.DefaultTypes, []string{"go"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	gotGo := rel(collectWalk(Config{Paths: []string{root}, TypeFilter: tm, Threads: 2}))
	wantGo := []string{"main.go", "sub/a.go", "sub/deep/b.go"}
	if !slices.Equal(gotGo, wantGo) {
		t.Fatalf("TypeFilter(go) = %v, want %v", gotGo, wantGo)
	}

	// 7. Positive GlobFilter overrides hidden/ignore (like ripgrep -g '.secret')
	gf := ignore.NewCLIGlobFilter([]string{".secret"}, nil, nil, false)
	gotGlob := rel(collectWalk(Config{Paths: []string{root}, GlobFilter: gf, Threads: 2}))
	if !slices.Equal(gotGlob, []string{".secret"}) {
		t.Fatalf("GlobFilter(.secret) = %v, want [.secret]", gotGlob)
	}

	// 8. ExtraIgnoreFiles
	extraIg := filepath.Join(t.TempDir(), "custom.ignore")
	if err := os.WriteFile(extraIg, []byte("*.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotExtra := rel(collectWalk(Config{Paths: []string{root}, ExtraIgnoreFiles: []string{extraIg}}))
	if slices.Contains(gotExtra, "big.txt") {
		t.Fatalf("ExtraIgnoreFiles should exclude big.txt: %v", gotExtra)
	}

	// 9. SortBy path + reverse
	var sortedPath []string
	Walk(Config{Paths: []string{root}, SortBy: "path", SortReverse: true}, func(_ int, _, disp string) bool {
		sortedPath = append(sortedPath, strings.TrimPrefix(filepath.ToSlash(disp), filepath.ToSlash(root)+"/"))
		return true
	})
	wantRev := slices.Clone(want)
	slices.Reverse(wantRev)
	if !slices.Equal(sortedPath, wantRev) {
		t.Fatalf("SortBy(path, reverse) = %v, want %v", sortedPath, wantRev)
	}

	// 10. SortBy modified (keep.log older than main.go)
	var sortedMod []string
	Walk(Config{
		Paths:  []string{root},
		SortBy: "modified",
		GlobFilter: ignore.NewCLIGlobFilter([]string{"keep.log", "main.go"}, nil, nil, false),
	}, func(_ int, _, disp string) bool {
		sortedMod = append(sortedMod, strings.TrimPrefix(filepath.ToSlash(disp), filepath.ToSlash(root)+"/"))
		return true
	})
	if !slices.Equal(sortedMod, []string{"keep.log", "main.go"}) {
		t.Fatalf("SortBy(modified) = %v, want [keep.log main.go]", sortedMod)
	}

	// 11. OnDir callback, early stop, explicit file, and error handling
	var dirsMu sync.Mutex
	var dirs []string
	WalkFast(Config{
		Paths:   []string{root},
		Threads: 2,
		OnDir: func(d string) {
			dirsMu.Lock()
			dirs = append(dirs, d)
			dirsMu.Unlock()
		},
	}, func(_ int, ent *FileEntry) bool {
		return ent.DiskPath() != "" && ent.DisplayPath() != ""
	})
	if len(dirs) < 3 {
		t.Fatalf("expected OnDir called for root, sub, sub/deep, got %v", dirs)
	}

	visited := 0
	Walk(Config{Paths: []string{root}, Threads: 1}, func(_ int, _, _ string) bool {
		visited++
		return false
	})
	if visited != 1 {
		t.Fatalf("expected early stop after 1 file, got %d", visited)
	}

	// Explicit file + PathSeparator + missing path error reporting
	var errBuf bytes.Buffer
	var explicitOut []string
	Walk(Config{
		Paths:         []string{pMain, filepath.Join(root, "does-not-exist")},
		PathSeparator: "/",
		ErrWriter:     &errBuf,
	}, func(_ int, _, disp string) bool {
		explicitOut = append(explicitOut, disp)
		return true
	})
	if len(explicitOut) != 1 || !strings.HasSuffix(explicitOut[0], "/main.go") {
		t.Fatalf("explicit file walk = %v", explicitOut)
	}
	if !strings.Contains(errBuf.String(), "does-not-exist") {
		t.Fatalf("expected missing path error in ErrWriter, got %q", errBuf.String())
	}

	// DeviceID helper on real directory
	if fi, err := os.Stat(root); err == nil {
		_, _ = DeviceID(root, fi)
	}
}

func TestWalkFollowSymlinksAndCycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "hello.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Directory symlink cycle: sub/loop -> root
	if err := os.Symlink(root, filepath.Join(sub, "loop")); err != nil {
		t.Fatal(err)
	}
	// File symlink
	if err := os.Symlink(filepath.Join(sub, "hello.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}

	// Without FollowSymlinks, file symlink is skipped.
	noFollow := collectWalk(Config{Paths: []string{root}, FollowSymlinks: false, Threads: 2})
	if len(noFollow) != 1 || !strings.HasSuffix(noFollow[0], "sub/hello.txt") {
		t.Fatalf("no-follow walk = %v, want only sub/hello.txt", noFollow)
	}

	// With FollowSymlinks, cycle terminates cleanly and link.txt is visited.
	follow := collectWalk(Config{Paths: []string{root}, FollowSymlinks: true, Threads: 2})
	if len(follow) != 2 {
		t.Fatalf("follow walk = %v, want 2 files (hello.txt and link.txt)", follow)
	}
}

func TestWalkFS(t *testing.T) {
	tOld := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	tNew := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	fsys := fstest.MapFS{
		".git/HEAD":           {Data: []byte("ref: refs/heads/main\n")},
		".gitignore":          {Data: []byte("*.log\nignored_dir/\n")},
		"a.go":                {Data: []byte("package a\n"), ModTime: tNew},
		"b.txt":               {Data: []byte("hello"), ModTime: tOld},
		"drop.log":            {Data: []byte("ignored")},
		"big.txt":             {Data: bytes.Repeat([]byte("z"), 500)},
		".hidden":             {Data: []byte("secret")},
		"ignored_dir/skip.go": {Data: []byte("package skip\n")},
		"sub/c.go":            {Data: []byte("package c\n")},
		"sub/deep/d.go":       {Data: []byte("package d\n")},
	}

	collectFS := func(cfg Config) []string {
		var mu sync.Mutex
		var out []string
		WalkFS(fsys, cfg, func(_ int, _, disp string) bool {
			mu.Lock()
			out = append(out, disp)
			mu.Unlock()
			return true
		})
		return out
	}

	// Nil fs is a no-op
	WalkFS(nil, Config{}, func(_ int, _, _ string) bool {
		t.Fatal("nil fsys must not invoke visit")
		return true
	})

	// Default WalkFS
	got := collectFS(Config{Threads: 2})
	slices.Sort(got)
	want := []string{"a.go", "b.txt", "big.txt", "sub/c.go", "sub/deep/d.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("WalkFS default = %v, want %v", got, want)
	}

	// Hidden + NoIgnore
	gotAll := collectFS(Config{Hidden: true, NoIgnore: true, Threads: 2})
	if !slices.Contains(gotAll, ".hidden") || !slices.Contains(gotAll, "drop.log") || !slices.Contains(gotAll, "ignored_dir/skip.go") {
		t.Fatalf("WalkFS Hidden+NoIgnore missing files: %v", gotAll)
	}

	// MaxDepth=2 & MaxFilesize=100
	gotCap := collectFS(Config{MaxDepth: 2, MaxFilesize: 100})
	slices.Sort(gotCap)
	if !slices.Equal(gotCap, []string{"a.go", "b.txt", "sub/c.go"}) {
		t.Fatalf("WalkFS MaxDepth+MaxFilesize = %v", gotCap)
	}

	// SortBy path reverse
	gotSort := collectFS(Config{SortBy: "path", SortReverse: true})
	wantRev := slices.Clone(want)
	slices.Reverse(wantRev)
	if !slices.Equal(gotSort, wantRev) {
		t.Fatalf("WalkFS SortBy(path, reverse) = %v, want %v", gotSort, wantRev)
	}

	// SortBy modified
	gotMod := collectFS(Config{
		SortBy:     "modified",
		GlobFilter: ignore.NewCLIGlobFilter([]string{"a.go", "b.txt"}, nil, nil, false),
	})
	if !slices.Equal(gotMod, []string{"b.txt", "a.go"}) {
		t.Fatalf("WalkFS SortBy(modified) = %v, want [b.txt a.go]", gotMod)
	}

	// Explicit single file + missing file error
	var errBuf bytes.Buffer
	gotExp := collectFS(Config{
		Paths:     []string{"sub/c.go", "missing.go"},
		ErrWriter: &errBuf,
	})
	if !slices.Equal(gotExp, []string{"sub/c.go"}) {
		t.Fatalf("WalkFS explicit = %v", gotExp)
	}
	if !strings.Contains(errBuf.String(), "missing.go") {
		t.Fatalf("WalkFS expected missing error, got %q", errBuf.String())
	}

	// Early stop
	n := 0
	WalkFS(fsys, Config{Threads: 1}, func(_ int, _, _ string) bool {
		n++
		return false
	})
	if n != 1 {
		t.Fatalf("WalkFS early stop visited %d, want 1", n)
	}
}
