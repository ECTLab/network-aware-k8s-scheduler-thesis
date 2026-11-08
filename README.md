# Network-Aware Scheduling and Adaptive Redeployment of Microservices in Kubernetes

**بهبود زمان پاسخ‌گویی ریزخدمات در محیط‌های مبتنی بر ظرف اجرایی با استفاده از یک الگوریتم زمان‌بند آگاه از شبکه**

*Improving Microservices Response Time via a Network-Aware Scheduling Algorithm in Container-Based Environments*

Master's thesis, Department of Computer Engineering (Computer Networks), Amirkabir University of Technology (Tehran Polytechnic).

| | |
|---|---|
| Author | Mohammad Reza Hakimi |
| Supervisor | Dr. Sayeed Ahmad Javadi |
| Thesis (PDF, Persian, English abstract at the end) | [`docs/latex/AUTthesis/AUTthesis.pdf`](docs/latex/AUTthesis/AUTthesis.pdf) |

This repository has four parts:

* the implementation of the proposed method;
* re-implementations of the three baseline methods;
* the Kubernetes testbed and experiment scripts;
* the raw data of all 90 experiment runs, together with the LaTeX source of the thesis.

Every number and figure in Chapter 4 can be regenerated from the data in `results/`.

---

## Contents

1. [Summary](#summary)
2. [Main results](#main-results)
3. [Method](#method)
4. [Repository layout](#repository-layout)
5. [Thesis → code map](#thesis--code-map)
6. [Methods compared](#methods-compared)
7. [Scenarios](#scenarios)
8. [Reproducing the results](#reproducing-the-results)
9. [Default parameters](#default-parameters)
10. [Testbed, threats to validity and limitations](#testbed-threats-to-validity-and-limitations)
11. [Tests](#tests)
12. [Building the thesis](#building-the-thesis)

---

## Summary

The default Kubernetes scheduler ignores the network delay between communicating microservices. Network-aware schedulers usually rank nodes by the **mean** or the **last measured** delay. They also often trigger redeployment on any score improvement or on a fixed per-dependency threshold.

This thesis bases both decisions on one quantity. The quantity is **the network delay, in milliseconds, that placing a Pod on a node adds to a request chain**. It is computed from:

* the **95th percentile of the replica-weighted mixture** of measured RTT samples;
* the number of calls on each edge per request.

The result is normalised by the chain's SLO budget.

* **Initial placement** is done by a Scheduling Framework plugin. The plugin orders Pods so that callers are scheduled before callees, then turns the cost into a min–max node score with a scale floor.
* **Adaptive redeployment** is done by a controller. It moves a Pod only if all of the following hold after a valid SLO violation:
  * the predicted gain exceeds an absolute floor (condition a);
  * the gain covers a fraction of the violation (condition b);
  * the move does not push other chains towards violation (condition c);
  * the decision is confirmed in K consecutive reviews.

  Each move is executed as *create first, then delete* (make-before-break). After the move, the chain is locked and the real effect of the move is checked.

The method was compared with the following methods, all re-implemented on the same testbed:

* the default scheduler;
* last-value and window-mean estimators;
* **Diktyo** (IEEE TNSM 2023);
* **Marchese–Tomarchio** (ICSOC 2024);
* **Kinitos** (JNCA 2025).

The testbed is a kind cluster with three worker nodes and a per-node-pair delay injected with `tc`. In total, 90 runs (about 26 hours) were executed, all with a zero request error rate.

## Main results

All values are means over repetitions, with the 95% t-based confidence half-width where shown. Times are in ms unless stated otherwise. Full tables are in Chapter 4 of the thesis and in `results/<scenario>/analysis/`.

| Question | Scenario | Result |
|---|---|---|
| RQ2 initial placement | `stable` | P95: default scheduler 77.2; last value 26.9; mean 27.0; proposed 27.1; Diktyo 28.7 ± 4.2. All three cost-based methods reduce P95 by 63–65% relative to the default scheduler. **The proposed method is not better than last value or mean.** |
| RQ2 initial placement | `tail-heavy` | P95: proposed **38.5 ± 5.9**; last value and mean 68.1, so −43% (Welch t ≈ 16, p < 0.001); default scheduler 53.7; Diktyo 70.0 ± 32.1. P99: 39.3 vs 128.1. **Price:** P50 rises from 9.4 to 22.4 and the mean from 18.4 to 22.3. |
| RQ3 redeployment | `degradation` | Violation time 735 s without redeployment and **76.7 s** with the proposed method (≈ −90%, one make-before-break move). **Marchese–Tomarchio is faster: 61.7 s** (Welch t = 6.4, p = 0.003), because the proposed method waits for K = 2 confirmations; with K = 1 its violation time is 60 s. Diktyo without descheduling: 739.1 s. Kinitos: 740.8 s, with no eviction in any run. |
| RQ4 model fit | all | In steady state, R95 ≈ predicted network cost + 4.9 ms (90% of differences between 2.0 and 5.5 ms). The gain of 11 moves was predicted within 2% (239.8–243.1 predicted vs 238.7–239.8 measured). The model **over-estimates** the chain P95 when two calls choose replicas independently and the slow part comes from rare spikes (122 predicted vs 65.6 measured); the order of placements is still preserved. Spearman: stable 0.66, tail-heavy 0.89, degradation 0.88, non-network 0.47. |
| RQ5 non-network violations | `non-network`, `non-network-cpu` | Proposed method: 0 moves. Marchese–Tomarchio: one eviction in every run, with a gain of ≈ 4 ms (about 5% of the violation). With the weakened guard (δ = 2 and ρ = 0.05 together), the proposed method also moves once. The violation time is the same for all methods. |
| RQ6 sensitivity | `degradation`, `non-network` | Violation time: K = 1 60 s; K = 2 76.7 s; K = 3 90 s. T_W = 60 and T_cd = 300 had no measurable effect. δ and ρ were only changed together, and the effect of ρ alone was not measured. |
| Overhead | — | PreScore median 6.5 ms, most of it the HTTP fetch of samples. Pure cost evaluation: 0.18 / 2.3 / 11.1 / 22.8 ms for 10 / 100 / 500 / 1000 nodes (linear). Monitoring grows as O(M²). |

**Where the proposed method does not win** (reported as it is in the thesis):

* In a stable network there is no advantage over simpler estimators.
* In the tail-heavy scenario, the lower P95 costs a higher median.
* In the degradation scenario, Marchese–Tomarchio reacts 15 s earlier.
* The benefits of these mechanisms could not be measured on this testbed: the K-period confirmation, the chain lock, the ban, condition (c) and make-before-break. Pods become ready in about 1 s, and the scenarios have neither transient spikes nor more than one chain.
* Conditions (a) and (b) were weakened only together, so condition (b) alone was not isolated.

## Method

| Layer (Chapter 3) | Component | Directory |
|---|---|---|
| Network monitoring | latency agent (DaemonSet, one ICMP probe every 0.5 s per path) | `latency-agent/` |
| Collection and validation | collector (sliding windows, freshness, application telemetry, SQLite export) | `collector/` |
| Network cost | shared Go package (`D_e`, `N_c`, `J_c`, `J`, scores) | `netaware/pkg/netcost/` |
| Initial placement (Algorithm 1) | `NetworkAware` Scheduling Framework plugin | `netaware/pkg/plugin/` |
| Adaptive redeployment (Algorithm 2) | redeployment controller (make-before-break) | `netaware/pkg/rescheduler/` |

Both decision layers call the same cost code, so differences between methods come only from the decision logic.

## Repository layout

```
netaware/            Go module: cost model, scheduler plugin, redeployment controller
  cmd/scheduler/       kube-scheduler (v1.36.1) + NetworkAware plugin
  cmd/rescheduler/     controller (modes: observe | proposed | marchese | kinitos)
  pkg/appgraph/        chains, edges, SLOs, maxNetworkCostMs (read from a ConfigMap)
  pkg/netcost/         proposed cost (pure, unit-tested); marchese.go, diktyo.go; bench_test.go
  pkg/plugin/          PreFilter / Filter / PreScore / Score
  pkg/rescheduler/     conditions (a)-(c), kappa, locks, bans, post-check, make-before-break; kinitos.go
  pkg/telemetry/       collector client
  pkg/cluster/         Kubernetes helpers, operation record
collector/           collector service (Python standard library only)
latency-agent/       RTT agent (Python)
microservices/       Go module: generic microservice + open-loop load generator
deploy/              Kubernetes manifests (scheduler profiles, controller, collector, agent, app templates)
experiments/         netem.py, scenarios/, run_experiment.py, run_all.py, analyze.py,
                     thesis_figures.py, review_stats.py
scripts/             build-images.ps1, setup-cluster.ps1, run-baselines.ps1
results/             raw data of all runs: results/<scenario>/<scheduler>+<mode>[+tag]/rep<k>/
                     plus results/<scenario>/analysis/ (tables) and the campaign logs
datasets/            pilot RTT datasets (not used by the final pipeline; see datasets/README.md)
docs/latex/AUTthesis LaTeX source and PDF of the thesis (AUT template, XePersian)
docs/progress/       development log
```

`results/calibration/` contains the short calibration runs made before the final campaign. They are not part of the 90 runs and are not used in the thesis.

## Thesis → code map

| Chapter 3 element | Code |
|---|---|
| `π_j(q)` replica share (Eq. replica-share) | `netcost.Placement.Shares` |
| `m_e = r_e / λ_c` (Eq. calls-per-request) | `netcost.BuildPodModel` |
| `Valid_ij` freshness and `N_min` (Eq. freshness-condition) | `netcost.Snapshot.Valid` |
| `D_e` mixture P95 (Eqs. outgoing/incoming-mixture-p95) | `netcost.EdgeDelay`, `netcost.MixtureQuantile` |
| `N_c`, `J_c`, `J` (Eqs. chain-network-cost, slo-normalized-cost, dependency-aware-general-cost) | `netcost.ChainCost`, `PodModel.Evaluate` |
| `S_net` min-max score with floor `J_ref` (Eq. proposed-network-score) | `netcost.Scores` |
| Dependency order with `T_wait` (PreFilter) | `plugin.PreFilter` + activator |
| Pin of the new replica of a move (Filter) | `plugin.PreFilter` / `Filter`, `cluster.PinnedTarget` |
| `E_c`, `ΔN_c`, conditions (a) (b) (c) | `rescheduler.SelectMove` |
| Persistence counter `κ_c`, `K` | `rescheduler.State.UpdateKappa` |
| Make-before-break with the `pod-deletion-cost` annotation | `Controller.makeBeforeBreak` |
| Chain lock `T_cd`, window reset, post-check `η`, ban `T_ban` on (microservice, node) | `Controller.proposedStep`, `runPostChecks`, `State.Ban` |
| Last-value and window-mean baselines | scheduler profiles `netaware-last`, `netaware-mean` |
| Marchese–Tomarchio (ICSOC 2024, Alg. 1): cost `Σ k_j · mean RTT · (r_e/(K_p·K_q) + 1) / S_c`, evicts the Pod with the largest positive improvement, at most one per review, `minReplicas` = 2, delete first | `PodModel.MarcheseCost`, profile `netaware-marchese`, `rescheduler.SelectMarchese`, `Controller.evict` |
| Diktyo (upstream `NetworkOverhead`): p90 pair cost (integer ms, same host 0, missing evidence 100) to scheduled Pods of outgoing dependencies; Filter rejects violated > satisfied against `maxNetworkCostMs`; upstream `NormalizeScore`; ReverseKahn order emulated in PreFilter | `netcost.DiktyoEvaluate`, `netcost.DiktyoScores`, profile `netaware-diktyo` |
| Kinitos (JNCA 2025, Alg. 1): evicts a Pod when violated > satisfied and a feasible node exists; delete first; replacement scheduled by `netaware-diktyo` | `rescheduler.KinitosFilter`, `Controller.kinitosStep` |
| Predicted chain cost vs measured `R_95` (RQ4) | `netcost.ChainTotal`, controller `review` events |

The numerical example of Chapter 3 is reproduced by unit tests:

* `netaware/pkg/netcost/netcost_test.go`: N = 120.5 / 100 / 61 ms, scores 0 / 34 / 100;
* `netaware/pkg/rescheduler/decide_test.go`: ΔN = 51 ms, required gain = max(5, 0.3 · 130) = 39 ms.

## Methods compared

| Method | Scheduler (`schedulerName`) | Controller `MODE` |
|---|---|---|
| Default Kubernetes scheduler | `default-scheduler` | `observe` |
| Last-value baseline | `netaware-last` | `observe` |
| Window-mean baseline | `netaware-mean` | `observe` |
| Diktyo (placement baseline) | `netaware-diktyo` | `observe` |
| Proposed, initial placement only | `netaware-p95` | `observe` |
| Marchese–Tomarchio redeployment | `netaware-marchese` | `marchese` |
| Kinitos redeployment | `netaware-diktyo` | `kinitos` |
| Proposed, placement + redeployment | `netaware-p95` | `proposed` |

All five NetworkAware profiles run in one kube-scheduler instance next to the default plugins (including `NodeResourcesFit`). Each profile has weight `w_net` = 5, the NetworkOverhead weight of the upstream Diktyo configuration.

* `netaware-p95`, `-mean` and `-last` differ only in the edge-delay estimator.
* `netaware-marchese` uses the Marchese–Tomarchio communication cost with plain min-max normalisation.

## Scenarios

Application: chain `abc`, with `service-a → service-b` (1 call per request) and `service-b → service-c` (2 sequential calls), and an SLO of P95 ≤ 200 ms.

* `service-c` has 2 replicas with required anti-affinity.
* `service-a` is pinned to worker 1, the entry node.
* Load: open loop, 20 requests/s. The measurement phase lasts 600 s (`stable`, `tail-heavy`) or 900 s (the other scenarios).

| Scenario | Delays added between worker pairs | Research questions |
|---|---|---|
| `stable` | constant: w1–w2 10 ms, w1–w3 30 ms, w2–w3 20 ms | RQ2 |
| `tail-heavy` | w1–w2 is 2 ms but jumps to 60 ms for 3 s every 20 s (mean ≈ 10.7, P95 ≈ 60); w1–w3 and w2–w3 constant 15 ms | RQ2 |
| `degradation` | as `stable`; at 180 s the paths between B and the far C replica get +150 ms | RQ3, RQ4, RQ6 |
| `non-network` | as `stable`; at 120 s w1–w3 drops from 30 to 8 ms (≈ 4 ms possible gain); at 180 s B gets a 250 ms processing delay | RQ5, RQ6 |
| `non-network-cpu` | as `non-network`, but B runs a 230 ms CPU loop that exceeds its 0.5-core limit | RQ5 |

Delays are injected per node pair with `tc` (HTB + netem + u32 on node IPs and Pod CIDRs) inside the kind node containers.

## Reproducing the results

### Without a cluster (from the stored data)

All raw data are in `results/`, so the tables, figures and statistics can be regenerated directly. Python 3 with `pandas`, `numpy`, `matplotlib` and `scipy` is required.

```powershell
python experiments\analyze.py results\tail-heavy     # per-scenario tables and plots -> results\<scenario>\analysis\
python experiments\thesis_figures.py                 # all Chapter 4 figures -> docs\latex\AUTthesis\figures\ch04\
python experiments\review_stats.py                   # Welch tests, violation-time lag, E_c at each move
```

Each repetition directory stores:

* the per-request latencies (`requests.csv`);
* the collector exports (`collector-rtt.csv`, `collector-requests.csv`, `collector-edges.csv`, `collector-events.csv`);
* the placements over time;
* the scheduler and controller logs;
* the rendered manifest;
* `run.json`, which holds all parameters, event times and the load-generator summary.

### With a cluster

Prerequisites:

* Docker Desktop with its kind-based Kubernetes cluster (1 control plane + 3 workers);
* `kubectl`;
* Go ≥ 1.26;
* Python 3.

```powershell
# 1. build the images (Go is cross-compiled on the host; no Docker Hub or PyPI access needed)
powershell -ExecutionPolicy Bypass -File scripts\build-images.ps1

# 2. label workers and deploy collector, agents, scheduler and controller
powershell -ExecutionPolicy Bypass -File scripts\setup-cluster.ps1

# 3. check per-path shaping
python experiments\netem.py setup
python experiments\netem.py show

# 4. one scenario, several methods and repetitions
python experiments\run_experiment.py --scenario experiments\scenarios\tail-heavy.json --preset placement --reps 3

# 5. the whole campaign (finished repetitions are skipped)
python experiments\run_all.py --list          # plan and time estimate
python experiments\run_all.py --only rq2,rq3  # selected phases
```

| Phase | Runs | Content |
|---|---|---|
| `rq2` | 24 | `stable` and `tail-heavy` × default, last, mean, proposed × 3 reps |
| `rq3` | 9 | `degradation` × {no redeployment, Marchese–Tomarchio, proposed} × 3 |
| `rq5` | 9 | `non-network` × {no redeployment, Marchese–Tomarchio, proposed} × 3 |
| `rq6` | 12 | proposed with K = 1, K = 3, T_W = 60, T_cd = 300 (`degradation`); δ = 2 with ρ = 0.05, and ρ = 0.5 (`non-network`); 2 reps each |
| `rq5cpu` | 9 | `non-network-cpu` × {no redeployment, Marchese–Tomarchio, proposed} × 3 |
| `base` | 15 | Diktyo (`stable`, `tail-heavy`, `degradation`) and Kinitos (`degradation`, `non-network`) × 3 |
| `base6` | 12 | repetitions 4–6 of every Diktyo/Kinitos configuration in `stable`, `tail-heavy` and `degradation` |

Phase `base6` exists because the Diktyo placement turned out to be multimodal. The repetitions were added without selection, and no run was dropped. Every planned run was executed exactly once. The logs are `results/campaign-main.log`, `results/run-baselines.log` and `results/run-base6.log`. `scripts/run-baselines.ps1` installs the five-profile scheduler configuration and starts phase `base`.

Examples of single settings for RQ6:

* `--methods netaware-p95:proposed --set K=1 --tag K1`
* `--set DELTA_MS=2 --set RHO=0.05`
* `--scheduler-arg windowSeconds=60 --set WINDOW_SECONDS=60 --tag TW60`

## Default parameters

Every value has one of three bases:

* **derived:** it follows from a constraint of the method;
* **sourced:** it is taken from a base paper, a Kubernetes default or upstream Diktyo;
* **design:** it is a decision threshold, either varied in the sensitivity analysis or listed as a limitation.

All values were fixed before the final runs and were never tuned on them. The thesis table is `tab:default-parameters` in Chapter 4.

| Symbol | Meaning | Default | Basis | Where |
|---|---|---|---|---|
| sampling period | RTT probe period per path | 0.5 s | derived (240 samples per `T_W`) | `deploy/latency-agent.yaml` |
| `T_W` | latency window | 120 s | derived (≥ `N_min` × 0.5 s) | scheduler args, `WINDOW_SECONDS` |
| `T_fresh` | maximum age of the last sample | 10 s | derived (20 probe periods) | `freshSeconds`, `FRESH_SECONDS` |
| `N_min` | minimum samples per window | 100 | derived: the distribution-free 95% CI of the P95 has an upper order statistic only for N ≥ 73 (Conover) | `minSamples`, `MIN_SAMPLES` |
| `J_ref` | score scale floor | 0.05 | design | `jRef` |
| `w_net` | plugin weight | 5 | sourced: NetworkOverhead weight in the upstream Diktyo example | `weight` |
| `T_wait` | maximum wait for predecessors | 60 s | design (safety bound) | `waitTimeoutSeconds` |
| `Δ_rev` | review period | 15 s | sourced: HPA default sync period (Marchese–Tomarchio use 20 s) | `REVIEW_SECONDS` |
| `T_R`, `N^R_min` | response window, minimum samples | 60 s, 200 | derived (1200 responses per window at 20 req/s) | `RESPONSE_WINDOW_SECONDS`, `MIN_RESPONSE_SAMPLES` |
| `δ`, `ρ`, `β` | gain floor, share of the violation, other-chain slack | 5 ms, 0.3, 0.5 | design (δ and ρ in RQ6) | `DELTA_MS`, `RHO`, `BETA` |
| `K` | consecutive confirmations | 2 | design (smallest value with a confirmation; RQ6: 1, 3) | `K` |
| `T_cd` | chain lock (≥ max(T_R, T_W) + T_ready) | 150 s | derived (RQ6: 300 s, the HPA scale-down stabilisation window) | `COOLDOWN_SECONDS` |
| `T_ready^max`, `T_ban`, `η` | ready timeout, ban, post-check ratio | 90 s, 600 s, 0.5 | design | `READY_TIMEOUT_SECONDS`, `BAN_SECONDS`, `ETA` |
| `S_95` | SLO of chain `abc` | 200 ms | testbed: above the normal P95 (27–77 ms) and below the degraded P95 (≈ 307 ms) | `deploy/appgraph.yaml` |
| `maxNetworkCostMs` | Diktyo/Kinitos threshold per edge | 100 ms | testbed: between healthy (≤ 60) and degraded (≥ 150) paths; any value in (60, 150) gives the same decisions | `deploy/appgraph.yaml` |
| scenario delays | added RTT per worker pair | 2–60 ms, +150 ms | sourced: within the 10–200 ms range of Marchese–Tomarchio | `experiments/scenarios/*.json` |

## Testbed, threats to validity and limitations

* **Testbed.** The cluster is a kind cluster on one laptop (Intel Core i7-1265U, 16 GB, Docker Desktop on WSL2): one control plane and three workers sharing one CPU. The base papers used separate machines:
  * Marchese–Tomarchio: 1 + 11 VMs;
  * Diktyo: 15 worker nodes;
  * Kinitos: 32 Raspberry Pi 4.

  All three papers also emulate latency with `tc`. The comparison is therefore **internal**: all methods run on the same testbed with the same scenarios, and our numbers are not compared with those reported in the papers.
* **Targeted scenarios.** `tail-heavy`, `degradation` and `non-network` are each built to exercise one mechanism; `stable` is the neutral scenario.
* **Repetitions.** There are 3 repetitions per configuration, 6 for the Diktyo-based baselines in three scenarios, and 2 per sensitivity setting. The confidence intervals are wide. Differences smaller than the 15 s review period or the 5 s grid of the violation metric are not meaningful.
* **Defined in the model but not implemented:**
  * the optional bandwidth constraint `B_e^min`;
  * the maximum over parallel branches (the cost always sums edges, and the application makes only sequential calls);
  * intra-node latency measurement (intra-node delay is assumed to be 0).
* **Model assumptions.**
  * Requests are assumed to be shared between replicas in proportion to their number. Persistent connections, such as gRPC, can break this assumption.
  * All-to-all monitoring grows as O(M²) with the number of nodes.

See Section 4-7 and Section 5-4 of the thesis for the full discussion.

## Tests

```bash
cd netaware && go test ./...        # cost model, decisions, resource fit, manifests, scheduler config,
                                    # Diktyo/Kinitos baselines
cd netaware && go test ./pkg/netcost -run '^$' -bench Evaluate -benchmem   # PreScore cost vs nodes (10..1000)
cd microservices && go vet ./...
```

* `netaware/pkg/plugin/config_test.go` decodes the deployed `KubeSchedulerConfiguration` (`deploy/scheduler.yaml`) with the scheduler's own scheme. To validate another file, set `NETAWARE_SCHEDULER_YAML`.
* `netaware/pkg/cluster/manifests_test.go` decodes every manifest strictly with the Kubernetes scheme.

## Building the thesis

The thesis uses the official AUT XePersian template. The fonts are B Nazanin and Times New Roman. It is built with MiKTeX or TeX Live. Run the build from Git Bash, because `latexmk` needs Perl:

```bash
cd docs/latex/AUTthesis && latexmk -xelatex AUTthesis.tex
```

Do not run it while an editor (for example LaTeX Workshop in VS Code) is compiling the same files: concurrent runs can leave `AUTthesis.bbl` empty. A healthy build has about 160 pages and an `AUTthesis.bbl` of about 10 KB.

## Implementation notes

* **Images.** All images are built locally and need no Docker Hub or PyPI access:
  * the Go images are `FROM scratch` (static binaries);
  * the collector uses only the Python standard library;
  * the agent installs `iputils-ping` on the local `python:3.12-slim`.

  The manifests use `imagePullPolicy: Always`, so a rebuilt image with the same tag is picked up when a Pod restarts.
* **Shaping.** Delay shaping matches both node IPs and Pod CIDRs, because kindnet routes Pod traffic without encapsulation.
* **Placement of components.** The collector, scheduler, controller and load generator run on the control-plane node, outside the worker paths under study.
* **Replica selection.** Callers resolve the headless Service `<name>-hl` and pick a ready replica per request, so traffic follows the replica shares `π_j`.
* **Fault injection.** Faults for RQ5 (`sleep_ms`, `work_ms`) are stored in the collector and polled by the services, so a replacement Pod inherits them.
* **Make-before-break.** Pinning the new replica requires that the moved Deployment uses a NetworkAware profile.
