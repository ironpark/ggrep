package index

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestParseConfig(t *testing.T) {
	src := `
# Global comment
[cache]
enabled = false # inline comment
dir = "~/custom-ggrep-cache"
max_size = "512M"

[rg]
smart-case = true
hidden = false
max-depth = 4
glob = ["*.go", "!*_test.go"]
context-separator = "---" # quoted value with comment

[future_section]
unknown = "ignored"
`
	cfg, err := ParseConfig(strings.NewReader(src))
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}
	if cfg.Cache.Enabled == nil || *cfg.Cache.Enabled {
		t.Fatalf("Cache.Enabled = %v, want false", cfg.Cache.Enabled)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		wantDir := filepath.Join(home, "custom-ggrep-cache")
		if cfg.Cache.Dir != wantDir {
			t.Fatalf("Cache.Dir = %q, want %q", cfg.Cache.Dir, wantDir)
		}
	}
	if cfg.Cache.MaxSize != 512<<20 {
		t.Fatalf("Cache.MaxSize = %d, want %d", cfg.Cache.MaxSize, 512<<20)
	}
	wantRG := []string{
		"--smart-case",
		"--max-depth=4",
		"--glob=*.go",
		"--glob=!*_test.go",
		"--context-separator=---",
	}
	if !slices.Equal(cfg.RGArgs, wantRG) {
		t.Fatalf("RGArgs = %v, want %v", cfg.RGArgs, wantRG)
	}
}

func TestConfigPrecedenceWithEnv(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config")
	cfgCacheDir := filepath.Join(t.TempDir(), "from-cfg")
	if err := os.WriteFile(cfgPath, []byte("[cache]\ndir = \""+filepath.ToSlash(cfgCacheDir)+"\"\nmax_size = 256M\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv(EnvConfigPath, cfgPath)
	t.Setenv(EnvCacheDir, "")
	t.Setenv(EnvCacheMaxSize, "")

	gotDir, err := DefaultCacheDir()
	if err != nil || filepath.ToSlash(gotDir) != filepath.ToSlash(cfgCacheDir) {
		t.Fatalf("DefaultCacheDir() from config = (%q, %v), want %q", gotDir, err, cfgCacheDir)
	}
	if gotMax := resolveMaxCacheBytes(0); gotMax != 256<<20 {
		t.Fatalf("resolveMaxCacheBytes(0) from config = %d, want %d", gotMax, 256<<20)
	}

	// Env vars override config file.
	envCacheDir := t.TempDir()
	t.Setenv(EnvCacheDir, envCacheDir)
	t.Setenv(EnvCacheMaxSize, "2G")
	gotDir, err = DefaultCacheDir()
	if err != nil || gotDir != envCacheDir {
		t.Fatalf("DefaultCacheDir() env override = (%q, %v), want %q", gotDir, err, envCacheDir)
	}
	if gotMax := resolveMaxCacheBytes(0); gotMax != 2<<30 {
		t.Fatalf("resolveMaxCacheBytes(0) env override = %d, want %d", gotMax, 2<<30)
	}

	// Explicit arg overrides env & config.
	if gotMax := resolveMaxCacheBytes(42); gotMax != 42 {
		t.Fatalf("resolveMaxCacheBytes(42) = %d, want 42", gotMax)
	}
}

func TestDefaultConfigPath(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("POSIX XDG config path test")
	}
	t.Setenv(EnvConfigPath, "")
	t.Setenv("XDG_CONFIG_HOME", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	got, err := DefaultConfigPath()
	want := filepath.Join(home, ".config", "ggrep", "config")
	if err != nil || got != want {
		t.Fatalf("DefaultConfigPath() = (%q, %v), want (%q, nil)", got, err, want)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	gotXDG, err := DefaultConfigPath()
	wantXDG := filepath.Join(xdg, "ggrep", "config")
	if err != nil || gotXDG != wantXDG {
		t.Fatalf("DefaultConfigPath() with XDG = (%q, %v), want (%q, nil)", gotXDG, err, wantXDG)
	}
}

func TestParseConfigModeAndResolve(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"top-level mode", "mode = \"grep\"\n", "grep"},
		{"top-level default_mode", "default_mode = fd\n", "fd"},
		{"default section", "[default]\nmode = \"find\"\n", "find"},
		{"general section alias", "[general]\ndefault-mode = \"fdfind\"\n", "fd"},
		{"ripgrep alias", "mode = ripgrep\n", "rg"},
		{"gg alias", "mode = gg\n", "rg"},
		{"egrep", "mode = egrep\n", "egrep"},
		{"fgrep", "mode = fgrep\n", "fgrep"},
		{"invalid ignored", "mode = unknown_tool\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseConfig(strings.NewReader(tc.src))
			if err != nil {
				t.Fatalf("ParseConfig failed: %v", err)
			}
			if cfg.Mode != tc.want {
				t.Fatalf("cfg.Mode = %q, want %q", cfg.Mode, tc.want)
			}
		})
	}

	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config")
	if err := os.WriteFile(cfgPath, []byte("mode = \"grep\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv(EnvConfigPath, filepath.Join(cfgDir, "missing"))
	t.Setenv(EnvMode, "")
	if got := ResolveDefaultMode(false); got != "rg" {
		t.Fatalf("ResolveDefaultMode(missing config) = %q, want rg", got)
	}

	t.Setenv(EnvConfigPath, cfgPath)
	if got := ResolveDefaultMode(false); got != "grep" {
		t.Fatalf("ResolveDefaultMode(from config) = %q, want grep", got)
	}
	if got := ResolveDefaultMode(true); got != "rg" {
		t.Fatalf("ResolveDefaultMode(noConfig=true) = %q, want rg", got)
	}

	t.Setenv(EnvMode, "find")
	if got := ResolveDefaultMode(false); got != "find" {
		t.Fatalf("ResolveDefaultMode(GGREP_MODE=find) = %q, want find", got)
	}
	if got := ResolveDefaultMode(true); got != "find" {
		t.Fatalf("ResolveDefaultMode(GGREP_MODE=find, noConfig=true) = %q, want find", got)
	}

	// Invalid GGREP_MODE falls back to config file.
	t.Setenv(EnvMode, "not-a-mode")
	if got := ResolveDefaultMode(false); got != "grep" {
		t.Fatalf("ResolveDefaultMode(invalid env) = %q, want grep", got)
	}
}
