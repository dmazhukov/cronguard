# Changelog

All notable changes to this project will be documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.6.1] - 2027-01-02

The operator is the same as in 0.6.0.

### Added

- The chart has an icon.

### Fixed

- Artifact Hub lists the changes of the chart again; its list ended at 0.4.5.

## [0.6.0] - 2027-01-02

### Action needed

- **Alert rules that you do not take from the chart:** apply `config/observability` again, or copy `CronGuardStillRunning`, `CronGuardNoRecentSuccess`, `CronGuardDurationExceeded` and `CronGuardNotReady` from `config/prometheus/rules.yaml`. Until then `CronGuardNotReady` pages for the two new reasons as `critical`.

### Added

- **A run that hangs is reported while it hangs.** Once a Job has run longer than `maxDurationSeconds`, `DurationHealthy` turns False with the reason `StillRunning` and the new alert `CronGuardStillRunning` fires (`warning`). Until now only finished runs were judged: with `concurrencyPolicy: Allow` a hung Job never showed, with `Forbid` only as missed runs.
- **A success that stays away is reported.** The new condition `SuccessHealthy` and alert `CronGuardNoRecentSuccess` (`warning`) catch runs that are neither missed nor failed, such as hung runs without a `maxDurationSeconds` and runs that `concurrencyPolicy: Replace` ends early. The limit is `alertAfterMissedRuns` times `maxConsecutiveFailures` slots of the schedule, 4 by default, so there is nothing to set up. Next to `CronGuardScheduleMissed` or `CronGuardConsecutiveFailures` the alert stays silent.
- The message of `ScheduleHealthy` names the Job that holds back the next runs under `concurrencyPolicy: Forbid`, and that of `ExecutionHealthy` the reason of the last failure, such as `DeadlineExceeded`.
- `config/prometheus/kube-job-failed.yaml` replaces `KubeJobFailed` of kube-prometheus-stack, which fires for a failed Job until it is deleted, and leaves monitored CronJobs to CronGuard.

### Changed

- `Ready` is False while a run is over its budget or a success is overdue.
- `CronGuardDurationExceeded` has no `reason` label any more and also covers a run that is over its budget and still running.

### Fixed

- A success or failure stamped by a clock that runs ahead no longer stays the last one until that time comes, and a clock up to a minute ahead is trusted: a run stamped a second ahead used to be left out until the next look at the monitor.

## [0.5.0] - 2027-01-01

### Action needed

- **Alertmanager:** CronGuard's monitor alerts now carry only `cluster`, `namespace`, `exported_namespace`, `name`, and where they apply `cronjob`, `type` and `reason`. Routes, inhibitions and silences that match on `pod`, `instance`, `job` or another scrape label must match on `alertname`, `namespace` and `name` instead. Alerts that are firing during the upgrade resolve once and fire again.
- **Your own RBAC:** events go through the `events.k8s.io` API group. Grant `create` and `patch` on `events` there, or they are lost.
- **Single-namespace installs:** with `namespace` set, the chart grants access in that namespace only, no longer in the whole cluster. The namespace must exist before the upgrade, and after you delete and recreate it run `helm upgrade` again.
- **Raw manifests:** the alert changes arrive when you apply `config/observability` again. `kubectl apply` does not delete what `install.yaml` no longer contains, and until you do, the operator can still patch pods in its namespace. After the upgrade run `kubectl -n cronguard-system delete rolebinding/cronguard-manager-self-rolebinding role/cronguard-manager-self-role clusterrole/cronguard-metrics-reader`; `/metrics` never checked the last one.
- **Scrape interval:** keep it under 3 minutes. With a longer one `CronGuardScheduleMissed`, `CronGuardConsecutiveFailures` and `CronGuardNotReady` stop firing.
- **Your own scrape config:** only the leader exports CronGuard's metrics now, and pods no longer carry the label `cronguard.io/role`. Remove a filter on it, or Prometheus finds no target. With several replicas scrape every pod, not the Service address, which can answer from a standby.
- **Your own queries:** `cronguard_reconcile_duration_seconds` has no `namespace` and `name` labels any more; they made up half of all series.

### Changed

- **`CronGuardNotReady` pages only when a monitor cannot judge its CronJob:** `CronJobNotFound`, `InvalidSchedule`, `UnsatisfiableSchedule`, `InvalidTimeZone`. It used to repeat every missed run, failure streak and slow run at `critical`, and to page for a suspended CronJob; raise `prometheusRule.thresholds.<alert>.severity` to escalate those.
- **A missed run counts as soon as its grace period ends, not one schedule period later.** With a non-zero `gracePeriodSeconds` (default 60) `CronGuardScheduleMissed` fires that much earlier.
- **Missed runs are counted from the moment a CronJob is resumed, recreated, or gets another schedule or time zone.** Slots of a pause, or slots the new schedule would have had before the change, used to count as missed at once; `missedRuns` can drop on upgrade for that reason (limits: [ADR 0001](docs/adr/0001-cronjob-status-as-missed-run-floor.md)).
- A suspend, a resume and a schedule edit show in the status at once. Monitors that cannot judge their CronJob are no longer polled every 30 seconds.
- The condition alerts survive the replacement of the operator pod, and resolve about 3 minutes after the monitor recovers. After a restart the burn-rate alerts see the first new miss, but not the backlog counted at start.
- The operator's RBAC covers only the calls it makes: it can no longer change a monitor's spec or patch pods.
- Releases no longer carry `checksums.txt`; `gh attestation verify` checks the same files.

### Fixed

- **The operator needs a third of the memory.** With 5,000 Jobs of 16 KB the peak fell from 330 to under 100 MiB; the chart's limit is 256Mi, and `install.yaml` now has the same.
- **Time zone rules are tzdata 2026f, 0.4.5 has 2026c.** Since 2026-11-01 a daily schedule in `America/Winnipeg`, `America/Inuvik` or `America/Havana` is off by an hour there, and reports a missed run every day if kube-controller-manager has the new rules.
- Runs are recorded while a CronJob is suspended or its schedule cannot be judged; they used to stay `Running`, and their outcome was lost. Failures and slow runs of an `@every` CronJob therefore alert now.
- A failure streak as long as `historyLimit` no longer disappears each time the next run starts; with Jobs that run most of the period `CronGuardConsecutiveFailures` never fired.
- **With `concurrencyPolicy: Allow`, a run that quicker ones overtook is judged when it ends.** It was compared by its start, so a slow or failed run that ended after a later-started one was overlooked.
- A schedule at 03:45 in `Pacific/Chatham` no longer reports 100,000 missed runs on the day daylight saving ends.
- **With several replicas, metrics come back after a leader change.** Prometheus did not notice that the new leader's label had changed, dropped it as a standby, and `CronGuardOperatorDown` fired for a healthy operator.
- A run recorded while the clock was ahead no longer hides missed runs until that time comes.
- `podDisruptionBudget.maxUnavailable` takes effect.
- `helm upgrade --reuse-values` works with the alerts turned on for a release first installed from chart 0.2.x.
- The install notes' example reaches `Ready`, and the docs install the latest release instead of the one before it.
- Docs: releases in one operator namespace share a leader-election Lease, so run one release per namespace.

### Security

- Go 1.27.5 and `golang.org/x/net` 0.64.0 fix what govulncheck reports for 0.4.5, including GO-2026-7051 and GO-2026-7052; the base image brings `ca-certificates` with DSA-6572-1.
- The published image is scanned every week, so a fix that needs a release opens an issue.

## [0.4.5] - 2026-10-17

### Fixed

- **`@every` is rejected however it is spaced.** The check looked for `@every` after a zone prefix and single spaces, while the cron parser trims any whitespace: a monitor with `spec.schedule: "CRON_TZ=UTC <tab>@every 1m"`, which CEL admits, parsed as an interval and showed green with a drift of zero. The rejection now looks at what the parser built.
- **A monitor whose `spec.schedule` has a `TZ=`/`CRON_TZ=` prefix not followed by a space (`TZ=UTC`, `CRON_TZ=`, an expression separated by tabs) reports `InvalidSchedule` instead of never reporting.** The cron parser panics on such a string; the apiserver recovers from that for `CronJob.spec.schedule`, but the CEL rule on a monitor's `spec.schedule` accepts any `TZ=`/`CRON_TZ=` prefix, so the expression reached the reconciler. controller-runtime caught the panic and retried with backoff forever, and the monitor kept whatever status it had before.

## [0.4.4] - 2026-10-17

### Security

- **Go 1.27.2 and `golang.org/x/net` 0.60.0.** The 0.4.3 image carries 18 findings: four HIGH — HTTP/2 denial of service through excessive SETTINGS frames (CVE-2026-78669, in the standard library and in x/net), net/http Range headers (CVE-2026-78667), crypto/tls ECH extension references (CVE-2026-97031) — plus twelve MEDIUM, one LOW and one unknown in the same two modules. govulncheck finds all five x/net ones reachable from the operator, through the client it uses to talk to the API server. With `metrics.secure` the `/metrics` listener speaks HTTP/2 as well, so the HTTP/2 ones also apply to anyone who can reach it. The rebuilt image scans clean at every severity.
- CI was red on `main` since the scheduled run of 2026-10-12: setup-go moved to Go 1.27.2, whose export data golangci-lint v2.13.2 cannot read, and govulncheck and the image scan failed on the findings above. golangci-lint v2.15.0 reads it.
- Dependencies: Kubernetes libraries 0.37.1, controller-runtime 0.25.2, client_golang 1.25.0, ginkgo 2.33.0, gomega 1.44.0; actions codeql 4.38.1, sbom-action 0.24.3, kind-action 1.15.1.

## [0.4.3] - 2026-09-19

### Added

- **`--metrics-secure` (chart value `metrics.secure`, default off): `/metrics` over TLS.** The certificate is self-signed and generated in memory at startup, so nothing is mounted and the read-only root filesystem stays as it is; the chart's `ServiceMonitor` switches to `https` without certificate verification. It encrypts the scrape and authenticates neither side: the operator does not check the scraper (controller-runtime's filter for that pulls in `k8s.io/apiserver` and would grow the binary from 44 to 72 MB), and the scraper cannot check a self-signed certificate. It stops passive capture, not an attacker on the path; who may scrape is still up to `networkPolicy`.
- **`config/observability/`**: a kustomize overlay with the `PrometheusRule` and a `ServiceMonitor` for the metrics Service, applied next to `install.yaml` on clusters with the prometheus-operator CRDs. The release's `install.yaml` carries neither, which `docs/distribution.md` now says outright. `config/network-policy/` now builds into `cronguard-system` instead of the scaffold's `system` placeholder. CI builds the kustomize output and renders the chart against the prometheus-operator schemas, pinned to one commit of the CRD catalog; before, kubeconform skipped every custom resource, so a typo in the chart's ServiceMonitor or PrometheusRule would have shipped.

### Fixed

- **CronGuard series scraped through the chart's ServiceMonitor carry the monitor's `namespace` again.** prometheus-operator adds a `namespace` target label — the namespace of the operator's pod — and with the default `honorLabels: false` it won the clash: every series arrived with `namespace="cronguard-system"` and the monitor's own namespace in `exported_namespace`. The alerts carried the operator's namespace, the dashboard summed monitors of the same name from different namespaces into one line, and its namespace filter offered only the operator's. The ServiceMonitor now copies `exported_namespace` back to `namespace` and leaves `exported_namespace` in place, so a Prometheus that enforces its own namespace label (`enforcedNamespaceLabel`) still keeps the monitor's; `cronguard_build_info`, which has no namespace of its own, keeps the operator's, so `CronGuardOperatorDown` is unchanged. This is a template change and reaches `helm upgrade --reuse-values` too. Checked against Prometheus 3.5. **Expect alerts to route by the monitor's namespace**: Alertmanager routes, inhibitions and silences keyed on `namespace="cronguard-system"` stop matching, and for up to six hours after the upgrade the burn-rate alerts can fire under both label sets while the old series age out of their windows. Rules or dashboards of your own that read `exported_namespace` keep working and can read `namespace` instead.

## [0.4.2] - 2026-09-19

### Added

- **Chart value `networkPolicy`**: an opt-in, ingress-only `NetworkPolicy` for the operator pod that admits `/metrics` scrapes only from the peers in `networkPolicy.metricsFrom` and leaves the health port open for kubelet probes. `/metrics` is plain HTTP without authentication; until now only the kustomize path had a policy (`config/network-policy/`). The chart refuses to render with the policy enabled and no peers listed, since such a rule would admit every source.
- **The Helm chart carries a PGP provenance file (`.prov`)** in the gh-pages repository and in the OCI chart, so `helm install --verify` and `helm pull --verify` check it, and Artifact Hub shows the chart as signed. Artifact Hub reads cosign signatures only for listings registered from an OCI registry, and CronGuard's listing comes from gh-pages, where Artifact Hub looks for a `.prov` file. The public key is `docs/chart-signing-key.asc`, fingerprint `D8D2 3047 F2F6 6F57 F4E7 0514 006E 9901 74AB 7D61`. The cosign signature on the OCI chart stays.

### Changed

- **CI renders every chart change the way `helm upgrade --reuse-values` would, from every release that shipped a chart**: the new templates against each tag's `values.yaml` in place of the chart's own. That is what Helm does, and it keeps those old defaults in the new release, so a user who only upgrades this way carries the defaults of the version they first installed. The earlier check compared with the last tag only and unset just the new leaf keys, so it missed a template reading a map the old values do not have at all.

### Fixed

- **A failed run has an end time and a duration.** Kubernetes sets `status.completionTime` only when a Job succeeds, so a failed run was recorded with no end: `lastFailureTime` and `cronguard_last_failure_timestamp_seconds` showed when the failed run started, and `DurationHealthy` skipped the run and judged the last run with a duration instead. A Job stopped by `activeDeadlineSeconds` for running too long therefore never tripped `DurationExceeded` if an earlier run had been quick. The end is now the `lastTransitionTime` of the condition that failed the Job (`FailureTarget`, or `Failed` without one), and `cronguard_last_duration_seconds` covers failed runs too. A failed run counts only against the budget: one that ran to `maxDurationSeconds` or past it sets `DurationExceeded`, while a quick failure leaves the verdict to the last run that succeeded, since it says nothing about how long the Job takes to finish. **Expect `DurationExceeded` on monitors whose last run failed after running out of budget.**
- **`helm upgrade --reuse-values` from chart 0.2.0–0.2.6 no longer fails to render.** Those releases had no `serviceAccount` (before 0.2.3) or `podDisruptionBudget` (before 0.2.7) block, and the templates read fields of the missing map. A missing `serviceAccount` block now means the account is created, as those releases always did.
- **Docs: verifying the cosign signatures of 0.4.1.** The signatures are OCI referrers in the Sigstore bundle format: cosign v3 finds them, cosign 2.x reports `no signatures found` unless given `--new-bundle-format`. `docs/distribution.md` named v0.5.0 as the first signed release; it is v0.4.1.

## [0.4.1] - 2026-09-19

### Fixed

- **A Job seen while running and then failing is now counted as a failure.** Kubernetes sets `status.completionTime` only when a Job succeeds, and history replaced a Running record only when an end time appeared or the start moved later, so a Job the operator observed Running and that then failed stayed Running in `status.recentExecutions` until it was garbage-collected. The operator reconciles on Job events, so it sees nearly every Job start: `cronguard_consecutive_failures` stayed at 0, `ExecutionHealthy` never went False, `cronguard_last_failure_timestamp_seconds` never moved, and `CronGuardConsecutiveFailures` could not fire for those failures, while `cronguard_running_jobs` counted the failed Job as running. The phase now decides first: a terminal view of a Job always replaces a Running one and never the reverse. Only failures of Jobs first seen already finished were counted before, which is also why the envtest suite, whose failed Jobs all exist before their monitor, never caught it. **Expect `CronGuardConsecutiveFailures` to start firing** on CronJobs that have been failing unnoticed. The phase is now read from the Job's conditions only (`Complete`/`SuccessCriteriaMet` succeeded, `Failed`/`FailureTarget` failed, anything else running): the counters pass through states that look terminal and are not — `{active: 0, failed: 1}` between an attempt and its retry, `{succeeded: 1, active: 2}` after the first of three completions — and a terminal record is now permanent, so reading them would have latched a failure that a retry then recovers. A Job with retries left is reported running until the Job controller decides.
- **`UnsatisfiableSchedule` now means "never runs again", not "no run within five years".** The check read a zero from a single `Next`, which the cron library also returns whenever the next slot lies beyond its five-year search window. `0 0 29 2 *` has no slot between 2096-02-29 and 2104-02-29, so from March 2096 it would have been reported unsatisfiable and paged for 34 months. The check now searches past that window up to the proven widest gap of the grammar.
- **`cronguard_next_expected_timestamp_seconds` is absent while the operator is not measuring** — schedule with no upcoming slot, CronJob missing or suspended, schedule or time zone that no longer loads. Before, the unsatisfiable case published 0, which reads as a run expected on 1970-01-01, and the other cases kept publishing the next run computed before the CronJob changed.
- **Upgrading the chart with `helm upgrade --reuse-values` from a release without `maxConcurrentReconciles` no longer renders an empty flag** (the template defaults it to 1). CI now renders every chart change with the previous tag's values and new keys unset, and fails on an empty flag value. The operator-down runbook uses `--reset-then-reuse-values`.
- **A reach bound near New Year for schedules in `time.Local`** could skip a real slot in `NextSlot`; not reachable from the operator, which always asks from its own zone.

### Added

- **`--max-concurrent-reconciles` (chart value `maxConcurrentReconciles`, default 1).** The worker count was fixed at controller-runtime's default of one, so a single slow monitor delayed every other. Values below 1 are rejected at startup and by the chart schema.
- **The kind e2e now checks behaviour, not only startup.** It scrapes `/metrics` from inside the cluster through the metrics Service by DNS name (the old port-forward to the Deployment bypassed the Service and its renamed port), requires all 14 metric families, and drives five scenarios on a real control plane: `@every` on a CronJob reports `InvalidSchedule`, February 30 reports `UnsatisfiableSchedule` and has no `cronguard_next_expected_timestamp_seconds` series, a named time zone resolves inside the distroless image, a Job seen running and then failing flips `ExecutionHealthy` to `ConsecutiveFailures`, and a monitor expecting more runs than the CronJob makes reports `ScheduleMissed`.
- **Regression table for schedules at the edge of the parser**: step wider than its field (`*/120 4-22 * * *`, the expression that crashed kube-state-metrics in kubernetes/kube-state-metrics#2978), inline `TZ=`, `?`, `@every` with and without a zone prefix, out-of-range fields, six fields, Quartz `L`, February 30, April 31. Each ends in a definite `Reconciled` reason and none panics.
- **OpenSSF Scorecard** runs weekly and on every push to `main`, publishes to scorecard.dev and code scanning; badge in the README next to the new Go Reference badge.
- **Release assets now include the image SBOM (`cronguard-<ver>.spdx.json`) and the Sigstore bundle for the manifests (`cronguard-<ver>-manifests.sigstore.json`)**, so verification works from the release page alone: `gh attestation verify install.yaml --bundle cronguard-<ver>-manifests.sigstore.json --owner dmazhukov`.
- Issue chooser points security reports at the private advisory form and alert bugs at the runbooks; release notes are grouped by label via `.github/release.yml`.

### Security

- **Dependencies:** `gitleaks/gitleaks-action` v2.3.9 → v3.0.0, which only moves the action from Node 20 to Node 24 (GitHub dropped Node 20 from hosted runners on 2026-09-16 per the action's release notes; this repository already forced Node 24 through `FORCE_JAVASCRIPT_ACTIONS_TO_NODE24`, so v3 removes the reliance on that override). `github/codeql-action` 4.38.0 at all four call sites at once, now kept together by a Dependabot group — split into separate PRs the pins disagreed and analysis failed in each. Refreshed base-image digests for `golang:1.27.1` and `static-debian13:nonroot`; ginkgo 2.32.1, gomega 1.43.0.
- `golang.org/x/mod` 0.37.0 → 0.40.0 (GO-2026-6179, GO-2026-6180 in `sumdb`; indirect, not reachable from operator code, flagged by Scorecard's OSV check). `codeql.yml` grants `security-events: write` to its one job instead of the whole workflow.
- **Image and Helm OCI chart are signed with cosign (keyless, Sigstore public instance)** in addition to the GitHub build attestation. Verify with `cosign verify --certificate-identity-regexp '^https://github.com/dmazhukov/cronguard/.github/workflows/release.yml@refs/tags/v' --certificate-oidc-issuer https://token.actions.githubusercontent.com ghcr.io/dmazhukov/cronguard:<tag>` (same for `ghcr.io/dmazhukov/charts/cronguard:<ver>`). The workflow verifies its own signature before the job succeeds.
- `actions/attest-build-provenance` v3 → v4.

### Changed

- **Chart: `CronGuardOperatorDown` matches on the release namespace only when `serviceMonitor.enabled` is set.** `cronguard_build_info` carries no namespace label of its own; it gets one from the scrape. The chart's ServiceMonitor adds it, as do the usual pod and endpoint scrape jobs, but a scrape config that does not left the old matcher with nothing to match, and the alert fired forever. Without the ServiceMonitor the alert now watches for any `cronguard_build_info`, so with two installations scraped by one Prometheus it stays quiet while either is up; keep the ServiceMonitor on in that setup.
- **Chart: `crds.install` is documented as ignored**, which it always was — no template reads it. Use `helm install --skip-crds`. The key stays in the schema so existing values files still validate. The schema now also covers `serviceMonitor.namespace`, `labels` and `honorLabels`, which the templates already used.
- **Docs: operator flags and the event vocabulary** are listed in `docs/distribution.md`.
- **Docs: `helm upgrade` does not update the CRD under Helm 4 either.** Checked with Helm 4.2.3 on kind: an upgrade whose chart changed the CRD schema left the cluster's CRD untouched, with and without `--server-side`, and `helm uninstall` kept it. The CRD upgrade step stays `kubectl apply`, and the operator still must not write a status value an older CRD rejects.
- **Toolchain brought current.** Kubernetes e2e runs on kind v0.33.0 with `kindest/node:v1.37.0` pinned by digest (1.33 reached end of life on 2026-06-28 and kind no longer builds it; the local script defaulted to 1.31). CI and release build with Go 1.27 to match the Docker builder. Helm 4.2.4 in chart-lint, e2e and the chart publish job (Helm 3 takes only security fixes until 2027-02-10). controller-gen v0.22.0 (the CRD changes only in its version annotation), golangci-lint v2.13.2, kubeconform v0.8.0, govulncheck pinned to v1.7.0 instead of `@latest`.
- **Every third-party action in every workflow is pinned to a commit SHA**, not only in `release.yml`; the version stays as a trailing comment and Dependabot moves the pins.
- **Base images are pinned by digest** — `golang:1.27.1` and `gcr.io/distroless/static-debian13:nonroot`. The unsuffixed distroless tag silently moved to Debian 13 in May 2026 and the Debian 12 variants reach end of life this month; Dependabot can bump an existing digest but never adds the first one.

## [0.4.0] - 2026-09-06

### Fixed

- **`Prev()` no longer hangs the reconcile worker on an impossible schedule (M6).** `"0 0 30 2 *"` and `"0 0 31 4 *"` parse cleanly, pass the CRD's CEL shape check, and can arrive through `CronJob.spec.schedule` — which the monitor's CEL never inspects. `Prev` walked backwards using robfig's `Next` without ever checking for its zero return, and the zero time compares as "before the query", so the inner walk never terminated. With `MaxConcurrentReconciles` at its default of 1, one such object wedged the only reconcile worker permanently. `MissedRunsSince` had the same blind spot and ran to its safety rail, reporting 100001 missed runs. The rail itself stays: a dense schedule whose floor sits more than about seventy days back still caps at 100001 instead of counting exactly.
- **A schedule that matches no calendar date is reported as broken, not as healthy. This will page you.** Once `Prev` stopped hanging on `"0 0 30 2 *"`, such a schedule produced `missedRuns: 0`, drift 0 and `ScheduleHealthy=True` — a green row for a job that will never run. The reconciler now sets `Reconciled=False` with the new reason `UnsatisfiableSchedule`, clears `nextExpectedTime` and emits a Warning event. `Reconciled=False` makes `Ready=False`, which is `CronGuardNotReady` at severity `critical` after 10 minutes — the same chain as `@every` below. Remedy: fix the CronJob's schedule or drop the monitor.
- **`Prev()` now resolves gaps wider than a year (M6).** The old implementation stepped back one day at a time for at most 366 iterations, so a `29 February` schedule silently reported "no previous run" and drift was never computed. The lookback is now nine years, derived from the widest gap this grammar admits (eight years, across a century non-leap boundary), and the search is a bisection with bounded, uniform cost — about thirty `Next` calls instead of 1441 for a per-minute schedule on every reconcile.
- **Drift is cleared instead of frozen when it cannot be computed (M6).** When no expected slot resolved, the reconciler left the last real value in status and the collector republished it on every scrape, so a stale value ranked in the runbook's `topk` query indefinitely.
- **`@every` schedules are rejected wherever they come from. Breaking.** A CEL rule already rejected them on `CronJobMonitor.spec.schedule`, but the reconciler falls back to `CronJob.spec.schedule`, which Kubernetes accepts. `@every` is an interval with no wall-clock grid, so drift is always ~0 and missed runs are uncountable; such a monitor now reports `InvalidSchedule` instead of publishing meaningless numbers. **This will page you:** `InvalidSchedule` sets `Reconciled=False`, which makes `Ready=False`, which is `CronGuardNotReady` at severity `critical` after 10 minutes. v0.3.3 already marked the narrower version of this change breaking; this one widens it from `CronJobMonitor.spec.schedule` (CEL-rejected at admission, so no existing object can hold one) to `CronJob.spec.schedule`, which Kubernetes accepts and existing CronJobs do hold. Remedy: convert the CronJob to a cron expression (`@every 30m` → `*/30 * * * *`) or a fixed descriptor, or drop the monitor.
- **`cronguard_running_jobs` no longer counts jobs that no longer exist (M4).** A Job observed `Running` and then garbage-collected before its terminal transition was seen stayed `Running` in status forever, because the history merge is a union keyed by Job name with no removal path. On a sparse, suspended or stopped CronJob nothing newer ever arrived to evict it, so the count stayed wrong permanently — in exactly the state an operator is watching for. History is now reconciled against the live Job list, including on the suspend path.
- **The burn counter no longer double-counts across a failed status write (F9).** The in-memory baseline advanced and the counter incremented before the status patch. Since v0.3.3 the persisted `status.missedRuns` is what a fresh leader seeds from, so a process that died with an unpersisted advance let its successor re-emit a delta it had already emitted — six increments for three real misses, measured. Both now happen only after the write lands. Within one process the baseline is a high-water mark: the paths that persist `status.missedRuns: 0` as a "not measuring" marker (CronJob missing, invalid schedule or timezone, unsatisfiable schedule) no longer pull it down, which would have re-emitted the whole streak on recovery — 18 increments for 5 real misses, measured. The baseline is also seeded from the persisted checkpoint the moment the object is read, so a process whose first sight of a monitor is such a path does not seed from the 0 it is about to write. The residual is a process that dies while already sitting on such a path: 0 is all that is persisted, and the successor re-emits the streak once on recovery.
- **Runs that happened during operator downtime are no longer charged as missed (M5).** `status.lastScheduleTime` only advances from Jobs this operator saw, and Kubernetes garbage-collects finished Jobs, so "no Job object" was a proxy for "the slot did not fire" that decays with time. After downtime longer than the Job TTL, every slot that ran perfectly was counted missed — 23 phantom misses and a `CronGuardMissedRunsBurnFast` page for a CronJob that ran 23 times. `CronJob.status.lastScheduleTime` now raises the floor; see [ADR 0001](docs/adr/0001-cronjob-status-as-missed-run-floor.md) for the reasoning and the one under-count this accepts. **Breaking for tuned thresholds: missed-run counts will drop on upgrade** for clusters using `ttlSecondsAfterFinished` or tight history limits, and a chronically-alerting monitor may go quiet. The witness is admitted only while the monitor tracks the CronJob's own slot grid: a monitor that sets `spec.timeZone` or overrides `spec.schedule` keeps the previous behaviour, phantom misses included.
- **`golang.org/x/text` bumped to v0.40.0 (GO-2026-5970).** The vulnerability was reachable and sat undetected for ten weeks because `govulncheck` only ran on push and pull request, and there had been no push. Resolving it carries the rest of the `golang.org/x/*` set forward with it — `net` 0.55.0→0.56.0, `mod` 0.35.0→0.37.0, `sync` 0.20.0→0.22.0, `sys` 0.45.0→0.46.0, `term` 0.43.0→0.44.0, `tools` 0.44.0→0.47.0 — all indirect.

### Added

- **Daylight-saving semantics are defined and tested (M7 / F15).** A slot skipped by spring-forward is not a missed run; a slot doubled by fall-back is two expected runs. `Next` and `Prev` are now proven to describe the same slot set, enforced across seven zones over a full year. The guarantee is claimed only for whole-hour DST steps — `Australia/Lord_Howe` has a 30-minute step where the underlying cron library walks past a real slot, and that divergence is documented and pinned rather than left to be discovered.
- **`docs/adr/`** — architecture decision records. ADR 0001 covers the missed-run floor.

### Changed

- **Kubernetes libraries to 0.37.0 and controller-runtime to 0.25.0.** These move together on purpose: controller-runtime composes with client-go interfaces, and bumping one ahead of the other produces code that does not build (the reason the two Dependabot groups were merged into one). envtest follows the go.mod version automatically, so the suite now runs against a 1.37 control plane.
- **CI runs weekly on a schedule**, so a vulnerability disclosed against an existing dependency surfaces without waiting for the next commit.
- **The kustomize metrics Service and manager flag moved from `https`/8443 to `metrics`/8080. Breaking for the raw-manifest path.** The port was named `https`, but the operator has never served TLS on it: `cmd/main.go` passes only `BindAddress` to the metrics server. The `cert_metrics_manager_patch.yaml` next to it added a `--metrics-cert-path` flag the binary does not have and would have crashed the manager, and `metrics_auth_role*` granted cluster-wide `create` on `tokenreviews`/`subjectaccessreviews` for an authentication filter that is not installed. The Service now names what it serves, the dead patch is deleted, and that RBAC stays out of the kustomization until secure serving is actually wired. A scrape config keyed on port name `https` or number 8443 must be updated, otherwise `CronGuardOperatorDown` fires on upgrade. The Helm chart already used `metrics`/8080 and is unchanged.
- **The chart's CRD copy is now gated.** `manifests-clean` only ever diffed `config/`, so a stale `charts/cronguard/crds/` shipped green and Helm users could get a schema that did not match the operator's types. `make sync-crd` regenerates it; `make verify-crd-sync` is the gate.

### Security

- **Release workflow actions are pinned to commit SHAs.** A tag is mutable, and these jobs run with `packages: write`, `contents: write` and an OIDC signing identity; a repointed tag would produce a signed, published artifact nobody reviewed. The version stays as a trailing comment and Dependabot updates the pins in place.
- **Release artifacts carry an SBOM, SLSA provenance and a GitHub build attestation, plus `checksums.txt` on the GitHub release**, and every job in `release.yml` declares the minimum permissions it needs. Verify with `gh attestation verify oci://ghcr.io/dmazhukov/cronguard:<tag> --owner dmazhukov`.
- **Secret protection is tracked, not machine-local.** The dotenvx private key and cloud token of the local load-test harness were kept out of history only by `.git/info/exclude`, which does not survive a re-clone. The rules now live in `.gitignore`, `detect-private-key` and `gitleaks` run in pre-commit (the gitleaks hook fails when the binary is missing instead of passing silently), and a `gitleaks` job scans every push and pull request in CI.

## [0.3.3] - 2026-06-16

### Fixed

- **Burn-rate counter no longer bursts on leader failover / restart (C2).** `cronguard_missed_runs_total` is incremented by the in-memory delta `missed - lastMissed[key]`, and `lastMissed` starts empty on every process start and leader-election handover. A new leader read the persisted `Status.MissedRuns` (e.g. 5) against a baseline of 0 and added the **entire backlog in one step**, tripping `CronGuardMissedRunsBurnFast` spuriously (and, across the counter reset + leader-only scrape swap, potentially masking a genuine burn for a scrape window). The reconciler now seeds `lastMissed[key]` from the persisted `Status.MissedRuns` the first time it sees a key, so the post-failover delta is 0 and only genuinely new misses observed by the current process increment the counter. Regression test added (failover baseline).
- **Per-monitor counter series no longer leak on CronJobMonitor deletion (M3).** The NotFound reconcile path cleaned the in-memory `lastMissed` entry but never removed the `cronguard_missed_runs_total`, `cronguard_reconcile_total`, or `cronguard_reconcile_duration_seconds` series, so churny namespaces (CI, preview envs) grew registry cardinality without bound until process restart. The deletion path now deletes those label series. As part of this, `cronguard_missed_runs_total` is now labelled `(namespace, name)` (the monitor's own identity) instead of `(namespace, name, cronjob)` — this lets the series be cleaned up after the CR is gone and matches the other reconcile counters. Burn-rate alerts aggregate `rate()` without the `cronjob` label, so they are unaffected.

### Changed

- **`@every` schedules are now rejected at admission (C1).** `spec.schedule` values starting with `@every` (e.g. `@every 30s`) previously passed CEL validation but produced meaningless results: robfig/cron parses them into a *relative* schedule with no wall-clock grid, so `Prev()` returns the query time itself (drift always ≈ 0) and missed-run counts are nonsensical. A new CEL rule rejects `@every` with an explanatory message. **Breaking** for any existing monitor using an `@every` schedule — switch to a 5-field cron expression or a fixed `@descriptor` (`@hourly`/`@daily`/`@weekly`/`@monthly`/`@yearly`). Proper relative-schedule support is deferred to a later release.

## [0.3.2] - 2026-05-31

### Fixed

- **`CronGuardOperatorDown` alert now actually fires** when the operator is scaled to 0 / unscheduled / has no endpoint. Previous expression `up{namespace=...,service=...-metrics} == 0` matched no series in those states — when the Service has no endpoints, Prometheus drops the `up{...}` series entirely rather than holding it at 0, so the `== 0` comparison evaluated against nothing and never produced a firing condition. Reproduced reliably during a multi-day soak: a 3-minute deliberate `kubectl scale --replicas=0` window produced zero alert firings under the previous expression. New expression `absent(cronguard_build_info{namespace=...}) == 1` (matching the standalone `config/prometheus/rules.yaml` form already in repo) handles both crashloop (series at 0) and target-absent (series gone) cases uniformly. Verified by replaying both expressions against a live Prometheus at the historical scale-to-0 window: new expr returns `value=1` across all 3 minutes (would enter pending immediately, fire after `for: 2m`); old expr returns 0 series for the entire window. Affects chart only; the standalone manifest was already correct.
- **Grafana dashboard corrections.** The "All CronJobMonitors" table panels now aggregate with `sum by (namespace, name, cronjob)` — fixes the duplicate rows caused by the merge transform joining on `__name__`. The "Last Success" panel filters `> 0` before the `* 1000` ms conversion — fixes the "56 years ago" rendering for never-run jobs. The Conditions panel is taller (`gridPos.h` 8 → 18) with a shorter legend, and the Reconcile-rate panel was repositioned. Found during the multi-day soak; affects `config/grafana/cronguard-dashboard.json` only.

### Security

- **Bumped `golang.org/x/net` 0.53.0 → 0.55.0** to resolve `GO-2026-5026`, which `govulncheck` flagged as reachable from operator code. Dependency-only change; no API or behavior change.

## [0.3.1] - 2026-05-06

Documentation fast-follow after v0.3.0. No code or chart logic changes; closes the docs-drift issues found in the v0.3.0 final review.

### Changed

- README Roadmap moved v0.3 from "(planned)" to "Shipped (v0.3.x)" listing the four features that landed.
- Runbook index (`docs/runbooks/README.md`) lists the new `burn-rate-missed-runs.md` runbook (added in v0.3.0 but missed from the index).
- Chart README values table documents the four `prometheusRule.thresholds.missedRunsBurnFast.*` and four `prometheusRule.thresholds.missedRunsBurnSlow.*` keys.
- Chart README and `docs/distribution.md` HA sections now mention the leader-only scrape behavior (ServiceMonitor `relabelings: keep regex: leader` when `replicaCount > 1`).
- Chart README "five default alerts" updated to "seven" — v0.3.0 added the two burn-rate alerts.

## [0.3.0] - 2026-04-30

Production hardening release. Closes the four gaps surfaced after v0.2.x reached production-grade quality and exited the post-review polish wave (v0.2.7).

### Added

- **CEL admission validation** on `CronJobMonitorSpec` via `+kubebuilder:validation:XValidation` markers. Apiserver-side rejects `spec.timeZone` typos (`est`, `usa/new_york`), shapes `spec.schedule` (must be 5-token whitespace-separated, `@descriptor`, or `CRON_TZ=`/`TZ=` prefix), and enforces cross-field invariants (`gracePeriodSeconds < 86400`, `alertAfterMissedRuns ≤ historyLimit`, `maxConsecutiveFailures ≤ historyLimit`). No webhook server, no cert-manager dependency.
- **Burn-rate SLO alerts** on `cronguard_missed_runs_total` (new counter; existing `cronguard_missed_runs` gauge stays). Two alerts following the SRE Workbook two-window pattern: `CronGuardMissedRunsBurnFast` (5m+1h, ~14× burn, warning) and `CronGuardMissedRunsBurnSlow` (1h+6h, ~2× burn, info). Chart values for thresholds; new runbook at `docs/runbooks/burn-rate-missed-runs.md`. ConsecutiveFailures burn-rate intentionally deferred to v0.4 — different ratio semantics.
- **HA metrics deduplication.** New `internal/leader` package + `cmd/main.go` integration that flips `cronguard.io/role` label on the local pod between `leader` and `standby` based on `mgr.Elected()`. Chart's `ServiceMonitor` adds a `relabelings: keep regex: leader` rule when `replicaCount > 1`. Result: with HA install, Prometheus scrapes only the active replica; previously both pods served `/metrics` with identical labels and every gauge was doubled.

### Fixed

- **Drift annotation re-stamping.** `internal/history.Merge` now carries `ExpectedStartTime` and `DriftSeconds` from a replaced record when the incoming record has them nil. Fixes the case where a Job transitioning Running → Succeeded/Failed lost its drift annotation in `RecentExecutions[]`. The aggregate `cronguard_schedule_drift_seconds` gauge was unaffected.
- **CEL `timeZone` regex relaxed** to accept all valid IANA shapes (single-segment names like `GMT`, `MST`, `Universal`; offsets like `Etc/GMT+3`, `Etc/GMT-7`). The original regex over-rejected these even though `time.LoadLocation` accepts them.
- **`cronguard_missed_runs_total` counter map thread-safety.** Added `sync.Mutex` around the `lastMissed` tracking map; previously safe only because `MaxConcurrentReconciles` defaults to 1, but now correct under any concurrency setting.

### CI

- New required RBAC marker: `pods/{get,patch}` on the operator's own namespace (chart: namespaced Role + RoleBinding; kustomize: `config/rbac/self_role.yaml` + `config/rbac/self_role_binding.yaml`). Used by the new HA Labeler in `cmd/main.go`. Limited to the operator's own namespace via Role+RoleBinding (chart) or namespaced Role (kustomize).

## [0.2.7] - 2026-05-05

Code-review follow-up. No user-facing breaks; mostly correctness fixes
in the reconciler's error paths plus polish across the chart, image,
and CI surfaces.

### Fixed (correctness)

- Reconciler early-return paths (CronJob not found / suspended / invalid
  schedule / invalid timezone) now reset `MissedRuns` and
  `ScheduleDriftSeconds` to 0 so the matching metrics no longer emit
  pre-error values (suspend exempted per Phase 1 spec §5.6 — the
  missed-run counter is intentionally frozen across suspend).
- `LastScheduleTime` / `LastSuccessTime` / `LastFailureTime` are now
  monotonically non-decreasing. Previously, when the only successful
  record rotated out of the bounded `RecentExecutions` ring buffer,
  `LastSuccessTime` dropped to nil and `cronguard_last_success_timestamp_seconds`
  reported 0 — confusing step-down that didn't match reality.
- Spec §5.6 missing warning event implemented: when `CronJobMonitor.spec.schedule`
  differs from `CronJob.spec.schedule`, the controller emits a `ScheduleMismatch`
  warning, gated on `observedGeneration` so it fires once per spec change
  rather than every reconcile.
- Spec §5.6 missing 30s requeue implemented: all four early-return paths
  now `RequeueAfter: 30s` rather than relying on RateLimited backoff.
- Per-reconcile event spam on stuck states fixed. Early-return event
  emission gated via transition detection (`shouldEmitReconciledEvent`);
  events fire only when prior state was nil or different reason. CRL
  with a CronJob that's been deleted no longer produces ~60 etcd writes
  per hour.

### Fixed (other)

- Standalone `config/prometheus/rules.yaml` `CronGuardOperatorDown` alert
  switched from `up{job=~"...controller-manager-metrics.*"} == 0` (which
  silently never-fired for non-default scrape configs) to
  `absent(cronguard_build_info) == 1`. Independent of the user's
  Prometheus job-naming.
- Removed `config/prometheus/monitor.yaml` and `monitor_tls_patch.yaml`
  scaffold ServiceMonitor — its `scheme: https` did not match the
  HTTP-only metrics server in `cmd/main.go`. Nothing referenced it.
- Runbook `docs/runbooks/not-ready.md` corrected: the `Reconciled=False`
  reason names listed (`cronJobNotFound`, `parseScheduleError`,
  `statusUpdateConflict`) didn't match the controller's actual reason
  constants (`CronJobNotFound`, `InvalidSchedule`, `InvalidTimeZone`,
  `CronJobSuspended`). Rewrote with correct values and added
  ResourceVersion-conflict triage in terms of metric rate, not a
  fictional reason.

### Added

- Reconciler structured logging via logr at three levels:
  - V(0): error paths
  - V(1): per-reconcile entry, early-return reasons (set
    `--zap-log-level=1` to enable)
  - V(2): schedule resolution detail, requeue choice, post-reconcile
    summary (set `--zap-log-level=2`)
- Helm chart: `extraArgs`, `extraEnv`, `topologySpreadConstraints`,
  opt-in `podDisruptionBudget` (refuses single-replica install with a
  templating-time `fail`).
- Chart `templates/NOTES.txt` enhanced with runbook pointer, CRD-upgrade
  `kubectl apply` URL, and replicaCount > 1 metric-doubling caveat.
- Image `org.opencontainers.image.*` labels (source, description,
  licenses, version, revision, created). `image.source` is what GHCR
  uses to link the image to the source repo; supply-chain tools
  consume the rest.
- CI `trivy` image-scan step (HIGH/CRITICAL severity, fixed CVEs only).
- CI `manifests-clean` job — fails the PR if `make manifests generate`
  produces a diff against checked-in CRD/RBAC/deepcopy outputs.
- CI `chart-lint` job — `helm lint` plus `kubeconform -strict` against
  default and full-opt-in chart renders. Phase 2 spec §6 acceptance
  criterion was previously not wired up.
- API `+listType=map +listMapKey=type` markers on `Conditions` and
  `+listType=atomic` on `RecentExecutions`. Server-side apply now
  merges per-condition rather than overwriting the whole list.

### Changed

- Helm chart selector labels hardcoded to `app.kubernetes.io/name: cronguard`
  (literal). Previously templated by `nameOverride` — a re-render with a
  different override would have produced an immutable-selector `helm upgrade`
  failure. Cosmetic label customization stays available via the broader
  `cronguard.labels` helper.
- Helm chart bumped to v0.2.7. AppVersion to 0.2.7.
- Quickstart pins in `README.md`, `charts/cronguard/README.md`, and
  `docs/distribution.md` bumped from `0.2.2` to `0.2.6`. The pins had
  been stuck at `0.2.2` despite four releases since. README Roadmap
  updated to mention shipped timezone-aware schedules (`spec.timeZone`)
  under v0.2.x.

### CI

- `release.yml` gained a `bump-docs` job that runs after `chart` publishes
  successfully and opens a PR via `peter-evans/create-pull-request@v8`
  with the version pins bumped to `${tag#v}` across README, chart README,
  and `docs/distribution.md`. Idempotent (no-op if pins are already
  current). Closes the v0.2.2 → v0.2.6 doc-drift class of bug.

### Removed

- Dead kubebuilder Go-e2e suite (`test/e2e/e2e_test.go`,
  `e2e_suite_test.go`, the entire `test/utils/` package). Was never
  invoked by CI; would not have worked against the actual chart install
  in any case (kustomize-style names, HTTPS port that the binary doesn't
  open). Real e2e via `test/e2e/run-e2e.sh` is unchanged.
- `make test-e2e`, `setup-test-e2e`, `cleanup-test-e2e` Makefile targets,
  and `KIND` / `KIND_CLUSTER` vars (only used by the removed targets).
- `dependabot.yml` controller-runtime `< 0.24.0` ignore rule. v0.24.0
  shipped upstream (PR #53), so the kubernetes group can bump it via
  the normal weekly cycle.

## [0.2.6] - 2026-04-27

### Fixed (critical)

- Container image now publishes under both `ghcr.io/dmazhukov/cronguard:vX.Y.Z` (matches the git tag) and `ghcr.io/dmazhukov/cronguard:X.Y.Z` (matches `Chart.AppVersion`). Previously only the `v`-prefixed tag was pushed, which meant `helm install` with default values rendered `image: ghcr.io/dmazhukov/cronguard:0.2.5` and got `ImagePullBackOff` — that tag didn't exist, only `:v0.2.5` did. Bug shipped silently from v0.2.0 because the e2e workflow overrides `image.tag` explicitly with the kind-loaded build, so the default-values install path was never tested against the published registry.

## [0.2.5] - 2026-04-27

### Fixed

- `artifacthub.io/category` corrected from `monitoring` to `monitoring-logging`. The previous value was silently rejected by Artifact Hub's category-enum validator since v0.2.0; the chart was indexed but absent from the `monitoring-logging` category filter on artifacthub.io.

## [0.2.4] - 2026-04-27

### Added

- `CronJobMonitor.spec.timeZone` (IANA name, e.g. `America/New_York`) — schedule evaluation now honors the timezone explicitly. Resolution order: `spec.timeZone` → referenced `CronJob.spec.timeZone` → UTC. Status surfaces the resolved zone in `status.resolvedTimeZone`. Closes phantom missed-run reports for CronJobs running outside UTC.
- `internal/schedule.ParseInLocation(expr, loc)` for callers that need explicit timezone binding. `Parse(expr)` now defaults to UTC instead of inheriting `time.Local`, eliminating the silent drift when the operator container's `TZ` env is unset.
- `time/tzdata` embedded in the binary so `time.LoadLocation` succeeds inside `distroless/static` (which omits `/usr/share/zoneinfo`). Image grows ~450 KB; schedule evaluation is now base-image-independent.

### Fixed

- `ReasonInvalidTimeZone` surfaces malformed `spec.timeZone` as `Reconciled=False` + `ScheduleHealthy=Unknown`, instead of reverting to UTC silently. Mirrors the existing `InvalidSchedule` failure path.

### CI

- `release.yml` now waits for `ci.yml` to finish on the tagged commit and aborts unless `conclusion=success`. Previously `release.yml` ran in isolation on tag push — a tag on a red-CI commit would still ship to GHCR/GH Pages/Artifact Hub. Polls every 30s for up to 30 minutes; missing CI run aborts after the first minute.

## [0.2.3] - 2026-04-27

### Fixed (correctness)

- `ScheduleHealthy` now flips to `Unknown` when `spec.schedule` is unparseable. Before, the axis stayed at the last successful value (typically `True/OnSchedule`), masking the configuration error.
- Reconcile honors the injected `Clock` everywhere. Two leftover `time.Now()` / `time.Until()` calls bypassed the seam; missed-runs envtest was non-deterministic by accident.
- `CachedLister.List` now uses a 5-second timeout context. Was `context.Background()` — uncancellable on manager shutdown.
- ResourceVersion-conflict envtest now asserts `apierrors.IsConflict(err)` instead of an incidentally-passing `Reconciled=True` check.
- `CronGuardOperatorDown` PrometheusRule alert no longer hardcodes `job=~"cronguard.*"`. The matcher now keys on `namespace` + `service` so it works for any release name.
- `make docker-buildx` recipe rewritten to use `buildx build` directly. The previous version's `sed`-on-Dockerfile produced a duplicate `FROM --platform` line.
- `release.yml` uses `helm package --version --app-version` flags instead of an in-place `sed` on `Chart.yaml`.

### Added

- Helm chart guard: `replicaCount > 1 && !leaderElection.enabled` now fails template render (was silent split-brain hazard).
- Helm chart `serviceAccount.create / name / annotations` block — standard pattern for IRSA / Workload Identity.
- Helm chart Deployment got `revisionHistoryLimit: 5` and explicit `RollingUpdate` strategy.
- `values.schema.json` got `additionalProperties: false` plus 14 missing key definitions; typos in user values now reject at install time.
- `ci.yml` and `codeql.yml` got concurrency blocks to cancel superseded PR runs.
- README metrics table: 2 rows that were missing (`cronguard_last_schedule_timestamp_seconds`, `cronguard_running_jobs`).
- All runbooks: install-path note explaining Helm vs raw-`install.yaml` resource naming differences.

### Changed

- Sample CronJob rewritten with full security context (compatible with restricted Pod Security Standards) and `*/2 * * * *` schedule (was `0 2 * * *` — useless for demos).
- e2e workflow uses `kubectl wait --for=condition=Reconciled` (was 30-iter polling) and waits for port-forward readiness via `curl` retries (was `sleep 3`).
- All Quickstart install commands across README, distribution.md, and chart README pin `--version 0.2.3`. Users landing on prior v0.2.0–v0.2.2 docs hit the metrics-not-exposed regression in v0.2.0.
- README Roadmap rewritten — the previous "Phase 2 (planned)" claim was wrong; v0.2.x had already shipped the entire Phase 2 (Helm chart, Grafana dashboard, PrometheusRule, ServiceMonitor, kind e2e, Artifact Hub).
- SECURITY.md SLA changed to realistic 1-week / 4-week best-effort (was 72h / 2 weeks for a solo maintainer).
- 5 runbooks: corrected `kubectl patch` payloads (the CRD has no `spec.slo` sub-object — patches were silently no-op'ing); removed references to two metrics that don't exist (`cronguard_max_duration_seconds`, `cronguard_condition_last_transition_timestamp_seconds`); replaced unsupported `--field-selector=status.successful=N` queries with `jq` filters; corrected CronJob controller event names (`MissingJob` / `FailedCreate` / `UnexpectedJob`).
- `docs/cast/README.md` now correctly documents `agg` as GIF-only (it was claimed to render SVG).
- RBAC tightened: dropped unused `create`/`delete` verbs on `cronjobmonitors` and `delete` on `leases`.
- Removed ~290 lines of kubebuilder-scaffolded commented-out webhook/cert-manager/prometheus/metrics-auth blocks across `config/default/kustomization.yaml` and `config/manager/manager.yaml`.

## [0.2.2] - 2026-04-25

### Added

- Artifact Hub ownership claim — `artifacthub-repo.yml` now contains the real `repositoryID` UUID issued by Artifact Hub. The cronguard Helm chart is now discoverable at https://artifacthub.io/packages/helm/cronguard/cronguard with verified-owner status.

## [0.2.1] - 2026-04-25

### Fixed (critical)

- **`cronguard_*` metrics now actually exposed at `/metrics`.** v0.1.0–v0.2.0 registered the custom Prometheus collector, the reconcile counters, and `cronguard_build_info` on `prometheus.DefaultRegisterer`, but controller-runtime's `metricsserver` only serves `controller-runtime/pkg/metrics.Registry`. The `cronguard_*` namespace described in the README, alert rules, and Grafana dashboard was effectively absent in production. `cmd/main.go` now registers on `crmetrics.Registry`.
- **e2e workflow no longer masks failures.** `test/e2e/run-e2e.sh` had a layered EXIT trap (`kill $PF_PID 2>/dev/null || true; cleanup`) where `|| true` reset `$?` to 0 before `cleanup` captured it. Result: the metric-assertion step printed "MISSING metric" and `exit 1`, but the workflow still reported green — which is how the metrics defect above shipped through three releases. Trap now captures `$?` first and passes it explicitly to `cleanup $1`.

### Added

- Filled in `docs/runbooks/` content for the five default alerts (placeholders in v0.2.0). Each runbook is structured Symptom / Triage / Causes / Remediation / Appendix, with copy-paste `kubectl` and PromQL.
- Dependabot weekly schedule (Mon 07:00 MSK) for Go modules (grouped: kubernetes, controller-runtime, observability), GitHub Actions, and the operator Dockerfile.
- pre-commit hook framework (`.pre-commit-config.yaml`) running gofmt, govet, go-mod-tidy, golangci-lint, helm lint, promtool. Setup via `pip install pre-commit && pre-commit install`. Documented in new `docs/development.md`.
- Real asciicast at `docs/cast/install.cast` recorded against an actual `kind` cluster, plus `docs/cast/install.gif` rendered via `agg` for inline GitHub README embed (replaces the synthetic cast from v0.2.0).
- New `docs/development.md` with contributor guidance: pre-commit setup, Make targets, branching strategy, commit style, release process.

## [0.2.0] - 2026-04-25

### Added — Distribution & observability

- **Helm chart** at `charts/cronguard/` with full configurability (image, replicas, namespace scope, leader election, resources, security context, ServiceMonitor, PrometheusRule). CRD ships in `crds/` (Helm 3 native).
- **Grafana dashboard** at `config/grafana/cronguard-dashboard.json` — six panels (table, time-since-last-success stat, drift heatmap, last-duration timeseries, conditions state-timeline, reconcile rate). Vanilla JSON for Grafana OSS or Cloud.
- **PrometheusRule** at `config/prometheus/rules.yaml` — five default alerts (`CronGuardScheduleMissed`, `CronGuardConsecutiveFailures`, `CronGuardDurationExceeded`, `CronGuardNotReady`, `CronGuardOperatorDown`). Also available as opt-in chart template via `prometheusRule.enabled=true`.
- **Runbook stubs** at `docs/runbooks/` — placeholders linked from each alert's `runbook_url`. Concrete remediation lands in a follow-up patch.
- **Kind-based e2e workflow** `.github/workflows/e2e.yml` — spins up a real cluster, builds and loads the image, installs via Helm, applies sample manifests, scrapes `/metrics`, asserts required metric families. Runs on every push/PR plus nightly. `make e2e` for local runs.
- **Helm chart publishing** in `release.yml` — packages the chart and publishes to both `oci://ghcr.io/dmazhukov/charts/cronguard` (Helm 3.8+ OCI) and `https://dmazhukov.github.io/cronguard/` (GitHub Pages Helm repo). `peaceiris/actions-gh-pages@v4` creates the orphan branch on first run.
- **Artifact Hub publication** prep — `artifacthub-repo.yml` published alongside the chart; UUID populated post-registration.
- **README walkthrough** — collapsible install walkthrough in the top-level README plus a synthetic asciicast at `docs/cast/install.cast` and recording instructions for replacing it with a real session.
- **Distribution docs** at `docs/distribution.md` — three install paths documented end-to-end.

### CI

- New `prometheus-rules` CI job runs `promtool check rules` on the standalone manifest.
- New `e2e` workflow with concurrency group `e2e-${ref}`.
- Release workflow gains a `chart` job (depends on `release`) with `gh-pages` concurrency group.

## [0.1.2] - 2026-04-25

### Fixed
- `CachedLister.List` errors are now logged at V(1) instead of being silently swallowed.

### Removed
- Unused CertManager helpers from `test/e2e` and `test/utils` (Phase 1 has no webhooks).

### Tests
- Added envtest for ResourceVersion-conflict reconcile retry.
- Added unit tests for `cronguard_last_duration_seconds`, `cronguard_last_failure_timestamp_seconds`, `cronguard_next_expected_timestamp_seconds`, and `cronguard_running_jobs`.

### Refactor
- Extracted the Job→CronJobMonitor mapper from `SetupWithManager` into a named method.

## [0.1.1] - 2026-04-25

### Fixed
- `LastFailureTime` now populates from `StartTime` when Job `CompletionTime` is unset (K8s 1.35+ leaves Failed Jobs with nil `CompletionTime`); `cronguard_last_failure_timestamp_seconds` updates on every observed failure.
- CI workflow uses `golangci-lint-action@v7` to support golangci-lint v2.
- Release workflow pins kustomize install to a stable release tarball.
- `Result.Requeue` (deprecated) replaced with `RequeueAfter` to satisfy controller-runtime staticcheck.

### Added
- `Clock` field on the reconciler with a `clock.PassiveClock` seam for deterministic tests.
- Operational events on SLO transition crossings: Warning on `ScheduleHealthy`/`ExecutionHealthy`/`DurationHealthy` flipping to False, Normal on `Reconciled` recovering to True.
- envtest specs for missed-runs detection (using fake clock) and suspended CronJob behaviour.

### Hygiene
- Removed unused `configmaps` rules from leader-election RBAC (controller-runtime defaults to Lease).
- `runAsUser: 65532` set explicitly in manager Deployment securityContext.
- Stripped CertManager bootstrap from the e2e suite (Phase 1 has no webhooks).

## [0.1.0] - 2026-04-25

### Added
- Initial operator scaffold.
- `CronJobMonitor` CRD (`monitoring.cronguard.io/v1alpha1`).
- Controller reconciling schedule, duration, and execution SLO.
- Prometheus custom collector with `cronguard_*` metrics.
- Distroless multi-arch container image.
- `envtest`-backed controller tests.
