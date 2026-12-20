# ggrep Architecture & Implementation Details

This document describes the internal architecture, SIMD search kernels, regex compilation pipeline, parallel execution model, and file I/O optimizations behind `ggrep`.

## 1. Hardware SIMD search (`internal/simdsearch`)

The [optimization guide](optimizations.md) shows how to inspect a query with `--debug`. The [kernel design](simd-design.md) follows the byte comparisons, mask operations and fallback paths.

Go 1.27 builds with `GOEXPERIMENT=simd` select ARM64 NEON, AMD64 runtime dispatch or the portable backend. Building with `GOEXPERIMENT=nosimd` selects the fallback implementation. The [backend table](simd-design.md#backends) explains which operations delegate to the standard library.

- [Byte scans](simd-design.md#byte-scans) locate line boundaries, count terminators, detect NULs and filter byte classes.
- [Memmem](simd-design.md#two-anchor-substring-search) tests two offsets of a literal across multiple candidate starts, then verifies each surviving start.
- [Slim Teddy](simd-design.md#slim-teddy) tests up to three offsets against bucket masks for up to 64 literals. The Unicode variant handles folds that change UTF-8 width through a dedicated escape bucket. Larger eligible fixed-string sets use Aho–Corasick.

## 2. Regex optimization and the byte-level lazy DFA (`internal/matcher`, `internal/dfa`)

### Strategy selection

The [matcher](../internal/matcher/matcher.go) can compile fixed strings directly. For regexes it normalizes case, Unicode and boundary options, then analyzes the syntax tree. Pure literal plans can handle matching directly. Required substrings and selective byte classes can instead narrow the lines sent to a verifier.

![For cache followed by digits, the literal prefilter selects cacheX and cache42. Only cache42 matches the regex.](assets/simd-prefilter.svg)

See the [strategy examples](optimizations.md#strategy-selection) for the corresponding debug labels.

### Lazy DFA

Without a selective prefilter, eligible expressions can use a [lazy DFA](simd-design.md#lazy-dfa). The byte NFA compiler shares repeated instructions and groups equivalent bytes. Each scan borrows a transition cache. A class-major table and interleaved scans overlap independent loads while preserving line order.

The [shift DFA](simd-design.md#shift-dfa) profiles the input and packs frequently visited transitions into 64-bit rows. It switches back to the table when escapes become expensive. Unsupported expressions and excessive cache flushes can fall back to Go regex evaluation.

### Pure-Go PCRE Backreference & Lookaround VM (`internal/backref`)
Patterns that use PCRE constructs outside RE2 — numbered/named backreferences (`\1`–`\9`, `\k<name>`, `(?P=name)`), positive/negative lookahead (`(?=...)`, `(?!...)`), lookbehind (`(?<=...)`, `(?<!...)`), and atomic groups (`(?>...)`) — are compiled by a zero-dependency pure-Go bytecode VM:
- **Collision-Free Sentinel Rewriting**: PCRE constructs are rewritten to dynamically chosen Plane-16 Private Use Area sentinel runes (guaranteeing zero collision with any literal rune in the pattern), parsed via `regexp/syntax`, and lowered to a compact VM program with per-pattern capture slot remapping.
- **Fixed-width lookbehind** — When `fixedUTF8ByteLen` proves the byte width, the [VM](../internal/backref/backref.go) computes `pos - fixedLen` in constant time and verifies the subexpression there. Variable-width lookbehinds can require trying earlier UTF-8 boundaries.
- **SIMD Prefiltering & Trigram Index Compatibility**: `WildcardAST()` replaces PCRE sentinels with wildcards so `internal/matcher` extracts SIMD prefilter literals (`Memmem`/`Teddy`) and `internal/index` extracts trigram queries automatically before running the VM only on candidate lines.
- **Shared ReDoS Step Budget**: Each `Match`/`Find` call enforces a single shared step budget (`500,000 + 32 × len(input)`) across all starting positions to prevent catastrophic backtracking stalls.

## 3. Intra-file parallel search (`internal/searcher`)

The [parallel searcher](optimizations.md#parallel-search) can split eligible buffers of at least 8 MiB at line boundaries. Workers claim chunks dynamically. When line numbers are needed, a parallel terminator count and prefix sum assign each chunk its first line. Ordered output buffers preserve file order even if workers finish out of order.

Multiline search, a positive match limit, stop-on-nonmatch and JSON output keep a buffer sequential. Standard and vimgrep output also require independent lines without inversion, context or passthrough. Use `-j1` to compare with sequential execution.

## 4. Zero-Copy File I/O & Parallel Directory Walker (`internal/walker`, `internal/searcher`, `internal/ignore`, `internal/types`)

### Syscall & Buffer Optimizations
- **Raw Unix File I/O**: Uses direct `open`/`fstat`/`read`/`mmap`/`close` syscalls with stack-allocated `Stat_t` and per-worker reusable scratch buffers, avoiding per-file `*os.File` and finalizer allocations.
- **Adaptive `mmap` vs `read-first`**:
  - The CLI enables mapping for a single explicit regular file. Eligible files of at least 64 KiB can use a read-only mapping.
  - Directory searches default to reads. The Unix walker can [read known regular files](optimizations.md#file-access) into a reusable 128 KiB buffer before asking for metadata.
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
