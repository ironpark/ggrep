#!/usr/bin/env python3
"""Generate clean, GitHub-friendly SVG benchmark charts for ggrep.

Usage:
    python3 bench/gen_svgs.py

Writes SVGs into docs/assets/:
  - docs/assets/bench-summary-93e1a16.svg   (speedup overview for README.md)
  - docs/assets/bench-cli-vs-ripgrep.svg    (full CLI corpus comparison vs ripgrep 16.0.0)
  - docs/assets/bench-rg-extended.svg       (extended -l/-c/--files/-P/-z comparison vs rg 16.0.0 & bgrep 0.1.7)
  - docs/assets/bench-regexp-ecosystem.svg  (full 10-workload comparison vs Go regex libraries)
  - docs/assets/bench-fd-vs-fd.svg          (gg --fd uncached & --cache comparison vs fd 10.5.2)
  - docs/assets/bench-find-vs-find.svg      (gg --find uncached & --cache comparison vs /usr/bin/find)
  - docs/assets/bench-grep-vs-grep.svg      (gg --grep uncached & --cache comparison vs /usr/bin/grep)
"""

import html
import math
import os

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT_DIR = os.path.join(REPO_ROOT, "docs", "assets")
os.makedirs(OUT_DIR, exist_ok=True)

FONT_SANS = 'ui-sans-serif, -apple-system, BlinkMacSystemFont, "Segoe UI", Helvetica, Arial, sans-serif'
FONT_MONO = 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace'


def esc(s: str) -> str:
    return html.escape(s, quote=True)


def generate_summary_svg() -> str:
    """Show geometric mean speedups from the macOS tables in docs/benchmarks/."""
    # Single-file CLI wall time and single-core regex throughput have different
    # baselines. Keep them separate from the directory index comparison.
    highlights = [
        ("6.8×", "gg vs ripgrep 16.0.0", "21 single-file searches · gg on all cores",
         "1.52× with both tools on one core"),
        ("3.5×", "ggrep/regexp vs Go libraries", "10 single-core tests · best rival per test",
         "22.8× vs Go’s standard library"),
    ]
    # Only include workloads measured in both modes (excludes fd -HI).
    # Mode, baseline, workload count, uncached speedup, cached speedup.
    tree = [
        ("--rg", "rg 16.0.0", 19, "1.05", "3.32"),
        ("--grep", "/usr/bin/grep", 5, "15.5", "106"),
        ("--find", "/usr/bin/find", 7, "3.0", "12.5"),
        ("--fd", "fd 10.5.2", 14, "1.00", "4.3"),
    ]
    row_height = 40
    table_top = 168
    table_bottom = table_top + row_height * len(tree)
    height = table_bottom + 26
    description = [f"{name}: {value}. {scope}. {detail}."
                   for value, name, scope, detail in highlights]
    description.append("Linux kernel tree, uncached and cached respectively:")
    description.extend(f"gg {mode} vs {base} ({n} tests): {uncached}× and {cached}×."
                       for mode, base, n, uncached, cached in tree)

    parts = [
        f'<svg xmlns="http://www.w3.org/2000/svg" width="896" height="{height}" viewBox="0 0 896 {height}" role="img" aria-labelledby="title desc">',
        '  <title id="title">ggrep benchmarks · Geometric mean speedups on Apple M5 Ultra</title>',
        f'  <desc id="desc">{esc(" ".join(description))}</desc>',
        '  <style>',
        f'    text {{ font-family: {FONT_SANS}; font-size: 16px; fill: #12243b }}',
        '    .title { font-size: 24px; font-weight: 700; letter-spacing: -0.4px }',
        '    .metric { font-size: 48px; font-weight: 700; letter-spacing: -1.5px }',
        '    .heading { font-size: 19px; font-weight: 650 }',
        '    .label { font-weight: 600 }',
        '    .small { font-size: 15px }',
        f'    .mode, .value {{ font-family: {FONT_MONO}; font-weight: 600 }}',
        '    .value { font-size: 19px }',
        '    .span { stroke: #a8c5d8; stroke-width: 4 }',
        '    .muted { fill: #50637a }',
        '    .blue { fill: #225bc4 }',
        '    .teal { fill: #08766f }',
        '    @media (prefers-color-scheme: dark) {',
        '      text { fill: #e6edf3 }',
        '      .span { stroke: #425f78 }',
        '      .muted { fill: #aabbd0 }',
        '      .blue { fill: #79b3ff }',
        '      .teal { fill: #53d9c2 }',
        '    }',
        '  </style>',
    ]

    def label(x, y, content, style, anchor="start"):
        parts.append(f'  <text x="{x}" y="{y}" class="{style}" text-anchor="{anchor}">{esc(content)}</text>')

    label(0, 20, "Benchmark overview", "title")
    label(896, 19, "Apple M5 Ultra  ·  macOS arm64  ·  Go 1.27.4", "muted", "end")
    for x, (value, name, scope, detail) in zip((0, 474), highlights):
        label(x, 99, value, "metric blue")
        label(x + 126, 64, name, "heading")
        label(x + 126, 89, scope, "small muted")
        label(x + 126, 111, detail, "small muted")

    # Each tick interval represents a fivefold speedup.
    def plot_x(ratio):
        return round(324 + 110 * math.log(ratio, 5), 1)

    label(0, 156, "Linux kernel tree", "label")
    label(256, 156, "Tests", "small label muted", "middle")
    for tick in (1, 5, 25, 125):
        x = plot_x(tick)
        label(x, 156, f"{tick}×", "small muted", "middle")
    parts.append('  <circle class="blue" cx="705" cy="150" r="5"/>')
    label(788, 156, "Uncached", "small label blue", "end")
    parts.append('  <rect class="teal" x="826" y="145" width="10" height="10" rx="2"/>')
    label(896, 156, "Cached", "small label teal", "end")

    for i, (mode, base, n, uncached, cached) in enumerate(tree):
        y = table_top + row_height * i + row_height // 2
        label(0, y + 6, f"gg {mode}", "mode")
        label(106, y + 6, f"vs {base}", "small muted")
        label(256, y + 6, str(n), "muted", "middle")
        start, end = plot_x(float(uncached)), plot_x(float(cached))
        parts.append(f'  <path class="span" d="M{start} {y}H{end}"/>')
        parts.append(f'  <circle class="blue" cx="{start}" cy="{y}" r="6"/>')
        parts.append(f'  <rect class="teal" x="{end - 6}" y="{y - 6}" width="12" height="12" rx="2"/>')
        label(788, y + 6, f"{uncached}×", "value blue", "end")
        label(896, y + 6, f"{cached}×", "value teal", "end")

    label(0, table_bottom + 21, "Geometric mean speedup  ·  1× = parity  ·  Log scale", "small muted")
    label(896, table_bottom + 21, "Cached runs use the v3 index", "small muted", "end")
    parts.append("</svg>")
    return "\n".join(parts) + "\n"


def generate_regexp_ecosystem_svg() -> str:
    W = 960
    libs = [
        ("ggrep", "ggrep/regexp", "#2563eb"),
        ("coregex", "coregex v0.12", "#f59e0b"),
        ("re2", "wasilibs/go-re2", "#10b981"),
        ("grafana", "grafana/regexp", "#8b5cf6"),
        ("stdlib", "stdlib regexp", "#64748b"),
        ("regexp2", "dlclark/regexp2", "#ec4899"),
    ]

    workloads = [
        (
            "1. Match literal",
            "Sherlock Holmes",
            "1.03× vs stdlib",
            {"ggrep": 108229, "coregex": 16204, "re2": 7038, "grafana": 102781, "stdlib": 105069, "regexp2": 974},
        ),
        (
            "2. Match case-i",
            "(?i)Sherlock Holmes",
            "45× vs coregex",
            {"ggrep": 34591, "coregex": 770, "re2": 502, "grafana": 67, "stdlib": 69, "regexp2": 757},
        ),
        (
            "3. FindIndex alt",
            "PANIC|FATAL|ERROR|CRASH",
            "19× vs coregex",
            {"ggrep": 14577, "coregex": 759, "re2": 506, "grafana": 35, "stdlib": 35, "regexp2": 152},
        ),
        (
            "4. FindIndex prefix",
            "func [A-Za-z_]+\\(",
            "1.05× vs grafana",
            {"ggrep": 107493, "coregex": 9457, "re2": 6906, "grafana": 102871, "stdlib": 102524, "regexp2": 822},
        ),
        (
            "5. FindIndex inner",
            "[A-Za-z]+ Holmes",
            "12.5× vs coregex",
            {"ggrep": 53379, "coregex": 4265, "re2": 506, "grafana": 69, "stdlib": 66, "regexp2": 22},
        ),
        (
            "6. Match no-lit (1-line)",
            "[A-Z]{5} [a-z]{4} [A-Za-z]{16}",
            "2.1× vs coregex",
            {"ggrep": 2140, "coregex": 1019, "re2": 499, "grafana": 94, "stdlib": 92, "regexp2": 134},
        ),
        (
            "7. Match no-lit (\\s+)",
            "\\w{5}\\s+\\w{5}\\s+\\w{5}\\s+\\w{5}",
            "2.2× vs go-re2",
            {"ggrep": 1071, "coregex": 319, "re2": 493, "grafana": 39, "stdlib": 38, "regexp2": 24},
        ),
        (
            "8. FindSubmatch",
            "ERROR func ([A-Za-z_]+)\\(([^)]+)\\)",
            "~1.0× (bytes.Index)",
            {"ggrep": 97952, "coregex": 82, "re2": 472, "grafana": 99775, "stdlib": 96719, "regexp2": 957},
        ),
        (
            "9. FindAllIndex (1,100)",
            "[0-9]+\\.[0-9]+ms",
            "2.2× vs coregex",
            {"ggrep": 3745, "coregex": 1709, "re2": 305, "grafana": 78, "stdlib": 76, "regexp2": None},
        ),
        (
            "10. ReplaceAll (1,100)",
            "user=[a-z]+",
            "2.4× vs coregex",
            {"ggrep": 2077, "coregex": 882, "re2": 369, "grafana": 356, "stdlib": 331, "regexp2": None},
        ),
    ]

    chart_x0 = 264
    chart_x1 = 860
    chart_w = chart_x1 - chart_x0

    min_log = math.log10(10.0)
    max_log = math.log10(250000.0)

    def x_for(val: float) -> float:
        t = (math.log10(val) - min_log) / (max_log - min_log)
        t = max(0.0, min(1.0, t))
        return chart_x0 + t * chart_w

    bar_h = 8.5
    bar_gap = 2.0
    group_inner = len(libs) * bar_h + (len(libs) - 1) * bar_gap
    group_pad_y = 14
    group_h = group_inner + group_pad_y

    top_y = 128
    bottom_y = top_y + len(workloads) * group_h
    H = bottom_y + 56

    parts = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="ggrep/regexp vs Go Regex Ecosystem Benchmark">',
        "<defs>",
        '  <linearGradient id="ggrepBar" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#1d4ed8"/>',
        '    <stop offset="100%" stop-color="#3b82f6"/>',
        "  </linearGradient>",
        "</defs>",
        "<style>",
        f'  .title {{ font: 700 18px {FONT_SANS}; fill: #0f172a; }}',
        f'  .subtitle {{ font: 400 12px {FONT_SANS}; fill: #475569; }}',
        f'  .legend {{ font: 600 11.5px {FONT_SANS}; fill: #334155; }}',
        f'  .axis {{ font: 500 10.5px {FONT_MONO}; fill: #64748b; }}',
        f'  .wname {{ font: 700 12px {FONT_SANS}; fill: #0f172a; }}',
        f'  .wpat {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .wbadge {{ font: 700 10px {FONT_SANS}; fill: #1d4ed8; }}',
        f'  .val-hero {{ font: 700 10px {FONT_MONO}; fill: #1e40af; }}',
        f'  .val {{ font: 400 9.5px {FONT_MONO}; fill: #475569; }}',
        f'  .val-na {{ font: 400 9.5px {FONT_MONO}; fill: #94a3b8; }}',
        f'  .note {{ font: 400 10.5px {FONT_SANS}; fill: #64748b; }}',
        "</style>",
        f'<rect x="0.5" y="0.5" width="{W-1}" height="{H-1}" rx="12" fill="#ffffff" stroke="#e2e8f0" stroke-width="1"/>',
        '<text x="24" y="34" class="title">ggrep/regexp vs Go Regex Ecosystem — Throughput (MB/s, log₁₀ scale)</text>',
        '<text x="24" y="54" class="subtitle">Apple M5 Ultra (darwin/arm64) · Go 1.27.4 GOEXPERIMENT=simd · Single Core · Higher is better</text>',
    ]

    lx = 24
    ly = 76
    legend_widths = [132, 128, 146, 136, 124, 130]
    for (key, label, color), lw in zip(libs, legend_widths):
        fill = "url(#ggrepBar)" if key == "ggrep" else color
        parts.append(f'<rect x="{lx}" y="{ly-9}" width="12" height="10" rx="2.5" fill="{fill}"/>')
        parts.append(f'<text x="{lx+17}" y="{ly}" class="legend">{esc(label)}</text>')
        lx += lw

    parts.append(f'<line x1="24" y1="96" x2="{W-24}" y2="96" stroke="#e2e8f0" stroke-width="1"/>')

    for idx in range(len(workloads)):
        gy = top_y + idx * group_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy}" width="{W-32}" height="{group_h}" rx="6" fill="#f8fafc"/>')

    ticks = [
        (10, "10 MB/s"),
        (100, "100 MB/s"),
        (1000, "1 GB/s"),
        (10000, "10 GB/s"),
        (100000, "100 GB/s"),
    ]
    for val, lbl in ticks:
        gx = x_for(val)
        stroke = "#cbd5e1" if val == 10 else "#e2e8f0"
        dash = "" if val == 10 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{top_y-6}" x2="{gx:.1f}" y2="{bottom_y+4}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{top_y-12}" text-anchor="middle" class="axis">{esc(lbl)}</text>')
        parts.append(f'<text x="{gx:.1f}" y="{bottom_y+18}" text-anchor="middle" class="axis">{esc(lbl)}</text>')

    for idx, (wname, wpat, wbadge, vals) in enumerate(workloads):
        gy = top_y + idx * group_h
        by0 = gy + group_pad_y / 2.0
        mid_y = gy + group_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-11:.1f}" text-anchor="end" class="wname">{esc(wname)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+4:.1f}" text-anchor="end" class="wpat">{esc(wpat)}</text>')
        pill_w = max(86, len(wbadge) * 5.8 + 14)
        pill_x = chart_x0 - 14 - pill_w
        parts.append(f'<rect x="{pill_x:.1f}" y="{mid_y+11:.1f}" width="{pill_w:.1f}" height="15" rx="7.5" fill="#eff6ff" stroke="#bfdbfe" stroke-width="0.75"/>')
        parts.append(f'<text x="{pill_x + pill_w/2:.1f}" y="{mid_y+21.5:.1f}" text-anchor="middle" class="wbadge">{esc(wbadge)}</text>')

        for li, (key, _, color) in enumerate(libs):
            by = by0 + li * (bar_h + bar_gap)
            v = vals[key]
            if v is None:
                parts.append(f'<text x="{chart_x0+6}" y="{by+bar_h-1:.1f}" class="val-na">— (N/A)</text>')
                continue
            bx1 = x_for(v)
            bw = max(3.0, bx1 - chart_x0)
            fill = "url(#ggrepBar)" if key == "ggrep" else color
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h:.1f}" rx="2" fill="{fill}"/>')
            vstr = f"{v:,}"
            vcls = "val-hero" if key == "ggrep" else "val"
            parts.append(f'<text x="{chart_x0+bw+6:.1f}" y="{by+bar_h-1.0:.1f}" class="{vcls}">{vstr}</text>')

    parts.append(
        f'<text x="24" y="{H-14}" class="note">'
        "Workloads #1–#8: 1.01 MB realistic log buffer (1 match at end). "
        "#9–#10: 101 KB buffer (1,100 dense matches). Values in MB/s (log₁₀ scale)."
        "</text>"
    )
    parts.append("</svg>")
    return "\n".join(parts) + "\n"


def generate_cli_vs_ripgrep_svg() -> str:
    W = 960
    chart_x0 = 248
    chart_x1 = 830
    chart_w = chart_x1 - chart_x0

    panel_a_rows = [
        ("EN literal", "Sherlock Holmes", 0.131, 0.131, 0.037, "3.5×"),
        ("EN literal -ni", "-ni 'Sherlock Holmes'", 0.255, 0.154, 0.043, "5.9×"),
        ("EN alternate -ni", "-ni 5 Sherlock names", 0.419, 0.336, 0.053, "7.9×"),
        ("EN no_literal (ASCII)", "(?-u)\\w{5}\\s+... (7×)", 1.962, 0.556, 0.061, "32.2×"),
        ("RU alternate -ni", "-ni 5 Cyrillic names", 0.985, 0.222, 0.047, "21.0×"),
        ("RU no_literal (UTF-8)", "\\w{5}\\s+... (7×)", 2.215, 1.013, 0.099, "22.4×"),
    ]

    panel_b_rows = [
        ("-P lookbehind", "(?<=EXPORT_SYMBOL\\()[a-z0-9_]+", 1.207, 0.847, 0.109, "11.1×"),
        ("linux_literal", "-n PM_RESUME", 0.891, 0.869, 0.112, "7.9×"),
        ("linux_literal_casei", "-ni PM_RESUME", 0.885, 0.843, 0.115, "7.7×"),
        ("linux_word", "-nw PM_RESUME", 0.898, 0.879, 0.119, "7.5×"),
        ("-l EXPORT_SYMBOL", "files-with-matches (-l)", 0.931, 0.874, 0.131, "7.1×"),
        ("linux_alternates_casei", "-ni 4 PCI alternates", 0.900, 0.859, 0.136, "6.6×"),
        ("linux_re_literal_suffix", "-n [A-Z]+_RESUME", 0.875, 0.841, 0.160, "5.5×"),
        ("--files", "file listing (79,353 files)", 0.084, 0.083, 0.018, "4.6×"),
    ]

    bar_h = 11
    bar_gap = 3
    group_inner = 3 * bar_h + 2 * bar_gap
    group_pad_y = 14
    group_h = group_inner + group_pad_y

    pa_title_y = 86
    pa_legend_y = 108
    pa_top_y = 136
    pa_bot_y = pa_top_y + len(panel_a_rows) * group_h

    pb_title_y = pa_bot_y + 52
    pb_legend_y = pb_title_y + 22
    pb_top_y = pb_legend_y + 28
    pb_bot_y = pb_top_y + len(panel_b_rows) * group_h

    H = pb_bot_y + 54

    parts = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="ggrep vs ripgrep 16.0.0 Corpus Benchmarks">',
        "<defs>",
        '  <linearGradient id="ggrepBlue" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#1d4ed8"/>',
        '    <stop offset="100%" stop-color="#3b82f6"/>',
        "  </linearGradient>",
        '  <linearGradient id="ggrepCache" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#047857"/>',
        '    <stop offset="100%" stop-color="#10b981"/>',
        "  </linearGradient>",
        "</defs>",
        "<style>",
        f'  .title {{ font: 700 18px {FONT_SANS}; fill: #0f172a; }}',
        f'  .subtitle {{ font: 400 12px {FONT_SANS}; fill: #475569; }}',
        f'  .sec {{ font: 700 13.5px {FONT_SANS}; fill: #0f172a; }}',
        f'  .legend {{ font: 600 11.5px {FONT_SANS}; fill: #334155; }}',
        f'  .axis {{ font: 500 10.5px {FONT_MONO}; fill: #64748b; }}',
        f'  .wname {{ font: 700 12px {FONT_SANS}; fill: #0f172a; }}',
        f'  .wpat {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-rg {{ font: 400 10.5px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-j1 {{ font: 600 10.5px {FONT_MONO}; fill: #0284c7; }}',
        f'  .val-gg {{ font: 700 10.5px {FONT_MONO}; fill: #1e40af; }}',
        f'  .val-ca {{ font: 700 10.5px {FONT_MONO}; fill: #047857; }}',
        f'  .badge-blue {{ font: 700 10.5px {FONT_SANS}; fill: #1d4ed8; }}',
        f'  .badge-green {{ font: 700 10.5px {FONT_SANS}; fill: #047857; }}',
        f'  .note {{ font: 400 10.5px {FONT_SANS}; fill: #64748b; }}',
        "</style>",
        f'<rect x="0.5" y="0.5" width="{W-1}" height="{H-1}" rx="12" fill="#ffffff" stroke="#e2e8f0" stroke-width="1"/>',
        '<text x="24" y="34" class="title">ggrep vs ripgrep 16.0.0 — Corpus Benchmarks (Wall Time, Lower is Better)</text>',
        '<text x="24" y="54" class="subtitle">Apple M5 Ultra (darwin/arm64) · ripgrep benchsuite (mean of 3 runs, warm cache) · 100% identical match counts</text>',
        f'<line x1="24" y1="66" x2="{W-24}" y2="66" stroke="#e2e8f0" stroke-width="1"/>',
    ]

    # Panel A
    parts.append(f'<text x="24" y="{pa_title_y}" class="sec">A. Large Single Files — OpenSubtitles EN (1.5 GB) &amp; RU (1.6 GB)</text>')
    leg_a = [
        ("#94a3b8", "ripgrep 16.0.0"),
        ("#60a5fa", "ggrep -j1 (1 core)"),
        ("url(#ggrepBlue)", "ggrep (all cores)"),
    ]
    lx = 24
    for col, lbl in leg_a:
        parts.append(f'<rect x="{lx}" y="{pa_legend_y-9}" width="12" height="10" rx="2.5" fill="{col}"/>')
        parts.append(f'<text x="{lx+17}" y="{pa_legend_y}" class="legend">{esc(lbl)}</text>')
        lx += 165

    pa_max = 2.4

    def xa(v: float) -> float:
        return chart_x0 + (v / pa_max) * chart_w

    for idx in range(len(panel_a_rows)):
        gy = pa_top_y + idx * group_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy}" width="{W-32}" height="{group_h}" rx="6" fill="#f8fafc"/>')

    for tv in [0.0, 0.5, 1.0, 1.5, 2.0, 2.4]:
        gx = xa(tv)
        stroke = "#cbd5e1" if tv == 0.0 else "#e2e8f0"
        dash = "" if tv == 0.0 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{pa_top_y-4}" x2="{gx:.1f}" y2="{pa_bot_y+4}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{pa_bot_y+18}" text-anchor="middle" class="axis">{tv:.1f}s</text>')

    for idx, (name, pat, v_rg, v_j1, v_all, sp) in enumerate(panel_a_rows):
        gy = pa_top_y + idx * group_h
        by0 = gy + group_pad_y / 2.0
        mid_y = gy + group_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+12:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')

        bars = [
            (v_rg, "#94a3b8", "val-rg"),
            (v_j1, "#60a5fa", "val-j1"),
            (v_all, "url(#ggrepBlue)", "val-gg"),
        ]
        for bi, (val, col, vcls) in enumerate(bars):
            by = by0 + bi * (bar_h + bar_gap)
            bw = max(3.0, xa(val) - chart_x0)
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2.5" fill="{col}"/>')
            parts.append(f'<text x="{chart_x0+bw+6:.1f}" y="{by+bar_h-1.5:.1f}" class="{vcls}">{val:.3f}s</text>')

        pill_x = 872
        parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="62" height="20" rx="10" fill="#eff6ff" stroke="#bfdbfe" stroke-width="0.9"/>')
        parts.append(f'<text x="{pill_x+31}" y="{mid_y+4:.1f}" text-anchor="middle" class="badge-blue">{esc(sp)}</text>')

    parts.append(f'<line x1="24" y1="{pa_bot_y+30}" x2="{W-24}" y2="{pa_bot_y+30}" stroke="#e2e8f0" stroke-width="1"/>')

    # Panel B
    parts.append(f'<text x="24" y="{pb_title_y}" class="sec">B. Linux Kernel Tree — BurntSushi/linux (79,353 files, v3 index)</text>')
    leg_b = [
        ("#94a3b8", "ripgrep 16.0.0", 156),
        ("url(#ggrepBlue)", "ggrep (uncached)", 168),
        ("url(#ggrepCache)", "ggrep --cache (v3 mmap trigram + Bloom, strict)", 360),
    ]
    lx = 24
    for col, lbl, step in leg_b:
        parts.append(f'<rect x="{lx}" y="{pb_legend_y-9}" width="12" height="10" rx="2.5" fill="{col}"/>')
        parts.append(f'<text x="{lx+17}" y="{pb_legend_y}" class="legend">{esc(lbl)}</text>')
        lx += step

    pb_max = 1.3

    def xb(v: float) -> float:
        return chart_x0 + (v / pb_max) * chart_w

    for idx in range(len(panel_b_rows)):
        gy = pb_top_y + idx * group_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy}" width="{W-32}" height="{group_h}" rx="6" fill="#f8fafc"/>')

    for tv in [0.0, 0.25, 0.5, 0.75, 1.0, 1.25]:
        gx = xb(tv)
        stroke = "#cbd5e1" if tv == 0.0 else "#e2e8f0"
        dash = "" if tv == 0.0 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{pb_top_y-4}" x2="{gx:.1f}" y2="{pb_bot_y+4}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{pb_bot_y+18}" text-anchor="middle" class="axis">{tv:.2g}s</text>')

    for idx, (name, pat, v_rg, v_gg, v_ca, sp) in enumerate(panel_b_rows):
        gy = pb_top_y + idx * group_h
        by0 = gy + group_pad_y / 2.0
        mid_y = gy + group_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+12:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')

        bars = [
            (v_rg, "#94a3b8", "val-rg"),
            (v_gg, "url(#ggrepBlue)", "val-gg"),
            (v_ca, "url(#ggrepCache)", "val-ca"),
        ]
        for bi, (val, col, vcls) in enumerate(bars):
            by = by0 + bi * (bar_h + bar_gap)
            bw = max(3.0, xb(val) - chart_x0)
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2.5" fill="{col}"/>')
            parts.append(f'<text x="{chart_x0+bw+6:.1f}" y="{by+bar_h-1.5:.1f}" class="{vcls}">{val:.3f}s</text>')

        pill_x = 872
        is_cached_best = v_ca < v_gg
        bg = "#ecfdf5" if is_cached_best else "#eff6ff"
        st = "#a7f3d0" if is_cached_best else "#bfdbfe"
        bcls = "badge-green" if is_cached_best else "badge-blue"
        parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="62" height="20" rx="10" fill="{bg}" stroke="{st}" stroke-width="0.9"/>')
        parts.append(f'<text x="{pill_x+31}" y="{mid_y+4:.1f}" text-anchor="middle" class="{bcls}">{esc(sp)}</text>')

    parts.append(
        f'<text x="24" y="{H-14}" class="note">'
        "Right-hand badges show speedup vs ripgrep 16.0.0 (best mode). "
        "Panel B uses v3 persistent mmap index (default in gg v0.9+); reproduce with make benchsuite-linux &amp; make bench-rg-ext."
        "</text>"
    )
    parts.append("</svg>")
    return "\n".join(parts) + "\n"


def generate_rg_extended_svg() -> str:
    """Three-panel extended chart: gg v0.9.2 vs ripgrep 16.0.0 vs bgrep 0.1.7 (-l/-c/--files/-P/-z/\\b regex)."""
    W = 960
    chart_x0 = 248
    chart_w = 560  # bars end by 808; values 814..864; badge 870..936

    # (label, pattern/desc, rg_ms, bgrep_ms, gg_raw_ms, gg_cache_ms_or_None, badge_vs_rg)
    panel_a_rows = [
        ("-P lookbehind", "(?<=EXPORT_SYMBOL\\()[a-z0-9_]+", 1207.34, 858.06, 846.64, 108.51, "11.1×"),
        ("-l EXPORT_SYMBOL", "files-with-matches", 930.52, 884.41, 873.65, 131.36, "7.08×"),
        ("-c EXPORT_SYMBOL", "per-file match counts", 923.88, 862.86, 851.68, 135.74, "6.81×"),
        ("--files", "79,353 files listed", 83.87, 78.82, 83.24, 18.28, "4.59×"),
        ("-P lookahead", "[a-z_]+(?=_init\\()", 978.83, 878.18, 916.07, 316.84, "3.09×"),
        ("-P backreference", "([a-z]{5,})_\\1", 955.60, 1022.97, 1196.73, 987.96, "0.97×"),
    ]

    panel_b_rows = [
        ("-z literal (150 .gz)", "-z 'static ' (in-process)", 67.15, 11.54, 19.88, None, "3.38×"),
        ("-c 'static ' (fs)", "2,139 files · counts", 45.92, 27.00, 27.42, 21.75, "2.11×"),
        ("-l 'static ' (fs)", "2,139 files · paths", 44.36, 26.14, 26.89, 21.19, "2.09×"),
        ("3-way alt (fs)", "mutex|spin|rcu_read_lock", 30.08, 28.30, 29.44, 15.03, "2.00×"),
        ("--files (fs)", "2,139 files listed", 9.43, 5.62, 6.82, 4.91, "1.92×"),
        ("-P lookahead (fs)", "[a-z_]+(?=_init\\()", 32.66, 27.82, 27.44, 17.12, "1.91×"),
        ("-P lookbehind (fs)", "(?<=static int )[a-z_]+\\(", 37.57, 32.45, 32.14, 26.35, "1.43×"),
    ]

    panel_c_rows = [
        ("EN 1.5GB -P backref", "\\b([a-z]{5,}) \\1\\b", 6114.35, 3590.91, 1043.80, "5.86×"),
        ("EN 1.5GB date regex", "\\b[0-9]{4}-[0-9]{2}-[0-9]{2}\\b", 172.58, 62.45, 56.87, "3.03×"),
    ]

    bar_h = 9
    bar_gap = 2.5
    group_4_h = 4 * bar_h + 3 * bar_gap + 12  # 55.5
    group_3_h = 3 * bar_h + 2 * bar_gap + 14  # 46

    pa_title_y = 86
    pa_legend_y = 108
    pa_top_y = 132
    pa_bot_y = pa_top_y + len(panel_a_rows) * group_4_h

    pb_title_y = pa_bot_y + 46
    pb_top_y = pb_title_y + 20
    pb_bot_y = pb_top_y + len(panel_b_rows) * group_4_h

    pc_title_y = pb_bot_y + 46
    pc_top_y = pc_title_y + 20
    pc_bot_y = pc_top_y + len(panel_c_rows) * group_3_h

    H = int(pc_bot_y + 52)

    parts = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="ggrep Extended Benchmarks vs ripgrep 16.0.0 and bgrep 0.1.7">',
        "<defs>",
        '  <linearGradient id="extBlue" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#1d4ed8"/>',
        '    <stop offset="100%" stop-color="#3b82f6"/>',
        "  </linearGradient>",
        '  <linearGradient id="extCache" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#047857"/>',
        '    <stop offset="100%" stop-color="#10b981"/>',
        "  </linearGradient>",
        "</defs>",
        "<style>",
        f'  .title {{ font: 700 18px {FONT_SANS}; fill: #0f172a; }}',
        f'  .subtitle {{ font: 400 12px {FONT_SANS}; fill: #475569; }}',
        f'  .sec {{ font: 700 13.5px {FONT_SANS}; fill: #0f172a; }}',
        f'  .legend {{ font: 600 11.5px {FONT_SANS}; fill: #334155; }}',
        f'  .axis {{ font: 500 10.5px {FONT_MONO}; fill: #64748b; }}',
        f'  .wname {{ font: 700 11.5px {FONT_SANS}; fill: #0f172a; }}',
        f'  .wpat {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-rg {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-bg {{ font: 500 10px {FONT_MONO}; fill: #b45309; }}',
        f'  .val-gg {{ font: 700 10px {FONT_MONO}; fill: #1e40af; }}',
        f'  .val-ca {{ font: 700 10px {FONT_MONO}; fill: #047857; }}',
        f'  .badge-green {{ font: 700 10.5px {FONT_SANS}; fill: #047857; }}',
        f'  .badge-blue {{ font: 700 10.5px {FONT_SANS}; fill: #1d4ed8; }}',
        f'  .badge-slate {{ font: 700 10.5px {FONT_SANS}; fill: #475569; }}',
        f'  .note {{ font: 400 10.5px {FONT_SANS}; fill: #64748b; }}',
        "</style>",
        f'<rect x="0.5" y="0.5" width="{W-1}" height="{H-1}" rx="12" fill="#ffffff" stroke="#e2e8f0" stroke-width="1"/>',
        '<text x="24" y="34" class="title">ggrep Extended Workloads — vs ripgrep 16.0.0 &amp; bgrep 0.1.7 (Lower is Better)</text>',
        '<text x="24" y="54" class="subtitle">Apple M5 Ultra (darwin/arm64) · gg v0.9.2 · median of 5–7 rotated runs, warm cache · 100% identical match counts</text>',
        f'<line x1="24" y1="66" x2="{W-24}" y2="66" stroke="#e2e8f0" stroke-width="1"/>',
    ]

    def fmt_ms(v: float) -> str:
        if v >= 1000.0:
            return f"{v/1000.0:.2f}s"
        if v >= 100.0:
            return f"{v:.0f}ms"
        return f"{v:.1f}ms"

    # Shared Legend
    leg = [
        ("#94a3b8", "ripgrep 16.0.0 (+PCRE2 JIT)", 206),
        ("#f59e0b", "bgrep 0.1.7", 118),
        ("url(#extBlue)", "gg --no-cache", 136),
        ("url(#extCache)", "gg --cache (v3 default)", 200),
    ]
    lx = 24
    for col, lbl, step in leg:
        parts.append(f'<rect x="{lx}" y="{pa_legend_y-9}" width="12" height="10" rx="2.5" fill="{col}"/>')
        parts.append(f'<text x="{lx+17}" y="{pa_legend_y}" class="legend">{esc(lbl)}</text>')
        lx += step

    def render_4bar_panel(title, rows, top_y, bot_y, max_val, ticks, fmt_tick):
        parts.append(f'<text x="24" y="{top_y - (24 if title.startswith("A.") else 8):.1f}" class="sec">{esc(title)}</text>')
        for idx in range(len(rows)):
            gy = top_y + idx * group_4_h
            if idx % 2 == 0:
                parts.append(f'<rect x="16" y="{gy:.1f}" width="{W-32}" height="{group_4_h:.1f}" rx="6" fill="#f8fafc"/>')
        for tv in ticks:
            gx = chart_x0 + (tv / max_val) * chart_w
            stroke = "#cbd5e1" if tv == 0 else "#e2e8f0"
            dash = "" if tv == 0 else ' stroke-dasharray="3,3"'
            parts.append(f'<line x1="{gx:.1f}" y1="{top_y-4:.1f}" x2="{gx:.1f}" y2="{bot_y+4:.1f}" stroke="{stroke}" stroke-width="1"{dash}/>')
            parts.append(f'<text x="{gx:.1f}" y="{bot_y+17:.1f}" text-anchor="middle" class="axis">{esc(fmt_tick(tv))}</text>')

        for idx, (name, pat, v_rg, v_bg, v_raw, v_ca, sp) in enumerate(rows):
            gy = top_y + idx * group_4_h
            mid_y = gy + group_4_h / 2.0
            parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
            parts.append(f'<text x="{chart_x0-14}" y="{mid_y+11:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')

            bars = [
                (v_rg, "#94a3b8", "val-rg"),
                (v_bg, "#f59e0b", "val-bg"),
                (v_raw, "url(#extBlue)", "val-gg"),
            ]
            if v_ca is not None:
                bars.append((v_ca, "url(#extCache)", "val-ca"))
            inner_h = len(bars) * bar_h + (len(bars) - 1) * bar_gap
            by0 = gy + (group_4_h - inner_h) / 2.0
            for bi, (val, col, vcls) in enumerate(bars):
                by = by0 + bi * (bar_h + bar_gap)
                bw = max(3.0, (val / max_val) * chart_w)
                parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2" fill="{col}"/>')
                parts.append(f'<text x="{chart_x0+bw+5:.1f}" y="{by+bar_h-1:.1f}" class="{vcls}">{fmt_ms(val)}</text>')

            pill_x = 870
            is_win = float(sp.rstrip("×")) >= 1.0
            if not is_win:
                bg, st, bcls = "#f1f5f9", "#cbd5e1", "badge-slate"
            elif v_ca is not None:
                bg, st, bcls = "#ecfdf5", "#a7f3d0", "badge-green"
            else:
                bg, st, bcls = "#eff6ff", "#bfdbfe", "badge-blue"
            parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="66" height="20" rx="10" fill="{bg}" stroke="{st}" stroke-width="0.9"/>')
            parts.append(f'<text x="{pill_x+33}" y="{mid_y+4:.1f}" text-anchor="middle" class="{bcls}">{esc(sp)}</text>')

    parts.append(f'<text x="24" y="{pa_title_y}" class="sec">A. Linux Kernel Tree (79,353 files) — Output Modes &amp; -P Lookaround / Backreference</text>')
    for idx in range(len(panel_a_rows)):
        gy = pa_top_y + idx * group_4_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy:.1f}" width="{W-32}" height="{group_4_h:.1f}" rx="6" fill="#f8fafc"/>')
    for tv in [0, 250, 500, 750, 1000, 1250]:
        gx = chart_x0 + (tv / 1300.0) * chart_w
        stroke = "#cbd5e1" if tv == 0 else "#e2e8f0"
        dash = "" if tv == 0 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{pa_top_y-4:.1f}" x2="{gx:.1f}" y2="{pa_bot_y+4:.1f}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{pa_bot_y+17:.1f}" text-anchor="middle" class="axis">{tv}ms</text>')
    for idx, (name, pat, v_rg, v_bg, v_raw, v_ca, sp) in enumerate(panel_a_rows):
        gy = pa_top_y + idx * group_4_h
        mid_y = gy + group_4_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+11:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')
        bars = [
            (v_rg, "#94a3b8", "val-rg"),
            (v_bg, "#f59e0b", "val-bg"),
            (v_raw, "url(#extBlue)", "val-gg"),
            (v_ca, "url(#extCache)", "val-ca"),
        ]
        inner_h = 4 * bar_h + 3 * bar_gap
        by0 = gy + (group_4_h - inner_h) / 2.0
        for bi, (val, col, vcls) in enumerate(bars):
            by = by0 + bi * (bar_h + bar_gap)
            bw = max(3.0, (val / 1300.0) * chart_w)
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2" fill="{col}"/>')
            parts.append(f'<text x="{chart_x0+bw+5:.1f}" y="{by+bar_h-1:.1f}" class="{vcls}">{fmt_ms(val)}</text>')
        pill_x = 870
        is_win = float(sp.rstrip("×")) >= 1.0
        bg, st, bcls = ("#ecfdf5", "#a7f3d0", "badge-green") if is_win else ("#f1f5f9", "#cbd5e1", "badge-slate")
        parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="66" height="20" rx="10" fill="{bg}" stroke="{st}" stroke-width="0.9"/>')
        parts.append(f'<text x="{pill_x+33}" y="{mid_y+4:.1f}" text-anchor="middle" class="{bcls}">{esc(sp)}</text>')

    parts.append(f'<line x1="24" y1="{pa_bot_y+27:.1f}" x2="{W-24}" y2="{pa_bot_y+27:.1f}" stroke="#e2e8f0" stroke-width="1"/>')

    render_4bar_panel(
        "B. Medium Tree (linux/fs, 2,139 files) & Compressed Search (-z over 150 .c.gz files)",
        panel_b_rows, pb_top_y, pb_bot_y, 72.0, [0, 15, 30, 45, 60, 70], lambda t: f"{t}ms",
    )

    parts.append(f'<line x1="24" y1="{pb_bot_y+27:.1f}" x2="{W-24}" y2="{pb_bot_y+27:.1f}" stroke="#e2e8f0" stroke-width="1"/>')

    # Panel C: normalized to rg = 100% so 57 ms and 6.1 s both display clearly
    parts.append(f'<text x="24" y="{pc_title_y:.1f}" class="sec">C. Huge Single File (OpenSubtitles EN, 1.5 GB) — Relative Wall Time (rg = 100%)</text>')
    for idx in range(len(panel_c_rows)):
        gy = pc_top_y + idx * group_3_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy:.1f}" width="{W-32}" height="{group_3_h:.1f}" rx="6" fill="#f8fafc"/>')
    for pct in [0, 25, 50, 75, 100]:
        gx = chart_x0 + (pct / 100.0) * chart_w
        stroke = "#cbd5e1" if pct == 0 else "#e2e8f0"
        dash = "" if pct == 0 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{pc_top_y-4:.1f}" x2="{gx:.1f}" y2="{pc_bot_y+4:.1f}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{pc_bot_y+17:.1f}" text-anchor="middle" class="axis">{pct}%</text>')
    for idx, (name, pat, v_rg, v_bg, v_raw, sp) in enumerate(panel_c_rows):
        gy = pc_top_y + idx * group_3_h
        mid_y = gy + group_3_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+11:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')
        bars = [
            (v_rg, "#94a3b8", "val-rg"),
            (v_bg, "#f59e0b", "val-bg"),
            (v_raw, "url(#extBlue)", "val-gg"),
        ]
        inner_h = 3 * bar_h + 2 * bar_gap
        by0 = gy + (group_3_h - inner_h) / 2.0
        for bi, (val, col, vcls) in enumerate(bars):
            by = by0 + bi * (bar_h + bar_gap)
            bw = max(3.0, (val / v_rg) * chart_w)
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2" fill="{col}"/>')
            parts.append(f'<text x="{chart_x0+bw+5:.1f}" y="{by+bar_h-1:.1f}" class="{vcls}">{fmt_ms(val)}</text>')
        pill_x = 870
        parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="66" height="20" rx="10" fill="#eff6ff" stroke="#bfdbfe" stroke-width="0.9"/>')
        parts.append(f'<text x="{pill_x+33}" y="{mid_y+4:.1f}" text-anchor="middle" class="badge-blue">{esc(sp)}</text>')

    parts.append(
        f'<text x="24" y="{H-14}" class="note">'
        "Right-hand badges show gg speedup vs ripgrep 16.0.0 (cached for trees, raw for single file &amp; -z). "
        "Reproduce with: make bench-rg-ext."
        "</text>"
    )
    parts.append("</svg>")
    return "\n".join(parts) + "\n"


def generate_fd_vs_fd_svg() -> str:
    """Two-panel chart comparing gg --fd (uncached & --cache) against fd 10.5.2."""
    W = 960
    chart_x0 = 236
    chart_w = 576  # bar max ends at 812; labels 818..866; badge 872..934

    panel_a_rows = [
        ("All default entries", ". (84,538 entries)", 73.7, 80.6, 16.7, "4.4×"),
        ("Single extension", "-e c -t f (32,302)", 72.7, 82.0, 14.6, "5.0×"),
        ("Basename regex", "suspend (46 hits)", 71.7, 79.2, 13.0, "5.5×"),
        ("Case-sensitive regex", "-s Kconfig (1,719)", 72.3, 79.5, 12.8, "5.7×"),
        ("Full-path regex", "-p drivers/gpu/.*\\.c$", 72.7, 80.1, 18.1, "4.0×"),
        ("Dirs / Symlinks", "-t d (5,129) · -t l (56)", 73.5, 78.8, 13.1, "5.6×"),
        ("Size filter", "-t f -S +100k (1,148)", 176.6, 97.3, 57.0, "3.1×"),
        ("Max depth 3", "-d 3 (17,258 entries)", 24.5, 15.8, 13.7, "1.8×"),
    ]

    panel_b_rows = [
        ("1 core (-j 1)", "default . (84,538 entries)", 181.3, 148.0, "1.22×"),
        ("4 cores (-j 4)", "default . (84,538 entries)", 117.9, 95.4, "1.24×"),
        ("8 cores (-j 8)", "default . (84,538 entries)", 93.7, 86.6, "1.08×"),
        ("16 cores (-j 16)", "default . (84,538 entries)", 81.2, 81.5, "1.00×"),
    ]

    bar_h = 10
    bar_gap = 3
    group_a_h = 3 * bar_h + 2 * bar_gap + 14  # 50
    group_b_h = 2 * bar_h + bar_gap + 16      # 39

    pa_title_y = 86
    pa_legend_y = 108
    pa_top_y = 122
    pa_bot_y = pa_top_y + len(panel_a_rows) * group_a_h

    pb_title_y = pa_bot_y + 52
    pb_legend_y = pb_title_y + 22
    pb_top_y = pb_legend_y + 14
    pb_bot_y = pb_top_y + len(panel_b_rows) * group_b_h
    H = pb_bot_y + 54

    parts = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="gg --fd vs fd 10.5.2 Benchmarks">',
        "<defs>",
        '  <linearGradient id="fdBlue" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#1d4ed8"/>',
        '    <stop offset="100%" stop-color="#3b82f6"/>',
        "  </linearGradient>",
        '  <linearGradient id="fdCache" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#047857"/>',
        '    <stop offset="100%" stop-color="#10b981"/>',
        "  </linearGradient>",
        "</defs>",
        "<style>",
        f'  .title {{ font: 700 18px {FONT_SANS}; fill: #0f172a; }}',
        f'  .sub {{ font: 400 12px {FONT_SANS}; fill: #475569; }}',
        f'  .sec {{ font: 700 13.5px {FONT_SANS}; fill: #0f172a; }}',
        f'  .legend {{ font: 600 11px {FONT_SANS}; fill: #334155; }}',
        f'  .wname {{ font: 600 12px {FONT_SANS}; fill: #0f172a; }}',
        f'  .wpat {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .axis {{ font: 500 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-fd {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-gg {{ font: 700 10px {FONT_MONO}; fill: #1e40af; }}',
        f'  .val-ca {{ font: 700 10px {FONT_MONO}; fill: #047857; }}',
        f'  .badge-blue {{ font: 700 10.5px {FONT_SANS}; fill: #1d4ed8; }}',
        f'  .badge-green {{ font: 700 10.5px {FONT_SANS}; fill: #047857; }}',
        f'  .note {{ font: 400 10.5px {FONT_SANS}; fill: #64748b; }}',
        "</style>",
        f'<rect x="0.5" y="0.5" width="{W-1}" height="{H-1}" rx="12" fill="#ffffff" stroke="#e2e8f0" stroke-width="1"/>',
        '<text x="24" y="34" class="title">gg --fd vs fd 10.5.2 — Linux Kernel Tree</text>',
        '<text x="24" y="54" class="sub">Apple M5 Ultra (darwin/arm64) · BurntSushi/linux (79,353 files, 5,130 dirs, 56 symlinks) · median ms, lower is better · 100% identical counts</text>',
        f'<line x1="24" y1="66" x2="{W-24}" y2="66" stroke="#e2e8f0" stroke-width="1"/>',
    ]

    # Panel A
    parts.append(f'<text x="24" y="{pa_title_y}" class="sec">A. Workloads — Default All Cores (median wall time, ms)</text>')
    leg_a = [
        ("#94a3b8", "fd 10.5.2 (Rust)", 160),
        ("url(#fdBlue)", "gg --fd (uncached, work-stealing)", 246),
        ("url(#fdCache)", "gg --fd --cache (shared mmap index v3, dir-strict)", 340),
    ]
    lx = 24
    for col, lbl, step in leg_a:
        parts.append(f'<rect x="{lx}" y="{pa_legend_y-9}" width="12" height="10" rx="2.5" fill="{col}"/>')
        parts.append(f'<text x="{lx+17}" y="{pa_legend_y}" class="legend">{esc(lbl)}</text>')
        lx += step

    pa_max = 180.0

    def xa(v: float) -> float:
        return chart_x0 + (v / pa_max) * chart_w

    for idx in range(len(panel_a_rows)):
        gy = pa_top_y + idx * group_a_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy}" width="{W-32}" height="{group_a_h}" rx="6" fill="#f8fafc"/>')

    for tv in [0, 30, 60, 90, 120, 150, 180]:
        gx = xa(tv)
        stroke = "#cbd5e1" if tv == 0 else "#e2e8f0"
        dash = "" if tv == 0 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{pa_top_y-4}" x2="{gx:.1f}" y2="{pa_bot_y+4}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{pa_bot_y+18}" text-anchor="middle" class="axis">{tv}ms</text>')

    for idx, (name, pat, v_fd, v_gg, v_ca, sp) in enumerate(panel_a_rows):
        gy = pa_top_y + idx * group_a_h
        by0 = gy + 7
        mid_y = gy + group_a_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+12:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')

        bars = [
            (v_fd, "#94a3b8", "val-fd"),
            (v_gg, "url(#fdBlue)", "val-gg"),
            (v_ca, "url(#fdCache)", "val-ca"),
        ]
        for bi, (val, col, vcls) in enumerate(bars):
            by = by0 + bi * (bar_h + bar_gap)
            bw = max(4.0, xa(val) - chart_x0)
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2.5" fill="{col}"/>')
            parts.append(f'<text x="{chart_x0+bw+6:.1f}" y="{by+bar_h-1.5:.1f}" class="{vcls}">{val:.1f}ms</text>')

        pill_x = 872
        parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="62" height="20" rx="10" fill="#ecfdf5" stroke="#a7f3d0" stroke-width="0.9"/>')
        parts.append(f'<text x="{pill_x+31}" y="{mid_y+4:.1f}" text-anchor="middle" class="badge-green">{esc(sp)}</text>')

    parts.append(f'<line x1="24" y1="{pa_bot_y+30}" x2="{W-24}" y2="{pa_bot_y+30}" stroke="#e2e8f0" stroke-width="1"/>')

    # Panel B
    parts.append(f'<text x="24" y="{pb_title_y}" class="sec">B. Uncached Concurrency Scaling — Default Full Tree (.)</text>')
    leg_b = [
        ("#94a3b8", "fd 10.5.2 (Rust)", 160),
        ("url(#fdBlue)", "gg --fd (uncached)", 180),
    ]
    lx = 24
    for col, lbl, step in leg_b:
        parts.append(f'<rect x="{lx}" y="{pb_legend_y-9}" width="12" height="10" rx="2.5" fill="{col}"/>')
        parts.append(f'<text x="{lx+17}" y="{pb_legend_y}" class="legend">{esc(lbl)}</text>')
        lx += step

    pb_max = 200.0

    def xb(v: float) -> float:
        return chart_x0 + (v / pb_max) * chart_w

    for idx in range(len(panel_b_rows)):
        gy = pb_top_y + idx * group_b_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy}" width="{W-32}" height="{group_b_h}" rx="6" fill="#f8fafc"/>')

    for tv in [0, 40, 80, 120, 160, 200]:
        gx = xb(tv)
        stroke = "#cbd5e1" if tv == 0 else "#e2e8f0"
        dash = "" if tv == 0 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{pb_top_y-4}" x2="{gx:.1f}" y2="{pb_bot_y+4}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{pb_bot_y+18}" text-anchor="middle" class="axis">{tv}ms</text>')

    for idx, (name, pat, v_fd, v_gg, sp) in enumerate(panel_b_rows):
        gy = pb_top_y + idx * group_b_h
        by0 = gy + 8
        mid_y = gy + group_b_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+12:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')

        bars = [
            (v_fd, "#94a3b8", "val-fd"),
            (v_gg, "url(#fdBlue)", "val-gg"),
        ]
        for bi, (val, col, vcls) in enumerate(bars):
            by = by0 + bi * (bar_h + bar_gap)
            bw = max(4.0, xb(val) - chart_x0)
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2.5" fill="{col}"/>')
            parts.append(f'<text x="{chart_x0+bw+6:.1f}" y="{by+bar_h-1.5:.1f}" class="{vcls}">{val:.1f}ms</text>')

        pill_x = 872
        parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="62" height="20" rx="10" fill="#eff6ff" stroke="#bfdbfe" stroke-width="0.9"/>')
        parts.append(f'<text x="{pill_x+31}" y="{mid_y+4:.1f}" text-anchor="middle" class="badge-blue">{esc(sp)}</text>')

    parts.append(
        f'<text x="24" y="{H-14}" class="note">'
        "Right-hand badges show speedup vs fd 10.5.2 (cached in Panel A, uncached in Panel B). "
        "Reproduce with: make bench-fd."
        "</text>"
    )
    parts.append("</svg>")
    return "\n".join(parts) + "\n"


def generate_find_vs_find_svg() -> str:
    """Horizontal grouped bar chart comparing gg --find (uncached & --cache) against /usr/bin/find."""
    W = 960
    chart_x0 = 226
    chart_w = 576  # bar max ends at 802; labels 808..866; badge 872..934

    rows = [
        ("All entries", "84,600 entries", 235.2, 77.3, 13.4, "17.6×"),
        ("C source files", "-name '*.c' -type f (32,303)", 265.4, 78.0, 12.9, "20.5×"),
        ("Header files", "-name '*.h' -type f (23,611)", 258.7, 77.2, 13.8, "18.8×"),
        ("Directories only", "-type d (5,149)", 227.6, 76.5, 11.3, "20.1×"),
        ("Symlinks only", "-type l (56)", 244.7, 76.1, 10.6, "23.0×"),
        ("Max depth 3", "-maxdepth 3 -type f (15,139)", 42.1, 15.0, 9.3, "4.5×"),
        ("Size > 100 KiB", "-type f -size +100k (1,107)", 241.8, 98.6, 73.4, "3.3×"),
    ]

    bar_h = 10
    bar_gap = 3
    group_h = 3 * bar_h + 2 * bar_gap + 14  # 50
    legend_y = 92
    top_y = 108
    bot_y = top_y + len(rows) * group_h
    H = bot_y + 54

    parts = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="gg --find vs /usr/bin/find Benchmarks">',
        "<defs>",
        '  <linearGradient id="fndBlue" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#1d4ed8"/>',
        '    <stop offset="100%" stop-color="#3b82f6"/>',
        "  </linearGradient>",
        '  <linearGradient id="fndCache" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#047857"/>',
        '    <stop offset="100%" stop-color="#10b981"/>',
        "  </linearGradient>",
        "</defs>",
        "<style>",
        f'  .title {{ font: 700 18px {FONT_SANS}; fill: #0f172a; }}',
        f'  .sub {{ font: 400 12px {FONT_SANS}; fill: #475569; }}',
        f'  .legend {{ font: 600 11px {FONT_SANS}; fill: #334155; }}',
        f'  .wname {{ font: 600 12px {FONT_SANS}; fill: #0f172a; }}',
        f'  .wpat {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .axis {{ font: 500 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-sys {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-gg {{ font: 700 10px {FONT_MONO}; fill: #1e40af; }}',
        f'  .val-ca {{ font: 700 10px {FONT_MONO}; fill: #047857; }}',
        f'  .badge-green {{ font: 700 10.5px {FONT_SANS}; fill: #047857; }}',
        f'  .note {{ font: 400 10.5px {FONT_SANS}; fill: #64748b; }}',
        "</style>",
        f'<rect x="0.5" y="0.5" width="{W-1}" height="{H-1}" rx="12" fill="#ffffff" stroke="#e2e8f0" stroke-width="1"/>',
        '<text x="24" y="34" class="title">gg --find vs /usr/bin/find — Linux Kernel Tree</text>',
        '<text x="24" y="54" class="sub">Apple M5 Ultra (darwin/arm64) · BurntSushi/linux (84,600 entries incl. .git &amp; symlinks) · median ms, lower is better · 100% identical counts</text>',
        f'<line x1="24" y1="68" x2="{W-24}" y2="68" stroke="#e2e8f0" stroke-width="1"/>',
    ]

    leg = [
        ("#94a3b8", "/usr/bin/find", 136),
        ("url(#fndBlue)", "gg --find (parallel, zero-stat d_type)", 260),
        ("url(#fndCache)", "gg --find --cache (shared mmap index v3, dir-strict)", 350),
    ]
    lx = 24
    for col, lbl, step in leg:
        parts.append(f'<rect x="{lx}" y="{legend_y-9}" width="12" height="10" rx="2.5" fill="{col}"/>')
        parts.append(f'<text x="{lx+17}" y="{legend_y}" class="legend">{esc(lbl)}</text>')
        lx += step

    max_v = 280.0

    def xv(v: float) -> float:
        return chart_x0 + (v / max_v) * chart_w

    for idx in range(len(rows)):
        gy = top_y + idx * group_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy}" width="{W-32}" height="{group_h}" rx="6" fill="#f8fafc"/>')

    for tv in [0, 50, 100, 150, 200, 250, 280]:
        gx = xv(tv)
        stroke = "#cbd5e1" if tv == 0 else "#e2e8f0"
        dash = "" if tv == 0 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{top_y-4}" x2="{gx:.1f}" y2="{bot_y+4}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{bot_y+18}" text-anchor="middle" class="axis">{tv}ms</text>')

    for idx, (name, pat, v_sys, v_gg, v_ca, sp) in enumerate(rows):
        gy = top_y + idx * group_h
        by0 = gy + 7
        mid_y = gy + group_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+12:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')

        bars = [
            (v_sys, "#94a3b8", "val-sys"),
            (v_gg, "url(#fndBlue)", "val-gg"),
            (v_ca, "url(#fndCache)", "val-ca"),
        ]
        for bi, (val, col, vcls) in enumerate(bars):
            by = by0 + bi * (bar_h + bar_gap)
            bw = max(4.0, xv(val) - chart_x0)
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2.5" fill="{col}"/>')
            parts.append(f'<text x="{chart_x0+bw+6:.1f}" y="{by+bar_h-1.5:.1f}" class="{vcls}">{val:.1f}ms</text>')

        pill_x = 872
        parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="62" height="20" rx="10" fill="#ecfdf5" stroke="#a7f3d0" stroke-width="0.9"/>')
        parts.append(f'<text x="{pill_x+31}" y="{mid_y+4:.1f}" text-anchor="middle" class="badge-green">{esc(sp)}</text>')

    parts.append(
        f'<text x="24" y="{H-14}" class="note">'
        "Right-hand badges show gg --find --cache speedup vs /usr/bin/find (uncached is 2.5×–3.4× faster). "
        "Reproduce with: make bench-find."
        "</text>"
    )
    parts.append("</svg>")
    return "\n".join(parts) + "\n"


def generate_grep_vs_grep_svg() -> str:
    """Log-scale horizontal bar chart comparing gg --grep (uncached & --cache) against /usr/bin/grep."""
    W = 960
    chart_x0 = 236
    chart_w = 556  # bar max ends at 792; labels 798..864; badge 870..936

    rows = [
        ("Literal (-rn)", "PM_RESUME (39 lines)", 7485.3, 711.8, 103.6, "72.3×"),
        ("Case-insensitive (-rni)", "PM_RESUME (536 lines)", 20478.4, 717.4, 104.8, "195.5×"),
        ("ERE alternation (-rnE)", "PM_RESUME|PM_SUSPEND (492)", 18073.2, 723.3, 119.6, "151.1×"),
        ("Word match (-rnw)", "PM_RESUME (9 lines)", 8153.6, 708.4, 96.2, "84.8×"),
        ("Files with match (-rl)", "PM_RESUME (13 files)", 7251.2, 705.9, 100.1, "72.4×"),
    ]

    bar_h = 11
    bar_gap = 3
    group_h = 3 * bar_h + 2 * bar_gap + 15  # 54
    legend_y = 92
    top_y = 108
    bot_y = top_y + len(rows) * group_h
    H = bot_y + 56

    min_l = math.log10(50.0)
    max_l = math.log10(30000.0)

    def xv(ms: float) -> float:
        t = (math.log10(ms) - min_l) / (max_l - min_l)
        return chart_x0 + max(0.0, min(1.0, t)) * chart_w

    def fmt_ms(ms: float) -> str:
        if ms >= 1000.0:
            return f"{ms/1000.0:.2f}s"
        return f"{ms:.1f}ms"

    parts = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="gg --grep vs /usr/bin/grep Benchmarks">',
        "<defs>",
        '  <linearGradient id="grpBlue" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#1d4ed8"/>',
        '    <stop offset="100%" stop-color="#3b82f6"/>',
        "  </linearGradient>",
        '  <linearGradient id="grpCache" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#047857"/>',
        '    <stop offset="100%" stop-color="#10b981"/>',
        "  </linearGradient>",
        "</defs>",
        "<style>",
        f'  .title {{ font: 700 18px {FONT_SANS}; fill: #0f172a; }}',
        f'  .sub {{ font: 400 12px {FONT_SANS}; fill: #475569; }}',
        f'  .legend {{ font: 600 11px {FONT_SANS}; fill: #334155; }}',
        f'  .wname {{ font: 600 12px {FONT_SANS}; fill: #0f172a; }}',
        f'  .wpat {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .axis {{ font: 500 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-sys {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .val-gg {{ font: 700 10px {FONT_MONO}; fill: #1e40af; }}',
        f'  .val-ca {{ font: 700 10px {FONT_MONO}; fill: #047857; }}',
        f'  .badge-green {{ font: 700 10.5px {FONT_SANS}; fill: #047857; }}',
        f'  .note {{ font: 400 10.5px {FONT_SANS}; fill: #64748b; }}',
        "</style>",
        f'<rect x="0.5" y="0.5" width="{W-1}" height="{H-1}" rx="12" fill="#ffffff" stroke="#e2e8f0" stroke-width="1"/>',
        '<text x="24" y="34" class="title">gg --grep vs /usr/bin/grep — Linux Kernel Tree</text>',
        '<text x="24" y="54" class="sub">Apple M5 Ultra (darwin/arm64) · BurntSushi/linux (79,353 files, ~1.2 GB) · log₁₀ scale, lower is better · 100% identical counts</text>',
        f'<line x1="24" y1="68" x2="{W-24}" y2="68" stroke="#e2e8f0" stroke-width="1"/>',
    ]

    leg = [
        ("#94a3b8", "/usr/bin/grep (BSD)", 168),
        ("url(#grpBlue)", "gg --grep (SIMD + parallel)", 216),
        ("url(#grpCache)", "gg --grep --cache (shared mmap trigram index v3, strict)", 370),
    ]
    lx = 24
    for col, lbl, step in leg:
        parts.append(f'<rect x="{lx}" y="{legend_y-9}" width="12" height="10" rx="2.5" fill="{col}"/>')
        parts.append(f'<text x="{lx+17}" y="{legend_y}" class="legend">{esc(lbl)}</text>')
        lx += step

    for idx in range(len(rows)):
        gy = top_y + idx * group_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy}" width="{W-32}" height="{group_h}" rx="6" fill="#f8fafc"/>')

    for tv, tlbl in [(50, "50ms"), (100, "100ms"), (500, "500ms"), (1000, "1s"), (5000, "5s"), (25000, "25s")]:
        gx = xv(tv)
        stroke = "#cbd5e1" if tv == 50 else "#e2e8f0"
        dash = "" if tv == 50 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{top_y-4}" x2="{gx:.1f}" y2="{bot_y+4}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{bot_y+18}" text-anchor="middle" class="axis">{tlbl}</text>')

    for idx, (name, pat, v_sys, v_gg, v_ca, sp) in enumerate(rows):
        gy = top_y + idx * group_h
        by0 = gy + 7
        mid_y = gy + group_h / 2.0
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y-3:.1f}" text-anchor="end" class="wname">{esc(name)}</text>')
        parts.append(f'<text x="{chart_x0-14}" y="{mid_y+12:.1f}" text-anchor="end" class="wpat">{esc(pat)}</text>')

        bars = [
            (v_sys, "#94a3b8", "val-sys"),
            (v_gg, "url(#grpBlue)", "val-gg"),
            (v_ca, "url(#grpCache)", "val-ca"),
        ]
        for bi, (val, col, vcls) in enumerate(bars):
            by = by0 + bi * (bar_h + bar_gap)
            bw = max(6.0, xv(val) - chart_x0)
            parts.append(f'<rect x="{chart_x0}" y="{by:.1f}" width="{bw:.1f}" height="{bar_h}" rx="2.5" fill="{col}"/>')
            parts.append(f'<text x="{chart_x0+bw+6:.1f}" y="{by+bar_h-1.5:.1f}" class="{vcls}">{fmt_ms(val)}</text>')

        pill_x = 870
        parts.append(f'<rect x="{pill_x}" y="{mid_y-10:.1f}" width="66" height="20" rx="10" fill="#ecfdf5" stroke="#a7f3d0" stroke-width="0.9"/>')
        parts.append(f'<text x="{pill_x+33}" y="{mid_y+4:.1f}" text-anchor="middle" class="badge-green">{esc(sp)}</text>')

    parts.append(
        f'<text x="24" y="{H-14}" class="note">'
        "Right-hand badges show gg --grep --cache speedup vs /usr/bin/grep (uncached is 10.3×–28.5× faster). "
        "Reproduce with: make bench-grep."
        "</text>"
    )
    parts.append("</svg>")
    return "\n".join(parts) + "\n"


def main():
    charts = [
        ("bench-summary-93e1a16.svg", generate_summary_svg()),
        ("bench-cli-vs-ripgrep.svg", generate_cli_vs_ripgrep_svg()),
        ("bench-rg-extended.svg", generate_rg_extended_svg()),
        ("bench-regexp-ecosystem.svg", generate_regexp_ecosystem_svg()),
        ("bench-fd-vs-fd.svg", generate_fd_vs_fd_svg()),
        ("bench-find-vs-find.svg", generate_find_vs_find_svg()),
        ("bench-grep-vs-grep.svg", generate_grep_vs_grep_svg()),
    ]
    for name, content in charts:
        path = os.path.join(OUT_DIR, name)
        with open(path, "w", encoding="utf-8") as f:
            f.write(content)
        print("Wrote", path)


if __name__ == "__main__":
    main()
