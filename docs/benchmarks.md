# ggrep Benchmarks

Complete benchmark methodology, hardware environment, and reproducible results comparing `ggrep` against `ripgrep 16.0.0`, and `github.com/ironpark/ggrep/regexp` against Go's standard library `regexp` and major Go regex alternatives (`coregex`, `wasilibs/go-re2`, `grafana/regexp`, `dlclark/regexp2`).

## Machine & Environment

| Item | Spec |
|---|---|
| **Machine** | Mac Studio (`Mac17,15`) |
| **CPU** | Apple M5 Ultra — 30 cores (10 Super + 20 Performance), ARM64 NEON |
| **Memory** | 96 GB Unified Memory |
| **OS** | macOS 27.3 (Build `26C62`, Darwin 27.3.0 `arm64`, APFS) |
| **Go Toolchain** | `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`) |
| **CLI Baseline** | `ripgrep 16.0.0` (`+pcre2`, `simd(compile):+NEON`, `simd(runtime):+NEON`) |
| **Methodology** | [`BurntSushi/ripgrep/benchsuite`](https://github.com/BurntSushi/ripgrep/tree/master/benchsuite) — 1 warmup + 3 timed runs (mean in seconds, warm page cache) |

Every single CLI benchmark produced **100% identical line counts** between `rg` and `ggrep`.

![ggrep vs ripgrep 16.0.0 Corpus Benchmarks](assets/bench-cli-vs-ripgrep.svg)

> **How to read the single-file tables.** `rg` searches one file on one thread no matter what `-j` says (`rg -j1` and `rg -j12` both take ~2.09s on `subtitles_en_no_literal`). `ggrep` splits a large file across all cores. The **`ggrep -j1`** column is the fair per-core comparison; the **`ggrep`** column is the default, all-core result.

---

## 1. OpenSubtitles English — `en.sample.txt` (1.5 GB, 55,000,000 lines)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep -j1` (1 core) | `ggrep` (all cores) | vs `rg` |
|---|---|---:|---:|---:|---:|---:|
| `subtitles_en_literal` | `Sherlock Holmes` | 830 | 0.131s | **0.131s** | **0.037s** | **3.5×** |
| `subtitles_en_literal` (`-n`) | `Sherlock Holmes` | 830 | 0.155s | **0.125s** | **0.043s** | **3.6×** |
| `subtitles_en_literal_casei` | `-i 'Sherlock Holmes'` | 871 | 0.228s | **0.159s** | **0.038s** | **6.0×** |
| `subtitles_en_literal_casei` (`-n`) | `-ni 'Sherlock Holmes'` | 871 | 0.255s | **0.154s** | **0.043s** | **5.9×** |
| `subtitles_en_literal_word` | `-nw 'Sherlock Holmes'` | 830 | 0.158s | **0.123s** | **0.044s** | **3.6×** |
| `subtitles_en_alternate` | 5 Sherlock names | 1,094 | 0.229s | **0.199s** | **0.039s** | **5.9×** |
| `subtitles_en_alternate` (`-n`) | 5 Sherlock names | 1,094 | 0.254s | **0.197s** | **0.044s** | **5.8×** |
| `subtitles_en_alternate_casei` | `-ni` 5 Sherlock names | 1,136 | 0.419s | **0.336s** | **0.053s** | **7.9×** |
| `subtitles_en_surrounding_words` | `\w+\s+Holmes\s+\w+` | 483 | 0.158s | **0.126s** | **0.043s** | **3.7×** |
| `subtitles_en_no_literal` | `\w{5}\s+...` (7×, Unicode) | 22 | 2.086s | **0.595s** | **0.072s** | **29.0×** |
| `subtitles_en_no_literal` (ASCII) | `(?-u)\w{5}\s+...` (7×) | 22 | 1.962s | **0.556s** | **0.061s** | **32.2×** |

---

## 2. OpenSubtitles Russian — `ru.txt` (1.6 GB, UTF-8 Cyrillic)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep -j1` (1 core) | `ggrep` (all cores) | vs `rg` |
|---|---|---:|---:|---:|---:|---:|
| `subtitles_ru_literal` | `Шерлок Холмс` | 583 | 0.131s | **0.129s** | **0.039s** | **3.4×** |
| `subtitles_ru_literal` (`-n`) | `Шерлок Холмс` | 583 | 0.162s | **0.129s** | **0.046s** | **3.5×** |
| `subtitles_ru_literal_casei` | `-i 'Шерлок Холмс'` | 604 | 0.273s | **0.203s** | **0.042s** | **6.5×** |
| `subtitles_ru_literal_casei` (`-n`) | `-ni 'Шерлок Холмс'` | 604 | 0.297s | **0.203s** | **0.046s** | **6.5×** |
| `subtitles_ru_literal_word` | `-nw 'Шерлок Холмс'` | 579 | 0.159s | **0.129s** | **0.046s** | **3.5×** |
| `subtitles_ru_alternate` | 5 Cyrillic names | 691 | 0.342s | **0.258s** | **0.043s** | **8.0×** |
| `subtitles_ru_alternate` (`-n`) | 5 Cyrillic names | 691 | 0.370s | **0.265s** | **0.049s** | **7.6×** |
| `subtitles_ru_surrounding_words` | `\w+\s+Холмс\s+\w+` | 278 | 0.169s | **0.147s** | **0.045s** | **3.8×** |
| `subtitles_ru_alternate_casei` | `-ni` 5 Cyrillic names | 735 | 0.985s | **0.222s** | **0.047s** | **21.0×** |
| `subtitles_ru_no_literal` | `\w{5}\s+...` (7×, Unicode) | 41 | 2.215s | **1.013s** | **0.099s** | **22.4×** |

On a single core (`ggrep -j1`), `ggrep` matches or beats `rg 16.0.0` across all 21 English and Russian benchmarks — ~3.5× faster on English literal-free `no_literal` (lazy DFA with shift-DFA hot-state accelerator), ~2.2× on Russian `no_literal` (table DFA), and ~4.4× faster on Cyrillic case-insensitive alternation (`ru_alternate_casei`, fold-aware Teddy).

---

## 3. Linux Kernel Tree — `BurntSushi/linux` (79,353 files, ~1.2 GB text)

Both tools run across multiple cores here (one file per thread) and are bound by macOS VFS `open()`/`read()`/`close()` syscalls. Without cache, `ggrep` beats `rg 16.0.0` across all 11 benchmarks while matching all 79,353 files (`--files`) and every match count identically.

With opt-in `--cache` (repo-external `mmap` trigram + 4-gram Bloom index `v2` in `UserCacheDir/ggrep/v1`), cold-process CLI runs in `RefreshStrict` mode (including full 79,353-file `lstat` staleness verification) beat `rg 16.0.0` on all 11 benchmarks and run **4.2×–7.3× faster** on queries containing ≥ 3-byte literals.

| Index Metric (`BurntSushi/linux`, `v2`) | Measured |
|---|---|
| **Cold Build Time** (`--cache-rebuild`) | **3.88s** (79,353 files, ~1.2 GB text) |
| **On-Disk Index Size** (`.idx`, `0600`) | **146 MB** (~12% of text; hybrid delta-varint + bitset + 4-gram Bloom for files ≥ 32 KB) |
| **`Open` (`mmap` + snapshot)** | **0.54 ms** (zero-alloc) |
| **`Refresh(strict)`** (79,353 `lstat` + 5,130 dirs) | **61–79 ms** |
| **In-process `RefreshManual` search (`acpi_suspend_lowlevel`)** | **0.38 ms** (17 / 79,353 candidates) |

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep` | `ggrep --cache` | Speedup (uncached / cached) |
|---|---|---:|---:|---:|---:|---:|
| `linux_literal_default` | `PM_RESUME` | 39 | 0.789s | **0.715s** | **0.152s** | 1.10× / **5.2×** |
| `linux_literal` | `-n PM_RESUME` | 39 | 0.789s | **0.712s** | **0.120s** | 1.11× / **6.6×** |
| `linux_literal_casei` | `-ni PM_RESUME` | 536 | 0.796s | **0.711s** | **0.156s** | 1.12× / **5.1×** |
| `linux_re_literal_suffix` | `[A-Z]+_RESUME` | 2,160 | 0.793s | **0.713s** | **0.190s** | 1.11× / **4.2×** |
| `linux_word` | `-nw PM_RESUME` | 9 | 0.793s | **0.709s** | **0.108s** | 1.12× / **7.3×** |
| `linux_unicode_greek` | `\p{Greek}` | 105 | 0.806s | **0.713s** | 0.780s | **1.13×** / 1.03× |
| `linux_unicode_greek_casei` | `-i \p{Greek}` | 245 | 0.804s | **0.713s** | 0.764s | **1.13×** / 1.05× |
| `linux_unicode_word` | `\wAh` (Unicode / ASCII) | 247 / 233 | 0.804s / 0.796s | **0.714s / 0.712s** | 0.775s / 0.788s | **1.13× / 1.12×** |
| `linux_no_literal` | `\w{5}\s+...` (Unicode / ASCII) | 721 / 720 | 0.872s / 0.865s | **0.731s / 0.726s** | 0.805s / 0.792s | **1.19× / 1.19×** |
| `linux_alternates` | 4 PCI literal alternates | 140 | 0.796s | **0.712s** | **0.166s** | 1.12× / **4.8×** |
| `linux_alternates_casei` | `-i` 4 PCI alternates | 241 | 0.801s | **0.713s** | **0.137s** | 1.12× / **5.8×** |

---

## 4. `github.com/ironpark/ggrep/regexp` vs Go Regex Ecosystem

Head-to-head comparison on Apple M5 Ultra (`darwin/arm64`, Go 1.27.4 `GOEXPERIMENT=simd`, 1 core) against:
- **`coregx/coregex` `v0.12.30`** (pure-Go multi-engine: Lazy DFA, PikeVM, OnePass, Teddy, x86 AVX2 asm)
- **`wasilibs/go-re2` `v1.13.0`** (Google C++ RE2 compiled to WebAssembly via `wazero`)
- **`grafana/regexp` (`2026-11`)** (Grafana's stdlib `regexp` fork)
- **`dlclark/regexp2` `v1.12.0`** (.NET/PCRE backtracking engine; non-linear worst case)
- **Go stdlib `regexp` (`go1.27.4`)**

Workloads #1–#8 run on a 1.01 MB realistic log buffer (1 match at end); #9–#10 run on a 101 KB log buffer (1,100 dense matches, 1 per line). Throughput in **MB/s** (higher is better):

![ggrep/regexp vs Go Regex Ecosystem](assets/bench-regexp-ecosystem.svg)

<details>
<summary>Raw numbers table (MB/s)</summary>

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

</details>

---

## 5. Single-Core SIMD & Lazy DFA Microbenchmarks (1 MB buffer)

| Kernel | Throughput |
|---|---|
| `CountByte` (NEON newline counter) | **120.9 GB/s** |
| `IndexByte` (NEON memchr) | **107.7 GB/s** |
| `PrefilterRegex` (`func [A-Za-z_]+\(`) | **54.2 GB/s** |
| `Memmem` (two-rare-bytes SIMD) | **54.1 GB/s** |
| `MemmemCaseFold` (ASCII `-i` SIMD) | **35.7 GB/s** |
| `Teddy` (3-byte multi-pattern SIMD) | **14.6 GB/s** |
| `LazyDFA` (`\w{5}\s+...`, ASCII / Unicode) | **2.14 GB/s / 2.12 GB/s** (~55× Go `regexp`) |

---

## Running Locally

```bash
# Run unit tests + 38-case byte-for-byte parity tests against rg
make test

# Run SIMD, matcher, Lazy DFA, and ggrep/regexp microbenchmarks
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
