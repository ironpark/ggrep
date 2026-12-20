package types

import "testing"

// Spot checks for types added from ripgrep 16.0.0's --type-list, covering
// extension, exact-name and character-class globs.
func TestRipgrepTypes(t *testing.T) {
	cases := []struct {
		typ   string
		match []string
		skip  []string
	}{
		{"typescript", []string{"a.ts", "b.tsx", "c.mts", "d.cts"}, []string{"a.js", "ts"}},
		{"license", []string{"LICENSE", "LICENCE", "COPYING", "LICENSE-MIT", "license.txt", "GPL-3.0", "x.LICENSE"}, []string{"README", "licenses.go", "GPL-x"}},
		{"cuda", []string{"k.cu", "k.cuh"}, []string{"k.c"}},
		{"gradle", []string{"build.gradle", "build.gradle.kts"}, []string{"build.kts"}},
		{"lock", []string{"Cargo.lock", "package-lock.json", "pylock.dev.toml"}, []string{"lock.go", "go.sum"}},
		{"zsh", []string{"x.zsh", ".zshrc"}, []string{"x.sh"}},
		{"cpp", []string{"a.cpp", "a.hpp", "a.h", "a.H", "a.C", "a.inl", "a.hpp.in", "a.h.in", "a.cxx", "a.hxx", "a.cc", "a.hh"}, []string{"a.c", "a.go"}},
		{"c", []string{"a.c", "a.h", "a.H", "a.h.in", "a.cats"}, []string{"a.cpp", "a.C"}},
		{"sh", []string{"run.sh", ".bashrc", ".env", ".profile", "bashrc", "a.bash", "a.zsh"}, []string{"a.py"}},
		{"js", []string{"app.js", "app.jsx", "app.mjs", "app.cjs", "App.vue"}, []string{"app.ts"}},
		{"java", []string{"Main.java", "index.jsp", "page.jspx", "app.properties"}, []string{"Main.kt"}},
	}
	defs := NewRegistry()
	for _, c := range cases {
		m, err := Build(defs, []string{c.typ}, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.typ, err)
		}
		for _, name := range c.match {
			if !m.Match(name) {
				t.Errorf("-t %s should match %q", c.typ, name)
			}
		}
		for _, name := range c.skip {
			if m.Match(name) {
				t.Errorf("-t %s should not match %q", c.typ, name)
			}
		}
	}
}
