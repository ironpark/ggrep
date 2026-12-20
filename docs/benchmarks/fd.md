# Benchmarks: `gg --fd` vs `fd 10.5.2`

Comparison of `gg --fd` (uncached work-stealing walker + a shared `mmap` index `v3`) against `fd 10.5.2` (Homebrew) across **15 workloads** and **4 concurrency levels** on the Linux kernel source tree (`BurntSushi/linux`, 79,353 files, 5,130 directories, 56 symlinks).

← Back to [Benchmarks Index](../benchmarks.md)

Eligible directory searches use the [v3 cache](../cache.md) by default. The benchmark passes `--no-cache` and `--cache` explicitly so the two columns are independent of the configured default.

## Environment & Methodology

- **Machine**: Mac Studio (`Mac17,15`), Apple M5 Ultra (30 cores), 96 GB, macOS 27.3 (`darwin/arm64`, APFS)
- **Baseline**: `fd 10.5.2` (Rust, Homebrew bottle)
- **Go Toolchain**: `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`)
- **Methodology**: Reproducible suite via `make bench-fd` ([`bench/bench_fd.py`](../../bench/bench_fd.py)) — 1 warmup + 7 timed runs (median in ms, warm page cache). Entry counts agreed with `fd` for all 15 uncached and 14 cached workloads. The script skips the cached `-HI` case.

![gg --fd vs fd 10.5.2 Benchmarks](../assets/bench-fd-vs-fd.svg)

---

## 1. Linux Kernel Tree (`BurntSushi/linux`, 15 Workloads, all cores)

In the cached runs, `gg --fd` reuses the exact same repo-external `mmap` index (`v3`, with `FlagSymlink`) as `gg --cache`, verifying all 5,130 directory `mtime`/`ctime`/`inode`s and `.gitignore` SHA-256 hashes in ~3–5 ms (skipping 79,353 per-file `lstat` calls) and beating `fd 10.5.2` by **1.78×–5.67×** across the 14 default-scope workloads.

| # | Workload | Entries | `fd 10.5.2` | `gg --fd --no-cache` | `gg --fd --cache` | Speedup (uncached / cached) |
|---|---|---:|---:|---:|---:|---:|
| 1 | All default entries (`.`) | 84,538 | 73.7 ms | 80.6 ms | **16.7 ms** | 0.91× / **4.40×** |
| 2 | Single extension (`-e c -t f .`) | 32,302 | 72.7 ms | 82.0 ms | **14.6 ms** | 0.89× / **4.98×** |
| 3 | Multi-extension (`-e c -e h -t f .`) | 55,913 | 74.5 ms | 81.0 ms | **15.6 ms** | 0.90× / **4.79×** |
| 4 | Basename regex (`suspend`, smart-case) | 46 | 71.7 ms | 79.2 ms | **13.0 ms** | 0.93× / **5.50×** |
| 5 | Case-sensitive regex (`-s Kconfig`) | 1,719 | 72.3 ms | 79.5 ms | **12.8 ms** | 0.93× / **5.67×** |
| 6 | Fixed-string (`-F Makefile`) | 2,862 | 71.5 ms | 79.5 ms | **12.7 ms** | 0.92× / **5.64×** |
| 7 | Full-path regex (`-p 'drivers/gpu/.*\.c$'`) | 2,866 | 72.7 ms | 80.1 ms | **18.1 ms** | 0.92× / **4.02×** |
| 8 | Glob (`-g '*.h'`) | 23,623 | 73.1 ms | 79.1 ms | **14.5 ms** | 0.92× / **5.05×** |
| 9 | Exclude dirs (`-E drivers -E arch .`) | 31,374 | 34.9 ms | 34.9 ms | **16.2 ms** | **1.03×** / **2.16×** |
| 10 | Multi-pattern AND (`dma --and '\.c$'`) | 387 | 73.4 ms | 81.5 ms | **14.4 ms** | 0.90× / **5.08×** |
| 11 | Unrestricted (`-HI .`) | 84,599 | **69.6 ms** | 76.9 ms | —* | 0.91× / — |
| 12 | Directories only (`-t d .`) | 5,129 | 73.5 ms | 78.8 ms | **13.1 ms** | 0.92× / **5.59×** |
| 13 | Symlinks only (`-t l .`) | 56 | 71.4 ms | 78.6 ms | **13.1 ms** | 0.92× / **5.44×** |
| 14 | Size filter (`-t f -S +100k .`) | 1,148 | 176.6 ms | 97.3 ms | **57.0 ms** | **1.82×** / **3.10×** |
| 15 | Max depth (`-d 3 .`) | 17,258 | 24.5 ms | 15.8 ms | **13.7 ms** | **1.51×** / **1.78×** |

*\*`-HI` uses a separate `(Hidden: true, NoIgnore: true)` index scope; the default `--cache` index shares the default `gg --cache` scope.*

## 2. Uncached Concurrency Scaling (`-j 1` / `-j 4` / `-j 8` / `-j 16`, default `.`)

| Concurrency | `fd 10.5.2` | `gg --fd --no-cache` | Speedup (`fd / gg`) |
|---|---:|---:|---:|
| `-j 1` (single core) | 181.3 ms | **148.0 ms** | **1.22×** |
| `-j 4` | 117.9 ms | **95.4 ms** | **1.24×** |
| `-j 8` | 93.7 ms | **86.6 ms** | **1.08×** |
| `-j 16` | **81.2 ms** | 81.5 ms | **1.00×** |

### Analysis
- **Shared index.** `WalkCachedTree` validates all `IgnoreTable` SHA-256 hashes and all 5,130 `DirTable` entries in parallel (~3–5 ms), then streams `FileTable` (including `FlagSymlink`) and `DirTable` directly from `mmap` `SecPathBlob` (~2–4 ms) with zero `ReadDir` syscalls. A failed directory or ignore check triggers a live walk. Size and time filters can still read individual file metadata.
- **1–16 Core Uncached Scaling**: `gg --fd` beats `fd 10.5.2` at **-j 1 (1.22×)**, **-j 4 (1.24×)**, and **-j 8 (1.08×)**, and ties at **-j 16 (1.00×)**, driven by per-worker work-stealing deques, zero-alloc `.gitignore` matching (`Scope.MatchSplit`: `0 B/op, 0 allocs/op`), and `walker.DirSlab` (zero-alloc `syscall.Getdents` on Linux).
- **Filtered & Pruned Searches (Uncached)**: `gg --fd` beats `fd 10.5.2` on `-t f -S +100k` (**1.82×**), `-d 3` (**1.51×**), and `-E drivers -E arch` (**1.03×**).

## Running Locally

```bash
make benchsuite-download
make bench-fd
```
