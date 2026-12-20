# Benchmarks: `gg --grep` vs `/usr/bin/grep`

Comparison of `gg --grep` (POSIX/GNU `grep` compatibility mode backed by `ggrep`'s SIMD + Lazy DFA engine, parallel walker, and a shared `mmap` trigram index `v3`) against macOS `/usr/bin/grep` (BSD grep) on the Linux kernel source tree (`BurntSushi/linux`, 79,353 files, ~1.2 GB text).

← Back to [Benchmarks Index](../benchmarks.md)

Eligible directory searches use the [v3 cache](../cache.md) by default. The benchmark passes `--no-cache` and `--cache` explicitly so the two columns are independent of the configured default.

## Environment & Methodology

- **Machine**: Mac Studio (`Mac17,15`), Apple M5 Ultra (30 cores), 96 GB, macOS 27.3 (`darwin/arm64`, APFS)
- **Baseline**: macOS system `/usr/bin/grep` (BSD grep)
- **Go Toolchain**: `go1.27.4 darwin/arm64` (`GOEXPERIMENT=simd`)
- **Methodology**: Reproducible suite via `make bench-grep` ([`bench/bench_grep.py`](../../bench/bench_grep.py)) — 1 warmup + timed runs (`gg --grep`: 5 runs, `/usr/bin/grep`: 1–2 runs; median in ms, warm page cache). All **5/5 workloads** produced **100% identical line counts** across `/usr/bin/grep`, `gg --grep --no-cache`, and `gg --grep --cache` (traversing all files including dotfiles and `.git/`, matching recursive `grep -r` semantics).

![gg --grep vs /usr/bin/grep Benchmarks](../assets/bench-grep-vs-grep.svg)

---

## Linux Kernel Tree (`BurntSushi/linux`, 79,353 files, ~1.2 GB text)

In the cached runs, `gg --grep` shares the exact same repo-external `mmap` trigram + 4-gram Bloom index (`v3`, `Scope{Hidden: true, NoIgnore: true, IncludeGitDir: true}`) with `gg --find --cache`, performing full strict metadata verification on every run and beating `/usr/bin/grep` by **72.3×–195.5×**.

| # | Workload | Lines | `/usr/bin/grep` | `gg --grep --no-cache` | `gg --grep --cache` | Speedup (uncached / cached) |
|---|---|---:|---:|---:|---:|---:|
| 1 | `-rn PM_RESUME` (literal) | 39 | 7,485.3 ms | 711.8 ms | **103.6 ms** | 10.5× / **72.3×** |
| 2 | `-rni PM_RESUME` (case-insensitive) | 536 | 20,478.4 ms | 717.4 ms | **104.8 ms** | 28.5× / **195.5×** |
| 3 | `-rnE 'PM_RESUME\|PM_SUSPEND'` (ERE alt) | 492 | 18,073.2 ms | 723.3 ms | **119.6 ms** | 25.0× / **151.1×** |
| 4 | `-rnw PM_RESUME` (word boundary) | 9 | 8,153.6 ms | 708.4 ms | **96.2 ms** | 11.5× / **84.8×** |
| 5 | `-rl PM_RESUME` (files-with-matches) | 13 | 7,251.2 ms | 705.9 ms | **100.1 ms** | 10.3× / **72.4×** |

### Why `gg --grep` Is Faster
- **Multi-Core Directory Traversal**: Searches files in parallel across cores with `read-first` I/O instead of `/usr/bin/grep`'s single-threaded recursion.
- **Hardware SIMD Matching**: Uses NEON/AVX-512/AVX2 two-rare-bytes `Memmem`, `MemmemCaseFold`, and Slim Teddy multi-pattern matching so `-i` and ERE alternations (`-E 'A|B'`) run at essentially the same VFS-bound speed (~715 ms) as plain literal search.
- **Shared index.** Trigram and Bloom filters narrow the files to read. The measured **96–120 ms** includes strict metadata checks.

## Running Locally

```bash
make benchsuite-download
make bench-grep
```
