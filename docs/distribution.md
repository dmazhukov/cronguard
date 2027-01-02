# Distribution

To install with Helm, and for every chart value, see [the chart's README](../charts/cronguard/README.md). This page covers the raw manifests, the operator's flags and events, and how to verify what a release publishes.

## Raw manifests

Each release attaches an `install.yaml` and the CRD as standalone files:

```bash
kubectl apply -f https://github.com/dmazhukov/cronguard/releases/latest/download/install.yaml
```

This is the lowest-dependency path — no Helm, no extra tooling. Suitable for clusters where Helm is not available or release operations are tightly controlled.

`install.yaml` carries the CRD, RBAC, the operator and its metrics Service, and nothing that needs the prometheus-operator CRDs: **no alerts and no scrape config**, so on this path CronGuard reports SLO state but nothing pages on it. When your cluster has those CRDs, add them from a checkout of the repository, next to `install.yaml`:

```bash
kustomize build config/observability | kubectl apply -f -
```

The overlay holds only the `PrometheusRule` of `config/prometheus/` and a `ServiceMonitor` for the metrics Service, in `cronguard-system`; it does not touch the operator. Prometheus loads each only when its `ruleSelector` and `serviceMonitorSelector` match, and kube-prometheus-stack selects on its `release` label by default — uncomment the `labels` block in `config/observability/kustomization.yaml` to set it on both. `/metrics` is plain HTTP without authentication; `kustomize build config/network-policy | kubectl apply -f -` adds an ingress policy for it (from namespaces labelled `metrics: enabled`), and the Helm chart has the same as `networkPolicy`.

## Operator flags

The Helm chart sets these from values; with the raw manifests, edit the `args` of the `manager` container.

| Flag | Default | Chart value | What it does |
|---|---|---|---|
| `--metrics-bind-address` | `:8080` | `metrics.port` | Where `/metrics` listens, plain HTTP unless `--metrics-secure`. |
| `--metrics-secure` | `false` | `metrics.secure` | Serve `/metrics` over TLS with a self-signed certificate generated at startup. It stops passive capture of the scrape and authenticates neither side, since the scraper cannot verify a self-signed certificate: who may scrape is up to a NetworkPolicy. Scrape with `https` and certificate verification off; `config/observability/servicemonitor.yaml` has the lines to uncomment. |
| `--health-probe-bind-address` | `:8081` | `healthProbe.port` | Where `/healthz` and `/readyz` listen. |
| `--leader-elect` | `true` | `leaderElection.enabled` | Leader election; required for more than one replica. |
| `--namespace` | empty | `namespace` | Watch one namespace instead of the whole cluster. |
| `--max-concurrent-reconciles` | `1` | `maxConcurrentReconciles` | Monitors reconciled in parallel. |

The `--zap-*` logging flags from controller-runtime are also accepted, for example `--zap-log-level=2` through the chart's `extraArgs`.

## Events

The operator emits Kubernetes events on the `CronJobMonitor`, only on transitions, so a monitor stuck in one state does not repeat them.

| Type | Reason | When |
|---|---|---|
| Warning | `CronJobNotFound`, `CronJobSuspended`, `InvalidSchedule`, `InvalidTimeZone`, `UnsatisfiableSchedule` | Measuring stopped; the same reason is on the `Reconciled` condition. |
| Warning | `ScheduleMismatch` | The monitor's `spec.schedule` differs from the CronJob's own; once, when it takes effect. |
| Warning | `ScheduleMissed`, `ConsecutiveFailures`, `NoRecentSuccess`, `StillRunning`, `DurationExceeded` | An SLO axis turned False. |
| Normal | `ReconcileSuccess` | Measuring resumed after one of the first-row reasons. |

```bash
kubectl get events -n <ns> --field-selector involvedObject.kind=CronJobMonitor
```

## Verifying artifacts

Every release publishes a GitHub build attestation (SLSA provenance, signed through Sigstore with the workflow's OIDC identity) for the container image and for the raw manifests, and an SBOM attached to the image. Below, `<version>` is the release number without the leading `v`.

```bash
# Container image: provenance must name this repository's release workflow
gh attestation verify oci://ghcr.io/dmazhukov/cronguard:<version> --owner dmazhukov

# Raw manifests: download, then check the attestation
gh release download v<version> --repo dmazhukov/cronguard --pattern install.yaml
gh attestation verify install.yaml --owner dmazhukov

# SBOM of the image, one per platform
docker buildx imagetools inspect ghcr.io/dmazhukov/cronguard:<version> --format '{{json .SBOM}}'
```

The image and the Helm OCI chart also carry cosign keyless signatures:

```bash
cosign verify \
  --certificate-identity-regexp '^https://github.com/dmazhukov/cronguard/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/dmazhukov/cronguard:<version>

cosign verify \
  --certificate-identity-regexp '^https://github.com/dmazhukov/cronguard/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/dmazhukov/charts/cronguard:<version>
```

The signatures are stored as OCI referrers in the Sigstore bundle format. cosign v3 finds them as shown; cosign 2.x needs `--new-bundle-format` (checked with 2.6.1) and without it reports `no signatures found`.

The chart also carries a Helm provenance file (`.prov`), signed with the project's PGP key: [`docs/chart-signing-key.asc`](chart-signing-key.asc), fingerprint `D8D2 3047 F2F6 6F57 F4E7 0514 006E 9901 74AB 7D61`, also served as `https://dmazhukov.github.io/cronguard/pgp_keys.asc`. `helm pull --verify` and `helm install --verify` check it against a keyring you pass, from the OCI registry and from the GitHub Pages repository alike. This is also what Artifact Hub reads to show the chart as signed.

```bash
curl -fsSL https://raw.githubusercontent.com/dmazhukov/cronguard/main/docs/chart-signing-key.asc | gpg --dearmor > cronguard-keyring.gpg
helm pull oci://ghcr.io/dmazhukov/charts/cronguard --version <version> --verify --keyring cronguard-keyring.gpg
```
