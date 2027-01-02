# CronGuardNoRecentSuccess

## Symptom

Alert fires when `cronguard_condition{type="Ready",reason="NoRecentSuccess"} == 0` for at least 5 minutes: no run has succeeded for too many slots of the schedule, and neither missed runs nor a failure streak explain it. Those have alerts of their own, and this one stays silent next to them.

"Too many" is `alertAfterMissedRuns` times `maxConsecutiveFailures`, 4 by default. As long as the monitor's other limits hold, that many slots must bring a success. The run of the last slot has until the next slot, or longer if its `maxDurationSeconds` is longer or, without that field, twice the longest successful run on record; `gracePeriodSeconds` comes on top. An hourly CronJob with the default settings and its last success at 09:10 has until 14:01: the runs of 10:00 to 13:00 brought no success, and the last of them had until 14:00.

The count starts at the last success, whether CronGuard or only the CronJob's `status.lastSuccessfulTime` recorded it. It starts again when the CronJob is created or resumed, when its schedule or time zone changes, and when a run starts after a series of missed ones.

Resolves about 3 minutes after the next success.

User-visible impact: the workload's output is stale, although the CronJob looks busy.

## Quick triage (~2 min)

1. When was the last success, and what became of the runs since?
   ```bash
   kubectl get cronjobmonitor <name> -n <ns> -o json \
     | jq '.status | {lastSuccessTime, lastScheduleTime, missedRuns, consecutiveFailures, recentExecutions}'
   ```
   Several `Running` entries are runs that hang. No trace of a run that did start means that its Job was deleted before it ended.
2. Check the settings that end a run early:
   ```bash
   kubectl get cronjob <ref-name> -n <ns> -o json \
     | jq '.spec | {schedule, concurrencyPolicy, deadline: .jobTemplate.spec.activeDeadlineSeconds}'
   ```
3. Look at the Jobs and pods that exist now:
   ```bash
   kubectl get jobs,pods -n <ns> --sort-by=.metadata.creationTimestamp | grep -E 'NAME|<ref-name>-'
   ```

## Common causes

- Every run hangs, or its pod cannot start, under `concurrencyPolicy: Allow`. Follow [still-running](still-running.md) from step 2.
- `concurrencyPolicy: Replace`, and the work takes longer than the schedule's period: each run is deleted when the next one starts.
- Something deletes the Jobs before they end: a cleanup script, a GitOps tool that prunes them.
- A new monitor for a CronJob whose runs overlap and take longer than several periods: CronGuard has not seen yet how long they take, and the first success comes late. Set `maxDurationSeconds`.

## Remediation

### Runs hang

Set `maxDurationSeconds` on the monitor, so that the next one is reported as soon as it is over the budget, and `activeDeadlineSeconds` in the CronJob's job template, so that it ends by itself.

### Runs are replaced before they finish

Make the schedule less frequent than the work takes, or switch to `concurrencyPolicy: Forbid`, which lets a run finish and skips the slots meanwhile. CronGuard counts those as missed, so raise `alertAfterMissedRuns` to what you accept.

### Check the repair

```bash
kubectl create job <ref-name>-manual-$(date +%s) -n <ns> --from=cronjob/<ref-name>
```
