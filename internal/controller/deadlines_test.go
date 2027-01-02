/*
Copyright 2027 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/utils/ptr"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
)

// Nothing happens in the cluster when a run hangs or a success stays away, so
// these specs look only when the last reconcile asked for it, see rig.next.
var _ = Describe("a run that does not end", func() {
	withBudget := func(seconds int32) *rig {
		monitor := newMonitor()
		monitor.Spec.MaxDurationSeconds = &seconds
		return newRig(newCronJob("0 * * * *"), monitor)
	}
	duration := func(st monitoringv1alpha1.CronJobMonitorStatus) string {
		return verdict(st, monitoringv1alpha1.ConditionDurationHealthy)
	}

	DescribeTable("is reported as soon as its budget is used up",
		func(breakIt func(*rig)) {
			r := withBudget(600)
			r.setJob("a", succeeded("08:00", "08:05"))
			r.setJob("b", running("09:00"))
			breakIt(r)
			Expect(duration(r.at("09:00:01"))).To(Equal("True WithinBudget: a took 300s (budget 600s)"))
			r.emitted()
			st := r.next()
			Expect(r.clock.Now()).To(BeTemporally("==", utc("09:10:05")))
			hung := "b is still running, started at 2050-06-01T09:00:00Z (budget 600s)"
			Expect(duration(st)).To(Equal("False StillRunning: " + hung))
			Expect(r.wake).NotTo(Equal(minRequeue), "a deadline that has passed is no reason to look again")
			Expect(r.emitted()).To(Equal([]string{"Warning StillRunning " + hung}))

			r.setJob("b", failed("09:00", "09:20"))
			Expect(duration(r.at("09:20:01"))).To(Equal("False DurationExceeded: b took 1200s (budget 600s)"))
		},
		Entry("CronJob as it should be", func(*rig) {}),
		Entry("CronJob suspended", func(r *rig) { r.setCronJob(suspended) }),
		Entry("schedule that does not parse", func(r *rig) { r.setCronJob(withSchedule("61 * * * *")) }),
		Entry("schedule that never fires", func(r *rig) { r.setCronJob(withSchedule("0 0 30 2 *")) }),
	)

	It("is the oldest one that runs, and is forgotten with its Job", func() {
		r := withBudget(7200)
		r.setJob("a-queued", batchv1.JobStatus{}) // created at 08:59:58
		suspended := newJob("a-suspended", r.cronJob)
		suspended.Spec.Suspend, suspended.Status = ptr.To(true), running("08:00")
		Expect(r.store.Create(ctx, suspended)).To(Succeed())
		r.setJob("young", running("11:00"))
		r.setJob("old", running("09:00"))
		r.setJob("middle", running("10:00"))
		Expect(duration(r.at("11:00"))).To(HavePrefix("Unknown NoRuns"), "exactly the budget is allowed")
		Expect(duration(r.at("11:00:01"))).To(HavePrefix("False StillRunning: old "))
		r.deleteJob("old")
		Expect(duration(r.at("11:30"))).To(HavePrefix("Unknown NoRuns"))
		Expect(duration(r.next())).To(HavePrefix("False StillRunning: middle "))
		Expect(r.clock.Now()).To(BeTemporally("==", utc("12:00:05")))
	})
})

var _ = Describe("SuccessHealthy", func() {
	success := func(st monitoringv1alpha1.CronJobMonitorStatus) string {
		return verdict(st, monitoringv1alpha1.ConditionSuccessHealthy)
	}

	type spec = monitoringv1alpha1.CronJobMonitorSpec
	// Each hour a run starts on time and replaces the one before, so nothing is
	// missed and nothing fails. The monitor is from 09:00.
	DescribeTable("turns False when too many runs in a row did not succeed",
		func(edit func(*spec), lastSuccess, due, want string) {
			cj, monitor := newCronJob("0 * * * *"), newMonitor()
			cj.Status.LastSuccessfulTime = stamp(lastSuccess)
			edit(&monitor.Spec)
			r := newRig(cj, monitor)
			for _, start := range []string{"10:00", "11:00", "12:00", "13:00", "14:00"} {
				if utc(start).After(utc(due)) {
					break
				}
				r.setJob("run", running(start))
				Expect(success(r.at(start))).To(Equal("True OnSchedule: the next success is due by 2050-06-01T" + due + "Z"))
			}
			for r.clock.Now().Before(utc(due)) {
				r.next()
			}
			st := r.status()
			Expect(r.clock.Now()).To(BeTemporally("==", utc(due).Add(wakeMargin)))
			Expect(success(st)).To(Equal("False NoRecentSuccess: no success since 2050-06-01T" + want))
			Expect(verdict(st, monitoringv1alpha1.ConditionReady)).To(HavePrefix("False NoRecentSuccess"))
			Expect(st.MissedRuns).To(BeZero())
			Expect(st.ConsecutiveFailures).To(BeZero())

			r.setJob("run", succeeded("14:00", "14:40"))
			Expect(success(r.at("14:41"))).To(HavePrefix("True OnSchedule"))
		},
		Entry("without a budget, a run has until the next slot", func(*spec) {},
			"", "14:01:00", "09:00:00Z, at least 4 scheduled runs ago"),
		Entry("with a budget longer than that", func(s *spec) { s.MaxDurationSeconds = ptr.To(int32(5400)) },
			"", "14:31:00", "09:00:00Z, at least 4 scheduled runs ago"),
		Entry("with a shorter budget, which StillRunning watches", func(s *spec) { s.MaxDurationSeconds = ptr.To(int32(600)) },
			"", "14:01:00", "09:00:00Z, at least 4 scheduled runs ago"),
		Entry("no failure allowed", func(s *spec) { s.MaxConsecutiveFailures = 1 },
			"", "12:01:00", "09:00:00Z, at least 2 scheduled runs ago"),
		Entry("no missed run allowed", func(s *spec) { s.AlertAfterMissedRuns = 1 },
			"", "12:01:00", "09:00:00Z, at least 2 scheduled runs ago"),
		Entry("a success that only the CronJob remembers", func(*spec) {},
			"09:30", "14:01:00", "09:30:00Z, at least 4 scheduled runs ago"),
	)

	It("does not take a run on time for one that ends a series of missed ones", func() {
		monitor := newMonitor()
		monitor.Spec.AlertAfterMissedRuns, monitor.Spec.GracePeriodSeconds = 1, 0
		r := newRig(newCronJob("0 * * * *"), monitor)
		for _, start := range []string{"10:00", "11:00:02", "12:00"} {
			r.setJob("run", running(start))
			r.at(start)
		}
		Expect(success(r.at("12:05"))).To(HavePrefix("False NoRecentSuccess"))
	})

	It("gives a run twice as long as another one took", func() {
		monitor := newMonitor()
		monitor.Spec.AlertAfterMissedRuns, monitor.Spec.MaxConsecutiveFailures = 1, 1
		r := newRig(newCronJob("0 * * * *"), monitor)
		r.setJob("a", succeeded("07:00", "09:30"))
		Expect(success(r.at("09:31"))).To(HaveSuffix("due by 2050-06-01T15:01:00Z"))
	})

	It("gives a run until the next slot, however quick another one was", func() {
		r := hourly()
		r.setJob("a", succeeded("09:00", "09:05"))
		r.setJob("b", failed("05:00", "09:04"))
		Expect(success(r.at("09:06"))).To(HaveSuffix("due by 2050-06-01T14:01:00Z"))
	})

	It("accepts a success stamped by a clock that is a little ahead", func() {
		r := hourly()
		r.setJob("a", succeeded("10:00", "10:30:30"))
		Expect(r.at("10:30").LastSuccessTime).To(beAt("10:30:30"))
	})

	DescribeTable("waits for the run that ends a series of missed ones",
		func(seen bool) {
			r := hourly()
			r.at("09:30")
			if seen {
				st := r.at("15:30")
				Expect(success(st)).To(HavePrefix("False NoRecentSuccess"))
				Expect(verdict(st, monitoringv1alpha1.ConditionReady)).To(HavePrefix("False ScheduleMissed"))
			}
			r.setJob("run", running("16:00"))
			for _, t := range []string{"16:00:01", "16:00:02"} {
				Expect(success(r.at(t))).To(Equal("True OnSchedule: the next success is due by 2050-06-01T21:01:00Z"))
			}
			st := r.at("21:01:05")
			Expect(verdict(st, monitoringv1alpha1.ConditionReady)).To(HavePrefix("False ScheduleMissed"))
			Expect(success(st)).To(HavePrefix("False NoRecentSuccess"), "the next series does not postpone it again")
		},
		Entry(nil, true),
		Entry("although the operator was down meanwhile", false),
	)

	DescribeTable("starts again after as many missed runs as ScheduleHealthy reports, not after fewer",
		func(next, due string) {
			r := hourly()
			r.setJob("run", running("10:00"))
			Expect(success(r.at("10:00"))).To(HaveSuffix("due by 2050-06-01T14:01:00Z"))
			r.setJob("run", running(next))
			Expect(success(r.at(next))).To(HaveSuffix("due by 2050-06-01T" + due + "Z"))
		},
		Entry("one", "12:00", "14:01:00"),
		Entry("one, and a run that is a little late", "12:00:30", "14:01:00"),
		Entry("one, and a run that catches up on it", "11:30", "14:01:00"),
		Entry("two", "13:00", "18:01:00"),
		Entry("two, and a run that catches up on the second", "12:30", "17:01:00"),
	)
})
