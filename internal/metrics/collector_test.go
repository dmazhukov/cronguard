package metrics_test

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/metrics"
)

// full has a value for every metric, new was not reconciled yet: nothing
// happened (0), and what is not known has no series.
func TestCollector(t *testing.T) {
	at := func(unix int64) *metav1.Time { return &metav1.Time{Time: time.Unix(unix, 0)} }
	full := &monitoringv1alpha1.CronJobMonitor{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "full"},
		Spec:       monitoringv1alpha1.CronJobMonitorSpec{CronJobRef: monitoringv1alpha1.CronJobReference{Name: "a"}},
		Status: monitoringv1alpha1.CronJobMonitorStatus{
			LastSuccessTime: at(1), LastFailureTime: at(2), LastScheduleTime: at(3), NextExpectedTime: at(4),
			ConsecutiveFailures: 5, MissedRuns: 6, ScheduleDriftSeconds: 7,
			RecentExecutions: []monitoringv1alpha1.ExecutionRecord{
				{Phase: monitoringv1alpha1.ExecutionPhaseRunning},
				{Phase: monitoringv1alpha1.ExecutionPhaseSucceeded, StartTime: *at(20), EndTime: at(29), DurationSeconds: ptr.To(int32(9))},
				{Phase: monitoringv1alpha1.ExecutionPhaseFailed, StartTime: *at(10), EndTime: at(90), DurationSeconds: ptr.To(int32(80))},
			},
			Conditions: []metav1.Condition{
				{Type: "ScheduleHealthy", Status: metav1.ConditionTrue, Reason: "OnSchedule"},
				{Type: "ExecutionHealthy", Status: metav1.ConditionFalse, Reason: "ConsecutiveFailures"},
				{Type: "DurationHealthy", Status: metav1.ConditionUnknown, Reason: "CheckDisabled"},
			},
		},
	}
	unreconciled := &monitoringv1alpha1.CronJobMonitor{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "new"},
		Spec:       monitoringv1alpha1.CronJobMonitorSpec{CronJobRef: monitoringv1alpha1.CronJobReference{Name: "b"}},
	}
	scheme := runtime.NewScheme()
	if err := monitoringv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	collector := metrics.NewCollector(fake.NewClientBuilder().WithScheme(scheme).WithObjects(full, unreconciled).Build())

	want := `
# HELP cronguard_condition Condition value: 1 (True), 0 (False), -1 (Unknown)
# TYPE cronguard_condition gauge
cronguard_condition{cronjob="a",name="full",namespace="ns",reason="OnSchedule",type="ScheduleHealthy"} 1
cronguard_condition{cronjob="a",name="full",namespace="ns",reason="ConsecutiveFailures",type="ExecutionHealthy"} 0
cronguard_condition{cronjob="a",name="full",namespace="ns",reason="CheckDisabled",type="DurationHealthy"} -1
# HELP cronguard_consecutive_failures Consecutive failed runs
# TYPE cronguard_consecutive_failures gauge
cronguard_consecutive_failures{cronjob="a",name="full",namespace="ns"} 5
cronguard_consecutive_failures{cronjob="b",name="new",namespace="ns"} 0
# HELP cronguard_last_duration_seconds Duration of the last finished Job in seconds, succeeded or failed
# TYPE cronguard_last_duration_seconds gauge
cronguard_last_duration_seconds{cronjob="a",name="full",namespace="ns"} 80
# HELP cronguard_last_failure_timestamp_seconds Unix time of last failed Job; 0 if never
# TYPE cronguard_last_failure_timestamp_seconds gauge
cronguard_last_failure_timestamp_seconds{cronjob="a",name="full",namespace="ns"} 2
cronguard_last_failure_timestamp_seconds{cronjob="b",name="new",namespace="ns"} 0
# HELP cronguard_last_schedule_timestamp_seconds Unix time of last Job start (success or failure)
# TYPE cronguard_last_schedule_timestamp_seconds gauge
cronguard_last_schedule_timestamp_seconds{cronjob="a",name="full",namespace="ns"} 3
cronguard_last_schedule_timestamp_seconds{cronjob="b",name="new",namespace="ns"} 0
# HELP cronguard_last_success_timestamp_seconds Unix time of last successful Job; 0 if never
# TYPE cronguard_last_success_timestamp_seconds gauge
cronguard_last_success_timestamp_seconds{cronjob="a",name="full",namespace="ns"} 1
cronguard_last_success_timestamp_seconds{cronjob="b",name="new",namespace="ns"} 0
# HELP cronguard_missed_runs Count of consecutive missed runs
# TYPE cronguard_missed_runs gauge
cronguard_missed_runs{cronjob="a",name="full",namespace="ns"} 6
cronguard_missed_runs{cronjob="b",name="new",namespace="ns"} 0
# HELP cronguard_next_expected_timestamp_seconds Unix time of next expected run
# TYPE cronguard_next_expected_timestamp_seconds gauge
cronguard_next_expected_timestamp_seconds{cronjob="a",name="full",namespace="ns"} 4
# HELP cronguard_running_jobs Running Jobs in status.recentExecutions
# TYPE cronguard_running_jobs gauge
cronguard_running_jobs{cronjob="a",name="full",namespace="ns"} 1
cronguard_running_jobs{cronjob="b",name="new",namespace="ns"} 0
# HELP cronguard_schedule_drift_seconds Drift of the most recent run in seconds
# TYPE cronguard_schedule_drift_seconds gauge
cronguard_schedule_drift_seconds{cronjob="a",name="full",namespace="ns"} 7
cronguard_schedule_drift_seconds{cronjob="b",name="new",namespace="ns"} 0
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(want)); err != nil {
		t.Fatal(err)
	}
}
