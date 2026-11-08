package rescheduler

import (
	"context"
	"sort"

	"k8s.io/klog/v2"

	"thesis.local/netaware/pkg/appgraph"
	"thesis.local/netaware/pkg/cluster"
	"thesis.local/netaware/pkg/netcost"
)

// KinitosCheck is the outcome of the NetworkOverhead descheduler Filter of
// Kinitos [kostadinov2025kinitos, Algorithm 1] for one running Pod.
type KinitosCheck struct {
	Pod       string   `json:"pod"`
	Service   string   `json:"service"`
	Node      string   `json:"node"`
	Satisfied int64    `json:"satisfied"`
	Violated  int64    `json:"violated"`
	Feasible  []string `json:"feasible,omitempty"` // nodes where a replacement would pass the scheduler Filter
	Evict     bool     `json:"evict"`
}

// KinitosFilter implements Algorithm 1 of Kinitos for a Pod with the given
// dependency list running on `node`: the satisfied and violated
// maxNetworkCost requirements are counted with the shared Diktyo functions
// (GetNodesCostMap); if violated > satisfied, the Pod is evicted only when
// a feasible node exists (existFeasibleNodeToSchedule), i.e. another node
// with room for the Pod on which violated <= satisfied. `targets` are the
// other nodes on which the Pod fits (resources, selectors, anti-affinity).
// The SLO of the chain plays no role in this rule.
func KinitosFilter(snap *netcost.Snapshot, v netcost.Validity, pod, service, node string,
	deps []appgraph.Dependency, scheduled []netcost.ScheduledPod, targets []string) KinitosCheck {
	cur := netcost.DiktyoEvaluate(snap, v, node, deps, scheduled)
	out := KinitosCheck{Pod: pod, Service: service, Node: node, Satisfied: cur.Satisfied, Violated: cur.Violated}
	if cur.Violated <= cur.Satisfied {
		return out
	}
	ts := append([]string(nil), targets...)
	sort.Strings(ts)
	for _, n := range ts {
		if n == node {
			continue
		}
		if netcost.DiktyoEvaluate(snap, v, n, deps, scheduled).Feasible() {
			out.Feasible = append(out.Feasible, n)
		}
	}
	out.Evict = len(out.Feasible) > 0
	return out
}

// kinitosChecks runs the descheduler Filter on every running Pod of the
// application (Pods owned by a ReplicaSet, as evicted by the descheduler).
func (c *Controller) kinitosChecks(o *observation) []KinitosCheck {
	var out []KinitosCheck
	pods := append(o.pods[:0:0], o.pods...)
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
	for _, p := range pods {
		svc := cluster.ServiceOf(p, o.graph.ServiceLabel)
		if !o.graph.HasService(svc) || !cluster.IsReady(p) || cluster.OwnerReplicaSet(p) == "" {
			continue
		}
		deps := o.graph.Dependencies(svc)
		if len(deps) == 0 {
			continue
		}
		var targets []string
		for _, n := range o.nodes {
			if n.Name != p.Spec.NodeName && Fits(p, n, o.podsByNode[n.Name]) {
				targets = append(targets, n.Name)
			}
		}
		scheduled := cluster.ScheduledPods(o.pods, o.graph.ServiceLabel, map[string]bool{string(p.UID): true})
		out = append(out, KinitosFilter(o.snap, c.prm.Validity, p.Name, svc, p.Spec.NodeName, deps, scheduled, targets))
	}
	return out
}

// kinitosStep is one run of the Kinitos descheduler: every Pod whose
// Filter returns true is evicted (delete first; the replacement is placed
// by the netaware-diktyo profile, i.e. the Kinitos scheduler). After each
// eviction the cluster is observed again, so that the next Pod is judged
// on the new placement, as the descheduler does through its listers.
func (c *Controller) kinitosStep(ctx context.Context, o *observation) {
	for evicted := 0; evicted < len(o.pods); evicted++ {
		checks := c.kinitosChecks(o)
		var next *KinitosCheck
		for i := range checks {
			if checks[i].Evict {
				next = &checks[i]
				break
			}
		}
		if evicted == 0 || next != nil {
			c.emit(ctx, "kinitos_review", map[string]any{"checks": checks})
		}
		if next == nil {
			return
		}
		// the replacement is placed by the scheduler (no pin): To stays empty
		choice := &Choice{Pod: next.Pod, Service: next.Service, From: next.Node}
		if c.cfg.DryRun {
			c.emit(ctx, "dry_run_evict", map[string]any{"choice": choice, "check": next})
			return
		}
		if err := c.evict(ctx, choice); err != nil {
			klog.ErrorS(err, "eviction failed", "pod", next.Pod)
			return
		}
		c.state.Moves++
		no, err := c.observe(ctx)
		if err != nil {
			klog.ErrorS(err, "cannot observe after eviction")
			return
		}
		o = no
	}
}
