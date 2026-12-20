#!/usr/bin/env python3
"""Reproducible benchmark suite comparing `gg --find` (uncached & --cache) against `/usr/bin/find`."""

import argparse
import statistics
import subprocess
import time

WORKLOADS = [
    ("All entries", []),
    ("-name '*.c' -type f", ["-name", "*.c", "-type", "f"]),
    ("-name '*.h' -type f", ["-name", "*.h", "-type", "f"]),
    ("-type d (directories)", ["-type", "d"]),
    ("-type l (symlinks)", ["-type", "l"]),
    ("-maxdepth 3 -type f", ["-maxdepth", "3", "-type", "f"]),
    ("-type f -size +100k", ["-type", "f", "-size", "+100k"]),
]


def bench(cmd: list[str], runs: int) -> tuple[int, float]:
    out = subprocess.check_output(cmd)
    ts = []
    for _ in range(runs):
        t0 = time.perf_counter()
        subprocess.check_output(cmd)
        ts.append((time.perf_counter() - t0) * 1000.0)
    return out.count(b"\n"), statistics.median(ts)


def main() -> int:
    ap = argparse.ArgumentParser(description="Benchmark gg --find vs /usr/bin/find")
    ap.add_argument("--gg", default="./gg")
    ap.add_argument("--find", default="/usr/bin/find")
    ap.add_argument("--root", default="benchsuite/data/linux")
    ap.add_argument("--runs", type=int, default=7)
    args = ap.parse_args()

    # Warm/build shared find+grep v3 index once.
    subprocess.check_call([args.gg, "--find", "--cache", args.root], stdout=subprocess.DEVNULL)

    print(f"{'Workload':28s} | {'sys #':>6s} | {'gg #':>6s} | {'ggC #':>6s} | {'find':>7s} | {'gg':>7s} | {'ggC':>7s} | {'unc':>5s} | {'cac':>6s}")
    print("-" * 102)
    mismatches = 0
    for label, expr in WORKLOADS:
        sl, sm = bench([args.find, args.root, *expr], args.runs)
        gl, gm = bench([args.gg, "--find", "--no-cache", args.root, *expr], args.runs)
        cl, cm = bench([args.gg, "--find", "--cache", args.root, *expr], args.runs)
        mark = ""
        if sl != gl or sl != cl:
            mark = " (!)"
            mismatches += 1
        print(f"{label:28s} | {sl:6d} | {gl:6d} | {cl:6d} | {sm:5.1f}ms | {gm:5.1f}ms | {cm:5.1f}ms | {sm/gm:4.1f}x | {sm/cm:5.1f}x{mark}")
    return 1 if mismatches else 0


if __name__ == "__main__":
    raise SystemExit(main())
