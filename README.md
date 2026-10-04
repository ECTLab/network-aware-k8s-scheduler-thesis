# Network-Aware Kubernetes Scheduler Thesis

## عنوان پایان‌نامه

بهبود زمان پاسخ‌گویی ریزخدمات در محیط‌های مبتنی بر ظرف اجرایی با استفاده از یک الگوریتم زمان‌بندی آگاه از شبکه

## Overview

This repository contains the implementation, experimental environment,
datasets, documentation, and evaluation artifacts for a master's thesis
on dependency-aware and network-aware microservice scheduling in Kubernetes.

## Current Progress

- Kubernetes experimental cluster completed
- Microservice application completed
- Distributed RTT monitoring completed
- Latency Collector completed
- Network scenario generation completed
- Prediction pilot completed
- FixedScore Scheduling Framework prototype completed
- Current-RTT NetworkScore plugin completed
- Controlled scheduling validation completed
- Formal LaTeX documentation in progress

## Main Components

- `microservices/` — experimental microservice application
- `latency-agent/` — distributed RTT measurement agents
- `latency-collector/` — RTT collection and storage service
- `scheduler-plugin/` — custom Kubernetes Scheduling Framework plugins
- `scenarios/` — controlled network scenarios
- `datasets/` — experimental RTT datasets
- `predictor/` — lightweight prediction experiments
- `docs/` — thesis documentation and progress reports

## Current Scheduler

The current implemented baseline is a dependency-aware and network-aware
scheduler based on the latest measured inter-node RTT.

The custom plugin is integrated with Kubernetes Scheduling Framework
through the `PreScore` and `Score` extension points.