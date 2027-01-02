/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	"context"
	"fmt"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/history"
	"github.com/dmazhukov/cronguard/internal/schedule"
)

// listOwnedJobs returns the namespace's Jobs controlled by the CronJob with this UID.
func listOwnedJobs(ctx context.Context, c client.Client, namespace string, cronJob types.UID) ([]batchv1.Job, error) {
	var jobs batchv1.JobList
	if err := c.List(ctx, &jobs, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	return slices.DeleteFunc(jobs.Items, func(job batchv1.Job) bool {
		owner := metav1.GetControllerOf(&job)
		return owner == nil || owner.UID != cronJob
	}), nil
}

// jobOutcome reads a Job's outcome from its conditions only. The Job controller
// sets them once and never removes them: Complete (preceded by
// SuccessCriteriaMet) and Failed (preceded by FailureTarget) are final, so the
// target conditions already decide the outcome. The counters are not: between
// a failed attempt and its retry a Job reads {active: 0, failed: 1}, and a Job
// with completions: 3 reads {succeeded: 1, active: 2} after its first success.
// history.Merge makes a terminal record permanent, so a phase guessed from
// counters would latch a failure that a retry then recovers.
//
// The deciding condition comes back too. completionTime is set only on success,
// so the condition's lastTransitionTime is a failed Job's only end time.
func jobOutcome(job *batchv1.Job) (monitoringv1alpha1.ExecutionPhase, *batchv1.JobCondition) {
	for i := range job.Status.Conditions {
		cond := &job.Status.Conditions[i]
		if cond.Status != corev1.ConditionTrue {
			continue
		}
		var phase monitoringv1alpha1.ExecutionPhase
		switch cond.Type {
		case batchv1.JobComplete, batchv1.JobSuccessCriteriaMet:
			phase = monitoringv1alpha1.ExecutionPhaseSucceeded
		case batchv1.JobFailed, batchv1.JobFailureTarget:
			phase = monitoringv1alpha1.ExecutionPhaseFailed
		default:
			continue
		}
		return phase, cond
	}
	return monitoringv1alpha1.ExecutionPhaseRunning, nil
}

func jobToRecord(job *batchv1.Job) monitoringv1alpha1.ExecutionRecord {
	phase, decided := jobOutcome(job)
	rec := monitoringv1alpha1.ExecutionRecord{
		JobName:   job.Name,
		Phase:     phase,
		StartTime: ptr.Deref(job.Status.StartTime, job.CreationTimestamp),
	}
	end := job.Status.CompletionTime
	if end == nil && phase == monitoringv1alpha1.ExecutionPhaseFailed {
		end = &decided.LastTransitionTime
	}
	if end != nil && !end.Before(&rec.StartTime) {
		rec.EndTime = end
		dur := int32(end.Sub(rec.StartTime.Time).Seconds())
		rec.DurationSeconds = &dur
	}
	return rec
}

// recordRuns brings the run history and everything derived from it up to date
// with the Jobs that exist now.
func recordRuns(cjm *monitoringv1alpha1.CronJobMonitor, jobs []batchv1.Job, now time.Time) {
	st := &cjm.Status
	incoming := make([]monitoringv1alpha1.ExecutionRecord, len(jobs))
	for i := range jobs {
		incoming[i] = jobToRecord(&jobs[i])
	}

	// A time left by a clock that ran ahead would stay the latest until then.
	for _, last := range []**metav1.Time{&st.LastScheduleTime, &st.LastSuccessTime, &st.LastFailureTime} {
		if fromFuture(*last, now) {
			*last = nil
		}
	}
	// The last times only move forward: a record leaves the history, the
	// fact that the run happened does not.
	for _, rec := range slices.Concat(st.RecentExecutions, incoming) {
		st.LastScheduleTime = later(st.LastScheduleTime, rec.StartTime, now)
		end := rec.StartTime
		if rec.EndTime != nil {
			end = *rec.EndTime
		}
		switch rec.Phase {
		case monitoringv1alpha1.ExecutionPhaseSucceeded:
			st.LastSuccessTime = later(st.LastSuccessTime, end, now)
		case monitoringv1alpha1.ExecutionPhaseFailed:
			st.LastFailureTime = later(st.LastFailureTime, end, now)
		}
	}

	st.RecentExecutions = history.Merge(st.RecentExecutions, incoming, int(cjm.Spec.HistoryLimit))
	// A Job deleted before its end was seen would count as running forever.
	// Its outcome is unknown, so the record goes rather than guess one.
	st.RecentExecutions = slices.DeleteFunc(st.RecentExecutions, func(rec monitoringv1alpha1.ExecutionRecord) bool {
		return rec.Phase == monitoringv1alpha1.ExecutionPhaseRunning &&
			!slices.ContainsFunc(jobs, func(job batchv1.Job) bool { return job.Name == rec.JobName })
	})
}

// oldestRunning returns the Job that has been running the longest, nil if none
// is. One that is suspended, or waits in a queue and has no startTime, is not.
func oldestRunning(jobs []batchv1.Job) *batchv1.Job {
	var oldest *batchv1.Job
	for i := range jobs {
		job := &jobs[i]
		phase, _ := jobOutcome(job)
		if phase != monitoringv1alpha1.ExecutionPhaseRunning || job.Status.StartTime == nil || ptr.Deref(job.Spec.Suspend, false) {
			continue
		}
		if oldest == nil || job.Status.StartTime.Before(oldest.Status.StartTime) {
			oldest = job
		}
	}
	return oldest
}

// later returns the later of a and b, but never a b from the future.
func later(a *metav1.Time, b metav1.Time, now time.Time) *metav1.Time {
	if fromFuture(&b, now) || a != nil && !b.After(a.Time) {
		return a
	}
	return &b
}

// maxSkew is how far the clocks of two nodes in a working cluster may differ.
const maxSkew = time.Minute

// fromFuture tells that t comes from a wrong clock. Taken at its word, it would
// hide every miss and every success until then.
func fromFuture(t *metav1.Time, now time.Time) bool {
	return t != nil && t.After(now.Add(maxSkew))
}

// recordDrift sets how late the latest run started, unless it ran before since,
// possibly by another schedule. The schedule must be one that fires, or there is
// no slot to compare with.
func recordDrift(cjm *monitoringv1alpha1.CronJobMonitor, sched *schedule.Schedule, since time.Time) {
	last := cjm.Status.LastScheduleTime
	if last == nil || last.Time.Before(since) {
		return
	}
	slot, _ := sched.Prev(last.Time)
	drift := int32(last.Sub(slot).Seconds())
	cjm.Status.ScheduleDriftSeconds = drift
	// The newest record is an older run when the latest one left the history.
	if runs := cjm.Status.RecentExecutions; len(runs) > 0 && runs[0].StartTime.Equal(last) {
		runs[0].ExpectedStartTime, runs[0].DriftSeconds = &metav1.Time{Time: slot}, &drift
	}
}
