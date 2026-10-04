package fixedscore

import (
	"context"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/klog/v2"
	fwk "k8s.io/kube-scheduler/framework"
)

// Name is the name used to register and configure this plugin.
const Name = "FixedScore"

// FixedScore is our first experimental Score plugin.
//
// At this stage it does not use network latency.
// It only assigns predetermined scores to the three worker nodes.
type FixedScore struct{}

// Compile-time check:
// FixedScore must implement the Kubernetes ScorePlugin interface.
var _ fwk.ScorePlugin = &FixedScore{}

// Name returns the plugin name.
func (pl *FixedScore) Name() string {
	return Name
}

// Score is called once for every node that successfully passed
// the Kubernetes filtering phase.
func (pl *FixedScore) Score(
	ctx context.Context,
	state fwk.CycleState,
	pod *v1.Pod,
	nodeInfo fwk.NodeInfo,
) (int64, *fwk.Status) {

	node := nodeInfo.Node()

	if node == nil {
		return 0, fwk.NewStatus(
			fwk.Error,
			"node information is not available",
		)
	}

	var score int64

	switch node.Name {

	case "desktop-worker":
		score = 20

	case "desktop-worker2":
		score = 100

	case "desktop-worker3":
		score = 40

	default:
		score = 0
	}

	klog.FromContext(ctx).Info(
		"FixedScore evaluated node",
		"pod",
		pod.Namespace+"/"+pod.Name,
		"node",
		node.Name,
		"score",
		score,
	)

	return score, nil
}

// ScoreExtensions tells Kubernetes that this first version
// does not implement NormalizeScore.
func (pl *FixedScore) ScoreExtensions() fwk.ScoreExtensions {
	return nil
}

// New creates a new FixedScore plugin instance.
//
// Kubernetes calls this function when the scheduler starts
// and initializes the configured plugin.
func New(
	_ context.Context,
	_ runtime.Object,
	_ fwk.Handle,
) (fwk.Plugin, error) {

	return &FixedScore{}, nil
}