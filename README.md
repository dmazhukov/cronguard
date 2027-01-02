# CronGuard

[![CI](https://github.com/dmazhukov/cronguard/actions/workflows/ci.yml/badge.svg)](https://github.com/dmazhukov/cronguard/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/dmazhukov/cronguard)](https://github.com/dmazhukov/cronguard/releases/latest)
[![Artifact Hub](https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/cronguard)](https://artifacthub.io/packages/helm/cronguard/cronguard)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/dmazhukov/cronguard)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/dmazhukov/cronguard.svg)](https://pkg.go.dev/github.com/dmazhukov/cronguard)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/dmazhukov/cronguard/badge)](https://scorecard.dev/viewer/?uri=github.com/dmazhukov/cronguard)

**SLO-style observability for Kubernetes CronJobs.**

CronGuard is a small Kubernetes operator that wraps any existing `batch/v1.CronJob` with a `CronJobMonitor` custom resource. It watches child Jobs, tracks execution history, and exposes Prometheus metrics so you can alert on missed runs, hung and slow runs, consecutive failures, and a success that stays away without hand-rolling PromQL against `kube-state-metrics`.

## Why

Kubernetes CronJobs fail silently in several common ways: a skipped run under `concurrencyPolicy: Forbid`, a Job that completes with no succeeded pods, control-plane drift pushing starts minutes late. Teams keep re-inventing the same fragile PromQL:

```promql
time() - kube_cronjob_status_last_successful_time{cronjob="..."} > 86400
```

CronGuard replaces that with a declarative SLO per CronJob.

## Quickstart

### Helm (OCI)

```bash
helm install cronguard oci://ghcr.io/dmazhukov/charts/cronguard \
  --namespace cronguard-system --create-namespace
```

### Helm (GitHub Pages)

```bash
helm repo add cronguard https://dmazhukov.github.io/cronguard/
helm repo update
helm install cronguard cronguard/cronguard \
  --namespace cronguard-system --create-namespace
```

### Raw manifests

```bash
kubectl apply -f https://github.com/dmazhukov/cronguard/releases/latest/download/install.yaml
```

`install.yaml` carries no alerts and no scrape config — they need the prometheus-operator CRDs. Add them next to it with `kustomize build config/observability | kubectl apply -f -` from a checkout, or use the chart.

Apply a sample monitor:

```bash
kubectl apply -f https://raw.githubusercontent.com/dmazhukov/cronguard/main/config/samples/cronjob_example.yaml
kubectl apply -f https://raw.githubusercontent.com/dmazhukov/cronguard/main/config/samples/monitoring_v1alpha1_cronjobmonitor.yaml
kubectl get cronjobmonitors
# NAME                  SCHEDULE      LASTSUCCESS   CONSECFAILS   MISSED   READY   AGE
# nightly-settlement    */2 * * * *   1m            0             0        True    10m
```

See [the chart's README](charts/cronguard/README.md) for every chart value, and [docs/distribution.md](docs/distribution.md) for the operator's flags and events and for verifying a release.

## Example

```yaml
apiVersion: monitoring.cronguard.io/v1alpha1
kind: CronJobMonitor
metadata:
  name: nightly-settlement
spec:
  cronJobRef:
    name: nightly-settlement
  schedule: "0 2 * * *"
  timeZone: "Europe/Moscow"      # optional; falls back to CronJob.spec.timeZone, then UTC
  maxDurationSeconds: 1800       # SLO: finish within 30 minutes; a run that hangs alerts too
  maxConsecutiveFailures: 2      # alert after 2 failures in a row
  alertAfterMissedRuns: 2        # alert after 2 missed starts
  gracePeriodSeconds: 60
  historyLimit: 10
```

To watch a different CronJob, create a new monitor: one whose `cronJobRef` is edited keeps the run history of the old CronJob.

## Walkthrough

[![asciicast](docs/cast/install.gif)](docs/cast/install.cast)

## Metrics

The per-CronJob gauge family is labelled `{namespace, name, cronjob}` (`name` is the CronJobMonitor; `cronjob` is the referenced CronJob):

| Metric | Type | Meaning |
|---|---|---|
| `cronguard_last_success_timestamp_seconds` | gauge | Unix time of last successful Job; 0 if never |
| `cronguard_last_failure_timestamp_seconds` | gauge | Unix time of last failed Job; 0 if never |
| `cronguard_last_schedule_timestamp_seconds` | gauge | Unix time of last Job start (success or failure); 0 if never |
| `cronguard_running_jobs` | gauge | Running Jobs in `status.recentExecutions`, which holds at most 100 runs |
| `cronguard_next_expected_timestamp_seconds` | gauge | Unix time of next expected run; absent while `Reconciled` is False |
| `cronguard_consecutive_failures` | gauge | Consecutive failed runs |
| `cronguard_missed_runs` | gauge | Consecutive missed runs |
| `cronguard_schedule_drift_seconds` | gauge | Drift of most recent run |
| `cronguard_last_duration_seconds` | gauge | Duration of the last finished run, succeeded or failed |
| `cronguard_condition` | gauge | `1`/`0`/`-1` per condition type/reason (extra labels `type`, `reason`) |

Counters and operator self-metrics (different label sets):

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `cronguard_missed_runs_total` | counter | `namespace, name` | Cumulative missed runs observed; drives the burn-rate alerts |
| `cronguard_reconcile_total` | counter | `namespace, name, result` | Reconcile invocations per outcome (`success`/`error`/`requeue`); `requeue` is a status conflict |
| `cronguard_reconcile_duration_seconds` | histogram | none | Reconcile latency |
| `cronguard_build_info` | gauge | `version, commit, build_date` | Always `1`; carries build metadata (also the operator-up signal) |

The chart ships nine alerts (they need the prometheus-operator CRDs). Turn them on with `--set prometheusRule.enabled=true --set serviceMonitor.enabled=true`. Next to kube-prometheus-stack they can also [replace `KubeJobFailed`](charts/cronguard/README.md#instead-of-kubejobfailed), which keeps firing for a failed Job after later runs have succeeded.

## Dashboards

A pre-built Grafana dashboard ships under [`config/grafana/`](config/grafana/) — six panels covering the core CronGuard metrics. See [the dashboards README](config/grafana/README.md) for import instructions.

## Architecture

```
  User applies CronJobMonitor YAML
           │
           ▼
    apiserver ──► Reconciler ──► computes SLO ──► patches .status
           ▲                            │
           └── CronJob and Job events ──┘

    /metrics scrape ──► Collector reads cache ──► emits cronguard_*
```

## Roadmap

- Monitors created automatically for CronJobs that have none, and API `v1beta1` — when users ask for them.

## Development

```bash
# Run unit + envtest
make test

# Run the manager against your current kube-context
make run

# Build a local Docker image
make docker-build IMG=cronguard:dev
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## Security

See [SECURITY.md](SECURITY.md).

## License

Apache 2.0 — see [LICENSE](LICENSE).
