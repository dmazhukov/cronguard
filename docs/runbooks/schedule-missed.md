# CronGuardScheduleMissed

## Symptom

Alert fires when `cronguard_condition{type="ScheduleHealthy"} == 0` for at least 5 minutes. CronGuard has observed that one or more expected runs of a CronJob did not start within the configured grace period.

Resolves about 3 minutes after the monitor recovers.

User-visible impact: the Job's downstream output is now stale and getting staler each missed slot.

## Quick triage (~2 min)

1. Inspect the monitor's status block — it tells you what CronGuard saw:
   ```bash
   kubectl get cronjobmonitor <name> -n <ns> -o json \
     | jq '.status | {missedRuns, lastScheduleTime, nextExpectedTime, conditions}'
   ```
   Under `concurrencyPolicy: Forbid` the message of `ScheduleHealthy` names the Job that is still active and keeps the next ones from starting.

   `missedRuns` counts the slots missed since the last run started, the CronJob was created or resumed, or its schedule or time zone changed, whichever came last; `nextExpectedTime` is the slot CronGuard is waiting on.
2. Check the underlying CronJob spec — the most common gating settings live here:
   ```bash
   kubectl get cronjob <ref-name> -n <ns> -o json \
     | jq '.spec | {schedule, suspend, concurrencyPolicy, startingDeadlineSeconds}'
   ```
   Look for `concurrencyPolicy: Forbid` or a tight `startingDeadlineSeconds`.
3. List the CronJob's recent Jobs — is one still `Running` and blocking new starts?
   ```bash
   kubectl get jobs -n <ns> --sort-by=.metadata.creationTimestamp \
     | grep -E '^(NAME|<ref-name>-)'
   ```
4. Read the CronJob's events. kube-controller-manager says there why a slot got no Job: `JobAlreadyActive` (the previous one still runs under `Forbid`), `MissSchedule` (later than `startingDeadlineSeconds`), `FailedCreate` (the API server refused the Job):
   ```bash
   kubectl describe cronjob <ref-name> -n <ns> | sed -n '/Events:/,$p'
   ```
5. Other events in the namespace around the missed slot:
   ```bash
   kubectl events -n <ns> | tail -40
   ```

## Common causes

- `concurrencyPolicy: Forbid` is in effect and the previous Job is still running, so the controller skips the new slot.
- Control-plane latency: an apiserver under load or a kube-controller-manager backlog.
- **A daylight-saving transition in `status.resolvedTimeZone`.** On the fall-back day a daily job whose slot falls inside the repeated hour has two expected runs, not one, so a workload that cannot run twice in that hour — a long job under `concurrencyPolicy: Forbid`, for instance — legitimately misses one. On the spring-forward day a job whose slot falls in the skipped hour has no expected run at all. Check whether the alert window straddles a transition before chasing anything else.
- **The operator was down longer than the Job TTL, and the monitor sets `spec.timeZone` or a schedule of its own.** Runs whose Jobs were deleted during the outage then count as missed until the next run starts. Without those fields they do not: the CronJob's own `status.lastScheduleTime` is used as a floor. But if kube-controller-manager *also* went down and recovered before the operator did, its single catch-up stamp erases the gap and those misses go uncounted. See [ADR 0001](../adr/0001-cronjob-status-as-missed-run-floor.md).

A Job whose pod is stuck in Pending still counts as started. It causes misses only under `concurrencyPolicy: Forbid`, by holding the next slots (`JobAlreadyActive`).

## Remediation

### Concurrency policy blocking starts

Do not lift `Forbid` reactively — it exists to protect the workload from overlap. Find why the Job that step 3 shows as `Running` is hanging:

```bash
kubectl logs -n <ns> -l job-name=<stuck-job-name> --tail=200
```

If the previous Job is genuinely wedged (e.g., waiting on a deadlock), terminate it explicitly so the next slot can start:

```bash
kubectl delete job <stuck-job-name> -n <ns>
```

Set `activeDeadlineSeconds` in the CronJob's job template, so that a hung run ends by itself instead of blocking the schedule.

### CronJob suspended

An intentional pause needs no change on the monitor. CronGuard watches CronJobs, so it notices at once: `Reconciled` turns False with reason `CronJobSuspended`, `ScheduleHealthy` turns Unknown, and this alert resolves. Until the resume neither this alert nor `CronGuardNotReady` fires and the missed-run count is frozen. Runs that finish during the pause are still recorded.

Counting starts again at the moment of the resume: the slots of the pause are not charged, and the streak from before it is dropped. A change of the schedule or time zone does the same.

To resume:

```bash
kubectl patch cronjob <ref-name> -n <ns> --type=merge -p '{"spec":{"suspend":false}}'
```

### Control-plane delay

Check apiserver and controller-manager health on the cluster. If kube-controller-manager is missing scheduling cycles, the immediate fix is operator-level (cluster admin restarts the leader); for CronGuard, lengthen `gracePeriodSeconds` on the monitor so transient delays do not page:

```bash
kubectl patch cronjobmonitor <name> -n <ns> --type=merge \
  -p '{"spec":{"gracePeriodSeconds":120}}'
```
