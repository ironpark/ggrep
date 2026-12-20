# How ggrep speeds up a search

For `cache[0-9]+`, the cheapest useful question is whether the text contains `cache`. The matcher can scan many possible starting positions at once with **SIMD** (single instruction, multiple data). Only lines containing that literal need the full regex check.

For `[A-Z]+[0-9]+`, there is no fixed substring to look for. Here the matcher can use a **lazy DFA**, a state machine that computes transitions as it encounters them. Either strategy can run on independent chunks of a large file.

[Inspect a query](#inspect-a-query) · [Strategy selection](#strategy-selection) · [File access](#file-access) · [Parallel search](#parallel-search) · [Measurements](#measurements) · [Kernel design](simd-design.md)

## Inspect a query

Run this example with the `gg` CLI. The input comes from stdin so the directory index plays no part.

```sh
printf 'buffer\ncacheX\ncache42\n' | gg --no-config --no-cache --debug -j1 'cache[0-9]+'
```

On the ARM64 SIMD build the diagnostic goes to stderr and the matching line goes to stdout.

```text
DEBUG: backend=arm64-neon strategy=simd-memmem+regex threads=1
cache42
```

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/simd-prefilter.svg#still">
  <img src="assets/simd-prefilter.svg" alt="The literal scanner skips buffer. Both cacheX and cache42 contain cache, but only cache42 passes the regex check.">
</picture>

- **`backend`** identifies the compiled search implementation. On AMD64, the label `amd64-avx2` covers several runtime paths, including AVX-512 on capable CPUs.
- **`strategy`** describes the plan the matcher selected. Here `simd-memmem` finds the required substring and `+regex` checks the containing line. A build without the SIMD experiment can report the same strategy with `backend=pure-go`.
- **`threads`** reports CLI worker configuration. A single worker can compare multiple bytes per instruction. With no explicit `-j`, directory workers default to `min(GOMAXPROCS, 20)` while the per-file worker limit defaults to `GOMAXPROCS`.

For a directory, `--debug` can also report [index candidates](cache.md#reading-the-debug-counters). The index filters **files**. The matcher scans **bytes inside each selected file**. Disabling the cache leaves SIMD and the regex optimizer available.

## Strategy selection

The [matcher](../internal/matcher/matcher.go) handles eligible fixed strings directly. Otherwise it analyzes the normalized pattern and looks for a complete literal search or a safe way to reject lines. These examples use normal line-oriented search with the default case and Unicode settings.

| Try this pattern | Observed `strategy` | Work performed |
| --- | --- | --- |
| `cache` | `simd-memmem` | Compare [two selected bytes](simd-design.md#two-anchor-substring-search), then check the complete literal. |
| `foo\|bar\|baz` | `simd-teddy` | [Test several literals together](simd-design.md#slim-teddy) and verify the surviving buckets. |
| `(?i)sky` | `simd-teddy` | Handle Unicode case variants, including `ſ` and `K`. |
| `cache[0-9]+` | `simd-memmem+regex` | Search for `cache`, then check for digits. |
| `(TODO\|FIXME\|HACK):\s+` | `simd-teddy+regex` | Use the longer alternatives in preference to scanning for every colon. |
| `[0-9]{4}` | `simd-asciiset+regex` | Find a digit before checking the complete run. |
| `\p{Greek}` | `simd-nonascii+regex` | Skip ASCII-only lines. Other scripts still require a regex check. |
| `[A-Z]+[0-9]+` | `lazy-dfa` | Advance a byte-level state machine without a literal prefilter. |
| `(foo)\1` | `simd-memmem+backref` | Find `foo` and let the backreference VM check the repeated capture. |

The plan also depends on flags. For example, `-F` makes brackets and repetition operators literal bytes. Multiline mode and replacements that expand capture groups can prevent direct literal matching. A case-insensitive query may need [Unicode-aware verification](simd-design.md#unicode-case-folding) even when the pattern looks like ASCII.

### When a filter helps

A filter saves work when the required bytes are rare in the input. A filter for `:` in JSON might send nearly every line to the regex engine. The [syntax analyzer](../internal/matcher/ast.go) scores required literals by length and estimated byte rarity. It can also use a small set of leading ASCII bytes, with a limit of 20 members.

For example, `cache.*miss` requires two separate strings. For case-sensitive literals the score is `260 − rarestByteRank + 25 × min(length, 16)`. The [byte ranks](../internal/simdsearch/freq.go) give `cache` a score of 200 and `miss` a score of 175. The scanner looks for `cache`. The verifier checks the entire expression, including the order of both strings.

If you see `lazy-dfa`, the scan may already be using the [shift accelerator](simd-design.md#shift-dfa) on part of the file. The debug line reports the compiled strategy before the DFA samples any input.

## File access

The [CLI](../internal/cli/run.go) chooses how to access source files separately from how it opens a persistent index.

| Input | Default behavior |
| --- | --- |
| One explicit regular file | Enable memory mapping. Eligible files of at least 64 KiB can use a read-only mapping. Smaller files use reads. |
| Directory or several paths | Prefer reads into worker buffers. On Unix, the live walker can skip an initial `fstat` for known regular files. |
| Paths selected by the index | Hand candidate paths to `SearchFile`. This path uses the normal file opener and does not depend on the walker's directory-entry metadata. |
| Stdin | Read from the stream. No directory index or file mapping is needed. |

On the [Unix walker path](../internal/searcher/mmap_unix.go), a worker first reads into a 128 KiB buffer. If the read fills it, the worker checks the file size and reads the remainder. Explicit files, unknown entry types, enabled mapping, compressed search and byte limits take the general path. [Windows](../internal/searcher/mmap_windows.go) has its own handle and mapping implementation.

Use `--mmap` and `--no-mmap` to compare file access strategies. Use `--no-cache` to bypass the directory index. These switches affect different parts of a search.

## Parallel search

A directory offers natural parallelism across files. For an individual buffer of at least **8 MiB** and at least two available workers, the [searcher](../internal/searcher/parallel.go) can split work within the file. It chooses a target size, then extends each chunk through the next line terminator or the end of the buffer.

```text
target bytes = max(1 MiB, floor(buffer bytes / (4 × workers)))
```

A 64 MiB buffer with four workers targets 4 MiB chunks. Workers claim the next chunk as they finish. An unusually long line can push a boundary far past its target, so the actual number of chunks depends on the input.

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/simd-chunks.svg#still">
  <img src="assets/simd-chunks.svg" alt="Chunks with three, two and four terminators start at lines one, four and six. Workers finish B, C, A and the writer emits A, B, C.">
</picture>

With `-n` or `--vimgrep`, workers first count terminators in each chunk. A prefix sum assigns the starting line numbers. Chunk B starts at `1 + 3 = 4` and C starts at `1 + 3 + 2 = 6`. Byte offsets use the chunk's starting position. Workers format into separate buffers, and the writer emits them in file order. This ordering applies within a file.

| Output or option | Effect on splitting a buffer |
| --- | --- |
| `-q`, `-l`, `--files-without-match` | A hit can stop workers from claiming further chunks. |
| `-c`, `--count-matches` | Sum partial counts. |
| Standard output or `--vimgrep` | Use ordered buffers when inversion, passthrough and context are absent. |
| `-U`, a positive `-m`, `--stop-on-nonmatch`, JSON output | Keep the buffer on the sequential path. |

## Measurements

The same input can reward different optimizations. With one worker, the literal search took **189.38 ms** without the SIMD experiment and **134.12 ms** with it. The DFA query took about **0.60 s** in both builds. Giving the SIMD build eight workers reduced the DFA time to **142.79 ms**.

![Median search time in milliseconds. At one worker SIMD improves the literal search while the DFA changes little. Both queries take less time with four and eight workers.](assets/simd-timings.svg)

| Query | Strategy | Matching lines | `nosimd -j1` | `simd -j1` | `simd -j4` | `simd -j8` |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| `Sherlock Holmes` | `simd-memmem` | 830 | 189.38 ms | 134.12 ms | 87.09 ms | 62.58 ms |
| Seven runs of five word characters separated by whitespace | `lazy-dfa` | 22 | 602.61 ms | 605.16 ms | 217.24 ms | 142.79 ms |

The one-worker columns isolate the build choice. Compare the last three columns to see how worker count affects each query. The small difference between the two one-worker DFA medians is insufficient to establish a speedup or regression.

### Reproduce the comparison

Measured at revision `4ad4f97` on an Apple M5 Ultra, macOS 27.3 arm64, Go 1.27.4. The input was the 1,622,661,645-byte English OpenSubtitles sample from the repository's [benchmark suite](benchmarks.md). Each configuration used one warmup followed by five fresh CLI processes. Times are medians with warm filesystem pages and stdout redirected to `/dev/null`. Warmup output including line numbers was byte-identical across configurations for each pattern.

Run from the repository root. Use `make benchsuite-download` first if the corpus is absent.

```sh
work=$(mktemp -d)
GOEXPERIMENT=nosimd go build -o "$work/nosimd" ./cmd/gg
GOEXPERIMENT=simd go build -o "$work/simd" ./cmd/gg
python3 - "$work" <<'PY'
from pathlib import Path
from statistics import median
from subprocess import DEVNULL, check_output, run
from sys import argv
from time import perf_counter

corpus = "benchsuite/data/subtitles/en.sample.txt"
patterns = ["Sherlock Holmes", r"\w{5}" + r"\s+\w{5}" * 6]
for pattern in patterns:
    reference = None
    for build, jobs in [("nosimd", 1), ("simd", 1), ("simd", 4), ("simd", 8)]:
        cmd = [Path(argv[1]) / build, "--no-config", "--no-cache",
               "-j", str(jobs), "-n", pattern, corpus]
        output = check_output(cmd)
        if reference is not None and output != reference:
            raise RuntimeError(f"output mismatch for {build} -j{jobs}")
        reference = output
        samples = []
        for _ in range(5):
            start = perf_counter()
            run(cmd, stdout=DEVNULL, check=True)
            samples.append(1000 * (perf_counter() - start))
        print(pattern, build, jobs, round(median(samples), 2), "ms")
PY
```

For the cost of scanning bytes already in memory, see the [kernel benchmarks](simd-design.md#kernel-benchmarks). For repeated directory queries, see [index v3 measurements](cache.md#benchmarks).
