# ggrep Benchmarks

Complete benchmark reports are split by target so each comparison is easy to navigate and reproduce:

| Benchmark Report | Target & Scope | Headline Result (Apple M5 Ultra, ARM64 NEON) |
|---|---|---|
| **[`gg` vs `ripgrep 16.0.0`](benchmarks/rg.md)** | 32 official `BurntSushi/ripgrep` corpora (OpenSubtitles EN/RU + Linux kernel tree uncached & `--cache`) on macOS ARM64 & Windows AMD64 | **3.4×–32.2×** single-file (all cores); **1.1×** uncached / **4.2×–7.3×** cached on Linux kernel tree |
| **[`ggrep/regexp` Package & SIMD Kernels](benchmarks/regexp.md)** | `github.com/ironpark/ggrep/regexp` vs `coregex`, `go-re2`, `grafana/regexp`, `stdlib`, `regexp2` (10 workloads) + single-core SIMD/LazyDFA/lookbehind microbenchmarks | **2.1×–45×** vs best Go regex library; **120.9 GB/s** NEON / **145.3 GB/s** AVX-512; **126×** O(1) lookbehind |
| **[`gg --grep` vs `/usr/bin/grep`](benchmarks/grep.md)** | Recursive `-rn`, `-rni`, `-rnE`, `-rl` on `BurntSushi/linux` (79,353 files) | **10.4×–28.7×** faster with 100% identical line counts |
| **[`gg --find` vs `/usr/bin/find`](benchmarks/find.md)** | Parallel zero-stat `d_type` traversal (`-name -type`, all entries, `-size +100k`) on `BurntSushi/linux` | **2.1×–3.3×** faster with 100% identical line counts |
| **[`gg --fd` vs `fd 10.5.2`](benchmarks/fd.md)** | 15 workloads (`.`, `-e`, regex, `-s`, `-F`, `-p`, `-g`, `-E`, `--and`, `-HI`, `-t`, `-S`, `-d`) + `-j 1/4/8/16` scaling on `BurntSushi/linux` | **1.22×–1.24×** at `-j 1`/`-j 4`, **1.08×** at `-j 8`, **1.00×** at `-j 16`, **1.51×–1.82×** on `-d`/`-S`; ~0.90×–0.93× at 30 cores (15/15 identical counts) |

[![ggrep Benchmarks Highlights](assets/bench-summary.svg)](benchmarks/rg.md)

## Running Locally

```bash
# Run unit tests, homun PBT/stateful/linearizability, and 38-case byte-for-byte parity tests against rg
make test

# Run SIMD, matcher, Lazy DFA, backref, and ggrep/regexp microbenchmarks
make bench

# Run ggrep/regexp vs Go regex ecosystem comparison (isolated sub-module in bench/regexp/)
make bench-regexp-ecosystem

# Regenerate SVG charts in docs/assets/
make bench-charts

# Download official ripgrep benchsuite corpora (BurntSushi/linux, OpenSubtitles EN & RU)
make benchsuite-download

# Run official ripgrep benchsuite (ggrep vs rg)
make benchsuite-linux
make benchsuite-subtitles
make benchsuite-all
```
