/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"

	batchv1 "k8s.io/api/batch/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/utils/ptr"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
)

// gathered is the value of a gauge, or the number of observations in a
// histogram, that has one series.
func gathered(from prometheus.Gatherer, name string) float64 {
	GinkgoHelper()
	families, err := from.Gather()
	Expect(err).NotTo(HaveOccurred())
	for _, family := range families {
		if family.GetName() == name {
			series := family.GetMetric()[0]
			return series.GetGauge().GetValue() + float64(series.GetHistogram().GetSampleCount())
		}
	}
	return -1
}

var _ = Describe("the manager", func() {
	It("follows the CronJob and its Jobs", func() {
		cj, monitor := newCronJob("0 * * * *"), newMonitor()
		monitor.Name = "live" // the metrics of the other specs are in the same process
		status := func() monitoringv1alpha1.CronJobMonitorStatus {
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(monitor), monitor)).To(Succeed())
			return monitor.Status
		}
		eventually := func(condition, want string) {
			GinkgoHelper()
			Eventually(func() string { return verdict(status(), condition) }, "20s").Should(HavePrefix(want))
		}
		report := func(job *batchv1.Job, status batchv1.JobStatus) {
			GinkgoHelper()
			if job.ResourceVersion == "" {
				Expect(k8sClient.Create(ctx, job)).To(Succeed())
			}
			job.Status = status
			Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())
		}

		Expect(k8sClient.Create(ctx, monitor)).To(Succeed())
		eventually(monitoringv1alpha1.ConditionReconciled, "False CronJobNotFound")
		Expect(k8sClient.Create(ctx, cj)).To(Succeed())
		eventually(monitoringv1alpha1.ConditionReconciled, "True")
		Expect(status().NextExpectedTime.Time).To(BeTemporally("~", time.Now(), time.Hour+time.Minute))
		cj.Spec.Suspend = ptr.To(true)
		Expect(k8sClient.Update(ctx, cj)).To(Succeed())
		eventually(monitoringv1alpha1.ConditionReconciled, "False CronJobSuspended")
		cj.Spec.Suspend = ptr.To(false)
		Expect(k8sClient.Update(ctx, cj)).To(Succeed())
		eventually(monitoringv1alpha1.ConditionReconciled, "True")

		now := time.Now().UTC().Format(time.DateTime)
		report(newJob("stray", nil), running(now))
		job := newJob("a", cj)
		report(job, running(now))
		Eventually(status, "20s").Should(HaveField("RecentExecutions", HaveLen(1)))
		report(job, succeeded(now, now))
		eventually(monitoringv1alpha1.ConditionExecutionHealthy, "True RecentSuccess")
		report(newJob("b", cj), failed(now, now))
		report(newJob("c", cj), failed(now, now))
		eventually(monitoringv1alpha1.ConditionExecutionHealthy, "False ConsecutiveFailures")

		Eventually(func() []eventsv1.Event {
			var list eventsv1.EventList
			Expect(k8sClient.List(ctx, &list, client.InNamespace(ns))).To(Succeed())
			return list.Items
		}, "20s").Should(ContainElement(And(
			HaveField("Regarding.Name", monitor.Name), HaveField("Type", "Warning"), HaveField("Reason", "ConsecutiveFailures"),
		)))
	})

	It("reconciles every monitor of a CronJob, and no other", func() {
		r := hourly()
		for _, name := range []string{"second", "others", "elsewhere"} {
			monitor := newMonitor()
			monitor.Name = name
			switch name {
			case "others":
				monitor.Spec.CronJobRef.Name = name
			case "elsewhere":
				monitor.Namespace = name
			}
			Expect(r.store.Create(ctx, monitor)).To(Succeed())
		}
		Expect(r.monitorsOf(ctx, ns, cronJobName)).To(ConsistOf(
			ctrl.Request{NamespacedName: client.ObjectKey{Namespace: ns, Name: monitorName}},
			ctrl.Request{NamespacedName: client.ObjectKey{Namespace: ns, Name: "second"}},
		))
	})

	It("runs as many workers as asked", func() {
		Expect(gathered(ctrlmetrics.Registry, "controller_runtime_max_concurrent_reconciles")).To(BeEquivalentTo(3))
	})
})
