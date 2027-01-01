# CronGuardOperatorDown

## Symptom

Alert fires when Prometheus has had no `cronguard_build_info` series for at least 2 minutes:

```promql
absent(cronguard_build_info) == 1
```

The chart renders `absent(cronguard_build_info{namespace="<release namespace>"}) == 1` instead when `serviceMonitor.enabled` is set, because that ServiceMonitor is what puts the namespace label on the series. An alert on `up == 0` would stay silent when the operator is scaled to 0: with no target there is no `up` series.

The series goes missing whenever no successful scrape of the operator happens: the pod is crashlooping, unscheduled or scaled to 0, the Service has no endpoints, no replica holds the leader-election Lease (a standby exports no CronGuard metrics), or the scrape itself fails (wrong port or scheme, a NetworkPolicy, or `/metrics` answering with an error). A failed scrape marks every series of the target stale, so all of these look the same to the alert.

User-visible impact: no other CronGuard alert can fire until scraping resumes.

> Resource names below assume the default Helm install (`helm install cronguard ...`) into namespace `cronguard-system`. For the `kubectl apply -f install.yaml` install path, the Deployment and the ServiceMonitor of `config/observability` are `cronguard-controller-manager` and the Service is `cronguard-controller-manager-metrics-service` — substitute accordingly.

## Quick triage (~2 min)

1. Pod status — is the operator even running?
   ```bash
   kubectl -n cronguard-system get pods -l app.kubernetes.io/name=cronguard
   ```
   Expect `1/1`, `Running` and a low restart count. `CrashLoopBackOff`, `OOMKilled`, `ImagePullBackOff` and `Pending` have their entry under [Remediation](#remediation).
2. If it is `Pending` or cannot pull its image, the events say why:
   ```bash
   kubectl -n cronguard-system describe pod -l app.kubernetes.io/name=cronguard \
     | sed -n '/Events:/,$p'
   ```
3. Recent logs — panics, fatal errors, missing creds:
   ```bash
   kubectl -n cronguard-system logs deploy/cronguard --tail=200
   kubectl -n cronguard-system logs deploy/cronguard --previous --tail=200   # last crash
   ```
4. Service and endpoints — Prometheus uses these to find the pod:
   ```bash
   kubectl -n cronguard-system get svc cronguard-metrics -o yaml \
     | yq '.spec.ports, .spec.selector'
   kubectl -n cronguard-system get endpoints cronguard-metrics
   ```
   No addresses: no ready pod matches the Service's selector.
5. Probe the metrics endpoint directly — does the pod itself serve metrics? Print the status code; `curl -f` would hide the body of an error:
   ```bash
   kubectl -n cronguard-system port-forward svc/cronguard-metrics 8080:8080 &
   curl -s -o /tmp/cronguard-metrics.txt -w '%{http_code}\n' http://localhost:8080/metrics    # default
   curl -sk -o /tmp/cronguard-metrics.txt -w '%{http_code}\n' https://localhost:8080/metrics  # operator started with --metrics-secure
   grep -m3 '^cronguard_' /tmp/cronguard-metrics.txt || head -5 /tmp/cronguard-metrics.txt
   kill %1
   ```
   - `200` with `cronguard_` lines: the operator is healthy and the problem is between Prometheus and the Service. The scheme that answered is the one to scrape with: a plain-HTTP request to an operator running with `--metrics-secure` (`metrics.secure`) gets `400`.
   - `200` without `cronguard_` lines: this pod is a standby. The Lease names the leader and the last time (UTC) it renewed:
     ```bash
     kubectl -n cronguard-system get lease cronguard.monitoring.cronguard.io \
       -o jsonpath='{.spec.holderIdentity}{" "}{.spec.renewTime}{"\n"}'
     ```
     If that time stands still, no replica leads. Look for `Error retrieving lease lock` in the log, and check the leader-election Role and RoleBinding.
   - `500` with a body starting `An error has occurred while serving metrics:`: the operator could not collect its metrics. See [/metrics answers 500](#metrics-answers-500).
6. Ask Prometheus how the scrape went. `up` is 0 when Prometheus reaches the target and the scrape fails, and there is no `up` series at all when there is no target:
   ```promql
   up{namespace="cronguard-system", job=~"cronguard.*"}
   ```
   The target's `lastError` (Prometheus UI → Status → Targets, or the API call under [ServiceMonitor / scrape config mismatch](#servicemonitor--scrape-config-mismatch)) names the failure, for example `server returned HTTP status 500 Internal Server Error`.
7. ServiceMonitor sanity (Prometheus Operator deployments):
   ```bash
   kubectl get servicemonitors -A -l app.kubernetes.io/part-of=cronguard
   kubectl get servicemonitor -n cronguard-system cronguard -o yaml \
     | yq '.spec.selector, .spec.endpoints, .spec.namespaceSelector'
   ```
   Selector labels must match the operator Service's labels; `namespaceSelector` must include `cronguard-system`.

## Common causes

- Operator pod is crashlooping (panic, OOM, image pull failure, bad config).
- Pod cannot be scheduled (node pool exhausted, PriorityClass evicted, taints).
- ServiceMonitor / Prometheus scrape config drifted — wrong selector, wrong port, wrong namespace.
- NetworkPolicy in `cronguard-system` is blocking ingress from the Prometheus namespace.
- Scheme mismatch: the operator runs with `--metrics-secure` and the scrape config is still `http`, or the reverse. The chart's ServiceMonitor follows `metrics.secure`; a hand-written scrape config or `config/observability/servicemonitor.yaml` does not.
- `/metrics` answers `500` because collecting the metrics failed. The pod stays Running and Ready.
- Prometheus itself is down (rare — usually paged separately, but worth ruling out).

## Remediation

### Crashlooping pod

The log of the last crash is in step 3; the exit reason:

```bash
kubectl -n cronguard-system describe pod -l app.kubernetes.io/name=cronguard \
  | grep -A4 "Last State:"
```

Common patterns:

- `panic:` in logs → code defect; capture the stack, restart to recover, file an issue:
  ```bash
  kubectl -n cronguard-system rollout restart deploy/cronguard
  ```
- `OOMKilled` in `Last State` → raise the memory limit through the chart; after a `kubectl set resources` Helm 4 can refuse the next upgrade with a conflict:
  ```bash
  helm upgrade cronguard <chart> -n cronguard-system \
    --reset-then-reuse-values --set resources.limits.memory=<new-limit>
  ```
- `ErrImagePull` / `ImagePullBackOff` → fix the image tag or the pull secret; the kubelet keeps retrying on its own.

### /metrics answers 500

The metrics server answers `500` for the whole of `/metrics` when gathering any metric fails, so Prometheus gets nothing, marks every CronGuard series stale and this alert fires. A collector that panics ends up here too: client_golang 1.24 and later recover the panic and report it as a gather error, so the process keeps running, the pod stays Ready and the log has no `panic:` line. The error, and for a panic its stack trace (`prometheus collector panic recovered`), is in the response body from step 5.

Save the body, restart the operator and file an issue with it:

```bash
kubectl -n cronguard-system rollout restart deploy/cronguard
```

If the `500` returns right after the restart, the failure follows the data it reads, most likely one CronJobMonitor's status; the body names what failed.

### Pod cannot schedule

The `FailedScheduling` event in step 2 names what is missing on each node: scale the node pool, or relax the operator's node selector, tolerations or affinity.

### ServiceMonitor / scrape config mismatch

Re-apply the chart with the official ServiceMonitor enabled:

```bash
helm upgrade cronguard <chart> -n cronguard-system \
  --reset-then-reuse-values --set serviceMonitor.enabled=true
```

`--reset-then-reuse-values` (Helm 3.14+ and 4), not `--reuse-values`: the latter keeps the previous release's values and drops the new chart's defaults, so a value the chart added since then renders empty.

Verify Prometheus actually picked it up (Prometheus UI → Status → Targets, or directly):

```bash
kubectl -n <prom-ns> exec prometheus-<sts>-0 -c prometheus -- \
  wget -qO- http://localhost:9090/api/v1/targets \
  | jq '.data.activeTargets[] | select(.labels.job | test("cronguard")) | {health, lastError, scrapeUrl}'
```

If a target appears under `droppedTargets`, the relabeling rules excluded it — inspect ServiceMonitor labels vs. Prometheus's `serviceMonitorSelector`.

### NetworkPolicy blocking scrape

```bash
kubectl -n cronguard-system get networkpolicies
```

If the chart's own policy is listed (named like the release, rendered with `networkPolicy.enabled=true`), the likely cause is a `networkPolicy.metricsFrom` that does not match Prometheus: a peer with only a `podSelector` matches pods in the operator's namespace, not Prometheus's. Add a `namespaceSelector` for Prometheus's namespace.

If a default-deny is in place, allow the Prometheus namespace. With the Helm chart, set `networkPolicy.enabled=true` and list it in `networkPolicy.metricsFrom`; otherwise apply an explicit allow:

```yaml
# scrape-allow.yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-prometheus-scrape
  namespace: cronguard-system
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: cronguard
  policyTypes: [Ingress]
  ingress:
    - from:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: <prom-ns>
      ports:
        - port: 8080
          protocol: TCP
```

```bash
kubectl apply -f scrape-allow.yaml
```

### Prometheus itself is down

Cross-check with Prometheus's own self-monitoring (`prometheus_build_info`, the Alertmanager `Watchdog` heartbeat). If Prometheus is the problem, escalate to the platform team — this alert is a symptom, not the cause.
