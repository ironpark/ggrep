# Benchmarks: `gg --find` vs `/usr/bin/find`

Comparison of `gg --find` (POSIX/GNU `find` compatibility mode with multi-worker parallel traversal, zero-stat `d_type` fast path, `walker.DirSlab`, and a shared `mmap` index `v3`) against macOS `/usr/bin/find` on the Linux kernel source tree (`BurntSushi/linux`, 79,353 files, 5,149 directories, 56 symlinks, 84,600 total entries).

← Back to [Benchmarks Index](../benchmarks.md)

Eligible directory searches use the [v3 cache](../cache.md) by default. The benchmark passes `--no-cache` and `--cache` explicitly so the two columns are independent of the configured default.

## Environment & Methodology

- **Machine**: Mac Studio (`Mac17,15`), Apple M5 Ultra (30 cores), 96 GB, macOS 27.3 (`darwin/arm64`, APFS)
- **Baseline**: macOS system `/usr/bin/find`
- **Go Toolchain**: `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`)
- **Methodology**: Reproducible suite via `make bench-find` ([`bench/bench_find.py`](../../bench/bench_find.py)) — 1 warmup + 7 timed runs (median in ms, warm page cache). All **7/7 workloads** produced **100% identical entry counts** across `/usr/bin/find`, `gg --find --no-cache`, and `gg --find --cache` (including `.git/`, hidden files, and symlinks).

![gg --find vs /usr/bin/find Benchmarks](../assets/bench-find-vs-find.svg)

---

## Linux Kernel Tree (`BurntSushi/linux`, 84,600 entries)

In the cached runs, `gg --find` shares the exact same repo-external `mmap` index (`v3`, `Scope{Hidden: true, NoIgnore: true, IncludeGitDir: true}`) with `gg --grep --cache`, verifying directory `mtime`/`ctime`/`inode`s in ~3–5 ms and beating `/usr/bin/find` by **3.3×–23.0×**.

| # | Workload | Entries | `/usr/bin/find` | `gg --find --no-cache` | `gg --find --cache` | Speedup (uncached / cached) |
|---|---|---:|---:|---:|---:|---:|
| 1 | All entries (no predicates) | 84,600 | 235.2 ms | 77.3 ms | **13.4 ms** | 3.0× / **17.6×** |
| 2 | `-name '*.c' -type f` | 32,303 | 265.4 ms | 78.0 ms | **12.9 ms** | 3.4× / **20.5×** |
| 3 | `-name '*.h' -type f` | 23,611 | 258.7 ms | 77.2 ms | **13.8 ms** | 3.3× / **18.8×** |
| 4 | `-type d` (directories) | 5,149 | 227.6 ms | 76.5 ms | **11.3 ms** | 3.0× / **20.1×** |
| 5 | `-type l` (symlinks) | 56 | 244.7 ms | 76.1 ms | **10.6 ms** | 3.2× / **23.0×** |
| 6 | `-maxdepth 3 -type f` | 15,139 | 42.1 ms | 15.0 ms | **9.3 ms** | 2.8× / **4.5×** |
| 7 | `-type f -size +100k` | 1,107 | 241.8 ms | 98.6 ms | **73.4 ms** | 2.5× / **3.3×** |

### Why `gg --find` Is Faster
- **Parallel Directory Worker Pool + `walker.DirSlab`**: Automatically parallelizes traversal across cores whenever ordering-sensitive options (`-depth`, `-delete`, `-quit`, `-L`, sequential `-exec ... \;`) are not active, reading unsorted directory entries via `DirSlab` (raw `syscall.Getdents` on Linux).
- **Zero-Stat `d_type` Fast Path**: Uses resolved `d_type` for `-type`, `-name`, `-path`, and `-regex` without issuing `lstat()` syscalls, lazily calling `Lstat` only when predicates require metadata (`-size`, `-mtime`/`-atime`/`-ctime`, `-perm`, `-uid`/`-gid`, `-ls`).
- **Shared index.** `WalkCachedTree` validates directory metadata in ~3–5 ms and evaluates the `find` expression directly against the `mmap` path table (falling back transparently to live traversal if any directory changed).

## Running Locally

```bash
make benchsuite-download
make bench-find
```
