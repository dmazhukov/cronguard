# CronGuardMissedRunsBurn{Fast,Slow}

## Symptom

`CronGuardMissedRunsBurnFast` (severity warning) or `CronGuardMissedRunsBurnSlow` (severity info) is firing. Both read `cronguard_missed_runs_total`, the missed runs the operator has counted for one CronJobMonitor:

| Alert | Fires when, for one monitor | `for` |
|---|---|---|
| `CronGuardMissedRunsBurnFast` | more than `fastRate` misses per minute over 5m (default 1, so more than 5 in 5 minutes) and more than `slowRate` over the last hour (default 6) | 2m |
| `CronGuardMissedRunsBurnSlow` | more than `fastRate` misses over the last hour (default 1) and more than `slowRate` over the last 6 hours (default 3) | 15m |

The thresholds are counts of misses per monitor. They are not a fraction of the runs the schedule expects, and no SLO target or error budget stands behind them: the same number means one thing for a job that runs every minute and another for a job that runs once a day.

What each alert can catch with the defaults and the chart's 30s scrape interval:

- **Fast fires on misses counted at once, not on a live streak.** Cron slots are at least a minute apart, so while runs are being missed the counter rises by at most one a minute. Even a `* * * * *` job that misses every run takes the 5-minute term above 1 only on every other evaluation, never for the 2 minutes of `for:`. Seven misses counted at once fire Fast, five do not. The operator counts misses in one step when it could not update the monitor's status for a while and then caught up.
- **A backlog counted in the first reconcile after an operator restart does not trip either alert.** That reconcile creates the monitor's counter series in the new process with the backlog already in it, and `rate()` sees no increase in the first sample of a series. Later misses are visible: the series starts at 0 the first time a process sees the monitor.
- **With a scrape interval under 30s, a live streak can hold Fast.** At 15s, a `* * * * *` job that misses every run holds it for two of the four ways its misses can fall between scrapes.
- **Slow keeps firing for a job every 30 minutes or more often that misses every run.** An hourly job that misses every run sits at the one-per-hour threshold: Slow resolves at the last evaluation before each miss and fires again 15 minutes after it. A job every three hours or less often never reaches Slow, since six hours hold at most two of its misses; `CronGuardScheduleMissed` covers those.

User-visible impact: the underlying CronJob is missing scheduled fires — either kube-controller-manager isn't firing the slot, or `concurrencyPolicy: Forbid` is blocking it because the previous run is still alive.

## Quick triage (~3 min)

1. Identify the affected CronJobMonitor:
   ```bash
   kubectl get cronjobmonitor --all-namespaces \
     -o json | jq '.items[] | select(.status.missedRuns > 0) | {namespace: .metadata.namespace, name: .metadata.name, missed: .status.missedRuns, schedule: .status.resolvedSchedule}'
   ```

2. Look at its recent executions:
   ```bash
   kubectl describe cronjobmonitor <name> -n <ns>
   ```

3. Check the underlying CronJob for blocking conditions:
   ```bash
   kubectl get cronjob <ref-name> -n <ns> -o jsonpath='{.spec.concurrencyPolicy}{"\n"}'
   kubectl get cronjob <ref-name> -n <ns> -o jsonpath='{.status.active[*].name}{"\n"}'
   ```
   If `concurrencyPolicy: Forbid` and there are active Jobs, the cron is blocking new runs deliberately. Either the workload is hung (page on-call for the workload), or the schedule is too tight for the workload.

4. Check that kube-controller-manager is running. It renews this lease every few seconds; while the time (UTC) stands still, no CronJob in the cluster starts:
   ```bash
   kubectl -n kube-system get lease kube-controller-manager -o jsonpath='{.spec.renewTime}{"\n"}'
   ```

5. For Fast, check whether the operator was failing on this monitor before the jump:
   ```promql
   increase(cronguard_reconcile_total{namespace="<ns>", name="<name>", result="error"}[1h])
   ```

## Common causes

- **Long-running workload + `concurrencyPolicy: Forbid`** — the previous Job hasn't completed, so the next slot is skipped. Fix the workload runtime or relax the concurrency policy.
- **kube-controller-manager unhealthy** — affects every CronJob in the cluster, not just one. Coordinate with cluster-admins.
- **CronJobMonitor has `spec.timeZone` mismatched with `CronJob.spec.timeZone`** — operator computes missed runs against `spec.timeZone`, but kube-controller-manager fires against `CronJob.spec.timeZone`. Check both:
  ```bash
  kubectl get cronjobmonitor <name> -n <ns> -o jsonpath='{.status.resolvedTimeZone}{"\n"}'
  kubectl get cronjob <ref-name> -n <ns> -o jsonpath='{.spec.timeZone}{"\n"}'
  ```
  The same check covers a **daylight-saving transition**. On the fall-back day a daily job whose slot falls inside the repeated hour has two expected runs, because the wall clock passes through that hour twice, and a workload that cannot run twice there misses one. Which hour repeats is zone-specific: 01:00 in the US, 02:00 in the EU. On the spring-forward day a job whose only slot falls in the skipped hour has no expected run. Both are correct by definition; see the `internal/schedule` package doc. One extra miss fires neither burn-rate alert.
- **For Fast: the operator fell behind on this monitor.** While status updates fail, the operator does not count misses; when an update succeeds it counts them all in one step. Step 5 of the triage shows it.
- **For Fast with a scrape interval under 30s: a `* * * * *` job that misses every run.** Check `serviceMonitor.interval`, or the interval of your own scrape config, and the CronJob as for Slow.

## Remediation

- Fast after a jump clears on its own a few minutes later, once the jump leaves the 5-minute window. The misses it counted are real; look at why the operator fell behind and at the CronJob.
- For Slow, the CronJob keeps missing runs; follow [schedule-missed.md](schedule-missed.md). If the runs happen but start late, `gracePeriodSeconds` decides when a late start counts as missed. `alertAfterMissedRuns` does not change these alerts; it only moves `ScheduleHealthy`.

## Tuning

The thresholds of the table above apply to every monitor alike. In the chart they are `fastRate` and `slowRate` under `prometheusRule.thresholds.missedRunsBurnFast` and `prometheusRule.thresholds.missedRunsBurnSlow`; on the kustomize path, edit the numbers in your copy of `config/prometheus/rules.yaml`, which `make sync-rules` generates from the chart.

Choose them as counts you want to hear about. Only `missedRunsBurnFast.fastRate` is per minute: `0.4` means more than 2 misses in 5 minutes. Thresholds per schedule need a rule of your own on `increase(cronguard_missed_runs_total[...])`, filtered by `namespace` and `name`. For "this job missed N runs in a row", use the monitor's `spec.alertAfterMissedRuns`, which drives `CronGuardScheduleMissed`.
