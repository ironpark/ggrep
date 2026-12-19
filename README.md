# ggrep

**ggrep** is a fast, SIMD-accelerated drop-in replacement for [ripgrep](https://github.com/BurntSushi/ripgrep) (`rg`), built with **Go 1.27+ `GOEXPERIMENT=simd`** (`simd` & `simd/archsimd`).

## Highlights

- **Hardware SIMD Search Engine (`internal/simdsearch`)** using Go 1.27's `simd/archsimd`:
  - **ARM64 NEON** (`Uint8x16`, `LookupOrZero` / `TBL`, `ReduceMax` / `UMAXV`, 4× unrolled 64-byte loops)
  - **AMD64 AVX2 / SSE** (`Uint8x32`, `PermuteOrZeroGrouped` / `VPSHUFB`, `ToBits` / `VPMOVMSKB`)
  - **Portable `simd` fallback** for other architectures
  - **Two-rarest-bytes SIMD `Memmem` & `MemmemCaseFold`** (frequency-ranked byte selection, 36–55 GB/s single-core on Apple Silicon)
  - **Slim Teddy SIMD Multi-Pattern Matcher** (1-, 2-, and 3-byte nibble lookup tables for up to 64 patterns in 8 buckets, automatic UTF-8 continuation-byte offset selection for multi-byte scripts like Cyrillic/Greek, direct Unicode case-fold verification, and dense-DFA Aho-Corasick fallback for >64 patterns)
  - **Vectorized `IndexByte` / `IndexByte2` / `IndexByte3` / `LastIndexByte` / `CountByte` / `IndexRange` / `IndexNonASCII` / `ASCIISet`** (~110+ GB/s single-core)
- **AST-Driven Regex Optimizer + Pure-Go Byte-Level Lazy DFA (`internal/matcher`, `internal/dfa`)**:
  - Analyzes regexes via `regexp/syntax`: bypasses Go's `regexp` engine completely for pure literals (ASCII & UTF-8), literal alternations, and Unicode case-folded literals/alternations; automatically extracts prefix literals, required inner literals, alternation prefix sets, ASCII byte classes, or non-ASCII UTF-8 prefilters (`\p{Greek}`).
  - Compiles literal-free regexes (including full Unicode `\w`) into a UTF-8 **Byte-Level Lazy DFA** with compressed byte equivalence classes, DAG deduplication, a class-major transition table whose per-byte dependency chain is a single register-offset load, absorbing-sentinel 4× unrolled transitions, two interleaved scan streams (two line-aligned halves of each 256 KB window advanced in one loop so their load chains overlap; matches still reported in order), and per-worker pooled state caches (~2.1 GB/s single-core, ~55× faster than Go stdlib `regexp`).
  - Supports Rust/ripgrep inline `(?-u)` / `(?u)` flags and Unicode `\w` / `-w` word boundaries.
- **Intra-File Parallel Search (`internal/searcher`)**:
  - Files ≥ 8 MB are split into line-aligned chunks and searched on all cores, then stitched back in order; output (line numbers, byte offsets, headings, colors, `-o`, `-r`, `--vimgrep`, `-c`, `-l`, `-q`) is byte-identical to a sequential search.
  - ripgrep parallelizes **across** files but searches each file on a single thread, so this is where ggrep pulls ahead on large single files. Context (`-A/-B/-C`), `-v`, `--passthru`, `-m`, `-U` and `--json` still search sequentially; `-j N` also caps the cores used per file.
- **Zero-Copy File I/O & Parallel Directory Walker (`internal/walker`, `internal/searcher`)**:
  - Raw Unix `open`/`fstat`/`read`/`mmap`/`close` syscalls with stack-allocated `Stat_t` and per-worker reusable scratch buffers (zero `*os.File` / finalizer allocations per file, zero-copy `mmap` for files ≥ 64 KB)
  - Full `.gitignore`, `.ignore`, `.rgignore`, `.git/info/exclude`, global gitignore, `--glob`/`-g`/`-G`/`--iglob`, `-t`/`-T` built-in file types, and `-u`/`-uu`/`-uuu` unrestricted modes
- **Drop-In `ripgrep` CLI & Output Parity (`internal/cli`, `internal/printer`)**:
  - Supports ripgrep flags, combined short options (`-niF`, `-uu`, `-C3`), TTY-aware auto color/heading/line numbers, `--json` (ripgrep JSON Lines schema), `--vimgrep`, `-A`/`-B`/`-C` context, `-o`, `-r`, `-v`, `-w`, `-x`, `-U`, `-z`, `-c`, `--count-matches`, `-l`, `--files-without-match`, `--files`, `--stats`, `RIPGREP_CONFIG_PATH`, and exact exit codes (`0`/`1`/`2`).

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

# Context, counts, JSON Lines, replacement, debug strategy
ggrep -C 2 -n "Memmem"
ggrep -c "sync.Mutex"
ggrep --json "pattern" file.go
ggrep --debug "func [A-Za-z_]+\("
```

### `ripgrep` Compatibility Notes

`ggrep` aims for drop-in parity with `rg` on everyday search, filtering, and output workflows (verified by 38 automated byte-for-byte parity tests against `rg 16.0.0`). Known non-goals / unsupported flags:

- `-P` / `--pcre2`: accepted for CLI compatibility, but `ggrep` uses its linear-time SIMD + Lazy DFA + Go RE2 engine (PCRE2 lookarounds and backreferences are not supported).
- `-E` / `--encoding`, `--pre`, `--hyperlink-format`, `--generate`: currently accepted as no-ops or not yet implemented.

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
| `subtitles_en_literal` | `Sherlock Holmes` | 830 | 0.135s | 0.150s | **0.042s** | **3.2×** |
| `subtitles_en_literal` (`-n`) | `Sherlock Holmes` | 830 | 0.160s | 0.139s | **0.046s** | **3.5×** |
| `subtitles_en_literal_casei` | `-i 'Sherlock Holmes'` | 871 | 0.232s | 0.202s | **0.042s** | **5.5×** |
| `subtitles_en_literal_casei` (`-n`) | `-ni 'Sherlock Holmes'` | 871 | 0.260s | 0.204s | **0.046s** | **5.7×** |
| `subtitles_en_literal_word` | `-nw 'Sherlock Holmes'` | 830 | 0.162s | 0.139s | **0.045s** | **3.6×** |
| `subtitles_en_alternate` | 5 Sherlock names | 1,094 | 0.233s | 0.215s | **0.042s** | **5.5×** |
| `subtitles_en_alternate` (`-n`) | 5 Sherlock names | 1,094 | 0.259s | 0.211s | **0.047s** | **5.5×** |
| `subtitles_en_alternate_casei` | `-ni` 5 Sherlock names | 1,136 | 0.432s | 0.231s | **0.047s** | **9.2×** |
| `subtitles_en_surrounding_words` | `\w+\s+Holmes\s+\w+` | 483 | 0.174s | 0.142s | **0.047s** | **3.7×** |
| `subtitles_en_no_literal` | `\w{5}\s+...` (7×, Unicode) | 22 | 2.134s | **0.883s** | **0.085s** | **25.1×** |
| `subtitles_en_no_literal` (ASCII) | `(?-u)\w{5}\s+...` (7×) | 22 | 2.024s | **0.862s** | **0.074s** | **27.4×** |

#### 2. OpenSubtitles Russian — `ru.txt` (1.6 GB, UTF-8 Cyrillic)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep -j1` (1 core) | `ggrep` (all cores) | vs `rg` |
|---|---|---:|---:|---:|---:|---:|
| `subtitles_ru_literal` | `Шерлок Холмс` | 583 | 0.112s | 0.129s | **0.038s** | **2.9×** |
| `subtitles_ru_literal` (`-n`) | `Шерлок Холмс` | 583 | 0.139s | 0.132s | **0.044s** | **3.2×** |
| `subtitles_ru_literal_casei` | `-i 'Шерлок Холмс'` | 604 | 0.250s | 0.210s | **0.040s** | **6.3×** |
| `subtitles_ru_literal_casei` (`-n`) | `-ni 'Шерлок Холмс'` | 604 | 0.287s | 0.208s | **0.055s** | **5.2×** |
| `subtitles_ru_literal_word` | `-nw 'Шерлок Холмс'` | 579 | 0.142s | 0.129s | **0.045s** | **3.2×** |
| `subtitles_ru_alternate` | 5 Cyrillic names | 691 | 0.325s | 0.270s | **0.042s** | **7.7×** |
| `subtitles_ru_alternate` (`-n`) | 5 Cyrillic names | 691 | 0.348s | 0.268s | **0.047s** | **7.4×** |
| `subtitles_ru_surrounding_words` | `\w+\s+Холмс\s+\w+` | 278 | 0.149s | 0.142s | **0.045s** | **3.3×** |
| `subtitles_ru_alternate_casei` | `-ni` 5 Cyrillic names | 735 | 0.932s | 1.894s | **0.114s** | **8.2×** |
| `subtitles_ru_no_literal` | `\w{5}\s+...` (7×, Unicode) | 41 | 2.222s | **1.014s** | **0.102s** | **21.8×** |

On a single core `ggrep` is ~2.2–2.4× faster than `rg` on the literal-free `no_literal` cases (lazy DFA), still slower on Cyrillic case-insensitive alternation (`ru_alternate_casei`, ~0.5×, Teddy), and roughly even (~0.9×) on plain literals without `-n`.

#### 3. Linux Kernel Tree — `BurntSushi/linux` (79,353 files)

Both tools run across multiple cores here (one file per thread) and are bound by macOS VFS `open()`/`read()`/`close()` syscalls. By combining `read-first` (skipping `fstat()` on `<128 KB` `DT_REG` files), auto `--no-mmap` on directory search, O(1) compiled `.gitignore` tables, per-worker non-atomic stats, and `openat()` on Linux, `ggrep` beats `rg 16.0.0` across all 11 benchmarks while matching all 79,353 files (`--files`) and every match count identically.

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep` | Speedup |
|---|---|---:|---:|---:|---:|
| `linux_literal_default` | `PM_RESUME` | 39 | 0.819s | **0.721s** | **1.14×** |
| `linux_literal` | `-n PM_RESUME` | 39 | 0.812s | **0.731s** | **1.11×** |
| `linux_literal_casei` | `-ni PM_RESUME` | 536 | 0.823s | **0.725s** | **1.14×** |
| `linux_re_literal_suffix` | `[A-Z]+_RESUME` | 2,160 | 0.818s | **0.741s** | **1.10×** |
| `linux_word` | `-nw PM_RESUME` | 9 | 0.816s | **0.717s** | **1.14×** |
| `linux_unicode_greek` | `\p{Greek}` | 105 | 0.825s | **0.727s** | **1.13×** |
| `linux_unicode_greek_casei` | `-i \p{Greek}` | 245 | 0.829s | **0.719s** | **1.15×** |
| `linux_unicode_word` | `\wAh` (Unicode / ASCII) | 247 / 233 | 0.813s / 0.807s | **0.715s / 0.725s** | **1.14× / 1.11×** |
| `linux_no_literal` | `\w{5}\s+...` (Unicode / ASCII) | 721 / 720 | 0.894s / 0.881s | **0.746s / 0.746s** | **1.20× / 1.18×** |
| `linux_alternates` | 4 PCI literal alternates | 140 | 0.815s | **0.736s** | **1.11×** |
| `linux_alternates_casei` | `-i` 4 PCI alternates | 241 | 0.827s | **0.727s** | **1.14×** |

#### 4. Single-Core SIMD & Lazy DFA Microbenchmarks (1 MB buffer)

| Kernel | Throughput |
|---|---|
| `CountByte` (NEON newline counter) | **116.0 GB/s** |
| `IndexByte` (NEON memchr) | **109.5 GB/s** |
| `PrefilterRegex` (`func [A-Za-z_]+\(`) | **55.8 GB/s** |
| `Memmem` (two-rare-bytes SIMD) | **54.5 GB/s** |
| `MemmemCaseFold` (ASCII `-i` SIMD) | **36.0 GB/s** |
| `Teddy` (3-byte multi-pattern SIMD) | **14.8 GB/s** |
| `LazyDFA` (`\w{5}\s+...`, ASCII / Unicode) | **2.14 GB/s / 2.18 GB/s** (~55× Go `regexp`) |

## License

Licensed under the [MIT License](LICENSE).

