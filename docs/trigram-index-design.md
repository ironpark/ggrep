# Trigram index design (v3)

The index answers one question cheaply. **Which files could contain a match?** It records membership at file granularity. Positions, line boundaries, exact case and regex semantics are resolved when the matcher reads the live file.

For CLI flags, refresh modes and the nine disk sections, see the [cache guide](cache.md). This document follows one index from construction through a query and a concurrent rebuild.

[Build](#building-the-index) · [Postings](#finding-and-decoding-postings) · [Regex compiler](#compiling-a-regex) · [Query execution](#executing-the-query) · [Snapshots](#refresh-and-snapshots) · [Costs](#cost-model)

## Building the index

The [builder](../internal/index/builder.go) waits for the exclusive writer lock on the stable `.idx.lock` sidecar. [Unix](../internal/index/lock_unix.go) uses `flock` and [Windows](../internal/index/lock_windows.go) uses `LockFileEx`. It walks the selected scope and sorts paths in slash order, including on Windows. A file's zero-based position in that table becomes its ID for this build. A rebuild can assign a different ID to the same path.

![Three workers scan separate file ranges, distribute pairs across 64 shards, and emit the sorted trigram directory and postings.](assets/index-build.svg)

### From bytes to unique keys

Workers scan contiguous ranges of IDs and reuse their own buffers. Each worker checks the first 8 KiB for NUL, then reads eligible text and compares file metadata before and after the read. A conflicting size, modification time, change time, inode or byte count makes the file unsafe to prune. The builder retains the path with `FlagUnindexed` and `FlagRacyClean`.

The rolling window continues across line breaks. For each byte, a 256-entry table folds ASCII uppercase letters to lowercase. A rolling register keeps the last three bytes. For example, `Cache` yields `cac`, `ach` and `che`. A case-sensitive search still uses these folded keys because any exact match also contains their folded forms.

```text
key = ((key << 8) | fold[byte]) & 0xFFFFFF
shard = key >> 18
```

Only complete three-byte windows enter the index. A worker uses a flat hash set with linear probing to emit one `(key, fileID)` pair per distinct key per file. A generation counter marks occupied slots. Advancing the counter resets the set between files without clearing the arrays, except on wraparound.

If a file exceeds the default limit of 30,000 unique trigrams, the worker discards its entire list and marks the file unindexed. Keeping just the first 30,000 keys could incorrectly eliminate a match late in the file. The Go options `WithMaxTrigramsPerFile` and `WithMaxIndexFileSize` control these limits.

### From pairs to a published file

The high six bits select one of 64 shards. Workers batch pairs locally before appending under a per-shard lock. Each shard sorts independently by key and then file ID. The shards span disjoint key ranges, so reading them in shard order produces a globally sorted stream without a merge heap.

The builder groups each run of equal keys into a **posting list**, the sorted IDs of files containing that key. It emits the directory and encoded lists, then releases each shard. Peak memory still grows with the number of distinct file–trigram pairs. The shard count limits sorting concurrency, and the per-file limit bounds one file's contribution.

The builder writes a temporary file with a 384-byte header, eight-byte-aligned sections and CRC32C checksums. It syncs and closes the file before publishing it. Unix replaces the path by rename. [Windows](../internal/index/mmap_windows.go) installs a unique generation and switches a `.head` pointer. Existing readers keep their original mapping. See the [disk layout and verification rules](cache.md#disk-format).

### Opening a mapping

The reader validates the header and section bounds, then scans the flag field of each file record to collect unindexed, binary and special-fold IDs. Path lookup uses the sorted file table directly. Opening the index avoids allocating a path map, but the flag scan still scales with file count.

[Unix](../internal/index/mmap_unix.go) uses `debug.SetPanicOnFault` to surface faults during guarded reads as `ErrIndexCorrupt`. [Windows](../internal/index/mmap_windows.go) maps immutable generations with `MapViewOfFile` and runs the read callback directly. If opening an existing index fails, `OpenIndex` attempts a rebuild. If the CLI cannot open or query the index, it can fall back to a live search. Use `idx.Verify(ctx)` for a full section checksum pass.

## Finding and decoding postings

For `cac` (`0x636163`), [lookupTrigram](../internal/index/format.go) takes prefix `0x6361` and searches the half-open range `[jump[0x6361], jump[0x6362])`. The extra entry in the 65,537-element table supplies the end of the final range. Only the third byte varies in a range, leaving at most 256 keys for binary search.

Each 24-byte directory record stores the key, encoding, byte offset, encoded length and document frequency (`df`). The evaluator can order intersections by `df` before touching any posting bytes.

![With 16 file IDs, sparse IDs 1 and 13 encode as hexadecimal 01 0C, while dense IDs 0, 2, 5, 9 and 15 set bits in bytes 25 82.](assets/index-postings.svg)

[The encoder](../internal/index/posting.go) picks a representation for each trigram independently. Let `N` be the number of file table records.

| Condition | Representation | Intersection with the current candidates |
| --- | --- | --- |
| `8 × df ≤ N` | Unsigned varints for the first ID and subsequent gaps | Decode successive gaps while advancing through sorted candidate IDs. Stop when either side runs out. |
| `8 × df > N` | A bitset of `ceil(N / 8)` bytes | Check byte `id >> 3` with mask `1 << (id & 7)` for each candidate. Keep passing IDs in place. |

In the sparse example the second byte is `0C` because the gap is 12. In the dense example the first byte sets bits 0, 2 and 5. The cutoff approximates the point where one byte per ID costs as much as the bitset. Larger gaps can take more bytes, so the rule trades exact size optimization for a cheap decision.

### From a trigram to a path

The rarest trigram in [`acpi_suspend_lowlevel`](#a-measured-query) is `owl`. In the [Linux index](cache.md#disk-format), the prefix `ow` narrows the directory search to 75 keys in the range `[156263, 156338)`. Binary search finds `owl` at entry 156,313.

![The first posting for owl gives file ID 8. Its file record points to seven bytes in PathBlob that spell CREDITS.](assets/index-lookup.svg)

### Reading the offsets

The numbered circles identify sections in the [file layout](cache.md#disk-format). The right column gives absolute byte positions from the start of the file. To resolve a reference within a section, add its relative offset to the section start.

| Target | Section start | Relative offset | Absolute byte |
| --- | ---: | ---: | ---: |
| First posting for `owl` | 14,001,064 | 65,446,876 | **79,447,940** |
| File record 8 | 384 | 8 × 56 = 448 | **832** |
| First byte of `CREDITS` | 4,447,288 | 99 | **4,447,387** |

The first varint (`0x08`) gives file ID 8. The second (`0x06`) adds a gap of six, yielding ID 14. Each ID points to a file that contains the folded trigram `owl`. The remaining filters can still discard that file before the matcher reads it.

### Storage on the Linux tree

The [measured v3 index](cache.md#benchmarks) contains 115,002,399 distinct file–trigram pairs. The directory records give the following breakdown, excluding directory overhead.

| Encoding | Trigrams | File IDs represented | Posting bytes |
| --- | ---: | ---: | ---: |
| Delta varints | 244,363 | 51,147,023 | 57,166,840 |
| Bitsets | 2,920 | 63,855,376 | 28,986,840 |

Just **1.2% of the keys account for 55.5% of the pairs**. Those common keys would need at least one byte per ID with varints. Their bitsets use about 29 MB instead of at least 63.9 MB. The separate Bloom data occupies another 51,935,232 bytes.

## Compiling a regex

[CompileMatcherQuery](../internal/index/query.go) starts from the matcher's simplified syntax tree or fixed-string plan. It extracts **necessary conditions**. On a stable, up-to-date tree, every eligible matching file must survive candidate selection. Extra candidates cost live reads. An incorrectly excluded file cannot be recovered by the matcher.

![The regex foo.*(bar|baz) becomes foo AND (bar OR baz). Both foo123baz and bar123foo pass the file filter, but only the first matches.](assets/index-query.svg)

In this example, `.*` can consume zero or more characters. The compiler cannot require a trigram spanning that gap. The suffix can also appear in the simplified syntax tree as `ba[rz]`. Expanding the small class recovers the same two alternatives.

| Pattern or node | File condition | Reason |
| --- | --- | --- |
| `cache` | `cac AND ach AND che` | All overlapping windows are required. |
| `foo.*bar` | `foo AND bar` | Both runs occur somewhere in the file. |
| `foo(bar)?` | `foo` | The optional run may be absent. |
| `(foo)+` | `foo` | At least one occurrence is required. |
| `foo\|x` | `ALL` | The single-byte alternative can match without any trigram. |
| `foo.*(bar\|x)` | `foo` | The broad alternative leaves the outer requirement intact. |
| Impossible syntax node | `NONE` | No file can satisfy it. |

`ALL` means the filter has no useful restriction. Under AND, an `ALL` child can be dropped. Under OR, one `ALL` child makes the whole union unrestricted. `NONE` has the opposite effect. The compiler flattens nested operators and retains useful siblings when a branch becomes too broad.

### Bounding expansion

- **Adjacent literals and small classes.** The compiler allows up to 16 combinations in a contiguous group. When extending a group would exceed the bound, it flushes that group and starts another. Zero-width assertions consume no bytes. Optional or variable gaps break adjacency.
- **Unicode case folding.** The compiler expands short rune windows independently, up to 16 folded variants per window. It skips a window if expansion would exceed the limit. U+FFFD can match invalid UTF-8, so it breaks guaranteed byte runs.
- **ASCII special cases.** Unicode case-insensitive matches for `k` and `s` can involve `K` and `ſ`. The query carries a flag to reinclude files marked `FlagSpecialFold`. The four-byte filter also skips affected windows for ASCII runs under Unicode case folding.

## Executing the query

The [evaluator](../internal/index/query.go) returns file IDs and a flag indicating whether a restrictive plan was used. A restrictive plan can still return every file. The [CLI example](cache.md#reading-the-debug-counters) shows why `pruned=true` alone cannot measure selectivity.

### AND starts with the shortest list

1. Resolve direct trigram children and sort their descriptors by ascending `df`. A missing required key immediately empties the indexed part of the result.
2. Decode the shortest list. Intersect subsequent lists in place, testing bitsets directly and streaming varints.
3. Stop on an empty result. After at least two direct lists, the evaluator can stop intersecting when **32 or fewer IDs** remain. It also skips remaining compound children when an existing result has at most 32 IDs.
4. Apply any required four-byte tests to the survivors with Bloom filters.

Skipping a required intersection leaves a superset. This saves posting reads at the cost of possibly opening more files. The same shortcut would be unsafe for a union because an unread branch might add new files.

### OR abandons broad unions

OR merges sorted child results and removes duplicates. If any child returns an unrestricted result, the union becomes unrestricted. The same happens when the accumulated union **exceeds** `floor(0.40 × N)`. If that cutoff is below 64, the implementation uses `N` instead. With 100 records, the cutoff is therefore 100. With 1,000 records it is 400.

An unrestricted union inside AND leaves other required conditions usable. An unrestricted root makes the resolver consider every eligible base file.

### Bloom filters test longer byte sequences

A file containing `cac ach che` can pass all trigram tests for `cache`. A four-byte test for `cach` or `ache` can still reject it. The small file in the [worked example](cache.md#worked-example) goes straight to the matcher because only indexed files of at least 32 KiB receive a filter.

The [Bloom builder](../internal/index/bloom.go) targets `floor(fileBytes / 16)` bytes, rounds up to a power of two and clamps the result to 1–64 KiB. A 64 KiB file gets a 4 KiB filter. Each folded four-byte key `g` sets two bits using 32-bit arithmetic.

```text
mask = 8 × filterBytes − 1
bit1 = (g × 0x9E3779B1) & mask
bit2 = ((g XOR (g >> 16)) × 0x85EBCA6B) & mask
```

One clear bit rules out that required sequence. Two set bits may come from other keys. The filter also loses ordering between sequences. A missing filter always lets the file through. The compiler collects required sequences conservatively from mandatory literal runs, and the evaluator probes them on the AND path.

### A measured query

![On the v3 Linux tree, 79,409 records narrow to 2,155 files with owl, 29 after intersections, 17 after Bloom probes, and 8 matching files with 14 matching lines.](assets/index-candidates.svg)

For `acpi_suspend_lowlevel`, the following trace comes from the [v3 benchmark corpus](cache.md#benchmarks). The row shows how many IDs remain after each direct posting is applied.

| Trigram | `owl` | `wle` | `cpi` | `acp` | `usp` | `pi_` | `sus` | `i_s` | `d_l` |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| IDs left | 2,155 | 1,509 | 124 | 99 | 51 | 47 | 47 | 36 | 29 |

The ninth list crosses the early-stop threshold. Testing the 18 required four-byte sequences eliminates another 12 files. No dirty or unindexed paths were added in this run. The live matcher finds 14 matching lines across eight files. The CLI reports the final 17 candidates. The intermediate counts come from tracing `evaluateQuery`.

## Refresh and snapshots

[Candidate resolution](../internal/index/index.go) combines the query result with paths that need separate treatment. For a restrictive query, the following pseudocode describes the set operations.

```text
ids   = indexed hits ∪ unindexed IDs
ids   = ids ∪ applicable binary and special-fold IDs
ids   = ids − masked IDs − deleted records − symlink records
paths = unique(paths for eligible IDs ∪ dirty paths)
return sorted(paths within the requested subpaths)
```

The distinction between IDs and paths matters. Editing `util.go` masks its old ID and adds its current path. Subtracting deleted paths after the union would accidentally discard the replacement. [The change example](cache.md#invalidation) covers additions, edits and removals.

### Pinning a generation

![Reader 1 holds mapping A through an edit and a rebuild. Reader 2 shares A with a new overlay. Reader 3 uses B. A is released after both earlier readers finish.](assets/index-snapshots.svg)

The index holds a mutex while pinning or swapping its current snapshot. Each snapshot references an immutable overlay and a separately reference-counted mapping. An overlay update clones the two maps and shares the base. A reader releases its snapshot when it finishes accessing mapped data.

Content queries return owned path strings. [WalkCachedTree](../internal/index/tree.go) can instead expose a path backed by the mapping for the duration of its callback. A caller that retains it must copy it. A pin protects the index memory. Files on disk can still change between validation and a read.

### Refresh, rebuild and compaction

Strict content refresh checks ignore inputs, directories and file metadata. It rewalks changed subtrees to discover additions, masks removed IDs and rechecks dirty paths. An ignore change can alter the scope of entire subtrees and triggers a rebuild. Cached tree walks use a cheaper directory and ignore check and fall back to a live walk on uncertainty.

Compaction can start when `dirtyPaths + deletedIDs > max(64, floor(N / 100))`, counting entries in both maps. It rebuilds from the live tree, loads the new mapping, then replays recorded `Invalidate` calls against the new generation. Replaying paths avoids carrying IDs across builds. A CLI process may exit before background work finishes.

## Cost model

Let `N` be file records, `D` directories, `B` bytes scanned, `P` distinct file–trigram pairs, `K` current candidate IDs and `U` overlay entries. Costs below count operations and exclude filesystem latency.

| Stage | Cost and trade-off |
| --- | --- |
| Build | Expected `O(B)` extraction with hash deduplication, plus path sorting and `O(Σ Pᵢ log Pᵢ)` sorting across shards. Pairs alone take `O(P)` memory, in addition to buffers and encoded sections. |
| Open | Map the file and scan `O(N)` flags to collect exceptional IDs. Full section verification reads the entire index separately. |
| Strict refresh | An unchanged full tree requires `O(N + D)` metadata checks plus ignore input reads. Tree validation skips the `N` file checks. |
| Intersect one more list | `O(K)` bit tests for a bitset or `O(K + df)` worst-case work for a varint list. |
| Bloom probes | At most two bit probes per required four-byte key per surviving filtered file. |
| Return paths | Deduplicate and sort the final `C` paths in `O(C log C)` comparisons. The matcher still reads candidate content. |
| Manual invalidation | Copy `O(U)` overlay entries per batch. Existing file lookup takes `O(log N)` path comparisons plus scope checks. Deletions and directories can scan all `N` records for descendants. |

A long distinctive literal can reduce live reads dramatically. An unselective query still pays for refresh and path handling. Compare [cached and uncached runs](cache.md#benchmarks) before choosing a mode for a workload.

## Verification

The [index tests](../internal/index/index_test.go) exercise corruption recovery, Unicode handling, Bloom pruning and concurrent close/compaction. The [public API tests](../index_homun_test.go) exercise state changes and concurrent operations. Run these from the repository root.

```sh
GOEXPERIMENT=simd go test . ./internal/index ./internal/cli
GOEXPERIMENT=simd go test ./internal/index -run '^$' -bench 'Posting|Bloom|Candidates' -benchmem
```
