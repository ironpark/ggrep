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
trust = true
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
	if cfg.Cache.Trust == nil || !*cfg.Cache.Trust {
		t.Fatalf("Cache.Trust = %v, want true", cfg.Cache.Trust)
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

func TestSaveDefaultMode(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "nested", "ggrep", "config")
	t.Setenv(EnvConfigPath, cfgPath)
	t.Setenv(EnvMode, "")

	// 1. Creates new file & parent dirs.
	canon, gotPath, err := SaveDefaultMode("grep")
	if err != nil {
		t.Fatalf("SaveDefaultMode(grep) failed: %v", err)
	}
	if canon != "grep" || gotPath != cfgPath {
		t.Fatalf("SaveDefaultMode(grep) = (%q, %q), want (grep, %q)", canon, gotPath, cfgPath)
	}
	if got := LoadConfig().Mode; got != "grep" {
		t.Fatalf("LoadConfig().Mode = %q, want grep", got)
	}

	// 2. Preserves existing sections and comments when inserting mode.
	existing := "# User config\n\n[cache]\nenabled = false\nmax_size = 512M\n\n[rg]\nsmart-case = true\n"
	if err := os.WriteFile(cfgPath, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	canon, _, err = SaveDefaultMode("fdfind")
	if err != nil || canon != "fd" {
		t.Fatalf("SaveDefaultMode(fdfind) = (%q, %v), want (fd, nil)", canon, err)
	}
	cfg := LoadConfig()
	if cfg.Mode != "fd" {
		t.Fatalf("LoadConfig().Mode = %q, want fd", cfg.Mode)
	}
	if cfg.Cache.Enabled == nil || *cfg.Cache.Enabled {
		t.Fatalf("expected [cache].enabled=false preserved, got %v", cfg.Cache.Enabled)
	}
	if cfg.Cache.MaxSize != 512<<20 {
		t.Fatalf("expected [cache].max_size=512M preserved, got %d", cfg.Cache.MaxSize)
	}
	if !slices.Equal(cfg.RGArgs, []string{"--smart-case"}) {
		t.Fatalf("expected [rg] preserved, got %v", cfg.RGArgs)
	}

	// 3. Updates existing mode line in-place while preserving inline comment.
	withComment := "mode = \"fd\" # keep me\n\n[cache]\nenabled = true\n"
	if err := os.WriteFile(cfgPath, []byte(withComment), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SaveDefaultMode("ripgrep"); err != nil {
		t.Fatalf("SaveDefaultMode(ripgrep) failed: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "mode = \"rg\" # keep me\n") {
		t.Fatalf("expected inline comment preserved, got:\n%s", string(raw))
	}

	// 4. Updates default_mode inside [default] section.
	inDefault := "[default]\ndefault_mode = \"find\"\n"
	if err := os.WriteFile(cfgPath, []byte(inDefault), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SaveDefaultMode("egrep"); err != nil {
		t.Fatalf("SaveDefaultMode(egrep) failed: %v", err)
	}
	if got := LoadConfig().Mode; got != "egrep" {
		t.Fatalf("LoadConfig().Mode after [default] update = %q, want egrep", got)
	}

	// 5. Invalid mode fails without touching existing file.
	if _, _, err := SaveDefaultMode("invalid"); err == nil {
		t.Fatalf("expected error for invalid mode")
	}
	if got := LoadConfig().Mode; got != "egrep" {
		t.Fatalf("config modified on invalid mode: got %q, want egrep", got)
	}
}
