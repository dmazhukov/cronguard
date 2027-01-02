# CronGuardStillRunning

## Symptom

Alert fires when `cronguard_condition{type="DurationHealthy",reason="StillRunning"} == 0` for at least 5 minutes: a Job of the CronJob has used up the monitor's `maxDurationSeconds` and has not finished. Runs over the budget that follow each other within 3 minutes count as one. With several such Jobs the message names the oldest.

The time is counted from the Job's `status.startTime`, pauses between retries included. A Job that is suspended or waits in a queue (Kueue) has none and is not counted.

Resolves about 3 minutes after the Job ends or is deleted. [CronGuardDurationExceeded](duration-exceeded.md) fires with it and stays until a run ends within the budget.

User-visible impact: this run has produced nothing yet, and may never. Under `concurrencyPolicy: Forbid` no other run starts meanwhile; under `Allow` each new run may hang as well and hold its resources.

## Quick triage (~2 min)

1. Find the Job:
   ```bash
   kubectl get cronjobmonitor <name> -n <ns> \
     -o jsonpath='{.status.conditions[?(@.type=="DurationHealthy")].message}{"\n"}'
   ```
   The answer looks like `backup-29980592 is still running, started at 2027-01-05T02:00:00Z (budget 1800s)`; that Job is `<job>` below.
2. Is its pod running at all?
   ```bash
   kubectl get pods -n <ns> -l job-name=<job> -o wide
   ```
   `Pending`, `ContainerCreating`, `ImagePullBackOff` or a growing `RESTARTS` means that the work never got going.
3. If it runs, is it making progress?
   ```bash
   kubectl logs -n <ns> -l job-name=<job> --tail=50 --timestamps --all-containers
   kubectl top pod -n <ns> -l job-name=<job>
   ```
4. Do other Jobs of the CronJob run next to it?
   ```bash
   kubectl get jobs -n <ns> --sort-by=.metadata.creationTimestamp \
     | grep -E '^(NAME|<ref-name>-)'
   ```

## Common causes

- A call without a timeout: a database lock, an HTTP request, a queue that never answers.
- The pod cannot start: no node fits it, the image cannot be pulled, a volume does not attach. The Job counts as running all the same.
- With `restartPolicy: OnFailure` the container crashes and restarts; the Job fails only after `backoffLimit` restarts, with growing pauses.
- The node is lost, and the pod stays in `Terminating` or `Unknown`.
- The work has grown, and the run is slow rather than stuck.

## Remediation

### The run is stuck

Save the logs of step 3, then delete the Job. Its pods go with it:

```bash
kubectl delete job <job> -n <ns>
```

Under `concurrencyPolicy: Forbid` Kubernetes may now start the last slot that the Job held back, unless it is older than `startingDeadlineSeconds`. Wait a minute and repeat step 4. Only if no new Job has appeared and the work cannot wait for the next slot, start it by hand; such a Job does not respect `Forbid`:

```bash
kubectl create job <ref-name>-manual-$(date +%s) -n <ns> --from=cronjob/<ref-name>
```

### Keep it from happening again

Let Kubernetes end a hung run by itself: set `spec.jobTemplate.spec.activeDeadlineSeconds` in the CronJob's manifest. At or above `maxDurationSeconds` such a run shows up as `DurationExceeded`, and as a failure.

### The run is slow but fine

Raise the budget, see [duration-exceeded](duration-exceeded.md#raise-the-budget-when-growth-is-real).
