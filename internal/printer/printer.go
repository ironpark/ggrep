package printer

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Mode selects the high-level output format.
type Mode int

const (
	ModeStandard Mode = iota
	ModeCount
	ModeCountMatches
	ModeFilesWithMatches
	ModeFilesWithoutMatch
	ModeJSON
	ModeVimgrep
	ModeQuiet
)

// ColorSpec holds ANSI escape codes for ripgrep-compatible coloring.
type ColorSpec struct {
	Path   string
	Line   string
	Column string
	Match  string
	Reset  string
}

// DefaultColorSpec matches ripgrep's default color palette.
func DefaultColorSpec() ColorSpec {
	return ColorSpec{
		Path:   "\x1b[35m",   // magenta
		Line:   "\x1b[32m",   // green
		Column: "",           // default
		Match:  "\x1b[1;31m", // bold red
		Reset:  "\x1b[0m",
	}
}

// ApplyColorFlag parses a ripgrep `--colors=TYPE:ATTR:VAL` specification.
func (c *ColorSpec) ApplyColorFlag(spec string) {
	parts := strings.Split(spec, ":")
	if len(parts) < 2 {
		return
	}
	target := strings.ToLower(parts[0])
	attr := strings.ToLower(parts[1])
	val := ""
	if len(parts) >= 3 {
		val = strings.ToLower(parts[2])
	}

	var code string
	switch attr {
	case "none":
		code = ""
	case "fg":
		code = ansiFG(val)
	case "bg":
		code = ansiBG(val)
	case "style":
		switch val {
		case "bold":
			code = "\x1b[1m"
		case "intense":
			code = "\x1b[1m"
		case "underline":
			code = "\x1b[4m"
		case "nobold", "nointense", "nounderline":
			code = ""
		}
	default:
		return
	}

	switch target {
	case "path":
		if attr == "none" {
			c.Path = ""
		} else {
			c.Path += code
		}
	case "line":
		if attr == "none" {
			c.Line = ""
		} else {
			c.Line += code
		}
	case "column":
		if attr == "none" {
			c.Column = ""
		} else {
			c.Column += code
		}
	case "match":
		if attr == "none" {
			c.Match = ""
		} else {
			c.Match += code
		}
	}
}

func ansiFG(color string) string {
	switch color {
	case "black":
		return "\x1b[30m"
	case "red":
		return "\x1b[31m"
	case "green":
		return "\x1b[32m"
	case "yellow":
		return "\x1b[33m"
	case "blue":
		return "\x1b[34m"
	case "magenta":
		return "\x1b[35m"
	case "cyan":
		return "\x1b[36m"
	case "white":
		return "\x1b[37m"
	}
	if n, err := strconv.Atoi(color); err == nil && n >= 0 && n <= 255 {
		return fmt.Sprintf("\x1b[38;5;%dm", n)
	}
	return ""
}

func ansiBG(color string) string {
	switch color {
	case "black":
		return "\x1b[40m"
	case "red":
		return "\x1b[41m"
	case "green":
		return "\x1b[42m"
	case "yellow":
		return "\x1b[43m"
	case "blue":
		return "\x1b[44m"
	case "magenta":
		return "\x1b[45m"
	case "cyan":
		return "\x1b[46m"
	case "white":
		return "\x1b[47m"
	}
	if n, err := strconv.Atoi(color); err == nil && n >= 0 && n <= 255 {
		return fmt.Sprintf("\x1b[48;5;%dm", n)
	}
	return ""
}

// Config controls how search results are formatted into a per-file byte buffer.
type Config struct {
	Mode                 Mode
	WithFilename         bool
	LineNumber           bool
	Column               bool
	ByteOffset           bool
	Heading              bool
	Color                bool
	Colors               ColorSpec
	Hyperlink            HyperlinkConfig
	OnlyMatching         bool
	NullAfterPath        bool
	ContextSeparator     string
	NoContextSeparator   bool
	FieldMatchSep        string
	FieldContextSep      string
	MaxColumns           int
	MaxColumnsPreview    bool
	Trim                 bool
	IncludeZero          bool
	LineTerm             byte
}

// FormatPath writes a file path (with optional ANSI color and OSC 8 hyperlink).
func (c *Config) WritePath(buf *bytes.Buffer, path string) {
	linked := c.hyperlinkEnabled(path)
	if linked {
		c.WriteHyperlinkStart(buf, path, 1, 1)
	}
	c.writeColoredPath(buf, path)
	if linked {
		c.WriteHyperlinkEnd(buf)
	}
}

func (c *Config) writeColoredPath(buf *bytes.Buffer, path string) {
	if c.Color && c.Colors.Path != "" {
		buf.WriteString(c.Colors.Path)
		buf.WriteString(path)
		buf.WriteString(c.Colors.Reset)
	} else {
		buf.WriteString(path)
	}
}

// WriteHeading writes a file heading line if heading mode is active.
func (c *Config) WriteHeading(buf *bytes.Buffer, path string) {
	if !c.Heading || !c.WithFilename || path == "" {
		return
	}
	c.WritePath(buf, path)
	if c.NullAfterPath {
		buf.WriteByte(0)
	} else {
		buf.WriteByte('\n')
	}
}

// WriteContextSep writes the context separator line (default "--").
func (c *Config) WriteContextSep(buf *bytes.Buffer) {
	if c.NoContextSeparator {
		return
	}
	buf.WriteString(c.ContextSeparator)
	buf.WriteByte('\n')
}

// WritePrefix writes path, line number, column, and byte offset fields for a line.
func (c *Config) WritePrefix(buf *bytes.Buffer, path string, lineNum int, col int, byteOffset int64, isMatch bool) {
	sep := c.FieldMatchSep
	if !isMatch {
		sep = c.FieldContextSep
	}
	if sep == "" {
		if isMatch {
			sep = ":"
		} else {
			sep = "-"
		}
	}

	linked := c.hyperlinkEnabled(path)

	if c.WithFilename && !c.Heading && path != "" {
		if linked {
			c.WriteHyperlinkStart(buf, path, lineNum, col)
		}
		c.writeColoredPath(buf, path)
		if linked && (!c.LineNumber || c.NullAfterPath) {
			c.WriteHyperlinkEnd(buf)
		}
		if c.NullAfterPath {
			buf.WriteByte(0)
		} else {
			buf.WriteString(sep)
		}
	}

	if c.LineNumber {
		wrapLineOnly := linked && (c.Heading || !c.WithFilename || c.NullAfterPath) && c.Hyperlink.HasLine
		wrapSpan := linked && c.WithFilename && !c.Heading && !c.NullAfterPath
		if wrapLineOnly {
			c.WriteHyperlinkStart(buf, path, lineNum, col)
		}
		if c.Color && c.Colors.Line != "" {
			buf.WriteString(c.Colors.Line)
			appendInt(buf, lineNum)
			buf.WriteString(c.Colors.Reset)
		} else {
			appendInt(buf, lineNum)
		}
		if wrapLineOnly || wrapSpan {
			c.WriteHyperlinkEnd(buf)
		}
		buf.WriteString(sep)
	}

	if c.Column && col > 0 {
		if c.Color && c.Colors.Column != "" {
			buf.WriteString(c.Colors.Column)
			appendInt(buf, col)
			buf.WriteString(c.Colors.Reset)
		} else {
			appendInt(buf, col)
		}
		buf.WriteString(sep)
	}

	if c.ByteOffset {
		appendInt64(buf, byteOffset)
		buf.WriteString(sep)
	}
}

// WriteHighlightedLine writes line into buf, highlighting the given [start, end] spans
// when color is enabled, and enforcing --trim and --max-columns.
func (c *Config) WriteHighlightedLine(buf *bytes.Buffer, line []byte, spans [][2]int) {
	trimmedPrefix := 0
	if c.Trim {
		for trimmedPrefix < len(line) && (line[trimmedPrefix] == ' ' || line[trimmedPrefix] == '\t') {
			trimmedPrefix++
		}
		line = line[trimmedPrefix:]
	}

	if c.MaxColumns > 0 && len(line) > c.MaxColumns {
		if c.MaxColumnsPreview {
			preview := line[:c.MaxColumns]
			buf.Write(preview)
			fmt.Fprintf(buf, " [... %d more bytes omitted]", len(line)-c.MaxColumns)
			buf.WriteByte('\n')
			return
		}
		fmt.Fprintf(buf, "[Omitted long line with %d matches]\n", len(spans))
		return
	}

	if !c.Color || c.Colors.Match == "" || len(spans) == 0 {
		buf.Write(line)
		buf.WriteByte('\n')
		return
	}

	prev := 0
	for _, sp := range spans {
		s := sp[0] - trimmedPrefix
		e := sp[1] - trimmedPrefix
		if s < 0 {
			s = 0
		}
		if e < s {
			continue
		}
		if e > len(line) {
			e = len(line)
		}
		if s > prev {
			buf.Write(line[prev:s])
		}
		buf.WriteString(c.Colors.Match)
		buf.Write(line[s:e])
		buf.WriteString(c.Colors.Reset)
		prev = e
	}
	if prev < len(line) {
		buf.Write(line[prev:])
	}
	buf.WriteByte('\n')
}

// WritePathLine writes a single path line (used for -l, --files-without-match, --files).
func (c *Config) WritePathLine(buf *bytes.Buffer, path string) {
	c.WritePath(buf, path)
	if c.NullAfterPath {
		buf.WriteByte(0)
	} else {
		buf.WriteByte('\n')
	}
}

// WriteCountLine writes a count line (`path:count` or `count`).
func (c *Config) WriteCountLine(buf *bytes.Buffer, path string, count int) {
	if c.WithFilename && path != "" {
		c.WritePath(buf, path)
		if c.NullAfterPath {
			buf.WriteByte(0)
		} else {
			sep := c.FieldMatchSep
			if sep == "" {
				sep = ":"
			}
			buf.WriteString(sep)
		}
	}
	appendInt(buf, count)
	buf.WriteByte('\n')
}

// --- Ripgrep-compatible zero-alloc JSON Lines formatting ---

const hexDigits = "0123456789abcdef"

// appendJSONString appends a valid UTF-8 byte slice as a JSON-escaped quoted string.
func appendJSONString(buf *bytes.Buffer, b []byte) {
	buf.WriteByte('"')
	start := 0
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 0x20 && c != '"' && c != '\\' && c != '<' && c != '>' && c != '&' {
			continue
		}
		if i > start {
			buf.Write(b[start:i])
		}
		switch c {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			var esc [6]byte
			esc[0] = '\\'
			esc[1] = 'u'
			esc[2] = '0'
			esc[3] = '0'
			esc[4] = hexDigits[c>>4]
			esc[5] = hexDigits[c&0x0f]
			buf.Write(esc[:])
		}
		start = i + 1
	}
	if start < len(b) {
		buf.Write(b[start:])
	}
	buf.WriteByte('"')
}

// appendJSONStringS appends a valid UTF-8 string as a JSON-escaped quoted string.
func appendJSONStringS(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x20 && c != '"' && c != '\\' && c != '<' && c != '>' && c != '&' {
			continue
		}
		if i > start {
			buf.WriteString(s[start:i])
		}
		switch c {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			var esc [6]byte
			esc[0] = '\\'
			esc[1] = 'u'
			esc[2] = '0'
			esc[3] = '0'
			esc[4] = hexDigits[c>>4]
			esc[5] = hexDigits[c&0x0f]
			buf.Write(esc[:])
		}
		start = i + 1
	}
	if start < len(s) {
		buf.WriteString(s[start:])
	}
	buf.WriteByte('"')
}

func appendJSONArbitrary(buf *bytes.Buffer, b []byte) {
	if utf8.Valid(b) {
		buf.WriteString(`{"text":`)
		appendJSONString(buf, b)
		buf.WriteByte('}')
		return
	}
	buf.WriteString(`{"bytes":"`)
	encLen := base64.StdEncoding.EncodedLen(len(b))
	var stack [256]byte
	var dst []byte
	if encLen <= len(stack) {
		dst = stack[:encLen]
	} else {
		dst = make([]byte, encLen)
	}
	base64.StdEncoding.Encode(dst, b)
	buf.Write(dst)
	buf.WriteString(`"}`)
}

func appendJSONArbitraryS(buf *bytes.Buffer, s string) {
	if utf8.ValidString(s) {
		buf.WriteString(`{"text":`)
		appendJSONStringS(buf, s)
		buf.WriteByte('}')
		return
	}
	appendJSONArbitrary(buf, []byte(s))
}

func appendJSONDuration(buf *bytes.Buffer, d time.Duration) {
	secs := int64(d / time.Second)
	nanos := int64(d % time.Second)
	buf.WriteString(`{"secs":`)
	appendInt64(buf, secs)
	buf.WriteString(`,"nanos":`)
	appendInt64(buf, nanos)
	buf.WriteString(`,"human":"`)
	var tmp [32]byte
	buf.Write(strconv.AppendFloat(tmp[:0], d.Seconds(), 'f', 6, 64))
	buf.WriteString(`s"}`)
}

func appendJSONStats(buf *bytes.Buffer, elapsed time.Duration, searches, searchesWithMatch, bytesSearched, bytesPrinted, matchedLines, matches int64) {
	buf.WriteString(`{"elapsed":`)
	appendJSONDuration(buf, elapsed)
	buf.WriteString(`,"searches":`)
	appendInt64(buf, searches)
	buf.WriteString(`,"searches_with_match":`)
	appendInt64(buf, searchesWithMatch)
	buf.WriteString(`,"bytes_searched":`)
	appendInt64(buf, bytesSearched)
	buf.WriteString(`,"bytes_printed":`)
	appendInt64(buf, bytesPrinted)
	buf.WriteString(`,"matched_lines":`)
	appendInt64(buf, matchedLines)
	buf.WriteString(`,"matches":`)
	appendInt64(buf, matches)
	buf.WriteByte('}')
}

// WriteJSONBegin writes the ripgrep JSON "begin" event.
func WriteJSONBegin(buf *bytes.Buffer, path string) {
	buf.WriteString(`{"type":"begin","data":{"path":`)
	appendJSONArbitraryS(buf, path)
	buf.WriteString("}}\n")
}

// WriteJSONLine writes a ripgrep JSON "match" or "context" event.
func WriteJSONLine(buf *bytes.Buffer, kind string, path string, lineWithNL []byte, lineNum int, absOffset int64, spans [][2]int) {
	buf.WriteString(`{"type":`)
	appendJSONStringS(buf, kind)
	buf.WriteString(`,"data":{"path":`)
	appendJSONArbitraryS(buf, path)
	buf.WriteString(`,"lines":`)
	appendJSONArbitrary(buf, lineWithNL)
	buf.WriteString(`,"line_number":`)
	appendInt(buf, lineNum)
	buf.WriteString(`,"absolute_offset":`)
	appendInt64(buf, absOffset)
	buf.WriteString(`,"submatches":[`)
	first := true
	for _, sp := range spans {
		if sp[0] >= 0 && sp[1] <= len(lineWithNL) && sp[0] <= sp[1] {
			if !first {
				buf.WriteByte(',')
			}
			first = false
			buf.WriteString(`{"match":`)
			appendJSONArbitrary(buf, lineWithNL[sp[0]:sp[1]])
			buf.WriteString(`,"start":`)
			appendInt(buf, sp[0])
			buf.WriteString(`,"end":`)
			appendInt(buf, sp[1])
			buf.WriteByte('}')
		}
	}
	buf.WriteString("]}}\n")
}

// WriteJSONEnd writes the ripgrep JSON "end" event.
func WriteJSONEnd(buf *bytes.Buffer, path string, elapsed time.Duration, bytesSearched, bytesPrinted, matchedLines, matches int64) {
	buf.WriteString(`{"type":"end","data":{"path":`)
	appendJSONArbitraryS(buf, path)
	buf.WriteString(`,"binary_offset":null,"stats":`)
	appendJSONStats(buf, elapsed, 1, 1, bytesSearched, bytesPrinted, matchedLines, matches)
	buf.WriteString("}}\n")
}

// WriteJSONSummary writes the ripgrep JSON "summary" event.
func WriteJSONSummary(buf *bytes.Buffer, elapsed time.Duration, searches, searchesWithMatch, bytesSearched, bytesPrinted, matchedLines, matches int64) {
	buf.WriteString(`{"type":"summary","data":{"elapsed_total":`)
	appendJSONDuration(buf, elapsed)
	buf.WriteString(`,"stats":`)
	appendJSONStats(buf, elapsed, searches, searchesWithMatch, bytesSearched, bytesPrinted, matchedLines, matches)
	buf.WriteString("}}\n")
}

func appendInt(buf *bytes.Buffer, n int) {
	var tmp [24]byte
	buf.Write(strconv.AppendInt(tmp[:0], int64(n), 10))
}

func appendInt64(buf *bytes.Buffer, n int64) {
	var tmp [24]byte
	buf.Write(strconv.AppendInt(tmp[:0], n, 10))
}
