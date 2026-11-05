"""Figures of Chapter 4 (vector PDF, English labels; Persian captions are in LaTeX).

Reads results/<scenario>/<method>/rep<k>/ (written by run_experiment.py) and
experiments/scenarios/*.json, and writes docs/latex/AUTthesis/figures/ch04/*.pdf.
Every figure is skipped with a message when its data is not available yet.

  python experiments/thesis_figures.py                 # all figures from results/
  python experiments/thesis_figures.py --results results/calibration --out <dir>

Colour follows the method (fixed across all figures; checked for colour-vision
deficiency separation in OKLab): proposed = blue, window-mean family (mean
baseline, Marchese-Tomarchio) = orange, last value = aqua, reference (default
scheduler, no redeployment) = dark grey. Line style and markers repeat the
identity, so no figure relies on colour alone.
"""

import argparse
import json
import math
from pathlib import Path

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402
import numpy as np  # noqa: E402
import pandas as pd  # noqa: E402
from matplotlib.patches import FancyArrowPatch, FancyBboxPatch  # noqa: E402

import analyze  # noqa: E402  (same directory)

ROOT = Path(__file__).resolve().parent.parent
SCEN_DIR = ROOT / "experiments" / "scenarios"
SLO = 200.0

INK, INK2, MUTED, GRID, SURF = "#0b0b0b", "#52514e", "#8a8984", "#e6e5e1", "#ffffff"
BLUE, ORANGE, AQUA, REF = "#2a78d6", "#eb6834", "#1baf7a", "#5e5d59"
# worker-pair colours (scenario figure only, a different entity from methods)
PAIR = {"w1-w2": "#6250d6", "w1-w3": "#008300", "w2-w3": "#e34948"}
PAIR_LS = {"w1-w2": "-", "w1-w3": (0, (5, 2)), "w2-w3": (0, (1.5, 1.5))}

# method directory -> (label, colour, line style, marker)
METHODS = {
    "default-scheduler+observe": ("Default scheduler", REF, (0, (5, 2)), "s"),
    "netaware-last+observe": ("Last value", AQUA, (0, (4, 1.5, 1, 1.5)), "^"),
    "netaware-mean+observe": ("Window mean", ORANGE, (0, (1.5, 1.2)), "D"),
    "netaware-p95+observe": ("Proposed (P95)", BLUE, "-", "o"),
}
REDEPLOY = {
    "netaware-p95+observe": ("No redeployment", REF, (0, (5, 2)), "s"),
    "netaware-marchese+marchese": ("Marchese–Tomarchio", ORANGE, (0, (1.5, 1.2)), "D"),
    "netaware-mean+marchese": ("Marchese–Tomarchio", ORANGE, (0, (1.5, 1.2)), "D"),  # calibration runs
    "netaware-p95+proposed": ("Proposed", BLUE, "-", "o"),
}
PLACEMENT_ORDER = list(METHODS)
REDEPLOY_ORDER = ["netaware-p95+observe", "netaware-marchese+marchese", "netaware-mean+marchese",
                  "netaware-p95+proposed"]

TEXT_WIDTH_IN = 6.1  # ~15.5 cm, thesis text width


def style():
    plt.rcParams.update({
        "font.family": "DejaVu Sans", "font.size": 8.5, "axes.titlesize": 9, "axes.labelsize": 8.5,
        "xtick.labelsize": 8, "ytick.labelsize": 8, "legend.fontsize": 7.5,
        "axes.edgecolor": MUTED, "axes.labelcolor": INK2, "xtick.color": INK2, "ytick.color": INK2,
        "axes.spines.top": False, "axes.spines.right": False, "axes.linewidth": 0.6,
        "axes.grid": True, "grid.color": GRID, "grid.linewidth": 0.5, "axes.axisbelow": True,
        "lines.linewidth": 1.5, "lines.markersize": 4.5, "legend.frameon": False,
        "savefig.bbox": "tight", "savefig.pad_inches": 0.03, "pdf.fonttype": 42,
        "axes.titlecolor": INK, "axes.titleweight": "bold", "axes.titlelocation": "left",
    })


def save(fig, out, name):
    out.mkdir(parents=True, exist_ok=True)
    fig.savefig(out / f"{name}.pdf")
    fig.savefig(out / f"{name}.png", dpi=200)
    plt.close(fig)
    print(f"  wrote {name}.pdf")


# ---------------------------------------------------------------------------
# data

def load_runs(scenario_dir):
    """All completed repetitions of one scenario: list of dicts."""
    runs = []
    if not scenario_dir.exists():
        return runs
    for mdir in sorted(p for p in scenario_dir.iterdir() if p.is_dir() and p.name != "analysis"):
        for rdir in sorted(mdir.glob("rep*")):
            if (rdir / "FAILED.txt").exists() or not (rdir / "requests.csv").exists():
                continue
            meta = json.loads((rdir / "run.json").read_text(encoding="utf-8"))
            req = pd.read_csv(rdir / "requests.csv")
            ev = analyze.load_events(rdir)
            t0 = meta["t_job"] + (meta.get("clock_offset_cluster_minus_host_s") or 0.0)
            req["t"] = req["ts"] - t0
            if not ev.empty:  # from the network set-up of this run (includes the deployment)
                ev = ev[(ev["ts"] >= meta["t_network"] - 5) &
                        (ev["ts"] <= t0 + meta["loadgen_warmup_s"] + meta["duration_s"] + 60)]
                ev = ev.assign(t=ev["ts"] - t0)
            pl = pd.read_csv(rdir / "placements.csv") if (rdir / "placements.csv").exists() else pd.DataFrame()
            if not pl.empty:
                pl["t"] = pl["ts"] - meta["t_job"]
            runs.append({"method": mdir.name, "rep": rdir.name, "dir": rdir, "meta": meta, "req": req,
                         "ev": ev, "pl": pl})
    return runs


def by_method(runs):
    out = {}
    for r in runs:
        out.setdefault(r["method"], []).append(r)
    return out


def measured(req):
    return req[req["phase"] == "m"]


def events_of(run, *types):
    ev = run["ev"]
    if ev.empty:
        return ev
    return ev[ev["type"].isin(types)]


def short_node(n):
    return {"desktop-worker": "w1", "desktop-worker2": "w2", "desktop-worker3": "w3",
            "desktop-control-plane": "cp"}.get(n, n)


# ---------------------------------------------------------------------------
# 1. testbed diagram

def fig_testbed(out):
    sc = json.loads((SCEN_DIR / "stable.json").read_text(encoding="utf-8"))
    delay = {tuple(sorted((p["a"][-1], p["b"][-1]))): p["delay_ms"] for p in sc["network"]}
    fig, ax = plt.subplots(figsize=(TEXT_WIDTH_IN, 3.55))
    ax.set_xlim(0, 100)
    ax.set_ylim(0, 58)
    ax.axis("off")

    def box(x0, y0, x1, y1, title, lines):
        ax.add_patch(FancyBboxPatch((x0, y0), x1 - x0, y1 - y0, boxstyle="round,pad=0,rounding_size=1.5",
                                    linewidth=0.8, edgecolor=MUTED, facecolor="#f6f6f4"))
        ax.text(x0 + 1.5, y1 - 1.5, title, ha="left", va="top", fontsize=8, fontweight="bold", color=INK)
        for i, (txt, col) in enumerate(lines):
            ax.text(x0 + 1.5, y1 - 6.0 - i * 3.4, txt, ha="left", va="top", fontsize=6.8, color=col)

    box(1, 7, 31, 54, "control-plane", [
        ("kube-apiserver, etcd", INK2),
        ("NetworkAware scheduler", BLUE), ("  profiles p95, mean, last,", INK2), ("  marchese", INK2),
        ("redeployment controller", BLUE), ("  modes observe, proposed,", INK2), ("  marchese", INK2),
        ("collector (RTT, R95, λ, r_e)", INK2), ("load generator, 20 req/s", INK2)])
    boxes = {"1": (40, 28, 64, 53), "2": (75, 28, 99, 53), "3": (57, 2, 81, 21.5)}
    apps = {"1": [("service-a (entry)", INK), ("service-b", INK), ("service-c #1", INK)],
            "2": [("service-c #2", BLUE), ("  (P95 placement)", BLUE)], "3": []}
    for w, (x0, y0, x1, y1) in boxes.items():
        box(x0, y0, x1, y1, f"worker{w}", apps[w] + [("latency agent", INK2), ("  (ICMP, 2 probes/s)", INK2)])

    def link(p, q, label, lpos):
        ax.add_patch(FancyArrowPatch(p, q, arrowstyle="<|-|>", mutation_scale=6, shrinkA=0, shrinkB=0,
                                     color=INK2, linewidth=0.9))
        ax.text(*lpos, label, ha="center", va="center", fontsize=7.5, color=INK,
                bbox=dict(boxstyle="round,pad=0.25", fc=SURF, ec=GRID, lw=0.6))

    link((64.6, 41.5), (74.4, 41.5), f"+{delay[('1', '2')]} ms", (69.5, 45.5))
    link((55, 27.4), (63, 22.1), f"+{delay[('1', '3')]} ms", (54.0, 24.6))
    link((84, 27.4), (76, 22.1), f"+{delay[('2', '3')]} ms", (85.0, 24.6))
    ax.add_patch(FancyArrowPatch((31.6, 41.5), (39.4, 41.5), arrowstyle="-|>", mutation_scale=6,
                                 color=MUTED, linewidth=0.8, linestyle=(0, (3, 2))))
    ax.text(35.5, 39.6, "not\nshaped", ha="center", va="top", fontsize=6, color=MUTED)
    ax.text(1, 3.2, "per-path delay: tc htb + netem + u32 filters\n(node IP and Pod CIDR) inside each kind node",
            ha="left", va="center", fontsize=6.5, color=INK2)
    save(fig, out, "ch04-testbed")


# ---------------------------------------------------------------------------
# 2. scenario timelines

def pair_key(p):
    a, b = sorted((p["a"][-1], p["b"][-1]))
    return f"w{a}-w{b}"


def scenario_series(sc, horizon):
    """Added delay per worker pair over load-job time (s), step functions."""
    t = np.arange(-60, horizon + 1, 0.5)
    base = {k: 0.0 for k in PAIR}
    for p in sc.get("network", []):
        base[pair_key(p)] = p["delay_ms"]
    series = {k: np.full(t.size, v) for k, v in base.items()}
    for pulse in sc.get("pulses", []):
        per, on = pulse["period_s"], pulse["on_s"]
        mask = ((t + 1e6 * per) % per) < on  # pulses start with the network (phase ~0)
        for p in pulse["on"]:
            series[pair_key(p)] = np.where(mask, p["delay_ms"], series[pair_key(p)])
    for ev in sorted(sc.get("events", []), key=lambda e: e["at_s"]):
        sel = t >= ev["at_s"]
        if ev["type"] == "net":
            for p in ev["pairs"]:
                series[pair_key(p)] = np.where(sel, p["delay_ms"], series[pair_key(p)])
        elif ev["type"] == "net-between":  # B on w1, remote C on w2 under the P95 placement
            series["w1-w2"] = np.where(sel, ev["delay_ms"], series["w1-w2"])
    return t, series


def fig_scenarios(out):
    names = ["stable", "tail-heavy", "degradation", "non-network"]
    scs = [json.loads((SCEN_DIR / f"{n}.json").read_text(encoding="utf-8")) for n in names]
    fig, axes = plt.subplots(2, 2, figsize=(TEXT_WIDTH_IN, 3.9), sharey=False)
    for ax, sc, letter in zip(axes.flat, scs, "abcd"):
        horizon = sc["loadgen_warmup_s"] + sc["duration_s"]
        if sc["name"] == "tail-heavy":
            horizon = 120  # zoom: pulses every 20 s
        t, series = scenario_series(sc, horizon)
        for k, y in series.items():
            ax.step(t, y, where="post", color=PAIR[k], ls=PAIR_LS[k], lw=1.4,
                    label=k.replace("w", "worker", 1).replace("-w", "–worker"))
        evs = [e for e in sorted(sc.get("events", []), key=lambda e: e["at_s"]) if e["at_s"] <= horizon]
        for i, ev in enumerate(evs):
            ax.axvline(ev["at_s"], color=MUTED, lw=0.7, ls=(0, (2, 2)))
            if ev["type"] == "service":
                lab = ("service-b: +%d ms processing" % ev["sleep_ms"]) if "sleep_ms" in ev else "service-b: CPU-bound"
            else:
                lab = {"net": "w1–w3 improves", "net-between": "B→C paths +150 ms"}[ev["type"]]
            ax.text(ev["at_s"] + 8, 0.62 - 0.16 * i, lab, transform=ax.get_xaxis_transform(), fontsize=6.3,
                    color=INK2, va="top", bbox=dict(boxstyle="round,pad=0.15", fc=SURF, ec="none", alpha=0.9))
        ax.set_title(f"({letter}) {sc['name']}")
        ax.set_xlim(t[0] if sc["name"] != "tail-heavy" else -5, horizon)
        ax.set_xlabel("time since load start (s)")
        ax.set_ylabel("added RTT (ms)")
        ax.set_ylim(bottom=0)
    h, lab = axes.flat[0].get_legend_handles_labels()
    fig.legend(h, lab, loc="lower center", ncol=3, bbox_to_anchor=(0.5, -0.03))
    fig.tight_layout(rect=(0, 0.05, 1, 1))
    save(fig, out, "ch04-scenarios")


# ---------------------------------------------------------------------------
# 3. initial placement (RQ2)

def method_stats(runs, method):
    lat = np.concatenate([measured(r["req"])["latency_ms"].to_numpy() for r in runs])
    p95 = analyze.q(lat, 0.95)
    lo, hi = analyze.bootstrap_ci(lat, lambda v: analyze.q(v, 0.95), n=500)
    per_rep = [analyze.q(measured(r["req"])["latency_ms"].to_numpy(), 0.95) for r in runs]
    return lat, p95, lo, hi, per_rep


def remote_c_node(run):
    ev = [e for e in run["meta"].get("events", []) if e.get("kind") == "deployed"]
    if not ev:
        return "?"
    nodes = [short_node(n) for p, n in ev[0]["placement"].items() if p.startswith("service-c")]
    return "/".join(sorted(n for n in nodes if n != "w1")) or "w1"


def fig_placement(results, out, scenarios=("stable", "tail-heavy")):
    data = {s: by_method(load_runs(results / s)) for s in scenarios}
    data = {s: d for s, d in data.items() if d}
    if not data:
        print("  skip ch04-placement (no results)")
        return
    fig, axes = plt.subplots(2, len(data), figsize=(TEXT_WIDTH_IN, 4.6), squeeze=False)
    for col, (scen, groups) in enumerate(data.items()):
        order = [m for m in PLACEMENT_ORDER if m in groups]
        ax = axes[0, col]
        for i, m in enumerate(order):
            label, color, ls, mk = METHODS[m]
            lat, p95, lo, hi, per_rep = method_stats(groups[m], m)
            ax.bar(i, p95, width=0.62, color=color, edgecolor=SURF, linewidth=1.0, zorder=2)
            if not math.isnan(lo):
                ax.errorbar(i, p95, yerr=[[p95 - lo], [hi - p95]], color=INK, lw=0.8, capsize=2.5, zorder=3)
            ax.scatter(np.full(len(per_rep), i) + np.linspace(-0.12, 0.12, len(per_rep)), per_rep, s=9,
                       facecolor=SURF, edgecolor=INK2, linewidth=0.6, zorder=4)
            nodes = sorted({remote_c_node(r) for r in groups[m]})
            ax.text(i + 0.33, p95, f"{p95:.0f} ms", ha="left", va="center", fontsize=7, color=INK)
            ax.text(i, -0.06, "C#2: " + ",".join(nodes), transform=ax.get_xaxis_transform(), ha="center",
                    va="top", fontsize=6.3, color=INK2)
        ax.set_xticks(range(len(order)))
        ax.set_xticklabels([METHODS[m][0].replace(" (", "\n(") for m in order], fontsize=7)
        ax.tick_params(axis="x", pad=11)
        ax.set_ylabel("P95 response time (ms)")
        ax.set_title(f"({'ab'[col]}) {scen}: pooled P95, 95% CI")
        ax.grid(axis="x", visible=False)
        ax.margins(y=0.15)

        ax = axes[1, col]
        for m in order:
            label, color, ls, mk = METHODS[m]
            lat = np.sort(np.concatenate([measured(r["req"])["latency_ms"].to_numpy() for r in groups[m]]))
            cdf = np.arange(1, lat.size + 1) / lat.size
            ax.plot(lat, cdf, color=color, ls=ls, lw=1.4, label=label)
        ax.axhline(0.95, color=MUTED, lw=0.7, ls=(0, (2, 2)))
        ax.text(0.01, 0.952, "P95", transform=ax.get_yaxis_transform(), fontsize=6.5, color=INK2, va="bottom")
        ax.set_ylim(0.5, 1.0)
        ax.set_xscale("log")
        ax.set_xlabel("response time (ms, log scale)")
        ax.set_ylabel("CDF (upper half)")
        ax.set_title(f"({'cd'[col]}) {scen}: response-time distribution")
    h, lab = axes[1, 0].get_legend_handles_labels()
    fig.legend(h, lab, loc="lower center", ncol=4, bbox_to_anchor=(0.5, -0.02))
    fig.tight_layout(rect=(0, 0.04, 1, 1))
    save(fig, out, "ch04-placement")


# ---------------------------------------------------------------------------
# 4. redeployment timelines (RQ3, RQ5)

def rolling(req, window=60.0, step=5.0):
    m = measured(req)
    t, lat = m["t"].to_numpy(), m["latency_ms"].to_numpy()
    if t.size == 0:
        return np.array([]), np.array([])
    xs = np.arange(t.min() + window, t.max() + 1e-9, step)
    ys = np.array([analyze.q(lat[(t > x - window) & (t <= x)], 0.95) for x in xs])
    return xs, ys


def scenario_event_marks(sc):
    marks = []
    for ev in sc.get("events", []):
        txt = {"net": "network change", "net-between": "degradation", "service": "service-b fault"}[ev["type"]]
        marks.append((ev["at_s"], txt))
    return marks


def fig_timeline(results, out, scenario, name, window=60.0):
    groups = by_method(load_runs(results / scenario))
    order = [m for m in REDEPLOY_ORDER if m in groups]
    if not order:
        print(f"  skip {name} (no results for {scenario})")
        return
    sc = json.loads((SCEN_DIR / f"{scenario}.json").read_text(encoding="utf-8"))
    fig, axes = plt.subplots(len(order), 1, figsize=(TEXT_WIDTH_IN, 1.35 + 1.2 * len(order)), sharex=True,
                             sharey=True, squeeze=False)
    ymax = 0
    for ax, m in zip(axes[:, 0], order):
        label, color, ls, mk = REDEPLOY[m]
        runs = groups[m]
        for k, r in enumerate(runs):
            xs, ys = rolling(r["req"], window)
            ax.plot(xs, ys, color=color, lw=1.5 if k == 0 else 0.8, alpha=1.0 if k == 0 else 0.45,
                    ls="-", zorder=3 if k == 0 else 2)
            if ys.size:
                ymax = max(ymax, np.nanmax(ys))
            for typ, marker, txt in (("move_done", "v", "move"), ("evict_done", "X", "eviction")):
                for _, e in events_of(r, typ).iterrows():
                    ax.scatter(e["t"], 1.0, transform=ax.get_xaxis_transform(), marker=marker, s=30,
                               color=color, edgecolor=INK, linewidth=0.5, zorder=5, clip_on=False)
        ax.axhline(SLO, color=INK2, lw=0.8, ls=(0, (4, 2)))
        ax.text(1.0, SLO, " SLO", transform=ax.get_yaxis_transform(), fontsize=6.5, color=INK2, va="center")
        for at, txt in scenario_event_marks(sc):
            ax.axvline(at, color=MUTED, lw=0.7, ls=(0, (2, 2)))
        n_moves = sum(len(events_of(r, "move_done")) + len(events_of(r, "evict_done")) for r in runs)
        ax.set_title(f"{label}  —  {len(runs)} rep(s), {n_moves} move(s)/eviction(s) in total", fontsize=8)
        ax.set_ylabel(f"rolling P95\n({window:.0f} s, ms)")
    for at, txt in scenario_event_marks(sc):
        axes[0, 0].text(at + 5, 0.86, txt, transform=axes[0, 0].get_xaxis_transform(), fontsize=6.5,
                        color=INK2, va="top", bbox=dict(boxstyle="round,pad=0.15", fc=SURF, ec="none", alpha=0.9))
    axes[0, 0].set_ylim(0, max(ymax * 1.08, SLO * 1.25))
    axes[-1, 0].set_xlabel("time since load start (s)   (▼ make-before-break move, ✕ eviction; first repetition bold)")
    fig.tight_layout()
    save(fig, out, name)


def fig_redeploy_summary(results, out, scenarios=("degradation", "non-network")):
    rows = []
    for scen in scenarios:
        for m, runs in by_method(load_runs(results / scen)).items():
            if m not in REDEPLOY:
                continue
            for r in runs:
                share, _ = analyze.violation_share(measured(r["req"]), SLO, 60.0, 5.0)
                moves = len(events_of(r, "move_done")) + len(events_of(r, "evict_done"))
                rows.append({"scenario": scen, "method": m, "share": 100 * share, "moves": moves})
    if not rows:
        print("  skip ch04-redeploy-summary (no results)")
        return
    df = pd.DataFrame(rows)
    scens = [s for s in scenarios if s in set(df["scenario"])]
    fig, axes = plt.subplots(1, 2, figsize=(TEXT_WIDTH_IN, 2.5))
    width = 0.8 / 3
    for ax, metric, ylab, letter in ((axes[0], "share", "SLO violation time (%)", "a"),
                                     (axes[1], "moves", "moves / evictions per run", "b")):
        seen = []
        for si, scen in enumerate(scens):
            present = [m for m in REDEPLOY_ORDER if m in set(df[df["scenario"] == scen]["method"])]
            for k, m in enumerate(present):
                label, color, ls, mk = REDEPLOY[m]
                v = df[(df["scenario"] == scen) & (df["method"] == m)][metric].to_numpy()
                mu, half = analyze.mean_ci(list(v))
                x = si + (k - (len(present) - 1) / 2) * width
                ax.bar(x, mu, width=width * 0.92, color=color, edgecolor=SURF, linewidth=1.0, zorder=2,
                       label=label if label not in seen else None)
                seen.append(label)
                if not math.isnan(half):
                    ax.errorbar(x, mu, yerr=half, color=INK, lw=0.8, capsize=2, zorder=3)
                ax.text(x, mu, f"{mu:.0f}" if metric == "share" else f"{mu:.1f}", ha="center", va="bottom",
                        fontsize=6.5, color=INK)
        ax.set_xticks(range(len(scens)))
        ax.set_xticklabels(scens)
        ax.set_ylabel(ylab)
        ax.set_title(f"({letter})")
        ax.grid(axis="x", visible=False)
        ax.margins(y=0.15)
    h, lab = axes[0].get_legend_handles_labels()
    fig.legend(h, lab, loc="lower center", ncol=3, bbox_to_anchor=(0.5, -0.06))
    fig.tight_layout(rect=(0, 0.08, 1, 1))
    save(fig, out, "ch04-redeploy-summary")


# ---------------------------------------------------------------------------
# 5. make-before-break vs delete-first, reconstructed from one real move

def move_phases(run, mode):
    """Phase times (load-job time) of the first move/eviction of a run."""
    ev = run["ev"]
    if ev.empty:
        return None
    t0 = run["meta"]["t_job"] + (run["meta"].get("clock_offset_cluster_minus_host_s") or 0.0)
    done = ev[ev["type"] == ("move_done" if mode == "proposed" else "evict_done")]
    if done.empty:
        return None
    d = done.iloc[0]["data"]
    start_ev = ev[ev["type"] == ("move_start" if mode == "proposed" else "evict_start")]
    t_start = float(start_ev["ts"].iloc[0]) if len(start_ev) else float(done.iloc[0]["ts"]) - d.get("total_s", 5)
    ready_s = max(0.0, d.get("ready_s", 1.0))
    ph = {"start": d.get("t_start", t_start) - t0, "exact": "t_new_ready" in d}
    if mode == "proposed":
        ph["scale_up"] = d.get("t_scale_up", t_start) - t0
        ph["new_ready"] = d.get("t_new_ready", t_start + ready_s) - t0
        ph["scale_down"] = d.get("t_scale_down", t_start + ready_s + 0.3) - t0
        ph["old_gone"] = d.get("t_old_gone", t_start + d.get("total_s", 12.0)) - t0
    else:
        ph["deleted"] = d.get("t_deleted", t_start + 0.1) - t0
        ph["scale_up"] = ph["deleted"]
        ph["new_ready"] = d.get("t_new_ready", t_start + ready_s) - t0
        ph["old_gone"] = ph["deleted"] + 10.0  # DRAIN_SECONDS of the microservice
    return ph


def fig_move_anatomy(results, out):
    found = {}
    for scen in ("degradation", "non-network"):
        groups = by_method(load_runs(results / scen))
        for m, mode in (("netaware-p95+proposed", "proposed"), ("netaware-marchese+marchese", "marchese"),
                        ("netaware-mean+marchese", "marchese")):
            if mode in found:
                continue
            for r in groups.get(m, []):
                ph = move_phases(r, mode)
                if ph:
                    found[mode] = (ph, scen)
                    break
    if not found:
        print("  skip ch04-move-anatomy (no move in results)")
        return
    modes = [m for m in ("proposed", "marchese") if m in found]
    fig, axes = plt.subplots(2 * len(modes), 1, figsize=(TEXT_WIDTH_IN, 2.7 * len(modes) + 0.3),
                             gridspec_kw={"height_ratios": [2.4, 1] * len(modes)}, squeeze=False,
                             layout="constrained")
    for k, mode in enumerate(modes):
        ph, scen = found[mode]
        ax, axn = axes[2 * k, 0], axes[2 * k + 1, 0]
        lo, hi = ph["start"] - 4, ph["old_gone"] + 4
        color = BLUE if mode == "proposed" else ORANGE
        old_ready_end = ph["scale_down"] if mode == "proposed" else ph["deleted"]
        rows = [("other replica (unchanged)", [(lo, hi, "ready")]),
                ("old replica", [(lo, old_ready_end, "ready"), (old_ready_end, ph["old_gone"], "drain")]),
                ("new replica", [(ph["scale_up"], ph["new_ready"], "start"), (ph["new_ready"], hi, "ready")])]
        for i, (name, segs) in enumerate(rows):
            y = len(rows) - 1 - i
            for a, b, kind in segs:
                if b <= a:
                    continue
                if kind == "ready":
                    ax.barh(y, b - a, left=a, height=0.5, color=color, edgecolor=SURF, lw=0.8)
                elif kind == "start":
                    ax.barh(y, b - a, left=a, height=0.5, color=GRID, edgecolor=MUTED, lw=0.6)
                else:
                    ax.barh(y, b - a, left=a, height=0.5, color=SURF, edgecolor=MUTED, hatch="////", lw=0.6)
            ax.text(lo + 0.15, y + 0.3, name, fontsize=6.5, color=INK2, va="bottom")
        if mode == "proposed":
            marks = [("scale to r+1", ph["scale_up"]), ("new Ready", ph["new_ready"]),
                     ("deletion-cost, scale to r", ph["scale_down"])]
        else:
            marks = [("evict (delete)", ph["deleted"]), ("replacement Ready", ph["new_ready"])]
        for j, (txt, x) in enumerate(marks):
            ax.axvline(x, color=INK2, lw=0.7, ls=(0, (2, 2)))
            ax.text(x, 1.01 + 0.13 * j, " " + txt, transform=ax.get_xaxis_transform(), fontsize=6.3, color=INK,
                    ha="left", va="bottom")
        ax.set_xlim(lo, hi)
        ax.set_ylim(-0.45, len(rows) - 0.15)
        ax.set_yticks([])
        ax.grid(axis="y", visible=False)
        ax.tick_params(labelbottom=False)
        letter = "ab"[k]
        title = "make-before-break (proposed)" if mode == "proposed" else "delete-first eviction (Marchese–Tomarchio)"
        note = "" if ph["exact"] else ", phase times approximated"
        ax.set_title(f"({letter}) {title}   [{scen}{note}]", fontsize=8, pad=8 + 9 * len(marks))
        ts = np.linspace(lo, hi, 800)
        first_end = ph["scale_down"] if mode == "proposed" else ph["deleted"]
        n = 1 + (ts < first_end).astype(int) + (ts >= ph["new_ready"]).astype(int)
        axn.step(ts, n, where="post", color=color, lw=1.5)
        axn.set_ylim(0.5, 3.5)
        axn.set_yticks([1, 2, 3])
        axn.set_xlim(lo, hi)
        axn.set_ylabel("ready\nreplicas", fontsize=7)
        axn.text(0.995, 0.1, f"min {int(n.min())}, max {int(n.max())}", transform=axn.transAxes, ha="right",
                 fontsize=6.5, color=INK)
    axes[-1, 0].set_xlabel("time since load start (s)   (grey: starting, solid: Ready, hatched: draining)")
    save(fig, out, "ch04-move-anatomy")


# ---------------------------------------------------------------------------
# 6. model fit (RQ4)

def fig_model_fit(results, out, scenarios=("stable", "tail-heavy", "degradation", "non-network")):
    pts = []
    for scen in scenarios:
        for r in load_runs(results / scen):
            for _, e in events_of(r, "review").iterrows():
                if e["t"] < r["meta"]["loadgen_warmup_s"] + 60:  # full T_R window of measured load
                    continue
                for c in e["data"].get("chains", []):
                    if c.get("predicted_ok") and c.get("valid"):
                        pts.append({"scenario": scen, "pred": c["predicted_network_ms"], "r95": c["r95_ms"]})
    if len(pts) < 5:
        print("  skip ch04-model-fit (not enough review points)")
        return
    df = pd.DataFrame(pts)
    counts = df["scenario"].value_counts()
    scens = [s for s in scenarios if counts.get(s, 0) >= 10]
    if not scens:
        print("  skip ch04-model-fit (not enough review points)")
        return
    fig, axes = plt.subplots(1, len(scens), figsize=(TEXT_WIDTH_IN, 2.35), squeeze=False, sharex=False)
    for ax, scen in zip(axes[0], scens):
        g = df[df["scenario"] == scen]
        ax.scatter(g["pred"], g["r95"], s=8, color=BLUE, alpha=0.55, edgecolor="none")
        lim = max(g["pred"].max(), g["r95"].max()) * 1.08
        ax.plot([0, lim], [0, lim], color=MUTED, lw=0.7, ls=(0, (2, 2)))
        rho = g["pred"].corr(g["r95"], method="spearman") if len(g) > 2 else float("nan")
        ax.text(0.04, 0.96, f"Spearman ρ = {rho:.2f}\nn = {len(g)}", transform=ax.transAxes, fontsize=6.8,
                va="top", color=INK)
        ax.set_xlim(0, lim)
        ax.set_ylim(0, lim)
        ax.set_title(scen, fontsize=8)
        ax.set_xlabel("predicted network cost (ms)")
    axes[0, 0].set_ylabel("measured R95 (ms)")
    fig.tight_layout()
    save(fig, out, "ch04-model-fit")


# ---------------------------------------------------------------------------
# 7. sensitivity (RQ6)

def fig_sensitivity(results, out):
    rows = []
    for scen in ("degradation", "non-network"):
        sdir = results / scen
        if not sdir.exists():
            continue
        for mdir in sorted(p for p in sdir.iterdir() if p.is_dir() and p.name.startswith("netaware-p95+proposed")):
            tag = mdir.name[len("netaware-p95+proposed"):].lstrip("+") or "default"
            for r in load_runs(sdir):
                if r["method"] != mdir.name:
                    continue
                share, _ = analyze.violation_share(measured(r["req"]), SLO, 60.0, 5.0)
                moves = events_of(r, "move_done")
                first = float(moves["t"].min()) if len(moves) else float("nan")
                at = next((e["at_s"] for e in json.loads((SCEN_DIR / f"{scen}.json").read_text(encoding="utf-8"))
                           .get("events", []) if e["type"] in ("net-between", "service")), 0)
                rows.append({"scenario": scen, "variant": tag, "share": 100 * share, "moves": len(moves),
                             "reaction": first - at if not math.isnan(first) else float("nan")})
    df = pd.DataFrame(rows)
    if df.empty or df["variant"].nunique() < 2:
        print("  skip ch04-sensitivity (no variants yet)")
        return
    metrics = (("share", "SLO violation time (%)"), ("moves", "moves per run"), ("reaction", "time to move (s)"))
    scens = [s for s in ("degradation", "non-network") if s in set(df["scenario"])]
    fig, axes = plt.subplots(len(scens), 3, figsize=(TEXT_WIDTH_IN, 1.0 + 1.9 * len(scens)), squeeze=False)
    for i, scen in enumerate(scens):
        g = df[df["scenario"] == scen]
        variants = ["default"] + sorted(v for v in g["variant"].unique() if v != "default")
        for j, (metric, ylab) in enumerate(metrics):
            ax = axes[i, j]
            for k, v in enumerate(variants):
                vals = g[g["variant"] == v][metric].dropna().to_numpy()
                mu, half = analyze.mean_ci(list(vals)) if vals.size else (float("nan"), float("nan"))
                ax.bar(k, 0 if math.isnan(mu) else mu, width=0.62, color=BLUE if v == "default" else "#86b6ef",
                       edgecolor=SURF, lw=1.0, zorder=2)
                if not math.isnan(half):
                    ax.errorbar(k, mu, yerr=half, color=INK, lw=0.8, capsize=2, zorder=3)
            ax.set_xticks(range(len(variants)))
            ax.set_xticklabels(variants, rotation=30, ha="right", fontsize=6.8)
            ax.set_ylabel(ylab, fontsize=7.5)
            ax.grid(axis="x", visible=False)
            if j == 0:
                ax.set_title(scen, fontsize=8)
    fig.tight_layout()
    save(fig, out, "ch04-sensitivity")


# ---------------------------------------------------------------------------
# 8. scheduling overhead

def fig_overhead(results, out):
    vals = {}
    for sdir in sorted(p for p in results.iterdir() if p.is_dir()) if results.exists() else []:
        for r in load_runs(sdir):
            for _, e in events_of(r, "prescore").iterrows():
                est = e["data"].get("estimator", "?")
                vals.setdefault(est, []).append(e["data"].get("duration_ms", np.nan))
    vals = {k: np.asarray(v, float)[~np.isnan(np.asarray(v, float))] for k, v in vals.items()}
    vals = {k: v for k, v in vals.items() if v.size}
    if not vals:
        print("  skip ch04-overhead (no PreScore events)")
        return
    order = [k for k in ("p95", "mean", "last", "marchese") if k in vals]
    color = {"p95": BLUE, "mean": ORANGE, "last": AQUA, "marchese": ORANGE}
    fig, ax = plt.subplots(figsize=(TEXT_WIDTH_IN * 0.62, 2.2))
    for i, k in enumerate(order):
        v = vals[k]
        ax.boxplot(v, positions=[i], widths=0.45, vert=True, showfliers=False, patch_artist=True,
                   boxprops=dict(facecolor=color[k], edgecolor=INK2, lw=0.7, alpha=0.85),
                   medianprops=dict(color=INK, lw=1.0), whiskerprops=dict(color=INK2, lw=0.7),
                   capprops=dict(color=INK2, lw=0.7))
        ax.text(i, np.percentile(v, 75), f"  median {np.median(v):.1f} ms\n  n = {v.size}", fontsize=6.3,
                color=INK2, va="bottom")
    ax.set_xticks(range(len(order)))
    ax.set_xticklabels(order)
    ax.set_ylabel("PreScore duration (ms)")
    ax.set_xlabel("NetworkAware profile (estimator)")
    ax.grid(axis="x", visible=False)
    fig.tight_layout()
    save(fig, out, "ch04-overhead")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--results", type=Path, default=ROOT / "results")
    ap.add_argument("--out", type=Path, default=ROOT / "docs" / "latex" / "AUTthesis" / "figures" / "ch04")
    args = ap.parse_args()
    style()
    print(f"results: {args.results}\nout: {args.out}")
    fig_testbed(args.out)
    fig_scenarios(args.out)
    fig_placement(args.results, args.out)
    fig_timeline(args.results, args.out, "degradation", "ch04-degradation-timeline")
    fig_timeline(args.results, args.out, "non-network", "ch04-nonnetwork-timeline")
    fig_redeploy_summary(args.results, args.out)
    fig_move_anatomy(args.results, args.out)
    fig_model_fit(args.results, args.out)
    fig_sensitivity(args.results, args.out)
    fig_overhead(args.results, args.out)


if __name__ == "__main__":
    main()
