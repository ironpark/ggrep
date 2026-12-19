# ggrep

**ggrep** is a fast, SIMD-accelerated drop-in replacement for [ripgrep](https://github.com/BurntSushi/ripgrep) (`rg`), built with **Go 1.27+ `GOEXPERIMENT=simd`** (`simd` & `simd/archsimd`).

## Highlights

- **Hardware SIMD Search**: ARM64 NEON, AMD64 AVX2/SSE, and portable SIMD via Go 1.27 `GOEXPERIMENT=simd` (with automatic pure-Go fallback) — two-rare-bytes `Memmem`, Slim Teddy multi-pattern matching, and vectorized byte search.
- **AST Regex Optimizer & Byte-Level Lazy DFA**: Bypasses Go's `regexp` for literals/alternations, auto-extracts SIMD prefilters, and runs literal-free regexes on a custom pure-Go UTF-8 Lazy DFA (~55× faster than stdlib `regexp`).
- **Intra-File & Directory Parallelism**: Splits large files (≥ 8 MB) across cores with identical sequential output, paired with a parallel directory walker and low-overhead Unix I/O (`mmap` / `read-first`).
- **Drop-In `ripgrep` Compatibility**: Parses all `rg 16.0.0` short (42/42) and long (108/108) flags, including `.gitignore`/`.ignore`/`.rgignore`, `--pre`/`--pre-glob`, `--hyperlink-format`, `--generate`, `--json`, `--vimgrep`, and exit codes.
- **Persistent `mmap` Trigram Index**: Opt-in `--cache` CLI flag and `ggrep.OpenIndex` Go API with incremental `RefreshStrict` / `RefreshManual` (`Invalidate`) for fast repeated & AI-agent codebase searches.
- **Go Library, `io/fs.FS` & Stdlib `regexp` Drop-In**: Importable `package ggrep` (`Engine`, `SearchFS`, `OpenIndex`) plus `github.com/ironpark/ggrep/regexp` as a 1-line drop-in replacement for Go's standard `regexp` package.

See [docs/architecture.md](docs/architecture.md) for engine architecture and [docs/trigram-index-design.md](docs/trigram-index-design.md) for the `mmap` trigram index design.

## Requirements

- **Go 1.27+**
  - Builds cleanly out-of-the-box with standard `go build` / `go get` (pure-Go fallback).
  - Build with **`GOEXPERIMENT=simd`** to unlock hardware **ARM64 NEON** / **AMD64 AVX2** SIMD acceleration.

## Build & Install

```bash
make build
# or directly:
GOEXPERIMENT=simd go build -ldflags="-s -w" -o ggrep ./cmd/ggrep
```

Install into `$GOPATH/bin`:

```bash
GOEXPERIMENT=simd go install github.com/ironpark/ggrep/cmd/ggrep@latest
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
// Open or build a repo-external mmap trigram index (stored in UserCacheDir/ggrep/v1)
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

Swap `"regexp"` for `"github.com/ironpark/ggrep/regexp"` to accelerate `Match`, `Find*`, `FindAll*`, `ReplaceAll*`, and `Split` using SIMD `Memmem`/`Teddy`, AST prefiltering, and the pure-Go Byte-Level Lazy DFA (23×–785× faster than stdlib `regexp` on alternations, case-insensitive literals, inner literals, and literal-free regexes, verified by `homun` differential PBT):

```go
import "github.com/ironpark/ggrep/regexp"

re := regexp.MustCompile(`PANIC|FATAL|ERROR|CRASH`)
if re.Match(buf) {
	loc := re.FindIndex(buf)
	_ = loc
}
```

## CLI Usage

`ggrep` is a drop-in replacement for `rg`:

```bash
# Recursive search respecting .gitignore, skipping hidden & binary files
ggrep "pattern"

# Case-insensitive & smart-case search
ggrep -i "unsafe.pointer"
ggrep -S "func main"

# Multi-pattern SIMD Teddy search
ggrep "TODO|FIXME|HACK"
ggrep -F -e "foo" -e "bar" -e "baz"

# Filter by file type or glob
ggrep -t go "archsimd"
ggrep -g "*.rs" -g "!**/target/**" "fn main"

# Persistent mmap trigram index (stored in UserCacheDir/ggrep/v1, zero repo pollution)
ggrep --cache "PM_RESUME" ./linux
ggrep --cache --cache-rebuild "PM_RESUME" ./linux
ggrep --cache-clear
GGREP_CACHE=1 ggrep "init_task_struct" ./linux

# Context, counts, JSON Lines, replacement, debug strategy
ggrep -C 2 -n "Memmem"
ggrep -c "sync.Mutex"
ggrep --json "pattern" file.go
ggrep --debug "func [A-Za-z_]+\("
```

### `ripgrep` Compatibility Notes

`ggrep` parses all `rg 16.0.0` short (42/42) and long (108/108) flags, including `--pre`/`--pre-glob`, `--hyperlink-format`/`--hostname-bin`, `--line-buffered`, `--generate` (`man` & shell completions), and `--no-*` negations, and is verified by automated byte-for-byte parity tests against `rg 16.0.0`. Known engine differences:

- `-P` / `--pcre2` / `--auto-hybrid-regex`: accepted for CLI compatibility, but `ggrep` always uses its linear-time SIMD + Lazy DFA + Go RE2 engine (PCRE2 lookarounds and backreferences are not supported; `--pcre2-version` reports PCRE2 unavailable).
- `-E` / `--encoding`: accepted for CLI compatibility; files are searched as UTF-8 / raw bytes.

## Testing & Official `ripgrep` Benchsuite

```bash
# Run unit tests + 38-case byte-for-byte parity tests against rg
make test

# Run SIMD & matcher microbenchmarks
make bench

# Download official ripgrep benchsuite corpora (BurntSushi/linux, OpenSubtitles EN & RU)
make benchsuite-download

# Run official ripgrep benchsuite (ggrep vs rg)
make benchsuite-linux
make benchsuite-subtitles
make benchsuite-all
```

### Official `ripgrep` Benchsuite Results

#### Benchmark Machine & Environment

| Item | Spec |
|---|---|
| **Machine** | Mac Studio (`Mac17,15`) |
| **CPU** | Apple M5 Ultra — 30 cores (10 Super + 20 Performance), ARM64 NEON |
| **Memory** | 96 GB Unified Memory |
| **OS** | macOS 27.3 (Build `26C62`, Darwin 27.3.0 `arm64`, APFS) |
| **Go Toolchain** | `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`) |
| **Baseline** | `ripgrep 16.0.0` (`+pcre2`, `simd(compile):+NEON`, `simd(runtime):+NEON`) |
| **Methodology** | [`BurntSushi/ripgrep/benchsuite`](https://github.com/BurntSushi/ripgrep/tree/master/benchsuite) — 1 warmup + 3 timed runs (mean in seconds, warm page cache) |

Every single benchmark produced **100% identical line counts** between `rg` and `ggrep`.

> **How to read the single-file tables.** `rg` searches one file on one thread no matter what `-j` says (`rg -j1` and `rg -j12` both take 2.08s on `subtitles_en_no_literal`). `ggrep` splits a large file across all cores. The **`ggrep -j1`** column is the fair per-core comparison; the **`ggrep`** column is the default, all-core result. The all-core speedup comes from using more cores, not from doing less work per core.

#### 1. OpenSubtitles English — `en.sample.txt` (1.5 GB, 55,000,000 lines)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep -j1` (1 core) | `ggrep` (all cores) | vs `rg` |
|---|---|---:|---:|---:|---:|---:|
| `subtitles_en_literal` | `Sherlock Holmes` | 830 | 0.131s | **0.131s** | **0.037s** | **3.5×** |
| `subtitles_en_literal` (`-n`) | `Sherlock Holmes` | 830 | 0.155s | **0.125s** | **0.043s** | **3.6×** |
| `subtitles_en_literal_casei` | `-i 'Sherlock Holmes'` | 871 | 0.228s | **0.159s** | **0.038s** | **6.0×** |
| `subtitles_en_literal_casei` (`-n`) | `-ni 'Sherlock Holmes'` | 871 | 0.255s | **0.154s** | **0.043s** | **5.9×** |
| `subtitles_en_literal_word` | `-nw 'Sherlock Holmes'` | 830 | 0.158s | **0.123s** | **0.044s** | **3.6×** |
| `subtitles_en_alternate` | 5 Sherlock names | 1,094 | 0.229s | **0.199s** | **0.039s** | **5.9×** |
| `subtitles_en_alternate` (`-n`) | 5 Sherlock names | 1,094 | 0.254s | **0.197s** | **0.044s** | **5.8×** |
| `subtitles_en_alternate_casei` | `-ni` 5 Sherlock names | 1,136 | 0.419s | **0.336s** | **0.053s** | **7.9×** |
| `subtitles_en_surrounding_words` | `\w+\s+Holmes\s+\w+` | 483 | 0.158s | **0.126s** | **0.043s** | **3.7×** |
| `subtitles_en_no_literal` | `\w{5}\s+...` (7×, Unicode) | 22 | 2.086s | **0.595s** | **0.072s** | **29.0×** |
| `subtitles_en_no_literal` (ASCII) | `(?-u)\w{5}\s+...` (7×) | 22 | 1.962s | **0.556s** | **0.061s** | **32.2×** |

#### 2. OpenSubtitles Russian — `ru.txt` (1.6 GB, UTF-8 Cyrillic)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep -j1` (1 core) | `ggrep` (all cores) | vs `rg` |
|---|---|---:|---:|---:|---:|---:|
| `subtitles_ru_literal` | `Шерлок Холмс` | 583 | 0.131s | **0.129s** | **0.039s** | **3.4×** |
| `subtitles_ru_literal` (`-n`) | `Шерлок Холмс` | 583 | 0.162s | **0.129s** | **0.046s** | **3.5×** |
| `subtitles_ru_literal_casei` | `-i 'Шерлок Холмс'` | 604 | 0.273s | **0.203s** | **0.042s** | **6.5×** |
| `subtitles_ru_literal_casei` (`-n`) | `-ni 'Шерлок Холмс'` | 604 | 0.297s | **0.203s** | **0.046s** | **6.5×** |
| `subtitles_ru_literal_word` | `-nw 'Шерлок Холмс'` | 579 | 0.159s | **0.129s** | **0.046s** | **3.5×** |
| `subtitles_ru_alternate` | 5 Cyrillic names | 691 | 0.342s | **0.258s** | **0.043s** | **8.0×** |
| `subtitles_ru_alternate` (`-n`) | 5 Cyrillic names | 691 | 0.370s | **0.265s** | **0.049s** | **7.6×** |
| `subtitles_ru_surrounding_words` | `\w+\s+Холмс\s+\w+` | 278 | 0.169s | **0.147s** | **0.045s** | **3.8×** |
| `subtitles_ru_alternate_casei` | `-ni` 5 Cyrillic names | 735 | 0.985s | **0.222s** | **0.047s** | **21.0×** |
| `subtitles_ru_no_literal` | `\w{5}\s+...` (7×, Unicode) | 41 | 2.215s | **1.013s** | **0.099s** | **22.4×** |

On a single core (`ggrep -j1`), `ggrep` matches or beats `rg 16.0.0` across all 21 English and Russian benchmarks — ~3.5× faster on English literal-free `no_literal` (lazy DFA with shift-DFA hot-state accelerator), ~2.2× on Russian `no_literal` (table DFA), and ~4.4× faster on Cyrillic case-insensitive alternation (`ru_alternate_casei`, fold-aware Teddy).

#### 3. Linux Kernel Tree — `BurntSushi/linux` (79,353 files)

Both tools run across multiple cores here (one file per thread) and are bound by macOS VFS `open()`/`read()`/`close()` syscalls. Without cache, `ggrep` beats `rg 16.0.0` across all 11 benchmarks while matching all 79,353 files (`--files`) and every match count identically.

With opt-in `--cache` (repo-external `mmap` trigram + 4-gram Bloom index `v2` in `UserCacheDir/ggrep/v1`: **cold build `3.88s`**, **index size `146 MB`** / ~12% of ~1.2 GB text, **`Open` `0.54 ms`**, **`Refresh(strict)` `61–79 ms`**), queries containing ≥ 3-byte literals run **4.2×–7.3× faster than `rg 16.0.0`** even in cold-process `RefreshStrict` mode (including full 79,353-file `lstat` staleness verification). Literal-free / <3-byte patterns (`\p{Greek}`, `\wAh`, `\w{5}...`) cannot be trigram-pruned and scan all files transparently.

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep` | `ggrep --cache` | Speedup (uncached / cached) |
|---|---|---:|---:|---:|---:|---:|
| `linux_literal_default` | `PM_RESUME` | 39 | 0.789s | **0.715s** | **0.152s** | 1.10× / **5.2×** |
| `linux_literal` | `-n PM_RESUME` | 39 | 0.789s | **0.712s** | **0.120s** | 1.11× / **6.6×** |
| `linux_literal_casei` | `-ni PM_RESUME` | 536 | 0.796s | **0.711s** | **0.156s** | 1.12× / **5.1×** |
| `linux_re_literal_suffix` | `[A-Z]+_RESUME` | 2,160 | 0.793s | **0.713s** | **0.190s** | 1.11× / **4.2×** |
| `linux_word` | `-nw PM_RESUME` | 9 | 0.793s | **0.709s** | **0.108s** | 1.12× / **7.3×** |
| `linux_unicode_greek` | `\p{Greek}` | 105 | 0.806s | **0.713s** | 0.780s | **1.13×** / 1.03× |
| `linux_unicode_greek_casei` | `-i \p{Greek}` | 245 | 0.804s | **0.713s** | 0.764s | **1.13×** / 1.05× |
| `linux_unicode_word` | `\wAh` (Unicode / ASCII) | 247 / 233 | 0.804s / 0.796s | **0.714s / 0.712s** | 0.775s / 0.788s | **1.13× / 1.12×** |
| `linux_no_literal` | `\w{5}\s+...` (Unicode / ASCII) | 721 / 720 | 0.872s / 0.865s | **0.731s / 0.726s** | 0.805s / 0.792s | **1.19× / 1.19×** |
| `linux_alternates` | 4 PCI literal alternates | 140 | 0.796s | **0.712s** | **0.166s** | 1.12× / **4.8×** |
| `linux_alternates_casei` | `-i` 4 PCI alternates | 241 | 0.801s | **0.713s** | **0.137s** | 1.12× / **5.8×** |

#### 4. `github.com/ironpark/ggrep/regexp` vs Go Stdlib `regexp` (1 MB buffer, 1 core)

| Benchmark | Pattern | Go stdlib `regexp` | `ggrep/regexp` | Speedup |
|---|---|---:|---:|---:|
| `FindIndex_InnerLiteral` | `[A-Za-z]+ Holmes` | 64.7 MB/s | **52,480 MB/s** | **811×** |
| `Match_CaseInsensitiveLiteral` | `(?i)Sherlock Holmes` | 67.5 MB/s | **34,443 MB/s** | **510×** |
| `FindIndex_Alternation` | `PANIC\|FATAL\|ERROR\|CRASH` | 34.3 MB/s | **14,606 MB/s** | **426×** |
| `Match_LiteralFree_LazyDFA` | `[A-Z]{5} [a-z]{4} [A-Za-z]{16}` | 93.7 MB/s | **2,139 MB/s** | **22.8×** |

#### 5. Single-Core SIMD & Lazy DFA Microbenchmarks (1 MB buffer)

| Kernel | Throughput |
|---|---|
| `CountByte` (NEON newline counter) | **120.9 GB/s** |
| `IndexByte` (NEON memchr) | **107.7 GB/s** |
| `PrefilterRegex` (`func [A-Za-z_]+\(`) | **54.2 GB/s** |
| `Memmem` (two-rare-bytes SIMD) | **54.1 GB/s** |
| `MemmemCaseFold` (ASCII `-i` SIMD) | **35.7 GB/s** |
| `Teddy` (3-byte multi-pattern SIMD) | **14.6 GB/s** |
| `LazyDFA` (`\w{5}\s+...`, ASCII / Unicode) | **2.17 GB/s / 2.21 GB/s** (~55× Go `regexp`) |

## License

Licensed under the [MIT License](LICENSE).

