# How ggrep caches searches (index v3)

Caching is **on by default** for eligible directory searches. On a cold repository (no valid index on disk yet), an implicit default-on search returns results immediately via a live walk while spawning a detached one-shot background builder (`gg --internal-build-index`) that builds the index outside the repository and exits. Later searches reuse that index to skip files that cannot match. Explicit `--cache` or `--cache-rebuild` (or `GGREP_CACHE_BG=0`) builds synchronously. The biggest savings come from searching the same tree repeatedly for distinctive strings.

The index stores paths, metadata and short byte sequences. It keeps no copies of source files, matching lines or previous results. **Every content match comes from a live file.**

[CLI controls](#cli-controls) · [Worked example](#worked-example) · [Algorithms](#algorithm-deep-dive) · [Invalidation](#invalidation) · [Go API](#go-api) · [Configuration](#configuration) · [Disk format](#disk-format) · [Benchmarks](#benchmarks)

![Content searches refresh metadata and read candidate files. Tree walks validate directories and either stream indexed paths or walk the filesystem.](assets/cache-overview.svg)

**Content search** (`gg` and recursive `gg --grep`) checks for changes before choosing which files to read. An edit can introduce a match even when the filename stays the same.

**Tree walks** (`gg --fd` and `gg --find`) can reuse paths and entry types after checking directories and ignore inputs. Editing a file in place usually leaves its name and type unchanged. Predicates such as size or modification time can still require a live lookup for individual entries.

## CLI controls

Run these from a project directory. Use `--debug` in the default search mode to see how many candidates survive path filtering.

```sh
gg --debug 'OpenIndex' .          # Cold run serves live + builds in background; later runs reuse index
gg --cache 'OpenIndex' .          # Build synchronously on cold start (deterministic scripts/benchmarks)
gg --trust-index 'OpenIndex' .    # Skip per-run metadata stat checks (fastest on static repos)
gg --no-cache 'OpenIndex' .       # Compare with a live walk
gg --cache-rebuild 'OpenIndex' .  # Replace the index for this root and scope
```

Use `--cache` to override a disabled default or force a synchronous cold build. Use `--trust-index` (or `GGREP_TRUST_INDEX=1` / `[cache].trust = true`) when searching a static or read-only repository where per-run metadata verification is unnecessary. For a one-off search of a large tree without leaving a background build running, pass `--no-cache`.

> [!WARNING]
> `gg --cache-clear` removes cache files for **all roots** in the selected cache directory. It matches filenames such as `*.idx`, including unrelated files with that suffix. Use a dedicated directory for `--cache-dir`. To refresh just one project, run a search with `--cache-rebuild`.

### When the CLI walks the filesystem

The index covers one directory root. Multiple roots and individual file arguments bypass it. Automatic indexing also skips filesystem roots and your home directory. Explicit `--cache` lifts those two location guards. Other restrictions still apply.

| Mode | Common reasons to bypass the index |
| --- | --- |
| [`gg` (ripgrep mode)](../internal/cli/cache.go) | `--follow`, `-z`, `--pre`, encodings other than auto/none/UTF-8, `--one-file-system`, positive `-g` patterns, any `--iglob`, `-v`, `--passthru`, `--files-without-match`, counts with `--include-zero`, `--stats`, `--json` |
| [`gg --grep`](../internal/cli/mode_grep_cache.go) | Non-recursive search, following symlinks, `-v`, `-L`, `-c` |
| [`gg --fd`](../internal/cli/mode_fd_cache.go) | `--follow`, `--one-file-system`, `--prune`, `--ignore-file`, or a root `.fdignore` when ignore rules are enabled |
| [`gg --find`](../internal/cli/mode_find_cache.go) | `-depth`, `-delete`, `-quit`, sequential `-exec … \;`, `-prune`, `-L`, `-xdev` |

For example, `gg --debug -g '*.go' cache .` reports `index bypassed (positive-glob)`. A positive glob can include files outside the indexed scope. A negative glob such as `-g '!vendor/**'` can filter the candidates after lookup.

## Worked example

Suppose a directory has four small files. Both `main.go` and `old.go` contain `cache`, `util.go` contains `package util`, and `notes.txt` contains `cac ach che`.

On the first run, `gg --debug cache .` selects three of the four files.

```text
DEBUG: index candidates=3/4 pruned=true dirty=0
```

A **trigram** is a three-byte window. Sliding it across `cache` gives `cac`, `ach` and `che`. The index starts with the rarest trigram and intersects its file IDs with the next list. Here the candidates are already few enough to skip the third list. Three files contain all three trigrams. Only two contain the literal `cache`. The matcher rejects `notes.txt` because the spaces break the sequence.

Now edit `util.go` to contain `cache`, delete `old.go` and create `new.go` containing `cache`. Assume the directory has no ignore files or `.git` marker. Run the same command again.

![The second search retains main.go and notes.txt, drops old.go, and checks util.go and new.go. Four candidates yield three matches.](assets/cache-overlay.svg)

```text
DEBUG: index candidates=4/4 pruned=true dirty=2
```

The second search finds `main.go`, `util.go` and `new.go`.

### Reading the debug counters

| Field | Meaning |
| --- | --- |
| `candidates=4/4` | Four paths survived candidate selection and CLI path filters. The denominator is the file count in the **base index**. New paths can push the numerator above it. |
| `pruned=true` | The query used the index filter. All four live files still qualified here. A short literal such as `ca` gives `pruned=false` because it has no trigram. |
| `dirty=2` | Two paths need a live check regardless of their old trigrams. Deleted IDs have a separate count in the Go API. |

### What else can reach the matcher?

The [query compiler](../internal/index/query.go) extracts byte sequences required by a pattern. For indexed files of at least 32 KiB, a Bloom filter can rule out additional files missing a required four-byte sequence. A positive Bloom test still needs verification.

- Files over the trigram limit (30,000 distinct trigrams by default) or a configured size limit carry `FlagUnindexed`. They remain candidates.
- ASCII folding alone misses some Unicode equivalents. For relevant case-insensitive queries involving `k` or `s`, the index includes `FlagSpecialFold` files containing `K` or `ſ`.
- A NUL byte in the first 8 KiB marks a file as binary. The default search mode includes those indexed entries with `-a`, `--binary`, `-uuu` or a positive `--max-bytes` below 8192.
- Symlinks have no postings. Tree walks can list them. Content searches that follow links use the live walker.

## Algorithm deep dive

A query can skip work at two different stages. The index first intersects lists of file IDs, starting with the rarest required trigram. Once that set is small, testing more lists may cost more than reading a few extra files. For large files, a Bloom filter checks longer sequences before the matcher opens them.

![The v3 index narrows 79,409 records to 29 files after trigram intersections and 17 after Bloom checks. Eight files have matches.](assets/index-candidates.svg)

For `acpi_suspend_lowlevel` the rarest trigram is `owl`, which spans `low` and `level`. After reading nine posting lists, just 29 IDs remain. That crosses the 32-candidate threshold. The evaluator skips ten lists and uses four-byte probes to rule out 12 more files.

The [v3 design document](trigram-index-design.md) explains each decision in detail.

| Question | Implementation |
| --- | --- |
| How does a parallel build produce sorted lists? | [File IDs, rolling keys and 64 shards](trigram-index-design.md#building-the-index) |
| How much space does a common trigram use? | [Prefix lookup, delta varints and bitsets](trigram-index-design.md#finding-and-decoding-postings) |
| What can the index infer from a regex? | [Required literals, alternatives and case folding](trigram-index-design.md#compiling-a-regex) |
| When does filtering stop paying off? | [Intersection order, union cutoff and Bloom tests](trigram-index-design.md#executing-the-query) |
| What happens to active readers during a rebuild? | [Snapshot lifetimes and replay](trigram-index-design.md#refresh-and-snapshots) |

## Invalidation

The on-disk `.idx` is a **base snapshot**. When a small fraction of files change (`<= max(256, fileCount / 20)`), a full-root strict refresh writes a compact, CRC32C-verified **delta sidecar** (`.idx.delta`) storing tombstoned base IDs, updated/new/deleted directory metadata, and trigram postings for only the modified and added files. Future CLI runs load `.idx.delta` automatically, getting trigram pruning on changed files without rebuilding the base `.idx`. Scoped subpath refreshes, manual `Invalidate` calls, or changes exceeding the delta budget use an in-memory **overlay** (`deletedIDs` + `dirtyPaths`), and trigger compaction once accumulated changes exceed the threshold.

| Event | Content search in strict mode | Cached tree walk |
| --- | --- | --- |
| Missing index on implicit default-on search | Serve immediately via live walk + spawn detached background builder | Live walk |
| Missing index on explicit `--cache` / `--cache-rebuild` | Build a new index synchronously | Build a new index synchronously |
| File edited in place, directory unchanged | Index changed file into `.idx.delta` (tombstone old base ID) | Reuse the path and type if tree checks pass (or live walk if delta present) |
| Directory entries change | Scan only changed/new directories (`SkipDir` skips unchanged subtrees) and update `.idx.delta` | Fall back to a live walk |
| Tracked ignore input changes | Rebuild because the set of eligible files may change | Fall back to a live walk |
| `--trust-index` / `GGREP_TRUST_INDEX=1` | Skip metadata verification; query base `.idx` + `.idx.delta` directly | Stream base `.idx` + `.idx.delta` directly |

When ignore rules are active, a changed directory containing a newly created `.gitignore`, `.ignore`, `.rgignore` or `.git` (not already tracked in `IgnoreTable`) triggers a content index rebuild. Existing unchanged `.gitignore` or `.git` entries in the directory do not force a rebuild, so root-level edits still use `.idx.delta`.

<details>
<summary>How the index detects changes</summary>

[Strict refresh](../internal/index/index.go) compares file size, modification time, change time, device and inode. Directory records omit size. macOS and Linux use parallel metadata lookups. [Windows](../internal/index/refresh_windows.go) can batch directory entries and compare NTFS change times and file IDs.

Timestamp precision matters when a write overlaps a build. The [builder](../internal/index/builder.go) flags files whose modification time is at or after build start. For whole-second timestamps it rounds build start down to the second. Strict refresh treats these `FlagRacyClean` entries as suspect even if the metadata still matches. [Tree validation](../internal/index/tree.go) also rejects directories with ambiguous timestamps.

Ignore checks track presence and SHA-256 hashes for applicable ignore files, including ancestor, global and extra rules, Git configuration and `.git/info/exclude`. The `.git` marker uses a presence check.

</details>

## Go API

Choose a refresh mode when opening the index with [`ggrep.OpenIndex`](../index.go). See the [runnable example](../index_example_test.go) for setup, search and cleanup.

| Mode | When to use it | How changes reach the index |
| --- | --- | --- |
| `RefreshStrict` (default) | Other processes can edit the tree | Check metadata before each indexed content search. |
| `RefreshManual` | Your application tracks writes | Refresh once when reopening an existing index, then call `Invalidate` or `Refresh` yourself. |

In manual mode, call `idx.Invalidate("util.go", "old.go", "new.go")` after the changes in the example. For a rename, pass both paths. If your watcher misses events, call `idx.Refresh(ctx)` before the next search. Otherwise the index can skip a newly matching file. `WithTrustExistingOnOpen()` also skips the initial refresh.

### Scope and fallback

`idx.SearchIn` can narrow the search to subdirectories. A request that widens the indexed scope, such as enabling hidden files on a default index, can return `ggrep.ErrIndexScopeMismatch`. Pass `ggrep.WithScopeMismatchFallback()` to `OpenIndex` to let searches use the live engine in that case. `idx.Candidates` still reports a scope error because it needs a compatible index.

### Compaction and concurrent readers

A reader pins its snapshot until it finishes. Updates copy the overlay (or swap in a freshly built `deltaSegment`) and share the memory mapping. Closing the index or replacing a snapshot releases the mapping once the last reader lets go.

Changes up to `max(256, fileCount / 20)` are persisted incrementally to `<hash>.idx.delta` without rewriting the base `.idx`. Once accumulated changes exceed `max(256, fileCount / 20)` (or in-memory overlay entries exceed `max(64, fileCount / 100)`):
- In the Go API (`OpenIndex`), an in-process background compaction rebuilds the base `.idx`, removes `.idx.delta`, and replays any invalidations recorded during the build.
- In the CLI, a detached one-shot child process (`gg --internal-build-index`, deduplicated via `.idx.bg.lock` with `/dev/null` stdio so pipes never hang) compacts the base `.idx` and removes `.idx.delta` after the current search returns.

Call `idx.Compact(ctx)` to rebuild explicitly.

## Configuration

CLI flags take precedence over environment variables, then config values, then defaults.

| Setting | CLI | Environment | Config key under `[cache]` | Default |
| --- | --- | --- | --- | --- |
| Enable caching | `--cache`, `--no-cache` | `GGREP_CACHE` | `enabled` | `true` |
| Trust index (skip refresh) | `--trust-index` | `GGREP_TRUST_INDEX` | `trust` | `false` |
| Background cold build / compact | — (`--cache` forces sync) | `GGREP_CACHE_BG` | — | `true` |
| Cache directory | `--cache-dir` | `GGREP_CACHE_DIR` | `dir` | Platform path below |
| Total size limit | — | `GGREP_CACHE_MAX_SIZE` | `max_size` | 1 GiB |

| Platform | Cache directory | Config file |
| --- | --- | --- |
| macOS / Linux | `~/.cache/ggrep/v1` | `~/.config/ggrep/config` |
| Windows | `%LOCALAPPDATA%\ggrep\v1` | `%APPDATA%\ggrep\config` |

On macOS and Linux, `XDG_CACHE_HOME` and `XDG_CONFIG_HOME` replace the respective base directories when set. Use `GGREP_CONFIG_PATH` to select a different config file.

```ini
[cache]
enabled = true
trust = false
dir = ~/.cache/ggrep/v1
max_size = 512M
```

- `GGREP_CACHE`, `GGREP_TRUST_INDEX`, and `GGREP_CACHE_BG` accept `1/true/yes/on` and `0/false/no/off`.
- Sizes use bytes or powers of 1024, such as `512M` or `2GiB`. Zero leaves the limit unset at that level. Use `-1`, `off`, `none`, `unlimited`, `disable` or `disabled` to turn off eviction.
- In ripgrep mode, `--no-config` skips `[rg]`, `RIPGREP_CONFIG_PATH` and the configured enable switch. The [index](../internal/index/index.go) and [size resolver](../internal/index/lru.go) can still read `dir` and `max_size`. Use `--no-cache` to disable caching for one run.

### Eviction

Opening an index updates the modification time of its `.idx.lock` sidecar at most once a minute. After a build, [LRU eviction](../internal/index/lru.go) counts index files and sidecars in the cache directory and removes the least recently used groups first. It skips the newly built group and groups locked by writers, so the total can temporarily exceed the limit.

## Disk format

A v3 `.idx` file starts with a **384-byte header**. The first 96 bytes identify the index and store counts, the build timestamp, the scope hash and the header checksum. Nine 32-byte descriptors locate the data sections.

![The Linux index uses 5.1% of its space for the header and metadata, 60.5% for the trigram index and 34.4% for Bloom filters.](assets/index-layout.svg)

The [Linux benchmark index](#benchmarks) uses 152,725,248 bytes. The two largest sections, `PostingBlob` and `BloomBlob`, account for **90.4%** of that space. The bar groups each blob with its lookup tables.

Section IDs and record formats are fixed in v3. The builder aligns each section to eight bytes, so offsets can include padding. For example, `PathBlob` ends at byte 7,582,161 (exclusive) and `DirTable` starts seven bytes later at 7,582,168.

[Trace a lookup from a trigram to a file path](trigram-index-design.md#from-a-trigram-to-a-path) to see how the reader uses these offsets.

### Index identity

The builder writes `<hash>.idx` with mode `0600` on Unix. The default filename uses the first 16 bytes of a SHA-256 digest over the format version, cleaned absolute root, traversal flags and sorted extra ignore paths. It renders those bytes as 32 hexadecimal characters. Changing the pattern reuses the same index. Changing the scope can select another one.

- Default `gg` and `gg --fd` share a scope that skips hidden files and respects ignore rules.
- Recursive `gg --grep -r` and `gg --find` share a scope that includes hidden files and `.git` and ignores exclusion rules.

The `v1` directory name is independent of the **v3 file format**. On Windows, [writers](../internal/index/mmap_windows.go) publish a new `.idx.g*.idx` generation by updating `.idx.head`, so readers can keep using an older mapped file.

<details>
<summary>Header, validation and all nine sections</summary>

The [reader](../internal/index/format.go) decodes little-endian integers. Each descriptor stores the section type, flags, absolute byte offset, length and CRC32C, followed by four bytes of padding. Opening an index checks the magic, version, endian marker (`0x01020304`), header CRC32C, scope hash and section bounds. Call `idx.Verify(ctx)` to check the CRC32C of **every section**.

| # | Section | Contents |
| --- | --- | --- |
| 0 | `SecFileTable` | 56-byte records sorted by relative path, with path references, metadata and flags |
| 1 | `SecPathBlob` | Slash-separated relative paths shared by file and directory records |
| 2 | `SecDirTable` | 40-byte directory records with path references, timestamps, device and inode |
| 3 | `SecIgnoreTable` | 48-byte records plus paths for tracked ignore inputs |
| 4 | `SecPrefixJump` | 65,537 unsigned 32-bit offsets for two-byte trigram prefixes |
| 5 | `SecTrigramDir` | 24-byte records with folded key, frequency, encoding and posting location |
| 6 | `SecPostingBlob` | File ID lists encoded as delta varints or dense bitsets |
| 7 | `SecBloomDir` | 8-byte descriptors locating per-file Bloom filters |
| 8 | `SecBloomBlob` | Packed bit arrays for ASCII-folded four-byte sequences |

</details>

## Benchmarks

Measured with index v3 on the `BurntSushi/linux` tree at `84e57d292203`. The build produced **79,409 file records** (79,350 text files, 3 binary files and 56 symlinks), 5,130 directories and 247,283 unique trigrams.

| Query | Candidates | Matching lines | `--cache` | `--no-cache` |
| --- | ---: | ---: | ---: | ---: |
| `acpi_suspend_lowlevel` | 17 | 14 | 80.31 ms | 729.93 ms |
| `PM_RESUME` | 2,590 | 39 | 108.20 ms | 722.98 ms |
| `cache` | 10,916 | 87,751 | 191.64 ms | 731.55 ms |
| `foo.*(bar\|baz)` | 405 | 413 | 90.18 ms | 730.99 ms |
| `ca` | 79,350 | 1,375,407 | 820.51 ms | 747.62 ms |

The two-byte query `ca` was faster with `--no-cache`. It has no trigram, so the indexed run pays for metadata checks and still reads every eligible text file. The other four queries skip most files. A candidate can contribute any number of matching lines.

### Build and API costs

| Operation | Time |
| --- | ---: |
| `OpenIndex` with `WithForceRebuild()`, one build, 152,725,248 bytes on disk | 4.61 s |
| Open and close the existing index in strict mode | 0.258 ms |
| Explicit `Refresh(ctx)` on the unchanged tree | 71.95 ms |
| `Search(ctx, "acpi_suspend_lowlevel")` on an open manual index | 0.399 ms |

The manual timing excludes opening and refreshing the index. For comparison, the [v3 fd benchmark](benchmarks/fd.md) measured 3–5 ms for directory and ignore validation alone.

### Measurement method

These runs used ggrep `7134617` on an Apple M5 Ultra, macOS 27.3 arm64, Go 1.27.4 and `GOEXPERIMENT=simd`. Each CLI measurement includes process startup and redirects stdout to `/dev/null`. The existing index and filesystem cache were warm. For each query, sorted output from the two warmup runs matched exactly. Timings are medians of seven subsequent runs per mode. The Go API timings also use one warmup and seven runs, except for the single build.

To inspect the same query from the repository root, use a dedicated cache directory outside the corpus. Run `make benchsuite-download` first if the corpus is absent.

```sh
GOEXPERIMENT=simd go build -o ./gg ./cmd/gg
export GGREP_CACHE_DIR="$(mktemp -d)"
export GGREP_CONFIG_PATH="$GGREP_CACHE_DIR/config"
unset RIPGREP_CONFIG_PATH
./gg --cache-rebuild acpi_suspend_lowlevel benchsuite/data/linux
./gg --debug acpi_suspend_lowlevel benchsuite/data/linux
./gg --no-cache acpi_suspend_lowlevel benchsuite/data/linux
```

See the [benchmark reports](benchmarks.md) for comparisons against other tools.
