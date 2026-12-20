package printer

import (
	"bytes"
	"testing"
)

func BenchmarkWritePrefix(b *testing.B) {
	var buf bytes.Buffer
	buf.Grow(256)

	b.Run("Plain", func(b *testing.B) {
		cfg := Config{WithFilename: true, LineNumber: true, Column: true}
		b.ReportAllocs()
		for b.Loop() {
			buf.Reset()
			cfg.WritePrefix(&buf, "drivers/gpu/drm/drm_atomic.c", 1420, 17, 48921, true)
		}
	})
	b.Run("Colored", func(b *testing.B) {
		cfg := Config{WithFilename: true, LineNumber: true, Column: true, Color: true, Colors: DefaultColorSpec()}
		b.ReportAllocs()
		for b.Loop() {
			buf.Reset()
			cfg.WritePrefix(&buf, "drivers/gpu/drm/drm_atomic.c", 1420, 17, 48921, true)
		}
	})
}

func BenchmarkWriteHighlightedLine(b *testing.B) {
	line := []byte("\treturn pm_runtime_resume_and_get(dev) /* PM_RESUME callback */")
	spans := [][2]int{{19, 25}, {42, 51}}
	var buf bytes.Buffer
	buf.Grow(256)

	b.Run("Plain", func(b *testing.B) {
		cfg := Config{}
		b.SetBytes(int64(len(line)))
		b.ReportAllocs()
		for b.Loop() {
			buf.Reset()
			cfg.WriteHighlightedLine(&buf, line, spans)
		}
	})
	b.Run("Colored_MultiSpan", func(b *testing.B) {
		cfg := Config{Color: true, Colors: DefaultColorSpec(), Trim: true}
		b.SetBytes(int64(len(line)))
		b.ReportAllocs()
		for b.Loop() {
			buf.Reset()
			cfg.WriteHighlightedLine(&buf, line, spans)
		}
	})
}

func BenchmarkWriteJSONLine(b *testing.B) {
	line := []byte("func SearchFiles(ctx context.Context, pattern string) error {\n")
	spans := [][2]int{{5, 16}}
	var buf bytes.Buffer
	buf.Grow(512)

	b.SetBytes(int64(len(line)))
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		WriteJSONLine(&buf, "match", "internal/searcher/searcher.go", line, 42, 1024, spans)
	}
}
