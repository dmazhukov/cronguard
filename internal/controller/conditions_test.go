/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	"errors"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus/testutil"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"

	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/metrics"
)

// withRuns has a history, newest first: in "R F3 S600" a run is going on, the
// one before it failed after 3 seconds and the first succeeded after 600.
func withRuns(runs string) *monitoringv1alpha1.CronJobMonitor {
	monitor := newMonitor()
	for i, run := range strings.Fields(runs) {
		start := metav1.NewTime(utc("09:00").Add(-time.Duration(i) * time.Hour))
		rec := monitoringv1alpha1.ExecutionRecord{JobName: run, StartTime: start, Phase: map[byte]monitoringv1alpha1.ExecutionPhase{
			'R': monitoringv1alpha1.ExecutionPhaseRunning,
			'F': monitoringv1alpha1.ExecutionPhaseFailed,
			'S': monitoringv1alpha1.ExecutionPhaseSucceeded,
		}[run[0]]}
		if took, err := strconv.ParseInt(run[1:], 10, 32); err == nil {
			rec.DurationSeconds = ptr.To(int32(took))
		}
		monitor.Status.RecentExecutions = append(monitor.Status.RecentExecutions, rec)
	}
	return monitor
}

var _ = Describe("conditions", func() {
	DescribeTable("ScheduleHealthy", func(missed int, want string) {
		monitor := newMonitor()
		monitor.Status.MissedRuns = int32(missed)
		evaluateScheduleHealthy(monitor, newCronJob("0 * * * *"))
		Expect(verdict(monitor.Status, monitoringv1alpha1.ConditionScheduleHealthy)).To(Equal(want))
	},
		Entry(nil, 1, "True OnSchedule: 1 missed runs, below the threshold of 2"),
		Entry(nil, 2, "False ScheduleMissed: 2 missed runs (threshold 2)"),
		Entry(nil, 3, "False ScheduleMissed: 3 missed runs (threshold 2)"),
	)

	DescribeTable("ExecutionHealthy", func(runs string, failures int, want string) {
		monitor := withRuns(runs)
		evaluateExecutionHealthy(monitor, nil)
		Expect(monitor.Status.ConsecutiveFailures).To(BeEquivalentTo(failures))
		Expect(verdict(monitor.Status, monitoringv1alpha1.ConditionExecutionHealthy)).To(Equal(want))
	},
		Entry(nil, "", 0, "Unknown NoRuns: no completed runs observed yet"),
		Entry(nil, "R", 0, "Unknown NoRuns: no completed runs observed yet"),
		Entry(nil, "S F F", 0, "True RecentSuccess: last completed run succeeded"),
		Entry(nil, "F S F", 1, "True RecentSuccess: 1 consecutive failures, below the threshold of 2"),
		Entry(nil, "F F S", 2, "False ConsecutiveFailures: 2 consecutive failures (threshold 2)"),
		Entry(nil, "R F R F F", 3, "False ConsecutiveFailures: 3 consecutive failures (threshold 2)"),
	)

	DescribeTable("DurationHealthy", func(runs string, budget int32, want string) {
		monitor := withRuns(runs)
		if budget > 0 {
			monitor.Spec.MaxDurationSeconds = &budget
		}
		evaluateDurationHealthy(monitor, nil, utc("09:00"))
		Expect(verdict(monitor.Status, monitoringv1alpha1.ConditionDurationHealthy)).To(Equal(want))
	},
		Entry(nil, "S600", int32(0), "Unknown CheckDisabled: maxDurationSeconds is unset"),
		Entry(nil, "R", int32(600), "Unknown NoRuns: no completed runs observed yet"),
		Entry(nil, "R S600 S601", int32(600), "True WithinBudget: S600 took 600s (budget 600s)"),
		Entry(nil, "S601 S600", int32(600), "False DurationExceeded: S601 took 601s (budget 600s)"),
		// A quick failure does not tell how long the work takes.
		Entry(nil, "F3", int32(600), "Unknown NoRuns: no completed runs observed yet"),
		Entry(nil, "F3 S601", int32(600), "False DurationExceeded: S601 took 601s (budget 600s)"),
		// activeDeadlineSeconds may equal the budget.
		Entry(nil, "F600 S10", int32(600), "False DurationExceeded: F600 took 600s (budget 600s)"),
		Entry(nil, "F601 S10", int32(600), "False DurationExceeded: F601 took 601s (budget 600s)"),
	)

	const t, f, u = metav1.ConditionTrue, metav1.ConditionFalse, metav1.ConditionUnknown
	DescribeTable("Ready repeats the first False condition, else the first Unknown one",
		func(reconciled, schedule, execution, success, duration metav1.ConditionStatus, want string) {
			monitor := newMonitor()
			setCondition(monitor, monitoringv1alpha1.ConditionDurationHealthy, duration, "D", "duration")
			setCondition(monitor, monitoringv1alpha1.ConditionSuccessHealthy, success, "N", "success")
			setCondition(monitor, monitoringv1alpha1.ConditionExecutionHealthy, execution, "E", "execution")
			setCondition(monitor, monitoringv1alpha1.ConditionScheduleHealthy, schedule, "S", "schedule")
			setCondition(monitor, monitoringv1alpha1.ConditionReconciled, reconciled, "R", "reconciled")
			evaluateReady(monitor)
			Expect(verdict(monitor.Status, monitoringv1alpha1.ConditionReady)).To(Equal(want))
		},
		Entry(nil, t, t, t, t, t, "True AllChecksPass: all SLO checks pass"),
		Entry(nil, t, t, u, t, u, "Unknown E: ExecutionHealthy: execution"),
		Entry(nil, t, u, t, t, f, "False D: DurationHealthy: duration"),
		Entry(nil, t, t, t, f, f, "False N: SuccessHealthy: success"),
		Entry(nil, t, t, f, f, f, "False E: ExecutionHealthy: execution"),
		Entry(nil, t, f, f, f, f, "False S: ScheduleHealthy: schedule"),
		Entry(nil, f, u, f, u, f, "False R: Reconciled: reconciled"),
	)

	DescribeTable("name the Job that holds back the next runs",
		func(policy batchv1.ConcurrencyPolicy, active string, job batchv1.JobStatus, want string) {
			cj := newCronJob("0 * * * *")
			cj.Spec.ConcurrencyPolicy, cj.Status.Active = policy, []corev1.ObjectReference{{Name: active}}
			r := newRig(cj, newMonitor())
			r.setJob("a", job)
			Expect(verdict(r.at("11:05"), monitoringv1alpha1.ConditionScheduleHealthy)).To(Equal("False ScheduleMissed: 2 missed runs (threshold 2)" + want))
		},
		Entry(nil, batchv1.ForbidConcurrent, "a", running("09:00"), ": concurrencyPolicy is Forbid and Job a is active"),
		Entry("none under Allow", batchv1.AllowConcurrent, "a", running("09:00"), ""),
		Entry("not one that has ended", batchv1.ForbidConcurrent, "a", succeeded("09:00", "09:10"), ""),
		Entry("not one started by hand", batchv1.ForbidConcurrent, "b", running("09:00"), ""),
	)

	It("tell why the last run failed while its Job exists", func() {
		r := hourly()
		for _, name := range []string{"09", "10"} {
			status := failed(name+":00", name+":10")
			status.Conditions[0].Reason = "Reason" + name
			r.setJob(name, status)
		}
		Expect(verdict(r.at("10:11"), monitoringv1alpha1.ConditionExecutionHealthy)).To(Equal(
			"False ConsecutiveFailures: 2 consecutive failures (threshold 2): 10 failed with Reason10"))
		for _, gone := range []func(){
			func() { r.setJob("10", running("10:00")) }, // a stale read
			func() { r.deleteJob("10") },
		} {
			gone()
			Expect(verdict(r.at("10:12"), monitoringv1alpha1.ConditionExecutionHealthy)).To(Equal(
				"False ConsecutiveFailures: 2 consecutive failures (threshold 2)"))
		}
	})

	It("carry the generation they were computed for", func() {
		r := hourly()
		r.editMonitor(func(spec *monitoringv1alpha1.CronJobMonitorSpec) { spec.AlertAfterMissedRuns = 3 })
		st := r.at("09:30")
		Expect(st.ObservedGeneration).To(BeEquivalentTo(2))
		Expect(st.Conditions).To(And(HaveLen(6), HaveEach(HaveField("ObservedGeneration", BeEquivalentTo(2)))))
	})
})

var _ = Describe("events", func() {
	It("tell what turned False, once, and that the CronJob is readable again", func() {
		r := hourly()
		r.at("10:05")
		Expect(r.emitted()).To(BeEmpty())
		r.at("11:05")
		Expect(r.emitted()).To(Equal([]string{"Warning ScheduleMissed 2 missed runs (threshold 2)"}))
		r.at("12:05")
		Expect(r.emitted()).To(BeEmpty())
		r.setJob("a", running("13:00"))
		r.at("13:05")
		Expect(r.emitted()).To(BeEmpty(), "ScheduleHealthy is True again")

		r.setCronJob(suspended)
		r.at("13:10")
		Expect(r.emitted()).To(Equal([]string{"Warning CronJobSuspended CronJob is suspended"}))
		r.deleteCronJob()
		r.at("13:15")
		Expect(r.emitted()).To(Equal([]string{`Warning CronJobNotFound CronJob "nightly" not found in namespace "default"`}))
		r.setCronJob()
		r.at("13:20")
		Expect(r.emitted()).To(Equal([]string{"Normal ReconcileSuccess CronJob resolved, schedule parsed"}))
	})

	It("tell once that the monitor's own schedule, not the CronJob's, is in effect", func() {
		monitor := newMonitor()
		monitor.Spec.Schedule = "30 * * * *"
		r := newRig(newCronJob("0 * * * *"), monitor)
		mismatch := `Warning ScheduleMismatch spec.schedule "30 * * * *" differs from CronJob.spec.schedule "0 * * * *"; SLO computed against spec.schedule`
		r.deleteCronJob()
		r.at("09:10")
		Expect(r.emitted()).NotTo(ContainElement(mismatch), "there is nothing to differ from yet")
		r.setCronJob()
		r.at("09:11")
		Expect(r.emitted()).To(ContainElement(mismatch))
		r.editMonitor(func(spec *monitoringv1alpha1.CronJobMonitorSpec) { spec.GracePeriodSeconds = 30 })
		r.at("09:12")
		Expect(r.emitted()).To(BeEmpty())
		r.editMonitor(func(spec *monitoringv1alpha1.CronJobMonitorSpec) { spec.Schedule = "0 * * * *" })
		r.at("09:13")
		Expect(r.emitted()).To(BeEmpty())
	})
})

// At 12:00 UTC, for a CronJob that runs at 9.
var _ = DescribeTable("the schedule comes from the monitor, else from the CronJob, else it is in UTC",
	func(cronJobZone, schedule, zone, wantSchedule, wantZone, next string) {
		cj, monitor := newCronJob("0 9 * * *"), newMonitor()
		if cronJobZone != "" {
			cj.Spec.TimeZone = &cronJobZone
		}
		monitor.Spec.Schedule, monitor.Spec.TimeZone = schedule, zone
		st := newRig(cj, monitor).at("12:00")
		Expect(st.ResolvedSchedule).To(HaveValue(Equal(wantSchedule)))
		Expect(st.ResolvedTimeZone).To(HaveValue(Equal(wantZone)))
		Expect(st.NextExpectedTime).To(beAt(next))
	},
	Entry(nil, "", "", "", "0 9 * * *", "UTC", "2050-06-02 09:00:00"),
	Entry(nil, "Europe/Moscow", "", "", "0 9 * * *", "Europe/Moscow", "2050-06-02 06:00:00"),
	Entry(nil, "Europe/Moscow", "", "America/New_York", "0 9 * * *", "America/New_York", "13:00"),
	Entry(nil, "", "0 14 * * *", "", "0 14 * * *", "UTC", "14:00"),
)

var _ = It("reconciles are counted by outcome and timed", func() {
	timed := func() float64 { return gathered(ctrlmetrics.Registry, "cronguard_reconcile_duration_seconds") }
	r := hourly()
	before := timed()
	for outcome, err := range map[string]error{
		metrics.ResultSuccess: nil,
		metrics.ResultRequeue: apierrors.NewConflict(schema.GroupResource{}, monitorName, errors.New("stale read")),
		metrics.ResultError:   errors.New("API server down"),
	} {
		r.fails["status"] = err
		_ = r.try("09:30")
		Expect(testutil.ToFloat64(metrics.ReconcileTotal.WithLabelValues(ns, monitorName, outcome))).To(BeEquivalentTo(1), outcome)
	}
	Expect(timed() - before).To(BeNumerically(">=", 3))
})
