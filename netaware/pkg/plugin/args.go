package plugin

import (
	"fmt"
	"os"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	frameworkruntime "k8s.io/kubernetes/pkg/scheduler/framework/runtime"

	"thesis.local/netaware/pkg/netcost"
)

// Args are the plugin arguments set per scheduler profile in
// KubeSchedulerConfiguration.pluginConfig. Using different profiles with
// different `estimator` values gives the proposed method (p95) and the
// last-value / window-mean baselines with otherwise identical logic.
type Args struct {
	// Estimator: "p95" (proposed), "mean" or "last" (baselines), or
	// "marchese" (cost of the Marchese-Tomarchio baseline, netcost.MarcheseCost)
	// or "diktyo" (Filter and Score of the Diktyo baseline, netcost.DiktyoEvaluate).
	Estimator string `json:"estimator"`
	// Percentile is the alpha of the mixture percentile (0.95).
	Percentile float64 `json:"percentile"`
	// CollectorURL is the base URL of the collector service.
	CollectorURL string `json:"collectorURL"`
	// Namespace of the application; Pods elsewhere are ignored.
	Namespace string `json:"namespace"`
	// AppGraphConfigMap is the ConfigMap holding appgraph.json.
	AppGraphConfigMap string `json:"appGraphConfigMap"`
	// OperationConfigMap holds the active make-before-break operation.
	OperationConfigMap string `json:"operationConfigMap"`
	// WindowSeconds is T_W.
	WindowSeconds float64 `json:"windowSeconds"`
	// FreshSeconds is T_fresh.
	FreshSeconds float64 `json:"freshSeconds"`
	// MinSamples is N_min.
	MinSamples int `json:"minSamples"`
	// JRef is the score scale floor J_ref.
	JRef float64 `json:"jRef"`
	// WaitTimeoutSeconds is T_wait of the dependency order (PreFilter).
	WaitTimeoutSeconds float64 `json:"waitTimeoutSeconds"`
	// EnableOrdering toggles the PreFilter dependency order.
	EnableOrdering *bool `json:"enableOrdering"`
	// DependencyOrder selects which Pods are scheduled first:
	// "predecessors" (default, Chapter 3: the callers Pred(p) must have a
	// ready replica) or "dependencies" (the callees in the AppGroup
	// dependency list must have a scheduled Pod; this reproduces the
	// ReverseKahn order of Diktyo's TopologicalSort for a chain).
	DependencyOrder string `json:"dependencyOrder"`
	// RateWindowSeconds is the window used for lambda_c and r_e.
	RateWindowSeconds float64 `json:"rateWindowSeconds"`
	// CollectorTimeoutSeconds bounds every collector call.
	CollectorTimeoutSeconds float64 `json:"collectorTimeoutSeconds"`
}

// Values of Args.DependencyOrder.
const (
	OrderPredecessors = "predecessors"
	OrderDependencies = "dependencies"
)

func defaultArgs() Args {
	collector := os.Getenv("COLLECTOR_URL")
	if collector == "" {
		collector = "http://collector.thesis.svc.cluster.local:8000"
	}
	on := true
	return Args{
		Estimator:               string(netcost.EstimatorP95),
		Percentile:              0.95,
		CollectorURL:            collector,
		Namespace:               "thesis",
		AppGraphConfigMap:       "netaware-appgraph",
		OperationConfigMap:      "netaware-operation",
		WindowSeconds:           120,
		FreshSeconds:            10,
		MinSamples:              100,
		JRef:                    0.05,
		WaitTimeoutSeconds:      60,
		EnableOrdering:          &on,
		DependencyOrder:         OrderPredecessors,
		RateWindowSeconds:       60,
		CollectorTimeoutSeconds: 2,
	}
}

func decodeArgs(obj runtime.Object) (Args, error) {
	a := defaultArgs()
	if err := frameworkruntime.DecodeInto(obj, &a); err != nil {
		return a, fmt.Errorf("invalid %s args: %w", Name, err)
	}
	if !netcost.Estimator(a.Estimator).Valid() {
		return a, fmt.Errorf("%s: unknown estimator %q (want p95|mean|last|marchese|diktyo)", Name, a.Estimator)
	}
	if a.Percentile <= 0 || a.Percentile >= 1 {
		return a, fmt.Errorf("%s: percentile must be in (0,1)", Name)
	}
	if a.WindowSeconds <= 0 || a.FreshSeconds <= 0 || a.MinSamples < 1 || a.JRef < 0 {
		return a, fmt.Errorf("%s: windowSeconds, freshSeconds and minSamples must be positive, jRef >= 0", Name)
	}
	if a.JRef == 0 && a.Estimator != string(netcost.EstimatorMarchese) && a.Estimator != string(netcost.EstimatorDiktyo) {
		return a, fmt.Errorf("%s: jRef must be positive (jRef = 0, plain min-max, is reserved for the baselines)", Name)
	}
	if a.DependencyOrder == "" {
		a.DependencyOrder = OrderPredecessors
	}
	if a.DependencyOrder != OrderPredecessors && a.DependencyOrder != OrderDependencies {
		return a, fmt.Errorf("%s: dependencyOrder must be %q or %q", Name, OrderPredecessors, OrderDependencies)
	}
	if a.EnableOrdering == nil {
		on := true
		a.EnableOrdering = &on
	}
	return a, nil
}

func (a Args) params() netcost.Params {
	return netcost.Params{
		Estimator: netcost.Estimator(a.Estimator),
		Alpha:     a.Percentile,
		Validity:  netcost.Validity{FreshSeconds: a.FreshSeconds, MinSamples: a.MinSamples},
	}
}

func (a Args) waitTimeout() time.Duration {
	return time.Duration(a.WaitTimeoutSeconds * float64(time.Second))
}
