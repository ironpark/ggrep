# ggrep Benchmarks

Eligible directory searches use the v3 index by default. The [current cache measurements](cache.md#benchmarks) compare `--cache` with `--no-cache` on the same binary. All four Linux-tree rows in the overview use v3. The [ripgrep report](benchmarks/rg.md#13-linux-kernel-tree-with-index-v3) also keeps the historical v2 results for comparison.

For a direct comparison of builds with and without the SIMD experiment, see the [kernel benchmarks](simd-design.md#kernel-benchmarks) and [single-file CLI measurements](optimizations.md#measurements).

| Benchmark Report | Target & Scope | Headline Result (Apple M5 Ultra, ARM64 NEON) |
|---|---|---|
| **[`gg` vs `ripgrep 16.0.0`](benchmarks/rg.md)** | OpenSubtitles EN/RU and the Linux kernel tree (incl. `-l`, `-c`, `--files`, `-P`, `-z` extended suite) on macOS ARM64 and Windows AMD64 | Geometric means on macOS ARM64 · **6.8×** single-file (all cores) · **1.05×** uncached / **3.32×** cached across 19 [Linux-tree queries](benchmarks/rg.md#13-linux-kernel-tree-with-index-v3) |
| **[`ggrep/regexp` Package & SIMD Kernels](benchmarks/regexp.md)** | `github.com/ironpark/ggrep/regexp` vs `coregex`, `go-re2`, `grafana/regexp`, `stdlib`, `regexp2` (10 workloads) + single-core SIMD/LazyDFA/lookbehind microbenchmarks | **2.1×–45×** vs best Go regex library; **120.9 GB/s** NEON / **145.3 GB/s** AVX-512; **3.40 GB/s** O(1) lookbehind |
| **[`gg --grep` vs `/usr/bin/grep`](benchmarks/grep.md)** | Recursive `-rn`, `-rni`, `-rnE`, `-rnw`, `-rl` (+ `--cache`) on `BurntSushi/linux` (79,353 files) | Uncached: **10.3×–28.5×**; Cached (`--cache`): **72.3×–195.5×** faster (100% identical counts) |
| **[`gg --find` vs `/usr/bin/find`](benchmarks/find.md)** | 7 workloads (`-name -type`, `-type d/l`, `-maxdepth`, `-size +100k`) + `--cache` on `BurntSushi/linux` | Uncached: **2.5×–3.4×**; Cached (`--cache`): **3.3×–23.0×** faster (100% identical counts) |
| **[`gg --fd` vs `fd 10.5.2`](benchmarks/fd.md)** | 15 workloads (`.`, `-e`, regex, `-s`, `-F`, `-p`, `-g`, `-E`, `--and`, `-HI`, `-t`, `-S`, `-d`) + `--cache` + `-j 1/4/8/16` scaling on `BurntSushi/linux` | Uncached: **1.08×–1.24×** (`-j 1..8`), **1.51×–1.82×** (`-d`/`-S`); Cached (`--cache`): **1.78×–5.67×** across all 14 default-scope workloads (100% identical counts) |

[![ggrep Benchmarks Highlights](assets/bench-summary-93e1a16.svg)](benchmarks/rg.md)

## Running Locally

```bash
# Run unit tests, homun PBT/stateful/linearizability, and 38-case byte-for-byte parity tests against rg
make test

# Run SIMD, matcher, Lazy DFA, backref, and ggrep/regexp microbenchmarks
make bench

# Run ggrep/regexp vs Go regex ecosystem comparison (isolated sub-module in bench/regexp/)
make bench-regexp-ecosystem

# Regenerate benchmark charts in docs/assets/
make bench-charts

# Download official ripgrep benchsuite corpora (BurntSushi/linux, OpenSubtitles EN & RU)
make benchsuite-download

# Run official ripgrep benchsuite (ggrep vs rg)
GGREP_CACHE=0 make benchsuite-linux
GGREP_CACHE=1 make benchsuite-linux
make benchsuite-subtitles
make benchsuite-all

# Run extended -l / -c / --files / -P / -z benchmark suite (pass EXTRA=--extra=bgrep optionally)
make bench-rg-ext

# Compare --no-cache and --cache explicitly for each compatibility mode
make bench-grep
make bench-find
make bench-fd
```
