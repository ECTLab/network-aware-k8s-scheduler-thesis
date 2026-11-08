"""Statistics added in the final thesis review (REVIEW-FINAL.md, items 20 and 21).

1. Welch t-tests on per-repetition values (results/<scenario>/analysis/per_rep.csv):
   * tail-heavy: P95 of the proposed method vs the last-value and mean baselines;
   * degradation: SLO violation time of the proposed method vs Marchese-Tomarchio.
2. Why the violation time exceeds the end of the redeployment operation
   (degradation, proposed and Marchese-Tomarchio), from requests.csv:
   * share of requests above the SLO while the far replica of C is degraded,
     and their latency (two slow calls vs one slow call);
   * time from the fault until the rolling P95 (60 s window, as in analyze.py)
     first exceeds the SLO, and time from the end of the operation until it
     falls below the SLO again.
3. The violation E_c at the decision of every degradation move (item 17).

Usage: python experiments/review_stats.py [results_dir]
"""
import json
import math
import sys
from pathlib import Path

import numpy as np
import pandas as pd
from scipy import stats

ROOT = Path(sys.argv[1]) if len(sys.argv) > 1 else Path(__file__).resolve().parent.parent / "results"
SLO, WINDOW = 200.0, 60.0


def per_rep(scenario):
    return pd.read_csv(ROOT / scenario / "analysis" / "per_rep.csv")


def welch(df, metric, a, b):
    x = df.loc[df["method"] == a, metric].to_numpy(float)
    y = df.loc[df["method"] == b, metric].to_numpy(float)
    t, p = stats.ttest_ind(x, y, equal_var=False)
    vx, vy = x.var(ddof=1) / x.size, y.var(ddof=1) / y.size
    dof = (vx + vy) ** 2 / (vx ** 2 / (x.size - 1) + vy ** 2 / (y.size - 1))
    print(f"  {metric}: {a} {x.round(2).tolist()} (mean {x.mean():.2f}) vs "
          f"{b} {y.round(2).tolist()} (mean {y.mean():.2f}): t = {t:.2f}, df = {dof:.2f}, p = {p:.2g}")


def q95(v):
    """inf{x : F(x) >= 0.95}, the quantile of analyze.py, the collector and the Go code."""
    if v.size == 0:
        return math.nan
    s = np.sort(v)
    return float(s[max(1, min(s.size, math.ceil(0.95 * s.size - 1e-9))) - 1])


def load_events(rep):
    ev = pd.read_csv(rep / "collector-events.csv")
    ev["data"] = ev["data"].apply(lambda s: json.loads(s) if isinstance(s, str) and s else {})
    return ev


def lag(rep):
    meta = json.loads((rep / "run.json").read_text(encoding="utf-8"))
    req = pd.read_csv(rep / "requests.csv")
    req = req[req["phase"] == "m"]
    ts, lat = req["ts"].to_numpy(), req["latency_ms"].to_numpy()
    fault = next(e["ts"] for e in meta["events"] if e["kind"] == "event-net-between")
    ev = load_events(rep)
    ev = ev[(ev["ts"] >= ts.min() - 60) & (ev["ts"] <= ts.max() + 60)]
    done = ev[ev["type"].isin(["move_done", "evict_done"])]["ts"]
    end = float(done.iloc[0])
    bad = (ts > fault + 5) & (ts < end - 1)          # degraded, before the operation ends
    share_slow = float((lat[bad] > SLO).mean())
    slow = lat[bad & (lat > SLO)]
    mid = lat[bad & (lat > 120) & (lat <= SLO)]       # one slow call
    grid = np.arange(fault - 30, end + 120, 0.5)
    p95 = np.array([q95(lat[(ts > t - WINDOW) & (ts <= t)]) for t in grid])
    above = p95 > SLO
    first_up = grid[np.argmax(above)] - fault
    after = grid >= end
    first_down = grid[after][np.argmax(~above[after])] - end
    return dict(op_end=end - fault, share_slow=share_slow,
                slow_med=float(np.median(slow)), one_slow_med=float(np.median(mid)),
                up=first_up, down=first_down, viol_1s=float(above.sum()) * 0.5)


def main():
    print("Welch t-tests (per repetition)")
    th = per_rep("tail-heavy")
    for base in ("netaware-last+observe", "netaware-mean+observe"):
        welch(th, "p95_ms", "netaware-p95+observe", base)
    dg = per_rep("degradation")
    welch(dg, "violation_s", "netaware-p95+proposed", "netaware-marchese+marchese")

    print("\nViolation time vs end of the operation (degradation)")
    for method in ("netaware-p95+proposed", "netaware-marchese+marchese"):
        rows = []
        for rep in sorted((ROOT / "degradation" / method).glob("rep*")):
            r = lag(rep)
            rows.append(r)
            print(f"  {method} {rep.name}: op end {r['op_end']:.1f} s; requests > SLO while degraded "
                  f"{100 * r['share_slow']:.1f}% (median {r['slow_med']:.0f} ms; one slow call "
                  f"median {r['one_slow_med']:.0f} ms); P95 above SLO {r['up']:.0f} s after fault, "
                  f"below SLO {r['down']:.0f} s after op end; above-SLO time (0.5 s grid) {r['viol_1s']:.0f} s")
        df = pd.DataFrame(rows)
        print(f"  mean: op end {df.op_end.mean():.1f}, up {df.up.mean():.1f}, down {df.down.mean():.1f}, "
              f"share {100 * df.share_slow.mean():.1f}%, above-SLO {df.viol_1s.mean():.1f} s")

    # 3. violation E_c at the decision of every move (degradation, all settings):
    #    with a gain of about 240 ms, rho * E_c < gain for every rho <= 1 (item 17)
    print("\nE_c = R95 - SLO at the last review before each move (degradation)")
    for rep in sorted((ROOT / "degradation").glob("netaware-p95+proposed*/rep*")):
        req = pd.read_csv(rep / "requests.csv", usecols=["ts"])
        ev = load_events(rep)
        ev = ev[(ev["ts"] >= req["ts"].min() - 60) & (ev["ts"] <= req["ts"].max() + 60)]
        start = ev[ev["type"] == "move_start"]
        if start.empty:
            continue
        t = start["ts"].iloc[0]
        review = ev[(ev["type"] == "review") & (ev["ts"] <= t + 1)].tail(1)
        print(f"  {rep.parent.name}/{rep.name}: E_c = {review['data'].iloc[0]['chains'][0]['excess_ms']:.1f} ms")


if __name__ == "__main__":
    main()
