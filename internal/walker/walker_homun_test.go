package walker

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/types"
)

func TestHomunWalkVsWalkFSParity(t *testing.T) {
	fileNames := []string{
		"a.go",
		"b.txt",
		"c.log",
		"keep.log",
		".hidden",
		".env",
		"sub/d.go",
		"sub/e.txt",
		"sub/.dot",
		"sub/deep/f.go",
		"sub/deep/g.log",
		"build/out.go",
	}
	igLineGen := gen.OneOf("*.log", "!keep.log", "build/", "*.txt", ".*", "!.env", "sub/deep/")
	sizeGen := gen.OneOf(0, 10, 80, 300)

	homun.Check(t, func(t *homun.T) {
		diskRoot := t.TempDir()
		memFS := fstest.MapFS{}

		// Always create .git marker so .gitignore is active identically on disk & MapFS.
		if err := os.MkdirAll(filepath.Join(diskRoot, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		memFS[".git/HEAD"] = &fstest.MapFile{Data: []byte("ref: refs/heads/main\n")}

		// Generate .gitignore rules
		nRules := t.Draw("nRules", gen.IntRange(0, 4))
		if nRules > 0 {
			var sb strings.Builder
			for range nRules {
				sb.WriteString(t.Draw("igRule", igLineGen))
				sb.WriteByte('\n')
			}
			body := []byte(sb.String())
			if err := os.WriteFile(filepath.Join(diskRoot, ".gitignore"), body, 0o644); err != nil {
				t.Fatal(err)
			}
			memFS[".gitignore"] = &fstest.MapFile{Data: body}
		}

		// Optionally generate .ignore in root
		if t.Draw("hasDotIgnore", gen.Bool()) {
			body := []byte("*.txt\n")
			if err := os.WriteFile(filepath.Join(diskRoot, ".ignore"), body, 0o644); err != nil {
				t.Fatal(err)
			}
			memFS[".ignore"] = &fstest.MapFile{Data: body}
		}

		// Populate identical subset of files on disk & MapFS
		for _, rel := range fileNames {
			if !t.Draw("include_"+rel, gen.Bool()) {
				continue
			}
			sz := t.Draw("sz_"+rel, sizeGen)
			data := []byte(strings.Repeat("a", sz))
			full := filepath.Join(diskRoot, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, data, 0o644); err != nil {
				t.Fatal(err)
			}
			memFS[rel] = &fstest.MapFile{Data: data}
		}

		hidden := t.Draw("hidden", gen.Bool())
		noIgnore := t.Draw("noIgnore", gen.Bool())
		maxDepth := t.Draw("maxDepth", gen.OneOf(0, 1, 2, 3))
		maxSize := t.Draw("maxSize", gen.OneOf(int64(0), int64(50), int64(200)))
		onlyGo := t.Draw("onlyGo", gen.Bool())
		globMode := t.Draw("globMode", gen.OneOf(0, 1, 2)) // 0=none, 1=positive *.go, 2=negative !**/sub/**
		sortPath := t.Draw("sortPath", gen.Bool())
		sortRev := t.Draw("sortRev", gen.Bool())

		var tf *types.Matcher
		if onlyGo {
			var err error
			tf, err = types.Build(types.DefaultTypes, []string{"go"}, nil)
			if err != nil {
				t.Fatal(err)
			}
		}
		var gf *ignore.CLIGlobFilter
		switch globMode {
		case 1:
			gf = ignore.NewCLIGlobFilter([]string{"*.go"}, nil, nil, false)
		case 2:
			gf = ignore.NewCLIGlobFilter([]string{"!**/sub/**"}, nil, nil, false)
		}

		sortBy := ""
		if sortPath {
			sortBy = "path"
		}

		baseCfg := Config{
			Threads:        2,
			Hidden:         hidden,
			NoIgnore:       noIgnore,
			NoIgnoreGlobal: true, // isolate from host user's ~/.gitconfig excludesfile
			NoIgnoreParent: true, // isolate from parent dirs above TempDir
			MaxDepth:       maxDepth,
			MaxFilesize:    maxSize,
			TypeFilter:     tf,
			GlobFilter:     gf,
			SortBy:         sortBy,
			SortReverse:    sortRev,
		}

		diskCfg := baseCfg
		diskCfg.Paths = []string{diskRoot}
		var diskMu sync.Mutex
		var diskOut []string
		rootPrefix := filepath.ToSlash(diskRoot) + "/"
		Walk(diskCfg, func(_ int, _, disp string) bool {
			rel := strings.TrimPrefix(filepath.ToSlash(disp), rootPrefix)
			diskMu.Lock()
			diskOut = append(diskOut, rel)
			diskMu.Unlock()
			return true
		})

		fsCfg := baseCfg
		var fsMu sync.Mutex
		var fsOut []string
		WalkFS(memFS, fsCfg, func(_ int, _, disp string) bool {
			fsMu.Lock()
			fsOut = append(fsOut, disp)
			fsMu.Unlock()
			return true
		})

		if !sortPath {
			slices.Sort(diskOut)
			slices.Sort(fsOut)
		}

		if !slices.Equal(diskOut, fsOut) {
			t.Fatalf("Walk vs WalkFS mismatch (hidden=%v noIgnore=%v maxDepth=%d maxSize=%d onlyGo=%v glob=%d sort=%v rev=%v):\ndisk=%v\nfs  =%v",
				hidden, noIgnore, maxDepth, maxSize, onlyGo, globMode, sortPath, sortRev, diskOut, fsOut)
		}

		t.Cover("non_empty", 20.0, len(diskOut) > 0)
		t.Cover("sorted", 20.0, sortPath)
		t.Cover("with_glob", 20.0, globMode > 0)
	}, homun.WithChecks(100))
}
