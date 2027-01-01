/*
Copyright 2026 Dmitrii Zhukov.
Licensed under the Apache License, Version 2.0.
*/

package main

import (
	"context"
	"flag"
	"os"

	// Fallback only: time.LoadLocation prefers /usr/share/zoneinfo, which
	// distroless/static ships, so zone rules come from the base image digest;
	// this copy is as old as the Go release that built the binary.
	_ "time/tzdata"

	"github.com/prometheus/client_golang/prometheus"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	crmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/controller"
	"github.com/dmazhukov/cronguard/internal/metrics"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")

	// build-time variables set by -ldflags
	version   = "dev"
	commit    = "unknown"
	buildDate = "unknown"
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(monitoringv1alpha1.AddToScheme(scheme))
}

func main() {
	var (
		metricsAddr          string
		probeAddr            string
		enableLeaderElection bool
		namespace            string
		workers              int
		metricsSecure        bool
	)
	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", true,
		"Enable leader election for controller manager.")
	flag.StringVar(&namespace, "namespace", "", "Restrict watch to a single namespace. Empty means cluster-wide.")
	flag.BoolVar(&metricsSecure, "metrics-secure", false,
		"Serve /metrics over HTTPS with a self-signed certificate. Encryption only: it does not authenticate the scraper.")
	flag.IntVar(&workers, "max-concurrent-reconciles", 1,
		"Number of CronJobMonitors reconciled in parallel. Raise it when one slow monitor would otherwise delay the rest.")
	opts := zap.Options{Development: false}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	mgrOpts := ctrl.Options{
		Scheme: scheme,
		// Scrapers are not authenticated: controller-runtime's filter for that
		// pulls in k8s.io/apiserver and grows the binary from 44 to 72 MB.
		Metrics:                metricsserver.Options{BindAddress: metricsAddr, SecureServing: metricsSecure},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "cronguard.monitoring.cronguard.io",
	}
	// Nothing reads the pod template or the managed fields, and they are most of
	// a Job: with them, the cache of a large cluster does not fit the memory limit.
	stripManagedFields := cache.TransformStripManagedFields()
	mgrOpts.Cache.DefaultTransform = func(obj any) (any, error) {
		if job, ok := obj.(*batchv1.Job); ok {
			job.Spec.Template = corev1.PodTemplateSpec{}
		}
		return stripManagedFields(obj)
	}
	if namespace != "" {
		mgrOpts.Cache.DefaultNamespaces = map[string]cache.Config{namespace: {}}
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), mgrOpts)
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "cronguard_build_info",
		Help: "Build metadata",
	}, []string{"version", "commit", "build_date"})
	buildInfo.WithLabelValues(version, commit, buildDate).Set(1)
	// A runnable starts once this replica leads. A standby must export nothing:
	// it would repeat every gauge, and CronGuardOperatorDown has to notice when
	// no replica leads.
	if err := mgr.Add(manager.RunnableFunc(func(context.Context) error {
		crmetrics.Registry.MustRegister(metrics.NewCollector(mgr.GetClient()), buildInfo)
		metrics.MustRegister(crmetrics.Registry)
		return nil
	})); err != nil {
		setupLog.Error(err, "unable to add metrics")
		os.Exit(1)
	}

	if err := (&controller.CronJobMonitorReconciler{
		Client:                  mgr.GetClient(),
		Recorder:                mgr.GetEventRecorder("cronguard"),
		MaxConcurrentReconciles: workers,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "CronJobMonitor")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager",
		"version", version, "commit", commit, "buildDate", buildDate,
		"metricsAddr", metricsAddr, "probeAddr", probeAddr, "leaderElection", enableLeaderElection)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
