#!/usr/bin/env python3
"""Reproducible benchmark suite comparing `gg --grep` (uncached & --cache) against `/usr/bin/grep`."""

import argparse
import statistics
import subprocess
import time

WORKLOADS = [
    ("-rn PM_RESUME (literal)", ["-rn", "PM_RESUME"]),
    ("-rni PM_RESUME (case-i)", ["-rni", "PM_RESUME"]),
    ("-rnE 'PM_RESUME|PM_SUSPEND'", ["-rnE", "PM_RESUME|PM_SUSPEND"]),
    ("-rnw PM_RESUME (word)", ["-rnw", "PM_RESUME"]),
    ("-rl PM_RESUME (files)", ["-rl", "PM_RESUME"]),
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
    ap = argparse.ArgumentParser(description="Benchmark gg --grep vs /usr/bin/grep")
    ap.add_argument("--gg", default="./gg")
    ap.add_argument("--grep", default="/usr/bin/grep")
    ap.add_argument("--root", default="benchsuite/data/linux")
    ap.add_argument("--runs", type=int, default=5)
    ap.add_argument("--sys-runs", type=int, default=2)
    args = ap.parse_args()

    # Ensure shared find+grep v3 index is built once.
    subprocess.check_call([args.gg, "--grep", "--cache", "-rl", "PM_RESUME", args.root], stdout=subprocess.DEVNULL)

    print(f"{'Workload':30s} | {'sys #':>5s} | {'gg #':>5s} | {'ggC #':>5s} | {'grep':>8s} | {'gg':>7s} | {'ggC':>7s} | {'unc':>5s} | {'cac':>6s}")
    print("-" * 105)
    mismatches = 0
    for label, gargs in WORKLOADS:
        gl, gm = bench([args.gg, "--grep", "--no-cache", *gargs, args.root], args.runs)
        cl, cm = bench([args.gg, "--grep", "--cache", *gargs, args.root], args.runs)
        sl, sm = bench([args.grep, *gargs, args.root], args.sys_runs)
        mark = ""
        if sl != gl or sl != cl:
            mark = " (!)"
            mismatches += 1
        print(f"{label:30s} | {sl:5d} | {gl:5d} | {cl:5d} | {sm:6.1f}ms | {gm:5.1f}ms | {cm:5.1f}ms | {sm/gm:4.1f}x | {sm/cm:5.1f}x{mark}")
    return 1 if mismatches else 0


if __name__ == "__main__":
    raise SystemExit(main())
