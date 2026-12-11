# Product Overview

## Purpose

pipen runs isolated per-project development environments ("pens") on a
Kubernetes cluster: one machine per project, up with one command, with a
persistent block disk, tailnet ssh, and pi.dev. This repo holds the general
toolchain (operator, CLI, pen image, charts); cluster-specific parts live in
a private deployment repo.

## Users

- **Developer:** runs and manages their own pens (up, ssh, pause, resume,
  resize, down) without admin help
- **Cluster admin:** installs the operator and charts, bootstraps developers,
  keeps published images and charts healthy
- **Maintainer (CI):** keeps the pen image, operator image, and charts
  building, publishing, and e2e-tested on every merge to main

## Non-Goals

- Not a storage provisioner: pipen consumes a StorageClass, it does not
  build or manage storage nodes
- Not a model provider or litellm deployment (cluster-side)
- No billing, quotas, or scheduling optimization
- Cluster-specific config stays in the private deployment repo

## Priorities (Now / Next / Later)

- **Now:** pens are trustworthy end to end: honest pen status (provisioning
  vs stuck), a Ready-pen e2e on a real block volume, and self-service data
  wipe via `pipen down --wipe`
- **Next:** image tag hygiene: commit SHA in published tags, and GHCR
  date-tag pruning via the packages REST API
- **Later:** kata platform asks from the pen-limits doc (/dev/fuse, CPU
  mask) when the cluster side can grant them
