# Benchmarks: `gg --fd` vs `fd 10.5.2`

Comparison of `gg --fd` (multi-call `fd` compatibility mode) against `fd 10.5.2` (Homebrew) on the Linux kernel source tree (`BurntSushi/linux`, 79,353 files, 5,130 directories).

← Back to [Benchmarks Index](../benchmarks.md)

## Environment & Methodology

- **Machine**: Mac Studio (`Mac17,15`), Apple M5 Ultra (30 cores), 96 GB, macOS 27.3 (`darwin/arm64`, APFS)
- **Baseline**: `fd 10.5.2` (Rust, Homebrew bottle)
- **Go Toolchain**: `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`)
- **Methodology**: 1 warmup + 5 timed runs (median in ms, warm page cache). All 8 workloads produced **100% identical entry counts** between `fd 10.5.2` and `gg --fd` (including `.gitignore` hidden-file whitelists such as `!.gitignore` and `!.clang-format`).

---

## 1. Linux Kernel Tree (`BurntSushi/linux`, default all cores)

| Workload | Entries (`fd` / `gg`) | `fd 10.5.2` | `gg --fd` | Speedup (`fd / gg`) |
|---|---:|---:|---:|---:|
| All default entries (`.`) | 84,538 / **84,538** | **72.7 ms** | 88.0 ms | 0.83× |
| Extension + type (`-e c -t f .`) | 32,302 / **32,302** | **72.0 ms** | 84.9 ms | 0.85× |
| Basename regex (`suspend`) | 46 / **46** | **72.6 ms** | 84.1 ms | 0.86× |
| Full-path regex (`-p 'drivers/gpu/.*\.c$'`) | 2,866 / **2,866** | **73.8 ms** | 86.8 ms | 0.85× |
| Glob (`-g '*.h'`) | 23,623 / **23,623** | **74.5 ms** | 86.2 ms | 0.86× |
| Unrestricted (`-HI .`) | 84,599 / **84,599** | **68.3 ms** | 84.1 ms | 0.81× |
| Size filter (`-t f -S +100k .`) | 1,148 / **1,148** | 177.4 ms | **112.3 ms** | **1.58×** |
| Max depth (`-d 3 .`) | 17,258 / **17,258** | 23.0 ms | **17.9 ms** | **1.29×** |

## 2. Low-Concurrency Scaling (`-j 4` / `-j 8`, default `.`)

| Concurrency | `fd 10.5.2` | `gg --fd` | Speedup (`fd / gg`) |
|---|---:|---:|---:|
| `-j 4` | 99.8 ms | **86.6 ms** | **1.15×** |
| `-j 8` | 91.5 ms | **91.2 ms** | **1.00×** |

### Notes
- **Metadata-filtered (`-S +100k`) & depth-capped (`-d 3`)**: `gg --fd` evaluates cheap `d_type` checks (`-t f`) before issuing lazy `Lstat` calls (skipping `stat()` on all 5,130 directories) and finishes **1.29×–1.58× faster** than `fd 10.5.2`.
- **Full-tree directory traversal**: `gg --fd` reads directories via unsorted `f.ReadDir(-1)` with per-worker local LIFO queues, 24 KB output batching, and zero-syscall ignore detection (only opening `.gitignore`/`.ignore`/`.fdignore` when present in `ReadDir` entries), matching `rg --files` (83.1 ms) and `gg --files` (82.3 ms). The remaining ~12–15 ms gap vs `fd` on macOS comes from Go stdlib `f.ReadDir(-1)` heap-allocating 84,600 `*os.unixDirent` objects (~5.5 ms GC + allocation overhead vs Rust's zero-alloc C `readdir`).
