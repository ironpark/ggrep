package ignore

import (
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func TestHomunCompiledScopeEquivalence(t *testing.T) {
	ruleLines := gen.OneOf(
		"*.o", "*.log", "*.a", "*.go", "*.tar.gz",
		"!keep.log", "!main.o", "!build/", "!.gitignore", "!.env",
		"build", "build/", "dist/", "vmlinux", ".DS_Store",
		"/vmlinux", "/sub/a.o", "sub/*.log", "**/gen/*.go",
		"tmp*", "*_gen.go", ".*", "![a-z].log",
	)
	dirPool := gen.OneOf(".", "sub", "sub/nested", "gen", "sub/gen")
	basePool := gen.OneOf(
		"a.o", "main.o", "keep.log", "app.log", "x.log", "main.go",
		"foo_gen.go", "archive.tar.gz", "build", "dist", "vmlinux",
		"tmp123", ".gitignore", ".env", ".hidden", ".DS_Store",
	)

	homun.Check(t, func(t *homun.T) {
		ci := t.Draw("ci", gen.Bool())
		nRoot := t.Draw("nRoot", gen.IntRange(0, 12))
		var rootRules []Rule
		for range nRoot {
			if r, ok := ParseRule(t.Draw("rootLine", ruleLines), ci); ok {
				rootRules = append(rootRules, r)
			}
		}

		nSub := t.Draw("nSub", gen.IntRange(0, 8))
		var subRules []Rule
		for range nSub {
			if r, ok := ParseRule(t.Draw("subLine", ruleLines), ci); ok {
				subRules = append(subRules, r)
			}
		}

		// Reference: uncompiled linear Scope chain
		naiveRoot := &Scope{BaseDir: ".", Rules: rootRules}
		naiveSub := &Scope{Parent: naiveRoot, BaseDir: "sub", Rules: subRules}

		// Candidate: O(1) compiled Scope chain via NewScope
		compRoot := NewScope(nil, ".", rootRules)
		compSub := NewScope(compRoot, "sub", subRules)

		dir := t.Draw("dir", dirPool)
		base := t.Draw("base", basePool)
		isDir := t.Draw("isDir", gen.Bool())

		fullPath := base
		if dir != "." {
			fullPath = dir + "/" + base
		}

		var naiveScope, compScope *Scope
		if dir == "sub" || len(dir) > 4 && dir[:4] == "sub/" {
			naiveScope = naiveSub
			compScope = compSub
		} else {
			naiveScope = naiveRoot
			compScope = compRoot
		}

		want := naiveScope.Match(fullPath, base, isDir)
		gotMatch := compScope.Match(fullPath, base, isDir)
		gotSplit := compScope.MatchSplit(dir, base, isDir)

		if gotMatch != want {
			t.Fatalf("compiled Match mismatch on (%q, %q, isDir=%v, ci=%v): got=%v want=%v",
				fullPath, base, isDir, ci, gotMatch, want)
		}
		if gotSplit != want {
			t.Fatalf("compiled MatchSplit mismatch on (dir=%q, base=%q, isDir=%v, ci=%v): got=%v want=%v",
				dir, base, isDir, ci, gotSplit, want)
		}

		// Soundness invariant for HasHiddenWhitelist:
		// If a dotfile/dotdir is Whitelisted, HasHiddenWhitelist() MUST be true!
		if len(base) > 0 && base[0] == '.' && want == Whitelisted {
			if !compScope.HasHiddenWhitelist() {
				t.Fatalf("HasHiddenWhitelist() was false even though dot-entry %q was Whitelisted!", fullPath)
			}
		}

		t.Cover("ignored", 20, want == Ignored)
		t.Cover("whitelisted", 5, want == Whitelisted)
		t.Cover("nomatch", 20, want == NoMatch)
	}, homun.WithChecks(600), homun.WithPropID("ignore_compiled_scope"))
}
