# File-Based `mmap` Incremental Trigram Index & Go `Index` API Design (v2)

> **Status**: Implemented (`internal/index`, `ggrep.OpenIndex` / `Index`, CLI `--cache`) — design revised after multi-agent engineering review by `fable` & `astra`, incorporating empirical measurements on `BurntSushi/linux`

## 1. Motivation & Empirical Baseline

AI coding agents and interactive code-exploration tools issue dozens of consecutive searches against the same repository within seconds, editing only a handful of files between queries.

Measured on `ggrep`'s Linux kernel corpus (`BurntSushi/linux`, 79,353 files, ~1.2 GB text, Apple M5 Ultra, macOS APFS, warm page cache):

| Measurement | Observed | Implication |
|---|---:|---|
| Full uncached `ggrep` search | ~720 ms | ~84 ms walk + ~620 ms VFS `open/read/close` + <15 ms SIMD match |
| `lstat` all 79,353 files | **41 ms** (4 threads), 69–75 ms (8–16 threads) | macOS VFS lock contention makes ~4 stat workers optimal; sets the floor for `RefreshStrict` |
| `lstat` all 5,128 dirs | **2–5 ms** | Fast enough to detect creates/deletes/renames cheaply |
| `git status` on same tree | 370–430 ms | Too slow to use as a per-query dirty detector |
| Index size (ASCII fold + delta-varint) | **124.8 MB** (247,249 unique trigrams, 114.8M postings) | ~10–15% of source text |
| Single-thread trigram extraction | 3.2 s (413 MB/s) | Parallel build across cores completes in < 0.5 s |
| Files > 2 MiB | 40 files (**290 MB** = 22% of text), max 7.4k unique trigrams | A 2 MiB size cap forces ~20 ms/query floor; rely on trigram-count cap instead |
| Files > 30,000 unique trigrams | 0 files (max 22,507) | High-entropy / minified guard works without hurting normal huge C files |
| Stop trigrams (`DocFreq > 50%`) | 277 trigrams, 12% of postings (~14 MB varint → **2.7 MB** bitset) | Hybrid bitset encoding makes stop-trigram omission unnecessary |

### Realistic Latency Targets (By Mode)

| Mode | Expected Latency (Linux 79k files) | Expected Latency (1k–5k files) | Freshness Guarantee |
|---|---:|---:|---|
| **`RefreshStrict`** (default) | ~45–70 ms (~10× faster than uncached) | ~3–15 ms | Checks filesystem metadata before every search (see Section 6 for racy-clean rules) |
| **`RefreshManual`** (+ `Invalidate`) | **~2–10 ms** (candidate-bound) | **< 1–3 ms** | Zero stale results when all writers call `Invalidate` (or after `Refresh`) |

> **Selectivity note**: File-level 3-gram intersection does not enforce adjacency; on `PM_RESUME`, 2,936 of 79,353 Linux files contain all 7 trigrams somewhere in the file (13 actual matches). Phase 1 still delivers large wins on typical queries and ~10× on Strict; Phase 2 explores block-level IDs / 4-grams for even tighter pruning on large files.

---

## 2. Core Design Invariants

1. **Zero False Negatives (Correctness Over Speed)**: The index is strictly a **candidate file prefilter**. Every candidate file is verified on disk by `ggrep`'s exact SIMD / Lazy DFA / regex matcher. Results are guaranteed **multiset-equal** to an uncached search (parallel search order and elapsed stats summaries are inherently non-deterministic).
2. **Zero-Parse `mmap` Open**: Opening an index validates only the fixed 320-byte header (`HeaderCRC32C`), leaving section pages demand-faulted by the OS (`O(1)` open on Unix).
3. **Never Pollute the Repository**: Indexes live under `os.UserCacheDir()/ggrep/v1/<sha256(absRoot + scope)>.idx` (directory mode `0700`, file mode `0600`), unless overridden via `WithIndexPath`.
4. **Memory-Safe Concurrent Lifetime**: An immutable snapshot (`mapping + overlay`) is pinned via refcount behind an `atomic.Pointer`. `Close()` and `Compact()` never `munmap` memory while any search holds a pin, and never return string slices aliasing `mmap` pages.
5. **Raw-Byte Extraction**: Trigrams are extracted over raw contiguous file bytes (never split per line), preserving correctness for `-U` (multiline), `--crlf`, and `--null-data`.
6. **Pure Stdlib Core**: Phase 1 uses Go standard library only (zero external runtime dependencies).

---

## 3. Option & Mode Compatibility Matrix

A default-scoped index (`.gitignore`/`.ignore`/`.rgignore`, hidden skipped, binary recorded with `FlagBinary`) is **not** a superset of every ripgrep query. Every `Option` and CLI mode falls into one of four explicit categories:

| Category | Options / Modes | Behavior with Index |
|---|---|---|
| **1. Post-Filterable** | `-t`/`-T` (`WithTypes`, `WithTypesNot`), negative-only globs (`!pat`, `-G`), `-d` (`WithMaxDepth`), `SearchIn` subpaths inside root that are not ignored/hidden | Applied to candidate paths before disk verification, preserving directory-level pruning semantics and display path rules. |
| **2. Superset-Safe** | `-A`/`-B`/`-C`, `-m`, `--max-bytes` (when `>= 8192` or `BinaryText`), `-o`, `-r`, `-c`, `-l`, `-q`, `--vimgrep`, `--trim`, `--json` (lines) | Full trigram pruning applies; matcher/printer handles formatting on verified candidates. |
| **3. Prune-Bypass (Use Cached `FileTable`, Skip Trigram Pruning)** | `-v` (`WithInvertMatch`), `--files-without-match`, `--passthru`, `-c --include-zero`, `--stats` / `--json` summary exact total counts, patterns compiling to `qAll` | Iterates all live files in `FileTable` + dirty overlay without walking directories, verifying each on disk. |
| **4. Index-Bypass / Scope-Mismatch** | Positive globs (`-g '*.log'`, `-g '.env'`, `--iglob`), explicit file or ignored/hidden directory args, `-L` (`WithFollowSymlinks`), `-z` (`WithSearchZip`), `--pre`, `WithFS`, or mismatched `Hidden`/`NoIgnore*`/`Unrestricted`/`ExtraIgnoreFiles`/`NoRequireGit` | CLI `--cache` transparently falls back to uncached walk; Go `Index` API returns `ErrIndexScopeMismatch` unless `WithScopeMismatchFallback()` is enabled. |

### Binary, Zero-Byte, and `--max-bytes` Rules

- **All in-scope files** — including binary files and 0-byte files — are recorded in `FileTable`:
  - `FlagBinary`: NUL byte detected in first 8 KB (`binarySniff`). Contributes 0 postings. Always included as a candidate when `BinaryText` (`-a`), `BinaryAuto` (`--binary`, `-uuu`, or single explicit file), OR when `MaxBytes > 0 && MaxBytes < 8192` (since truncation precedes binary sniffing in `ggrep`).
  - Keeping binary files in `FileTable` also guarantees that an **in-place binary → text overwrite** (which does not change parent directory `mtime`) is detected by `Refresh`.
  - 0-byte files remain in `FileTable` so `--files-without-match` and `-c --include-zero` match uncached output.

---

## 4. On-Disk Binary `mmap` Format (`v1`)

All fields are encoded little-endian and read via `encoding/binary` (no `unsafe` struct casting; host endianness is validated via `EndianMagic`). Every section starts on an 8-byte boundary.

### Header (320 bytes, offsets `[0..320)`)

| Offset | Size | Field | Description |
|---:|---:|---|---|
| `0` | 8 | `Magic` | `"GGRPIDX\x00"` |
| `8` | 4 | `Version` | `uint32(1)` |
| `12` | 4 | `EndianMagic` | `uint32(0x01020304)` |
| `16` | 4 | `Flags` | Bit 0: `FlagASCIIFold` |
| `20` | 4 | `Reserved` | `0` |
| `24` | 4 | `FileCount` | Number of entries in `FileTable` |
| `28` | 4 | `DirCount` | Number of entries in `DirTable` |
| `32` | 4 | `IgnoreCount` | Number of entries in `IgnoreTable` |
| `36` | 4 | `TrigramCount` | Number of entries in `TrigramDir` |
| `40` | 8 | `BuiltAtUnixNs` | Snapshot build start timestamp (UTC ns, for racy-clean rule) |
| `48` | 32 | `RootScopeHash` | SHA-256 of `(formatVersion, ggrepVersion, absRoot, IndexScope)` |
| `80` | 4 | `HeaderCRC32C` | CRC32C (Castagnoli) over bytes `[0..80)` and `[88..320)` |
| `84` | 4 | `Pad` | `0` |
| `88` | 4 | `SectionCount` | `uint32(7)` |
| `92` | 4 | `Pad2` | `0` |
| `96` | 224 | `Sections[7]` | 7 × `SectionDesc` (32 bytes each: `Type uint32`, `Flags uint32`, `Offset uint64`, `Length uint64`, `CRC32C uint32`, `Pad uint32`) |

### Sections

1. **Section 0 — `FileTable` (`FileCount × 56 bytes`)**:
   - `[0..4)` `PathOff uint32`, `[4..8)` `PathLen uint32` (offset into `PathBlob`, raw Unix path bytes preserved)
   - `[8..16)` `Size int64`
   - `[16..24)` `MtimeNs int64`
   - `[24..32)` `CtimeNs int64` (catches `cp -p` / `rsync -t` / `touch -r` mtime-preserving overwrites)
   - `[32..40)` `Dev uint64`, `[40..48)` `Ino uint64` (`0` on Windows)
   - `[48..52)` `Flags uint32`, `[52..56)` `Pad uint32`
     - `bit 0`: `FlagBinary` (NUL in first 8 KB; 0 postings)
     - `bit 1`: `FlagUnindexed` (`uniqueTrigrams > MaxTrigramsPerFile` or optional `MaxIndexFileSize`; 0 postings; always-candidate unless tombstoned)
     - `bit 2`: `FlagSpecialFold` (file contains UTF-8 `U+212A` `K` or `U+017F` `ſ`; always-candidate for folded queries containing `k` or `s`)
     - `bit 3`: `FlagRacyClean` (`MtimeNs >= BuiltAtUnixNs - fsGranularity` at build time; must re-verify until aged out)
     - `bit 4`: `FlagDeleted` (tombstone bit for stable-ID compaction)
2. **Section 1 — `PathBlob`**: Concatenated repo-relative path bytes for files, dirs, and ignore entries.
3. **Section 2 — `DirTable` (`DirCount × 40 bytes`)**:
   - `[0..4)` `PathOff uint32`, `[4..8)` `PathLen uint32`, `[8..16)` `MtimeNs int64`, `[16..24)` `CtimeNs int64`, `[24..32)` `Dev uint64`, `[32..40)` `Ino uint64`.
   - Includes **empty directories** (via a directory callback hook added to `walker.WalkFast`).
4. **Section 3 — `IgnoreTable` (`IgnoreCount × 48 bytes`)**:
   - `[0..4)` `PathOff uint32`, `[4..8)` `PathLen uint32`, `[8..12)` `Kind uint32` (repo `.gitignore`/`.ignore`/`.rgignore`, `.git/info/exclude`, `.git` presence, global gitignore, `~/.gitconfig`, ancestor ignore, extra ignore), `[12..16)` `Present uint32` (`0` = absent at build time, `1` = present), `[16..48)` `ContentSHA256 [32]byte`.
   - Tracks every ignore input individually (including absence) rather than collapsing via `max(mtime)`.
5. **Section 4 — `PrefixJumpTable` (`65,537 × uint32` = 262,148 bytes, padded to 8B)**:
   - For any 16-bit prefix `p = (b0<<8 | b1)`, `TrigramDir` range is `[PrefixJumpTable[p], PrefixJumpTable[p+1])`, with `PrefixJumpTable[65536] == TrigramCount`.
6. **Section 5 — `TrigramDir` (`TrigramCount × 24 bytes`, sorted ascending by `Trigram`)**:
   - `[0..4)` `Trigram uint32` (`b0<<16 | b1<<8 | b2`, ASCII `A–Z` folded to `a–z`)
   - `[4..8)` `Flags uint32` (`0 = EncVarint`, `1 = EncBitset`)
   - `[8..16)` `PostingOff uint64` (no 4 GiB cap)
   - `[16..20)` `PostingLen uint32`
   - `[20..24)` `DocFreq uint32`
7. **Section 6 — `PostingBlob` (Hybrid Encoding)**:
   - **Sparse (`DocFreq <= FileCount/8`)**: delta-varint encoded sorted `uint32` FileIDs (`EncVarint`).
   - **Dense (`DocFreq > FileCount/8`)**: raw `ceil(FileCount/8)`-byte bitset (`EncBitset`, ~9.9 KB per dense list at 79k files).
   - **Why hybrid beats stop-trigram omission**: Storing all 277 dense trigrams on Linux as bitsets costs only **2.7 MB** total, enables O(1)-per-ID bit testing when intersecting a rare varint list with a dense list, and completely eliminates stop-trigram sentinels and `stop → selective` compaction bugs.

### Corruption Handling, Multi-Process Locking & Platform Safety

- **O(1) Verified Open**: `Open` verifies `Magic`, `Version`, `EndianMagic`, `RootScopeHash`, `HeaderCRC32C`, and section bounds immediately. Per-section `CRC32C`s are verified on demand (`Verify()` or background check), and every varint/offset lookup performs strict bounds checks.
- **Fault Safety**: Accessor goroutines use `runtime/debug.SetPanicOnFault(true)` to convert OS `SIGBUS`/`SIGSEGV` faults (e.g., externally truncated file) into `ErrIndexCorrupt`, triggering an automatic uncached fallback or rebuild.
- **Multi-Process Serialization**: Writers acquire an exclusive lock on a stable sidecar `<index>.lock` (`flock` on Unix, `LockFileEx` on Windows). Concurrent cold CLI invocations that fail a non-blocking try-lock fall back to uncached search rather than stampeding N duplicate builds.
- **Atomic Replace**: Writes go to `os.CreateTemp(cacheDir, ".ggrep-idx-*.tmp")` (never PID-only), `fsync(tmp)`, `rename`, `fsync(cacheDir)`. Stale `.tmp` files older than 1 hour are garbage-collected under the lock. Never truncate an existing mapped inode.
- **Windows (`mmap_other.go`)**: Reads the file into a heap `[]byte` and closes the file handle immediately so atomic replacement is never blocked by an active Windows file mapping (documented as non-O(1) open on Windows).
- **Global Cache Cap**: LRU eviction updates an explicit sidecar/mtime touch on open (never relying on `atime`) and enforces a configurable global cap (default 1 GiB) under a cache-dir lock.

### Bounded-Memory Build Algorithm (`builder.go`)

Accumulating 114.8M postings in a naive `map[uint32][]uint32` uses >500 MB RSS. Instead, the builder uses a **sharded two-pass / bucketed sort-and-merge** pipeline:

1. Parallel workers walk files (via `walker.WalkFast` with added empty-dir and error callbacks), open each file, `fstat` the fd before and after reading (retrying or marking `FlagRacyClean` if unstable), and extract deduplicated per-file trigram IDs using a reusable per-worker hash set.
2. Trigrams are partitioned by top bits into `S` shards (e.g., 64 shards), written as compact `(trigram, fileID)` runs (spilling to a temporary shard file if memory exceeds a configurable build budget, e.g. 128 MB).
3. Each shard is sorted and encoded directly into `TrigramDir` + `PostingBlob` (`EncVarint` or `EncBitset`), keeping peak RSS tightly bounded.

---

## 5. Regex AST to Trigram Query Compiler (`internal/index/query.go`)

Rather than re-parsing patterns or duplicating `internal/matcher/ast.go`, `matcher.Compile` exposes its **already-normalized AST and fixed-string plan** (after smart-case resolution, `(?-u)`/`(?u)` preprocessing, `\w` expansion, and multi-pattern combining). `Engine` caches its compiled `*index.Query`.

### Query Tree & Lowering Rules

```go
type queryOp uint8

const (
    qAll  queryOp = iota // cannot prune
    qNone                // provably unsatisfiable (only for proven empty language; never skips overlay/unindexed)
    qTri                 // ASCII-folded 3-byte trigram (tracks NeedsSpecialFoldKS if 'k'/'s' under Unicode fold)
    qAnd                 // intersection
    qOr                  // union
)
```

- **Literals (`OpLiteral`)**:
  - `len >= 3`: `qAnd` of all consecutive 3-byte trigrams (ASCII-folded).
  - `len < 3`: `qAll`.
  - **Unicode `FoldCase` safety**:
    - Any folded trigram containing `'k'` or `'s'` sets `NeedsSpecialFoldKS = true`, ensuring files with `FlagSpecialFold` (`U+212A` / `U+017F`) are unioned into candidates.
    - Patterns containing `U+FFFD` treat `U+FFFD` as a wildcard (Go's `regexp` matches `U+FFFD` against any invalid UTF-8 byte).
    - Non-ASCII case-folded literals expand **per 3-byte trigram window** (typically ≤ 4 byte variants per window, handling differing UTF-8 rune lengths) rather than expanding the whole literal (`2^N` blowup). Exceeding budget weakens only that subtree to `qAll`.
- **Concatenation (`OpConcat`)**: `qAnd` of children. Cross-child boundary trigrams are emitted **only** between directly adjacent guaranteed literals (never bridged across `?`, `*`, `{0,n}`, or wildcards such as `ab.*cd` or `abc?def`).
- **Quantifiers**: `OpPlus` / `OpRepeat(min >= 1)` lower to child's required query; `OpQuest` / `OpStar` / `OpRepeat(min == 0)` lower to `qAll`.
- **Alternation (`OpAlternate`) & CharClasses (`OpCharClass`)**: Small finite char classes expand up to a strict budget (default 16); budget overflow weakens only that subtree to `qAll` (never discarding a selective sibling inside an enclosing `qAnd`).
- **Evaluation**:
  - `qAnd` evaluates children in ascending `DocFreq` order (rarest first) and stops early once the candidate set drops to `<= 32` files.
  - Intersecting a sparse `EncVarint` set against a dense `EncBitset` tests each candidate ID in O(1) without decoding the dense list.
  - If a top-level `qOr` exceeds 40% of `FileCount`, short-circuit to `qAll` (preserving selective siblings when nested inside `qAnd`).

---

## 6. Snapshot Pinning, Incremental Refresh & Compaction

### Memory-Safe Snapshot Lifecycle

```go
type snapshot struct {
    refs    atomic.Int64 // starts at 1 (held by Index); unmap runs when refs reaches 0
    mapping *mmapFile    // nil if memory-only
    base    *parsedIdx   // Header + section slice views into mapping
    overlay *dirtyOverlay // immutable once published in a snapshot
}
```

- `Index` stores `cur atomic.Pointer[snapshot]` and `closed atomic.Bool`.
- Every read operation (`Search`, `Candidates`, `Files`) calls `snap, err := idx.pin()` (increments `refs` under `mu` or CAS loop; fails with `ErrIndexClosed` if closed) and `defer snap.release()`.
- `Close()` sets `closed = true`, swaps `cur` to `nil`, releases the index's own reference, and returns **immediately without blocking** (preventing deadlocks if called inside a `SearchFunc` callback).
- Every string returned to callers (`Match.Path`, `Candidates`, `Files`) is copied onto the Go heap — never aliasing `PathBlob`.
- Locks are **never** held while invoking user callbacks (`SearchFunc`).

### Hardened Incremental Refresh & Simple Dirty Overlay

- **Dirty Overlay (v1)**:
  - Stores `deletedIDs map[uint32]struct{}` (applied to BOTH indexed and `FlagUnindexed` entries!) and `dirtyPaths map[string]struct{}` (new or modified paths).
  - **No in-memory trigram extraction in v1**: dirty files are treated as **always-candidates** (at 1% threshold = ~793 files on Linux, verification takes ~6 ms and uses ~100 KB RAM instead of ~91 MiB of in-memory posting maps!).
  - `Effective Candidates = (BaseCandidates \ deletedIDs) ∪ (Unindexed \ deletedIDs) ∪ (SpecialFoldIfNeeded \ deletedIDs) ∪ (BinaryIfNeeded \ deletedIDs) ∪ dirtyPaths`.
- **Change Detection (`Refresh`)**:
  1. Check all `IgnoreTable` entries (hash comparison + absence checks). Any change invalidates the affected subtree (or full root for global/ancestor/`.git/info/exclude` changes), forcing a rewalk of that scope (including previously ignored directories not in `DirTable`).
  2. Parallel `lstat` of `DirTable` (~4 workers on macOS, or `getattrlistbulk` optimization in Phase 1.5). Changed directories (or dirs with `FlagRacyClean`) are re-read to discover creates/deletes/renames.
  3. Parallel `lstat` of `FileTable` (scoped to `subpaths` when called from `SearchIn`!) comparing `(Dev, Ino, Size, MtimeNs, CtimeNs)` plus `FlagRacyClean` entries.
  4. `RefreshManual` still runs **one initial refresh on `OpenIndex`** when opening an existing `.idx` from disk, unless `WithTrustExistingOnOpen()` is explicitly set.
- **Compaction (`Compact`)**:
  - **Never runs inline during `Search`**. Triggered asynchronously in the background when `len(dirtyPaths) + len(deletedIDs)` exceeds `max(64, FileCount/100)`, or explicitly via `idx.Compact(ctx)`.
  - Publishes only if the base generation matches; newer `Invalidate` events arriving during compaction are replayed onto the new snapshot before swap.
  - Past ~15% dirty (e.g., `git checkout` across branches), performs a clean full rebuild rather than patching tombstones.

---

## 7. Go Public `Index` API (`ggrep/index.go`)

```go
package ggrep

var (
	ErrIndexClosed        = errors.New("ggrep: index is closed")
	ErrIndexCorrupt       = errors.New("ggrep: index file is corrupt")
	ErrIndexScopeMismatch = errors.New("ggrep: query options widen scope beyond index")
)

type RefreshMode int

const (
	// RefreshStrict runs incremental metadata verification before each search (default).
	RefreshStrict RefreshMode = iota
	// RefreshManual relies on explicit Refresh() or Invalidate(paths...) calls.
	RefreshManual
)

// IndexScope explicitly defines the repository traversal scope baked into an Index.
type IndexScope struct {
	Hidden               bool
	NoIgnore             bool
	NoIgnoreDot          bool
	NoIgnoreVCS          bool
	NoIgnoreParent       bool
	NoIgnoreGlobal       bool
	NoIgnoreExclude      bool
	NoRequireGit         bool
	IgnoreFileCaseInsens bool
	ExtraIgnoreFiles     []string
}

type Index struct { ... }

type IndexOption func(*indexOptions)

func OpenIndex(ctx context.Context, root string, opts ...IndexOption) (*Index, error)

func WithIndexPath(path string) IndexOption          // override UserCacheDir path
func WithIndexScope(scope IndexScope) IndexOption    // explicit traversal scope
func WithMaxTrigramsPerFile(n int) IndexOption       // default 30,000
func WithMaxIndexFileSize(bytes int64) IndexOption   // default 0 (unlimited; rely on trigram cap)
func WithRefreshMode(mode RefreshMode) IndexOption   // default RefreshStrict
func WithScopeMismatchFallback() IndexOption         // auto-fallback to uncached search instead of ErrIndexScopeMismatch
func WithIndexThreads(n int) IndexOption             // default: min(GOMAXPROCS, 4) for stat on darwin; min(GOMAXPROCS, 16) for build

// Lifecycle & maintenance
func (idx *Index) Refresh(ctx context.Context) (RefreshStats, error)
func (idx *Index) Invalidate(paths ...string) error  // accepts repo-rel or abs paths, dirs, deleted paths, or ignore files
func (idx *Index) Compact(ctx context.Context) error
func (idx *Index) Verify(ctx context.Context) error  // verifies all section CRC32Cs
func (idx *Index) Stats() IndexStats
func (idx *Index) Close() error                      // non-blocking, idempotent

// Search & inspection
func (idx *Index) Search(ctx context.Context, pattern string, opts ...Option) ([]Match, error)
func (idx *Index) SearchIn(ctx context.Context, pattern string, subpaths []string, opts ...Option) ([]Match, error)
func (idx *Index) SearchFunc(ctx context.Context, pattern string, fn func(Match) bool, opts ...Option) error
func (idx *Index) SearchEngine(ctx context.Context, eng *Engine, subpaths []string, fn func(Match) bool) error
func (idx *Index) Candidates(ctx context.Context, pattern string, opts ...Option) (paths []string, pruned bool, err error)
func (idx *Index) Files(ctx context.Context) iter.Seq[string]
```

> **Invalidate semantics**: Paths may be absolute or relative to `root`. Passing a directory invalidates its subtree; passing a deleted path tombstones its FileID; passing an ignore file (`.gitignore`, `.ignore`, `.rgignore`) triggers a scoped ignore refresh; new paths are checked against `IndexScope` before entering `dirtyPaths`.

---

## 8. Planned CLI Integration

Shared indexing logic lives in `internal/index` (used by both `package ggrep` and `internal/cli`, avoiding any `ggrep → internal/cli → ggrep` import cycle):

| Flag / Env | Behavior |
|---|---|
| `--cache` / `GGREP_CACHE=1` | Enable persistent `mmap` trigram index when searching a single directory root (refuses to auto-index `$HOME` or `/` under `GGREP_CACHE=1` unless `--cache` is passed explicitly) |
| `--no-cache` | Disable index (overrides `GGREP_CACHE=1`) |
| `--cache-dir=PATH` | Override cache directory |
| `--cache-rebuild` | Force full index rebuild |
| `--debug --cache` | Print index telemetry (candidate count, dirty count, refresh ms, fallback reason if bypassed) |

On cold first run, the CLI builds the index and searches in a single pass (or builds in parallel while streaming matches) so first-query latency does not double.

---

## 9. Package Layout & Verification Plan

```text
internal/index/
  format.go           # 320B header, 56B FileEntry, 40B DirEntry, 48B IgnoreEntry, 24B TrigramEntry, CRC32C
  posting.go          # Hybrid EncVarint (delta-varint) + EncBitset encoder/decoder & O(sparse) intersection
  builder.go          # Sharded bounded-RSS parallel trigram extraction, fstat stability check, atomic replace
  lock_unix.go        # flock sidecar writer lock
  lock_windows.go     # LockFileEx sidecar writer lock
  mmap_unix.go        # Zero-copy mmap / munmap + SetPanicOnFault guard
  mmap_other.go       # Heap read-and-close fallback (Windows)
  query.go            # Shared matcher AST -> trigram boolean query compiler & evaluator
  index.go            # Snapshot/refcount lifecycle, Refresh, Invalidate, Compact, Candidates
  index_test.go       # Binary round-trip, corruption/truncation, concurrent writers, mprotect(PROT_NONE) Close race test
  index_homun_test.go # homun differential PBT: candidate containment + exact multiset parity vs uncached Search
index.go              # Public ggrep.OpenIndex / Index / IndexScope API
```

### Mandatory Verification Matrix (`index_homun_test.go` + `index_test.go`)

- **Candidate containment** tested separately from **exact match multiset parity** against uncached `ggrep.Search`.
- Edge-case corpus: `U+212A` (`K`), `U+017F` (`ſ`), `U+FFFD` + invalid UTF-8 bytes, positive & negative globs, `-a`/`--binary`, `--max-bytes 3` on `key\x00abc`, `-U`/`--crlf`/`--null-data`, 0-byte files, `FlagUnindexed` files + tombstones, subpaths, ignore-file edits/creations/deletions, same-size same-mtime edits (via injectable stat), truncated & bit-flipped `.idx` files, concurrent writers, re-entrant `Invalidate`/`Close` from inside `SearchFunc`, and a debug `mprotect(PROT_NONE)` stress test verifying zero use-after-unmap faults.

---

## 10. Future Extensions (Phase 2+)

- **Phase 2 — Block-Level Trigrams & Packed Content Arena (`pack.bin`)**: Partition large files into 64 KB blocks for sharper trigram selectivity (addressing `PM_RESUME`'s 2,936-file false positives), and optionally pack clean text into a single `mmap` arena so literal-free regexes (`\w{5}\s+...`, `\p{Greek}`) run at single-file SIMD/Lazy DFA speeds (~30–40 ms across the Linux kernel).
- **Phase 3 — OS File Watcher (`FSEvents` / `inotify`) & Local Daemon / MCP Server**: Push-based `RefreshWatch` eliminating even the 41 ms `lstat` floor for long-lived agent harnesses and CLI daemon sessions.
