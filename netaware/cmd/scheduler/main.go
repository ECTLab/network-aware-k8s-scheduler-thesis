// Command scheduler is kube-scheduler with the NetworkAware plugin
// registered. Profiles (proposed method and baselines) are selected in
// KubeSchedulerConfiguration (deploy/scheduler/configmap.yaml).
package main

import (
	"os"

	"k8s.io/component-base/cli"
	_ "k8s.io/component-base/metrics/prometheus/clientgo"
	_ "k8s.io/component-base/metrics/prometheus/version"
	"k8s.io/kubernetes/cmd/kube-scheduler/app"

	"thesis.local/netaware/pkg/plugin"
)

func main() {
	command := app.NewSchedulerCommand(
		app.WithPlugin(plugin.Name, plugin.New),
	)
	os.Exit(cli.Run(command))
}
