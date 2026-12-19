package ggrep_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/ironpark/ggrep"
	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func TestHomunEntrypointConsistency(t *testing.T) {
	patGen := gen.OneOf(
		"needle",
		"TODO|FIXME|HACK",
		`func [a-z]+\(`,
		`[a-z]{4}\s+[a-z]{4}`,
		"Шерлок",
	)
	tokGen := gen.OneOf(
		"needle", "NEEDLE", "TODO", "FIXME", "HACK",
		"func foo(", "abcd efgh", "Шерлок", "шерлок", "plain", " ", "",
	)

	homun.Check(t, func(t *homun.T) {
		pat := t.Draw("pat", patGen)
		ci := t.Draw("ci", gen.Bool())
		inv := t.Draw("inv", gen.Weighted(gen.Weight(2, gen.Const(true)), gen.Weight(8, gen.Const(false))))
		ctxLines := t.Draw("ctxLines", gen.IntRange(0, 2))
		maxCnt := t.Draw("maxCnt", gen.OneOf(0, 0, 1, 3))

		nLines := t.Draw("nLines", gen.IntRange(0, 14))
		var buf bytes.Buffer
		for i := range nLines {
			if i > 0 {
				buf.WriteByte('\n')
			}
			nToks := t.Draw("nToks", gen.IntRange(0, 5))
			for range nToks {
				buf.WriteString(t.Draw("tok", tokGen))
			}
		}
		if nLines > 0 && t.Draw("trailNL", gen.Bool()) {
			buf.WriteByte('\n')
		}
		data := buf.Bytes()

		var opts []ggrep.Option
		if ci {
			opts = append(opts, ggrep.WithIgnoreCase())
		}
		if inv {
			opts = append(opts, ggrep.WithInvertMatch())
		}
		if ctxLines > 0 {
			opts = append(opts, ggrep.WithContext(ctxLines))
		}
		if maxCnt > 0 {
			opts = append(opts, ggrep.WithMaxCount(maxCnt))
		}

		eng, err := ggrep.Compile(pat, opts...)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pat, err)
		}

		// 1. SearchBytes
		byBytes := eng.SearchBytes(data)

		// 2. Count & HasMatch consistency
		if gotCnt := eng.Count(data); gotCnt != len(byBytes) {
			if maxCnt == 0 || !inv {
				t.Fatalf("Count=%d != len(SearchBytes)=%d (pat=%q inv=%v maxCnt=%d)", gotCnt, len(byBytes), pat, inv, maxCnt)
			}
		}
		if gotHas := eng.HasMatch(data); gotHas != (len(byBytes) > 0) {
			t.Fatalf("HasMatch=%v != (len(SearchBytes)>0)=%v", gotHas, len(byBytes) > 0)
		}

		// 3. SearchReader
		byReader, err := eng.SearchReader(context.Background(), bytes.NewReader(data))
		if err != nil {
			t.Fatalf("SearchReader: %v", err)
		}
		if !reflect.DeepEqual(byReader, byBytes) {
			t.Fatalf("SearchReader != SearchBytes:\nreader=%+v\nbytes =%+v", byReader, byBytes)
		}

		// 4. SearchFS (fstest.MapFS)
		fsys := fstest.MapFS{"doc.txt": &fstest.MapFile{Data: data}}
		byFS, err := eng.SearchFS(context.Background(), fsys)
		if err != nil {
			t.Fatalf("SearchFS: %v", err)
		}
		if len(byFS) != len(byBytes) {
			t.Fatalf("SearchFS len=%d != SearchBytes len=%d", len(byFS), len(byBytes))
		}
		for i := range byBytes {
			want := byBytes[i]
			want.Path = "doc.txt"
			if !reflect.DeepEqual(byFS[i], want) {
				t.Fatalf("SearchFS[%d] mismatch:\ngot =%+v\nwant=%+v", i, byFS[i], want)
			}
		}

		// 5. SearchFile on real disk (iteration-scoped temp dir)
		dir := t.TempDir()
		filePath := filepath.Join(dir, "doc.txt")
		if err := os.WriteFile(filePath, data, 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		byFile, err := eng.SearchFile(filePath)
		if err != nil {
			t.Fatalf("SearchFile: %v", err)
		}
		if len(byFile) != len(byBytes) {
			t.Fatalf("SearchFile len=%d != SearchBytes len=%d", len(byFile), len(byBytes))
		}
		for i := range byBytes {
			want := byBytes[i]
			want.Path = filePath
			if !reflect.DeepEqual(byFile[i], want) {
				t.Fatalf("SearchFile[%d] mismatch:\ngot =%+v\nwant=%+v", i, byFile[i], want)
			}
		}

		t.Cover("has_matches", 20, len(byBytes) > 0)
		t.Cover("no_matches", 10, len(byBytes) == 0)
	}, homun.WithChecks(200), homun.WithPropID("ggrep_entrypoint_consistency"))
}
