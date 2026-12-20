# Benchmarks: `gg --grep` vs `/usr/bin/grep`

Comparison of `gg --grep` (POSIX/GNU `grep` compatibility mode backed by `ggrep`'s SIMD + Lazy DFA engine and parallel directory walker) against macOS `/usr/bin/grep` (BSD grep) on the Linux kernel source tree (`BurntSushi/linux`, 79,353 files, ~1.2 GB text).

← Back to [Benchmarks Index](../benchmarks.md)

## Environment & Methodology

- **Machine**: Mac Studio (`Mac17,15`), Apple M5 Ultra (30 cores), 96 GB, macOS 27.3 (`darwin/arm64`, APFS)
- **Baseline**: macOS system `/usr/bin/grep` (BSD grep)
- **Go Toolchain**: `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`)
- **Methodology**: 1 warmup + timed runs (`gg --grep`: 3 runs, `/usr/bin/grep`: 2 runs; median in ms, warm page cache). All 4 workloads produced **100% identical line counts** between `/usr/bin/grep` and `gg --grep` (both traversing without `.gitignore` filtering, matching recursive `grep -r` semantics).

---

## Linux Kernel Tree (`BurntSushi/linux`, 79,353 files, ~1.2 GB text)

| Workload | Lines (`/usr/bin/grep` / `gg`) | `/usr/bin/grep` | `gg --grep` | Speedup |
|---|---:|---:|---:|---:|
| `-rn PM_RESUME` (literal) | 39 / **39** | 7,443.2 ms | **715.7 ms** | **10.4×** |
| `-rni PM_RESUME` (case-insensitive) | 536 / **536** | 20,504.2 ms | **713.4 ms** | **28.7×** |
| `-rnE 'PM_RESUME\|PM_SUSPEND'` (ERE alternation) | 492 / **492** | 18,234.3 ms | **715.9 ms** | **25.5×** |
| `-rl PM_RESUME` (files-with-matches) | 13 / **13** | 7,399.4 ms | **714.8 ms** | **10.4×** |

### Why `gg --grep` Is Faster
- **Multi-Core Directory Traversal**: Searches files in parallel across cores with `read-first` I/O instead of `/usr/bin/grep`'s single-threaded recursion.
- **Hardware SIMD Matching**: Uses NEON/AVX-512/AVX2 two-rare-bytes `Memmem`, `MemmemCaseFold`, and Slim Teddy multi-pattern matching so `-i` and ERE alternations (`-E 'A|B'`) run at essentially the same VFS-bound speed (~715 ms) as plain literal search.
