package netcost

import (
	"math"
	"sort"

	"thesis.local/netaware/pkg/appgraph"
)

// PairDelay estimates the delay of edge (from -> to) when both ends may
// have several replicas: the mixture runs over all host pairs (i, j) with
// weight pi_i(from) * pi_j(to).
func PairDelay(prm Params, snap *Snapshot, from, to Placement) (float64, bool) {
	fs, ts := from.Shares(), to.Shares()
	if len(fs) == 0 || len(ts) == 0 {
		return 0, false
	}
	fn, tn := from.Hosts(), to.Hosts()
	var comps []Component
	weighted := 0.0
	for _, i := range fn {
		for _, j := range tn {
			if !snap.Valid(i, j, prm.Validity) {
				return 0, false
			}
			w := snap.path(i, j)
			pi := fs[i] * ts[j]
			switch prm.Estimator {
			case EstimatorMean:
				if w != nil {
					weighted += pi * w.Mean
				}
			case EstimatorLast:
				if w != nil {
					weighted += pi * w.Last
				}
			default:
				samples := []float64{0}
				if w != nil {
					samples = w.Samples
				}
				comps = append(comps, Component{Weight: pi, Samples: samples})
			}
		}
	}
	if prm.Estimator == EstimatorMean || prm.Estimator == EstimatorLast {
		return weighted, true
	}
	q := MixtureQuantile(comps, prm.Alpha)
	return q, !math.IsNaN(q)
}

// ChainTotal is the predicted network part of the chain's response time
// under the current placement: sum over all edges of m_e * D_e. It is
// logged by the controller to compare the model with the measured R_95,c
// (research question 4). ok=false if any edge lacks evidence.
func ChainTotal(prm Params, snap *Snapshot, g *appgraph.Graph, c *appgraph.Chain, placements map[string]Placement, rates *Rates) (float64, bool) {
	edgeChains := map[string]int{}
	for _, ch := range g.Chains {
		for _, e := range ch.Edges {
			edgeChains[e.Key()]++
		}
	}
	lambda := 0.0
	if rates != nil && rates.Chains != nil {
		lambda = rates.Chains[c.Name]
	}
	edges := append([]appgraph.Edge(nil), c.Edges...)
	sort.Slice(edges, func(i, j int) bool { return edges[i].Key() < edges[j].Key() })
	total := 0.0
	for _, e := range edges {
		d, ok := PairDelay(prm, snap, placements[e.From], placements[e.To])
		if !ok {
			return 0, false
		}
		m := e.CallsPerRequest
		if lambda >= MinRate && edgeChains[e.Key()] == 1 && rates.Edges != nil {
			if r, ok := rates.Edges[e.Key()]; ok && r >= MinRate {
				m = r / lambda
			}
		}
		total += m * d
	}
	if g.IngressNode != "" && c.Entry != "" {
		d, ok := PairDelay(prm, snap, Placement{g.IngressNode: 1}, placements[c.Entry])
		if !ok {
			return 0, false
		}
		total += d
	}
	return total, true
}
