# Benchmarks: `gg --find` vs `/usr/bin/find`

Comparison of `gg --find` (POSIX/GNU `find` compatibility mode with multi-worker parallel directory traversal and zero-stat `d_type` fast path) against macOS `/usr/bin/find` on the Linux kernel source tree (`BurntSushi/linux`, 79,353 files, 5,130 directories).

← Back to [Benchmarks Index](../benchmarks.md)

## Environment & Methodology

- **Machine**: Mac Studio (`Mac17,15`), Apple M5 Ultra (30 cores), 96 GB, macOS 27.3 (`darwin/arm64`, APFS)
- **Baseline**: macOS system `/usr/bin/find`
- **Go Toolchain**: `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`)
- **Methodology**: 1 warmup + 5 timed runs (median in ms, warm page cache). Every workload produced **100% identical entry counts** between `/usr/bin/find` and `gg --find`.

---

## Linux Kernel Tree (`BurntSushi/linux`, 79,353 files / 84,600 entries)

| Workload | Lines | `/usr/bin/find` | `gg --find` | Speedup |
|---|---:|---:|---:|---:|
| `-name '*.c' -type f` (zero-stat `d_type` + parallel) | 32,303 | 246.4 ms | **74.3 ms** | **3.3×** |
| All entries (no predicates) | 84,600 | 226.0 ms | **74.8 ms** | **3.0×** |
| `-type f -size +100k` (lazy `lstat` + parallel) | 1,107 | 218.7 ms | **103.7 ms** | **2.1×** |

### Why `gg --find` Is Faster
- **Parallel Directory Worker Pool**: Automatically parallelizes traversal across cores whenever ordering-sensitive options (`-depth`, `-delete`, `-quit`, `-L`, sequential `-exec ... \;`) are not active, with per-worker buffered output flushed per directory.
- **Zero-Stat `d_type` Fast Path**: Uses resolved `DirEntry.Type()` from `ReadDir` for `-type`, `-name`, `-path`, and `-regex` without issuing `lstat()` syscalls, lazily calling `Lstat` only when predicates actually require metadata (`-size`, `-mtime`/`-atime`/`-ctime`, `-perm`, `-uid`/`-gid`, `-ls`).
