/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
)

var _ = Describe("run history", func() {
	started := func(conditions ...batchv1.JobCondition) batchv1.JobStatus {
		return batchv1.JobStatus{StartTime: stamp("09:00"), Conditions: conditions}
	}

	// A finished record is final, so an outcome read too early stays wrong.
	DescribeTable("takes a run's outcome from the Job's conditions",
		func(status batchv1.JobStatus, want, lastSuccess, lastFailure string) {
			r := hourly()
			r.setJob("a", running("09:00"))
			Expect(runsOf(r.at("09:00:10"))).To(Equal([]string{"a Running 09:00:00"}))
			r.setJob("a", status)
			st := r.at("09:30")
			Expect(runsOf(st)).To(Equal([]string{want}))
			Expect(st.LastSuccessTime).To(beAt(lastSuccess))
			Expect(st.LastFailureTime).To(beAt(lastFailure))
		},
		Entry("no start yet, only a creation time", batchv1.JobStatus{}, "a Running 08:59:58", "", ""),
		Entry("a failed attempt before its retry", batchv1.JobStatus{StartTime: stamp("09:00"), Failed: 1}, "a Running 09:00:00", "", ""),
		Entry("one completion of three", batchv1.JobStatus{StartTime: stamp("09:00"), Succeeded: 1, Active: 2}, "a Running 09:00:00", "", ""),
		Entry("a condition that is not true", started(batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionFalse}),
			"a Running 09:00:00", "", ""),
		Entry("a condition about something else", started(since(batchv1.JobSuspended, "09:10")), "a Running 09:00:00", "", ""),
		Entry("the same before the outcome", started(since(batchv1.JobSuspended, "09:10"), since(batchv1.JobFailed, "09:20")),
			"a Failed 09:00:00-09:20:00 1200s", "", "09:20"),
		Entry("about to succeed, the end not known yet", started(since(batchv1.JobSuccessCriteriaMet, "09:10")), "a Succeeded 09:00:00", "09:00", ""),
		Entry("succeeded", batchv1.JobStatus{StartTime: stamp("09:00"), CompletionTime: stamp("09:10"),
			Conditions: []batchv1.JobCondition{since(batchv1.JobComplete, "09:11")}}, "a Succeeded 09:00:00-09:10:00 600s", "09:10", ""),
		Entry("about to fail", started(since(batchv1.JobFailureTarget, "09:10")), "a Failed 09:00:00-09:10:00 600s", "", "09:10"),
		Entry("failed, decided earlier", started(since(batchv1.JobFailureTarget, "09:10"), since(batchv1.JobFailed, "09:11")),
			"a Failed 09:00:00-09:10:00 600s", "", "09:10"),
		Entry("failed at an unknown time", started(batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}),
			"a Failed 09:00:00", "", "09:00"),
		Entry("failed before it started", started(since(batchv1.JobFailed, "08:59")), "a Failed 09:00:00", "", "09:00"),
	)

	It("holds only the CronJob's own Jobs", func() {
		r := hourly()
		other := newCronJob("0 * * * *")
		other.Name, other.UID = "other", "other-uid"
		elsewhere := newJob("elsewhere", r.cronJob)
		elsewhere.Namespace = "elsewhere"
		for _, job := range []*batchv1.Job{newJob("stray", nil), newJob("others", other), elsewhere} {
			Expect(r.store.Create(ctx, job)).To(Succeed())
		}
		r.setJob("own", running("09:00"))
		Expect(runsOf(r.at("09:01"))).To(Equal([]string{"own Running 09:00:00"}))
	})

	It("outlives the Jobs, except for a run whose end nobody saw", func() {
		r := hourly()
		r.setJob("a", succeeded("09:00:07", "09:10"))
		Expect(r.at("09:11").ScheduleDriftSeconds).To(BeEquivalentTo(7))
		r.setJob("b", running("10:00"))
		r.setJob("c", running("11:00:30"))
		a := "a Succeeded 09:00:07-09:10:00 593s, 7s after 09:00:00"
		Expect(runsOf(r.at("11:01"))).To(Equal([]string{"c Running 11:00:30, 30s after 11:00:00", "b Running 10:00:00", a}))

		r.deleteJob("a")
		r.deleteJob("b")
		Expect(runsOf(r.at("11:02"))).To(Equal([]string{"c Running 11:00:30, 30s after 11:00:00", a}))

		r.deleteJob("c")
		r.at("11:03")
		st := r.at("11:04")
		Expect(runsOf(st)).To(Equal([]string{a}), "the lateness of c must not pass to a")
		Expect(st.ScheduleDriftSeconds).To(BeEquivalentTo(30))
		Expect(st.LastScheduleTime).To(beAt("11:00:30"))
		Expect(st.ConsecutiveFailures).To(BeZero())
	})

	It("can become empty again", func() {
		r := hourly()
		r.setJob("a", running("09:00"))
		r.at("09:01")
		r.deleteJob("a")
		Expect(runsOf(r.at("09:02"))).To(BeEmpty())
	})

	It("forgets runs beyond the limit, but not when the last ones were", func() {
		monitor := newMonitor()
		monitor.Spec.HistoryLimit = 2
		r := newRig(newCronJob("0 * * * *"), monitor)
		r.setJob("a", failed("09:00", "09:10"))
		r.setJob("b", succeeded("10:00", "10:10"))
		r.at("10:11")
		r.deleteJob("a")
		r.deleteJob("b")
		r.setJob("c", failed("11:00", "11:10"))
		r.setJob("d", failed("12:00", "12:10"))
		st := r.at("12:11")
		Expect(runsOf(st)).To(Equal([]string{"d Failed 12:00:00-12:10:00 600s", "c Failed 11:00:00-11:10:00 600s"}))
		Expect(st.LastScheduleTime).To(beAt("12:00"))
		Expect(st.LastSuccessTime).To(beAt("10:10"))
		Expect(st.LastFailureTime).To(beAt("12:10"))
	})

	// With concurrencyPolicy Allow the slowest run is the last to end, though
	// not the last to start.
	DescribeTable("judges a slow run that quicker ones overtook",
		func(overtaking int) {
			monitor := newMonitor()
			monitor.Spec.HistoryLimit, monitor.Spec.MaxConsecutiveFailures = 2, 1
			monitor.Spec.MaxDurationSeconds = ptr.To(int32(1800))
			r := newRig(newCronJob("0 * * * *"), monitor)
			r.setJob("slow", running("09:00"))
			for i := range overtaking {
				hour := fmt.Sprintf("%d:", 10+i)
				r.setJob("quick"+hour, succeeded(hour+"00", hour+"05"))
				Expect(verdict(r.at(hour+"06"), monitoringv1alpha1.ConditionReady)).To(HavePrefix("False StillRunning: DurationHealthy: slow "))
			}
			r.setJob("slow", failed("09:00", "15:10"))
			st := r.at("15:11")
			Expect(verdict(st, monitoringv1alpha1.ConditionDurationHealthy)).To(Equal("False DurationExceeded: slow took 22200s (budget 1800s)"))
			Expect(verdict(st, monitoringv1alpha1.ConditionExecutionHealthy)).To(HavePrefix("False ConsecutiveFailures: 1 "))
			Expect(st.LastFailureTime).To(beAt("15:10"))
			Expect(st.RecentExecutions).To(HaveLen(2))
			Expect(r.at("15:12")).To(Equal(st))
		},
		Entry("one", 1),
		Entry("more than the history holds", 5),
	)

	It("knows the last start although that run is not kept", func() {
		monitor := newMonitor()
		monitor.Spec.HistoryLimit = 1
		r := newRig(newCronJob("0 * * * *"), monitor)
		r.setJob("slow", succeeded("09:00", "10:30"))
		r.setJob("quick", succeeded("10:00", "10:05"))
		st := r.at("10:31")
		Expect(runsOf(st)).To(Equal([]string{"slow Succeeded 09:00:00-10:30:00 5400s"}))
		Expect(st.LastScheduleTime).To(beAt("10:00"))
	})

	It("keeps the failures that count while the next run is in progress", func() {
		monitor := newMonitor()
		monitor.Spec.HistoryLimit = 2
		r := newRig(newCronJob("0 * * * *"), monitor)
		r.setJob("a", failed("09:00", "09:10"))
		r.setJob("b", failed("10:00", "10:10"))
		r.setJob("c", running("11:00"))
		Expect(r.at("11:01").ConsecutiveFailures).To(BeEquivalentTo(2))
	})

	It("keeps the lateness of a run when the schedule changes after it", func() {
		r := hourly()
		r.setJob("a", succeeded("09:00:07", "09:10"))
		r.at("09:11")
		r.setCronJob(withSchedule("30 5 * * *"))
		st := r.at("09:12")
		Expect(st.ScheduleDriftSeconds).To(BeEquivalentTo(7))
		Expect(runsOf(st)).To(Equal([]string{"a Succeeded 09:00:07-09:10:00 593s, 7s after 09:00:00"}))
	})

	DescribeTable("is kept while the schedule is not measured",
		func(breakIt func(*rig), want ...string) {
			r := hourly()
			r.setJob("a", running("09:00"))
			r.setJob("b", running("09:01"))
			r.at("09:02")
			breakIt(r)
			r.setJob("a", succeeded("09:00", "09:10"))
			r.deleteJob("b")
			Expect(runsOf(r.at("09:11"))).To(Equal(append([]string{}, want...)))
		},
		Entry("CronJob suspended", func(r *rig) { r.setCronJob(suspended) }, "a Succeeded 09:00:00-09:10:00 600s"),
		Entry("schedule that does not parse", func(r *rig) { r.setCronJob(withSchedule("61 * * * *")) }, "a Succeeded 09:00:00-09:10:00 600s"),
		// Its Jobs go with it, and so does the trace of how they ended.
		Entry("CronJob deleted", (*rig).deleteCronJob),
	)
})
