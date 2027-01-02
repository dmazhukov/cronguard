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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/metrics"
	"github.com/dmazhukov/cronguard/internal/schedule"
)

const (
	requeueAfterConflict = time.Second
	// wakeMargin keeps a wake-up from landing just before the moment it waits for.
	wakeMargin = 5 * time.Second
	minRequeue = time.Minute
)

// CronJobMonitorReconciler reconciles a CronJobMonitor object. It keeps no
// state of its own: everything it must remember lives in the status.
type CronJobMonitorReconciler struct {
	client.Client
	Recorder                events.EventRecorder
	Clock                   clock.PassiveClock
	MaxConcurrentReconciles int
}

func (r *CronJobMonitorReconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return time.Now()
}

// +kubebuilder:rbac:groups=monitoring.cronguard.io,resources=cronjobmonitors,verbs=get;list;watch
// +kubebuilder:rbac:groups=monitoring.cronguard.io,resources=cronjobmonitors/status,verbs=update
// +kubebuilder:rbac:groups=batch,resources=cronjobs,verbs=get;list;watch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile brings a CronJobMonitor's status up to date and records the outcome.
func (r *CronJobMonitorReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	start := r.now()
	cjm := &monitoringv1alpha1.CronJobMonitor{}
	if err := r.Get(ctx, req.NamespacedName, cjm); err != nil {
		if apierrors.IsNotFound(err) {
			metrics.Forget(req.Namespace, req.Name)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get CronJobMonitor: %w", err)
	}

	requeue, err := r.reconcile(ctx, cjm)
	outcome := metrics.ResultSuccess
	switch {
	case apierrors.IsConflict(err):
		outcome, requeue, err = metrics.ResultRequeue, requeueAfterConflict, nil
	case err != nil:
		outcome, requeue = metrics.ResultError, 0
	}
	metrics.ReconcileTotal.WithLabelValues(req.Namespace, req.Name, outcome).Inc()
	metrics.ReconcileDurationSeconds.Observe(r.now().Sub(start).Seconds())
	return ctrl.Result{RequeueAfter: requeue}, err
}

// reconcile updates the status and returns when the monitor must be looked at
// again. Zero means that only a change of the CronJob or its Jobs can matter.
func (r *CronJobMonitorReconciler) reconcile(ctx context.Context, cjm *monitoringv1alpha1.CronJobMonitor) (time.Duration, error) {
	now := r.now()
	prior := cjm.Status.DeepCopy()

	cj := &batchv1.CronJob{}
	err := r.Get(ctx, client.ObjectKey{Namespace: cjm.Namespace, Name: cjm.Spec.CronJobRef.Name}, cj)
	if client.IgnoreNotFound(err) != nil {
		return 0, fmt.Errorf("get CronJob: %w", err)
	}
	found := err == nil
	jobs, err := listOwnedJobs(ctx, r.Client, cjm.Namespace, cj.UID)
	if err != nil {
		return 0, err
	}
	recordRuns(cjm, jobs, now)
	evaluateExecutionHealthy(cjm, jobs)
	budgetEnd := evaluateDurationHealthy(cjm, jobs, now)
	wake := nextWake(now, budgetEnd)

	if !found {
		return wake, r.notMeasuring(ctx, cjm, prior, monitoringv1alpha1.ReasonCronJobNotFound,
			fmt.Sprintf("CronJob %q not found in namespace %q", cjm.Spec.CronJobRef.Name, cjm.Namespace))
	}
	if cj.Spec.Suspend != nil && *cj.Spec.Suspend {
		return wake, r.notMeasuring(ctx, cjm, prior, monitoringv1alpha1.ReasonCronJobSuspended, "CronJob is suspended")
	}
	sched, reason, err := resolveSchedule(cjm, cj)
	if err != nil {
		return wake, r.notMeasuring(ctx, cjm, prior, reason, err.Error())
	}
	next, ok := sched.NextSlot(now)
	if !ok {
		return wake, r.notMeasuring(ctx, cjm, prior, monitoringv1alpha1.ReasonUnsatisfiableSchedule,
			fmt.Sprintf("schedule %q matches no date on the calendar; it will never run", *cjm.Status.ResolvedSchedule))
	}
	if s := cjm.Spec.Schedule; s != "" && s != cj.Spec.Schedule && !ptr.Equal(prior.ResolvedSchedule, &s) {
		r.Recorder.Eventf(cjm, nil, corev1.EventTypeWarning, monitoringv1alpha1.ReasonScheduleMismatch, "Reconcile",
			"spec.schedule %q differs from CronJob.spec.schedule %q; SLO computed against spec.schedule", s, cj.Spec.Schedule)
	}

	cjm.Status.NextExpectedTime = &metav1.Time{Time: next}
	since := measuringSince(cjm, prior, now)
	recordDrift(cjm, sched, since)
	floor := missedFloor(cjm, cj, since, now)
	grace := time.Duration(cjm.Spec.GracePeriodSeconds) * time.Second
	cjm.Status.MissedRuns = int32(sched.MissedRunsSince(floor, now, grace)) //nolint:gosec // G115: MissedRunsSince is capped far below MaxInt32
	// rate() ignores the first sample of a series, so the series must exist
	// before the first miss is added to it.
	missedTotal := metrics.MissedRunsTotal.WithLabelValues(cjm.Namespace, cjm.Name)

	setCondition(cjm, monitoringv1alpha1.ConditionReconciled, metav1.ConditionTrue,
		monitoringv1alpha1.ReasonReconcileSuccess, "CronJob resolved, schedule parsed")
	// Set again because SetStatusCondition keeps the old stamp: one from the
	// future, left by a leader with a wrong clock, would hide every miss until then.
	meta.FindStatusCondition(cjm.Status.Conditions, monitoringv1alpha1.ConditionReconciled).LastTransitionTime = metav1.NewTime(since)
	evaluateScheduleHealthy(cjm, cj)
	successDue := evaluateSuccessHealthy(cjm, sched, successFloor(cjm, prior, cj, sched, since, now), now)
	if err := r.writeStatus(ctx, cjm, prior); err != nil {
		return 0, err
	}
	// Counted only once the status holds the new number: a stale read or a
	// restart then finds these misses already counted. Losing an increment to
	// a crash right here is the lesser evil, a phantom one pages.
	if missed := cjm.Status.MissedRuns; missed > prior.MissedRuns {
		missedTotal.Add(float64(missed - prior.MissedRuns))
	}

	// The next slot that can still be missed.
	from := now.Add(-grace)
	if floor.After(from) {
		from = floor
	}
	slot, _ := sched.NextSlot(from)
	return nextWake(now, slot.Add(grace), budgetEnd, successDue), nil
}

// nextWake returns the time until the first of the deadlines that are still
// ahead, zero if none is. Nothing happens in the cluster when one passes, so
// no event would bring the monitor back.
func nextWake(now time.Time, deadlines ...time.Time) time.Duration {
	ahead := slices.DeleteFunc(deadlines, func(t time.Time) bool { return t.Before(now) })
	if len(ahead) == 0 {
		return 0
	}
	return max(slices.MinFunc(ahead, time.Time.Compare).Sub(now)+wakeMargin, minRequeue)
}

// notMeasuring records why the schedule cannot be judged. A repair is a change
// of the monitor or its CronJob, and both are watched.
func (r *CronJobMonitorReconciler) notMeasuring(
	ctx context.Context, cjm *monitoringv1alpha1.CronJobMonitor, prior *monitoringv1alpha1.CronJobMonitorStatus, reason, message string,
) error {
	scheduleReason := reason
	switch reason {
	case monitoringv1alpha1.ReasonCronJobNotFound:
		scheduleReason = monitoringv1alpha1.ReasonNoSchedule
	case monitoringv1alpha1.ReasonCronJobSuspended:
		scheduleReason = monitoringv1alpha1.ReasonSuspended
	}
	if reason != monitoringv1alpha1.ReasonCronJobSuspended { // a pause freezes the numbers
		cjm.Status.MissedRuns = 0
		cjm.Status.ScheduleDriftSeconds = 0
	}
	cjm.Status.NextExpectedTime = nil
	setCondition(cjm, monitoringv1alpha1.ConditionReconciled, metav1.ConditionFalse, reason, message)
	setCondition(cjm, monitoringv1alpha1.ConditionScheduleHealthy, metav1.ConditionUnknown, scheduleReason, message)
	setCondition(cjm, monitoringv1alpha1.ConditionSuccessHealthy, metav1.ConditionUnknown, scheduleReason, message)
	return r.writeStatus(ctx, cjm, prior)
}

// writeStatus persists the status and then emits events for what changed since
// prior.
func (r *CronJobMonitorReconciler) writeStatus(ctx context.Context, cjm *monitoringv1alpha1.CronJobMonitor, prior *monitoringv1alpha1.CronJobMonitorStatus) error {
	evaluateReady(cjm)
	cjm.Status.ObservedGeneration = cjm.Generation
	if err := r.Status().Update(ctx, cjm); err != nil {
		return fmt.Errorf("update status: %w", err)
	}
	for _, c := range cjm.Status.Conditions {
		was := meta.FindStatusCondition(prior.Conditions, c.Type)
		wasFalse := was != nil && was.Status == metav1.ConditionFalse
		switch {
		case c.Type == monitoringv1alpha1.ConditionReady: // repeats another condition
		case c.Status == metav1.ConditionFalse && (!wasFalse || was.Reason != c.Reason):
			r.Recorder.Eventf(cjm, nil, corev1.EventTypeWarning, c.Reason, "Reconcile", "%s", c.Message)
		case c.Type == monitoringv1alpha1.ConditionReconciled && c.Status == metav1.ConditionTrue && wasFalse:
			r.Recorder.Eventf(cjm, nil, corev1.EventTypeNormal, c.Reason, "Reconcile", "%s", c.Message)
		}
	}
	return nil
}

// resolveSchedule picks the schedule and time zone to judge by and records
// them in the status. On error it also returns the condition reason.
func resolveSchedule(cjm *monitoringv1alpha1.CronJobMonitor, cj *batchv1.CronJob) (*schedule.Schedule, string, error) {
	expr, zone := cjm.Spec.Schedule, cjm.Spec.TimeZone
	if expr == "" {
		expr = cj.Spec.Schedule
	}
	if zone == "" && cj.Spec.TimeZone != nil {
		zone = *cj.Spec.TimeZone
	}
	if zone == "" {
		zone = "UTC"
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, monitoringv1alpha1.ReasonInvalidTimeZone, fmt.Errorf("timeZone %q invalid: %w", zone, err)
	}
	sched, err := schedule.ParseInLocation(expr, loc)
	if err != nil {
		return nil, monitoringv1alpha1.ReasonInvalidSchedule, fmt.Errorf("schedule %q invalid: %w", expr, err)
	}
	cjm.Status.ResolvedSchedule, cjm.Status.ResolvedTimeZone = &expr, &zone
	return sched, "", nil
}

// measuringSince returns when the monitor last started measuring against its
// current schedule. The lastTransitionTime of Reconciled=True keeps that
// moment; see docs/adr/0001.
func measuringSince(cjm *monitoringv1alpha1.CronJobMonitor, prior *monitoringv1alpha1.CronJobMonitorStatus, now time.Time) time.Time {
	reconciled := meta.FindStatusCondition(prior.Conditions, monitoringv1alpha1.ConditionReconciled)
	switch {
	case reconciled == nil:
		return cjm.CreationTimestamp.Time
	case reconciled.Status != metav1.ConditionTrue,
		fromFuture(&reconciled.LastTransitionTime, now),
		fromFuture(prior.LastScheduleTime, now),
		!ptr.Equal(prior.ResolvedSchedule, cjm.Status.ResolvedSchedule),
		!ptr.Equal(prior.ResolvedTimeZone, cjm.Status.ResolvedTimeZone):
		return now
	}
	return reconciled.LastTransitionTime.Time
}

// missedFloor returns the moment after which a slot without a run is a miss.
func missedFloor(cjm *monitoringv1alpha1.CronJobMonitor, cj *batchv1.CronJob, since, now time.Time) time.Time {
	floor := latest(since, now, &cj.CreationTimestamp, cjm.Status.LastScheduleTime)
	// Jobs that ran while the operator was down may be deleted by now; the
	// CronJob itself still says when it last created one. That only helps if
	// both follow the same schedule.
	if cjm.Spec.TimeZone == "" && (cjm.Spec.Schedule == "" || cjm.Spec.Schedule == cj.Spec.Schedule) {
		floor = latest(floor, now, cj.Status.LastScheduleTime)
	}
	return floor
}

// successFloor returns the moment from which a success is awaited: the last one,
// or the start of the run that ended a series of missed ones, which needs time
// to succeed. ScheduleHealthy keeps the latter as its lastTransitionTime, here
// also for a series that nobody saw because the operator was down as well.
func successFloor(
	cjm *monitoringv1alpha1.CronJobMonitor, prior *monitoringv1alpha1.CronJobMonitorStatus, cj *batchv1.CronJob,
	sched *schedule.Schedule, since, now time.Time,
) time.Time {
	floor := latest(since, now, &cj.CreationTimestamp, cjm.Status.LastSuccessTime, cj.Status.LastSuccessfulTime)
	scheduleHealthy := meta.FindStatusCondition(cjm.Status.Conditions, monitoringv1alpha1.ConditionScheduleHealthy)
	if last := cjm.Status.LastScheduleTime; last != nil {
		// What was missed when the operator, had it been up, last looked before
		// this run. wakeMargin leaves out the run's own slot if it is on time.
		grace := time.Duration(cjm.Spec.GracePeriodSeconds)*time.Second + wakeMargin
		missed := sched.MissedRunsSince(latest(since, now, prior.LastScheduleTime), last.Time, grace)
		if missed >= int(cjm.Spec.AlertAfterMissedRuns) {
			scheduleHealthy.LastTransitionTime = metav1.NewTime(now)
		}
	}
	if scheduleHealthy.Status == metav1.ConditionTrue {
		floor = latest(floor, now, &scheduleHealthy.LastTransitionTime)
	}
	return floor
}

// latest returns the last of since and the times, without those from the future.
func latest(since, now time.Time, times ...*metav1.Time) time.Time {
	for _, t := range times {
		if t != nil && t.After(since) && !fromFuture(t, now) {
			since = t.Time
		}
	}
	return since
}

// SetupWithManager registers the reconciler. CronJob status changes are
// ignored: each run would otherwise reconcile the monitor twice more.
func (r *CronJobMonitorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&monitoringv1alpha1.CronJobMonitor{}).
		Watches(&batchv1.CronJob{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, cj client.Object) []ctrl.Request {
			return r.monitorsOf(ctx, cj.GetNamespace(), cj.GetName())
		}), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&batchv1.Job{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, job client.Object) []ctrl.Request {
			owner := metav1.GetControllerOf(job)
			if owner == nil || owner.Kind != "CronJob" {
				return nil
			}
			return r.monitorsOf(ctx, job.GetNamespace(), owner.Name)
		})).
		WithOptions(controller.Options{MaxConcurrentReconciles: r.MaxConcurrentReconciles}).
		Complete(r)
}

// monitorsOf returns a request for each monitor of the named CronJob.
func (r *CronJobMonitorReconciler) monitorsOf(ctx context.Context, namespace, cronJob string) []ctrl.Request {
	var monitors monitoringv1alpha1.CronJobMonitorList
	if err := r.List(ctx, &monitors, client.InNamespace(namespace)); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "list CronJobMonitors", "namespace", namespace)
		return nil
	}
	var out []ctrl.Request
	for i := range monitors.Items {
		if monitors.Items[i].Spec.CronJobRef.Name == cronJob {
			out = append(out, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&monitors.Items[i])})
		}
	}
	return out
}
