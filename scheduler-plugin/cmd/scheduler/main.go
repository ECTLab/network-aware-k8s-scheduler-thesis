package main

import (
	"os"

	"k8s.io/component-base/cli"

	_ "k8s.io/component-base/metrics/prometheus/clientgo"
	_ "k8s.io/component-base/metrics/prometheus/version"

	"k8s.io/kubernetes/cmd/kube-scheduler/app"

	"thesis.local/scheduler-plugin/pkg/networkscore"
)

func main() {

	command := app.NewSchedulerCommand(
		app.WithPlugin(
			networkscore.Name,
			networkscore.New,
		),
	)

	code := cli.Run(command)

	os.Exit(code)
}