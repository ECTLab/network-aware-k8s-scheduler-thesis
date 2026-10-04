package networkscore

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/klog/v2"
	fwk "k8s.io/kube-scheduler/framework"
)

const (
	// Name is the name used by kube-scheduler configuration.
	Name = "NetworkScore"

	// Pods that want network-aware scheduling declare their
	// dependencies through this annotation.
	dependencyAnnotation = "thesis.network/dependencies"

	// In the current pilot environment, microservice Pods
	// are identified using the "app" label.
	dependencyLabelKey = "app"

	// Internal Kubernetes DNS address of the collector.
	defaultCollectorURL = "http://latency-collector.thesis.svc.cluster.local:8000"
)

// stateKey identifies the data that PreScore stores in CycleState
// and Score reads later during the same scheduling cycle.
const stateKey fwk.StateKey = Name

// NetworkScore is our network-aware scheduling plugin.
type NetworkScore struct {
	handle       fwk.Handle
	collectorURL string
	httpClient   *http.Client
}

// Confirm at compile time that NetworkScore implements
// both required extension-point interfaces.
var _ fwk.PreScorePlugin = &NetworkScore{}
var _ fwk.ScorePlugin = &NetworkScore{}

// measurement represents one record returned by
// GET /latest from the latency collector.
type measurement struct {
	SourceNode      string  `json:"source_node"`
	DestinationNode string  `json:"destination_node"`
	DestinationIP   string  `json:"destination_ip"`
	RTTMs           float64 `json:"rtt_ms"`
	Status          string  `json:"status"`
}

// networkState contains data calculated once in PreScore
// and reused by Score.
type networkState struct {
	Scores          map[string]int64
	Costs           map[string]float64
	DependencyHosts map[string][]string
}

// Clone is required because networkState is stored
// inside Kubernetes CycleState.
func (s *networkState) Clone() fwk.StateData {
	copyState := &networkState{
		Scores:          make(map[string]int64, len(s.Scores)),
		Costs:           make(map[string]float64, len(s.Costs)),
		DependencyHosts: make(map[string][]string, len(s.DependencyHosts)),
	}

	for node, score := range s.Scores {
		copyState.Scores[node] = score
	}

	for node, cost := range s.Costs {
		copyState.Costs[node] = cost
	}

	for dependency, hosts := range s.DependencyHosts {
		copyState.DependencyHosts[dependency] =
			append([]string(nil), hosts...)
	}

	return copyState
}

// Name returns the plugin name.
func (pl *NetworkScore) Name() string {
	return Name
}

// New creates one NetworkScore plugin instance when
// kube-scheduler starts.
func New(
	_ context.Context,
	_ runtime.Object,
	handle fwk.Handle,
) (fwk.Plugin, error) {

	collectorURL := os.Getenv("COLLECTOR_URL")

	if collectorURL == "" {
		collectorURL = defaultCollectorURL
	}

	collectorURL = strings.TrimRight(
		collectorURL,
		"/",
	)

	klog.InfoS(
		"NetworkScore plugin initialized",
		"collectorURL",
		collectorURL,
	)

	return &NetworkScore{
		handle:       handle,
		collectorURL: collectorURL,

		httpClient: &http.Client{
			Timeout: 3 * time.Second,
		},
	}, nil
}

// parseDependencies reads:
// thesis.network/dependencies: "service-b,service-c"
func parseDependencies(
	pod *v1.Pod,
) []string {

	if pod.Annotations == nil {
		return nil
	}

	raw := strings.TrimSpace(
		pod.Annotations[dependencyAnnotation],
	)

	if raw == "" {
		return nil
	}

	parts := strings.Split(raw, ",")

	dependencies := make([]string, 0, len(parts))
	seen := make(map[string]bool)

	for _, part := range parts {

		name := strings.TrimSpace(part)

		if name == "" {
			continue
		}

		if seen[name] {
			continue
		}

		seen[name] = true

		dependencies = append(
			dependencies,
			name,
		)
	}

	return dependencies
}

// findDependencyHosts discovers the worker nodes on which
// the dependency Pods are currently running.
func (pl *NetworkScore) findDependencyHosts(
	ctx context.Context,
	namespace string,
	dependencies []string,
) (map[string][]string, error) {

	result := make(
		map[string][]string,
	)

	for _, dependency := range dependencies {

		labelSelector := fmt.Sprintf(
			"%s=%s",
			dependencyLabelKey,
			dependency,
		)

		pods, err := pl.handle.
			ClientSet().
			CoreV1().
			Pods(namespace).
			List(
				ctx,
				metav1.ListOptions{
					LabelSelector: labelSelector,
				},
			)

		if err != nil {
			return nil, fmt.Errorf(
				"cannot list pods for dependency %s: %w",
				dependency,
				err,
			)
		}

		hosts := make([]string, 0)

		for _, dependencyPod := range pods.Items {

			if dependencyPod.Status.Phase != v1.PodRunning {
				continue
			}

			if dependencyPod.Spec.NodeName == "" {
				continue
			}

			hosts = append(
				hosts,
				dependencyPod.Spec.NodeName,
			)
		}

		if len(hosts) == 0 {
			return nil, fmt.Errorf(
				"no running pod found for dependency %s",
				dependency,
			)
		}

		result[dependency] = hosts
	}

	return result, nil
}

// pairKey creates a unique key for one directed network path.
func pairKey(
	source string,
	destination string,
) string {

	return source + "->" + destination
}

// fetchLatestLatencies requests the most recent measurements
// from the latency collector.
func (pl *NetworkScore) fetchLatestLatencies(
	ctx context.Context,
) (map[string]float64, error) {

	url := pl.collectorURL + "/latest"

	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		url,
		nil,
	)

	if err != nil {
		return nil, err
	}

	response, err := pl.httpClient.Do(
		request,
	)

	if err != nil {
		return nil, fmt.Errorf(
			"collector request failed: %w",
			err,
		)
	}

	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(
			"collector returned HTTP status %d",
			response.StatusCode,
		)
	}

	var measurements []measurement

	if err := json.NewDecoder(
		response.Body,
	).Decode(&measurements); err != nil {

		return nil, fmt.Errorf(
			"cannot decode collector response: %w",
			err,
		)
	}

	matrix := make(
		map[string]float64,
	)

	for _, item := range measurements {

		if item.Status != "ok" {
			continue
		}

		key := pairKey(
			item.SourceNode,
			item.DestinationNode,
		)

		matrix[key] = item.RTTMs
	}

	return matrix, nil
}

// latency returns the current directed RTT between two nodes.
//
// For a candidate and dependency on the same node,
// the first prototype uses a cost of zero.
func latency(
	matrix map[string]float64,
	source string,
	destination string,
) (float64, error) {

	if source == destination {
		return 0.0, nil
	}

	key := pairKey(
		source,
		destination,
	)

	value, found := matrix[key]

	if !found {
		return 0, fmt.Errorf(
			"no RTT measurement for %s -> %s",
			source,
			destination,
		)
	}

	return value, nil
}

// PreScore runs once after Kubernetes finishes filtering.
//
// It:
//  1. Reads Pod dependencies.
//  2. Finds the nodes hosting those dependencies.
//  3. Reads the latest RTT matrix from the collector.
//  4. Calculates network cost for every feasible candidate.
//  5. Converts costs to Kubernetes scores.
//  6. Stores the result in CycleState.
func (pl *NetworkScore) PreScore(
	ctx context.Context,
	state fwk.CycleState,
	pod *v1.Pod,
	nodes []fwk.NodeInfo,
) *fwk.Status {

	dependencies := parseDependencies(
		pod,
	)

	// If the Pod has no dependency annotation,
	// this plugin does not participate in scoring it.
	if len(dependencies) == 0 {

		klog.FromContext(ctx).Info(
			"NetworkScore skipped: pod has no dependency annotation",
			"pod",
			pod.Namespace+"/"+pod.Name,
		)

		return fwk.NewStatus(
			fwk.Skip,
			"pod has no network dependencies",
		)
	}

	dependencyHosts, err :=
		pl.findDependencyHosts(
			ctx,
			pod.Namespace,
			dependencies,
		)

	if err != nil {
		return fwk.NewStatus(
			fwk.Error,
			err.Error(),
		)
	}

	matrix, err :=
		pl.fetchLatestLatencies(
			ctx,
		)

	if err != nil {
		return fwk.NewStatus(
			fwk.Error,
			err.Error(),
		)
	}

	costs := make(
		map[string]float64,
	)

	// Calculate network cost for every node that
	// already passed Kubernetes filtering.
	for _, nodeInfo := range nodes {

		node := nodeInfo.Node()

		if node == nil {
			return fwk.NewStatus(
				fwk.Error,
				"node information is unavailable",
			)
		}

		totalCost := 0.0

		for _, dependency := range dependencies {

			hosts :=
				dependencyHosts[dependency]

			dependencyCost := 0.0

			for _, host := range hosts {

				rtt, err := latency(
					matrix,
					node.Name,
					host,
				)

				if err != nil {
					return fwk.NewStatus(
						fwk.Error,
						err.Error(),
					)
				}

				dependencyCost += rtt
			}

			// If a dependency has multiple running replicas,
			// use the average RTT to those replicas.
			dependencyCost /=
				float64(len(hosts))

			totalCost +=
				dependencyCost
		}

		costs[node.Name] =
			totalCost
	}

	if len(costs) == 0 {
		return fwk.NewStatus(
			fwk.Error,
			"no feasible worker nodes were received by NetworkScore",
		)
	}

	minCost :=
		math.Inf(1)

	maxCost :=
		math.Inf(-1)

	for _, cost := range costs {

		if cost < minCost {
			minCost = cost
		}

		if cost > maxCost {
			maxCost = cost
		}
	}

	scores := make(
		map[string]int64,
		len(costs),
	)

	for nodeName, cost :=
		range costs {

		var score int64

		// If all candidates have exactly the same network cost,
		// the network metric cannot distinguish them.
		if math.Abs(
			maxCost-minCost,
		) < 0.000001 {

			score = fwk.MaxScore

		} else {

			normalized :=
				float64(fwk.MaxScore) *
					(maxCost - cost) /
					(maxCost - minCost)

			score =
				int64(
					math.Round(
						normalized,
					),
				)
		}

		if score < fwk.MinScore {
			score = fwk.MinScore
		}

		if score > fwk.MaxScore {
			score = fwk.MaxScore
		}

		scores[nodeName] =
			score

		klog.FromContext(ctx).Info(
			"NetworkScore prepared candidate",
			"pod",
			pod.Namespace+"/"+pod.Name,
			"node",
			nodeName,
			"networkCostMs",
			cost,
			"score",
			score,
		)
	}

	state.Write(
		stateKey,
		&networkState{
			Scores:
				scores,

			Costs:
				costs,

			DependencyHosts:
				dependencyHosts,
		},
	)

	return nil
}

// Score runs once for each node that passed filtering.
//
// Heavy network/API work has already been completed in PreScore.
// Score only reads the value prepared in CycleState.
func (pl *NetworkScore) Score(
	ctx context.Context,
	state fwk.CycleState,
	pod *v1.Pod,
	nodeInfo fwk.NodeInfo,
) (int64, *fwk.Status) {

	node := nodeInfo.Node()

	if node == nil {
		return 0, fwk.NewStatus(
			fwk.Error,
			"node information is unavailable",
		)
	}

	data, err :=
		state.Read(
			stateKey,
		)

	if err != nil {
		return 0, fwk.NewStatus(
			fwk.Error,
			fmt.Sprintf(
				"cannot read NetworkScore state: %v",
				err,
			),
		)
	}

	networkData, ok :=
		data.(*networkState)

	if !ok {
		return 0, fwk.NewStatus(
			fwk.Error,
			"invalid NetworkScore state",
		)
	}

	score, found :=
		networkData.Scores[node.Name]

	if !found {
		return 0, fwk.NewStatus(
			fwk.Error,
			fmt.Sprintf(
				"no network score prepared for node %s",
				node.Name,
			),
		)
	}

	cost :=
		networkData.Costs[node.Name]

	klog.FromContext(ctx).Info(
		"NetworkScore evaluated node",
		"pod",
		pod.Namespace+"/"+pod.Name,
		"node",
		node.Name,
		"networkCostMs",
		cost,
		"score",
		score,
	)

	return score, nil
}

// We already normalize scores inside PreScore,
// therefore a separate NormalizeScore extension
// is not required in this prototype.
func (pl *NetworkScore) ScoreExtensions() fwk.ScoreExtensions {
	return nil
}