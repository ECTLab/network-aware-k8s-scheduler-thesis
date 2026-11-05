// Command rescheduler is the adaptive review and redeployment controller
// (Chapter 3, Algorithm 2). Modes: observe | proposed | marchese.
package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/klog/v2"

	"thesis.local/netaware/pkg/rescheduler"
)

func main() {
	klog.InitFlags(nil)
	cfg := rescheduler.BindFlags(flag.CommandLine)
	flag.Parse()

	warnings, err := cfg.Validate()
	if err != nil {
		klog.ErrorS(err, "invalid configuration")
		os.Exit(2)
	}
	for _, w := range warnings {
		klog.Warning(w)
	}

	var restCfg *rest.Config
	if cfg.Kubeconfig != "" {
		restCfg, err = clientcmd.BuildConfigFromFlags("", cfg.Kubeconfig)
	} else {
		restCfg, err = rest.InClusterConfig()
	}
	if err != nil {
		klog.ErrorS(err, "cannot build Kubernetes client configuration")
		os.Exit(1)
	}
	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		klog.ErrorS(err, "cannot create Kubernetes client")
		os.Exit(1)
	}

	klog.InfoS("rescheduler starting", "mode", cfg.Mode, "estimator", cfg.Estimator,
		"reviewPeriod", cfg.ReviewPeriod, "delta", cfg.DeltaMs, "rho", cfg.Rho, "beta", cfg.Beta,
		"K", cfg.K, "T_cd", cfg.CooldownSeconds, "T_ban", cfg.BanSeconds, "eta", cfg.Eta,
		"T_W", cfg.WindowSeconds, "T_R", cfg.ResponseWindowSeconds, "dryRun", cfg.DryRun)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctrl := rescheduler.NewController(cfg, &rescheduler.Kube{CS: cs, Cfg: cfg})
	if err := ctrl.Run(ctx); err != nil {
		klog.ErrorS(err, "controller stopped")
		os.Exit(1)
	}
}
