# CronGuardDurationExceeded

## Symptom

Alert fires when `cronguard_condition{type="DurationHealthy"} == 0` for at least 1 minute. The last finished run took longer than the monitor's `maxDurationSeconds`. A run over the budget that has not finished counts as well; after 5 minutes [CronGuardStillRunning](still-running.md) fires next to this alert. A failed run that ended within the budget is skipped, so the alert can stay on an older run; step 1 of the triage names the Job.

A failed run's duration ends when the Job controller failed it. If the Job failed, check the reason of its `Failed` condition — `DeadlineExceeded` means `activeDeadlineSeconds` stopped a run that was still going; `BackoffLimitExceeded` means the time went mostly to the pauses between retries (10s, doubling), so start from [consecutive-failures](consecutive-failures.md) rather than from resource usage.

A suspended and resumed Job is measured from its last resume, because Kubernetes resets `status.startTime` then ([kubernetes#135104](https://github.com/kubernetes/kubernetes/pull/135104)). Time spent queued — under Kueue, or with `suspend: true` in the job template — is not part of the duration, so a run that looks late to its consumers can still be within budget here.

Resolves about 3 minutes after the monitor recovers.

User-visible impact: when the run succeeded, the Job is finishing — output is being produced — but it is finishing late. Downstream consumers see fresher data later than expected; back-to-back schedules may overlap or get squeezed.

## Quick triage (~2 min)

1. Find the run that the alert is about:
   ```bash
   kubectl get cronjobmonitor <name> -n <ns> \
     -o jsonpath='{.status.conditions[?(@.type=="DurationHealthy")].message}{"\n"}'
   ```
   The answer looks like `backup-29980592 took 2300s (budget 1800s)`; that Job is `<job>` below. If it says `is still running`, go to [still-running](still-running.md).
2. Compare it with its peers:
   ```bash
   kubectl get cronjobmonitor <name> -n <ns> -o json \
     | jq -c '.status.recentExecutions[] | {jobName, startTime, durationSeconds, phase}'
   ```
3. Check the CronJob's limits:
   ```bash
   kubectl get cronjob <ref-name> -n <ns> -o json \
     | jq '.spec | {schedule, concurrencyPolicy, deadline: .jobTemplate.spec.activeDeadlineSeconds, resources: [.jobTemplate.spec.template.spec.containers[].resources]}'
   ```
4. Was the work started more than once (eviction, OOM, node lost)? The duration spans all attempts:
   ```bash
   kubectl get pods -n <ns> -l job-name=<job>
   kubectl describe pod -n <ns> -l job-name=<job> | grep -E "Last State:|Reason:|Message:"
   ```
   Several pods, or `RESTARTS` above 0, are several attempts.

## Common causes

- Workload growth: more rows / files / events to process than the budget anticipated.
- Performance regression introduced by a recent code change (N+1 query, accidental sleep, unbounded retry).
- Slower downstream dependency (DB, API, S3) inflating per-call latency.
- CPU throttling: container is hitting its CPU limit and being descheduled by cgroups.
- Memory pressure causing GC churn or paging that extends wall-clock time.
- Pod evicted and restarted mid-run, so total time is spread across multiple chunks.
- Network throughput cap on data transfer (cross-AZ, NAT gateway saturation).

## Remediation

### Confirm whether it is genuine growth or a regression

Plot the last 30 days of:

```promql
cronguard_last_duration_seconds{namespace="<ns>",name="<name>"}
```

If the curve is monotonically rising for weeks, it is growth — adjust the budget. If it stepped up after a deploy, it is a regression — find the offending change.

### Raise the budget when growth is real

If the workload genuinely needs more time, lift `maxDurationSeconds` and document why in the manifest commit:

```bash
kubectl patch cronjobmonitor <name> -n <ns> --type=merge \
  -p '{"spec":{"maxDurationSeconds":<new-budget>}}'
```

If the new budget is close to the schedule interval, also bump `activeDeadlineSeconds` on the underlying CronJob and verify `concurrencyPolicy` will tolerate the longer runs.

### Lift CPU throttling

Inspect throttling directly via cgroup metrics in Prometheus:

```promql
sum by (pod) (rate(container_cpu_cfs_throttled_periods_total{namespace="<ns>",pod=~"<job-prefix>.*"}[5m]))
  / sum by (pod) (rate(container_cpu_cfs_periods_total{namespace="<ns>",pod=~"<job-prefix>.*"}[5m]))
```

A throttled-fraction above ~0.1 is meaningful. Raise the CPU limit:

```bash
kubectl set resources cronjob/<ref-name> -n <ns> -c <container-name> --limits=cpu=<new-limit>
```

Consider removing the CPU limit entirely for batch workloads if your platform tolerates it; CPU requests still ensure scheduling, and removing the cap eliminates throttling.

### Slow downstream dependency

Confirm with the dependency's own metrics or a probe Job. If owner is on call, hand off; meanwhile widen the duration budget so this alert does not page repeatedly.

### Pod eviction mid-run

If step 4 shows several attempts, pin the pod to stable nodes (taints / `priorityClassName: system-cluster-critical` or a workload-specific high priority) and ensure resource requests are honest enough that the scheduler does not co-locate the Job with eviction-prone workloads.
