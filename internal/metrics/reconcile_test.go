package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestForgetDropsEverySeriesOfTheMonitor(t *testing.T) {
	for _, name := range []string{"gone", "stays"} {
		ReconcileTotal.WithLabelValues("ns", name, ResultSuccess).Inc()
		ReconcileTotal.WithLabelValues("ns", name, ResultError).Inc()
		MissedRunsTotal.WithLabelValues("ns", name).Inc()
	}
	Forget("ns", "gone")
	for _, c := range []struct {
		vec  prometheus.Collector
		want int
	}{{ReconcileTotal, 2}, {MissedRunsTotal, 1}} {
		if got := testutil.CollectAndCount(c.vec); got != c.want {
			t.Errorf("%T: %d series left, want the %d of the other monitor", c.vec, got, c.want)
		}
	}
}
