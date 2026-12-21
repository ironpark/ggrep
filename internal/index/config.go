package index

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// EnvConfigPath overrides the default ggrep configuration file location.
const EnvConfigPath = "GGREP_CONFIG_PATH"

// EnvMode overrides the default CLI mode ("rg", "grep", "egrep", "fgrep", "find", "fd").
const EnvMode = "GGREP_MODE"

// EnvTrustIndex enables trusted-index mode (skip per-run metadata refresh; 1/true/yes/on).
const EnvTrustIndex = "GGREP_TRUST_INDEX"

// CacheConfig holds settings from the [cache] section of the ggrep config file.
type CacheConfig struct {
	Enabled *bool
	Trust   *bool
	Dir     string
	MaxSize int64 // 0 = unset (use DefaultMaxCacheBytes); < 0 = disabled
}

// Config represents the parsed ggrep configuration file.
type Config struct {
	Mode   string // default CLI mode ("rg", "grep", "egrep", "fgrep", "find", "fd"); empty = unset
	Cache  CacheConfig
	RGArgs []string // flags derived from the [rg] section
}

// NormalizeMode canonicalizes a CLI mode name.
// Supported canonical names: "rg", "grep", "egrep", "fgrep", "find", "fd".
// Aliases: "ripgrep"/"gg" -> "rg", "fdfind" -> "fd".
func NormalizeMode(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "rg", "ripgrep", "gg":
		return "rg", true
	case "grep":
		return "grep", true
	case "egrep":
		return "egrep", true
	case "fgrep":
		return "fgrep", true
	case "find":
		return "find", true
	case "fd", "fdfind":
		return "fd", true
	default:
		return "", false
	}
}

// ResolveDefaultMode returns the effective default CLI mode using precedence:
// GGREP_MODE env var > config file mode (unless noConfig is true) > "rg".
func ResolveDefaultMode(noConfig bool) string {
	if mode, ok := NormalizeMode(os.Getenv(EnvMode)); ok {
		return mode
	}
	if !noConfig {
		if cfg := LoadConfig(); cfg.Mode != "" {
			return cfg.Mode
		}
	}
	return "rg"
}

// DefaultConfigPath returns GGREP_CONFIG_PATH when set, or otherwise:
//   - macOS & Linux: $XDG_CONFIG_HOME/ggrep/config or ~/.config/ggrep/config
//   - Windows: %APPDATA%\ggrep\config (via os.UserConfigDir)
func DefaultConfigPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv(EnvConfigPath)); p != "" {
		return expandHome(p), nil
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
			return filepath.Join(xdg, "ggrep", "config"), nil
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".config", "ggrep", "config"), nil
		}
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ggrep", "config"), nil
}

// LoadConfig loads and parses the ggrep config file from DefaultConfigPath().
// If the file does not exist or cannot be read, it returns an empty Config.
func LoadConfig() Config {
	path, err := DefaultConfigPath()
	if err != nil || path == "" {
		return Config{}
	}
	f, err := os.Open(path)
	if err != nil {
		return Config{}
	}
	defer f.Close()
	cfg, err := ParseConfig(f)
	if err != nil {
		return Config{}
	}
	return cfg
}

// SaveDefaultMode validates mode, updates (or creates) the ggrep config file at
// DefaultConfigPath() while preserving existing comments and sections, and returns
// the canonical mode name and written config file path.
func SaveDefaultMode(mode string) (string, string, error) {
	canonical, ok := NormalizeMode(mode)
	if !ok {
		return "", "", fmt.Errorf("invalid mode %q (expected one of: rg, grep, egrep, fgrep, find, fd)", mode)
	}
	path, err := DefaultConfigPath()
	if err != nil || path == "" {
		if err == nil {
			err = fmt.Errorf("could not determine config file path")
		}
		return "", "", err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", path, err
	}

	perm := os.FileMode(0o600)
	var existing string
	if fi, serr := os.Stat(path); serr == nil {
		perm = fi.Mode().Perm()
		if perm == 0 {
			perm = 0o600
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return "", path, rerr
		}
		existing = string(data)
	} else if !os.IsNotExist(serr) {
		return "", path, serr
	}

	updated := updateConfigModeContent(existing, canonical)

	tmp, err := os.CreateTemp(dir, ".ggrep-config-*.tmp")
	if err != nil {
		return "", path, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.WriteString(updated); err != nil {
		_ = tmp.Close()
		return "", path, err
	}
	if err := tmp.Close(); err != nil {
		return "", path, err
	}
	_ = os.Chmod(tmpPath, perm)
	if err := os.Rename(tmpPath, path); err != nil {
		return "", path, err
	}
	cleanup = false
	return canonical, path, nil
}

func updateConfigModeContent(content, canonical string) string {
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	newLine := `mode = "` + canonical + `"`
	if strings.TrimSpace(content) == "" {
		return newLine + eol
	}

	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	lines := strings.Split(normalized, "\n")

	section := ""
	firstSectionIdx := -1
	updated := false

	for i, raw := range lines {
		code := stripConfigComment(raw)
		comment := raw[len(code):]
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if firstSectionIdx == -1 {
				firstSectionIdx = i
			}
			section = strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			continue
		}
		if section != "" && section != "default" && section != "general" {
			continue
		}
		key, _, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		trimmedKey := strings.TrimSpace(key)
		switch strings.ToLower(trimmedKey) {
		case "mode", "default_mode", "default-mode":
			indent := raw[:len(raw)-len(strings.TrimLeft(raw, " \t"))]
			trailSpace := ""
			if comment != "" {
				trailSpace = code[len(strings.TrimRight(code, " \t")):]
			}
			lines[i] = indent + trimmedKey + ` = "` + canonical + `"` + trailSpace + comment
			updated = true
		}
	}

	if !updated {
		if firstSectionIdx == -1 {
			lines = append(lines, newLine)
		} else {
			// Insert right before any blank lines preceding the first [section] header.
			insertAt := firstSectionIdx
			for insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) == "" {
				insertAt--
			}
			out := make([]string, 0, len(lines)+2)
			out = append(out, lines[:insertAt]...)
			out = append(out, newLine)
			if insertAt == firstSectionIdx {
				out = append(out, "")
			}
			out = append(out, lines[insertAt:]...)
			lines = out
		}
	}

	return strings.Join(lines, eol) + eol
}

// ParseConfig parses ggrep's lightweight INI/TOML-lite configuration format.
// Supported sections:
//   - top-level / [default] / [general]: mode / default_mode ("rg", "grep", "egrep", "fgrep", "find", "fd")
//   - [cache]: enabled (bool), dir (path, expands ~/), max_size (ParseCacheSize syntax)
//   - [rg]: key = true | "value" | ["v1", "v2"] converted to CLI flags
//
// Unknown sections and keys are ignored for forward compatibility.
func ParseConfig(r io.Reader) (Config, error) {
	var cfg Config
	section := ""
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := stripConfigComment(sc.Text())
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if key == "" {
			continue
		}

		switch section {
		case "", "default", "general":
			switch strings.ToLower(key) {
			case "mode", "default_mode", "default-mode":
				if m, ok := NormalizeMode(unquoteConfigVal(val)); ok {
					cfg.Mode = m
				}
			}
		case "cache":
			switch strings.ToLower(key) {
			case "enabled":
				if b, ok := parseConfigBool(unquoteConfigVal(val)); ok {
					cfg.Cache.Enabled = &b
				}
			case "trust", "trust_index", "trust-index":
				if b, ok := parseConfigBool(unquoteConfigVal(val)); ok {
					cfg.Cache.Trust = &b
				}
			case "dir":
				if d := strings.TrimSpace(unquoteConfigVal(val)); d != "" {
					cfg.Cache.Dir = expandHome(d)
				}
			case "max_size", "max-size":
				if sz, err := ParseCacheSize(unquoteConfigVal(val)); err == nil {
					cfg.Cache.MaxSize = sz
				}
			}
		case "rg":
			cfg.RGArgs = append(cfg.RGArgs, formatRGConfigArg(key, val)...)
		}
	}
	return cfg, sc.Err()
}

func formatRGConfigArg(key, rawVal string) []string {
	flag := key
	if !strings.HasPrefix(flag, "-") {
		flag = "--" + flag
	}
	if strings.HasPrefix(rawVal, "[") && strings.HasSuffix(rawVal, "]") {
		inner := strings.TrimSpace(rawVal[1 : len(rawVal)-1])
		if inner == "" {
			return nil
		}
		var out []string
		for _, elem := range splitQuotedList(inner) {
			elem = unquoteConfigVal(strings.TrimSpace(elem))
			if elem != "" {
				out = append(out, flag+"="+elem)
			}
		}
		return out
	}

	val := unquoteConfigVal(rawVal)
	if !isQuoted(rawVal) {
		if b, ok := parseConfigBool(val); ok {
			if b {
				return []string{flag}
			}
			return nil
		}
	}
	return []string{flag + "=" + val}
}

func splitQuotedList(s string) []string {
	var parts []string
	var cur strings.Builder
	var quote byte
	escaped := false
	for i := range len(s) {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				cur.WriteByte(c)
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			cur.WriteByte(c)
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == ',' {
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}

func stripConfigComment(line string) string {
	var quote byte
	escaped := false
	for i := range len(line) {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' || c == ';' {
			return line[:i]
		}
	}
	return line
}

func isQuoted(s string) bool {
	return len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\''))
}

func unquoteConfigVal(s string) string {
	if isQuoted(s) {
		inner := s[1 : len(s)-1]
		if s[0] == '"' {
			inner = strings.ReplaceAll(inner, `\"`, `"`)
			inner = strings.ReplaceAll(inner, `\\`, `\`)
		}
		return inner
	}
	return s
}

func parseConfigBool(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func expandHome(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
