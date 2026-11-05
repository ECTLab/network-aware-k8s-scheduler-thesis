"""Collector: gathering and validation layer of the proposed method.

Keeps, in memory, sliding windows of
  * RTT samples per directed node path (from the latency agents),
  * end-to-end request durations per chain (from entry microservices),
  * call counts per edge (from every microservice),
  * structured events (scheduler and redeployment controller),
and persists everything to SQLite so that complete datasets can be
exported after each experiment.

Endpoints used by the decision layers
  GET  /rtt/windows?window_s=W              W_ij(t): sorted samples, count, last sample time
  GET  /app/rates?window_s=W                lambda_c per chain and r_e per edge (req/s)
  GET  /app/chains/<chain>?window_s=&since= R_95,c over [max(now-W, since), now]
Endpoints used by producers
  POST /rtt            {"records": [{"ts","src","dst","rtt_ms","status"}]}
  POST /app/requests   {"records": [{"ts","chain","duration_ms","ok","pod","node"}]}
  POST /app/edges      {"records": [{"ts","from","to","count","pod"}]}
  POST /events         {"records": [{"ts","source","type","data"}]}
Experiment fault injection (polled by the microservices)
  POST /faults {"service","sleep_ms","work_ms"} | {"reset": true}    GET /faults
Export / inspection
  GET  /export/<rtt|requests|edges|events>.csv?from=&to=
  GET  /events?from=&type=   GET /latest   GET /stats   GET /health

Percentiles use inf{x : F(x) >= alpha}, identical to the Go implementation.

The service depends only on the Python standard library (no PyPI access is
needed to build the image): a minimal Flask-like layer on top of
http.server.ThreadingHTTPServer provides routing, query arguments and JSON.
"""

import csv
import io
import json
import math
import os
import re
import sqlite3
import threading
import time
from collections import defaultdict, deque
from datetime import datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, unquote, urlsplit

DB_PATH = os.getenv("DB_PATH", "/data/collector.db")
PERSIST = os.getenv("PERSIST", "true").lower() == "true"
RETENTION_S = float(os.getenv("RETENTION_SECONDS", "900"))
MAX_CLOCK_SKEW_S = float(os.getenv("MAX_CLOCK_SKEW_SECONDS", "30"))
PORT = int(os.getenv("PORT", "8000"))


# ---------------------------------------------------------------------------
# minimal web layer (standard library only)

class Response:
    def __init__(self, body, status=200, mimetype="application/json"):
        self.body = body.encode("utf-8") if isinstance(body, str) else body
        self.status = status
        self.mimetype = mimetype


def jsonify(obj):
    return Response(json.dumps(obj))


class Args(dict):
    def get(self, key, default=None, type=None):  # noqa: A002 - Flask-compatible signature
        if key not in self:
            return default
        if type is None:
            return self[key]
        try:
            return type(self[key])
        except (TypeError, ValueError):
            return default


class _Request(threading.local):
    args = Args()
    body = b""

    def get_json(self, silent=False):
        try:
            return json.loads(self.body or b"null")
        except ValueError:
            if silent:
                return None
            raise


request = _Request()


class App:
    def __init__(self):
        self.routes = []

    def _add(self, method, rule):
        pattern = re.sub(r"<(\w+)>", r"(?P<\1>[^/]+?)", re.escape(rule))
        rx = re.compile("^" + pattern + "$")

        def deco(fn):
            self.routes.append((method, rx, fn))
            return fn
        return deco

    def get(self, rule):
        return self._add("GET", rule)

    def post(self, rule):
        return self._add("POST", rule)

    def dispatch(self, method, path):
        allowed = False
        for m, rx, fn in self.routes:
            match = rx.match(path)
            if match:
                if m == method:
                    return fn(**match.groupdict())
                allowed = True
        return Response(json.dumps({"error": "method not allowed" if allowed else "not found"}),
                        405 if allowed else 404)

    def run(self, host, port):
        server = ThreadingHTTPServer((host, port), Handler)
        server.daemon_threads = True
        print(f"collector listening on {host}:{port} (persist={PERSIST}, db={DB_PATH})", flush=True)
        server.serve_forever()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def _read_body(self):
        # The API-server service proxy (kubectl create --raw) forwards request
        # bodies with chunked transfer encoding and no Content-Length.
        if "chunked" in (self.headers.get("Transfer-Encoding") or "").lower():
            chunks = []
            while True:
                line = self.rfile.readline(65537)
                if not line:
                    break
                size = int(line.split(b";", 1)[0].strip() or b"0", 16)
                if size == 0:
                    while self.rfile.readline(65537) not in (b"\r\n", b"\n", b""):
                        pass  # optional trailers
                    break
                chunks.append(self.rfile.read(size))
                self.rfile.readline()  # CRLF after the chunk data
            return b"".join(chunks)
        length = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(length) if length else b""

    def _handle(self, method):
        parts = urlsplit(self.path)
        request.body = self._read_body()
        request.args = Args({k: v[0] for k, v in parse_qs(parts.query).items()})
        try:
            result = app.dispatch(method, unquote(parts.path))
        except Exception as exc:  # noqa: BLE001 - report instead of dropping the connection
            result = Response(json.dumps({"error": str(exc)}), 500)
        status = None
        if isinstance(result, tuple):
            result, status = result
        status = status or result.status
        self.send_response(status)
        self.send_header("Content-Type", result.mimetype)
        self.send_header("Content-Length", str(len(result.body)))
        self.end_headers()
        self.wfile.write(result.body)

    def do_GET(self):  # noqa: N802 - http.server API
        self._handle("GET")

    def do_POST(self):  # noqa: N802 - http.server API
        self._handle("POST")

    def log_message(self, *_):
        pass


app = App()

lock = threading.Lock()
rtt = defaultdict(deque)        # (src, dst) -> deque[(ts, rtt_ms)]  valid samples only
rtt_last = {}                   # (src, dst) -> (ts, status, rtt_ms) last record of any status
rtt_failed = defaultdict(int)   # (src, dst) -> failed probes (lifetime)
chain_req = defaultdict(deque)  # chain -> deque[(ts, duration_ms, ok)]
edge_calls = defaultdict(deque) # "from->to" -> deque[(ts, count)]
events = deque(maxlen=20000)
faults = {}                     # service -> {"sleep_ms", "work_ms"} (experiments only)
app_first_ts = None             # first application telemetry time
pending = {"rtt": [], "requests": [], "edges": [], "events": []}


# ---------------------------------------------------------------------------
# helpers

def now_s():
    return time.time()


def quantile(sorted_values, alpha):
    n = len(sorted_values)
    if n == 0:
        return None
    k = max(1, min(n, math.ceil(alpha * n - 1e-9)))
    return sorted_values[k - 1]


def parse_ts(record, now):
    """Use the producer timestamp unless it is missing or skewed."""
    ts = record.get("ts")
    if ts is None and record.get("timestamp"):
        try:
            ts = datetime.fromisoformat(str(record["timestamp"]).replace("Z", "+00:00")).timestamp()
        except ValueError:
            ts = None
    try:
        ts = float(ts)
    except (TypeError, ValueError):
        return now
    return ts if abs(ts - now) <= MAX_CLOCK_SKEW_S else now


def records_of(payload):
    if isinstance(payload, list):
        return payload
    if isinstance(payload, dict):
        if isinstance(payload.get("records"), list):
            return payload["records"]
        return [payload]
    return []


def prune(dq, horizon):
    while dq and dq[0][0] < horizon:
        dq.popleft()


def float_arg(name, default):
    try:
        return float(request.args.get(name, default))
    except (TypeError, ValueError):
        return float(default)


# ---------------------------------------------------------------------------
# persistence

SCHEMA = """
CREATE TABLE IF NOT EXISTS rtt (ts REAL, src TEXT, dst TEXT, rtt_ms REAL, status TEXT);
CREATE INDEX IF NOT EXISTS rtt_ts ON rtt (ts);
CREATE TABLE IF NOT EXISTS requests (ts REAL, chain TEXT, duration_ms REAL, ok INTEGER, pod TEXT, node TEXT);
CREATE INDEX IF NOT EXISTS requests_ts ON requests (ts);
CREATE TABLE IF NOT EXISTS edges (ts REAL, src TEXT, dst TEXT, count INTEGER, pod TEXT);
CREATE INDEX IF NOT EXISTS edges_ts ON edges (ts);
CREATE TABLE IF NOT EXISTS events (ts REAL, source TEXT, type TEXT, data TEXT);
CREATE INDEX IF NOT EXISTS events_ts ON events (ts);
"""

TABLES = {
    "rtt": ("ts", "src", "dst", "rtt_ms", "status"),
    "requests": ("ts", "chain", "duration_ms", "ok", "pod", "node"),
    "edges": ("ts", "src", "dst", "count", "pod"),
    "events": ("ts", "source", "type", "data"),
}


def db_connect():
    conn = sqlite3.connect(DB_PATH, timeout=30)
    conn.execute("PRAGMA journal_mode=WAL")
    conn.execute("PRAGMA synchronous=NORMAL")
    return conn


def writer_loop():
    conn = db_connect()
    conn.executescript(SCHEMA)
    while True:
        time.sleep(1.0)
        with lock:
            batch = {k: v for k, v in pending.items()}
            for k in pending:
                pending[k] = []
        try:
            for table, rows in batch.items():
                if rows:
                    cols = TABLES[table]
                    conn.executemany(
                        f"INSERT INTO {table} ({','.join(cols)}) VALUES ({','.join('?' * len(cols))})", rows)
            conn.commit()
        except sqlite3.Error as exc:
            print(f"persistence error: {exc}", flush=True)


# ---------------------------------------------------------------------------
# producers

@app.post("/rtt")
@app.post("/measurements")  # backward compatible with the pilot agent format
def post_rtt():
    now = now_s()
    rows = []
    with lock:
        for r in records_of(request.get_json(silent=True)):
            src = r.get("src") or r.get("source_node")
            dst = r.get("dst") or r.get("destination_node")
            if not src or not dst:
                continue
            ts = parse_ts(r, now)
            status = r.get("status", "ok")
            value = r.get("rtt_ms")
            key = (src, dst)
            if status == "ok" and value is not None:
                value = float(value)
                rtt[key].append((ts, value))
                prune(rtt[key], now - RETENTION_S)
            else:
                rtt_failed[key] += 1
                value = None
            rtt_last[key] = (ts, status, value)
            rows.append((ts, src, dst, value, status))
        if PERSIST:
            pending["rtt"].extend(rows)
    return jsonify({"stored": len(rows)}), 201


@app.post("/app/requests")
def post_requests():
    global app_first_ts
    now = now_s()
    rows = []
    with lock:
        for r in records_of(request.get_json(silent=True)):
            chain = r.get("chain")
            if not chain or r.get("duration_ms") is None:
                continue
            ts = parse_ts(r, now)
            ok = bool(r.get("ok", True))
            dur = float(r["duration_ms"])
            chain_req[chain].append((ts, dur, ok))
            prune(chain_req[chain], now - RETENTION_S)
            rows.append((ts, chain, dur, int(ok), r.get("pod"), r.get("node")))
        if rows and app_first_ts is None:
            app_first_ts = min(row[0] for row in rows)
        if PERSIST:
            pending["requests"].extend(rows)
    return jsonify({"stored": len(rows)}), 201


@app.post("/app/edges")
def post_edges():
    global app_first_ts
    now = now_s()
    rows = []
    with lock:
        for r in records_of(request.get_json(silent=True)):
            src, dst = r.get("from"), r.get("to")
            if not src or not dst:
                continue
            ts = parse_ts(r, now)
            count = int(r.get("count", 0))
            key = f"{src}->{dst}"
            edge_calls[key].append((ts, count))
            prune(edge_calls[key], now - RETENTION_S)
            rows.append((ts, src, dst, count, r.get("pod")))
        if rows and app_first_ts is None:
            app_first_ts = min(row[0] for row in rows)
        if PERSIST:
            pending["edges"].extend(rows)
    return jsonify({"stored": len(rows)}), 201


@app.post("/events")
def post_events():
    now = now_s()
    rows = []
    with lock:
        for r in records_of(request.get_json(silent=True)):
            e = {"ts": parse_ts(r, now), "source": r.get("source", ""), "type": r.get("type", ""),
                 "data": r.get("data", {})}
            events.append(e)
            rows.append((e["ts"], e["source"], e["type"], json.dumps(e["data"])))
        if PERSIST:
            pending["events"].extend(rows)
    return jsonify({"stored": len(rows)}), 201


# ---------------------------------------------------------------------------
# consumers

@app.get("/rtt/windows")
def rtt_windows():
    window = float_arg("window_s", 120)
    now = now_s()
    lo = now - window
    snapshot = []
    with lock:
        keys = set(rtt.keys()) | set(rtt_last.keys())
        for key in keys:
            dq = rtt.get(key, ())
            samples = [v for (ts, v) in dq if ts >= lo]
            last_ts, last_v = (dq[-1] if dq else (0.0, None))
            snapshot.append((key, samples, last_ts, last_v))
    paths = []
    for (src, dst), samples, last_ts, last_v in snapshot:
        samples.sort()
        paths.append({
            "src": src, "dst": dst, "samples": samples, "count": len(samples),
            "last_ts": last_ts, "last_rtt": last_v,
            "age_s": (now - last_ts) if last_ts else None,
            "mean": (sum(samples) / len(samples)) if samples else 0.0,
            "p95": quantile(samples, 0.95),
        })
    paths.sort(key=lambda p: (p["src"], p["dst"]))
    return jsonify({"now": now, "window_s": window, "paths": paths})


def effective_window(window, now):
    if app_first_ts is None:
        return window
    return max(1.0, min(window, now - app_first_ts))


@app.get("/app/rates")
def app_rates():
    window = float_arg("window_s", 60)
    now = now_s()
    lo = now - window
    with lock:
        eff = effective_window(window, now)
        chains = {c: sum(1 for (ts, _, _) in dq if ts >= lo) / eff for c, dq in chain_req.items()}
        edges = {e: sum(n for (ts, n) in dq if ts >= lo) / eff for e, dq in edge_calls.items()}
    return jsonify({"now": now, "window_s": window, "effective_window_s": eff,
                    "chains": chains, "edges": edges})


@app.get("/app/chains/<chain>")
def app_chain(chain):
    window = float_arg("window_s", 60)
    since = float_arg("since", 0)
    now = now_s()
    lo = max(now - window, since)
    with lock:
        rows = [(d, ok) for (ts, d, ok) in chain_req.get(chain, ()) if ts >= lo]
        first = app_first_ts
    durations = sorted(d for d, _ in rows)
    errors = sum(1 for _, ok in rows if not ok)
    span = now - max(lo, first or lo)
    n = len(durations)
    return jsonify({
        "chain": chain, "count": n, "now": now, "window_start": lo,
        "p50_ms": quantile(durations, 0.50) or 0.0,
        "p95_ms": quantile(durations, 0.95) or 0.0,
        "p99_ms": quantile(durations, 0.99) or 0.0,
        "mean_ms": (sum(durations) / n) if n else 0.0,
        "rate_rps": (n / span) if span > 0 else 0.0,
        "error_rate": (errors / n) if n else 0.0,
    })


@app.get("/events")
def get_events():
    since = float_arg("from", 0)
    typ = request.args.get("type")
    with lock:
        out = [e for e in events if e["ts"] >= since and (typ is None or e["type"] == typ)]
    return jsonify(out)


@app.get("/latest")
def latest():
    with lock:
        out = [{"source_node": s, "destination_node": d, "timestamp": ts, "status": st, "rtt_ms": v}
               for (s, d), (ts, st, v) in sorted(rtt_last.items())]
    return jsonify(out)


@app.get("/export/<table>.csv")
def export(table):
    if table not in TABLES or not PERSIST:
        return jsonify({"error": "unknown table or persistence disabled"}), 404
    lo = float_arg("from", 0)
    hi = float_arg("to", 1e12)
    conn = db_connect()
    try:
        cols = TABLES[table]
        cur = conn.execute(
            f"SELECT {','.join(cols)} FROM {table} WHERE ts >= ? AND ts <= ? ORDER BY ts", (lo, hi))
        buf = io.StringIO()
        writer = csv.writer(buf)
        writer.writerow(cols)
        writer.writerows(cur)
    finally:
        conn.close()
    return Response(buf.getvalue(), mimetype="text/csv")


@app.get("/stats")
def stats():
    now = now_s()
    with lock:
        return jsonify({
            "now": now,
            "paths": {f"{s}->{d}": {"samples_in_memory": len(dq), "failed": rtt_failed[(s, d)],
                                    "age_s": (now - dq[-1][0]) if dq else None}
                      for (s, d), dq in sorted(rtt.items())},
            "chains": {c: len(dq) for c, dq in chain_req.items()},
            "edges": {e: len(dq) for e, dq in edge_calls.items()},
            "events": len(events),
            "pending_writes": {k: len(v) for k, v in pending.items()},
        })


@app.post("/faults")
def post_faults():
    """Experiment fault injection, polled by the microservices.

    {"service": "service-b", "sleep_ms": 250, "work_ms": 20} sets a fault;
    {"reset": true} clears all. Faults live here (not in a Pod), so a
    replacement Pod created by a move inherits them.
    """
    body = request.get_json(silent=True) or {}
    with lock:
        if body.get("reset"):
            faults.clear()
        elif body.get("service"):
            entry = faults.setdefault(body["service"], {})
            for k in ("sleep_ms", "work_ms"):
                if k in body:
                    entry[k] = float(body[k])
        snapshot = dict(faults)
        events.append({"ts": now_s(), "source": "experiment", "type": "fault", "data": body})
        if PERSIST:
            pending["events"].append((now_s(), "experiment", "fault", json.dumps(body)))
    return jsonify(snapshot), 201


@app.get("/faults")
def get_faults():
    with lock:
        return jsonify(dict(faults))


@app.get("/health")
def health():
    return jsonify({"status": "ok", "service": "collector"})


if __name__ == "__main__":
    if PERSIST:
        os.makedirs(os.path.dirname(DB_PATH) or ".", exist_ok=True)
        threading.Thread(target=writer_loop, daemon=True).start()
    app.run(host="0.0.0.0", port=PORT)
