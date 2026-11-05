# Experiments

| File | Purpose |
|---|---|
| `netem.py` | per-path delay injection (htb + netem + u32 on node IP and Pod CIDR) |
| `scenarios/*.json` | network/fault scenarios |
| `run_experiment.py` | runs scenario × method × repetitions and stores all artefacts |
| `analyze.py` | statistics, bootstrap CIs, RQ4 correlation and plots |

## Scenario format

```json
{
  "name": "degradation",
  "warmup_s": 150,            // network applied, latency windows fill (>= T_W)
  "settle_s": 30,             // after the application is ready
  "rate": 20,                 // req/s (open loop)
  "loadgen_warmup_s": 30,
  "duration_s": 900,          // measure phase
  "pin": {"service-a": "worker1"},   // optional nodeSelector (entry/ingress node)
  "network": [{"a": "worker1", "b": "worker2", "delay_ms": 10}],
  "pulses": [{"period_s": 20, "on_s": 3, "on": [...pairs...], "off": [...pairs...]}],
  "events": [
    {"at_s": 180, "type": "net", "pairs": [...]},
    {"at_s": 180, "type": "net-between", "from_service": "service-b", "to_service": "service-c", "delay_ms": 150},
    {"at_s": 180, "type": "service", "service": "service-b", "sleep_ms": 250, "work_ms": 1}
  ]
}
```

* A pair `{"a", "b", "delay_ms", "jitter_ms", "distribution", "loss_pct"}`
  adds `delay_ms` to the RTT of the worker pair (applied on a → b egress).
* `pulses` run from the moment the network is applied until the end.
* `events` are relative to the start of the load Job (warm-up included).
* `net-between` degrades every path between the nodes hosting the two
  services at that moment, so the degradation always hits the chain,
  whatever placement the method chose.

## Scenarios

| Scenario | Purpose |
|---|---|
| `stable` | heterogeneous stable RTTs; reference for initial placement |
| `tail-heavy` | low-mean / heavy-tail path vs. constant path: mean/last prefer the bursty path, P95 the constant one |
| `degradation` | paths used by the chain degrade to +150 ms at 180 s: redeployment |
| `non-network` | small positive gain appears, then a 250 ms processing delay: a move must not happen |
| `non-network-cpu` | same with a CPU-bound violation (calibrate `work_ms`) |

## Before the final runs

1. `python experiments/netem.py setup` then `show`: check that every worker has one class per destination.
2. Verify shaping with a Pod-to-Pod ping or the collector windows
   (`kubectl get --raw /api/v1/namespaces/thesis/services/collector:8000/proxy/rtt/windows?window_s=30`).
3. Run one short repetition per scenario (`--duration 120 --reps 1`) and check `scheduler.log`,
   `rescheduler.log` and `placements.csv`.
4. Calibrate `rate`, the SLO and the non-network fault so that the baseline R95 is well below the SLO.
5. Fix all parameters before the final repetitions (Chapter 3 requires it) and record them.
