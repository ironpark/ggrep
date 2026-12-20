# ggrep Architecture & Implementation Details

This document describes the internal architecture, SIMD search kernels, regex compilation pipeline, parallel execution model, and file I/O optimizations behind `ggrep`.

## 1. Hardware SIMD Search Engine (`internal/simdsearch`)

`ggrep` leverages Go 1.27's experimental `simd` and `simd/archsimd` packages when compiled with `GOEXPERIMENT=simd`, while automatically falling back to pure-Go implementations (`//go:build !goexperiment.simd`) when built without it.

### Platform Backends
- **ARM64 NEON (`simd_arm64.go`)**: Uses `Uint8x16`, `LookupOrZero` (`TBL`), `ReduceMax` (`UMAXV`), and 4× unrolled 64-byte loops.
- **AMD64 AVX-512 / AVX2 / SSE (`simd_amd64.go`)**: Runtime-dispatched AVX-512 ZMM (`Uint8x64`, 128-byte unrolled `IndexByte`/`CountByte`/`Memmem`/`Teddy`) with automatic fallback to AVX2 (`Uint8x32`, `VPSHUFB`, `VPMOVMSKB`) and SSE2.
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
- Use `gg --debug <pattern>` to inspect the selected strategy and prefilter for any pattern.

### Byte-Level Lazy DFA (`internal/dfa`)
For literal-free regexes (including full Unicode `\w`), `ggrep` compiles the pattern into a pure-Go UTF-8 **Byte-Level Lazy DFA**:
- **Compressed Byte Equivalence Classes**: Reduces alphabet width before table construction.
- **DAG Deduplication & Class-Major Transition Table**: Layouts transitions so each per-byte step has a single register-offset load on the critical dependency chain.
- **Absorbing-Sentinel 4× Unrolled Loop**: Avoids per-byte branch checks during hot scanning.
- **Two Interleaved Scan Streams**: Advances two line-aligned halves of each 256 KB window in a single loop so their dependent load chains overlap out-of-order, while still reporting matches in strict file order.
- **Shift-DFA Hot-State Accelerator** (`shift.go`): On inputs of 1 MB or more, a 64 KB sample is profiled and, if the 14 most visited states cover at least 99% of it, they are packed into one `uint64` row per input byte (4-bit slot fields, after Per Vognsen's shift-based DFA), so each byte costs `s = (rows[b] >> s) & 0x3C`: a shift and an AND instead of a dependent load. Three line-aligned streams run in lock step; transitions to any other state go to an absorbing escape slot and are handled by the table DFA until the stream is hot again. The accelerator is skipped when coverage is low (e.g. Unicode `\w` over Cyrillic text) and dropped if escapes exceed 1 per 64 bytes. Only classes present in the sample get precomputed transitions; the rest escape. English `no_literal`: ~2.1 → ~3.2 GB/s single-core.
- **Per-Worker Pooled State Caches**: Eliminates contention across goroutines (~2.1 GB/s single-core table scan, ~55× faster than Go stdlib `regexp`).

### Pure-Go PCRE Backreference & Lookaround VM (`internal/backref`)
Patterns that use PCRE constructs outside RE2 — numbered/named backreferences (`\1`–`\9`, `\k<name>`, `(?P=name)`), positive/negative lookahead (`(?=...)`, `(?!...)`), lookbehind (`(?<=...)`, `(?<!...)`), and atomic groups (`(?>...)`) — are compiled by a zero-dependency pure-Go bytecode VM:
- **Collision-Free Sentinel Rewriting**: PCRE constructs are rewritten to dynamically chosen Plane-16 Private Use Area sentinel runes (guaranteeing zero collision with any literal rune in the pattern), parsed via `regexp/syntax`, and lowered to a compact VM program with per-pattern capture slot remapping.
- **O(1) Fixed-Byte-Length Lookbehind**: At compile time, `fixedUTF8ByteLen` computes the exact UTF-8 byte length of lookbehind sub-expressions (accounting for `SimpleFold` multi-length variants like `k`/`K` and `s`/`ſ`), letting `(?<=...)`/`(?<!...)` verify at `pos - fixedLen` in O(1) instead of scanning backward from `0..pos`.
- **SIMD Prefiltering & Trigram Index Compatibility**: `WildcardAST()` replaces PCRE sentinels with wildcards so `internal/matcher` extracts SIMD prefilter literals (`Memmem`/`Teddy`) and `internal/index` extracts trigram queries automatically before running the VM only on candidate lines.
- **Shared ReDoS Step Budget**: Each `Match`/`Find` call enforces a single shared step budget (`500,000 + 32 × len(input)`) across all starting positions to prevent catastrophic backtracking stalls.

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
- **Zero-Alloc Character Encoding Transcoding (`internal/searcher/encoding.go`)**: Supports `-E`/`--encoding` (`auto` with automatic UTF-16LE/BE BOM detection, `none`, `utf-8`, `utf-16`, `utf-16le`, `utf-16be`, `latin1`/`iso-8859-1`, and `windows-1252`/`cp1252`). On plain UTF-8 inputs under `auto`, the check inspects 2 bytes with zero allocations.

## 5. Persistent index v3 (`internal/index`)

Eligible directory searches use the cache by default. The CLI selects an index by root and traversal scope. See the [cache guide](cache.md) for scope sharing, bypass rules and configuration.

![Content queries check files and run the matcher on candidates. Tree queries validate directories before using cached paths.](assets/cache-overview.svg)

- **Build.** The [builder](trigram-index-design.md#building-the-index) deduplicates folded trigrams per file and sorts pairs across 64 shards. The index stores paths, metadata, postings and optional four-byte Bloom filters.
- **Search.** The [query compiler](trigram-index-design.md#compiling-a-regex) derives necessary conditions from a regex or fixed strings. Sparse postings use delta varints. For dense postings a bit lookup costs constant time per candidate, so intersecting `K` candidates takes `O(K)` time.
- **Refresh.** Strict content searches check ignore inputs and metadata before resolving candidates. Cached tree walks validate directories and ignore inputs, falling back to a live walk when necessary. In manual mode the application reports edits or requests a refresh.
- **Publication.** [Reference-counted snapshots](trigram-index-design.md#refresh-and-snapshots) let active readers retain an older mapping while new queries use an updated overlay or rebuilt index.

## 6. CLI, Multi-Call Modes, Output Formatting & Verification (`internal/cli`, `internal/printer`)

- **`ripgrep` CLI & Output**: Supports all 42 short and 108 long `rg 16.0.0` flags, combined short flags (`-niF`, `-uu`, `-C3`), TTY-aware auto color/heading/line numbers, OSC 8 hyperlinks (`--hyperlink-format`), `--json` (ripgrep JSON Lines schema), `--vimgrep`, `-A`/`-B`/`-C`, `-o`, `-r`, `-v`, `-w`, `-x`, `-U`, `-z`, `--pre`/`--pre-glob`, `-c`, `--count-matches`, `-l`, `--files-without-match`, `--files`, `--stats`, `--generate`, `RIPGREP_CONFIG_PATH`, and exit codes `0`/`1`/`2`.
- **Multi-Call Compatibility Modes (`mode_grep.go`, `mode_find.go`, `mode_fd.go`)**:
  - Dispatch via leading `--grep` / `--find` / `--fd` flags or `argv[0]` symlinks (`grep`, `egrep`, `fgrep`, `find`, `fd`).
  - `gg --grep`: POSIX/GNU grep flag semantics (BRE→ERE translation, stdin default, `-r` without `.gitignore`, `--include`/`--exclude`/`--exclude-dir`) backed by the SIMD/DFA/backref search engine.
  - `gg --find`: POSIX/GNU expression parser (`-name`, `-regex`, `-type`, `-size`, `-mtime`/`-atime`/`-ctime`/`-daystart`, `-perm`, `-user`/`-group`/`-uid`/`-gid`, `-inum`/`-links`/`-samefile`, `-prune`, `-printf`, `-ls`, `-exec`/`-execdir`, `-delete`) with a **multi-worker parallel directory walker** and **zero-stat `d_type` fast path** (lazily calling `Lstat` only when predicates need metadata beyond name/path/type).
  - `gg --fd`: Modern `fd` UX (smart-case regex, `.gitignore` + hidden skipping, `-e`, `-t`, `-d`, `-S`, `--changed-within`/`--changed-before`, `--and`, `-x`/`-X` placeholders).
- **Verification**: Validated with 38 automated byte-for-byte parity tests against `rg 16.0.0`, property-based & differential tests via `homun` (including against system `grep`/`find` and Go stdlib `regexp`), and the official `BurntSushi/ripgrep` benchsuite.
