package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Result labels for ReconcileTotal.
const (
	ResultSuccess = "success"
	ResultError   = "error"
	ResultRequeue = "requeue"
)

// ReconcileTotal counts reconcile invocations per outcome.
var ReconcileTotal = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "cronguard_reconcile_total",
		Help: "Reconcile invocations per outcome",
	},
	[]string{"namespace", "name", "result"},
)

// ReconcileDurationSeconds observes reconcile latency.
var ReconcileDurationSeconds = prometheus.NewHistogram(
	prometheus.HistogramOpts{
		Name:    "cronguard_reconcile_duration_seconds",
		Help:    "Reconcile latency",
		Buckets: prometheus.DefBuckets,
	},
)

// MissedRunsTotal accumulates missed runs for the burn-rate alerts. It has no
// cronjob label: Forget would not know it once the monitor is gone.
var MissedRunsTotal = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "cronguard_missed_runs_total",
		Help: "Total number of missed runs observed since process start",
	},
	[]string{"namespace", "name"},
)

// MustRegister registers the reconcile counters with the given registry.
// Safe to call once during manager bootstrap.
func MustRegister(reg prometheus.Registerer) {
	reg.MustRegister(ReconcileTotal, ReconcileDurationSeconds, MissedRunsTotal)
}

// Forget drops the series of a deleted monitor.
func Forget(namespace, name string) {
	monitor := prometheus.Labels{"namespace": namespace, "name": name}
	ReconcileTotal.DeletePartialMatch(monitor)
	MissedRunsTotal.Delete(monitor)
}
