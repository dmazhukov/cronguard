# CronGuardNotReady

## Symptom

Alert fires when `Ready` has been False for at least 10 minutes with a reason that no narrower CronGuard alert covers:

```promql
min by (cluster, namespace, exported_namespace, name, cronjob, type) (
  last_over_time(cronguard_condition{type="Ready",reason!~"ScheduleMissed|ConsecutiveFailures|NoRecentSuccess|StillRunning|DurationExceeded|CronJobSuspended"}[3m]) == 0
)
```

`Ready` is the aggregate condition. It is True only when `Reconciled`, `ScheduleHealthy`, `ExecutionHealthy`, `SuccessHealthy` and `DurationHealthy` are all True; when one is False, `Ready` is False with the reason of the first False one in that order. The excluded reasons do not page here: all but the last have their own alerts, and `CronJobSuspended` is a pause someone asked for. That leaves the `Reconciled=False` reasons `CronJobNotFound`, `InvalidSchedule`, `UnsatisfiableSchedule` and `InvalidTimeZone`, and any reason a later release adds.

The alert has no `reason` label, because the reason can change while `Ready` stays False and a changed label set would restart the 10 minutes. Read the reason from the monitor (Quick triage, step 1).

Resolves about 3 minutes after the monitor recovers or its reason becomes one of the excluded ones.

User-visible impact: CronGuard is not measuring this CronJob's schedule. The CronJob is gone, or its schedule or time zone cannot be evaluated, so missed runs go unreported until the monitor is fixed.

## Quick triage (~2 min)

1. Read the reason and message of `Ready`; the message names the sub-condition it comes from:
   ```bash
   kubectl get cronjobmonitor <name> -n <ns> \
     -o jsonpath='{range .status.conditions[?(@.type=="Ready")]}{.reason}{": "}{.message}{"\n"}{end}'
   ```
   All conditions at once:
   ```bash
   kubectl get cronjobmonitor <name> -n <ns> -o json \
     | jq '.status.conditions[] | {type, status, reason, message, lastTransitionTime}'
   ```
2. Follow the entry for that reason under [Reconciler failures](#reconciler-failures-reconciledfalse).

## Common causes

- The CronJob named in `cronJobRef.name` was deleted or renamed, or the name has a typo (`CronJobNotFound`).
- The schedule cannot be evaluated: an `@every` interval, an expression the parser rejects (`InvalidSchedule`), or a date the calendar never has (`UnsatisfiableSchedule`).
- The time zone is not an IANA name (`InvalidTimeZone`).

## Remediation

### Reconciler failures (`Reconciled=False`)

The `reason` on the False `Reconciled` condition is one of these PascalCase strings (defined in `api/v1alpha1` as `Reason*` constants):

- `CronJobNotFound` — the referenced CronJob was deleted or the `cronJobRef.name` is wrong.
  ```bash
  kubectl get cronjob <ref-name> -n <ns>
  kubectl get cronjobmonitor <name> -n <ns> -o jsonpath='{.spec.cronJobRef}'
  ```
  Either restore the CronJob or fix `cronJobRef.name` on the monitor.
- `InvalidSchedule` — schedule expression no longer accepted by the parser. Check both the monitor and the CronJob (`CronJobMonitor.spec.schedule` overrides `CronJob.spec.schedule` when set):
  ```bash
  kubectl get cronjobmonitor <name> -n <ns> -o jsonpath='{.spec.schedule}'
  kubectl get cronjob <ref-name> -n <ns> -o jsonpath='{.spec.schedule}'
  ```
  CronGuard accepts standard 5-field cron with the robfig/cron v3 grammar, the fixed descriptors `@hourly`/`@daily`/`@weekly`/`@monthly`/`@yearly`, and inline `CRON_TZ=Region/City ...` prefixes.

  `@every <duration>`, which Kubernetes accepts in a CronJob, is rejected here on purpose. It is an interval counted from the previous run, not a grid of wall-clock times, so there is no expected start to compare a run against: missed runs and drift are not counted, failures and durations are. Fix the CronJob (`@every 30m` → `*/30 * * * *`) or remove the monitor.
- `UnsatisfiableSchedule` — the expression parses but matches no date on the calendar (`0 0 30 2 *`, `0 0 31 4 *`). The CronJob is not running and never will; correct the day-of-month for the month you meant.
- `InvalidTimeZone` — `spec.timeZone` (or the referenced CronJob's `spec.timeZone`) failed `time.LoadLocation`. Must be an IANA name (`America/New_York`, `Europe/Moscow`, `UTC`); abbreviations like `PST` are rejected.
  ```bash
  kubectl get cronjobmonitor <name> -n <ns> -o jsonpath='{.spec.timeZone}'
  kubectl get cronjob <ref-name> -n <ns> -o jsonpath='{.spec.timeZone}'
  ```

`CronJobSuspended` also sets `Reconciled=False` and `Ready=False`, but it does not page: the CronJob has `spec.suspend: true`, and CronGuard freezes the missed-run count until it is resumed. To find monitors whose CronJob is suspended:

```promql
cronguard_condition{type="Reconciled",reason="CronJobSuspended"} == 0
```

Resume with `kubectl patch cronjob <ref-name> -n <ns> --type=merge -p '{"spec":{"suspend":false}}'`.

CronGuard does not poll a monitor it cannot judge. It looks again when the monitor, its CronJob or one of its Jobs changes, so a fix is noticed at once, and until then `cronguard_reconcile_total` of that monitor stands still.
