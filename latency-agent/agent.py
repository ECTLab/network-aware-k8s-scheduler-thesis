"""Latency agent: monitoring layer of the proposed method.

Runs on every worker node (DaemonSet, hostNetwork). For every other worker
node it measures the RTT with ICMP ping every SAMPLE_INTERVAL seconds in a
dedicated thread, so that the sampling period does not depend on the number
of targets. Samples are sent in batches to the collector.

With SAMPLE_INTERVAL = 0.5 s a 120 s window holds about 240 samples per
directed path, as required for a stable P95 estimate (Chapter 3,
"freshness and sufficiency of evidence").

Environment
  NODE_NAME               this node (downward API, required)
  SAMPLE_INTERVAL         seconds between probes of one target (default 0.5)
  PING_TIMEOUT            ping timeout in seconds (default 1)
  FLUSH_INTERVAL          seconds between batches sent to the collector (default 1)
  TARGET_REFRESH_SECONDS  node discovery period (default 30)
  NODE_LABEL_SELECTOR     nodes to probe (default thesis-worker=true)
  COLLECTOR_URL           collector base URL
"""

import json
import os
import queue
import re
import ssl
import subprocess
import threading
import time
import urllib.parse
import urllib.request

NODE_NAME = os.environ["NODE_NAME"]
SAMPLE_INTERVAL = float(os.getenv("SAMPLE_INTERVAL", "0.5"))
PING_TIMEOUT = int(float(os.getenv("PING_TIMEOUT", "1")))
FLUSH_INTERVAL = float(os.getenv("FLUSH_INTERVAL", "1"))
TARGET_REFRESH_SECONDS = float(os.getenv("TARGET_REFRESH_SECONDS", "30"))
NODE_LABEL_SELECTOR = os.getenv("NODE_LABEL_SELECTOR", "thesis-worker=true")
COLLECTOR_URL = os.getenv("COLLECTOR_URL", "http://collector.thesis.svc.cluster.local:8000").rstrip("/")

API = (f"https://{os.environ['KUBERNETES_SERVICE_HOST']}:"
       f"{os.environ.get('KUBERNETES_SERVICE_PORT_HTTPS', '443')}")
SA = "/var/run/secrets/kubernetes.io/serviceaccount"

samples = queue.Queue(maxsize=100000)
TIME_RE = re.compile(r"time[=<]([\d.]+)\s*ms")


def discover_targets():
    """Return {node_name: internal_ip} of the other worker nodes."""
    with open(f"{SA}/token", encoding="utf-8") as f:
        token = f.read().strip()
    query = urllib.parse.urlencode({"labelSelector": NODE_LABEL_SELECTOR})
    req = urllib.request.Request(f"{API}/api/v1/nodes?{query}",
                                 headers={"Authorization": f"Bearer {token}"})
    ctx = ssl.create_default_context(cafile=f"{SA}/ca.crt")
    with urllib.request.urlopen(req, context=ctx, timeout=5) as resp:
        data = json.load(resp)
    targets = {}
    for node in data["items"]:
        name = node["metadata"]["name"]
        if name == NODE_NAME:
            continue
        for addr in node["status"]["addresses"]:
            if addr["type"] == "InternalIP":
                targets[name] = addr["address"]
                break
    return targets


def ping(ip):
    """One ICMP echo; RTT in ms or None."""
    try:
        res = subprocess.run(["ping", "-n", "-c", "1", "-W", str(PING_TIMEOUT), ip],
                             capture_output=True, text=True, timeout=PING_TIMEOUT + 2)
    except subprocess.TimeoutExpired:
        return None
    if res.returncode != 0:
        return None
    m = TIME_RE.search(res.stdout)
    return float(m.group(1)) if m else None


class Prober(threading.Thread):
    """Probes one destination at a fixed period."""

    def __init__(self, dst, ip):
        super().__init__(daemon=True)
        self.dst, self.ip = dst, ip
        self.stop_event = threading.Event()

    def run(self):
        next_t = time.monotonic()
        while not self.stop_event.is_set():
            ts = time.time()
            value = ping(self.ip)
            record = {"ts": ts, "src": NODE_NAME, "dst": self.dst, "dst_ip": self.ip,
                      "rtt_ms": round(value, 3) if value is not None else None,
                      "status": "ok" if value is not None else "failed"}
            try:
                samples.put_nowait(record)
            except queue.Full:
                pass
            next_t += SAMPLE_INTERVAL
            delay = next_t - time.monotonic()
            if delay < 0:  # fell behind (e.g. timeouts): resynchronise
                next_t = time.monotonic()
                delay = 0
            self.stop_event.wait(delay)


def sender():
    while True:
        time.sleep(FLUSH_INTERVAL)
        batch = []
        while len(batch) < 5000:
            try:
                batch.append(samples.get_nowait())
            except queue.Empty:
                break
        if not batch:
            continue
        body = json.dumps({"records": batch}).encode()
        req = urllib.request.Request(f"{COLLECTOR_URL}/rtt", data=body, method="POST",
                                     headers={"Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=3):
                pass
        except Exception as exc:  # noqa: BLE001 - keep probing even if the collector is down
            print(f"collector error: {exc} (dropped {len(batch)} samples)", flush=True)


def main():
    print(f"latency agent on {NODE_NAME}: interval={SAMPLE_INTERVAL}s timeout={PING_TIMEOUT}s "
          f"collector={COLLECTOR_URL}", flush=True)
    threading.Thread(target=sender, daemon=True).start()
    probers = {}
    while True:
        try:
            targets = discover_targets()
        except Exception as exc:  # noqa: BLE001
            print(f"target discovery error: {exc}", flush=True)
            targets = None
        if targets is not None:
            for dst in list(probers):
                if dst not in targets or probers[dst].ip != targets[dst]:
                    probers.pop(dst).stop_event.set()
            for dst, ip in targets.items():
                if dst not in probers:
                    probers[dst] = Prober(dst, ip)
                    probers[dst].start()
                    print(f"probing {dst} ({ip})", flush=True)
        time.sleep(TARGET_REFRESH_SECONDS)


if __name__ == "__main__":
    main()
