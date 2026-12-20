#!/usr/bin/env python3
"""Generate clean, GitHub-friendly SVG benchmark charts for ggrep.

Usage:
    python3 bench/gen_svgs.py

Writes SVGs into docs/assets/:
  - docs/assets/bench-summary.svg           (compact 2-column overview for README.md)
  - docs/assets/bench-cli-vs-ripgrep.svg    (full CLI corpus comparison vs ripgrep 16.0.0)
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
    """Comprehensive benchmark overview card for README.md covering all 5 targets."""
    W, H = 960, 628

    parts = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img" aria-label="ggrep Benchmark Overview">',
        "<defs>",
        '  <linearGradient id="sBlue" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#1d4ed8"/>',
        '    <stop offset="100%" stop-color="#3b82f6"/>',
        "  </linearGradient>",
        '  <linearGradient id="sGreen" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#047857"/>',
        '    <stop offset="100%" stop-color="#10b981"/>',
        "  </linearGradient>",
        '  <linearGradient id="sHeader" x1="0" y1="0" x2="1" y2="0">',
        '    <stop offset="0%" stop-color="#f8fafc"/>',
        '    <stop offset="100%" stop-color="#f1f5f9"/>',
        "  </linearGradient>",
        "</defs>",
        "<style>",
        f'  .title {{ font: 700 17px {FONT_SANS}; fill: #0f172a; }}',
        f'  .sub {{ font: 400 11px {FONT_SANS}; fill: #475569; }}',
        f'  .hw-pill {{ font: 600 10px {FONT_MONO}; fill: #334155; }}',
        f'  .kpi-lbl {{ font: 600 10px {FONT_SANS}; fill: #475569; }}',
        f'  .kpi-num-b {{ font: 800 22px {FONT_SANS}; fill: #1d4ed8; }}',
        f'  .kpi-num-g {{ font: 800 22px {FONT_SANS}; fill: #047857; }}',
        f'  .kpi-unit {{ font: 600 10px {FONT_SANS}; fill: #64748b; }}',
        f'  .kpi-sub {{ font: 400 9.5px {FONT_SANS}; fill: #64748b; }}',
        f'  .sec {{ font: 700 13px {FONT_SANS}; fill: #0f172a; }}',
        f'  .sec-hint {{ font: 400 10.5px {FONT_SANS}; fill: #64748b; }}',
        f'  .leg {{ font: 600 10.5px {FONT_SANS}; fill: #334155; }}',
        f'  .lbl {{ font: 700 11.5px {FONT_SANS}; fill: #0f172a; }}',
        f'  .pat {{ font: 400 9.5px {FONT_MONO}; fill: #64748b; }}',
        f'  .v-hero {{ font: 700 10px {FONT_MONO}; fill: #1e40af; }}',
        f'  .v-green {{ font: 700 10px {FONT_MONO}; fill: #047857; }}',
        f'  .v-muted {{ font: 400 10px {FONT_MONO}; fill: #64748b; }}',
        f'  .v-other {{ font: 600 10px {FONT_MONO}; fill: #b45309; }}',
        f'  .pill-b {{ font: 700 10px {FONT_SANS}; fill: #1d4ed8; }}',
        f'  .pill-g {{ font: 700 10px {FONT_SANS}; fill: #047857; }}',
        f'  .axis {{ font: 500 9.5px {FONT_MONO}; fill: #94a3b8; }}',
        f'  .mc-title {{ font: 700 11.5px {FONT_SANS}; fill: #0f172a; }}',
        f'  .mc-sub {{ font: 400 9.5px {FONT_SANS}; fill: #64748b; }}',
        f'  .mc-lbl {{ font: 600 10px {FONT_SANS}; fill: #0f172a; }}',
        f'  .mc-v-base {{ font: 500 9px {FONT_MONO}; fill: #64748b; }}',
        f'  .mc-v-gg {{ font: 700 9px {FONT_MONO}; fill: #1d4ed8; }}',
        f'  .mc-v-ca {{ font: 700 9px {FONT_MONO}; fill: #047857; }}',
        f'  .mc-sep {{ font: 400 9px {FONT_SANS}; fill: #94a3b8; }}',
        f'  .mc-pill {{ font: 700 9.5px {FONT_SANS}; fill: #047857; }}',
        f'  .note {{ font: 400 10px {FONT_SANS}; fill: #64748b; }}',
        "</style>",
        # Outer frame + subtle header strip
        f'<rect x="0.5" y="0.5" width="{W-1}" height="{H-1}" rx="12" fill="#ffffff" stroke="#e2e8f0" stroke-width="1"/>',
        f'<path d="M 12.5 0.5 H {W-12.5} A 12 12 0 0 1 {W-0.5} 12.5 V 60 H 0.5 V 12.5 A 12 12 0 0 1 12.5 0.5 Z" fill="url(#sHeader)"/>',
        f'<line x1="0.5" y1="60" x2="{W-0.5}" y2="60" stroke="#e2e8f0" stroke-width="1"/>',
        '<text x="22" y="29" class="title">ggrep Benchmarks — Overview</text>',
        '<text x="22" y="47" class="sub">100% identical match counts across all 5 targets · Go 1.27.4 GOEXPERIMENT=simd</text>',
        '<rect x="650" y="17" width="288" height="26" rx="13" fill="#ffffff" stroke="#cbd5e1" stroke-width="0.9"/>',
        '<text x="794" y="33.5" text-anchor="middle" class="hw-pill">Apple M5 Ultra (darwin/arm64 NEON)</text>',
    ]

    # ---------- TOP ROW: 5 KPI Headline Cards ----------
    kpis = [
        ("vs ripgrep 16.0.0", "32.2×", "up to", "3.5–32× 1-file · 6.6× --cache", False),
        ("ggrep / regexp", "45×", "up to", "vs best Go lib · 121 GB/s SIMD", False),
        ("vs /usr/bin/grep", "195×", "cached", "10–29× raw · 72–195× --cache", True),
        ("vs /usr/bin/find", "23.0×", "cached", "2.5–3.4× raw · 3.3–23× --cache", True),
        ("vs fd 10.5.2", "5.7×", "cached", "1.1–1.8× raw · 1.8–5.7× --cache", True),
    ]
    kpi_y = 70
    kpi_h = 70
    kpi_w = 175
    kpi_gap = 10
    for idx, (label, big, unit, sub, is_green) in enumerate(kpis):
        kx = 22 + idx * (kpi_w + kpi_gap)
        accent = "url(#sGreen)" if is_green else "url(#sBlue)"
        num_cls = "kpi-num-g" if is_green else "kpi-num-b"
        parts.append(f'<rect x="{kx}" y="{kpi_y}" width="{kpi_w}" height="{kpi_h}" rx="8" fill="#f8fafc" stroke="#e2e8f0" stroke-width="1"/>')
        parts.append(f'<rect x="{kx+10}" y="{kpi_y+1}" width="{kpi_w-20}" height="3" rx="1.5" fill="{accent}"/>')
        parts.append(f'<text x="{kx+11}" y="{kpi_y+20}" class="kpi-lbl">{esc(label)}</text>')
        parts.append(f'<text x="{kx+11}" y="{kpi_y+46}" class="{num_cls}">{esc(big)}</text>')
        parts.append(f'<text x="{kx+kpi_w-11}" y="{kpi_y+44}" text-anchor="end" class="kpi-unit">{esc(unit)}</text>')
        parts.append(f'<text x="{kx+11}" y="{kpi_y+61}" class="kpi-sub">{esc(sub)}</text>')

    parts.append(f'<line x1="20" y1="152" x2="{W-20}" y2="152" stroke="#e2e8f0" stroke-width="1"/>')
    parts.append('<line x1="480" y1="160" x2="480" y2="416" stroke="#e2e8f0" stroke-width="1"/>')

    # ---------- MIDDLE LEFT PANEL: CLI vs ripgrep 16.0.0 ----------
    lx0 = 22
    parts.append(f'<text x="{lx0}" y="174" class="sec">CLI vs ripgrep 16.0.0</text>')
    parts.append('<text x="462" y="174" text-anchor="end" class="sec-hint">Relative wall time (lower is better)</text>')

    l_leg = [
        ("#94a3b8", "rg 16.0.0 (100%)", 128),
        ("url(#sBlue)", "gg", 50),
        ("url(#sGreen)", "gg --cache", 90),
    ]
    cx = lx0
    for col, txt, step in l_leg:
        parts.append(f'<rect x="{cx}" y="184" width="10" height="9" rx="2" fill="{col}"/>')
        parts.append(f'<text x="{cx+14}" y="192" class="leg">{esc(txt)}</text>')
        cx += step

    cli_rows = [
        ("OpenSubtitles EN · literal", "1.5 GB · Sherlock Holmes", 0.131, 0.037, False, "3.5×"),
        ("OpenSubtitles EN · no-literal", "1.5 GB · (?-u)\\w{5}\\s+...", 1.962, 0.061, False, "32.2×"),
        ("OpenSubtitles RU · -ni 5 alt", "1.6 GB · Cyrillic case-i", 0.985, 0.047, False, "21.0×"),
        ("Linux Kernel · -n PM_RESUME", "79,353 files · strict index", 0.789, 0.120, True, "6.6×"),
    ]

    bar_x0 = 22
    bar_max_w = 330
    row_y0 = 204
    row_h = 52

    for idx, (name, sub, v_rg, v_gg, is_cache, sp) in enumerate(cli_rows):
        ry = row_y0 + idx * row_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{ry}" width="452" height="{row_h-4}" rx="6" fill="#f8fafc"/>')
        parts.append(f'<text x="{bar_x0}" y="{ry+14}" class="lbl">{esc(name)}</text>')
        parts.append(f'<text x="404" y="{ry+14}" text-anchor="end" class="pat">{esc(sub)}</text>')

        y_rg = ry + 20
        parts.append(f'<rect x="{bar_x0}" y="{y_rg}" width="{bar_max_w}" height="9.5" rx="2.5" fill="#cbd5e1"/>')
        parts.append(f'<text x="{bar_x0+bar_max_w+6}" y="{y_rg+8}" class="v-muted">{v_rg:.3f}s</text>')

        y_gg = ry + 32.5
        gg_w = max(8.0, (v_gg / v_rg) * bar_max_w)
        fill = "url(#sGreen)" if is_cache else "url(#sBlue)"
        vcls = "v-green" if is_cache else "v-hero"
        parts.append(f'<rect x="{bar_x0}" y="{y_gg:.1f}" width="{gg_w:.1f}" height="9.5" rx="2.5" fill="{fill}"/>')
        parts.append(f'<text x="{bar_x0+gg_w+6:.1f}" y="{y_gg+8:.1f}" class="{vcls}">{v_gg:.3f}s</text>')

        px = 414
        bg = "#ecfdf5" if is_cache else "#eff6ff"
        st = "#a7f3d0" if is_cache else "#bfdbfe"
        pcls = "pill-g" if is_cache else "pill-b"
        parts.append(f'<rect x="{px}" y="{ry+21}" width="48" height="20" rx="10" fill="{bg}" stroke="{st}" stroke-width="0.9"/>')
        parts.append(f'<text x="{px+24}" y="{ry+34.5}" text-anchor="middle" class="{pcls}">{esc(sp)}</text>')

    # ---------- MIDDLE RIGHT PANEL: ggrep/regexp vs Go Libraries ----------
    rx0 = 498
    parts.append(f'<text x="{rx0}" y="174" class="sec">ggrep/regexp vs Go Libraries</text>')
    parts.append('<text x="938" y="174" text-anchor="end" class="sec-hint">MB/s, log₁₀ scale (higher is better)</text>')

    r_leg = [
        ("url(#sBlue)", "ggrep/regexp", 108),
        ("#f59e0b", "best other (coregex / go-re2)", 192),
        ("#64748b", "stdlib", 64),
    ]
    cx = rx0
    for col, txt, step in r_leg:
        parts.append(f'<rect x="{cx}" y="184" width="10" height="9" rx="2" fill="{col}"/>')
        parts.append(f'<text x="{cx+14}" y="192" class="leg">{esc(txt)}</text>')
        cx += step

    re_rows = [
        ("Case-insensitive", "(?i)Sherlock Holmes", 34591, 770, "coregex", 69, "45×"),
        ("Alternation", "PANIC|FATAL|ERROR|CRASH", 14577, 759, "coregex", 35, "19×"),
        ("FindAll (1,100 hits)", "[0-9]+\\.[0-9]+ms", 3745, 1709, "coregex", 76, "2.2×"),
        ("Literal-free (\\s+)", "\\w{5}\\s+\\w{5}\\s+\\w{5}\\s+\\w{5}", 1071, 493, "go-re2", 38, "2.2×"),
    ]

    r_bar_x0 = 498
    r_bar_w = 324
    min_l = math.log10(10.0)
    max_l = math.log10(100000.0)

    def rx_for(val: float) -> float:
        t = (math.log10(val) - min_l) / (max_l - min_l)
        return r_bar_x0 + max(0.0, min(1.0, t)) * r_bar_w

    grid_bot = row_y0 + len(re_rows) * row_h - 4
    for tv, tlbl in [(10, "10"), (100, "100"), (1000, "1k"), (10000, "10k"), (100000, "100k")]:
        gx = rx_for(tv)
        dash = "" if tv == 10 else ' stroke-dasharray="2.5,2.5"'
        parts.append(f'<line x1="{gx:.1f}" y1="{row_y0}" x2="{gx:.1f}" y2="{grid_bot}" stroke="#e2e8f0" stroke-width="0.9"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{grid_bot+12}" text-anchor="middle" class="axis">{tlbl}</text>')

    for idx, (name, pat, v_gg, v_best, best_name, v_std, sp) in enumerate(re_rows):
        ry = row_y0 + idx * row_h
        if idx % 2 == 0:
            parts.append(f'<rect x="492" y="{ry}" width="452" height="{row_h-4}" rx="6" fill="#f8fafc"/>')
        parts.append(f'<text x="{r_bar_x0}" y="{ry+13}" class="lbl">{esc(name)}</text>')
        parts.append(f'<text x="880" y="{ry+13}" text-anchor="end" class="pat">{esc(pat)}</text>')

        bars = [
            (v_gg, "url(#sBlue)", "v-hero", f"{v_gg:,}"),
            (v_best, "#f59e0b", "v-other", f"{v_best:,} ({best_name})"),
            (v_std, "#64748b", "v-muted", f"{v_std:,}"),
        ]
        for bi, (val, col, vcls, lbl) in enumerate(bars):
            by = ry + 18 + bi * 9.5
            bw = max(4.0, rx_for(val) - r_bar_x0)
            parts.append(f'<rect x="{r_bar_x0}" y="{by:.1f}" width="{bw:.1f}" height="7.5" rx="2" fill="{col}"/>')
            parts.append(f'<text x="{r_bar_x0+bw+5:.1f}" y="{by+6.5:.1f}" class="{vcls}">{esc(lbl)}</text>')

        px = 890
        parts.append(f'<rect x="{px}" y="{ry+21}" width="48" height="20" rx="10" fill="#eff6ff" stroke="#bfdbfe" stroke-width="0.9"/>')
        parts.append(f'<text x="{px+24}" y="{ry+34.5}" text-anchor="middle" class="pill-b">{esc(sp)}</text>')

    # ---------- BOTTOM ROW: Multi-Call Modes (grep / find / fd) ----------
    parts.append(f'<line x1="20" y1="426" x2="{W-20}" y2="426" stroke="#e2e8f0" stroke-width="1"/>')
    parts.append('<text x="22" y="447" class="sec">Multi-Call Modes — Linux Kernel Tree</text>')
    parts.append('<text x="266" y="447" class="sec-hint">(79,353 files · lower is better)</text>')

    mc_leg = [
        ("#cbd5e1", "baseline", 74),
        ("url(#sBlue)", "gg uncached", 94),
        ("url(#sGreen)", "gg --cache", 76),
    ]
    cx = 694
    for col, txt, step in mc_leg:
        parts.append(f'<rect x="{cx}" y="438" width="10" height="9" rx="2" fill="{col}"/>')
        parts.append(f'<text x="{cx+14}" y="446" class="leg">{esc(txt)}</text>')
        cx += step

    mc_cards = [
        (
            "gg --grep vs /usr/bin/grep",
            "PM_RESUME",
            [
                ("Literal (-rn)", 7485.3, 711.8, 103.6, "7.49s", "0.71s", "0.10s", "72.3×"),
                ("Case-i (-rni)", 20478.4, 717.4, 104.8, "20.5s", "0.72s", "0.10s", "195×"),
                ("ERE (-rnE)", 18073.2, 723.3, 119.6, "18.1s", "0.72s", "0.12s", "151×"),
            ],
        ),
        (
            "gg --find vs /usr/bin/find",
            "84,600 entries",
            [
                ("C files (-name)", 265.4, 78.0, 12.9, "265ms", "78ms", "12.9ms", "20.5×"),
                ("Dirs (-type d)", 227.6, 76.5, 11.3, "228ms", "77ms", "11.3ms", "20.1×"),
                ("Symlinks (-type l)", 244.7, 76.1, 10.6, "245ms", "76ms", "10.6ms", "23.0×"),
            ],
        ),
        (
            "gg --fd vs fd 10.5.2",
            "84,538 entries",
            [
                ("Full tree (.)", 73.7, 80.6, 16.7, "73.7ms", "80.6ms", "16.7ms", "4.4×"),
                ("Regex (-s Kconfig)", 72.3, 79.5, 12.8, "72.3ms", "79.5ms", "12.8ms", "5.7×"),
                ("Size (-S +100k)", 176.6, 97.3, 57.0, "177ms", "97.3ms", "57.0ms", "3.1×"),
            ],
        ),
    ]

    mc_y = 456
    mc_h = 140
    mc_w = 298
    mc_gap = 11
    mc_bar_w = 216

    for cidx, (ctitle, csub, crows) in enumerate(mc_cards):
        cx0 = 22 + cidx * (mc_w + mc_gap)
        parts.append(f'<rect x="{cx0}" y="{mc_y}" width="{mc_w}" height="{mc_h}" rx="8" fill="#f8fafc" stroke="#e2e8f0" stroke-width="1"/>')
        parts.append(f'<text x="{cx0+12}" y="{mc_y+19}" class="mc-title">{esc(ctitle)}</text>')
        parts.append(f'<text x="{cx0+mc_w-12}" y="{mc_y+19}" text-anchor="end" class="mc-sub">{esc(csub)}</text>')
        parts.append(f'<line x1="{cx0+10}" y1="{mc_y+26}" x2="{cx0+mc_w-10}" y2="{mc_y+26}" stroke="#e2e8f0" stroke-width="0.9"/>')

        for ridx, (rlbl, v_base, v_gg, v_ca, s_base, s_gg, s_ca, sp) in enumerate(crows):
            ry = mc_y + 34 + ridx * 34
            # Label left + color-coded compact timing readout right
            parts.append(f'<text x="{cx0+12}" y="{ry+9}" class="mc-lbl">{esc(rlbl)}</text>')
            parts.append(
                f'<text x="{cx0+mc_w-12}" y="{ry+9}" text-anchor="end">'
                f'<tspan class="mc-v-base">{esc(s_base)}</tspan>'
                f'<tspan class="mc-sep"> / </tspan>'
                f'<tspan class="mc-v-gg">{esc(s_gg)}</tspan>'
                f'<tspan class="mc-sep"> / </tspan>'
                f'<tspan class="mc-v-ca">{esc(s_ca)}</tspan>'
                "</text>"
            )

            # 3 mini relative bars + speedup badge
            vmax = max(v_base, v_gg, v_ca)
            bx0 = cx0 + 12
            mini_bars = [
                (v_base, "#cbd5e1"),
                (v_gg, "url(#sBlue)"),
                (v_ca, "url(#sGreen)"),
            ]
            for bi, (bv, bcol) in enumerate(mini_bars):
                by = ry + 14 + bi * 5.5
                bw = max(5.0, (bv / vmax) * mc_bar_w)
                parts.append(f'<rect x="{bx0}" y="{by:.1f}" width="{bw:.1f}" height="4" rx="1.5" fill="{bcol}"/>')

            px = cx0 + mc_w - 58
            parts.append(f'<rect x="{px}" y="{ry+14}" width="46" height="16" rx="8" fill="#ecfdf5" stroke="#a7f3d0" stroke-width="0.8"/>')
            parts.append(f'<text x="{px+23}" y="{ry+25}" text-anchor="middle" class="mc-pill">{esc(sp)}</text>')

    parts.append(
        f'<text x="22" y="{H-12}" class="note">'
        "Badges show speedup vs ripgrep 16.0.0, best competing Go regex library, /usr/bin/grep, /usr/bin/find, and fd 10.5.2 (--cache). "
        "Full reports &amp; methodology: docs/benchmarks.md."
        "</text>"
    )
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
        ("linux_word", "-nw PM_RESUME", 0.793, 0.709, 0.108, "7.3×"),
        ("linux_literal", "-n PM_RESUME", 0.789, 0.712, 0.120, "6.6×"),
        ("linux_alternates_casei", "-i 4 PCI alternates", 0.801, 0.713, 0.137, "5.8×"),
        ("linux_literal_casei", "-ni PM_RESUME", 0.796, 0.711, 0.156, "5.1×"),
        ("linux_re_literal_suffix", "[A-Z]+_RESUME", 0.793, 0.713, 0.190, "4.2×"),
        ("linux_no_literal (UTF-8)", "\\w{5}\\s+... (no lit)", 0.872, 0.731, 0.805, "1.19×"),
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
    parts.append(f'<text x="24" y="{pb_title_y}" class="sec">B. Linux Kernel Tree — BurntSushi/linux (79,353 files, ~1.2 GB text)</text>')
    leg_b = [
        ("#94a3b8", "ripgrep 16.0.0", 156),
        ("url(#ggrepBlue)", "ggrep (uncached)", 168),
        ("url(#ggrepCache)", "ggrep --cache (mmap trigram + 4-gram Bloom, strict)", 360),
    ]
    lx = 24
    for col, lbl, step in leg_b:
        parts.append(f'<rect x="{lx}" y="{pb_legend_y-9}" width="12" height="10" rx="2.5" fill="{col}"/>')
        parts.append(f'<text x="{lx+17}" y="{pb_legend_y}" class="legend">{esc(lbl)}</text>')
        lx += step

    pb_max = 1.0

    def xb(v: float) -> float:
        return chart_x0 + (v / pb_max) * chart_w

    for idx in range(len(panel_b_rows)):
        gy = pb_top_y + idx * group_h
        if idx % 2 == 0:
            parts.append(f'<rect x="16" y="{gy}" width="{W-32}" height="{group_h}" rx="6" fill="#f8fafc"/>')

    for tv in [0.0, 0.2, 0.4, 0.6, 0.8, 1.0]:
        gx = xb(tv)
        stroke = "#cbd5e1" if tv == 0.0 else "#e2e8f0"
        dash = "" if tv == 0.0 else ' stroke-dasharray="3,3"'
        parts.append(f'<line x1="{gx:.1f}" y1="{pb_top_y-4}" x2="{gx:.1f}" y2="{pb_bot_y+4}" stroke="{stroke}" stroke-width="1"{dash}/>')
        parts.append(f'<text x="{gx:.1f}" y="{pb_bot_y+18}" text-anchor="middle" class="axis">{tv:.1f}s</text>')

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
        "Index v2 cold build: 3.88s · 146 MB · Open 0.54 ms · Refresh(strict) 61–79 ms."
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
        ("bench-summary.svg", generate_summary_svg()),
        ("bench-cli-vs-ripgrep.svg", generate_cli_vs_ripgrep_svg()),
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
