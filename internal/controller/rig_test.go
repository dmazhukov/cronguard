/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	"github.com/prometheus/client_golang/prometheus/testutil"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/metrics"
)

const (
	ns          = "default"
	cronJobName = "nightly"
	monitorName = "nightly-monitor"
)

// rig is a CronJob and its monitor in a fake store. Nothing reconciles the
// monitor but the spec, at the times the spec chooses.
type rig struct {
	*CronJobMonitorReconciler
	clock    *clocktesting.FakePassiveClock
	recorder *events.FakeRecorder
	store    client.WithWatch // what the reconciler uses, without the failures
	fails    map[string]error // by the type it reads, or "status" for the write
	cronJob  *batchv1.CronJob // as first created
	wake     time.Duration    // what the last reconcile asked for
}

func newRig(cj *batchv1.CronJob, monitor *monitoringv1alpha1.CronJobMonitor) *rig {
	r := &rig{
		clock:    clocktesting.NewFakePassiveClock(utc("09:00")),
		recorder: events.NewFakeRecorder(100),
		store: fake.NewClientBuilder().WithScheme(scheme).WithObjects(cj.DeepCopy(), monitor).
			WithStatusSubresource(monitor).Build(),
		fails:   map[string]error{},
		cronJob: cj,
	}
	failing := interceptor.NewClient(r.store, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := r.fails[fmt.Sprintf("%T", obj)]; err != nil {
				return err
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if err := r.fails[fmt.Sprintf("%T", list)]; err != nil {
				return err
			}
			return c.List(ctx, list, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if err := r.fails[sub]; err != nil {
				return err
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})
	r.CronJobMonitorReconciler = &CronJobMonitorReconciler{Client: failing, Clock: r.clock, Recorder: r.recorder}
	metrics.Forget(ns, monitorName) // the metrics outlive a spec
	return r
}

func hourly() *rig { return newRig(newCronJob("0 * * * *"), newMonitor()) }

// newMonitor has the defaults of the CRD.
func newMonitor() *monitoringv1alpha1.CronJobMonitor {
	return &monitoringv1alpha1.CronJobMonitor{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: monitorName, Generation: 1, CreationTimestamp: *stamp("09:00")},
		Spec: monitoringv1alpha1.CronJobMonitorSpec{
			CronJobRef:             monitoringv1alpha1.CronJobReference{Name: cronJobName},
			MaxConsecutiveFailures: 2,
			AlertAfterMissedRuns:   2,
			GracePeriodSeconds:     60,
			HistoryLimit:           10,
		},
	}
}

var podTemplate = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
	RestartPolicy: corev1.RestartPolicyNever,
	Containers:    []corev1.Container{{Name: "main", Image: "busybox"}},
}}

func newCronJob(schedule string) *batchv1.CronJob {
	return &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: cronJobName, UID: "nightly-uid"},
		Spec: batchv1.CronJobSpec{
			Schedule:    schedule,
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: podTemplate}},
		},
	}
}

func newJob(name string, owner *batchv1.CronJob) *batchv1.Job {
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, CreationTimestamp: *stamp("08:59:58")},
		Spec:       batchv1.JobSpec{Template: podTemplate},
	}
	if owner != nil {
		job.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(owner, batchv1.SchemeGroupVersion.WithKind("CronJob"))}
	}
	return job
}

// at reconciles at the given time, see utc, and returns the stored status.
func (r *rig) at(t string) monitoringv1alpha1.CronJobMonitorStatus {
	GinkgoHelper()
	Expect(r.try(t)).To(Succeed())
	return r.status()
}

// next reconciles at the time the last reconcile asked for.
func (r *rig) next() monitoringv1alpha1.CronJobMonitorStatus {
	GinkgoHelper()
	Expect(r.wake).To(BeNumerically(">", 0))
	return r.at(r.clock.Now().Add(r.wake).UTC().Format(time.DateTime))
}

// try reconciles at the given time.
func (r *rig) try(t string) error {
	r.clock.SetTime(utc(t))
	result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: ns, Name: monitorName}})
	r.wake = result.RequeueAfter
	return err
}

func (r *rig) status() monitoringv1alpha1.CronJobMonitorStatus {
	GinkgoHelper()
	monitor := newMonitor()
	Expect(r.store.Get(ctx, client.ObjectKeyFromObject(monitor), monitor)).To(Succeed())
	return monitor.Status
}

// emitted returns the events since the last call.
func (r *rig) emitted() []string {
	out := []string{}
	for len(r.recorder.Events) > 0 {
		out = append(out, <-r.recorder.Events)
	}
	return out
}

func (r *rig) editMonitor(edit func(*monitoringv1alpha1.CronJobMonitorSpec)) {
	GinkgoHelper()
	monitor := newMonitor()
	Expect(r.store.Get(ctx, client.ObjectKeyFromObject(monitor), monitor)).To(Succeed())
	edit(&monitor.Spec)
	monitor.Generation++
	Expect(r.store.Update(ctx, monitor)).To(Succeed())
}

func (r *rig) deleteCronJob() {
	GinkgoHelper()
	Expect(client.IgnoreNotFound(r.store.Delete(ctx, r.cronJob.DeepCopy()))).To(Succeed())
}

// setCronJob puts the first CronJob back, changed by the edits.
func (r *rig) setCronJob(edits ...func(*batchv1.CronJobSpec)) {
	GinkgoHelper()
	r.deleteCronJob()
	cj := r.cronJob.DeepCopy()
	for _, edit := range edits {
		edit(&cj.Spec)
	}
	Expect(r.store.Create(ctx, cj)).To(Succeed())
}

func suspended(cj *batchv1.CronJobSpec) { cj.Suspend = ptr.To(true) }

func withSchedule(expr string) func(*batchv1.CronJobSpec) {
	return func(cj *batchv1.CronJobSpec) { cj.Schedule = expr }
}

func withZone(zone string) func(*batchv1.CronJobSpec) {
	return func(cj *batchv1.CronJobSpec) { cj.TimeZone = &zone }
}

func (r *rig) deleteJob(name string) {
	GinkgoHelper()
	Expect(client.IgnoreNotFound(r.store.Delete(ctx, newJob(name, nil)))).To(Succeed())
}

// setJob creates a Job of the CronJob, or gives it a new status.
func (r *rig) setJob(name string, status batchv1.JobStatus) {
	GinkgoHelper()
	r.deleteJob(name)
	job := newJob(name, r.cronJob)
	job.Status = status
	Expect(r.store.Create(ctx, job)).To(Succeed())
}

func running(start string) batchv1.JobStatus {
	return batchv1.JobStatus{StartTime: stamp(start), Active: 1}
}

func succeeded(start, end string) batchv1.JobStatus {
	return batchv1.JobStatus{StartTime: stamp(start), CompletionTime: stamp(end), Succeeded: 1, Conditions: []batchv1.JobCondition{
		since(batchv1.JobSuccessCriteriaMet, end), since(batchv1.JobComplete, end),
	}}
}

// failed has no completionTime: Kubernetes sets it only on success.
func failed(start, end string) batchv1.JobStatus {
	return batchv1.JobStatus{StartTime: stamp(start), Failed: 1, Conditions: []batchv1.JobCondition{
		since(batchv1.JobFailureTarget, end), since(batchv1.JobFailed, end),
	}}
}

func since(condition batchv1.JobConditionType, t string) batchv1.JobCondition {
	return batchv1.JobCondition{Type: condition, Status: corev1.ConditionTrue, LastTransitionTime: *stamp(t)}
}

// counted is the value of cronguard_missed_runs_total.
func (r *rig) counted() float64 {
	return testutil.ToFloat64(metrics.MissedRunsTotal.WithLabelValues(ns, monitorName))
}

// utc reads "15:04", "15:04:05" or "2006-01-02 15:04:05". The day is 1 June
// 2050 unless given: meta.SetStatusCondition stamps conditions with the real
// time, and that must lie in the past here as it does in a cluster.
func utc(t string) time.Time {
	GinkgoHelper()
	if !strings.Contains(t, " ") {
		t = "2050-06-01 " + t
	}
	if strings.Count(t, ":") == 1 {
		t += ":00"
	}
	parsed, err := time.Parse(time.DateTime, t)
	Expect(err).NotTo(HaveOccurred())
	return parsed
}

// stamp is utc for the API types; stamp("") is nil.
func stamp(t string) *metav1.Time {
	if t == "" {
		return nil
	}
	return &metav1.Time{Time: utc(t)}
}

// beAt matches a *metav1.Time; beAt("") matches nil.
func beAt(t string) gomegatypes.GomegaMatcher {
	if t == "" {
		return BeNil()
	}
	return WithTransform(func(got *metav1.Time) time.Time { return ptr.Deref(got, metav1.Time{}).Time }, BeTemporally("==", utc(t)))
}

// verdict writes a condition as "Status Reason: message".
func verdict(st monitoringv1alpha1.CronJobMonitorStatus, condition string) string {
	c := meta.FindStatusCondition(st.Conditions, condition)
	if c == nil {
		return ""
	}
	return fmt.Sprintf("%s %s: %s", c.Status, c.Reason, c.Message)
}

// runsOf writes each run as "name phase start-end duration", and by how much
// it was late if it was.
func runsOf(st monitoringv1alpha1.CronJobMonitorStatus) []string {
	out := []string{}
	for _, rec := range st.RecentExecutions {
		s := fmt.Sprintf("%s %s %s", rec.JobName, rec.Phase, rec.StartTime.UTC().Format(time.TimeOnly))
		if rec.EndTime != nil {
			s += "-" + rec.EndTime.UTC().Format(time.TimeOnly)
		}
		if rec.DurationSeconds != nil {
			s += fmt.Sprintf(" %ds", *rec.DurationSeconds)
		}
		if ptr.Deref(rec.DriftSeconds, 0) != 0 {
			s += fmt.Sprintf(", %ds after %s", *rec.DriftSeconds, rec.ExpectedStartTime.UTC().Format(time.TimeOnly))
		}
		out = append(out, s)
	}
	return out
}
