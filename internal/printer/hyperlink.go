package printer

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// HyperlinkConfig controls OSC 8 terminal hyperlink emission.
type HyperlinkConfig struct {
	Format   string // resolved template (empty = disabled)
	Hostname string
	HasLine  bool // true if template references {line} or {column}
}

// ResolveHyperlinkFormat expands built-in ripgrep hyperlink aliases or validates a custom format.
func ResolveHyperlinkFormat(spec string) (string, error) {
	switch spec {
	case "", "none", "default":
		return "", nil
	case "file", "kitty":
		return "file://{host}{path}", nil
	case "grep+":
		return "grep+://{path}:{line}:{column}", nil
	case "cursor":
		return "cursor://file{path}:{line}:{column}", nil
	case "macvim":
		return "mvim://open?url=file://{path}&line={line}&column={column}", nil
	case "subl":
		return "subl://open?url=file://{path}&line={line}&column={column}", nil
	case "textmate":
		return "txmt://open?url=file://{path}&line={line}&column={column}", nil
	case "vscode":
		return "vscode://file{path}:{line}:{column}", nil
	case "vscode-insiders":
		return "vscode-insiders://file{path}:{line}:{column}", nil
	case "vscodium":
		return "vscodium://file{path}:{line}:{column}", nil
	case "zed":
		return "zed://file{path}:{line}:{column}", nil
	}
	if !strings.Contains(spec, "://") && !strings.Contains(spec, ":") {
		return "", fmt.Errorf("invalid --hyperlink-format %q: must be an alias or URI template with scheme", spec)
	}
	return spec, nil
}

// ResolveHostname determines the hostname for {host} hyperlink substitution,
// running hostnameBin if non-empty, otherwise falling back to os.Hostname().
func ResolveHostname(hostnameBin string) string {
	if hostnameBin != "" {
		out, err := exec.Command(hostnameBin).Output()
		if err == nil {
			return strings.TrimSpace(string(out))
		}
	}
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}

// NewHyperlinkConfig constructs a HyperlinkConfig from a format string or alias and optional hostname binary.
func NewHyperlinkConfig(formatSpec, hostnameBin string) (HyperlinkConfig, error) {
	tmpl, err := ResolveHyperlinkFormat(formatSpec)
	if err != nil {
		return HyperlinkConfig{}, err
	}
	if tmpl == "" {
		return HyperlinkConfig{}, nil
	}
	var host string
	if strings.Contains(tmpl, "{host}") {
		host = ResolveHostname(hostnameBin)
	}
	return HyperlinkConfig{
		Format:   tmpl,
		Hostname: host,
		HasLine:  strings.Contains(tmpl, "{line}") || strings.Contains(tmpl, "{column}"),
	}, nil
}

// Enabled reports whether OSC 8 hyperlinks should be emitted for this printer config and path.
func (c *Config) hyperlinkEnabled(path string) bool {
	return c.Color && c.Hyperlink.Format != "" && path != "" && path != "<stdin>"
}

// WriteHyperlinkStart writes the OSC 8 opening escape sequence for path/line/col.
func (c *Config) WriteHyperlinkStart(buf *bytes.Buffer, path string, lineNum, col int) {
	if !c.hyperlinkEnabled(path) {
		return
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	absPath = filepath.ToSlash(absPath)
	if !strings.HasPrefix(absPath, "/") {
		absPath = "/" + absPath
	}
	encodedPath := escapeURIPath(absPath)

	if lineNum <= 0 {
		lineNum = 1
	}
	if col <= 0 {
		col = 1
	}

	uri := c.Hyperlink.Format
	uri = strings.ReplaceAll(uri, "{host}", c.Hyperlink.Hostname)
	uri = strings.ReplaceAll(uri, "{path}", encodedPath)
	uri = strings.ReplaceAll(uri, "{line}", strconv.Itoa(lineNum))
	uri = strings.ReplaceAll(uri, "{column}", strconv.Itoa(col))
	uri = strings.ReplaceAll(uri, "{wslprefix}", "")

	buf.WriteString("\x1b]8;;")
	buf.WriteString(uri)
	buf.WriteString("\x1b\\")
}

// WriteHyperlinkEnd closes an OSC 8 hyperlink sequence.
func (c *Config) WriteHyperlinkEnd(buf *bytes.Buffer) {
	buf.WriteString("\x1b]8;;\x1b\\")
}

func escapeURIPath(p string) string {
	var b strings.Builder
	b.Grow(len(p))
	for i := 0; i < len(p); i++ {
		ch := p[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '/' || ch == '-' || ch == '_' || ch == '.' || ch == '~' || ch == ':' {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}
