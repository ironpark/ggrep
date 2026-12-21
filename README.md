<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/header-e52bf66.svg#still">
  <img src="docs/assets/header-e52bf66.svg" alt="ggrep — Go fast. Grep faster.">
</picture>

<p align="center">
  <strong>English</strong> · <a href="docs/README.ko.md">한국어</a> · <a href="docs/README.ja.md">日本語</a> · <a href="docs/README.de.md">Deutsch</a>
</p>

**ggrep** (`gg`) is a SIMD-accelerated drop-in replacement for [ripgrep](https://github.com/BurntSushi/ripgrep) (`rg`), `grep`, `find`, and `fd`. It uses **Go 1.27+ `GOEXPERIMENT=simd`** (`simd` and `simd/archsimd`).

[![ggrep benchmark overview with single-file, regex and directory search speedups](docs/assets/bench-summary-93e1a16.svg)](docs/benchmarks.md)

**[Benchmark reports](docs/benchmarks.md)** · [ripgrep](docs/benchmarks/rg.md) · [Go regex libraries](docs/benchmarks/regexp.md) · [grep](docs/benchmarks/grep.md) · [find](docs/benchmarks/find.md) · [fd](docs/benchmarks/fd.md)

## Highlights

- **Hardware SIMD Search**: ARM64 NEON, AMD64 AVX-512/AVX2/SSE, and portable SIMD via Go 1.27 `GOEXPERIMENT=simd` (with automatic pure-Go fallback) — two-rare-bytes `Memmem`, Slim Teddy multi-pattern matching, and vectorized byte search.
- **AST Regex Optimizer, Lazy DFA & PCRE VM** — The matcher can search literals directly, extract required bytes for regex verification or run a byte-level lazy DFA. A Go VM handles backreferences, lookaround and atomic groups.
- **Intra-File & Directory Parallelism**: Splits large files (≥ 8 MiB) across cores with identical sequential output, paired with a parallel directory walker and low-overhead Unix I/O (`mmap` / `read-first`).
- **Drop-In `ripgrep` + Multi-Call `grep`/`find`/`fd`**: Parses all `rg 16.0.0` short (42/42) and long (108/108) flags, plus built-in `--grep`, parallel zero-stat `--find`, `--fd` modes, and `argv[0]` symlink dispatch.
- **Persistent `mmap` Trigram Index**: Enabled by default in the CLI (opt out via `--no-cache` / `GGREP_CACHE=0`) and available via `ggrep.OpenIndex` Go API with incremental `RefreshStrict` / `RefreshManual` (`Invalidate`) for fast repeated & AI-agent codebase searches.
- **Go Library, `io/fs.FS` & Stdlib `regexp` Drop-In**: Importable `package ggrep` (`Engine`, `SearchFS`, `OpenIndex`) plus `github.com/ironpark/ggrep/regexp` as a 1-line drop-in replacement for Go's standard `regexp` package.

[Architecture](docs/architecture.md) · [Search optimizations](docs/optimizations.md) · [SIMD and DFA design](docs/simd-design.md) · [Cache guide](docs/cache.md) · [Index v3 algorithms](docs/trigram-index-design.md) · [Benchmarks](docs/benchmarks.md)

## Install

Prebuilt **`GOEXPERIMENT=simd`** binaries (with SHA-256 checksum verification) are available for **macOS** (`arm64`, `amd64`), **Linux** (`amd64`, `arm64`), and **Windows** (`amd64`, `arm64`) — no Go toolchain required.

### Homebrew (macOS & Linux)

```sh
brew install ironpark/tap/ggrep
```

Installs the `gg` CLI, `man gg`, and bash/zsh/fish shell completions.

### macOS & Linux (Install Script)

```sh
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | sh
```

Installs `gg` to `~/.local/bin` by default. Customize with environment variables:

```sh
# Pin a specific version or change install directory
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | GG_VERSION=v0.10.0 GG_INSTALL_DIR=/usr/local/bin sh
```

### Windows (PowerShell — x64 & ARM64)

```powershell
irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

Installs `gg.exe` to `%LOCALAPPDATA%\Programs\gg\bin` and adds it to your User `PATH`. Customize with environment variables:

```powershell
$env:GG_VERSION = "v0.10.0"; $env:GG_INSTALL_DIR = "$env:USERPROFILE\bin"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

<details>
<summary><strong>Build from Source / <code>go install</code> (Go 1.27+)</strong></summary>

- Builds out-of-the-box with standard `go build` / `go get` (pure-Go fallback).
- Pass **`GOEXPERIMENT=simd`** to unlock hardware **ARM64 NEON** / **AMD64 AVX2 / AVX-512** SIMD acceleration.

```bash
# Install into $GOPATH/bin
GOEXPERIMENT=simd go install github.com/ironpark/ggrep/cmd/gg@latest

# Or build locally from a clone
make build
# or: GOEXPERIMENT=simd go build -ldflags="-s -w" -o gg ./cmd/gg
```

</details>

### Use as Drop-In Replacement (`rg`, `grep`, `find`, `fd`)

`gg` supports multi-call `argv[0]` dispatch (`rg`, `grep`, `egrep`, `fgrep`, `find`, `fd`) as well as explicit mode flags (`gg --grep`, `gg --find`, `gg --fd`).

#### Option 1: Built-In Link Manager (Symlink / Windows Hardlink)

Create links in `gg`'s directory — or **`~/.local/bin`** by default for Homebrew installs so links survive `brew upgrade ggrep` and aren't clobbered by `brew upgrade ripgrep` (override with `--link-dir=DIR` / `--link-*=DIR`). Links never overwrite an unrelated binary unless `--force-link` (`--force-rg`) is passed, and `--unlink*` only removes links pointing to `gg`:

```sh
# Link individual tools or a comma-separated list
gg --link-rg                      # rg -> gg
gg --link-fd                      # fd -> gg
gg --link-grep                    # grep -> gg
gg --link-find                    # find -> gg
gg --link=rg,fd,grep,find         # custom subset (also supports egrep, fgrep)
gg --link-all                     # rg, grep, egrep, fgrep, find, fd -> gg

# Target a specific directory in PATH (e.g. ~/.local/bin or /usr/local/bin)
gg --link-all --link-dir=~/.local/bin

# Inspect active PATH resolution & link status
gg --link-status

# Safely revert links created by gg
gg --unlink-all                   # or: gg --unlink=grep,find / gg --unlink-rg

# Or link rg automatically during installation
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | GG_LINK_RG=1 sh
# Windows PowerShell:
# $env:GG_LINK_RG = "1"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

#### Option 2: Interactive Shell Aliases (Recommended for `grep` / `find`)

If you want faster interactive commands without affecting system scripts or build tools that rely on `/usr/bin/grep` or `/usr/bin/find`, add aliases to `~/.zshrc` or `~/.bashrc`:

```sh
alias rg='gg'
alias grep='gg --grep'
alias egrep='gg --grep -E'
alias fgrep='gg --grep -F'
alias find='gg --find'
alias fd='gg --fd'

# Optional: cache is enabled by default across all 4 modes; customize or disable with env vars
# export GGREP_CACHE=0                       # disable cache by default
# export GGREP_CACHE_DIR=~/.cache/ggrep/v1   # default on macOS & Linux (%LOCALAPPDATA%\ggrep\v1 on Windows)
# export GGREP_CACHE_MAX_SIZE=1G             # LRU cap (e.g. 512M, 2G, unlimited; default 1G)
```

### Manual Download & Shell Completions

Download archives and `checksums.txt` directly from [GitHub Releases](https://github.com/ironpark/ggrep/releases). Generate shell completions or man pages with `gg --generate`:

```sh
gg --generate complete-zsh  > ~/.zfunc/_gg      # zsh
gg --generate complete-bash > ~/.local/share/bash-completion/completions/gg
gg --generate complete-fish > ~/.config/fish/completions/gg.fish
gg --generate complete-powershell > gg.ps1      # PowerShell
gg --generate complete-nushell > gg.nu          # Nushell
```

## Using as a Go Library

Add `ggrep` to your Go 1.27+ project (build/run with `GOEXPERIMENT=simd`):

```bash
go get github.com/ironpark/ggrep
```

### Quick Search

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/ironpark/ggrep"
)

func main() {
	ctx := context.Background()

	// Parallel directory search respecting .gitignore, skipping hidden & binary files
	matches, err := ggrep.Search(ctx, "TODO|FIXME", []string{"./src"},
		ggrep.WithTypes("go"),
		ggrep.WithContext(1),
	)
	if err != nil {
		log.Fatal(err)
	}
	for _, m := range matches {
		fmt.Printf("%s:%d:%d: %s\n", m.Path, m.LineNumber, m.Column, m.Line)
	}
}
```

### Reusable Concurrent `Engine` & Streaming Callbacks

```go
// Compile once, reuse safely across goroutines
eng, err := ggrep.Compile(`func [A-Za-z_]+\(`,
	ggrep.WithIgnoreCase(),
	ggrep.WithGlobs("*.go", "!*_test.go"),
)
if err != nil {
	log.Fatal(err)
}

// Stream results with early termination (return false to stop)
err = eng.SearchFunc(ctx, []string{"."}, func(m ggrep.Match) bool {
	fmt.Printf("%s:%d: %s\n", m.Path, m.LineNumber, m.Line)
	return true
})

// Fast in-memory SIMD/LazyDFA helpers
found := eng.HasMatch(data)
count := eng.Count(data)
inMem := eng.SearchBytes(data)

// Embedded ripgrep-compatible CLI
exitCode := ggrep.RunCLI([]string{"-n", "pattern", "./src"}, os.Stdin, os.Stdout, os.Stderr)
```

### Searching Any `io/fs.FS` (`embed.FS`, `fstest.MapFS`, `zip.Reader`, `os.DirFS`)

```go
// Search directly over any io/fs.FS with full .gitignore, glob, and type filtering
matches, err := ggrep.SearchFS(ctx, embeddedFS, "TODO|FIXME", nil,
	ggrep.WithTypes("go"),
	ggrep.WithSort("path", false),
)

// Or bind an fs.FS to a reusable Engine with WithFS
eng, err := ggrep.Compile("needle", ggrep.WithFS(zipReader))
matches, err = eng.Search(ctx)
```

### Persistent `mmap` Trigram Index (For Repeated / AI Agent Searches)

```go
// Open or build the v3 index in the configured cache directory
idx, err := ggrep.OpenIndex(ctx, repoRoot,
	ggrep.WithRefreshMode(ggrep.RefreshStrict), // or RefreshManual + idx.Invalidate(paths...)
)
if err != nil {
	log.Fatal(err)
}
defer idx.Close()

matches, err := idx.Search(ctx, "PM_RESUME", ggrep.WithTypes("c"))
subMatches, err := idx.SearchIn(ctx, `func\s+Compile`, []string{"internal/matcher"})
```

### Drop-In Standard Library `regexp` Replacement

Swap `"regexp"` for `"github.com/ironpark/ggrep/regexp"` to accelerate `Match`, `Find*`, `FindAll*`, `ReplaceAll*`, and `Split` using SIMD `Memmem`/`Teddy`, `fastConcat`, AST prefiltering, and the pure-Go Byte-Level Lazy DFA (verified by 1,000-check `homun` differential PBT against Go stdlib `regexp`):

```go
import "github.com/ironpark/ggrep/regexp"

re := regexp.MustCompile(`PANIC|FATAL|ERROR|CRASH`)
if re.Match(buf) {
	loc := re.FindIndex(buf)
	_ = loc
}
```

## CLI Usage

`gg` is a drop-in replacement for `rg`:

```bash
# Recursive search respecting .gitignore, skipping hidden & binary files
gg "pattern"

# Case-insensitive & smart-case search
gg -i "unsafe.pointer"
gg -S "func main"

# Multi-pattern SIMD Teddy search
gg "TODO|FIXME|HACK"
gg -F -e "foo" -e "bar" -e "baz"

# Filter by file type or glob
gg -t go "archsimd"
gg -g "*.rs" -g "!**/target/**" "fn main"

# Persistent mmap trigram index (enabled by default; cold starts build in background, small edits persist to .idx.delta)
gg "PM_RESUME" ./linux
gg --trust-index "PM_RESUME" ./linux       # Skip per-run stat refresh (or GGREP_TRUST_INDEX=1)
gg --cache-rebuild "PM_RESUME" ./linux
# gg --cache-clear   # Clear all roots in the cache directory
gg --no-cache "init_task_struct" ./linux   # or GGREP_CACHE=0

# Context, counts, JSON Lines, replacement, debug strategy
gg -C 2 -n "Memmem"
gg -c "sync.Mutex"
gg --json "pattern" file.go
gg --debug "func [A-Za-z_]+\("
```

### Multi-Call Compatibility Modes (`--grep`, `--find`, `--fd`)

`gg` also ships built-in compatibility modes sharing the same SIMD/DFA engine and parallel walker — usable via a leading mode flag or automatically via `argv[0]` when symlinked as `grep`/`egrep`/`fgrep`, `find`, or `fd`:

```bash
# POSIX/GNU grep mode (stdin default, -r recursive without .gitignore, BRE->ERE)
gg --grep -rn --include="*.go" --exclude-dir=vendor "func " ./src
gg --grep -rni "PM_RESUME" ./linux
echo "foo+bar" | gg --grep "foo+bar"

# POSIX/GNU find mode (expressions, -name/-type/-maxdepth/-size/-mtime/-prune/-exec/-delete)
gg --find . \( -name .git -o -name vendor \) -prune -o -type f -name "*.go" -print
gg --find ./linux -name "*.c" -type f
gg --find ./src -type f -size +10k -exec wc -l {} +

# Modern fd mode (smart-case regex, respects .gitignore, skips hidden, -x/-X placeholders)
gg --fd "handler" -e go -t f -d 3
gg --fd -e c -t f . ./linux
gg --fd -e md "" . -x echo "{/.}" "{/}"
```

### Configuration File

`gg` reads an optional zero-dependency INI/TOML-lite config file from `~/.config/ggrep/config` on macOS/Linux (`$XDG_CONFIG_HOME/ggrep/config` if set) or `%APPDATA%\ggrep\config` on Windows (override with `GGREP_CONFIG_PATH`). Precedence: `CLI flags > env vars > config file > defaults`.

To change the default mode of `gg` (default: `rg`), run `gg --set-mode=grep` (updates the config file directly), set `mode` (`rg`, `grep`, `egrep`, `fgrep`, `find`, or `fd`) in the config file, or set `GGREP_MODE` in the environment. Leading flags (`--rg`, `--grep`, `--egrep`, `--fgrep`, `--find`, `--fd`), multi-call symlinks (`rg`/`grep`/`find`/`fd`), and management flags (`--set-mode`, `--cache-clear`, `--link*`, `--unlink*`, `--generate`) always override the default mode. `--no-config` ignores config `mode`, `[rg]`, `RIPGREP_CONFIG_PATH`, and `[cache].enabled` (the index can still read `dir` and `max_size`; use `--no-cache` to disable caching).

```ini
# Default CLI mode for `gg`: rg (default), grep, egrep, fgrep, find, fd
# Also configurable via GGREP_MODE=grep; override per call with `gg --rg ...`
mode = "rg"

[cache]
enabled = true
trust = false
dir = ~/.cache/ggrep/v1
max_size = 2G

[rg]
smart-case = true
glob = ["!**/node_modules/**"]
```

### `ripgrep` Compatibility Notes

`gg` parses all `rg 16.0.0` short (42/42) and long (108/108) flags, including `--pre`/`--pre-glob`, `--hyperlink-format`/`--hostname-bin`, `--line-buffered`, `--generate` (`man` & shell completions), and `--no-*` negations, and is verified by automated byte-for-byte parity tests against `rg 16.0.0`. Known engine differences:

- `-P` / `--pcre2` / `--auto-hybrid-regex`: accepted for CLI compatibility; `gg` uses its linear-time SIMD + Lazy DFA + Go RE2 engine by default, and automatically runs backreferences (`\1`–`\9`, `\k<name>`, `(?P=name)`), lookahead (`(?=...)`, `(?!...)`), lookbehind (`(?<=...)`, `(?<!...)`), and atomic groups (`(?>...)`) via a built-in zero-dependency pure-Go VM with SIMD prefiltering (`--pcre2-version` reports PCRE2 C library unavailable).
- `-E` / `--encoding`: supports `auto` (UTF-8 + automatic UTF-16LE/BE BOM detection), `none`, `utf-8`, `utf-16`, `utf-16le`, `utf-16be`, `latin1` (`iso-8859-1`), and `windows-1252` (`cp1252`).

## Testing & Reproducing Benchmarks

```bash
# Run unit tests, homun PBT, and 38-case byte-for-byte parity tests against rg
make test

# Run SIMD, matcher, Lazy DFA, and ggrep/regexp microbenchmarks
make bench

# Compare ggrep/regexp against coregex, wasilibs/go-re2, grafana/regexp, regexp2, and stdlib
make bench-regexp-ecosystem

# Download and run the official ripgrep benchsuite (ggrep vs rg)
make benchsuite-download
make benchsuite-all
```

## License

Licensed under the [MIT License](LICENSE).

