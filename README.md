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
  - Compiles literal-free regexes (including full Unicode `\w`) into a UTF-8 **Byte-Level Lazy DFA** with compressed byte equivalence classes, DAG deduplication, absorbing-sentinel 4× unrolled branchless transitions (~690 MB/s single-core, ~19× faster than Go stdlib `regexp`), and per-worker pooled state caches.
  - Supports Rust/ripgrep inline `(?-u)` / `(?u)` flags and Unicode `\w` / `-w` word boundaries.
- **Zero-Copy File I/O & Parallel Directory Walker (`internal/walker`, `internal/searcher`)**:
  - Raw Unix `open`/`fstat`/`read`/`mmap`/`close` syscalls with stack-allocated `Stat_t` and per-worker reusable scratch buffers (zero `*os.File` / finalizer allocations per file, zero-copy `mmap` for files ≥ 64 KB)
  - Full `.gitignore`, `.ignore`, `.rgignore`, `.git/info/exclude`, global gitignore, `--glob`/`-g`/`-G`/`--iglob`, `-t`/`-T` built-in file types, and `-u`/`-uu`/`-uuu` unrestricted modes
- **Drop-In `ripgrep` CLI & Output Parity (`internal/cli`, `internal/printer`)**:
  - Supports ripgrep flags, combined short options (`-niF`, `-uu`, `-C3`), TTY-aware auto color/heading/line numbers, `--json` (ripgrep JSON Lines schema), `--vimgrep`, `-A`/`-B`/`-C` context, `-o`, `-r`, `-v`, `-w`, `-x`, `-U`, `-z`, `-c`, `--count-matches`, `-l`, `--files-without-match`, `--files`, `--stats`, `RIPGREP_CONFIG_PATH`, and exact exit codes (`0`/`1`/`2`).

## Requirements

- **Go 1.27+** with `GOEXPERIMENT=simd`

## Build & Install

```bash
make build
# or directly:
GOEXPERIMENT=simd go build -ldflags="-s -w" -o ggrep ./cmd/ggrep
```

Install into `$GOPATH/bin`:

```bash
make install
```

## Usage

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

#### 1. OpenSubtitles English — `en.sample.txt` (1.5 GB, 55,000,000 lines)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep` | Speedup |
|---|---|---:|---:|---:|---:|
| `subtitles_en_literal` | `Sherlock Holmes` | 830 | 0.133s | **0.110s** | **1.21×** |
| `subtitles_en_literal` (`-n`) | `Sherlock Holmes` | 830 | 0.161s | **0.132s** | **1.22×** |
| `subtitles_en_literal_casei` | `-i 'Sherlock Holmes'` | 871 | 0.233s | **0.178s** | **1.31×** |
| `subtitles_en_literal_casei` (`-n`) | `-ni 'Sherlock Holmes'` | 871 | 0.261s | **0.191s** | **1.37×** |
| `subtitles_en_literal_word` | `-nw 'Sherlock Holmes'` | 830 | 0.161s | **0.133s** | **1.21×** |
| `subtitles_en_alternate` | 5 Sherlock names | 1,094 | 0.232s | **0.207s** | **1.12×** |
| `subtitles_en_alternate` (`-n`) | 5 Sherlock names | 1,094 | 0.259s | **0.228s** | **1.14×** |
| `subtitles_en_alternate_casei` | `-ni` 5 Sherlock names | 1,136 | 0.433s | **0.292s** | **1.48×** |
| `subtitles_en_surrounding_words` | `\w+\s+Holmes\s+\w+` | 483 | 0.168s | **0.140s** | **1.20×** |
| `subtitles_en_no_literal` | `\w{5}\s+...` (7×, Unicode) | 22 | **2.084s** | 2.510s | 0.83× |
| `subtitles_en_no_literal` (ASCII) | `(?-u)\w{5}\s+...` (7×) | 22 | **2.021s** | 2.488s | 0.81× |

#### 2. OpenSubtitles Russian — `ru.txt` (1.6 GB, UTF-8 Cyrillic)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep` | Speedup |
|---|---|---:|---:|---:|---:|
| `subtitles_ru_literal` | `Шерлок Холмс` | 583 | 0.113s | **0.108s** | **1.05×** |
| `subtitles_ru_literal` (`-n`) | `Шерлок Холмс` | 583 | 0.143s | **0.132s** | **1.08×** |
| `subtitles_ru_literal_casei` | `-i 'Шерлок Холмс'` | 604 | 0.257s | **0.186s** | **1.38×** |
| `subtitles_ru_literal_casei` (`-n`) | `-ni 'Шерлок Холмс'` | 604 | 0.285s | **0.205s** | **1.39×** |
| `subtitles_ru_literal_word` | `-nw 'Шерлок Холмс'` | 579 | 0.144s | **0.129s** | **1.12×** |
| `subtitles_ru_alternate` | 5 Cyrillic names | 691 | 0.327s | **0.244s** | **1.34×** |
| `subtitles_ru_alternate` (`-n`) | 5 Cyrillic names | 691 | 0.354s | **0.267s** | **1.33×** |
| `subtitles_ru_surrounding_words` | `\w+\s+Холмс\s+\w+` | 278 | 0.156s | **0.143s** | **1.09×** |
| `subtitles_ru_alternate_casei` | `-ni` 5 Cyrillic names | 735 | **0.974s** | 1.819s | 0.54× |
| `subtitles_ru_no_literal` | `\w{5}\s+...` (7×, Unicode) | 41 | **2.191s** | 2.639s | 0.83× |

#### 3. Linux Kernel Tree — `BurntSushi/linux` (79,435 files)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep` | Ratio |
|---|---|---:|---:|---:|---:|
| `linux_literal_default` | `PM_RESUME` | 39 | 0.818s | 0.840s | 0.97× |
| `linux_literal` | `-n PM_RESUME` | 39 | 0.816s | 0.852s | 0.96× |
| `linux_literal_casei` | `-ni PM_RESUME` | 536 | 0.845s | 0.882s | 0.96× |
| `linux_re_literal_suffix` | `[A-Z]+_RESUME` | 2,160 | 0.843s | 0.865s | 0.97× |
| `linux_word` | `-nw PM_RESUME` | 9 | 0.842s | 0.875s | 0.96× |
| `linux_unicode_greek` | `\p{Greek}` | 105 | 0.841s | 0.877s | 0.96× |
| `linux_unicode_greek_casei` | `-i \p{Greek}` | 245 | 0.846s | 0.872s | 0.97× |
| `linux_unicode_word` | `\wAh` (Unicode / ASCII) | 247 / 233 | 0.831s / 0.831s | 0.861s / 0.844s | 0.97× / 0.98× |
| `linux_alternates` | 4 PCI literal alternates | 140 | 0.817s | 0.848s | 0.96× |
| `linux_alternates_casei` | `-i` 4 PCI alternates | 241 | 0.848s | **0.848s** | **1.00×** |
| `linux_no_literal` | `\w{5}\s+...` (Unicode / ASCII) | 721 / 720 | 0.904s / 0.880s | **1.015s / 0.960s** | **0.89× / 0.92×** |

#### 4. Single-Core SIMD & Lazy DFA Microbenchmarks (1 MB buffer)

| Kernel | Throughput |
|---|---|
| `CountByte` (NEON newline counter) | **116.0 GB/s** |
| `IndexByte` (NEON memchr) | **109.5 GB/s** |
| `PrefilterRegex` (`func [A-Za-z_]+\(`) | **55.8 GB/s** |
| `Memmem` (two-rare-bytes SIMD) | **54.5 GB/s** |
| `MemmemCaseFold` (ASCII `-i` SIMD) | **36.0 GB/s** |
| `Teddy` (3-byte multi-pattern SIMD) | **14.8 GB/s** |
| `LazyDFA` (`\w{5}\s+...`, ASCII / Unicode) | **691 MB/s / 689 MB/s** (~19× Go `regexp`) |

## License

Licensed under the [MIT License](LICENSE).

