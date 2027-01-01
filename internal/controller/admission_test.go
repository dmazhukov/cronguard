/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
)

var _ = Describe("the API server", func() {
	create := func(spec monitoringv1alpha1.CronJobMonitorSpec) (monitoringv1alpha1.CronJobMonitorSpec, error) {
		spec.CronJobRef.Name = cronJobName
		monitor := &monitoringv1alpha1.CronJobMonitor{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "admission"}, Spec: spec}
		err := k8sClient.Create(ctx, monitor, client.DryRunAll)
		return monitor.Spec, err
	}

	DescribeTable("admits", func(spec monitoringv1alpha1.CronJobMonitorSpec) {
		_, err := create(spec)
		Expect(err).NotTo(HaveOccurred())
	},
		Entry("five fields", monitoringv1alpha1.CronJobMonitorSpec{Schedule: "*/5  0-6 * * 1,3"}),
		Entry("a descriptor", monitoringv1alpha1.CronJobMonitorSpec{Schedule: "@daily"}),
		Entry("a schedule with a zone", monitoringv1alpha1.CronJobMonitorSpec{Schedule: "CRON_TZ=Europe/Berlin 0 3 * * *"}),
		Entry("a zone", monitoringv1alpha1.CronJobMonitorSpec{TimeZone: "America/New_York"}),
		Entry("a zone with an offset", monitoringv1alpha1.CronJobMonitorSpec{TimeZone: "Etc/GMT+3"}),
		Entry("a zone of one word", monitoringv1alpha1.CronJobMonitorSpec{TimeZone: "GMT"}),
		Entry("the longest grace", monitoringv1alpha1.CronJobMonitorSpec{GracePeriodSeconds: 86399}),
		Entry("thresholds equal to the history", monitoringv1alpha1.CronJobMonitorSpec{AlertAfterMissedRuns: 3, MaxConsecutiveFailures: 3, HistoryLimit: 3}),
	)

	DescribeTable("rejects", func(spec monitoringv1alpha1.CronJobMonitorSpec, message string) {
		_, err := create(spec)
		Expect(err).To(MatchError(ContainSubstring(message)))
	},
		Entry("words for a schedule", monitoringv1alpha1.CronJobMonitorSpec{Schedule: "definitely-not-a-cron"}, "schedule must be 5"),
		Entry("six fields", monitoringv1alpha1.CronJobMonitorSpec{Schedule: "0 0 3 * * *"}, "schedule must be 5"),
		Entry("@every", monitoringv1alpha1.CronJobMonitorSpec{Schedule: "@every 30s"}, "@every schedules are not supported"),
		Entry("a zone in lower case", monitoringv1alpha1.CronJobMonitorSpec{TimeZone: "est"}, "timeZone must be"),
		Entry("a day of grace", monitoringv1alpha1.CronJobMonitorSpec{GracePeriodSeconds: 86400}, "gracePeriodSeconds must be"),
		Entry("more missed runs than history", monitoringv1alpha1.CronJobMonitorSpec{AlertAfterMissedRuns: 11}, "alertAfterMissedRuns must be"),
		Entry("more failures than history", monitoringv1alpha1.CronJobMonitorSpec{MaxConsecutiveFailures: 11}, "maxConsecutiveFailures must be"),
	)

	It("fills in the documented defaults", func() {
		spec, err := create(monitoringv1alpha1.CronJobMonitorSpec{})
		Expect(err).NotTo(HaveOccurred())
		Expect(spec).To(Equal(newMonitor().Spec))
	})
})
