package printer

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestColorSpecApplyColorFlag(t *testing.T) {
	c := DefaultColorSpec()
	if c.Path == "" || c.Line == "" || c.Match == "" || c.Reset == "" {
		t.Fatalf("unexpected empty default color spec: %+v", c)
	}

	c.ApplyColorFlag("path:none")
	if c.Path != "" {
		t.Fatalf("expected path cleared, got %q", c.Path)
	}
	c.ApplyColorFlag("path:fg:cyan")
	c.ApplyColorFlag("path:style:bold")
	if c.Path != "\x1b[36m\x1b[1m" {
		t.Fatalf("unexpected path color: %q", c.Path)
	}

	c.ApplyColorFlag("line:none")
	c.ApplyColorFlag("line:fg:208")
	if c.Line != "\x1b[38;5;208m" {
		t.Fatalf("unexpected 256-color fg: %q", c.Line)
	}

	c.ApplyColorFlag("column:bg:blue")
	c.ApplyColorFlag("column:style:underline")
	if c.Column != "\x1b[44m\x1b[4m" {
		t.Fatalf("unexpected column color: %q", c.Column)
	}
	c.ApplyColorFlag("column:none")
	if c.Column != "" {
		t.Fatalf("expected column cleared, got %q", c.Column)
	}

	c.ApplyColorFlag("match:none")
	c.ApplyColorFlag("match:bg:196")
	c.ApplyColorFlag("match:style:intense")
	if c.Match != "\x1b[48;5;196m\x1b[1m" {
		t.Fatalf("unexpected match color: %q", c.Match)
	}

	// Named colors & malformed inputs should not panic or corrupt valid values.
	for _, spec := range []string{
		"bad",
		"match:unknown:red",
		"match:fg:black",
		"match:fg:red",
		"match:fg:green",
		"match:fg:yellow",
		"match:fg:blue",
		"match:fg:magenta",
		"match:fg:white",
		"match:fg:999",
		"match:bg:black",
		"match:bg:red",
		"match:bg:green",
		"match:bg:yellow",
		"match:bg:magenta",
		"match:bg:cyan",
		"match:bg:white",
		"match:bg:999",
		"match:style:nobold",
	} {
		c.ApplyColorFlag(spec)
	}
}

func TestHeadingContextSepPathAndCount(t *testing.T) {
	cfg := Config{
		WithFilename:     true,
		Heading:          true,
		Color:            true,
		Colors:           DefaultColorSpec(),
		ContextSeparator: "--",
	}

	var buf bytes.Buffer
	cfg.WriteHeading(&buf, "dir/file.go")
	if got, want := buf.String(), "\x1b[35mdir/file.go\x1b[0m\n"; got != want {
		t.Fatalf("WriteHeading = %q, want %q", got, want)
	}

	buf.Reset()
	cfg.NullAfterPath = true
	cfg.WriteHeading(&buf, "dir/file.go")
	if got, want := buf.String(), "\x1b[35mdir/file.go\x1b[0m\x00"; got != want {
		t.Fatalf("WriteHeading(null) = %q, want %q", got, want)
	}

	// Heading disabled produces nothing.
	buf.Reset()
	cfg.Heading = false
	cfg.WriteHeading(&buf, "dir/file.go")
	if buf.Len() != 0 {
		t.Fatalf("expected empty heading when disabled, got %q", buf.String())
	}

	// Context separator
	buf.Reset()
	cfg.WriteContextSep(&buf)
	if buf.String() != "--\n" {
		t.Fatalf("WriteContextSep = %q, want %q", buf.String(), "--\n")
	}
	buf.Reset()
	cfg.NoContextSeparator = true
	cfg.WriteContextSep(&buf)
	if buf.Len() != 0 {
		t.Fatalf("expected empty context sep when suppressed, got %q", buf.String())
	}

	// PathLine & CountLine
	cfg.Color = false
	cfg.NullAfterPath = false
	buf.Reset()
	cfg.WritePathLine(&buf, "a/b.txt")
	if buf.String() != "a/b.txt\n" {
		t.Fatalf("WritePathLine = %q", buf.String())
	}
	buf.Reset()
	cfg.NullAfterPath = true
	cfg.WritePathLine(&buf, "a/b.txt")
	if buf.String() != "a/b.txt\x00" {
		t.Fatalf("WritePathLine(null) = %q", buf.String())
	}

	buf.Reset()
	cfg.NullAfterPath = false
	cfg.FieldMatchSep = "="
	cfg.WriteCountLine(&buf, "a/b.txt", 42)
	if buf.String() != "a/b.txt=42\n" {
		t.Fatalf("WriteCountLine = %q", buf.String())
	}

	buf.Reset()
	cfg.NullAfterPath = true
	cfg.WriteCountLine(&buf, "a/b.txt", 7)
	if buf.String() != "a/b.txt\x007\n" {
		t.Fatalf("WriteCountLine(null) = %q", buf.String())
	}

	buf.Reset()
	cfg.WithFilename = false
	cfg.WriteCountLine(&buf, "a/b.txt", 3)
	if buf.String() != "3\n" {
		t.Fatalf("WriteCountLine(no filename) = %q", buf.String())
	}
}

func TestWritePrefixModes(t *testing.T) {
	cfg := Config{
		WithFilename: true,
		LineNumber:   true,
		Column:       true,
		ByteOffset:   true,
	}
	var buf bytes.Buffer
	cfg.WritePrefix(&buf, "foo.go", 12, 5, 1024, true)
	if got, want := buf.String(), "foo.go:12:5:1024:"; got != want {
		t.Fatalf("match prefix = %q, want %q", got, want)
	}

	buf.Reset()
	cfg.WritePrefix(&buf, "foo.go", 11, 0, 990, false)
	if got, want := buf.String(), "foo.go-11-990-"; got != want {
		t.Fatalf("context prefix = %q, want %q", got, want)
	}

	// Custom field separators & colors
	cfg.Color = true
	cfg.Colors = DefaultColorSpec()
	cfg.Colors.Column = "\x1b[36m"
	cfg.FieldMatchSep = "|"
	cfg.FieldContextSep = "~"
	buf.Reset()
	cfg.WritePrefix(&buf, "foo.go", 3, 2, 10, true)
	want := "\x1b[35mfoo.go\x1b[0m|\x1b[32m3\x1b[0m|\x1b[36m2\x1b[0m|10|"
	if buf.String() != want {
		t.Fatalf("colored custom prefix = %q, want %q", buf.String(), want)
	}

	// NullAfterPath with non-heading
	cfg.Color = false
	cfg.NullAfterPath = true
	cfg.FieldMatchSep = ""
	buf.Reset()
	cfg.WritePrefix(&buf, "foo.go", 3, 0, 10, true)
	if got, want := buf.String(), "foo.go\x003:10:"; got != want {
		t.Fatalf("null-after-path prefix = %q, want %q", got, want)
	}
}

func TestWriteHighlightedLine(t *testing.T) {
	cfg := Config{
		Color:  true,
		Colors: DefaultColorSpec(),
	}

	// Multi-span highlight
	var buf bytes.Buffer
	cfg.WriteHighlightedLine(&buf, []byte("foo bar foo"), [][2]int{{0, 3}, {8, 11}})
	want := "\x1b[1;31mfoo\x1b[0m bar \x1b[1;31mfoo\x1b[0m\n"
	if buf.String() != want {
		t.Fatalf("multi-span highlight = %q, want %q", buf.String(), want)
	}

	// --trim shifts spans and handles span starting inside trimmed whitespace
	buf.Reset()
	cfg.Trim = true
	cfg.WriteHighlightedLine(&buf, []byte(" \t hello world"), [][2]int{{1, 8}})
	wantTrim := "\x1b[1;31mhello\x1b[0m world\n"
	if buf.String() != wantTrim {
		t.Fatalf("trimmed highlight = %q, want %q", buf.String(), wantTrim)
	}

	// --max-columns without preview
	buf.Reset()
	cfg.Trim = false
	cfg.MaxColumns = 5
	cfg.MaxColumnsPreview = false
	cfg.WriteHighlightedLine(&buf, []byte("0123456789"), [][2]int{{0, 2}, {6, 8}})
	if got, want := buf.String(), "[Omitted long line with 2 matches]\n"; got != want {
		t.Fatalf("max-columns omit = %q, want %q", got, want)
	}

	// --max-columns-preview
	buf.Reset()
	cfg.MaxColumnsPreview = true
	cfg.WriteHighlightedLine(&buf, []byte("0123456789"), [][2]int{{0, 2}})
	if got, want := buf.String(), "01234 [... 5 more bytes omitted]\n"; got != want {
		t.Fatalf("max-columns preview = %q, want %q", got, want)
	}

	// No color falls back to plain line
	buf.Reset()
	cfg.MaxColumns = 0
	cfg.Color = false
	cfg.WriteHighlightedLine(&buf, []byte("plain text"), [][2]int{{0, 5}})
	if buf.String() != "plain text\n" {
		t.Fatalf("plain line = %q", buf.String())
	}
}

func TestJSONOutputSchema(t *testing.T) {
	var buf bytes.Buffer
	WriteJSONBegin(&buf, "src/app.go")
	WriteJSONLine(&buf, "match", "src/app.go", []byte("hello world\n"), 4, 42, [][2]int{{6, 11}})
	// Non-UTF8 line must serialize with base64 "bytes" instead of "text".
	badBytes := []byte{0xff, 0xfe, 'a', 'b', '\n'}
	WriteJSONLine(&buf, "context", "src/app.go", badBytes, 5, 54, [][2]int{{0, 2}})
	WriteJSONEnd(&buf, "src/app.go", 1250*time.Microsecond, 100, 40, 1, 1)
	WriteJSONSummary(&buf, 2500*time.Microsecond, 3, 1, 300, 40, 1, 1)

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 JSONL events, got %d:\n%s", len(lines), buf.String())
	}

	var beginEv struct {
		Type string `json:"type"`
		Data struct {
			Path struct {
				Text string `json:"text"`
			} `json:"path"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &beginEv); err != nil {
		t.Fatalf("begin unmarshal: %v", err)
	}
	if beginEv.Type != "begin" || beginEv.Data.Path.Text != "src/app.go" {
		t.Fatalf("unexpected begin event: %+v", beginEv)
	}

	var matchEv struct {
		Type string `json:"type"`
		Data struct {
			Lines struct {
				Text string `json:"text"`
			} `json:"lines"`
			LineNumber     int   `json:"line_number"`
			AbsoluteOffset int64 `json:"absolute_offset"`
			Submatches     []struct {
				Match struct {
					Text string `json:"text"`
				} `json:"match"`
				Start int `json:"start"`
				End   int `json:"end"`
			} `json:"submatches"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &matchEv); err != nil {
		t.Fatalf("match unmarshal: %v", err)
	}
	if matchEv.Type != "match" || matchEv.Data.LineNumber != 4 || matchEv.Data.AbsoluteOffset != 42 ||
		len(matchEv.Data.Submatches) != 1 || matchEv.Data.Submatches[0].Match.Text != "world" ||
		matchEv.Data.Submatches[0].Start != 6 || matchEv.Data.Submatches[0].End != 11 {
		t.Fatalf("unexpected match event: %+v", matchEv)
	}

	var ctxEv struct {
		Type string `json:"type"`
		Data struct {
			Lines struct {
				Text  *string `json:"text"`
				Bytes *string `json:"bytes"`
			} `json:"lines"`
			Submatches []struct {
				Match struct {
					Bytes *string `json:"bytes"`
				} `json:"match"`
			} `json:"submatches"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &ctxEv); err != nil {
		t.Fatalf("context unmarshal: %v", err)
	}
	if ctxEv.Type != "context" || ctxEv.Data.Lines.Text != nil || ctxEv.Data.Lines.Bytes == nil {
		t.Fatalf("expected base64 bytes for non-UTF8 line: %s", lines[2])
	}
	if *ctxEv.Data.Lines.Bytes != base64.StdEncoding.EncodeToString(badBytes) {
		t.Fatalf("unexpected base64 payload: %q", *ctxEv.Data.Lines.Bytes)
	}
	if len(ctxEv.Data.Submatches) != 1 || ctxEv.Data.Submatches[0].Match.Bytes == nil {
		t.Fatalf("expected base64 submatch for non-UTF8 span: %s", lines[2])
	}

	var endEv struct {
		Type string `json:"type"`
		Data struct {
			Stats struct {
				BytesSearched int64 `json:"bytes_searched"`
				Matches       int64 `json:"matches"`
			} `json:"stats"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &endEv); err != nil {
		t.Fatalf("end unmarshal: %v", err)
	}
	if endEv.Type != "end" || endEv.Data.Stats.BytesSearched != 100 || endEv.Data.Stats.Matches != 1 {
		t.Fatalf("unexpected end event: %+v", endEv)
	}

	var sumEv struct {
		Type string `json:"type"`
		Data struct {
			ElapsedTotal struct {
				Nanos int64  `json:"nanos"`
				Human string `json:"human"`
			} `json:"elapsed_total"`
			Stats struct {
				Searches          int64 `json:"searches"`
				SearchesWithMatch int64 `json:"searches_with_match"`
				BytesSearched     int64 `json:"bytes_searched"`
			} `json:"stats"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &sumEv); err != nil {
		t.Fatalf("summary unmarshal: %v", err)
	}
	if sumEv.Type != "summary" || sumEv.Data.Stats.Searches != 3 || sumEv.Data.Stats.SearchesWithMatch != 1 ||
		sumEv.Data.ElapsedTotal.Nanos != 2500000 || !strings.HasSuffix(sumEv.Data.ElapsedTotal.Human, "s") {
		t.Fatalf("unexpected summary event: %+v", sumEv)
	}
}

func TestHyperlinks(t *testing.T) {
	aliases := []string{
		"", "none", "default", "file", "kitty", "grep+", "cursor",
		"macvim", "subl", "textmate", "vscode", "vscode-insiders", "vscodium", "zed",
		"custom://open/{path}?l={line}&c={column}",
	}
	for _, a := range aliases {
		if _, err := ResolveHyperlinkFormat(a); err != nil {
			t.Fatalf("ResolveHyperlinkFormat(%q) unexpected error: %v", a, err)
		}
	}
	if _, err := ResolveHyperlinkFormat("not-a-valid-alias"); err == nil {
		t.Fatal("expected error for invalid hyperlink format")
	}

	hl, err := NewHyperlinkConfig("vscode", "")
	if err != nil {
		t.Fatalf("NewHyperlinkConfig(vscode): %v", err)
	}
	if !hl.HasLine || !strings.HasPrefix(hl.Format, "vscode://") {
		t.Fatalf("unexpected vscode hyperlink config: %+v", hl)
	}

	fileHL, err := NewHyperlinkConfig("file", "")
	if err != nil {
		t.Fatalf("NewHyperlinkConfig(file): %v", err)
	}
	if fileHL.HasLine {
		t.Fatalf("file hyperlink should not report HasLine: %+v", fileHL)
	}

	cfg := Config{
		WithFilename: true,
		LineNumber:   true,
		Color:        true,
		Colors:       DefaultColorSpec(),
		Hyperlink:    hl,
	}

	var buf bytes.Buffer
	cfg.WritePrefix(&buf, "dir/my file#1.go", 10, 4, 0, true)
	out := buf.String()
	if !strings.Contains(out, "\x1b]8;;vscode://file") ||
		!strings.Contains(out, "my%20file%231.go:10:4\x1b\\") ||
		!strings.Contains(out, "\x1b]8;;\x1b\\") {
		t.Fatalf("unexpected OSC 8 prefix output: %q", out)
	}

	// Heading mode wraps line number separately when HasLine is true.
	buf.Reset()
	cfg.Heading = true
	cfg.WritePrefix(&buf, "dir/app.go", 7, 2, 0, true)
	if !strings.Contains(buf.String(), ":7:2\x1b\\") {
		t.Fatalf("expected heading mode line-number OSC 8 hyperlink, got %q", buf.String())
	}

	// <stdin> and Color=false must never emit OSC 8 sequences.
	buf.Reset()
	cfg.WriteHyperlinkStart(&buf, "<stdin>", 1, 1)
	if buf.Len() != 0 {
		t.Fatalf("expected no hyperlink for <stdin>, got %q", buf.String())
	}
	cfg.Color = false
	cfg.WriteHyperlinkStart(&buf, "dir/app.go", 1, 1)
	if buf.Len() != 0 {
		t.Fatalf("expected no hyperlink when color is disabled, got %q", buf.String())
	}

	// ResolveHostname fallback on bogus binary name should still succeed via os.Hostname().
	_ = ResolveHostname("nonexistent-hostname-binary-for-test")
}
