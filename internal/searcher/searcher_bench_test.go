package searcher

import (
	"bytes"
	"io"
	"testing"

	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/printer"
)

func makeSearcherBenchBuf() []byte {
	line := []byte("2026-12-20T12:00:00Z INFO worker=4 req=918231 duration=1.42ms status=200 path=/api/v1/items\n")
	hit := []byte("2026-12-20T12:00:01Z ERROR worker=7 PM_RESUME failed on device pci0000:00\n")
	var b bytes.Buffer
	b.Grow(1024*1024 + 256)
	for i := range 11000 {
		if i == 2000 || i == 6000 || i == 10000 {
			b.Write(hit)
		} else {
			b.Write(line)
		}
	}
	return b.Bytes()
}

func BenchmarkSearchBuffer1MB(b *testing.B) {
	buf := makeSearcherBenchBuf()

	b.Run("Literal_Standard", func(b *testing.B) {
		m, err := matcher.Compile(matcher.Config{Patterns: []string{"PM_RESUME"}})
		if err != nil {
			b.Fatal(err)
		}
		s := New(Config{
			Matcher:   m,
			Printer:   printer.Config{Mode: printer.ModeStandard, WithFilename: true, LineNumber: true},
			OutWriter: io.Discard,
		})
		b.SetBytes(int64(len(buf)))
		b.ReportAllocs()
		for b.Loop() {
			s.searchBuffer(&s.workers[0], buf, "test.log")
		}
	})

	b.Run("Literal_Count", func(b *testing.B) {
		m, err := matcher.Compile(matcher.Config{Patterns: []string{"PM_RESUME"}})
		if err != nil {
			b.Fatal(err)
		}
		s := New(Config{
			Matcher:   m,
			Printer:   printer.Config{Mode: printer.ModeCount, WithFilename: true},
			OutWriter: io.Discard,
		})
		b.SetBytes(int64(len(buf)))
		b.ReportAllocs()
		for b.Loop() {
			s.searchBuffer(&s.workers[0], buf, "test.log")
		}
	})

	b.Run("LazyDFA_Standard", func(b *testing.B) {
		m, err := matcher.Compile(matcher.Config{Patterns: []string{`[A-Z]{2}_[A-Z]{6} [a-z]{6}`}})
		if err != nil {
			b.Fatal(err)
		}
		s := New(Config{
			Matcher:   m,
			Printer:   printer.Config{Mode: printer.ModeStandard, WithFilename: true, LineNumber: true},
			OutWriter: io.Discard,
		})
		b.SetBytes(int64(len(buf)))
		b.ReportAllocs()
		for b.Loop() {
			s.searchBuffer(&s.workers[0], buf, "test.log")
		}
	})
}

func BenchmarkDecodeEncoding(b *testing.B) {
	utf8Buf := bytes.Repeat([]byte("ordinary ascii source code line\n"), 2048) // 64 KB
	u16Buf := encodeUTF16(string(utf8Buf[:4096]), true, true)
	cpBuf := bytes.Repeat([]byte{'c', 'a', 'f', 0xE9, ' ', 0x80, '1', '0', '\n'}, 512)

	b.Run("Auto_PlainUTF8_64KB", func(b *testing.B) {
		b.SetBytes(int64(len(utf8Buf)))
		b.ReportAllocs()
		for b.Loop() {
			_, _ = decodeEncoding(utf8Buf, EncodingAuto)
		}
	})
	b.Run("Auto_UTF16LE_BOM_8KB", func(b *testing.B) {
		b.SetBytes(int64(len(u16Buf)))
		b.ReportAllocs()
		for b.Loop() {
			_, _ = decodeEncoding(u16Buf, EncodingAuto)
		}
	})
	b.Run("Windows1252_4KB", func(b *testing.B) {
		b.SetBytes(int64(len(cpBuf)))
		b.ReportAllocs()
		for b.Loop() {
			_, _ = decodeEncoding(cpBuf, EncodingWindows1252)
		}
	})
}
