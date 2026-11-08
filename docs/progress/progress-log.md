# Thesis Progress Log

## 2026-11-05 — Start of Chapter 4 (implementation)

Implementation rebuilt to follow the revised Chapter 3 (P95 mixture cost,
SLO normalisation, dependency order, min-max score with J_ref, adaptive
redeployment with conditions (a)-(c), K confirmations, make-before-break,
chain lock, window reset, post-check and bans).

- `netaware/`: shared cost model (`pkg/netcost`), NetworkAware scheduler
  plugin (PreFilter/Filter/PreScore/Score, profiles p95/mean/last),
  redeployment controller (modes observe/proposed/marchese).
  Unit tests reproduce the numerical example of Chapter 3; manifests and
  the scheduler configuration are validated with the Kubernetes schemes.
- `collector/`: sliding windows per directed path, freshness/N_min,
  R95/lambda/r_e telemetry with window reset, events, fault injection,
  SQLite export.
- `latency-agent/`: one probe thread per destination, 0.5 s period.
- `microservices/`: one generic Go microservice (chain A->B->C, m_BC = 2,
  per-request load balancing over ready replicas) and an open-loop load
  generator.
- `deploy/`, `scripts/`, `experiments/`: manifests, image build and
  cluster setup, per-path netem (node IP + Pod CIDR), scenarios per
  research question, experiment runner and analysis.
- Pilot implementation removed (scheduler-plugin, latency-collector,
  kubernetes, scenarios, prediction pilot); pilot RTT datasets kept
  (later removed as well: unused by the final pipeline and the thesis).
- Chapter 4 LaTeX draft: implementation, setup, methods, scenarios;
  results sections pending.

Next: build images, set up the cluster, verify shaping, short calibration
runs, then final repetitions.

### Cluster, baseline and calibration (same day)

- Docker Desktop cluster cleaned of pilot objects and images; new images
  built (`FROM scratch` Go images, stdlib collector: Docker Hub and PyPI
  are not reachable); manifests use `imagePullPolicy: Always` because the
  kind nodes pull local images through Docker Desktop's registry mirror.
- Shaping verified on node and Pod traffic; smoke run: placement as
  predicted, 0 errors.
- Marchese–Tomarchio baseline aligned with the papers (ICSOC 2024 base
  paper, IEEE CLOUD 2025 descheduler): own cost
  `Σ k_j · mean RTT · (r_e/(K_p·K_q) + 1) / S_c` (ICSOC Algorithm 1) (profile `netaware-marchese`,
  `netcost.MarcheseCost`), eviction of the Pod with the largest positive
  improvement, at most one per review, `minReplicas` = 2, chains ordered by
  absolute excess.
- Calibration (`results/calibration/`): tail-heavy behaves as designed
  (p95 profile puts the remote C replica on the constant path, P95 41 ms;
  mean and last pick the bursty path, P95 67 ms).
- Chapter 4: testbed table and baseline reimplementation section added.

## 2026-10-04

- Created the thesis GitHub repository under ECTLab.
- Started formal LaTeX documentation.
- Preparing mathematical system model and notation.
- Preparing formal Current-RTT scheduling algorithm.
- Current NetworkScore implementation remains stable.

## Completed Work

- Kubernetes experimental cluster
- Microservice test application
- RTT measurement agents
- Latency Collector
- Four controlled network scenarios
- Prediction pilot
- FixedScore Scheduling Framework prototype
- Current-RTT NetworkScore scheduler
- Controlled validation experiments