"""Per-path delay injection on kind worker nodes (Linux tc: htb + netem + u32).

The pilot scenarios applied netem to the whole egress of one node. Here every
worker gets one HTB class (with its own netem qdisc) per destination worker,
selected by u32 filters on the destination node IP *and* the destination
node's Pod CIDR. The Pod CIDR filter is required because kindnet routes
Pod-to-Pod traffic without encapsulation (destination = Pod IP).

A pair entry {"a": "worker1", "b": "worker2", "delay_ms": 20} is applied on the
egress of a towards b, so the RTT of the pair grows by 20 ms when measured
from either side (request or response crosses a -> b exactly once).

Node aliases worker1..workerN come from the node label thesis-node=workerN
(scripts/setup-cluster.ps1 sets it); node names are accepted as well. kind
node containers are named after the nodes, so `docker exec <node> tc ...`
reaches them.

CLI:
  python experiments/netem.py show
  python experiments/netem.py setup
  python experiments/netem.py set worker1 worker2 20 [--jitter 5] [--distribution pareto]
  python experiments/netem.py clear
"""

import argparse
import json
import subprocess
import sys

IFACE = "eth0"


def run(cmd, check=True):
    res = subprocess.run(cmd, capture_output=True, text=True)
    if check and res.returncode != 0:
        raise RuntimeError(f"{' '.join(cmd)} failed: {res.stderr.strip() or res.stdout.strip()}")
    return res


def workers():
    """alias -> {"name", "ip", "podcidr", "index"} for nodes labelled thesis-worker=true."""
    out = run(["kubectl", "get", "nodes", "-l", "thesis-worker=true", "-o", "json"]).stdout
    items = json.loads(out)["items"]
    nodes = {}
    for i, n in enumerate(sorted(items, key=lambda x: x["metadata"]["name"])):
        name = n["metadata"]["name"]
        alias = n["metadata"].get("labels", {}).get("thesis-node", f"worker{i + 1}")
        ip = next(a["address"] for a in n["status"]["addresses"] if a["type"] == "InternalIP")
        nodes[alias] = {"name": name, "ip": ip, "podcidr": n["spec"].get("podCIDR", ""), "alias": alias}
    for i, alias in enumerate(sorted(nodes)):
        nodes[alias]["index"] = i
    return nodes


def resolve(nodes, ref):
    if ref in nodes:
        return nodes[ref]
    for n in nodes.values():
        if n["name"] == ref:
            return n
    raise KeyError(f"unknown worker {ref!r} (known: {sorted(nodes)})")


def tc(node_name, *args, check=True):
    return run(["docker", "exec", node_name, "tc", *args], check=check)


def classid(dst):
    # hex minor ids 10, 11, ... (tc parses class/handle ids as hex)
    return f"{0x10 + dst['index']:x}"


def setup(nodes=None):
    """Install one HTB class + netem qdisc (0 ms) per destination on every worker."""
    nodes = nodes or workers()
    for src in nodes.values():
        name = src["name"]
        tc(name, "qdisc", "del", "dev", IFACE, "root", check=False)
        tc(name, "qdisc", "add", "dev", IFACE, "root", "handle", "1:", "htb", "default", "1")
        tc(name, "class", "add", "dev", IFACE, "parent", "1:", "classid", "1:1", "htb", "rate", "10gbit")
        for dst in nodes.values():
            if dst["name"] == name:
                continue
            cid = classid(dst)
            tc(name, "class", "add", "dev", IFACE, "parent", "1:", "classid", f"1:{cid}", "htb", "rate", "10gbit")
            tc(name, "qdisc", "add", "dev", IFACE, "parent", f"1:{cid}", "handle", f"{cid}:", "netem", "delay", "0ms")
            targets = [f"{dst['ip']}/32"] + ([dst["podcidr"]] if dst["podcidr"] else [])
            for t in targets:
                tc(name, "filter", "add", "dev", IFACE, "protocol", "ip", "parent", "1:", "prio", "1",
                   "u32", "match", "ip", "dst", t, "flowid", f"1:{cid}")
            if not dst["podcidr"]:
                print(f"warning: {dst['name']} has no podCIDR; only node-IP traffic is shaped", file=sys.stderr)
    return nodes


def set_pair(nodes, a, b, delay_ms, jitter_ms=0.0, distribution=None, loss_pct=0.0):
    """Shape egress a -> b (adds delay_ms to the RTT of the pair)."""
    src, dst = resolve(nodes, a), resolve(nodes, b)
    cid = classid(dst)
    args = ["qdisc", "change", "dev", IFACE, "parent", f"1:{cid}", "handle", f"{cid}:", "netem",
            "delay", f"{delay_ms}ms"]
    if jitter_ms:
        args += [f"{jitter_ms}ms"]
        if distribution:
            args += ["distribution", distribution]
    if loss_pct:
        args += ["loss", f"{loss_pct}%"]
    tc(src["name"], *args)


def apply_pairs(nodes, pairs):
    for p in pairs:
        set_pair(nodes, p["a"], p["b"], p.get("delay_ms", 0), p.get("jitter_ms", 0),
                 p.get("distribution"), p.get("loss_pct", 0))


def reset_all(nodes):
    for a in nodes.values():
        for b in nodes.values():
            if a["name"] != b["name"]:
                set_pair(nodes, a["alias"], b["alias"], 0)


def clear(nodes=None):
    nodes = nodes or workers()
    for n in nodes.values():
        tc(n["name"], "qdisc", "del", "dev", IFACE, "root", check=False)


def show(nodes=None):
    nodes = nodes or workers()
    for n in nodes.values():
        print(f"== {n['alias']} {n['name']} ip={n['ip']} podCIDR={n['podcidr']}")
        print(tc(n["name"], "qdisc", "show", "dev", IFACE, check=False).stdout.strip())


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("show")
    sub.add_parser("setup")
    sub.add_parser("clear")
    s = sub.add_parser("set")
    s.add_argument("a")
    s.add_argument("b")
    s.add_argument("delay_ms", type=float)
    s.add_argument("--jitter", type=float, default=0)
    s.add_argument("--distribution", default=None)
    s.add_argument("--loss", type=float, default=0)
    args = ap.parse_args()
    if args.cmd == "show":
        show()
    elif args.cmd == "setup":
        setup()
        show()
    elif args.cmd == "clear":
        clear()
    elif args.cmd == "set":
        set_pair(workers(), args.a, args.b, args.delay_ms, args.jitter, args.distribution, args.loss)


if __name__ == "__main__":
    main()
