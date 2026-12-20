# Benchmarks: `gg` vs `ripgrep 16.0.0` (`rg`)

Complete corpus benchmark results comparing `gg` (`ggrep`) against `ripgrep 16.0.0` on macOS (ARM64 NEON) and Windows (AMD64 AVX-512 / AVX2), including historical v2 index measurements.

← Back to [Benchmarks Index](../benchmarks.md)

**Current behavior.** Eligible directory searches now use [index v3](../trigram-index-design.md) by default. See the [v3 measurements](../cache.md#benchmarks) for build time, candidate counts and paired CLI runs. The README overview reflects all 19 macOS Linux-tree queries ([13 official](#13-linux-kernel-tree-with-index-v3) + [6 extended](#14-extended-workloads--l--c---files--p--z-b-regex) with index v3). The historical v2 tables are kept below for reference. Single-file searches bypass the index.

## Machine & Environment

| Item | macOS (ARM64 NEON) | Windows (AMD64 AVX-512 / AVX2) |
|---|---|---|
| **Machine** | Mac Studio (`Mac17,15`) | Workstation (x86-64) |
| **CPU** | Apple M5 Ultra — 30 cores (10 Super + 20 Performance), ARM64 NEON | AMD Ryzen Threadripper PRO 7965WX — 24 cores / 48 threads, AVX-512 / AVX2 |
| **Memory** | 96 GB Unified Memory | 255.5 GB |
| **OS** | macOS 27.3 (Build `26C62`, Darwin 27.3.0 `arm64`, APFS) | Windows 11 Pro (`10.0.26300`, `amd64`, NTFS) |
| **Go Toolchain** | `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`) | `go1.27.1 windows/amd64` (`GOEXPERIMENT=simd`) |
| **CLI Baseline** | `ripgrep 16.0.0` (`+pcre2`, `simd(compile):+NEON`, `simd(runtime):+NEON`) | `ripgrep 16.0.0` (`+pcre2`, `simd(compile):+SSE2,-SSSE3,-AVX2`, `simd(runtime):+SSE2,+SSSE3,+AVX2`) |
| **Methodology** | [`BurntSushi/ripgrep/benchsuite`](https://github.com/BurntSushi/ripgrep/tree/master/benchsuite) — 1 warmup + 3 timed runs (mean in seconds, warm page cache) | Same — 1 warmup + 3 timed runs (mean in seconds, warm page cache) |

Every single CLI benchmark on both platforms produced **100% identical line counts** between `rg` and `ggrep` (including `ggrep -j1` and `ggrep --cache`).

![ggrep vs ripgrep 16.0.0 Corpus Benchmarks](../assets/bench-cli-vs-ripgrep.svg)

> **How to read the single-file tables.** `rg` searches one file on one thread no matter what `-j` says (`rg -j1` and `rg -j12` both take ~2.09s on `subtitles_en_no_literal`). `ggrep` splits a large file across all cores. The **`ggrep -j1`** column is the fair per-core comparison; the **`ggrep`** column is the default, all-core result.

---

## 1. macOS ARM64 (Apple M5 Ultra, NEON)

### 1.1 OpenSubtitles English — `en.sample.txt` (1.5 GB, 55,000,000 lines)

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

### 1.2 OpenSubtitles Russian — `ru.txt` (1.6 GB, UTF-8 Cyrillic)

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

### 1.3 Linux kernel tree with index v3

Across the 13 official `BurntSushi/ripgrep` Linux kernel queries, `gg --rg` averaged **1.04× uncached** and **2.91× cached** relative to `rg 16.0.0`. Combined with the 6 extended Linux-tree workloads in [Section 1.4](#14-extended-workloads--l--c---files--p--z-b-regex) (19 queries total), the geometric mean is **1.05× uncached** and **3.32× cached** (shown in the README overview). All comparisons returned identical output after sorting.

We ran `gg` at `f505c44` from the root of `BurntSushi/linux` at `84e57d292203`. The 11 [Linux benchmarks](../../benchsuite/benchsuite) include two patterns with separate ASCII variants. Each command used `--no-config`, the arguments below and an explicit `.` search path. After one warmup per command, we rotated the command order over three timed runs. Times are means in milliseconds and exclude index construction.

| Arguments | Lines | `rg` | `gg --rg --no-cache` | `gg --rg --cache` |
|---|---:|---:|---:|---:|
| `PM_RESUME` | 39 | 894.0 | 880.8 | 113.8 |
| `-n PM_RESUME` | 39 | 891.1 | 868.5 | 112.4 |
| `-n -i PM_RESUME` | 536 | 885.3 | 842.5 | 115.4 |
| `-n [A-Z]+_RESUME` | 2,160 | 875.1 | 841.1 | 160.4 |
| `-n -w PM_RESUME` | 9 | 898.2 | 878.9 | 119.1 |
| `-n \p{Greek}` | 105 | 897.4 | 874.1 | 880.3 |
| `-n -i \p{Greek}` | 245 | 900.0 | 874.2 | 893.2 |
| `-n \wAh` | 247 | 888.6 | 851.1 | 859.6 |
| `-n (?-u)\wAh` | 233 | 883.5 | 867.7 | 865.6 |
| `-n \w{5}\s+\w{5}\s+\w{5}\s+\w{5}\s+\w{5}` | 721 | 963.9 | 878.3 | 872.2 |
| `-n (?-u)\w{5}\s+\w{5}\s+\w{5}\s+\w{5}\s+\w{5}` | 720 | 956.9 | 860.5 | 880.0 |
| `-n ERR_SYS\|PME_TURN_OFF\|LINK_REQ_RST\|CFG_BME_EVT` | 140 | 895.1 | 882.4 | 140.6 |
| `-n -i ERR_SYS\|PME_TURN_OFF\|LINK_REQ_RST\|CFG_BME_EVT` | 241 | 900.0 | 859.0 | 136.3 |

### 1.4 Extended Workloads (`-l`, `-c`, `--files`, `-P`, `-z`, `\b` regex)

Beyond `BurntSushi/ripgrep`'s default benchsuite, [bench/bench_rg_ext.py](../../bench/bench_rg_ext.py) (`make bench-rg-ext`) tests output-mode fast paths (`-l`, `-c`, `--files`), `-P` extended regexes (positive lookbehind, positive lookahead, backreferences), word-bounded single-byte punctuation regexes (`\b[0-9]{4}-[0-9]{2}-[0-9]{2}\b`), and in-process `-z` gzip search. Measured on Apple M5 Ultra with `gg v0.9.2` against `ripgrep 16.0.0` (`+pcre2` JIT) and `bgrep 0.1.7` (median of 5–7 rotated runs, warm cache, `--no-config`, 100% identical line counts across all 18 workloads).

![ggrep Extended Workloads vs ripgrep 16.0.0 and bgrep 0.1.7](../assets/bench-rg-extended.svg)

#### Linux Kernel Tree (79,353 files) — `-l`, `-c`, `--files`, `-P`

| Workload | Lines | `rg 16.0.0` | `bgrep 0.1.7` | `gg --no-cache` | `gg --cache` | `gg` raw / cache vs `rg` | `gg` cache vs `bgrep` |
|---|---:|---:|---:|---:|---:|---:|---:|
| `-l EXPORT_SYMBOL` | 5,686 | 930.5 ms | 884.4 ms | **873.7 ms** | **131.4 ms** | 1.07× / **7.08×** | **6.73×** |
| `-c EXPORT_SYMBOL` | 5,686 | 923.9 ms | 862.9 ms | **851.7 ms** | **135.7 ms** | 1.08× / **6.81×** | **6.36×** |
| `--files` | 79,353 | 83.9 ms | 78.8 ms | 83.2 ms | **18.3 ms** | 1.01× / **4.59×** | **4.31×** |
| `-P '(?<=EXPORT_SYMBOL\()[a-z0-9_]+'` | 16,354 | 1207.3 ms | 858.1 ms | **846.6 ms** | **108.5 ms** | **1.43×** / **11.13×** | **7.91×** |
| `-P '[a-z_]+(?=_init\()'` | 72,516 | 978.8 ms | 878.2 ms | 916.1 ms | **316.8 ms** | 1.07× / **3.09×** | **2.77×** |
| `-P '([a-z]{5,})_\1'` | 2,130 | 955.6 ms | 1023.0 ms | 1196.7 ms | 988.0 ms | 0.80× / 0.97× | **1.04×** |
| **Geomean (6 extended Linux queries)** | — | — | — | — | — | **1.06×** / **4.41×** | **4.01×** |

#### Medium Tree (`linux/fs`, 2,139 files)

| Workload | Lines | `rg 16.0.0` | `bgrep 0.1.7` | `gg --no-cache` | `gg --cache` | `gg` raw / cache vs `rg` | `gg` cache vs `bgrep` |
|---|---:|---:|---:|---:|---:|---:|---:|
| literal `'static '` | 29,307 | 30.7 ms | 27.6 ms | 27.8 ms | **22.5 ms** | 1.10× / **1.37×** | **1.23×** |
| `-l 'static '` | 1,557 | 44.4 ms | 26.1 ms | 26.9 ms | **21.2 ms** | **1.65×** / **2.09×** | **1.23×** |
| `-c 'static '` | 1,557 | 45.9 ms | 27.0 ms | 27.4 ms | **21.8 ms** | **1.67×** / **2.11×** | **1.24×** |
| `mutex_lock\|spin_lock\|rcu_read_lock` | 5,875 | 30.1 ms | 28.3 ms | 29.4 ms | **15.0 ms** | 1.02× / **2.00×** | **1.88×** |
| `--files` | 2,139 | 9.4 ms | 5.6 ms | 6.8 ms | **4.9 ms** | **1.38×** / **1.92×** | **1.14×** |
| `-P '(?<=static int )[a-z_]+\('` | 5,659 | 37.6 ms | 32.5 ms | **32.1 ms** | **26.4 ms** | 1.17× / **1.43×** | **1.23×** |
| `-P '[a-z_]+(?=_init\()'` | 3,208 | 32.7 ms | 27.8 ms | **27.4 ms** | **17.1 ms** | 1.19× / **1.91×** | **1.63×** |
| `-P '([a-z]{4,})_\1'` | 424 | 34.5 ms | 39.8 ms | 53.8 ms | 36.6 ms | 0.64× / 0.94× | **1.09×** |
| **Geomean (8 `linux/fs` queries)** | — | — | — | — | — | **1.18×** / **1.67×** | **1.31×** |

#### Huge Single File (OpenSubtitles EN, 1.5 GB) & Compressed Search (`-z`, 150 `.c.gz` files)

| Workload | Lines | `rg 16.0.0` | `bgrep 0.1.7` | `gg` | vs `rg` | vs `bgrep` |
|---|---:|---:|---:|---:|---:|---:|
| EN 1.5 GB `\b[0-9]{4}-[0-9]{2}-[0-9]{2}\b` | 14 | 172.6 ms | 62.5 ms | **56.9 ms** | **3.03×** | **1.10×** |
| EN 1.5 GB `-P '\b([a-z]{5,}) \1\b'` | 5,498 | 6114.4 ms | 3590.9 ms | **1043.8 ms** | **5.86×** | **3.44×** |
| `-z 'static '` (150 `.c.gz`) | 2,197 | 67.2 ms | **11.5 ms** | 19.9 ms | **3.38×** | 0.58× |
| `-z 'inode_lock'` (150 `.c.gz`) | 49 | 67.6 ms | **11.6 ms** | 19.4 ms | **3.48×** | 0.60× |

### 1.5 Linux Kernel Tree (historical v2) — `BurntSushi/linux` (79,353 files, ~1.2 GB text)

Both tools run across multiple cores here (one file per thread) and are bound by macOS VFS `open()`/`read()`/`close()` syscalls. Without cache, `ggrep` beats `rg 16.0.0` across all 11 benchmarks while matching all 79,353 files (`--files`) and every match count identically.

In the original v2 runs, `--cache` included strict metadata checks in each new process. Queries with selective literals ran **4.2×–7.3×** faster than `rg 16.0.0`.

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

## 2. Windows x86-64 (AMD Ryzen Threadripper PRO 7965WX, AVX-512 / AVX2)

Measured on Windows 11 Pro (`10.0.26300`, NTFS), Go `1.27.1 windows/amd64` (`GOEXPERIMENT=simd`, runtime AVX-512 with automatic AVX2/SSE2/scalar fallback), against `ripgrep 16.0.0` (Windows MSVC, runtime AVX2). Includes Windows read-only `MapViewOfFile` mmap for both file search and the trigram index (immutable generation files + atomic `.head` pointer) and per-directory `ReadDir` batch `RefreshStrict` scanning on NTFS. *(Sections 2.1–2.2 were measured with AVX2 at `33a9b5e`; Section 2.3 reflects batch `RefreshStrict` + AVX-512.)*

### 2.1 OpenSubtitles English — `en.sample.txt` (1.51 GiB, 55,000,000 lines)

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

### 2.2 OpenSubtitles Russian — `ru.txt` (1.60 GiB, UTF-8 Cyrillic)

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

### 2.3 Linux Kernel Tree (historical v2) — `BurntSushi/linux` (79,350 files on NTFS)

> Extracted via `git archive` skipping the 3 Windows reserved device names (`aux.c`/`aux.h`) and symlinks; `rg --files` and `gg --files` both report **79,350** files identically.

With batched per-directory `ReadDir` `RefreshStrict` (**58.9 ms** for 79,350 files + 5,130 dirs on NTFS — down from `344.9 ms` with per-file `lstat`), **`ggrep --cache` beats `rg 16.0.0` on all 13/13 benchmarks** (**3.67×–5.09×** on queries with ≥ 3-byte literals, **1.02×–1.21×** even on non-pruned queries).

| Index Metric (`BurntSushi/linux`, `v2`, Windows `mmap`) | Measured |
|---|---|
| **Build Time** (`--cache-rebuild`, warm OS cache) | **5.39s** (79,350 files) |
| **On-Disk Index Size** (`.g*.idx`, `0600`) | **146.9 MiB** (153,995,688 bytes; 241,826 trigrams) |
| **`Open` (`MapViewOfFile` + snapshot)** | **1.13 ms** (~8 KB/open alloc; zero heap copy) |
| **`Refresh(strict)`** (5,130 dirs batched `ReadDir`, NTFS) | **58.9 ms** *(down from 344.9 ms per-file `lstat`)* |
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

## Running Locally

```bash
make benchsuite-download
GGREP_CACHE=0 make benchsuite-linux
GGREP_CACHE=1 make benchsuite-linux
make benchsuite-subtitles
make benchsuite-all
```
