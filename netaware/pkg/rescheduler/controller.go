package rescheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/klog/v2"

	"thesis.local/netaware/pkg/appgraph"
	"thesis.local/netaware/pkg/cluster"
	"thesis.local/netaware/pkg/netcost"
	"thesis.local/netaware/pkg/telemetry"
)

// Controller runs Algorithm 2 periodically.
type Controller struct {
	cfg   *Config
	kube  *Kube
	tel   *telemetry.Client
	state *State
	prm   netcost.Params
}

// NewController creates the controller.
func NewController(cfg *Config, kube *Kube) *Controller {
	return &Controller{
		cfg:  cfg,
		kube: kube,
		tel:  telemetry.New(cfg.CollectorURL, 5*time.Second),
		prm:  cfg.Params(),
	}
}

func nowSec() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// emit writes one structured event to stdout (one JSON line, prefixed by
// "EVENT ") and to the collector, so that every decision can be analysed.
func (c *Controller) emit(ctx context.Context, typ string, data map[string]any) {
	e := telemetry.Event{TS: nowSec(), Source: "rescheduler", Type: typ, Data: data}
	if data == nil {
		e.Data = map[string]any{}
	}
	e.Data["mode"] = c.cfg.Mode
	raw, _ := json.Marshal(e)
	fmt.Fprintln(os.Stdout, "EVENT "+string(raw))
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := c.tel.PostEvents(cctx, []telemetry.Event{e}); err != nil {
		klog.V(2).InfoS("cannot post event", "err", err)
	}
}

func (c *Controller) save(ctx context.Context) {
	if err := c.kube.SaveState(ctx, c.state); err != nil {
		klog.ErrorS(err, "cannot persist controller state")
	}
}

// Run blocks until ctx is cancelled.
func (c *Controller) Run(ctx context.Context) error {
	st, err := c.kube.LoadState(ctx)
	if err != nil {
		klog.ErrorS(err, "cannot load state; starting fresh")
		st = NewState()
	}
	c.state = st
	c.recover(ctx)

	ticker := time.NewTicker(c.cfg.ReviewPeriod)
	defer ticker.Stop()
	for {
		c.tick(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// ---------------------------------------------------------------------------
// One review t_k

type observation struct {
	graph      *appgraph.Graph
	pods       []*v1.Pod
	podsByNode map[string][]*v1.Pod
	nodes      []*v1.Node
	snap       *netcost.Snapshot
	rates      *netcost.Rates
	placements map[string]netcost.Placement
}

func (c *Controller) observe(ctx context.Context) (*observation, error) {
	g, err := c.kube.Graph(ctx)
	if err != nil {
		return nil, fmt.Errorf("app graph: %w", err)
	}
	pods, err := c.kube.Pods(ctx)
	if err != nil {
		return nil, err
	}
	byNode, err := c.kube.PodsByNode(ctx)
	if err != nil {
		return nil, err
	}
	nodes, err := c.kube.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	snap, err := c.tel.Windows(ctx, c.cfg.WindowSeconds)
	if err != nil {
		return nil, fmt.Errorf("latency windows: %w", err)
	}
	rates, err := c.tel.Rates(ctx, c.cfg.RateWindowSeconds)
	if err != nil {
		klog.V(2).InfoS("rates unavailable", "err", err)
		rates = nil
	}
	return &observation{graph: g, pods: pods, podsByNode: byNode, nodes: nodes, snap: snap, rates: rates,
		placements: cluster.Placements(pods, g.ServiceLabel, nil)}, nil
}

// candidates returns P_c with A(p, t_k) for one chain.
func (c *Controller) candidates(o *observation, ch *appgraph.Chain) []PodCandidate {
	inChain := map[string]bool{}
	for _, s := range ch.Services() {
		inChain[s] = true
	}
	var out []PodCandidate
	for _, p := range o.pods {
		svc := cluster.ServiceOf(p, o.graph.ServiceLabel)
		if !inChain[svc] || !cluster.IsReady(p) || cluster.OwnerReplicaSet(p) == "" {
			continue
		}
		var targets []string
		for _, n := range o.nodes {
			if n.Name != p.Spec.NodeName && Fits(p, n, o.podsByNode[n.Name]) {
				targets = append(targets, n.Name)
			}
		}
		replicas := 0
		for _, k := range o.placements[svc] {
			replicas += k
		}
		out = append(out, PodCandidate{
			Name: p.Name, Service: svc, Node: p.Spec.NodeName,
			Model:    netcost.BuildPodModel(o.graph, svc, o.placements, o.rates),
			Targets:  targets,
			Replicas: replicas,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (c *Controller) tick(ctx context.Context) {
	now := nowSec()
	c.state.Prune(now)
	if op, err := c.kube.ReadOperation(ctx); err == nil && op != nil {
		klog.InfoS("operation still active; recovering before review", "op", op.ID)
		c.recover(ctx)
	}
	c.runPostChecks(ctx)

	o, err := c.observe(ctx)
	if err != nil {
		klog.ErrorS(err, "review skipped")
		c.emit(ctx, "review_skipped", map[string]any{"error": err.Error()})
		return
	}

	views := make([]ChainView, 0, len(o.graph.Chains))
	viewMap := map[string]ChainView{}
	var chainLogs []map[string]any
	for i := range o.graph.Chains {
		ch := &o.graph.Chains[i]
		since := c.state.Epoch[ch.Name]
		v := ChainView{Name: ch.Name, SLO: ch.SLO95Ms, Locked: c.state.Locked(ch.Name, now)}
		var stats *telemetry.ChainStats
		if s, err := c.tel.Chain(ctx, ch.Name, c.cfg.ResponseWindowSeconds, since); err == nil {
			stats = s
			v.R95, v.Count = s.P95Ms, s.Count
			v.Valid = s.Count >= c.cfg.MinResponseSamples
		}
		v.Pods = c.candidates(o, ch)
		views = append(views, v)
		viewMap[v.Name] = v

		predicted, predOK := netcost.ChainTotal(c.prm, o.snap, o.graph, ch, o.placements, o.rates)
		entry := map[string]any{
			"chain": ch.Name, "slo_ms": ch.SLO95Ms, "r95_ms": v.R95, "count": v.Count,
			"valid": v.Valid, "locked": v.Locked, "excess_ms": v.Excess(), "epoch": since,
			"predicted_network_ms": predicted, "predicted_ok": predOK,
			"kappa": c.state.Kappa[ch.Name], "placement": placementOf(o, ch),
		}
		if stats != nil {
			entry["p50_ms"], entry["rate_rps"], entry["error_rate"] = stats.P50Ms, stats.RateRPS, stats.ErrorRate
		}
		chainLogs = append(chainLogs, entry)
	}
	c.emit(ctx, "review", map[string]any{"chains": chainLogs, "estimator": string(c.prm.Estimator)})

	if c.cfg.Mode == ModeObserve {
		c.save(ctx)
		return
	}
	violating := SortViolating(views)
	inV := map[string]bool{}
	for _, v := range violating {
		inV[v.Name] = true
	}
	for _, v := range views {
		if !inV[v.Name] {
			c.state.ResetKappa(v.Name)
		}
	}
	switch c.cfg.Mode {
	case ModeProposed:
		c.proposedStep(ctx, o, violating, viewMap)
	case ModeMarchese:
		c.marcheseStep(ctx, o, SortByExcess(views))
	case ModeKinitos:
		c.kinitosStep(ctx, o)
	}
	c.save(ctx)
}

func placementOf(o *observation, ch *appgraph.Chain) map[string]map[string]int {
	out := map[string]map[string]int{}
	for _, s := range ch.Services() {
		out[s] = o.placements[s]
	}
	return out
}

// proposedStep is the decision part of Algorithm 2.
func (c *Controller) proposedStep(ctx context.Context, o *observation, violating []ChainView, views map[string]ChainView) {
	th := Thresholds{DeltaMs: c.cfg.DeltaMs, Rho: c.cfg.Rho, Beta: c.cfg.Beta}
	now := nowSec()
	banned := func(svc, node string) bool { return c.state.Banned(svc, node, now) }
	for _, cv := range violating {
		choice, stats := SelectMove(c.prm, o.snap, cv, views, th, banned)
		if choice == nil {
			c.state.ResetKappa(cv.Name)
			c.emit(ctx, "non_network_violation", map[string]any{
				"chain": cv.Name, "r95_ms": cv.R95, "slo_ms": cv.SLO, "excess_ms": cv.Excess(), "stats": stats})
			continue
		}
		kappa := c.state.UpdateKappa(cv.Name, choice.Key())
		c.emit(ctx, "candidate", map[string]any{"choice": choice, "kappa": kappa, "K": c.cfg.K, "stats": stats})
		if kappa < c.cfg.K {
			return // wait for confirmation
		}
		if c.cfg.DryRun {
			c.emit(ctx, "dry_run_move", map[string]any{"choice": choice})
			c.state.ResetKappa(cv.Name)
			return
		}
		readyAt, err := c.makeBeforeBreak(ctx, choice, cv.R95)
		c.state.ResetKappa(cv.Name)
		if err != nil {
			klog.ErrorS(err, "move failed", "pod", choice.Pod, "target", choice.To)
			c.state.Ban(choice.Service, choice.To, nowSec()+c.cfg.BanSeconds)
			return
		}
		c.state.Moves++
		until := readyAt + c.cfg.CooldownSeconds
		c.state.LockedUntil[cv.Name] = until
		c.state.Epoch[cv.Name] = readyAt
		c.state.PostChecks = append(c.state.PostChecks, PostCheck{
			OpID: fmt.Sprintf("mv-%d", int64(readyAt)), Chain: cv.Name, Service: choice.Service,
			Node: choice.To, DueAt: until, RBeforeMs: cv.R95, PredictedGain: choice.GainMs,
		})
		return
	}
}

// marcheseStep: delete the Pod with the largest positive improvement.
func (c *Controller) marcheseStep(ctx context.Context, o *observation, violating []ChainView) {
	for _, cv := range violating {
		choice := SelectMarchese(c.prm, o.snap, cv)
		if choice == nil {
			c.emit(ctx, "no_positive_improvement", map[string]any{"chain": cv.Name, "excess_ms": cv.Excess()})
			continue
		}
		if c.cfg.DryRun {
			c.emit(ctx, "dry_run_evict", map[string]any{"choice": choice})
			return
		}
		if err := c.evict(ctx, choice); err != nil {
			klog.ErrorS(err, "eviction failed", "pod", choice.Pod)
		} else {
			c.state.Moves++
		}
		return
	}
}

// ---------------------------------------------------------------------------
// Execution

func (c *Controller) findPod(o []*v1.Pod, name string) *v1.Pod {
	for _, p := range o {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// makeBeforeBreak executes steps 1-5 of the move without capacity
// reduction. It returns the time the new replica became Ready.
func (c *Controller) makeBeforeBreak(ctx context.Context, ch *Choice, rBefore float64) (float64, error) {
	pod, err := c.kube.GetPod(ctx, ch.Pod)
	if err != nil || pod == nil {
		return 0, fmt.Errorf("pod %s not found: %v", ch.Pod, err)
	}
	dep, rs, err := c.kube.Owner(ctx, pod)
	if err != nil {
		return 0, err
	}
	orig := int32(1)
	if dep.Spec.Replicas != nil {
		orig = *dep.Spec.Replicas
	}
	if dep.Status.ReadyReplicas != orig || dep.Status.UpdatedReplicas != orig {
		return 0, fmt.Errorf("deployment %s is not stable (ready=%d updated=%d want=%d)",
			dep.Name, dep.Status.ReadyReplicas, dep.Status.UpdatedReplicas, orig)
	}
	existing, err := c.kube.DeploymentPods(ctx, dep)
	if err != nil {
		return 0, err
	}
	pre := map[string]bool{}
	for _, p := range existing {
		pre[p.Name] = true
	}

	start := nowSec()
	op := &cluster.Operation{
		ID: fmt.Sprintf("mv-%d", int64(start)), Chain: ch.Chain, Service: ch.Service,
		Namespace: c.cfg.Namespace, Deployment: dep.Name, ReplicaSet: rs.Name,
		OldPod: pod.Name, OldNode: pod.Spec.NodeName, TargetNode: ch.To,
		OriginalReplicas: orig, StartedAt: start, ExpiresAt: start + c.cfg.ReadyTimeoutSeconds,
		PredictedGainMs: ch.GainMs, RBeforeMs: rBefore, Phase: "scale-up",
	}
	// Step 1: record the operation (read by the scheduler Filter) before scaling.
	if err := c.kube.WriteOperation(ctx, op); err != nil {
		return 0, fmt.Errorf("cannot record operation: %w", err)
	}
	c.emit(ctx, "move_start", map[string]any{"op": op, "choice": ch})

	// Step 2: one extra replica, pinned to the target by the plugin.
	if err := c.kube.Scale(ctx, dep.Name, orig+1); err != nil {
		_ = c.kube.ClearOperation(ctx)
		c.emit(ctx, "move_failed", map[string]any{"op": op, "reason": "scale-up: " + err.Error()})
		return 0, err
	}
	tScaleUp := nowSec()
	newPod, err := c.waitNewReady(ctx, dep, rs.Name, pre, ch.To, op.ExpiresAt)
	tReadySeen := nowSec()
	if err != nil {
		// Step 3: roll back; the unready replica is removed first.
		_ = c.kube.Scale(ctx, dep.Name, orig)
		_ = c.kube.ClearOperation(ctx)
		c.emit(ctx, "move_failed", map[string]any{"op": op, "reason": err.Error(),
			"elapsed_s": nowSec() - start})
		return 0, err
	}
	readyAt := float64(cluster.ReadySince(newPod).UnixNano()) / 1e9
	if readyAt <= 0 {
		readyAt = tReadySeen
	}
	// the Ready condition has a 1 s resolution: it cannot precede the scale-up
	readyAt = math.Min(math.Max(readyAt, tScaleUp), tReadySeen)

	// Step 4: lowest deletion cost on the old Pod, then scale down.
	op.Phase, op.NewPod = "scale-down", newPod.Name
	_ = c.kube.WriteOperation(ctx, op)
	if err := c.kube.SetDeletionCost(ctx, pod.Name, -1000); err != nil {
		klog.ErrorS(err, "cannot set pod-deletion-cost; ReplicaSet may remove another replica")
	}
	if err := c.kube.Scale(ctx, dep.Name, orig); err != nil {
		_ = c.kube.ClearOperation(ctx)
		c.emit(ctx, "move_failed", map[string]any{"op": op, "reason": "scale-down: " + err.Error()})
		return 0, err
	}
	tScaleDown := nowSec()
	removed := c.waitGone(ctx, pod.Name, 90*time.Second)
	tGone := nowSec()
	_ = c.kube.ClearOperation(ctx)

	// Step 5: record the outcome (phase times are Unix seconds, used to draw
	// the anatomy of a move in Chapter 4).
	c.emit(ctx, "move_done", map[string]any{
		"op": op, "new_pod": newPod.Name, "new_node": newPod.Spec.NodeName,
		"ready_s": readyAt - start, "total_s": tGone - start, "old_pod_removed": removed,
		"n_before_ms": ch.NCurMs, "n_after_ms": ch.NNewMs,
		"t_start": start, "t_scale_up": tScaleUp, "t_new_ready": readyAt, "t_new_ready_seen": tReadySeen,
		"t_scale_down": tScaleDown, "t_old_gone": tGone,
	})
	return readyAt, nil
}

func (c *Controller) waitNewReady(ctx context.Context, dep *appsv1.Deployment, rs string,
	pre map[string]bool, target string, deadline float64) (*v1.Pod, error) {
	for nowSec() < deadline {
		pods, err := c.kube.DeploymentPods(ctx, dep)
		if err == nil {
			for _, p := range pods {
				if pre[p.Name] || cluster.OwnerReplicaSet(p) != rs || p.DeletionTimestamp != nil {
					continue
				}
				if p.Spec.NodeName != "" && p.Spec.NodeName != target {
					return nil, fmt.Errorf("new replica %s was placed on %s instead of %s (is the Deployment using a NetworkAware profile?)",
						p.Name, p.Spec.NodeName, target)
				}
				if cluster.IsReady(p) {
					return p, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil, fmt.Errorf("new replica not ready on %s within T_ready^max", target)
}

func (c *Controller) waitGone(ctx context.Context, pod string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		p, err := c.kube.GetPod(ctx, pod)
		if err == nil && (p == nil || p.DeletionTimestamp != nil) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
	return false
}

// evict deletes the Pod (Marchese baseline) and waits for the replacement.
func (c *Controller) evict(ctx context.Context, ch *Choice) error {
	pod, err := c.kube.GetPod(ctx, ch.Pod)
	if err != nil || pod == nil {
		return fmt.Errorf("pod %s not found: %v", ch.Pod, err)
	}
	dep, _, err := c.kube.Owner(ctx, pod)
	if err != nil {
		return err
	}
	want := int32(1)
	if dep.Spec.Replicas != nil {
		want = *dep.Spec.Replicas
	}
	start := nowSec()
	c.emit(ctx, "evict_start", map[string]any{"choice": ch})
	if err := c.kube.DeletePod(ctx, pod.Name); err != nil {
		return err
	}
	tDeleted := nowSec()
	deadline := start + c.cfg.ReadyTimeoutSeconds
	for nowSec() < deadline {
		pods, err := c.kube.DeploymentPods(ctx, dep)
		if err == nil {
			ready := 0
			var replacement *v1.Pod
			for _, p := range pods {
				if p.Name == pod.Name {
					continue
				}
				if cluster.IsReady(p) {
					ready++
					if p.CreationTimestamp.Unix() >= int64(start)-1 {
						replacement = p
					}
				}
			}
			if ready >= int(want) && replacement != nil {
				seen := nowSec()
				readyAt := float64(cluster.ReadySince(replacement).UnixNano()) / 1e9
				readyAt = math.Min(math.Max(readyAt, tDeleted), seen)
				c.emit(ctx, "evict_done", map[string]any{"choice": ch, "new_pod": replacement.Name,
					"new_node": replacement.Spec.NodeName, "ready_s": readyAt - start,
					"t_start": start, "t_deleted": tDeleted, "t_new_ready": readyAt, "t_new_ready_seen": seen})
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	c.emit(ctx, "evict_timeout", map[string]any{"choice": ch})
	return fmt.Errorf("replacement of %s not ready in time", pod.Name)
}

// runPostChecks evaluates Eq. post-check at the end of each lock.
func (c *Controller) runPostChecks(ctx context.Context) {
	now := nowSec()
	var keep []PostCheck
	for _, pc := range c.state.PostChecks {
		if now < pc.DueAt {
			keep = append(keep, pc)
			continue
		}
		st, err := c.tel.Chain(ctx, pc.Chain, c.cfg.ResponseWindowSeconds, c.state.Epoch[pc.Chain])
		if err != nil || st.Count < c.cfg.MinResponseSamples {
			pc.Attempts++
			if pc.Attempts < 4 {
				keep = append(keep, pc)
			} else {
				c.emit(ctx, "post_check", map[string]any{"check": pc, "result": "inconclusive"})
			}
			continue
		}
		improvement := pc.RBeforeMs - st.P95Ms
		success := improvement >= c.cfg.Eta*pc.PredictedGain
		if !success {
			c.state.Ban(pc.Service, pc.Node, now+c.cfg.BanSeconds)
		}
		c.emit(ctx, "post_check", map[string]any{
			"check": pc, "r_after_ms": st.P95Ms, "improvement_ms": improvement,
			"required_ms": c.cfg.Eta * pc.PredictedGain, "success": success,
		})
	}
	c.state.PostChecks = keep
}

// recover finishes or rolls back an operation left by a previous run.
func (c *Controller) recover(ctx context.Context) {
	op, err := c.kube.ReadOperation(ctx)
	if err != nil || op == nil {
		return
	}
	klog.InfoS("recovering unfinished operation", "op", op.ID, "phase", op.Phase)
	finish := func(ok bool, reason string) {
		_ = c.kube.Scale(ctx, op.Deployment, op.OriginalReplicas)
		_ = c.kube.ClearOperation(ctx)
		if !ok {
			c.state.Ban(op.Service, op.TargetNode, nowSec()+c.cfg.BanSeconds)
		}
		c.emit(ctx, "move_recovered", map[string]any{"op": op, "completed": ok, "reason": reason})
		c.save(ctx)
	}
	pods, err := c.kube.Pods(ctx)
	if err != nil {
		return
	}
	var newReady *v1.Pod
	for _, p := range pods {
		if cluster.OwnerReplicaSet(p) == op.ReplicaSet && float64(p.CreationTimestamp.Unix()) >= op.StartedAt-1 &&
			p.Spec.NodeName == op.TargetNode && cluster.IsReady(p) {
			newReady = p
		}
	}
	if newReady == nil {
		finish(false, "new replica not ready; rolled back")
		return
	}
	if old := c.findPod(pods, op.OldPod); old != nil && old.DeletionTimestamp == nil {
		if err := c.kube.SetDeletionCost(ctx, old.Name, -1000); err != nil {
			klog.ErrorS(err, "cannot set deletion cost during recovery")
		}
	}
	finish(true, "new replica ready; scaled down")
}
