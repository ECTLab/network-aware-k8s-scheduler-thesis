# Thesis Kubernetes Scheduler Plugin

This directory contains the custom Kubernetes scheduler
used in the thesis project.

## Phase 1

FixedScore plugin

Purpose:
Verify that a custom Scheduling Framework Score plugin
can affect real Pod placement.

Expected scores:

- desktop-worker: 20
- desktop-worker2: 100
- desktop-worker3: 40

Expected result:

Pods using:

schedulerName: network-aware-scheduler

should prefer desktop-worker2.

## Future phases

1. Current RTT network-aware scoring
2. Dependency-aware scoring
3. Historical network volatility scoring
4. Experimental comparison