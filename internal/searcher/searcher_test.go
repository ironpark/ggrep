package searcher

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"

	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/printer"
	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func encodeUTF16(s string, littleEndian, withBOM bool) []byte {
	u16 := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(u16)*2+2)
	if withBOM {
		if littleEndian {
			out = append(out, 0xFF, 0xFE)
		} else {
			out = append(out, 0xFE, 0xFF)
		}
	}
	var pair [2]byte
	for _, v := range u16 {
		if littleEndian {
			binary.LittleEndian.PutUint16(pair[:], v)
		} else {
			binary.BigEndian.PutUint16(pair[:], v)
		}
		out = append(out, pair[0], pair[1])
	}
	return out
}

func TestParseAndDecodeEncoding(t *testing.T) {
	cases := []struct {
		name string
		want Encoding
		ok   bool
	}{
		{"", EncodingAuto, true},
		{"auto", EncodingAuto, true},
		{"NONE", EncodingNone, true},
		{"utf-8", EncodingUTF8, true},
		{"utf8", EncodingUTF8, true},
		{"utf-16", EncodingUTF16, true},
		{"utf-16le", EncodingUTF16LE, true},
		{"utf16be", EncodingUTF16BE, true},
		{"latin1", EncodingLatin1, true},
		{"iso-8859-1", EncodingLatin1, true},
		{"windows-1252", EncodingWindows1252, true},
		{"cp1252", EncodingWindows1252, true},
		{"ebcdic-bogus", EncodingAuto, false},
	}
	for _, tc := range cases {
		got, ok := ParseEncoding(tc.name)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("ParseEncoding(%q) = (%v, %v), want (%v, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}

	// Plain UTF-8 under EncodingAuto must be zero-copy (not transcoded).
	raw := []byte("hello world\n")
	dec, changed := decodeEncoding(raw, EncodingAuto)
	if changed || !bytes.Equal(dec, raw) {
		t.Fatalf("EncodingAuto plain UTF-8: changed=%v dec=%q", changed, dec)
	}

	// EncodingNone never transcodes, even with BOM.
	bomLE := encodeUTF16("hello", true, true)
	dec, changed = decodeEncoding(bomLE, EncodingNone)
	if changed || !bytes.Equal(dec, bomLE) {
		t.Fatalf("EncodingNone should not transcode")
	}

	// UTF-8 BOM stripping under EncodingUTF8
	utf8BOM := append([]byte{0xEF, 0xBB, 0xBF}, []byte("hello")...)
	dec, changed = decodeEncoding(utf8BOM, EncodingUTF8)
	if !changed || string(dec) != "hello" {
		t.Fatalf("EncodingUTF8 BOM strip: changed=%v dec=%q", changed, dec)
	}
	dec, changed = decodeEncoding([]byte("plain"), EncodingUTF8)
	if changed || string(dec) != "plain" {
		t.Fatalf("EncodingUTF8 plain: changed=%v dec=%q", changed, dec)
	}

	// UTF-16LE / BE with surrogate pairs (emoji) and CJK
	sample := "Hello 한글 🚀 café\n"
	for _, tc := range []struct {
		enc     Encoding
		le      bool
		withBOM bool
	}{
		{EncodingAuto, true, true},
		{EncodingAuto, false, true},
		{EncodingUTF16, true, true},
		{EncodingUTF16, false, true},
		{EncodingUTF16, true, false},
		{EncodingUTF16LE, true, true},
		{EncodingUTF16LE, true, false},
		{EncodingUTF16BE, false, true},
		{EncodingUTF16BE, false, false},
	} {
		encoded := encodeUTF16(sample, tc.le, tc.withBOM)
		got, changed := decodeEncoding(encoded, tc.enc)
		if !changed || string(got) != sample {
			t.Fatalf("enc=%v le=%v bom=%v: got %q (changed=%v), want %q", tc.enc, tc.le, tc.withBOM, got, changed, sample)
		}
	}

	// Latin-1: 0xE9 -> é, 0x80 -> U+0080
	latGot, changed := decodeEncoding([]byte{'c', 'a', 'f', 0xE9, 0x80}, EncodingLatin1)
	if !changed || string(latGot) != "café\u0080" {
		t.Fatalf("Latin1 = %q, want %q", latGot, "café\u0080")
	}

	// Windows-1252: 0x80 -> €, 0x93/0x94 -> smart quotes, 0x97 -> em-dash, 0x99 -> ™, 0xE9 -> é
	cpGot, changed := decodeEncoding([]byte{0x80, 0x93, 'o', 'k', 0x94, 0x97, 0x99, 0xE9}, EncodingWindows1252)
	if !changed || string(cpGot) != "€“ok”—™é" {
		t.Fatalf("CP1252 = %q, want %q", cpGot, "€“ok”—™é")
	}
}

func TestHomunEncodingUTF16Roundtrip(t *testing.T) {
	alphabet := []rune{'a', 'Z', '0', '\n', ' ', 'é', 'ü', '한', '글', '日', '😀', '🚀', '𝄞'}
	runeGen := gen.IntRange(0, len(alphabet)-1)

	homun.Check(t, func(t *homun.T) {
		n := t.Draw("len", gen.IntRange(1, 64))
		var sb strings.Builder
		for range n {
			sb.WriteRune(alphabet[t.Draw("ch", runeGen)])
		}
		orig := sb.String()
		le := t.Draw("le", gen.Bool())
		withBOM := t.Draw("bom", gen.Bool())

		encoded := encodeUTF16(orig, le, withBOM)
		enc := EncodingUTF16LE
		if !le {
			enc = EncodingUTF16BE
		}
		if withBOM {
			enc = EncodingAuto
		}
		got, changed := decodeEncoding(encoded, enc)
		if !changed || string(got) != orig {
			t.Fatalf("UTF-16 roundtrip failed (le=%v bom=%v): got %q, want %q", le, withBOM, string(got), orig)
		}
		t.Cover("little_endian", 25.0, le)
		t.Cover("big_endian", 25.0, !le)
		t.Cover("with_bom", 25.0, withBOM)
		t.Cover("without_bom", 25.0, !withBOM)
	}, homun.WithChecks(200), homun.WithPropID("utf16_encoding_roundtrip"))

	// Latin-1 & Windows-1252 arbitrary byte decoding always yields valid UTF-8 with 1 rune per input byte.
	homun.Check(t, func(t *homun.T) {
		raw := t.Draw("raw", gen.Bytes(1, 64))
		isCP1252 := t.Draw("cp1252", gen.Bool())
		enc := EncodingLatin1
		if isCP1252 {
			enc = EncodingWindows1252
		}
		got, changed := decodeEncoding(raw, enc)
		if !changed {
			t.Fatalf("expected changed=true for single-byte encoding %v", enc)
		}
		if len([]rune(string(got))) != len(raw) {
			t.Fatalf("rune count %d != input byte count %d (enc=%v)", len([]rune(string(got))), len(raw), enc)
		}
		// ASCII bytes < 0x80 must be preserved identically.
		runes := []rune(string(got))
		for i, b := range raw {
			if b < 0x80 && runes[i] != rune(b) {
				t.Fatalf("ASCII byte 0x%02x corrupted to U+%04X", b, runes[i])
			}
			if !isCP1252 && runes[i] != rune(b) {
				t.Fatalf("Latin-1 byte 0x%02x mapped to U+%04X, want U+%04X", b, runes[i], rune(b))
			}
		}
		t.Cover("has_high_bytes", 20.0, bytes.IndexFunc(raw, func(r rune) bool { return r >= 0x80 }) >= 0)
	}, homun.WithChecks(200), homun.WithPropID("single_byte_encoding_invariants"))
}

func mustCompileMatcher(t *testing.T, cfg matcher.Config) *matcher.Matcher {
	t.Helper()
	m, err := matcher.Compile(cfg)
	if err != nil {
		t.Fatalf("matcher.Compile: %v", err)
	}
	return m
}

func TestSearcherModesStatsJSONContextAndBinary(t *testing.T) {
	dir := t.TempDir()
	textPath := filepath.Join(dir, "sample.txt")
	content := "alpha one\nbeta needle two\ngamma three\ndelta needle four\nepsilon five\n"
	if err := os.WriteFile(textPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(dir, "data.bin")
	if err := os.WriteFile(binPath, []byte("header\x00needle\x00tail\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := mustCompileMatcher(t, matcher.Config{Patterns: []string{"needle"}})

	// 1. Standard mode with context (-B 1 -A 1), heading, column, byte-offset, stats
	var out bytes.Buffer
	s := New(Config{
		Matcher: m,
		Printer: printer.Config{
			Mode:             printer.ModeStandard,
			WithFilename:     true,
			LineNumber:       true,
			Column:           true,
			ByteOffset:       true,
			Heading:          true,
			ContextSeparator: "--",
		},
		BeforeContext: 1,
		AfterContext:  1,
		Stats:         true,
		OutWriter:     &out,
	})
	s.SearchFile(0, textPath, "sample.txt")
	s.WriteSummary()
	got := out.String()
	if !s.FoundAny() {
		t.Fatal("expected FoundAny=true")
	}
	for _, want := range []string{"sample.txt\n", "1-0-alpha one\n", "2:6:10:beta needle two\n", "4:7:38:delta needle four\n", "2 matches\n", "2 matched lines\n", "1 files contained matches\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("standard+context+stats output missing %q:\n%s", want, got)
		}
	}

	// 2. ModeJSON + WriteSummary produces valid JSONL events
	out.Reset()
	sj := New(Config{
		Matcher:   m,
		Printer:   printer.Config{Mode: printer.ModeJSON},
		OutWriter: &out,
	})
	sj.SearchFile(0, textPath, "sample.txt")
	sj.WriteSummary()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 { // begin, match, match, end, summary
		t.Fatalf("expected 5 JSONL lines, got %d:\n%s", len(lines), out.String())
	}
	wantTypes := []string{"begin", "match", "match", "end", "summary"}
	for i, line := range lines {
		var ev struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d invalid JSON: %v", i, err)
		}
		if ev.Type != wantTypes[i] {
			t.Fatalf("line %d type=%q, want %q", i, ev.Type, wantTypes[i])
		}
	}

	// 3. ModeVimgrep + OnlyMatching
	out.Reset()
	sv := New(Config{
		Matcher: m,
		Printer: printer.Config{Mode: printer.ModeVimgrep, WithFilename: true},
		OutWriter: &out,
	})
	sv.SearchFile(0, textPath, "sample.txt")
	if !strings.Contains(out.String(), "sample.txt:2:6:beta needle two\n") {
		t.Fatalf("vimgrep output unexpected:\n%s", out.String())
	}

	// 4. ModeCount + ModeCountMatches + IncludeZero on empty file
	out.Reset()
	sc := New(Config{
		Matcher: m,
		Printer: printer.Config{
			Mode:         printer.ModeCountMatches,
			WithFilename: true,
			IncludeZero:  true,
		},
		OutWriter: &out,
	})
	sc.SearchFile(0, textPath, "sample.txt")
	sc.SearchFile(0, emptyPath, "empty.txt")
	if !strings.Contains(out.String(), "sample.txt:2\n") || !strings.Contains(out.String(), "empty.txt:0\n") {
		t.Fatalf("count-matches output unexpected:\n%s", out.String())
	}

	// 5. ModeFilesWithMatches & ModeFilesWithoutMatch (including empty file)
	out.Reset()
	sfl := New(Config{
		Matcher:   m,
		Printer:   printer.Config{Mode: printer.ModeFilesWithoutMatch},
		OutWriter: &out,
	})
	sfl.SearchFile(0, textPath, "sample.txt")
	sfl.SearchFile(0, emptyPath, "empty.txt")
	if out.String() != "empty.txt\n" {
		t.Fatalf("files-without-match = %q, want %q", out.String(), "empty.txt\n")
	}

	// 6. ModeQuiet stops immediately and prints nothing
	out.Reset()
	sq := New(Config{
		Matcher:   m,
		Printer:   printer.Config{Mode: printer.ModeQuiet},
		OutWriter: &out,
	})
	if cont := sq.SearchFile(0, textPath, "sample.txt"); cont {
		t.Fatal("quiet mode should return false on first match")
	}
	if !sq.FoundAny() || out.Len() != 0 {
		t.Fatalf("quiet mode: found=%v out=%q", sq.FoundAny(), out.String())
	}

	// 7. Binary handling: BinarySkip vs BinaryText vs BinaryAuto (GrepBinaryMessage)
	out.Reset()
	sbSkip := New(Config{Matcher: m, Binary: BinarySkip, OutWriter: &out})
	sbSkip.SearchFile(0, binPath, "data.bin")
	if sbSkip.FoundAny() || out.Len() != 0 {
		t.Fatalf("BinarySkip should skip binary file: found=%v out=%q", sbSkip.FoundAny(), out.String())
	}

	out.Reset()
	sbText := New(Config{Matcher: m, Binary: BinaryText, OutWriter: &out})
	sbText.SearchFile(0, binPath, "data.bin")
	if !sbText.FoundAny() || !strings.Contains(out.String(), "needle") {
		t.Fatalf("BinaryText should search binary file: found=%v out=%q", sbText.FoundAny(), out.String())
	}

	out.Reset()
	sbGrep := New(Config{
		Matcher:           m,
		Binary:            BinaryAuto,
		GrepBinaryMessage: true,
		OutWriter:         &out,
	})
	sbGrep.SearchFile(0, binPath, "data.bin")
	if !sbGrep.FoundAny() || strings.TrimSpace(out.String()) != "Binary file data.bin matches" {
		t.Fatalf("GrepBinaryMessage = %q (found=%v)", out.String(), sbGrep.FoundAny())
	}

	// 8. MaxCount & MaxBytes
	out.Reset()
	sm := New(Config{
		Matcher:   m,
		MaxCount:  1,
		OutWriter: &out,
	})
	sm.SearchFile(0, textPath, "sample.txt")
	if strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("MaxCount=1 should print 1 line, got:\n%s", out.String())
	}

	out.Reset()
	sLim := New(Config{
		Matcher:   m,
		MaxBytes:  10, // cuts off before "needle"
		OutWriter: &out,
	})
	sLim.SearchFile(0, textPath, "sample.txt")
	if sLim.FoundAny() {
		t.Fatalf("MaxBytes=10 should not reach needle on line 2")
	}
}

func TestSearcherLargeFileMmapZipPreAndStreamingReader(t *testing.T) {
	dir := t.TempDir()
	m := mustCompileMatcher(t, matcher.Config{Patterns: []string{"NEEDLE_HIT"}})

	// 1. Large file (> 128 KiB) exercises mmap path + intra-file parallel chunks
	var bigBuf bytes.Buffer
	for i := range 4000 {
		if i == 100 || i == 3500 {
			bigBuf.WriteString("line with NEEDLE_HIT inside large file\n")
		} else {
			bigBuf.WriteString("ordinary filler line with enough bytes to exceed mmap threshold easily\n")
		}
	}
	bigPath := filepath.Join(dir, "large.txt")
	if err := os.WriteFile(bigPath, bigBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	sMmap := New(Config{
		Matcher: m,
		UseMmap: true,
		Printer: printer.Config{Mode: printer.ModeStandard, LineNumber: true},
		OutWriter: &out,
	})
	sMmap.SearchFile(0, bigPath, "large.txt")
	if strings.Count(out.String(), "NEEDLE_HIT") != 2 {
		t.Fatalf("large mmap file expected 2 matches, got:\n%s", out.String())
	}

	// 2. SearchReader streaming chunks (> 300 KiB) in ModeStandard and ModeCount
	out.Reset()
	sStream := New(Config{
		Matcher:   m,
		Printer:   printer.Config{Mode: printer.ModeStandard, LineNumber: true},
		OutWriter: &out,
	})
	sStream.SearchReader(bytes.NewReader(bigBuf.Bytes()), "<stdin>")
	if !strings.Contains(out.String(), "101:") || !strings.Contains(out.String(), "3501:") {
		t.Fatalf("streaming SearchReader line numbers wrong:\n%s", out.String())
	}

	out.Reset()
	sStreamCount := New(Config{
		Matcher:   m,
		Printer:   printer.Config{Mode: printer.ModeCount},
		OutWriter: &out,
	})
	sStreamCount.SearchReader(bytes.NewReader(bigBuf.Bytes()), "<stdin>")
	if strings.TrimSpace(out.String()) != "2" {
		t.Fatalf("streaming SearchReader count = %q, want 2", out.String())
	}

	// 3. SearchReader with -v (InvertMatch) & Passthru
	out.Reset()
	sInv := New(Config{
		Matcher:     m,
		InvertMatch: true,
		OutWriter:   &out,
	})
	sInv.SearchReader(strings.NewReader("keep1\nNEEDLE_HIT\nkeep2\n"), "<stdin>")
	if out.String() != "keep1\nkeep2\n" {
		t.Fatalf("SearchReader InvertMatch = %q", out.String())
	}

	// 4. SearchZip (-z) on a real gzip file
	gzPath := filepath.Join(dir, "doc.txt.gz")
	var gzRaw bytes.Buffer
	gw := gzip.NewWriter(&gzRaw)
	_, _ = gw.Write([]byte("compressed header\nfound NEEDLE_HIT here\nfooter\n"))
	_ = gw.Close()
	if err := os.WriteFile(gzPath, gzRaw.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	sZip := New(Config{
		Matcher:   m,
		SearchZip: true,
		Printer:   printer.Config{Mode: printer.ModeStandard, LineNumber: true},
		OutWriter: &out,
	})
	sZip.SearchFile(0, gzPath, "doc.txt.gz")
	if !sZip.FoundAny() || strings.TrimSpace(out.String()) != "2:found NEEDLE_HIT here" {
		t.Fatalf("SearchZip output = %q (found=%v)", out.String(), sZip.FoundAny())
	}

	// 5. UTF-16LE file auto-detection via SearchFile
	u16Path := filepath.Join(dir, "utf16.txt")
	if err := os.WriteFile(u16Path, encodeUTF16("first line\nNEEDLE_HIT in utf16\n", true, true), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	sU16 := New(Config{
		Matcher:   m,
		Encoding:  EncodingAuto,
		Printer:   printer.Config{Mode: printer.ModeStandard, LineNumber: true},
		OutWriter: &out,
	})
	sU16.SearchFile(0, u16Path, "utf16.txt")
	if !sU16.FoundAny() || strings.TrimSpace(out.String()) != "2:NEEDLE_HIT in utf16" {
		t.Fatalf("UTF-16 auto SearchFile = %q (found=%v)", out.String(), sU16.FoundAny())
	}

	// 6. --pre preprocessor (Unix only, uses /bin/cat)
	if runtime.GOOS != "windows" {
		preFile := filepath.Join(dir, "pre.custom")
		if err := os.WriteFile(preFile, []byte("from preprocessor NEEDLE_HIT\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		sPre := New(Config{
			Matcher:    m,
			Pre:        "/bin/cat",
			PreMatcher: func(p string) bool { return strings.HasSuffix(p, ".custom") },
			OutWriter:  &out,
		})
		sPre.SearchFile(0, preFile, "pre.custom")
		if !sPre.FoundAny() || !strings.Contains(out.String(), "NEEDLE_HIT") {
			t.Fatalf("--pre SearchFile = %q (found=%v)", out.String(), sPre.FoundAny())
		}
	}
}

func TestSearchZipConcurrentAndSpill(t *testing.T) {
	dir := t.TempDir()
	const numSmall = 48
	paths := make([]string, 0, numSmall+2)
	for i := range numSmall {
		p := filepath.Join(dir, fmt.Sprintf("f%02d.txt.gz", i))
		var gzRaw bytes.Buffer
		gw := gzip.NewWriter(&gzRaw)
		_, _ = fmt.Fprintf(gw, "header %d\nline with NEEDLE_HIT #%d\nfooter\n", i, i)
		_ = gw.Close()
		if err := os.WriteFile(p, gzRaw.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	// Large (>300KB decompressed) gzip file to exercise streaming spill past 256KB fastCap.
	bigPath := filepath.Join(dir, "big.txt.gz")
	{
		var gzRaw bytes.Buffer
		gw := gzip.NewWriter(&gzRaw)
		pad := bytes.Repeat([]byte("ordinary filler line for gzip streaming test\n"), 7000) // ~315KB
		_, _ = gw.Write([]byte("NEEDLE_HIT_START\n"))
		_, _ = gw.Write(pad)
		_, _ = gw.Write([]byte("NEEDLE_HIT_END\n"))
		_ = gw.Close()
		if err := os.WriteFile(bigPath, gzRaw.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, bigPath)
	}
	// Plain uncompressed file alongside .gz files in -z mode.
	plainPath := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(plainPath, []byte("plain NEEDLE_HIT line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	paths = append(paths, plainPath)

	m, err := matcher.Compile(matcher.Config{Patterns: []string{"NEEDLE_HIT"}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	const workers = 8
	s := New(Config{
		Matcher:   m,
		Threads:   workers,
		SearchZip: true,
		Printer:   printer.Config{Mode: printer.ModeStandard, WithFilename: true, LineNumber: true},
		OutWriter: &out,
	})

	ch := make(chan string, len(paths))
	for _, p := range paths {
		ch <- p
	}
	close(ch)

	var wg sync.WaitGroup
	for wid := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for p := range ch {
				s.SearchFile(id, p, filepath.Base(p))
			}
		}(wid)
	}
	wg.Wait()

	gotLines := strings.Count(out.String(), "\n")
	wantLines := numSmall + 2 + 1 // 48 small + 2 in big.txt.gz + 1 in plain.txt
	if gotLines != wantLines {
		t.Fatalf("concurrent SearchZip matched %d lines, want %d\nout=%s", gotLines, wantLines, out.String())
	}
	if !strings.Contains(out.String(), "big.txt.gz:1:NEEDLE_HIT_START") ||
		!strings.Contains(out.String(), "big.txt.gz:7002:NEEDLE_HIT_END") {
		t.Fatalf("missing expected big.txt.gz matches in output")
	}
}
