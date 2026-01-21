# Helm chart unit tests (helm-unittest)

This repository uses **helm-unittest** for fast, local Helm template unit tests (no cluster required).

## Prerequisites

- Helm 3
- helm-unittest plugin

## Install the plugin

```bash
helm plugin install --verify=false https://github.com/helm-unittest/helm-unittest
```

## Run tests

These test suites live in the repository root under `tests/`, while the chart lives under `chart/`.
Run helm-unittest like this:

```bash
helm unittest chart/ -f '../tests/*_test.yaml' --strict
```

## What is covered

- Deployment rendering (replicas, image/tag defaulting, security contexts)
- Service rendering (type/ports)
- ServiceAccount rendering (enabled/disabled, annotations)
- RBAC rendering (rbac.create and leaderElection.enabled toggles)
- PodDisruptionBudget rendering (enabled/disabled, maxUnavailable)
- ConfigMap rendering (`config.nodeGroups` / `config.providers` blocks)
