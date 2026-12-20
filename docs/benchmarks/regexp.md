# Benchmarks: `github.com/ironpark/ggrep/regexp` Package & SIMD Kernels

Head-to-head comparison of `github.com/ironpark/ggrep/regexp` against Go's standard library `regexp` and major Go regex alternatives, plus single-core SIMD, Lazy DFA, and O(1) fixed-length lookbehind microbenchmarks on macOS (ARM64 NEON) and Windows (AMD64 AVX-512).

← Back to [Benchmarks Index](../benchmarks.md)

For a direct comparison of builds with and without the SIMD experiment, see the [kernel benchmarks](../simd-design.md#kernel-benchmarks) and [single-file CLI measurements](../optimizations.md#measurements).

## Libraries Compared

- **`github.com/ironpark/ggrep/regexp`**: Go 1.27 `GOEXPERIMENT=simd` (`Memmem`, Slim Teddy, `fastConcat`, AST prefilter, pure-Go Byte-Level Lazy DFA + Shift-DFA)
- **`coregx/coregex` `v0.12.30`**: pure-Go multi-engine (Lazy DFA, PikeVM, OnePass, Teddy, x86 AVX2 asm)
- **`wasilibs/go-re2` `v1.13.0`**: Google C++ RE2 compiled to WebAssembly via `wazero`
- **`grafana/regexp` (`2026-11`)**: Grafana's stdlib `regexp` fork
- **`dlclark/regexp2` `v1.12.0`**: .NET/PCRE backtracking engine (non-linear worst case)
- **Go stdlib `regexp`**: `go1.27.4` (macOS) / `go1.27.1` (Windows)

Workloads #1–#8 run on a 1.01 MB realistic log buffer (1 match at end); #9–#10 run on a 101 KB log buffer (1,100 dense matches, 1 per line). Throughput is reported in **MB/s** (higher is better).

![ggrep/regexp vs Go Regex Ecosystem](../assets/bench-regexp-ecosystem.svg)

---

## 1. macOS ARM64 (Apple M5 Ultra, NEON, 1 core)

| # | Workload (Pattern) | **`ggrep/regexp`** | `coregex` | `go-re2` | `grafana` | `stdlib` | `regexp2` | vs Best Other |
|---|---|---:|---:|---:|---:|---:|---:|---|
| 1 | `Match` literal (`Sherlock Holmes`) | **108,229** | 16,204 | 7,038 | 102,781 | 105,069 | 974 | **1.03×** (`stdlib`) |
| 2 | `Match` case-insensitive (`(?i)Sherlock Holmes`) | **34,591** | 770 | 502 | 67 | 69 | 757 | **45×** (`coregex`) |
| 3 | `FindIndex` alternation (`PANIC\|FATAL\|ERROR\|CRASH`) | **14,577** | 759 | 506 | 35 | 35 | 152 | **19×** (`coregex`) |
| 4 | `FindIndex` prefixed regex (`func [A-Za-z_]+\(`) | **107,493** | 9,457 | 6,906 | 102,871 | 102,524 | 822 | **1.05×** (`grafana`) |
| 5 | `FindIndex` inner literal (`[A-Za-z]+ Holmes`) | **53,379** | 4,265 | 506 | 69 | 66 | 22 | **12.5×** (`coregex`) |
| 6 | `Match` literal-free single-line (`[A-Z]{5} [a-z]{4} [A-Za-z]{16}`) | **2,140** | 1,019 | 499 | 94 | 92 | 134 | **2.1×** (`coregex`) |
| 7 | `Match` literal-free `\s+` (`\w{5}\s+\w{5}\s+\w{5}\s+\w{5}`) | **1,071** | 319 | 493 | 39 | 38 | 24 | **2.2×** (`go-re2`) |
| 8 | `FindSubmatch` log parse (`ERROR func ([A-Za-z_]+)\(([^)]+)\)`) | **97,952** | 82 | 472 | 99,775* | 96,719 | 957 | **~1.0×** (`stdlib`/`grafana`) |
| 9 | `FindAllIndex` dense 1,100 hits (`[0-9]+\.[0-9]+ms`) | **3,745** | 1,709 | 305 | 78 | 76 | — | **2.2×** (`coregex`) |
| 10 | `ReplaceAllString` 1,100 repls (`user=[a-z]+`) | **2,077** | 882 | 369 | 356 | 331 | — | **2.4×** (`coregex`) |

*\*On #8, `ggrep/regexp`, `grafana/regexp`, and Go stdlib `regexp` all run within ~2% of each other (~97–100 GB/s), bounded by `bytes.Index("ERROR func ")`.*

### Single-Core SIMD, Lazy DFA & Lookbehind Microbenchmarks (macOS ARM64 NEON, 1 MB buffer)

| Kernel | Throughput |
|---|---|
| `CountByte` (NEON newline counter) | **120.9 GB/s** |
| `IndexByte` (NEON memchr) | **107.7 GB/s** |
| `PrefilterRegex` (`func [A-Za-z_]+\(`) | **54.2 GB/s** |
| `Memmem` (two-rare-bytes SIMD) | **54.1 GB/s** |
| `MemmemCaseFold` (ASCII `-i` SIMD) | **35.7 GB/s** |
| `Teddy` (3-byte multi-pattern SIMD) | **14.6 GB/s** |
| `LazyDFA` (`\w{5}\s+...`, ASCII / Unicode) | **2.14 GB/s / 2.12 GB/s** (~55× Go `regexp`) |
| `backref` fixed-length lookbehind (`(?<=prefix_)[0-9]+`, 522 B line) | **3.40 GB/s** Match / **3.22 GB/s** FindIndex (`153 ns/op` / `162 ns/op`, **1,114×** vs variable-length `180.4 µs/op`) |

---

## 2. Windows x86-64 (AMD Ryzen Threadripper PRO 7965WX, AVX-512, 1 core)

Same workloads and library versions (`-benchtime=250ms`). Throughput in **MB/s** (higher is better):

| # | Workload (Pattern) | **`ggrep/regexp`** | `coregex` | `go-re2` | `grafana` | `stdlib` | `regexp2` | vs Best Other |
|---|---|---:|---:|---:|---:|---:|---:|---|
| 1 | `Match` literal (`Sherlock Holmes`) | **105,862** | 54,348 | 6,089 | 101,745 | 101,057 | 799 | **~1.0×** (`grafana`) |
| 2 | `Match` case-insensitive (`(?i)Sherlock Holmes`) | **54,754** | 15,338 | 502 | 52 | 52 | 778 | **3.57×** (`coregex`) |
| 3 | `FindIndex` alternation (`PANIC\|FATAL\|ERROR\|CRASH`) | **27,883** | 15,267 | 535 | 27 | 25 | 162 | **1.83×** (`coregex`) |
| 4 | `FindIndex` prefixed regex (`func [A-Za-z_]+\(`) | **105,123** | 78,446 | 6,205 | 99,107 | 98,894 | 681 | **1.06×** (`grafana`) |
| 5 | `FindIndex` inner literal (`[A-Za-z]+ Holmes`) | **67,509** | 2,345 | 530 | 55 | 54 | 19 | **28.8×** (`coregex`) |
| 6 | `Match` literal-free single-line (`[A-Z]{5} [a-z]{4} [A-Za-z]{16}`) | **1,852** | 668 | 498 | 74 | 76 | 137 | **2.77×** (`coregex`) |
| 7 | `Match` literal-free `\s+` (`\w{5}\s+\w{5}\s+\w{5}\s+\w{5}`) | **1,024** | 295 | 505 | 31 | 30 | 22 | **2.03×** (`go-re2`) |
| 8 | `FindSubmatch` log parse (`ERROR func ([A-Za-z_]+)\(([^)]+)\)`) | **94,350** | 61 | 513 | 93,914 | 94,623 | 855 | **~1.0×** (`stdlib`) |
| 9 | `FindAllIndex` dense 1,100 hits (`[0-9]+\.[0-9]+ms`) | **1,679** | 1,036 | 270 | 52 | 64 | — | **1.62×** (`coregex`) |
| 10 | `ReplaceAllString` 1,100 repls (`user=[a-z]+`) | **1,659** | 167 | 102 | 84 | 83 | — | **9.93×** (`coregex`) |

### Single-Core SIMD & Lazy DFA Microbenchmarks (Windows AMD64 runtime AVX-512, 1 MB buffer)

| Kernel | Throughput | vs AVX2 / stdlib |
|---|---|---|
| `IndexByte` (AVX-512 ZMM, 128B unroll) | **145.3 GB/s** | +19.0% (vs stdlib 125.5 GB/s) |
| `CountByte` (AVX-512 ZMM + `POPCNTQ`) | **135.5 GB/s** | +52.6% (vs stdlib 88.8 GB/s) |
| `PrefilterRegex` (`func [A-Za-z_]+\(`) | **71.0 GB/s** | +33.0% (vs AVX2 53.4 GB/s) |
| `Memmem` (two-rare-bytes AVX-512) | **67.5 GB/s** | +65.9% (vs AVX2 40.7 GB/s) |
| `MemmemCaseFold` (ASCII `-i` AVX-512) | **55.5 GB/s** | +35.7% (vs AVX2 40.9 GB/s) |
| `Teddy` (3-byte multi-pattern AVX-512) | **28.6 GB/s** | +19.2% (vs AVX2 24.0 GB/s) |
| `LazyDFA` (`\w{5}\s+...`, ASCII / Unicode) | **1.93 GB/s / 1.91 GB/s** | (~59× Go `regexp` ASCII `32.5 MB/s`) |

## Running Locally

```bash
# SIMD, matcher, Lazy DFA, backref, and ggrep/regexp microbenchmarks
make bench

# ggrep/regexp vs Go regex ecosystem comparison (isolated sub-module in bench/regexp/)
make bench-regexp-ecosystem
```
