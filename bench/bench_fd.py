#!/usr/bin/env python3
"""Reproducible benchmark suite comparing `gg --fd` against `fd`."""

import argparse
import shutil
import statistics
import subprocess
import sys
import time

WORKLOADS = [
    ("all default entries (.)", ["."]),
    ("-e c -t f (single ext)", ["-e", "c", "-t", "f", "."]),
    ("-e c -e h -t f (multi ext)", ["-e", "c", "-e", "h", "-t", "f", "."]),
    ("regex: suspend (smart-case)", ["suspend"]),
    ("-s Kconfig (case-sensitive)", ["-s", "Kconfig"]),
    ("-F Makefile (fixed-string)", ["-F", "Makefile"]),
    ("-p drivers/gpu/.*\\.c$ (full path)", ["-p", r"drivers/gpu/.*\.c$"]),
    ("-g *.h (glob)", ["-g", "*.h"]),
    ("-E drivers -E arch (exclude)", ["-E", "drivers", "-E", "arch", "."]),
    ("--and: dma + \\.c$", ["dma", "--and", r"\.c$"]),
    ("-HI (hidden + no-ignore)", ["-HI", "."]),
    ("-t d (directories only)", ["-t", "d", "."]),
    ("-t l (symlinks only)", ["-t", "l", "."]),
    ("-t f -S +100k (size filter)", ["-t", "f", "-S", "+100k", "."]),
    ("-d 3 (max depth 3)", ["-d", "3", "."]),
]


def bench(cmd: list[str], runs: int) -> tuple[int, float, float, float]:
    out = subprocess.check_output(cmd)
    lines = out.count(b"\n")
    times = []
    for _ in range(runs):
        t0 = time.perf_counter()
        subprocess.check_output(cmd)
        times.append((time.perf_counter() - t0) * 1000.0)
    return lines, min(times), statistics.median(times), statistics.mean(times)


def main() -> int:
    ap = argparse.ArgumentParser(description="Benchmark gg --fd vs fd")
    ap.add_argument("--gg", default="./gg", help="path to gg binary")
    ap.add_argument("--fd", default="fd", help="path to fd binary")
    ap.add_argument("--root", default="benchsuite/data/linux", help="target directory tree")
    ap.add_argument("--runs", type=int, default=7, help="timed runs per workload (after 1 warmup)")
    ap.add_argument("--cache", action="store_true", help="also benchmark `gg --fd --cache`")
    args = ap.parse_args()

    if shutil.which(args.fd) is None:
        print(f"error: {args.fd!r} not found in PATH", file=sys.stderr)
        return 1

    if args.cache:
        # Ensure shared v3 index is built once before timing.
        subprocess.check_call([args.gg, "--fd", "--cache", ".", args.root], stdout=subprocess.DEVNULL)
        print(f"{'Workload':36s} | {'fd #':>6s} | {'gg #':>6s} | {'fd med':>7s} | {'gg med':>7s} | {'ggC med':>7s} | {'cached':>7s}")
        print("-" * 98)
    else:
        print(f"{'Workload':36s} | {'fd #':>6s} | {'gg #':>6s} | {'fd med':>7s} | {'gg med':>7s} | {'ratio':>6s}")
        print("-" * 86)

    mismatches = 0
    for label, base_args in WORKLOADS:
        full_args = [*base_args, args.root]
        fd_l, _, fd_med, _ = bench([args.fd, *full_args], args.runs)
        gg_l, _, gg_med, _ = bench([args.gg, "--fd", "--no-cache", *full_args], args.runs)
        mark = ""
        if fd_l != gg_l:
            mark = " (!)"
            mismatches += 1
        if args.cache:
            if "-HI" in base_args:
                print(f"{label:36s} | {fd_l:6d} | {gg_l:6d} | {fd_med:5.1f}ms | {gg_med:5.1f}ms | {'—':>7s} | {'—':>7s}{mark}")
            else:
                gc_l, _, gc_med, _ = bench([args.gg, "--fd", "--cache", *full_args], args.runs)
                if gc_l != fd_l:
                    mark = " (!)"
                    mismatches += 1
                print(f"{label:36s} | {fd_l:6d} | {gg_l:6d} | {fd_med:5.1f}ms | {gg_med:5.1f}ms | {gc_med:5.1f}ms | {fd_med / gc_med:6.2f}x{mark}")
        else:
            ratio = fd_med / gg_med if gg_med > 0 else 0.0
            print(f"{label:36s} | {fd_l:6d} | {gg_l:6d} | {fd_med:5.1f}ms | {gg_med:5.1f}ms | {ratio:5.2f}x{mark}")

    print("\nConcurrency Scaling (default `.`):")
    for j in (1, 4, 8, 16):
        _, _, fd_med, _ = bench([args.fd, "-j", str(j), ".", args.root], max(3, args.runs - 2))
        _, _, gg_med, _ = bench([args.gg, "--fd", "-j", str(j), ".", args.root], max(3, args.runs - 2))
        print(f"  -j {j:2d} | fd={fd_med:6.1f}ms | gg={gg_med:6.1f}ms | ratio={fd_med / gg_med:5.2f}x")

    return 1 if mismatches else 0


if __name__ == "__main__":
    raise SystemExit(main())
