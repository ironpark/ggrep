# ggrep Architecture & Implementation Details

This document describes the internal architecture, SIMD search kernels, regex compilation pipeline, parallel execution model, and file I/O optimizations behind `ggrep`.

## 1. Hardware SIMD Search Engine (`internal/simdsearch`)

`ggrep` leverages Go 1.27's experimental `simd` and `simd/archsimd` packages when compiled with `GOEXPERIMENT=simd`, while automatically falling back to pure-Go implementations (`//go:build !goexperiment.simd`) when built without it.

### Platform Backends
- **ARM64 NEON (`simd_arm64.go`)**: Uses `Uint8x16`, `LookupOrZero` (`TBL`), `ReduceMax` (`UMAXV`), and 4× unrolled 64-byte loops.
- **AMD64 AVX2 / SSE (`simd_amd64.go`)**: Uses `Uint8x32`, `PermuteOrZeroGrouped` (`VPSHUFB`), and `ToBits` (`VPMOVMSKB`).
- **Portable SIMD (`simd_generic.go`)**: Uses the portable `simd` package for other architectures compiled with `GOEXPERIMENT=simd`.
- **Pure-Go Fallback (`simd_nosimd.go`)**: Standard Go / `bytes` implementations used automatically when `GOEXPERIMENT=simd` is not set.

### Core Kernels
- **Vectorized Byte Primitives**: `IndexByte`, `IndexByte2`, `IndexByte3`, `LastIndexByte`, `CountByte`, `IndexRange`, `IndexNonASCII`, and `ASCIISet` (~110+ GB/s single-core on Apple Silicon).
- **Two-Rarest-Bytes SIMD `Memmem` & `MemmemCaseFold`**: Ranks needle bytes by English/source-code frequency to pick the two rarest anchor bytes for vectorized candidate scanning (36–55 GB/s single-core on Apple Silicon).
- **Slim Teddy SIMD Multi-Pattern Matcher**:
  - 1-, 2-, and 3-byte nibble lookup tables supporting up to 64 patterns across 8 buckets.
  - Automatic UTF-8 continuation-byte offset selection (`pickTeddyOffsets`) to avoid high false-positive rates on multi-byte scripts such as Cyrillic or Greek (whose leading bytes are heavily clustered at `0xD0`/`0xD1`).
  - Fold-aware Unicode case-insensitive Teddy (`NewTeddyUnicodeFold`): instead of expanding case combinations, every same-length case variant of a rune is ORed into the nibble tables at its byte position, so lanes can sit on rare continuation bytes anywhere in the pattern (Cyrillic continuation bytes are ranked by letter frequency). Candidates are verified by comparing packed UTF-8 encodings. Variants of a different UTF-8 length (e.g. `о`/U+1C82, `s`/`ſ`, `k`/Kelvin sign) go to a reserved escape bucket whose lane 0 matches only their lead bytes, so the same SIMD scan flags them for full fold-aware matching at no extra cost per byte.
  - Automatic dense-DFA **Aho-Corasick** fallback when matching more than 64 patterns.

## 2. AST-Driven Regex Optimizer & Byte-Level Lazy DFA (`internal/matcher`, `internal/dfa`)

### AST Analysis & Strategy Selection (`internal/matcher`)
Every pattern is parsed via `regexp/syntax` and lowered to the fastest matching strategy:
- **Direct SIMD Bypass**: Pure literals (ASCII & UTF-8), literal alternations (including finite expansion of `regexp/syntax`-factored alternations), and Unicode case-folded literals/alternations bypass Go's `regexp` engine completely (`simd-memmem`, `simd-teddy`, `aho-corasick`).
- **SIMD Prefilters**: Extracts prefix literals, required inner literals, alternation prefix sets, ASCII byte classes (`simd-asciiset`), or non-ASCII UTF-8 prefilters (e.g., `\p{Greek}` -> `simd-nonascii`) to narrow candidates before running full verification.
- **ripgrep Semantics**: Supports Rust/ripgrep inline `(?-u)` / `(?u)` Unicode flags and Unicode `\w` / `-w` word boundaries.
- Use `ggrep --debug <pattern>` to inspect the selected strategy and prefilter for any pattern.

### Byte-Level Lazy DFA (`internal/dfa`)
For literal-free regexes (including full Unicode `\w`), `ggrep` compiles the pattern into a pure-Go UTF-8 **Byte-Level Lazy DFA**:
- **Compressed Byte Equivalence Classes**: Reduces alphabet width before table construction.
- **DAG Deduplication & Class-Major Transition Table**: Layouts transitions so each per-byte step has a single register-offset load on the critical dependency chain.
- **Absorbing-Sentinel 4× Unrolled Loop**: Avoids per-byte branch checks during hot scanning.
- **Two Interleaved Scan Streams**: Advances two line-aligned halves of each 256 KB window in a single loop so their dependent load chains overlap out-of-order, while still reporting matches in strict file order.
- **Shift-DFA Hot-State Accelerator** (`shift.go`): On inputs of 1 MB or more, a 64 KB sample is profiled and, if the 14 most visited states cover at least 99% of it, they are packed into one `uint64` row per input byte (4-bit slot fields, after Per Vognsen's shift-based DFA), so each byte costs `s = (rows[b] >> s) & 0x3C`: a shift and an AND instead of a dependent load. Three line-aligned streams run in lock step; transitions to any other state go to an absorbing escape slot and are handled by the table DFA until the stream is hot again. The accelerator is skipped when coverage is low (e.g. Unicode `\w` over Cyrillic text) and dropped if escapes exceed 1 per 64 bytes. Only classes present in the sample get precomputed transitions; the rest escape. English `no_literal`: ~2.1 → ~3.2 GB/s single-core.
- **Per-Worker Pooled State Caches**: Eliminates contention across goroutines (~2.1 GB/s single-core table scan, ~55× faster than Go stdlib `regexp`).

## 3. Intra-File Parallel Search (`internal/searcher`)

While `ripgrep` parallelizes **across** files (one thread per file), it searches any individual file on a single thread. `ggrep` additionally parallelizes **within** large files:
- Files **≥ 8 MB** are split into line-aligned chunks and searched concurrently across cores, then stitched back in strict order.
- Output (line numbers, byte offsets, headings, colors, `-o`, `-r`, `--vimgrep`, `-c`, `-l`, `-q`) is byte-identical to a sequential scan.
- Stateful or cross-line modes (`-A`/`-B`/`-C` context, `-v`, `--passthru`, `-m`, `-U`, and `--json`) run sequentially.
- `-j N` caps both directory worker concurrency and per-file chunk concurrency.

## 4. Zero-Copy File I/O & Parallel Directory Walker (`internal/walker`, `internal/searcher`, `internal/ignore`, `internal/types`)

### Syscall & Buffer Optimizations
- **Raw Unix File I/O**: Uses direct `open`/`fstat`/`read`/`mmap`/`close` syscalls with stack-allocated `Stat_t` and per-worker reusable scratch buffers, avoiding per-file `*os.File` and finalizer allocations.
- **Adaptive `mmap` vs `read-first`**:
  - Single large files auto-enable zero-copy `mmap` (≥ 64 KB).
  - Multi-file directory searches auto-disable `mmap` (matching `rg`) and use a **`read-first`** path that skips `fstat()` for `< 128 KB` `DT_REG` files.
- **Contention-Free Stats**: Per-worker non-atomic counters aggregated at completion instead of shared atomic increments.
- **OS-Specific Directory Traversal**: Raw `SYS_OPENAT` + `Getdents` on Linux; `os.Open` + `ReadDir(-1)` on macOS (avoiding Go's emulated `Getdirentries` overhead).

### Ignore Rules, Globs & Types
- **O(1) Compiled `.gitignore` Scopes**: Hierarchical scopes supporting `.gitignore`, `.ignore`, `.rgignore`, `.git/info/exclude`, global gitignore, and hidden-file whitelists (e.g., `!.gitignore`).
- **Filtering**: `--glob`/`-g`/`-G`/`--iglob`, ripgrep's built-in `-t`/`-T` file type registry, binary detection, and `-u`/`-uu`/`-uuu` unrestricted levels.
- **`io/fs.FS` Support**: All traversal, ignore, glob, and type-filtering logic also operates over arbitrary `io/fs.FS` trees (`embed.FS`, `fstest.MapFS`, `zip.Reader`, `os.DirFS`).

## 5. CLI, Output Formatting & Verification (`internal/cli`, `internal/printer`)

- **CLI & Output**: Supports combined short flags (`-niF`, `-uu`, `-C3`), TTY-aware auto color/heading/line numbers, `--json` (ripgrep JSON Lines schema), `--vimgrep`, `-A`/`-B`/`-C`, `-o`, `-r`, `-v`, `-w`, `-x`, `-U`, `-z`, `-c`, `--count-matches`, `-l`, `--files-without-match`, `--files`, `--stats`, `RIPGREP_CONFIG_PATH`, and exit codes `0`/`1`/`2`.
- **Verification**: Validated with 38 automated byte-for-byte parity tests against `rg 16.0.0`, property-based & differential tests via `homun` (`internal/*/*_homun_test.go`), and the official `BurntSushi/ripgrep` benchsuite.
