package ignore

import (
	"strings"
	"testing"
)

func BenchmarkScopeMatchSplit(b *testing.B) {
	// Representative .gitignore rule set modeled after Linux kernel / Go repos.
	raw := strings.Join([]string{
		".*",
		"!.gitignore",
		"!.clang-format",
		"*.o",
		"*.o.*",
		"*.a",
		"*.s",
		"*.ko",
		"*.so",
		"*.so.dbg",
		"*.mod",
		"*.mod.c",
		"*.i",
		"*.lst",
		"*.symtypes",
		"*.order",
		"*.elf",
		"*.bin",
		"*.gz",
		"*.bz2",
		"*.lzma",
		"*.xz",
		"*.zst",
		"*.patch",
		"*.gcno",
		"*.ll",
		"modules.builtin",
		"Module.symvers",
		"build/",
		"dist/",
		"vendor/",
		"node_modules/",
		"/vmlinux",
		"/System.map",
		"Documentation/output/",
		"drivers/*/generated/*.c",
	}, "\n")

	rules, err := ParseReader(strings.NewReader(raw), false)
	if err != nil {
		b.Fatal(err)
	}
	scope := NewScope(nil, "/repo", rules)

	b.Run("Miss_SourceFile", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if scope.MatchSplit("/repo/drivers/gpu/drm", "drm_atomic.c", false) != NoMatch {
				b.Fatal("unexpected match")
			}
		}
	})
	b.Run("Hit_SuffixIgnored", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if scope.MatchSplit("/repo/drivers/gpu/drm", "drm_atomic.o", false) != Ignored {
				b.Fatal("expected ignored")
			}
		}
	})
	b.Run("Hit_DirIgnored", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if scope.MatchSplit("/repo/sub", "vendor", true) != Ignored {
				b.Fatal("expected ignored dir")
			}
		}
	})
	b.Run("Hit_WhitelistedDotfile", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if scope.MatchSplit("/repo/arch/arm64", ".gitignore", false) != Whitelisted {
				b.Fatal("expected whitelisted")
			}
		}
	})
}

func BenchmarkCLIGlobFilter(b *testing.B) {
	gf := NewCLIGlobFilter([]string{"*.go", "!*_test.go", "!**/vendor/**"}, nil, nil, false)
	b.Run("Whitelisted", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if gf.Match("internal/searcher/searcher.go", "searcher.go", false) != Whitelisted {
				b.Fatal("expected whitelisted")
			}
		}
	})
	b.Run("Excluded", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if gf.Match("internal/searcher/searcher_test.go", "searcher_test.go", false) != Ignored {
				b.Fatal("expected ignored")
			}
		}
	})
}

func BenchmarkGlobMatch(b *testing.B) {
	b.Run("Suffix", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !GlobMatch("*.go", "searcher.go", false) {
				b.Fatal("expected match")
			}
		}
	})
	b.Run("DoubleStar", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !GlobMatch("**/internal/**/*.go", "a/b/internal/cli/mode_fd.go", false) {
				b.Fatal("expected match")
			}
		}
	})
}
