# ggrep Benchmarks

Complete benchmark methodology, hardware environment, and reproducible results comparing `ggrep` against `ripgrep 16.0.0`, and `github.com/ironpark/ggrep/regexp` against Go's standard library `regexp` and major Go regex alternatives (`coregex`, `wasilibs/go-re2`, `grafana/regexp`, `dlclark/regexp2`).

## Machine & Environment

| Item | macOS (ARM64 NEON) | Windows (AMD64 AVX2) |
|---|---|---|
| **Machine** | Mac Studio (`Mac17,15`) | Workstation (x86-64) |
| **CPU** | Apple M5 Ultra — 30 cores (10 Super + 20 Performance), ARM64 NEON | AMD Ryzen Threadripper PRO 7965WX — 24 cores / 48 threads, AMD64 AVX2 |
| **Memory** | 96 GB Unified Memory | 255.5 GB |
| **OS** | macOS 27.3 (Build `26C62`, Darwin 27.3.0 `arm64`, APFS) | Windows 11 Pro (`10.0.26300`, `amd64`, NTFS) |
| **Go Toolchain** | `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`) | `go1.27.1 windows/amd64` (`GOEXPERIMENT=simd`) |
| **CLI Baseline** | `ripgrep 16.0.0` (`+pcre2`, `simd(compile):+NEON`, `simd(runtime):+NEON`) | `ripgrep 16.0.0` (`+pcre2`, `simd(compile):+SSE2,-SSSE3,-AVX2`, `simd(runtime):+SSE2,+SSSE3,+AVX2`) |
| **Methodology** | [`BurntSushi/ripgrep/benchsuite`](https://github.com/BurntSushi/ripgrep/tree/master/benchsuite) — 1 warmup + 3 timed runs (mean in seconds, warm page cache) | Same — 1 warmup + 3 timed runs (mean in seconds, warm page cache) |

Every single CLI benchmark on both platforms produced **100% identical line counts** between `rg` and `ggrep` (including `ggrep -j1` and `ggrep --cache`). Sections 1–5 show the **macOS ARM64 (Apple M5 Ultra)** baseline; Section 6 adds the **Windows AMD64 (Threadripper PRO 7965WX)** results.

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
| `backref` fixed-length lookbehind (`(?<=prefix_)[0-9]+`, 522 B line) | **121.7 MB/s** (`4.29 µs/op`, **126×** vs variable-length `542.6 µs/op`) |

### 5.1 Multi-Call Modes vs System Tools (`BurntSushi/linux`, 79,353 files, macOS ARM64)

Measured on Apple M5 Ultra (1 warmup + 5 timed runs, median in ms, warm page cache; identical line counts across every pair):

| Workload | Lines | System Tool | `gg` | Speedup |
|---|---:|---:|---:|---:|
| `--find -name '*.c' -type f` (zero-stat `d_type` + parallel) | 32,303 | 246.4 ms (`/usr/bin/find`) | **74.3 ms** | **3.3×** |
| `--find` (all entries) | 84,600 | 226.0 ms (`/usr/bin/find`) | **74.8 ms** | **3.0×** |
| `--find -type f -size +100k` (lazy `lstat` + parallel) | 1,107 | 218.7 ms (`/usr/bin/find`) | **103.7 ms** | **2.1×** |
| `--grep -rn PM_RESUME` | 39 | 7,122.7 ms (`/usr/bin/grep`) | **713.5 ms** | **10.0×** |

---

## 6. Windows x86-64 Results (AMD Ryzen Threadripper PRO 7965WX, AVX2 / AVX-512)

Measured on Windows 11 Pro (`10.0.26300`, NTFS), Go `1.27.1 windows/amd64` (`GOEXPERIMENT=simd`, runtime AVX-512 with automatic AVX2/SSE2/scalar fallback), against `ripgrep 16.0.0` (Windows MSVC, runtime AVX2). Includes Windows read-only `MapViewOfFile` mmap for both file search and the trigram index (immutable generation files + atomic `.head` pointer), per-directory `ReadDir` batch `RefreshStrict` scanning on NTFS (with slash-normalized `FileTable` sorting), and runtime AVX-512 byte-search kernels. *(Sections 6.1–6.2 were measured with AVX2 at `33a9b5e`; Sections 6.3 `--cache`/`RefreshStrict`, 6.4, and 6.5 reflect the batch `RefreshStrict` + AVX-512 updates.)*

Every CLI benchmark produced **100% identical line counts** across `rg 16.0.0`, `ggrep -j1`, `ggrep`, and `ggrep --cache`.

### 6.1 OpenSubtitles English — `en.sample.txt` (1.51 GiB, 55,000,000 lines)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep -j1` (1 core) | `ggrep` (all cores) | vs `rg` |
|---|---|---:|---:|---:|---:|---:|
| `subtitles_en_literal` | `Sherlock Holmes` | 830 | 0.543s | 0.562s | **0.283s** | **1.9×** |
| `subtitles_en_literal` (`-n`) | `Sherlock Holmes` | 830 | 0.576s | 0.593s | **0.291s** | **2.0×** |
| `subtitles_en_literal_casei` | `-i 'Sherlock Holmes'` | 871 | 0.646s | 0.588s | **0.274s** | **2.4×** |
| `subtitles_en_literal_casei` (`-n`) | `-ni 'Sherlock Holmes'` | 871 | 0.679s | 0.628s | **0.281s** | **2.4×** |
| `subtitles_en_literal_word` | `-nw 'Sherlock Holmes'` | 830 | 0.580s | 0.591s | **0.286s** | **2.0×** |
| `subtitles_en_alternate` | 5 Sherlock names | 1,094 | 0.642s | 0.676s | **0.272s** | **2.4×** |
| `subtitles_en_alternate` (`-n`) | 5 Sherlock names | 1,094 | 0.677s | 0.709s | **0.286s** | **2.4×** |
| `subtitles_en_alternate_casei` | `-ni` 5 Sherlock names | 1,136 | 0.897s | 0.865s | **0.289s** | **3.1×** |
| `subtitles_en_surrounding_words` | `\w+\s+Holmes\s+\w+` | 483 | 0.590s | 0.606s | **0.291s** | **2.0×** |
| `subtitles_en_no_literal` | `\w{5}\s+...` (7×, Unicode) | 22 | 2.510s | 1.302s | **0.325s** | **7.7×** |
| `subtitles_en_no_literal` (ASCII) | `(?-u)\w{5}\s+...` (7×) | 22 | 2.509s | 1.252s | **0.312s** | **8.0×** |

### 6.2 OpenSubtitles Russian — `ru.txt` (1.60 GiB, UTF-8 Cyrillic)

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep -j1` (1 core) | `ggrep` (all cores) | vs `rg` |
|---|---|---:|---:|---:|---:|---:|
| `subtitles_ru_literal` | `Шерлок Холмс` | 583 | 0.574s | 0.597s | **0.299s** | **1.9×** |
| `subtitles_ru_literal` (`-n`) | `Шерлок Холмс` | 583 | 0.612s | 0.624s | **0.306s** | **2.0×** |
| `subtitles_ru_literal_casei` | `-i 'Шерлок Холмс'` | 604 | 0.751s | 0.706s | **0.288s** | **2.6×** |
| `subtitles_ru_literal_casei` (`-n`) | `-ni 'Шерлок Холмс'` | 604 | 0.789s | 0.744s | **0.302s** | **2.6×** |
| `subtitles_ru_literal_word` | `-nw 'Шерлок Холмс'` | 579 | 0.624s | 0.624s | **0.309s** | **2.0×** |
| `subtitles_ru_alternate` | 5 Cyrillic names | 691 | 0.799s | 0.740s | **0.290s** | **2.8×** |
| `subtitles_ru_alternate` (`-n`) | 5 Cyrillic names | 691 | 0.836s | 0.784s | **0.300s** | **2.8×** |
| `subtitles_ru_surrounding_words` | `\w+\s+Холмс\s+\w+` | 278 | 0.634s | 0.630s | **0.302s** | **2.1×** |
| `subtitles_ru_alternate_casei` | `-ni` 5 Cyrillic names | 735 | 1.534s | 0.755s | **0.311s** | **4.9×** |
| `subtitles_ru_no_literal` | `\w{5}\s+...` (7×, Unicode) | 41 | 2.615s | 2.182s | **0.381s** | **6.9×** |

On Windows, single-file mmap scans for both `rg` and `ggrep` include ~0.25–0.55s of NT page-table setup/teardown overhead on 1.5–1.6 GiB files. With intra-file parallelism, `ggrep` beats `rg 16.0.0` across all 21 English and Russian benchmarks (**1.9×–8.0×**), and even on a single core (`-j1`) beats `rg` on case-insensitive literals, Cyrillic alternations (~2.0× on `ru_alternate_casei`), and literal-free regexes (~1.9–2.0× on English `no_literal`).

### 6.3 Linux Kernel Tree — `BurntSushi/linux` (79,350 files on NTFS)

> Extracted via `git archive` skipping the 3 Windows reserved device names (`drivers/gpu/drm/nouveau/nvkm/subdev/i2c/aux.c`, `aux.h`, `include/soc/arc/aux.h`) and symlinks; `rg --files` and `gg --files` both report **79,350** files identically.

Without cache, `ggrep` beats `rg 16.0.0` on all 13 benchmarks (**1.13×–1.37×**). With batched per-directory `ReadDir` `RefreshStrict` (~**58.9 ms** for 79,350 files + 5,130 dirs on NTFS — down from `344.9 ms` with per-file `lstat`, beating macOS APFS `61–79 ms`), **`ggrep --cache` beats `rg 16.0.0` on all 13/13 benchmarks** (**3.67×–5.09×** on queries with ≥ 3-byte literals, **1.02×–1.21×** even on non-pruned queries).

| Index Metric (`BurntSushi/linux`, `v2`, Windows `mmap`) | Measured |
|---|---|
| **Build Time** (`--cache-rebuild`, warm OS cache) | **5.39s** (79,350 files) |
| **On-Disk Index Size** (`.g*.idx`, `0600`) | **146.9 MiB** (153,995,688 bytes; 241,826 trigrams) |
| **`Open` (`MapViewOfFile` + snapshot)** | **1.13 ms** (~8 KB/open alloc; zero heap copy) |
| **`Refresh(strict)`** (5,130 dirs batched `ReadDir` covering 79,350 files, NTFS) | **58.9 ms** *(down from 344.9 ms per-file `lstat`)* |
| **In-process `RefreshManual` search (`acpi_suspend_lowlevel`)** | **1.35 ms** (14 matches) |

| Benchmark | Pattern | Lines | `rg 16.0.0` | `ggrep` | `ggrep --cache` | Speedup (uncached / cached) |
|---|---|---:|---:|---:|---:|---:|
| `linux_literal_default` | `PM_RESUME` | 39 | 0.573s | 0.506s | **0.119s** | **1.13×** / **4.82×** |
| `linux_literal` | `-n PM_RESUME` | 39 | 0.577s | 0.499s | **0.115s** | **1.16×** / **5.02×** |
| `linux_literal_casei` | `-ni PM_RESUME` | 536 | 0.576s | 0.499s | **0.118s** | **1.15×** / **4.88×** |
| `linux_re_literal_suffix` | `[A-Z]+_RESUME` | 2,160 | 0.576s | 0.505s | **0.157s** | **1.14×** / **3.67×** |
| `linux_word` | `-nw PM_RESUME` | 9 | 0.575s | 0.499s | **0.113s** | **1.15×** / **5.09×** |
| `linux_unicode_greek` | `\p{Greek}` | 105 | 0.682s | **0.502s** | 0.566s | **1.36×** / **1.20×** |
| `linux_unicode_greek_casei` | `-i \p{Greek}` | 245 | 0.684s | **0.499s** | 0.566s | **1.37×** / **1.21×** |
| `linux_unicode_word` (Unicode) | `\wAh` | 247 | 0.573s | **0.497s** | 0.563s | **1.15×** / **1.02×** |
| `linux_unicode_word` (ASCII) | `(?-u)\wAh` | 233 | 0.576s | **0.499s** | 0.563s | **1.15×** / **1.02×** |
| `linux_no_literal` (Unicode) | `\w{5}\s+...` (5×) | 721 | 0.686s | **0.575s** | 0.603s | **1.19×** / **1.14×** |
| `linux_no_literal` (ASCII) | `(?-u)\w{5}\s+...` (5×) | 720 | 0.680s | **0.513s** | 0.587s | **1.33×** / **1.16×** |
| `linux_alternates` | 4 PCI literal alternates | 140 | 0.574s | 0.501s | **0.139s** | **1.15×** / **4.13×** |
| `linux_alternates_casei` | `-i` 4 PCI alternates | 241 | 0.587s | 0.498s | **0.132s** | **1.18×** / **4.45×** |

### 6.4 `github.com/ironpark/ggrep/regexp` vs Go Regex Ecosystem (runtime AVX-512, 1 core)

Same workloads and library versions as Section 4, run on Windows 11 / Threadripper PRO 7965WX (`-benchtime=250ms`). Throughput in **MB/s** (higher is better):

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

### 6.5 Single-Core SIMD & Lazy DFA Microbenchmarks (1 MB buffer, runtime AVX-512)

| Kernel | Throughput | vs AVX2 / stdlib |
|---|---|---|
| `IndexByte` (AVX-512 ZMM, 128B unroll) | **145.3 GB/s** | +19.0% (vs stdlib 125.5 GB/s) |
| `CountByte` (AVX-512 ZMM + `POPCNTQ`) | **135.5 GB/s** | +52.6% (vs stdlib 88.8 GB/s) |
| `PrefilterRegex` (`func [A-Za-z_]+\(`) | **71.0 GB/s** | +33.0% (vs AVX2 53.4 GB/s) |
| `Memmem` (two-rare-bytes AVX-512) | **67.5 GB/s** | +65.9% (vs AVX2 40.7 GB/s) |
| `MemmemCaseFold` (ASCII `-i` AVX-512) | **55.5 GB/s** | +35.7% (vs AVX2 40.9 GB/s) |
| `Teddy` (3-byte multi-pattern AVX-512) | **28.6 GB/s** | +19.2% (vs AVX2 24.0 GB/s) |
| `LazyDFA` (`\w{5}\s+...`, ASCII / Unicode) | **1.93 GB/s / 1.91 GB/s** | (~59× Go `regexp` ASCII `32.5 MB/s`) |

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
