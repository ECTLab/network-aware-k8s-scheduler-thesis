package netcost

import (
	"math"
	"sort"

	"thesis.local/netaware/pkg/appgraph"
)

// Re-implementation of the network cost of Diktyo [santos2023diktyo] as
// merged upstream (kubernetes-sigs/scheduler-plugins, pkg/networkaware/
// networkoverhead: checkMaxNetworkCostRequirements, getAccumulatedCost and
// NormalizeScore). Kinitos [kostadinov2025kinitos] reuses the same
// functions in its descheduler (GetNodesCostMap, Algorithms 1-2).
//
// Mapping to this testbed:
//   - every worker node is its own zone of a single region (as in the
//     Diktyo testbed, Fig. 15), so the zone-to-zone cost of the
//     NetworkTopology CR is the cost of the node pair;
//   - the NetworkTopology costs come from the netperf component, which
//     stores the 90th-percentile latency in integer milliseconds per node
//     pair; here the same quantity is computed from the RTT window W_ij
//     used by all other methods (same T_W and validity rule);
//   - a missing or invalid measurement costs MaxCost (100) in the score
//     and is neither satisfied nor violated in the requirement check,
//     exactly as upstream.

// DiktyoPercentile is the latency percentile stored by Diktyo's netperf
// component and used as network cost ("netperf.p90.latency.milliseconds").
const DiktyoPercentile = 0.90

// DiktyoMaxCost is the cost used upstream when no cost is known (MaxCost).
const DiktyoMaxCost int64 = 100

// ScheduledPod is one entry of Diktyo's scheduled list: a Pod of the
// application that already has a node (Spec.NodeName set).
type ScheduledPod struct {
	Service string
	Node    string
}

// DiktyoNode is the result of PreFilter for one node: the accumulated
// cost (used as score before normalisation) and the number of satisfied
// and violated maxNetworkCost requirements.
type DiktyoNode struct {
	Node      string `json:"node"`
	Cost      int64  `json:"cost"`
	Satisfied int64  `json:"satisfied"`
	Violated  int64  `json:"violated"`
}

// Feasible is the Filter condition of Diktyo's NodeNetworkCostFit / the
// NetworkOverhead plugin: a node is rejected when violated > satisfied.
func (d DiktyoNode) Feasible() bool { return d.Violated <= d.Satisfied }

// DiktyoPathCost returns the NetworkTopology cost of the pair (src, dst):
// the rounded 90th percentile of the valid RTT samples (ms). ok=false when
// the path has no valid evidence.
func DiktyoPathCost(snap *Snapshot, v Validity, src, dst string) (int64, bool) {
	if src == dst {
		return 0, true
	}
	if !snap.Valid(src, dst, v) {
		return 0, false
	}
	w := snap.path(src, dst)
	if w == nil || len(w.Samples) == 0 {
		return 0, false
	}
	return int64(math.Round(Quantile(w.Samples, DiktyoPercentile))), true
}

// DiktyoEvaluate computes satisfied, violated and the accumulated cost of
// placing a Pod with the given dependency list on `node`, given the
// scheduled Pods of the application (the Pod itself excluded).
func DiktyoEvaluate(snap *Snapshot, v Validity, node string, deps []appgraph.Dependency, scheduled []ScheduledPod) DiktyoNode {
	out := DiktyoNode{Node: node}
	for _, sp := range scheduled {
		if sp.Node == "" {
			continue
		}
		for _, d := range deps {
			if sp.Service != d.Service {
				continue
			}
			if sp.Node == node { // same hostname: satisfied, cost 0 (SameHostname)
				out.Satisfied++
				continue
			}
			cost, ok := DiktyoPathCost(snap, v, node, sp.Node)
			if !ok {
				out.Cost += DiktyoMaxCost
				continue
			}
			out.Cost += cost
			if d.MaxNetworkCostMs <= 0 || float64(cost) <= d.MaxNetworkCostMs {
				out.Satisfied++
			} else {
				out.Violated++
			}
		}
	}
	return out
}

// DiktyoHasScheduledDependency reports whether any scheduled Pod belongs
// to the dependency list (otherwise Diktyo scores all nodes equally).
func DiktyoHasScheduledDependency(deps []appgraph.Dependency, scheduled []ScheduledPod) bool {
	for _, sp := range scheduled {
		if sp.Node == "" {
			continue
		}
		for _, d := range deps {
			if sp.Service == d.Service {
				return true
			}
		}
	}
	return false
}

// DiktyoScores reproduces NetworkOverhead.NormalizeScore on the costs of
// the feasible nodes: score = 100 - trunc(100 (c - c_min)/(c_max - c_min));
// if c_min = c_max = 0 the (zero) scores are left unchanged, and if
// c_min = c_max > 0 every node receives 100.
func DiktyoScores(costs map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(costs))
	if len(costs) == 0 {
		return out
	}
	nodes := make([]string, 0, len(costs))
	for n := range costs {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)
	minC, maxC := costs[nodes[0]], costs[nodes[0]]
	for _, n := range nodes {
		minC = min(minC, costs[n])
		maxC = max(maxC, costs[n])
	}
	for _, n := range nodes {
		c := costs[n]
		switch {
		case minC == 0 && maxC == 0:
			out[n] = c
		case maxC != minC:
			norm := 100 * float64(c-minC) / float64(maxC-minC)
			out[n] = 100 - int64(norm)
		default:
			out[n] = 100 - (c - minC)
		}
	}
	return out
}
