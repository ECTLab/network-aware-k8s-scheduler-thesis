"""Run experiments: scenario x method (scheduler profile + controller mode) x repetitions.

One repetition:
  1. reset: delete the application and load jobs, clear faults, restart the
     redeployment controller with fresh state and the requested parameters
  2. network: install per-path shaping (netem.py) and apply the scenario's
     baseline delays; start periodic pulses (if any)
  3. warm-up (>= T_W) so that latency windows describe the scenario network
  4. deploy the application with the scheduler under test; record placement
  5. start the open-loop load Job; apply timeline events (relative to the Job start)
  6. collect: per-request latencies, collector exports (RTT, app telemetry,
     events), scheduler and controller logs, placements over time
Repetitions are interleaved across methods (rep-major order) to spread
slow drifts of the host over all methods.

Examples
  python experiments/run_experiment.py --scenario experiments/scenarios/tail-heavy.json --preset placement --reps 3
  python experiments/run_experiment.py --scenario experiments/scenarios/degradation.json --preset redeploy --reps 3
  python experiments/run_experiment.py --scenario experiments/scenarios/degradation.json \
      --methods netaware-p95:proposed --set RHO=0.5 --tag rho0.5 --reps 3
  python experiments/run_experiment.py --scenario ... --methods netaware-p95:observe \
      --scheduler-arg windowSeconds=60 --set WINDOW_SECONDS=60 --tag tw60

Methods are "scheduler:mode" with scheduler in {default-scheduler, netaware-p95,
netaware-mean, netaware-last, netaware-marchese, netaware-diktyo} and mode in {observe, proposed,
marchese, kinitos}.
"""

import argparse
import csv
import hashlib
import json
import re
import string
import subprocess
import sys
import threading
import time
from datetime import datetime, timezone
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import netem  # noqa: E402

ROOT = Path(__file__).resolve().parent.parent
DEPLOY = ROOT / "deploy"
NS = "thesis"
APP_SELECTOR = "app.kubernetes.io/part-of=thesis-app"
COLLECTOR_PROXY = f"/api/v1/namespaces/{NS}/services/collector:8000/proxy"

PRESETS = {
    # RQ2: initial placement only (no redeployment)
    "placement": ["default-scheduler:observe", "netaware-last:observe",
                  "netaware-mean:observe", "netaware-p95:observe"],
    # RQ3/RQ5: redeployment (placement by the corresponding profile; the
    # Marchese-Tomarchio baseline places and reschedules with its own cost)
    "redeploy": ["netaware-p95:observe", "netaware-marchese:marchese", "netaware-p95:proposed"],
    # Diktyo (placement) and Kinitos (Diktyo placement + NetworkOverhead
    # descheduler) baselines, run after the main campaign with the same scenarios
    "placement-diktyo": ["netaware-diktyo:observe"],
    "redeploy-kinitos": ["netaware-diktyo:observe", "netaware-diktyo:kinitos"],
}


def log(msg):
    print(f"[{datetime.now().strftime('%H:%M:%S')}] {msg}", flush=True)


def sh(cmd, check=True, stdin=None, timeout=300):
    res = subprocess.run(cmd, input=stdin, capture_output=True, text=True, timeout=timeout)
    if check and res.returncode != 0:
        raise RuntimeError(f"{' '.join(cmd)}\n{res.stderr.strip() or res.stdout.strip()}")
    return res


def kubectl(*args, check=True, stdin=None, timeout=300):
    return sh(["kubectl", *args], check=check, stdin=stdin, timeout=timeout)


def kjson(*args):
    return json.loads(kubectl(*args, "-o", "json").stdout)


def wait_until(pred, timeout, what, interval=2.0):
    end = time.time() + timeout
    while time.time() < end:
        try:
            if pred():
                return
        except Exception:  # noqa: BLE001 - transient API errors while waiting
            pass
        time.sleep(interval)
    raise TimeoutError(f"timed out waiting for {what}")


def pod_ready(p):
    if p["metadata"].get("deletionTimestamp") or p["status"].get("phase") != "Running":
        return False
    return any(c["type"] == "Ready" and c["status"] == "True" for c in p["status"].get("conditions", []))


def app_pods():
    return kjson("get", "pods", "-n", NS, "-l", APP_SELECTOR)["items"]


def collector_get(path):
    return kubectl("get", "--raw", COLLECTOR_PROXY + path, timeout=120).stdout


def collector_post(path, payload):
    return kubectl("create", "--raw", COLLECTOR_PROXY + path, "-f", "-", stdin=json.dumps(payload)).stdout


# ---------------------------------------------------------------------------
# configuration of the decision components

def scheduler_config_doc(overrides, w_net):
    docs = (DEPLOY / "scheduler.yaml").read_text(encoding="utf-8").split("\n---\n")
    doc = next(d for d in docs if "kind: ConfigMap" in d and "name: netaware-scheduler-config\n" in d)
    for key, value in overrides.items():
        doc, n = re.subn(rf"(^\s*{re.escape(key)}:\s*)([^\s#]+)", rf"\g<1>{value}", doc, flags=re.M)
        if n == 0:
            raise ValueError(f"unknown scheduler argument {key!r}")
    if w_net is not None:
        doc = re.sub(r"(^\s*weight:\s*)(\d+)", rf"\g<1>{w_net}", doc, flags=re.M)
    digest = hashlib.sha256(doc.encode()).hexdigest()[:16]
    doc = doc.replace("  namespace: kube-system\ndata:",
                      f"  namespace: kube-system\n  annotations:\n    thesis/config-hash: \"{digest}\"\ndata:", 1)
    return doc, digest


def configure_scheduler(overrides, w_net):
    doc, digest = scheduler_config_doc(overrides, w_net)
    current = kubectl("get", "cm", "netaware-scheduler-config", "-n", "kube-system",
                      "-o", "jsonpath={.metadata.annotations.thesis/config-hash}", check=False).stdout.strip()
    if current == digest:
        return digest
    log(f"applying scheduler configuration {digest} (overrides={overrides}, w_net={w_net})")
    kubectl("apply", "-f", "-", stdin=doc)
    kubectl("rollout", "restart", "deployment/netaware-scheduler", "-n", "kube-system")
    kubectl("rollout", "status", "deployment/netaware-scheduler", "-n", "kube-system", "--timeout=180s")
    return digest


def rescheduler_defaults():
    text = (DEPLOY / "rescheduler.yaml").read_text(encoding="utf-8")
    return dict(re.findall(r"-\s*\{name:\s*([A-Z_]+),\s*value:\s*\"?([^\"}]*?)\"?\s*\}", text))


def configure_rescheduler(mode, overrides):
    env = rescheduler_defaults()
    env.update(overrides)
    env["MODE"] = mode
    kubectl("scale", "deployment/netaware-rescheduler", "-n", NS, "--replicas=0")
    wait_until(lambda: not kjson("get", "pods", "-n", NS, "-l", "app=netaware-rescheduler")["items"],
               120, "controller shutdown")
    kubectl("delete", "cm", "netaware-rescheduler-state", "netaware-operation", "-n", NS, "--ignore-not-found")
    kubectl("set", "env", "deployment/netaware-rescheduler", "-n", NS, *[f"{k}={v}" for k, v in env.items()])
    kubectl("scale", "deployment/netaware-rescheduler", "-n", NS, "--replicas=1")
    kubectl("rollout", "status", "deployment/netaware-rescheduler", "-n", NS, "--timeout=180s")
    return env


# ---------------------------------------------------------------------------
# application

def reset_app():
    kubectl("delete", "job", "-n", NS, "-l", "app=loadgen", "--ignore-not-found", "--wait=true", timeout=300)
    kubectl("delete", "deployment", "-n", NS, "-l", APP_SELECTOR, "--ignore-not-found", "--wait=true", timeout=300)
    wait_until(lambda: not app_pods(), 300, "application Pods to terminate")


def render(template, **values):
    return string.Template((DEPLOY / "app" / template).read_text(encoding="utf-8")).substitute(**values)


def deploy_app(scheduler, scenario, args):
    pins = scenario.get("pin", {})

    def selector(svc):
        return "{thesis-node: %s}" % pins[svc] if svc in pins else "{}"

    replicas = {"A": args.replicas_a, "B": args.replicas_b, "C": args.replicas_c}
    manifest = render("app.yaml.tmpl", SCHEDULER=scheduler, WORK_MS=args.work_ms,
                      REPLICAS_A=replicas["A"], REPLICAS_B=replicas["B"], REPLICAS_C=replicas["C"],
                      NODE_SELECTOR_A=selector("service-a"), NODE_SELECTOR_B=selector("service-b"),
                      NODE_SELECTOR_C=selector("service-c"))
    kubectl("apply", "-f", "-", stdin=manifest)
    total = sum(replicas.values())
    wait_until(lambda: sum(pod_ready(p) for p in app_pods()) == total, args.ready_timeout,
               f"{total} ready application Pods")
    return manifest


def placement_rows(ts):
    rows = []
    for p in app_pods():
        rows.append({"ts": round(ts, 3), "pod": p["metadata"]["name"],
                     "service": p["metadata"]["labels"].get("app", ""),
                     "node": p["spec"].get("nodeName", ""), "phase": p["status"].get("phase", ""),
                     "ready": pod_ready(p), "deleting": bool(p["metadata"].get("deletionTimestamp"))})
    return rows


# ---------------------------------------------------------------------------
# one repetition

class Repetition:
    def __init__(self, args, scenario, method, rep, out_dir):
        self.args, self.scenario, self.rep, self.out = args, scenario, rep, out_dir
        self.scheduler, self.mode = method.split(":")
        self.stop = threading.Event()
        self.event_log = []
        self.placements = []
        self.nodes = None

    def note(self, kind, **data):
        entry = {"ts": time.time(), "kind": kind, **data}
        self.event_log.append(entry)
        log(f"  {kind} {data}")

    # -- network ------------------------------------------------------------
    def pulse_loop(self, pulse, t0):
        period, on = float(pulse["period_s"]), float(pulse["on_s"])
        k = 0
        while not self.stop.is_set():
            start = t0 + k * period
            if self.stop.wait(max(0.0, start - time.time())):
                return
            netem.apply_pairs(self.nodes, pulse["on"])
            if self.stop.wait(on):
                netem.apply_pairs(self.nodes, pulse["off"])
                return
            netem.apply_pairs(self.nodes, pulse["off"])
            k += 1

    def apply_event(self, ev):
        typ = ev["type"]
        if typ == "net":
            netem.apply_pairs(self.nodes, ev["pairs"])
            self.note("event-net", pairs=ev["pairs"])
        elif typ == "net-between":
            pods = app_pods()
            src = {p["spec"]["nodeName"] for p in pods if p["metadata"]["labels"].get("app") == ev["from_service"]}
            dst = {p["spec"]["nodeName"] for p in pods if p["metadata"]["labels"].get("app") == ev["to_service"]}
            pairs = []
            for a in sorted(src):
                for b in sorted(dst):
                    if a != b:
                        pa, pb = netem.resolve(self.nodes, a)["alias"], netem.resolve(self.nodes, b)["alias"]
                        pairs.append({"a": pa, "b": pb, "delay_ms": ev["delay_ms"],
                                      "jitter_ms": ev.get("jitter_ms", 0)})
            netem.apply_pairs(self.nodes, pairs)
            self.note("event-net-between", pairs=pairs)
        elif typ == "service":
            payload = {"service": ev["service"]}
            for k in ("sleep_ms", "work_ms"):
                if k in ev:
                    payload[k] = ev[k]
            collector_post("/faults", payload)
            self.note("event-service", **payload)
        else:
            raise ValueError(f"unknown event type {typ}")

    def event_loop(self, t_job):
        for ev in sorted(self.scenario.get("events", []), key=lambda e: e["at_s"]):
            if self.stop.wait(max(0.0, t_job + ev["at_s"] - time.time())):
                return
            try:
                self.apply_event(ev)
            except Exception as exc:  # noqa: BLE001 - record and continue the run
                self.note("event-error", event=ev, error=str(exc))

    def placement_loop(self):
        while not self.stop.is_set():
            try:
                self.placements.extend(placement_rows(time.time()))
            except Exception:  # noqa: BLE001
                pass
            self.stop.wait(5)

    # -- run ------------------------------------------------------------------
    def run(self):
        a, sc = self.args, self.scenario
        self.out.mkdir(parents=True, exist_ok=True)
        rate = a.rate or sc["rate"]
        duration = a.duration or sc["duration_s"]
        warm = sc.get("loadgen_warmup_s", 30)
        log(f"== {sc['name']} | {self.scheduler}:{self.mode} | rep {self.rep} -> {self.out}")

        reset_app()
        collector_post("/faults", {"reset": True})
        sched_hash = configure_scheduler(a.scheduler_args, a.w_net)
        ctrl_env = configure_rescheduler(self.mode, a.set_env)

        self.nodes = netem.setup()
        netem.apply_pairs(self.nodes, sc.get("network", []))
        t0 = time.time()
        threads = [threading.Thread(target=self.pulse_loop, args=(p, t0), daemon=True) for p in sc.get("pulses", [])]
        for t in threads:
            t.start()
        log(f"  network applied; warm-up {sc['warmup_s']} s")
        time.sleep(sc["warmup_s"])

        t_deploy = time.time()
        manifest = deploy_app(self.scheduler, sc, a)
        initial = placement_rows(time.time())
        self.note("deployed", seconds=round(time.time() - t_deploy, 1),
                  placement={r["pod"]: r["node"] for r in initial})
        time.sleep(sc.get("settle_s", 30))

        job = f"loadgen-{int(time.time())}"
        kubectl("apply", "-f", "-", stdin=render("loadgen-job.yaml.tmpl", NAME=job, RATE=rate,
                                                 DURATION=f"{duration}s", WARMUP=f"{warm}s"))
        t_job = time.time()
        for target in (self.event_loop, self.placement_loop):
            th = threading.Thread(target=target, args=(t_job,) if target == self.event_loop else (), daemon=True)
            th.start()
            threads.append(th)
        log(f"  load started ({rate} req/s, {warm}+{duration} s)")
        wait_until(lambda: kjson("get", "job", job, "-n", NS)["status"].get("succeeded", 0) >= 1
                   or kjson("get", "job", job, "-n", NS)["status"].get("failed", 0) >= 1,
                   warm + duration + 300, "load job", interval=5)
        t_end = time.time()
        self.stop.set()
        for th in threads:
            th.join(timeout=10)

        self.collect(job, t0, t_job, t_end, initial, manifest, sched_hash, ctrl_env, rate, duration, warm)
        netem.reset_all(self.nodes)

    def collect(self, job, t0, t_job, t_end, initial, manifest, sched_hash, ctrl_env, rate, duration, warm):
        out = self.out
        logs = kubectl("logs", f"job/{job}", "-n", NS, timeout=600).stdout
        summary = {}
        with open(out / "requests.csv", "w", newline="", encoding="utf-8") as f:
            w = csv.writer(f)
            w.writerow(["ts", "latency_ms", "status", "phase"])
            for line in logs.splitlines():
                if line.startswith("REQ,"):
                    w.writerow(line.split(",")[1:])
                elif line.startswith("SUMMARY "):
                    summary = json.loads(line[len("SUMMARY "):])
        (out / "loadgen-summary.json").write_text(json.dumps(summary, indent=2), encoding="utf-8")

        lo, hi = t0 - 120, t_end + 120
        for table in ("rtt", "requests", "edges", "events"):
            try:
                data = collector_get(f"/export/{table}.csv?from={lo:.0f}&to={hi:.0f}")
                (out / f"collector-{table}.csv").write_text(data, encoding="utf-8")
            except Exception as exc:  # noqa: BLE001
                log(f"  export {table} failed: {exc}")
        since = datetime.fromtimestamp(t0 - 30, tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        for name, args in (("scheduler.log", ["-n", "kube-system", "deployment/netaware-scheduler"]),
                           ("rescheduler.log", ["-n", NS, "deployment/netaware-rescheduler"])):
            res = kubectl("logs", *args, f"--since-time={since}", check=False, timeout=600)
            (out / name).write_text(res.stdout, encoding="utf-8")

        with open(out / "placements.csv", "w", newline="", encoding="utf-8") as f:
            w = csv.DictWriter(f, fieldnames=["ts", "pod", "service", "node", "phase", "ready", "deleting"])
            w.writeheader()
            w.writerows(initial + self.placements)
        (out / "app-manifest.yaml").write_text(manifest, encoding="utf-8")

        try:
            collector_now = json.loads(collector_get("/app/rates?window_s=1"))["now"]
            clock_offset = collector_now - time.time()
        except Exception:  # noqa: BLE001
            clock_offset = None
        meta = {
            "scenario": self.scenario, "scheduler": self.scheduler, "mode": self.mode, "rep": self.rep,
            "tag": self.args.tag, "rate": rate, "duration_s": duration, "loadgen_warmup_s": warm,
            "t_network": t0, "t_job": t_job, "t_end": t_end,
            "measure_start_host": t_job + warm,
            "clock_offset_cluster_minus_host_s": clock_offset,
            "nodes": self.nodes, "scheduler_config_hash": sched_hash,
            "scheduler_args": self.args.scheduler_args, "w_net": self.args.w_net,
            "controller_env": ctrl_env,
            "replicas": {"A": self.args.replicas_a, "B": self.args.replicas_b, "C": self.args.replicas_c},
            "events": self.event_log, "loadgen_summary": summary,
        }
        (out / "run.json").write_text(json.dumps(meta, indent=2), encoding="utf-8")
        log(f"  done: p50={summary.get('p50_ms')} p95={summary.get('p95_ms')} p99={summary.get('p99_ms')} "
            f"errors={summary.get('errors')}")


def kv_list(items):
    out = {}
    for item in items or []:
        k, _, v = item.partition("=")
        if not k or not _:
            raise argparse.ArgumentTypeError(f"expected KEY=VALUE, got {item!r}")
        out[k] = v
    return out


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--scenario", required=True, type=Path)
    ap.add_argument("--methods", help="comma-separated scheduler:mode list")
    ap.add_argument("--preset", choices=sorted(PRESETS))
    ap.add_argument("--reps", type=int, default=3)
    ap.add_argument("--first-rep", type=int, default=1)
    ap.add_argument("--tag", default="", help="suffix of the method directory, e.g. rho0.5")
    ap.add_argument("--set", dest="set_env", action="append", help="controller env override KEY=VALUE")
    ap.add_argument("--scheduler-arg", dest="scheduler_args", action="append", help="plugin arg override key=value")
    ap.add_argument("--w-net", type=int, default=None, help="weight of NetworkAware in all profiles")
    ap.add_argument("--rate", type=float, default=None)
    ap.add_argument("--duration", type=int, default=None, help="measure-phase seconds")
    ap.add_argument("--replicas-a", type=int, default=1)
    ap.add_argument("--replicas-b", type=int, default=1)
    ap.add_argument("--replicas-c", type=int, default=2)
    ap.add_argument("--work-ms", default="1")
    ap.add_argument("--ready-timeout", type=int, default=300)
    ap.add_argument("--results", type=Path, default=ROOT / "results")
    ap.add_argument("--resume", action="store_true",
                    help="skip repetitions that already have a run.json (and no FAILED.txt)")
    args = ap.parse_args()
    args.set_env = kv_list(args.set_env)
    args.scheduler_args = kv_list(args.scheduler_args)

    methods = args.methods.split(",") if args.methods else PRESETS.get(args.preset or "", [])
    if not methods:
        ap.error("give --methods or --preset")
    for m in methods:
        sched, _, mode = m.partition(":")
        if mode not in ("observe", "proposed", "marchese", "kinitos"):
            ap.error(f"invalid method {m!r}")
        if mode in ("proposed", "marchese", "kinitos") and sched == "default-scheduler":
            log(f"warning: {m}: make-before-break pinning needs a NetworkAware profile")
    scenario = json.loads(args.scenario.read_text(encoding="utf-8"))

    for rep in range(args.first_rep, args.first_rep + args.reps):
        for m in methods:
            label = m.replace(":", "+") + (f"+{args.tag}" if args.tag else "")
            out = args.results / scenario["name"] / label / f"rep{rep}"
            if args.resume and (out / "run.json").exists() and not (out / "FAILED.txt").exists():
                log(f"skip {out} (done)")
                continue
            if (out / "FAILED.txt").exists():
                (out / "FAILED.txt").unlink()
            try:
                Repetition(args, scenario, m, rep, out).run()
            except Exception as exc:  # noqa: BLE001 - keep the remaining runs going
                log(f"!! run failed: {exc}")
                (out / "FAILED.txt").parent.mkdir(parents=True, exist_ok=True)
                (out / "FAILED.txt").write_text(str(exc), encoding="utf-8")
                try:
                    netem.clear()
                except Exception:  # noqa: BLE001
                    pass
    log("all runs finished")


if __name__ == "__main__":
    main()
