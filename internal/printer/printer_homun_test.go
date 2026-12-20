package printer

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

// stripANSI removes all CSI SGR escape sequences (\x1b[...m) from b.
func stripANSI(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		if b[i] == 0x1b && i+1 < len(b) && b[i+1] == '[' {
			j := i + 2
			for j < len(b) && b[j] != 'm' {
				j++
			}
			if j < len(b) {
				i = j + 1
				continue
			}
		}
		out = append(out, b[i])
		i++
	}
	return out
}

func TestHomunPrinterJSONAndHighlightInvariants(t *testing.T) {
	chunkGen := gen.OneOf(
		[]byte(" "),
		[]byte("\t"),
		[]byte("abc"),
		[]byte("foo"),
		[]byte("한글"),
		[]byte(`"quote\slash"`),
		[]byte{0xff, 0xfe},
		[]byte{0x80, 'x'},
	)

	homun.Check(t, func(t *homun.T) {
		nChunks := t.Draw("nChunks", gen.IntRange(1, 10))
		var raw []byte
		for range nChunks {
			raw = append(raw, t.Draw("chunk", chunkGen)...)
		}

		// Build 0..3 sorted, non-overlapping spans within raw.
		nSpans := t.Draw("nSpans", gen.IntRange(0, 3))
		var spans [][2]int
		cursor := 0
		for range nSpans {
			if cursor >= len(raw) {
				break
			}
			s := t.Draw("s", gen.IntRange(cursor, len(raw)))
			e := t.Draw("e", gen.IntRange(s, len(raw)))
			if e > s {
				spans = append(spans, [2]int{s, e})
			}
			cursor = e
		}

		// 1. JSON Lines schema & exact raw-byte roundtrip invariant.
		lineWithNL := append(bytes.Clone(raw), '\n')
		var jbuf bytes.Buffer
		WriteJSONLine(&jbuf, "match", "dir/file.txt", lineWithNL, 7, 123, spans)

		var decoded struct {
			Type string `json:"type"`
			Data struct {
				Lines struct {
					Text  *string `json:"text"`
					Bytes *string `json:"bytes"`
				} `json:"lines"`
				Submatches []struct {
					Match struct {
						Text  *string `json:"text"`
						Bytes *string `json:"bytes"`
					} `json:"match"`
					Start int `json:"start"`
					End   int `json:"end"`
				} `json:"submatches"`
			} `json:"data"`
		}
		if err := json.Unmarshal(bytes.TrimSuffix(jbuf.Bytes(), []byte("\n")), &decoded); err != nil {
			t.Fatalf("WriteJSONLine produced invalid JSON: %v\nraw=%q\njson=%s", err, raw, jbuf.String())
		}
		var roundtrip []byte
		if utf8.Valid(lineWithNL) {
			if decoded.Data.Lines.Text == nil || decoded.Data.Lines.Bytes != nil {
				t.Fatalf("valid UTF-8 must encode as text, got %s", jbuf.String())
			}
			roundtrip = []byte(*decoded.Data.Lines.Text)
		} else {
			if decoded.Data.Lines.Bytes == nil || decoded.Data.Lines.Text != nil {
				t.Fatalf("invalid UTF-8 must encode as base64 bytes, got %s", jbuf.String())
			}
			var err error
			roundtrip, err = base64.StdEncoding.DecodeString(*decoded.Data.Lines.Bytes)
			if err != nil {
				t.Fatalf("invalid base64 in JSON bytes: %v", err)
			}
		}
		if !bytes.Equal(roundtrip, lineWithNL) {
			t.Fatalf("JSON line roundtrip mismatch: got %x, want %x", roundtrip, lineWithNL)
		}
		if len(decoded.Data.Submatches) != len(spans) {
			t.Fatalf("submatch count = %d, want %d", len(decoded.Data.Submatches), len(spans))
		}

		// 2. WriteHighlightedLine ANSI-stripping roundtrip invariant.
		trim := t.Draw("trim", gen.Bool())
		cfg := Config{
			Color:  true,
			Colors: DefaultColorSpec(),
			Trim:   trim,
		}
		var hbuf bytes.Buffer
		cfg.WriteHighlightedLine(&hbuf, raw, spans)
		outBytes := hbuf.Bytes()
		if len(outBytes) == 0 || outBytes[len(outBytes)-1] != '\n' {
			t.Fatalf("highlighted line missing trailing newline: %q", outBytes)
		}
		stripped := stripANSI(outBytes[:len(outBytes)-1])
		wantLine := raw
		if trim {
			wantLine = bytes.TrimLeft(raw, " \t")
		}
		if !bytes.Equal(stripped, wantLine) {
			t.Fatalf("stripANSI(WriteHighlightedLine) mismatch (trim=%v spans=%v):\nraw =%q\ngot =%q\nwant=%q",
				trim, spans, raw, stripped, wantLine)
		}

		// 3. MaxColumns omission/preview invariants.
		maxCol := t.Draw("maxCol", gen.IntRange(1, 16))
		preview := t.Draw("preview", gen.Bool())
		cfg.MaxColumns = maxCol
		cfg.MaxColumnsPreview = preview
		hbuf.Reset()
		cfg.WriteHighlightedLine(&hbuf, raw, spans)
		if len(wantLine) > maxCol {
			s := hbuf.String()
			if preview && !strings.Contains(s, "more bytes omitted]") {
				t.Fatalf("expected preview marker for len=%d > maxCol=%d, got %q", len(wantLine), maxCol, s)
			}
			if !preview && !strings.HasPrefix(s, "[Omitted long line with ") {
				t.Fatalf("expected omission marker for len=%d > maxCol=%d, got %q", len(wantLine), maxCol, s)
			}
		}

		t.Cover("valid_utf8", 20.0, utf8.Valid(raw))
		t.Cover("invalid_utf8", 20.0, !utf8.Valid(raw))
		t.Cover("has_spans", 20.0, len(spans) > 0)
	}, homun.WithChecks(200))
}
