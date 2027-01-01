# CronGuardConsecutiveFailures

## Symptom

Alert fires when `cronguard_condition{type="ExecutionHealthy"} == 0` for at least 5 minutes. The CronJob has produced `consecutiveFailures >= maxConsecutiveFailures` failed runs in a row with no intervening success.

Resolves about 3 minutes after the monitor recovers.

User-visible impact: the workload's output is stale and getting staler with every slot. Alerts that depend on this Job's freshness will start to fire downstream.

## Quick triage (~2 min)

1. Find the recent Jobs, their status and their images:
   ```bash
   kubectl get jobs -n <ns> -o wide --sort-by=.metadata.creationTimestamp \
     | grep -E '^(NAME|<ref-name>-)'
   ```
   The latest `Failed` one is `<job>` below. If it runs another image than the last `Complete` one, suspect the deploy first.
2. Latest pod logs — almost always tell you the failure mode:
   ```bash
   kubectl logs -n <ns> -l job-name=<job> --tail=200 --all-containers
   ```
3. Pod status reasons (look for `OOMKilled`, `Error`, `ImagePullBackOff`, `CreateContainerConfigError`):
   ```bash
   kubectl describe pod -n <ns> -l job-name=<job> \
     | grep -E "Reason:|Exit Code:|Last State:"
   ```
4. No pods found? Kubernetes deletes the pods still active when a Job fails: always with `restartPolicy: OnFailure`, and when `activeDeadlineSeconds` runs out. Their events stay for an hour:
   ```bash
   kubectl events -n <ns> --types=Warning | grep <job>
   ```
   For the logs, repeat steps 2 and 3 on the next run before it fails.
5. Look at CronGuard's view of the streak:
   ```bash
   kubectl get cronjobmonitor <name> -n <ns> -o json \
     | jq '.status | {consecutiveFailures, lastFailureTime, recentExecutions, conditions}'
   ```

## Common causes

- A recent deploy of the Job's image regressed the workload.
- An external dependency (DB, internal API, queue, third-party partner) is degraded or down.
- Secret or ConfigMap drift — wrong credentials, missing env var, expired token.
- OOMKill: pod's memory limit is too low for current workload.
- Image pull failure: registry rate limiting, deleted tag, expired pull secret.
- Schema or migration mismatch: DB schema changed but the Job's code did not (or vice versa).
- On Kubernetes 1.31 and later (fixed in 1.34.10, 1.35.7, 1.36.3 and 1.37.0) a Job with several pods can fail up to about ten minutes late, and this alert with it ([kubernetes#139457](https://github.com/kubernetes/kubernetes/pull/139457)).

## Remediation

### Recent regression — roll back

If the failures began with a new image, restore the one of the last `Complete` Job (step 1). Re-apply the prior CronJob spec from your manifest source of truth (Argo CD, Flux, Helm, kustomize), or pin the image directly as a stop-gap:

```bash
kubectl set image cronjob/<ref-name> -n <ns> <container-name>=<previous-image>
```

Then trigger a one-off run to validate:

```bash
kubectl create job <ref-name>-manual-$(date +%s) -n <ns> --from=cronjob/<ref-name>
```

### Dependency outage

Call the dependency from a pod in the same namespace, with the Job's service account:

```bash
kubectl run -n <ns> debug --rm -it --restart=Never \
  --image=curlimages/curl --overrides='{"spec":{"serviceAccountName":"<sa-name>"}}' \
  -- curl -v http://<dependency>:<port>/health
```

If the dependency owner is on call, hand off; otherwise temporarily silence this alert in Alertmanager until they recover.

### Credential / config drift

Inspect what the pod actually got:

```bash
kubectl get pod -n <ns> -l job-name=<job> -o jsonpath='{.items[0].spec.containers[0].env}' | jq
kubectl get secret -n <ns> <secret-name> -o jsonpath='{.data}' | jq 'keys'
```

Rotate the offending secret and trigger a retry:

```bash
kubectl patch secret <secret-name> -n <ns> -p '{"stringData":{"<key>":"<new-value>"}}'
kubectl create job <ref-name>-manual-$(date +%s) -n <ns> --from=cronjob/<ref-name>
```

### OOMKill

Step 3 shows `OOMKilled`, sometimes only `Error` with exit code 137. Raise the memory in the CronJob's pod template:

```bash
kubectl set resources cronjob/<ref-name> -n <ns> -c <container-name> \
  --limits=memory=<new-limit> --requests=memory=<new-request>
```

### Image pull failure

Such a Job fails only when its `activeDeadlineSeconds` runs out; the events of step 4 hold the registry's answer. For a private registry, refresh the imagePullSecret (this replaces the whole secret, with every registry in it):

```bash
kubectl create secret docker-registry <pullsecret> -n <ns> \
  --docker-server=<server> --docker-username=<user> --docker-password=<pw> \
  --dry-run=client -o yaml | kubectl apply -f -
```

### Schema / migration mismatch

If the dependency is your DB and the failure log shows column-not-found / type-mismatch errors, the Job and the schema are at different versions. Either roll the schema forward or roll the Job's image back; do not leave them divergent.
