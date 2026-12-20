#!/usr/bin/env python3
"""Reproducible extended benchmark suite for `gg` vs `rg` (and optional `--extra`, e.g. `bgrep`).

Covers workloads outside BurntSushi/ripgrep's default benchsuite:
  1. Linux kernel tree (79,353 files): -l, -c, --files, -P lookbehind/lookahead/backreference
  2. Medium tree (linux/fs, 2,139 files): literal, -l, -c, 3-way alt, --files, -P
  3. Single 1.5 GB file (en.sample.txt): word-bounded date regex & -P backreference
  4. Compressed search (-z over 150 .c.gz files generated from linux/fs)
"""

import argparse
import gzip
import json
import os
import shutil
import statistics
import subprocess
import tempfile
import time


def run_capture(cmd: list[str]) -> tuple[int, int, str]:
    p = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    return p.returncode, p.stdout.count(b"\n"), p.stderr.decode(errors="replace").strip()


def time_rotated(named_cmds: list[tuple[str, list[str]]], warmup: int, runs: int) -> dict[str, float]:
    for _, cmd in named_cmds:
        for _ in range(warmup):
            subprocess.run(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    samples: dict[str, list[float]] = {name: [] for name, _ in named_cmds}
    n = len(named_cmds)
    for r in range(runs):
        for off in range(n):
            name, cmd = named_cmds[(r + off) % n]
            t0 = time.perf_counter()
            subprocess.run(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            samples[name].append((time.perf_counter() - t0) * 1000.0)
    return {name: statistics.median(ts) for name, ts in samples.items()}


def fmt_ratio(base_ms: float, target_ms: float) -> str:
    if base_ms <= 0 or target_ms <= 0:
        return "n/a"
    return f"{base_ms / target_ms:.2f}x"


def run_section(
    title: str,
    cases: list[tuple[str, list[str]]],
    gg_bin: str,
    rg_bin: str,
    extra_bin: str | None,
    extra_name: str | None,
    use_cache: bool,
    cache_dir: str | None,
    warmup: int,
    runs: int,
) -> list[dict]:
    print(f"\n=== {title} (median of {runs} rotated runs, warmup {warmup}) ===", flush=True)
    cols = [f"{'Workload':34s}", f"{'lines':>7s}", f"{'rg':>9s}"]
    if extra_name:
        cols.append(f"{extra_name:>9s}")
    cols.append(f"{'gg raw':>9s}")
    if use_cache:
        cols.append(f"{'gg cache':>9s}")
    cols.append(f"{'raw/rg':>7s}")
    if use_cache:
        cols.append(f"{'cac/rg':>7s}")
    if extra_name:
        cols.append(f"{('cac/' if use_cache else 'raw/') + extra_name:>10s}")
    header = " | ".join(cols)
    print(header)
    print("-" * len(header))

    rows = []
    raw_vs_rg = []
    cac_vs_rg = []
    vs_extra = []

    for label, args in cases:
        cmds: list[tuple[str, list[str]]] = [
            ("rg", [rg_bin, "--no-config"] + args),
            ("gg_raw", [gg_bin, "--no-config", "--no-cache"] + args),
        ]
        if use_cache and cache_dir:
            cmds.append(("gg_cache", [gg_bin, "--no-config", "--cache", "--cache-dir", cache_dir] + args))
        if extra_bin and extra_name:
            cmds.append(("extra", [extra_bin, "--no-config"] + args))

        counts = {}
        ok = True
        for name, cmd in cmds:
            rc, nlines, err = run_capture(cmd)
            if rc not in (0, 1):
                print(f"{label:34s} | {name} error (rc={rc}): {err}")
                ok = False
                break
            counts[name] = nlines
        if not ok:
            continue

        unique_counts = set(counts.values())
        if len(unique_counts) != 1:
            print(f"{label:34s} | COUNT MISMATCH: {counts}")

        medians = time_rotated(cmds, warmup=warmup, runs=runs)
        rg_ms = medians["rg"]
        raw_ms = medians["gg_raw"]
        cac_ms = medians.get("gg_cache")
        ext_ms = medians.get("extra")

        raw_vs_rg.append(rg_ms / raw_ms)
        if cac_ms is not None:
            cac_vs_rg.append(rg_ms / cac_ms)
        if ext_ms is not None:
            vs_extra.append(ext_ms / (cac_ms if cac_ms is not None else raw_ms))

        row_cols = [f"{label:34s}", f"{counts['rg']:7d}", f"{rg_ms:7.2f}ms"]
        if ext_ms is not None:
            row_cols.append(f"{ext_ms:7.2f}ms")
        row_cols.append(f"{raw_ms:7.2f}ms")
        if cac_ms is not None:
            row_cols.append(f"{cac_ms:7.2f}ms")
        row_cols.append(f"{fmt_ratio(rg_ms, raw_ms):>7s}")
        if cac_ms is not None:
            row_cols.append(f"{fmt_ratio(rg_ms, cac_ms):>7s}")
        if ext_ms is not None:
            row_cols.append(f"{fmt_ratio(ext_ms, cac_ms if cac_ms is not None else raw_ms):>10s}")
        print(" | ".join(row_cols), flush=True)

        rows.append({
            "label": label,
            "args": args,
            "lines": counts["rg"],
            "parity": len(unique_counts) == 1,
            "rg_ms": round(rg_ms, 2),
            "gg_raw_ms": round(raw_ms, 2),
            "gg_cache_ms": round(cac_ms, 2) if cac_ms is not None else None,
            "extra_ms": round(ext_ms, 2) if ext_ms is not None else None,
        })

    if raw_vs_rg:
        parts = [f"Geomean vs rg: raw {statistics.geometric_mean(raw_vs_rg):.2f}x"]
        if cac_vs_rg:
            parts.append(f"cache {statistics.geometric_mean(cac_vs_rg):.2f}x")
        if vs_extra and extra_name:
            parts.append(f"vs {extra_name}: {statistics.geometric_mean(vs_extra):.2f}x")
        print(" | ".join(parts), flush=True)

    return rows


def main() -> int:
    ap = argparse.ArgumentParser(description="Extended ggrep benchmark suite (-l, -c, --files, -P, -z, \\b regex)")
    ap.add_argument("--gg", default="./gg", help="Path to gg binary")
    ap.add_argument("--rg", default="rg", help="Path to ripgrep binary")
    ap.add_argument("--extra", default="", help="Optional extra searcher binary (e.g. bgrep)")
    ap.add_argument("--linux", default="benchsuite/data/linux", help="Linux kernel tree root")
    ap.add_argument("--subtitles-en", default="benchsuite/data/subtitles/en.sample.txt", help="OpenSubtitles EN file")
    ap.add_argument("--runs", type=int, default=5, help="Timed runs per workload")
    ap.add_argument("--warmup", type=int, default=2, help="Warmup runs per workload")
    ap.add_argument("--json-out", default="", help="Optional JSON output path")
    args = ap.parse_args()

    extra_bin = args.extra or None
    extra_name = os.path.basename(extra_bin) if extra_bin else None

    linux_all = args.linux
    linux_fs = os.path.join(linux_all, "fs")
    sub_en = args.subtitles_en

    cache_dir = tempfile.mkdtemp(prefix="ggrep-rg-ext-cache-")
    gz_dir = tempfile.mkdtemp(prefix="ggrep-rg-ext-gz-")
    results: dict[str, list[dict]] = {}

    try:
        # Pre-build v3 caches once so cached timings measure steady-state warm index
        if os.path.isdir(linux_fs):
            subprocess.run([args.gg, "--no-config", "--cache", "--cache-dir", cache_dir, "-l", "PM_RESUME", linux_fs], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        if os.path.isdir(linux_all):
            subprocess.run([args.gg, "--no-config", "--cache", "--cache-dir", cache_dir, "-l", "PM_RESUME", linux_all], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)

        # Build 150 .c.gz files from linux/fs for -z testing
        c_files = []
        if os.path.isdir(linux_fs):
            for root, _, files in os.walk(linux_fs):
                for f in sorted(files):
                    if f.endswith(".c"):
                        c_files.append(os.path.join(root, f))
                        if len(c_files) >= 150:
                            break
                if len(c_files) >= 150:
                    break
        for i, src in enumerate(c_files):
            dst = os.path.join(gz_dir, f"{i:03d}_{os.path.basename(src)}.gz")
            with open(src, "rb") as fin, gzip.open(dst, "wb", compresslevel=6) as fout:
                shutil.copyfileobj(fin, fout)

        if os.path.isdir(linux_all):
            linux_ext = [
                ("-l EXPORT_SYMBOL", ["-l", "EXPORT_SYMBOL", linux_all]),
                ("-c EXPORT_SYMBOL", ["-c", "EXPORT_SYMBOL", linux_all]),
                ("--files", ["--files", linux_all]),
                ("-P lookbehind EXPORT_SYMBOL", ["-P", r"(?<=EXPORT_SYMBOL\()[a-z0-9_]+", linux_all]),
                ("-P lookahead _init(", ["-P", r"[a-z_]+(?=_init\()", linux_all]),
                ("-P backref ([a-z]{5,})_\\1", ["-P", r"([a-z]{5,})_\1", linux_all]),
            ]
            results["linux_ext"] = run_section(
                "1. Linux Kernel Tree (79,353 files) — Extended (-l, -c, --files, -P)",
                linux_ext, args.gg, args.rg, extra_bin, extra_name, True, cache_dir, args.warmup, args.runs,
            )

        if os.path.isdir(linux_fs):
            fs_ext = [
                ("literal 'static '", ["static ", linux_fs]),
                ("-l 'static '", ["-l", "static ", linux_fs]),
                ("-c 'static '", ["-c", "static ", linux_fs]),
                ("3-way alt (locks)", ["mutex_lock|spin_lock|rcu_read_lock", linux_fs]),
                ("--files", ["--files", linux_fs]),
                ("-P lookbehind static int", ["-P", r"(?<=static int )[a-z_]+\(", linux_fs]),
                ("-P lookahead _init(", ["-P", r"[a-z_]+(?=_init\()", linux_fs]),
                ("-P backref ([a-z]{4,})_\\1", ["-P", r"([a-z]{4,})_\1", linux_fs]),
            ]
            results["linux_fs"] = run_section(
                "2. Medium Tree: linux/fs (2,139 files)",
                fs_ext, args.gg, args.rg, extra_bin, extra_name, True, cache_dir, args.warmup, max(args.runs, 7),
            )

        if os.path.isfile(sub_en):
            single_ext = [
                ("EN 1.5GB date regex (\\b + '-')", [r"\b[0-9]{4}-[0-9]{2}-[0-9]{2}\b", sub_en]),
                ("EN 1.5GB -P backref", ["-P", r"\b([a-z]{5,}) \1\b", sub_en]),
            ]
            results["single_ext"] = run_section(
                "3. Huge Single File: OpenSubtitles EN (1.5 GB) — Extended",
                single_ext, args.gg, args.rg, extra_bin, extra_name, False, None, 1, args.runs,
            )

        if c_files:
            gz_ext = [
                ("-z literal 'static ' (150 .gz)", ["-z", "static ", gz_dir]),
                ("-z rare 'inode_lock' (150 .gz)", ["-z", "inode_lock", gz_dir]),
            ]
            results["gzip_ext"] = run_section(
                "4. Compressed Search (-z over 150 .c.gz files)",
                gz_ext, args.gg, args.rg, extra_bin, extra_name, False, None, args.warmup, max(args.runs, 7),
            )

        if args.json_out:
            with open(args.json_out, "w", encoding="utf-8") as f:
                json.dump(results, f, indent=2)
            print(f"\nWrote JSON results to {args.json_out}")
    finally:
        shutil.rmtree(cache_dir, ignore_errors=True)
        shutil.rmtree(gz_dir, ignore_errors=True)

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
