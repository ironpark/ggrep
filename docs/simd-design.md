# SIMD kernels and regex execution

A literal like `cache` gives the CPU many independent questions. Could a match start at byte 0? At byte 1? At byte 2? A vector instruction can answer these questions together. In a state machine, each byte can depend on the result of the previous byte. That dependency calls for a different optimization.

This guide follows the two paths through [`internal/simdsearch`](../internal/simdsearch), [`internal/matcher`](../internal/matcher) and [`internal/dfa`](../internal/dfa). For CLI strategy names, file handling and parallelism, start with the [optimization guide](optimizations.md).

[Backends](#backends) · [Byte scans](#byte-scans) · [Memmem](#two-anchor-substring-search) · [Teddy](#slim-teddy) · [Lazy DFA](#lazy-dfa) · [Measurements](#kernel-benchmarks)

## Backends

Build tags choose the implementation of the same search operations. Where a kernel has several instruction paths, CPU capabilities and input length determine which path runs.

| Build | `--debug` backend | How the kernel scans |
| --- | --- | --- |
| [ARM64 with SIMD](../internal/simdsearch/simd_arm64.go) | `arm64-neon` | NEON vectors hold 16 bytes. The main `IndexByte` and exact `Memmem` loops process four vectors of positions per iteration. |
| [AMD64 with SIMD](../internal/simdsearch/simd_amd64.go) | `amd64-avx2` | Check `archsimd.X86.AVX512()` and `AVX2()` at runtime. Exact `Memmem` uses 64 or 32 candidate starts per vector where supported. |
| [Other targets with SIMD](../internal/simdsearch/simd_generic.go) | `portable-simd` | `IndexByte2` uses the portable vector width. Other operations include standard library and scalar paths. |
| [Experiment disabled](../internal/simdsearch/simd_nosimd.go) | `pure-go` | Use `bytes` routines and Go loops. Standard library routines can have their own assembly implementations. |

The AMD64 label is a package constant. It cannot tell you which instructions ran for an individual call. For example, `IndexByte` uses the explicit AVX-512 path with sufficient input and support, otherwise it calls `bytes.IndexByte`. Exact `Memmem` tests the number of **valid starts**, which can be smaller than the buffer length.

## Byte scans

### Finding the first hit

A lane is one element of a vector. In `IndexByte`, lane `j` represents input byte `base + j`. Broadcasting the target fills a vector with the same byte. An equality comparison produces a mask with a true lane wherever the input equals the target.

- **NEON.** The 64-byte loop ORs four comparison masks and uses `ReduceMax` to skip the block when all lanes are zero. On a hit it inspects the original masks in address order. The combined mask alone loses which of the four vectors matched.
- **AMD64.** The explicit AVX-512 path converts comparisons to bit masks and counts trailing zeros to find the first set bit. It checks the lower-address vector first.
- **Boundaries.** Full-width reads must stay inside the slice. A short tail can use scalar checks or an overlapping final vector, depending on the operation. Rechecking a byte is safe for a first-hit search after earlier positions have failed. A counter would need to exclude duplicates.

### Counting without overflowing

The ARM64 `CountByte` loop subtracts each equality mask from an unsigned byte accumulator. A matching lane is `0xFF`, so subtracting it adds one modulo 256. A nonmatching lane contributes zero. Four vectors accumulate independently across **at most 255 iterations**, or 16,320 input bytes. The kernel widens the counters before summing them. A 256th consecutive hit in one lane would wrap it to zero.

The [parallel searcher](optimizations.md#parallel-search) uses this kernel to count line terminators before assigning absolute line numbers to chunks.

### Matching byte sets

[`NewASCIISet`](../internal/simdsearch/memmem.go) removes duplicate ASCII bytes. One or two distinct values select `IndexByte` or `IndexByte2`. A larger contiguous interval selects `IndexRange`. An irregular set uses a 16-entry table indexed by the low four bits of a byte. Each entry has one bit for each possible ASCII high nibble. For example, `A` (`0x41`) sets bit 4 of entry 1.

## Two-anchor substring search

[`NewMemmem`](../internal/simdsearch/memmem.go) precomputes two byte positions in the needle. The [frequency table](../internal/simdsearch/freq.go) estimates rarity in English and source code. It needs no pass over the input.

| Byte of `cache` | `c` | `a` | `c` | `h` | `e` |
| --- | ---: | ---: | ---: | ---: | ---: |
| Offset | 0 | 1 | 2 | 3 | 4 |
| Rank (lower is rarer) | 195 | 225 | 195 | 185 | 250 |

The first anchor is `h` at offset 3. The second is the first `c` at offset 0. The selector prefers different byte values. When all values are identical, it uses the endpoints.

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/simd-lanes.svg#still">
  <img src="assets/simd-lanes.svg" alt="A NEON vector checks sixteen starts for cache. The two anchors pass at offsets 0 and 7. A full comparison rejects caxhe at 0 and accepts cache at 7.">
</picture>

The 20-byte input `caxhe..cache...h....` has exactly `20 − 5 + 1 = 16` valid starts. Each dot is a literal period. The first load covers bytes 0–15 and the shifted load covers bytes 3–18. Aligning the loads this way makes lane `i` in both masks refer to the **same potential start**.

```text
candidate[i] = (buf[i] == 'c') AND (buf[i + 3] == 'h')
```

Starts 0 and 7 survive. The full comparison at 0 fails on `x`, so the verifier continues to 7 and returns that offset. The isolated `h` at byte 15 cannot produce a hit on its own. A one-byte needle goes directly to byte search.

For ASCII case-insensitive search, the selector combines the ranks of both letter cases. The vector kernel can set bit `0x20` for a letter anchor and compare against the lowercase target. Applying that operation blindly to punctuation would conflate values such as `[` and `{`. Final verification checks the full folded needle.

**Cost.** For `S` possible starts and width `W`, the vector filter takes roughly `S / W` groups. Verifying `H` surviving starts can cost up to `H × needleLength` byte comparisons. Repetitive input with many false candidates can make verification dominate.

## Slim Teddy

[`NewTeddy`](../internal/simdsearch/teddy.go) assigns up to 64 nonempty literals to eight buckets. Pattern `i` sets bit `i mod 8`. At one possible start, a byte mask represents **which buckets remain possible**. In contrast, the two-anchor example uses one Boolean per start.

### Building the fingerprint

The ordinary literal constructor chooses up to three offsets within the shortest pattern. When it has a choice, it scores positions within the first 16 bytes. A high score favors diverse bytes and penalizes common values and recurring UTF-8 lead bytes.

```text
score = 200 × distinctBytes
      − floor(500 × leadByteCount / patternCount)
      − floor(sumOfByteRanks / patternCount)
```

Here `leadByteCount` counts bytes in `0xC2–0xEF`. The chosen offsets are sorted for forward access. At each offset the builder records two 16-entry lookup tables, one for each half-byte or **nibble**. A lookup returns an eight-bit mask. The scanner intersects the two masks and then intersects across offsets.

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/simd-teddy.svg#still">
  <img src="assets/simd-teddy.svg" alt="For cat, car and dog, the bytes of car yield hexadecimal masks 03, 03 and 02. Bit 1 survives, so the verifier checks car.">
</picture>

For `NewTeddy` given `cat`, `car` and `dog` in that order, all three positions are used. The first `c` has low nibble 3 and high nibble 6. The low table returns `0x03` for the two patterns starting with `c`. The high table returns `0x07` because `d` also has high nibble 6. Their intersection keeps buckets 0 and 1. The last byte `r` isolates bucket 1.

NEON table lookups and AMD64 byte shuffles evaluate many starting positions at once. A bucket can hold several patterns, and independent nibble lookups can combine evidence from different members. [`verifyBuckets`](../internal/simdsearch/teddy.go) checks complete literals before reporting a match.

### Unicode case folding

The [fold-aware constructor](../internal/simdsearch/teddy_fold.go) handles two cases.

1. **Same UTF-8 width.** Add the allowed byte values of each simple-fold variant at its fixed offsets. For Cyrillic text, a continuation byte can distinguish letters better than the frequently shared `D0` or `D1` lead. Verification compares complete encoded variants.
2. **Different UTF-8 widths.** The Kelvin sign `K` takes three bytes and `k` takes one. A substitution can move every later offset. When such variants exist, bit 7 becomes an escape signal, leaving seven ordinary buckets. The first fingerprint position tests possible lead bytes. Other positions allow that bit through.

For an escape at byte `e` the verifier tries possible starts from `max(0, e − maxPatBytes + 1)` through `e` in order. Extra checks cover the edges beyond the normal vector scan. This handles `(?i)sky` matching `ſKy` even though the encoded length changes.

### Choosing a different matcher

The [fixed-string path](../internal/matcher/matcher.go) uses a dense [Aho–Corasick automaton](../internal/simdsearch/ahocorasick.go) for eligible sets larger than 64. A trie stores shared prefixes. Breadth-first construction fills failure transitions so each state has a direct transition for every byte. Each transition row costs `256 × 4 = 1,024` bytes before match metadata.

The regex compiler separately caps finite literal expansion at 64 and direct Unicode-folded alternatives at 16. Large regex alternations can retain regex verification. The fixed-string threshold alone does not predict the plan for a regex.

## Lazy DFA

The [byte NFA compiler](../internal/dfa/nfa.go) translates supported expressions into byte transitions and groups equivalent input bytes into classes. The [lazy DFA](../internal/dfa/dfa.go) creates states and transitions as the input demands them. Each scan borrows a mutable cache from a pool associated with the compiled automaton. The line-oriented compiler rejects nullable patterns. The matcher also skips this DFA for multiline mode, CRLF handling and backreference VM patterns.

### Table layout and dependency chains

The transition table stores a column per byte class. A state ID is a byte offset within the column. For a byte `b`, the implementation precomputes the column offset so only the state part of the address depends on the preceding transition.

```text
columnOffset[b] = class[b] × columnCapacity × 8
stateID         = stateIndex × 8
nextID          = load64(tableBase + columnOffset[b] + stateID)
```

Columns start at 64 entries and grow by doubling. The first three IDs, 0, 8 and 16, represent unknown, match and dead. These states absorb further fast transitions. The hot loop can process four bytes before checking for one of them. If it encounters one, the slow path replays from the start of that group to locate the exact event.

With at least 16 KiB left, the scanner attempts to split a window of roughly 256 KiB into two line-aligned streams. The CPU can overlap their independent loads. Results from the earlier stream take precedence. These streams run inside one worker and require no additional goroutines.

A cache holds at most 4,096 states by default. Repeated flushes can cost more than line-by-line regex evaluation. After more than four flushes during a `FindNextMatchingLine` call, the matcher can retry with its compiled Go regex.

### Shift DFA

The [shift accelerator](../internal/dfa/shift.go) moves the state dependency from the address of a memory load to a shift count. When at least 1 MiB remains, it profiles 64 KiB. Up to 14 states must account for at least 99% of sampled visits to justify building the packed rows.

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/simd-shift.svg#still">
  <img src="assets/simd-shift.svg" alt="An illustrative shift-DFA row stores destination 5 for slot 2. Shifting by 8 and masking yields 20, the encoded value for slot 5.">
</picture>

There is one 64-bit row per byte value, or 2 KiB for all 256 rows. The destination for slot `j` occupies bits `4j + 2` through `4j + 5`. The running state is encoded as `s = 4 × slot`. The mask leaves the next slot already multiplied by four.

```go
s = (rows[b] >> s) & 0x3C
```

For slot 2, the shift count is 8. A destination of 5 produces 20, ready to use as the next shift count. The example uses illustrative slot numbers. Each sample determines its own hot states.

Unseen classes, cold destinations and special states route to escape slot 14. The table DFA resolves the transition and can resume packed execution when it reaches a hot state again. The accelerator interleaves three line-aligned streams when possible. After at least 1 MiB of window accounting it switches off if escapes exceed one per 64 bytes. A cache flush also invalidates the slot assignments.

## Kernel benchmarks

These are medians of five runs on an Apple M5 Ultra, macOS 27.3 arm64, Go 1.27.4, revision `4ad4f97`. Both builds ran the [same Go benchmarks](../internal/simdsearch/simd_test.go) with `-cpu 1`. Throughput is decimal GB/s over a reused 1,056,000-byte buffer. All measured loops reported zero allocations per operation.

| Kernel | Input condition | `nosimd` GB/s | `simd` GB/s | Ratio |
| --- | --- | ---: | ---: | ---: |
| `IndexByte` | NUL in the final byte | 107.92 | 105.85 | 0.98× |
| `CountByte` | 24,000 line terminators | 69.40 | 117.88 | 1.70× |
| `IndexNonASCII` | ASCII only | 4.34 | 124.92 | 28.78× |
| `ASCIISet` | No digits, contiguous range | 3.90 | 84.81 | 21.75× |
| `Memmem` | Absent literal | 5.48 | 53.71 | 9.80× |
| `MemmemCaseFold` | Absent ASCII-folded literal | 1.45 | 35.14 | 24.28× |
| `Teddy` | Four absent literals | 2.17 | 14.64 | 6.73× |

The `IndexByte` baseline already calls `bytes.IndexByte`. Its throughput was close to the custom NEON loop. The larger ratios compare different implementations, including scalar loops in the baseline. The absent-literal workloads spend little time verifying candidates. Dense hits, file I/O and formatting can change the result considerably. Compare the [end-to-end CLI measurements](optimizations.md#measurements).

```sh
for mode in nosimd simd
do
  GOEXPERIMENT="$mode" go test ./internal/simdsearch -run '^$' \
    -bench '^Benchmark(IndexByte1MB|CountByte1MB|IndexNonASCII1MB|ASCIISet1MB|Memmem1MB|MemmemCaseFold1MB|Teddy1MB)$' \
    -benchmem -cpu 1 -benchtime=500ms -count=5
done
```

## Verification

[Kernel differential tests](../internal/simdsearch/simd_homun_test.go) compare search results against reference implementations. Additional tests cover [Unicode escapes](../internal/simdsearch/teddy_fold_test.go), [DFA stream order](../internal/dfa/interleave_test.go) and [parallel output](../internal/searcher/parallel_test.go).

```sh
GOEXPERIMENT=simd go test ./...
GOEXPERIMENT=nosimd go test ./...
```
