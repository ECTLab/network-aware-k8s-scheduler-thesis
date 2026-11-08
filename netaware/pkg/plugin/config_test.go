package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/kubernetes/pkg/scheduler/apis/config"
	"k8s.io/kubernetes/pkg/scheduler/apis/config/scheme"
	"sigs.k8s.io/yaml"

	v1 "k8s.io/api/core/v1"
)

// TestDeployedSchedulerConfig decodes the KubeSchedulerConfiguration of
// deploy/scheduler.yaml with the scheduler's own scheme and checks that
// every NetworkAware profile has valid plugin arguments.
// NETAWARE_SCHEDULER_YAML selects another file (e.g. deploy/pending/scheduler.yaml).
func TestDeployedSchedulerConfig(t *testing.T) {
	path := filepath.Join("..", "..", "..", "deploy", "scheduler.yaml")
	if p := os.Getenv("NETAWARE_SCHEDULER_YAML"); p != "" {
		path = p
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cm *v1.ConfigMap
	for _, doc := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n---\n") {
		if !strings.Contains(doc, "kind: ConfigMap") || !strings.Contains(doc, "name: netaware-scheduler-config\n") {
			continue
		}
		cm = &v1.ConfigMap{}
		if err := yaml.UnmarshalStrict([]byte(doc), cm); err != nil {
			t.Fatal(err)
		}
	}
	if cm == nil {
		t.Fatal("scheduler ConfigMap not found")
	}
	obj, _, err := scheme.Codecs.UniversalDecoder().Decode([]byte(cm.Data["scheduler-config.yaml"]), nil, nil)
	if err != nil {
		t.Fatalf("invalid KubeSchedulerConfiguration: %v", err)
	}
	cfg, ok := obj.(*config.KubeSchedulerConfiguration)
	if !ok {
		t.Fatalf("unexpected type %T", obj)
	}
	want := map[string]string{"netaware-p95": "p95", "netaware-mean": "mean", "netaware-last": "last",
		"netaware-marchese": "marchese", "netaware-diktyo": "diktyo"}
	if len(cfg.Profiles) < 4 || len(cfg.Profiles) > len(want) {
		t.Fatalf("got %d profiles", len(cfg.Profiles))
	}
	for _, prof := range cfg.Profiles {
		est, known := want[prof.SchedulerName]
		if !known {
			t.Fatalf("unexpected profile %s", prof.SchedulerName)
		}
		enabled := false
		for _, p := range prof.Plugins.MultiPoint.Enabled {
			if p.Name == Name && p.Weight > 0 {
				enabled = true
			}
		}
		if !enabled {
			t.Fatalf("%s: NetworkAware not enabled with a weight", prof.SchedulerName)
		}
		var args runtime.Object
		for _, pc := range prof.PluginConfig {
			if pc.Name == Name {
				args = pc.Args
			}
		}
		a, err := decodeArgs(args)
		if err != nil {
			t.Fatalf("%s: %v", prof.SchedulerName, err)
		}
		wantJRef := 0.05
		wantOrder := OrderPredecessors
		switch est {
		case "marchese":
			wantJRef = 0 // plain min-max for the baseline
		case "diktyo":
			wantJRef, wantOrder = 0, OrderDependencies // NormalizeScore; ReverseKahn order
		}
		if a.Estimator != est || a.WindowSeconds != 120 || a.MinSamples != 100 || a.JRef != wantJRef ||
			a.DependencyOrder != wantOrder {
			t.Fatalf("%s: unexpected args %+v", prof.SchedulerName, a)
		}
	}
}
