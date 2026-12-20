package ggrep_test

import (
	"context"
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
	"github.com/ironpark/homun/stateful"

	"github.com/ironpark/ggrep"
)

// indexSUT wraps a live ggrep.Index backed by a real temp repository and cache dir.
type indexSUT struct {
	baseDir  string
	repo     string
	cacheDir string
	manual   bool
	maxTri   int

	mu  sync.Mutex // guards idx pointer during Reopen
	idx *ggrep.Index
}

func newIndexSUT(manual bool, maxTri int, initFiles map[string]string) *indexSUT {
	baseDir, err := os.MkdirTemp("", "ggrep-homun-idx-*")
	if err != nil {
		panic(err)
	}
	repo := filepath.Join(baseDir, "repo")
	cacheDir := filepath.Join(baseDir, "cache")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		panic(err)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		panic(err)
	}
	for rel, body := range initFiles {
		if err := atomicWriteRepoFile(repo, rel, body); err != nil {
			panic(err)
		}
	}
	sut := &indexSUT{
		baseDir:  baseDir,
		repo:     repo,
		cacheDir: cacheDir,
		manual:   manual,
		maxTri:   maxTri,
	}
	idx, err := ggrep.OpenIndex(context.Background(), repo, sut.openOpts()...)
	if err != nil {
		_ = os.RemoveAll(baseDir)
		panic(err)
	}
	sut.idx = idx
	return sut
}

func (s *indexSUT) getIdx() *ggrep.Index {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idx
}

func (s *indexSUT) openOpts() []ggrep.IndexOption {
	mode := ggrep.RefreshStrict
	if s.manual {
		mode = ggrep.RefreshManual
	}
	return []ggrep.IndexOption{
		ggrep.WithIndexCacheDir(s.cacheDir),
		ggrep.WithMaxTrigramsPerFile(s.maxTri),
		ggrep.WithRefreshMode(mode),
		ggrep.WithScopeMismatchFallback(),
	}
}

func (s *indexSUT) close() {
	s.mu.Lock()
	idx := s.idx
	s.idx = nil
	s.mu.Unlock()
	if idx != nil {
		_ = idx.Close()
	}
	if s.baseDir != "" {
		_ = os.RemoveAll(s.baseDir)
	}
}

type indexModel struct {
	files     map[string]string // relPath -> content
	ignoreTxt bool              // whether .gitignore ignores *.txt
}

func cloneIndexModel(m indexModel) indexModel {
	return indexModel{
		files:     maps.Clone(m.files),
		ignoreTxt: m.ignoreTxt,
	}
}

func equalIndexModel(a, b indexModel) bool {
	return a.ignoreTxt == b.ignoreTxt && maps.Equal(a.files, b.files)
}

func hashIndexModel(m indexModel) uint64 {
	h := fnv.New64a()
	if m.ignoreTxt {
		_, _ = h.Write([]byte{1})
	} else {
		_, _ = h.Write([]byte{0})
	}
	keys := make([]string, 0, len(m.files))
	for k := range m.files {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(m.files[k]))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

// expectedMatches computes the exact pure-model match set for a literal/case-fold query
// against the in-memory repository model (matching ggrep's binary skip, .gitignore, and -t go).
func (m indexModel) expectedMatches(pat string, ci, onlyGo, asText bool) []string {
	var out []string
	for rel, body := range m.files {
		if m.ignoreTxt && strings.HasSuffix(rel, ".txt") {
			continue
		}
		if onlyGo && !strings.HasSuffix(rel, ".go") {
			continue
		}
		if !asText && strings.IndexByte(body, 0) >= 0 {
			continue
		}
		if body == "" {
			continue
		}
		lines := strings.Split(body, "\n")
		if strings.HasSuffix(body, "\n") {
			lines = lines[:len(lines)-1]
		}
		for i, line := range lines {
			line = strings.TrimSuffix(line, "\r")
			matched := false
			if ci {
				matched = strings.Contains(strings.ToLower(line), strings.ToLower(pat))
			} else {
				matched = strings.Contains(line, pat)
			}
			if matched {
				out = append(out, fmt.Sprintf("%s:%d:%s", rel, i+1, line))
			}
		}
	}
	slices.Sort(out)
	return out
}

func formatMatches(ms []ggrep.Match) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, fmt.Sprintf("%s:%d:%s", filepath.ToSlash(m.Path), m.LineNumber, m.Line))
	}
	slices.Sort(out)
	return out
}

type writeFileArgs struct {
	Rel     string
	Content string
}

type searchArgs struct {
	Pat    string
	CI     bool
	OnlyGo bool
	AsText bool
}

type searchRes struct {
	Matches []string
	Err     error
}

type toggleRes struct {
	IgnoreTxt bool
	Err       error
}

func atomicWriteRepoFile(repo, rel, content string) error {
	full := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	// On Unix, atomic temp+rename guarantees readers never observe torn writes and always changes inode.
	if runtime.GOOS != "windows" {
		tmp, err := os.CreateTemp(filepath.Dir(full), ".tmp-*")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		if _, err := tmp.WriteString(content); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
		return os.Rename(tmpName, full)
	}
	return os.WriteFile(full, []byte(content), 0o644)
}

func TestHomunIndexStatefulLifecycle(t *testing.T) {
	fileNames := gen.OneOf("a.go", "b.txt", "sub/c.go", "sub/d.txt", "bin/e.dat")
	contents := gen.OneOf(
		"package main\nfunc AlphaNeedle() {}\n",
		"package main\nfunc alpha_needle() {}\n",
		"beta_token line\ngamma_token line\n",
		"hdr\x00AlphaNeedle\x00bin\n",
		"",
		"ordinary text without targets\n",
	)
	pats := gen.OneOf("AlphaNeedle", "alpha_needle", "beta_token", "gamma_token", "MissingXYZ")
	noArg := gen.Const(struct{}{})

	writeGen := homun.Custom(func(s *homun.Source) writeFileArgs {
		return writeFileArgs{
			Rel:     s.Draw(fileNames),
			Content: s.Draw(contents),
		}
	})
	searchGen := homun.Custom(func(s *homun.Source) searchArgs {
		return searchArgs{
			Pat:    s.Draw(pats),
			CI:     s.Draw(gen.Bool()),
			OnlyGo: s.Draw(gen.Bool()),
			AsText: s.Draw(gen.Bool()),
		}
	})

	writeRule := stateful.StaticRule("WriteFile", 4, writeGen,
		func(s *indexSUT, a writeFileArgs) error {
			if err := atomicWriteRepoFile(s.repo, a.Rel, a.Content); err != nil {
				return err
			}
			if s.manual {
				return s.getIdx().Invalidate(a.Rel)
			}
			return nil
		},
		func(m *indexModel, a writeFileArgs, err error) error {
			if err != nil {
				return fmt.Errorf("write %s: %w", a.Rel, err)
			}
			m.files[a.Rel] = a.Content
			return nil
		},
	)

	deleteRule := stateful.StaticRule("DeleteFile", 2, fileNames,
		func(s *indexSUT, rel string) error {
			full := filepath.Join(s.repo, filepath.FromSlash(rel))
			err := os.Remove(full)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if s.manual {
				return s.getIdx().Invalidate(rel)
			}
			return nil
		},
		func(m *indexModel, rel string, err error) error {
			if err != nil {
				return fmt.Errorf("delete %s: %w", rel, err)
			}
			delete(m.files, rel)
			return nil
		},
	)

	toggleIgnoreRule := stateful.StaticRule("ToggleGitignore", 2, noArg,
		func(s *indexSUT, _ struct{}) toggleRes {
			igPath := filepath.Join(s.repo, ".gitignore")
			cur, _ := os.ReadFile(igPath)
			nextIgnore := !strings.Contains(string(cur), "*.txt")
			body := ""
			if nextIgnore {
				body = "*.txt\n"
			}
			if err := atomicWriteRepoFile(s.repo, ".gitignore", body); err != nil {
				return toggleRes{Err: err}
			}
			if s.manual {
				if _, err := s.getIdx().Refresh(context.Background()); err != nil {
					return toggleRes{Err: err}
				}
			}
			return toggleRes{IgnoreTxt: nextIgnore}
		},
		func(m *indexModel, _ struct{}, res toggleRes) error {
			if res.Err != nil {
				return fmt.Errorf("toggle gitignore: %w", res.Err)
			}
			m.ignoreTxt = res.IgnoreTxt
			return nil
		},
	)

	searchRule := stateful.StaticRule("Search", 5, searchGen,
		func(s *indexSUT, a searchArgs) searchRes {
			opts := []ggrep.Option{ggrep.WithFixedStrings()}
			if a.CI {
				opts = append(opts, ggrep.WithIgnoreCase())
			}
			if a.OnlyGo {
				opts = append(opts, ggrep.WithTypes("go"))
			}
			if a.AsText {
				opts = append(opts, ggrep.WithText())
			}
			ms, err := s.getIdx().Search(context.Background(), a.Pat, opts...)
			if err != nil {
				return searchRes{Err: err}
			}
			return searchRes{Matches: formatMatches(ms)}
		},
		func(m *indexModel, a searchArgs, res searchRes) error {
			if res.Err != nil {
				return fmt.Errorf("search %q: %w", a.Pat, res.Err)
			}
			want := m.expectedMatches(a.Pat, a.CI, a.OnlyGo, a.AsText)
			if !slices.Equal(res.Matches, want) {
				return fmt.Errorf("search mismatch pat=%q ci=%v go=%v text=%v ignoreTxt=%v:\ngot =%v\nwant=%v",
					a.Pat, a.CI, a.OnlyGo, a.AsText, m.ignoreTxt, res.Matches, want)
			}
			return nil
		},
	)

	compactRule := stateful.StaticRule("Compact", 2, noArg,
		func(s *indexSUT, _ struct{}) error {
			return s.getIdx().Compact(context.Background())
		},
		func(_ *indexModel, _ struct{}, err error) error {
			return err
		},
	)

	reopenRule := stateful.StaticRule("Reopen", 2, noArg,
		func(s *indexSUT, _ struct{}) error {
			s.mu.Lock()
			old := s.idx
			s.idx = nil
			s.mu.Unlock()
			if old != nil {
				if err := old.Close(); err != nil {
					return err
				}
			}
			idx, err := ggrep.OpenIndex(context.Background(), s.repo, s.openOpts()...)
			if err != nil {
				return err
			}
			s.mu.Lock()
			s.idx = idx
			s.mu.Unlock()
			return nil
		},
		func(_ *indexModel, _ struct{}, err error) error {
			return err
		},
	)

	// Test both RefreshStrict and RefreshManual modes via subtests.
	for _, tc := range []struct {
		name   string
		manual bool
		maxTri int
	}{
		{"Strict_LowCap", false, 8},
		{"Manual_FullCap", true, 30000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initBody := "package main\nfunc AlphaNeedle() {}\n"
			stateful.Run(t, stateful.Config[*indexSUT, indexModel]{
				NewSUT: func() *indexSUT {
					return newIndexSUT(tc.manual, tc.maxTri, map[string]string{"a.go": initBody})
				},
				CloseSUT: func(s *indexSUT) { s.close() },
				NewModel: func() indexModel {
					return indexModel{files: map[string]string{"a.go": initBody}}
				},
				Actions: []stateful.ActionSpec[*indexSUT, indexModel]{
					writeRule,
					deleteRule,
					toggleIgnoreRule,
					searchRule,
					compactRule,
					reopenRule,
				},
				MaxSteps: 12,
			}, homun.WithChecks(25), homun.WithPropID("index_stateful_"+tc.name))
		})
	}
}

func TestHomunIndexParallelLinearizability(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("concurrent atomic rename over open files is not supported on Windows")
	}

	// Mutate a single file ("a.go") via atomic temp+rename while keeping b.go and sub/c.go
	// as constant multi-file index neighbors: POSIX filesystems do not provide atomic
	// multi-file snapshots (so concurrent writes across 2+ files can legitimately produce
	// torn cross-file reads), whereas single-file atomic rename + RefreshStrict + Compact
	// is strictly linearizable.
	contents := gen.OneOf(
		"package p\nconst K = \"TokAlpha\"\n",
		"package p\nconst K = \"TokBeta__\"\n",
		"package p\nconst K = \"TokGamma___\"\n",
		"package p\nconst K = \"None____\"\n",
	)
	pats := gen.OneOf("TokAlpha", "TokBeta", "TokGamma", "TokStaticB")
	noArg := gen.Const(struct{}{})

	writeGen := homun.Custom(func(s *homun.Source) writeFileArgs {
		return writeFileArgs{
			Rel:     "a.go",
			Content: s.Draw(contents),
		}
	})

	writeRule := stateful.StaticRule("Write", 3, writeGen,
		func(s *indexSUT, a writeFileArgs) error {
			return atomicWriteRepoFile(s.repo, a.Rel, a.Content)
		},
		func(m *indexModel, a writeFileArgs, err error) error {
			if err != nil {
				return fmt.Errorf("write %s: %w", a.Rel, err)
			}
			m.files[a.Rel] = a.Content
			return nil
		},
	)

	searchRule := stateful.StaticRule("Search", 5, pats,
		func(s *indexSUT, pat string) searchRes {
			ms, err := s.getIdx().Search(context.Background(), pat, ggrep.WithFixedStrings())
			if err != nil {
				return searchRes{Err: err}
			}
			return searchRes{Matches: formatMatches(ms)}
		},
		func(m *indexModel, pat string, res searchRes) error {
			if res.Err != nil {
				return fmt.Errorf("search %q: %w", pat, res.Err)
			}
			want := m.expectedMatches(pat, false, false, false)
			if !slices.Equal(res.Matches, want) {
				return fmt.Errorf("pat=%q got=%v want=%v", pat, res.Matches, want)
			}
			return nil
		},
	)

	compactRule := stateful.StaticRule("Compact", 2, noArg,
		func(s *indexSUT, _ struct{}) error {
			return s.getIdx().Compact(context.Background())
		},
		func(_ *indexModel, _ struct{}, err error) error {
			return err
		},
	)

	initFiles := func() map[string]string {
		return map[string]string{
			"a.go":     "package p\nconst K = \"TokAlpha\"\n",
			"b.go":     "package p\nconst K = \"TokStaticB\"\n",
			"sub/c.go": "package p\nconst K = \"TokStaticC\"\n",
		}
	}

	stateful.RunParallel(t, stateful.ParallelConfig[*indexSUT, indexModel]{
		Config: stateful.Config[*indexSUT, indexModel]{
			NewSUT: func() *indexSUT {
				return newIndexSUT(false, 30000, initFiles())
			},
			CloseSUT: func(s *indexSUT) { s.close() },
			NewModel: func() indexModel {
				return indexModel{files: initFiles()}
			},
			Actions: []stateful.ActionSpec[*indexSUT, indexModel]{
				writeRule,
				searchRule,
				compactRule,
			},
		},
		Workers:          3,
		MaxPrefixSteps:   2,
		MaxParallelSteps: 3,
		ParallelRetries:  3,
		AttemptTimeout:   5 * time.Second,
		CloneModel:       cloneIndexModel,
		EqualModel:       equalIndexModel,
		HashModel:        hashIndexModel,
		FinalSnapshot: func(s *indexSUT) func(indexModel) error {
			got := make(map[string][]string, 3)
			for _, pat := range []string{"TokAlpha", "TokBeta", "TokGamma"} {
				ms, err := s.getIdx().Search(context.Background(), pat, ggrep.WithFixedStrings())
				if err != nil {
					return func(indexModel) error { return err }
				}
				got[pat] = formatMatches(ms)
			}
			return func(finalM indexModel) error {
				for pat, gotSet := range got {
					wantSet := finalM.expectedMatches(pat, false, false, false)
					if !slices.Equal(gotSet, wantSet) {
						return fmt.Errorf("final pat=%q got=%v want=%v", pat, gotSet, wantSet)
					}
				}
				return nil
			}
		},
	}, homun.WithChecks(20))
}
