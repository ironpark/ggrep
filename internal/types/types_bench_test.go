package types

import "testing"

func BenchmarkTypeMatcher(b *testing.B) {
	mGo, err := Build(DefaultTypes, []string{"go"}, nil)
	if err != nil {
		b.Fatal(err)
	}
	mC, err := Build(DefaultTypes, []string{"c"}, nil)
	if err != nil {
		b.Fatal(err)
	}
	mExcl, err := Build(DefaultTypes, nil, []string{"markdown", "json"})
	if err != nil {
		b.Fatal(err)
	}

	b.Run("IncludeGo_Hit", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !mGo.Match("searcher.go") {
				b.Fatal("expected match")
			}
		}
	})
	b.Run("IncludeGo_Miss", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if mGo.Match("drm_atomic.c") {
				b.Fatal("unexpected match")
			}
		}
	})
	b.Run("IncludeC_GlobHit", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !mC.Match("drm_atomic.c") {
				b.Fatal("expected match")
			}
		}
	})
	b.Run("Exclude_Miss", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !mExcl.Match("searcher.go") {
				b.Fatal("expected match")
			}
		}
	})
}
