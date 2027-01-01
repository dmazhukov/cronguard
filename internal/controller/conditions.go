/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/history"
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

func evaluateScheduleHealthy(cjm *monitoringv1alpha1.CronJobMonitor) {
	missed, threshold := cjm.Status.MissedRuns, cjm.Spec.AlertAfterMissedRuns
	if missed >= threshold {
		setCondition(cjm, monitoringv1alpha1.ConditionScheduleHealthy, metav1.ConditionFalse,
			monitoringv1alpha1.ReasonScheduleMissed, fmt.Sprintf("%d missed runs (threshold %d)", missed, threshold))
		return
	}
	setCondition(cjm, monitoringv1alpha1.ConditionScheduleHealthy, metav1.ConditionTrue,
		monitoringv1alpha1.ReasonOnSchedule, fmt.Sprintf("%d missed runs, below the threshold of %d", missed, threshold))
}

// evaluateExecutionHealthy counts the failures since the last success.
func evaluateExecutionHealthy(cjm *monitoringv1alpha1.CronJobMonitor) {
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
		setCondition(cjm, monitoringv1alpha1.ConditionExecutionHealthy, metav1.ConditionFalse,
			monitoringv1alpha1.ReasonConsecutiveFailures, fmt.Sprintf("%d consecutive failures (threshold %d)", failures, threshold))
	case failures > 0:
		setCondition(cjm, monitoringv1alpha1.ConditionExecutionHealthy, metav1.ConditionTrue,
			monitoringv1alpha1.ReasonRecentSuccess, fmt.Sprintf("%d consecutive failures, below the threshold of %d", failures, threshold))
	default:
		setCondition(cjm, monitoringv1alpha1.ConditionExecutionHealthy, metav1.ConditionTrue,
			monitoringv1alpha1.ReasonRecentSuccess, "last completed run succeeded")
	}
}

// evaluateDurationHealthy judges the last run to finish. A failed one counts
// only against the budget: failing fast says nothing about how long the work
// takes, and being stopped exactly at the budget means it ran out.
func evaluateDurationHealthy(cjm *monitoringv1alpha1.CronJobMonitor) {
	if cjm.Spec.MaxDurationSeconds == nil {
		setCondition(cjm, monitoringv1alpha1.ConditionDurationHealthy, metav1.ConditionUnknown,
			monitoringv1alpha1.ReasonCheckDisabled, "maxDurationSeconds is unset")
		return
	}
	budget := *cjm.Spec.MaxDurationSeconds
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
}

// evaluateReady repeats the first False condition, else the first Unknown one.
func evaluateReady(cjm *monitoringv1alpha1.CronJobMonitor) {
	status, reason, message := metav1.ConditionTrue, monitoringv1alpha1.ReasonAllChecksPass, "all SLO checks pass"
	for _, want := range []metav1.ConditionStatus{metav1.ConditionUnknown, metav1.ConditionFalse} {
		for _, t := range []string{
			monitoringv1alpha1.ConditionReconciled,
			monitoringv1alpha1.ConditionScheduleHealthy,
			monitoringv1alpha1.ConditionExecutionHealthy,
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
