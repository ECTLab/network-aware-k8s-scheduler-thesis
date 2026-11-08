"""Final experiment campaign of Chapter 4 (all research questions), resumable.

Runs every phase in order with run_experiment.py --resume, then analyze.py
for the scenario. Re-running the script continues where it stopped.

  python experiments/run_all.py                 # everything
  python experiments/run_all.py --only rq2,rq3  # selected phases
  python experiments/run_all.py --list          # show the plan and the estimated time

Repetitions per configuration: 3 (sensitivity variants: 2; Diktyo-based
baselines in stable, tail-heavy and degradation: 6, phase base6).
"""

import argparse
import subprocess
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PY = sys.executable
SC = "experiments/scenarios/{}.json"

# (phase, scenario, run_experiment arguments, runs, minutes per run)
PLAN = [
    ("rq2", "stable", ["--preset", "placement", "--reps", "3"], 12, 14.5),
    ("rq2", "tail-heavy", ["--preset", "placement", "--reps", "3"], 12, 14.5),
    ("rq3", "degradation", ["--preset", "redeploy", "--reps", "3"], 9, 19.5),
    ("rq5", "non-network", ["--preset", "redeploy", "--reps", "3"], 9, 19.5),
    # RQ6: proposed method only; the default variant is netaware-p95+proposed of rq3/rq5
    ("rq6", "degradation", ["--methods", "netaware-p95:proposed", "--set", "K=1", "--tag", "K1", "--reps", "2"], 2, 19.5),
    ("rq6", "degradation", ["--methods", "netaware-p95:proposed", "--set", "K=3", "--tag", "K3", "--reps", "2"], 2, 19.5),
    ("rq6", "degradation", ["--methods", "netaware-p95:proposed", "--scheduler-arg", "windowSeconds=60",
                            "--set", "WINDOW_SECONDS=60", "--tag", "TW60", "--reps", "2"], 2, 19.5),
    ("rq6", "degradation", ["--methods", "netaware-p95:proposed", "--set", "COOLDOWN_SECONDS=300",
                            "--tag", "Tcd300", "--reps", "2"], 2, 19.5),
    ("rq6", "non-network", ["--methods", "netaware-p95:proposed", "--set", "DELTA_MS=2", "--set", "RHO=0.05",
                            "--tag", "delta2-rho0.05", "--reps", "2"], 2, 19.5),
    ("rq6", "non-network", ["--methods", "netaware-p95:proposed", "--set", "RHO=0.5", "--tag", "rho0.5",
                            "--reps", "2"], 2, 19.5),
    ("rq5cpu", "non-network-cpu", ["--preset", "redeploy", "--reps", "3"], 9, 19.5),
    # Diktyo / Kinitos baselines (added after the main campaign had started;
    # need the images with the netaware-diktyo profile and the kinitos mode)
    ("base", "stable", ["--preset", "placement-diktyo", "--reps", "3"], 3, 14.5),
    ("base", "tail-heavy", ["--preset", "placement-diktyo", "--reps", "3"], 3, 14.5),
    ("base", "degradation", ["--preset", "redeploy-kinitos", "--reps", "3"], 6, 19.5),
    ("base", "non-network", ["--methods", "netaware-diktyo:kinitos", "--reps", "3"], 3, 19.5),
    # Repetitions 4-6 of the Diktyo-based baselines. Their initial placement is
    # bimodal: the leaf C has no dependencies (placed network-agnostically) and
    # B follows the C replica that is bound first (GetScheduledList), so three
    # repetitions estimate the frequency of the two outcomes poorly.
    ("base6", "tail-heavy", ["--preset", "placement-diktyo", "--reps", "3", "--first-rep", "4"], 3, 14.5),
    ("base6", "degradation", ["--preset", "redeploy-kinitos", "--reps", "3", "--first-rep", "4"], 6, 19.5),
    ("base6", "stable", ["--preset", "placement-diktyo", "--reps", "3", "--first-rep", "4"], 3, 14.5),
]


def log(msg):
    print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--only", help="comma-separated phases (rq2,rq3,rq5,rq6,rq5cpu,base,base6)")
    ap.add_argument("--list", action="store_true")
    ap.add_argument("--results", default="results")
    args = ap.parse_args()
    phases = set(args.only.split(",")) if args.only else None
    plan = [p for p in PLAN if phases is None or p[0] in phases]
    total = sum(n * m for _, _, _, n, m in plan) / 60
    for ph, sc, a, n, m in plan:
        print(f"{ph:7s} {sc:16s} {n:2d} runs x {m:4.1f} min  {' '.join(a)}")
    print(f"estimated total: {total:.1f} h")
    if args.list:
        return
    analysed = set()
    for ph, sc, a, n, m in plan:
        log(f"=== {ph} {sc} {' '.join(a)}")
        res = subprocess.run([PY, "experiments/run_experiment.py", "--scenario", SC.format(sc), "--resume",
                              "--results", args.results, *a], cwd=ROOT)
        if res.returncode != 0:
            log(f"!! run_experiment exited with {res.returncode}; continuing")
        nxt = [p for p in plan[plan.index((ph, sc, a, n, m)) + 1:] if p[1] == sc]
        if not nxt and sc not in analysed:  # last phase of this scenario in the plan
            subprocess.run([PY, "experiments/analyze.py", f"{args.results}/{sc}"], cwd=ROOT)
            analysed.add(sc)
    log("campaign finished")


if __name__ == "__main__":
    main()
