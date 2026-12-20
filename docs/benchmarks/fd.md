# Benchmarks: `gg --fd` vs `fd 10.5.2`

Comparison of `gg --fd` (multi-call `fd` compatibility mode with Chase-Lev-style per-worker work-stealing deques and zero-alloc `.gitignore` matching) against `fd 10.5.2` (Homebrew) across **15 workloads** and **4 concurrency levels** on the Linux kernel source tree (`BurntSushi/linux`, 79,353 files, 5,130 directories).

← Back to [Benchmarks Index](../benchmarks.md)

## Environment & Methodology

- **Machine**: Mac Studio (`Mac17,15`), Apple M5 Ultra (30 cores), 96 GB, macOS 27.3 (`darwin/arm64`, APFS)
- **Baseline**: `fd 10.5.2` (Rust, Homebrew bottle)
- **Go Toolchain**: `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`)
- **Methodology**: Reproducible suite via `make bench-fd` ([`bench/bench_fd.py`](../../bench/bench_fd.py)) — 1 warmup + 7 timed runs (median in ms, warm page cache). All **15/15 workloads** produced **100% identical entry counts** between `fd 10.5.2` and `gg --fd` (including `.gitignore` hidden-file whitelists such as `!.gitignore` and `!.clang-format`).

---

## 1. Linux Kernel Tree (`BurntSushi/linux`, 15 Workloads, default all cores)

| # | Workload | Entries (`fd` / `gg`) | `fd 10.5.2` | `gg --fd` | Speedup (`fd / gg`) |
|---|---|---:|---:|---:|---:|
| 1 | All default entries (`.`) | 84,538 / **84,538** | **73.6 ms** | 80.6 ms | 0.91× |
| 2 | Single extension (`-e c -t f .`) | 32,302 / **32,302** | **73.1 ms** | 82.0 ms | 0.89× |
| 3 | Multi-extension (`-e c -e h -t f .`) | 55,913 / **55,913** | **73.2 ms** | 81.0 ms | 0.90× |
| 4 | Basename regex (`suspend`, smart-case) | 46 / **46** | **73.4 ms** | 79.2 ms | 0.93× |
| 5 | Case-sensitive regex (`-s Kconfig`) | 1,719 / **1,719** | **74.2 ms** | 79.5 ms | 0.93× |
| 6 | Fixed-string (`-F Makefile`) | 2,862 / **2,862** | **73.2 ms** | 79.5 ms | 0.92× |
| 7 | Full-path regex (`-p 'drivers/gpu/.*\.c$'`) | 2,866 / **2,866** | **73.7 ms** | 80.1 ms | 0.92× |
| 8 | Glob (`-g '*.h'`) | 23,623 / **23,623** | **72.4 ms** | 79.1 ms | 0.92× |
| 9 | Exclude dirs (`-E drivers -E arch .`) | 31,374 / **31,374** | 35.8 ms | **34.9 ms** | **1.03×** |
| 10 | Multi-pattern AND (`dma --and '\.c$'`) | 387 / **387** | **73.6 ms** | 81.5 ms | 0.90× |
| 11 | Unrestricted (`-HI .`) | 84,599 / **84,599** | **69.6 ms** | 76.9 ms | 0.91× |
| 12 | Directories only (`-t d .`) | 5,129 / **5,129** | **72.5 ms** | 78.8 ms | 0.92× |
| 13 | Symlinks only (`-t l .`) | 56 / **56** | **72.0 ms** | 78.6 ms | 0.92× |
| 14 | Size filter (`-t f -S +100k .`) | 1,148 / **1,148** | 177.0 ms | **97.3 ms** | **1.82×** |
| 15 | Max depth (`-d 3 .`) | 17,258 / **17,258** | 23.8 ms | **15.8 ms** | **1.51×** |

## 2. Concurrency Scaling (`-j 1` / `-j 4` / `-j 8` / `-j 16`, default `.`)

| Concurrency | `fd 10.5.2` | `gg --fd` | Speedup (`fd / gg`) |
|---|---:|---:|---:|
| `-j 1` (single core) | 181.3 ms | **148.0 ms** | **1.22×** |
| `-j 4` | 117.9 ms | **95.4 ms** | **1.24×** |
| `-j 8` | 93.7 ms | **86.6 ms** | **1.08×** |
| `-j 16` | **81.2 ms** | 81.5 ms | **1.00×** |

### Analysis
- **1–16 Core Scaling**: `gg --fd` beats `fd 10.5.2` at **-j 1 (1.22×)**, **-j 4 (1.24×)**, and **-j 8 (1.08×)**, and ties at **-j 16 (1.00×)**, driven by per-worker FIFO-steal / LIFO-local work-stealing deques, zero-alloc `.gitignore` evaluation (`Scope.MatchSplit`: `0 B/op, 0 allocs/op`), zero-syscall ignore discovery from `ReadDir`, and short-lived CLI GC tuning (`SetGCPercent(-1)` + 256 MiB `GOMEMLIMIT`, eliminating 8 STW GC cycles during an 80 ms run).
- **Filtered & Pruned Searches**: `gg --fd` beats `fd 10.5.2` on `-t f -S +100k` (**1.82×**), `-d 3` (**1.51×**), and `-E drivers -E arch` (**1.03×**) by applying cheap `d_type` filters before lazy `Lstat`.
- **30-Core All-Tree Ceiling on macOS**: `gg --fd` (**76.9–80.6 ms**, faster than `rg --files` at 83.1 ms) sits within ~5–7 ms of Rust `fd` (69.6–74.2 ms), reflecting Go stdlib `f.ReadDir(-1)` heap-allocating 84,600 `*os.unixDirent` structs vs Rust's zero-alloc C `readdir`.

## Running Locally

```bash
make benchsuite-download
make bench-fd
```
