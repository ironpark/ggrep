package ignore

import (
	"path/filepath"
	"testing"
)

func TestGlobMatch(t *testing.T) {
	tests := []struct {
		pat  string
		str  string
		ci   bool
		want bool
	}{
		{"*.go", "main.go", false, true},
		{"*.go", "dir/main.go", false, false},
		{"**/*.go", "main.go", false, true},
		{"**/*.go", "a/b/main.go", false, true},
		{"a/**/b", "a/b", false, true},
		{"a/**/b", "a/x/y/b", false, true},
		{"a/**/b", "a/x/y/c", false, false},
		{"foo?.txt", "foo1.txt", false, true},
		{"foo?.txt", "foo/.txt", false, false},
		{"[a-z]*.go", "main.go", false, true},
		{"[a-z]*.go", "Main.go", false, false},
		{"[a-z]*.go", "Main.go", true, true},
		{"[!0-9].txt", "a.txt", false, true},
		{"[!0-9].txt", "5.txt", false, false},
	}
	for _, tc := range tests {
		if got := GlobMatch(tc.pat, tc.str, tc.ci); got != tc.want {
			t.Fatalf("GlobMatch(%q, %q, ci=%v) = %v, want %v", tc.pat, tc.str, tc.ci, got, tc.want)
		}
	}
}

func TestIgnoreScope(t *testing.T) {
	lines := []string{
		"# comment",
		"*.log",
		"!important.log",
		"build/",
		"/rootonly.txt",
	}
	var rules []Rule
	for _, l := range lines {
		if r, ok := ParseRule(l, false); ok {
			rules = append(rules, r)
		}
	}
	scope := &Scope{BaseDir: "repo", Rules: rules}

	if scope.Match("repo/app.log", "app.log", false) != Ignored {
		t.Fatal("expected app.log ignored")
	}
	if scope.Match("repo/important.log", "important.log", false) != Whitelisted {
		t.Fatal("expected important.log whitelisted")
	}
	if scope.Match("repo/build", "build", true) != Ignored {
		t.Fatal("expected build/ dir ignored")
	}
	if scope.Match("repo/build", "build", false) != NoMatch {
		t.Fatal("expected build file NOT ignored by build/")
	}
	if scope.Match("repo/rootonly.txt", "rootonly.txt", false) != Ignored {
		t.Fatal("expected /rootonly.txt ignored at root")
	}
	if scope.Match("repo/sub/rootonly.txt", "rootonly.txt", false) != NoMatch {
		t.Fatal("expected /rootonly.txt NOT ignored in subdir")
	}
}

func TestCLIGlobFilterAndNestedAnchoredSeparator(t *testing.T) {
	gf := NewCLIGlobFilter([]string{"!**/sub/**"}, nil, nil, false)
	subDir := filepath.Join("root", "sub")
	if got := gf.Match(subDir, "sub", true); got != Ignored {
		t.Fatalf("CLIGlobFilter.Match(%q, dir=true) = %v, want Ignored", subDir, got)
	}
	nested := filepath.Join("root", "sub", "deep", "f.go")
	if got := gf.Match(nested, "f.go", false); got != Ignored {
		t.Fatalf("CLIGlobFilter.Match(%q, dir=false) = %v, want Ignored", nested, got)
	}

	r, ok := ParseRule("a/b/c.txt", false)
	if !ok {
		t.Fatal("ParseRule failed")
	}
	base := filepath.Join("repo")
	scope := NewScope(nil, base, []Rule{r})
	dirPath := filepath.Join(base, "a", "b")
	fullPath := filepath.Join(dirPath, "c.txt")
	if got := scope.Match(fullPath, "c.txt", false); got != Ignored {
		t.Fatalf("Scope.Match(%q) = %v, want Ignored", fullPath, got)
	}
	if got := scope.MatchSplit(dirPath, "c.txt", false); got != Ignored {
		t.Fatalf("Scope.MatchSplit(%q, c.txt) = %v, want Ignored", dirPath, got)
	}
}
