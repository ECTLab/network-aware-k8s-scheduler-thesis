# Network-Aware Kubernetes Scheduler Thesis

## عنوان پایان‌نامه

**بهبود زمان پاسخ‌گویی ریزخدمات در محیط‌های مبتنی بر ظرف اجرایی با استفاده از یک الگوریتم زمان‌بندی آگاه از شبکه**

## Overview

This repository contains the implementation, experimental environment,
datasets, documentation, and evaluation artifacts developed for a master's
thesis on dependency-aware and network-aware microservice scheduling in
Kubernetes.

The research investigates how network conditions and microservice
dependencies can be incorporated into the Kubernetes scheduling process
with the objective of improving application response time.

The work is inspired by the **Diktyo** network-aware scheduling framework
and extends the investigation toward a thesis-specific scheduling method
and experimental environment.

## Current Progress

- Kubernetes experimental cluster completed
- Experimental microservice application completed
- Distributed RTT monitoring completed
- Latency Collector completed
- Controlled network scenario generation completed
- RTT datasets collected for Stable, Gradual, Periodic, and Bursty scenarios
- Short-term latency prediction pilot completed
- FixedScore Scheduling Framework prototype completed
- Current-RTT NetworkScore baseline completed
- Controlled scheduling validation completed
- Mathematical system model completed
- Network-aware scheduling cost and scoring formulation completed
- Formal Chapter 4 LaTeX documentation completed
- University LaTeX thesis template integrated
- Final proposed scheduling method under development
- Final comparative evaluation pending

## Research Stages

The experimental work is organized into three main scheduling stages:

### 1. Default Kubernetes Scheduler

The default Kubernetes scheduler is used as the primary non-network-aware
reference method.

### 2. Current-RTT Network-Aware Baseline

A dependency-aware scheduling plugin has been implemented using the latest
measured inter-node Round-Trip Time (RTT).

For a candidate node, the scheduler evaluates the communication cost
between the candidate and the nodes hosting the dependent microservices.

This implementation is considered a **baseline** and not the final research
contribution.

### 3. Proposed Method

The final thesis method will extend the current network-aware baseline by
incorporating additional information about network behavior.

The final method will be evaluated against:

- Default Kubernetes Scheduler
- Diktyo-based reference method
- Current-RTT Network-Aware Baseline
- Proposed thesis method

The primary evaluation metric will be the end-to-end response time of the
experimental microservice application.

## Main Components

- `microservices/` — experimental microservice application
- `latency-agent/` — distributed RTT measurement agents
- `latency-collector/` — RTT collection and storage service
- `scheduler-plugin/` — custom Kubernetes Scheduling Framework plugins
- `scenarios/` — controlled network scenarios
- `datasets/` — experimental RTT datasets
- `predictor/` — short-term latency prediction experiments
- `kubernetes/` — Kubernetes deployment and configuration files
- `docs/` — thesis documentation and progress reports
- `docs/latex/` — LaTeX source of the thesis report

## Current Scheduler Architecture

The current scheduler baseline is implemented as a custom Kubernetes
Scheduling Framework plugin.

The plugin uses the `PreScore` and `Score` extension points.

The scheduling workflow is:

1. Kubernetes standard filters determine the feasible nodes.
2. The plugin extracts the dependencies of the new Pod.
3. The locations of the dependent microservice replicas are identified.
4. The latest inter-node RTT measurements are obtained from the Latency Collector.
5. A network communication cost is calculated for each feasible node.
6. The costs are normalized into Kubernetes scheduling scores.
7. Kubernetes selects the highest-scoring node for Pod placement.

The current network cost for Pod `p` on candidate node `n_i` is represented as:

`C(p, n_i, t)`

and the normalized network score as:

`S(p, n_i, t)`.

The formal mathematical model and scheduling formulation are documented
in Chapter 4 of the thesis report.

## Experimental Environment

The experimental environment currently consists of:

- Kubernetes `v1.36.1`
- kind-based Kubernetes cluster
- 1 control-plane node
- 3 worker nodes
- Docker Desktop
- Go-based custom scheduler plugin
- Python-based latency monitoring and microservices
- SQLite-based latency storage

The experimental application contains three communicating microservices:

- Service A
- Service B
- Service C

Service A communicates with Services B and C, allowing the impact of
microservice placement and inter-node network latency on application
response time to be measured.

## Network Monitoring

Each worker node runs a latency measurement agent.

The agents periodically measure RTT between worker nodes and send the
results to the Latency Collector.

The collected measurements are used to construct the current network
latency state used by the scheduler.

Controlled network behavior is generated using Linux `netem`.

The main experimental scenarios are:

- Stable
- Gradual
- Periodic
- Bursty

## Prediction Pilot

A preliminary short-term RTT prediction study was performed using:

- Last Value
- Simple Moving Average (SMA)
- Exponentially Weighted Moving Average (EWMA)
- Holt's method

At the tested short prediction horizon, the Last Value persistence
baseline achieved the best overall prediction performance.

These experiments are treated as a preliminary study and are not considered
the final scheduling contribution of the thesis.

## Documentation

The formal thesis report is maintained in LaTeX using the official
Amirkabir University thesis template.

Current documentation includes:

- system architecture
- mathematical system model
- microservice dependency model
- network latency model
- network cost function
- node scoring function
- scheduling objective
- mapping of the mathematical model to the Kubernetes Scheduling Framework

The current report source is available under:

`docs/latex/`

When a reviewed PDF version is generated, the latest report should be
published at:

`docs/thesis-report.pdf`

## Research Baseline

The main reference paper for this research is:

**Diktyo: Network-Aware Scheduling in Container-Based Clouds**

Diktyo is used as the principal research baseline because it incorporates
microservice dependencies and network information into the Kubernetes
scheduling process.

The thesis does not claim that the current RTT-based scheduler is a full
implementation of Diktyo. A separate Diktyo-based reference configuration
will be required for the final comparative evaluation.

## Evaluation Plan

The final evaluation is planned to compare:

1. Default Kubernetes Scheduler
2. Diktyo-based network-aware scheduling
3. Current-RTT dependency-aware baseline
4. Proposed thesis scheduler

Evaluation will be performed under the same workload, cluster topology,
resource configuration, and controlled network scenarios.

The main metrics will include:

- end-to-end application response time
- median response time
- P95 response time
- P99 response time
- network communication cost
- selected worker node
- scheduling overhead

## Repository Status

This repository represents an active research project.

The infrastructure, monitoring system, experimental workloads, and
Current-RTT scheduling baseline are implemented and operational.

The final proposed scheduling method and final comparative experiments are
still under development.