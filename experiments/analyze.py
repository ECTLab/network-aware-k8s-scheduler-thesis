"""Analyse the results of one scenario (results/<scenario>/<method>/rep<k>/).

Per repetition (measure phase of the load generator only):
  * response time: mean, P50, P95, P99, error rate (open-loop client view)
  * SLO violation time: share of evaluation instants (every --step s) at which
    the P95 of the preceding --window s exceeds the SLO
  * redeployment: executed moves, failed moves, ineffective moves (failed
    post-checks), evictions (Marchese), non-network violations detected,
    errors during moves
  * scheduling overhead: PreScore duration (ms)
Per method: mean and 95% CI over repetitions, plus the pooled P95 with a
bootstrap CI over requests.
RQ4: correlation between the predicted network cost of the chain and the
measured R_95 (controller review events).

Outputs in results/<scenario>/analysis/: summary.csv, summary.md,
per_rep.csv, rq4_correlation.csv, latency_cdf.png, rolling_p95.png, p95_bar.png

Usage: python experiments/analyze.py results/tail-heavy [--slo 200]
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

RNG = np.random.default_rng(12345)


def q(values, alpha):
    """inf{x : F(x) >= alpha}, as in the collector and the Go code."""
    v = np.sort(np.asarray(values, dtype=float))
    if v.size == 0:
        return math.nan
    k = max(1, min(v.size, math.ceil(alpha * v.size - 1e-9)))
    return float(v[k - 1])


def bootstrap_ci(values, stat, n=1000, level=0.95):
    v = np.asarray(values, dtype=float)
    if v.size < 2:
        return (math.nan, math.nan)
    stats = [stat(v[RNG.integers(0, v.size, v.size)]) for _ in range(n)]
    lo, hi = np.percentile(stats, [(1 - level) / 2 * 100, (1 + level) / 2 * 100])
    return float(lo), float(hi)


def mean_ci(values):
    v = np.asarray([x for x in values if not math.isnan(x)], dtype=float)
    if v.size == 0:
        return math.nan, math.nan
    if v.size == 1:
        return float(v[0]), math.nan
    # t quantile for 95% (small n), avoids a scipy dependency
    t = {2: 12.706, 3: 4.303, 4: 3.182, 5: 2.776, 6: 2.571, 7: 2.447, 8: 2.365, 9: 2.306, 10: 2.262}.get(v.size, 1.96)
    return float(v.mean()), float(t * v.std(ddof=1) / math.sqrt(v.size))


def load_events(rep_dir):
    f = rep_dir / "collector-events.csv"
    if not f.exists() or f.stat().st_size == 0:
        return pd.DataFrame(columns=["ts", "source", "type", "data"])
    ev = pd.read_csv(f)
    ev["data"] = ev["data"].apply(lambda s: json.loads(s) if isinstance(s, str) and s else {})
    return ev


def violation_share(req, slo, window, step):
    if req.empty:
        return math.nan, math.nan
    ts, lat = req["ts"].to_numpy(), req["latency_ms"].to_numpy()
    start, end = ts.min() + window, ts.max()
    if end <= start:
        return math.nan, math.nan
    instants = np.arange(start, end, step)
    flags = []
    for t in instants:
        sel = lat[(ts > t - window) & (ts <= t)]
        if sel.size:
            flags.append(q(sel, 0.95) > slo)
    share = float(np.mean(flags)) if flags else math.nan
    return share, share * (end - start)


def rolling_p95(req, window, step):
    ts, lat = req["ts"].to_numpy(), req["latency_ms"].to_numpy()
    if ts.size == 0:
        return np.array([]), np.array([])
    t0 = ts.min()
    instants = np.arange(t0 + window, ts.max(), step)
    vals = [q(lat[(ts > t - window) & (ts <= t)], 0.95) for t in instants]
    return instants - t0, np.asarray(vals)


def analyse_rep(rep_dir, slo, window, step):
    req = pd.read_csv(rep_dir / "requests.csv")
    req = req[req["phase"] == "m"].copy()
    ok = req["status"] == 200
    meta = json.loads((rep_dir / "run.json").read_text(encoding="utf-8"))
    ev = load_events(rep_dir)
    lo, hi = (req["ts"].min(), req["ts"].max()) if not req.empty else (0, 0)
    ev_run = ev[(ev["ts"] >= lo - 60) & (ev["ts"] <= hi + 60)] if not ev.empty else ev

    def count(typ, pred=None):
        sel = ev_run[ev_run["type"] == typ] if not ev_run.empty else ev_run
        if pred is not None and not sel.empty:
            sel = sel[sel["data"].apply(pred)]
        return int(len(sel))

    # errors while a move or eviction is in progress
    move_err = math.nan
    if not ev_run.empty:
        windows = []
        starts = ev_run[ev_run["type"].isin(["move_start", "evict_start"])]["ts"].tolist()
        ends = ev_run[ev_run["type"].isin(["move_done", "move_failed", "evict_done", "evict_timeout"])]["ts"].tolist()
        for s in starts:
            e = next((x for x in sorted(ends) if x >= s), s + 120)
            windows.append((s, e + 10))
        if windows:
            mask = np.zeros(len(req), dtype=bool)
            for s, e in windows:
                mask |= (req["ts"] >= s).to_numpy() & (req["ts"] <= e).to_numpy()
            if mask.any():
                move_err = float((~ok.to_numpy()[mask]).mean())

    prescore = ev[(ev["type"] == "prescore")]["data"].apply(lambda d: d.get("duration_ms", math.nan)) \
        if not ev.empty else pd.Series(dtype=float)
    share, seconds = violation_share(req, slo, window, step)
    lat = req["latency_ms"].to_numpy()
    return {
        "rep": rep_dir.name, "requests": int(len(req)),
        "error_rate": float((~ok).mean()) if len(req) else math.nan,
        "mean_ms": float(lat.mean()) if lat.size else math.nan,
        "p50_ms": q(lat, 0.50), "p95_ms": q(lat, 0.95), "p99_ms": q(lat, 0.99),
        "violation_share": share, "violation_s": seconds,
        "moves": count("move_done"), "move_failures": count("move_failed"),
        "evictions": count("evict_done"),
        "ineffective_moves": count("post_check", lambda d: d.get("success") is False),
        "non_network_violations": count("non_network_violation"),
        "move_error_rate": move_err,
        "prescore_ms_mean": float(prescore.mean()) if len(prescore) else math.nan,
        "prescore_ms_p95": q(prescore.dropna(), 0.95) if len(prescore) else math.nan,
        "placement": json.dumps(next((e.get("placement") for e in meta.get("events", [])
                                      if e.get("kind") == "deployed"), {})),
    }, req, ev_run


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("scenario_dir", type=Path)
    ap.add_argument("--slo", type=float, default=200.0, help="S_95 of the chain (ms)")
    ap.add_argument("--window", type=float, default=60.0, help="window of the rolling P95 (s)")
    ap.add_argument("--step", type=float, default=5.0)
    args = ap.parse_args()

    out = args.scenario_dir / "analysis"
    out.mkdir(parents=True, exist_ok=True)
    per_rep, pooled, curves, rq4 = [], {}, {}, []
    for method_dir in sorted(p for p in args.scenario_dir.iterdir() if p.is_dir() and p.name != "analysis"):
        for rep_dir in sorted(method_dir.glob("rep*")):
            if not (rep_dir / "requests.csv").exists() or (rep_dir / "FAILED.txt").exists():
                continue
            row, req, ev = analyse_rep(rep_dir, args.slo, args.window, args.step)
            row["method"] = method_dir.name
            per_rep.append(row)
            pooled.setdefault(method_dir.name, []).append(req["latency_ms"].to_numpy())
            curves.setdefault(method_dir.name, rolling_p95(req, args.window, args.step))
            if not ev.empty:
                for _, e in ev[ev["type"] == "review"].iterrows():
                    for c in e["data"].get("chains", []):
                        if c.get("predicted_ok") and c.get("valid"):
                            rq4.append({"method": method_dir.name, "rep": rep_dir.name, "ts": e["ts"],
                                        "chain": c["chain"], "predicted_network_ms": c["predicted_network_ms"],
                                        "r95_ms": c["r95_ms"]})
    if not per_rep:
        raise SystemExit(f"no completed repetitions under {args.scenario_dir}")

    df = pd.DataFrame(per_rep)
    df.to_csv(out / "per_rep.csv", index=False)
    metrics = ["p50_ms", "p95_ms", "p99_ms", "mean_ms", "error_rate", "violation_share", "violation_s",
               "moves", "move_failures", "evictions", "ineffective_moves", "non_network_violations",
               "move_error_rate", "prescore_ms_mean"]
    summary = []
    for method, g in df.groupby("method"):
        row = {"method": method, "reps": len(g)}
        for m in metrics:
            mu, half = mean_ci(g[m].tolist())
            row[m], row[m + "_ci95"] = mu, half
        allv = np.concatenate(pooled[method])
        row["pooled_p95_ms"] = q(allv, 0.95)
        row["pooled_p95_lo"], row["pooled_p95_hi"] = bootstrap_ci(allv, lambda v: q(v, 0.95))
        summary.append(row)
    sm = pd.DataFrame(summary)
    sm.to_csv(out / "summary.csv", index=False)

    cols = ["method", "reps", "p50_ms", "p95_ms", "p99_ms", "error_rate", "violation_share",
            "moves", "ineffective_moves", "evictions", "non_network_violations", "prescore_ms_mean"]
    lines = ["| " + " | ".join(cols) + " | pooled P95 [95% CI] |", "|" + "---|" * (len(cols) + 1)]
    for _, r in sm.iterrows():
        cells = []
        for c in cols:
            v = r[c]
            if isinstance(v, float):
                ci = r.get(c + "_ci95", math.nan)
                cells.append(f"{v:.3f}" + (f" +/- {ci:.3f}" if isinstance(ci, float) and not math.isnan(ci) else ""))
            else:
                cells.append(str(v))
        cells.append(f"{r['pooled_p95_ms']:.2f} [{r['pooled_p95_lo']:.2f}, {r['pooled_p95_hi']:.2f}]")
        lines.append("| " + " | ".join(cells) + " |")
    (out / "summary.md").write_text("\n".join(lines) + "\n", encoding="utf-8")
    print("\n".join(lines))

    if rq4:
        r4 = pd.DataFrame(rq4)
        r4.to_csv(out / "rq4_points.csv", index=False)
        corr = []
        for method, g in r4.groupby("method"):
            if len(g) >= 3:
                corr.append({"method": method, "n": len(g),
                             "pearson": g["predicted_network_ms"].corr(g["r95_ms"], method="pearson"),
                             "spearman": g["predicted_network_ms"].corr(g["r95_ms"], method="spearman")})
        pd.DataFrame(corr).to_csv(out / "rq4_correlation.csv", index=False)
        print("\nRQ4 correlation (predicted network cost vs measured R95):")
        print(pd.DataFrame(corr).to_string(index=False))

    # plots
    fig, ax = plt.subplots(figsize=(7, 4.5))
    for method, arrays in pooled.items():
        v = np.sort(np.concatenate(arrays))
        ax.plot(v, np.arange(1, v.size + 1) / v.size, label=method)
    ax.axvline(args.slo, color="grey", ls="--", lw=1, label="SLO")
    ax.set_xlabel("response time (ms)")
    ax.set_ylabel("CDF")
    ax.set_xscale("log")
    ax.legend(fontsize=8)
    ax.grid(alpha=0.3)
    fig.tight_layout()
    fig.savefig(out / "latency_cdf.png", dpi=150)

    fig, ax = plt.subplots(figsize=(8, 4.5))
    for method, (x, y) in curves.items():
        ax.plot(x, y, label=method)
    ax.axhline(args.slo, color="grey", ls="--", lw=1, label="SLO")
    ax.set_xlabel("time since load start (s), first repetition")
    ax.set_ylabel(f"P95 of last {args.window:.0f} s (ms)")
    ax.legend(fontsize=8)
    ax.grid(alpha=0.3)
    fig.tight_layout()
    fig.savefig(out / "rolling_p95.png", dpi=150)

    fig, ax = plt.subplots(figsize=(7, 4.5))
    ax.bar(sm["method"], sm["pooled_p95_ms"],
           yerr=[sm["pooled_p95_ms"] - sm["pooled_p95_lo"], sm["pooled_p95_hi"] - sm["pooled_p95_ms"]], capsize=4)
    ax.set_ylabel("P95 response time (ms)")
    ax.tick_params(axis="x", rotation=20, labelsize=8)
    ax.grid(axis="y", alpha=0.3)
    fig.tight_layout()
    fig.savefig(out / "p95_bar.png", dpi=150)
    print(f"\nwritten to {out}")


if __name__ == "__main__":
    main()
