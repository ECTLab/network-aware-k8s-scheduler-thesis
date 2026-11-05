# Pilot datasets

Collected with the pilot implementation (September 2026, 2 s sampling,
netem on the whole egress of `desktop-worker2`, path worker2 → worker1).
They are kept as empirical evidence for Chapter 4 and are **not** produced
by the final experiment pipeline (see `results/`).

| File | Content |
|---|---|
| `raw-network/worker2-to-worker1-history.csv` | 1000 RTT samples with a constant +20 ms delay |
| `scenarios/<s>-rtt.csv` | RTT samples of the Stable, Gradual, Periodic and Bursty scenarios |
| `scenarios/<s>-config.csv` | configured delay over time |
| `scenarios/<s>-meta.csv` | boundaries and sample counts |

The Bursty data illustrates the choice of the P95: over a sliding window
of 30 samples, the last value jumps between 0.06 and 50.5 ms and the window
mean drifts between 6.8 and 13.5 ms, while the P95 stays between 50.2 and
50.4 ms.
