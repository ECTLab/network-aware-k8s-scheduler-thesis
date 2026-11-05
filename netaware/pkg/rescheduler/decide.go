package rescheduler

import (
	"math"
	"sort"

	"thesis.local/netaware/pkg/netcost"
)

// PodCandidate is one eligible Pod p of a chain with its cost model and
// the alternative destinations A(p, t_k) (current node excluded, resource
// fit for one extra replica already checked).
type PodCandidate struct {
	Name    string
	Service string
	Node    string
	Model   *netcost.PodModel
	Targets []string
	// Replicas is the number of ready replicas of the Pod's Deployment
	// (microservice); used by the baseline's minReplicas rule.
	Replicas int
}

// ChainView is the observed state of one chain in review k.
type ChainView struct {
	Name   string
	SLO    float64 // S_95,c (ms)
	R95    float64 // R_95,c(t_k) (ms)
	Count  int
	Valid  bool // at least N^R_min post-epoch samples
	Locked bool
	Pods   []PodCandidate
}

// Excess is E_c(t_k) = R_95,c - S_95,c (Eq. violation-excess).
func (c ChainView) Excess() float64 { return c.R95 - c.SLO }

// Violating reports whether the chain enters the review set C_v.
func (c ChainView) Violating() bool { return c.Valid && !c.Locked && c.Excess() > 0 }

// Thresholds are delta, rho and beta of conditions (a)-(c).
type Thresholds struct {
	DeltaMs float64
	Rho     float64
	Beta    float64
}

// Choice is a candidate move (p, n).
type Choice struct {
	Chain   string  `json:"chain"`
	Pod     string  `json:"pod"`
	Service string  `json:"service"`
	From    string  `json:"from"`
	To      string  `json:"to"`
	GainMs  float64 `json:"gainMs"` // Delta N_c (Eq. predicted-gain)
	NCurMs  float64 `json:"nCurMs"`
	NNewMs  float64 `json:"nNewMs"`
	Excess  float64 `json:"excessMs"`
	DeltaJ  float64 `json:"deltaJ,omitempty"` // Marchese baseline only
}

// Key identifies the pair (p, n) for the persistence counter.
func (c *Choice) Key() string {
	if c == nil {
		return ""
	}
	return c.Pod + "@" + c.To
}

// SelectStats explains why no pair qualified (logged for the evaluation,
// e.g. to show non-network violations).
type SelectStats struct {
	Pairs          int     `json:"pairs"`
	Banned         int     `json:"banned"`
	NoEvidence     int     `json:"noEvidence"`
	BelowThreshold int     `json:"belowThreshold"`
	OtherChains    int     `json:"otherChains"`
	MaxGainMs      float64 `json:"maxGainMs"`
	RequiredGainMs float64 `json:"requiredGainMs"`
}

func findChain(m *netcost.PodModel, name string) (netcost.ChainTerm, bool) {
	if m == nil {
		return netcost.ChainTerm{}, false
	}
	for _, ct := range m.Chains {
		if ct.Name == name {
			return ct, true
		}
	}
	return netcost.ChainTerm{}, false
}

// SelectMove evaluates every pair (p, n) of a violating chain c and
// returns the pair with the largest Delta N_c that satisfies conditions
// (a), (b) and (c) (Eqs. cond-floor, cond-share, cond-others), or nil.
// `views` provides R_95 and validity of the other chains for condition (c).
func SelectMove(prm netcost.Params, snap *netcost.Snapshot, c ChainView, views map[string]ChainView,
	th Thresholds, banned func(service, node string) bool) (*Choice, SelectStats) {

	excess := c.Excess()
	required := math.Max(th.DeltaMs, th.Rho*excess)
	st := SelectStats{RequiredGainMs: required, MaxGainMs: math.Inf(-1)}
	var best *Choice

	pods := append([]PodCandidate(nil), c.Pods...)
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })

	for _, p := range pods {
		ct, ok := findChain(p.Model, c.Name)
		if !ok {
			continue // E_c,eval(p) is empty
		}
		nCur, ok := netcost.ChainCost(prm, snap, ct, p.Node)
		if !ok {
			st.NoEvidence++
			continue
		}
		curOther := map[string]float64{}
		otherOK := true
		for _, o := range p.Model.Chains {
			if o.Name == c.Name {
				continue
			}
			v, ok := netcost.ChainCost(prm, snap, o, p.Node)
			if !ok {
				otherOK = false
				break
			}
			curOther[o.Name] = v
		}
		if !otherOK {
			st.NoEvidence++
			continue
		}
		targets := append([]string(nil), p.Targets...)
		sort.Strings(targets)
		for _, n := range targets {
			st.Pairs++
			if banned != nil && banned(p.Service, n) {
				st.Banned++
				continue
			}
			nNew, ok := netcost.ChainCost(prm, snap, ct, n)
			if !ok {
				st.NoEvidence++
				continue
			}
			gain := nCur - nNew
			st.MaxGainMs = math.Max(st.MaxGainMs, gain)
			if gain < required { // conditions (a) and (b)
				st.BelowThreshold++
				continue
			}
			if !otherChainsSafe(prm, snap, p, n, c.Name, curOther, views, th.Beta) { // condition (c)
				st.OtherChains++
				continue
			}
			if best == nil || gain > best.GainMs {
				best = &Choice{Chain: c.Name, Pod: p.Name, Service: p.Service, From: p.Node, To: n,
					GainMs: gain, NCurMs: nCur, NNewMs: nNew, Excess: excess}
			}
		}
	}
	if math.IsInf(st.MaxGainMs, -1) {
		st.MaxGainMs = 0
	}
	return best, st
}

// otherChainsSafe checks condition (c): for every other chain c' of p the
// cost increase must not exceed beta * max(0, S_95,c' - R_95,c'); if R_95,c'
// is not valid, the cost of c' must not increase at all.
func otherChainsSafe(prm netcost.Params, snap *netcost.Snapshot, p PodCandidate, n, chain string,
	curOther map[string]float64, views map[string]ChainView, beta float64) bool {
	for _, o := range p.Model.Chains {
		if o.Name == chain {
			continue
		}
		v, ok := netcost.ChainCost(prm, snap, o, n)
		if !ok {
			return false
		}
		allowed := 0.0
		if view, has := views[o.Name]; has && view.Valid {
			allowed = beta * math.Max(0, view.SLO-view.R95)
		}
		if v-curOther[o.Name] > allowed+1e-9 {
			return false
		}
	}
	return true
}

// MarcheseMinReplicas mirrors the descheduler's minReplicas setting used by
// the baseline ("at least one replica is maintained for each Deployment"):
// a Pod is evictable only if its Deployment has at least this many ready
// replicas, because eviction deletes the Pod before its replacement exists.
const MarcheseMinReplicas = 2

// SelectMarchese implements the descheduler of the Marchese-Tomarchio
// baseline [marchese2025networkslo] for one violating chain: for every
// evictable Pod of the chain, dscore = max_n score(p,n) - score(p,n_cur)
// with score = -MarcheseCost; the Pod with the largest positive dscore is
// selected. Any positive improvement is sufficient: there is no floor,
// share condition, confirmation, lock, post-check or ban. N_c (window
// mean) is reported only for the logs.
func SelectMarchese(prm netcost.Params, snap *netcost.Snapshot, c ChainView) *Choice {
	var best *Choice
	pods := append([]PodCandidate(nil), c.Pods...)
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
	for _, p := range pods {
		if p.Model == nil || !p.Model.Evaluable() || p.Replicas < MarcheseMinReplicas {
			continue
		}
		cur, ok := p.Model.MarcheseCost(snap, prm.Validity, p.Node, p.Replicas)
		if !ok {
			continue
		}
		curN := p.Model.Evaluate(prm, snap, p.Node)
		targets := append([]string(nil), p.Targets...)
		sort.Strings(targets)
		for _, n := range targets {
			nc, ok := p.Model.MarcheseCost(snap, prm.Validity, n, p.Replicas)
			if !ok {
				continue
			}
			imp := cur - nc
			if imp <= 1e-12 {
				continue
			}
			if best == nil || imp > best.DeltaJ {
				newN := p.Model.Evaluate(prm, snap, n)
				best = &Choice{Chain: c.Name, Pod: p.Name, Service: p.Service, From: p.Node, To: n,
					GainMs: curN.N[c.Name] - newN.N[c.Name], NCurMs: curN.N[c.Name], NNewMs: newN.N[c.Name],
					Excess: c.Excess(), DeltaJ: imp}
			}
		}
	}
	return best
}

// SortByExcess returns C_v ordered by the absolute excess E_c (baseline).
func SortByExcess(views []ChainView) []ChainView {
	out := SortViolating(views)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Excess() > out[j].Excess() })
	return out
}

// SortViolating returns C_v ordered by relative severity E_c / S_95,c.
func SortViolating(views []ChainView) []ChainView {
	var out []ChainView
	for _, v := range views {
		if v.Violating() {
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Excess()/out[i].SLO > out[j].Excess()/out[j].SLO
	})
	return out
}
