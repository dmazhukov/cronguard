/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	"cmp"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/metrics"
)

// measuredSince is the moment ADR 0001 keeps in the Reconciled condition.
func measuredSince(st monitoringv1alpha1.CronJobMonitorStatus) time.Time {
	return meta.FindStatusCondition(st.Conditions, monitoringv1alpha1.ConditionReconciled).LastTransitionTime.Time
}

var _ = Describe("missed runs", func() {
	// What is known at 12:00 about a CronJob that should run every 5 minutes.
	// The monitor was created at 09:00; the 12:00 slot is still in grace.
	type evidence struct {
		cronJob         string // its schedule, if not that
		cronJobLast     string // its status.lastScheduleTime
		observedLast    string // the last run the operator saw
		monitorSchedule string
		monitorZone     string
	}
	DescribeTable("are counted from the latest evidence of a run",
		func(e evidence, want int) {
			cj, monitor := newCronJob(cmp.Or(e.cronJob, "*/5 * * * *")), newMonitor()
			cj.Status.LastScheduleTime, monitor.Status.LastScheduleTime = stamp(e.cronJobLast), stamp(e.observedLast)
			monitor.Spec.Schedule, monitor.Spec.TimeZone = e.monitorSchedule, e.monitorZone
			r := newRig(cj, monitor)
			st := r.at("12:00")
			Expect(st.MissedRuns).To(BeEquivalentTo(want))
			Expect(measuredSince(st)).To(BeTemporally("==", utc("09:00")), "looking at the monitor must not restart the count")
			Expect(r.at("12:05").MissedRuns).To(BeEquivalentTo(want + 1))
		},
		Entry("nothing ever ran", evidence{}, 35),
		Entry("it ran while the operator was down, and its Jobs are deleted", evidence{observedLast: "10:00", cronJobLast: "11:55"}, 0),
		Entry("it ran for a part of that time", evidence{observedLast: "10:00", cronJobLast: "11:45"}, 2),
		Entry("it stopped together with the operator", evidence{observedLast: "10:00", cronJobLast: "10:00"}, 23),
		Entry("the operator saw a later run", evidence{observedLast: "11:30", cronJobLast: "10:00"}, 5),
		Entry("the CronJob's time is in the future", evidence{observedLast: "10:00", cronJobLast: "12:10"}, 23),
		// The accepted limit in ADR 0001: one catch-up Job at 11:30 hides the
		// slots kube-controller-manager skipped before it.
		Entry("kube-controller-manager was down as well, and came back first", evidence{observedLast: "10:00", cronJobLast: "11:30"}, 5),
		Entry("the monitor repeats the CronJob's schedule", evidence{observedLast: "10:00", cronJobLast: "11:55", monitorSchedule: "*/5 * * * *"}, 0),
		Entry("the monitor has another schedule", evidence{cronJob: "0,30 * * * *", observedLast: "11:30", cronJobLast: "11:55", monitorSchedule: "*/5 * * * *"}, 5),
		// Even the same zone: see "What we deliberately excluded" in ADR 0001.
		Entry("the monitor has a time zone", evidence{observedLast: "10:00", cronJobLast: "11:55", monitorZone: "UTC"}, 23),
	)

	// The count starts again at the first reconcile after the repair, so the
	// slots between the two are not charged if the operator was down then.
	DescribeTable("leave out the time that could not be measured",
		func(breakIt func(*rig), reason, scheduleReason, message string) {
			r := hourly()
			r.setJob("late", succeeded("09:00:40", "09:05"))
			st := r.at("11:05")
			Expect(st.MissedRuns).To(BeEquivalentTo(2))
			Expect(st.ScheduleDriftSeconds).To(BeEquivalentTo(40))

			breakIt(r)
			st = r.at("12:30")
			Expect(verdict(st, monitoringv1alpha1.ConditionReconciled)).To(HavePrefix("False " + reason + ": " + message))
			Expect(verdict(st, monitoringv1alpha1.ConditionScheduleHealthy)).To(HavePrefix("Unknown " + scheduleReason + ": " + message))
			Expect(verdict(st, monitoringv1alpha1.ConditionSuccessHealthy)).To(HavePrefix("Unknown " + scheduleReason + ": " + message))
			Expect(verdict(st, monitoringv1alpha1.ConditionReady)).To(HavePrefix("False " + reason + ": Reconciled: " + message))
			Expect(st.NextExpectedTime).To(BeNil())
			Expect(r.wake).To(BeZero(), "the repair is an event")
			if reason == monitoringv1alpha1.ReasonCronJobSuspended {
				Expect(st.MissedRuns).To(BeEquivalentTo(2), "a pause freezes the numbers")
				Expect(st.ScheduleDriftSeconds).To(BeEquivalentTo(40))
			} else {
				Expect(st.MissedRuns).To(BeZero())
				Expect(st.ScheduleDriftSeconds).To(BeZero())
			}

			r.setCronJob()
			st = r.at("20:30:20")
			Expect(st.MissedRuns).To(BeZero())
			Expect(verdict(st, monitoringv1alpha1.ConditionReconciled)).To(HavePrefix("True ReconcileSuccess"))
			Expect(measuredSince(st)).To(BeTemporally("==", utc("20:30:20")))

			Expect(r.next().MissedRuns).To(BeEquivalentTo(1), "the 21:00 slot")
			Expect(r.clock.Now()).To(BeTemporally("==", utc("21:01:05")))
			Expect(r.counted()).To(BeEquivalentTo(2 + 1))
		},
		Entry("CronJob suspended", func(r *rig) { r.setCronJob(suspended) },
			monitoringv1alpha1.ReasonCronJobSuspended, monitoringv1alpha1.ReasonSuspended, "CronJob is suspended"),
		Entry("CronJob suspended, and its schedule does not parse", func(r *rig) { r.setCronJob(suspended, withSchedule("61 * * * *")) },
			monitoringv1alpha1.ReasonCronJobSuspended, monitoringv1alpha1.ReasonSuspended, "CronJob is suspended"),
		Entry("CronJob deleted, or not created yet", (*rig).deleteCronJob,
			monitoringv1alpha1.ReasonCronJobNotFound, monitoringv1alpha1.ReasonNoSchedule, `CronJob "nightly" not found in namespace "default"`),
		Entry("schedule that does not parse", func(r *rig) { r.setCronJob(withSchedule("61 * * * *")) },
			monitoringv1alpha1.ReasonInvalidSchedule, monitoringv1alpha1.ReasonInvalidSchedule, `schedule "61 * * * *" invalid: `),
		Entry("schedule that never fires", func(r *rig) { r.setCronJob(withSchedule("0 0 30 2 *")) },
			monitoringv1alpha1.ReasonUnsatisfiableSchedule, monitoringv1alpha1.ReasonUnsatisfiableSchedule, `schedule "0 0 30 2 *" matches no date`),
		Entry("time zone that does not exist", func(r *rig) { r.setCronJob(withZone("Mars/Olympus_Mons")) },
			monitoringv1alpha1.ReasonInvalidTimeZone, monitoringv1alpha1.ReasonInvalidTimeZone, `timeZone "Mars/Olympus_Mons" invalid: `),
	)

	DescribeTable("start from zero when the schedule changes",
		func(change func(*rig), want int) {
			r := hourly()
			Expect(r.at("11:05").MissedRuns).To(BeEquivalentTo(2))
			change(r)
			Expect(r.at("11:10").MissedRuns).To(BeZero(), "slots the new schedule had before the change were never due")
			Expect(r.at("13:05").MissedRuns).To(BeEquivalentTo(want))
			Expect(r.counted()).To(BeEquivalentTo(2 + want))
		},
		Entry("the CronJob's schedule", func(r *rig) { r.setCronJob(withSchedule("*/5 * * * *")) }, 22),
		Entry("the CronJob's time zone", func(r *rig) { r.setCronJob(withZone("Asia/Kolkata")) }, 2),
		Entry("the monitor's schedule", func(r *rig) {
			r.editMonitor(func(spec *monitoringv1alpha1.CronJobMonitorSpec) { spec.Schedule = "30 * * * *" })
		}, 2),
	)

	It("are counted from now when the last leader's clock ran ahead", func() {
		r := hourly()
		r.setCronJob(suspended)
		r.at("15:00")
		r.setCronJob()
		r.at("15:01")

		Expect(measuredSince(r.at("10:30"))).To(BeTemporally("==", utc("10:30")))
		Expect(r.at("12:05").MissedRuns).To(BeEquivalentTo(2))
	})

	It("are counted from now when it saw a run with that clock", func() {
		r := hourly()
		r.setJob("a", succeeded("15:00", "15:10"))
		r.at("15:11")
		r.deleteJob("a")

		st := r.at("10:30")
		Expect(st.LastScheduleTime).To(BeNil())
		Expect(st.LastSuccessTime).To(BeNil())
		Expect(measuredSince(st)).To(BeTemporally("==", utc("10:30")))
		Expect(r.at("12:05").MissedRuns).To(BeEquivalentTo(2))
	})

	It("are not counted from before the CronJob was created", func() {
		cj := newCronJob("0 * * * *")
		cj.CreationTimestamp = *stamp("15:30")
		r := newRig(cj, newMonitor())
		Expect(r.at("11:05").MissedRuns).To(BeEquivalentTo(2), "a creation in the future says nothing")
		st := r.at("16:30")
		Expect(st.MissedRuns).To(BeEquivalentTo(1), "nobody saw that there was no CronJob until 15:30")
		Expect(verdict(st, monitoringv1alpha1.ConditionSuccessHealthy)).To(HaveSuffix("due by 2050-06-01T20:01:00Z"))
	})

	It("are counted although a run claims to have started in the future", func() {
		r := hourly()
		r.setJob("a", running("2050-06-02 09:00"))
		Expect(r.at("12:30").MissedRuns).To(BeEquivalentTo(3))
	})

	// A missed run is no event. Only the wake-up that the reconcile before it
	// asked for can find it.
	DescribeTable("are found as soon as their grace period ends",
		func(schedule string, grace int32, lastRun, start, first, second string) {
			cj, monitor := newCronJob(schedule), newMonitor()
			cj.Status.LastScheduleTime = stamp(lastRun)
			monitor.Spec.GracePeriodSeconds = grace
			r := newRig(cj, monitor)
			Expect(r.at(start).MissedRuns).To(BeZero())
			for i, want := range []string{first, second} {
				Expect(r.next().MissedRuns).To(BeEquivalentTo(i + 1))
				Expect(r.clock.Now()).To(BeTemporally("==", utc(want)))
				Expect(r.counted()).To(BeEquivalentTo(i + 1))
			}
		},
		Entry("hourly", "0 * * * *", int32(60), "", "09:30", "10:01:05", "11:01:05"),
		Entry("hourly, just after a run", "0 * * * *", int32(60), "10:00", "10:00:10", "11:01:05", "12:01:05"),
		Entry("without grace", "0 * * * *", int32(0), "", "09:30", "10:00:05", "11:00:05"),
		Entry("daily", "0 3 * * *", int32(60), "", "09:30", "2050-06-02 03:01:05", "2050-06-03 03:01:05"),
		Entry("grace longer than the period", "*/15 * * * *", int32(1200), "", "09:01", "09:35:05", "09:50:05"),
		Entry("never more often than once a minute", "* * * * *", int32(0), "", "09:00:30", "09:01:30", "09:02:30"),
	)

	DescribeTable("are neither lost nor counted twice when a call to the API server fails",
		func(call string) {
			r := hourly()
			r.setJob("a", running("09:00"))
			before := r.at("09:30")

			r.fails[call] = errors.New("API server down")
			Expect(r.try("11:05")).To(MatchError(ContainSubstring("API server down")))
			Expect(r.wake).To(BeZero())
			Expect(r.status()).To(Equal(before))
			Expect(r.emitted()).To(BeEmpty())
			Expect(r.counted()).To(BeZero())

			delete(r.fails, call)
			for range 2 {
				Expect(r.at("11:06").MissedRuns).To(BeEquivalentTo(2))
				Expect(r.counted()).To(BeEquivalentTo(2))
			}
		},
		Entry("reading the monitor", "*v1alpha1.CronJobMonitor"),
		Entry("reading the CronJob", "*v1.CronJob"),
		Entry("listing its Jobs", "*v1.JobList"),
		Entry("writing the status", "status"),
	)

	It("are counted once after a series of conflicts", func() {
		r := hourly()
		r.at("09:30")
		r.fails["status"] = apierrors.NewConflict(schema.GroupResource{}, monitorName, errors.New("stale read"))
		for _, t := range []string{"10:05", "11:05", "12:05"} {
			Expect(r.try(t)).To(Succeed())
			Expect(r.wake).To(Equal(time.Second))
			Expect(r.counted()).To(BeZero())
		}
		delete(r.fails, "status")
		r.at("12:05:01")
		Expect(r.counted()).To(BeEquivalentTo(3))
	})

	// rate() takes the first sample of a series as its start, so a miss in
	// the reconcile that creates the series would never be seen.
	It("have a series from the first measurement until the monitor is deleted", func() {
		dropSeries := func() bool { return metrics.MissedRunsTotal.DeleteLabelValues(ns, monitorName) }
		r := hourly()
		r.setCronJob(suspended)
		r.at("09:10")
		Expect(dropSeries()).To(BeFalse(), "nothing is measured yet")

		r.setCronJob()
		r.fails["status"] = errors.New("API server down")
		Expect(r.try("09:20")).NotTo(Succeed())
		Expect(dropSeries()).To(BeTrue(), "the next reconcile may already count a miss")

		delete(r.fails, "status")
		r.at("09:30")
		Expect(r.store.Delete(ctx, newMonitor())).To(Succeed())
		Expect(r.try("09:40")).To(Succeed())
		Expect(dropSeries()).To(BeFalse())
	})
})
