#!/usr/bin/env bash
# Checks the default alerts: config/prometheus/rules.yaml must match what the
# chart renders, and the rules must pass the promtool tests in rules_test.yaml.
# Needs promtool, helm and yq (mikefarah v4).
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# promtool reads bare rule groups, not the PrometheusRule around them.
render_chart() {
  helm template cronguard "$root/charts/cronguard" --set prometheusRule.enabled=true "$@" \
    --show-only templates/prometheusrule.yaml | yq '.spec' -
}

render_chart > "$work/rules.yaml"
# With the chart's ServiceMonitor, CronGuardOperatorDown also matches on the
# release namespace: that render is only syntax-checked.
render_chart --set serviceMonitor.enabled=true > "$work/servicemonitor.yaml"
yq '.spec' "$root/config/prometheus/kube-job-failed.yaml" > "$work/kube-job-failed.yaml"
promtool check rules "$work/rules.yaml" "$work/servicemonitor.yaml" "$work/kube-job-failed.yaml"

if ! diff -u <(yq -o=json '.spec' "$root/config/prometheus/rules.yaml") <(yq -o=json "$work/rules.yaml"); then
  echo "config/prometheus/rules.yaml is stale; run make sync-rules" >&2
  exit 1
fi

cp "$here/rules_test.yaml" "$work/"
promtool test rules "$work/rules_test.yaml"
