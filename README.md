# Network-Aware Kubernetes Scheduling and Redeployment (Master's Thesis)

## عنوان پایان‌نامه

**بهبود زمان پاسخ‌گویی ریزخدمات در محیط‌های مبتنی بر ظرف اجرایی با استفاده از یک الگوریتم زمان‌بندی آگاه از شبکه**

## Overview

This repository contains the implementation and experimental environment of
the method proposed in Chapter 3 of the thesis. Both decision layers use one
shared cost: **the network delay (ms) that placing a Pod on a node adds to a
request chain**, computed from the **P95 of the replica-weighted mixture** of
measured RTT samples, weighted by calls per request and normalised by the
chain's SLO budget.

| Layer (Chapter 3) | Component | Directory |
|---|---|---|
| Network monitoring | latency agent (DaemonSet, ICMP every 0.5 s per path) | `latency-agent/` |
| Collection and validation | collector (sliding windows, freshness, app telemetry, SQLite export) | `collector/` |
| Network cost | shared Go package (`D_e`, `N_c`, `J_c`, `J`, scores) | `netaware/pkg/netcost/` |
| Initial placement (Algorithm 1) | `NetworkAware` Scheduling Framework plugin | `netaware/pkg/plugin/` |
| Adaptive redeployment (Algorithm 2) | redeployment controller (make-before-break) | `netaware/pkg/rescheduler/` |

## Repository layout

```
netaware/          Go module: cost model, scheduler plugin, redeployment controller
  cmd/scheduler/     kube-scheduler + NetworkAware plugin
  cmd/rescheduler/   controller (modes: observe | proposed | marchese)
  pkg/appgraph/      chains, edges, SLOs (read from a ConfigMap)
  pkg/netcost/       Eqs. replica-share ... proposed-network-score (pure, unit-tested)
  pkg/plugin/        PreFilter / Filter / PreScore / Score
  pkg/rescheduler/   conditions (a)-(c), kappa, locks, bans, post-check, MBB execution
  pkg/telemetry/     collector client
  pkg/cluster/       Kubernetes helpers, operation record
collector/         collector service (Python standard library)
latency-agent/     RTT agent (Python)
microservices/     Go module: generic microservice + open-loop load generator
deploy/            Kubernetes manifests (+ app/ templates)
experiments/       netem.py, scenarios/, run_experiment.py, analyze.py
scripts/           build-images.ps1, setup-cluster.ps1
datasets/          pilot RTT datasets (Stable, Gradual, Periodic, Bursty)
results/           experiment outputs (results/<scenario>/<method>/rep<k>/)
docs/              thesis (LaTeX), presentations, progress log
```

## Thesis → code map

| Chapter 3 element | Code |
|---|---|
| `π_j(q)` replica share (Eq. replica-share) | `netcost.Placement.Shares` |
| `m_e = r_e / λ_c` (Eq. calls-per-request) | `netcost.BuildPodModel` |
| `Valid_ij` freshness and N_min (Eq. freshness-condition) | `netcost.Snapshot.Valid` |
| `D_e` mixture P95 (Eqs. outgoing/incoming-mixture-p95) | `netcost.EdgeDelay`, `netcost.MixtureQuantile` |
| `N_c`, `J_c`, `J` (Eqs. chain-network-cost, slo-normalized-cost, dependency-aware-general-cost) | `netcost.ChainCost`, `PodModel.Evaluate` |
| `S_net` min-max score with floor `J_ref` (Eq. proposed-network-score) | `netcost.Scores` |
| Dependency order with `T_wait` (PreFilter) | `plugin.PreFilter` + `activator` |
| Pin of the new replica of a move (Filter) | `plugin.PreFilter`/`Filter`, `cluster.PinnedTarget` |
| Baselines: last value, window mean | scheduler profiles `netaware-last`, `netaware-mean` |
| `E_c`, `ΔN_c`, conditions (a) (b) (c) | `rescheduler.SelectMove` |
| Persistence counter `κ_c`, `K` | `rescheduler.State.UpdateKappa` |
| Make-before-break with `pod-deletion-cost` | `Controller.makeBeforeBreak` |
| Chain lock `T_cd`, window reset, post-check `η`, ban `T_ban` | `Controller.proposedStep`, `runPostChecks` |
| Marchese–Tomarchio baseline: cost `Σ k_j·mean RTT·(r_e/(K_p·K_q)+1)/S_c` (ICSOC 2024, Alg. 1), eviction of the Pod with the largest positive improvement, at most one per review, `minReplicas`=2, delete first | `netcost.MarcheseCost`, profile `netaware-marchese`, `rescheduler.SelectMarchese`, `Controller.evict` |
| Predicted chain cost vs measured `R_95` (RQ4) | `netcost.ChainTotal`, `review` events |

The numerical example of Chapter 3 is reproduced by unit tests
(`netaware/pkg/netcost/netcost_test.go`: N = 120.5 / 100 / 61 ms, scores
0 / 34 / 100; `netaware/pkg/rescheduler/decide_test.go`: ΔN = 51 ms,
required gain = max(5, 0.3·130) = 39 ms).

## Methods compared

| Method | Scheduler (`schedulerName`) | Controller `MODE` |
|---|---|---|
| Default Kubernetes scheduler | `default-scheduler` | `observe` |
| Last-value baseline | `netaware-last` | `observe` |
| Window-mean baseline | `netaware-mean` | `observe` |
| Proposed, initial placement only | `netaware-p95` | `observe` |
| Marchese–Tomarchio redeployment | `netaware-marchese` | `marchese` |
| Proposed, placement + redeployment | `netaware-p95` | `proposed` |

All NetworkAware profiles run in one kube-scheduler instance next to the
default scoring plugins (weight `w_net` = 5). `netaware-p95`, `-mean` and
`-last` differ only in the edge-delay estimator; `netaware-marchese` uses
the communication cost of Marchese and Tomarchio (ICSOC 2024): mean
latency to every replica of the dependent services weighted by
`(rps + 1)/S_c` with the pairwise rate `rps = r_e/(K_p·K_q)`, with plain min-max normalisation.

## Running the experiments

Prerequisites: Docker Desktop with its kind-based Kubernetes cluster
(1 control-plane + 3 workers), `kubectl`, Go ≥ 1.26, Python 3 with
`pandas`, `numpy`, `matplotlib` (only for `analyze.py`).

```powershell
# 1. build the images (Go is cross-compiled on the host)
powershell -ExecutionPolicy Bypass -File scripts\build-images.ps1

# 2. label workers, remove pilot objects, deploy collector/agents/scheduler/controller
powershell -ExecutionPolicy Bypass -File scripts\setup-cluster.ps1

# 3. check per-path shaping (htb + netem + u32 per destination)
python experiments\netem.py setup
python experiments\netem.py show

# 4. run a scenario for several methods and repetitions
python experiments\run_experiment.py --scenario experiments\scenarios\tail-heavy.json --preset placement --reps 3

# 5. analyse
python experiments\analyze.py results\tail-heavy
```

### Experiment matrix (research questions of Chapter 1)

| RQ | Scenario | Command |
|---|---|---|
| RQ2 initial placement | `stable`, `tail-heavy` | `--preset placement` |
| RQ3 redeployment | `degradation` | `--preset redeploy` |
| RQ4 model vs measured R95 | all (controller `review` events) | `analyze.py` → `rq4_correlation.csv` |
| RQ5 non-network violations | `non-network`, `non-network-cpu` | `--preset redeploy` |
| RQ6 sensitivity | `degradation` | e.g. `--methods netaware-p95:proposed --set RHO=0.5 --tag rho0.5`; `--set K=1`; `--set DELTA_MS=10`; `--set COOLDOWN_SECONDS=300`; `--scheduler-arg windowSeconds=60 --set WINDOW_SECONDS=60 --tag tw60`; `--w-net 2` |

Each repetition stores: per-request latencies (`requests.csv`), collector
exports (`collector-rtt.csv`, `collector-requests.csv`, `collector-edges.csv`,
`collector-events.csv`), placements over time, scheduler and controller
logs, the rendered manifest and `run.json` (all parameters and timings).

## Default parameters

| Symbol | Meaning | Default | Where |
|---|---|---|---|
| sampling period | RTT probe period per path | 0.5 s | `deploy/latency-agent.yaml` |
| `T_W` | latency window | 120 s | scheduler args, `WINDOW_SECONDS` |
| `T_fresh` | max age of the last sample | 10 s | `freshSeconds`, `FRESH_SECONDS` |
| `N_min` | min samples per window | 100 | `minSamples`, `MIN_SAMPLES` |
| `J_ref` | score scale floor | 0.05 | `jRef` |
| `w_net` | plugin weight | 5 | `weight` |
| `T_wait` | max wait for predecessors | 60 s | `waitTimeoutSeconds` |
| `Δ_rev` | review period | 15 s | `REVIEW_SECONDS` |
| `T_R`, `N^R_min` | response window, min samples | 60 s, 200 | `RESPONSE_WINDOW_SECONDS`, `MIN_RESPONSE_SAMPLES` |
| `δ`, `ρ`, `β` | gain floor, share of violation, other-chain slack | 5 ms, 0.3, 0.5 | `DELTA_MS`, `RHO`, `BETA` |
| `K` | consecutive confirmations | 2 | `K` |
| `T_cd` | chain lock (≥ max(T_R,T_W)+T_ready) | 150 s | `COOLDOWN_SECONDS` |
| `T_ready^max`, `T_ban`, `η` | ready timeout, ban, post-check ratio | 90 s, 600 s, 0.5 | `READY_TIMEOUT_SECONDS`, `BAN_SECONDS`, `ETA` |
| `S_95` | SLO of chain `abc` | 200 ms | `deploy/appgraph.yaml` |

## Tests

```bash
cd netaware && go test ./...        # cost model, decisions, resource fit, manifests, scheduler config
cd microservices && go vet ./...
```

`netaware/pkg/cluster/manifests_test.go` decodes every manifest strictly
with the Kubernetes scheme, and `netaware/pkg/plugin/config_test.go` decodes
the deployed `KubeSchedulerConfiguration` with the scheduler's own scheme.

## Experimental application

Chain `abc`: `service-a → service-b` (1 call) and `service-b → service-c`
(2 calls), SLO 200 ms. One image (`thesis-microservice`) configured by
environment variables. Callers resolve the headless Service `<name>-hl`
and pick a ready replica per request (keep-alive), so traffic follows the
replica shares `π_j`. `service-c` has 2 replicas with a required
anti-affinity. The entry service reports end-to-end durations (R95, λ),
every service reports calls per edge (r_e). Faults for RQ5 (`sleep_ms`,
`work_ms`) are stored in the collector and polled by the services, so a
replacement Pod inherits them.

## Notes

* Images are built locally and need no Docker Hub or PyPI access: Go
  images are `FROM scratch` (static binaries), the collector uses only the
  Python standard library, the agent installs `iputils-ping` with apt on
  the local `python:3.12-slim`. Docker Desktop's kind nodes pull local
  images through its registry mirror (`registry-mirror:1273`), so the
  manifests use `imagePullPolicy: Always`: a rebuilt image with the same
  tag is picked up when a Pod restarts.
* The scenario delays are added to RTTs between worker pairs with `tc`
  inside the kind node containers (`docker exec <node> tc ...`); shaping
  matches both node IPs and Pod CIDRs, because kindnet routes Pod traffic
  without encapsulation.
* The collector, scheduler, controller and load generator run on the
  control-plane node, outside the worker paths under study.
* Make-before-break pinning requires that the moved Deployment uses a
  NetworkAware profile.
