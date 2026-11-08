package netcost

import (
	"math"
	"sort"

	"thesis.local/netaware/pkg/appgraph"
)

// IngressPeer is the pseudo-service name of the virtual ingress edge.
const IngressPeer = "__ingress__"

// Placement maps node name -> k_j(q): number of ready replicas of one
// microservice on that node. H(q) is the set of keys with count > 0.
type Placement map[string]int

// Shares returns pi_j(q) (Eq. replica-share).
func (p Placement) Shares() map[string]float64 {
	total := 0
	for _, k := range p {
		if k > 0 {
			total += k
		}
	}
	out := make(map[string]float64, len(p))
	if total == 0 {
		return out
	}
	for n, k := range p {
		if k > 0 {
			out[n] = float64(k) / float64(total)
		}
	}
	return out
}

// Hosts returns H(q) sorted.
func (p Placement) Hosts() []string {
	out := make([]string, 0, len(p))
	for n, k := range p {
		if k > 0 {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Direction of an edge relative to the Pod being placed.
type Direction int

const (
	// Outgoing: e = (p -> q); paths n_i -> n_j are used.
	Outgoing Direction = iota
	// Incoming: e = (q -> p); paths n_j -> n_i are used.
	Incoming
)

// Params groups the estimator and the evidence thresholds.
type Params struct {
	Estimator Estimator
	// Alpha is the percentile level (0.95 in the thesis).
	Alpha    float64
	Validity Validity
}

// EdgeDelay computes D_e(p, n) for a Pod placed on candidate node n whose
// peer microservice has the given ready-replica placement. It returns
// ok=false when any required path lacks valid evidence.
func EdgeDelay(prm Params, snap *Snapshot, candidate string, hosts Placement, dir Direction) (float64, bool) {
	shares := hosts.Shares()
	if len(shares) == 0 {
		return 0, false
	}
	nodes := make([]string, 0, len(shares))
	for n := range shares {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)

	var comps []Component
	weighted := 0.0
	for _, nj := range nodes {
		src, dst := candidate, nj
		if dir == Incoming {
			src, dst = nj, candidate
		}
		if !snap.Valid(src, dst, prm.Validity) {
			return 0, false
		}
		w := snap.path(src, dst)
		pi := shares[nj]
		switch prm.Estimator {
		case EstimatorMean, EstimatorMarchese, EstimatorDiktyo:
			if w != nil {
				weighted += pi * w.Mean
			}
		case EstimatorLast:
			if w != nil {
				weighted += pi * w.Last
			}
		default: // P95 mixture
			samples := []float64{0}
			if w != nil {
				samples = w.Samples
			}
			comps = append(comps, Component{Weight: pi, Samples: samples})
		}
	}
	if prm.Estimator == EstimatorMean || prm.Estimator == EstimatorLast || prm.Estimator == EstimatorMarchese ||
		prm.Estimator == EstimatorDiktyo {
		return weighted, true
	}
	q := MixtureQuantile(comps, prm.Alpha)
	if math.IsNaN(q) {
		return 0, false
	}
	return q, true
}

// EdgeTerm is one evaluable edge of E_c,eval(p).
type EdgeTerm struct {
	Key   string    // "from->to"
	Peer  string    // the microservice at the other end
	Dir   Direction // relative to p
	M     float64   // m_e, calls per request
	Hosts Placement // ready replicas of Peer
	// Rate is r_e in req/s when the telemetry is valid, else 0 (used only
	// by the Marchese-Tomarchio baseline cost).
	Rate float64
}

// ChainTerm is one evaluable chain c in C_eval(p).
type ChainTerm struct {
	Name   string
	SLO    float64 // S_95,c in ms
	Lambda float64 // lambda_c in req/s (0 = unknown)
	Edges  []EdgeTerm
}

// PodModel holds everything needed to evaluate N_c(p,n) and J(p,n) for
// one Pod on any node.
type PodModel struct {
	Service string
	Chains  []ChainTerm
}

// Rates is the request-rate telemetry: lambda_c per chain and r_e per edge.
type Rates struct {
	Chains map[string]float64 `json:"chains"`
	Edges  map[string]float64 `json:"edges"`
}

// MinRate is the smallest rate (req/s) considered valid telemetry.
const MinRate = 0.05

// Evaluable reports whether at least one chain can be evaluated.
func (m *PodModel) Evaluable() bool { return m != nil && len(m.Chains) > 0 }

// BuildPodModel builds C_eval(p) and E_c,eval(p) for a Pod of `service`.
//
// placements maps microservice -> ready replica placement; the Pod being
// evaluated must already be excluded from its own service's placement by
// the caller when that matters. m_e = r_e / lambda_c is used when both
// rates are valid and the edge belongs to a single chain; otherwise the
// documented callsPerRequest is used (Eq. calls-per-request).
func BuildPodModel(g *appgraph.Graph, service string, placements map[string]Placement, rates *Rates) *PodModel {
	m := &PodModel{Service: service}
	if g == nil {
		return m
	}
	edgeChains := map[string]int{}
	for _, c := range g.Chains {
		for _, e := range c.Edges {
			edgeChains[e.Key()]++
		}
	}
	for _, c := range g.ChainsOf(service) {
		ct := ChainTerm{Name: c.Name, SLO: c.SLO95Ms}
		lambda := 0.0
		if rates != nil && rates.Chains != nil {
			lambda = rates.Chains[c.Name]
		}
		if lambda >= MinRate {
			ct.Lambda = lambda
		}
		for _, e := range c.IncidentEdges(service) {
			peer, dir := e.To, Outgoing
			if e.To == service {
				peer, dir = e.From, Incoming
			}
			hosts := placements[peer]
			if len(hosts.Shares()) == 0 {
				continue // peer has no ready replica: edge not evaluable
			}
			mE, rate := e.CallsPerRequest, 0.0
			if rates != nil && rates.Edges != nil {
				if r, ok := rates.Edges[e.Key()]; ok && r >= MinRate {
					rate = r
					if ct.Lambda > 0 && edgeChains[e.Key()] == 1 {
						mE = r / ct.Lambda
					}
				}
			}
			ct.Edges = append(ct.Edges, EdgeTerm{Key: e.Key(), Peer: peer, Dir: dir, M: mE, Hosts: hosts, Rate: rate})
		}
		if c.Entry == service && g.IngressNode != "" {
			ct.Edges = append(ct.Edges, EdgeTerm{
				Key: appgraph.EdgeKey(IngressPeer, service), Peer: IngressPeer,
				Dir: Incoming, M: 1, Hosts: Placement{g.IngressNode: 1},
			})
		}
		if len(ct.Edges) > 0 {
			m.Chains = append(m.Chains, ct)
		}
	}
	return m
}

// ChainCost computes N_c(p, n) in ms for one chain (Eq. chain-network-cost).
func ChainCost(prm Params, snap *Snapshot, ct ChainTerm, node string) (float64, bool) {
	total := 0.0
	for _, e := range ct.Edges {
		d, ok := EdgeDelay(prm, snap, node, e.Hosts, e.Dir)
		if !ok {
			return 0, false
		}
		total += e.M * d
	}
	return total, true
}

// NodeCost is the evaluated cost of one Pod on one node.
type NodeCost struct {
	Node string
	// Complete is true when the node has complete evidence (n in F_v(p)).
	Complete bool
	// N maps chain -> N_c(p,n) in ms.
	N map[string]float64
	// J is the SLO-normalised, rate-weighted cost (Eq. dependency-aware-general-cost).
	J float64
}

// Evaluate computes N_c(p,n) for all evaluable chains and J(p,n).
func (m *PodModel) Evaluate(prm Params, snap *Snapshot, node string) NodeCost {
	nc := NodeCost{Node: node, N: map[string]float64{}}
	if !m.Evaluable() {
		return nc
	}
	useRates := true
	for _, ct := range m.Chains {
		if ct.Lambda <= 0 {
			useRates = false
		}
	}
	num, den := 0.0, 0.0
	for _, ct := range m.Chains {
		n, ok := ChainCost(prm, snap, ct, node)
		if !ok {
			return NodeCost{Node: node, N: map[string]float64{}}
		}
		nc.N[ct.Name] = n
		w := 1.0
		if useRates {
			w = ct.Lambda
		}
		num += w * n / ct.SLO
		den += w
	}
	nc.Complete = true
	nc.J = num / den
	return nc
}

// NeutralScore is returned when the network gives no preference.
const NeutralScore int64 = 50

// Scores maps costs to integer scores in [0,100] (Eq. proposed-network-score).
//
// costs must contain only nodes with complete evidence (F_v). Nodes of
// `nodes` without a cost receive the minimum valid score. If no node is
// valid or J_max == J_min, every node receives NeutralScore.
func Scores(nodes []string, costs map[string]float64, jRef float64) map[string]int64 {
	out := make(map[string]int64, len(nodes))
	if len(costs) == 0 {
		for _, n := range nodes {
			out[n] = NeutralScore
		}
		return out
	}
	jMin, jMax := math.Inf(1), math.Inf(-1)
	for _, j := range costs {
		jMin = math.Min(jMin, j)
		jMax = math.Max(jMax, j)
	}
	if jMax-jMin <= 1e-12 {
		for _, n := range nodes {
			out[n] = NeutralScore
		}
		return out
	}
	scale := math.Max(jMax-jMin, jRef)
	minValid := int64(100)
	for n, j := range costs {
		s := int64(math.Round(100 * (1 - (j-jMin)/scale)))
		if s < 0 {
			s = 0
		}
		if s > 100 {
			s = 100
		}
		out[n] = s
		if s < minValid {
			minValid = s
		}
	}
	for _, n := range nodes {
		if _, ok := costs[n]; !ok {
			out[n] = minValid
		}
	}
	return out
}
