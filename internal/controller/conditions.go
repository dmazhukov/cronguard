/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	"fmt"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/history"
	"github.com/dmazhukov/cronguard/internal/schedule"
)

func setCondition(cjm *monitoringv1alpha1.CronJobMonitor, conditionType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&cjm.Status.Conditions, metav1.Condition{
		Type:               conditionType,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: cjm.Generation,
	})
}

func evaluateScheduleHealthy(cjm *monitoringv1alpha1.CronJobMonitor, cj *batchv1.CronJob) {
	missed, threshold := cjm.Status.MissedRuns, cjm.Spec.AlertAfterMissedRuns
	if missed >= threshold {
		message := fmt.Sprintf("%d missed runs (threshold %d)", missed, threshold)
		// The list of active Jobs can lag behind what runs, and a Job started by
		// hand runs without being on it and holds nothing back.
		for _, active := range cj.Status.Active {
			runs := slices.ContainsFunc(cjm.Status.RecentExecutions, func(rec monitoringv1alpha1.ExecutionRecord) bool {
				return rec.JobName == active.Name && rec.Phase == monitoringv1alpha1.ExecutionPhaseRunning
			})
			if runs && cj.Spec.ConcurrencyPolicy == batchv1.ForbidConcurrent {
				message += fmt.Sprintf(": concurrencyPolicy is Forbid and Job %s is active", active.Name)
				break // there may be many, left from before the policy was Forbid
			}
		}
		setCondition(cjm, monitoringv1alpha1.ConditionScheduleHealthy, metav1.ConditionFalse,
			monitoringv1alpha1.ReasonScheduleMissed, message)
		return
	}
	setCondition(cjm, monitoringv1alpha1.ConditionScheduleHealthy, metav1.ConditionTrue,
		monitoringv1alpha1.ReasonOnSchedule, fmt.Sprintf("%d missed runs, below the threshold of %d", missed, threshold))
}

// evaluateExecutionHealthy counts the failures since the last success.
func evaluateExecutionHealthy(cjm *monitoringv1alpha1.CronJobMonitor, jobs []batchv1.Job) {
	failures, threshold := int32(0), cjm.Spec.MaxConsecutiveFailures
	finished := history.Finished(cjm.Status.RecentExecutions)
	for _, rec := range finished {
		if rec.Phase == monitoringv1alpha1.ExecutionPhaseSucceeded {
			break
		}
		failures++
	}
	cjm.Status.ConsecutiveFailures = failures

	switch {
	case len(finished) == 0:
		setCondition(cjm, monitoringv1alpha1.ConditionExecutionHealthy, metav1.ConditionUnknown,
			monitoringv1alpha1.ReasonNoRuns, "no completed runs observed yet")
	case failures >= threshold:
		message := fmt.Sprintf("%d consecutive failures (threshold %d)", failures, threshold)
		for i := range jobs { // the failed Job may be deleted by now
			if _, decided := jobOutcome(&jobs[i]); decided != nil && jobs[i].Name == finished[0].JobName {
				message += fmt.Sprintf(": %s failed with %s", jobs[i].Name, decided.Reason)
			}
		}
		setCondition(cjm, monitoringv1alpha1.ConditionExecutionHealthy, metav1.ConditionFalse,
			monitoringv1alpha1.ReasonConsecutiveFailures, message)
	case failures > 0:
		setCondition(cjm, monitoringv1alpha1.ConditionExecutionHealthy, metav1.ConditionTrue,
			monitoringv1alpha1.ReasonRecentSuccess, fmt.Sprintf("%d consecutive failures, below the threshold of %d", failures, threshold))
	default:
		setCondition(cjm, monitoringv1alpha1.ConditionExecutionHealthy, metav1.ConditionTrue,
			monitoringv1alpha1.ReasonRecentSuccess, "last completed run succeeded")
	}
}

// evaluateDurationHealthy judges the oldest running Job once it is over the
// budget, else the last run to finish. A failed one counts only against the
// budget: failing fast says nothing about how long the work takes, and being
// stopped exactly at the budget means it ran out. budgetEnd is when the running
// Job uses up its budget, zero if none runs.
func evaluateDurationHealthy(cjm *monitoringv1alpha1.CronJobMonitor, jobs []batchv1.Job, now time.Time) (budgetEnd time.Time) {
	if cjm.Spec.MaxDurationSeconds == nil {
		setCondition(cjm, monitoringv1alpha1.ConditionDurationHealthy, metav1.ConditionUnknown,
			monitoringv1alpha1.ReasonCheckDisabled, "maxDurationSeconds is unset")
		return
	}
	budget := *cjm.Spec.MaxDurationSeconds
	if running := oldestRunning(jobs); running != nil {
		start := running.Status.StartTime
		budgetEnd = start.Add(time.Duration(budget) * time.Second)
		if now.After(budgetEnd) {
			setCondition(cjm, monitoringv1alpha1.ConditionDurationHealthy, metav1.ConditionFalse, monitoringv1alpha1.ReasonStillRunning,
				fmt.Sprintf("%s is still running, started at %s (budget %ds)", running.Name, start.UTC().Format(time.RFC3339), budget))
			return
		}
	}
	for _, rec := range history.Finished(cjm.Status.RecentExecutions) {
		if rec.DurationSeconds == nil {
			continue
		}
		took, failed := *rec.DurationSeconds, rec.Phase == monitoringv1alpha1.ExecutionPhaseFailed
		message := fmt.Sprintf("%s took %ds (budget %ds)", rec.JobName, took, budget)
		switch {
		case took > budget, failed && took == budget:
			setCondition(cjm, monitoringv1alpha1.ConditionDurationHealthy, metav1.ConditionFalse,
				monitoringv1alpha1.ReasonDurationExceeded, message)
			return
		case !failed:
			setCondition(cjm, monitoringv1alpha1.ConditionDurationHealthy, metav1.ConditionTrue,
				monitoringv1alpha1.ReasonWithinBudget, message)
			return
		}
	}
	setCondition(cjm, monitoringv1alpha1.ConditionDurationHealthy, metav1.ConditionUnknown,
		monitoringv1alpha1.ReasonNoRuns, "no completed runs observed yet")
	return
}

// evaluateSuccessHealthy tells whether a success is overdue, the last one being
// at since. Every alertAfterMissedRuns slots bring a run, and every
// maxConsecutiveFailures runs a success, or another condition is False. So
// without a success after the product of the two, runs hang, are replaced or are
// deleted before they finish. It returns the moment the success is due.
func evaluateSuccessHealthy(cjm *monitoringv1alpha1.CronJobMonitor, sched *schedule.Schedule, since, now time.Time) time.Time {
	runs := cjm.Spec.AlertAfterMissedRuns * cjm.Spec.MaxConsecutiveFailures
	slot := since
	for range runs {
		slot, _ = sched.NextSlot(slot)
	}
	// The last of them has until the next slot, or longer: its budget or, without
	// one, twice the time of any run that succeeded.
	next, _ := sched.NextSlot(slot)
	allowed := next.Sub(slot)
	if budget := cjm.Spec.MaxDurationSeconds; budget != nil {
		allowed = max(allowed, time.Duration(*budget)*time.Second)
	} else {
		for _, rec := range cjm.Status.RecentExecutions {
			if rec.Phase == monitoringv1alpha1.ExecutionPhaseSucceeded && rec.EndTime != nil {
				allowed = max(allowed, 2*rec.EndTime.Sub(rec.StartTime.Time))
			}
		}
	}
	due := slot.Add(allowed + time.Duration(cjm.Spec.GracePeriodSeconds)*time.Second)

	if now.After(due) {
		setCondition(cjm, monitoringv1alpha1.ConditionSuccessHealthy, metav1.ConditionFalse, monitoringv1alpha1.ReasonNoRecentSuccess,
			fmt.Sprintf("no success since %s, at least %d scheduled runs ago", since.UTC().Format(time.RFC3339), runs))
	} else {
		setCondition(cjm, monitoringv1alpha1.ConditionSuccessHealthy, metav1.ConditionTrue, monitoringv1alpha1.ReasonOnSchedule,
			"the next success is due by "+due.UTC().Format(time.RFC3339))
	}
	return due
}

// evaluateReady repeats the first False condition, else the first Unknown one.
// SuccessHealthy comes after the two conditions that say why there is no
// success: CronGuardNoRecentSuccess fires only if Ready repeats it.
func evaluateReady(cjm *monitoringv1alpha1.CronJobMonitor) {
	status, reason, message := metav1.ConditionTrue, monitoringv1alpha1.ReasonAllChecksPass, "all SLO checks pass"
	for _, want := range []metav1.ConditionStatus{metav1.ConditionUnknown, metav1.ConditionFalse} {
		for _, t := range []string{
			monitoringv1alpha1.ConditionReconciled,
			monitoringv1alpha1.ConditionScheduleHealthy,
			monitoringv1alpha1.ConditionExecutionHealthy,
			monitoringv1alpha1.ConditionSuccessHealthy,
			monitoringv1alpha1.ConditionDurationHealthy,
		} {
			if c := meta.FindStatusCondition(cjm.Status.Conditions, t); c.Status == want {
				status, reason, message = want, c.Reason, fmt.Sprintf("%s: %s", t, c.Message)
				break
			}
		}
	}
	setCondition(cjm, monitoringv1alpha1.ConditionReady, status, reason, message)
}
