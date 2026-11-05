// Package plugin implements the network-aware Scheduling Framework plugin
// of Chapter 3 (Algorithm 1, initial placement):
//
//	PreFilter  dependency order (Pred(p) ready or T_wait elapsed) and the
//	           pin of the new replica of an active make-before-break move
//	Filter     only the move's target node is feasible for that replica
//	PreScore   J(p,n) for F_v(p) and min-max scores with floor J_ref,
//	           stored in CycleState
//	Score      returns the stored score (no NormalizeScore needed)
package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/informers"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
	fwk "k8s.io/kube-scheduler/framework"

	"thesis.local/netaware/pkg/appgraph"
	"thesis.local/netaware/pkg/cluster"
	"thesis.local/netaware/pkg/netcost"
	"thesis.local/netaware/pkg/telemetry"
)

// Name is the plugin name used in KubeSchedulerConfiguration.
const Name = "NetworkAware"

const (
	preFilterKey fwk.StateKey = Name + "/prefilter"
	preScoreKey  fwk.StateKey = Name + "/prescore"
)

var (
	_ fwk.PreFilterPlugin = &NetworkAware{}
	_ fwk.FilterPlugin    = &NetworkAware{}
	_ fwk.PreScorePlugin  = &NetworkAware{}
	_ fwk.ScorePlugin     = &NetworkAware{}
)

// NetworkAware is the plugin instance (one per scheduler profile).
type NetworkAware struct {
	handle    fwk.Handle
	args      Args
	params    netcost.Params
	tel       *telemetry.Client
	podLister corelisters.PodLister
	cmLister  corelisters.ConfigMapLister

	mu      sync.Mutex
	waiting map[string]*v1.Pod // Pods rejected by the dependency order

	ratesMu  sync.Mutex
	rates    *netcost.Rates
	ratesAt  time.Time
	profile  string
	eventsCh chan telemetry.Event
}

// New creates the plugin.
func New(ctx context.Context, obj runtime.Object, h fwk.Handle) (fwk.Plugin, error) {
	args, err := decodeArgs(obj)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(args.CollectorTimeoutSeconds * float64(time.Second))

	// Pods come from the scheduler's shared informer; ConfigMaps from a
	// small informer restricted to the application namespace.
	podLister := h.SharedInformerFactory().Core().V1().Pods().Lister()
	cmFactory := informers.NewSharedInformerFactoryWithOptions(h.ClientSet(), 0, informers.WithNamespace(args.Namespace))
	cmInformer := cmFactory.Core().V1().ConfigMaps()
	cmLister := cmInformer.Lister()
	cmFactory.Start(ctx.Done())
	syncCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if !cache.WaitForCacheSync(syncCtx.Done(), cmInformer.Informer().HasSynced) {
		klog.Warning("NetworkAware: ConfigMap cache not synced yet; continuing")
	}

	pl := &NetworkAware{
		handle:    h,
		args:      args,
		params:    args.params(),
		tel:       telemetry.New(args.CollectorURL, timeout),
		podLister: podLister,
		cmLister:  cmLister,
		waiting:   map[string]*v1.Pod{},
		profile:   args.Estimator,
		eventsCh:  make(chan telemetry.Event, 256),
	}
	go pl.activator(ctx)
	go pl.eventSender(ctx)

	klog.InfoS("NetworkAware plugin initialized",
		"estimator", args.Estimator, "collector", args.CollectorURL,
		"namespace", args.Namespace, "windowSeconds", args.WindowSeconds,
		"freshSeconds", args.FreshSeconds, "minSamples", args.MinSamples,
		"jRef", args.JRef, "waitTimeoutSeconds", args.WaitTimeoutSeconds,
		"ordering", *args.EnableOrdering)
	return pl, nil
}

// Name returns the plugin name.
func (pl *NetworkAware) Name() string { return Name }

// ---------------------------------------------------------------------------
// Shared helpers

func (pl *NetworkAware) graph() (*appgraph.Graph, error) {
	cm, err := pl.cmLister.ConfigMaps(pl.args.Namespace).Get(pl.args.AppGraphConfigMap)
	if err != nil {
		return nil, err
	}
	return cluster.ParseAppGraph(cm)
}

func (pl *NetworkAware) operation() *cluster.Operation {
	cm, err := pl.cmLister.ConfigMaps(pl.args.Namespace).Get(pl.args.OperationConfigMap)
	if err != nil {
		return nil
	}
	op, err := cluster.ParseOperation(cm)
	if err != nil {
		klog.ErrorS(err, "NetworkAware: invalid operation record")
		return nil
	}
	return op
}

func (pl *NetworkAware) cachedRates(ctx context.Context) *netcost.Rates {
	pl.ratesMu.Lock()
	defer pl.ratesMu.Unlock()
	if pl.rates != nil && time.Since(pl.ratesAt) < 5*time.Second {
		return pl.rates
	}
	r, err := pl.tel.Rates(ctx, pl.args.RateWindowSeconds)
	if err != nil {
		klog.V(2).InfoS("NetworkAware: rates unavailable, using documented m_e and equal chain weights", "err", err)
		return nil
	}
	pl.rates, pl.ratesAt = r, time.Now()
	return r
}

// missingPredecessors returns Pred(p) services without a ready replica.
func (pl *NetworkAware) missingPredecessors(g *appgraph.Graph, service, ns string) []string {
	var missing []string
	for _, pred := range g.Predecessors(service) {
		sel := labels.SelectorFromSet(labels.Set{g.ServiceLabel: pred})
		pods, err := pl.podLister.Pods(ns).List(sel)
		if err != nil {
			missing = append(missing, pred)
			continue
		}
		ready := false
		for _, p := range pods {
			if cluster.IsReady(p) {
				ready = true
				break
			}
		}
		if !ready {
			missing = append(missing, pred)
		}
	}
	return missing
}

func podKey(p *v1.Pod) string { return p.Namespace + "/" + p.Name }

// activator re-activates Pods rejected by the dependency order as soon as
// their predecessors become ready or T_wait elapses. (Readiness changes of
// other Pods are not scheduler queueing events, so without this the Pod
// would wait for the periodic unschedulable-queue flush.)
func (pl *NetworkAware) activator(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	logger := klog.FromContext(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		g, err := pl.graph()
		pl.mu.Lock()
		toActivate := map[string]*v1.Pod{}
		for key, old := range pl.waiting {
			cur, err2 := pl.podLister.Pods(old.Namespace).Get(old.Name)
			if err2 != nil || cur.Spec.NodeName != "" || cur.UID != old.UID {
				delete(pl.waiting, key)
				continue
			}
			timedOut := time.Since(cur.CreationTimestamp.Time) >= pl.args.waitTimeout()
			ready := err == nil && len(pl.missingPredecessors(g, cluster.ServiceOf(cur, g.ServiceLabel), cur.Namespace)) == 0
			if timedOut || ready || err != nil {
				toActivate[key] = cur
				delete(pl.waiting, key)
			}
		}
		pl.mu.Unlock()
		if len(toActivate) > 0 {
			pl.handle.Activate(logger, toActivate)
		}
	}
}

func (pl *NetworkAware) emit(e telemetry.Event) {
	select {
	case pl.eventsCh <- e:
	default: // never block scheduling for telemetry
	}
}

func (pl *NetworkAware) eventSender(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-pl.eventsCh:
			batch := []telemetry.Event{e}
			for len(batch) < 50 {
				select {
				case e2 := <-pl.eventsCh:
					batch = append(batch, e2)
					continue
				default:
				}
				break
			}
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if err := pl.tel.PostEvents(cctx, batch); err != nil {
				klog.V(3).InfoS("NetworkAware: cannot post events", "err", err)
			}
			cancel()
		}
	}
}

// ---------------------------------------------------------------------------
// PreFilter / Filter

type preFilterState struct {
	PinnedNode string
}

func (s *preFilterState) Clone() fwk.StateData { c := *s; return &c }

// PreFilter implements Phase 0 of Algorithm 1 and the pin of step 2 of the
// make-before-break move.
func (pl *NetworkAware) PreFilter(ctx context.Context, state fwk.CycleState, pod *v1.Pod, _ []fwk.NodeInfo) (*fwk.PreFilterResult, *fwk.Status) {
	if pod.Namespace != pl.args.Namespace {
		return nil, fwk.NewStatus(fwk.Skip)
	}
	if target, ok := cluster.PinnedTarget(pl.operation(), pod); ok {
		state.Write(preFilterKey, &preFilterState{PinnedNode: target})
		klog.FromContext(ctx).Info("NetworkAware: pinning replacement replica", "pod", podKey(pod), "target", target)
		return &fwk.PreFilterResult{NodeNames: sets.New(target)}, nil
	}
	if !*pl.args.EnableOrdering {
		return nil, fwk.NewStatus(fwk.Skip)
	}
	g, err := pl.graph()
	if err != nil {
		return nil, fwk.NewStatus(fwk.Skip)
	}
	svc := cluster.ServiceOf(pod, g.ServiceLabel)
	if !g.HasService(svc) {
		return nil, fwk.NewStatus(fwk.Skip)
	}
	missing := pl.missingPredecessors(g, svc, pod.Namespace)
	if len(missing) == 0 {
		return nil, fwk.NewStatus(fwk.Skip)
	}
	waited := time.Since(pod.CreationTimestamp.Time)
	if waited >= pl.args.waitTimeout() {
		klog.FromContext(ctx).Info("NetworkAware: T_wait elapsed, scheduling without predecessors",
			"pod", podKey(pod), "missing", missing)
		return nil, fwk.NewStatus(fwk.Skip)
	}
	pl.mu.Lock()
	pl.waiting[podKey(pod)] = pod
	pl.mu.Unlock()
	return nil, fwk.NewStatus(fwk.UnschedulableAndUnresolvable,
		fmt.Sprintf("waiting for predecessors %v (%.0fs of T_wait=%.0fs)", missing, waited.Seconds(), pl.args.WaitTimeoutSeconds))
}

// PreFilterExtensions is not needed.
func (pl *NetworkAware) PreFilterExtensions() fwk.PreFilterExtensions { return nil }

// Filter rejects every node except the move target for the pinned replica.
// (The optional bandwidth constraint B_e^min is disabled in the baseline
// configuration of the thesis and therefore not implemented.)
func (pl *NetworkAware) Filter(_ context.Context, state fwk.CycleState, _ *v1.Pod, nodeInfo fwk.NodeInfo) *fwk.Status {
	data, err := state.Read(preFilterKey)
	if err != nil {
		return nil
	}
	s, ok := data.(*preFilterState)
	if !ok || s.PinnedNode == "" {
		return nil
	}
	if node := nodeInfo.Node(); node == nil || node.Name != s.PinnedNode {
		return fwk.NewStatus(fwk.UnschedulableAndUnresolvable, "node is not the target of the active move")
	}
	return nil
}

// ---------------------------------------------------------------------------
// PreScore / Score

type preScoreState struct {
	Scores map[string]int64
}

func (s *preScoreState) Clone() fwk.StateData {
	c := &preScoreState{Scores: make(map[string]int64, len(s.Scores))}
	for k, v := range s.Scores {
		c.Scores[k] = v
	}
	return c
}

type nodeLog struct {
	Node     string             `json:"node"`
	Complete bool               `json:"complete"`
	J        float64            `json:"J"`
	N        map[string]float64 `json:"N_ms"`
	Score    int64              `json:"score"`
}

// PreScore implements Phases 1-3 of Algorithm 1.
func (pl *NetworkAware) PreScore(ctx context.Context, state fwk.CycleState, pod *v1.Pod, nodes []fwk.NodeInfo) *fwk.Status {
	start := time.Now()
	if pod.Namespace != pl.args.Namespace {
		return fwk.NewStatus(fwk.Skip)
	}
	g, err := pl.graph()
	if err != nil {
		klog.FromContext(ctx).Error(err, "NetworkAware: app graph unavailable")
		return fwk.NewStatus(fwk.Skip)
	}
	svc := cluster.ServiceOf(pod, g.ServiceLabel)
	if !g.HasService(svc) {
		return fwk.NewStatus(fwk.Skip)
	}

	names := make([]string, 0, len(nodes))
	for _, ni := range nodes {
		if n := ni.Node(); n != nil {
			names = append(names, n.Name)
		}
	}
	sort.Strings(names)

	pods, err := pl.podLister.Pods(pod.Namespace).List(labels.Everything())
	if err != nil {
		return fwk.AsStatus(err)
	}
	placements := cluster.Placements(pods, g.ServiceLabel, map[string]bool{string(pod.UID): true})
	model := netcost.BuildPodModel(g, svc, placements, pl.cachedRates(ctx))

	reason := ""
	costs := map[string]float64{}
	var details []nodeLog
	if !model.Evaluable() {
		reason = "no evaluable dependency"
	} else if snap, err := pl.tel.Windows(ctx, pl.args.WindowSeconds); err != nil {
		reason = "collector unavailable: " + err.Error()
	} else {
		for _, n := range names {
			nc := model.Evaluate(pl.params, snap, n)
			if pl.params.Estimator == netcost.EstimatorMarchese {
				// baseline: the cost is the Marchese-Tomarchio communication
				// cost; N is still logged (window mean) for comparison.
				own := 1 // the Pod being placed
				for _, k := range placements[svc] {
					own += k
				}
				mc, ok := model.MarcheseCost(snap, pl.params.Validity, n, own)
				nc.J, nc.Complete = mc, ok && nc.Complete
			}
			if nc.Complete {
				costs[n] = nc.J
			}
			details = append(details, nodeLog{Node: n, Complete: nc.Complete, J: nc.J, N: nc.N})
		}
		if len(costs) == 0 {
			reason = "no node with complete evidence"
		}
	}
	scores := netcost.Scores(names, costs, pl.args.JRef)
	state.Write(preScoreKey, &preScoreState{Scores: scores})

	best, bestJ := "", 0.0
	for n, j := range costs {
		if best == "" || j < bestJ || (j == bestJ && n < best) {
			best, bestJ = n, j
		}
	}
	for i := range details {
		details[i].Score = scores[details[i].Node]
	}
	elapsed := time.Since(start)
	logged, _ := json.Marshal(details)
	klog.FromContext(ctx).Info("NetworkAware PreScore",
		"pod", podKey(pod), "service", svc, "estimator", pl.args.Estimator,
		"bestNetworkNode", best, "neutralReason", reason,
		"nodes", string(logged), "durationMs", float64(elapsed.Microseconds())/1000)
	pl.emit(telemetry.Event{
		TS: float64(time.Now().UnixNano()) / 1e9, Source: "scheduler", Type: "prescore",
		Data: map[string]any{
			"pod": podKey(pod), "service": svc, "estimator": pl.args.Estimator,
			"best_network_node": best, "neutral_reason": reason, "nodes": details,
			"duration_ms": float64(elapsed.Microseconds()) / 1000,
		},
	})
	return nil
}

// Score returns the score prepared in PreScore.
func (pl *NetworkAware) Score(_ context.Context, state fwk.CycleState, _ *v1.Pod, nodeInfo fwk.NodeInfo) (int64, *fwk.Status) {
	node := nodeInfo.Node()
	if node == nil {
		return 0, fwk.NewStatus(fwk.Error, "node information is unavailable")
	}
	data, err := state.Read(preScoreKey)
	if err != nil {
		return netcost.NeutralScore, nil
	}
	s, ok := data.(*preScoreState)
	if !ok {
		return 0, fwk.NewStatus(fwk.Error, "invalid NetworkAware state")
	}
	if v, ok := s.Scores[node.Name]; ok {
		return v, nil
	}
	return netcost.NeutralScore, nil
}

// ScoreExtensions: normalisation already happens in PreScore.
func (pl *NetworkAware) ScoreExtensions() fwk.ScoreExtensions { return nil }
