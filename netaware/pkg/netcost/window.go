// Package netcost implements the network cost model of Chapter 3.
//
// It is shared by the scheduler plugin (Algorithm 1) and the redeployment
// controller (Algorithm 2), so both decision layers compute the cost of a
// Pod on a node in exactly the same way:
//
//	D_e(p,n)  edge delay (P95 of the replica-weighted mixture, or a baseline estimator)
//	N_c(p,n)  = sum_e m_e * D_e(p,n)                       [ms]
//	J_c(p,n)  = N_c(p,n) / S_95,c
//	J(p,n)    = sum_c lambda_c J_c / sum_c lambda_c
//	S_net     = min-max score with scale floor J_ref
//
// Everything in this package is pure (no I/O) and therefore unit-testable.
package netcost

import (
	"math"
	"sort"
)

// Estimator selects how the delay of one edge is estimated. Only the
// estimator differs between the proposed method and the baselines
// (Chapter 3, "baseline methods").
type Estimator string

const (
	// EstimatorP95 is the proposed method: P95 of the mixture distribution.
	EstimatorP95 Estimator = "p95"
	// EstimatorMean is the window-mean baseline.
	EstimatorMean Estimator = "mean"
	// EstimatorLast is the last-value baseline.
	EstimatorLast Estimator = "last"
	// EstimatorMarchese is the communication cost of the Marchese-Tomarchio
	// baseline (mean latency weighted by (r_e+1)/S_c and summed over the
	// replicas of the peers, see MarcheseCost). Where a single edge delay is
	// needed (e.g. the predicted chain cost logged for RQ4) it behaves as
	// the window mean.
	EstimatorMarchese Estimator = "marchese"
	// EstimatorDiktyo is the network cost of the Diktyo baseline (p90 of
	// each node pair, summed over the scheduled Pods of the dependencies,
	// see DiktyoEvaluate). Where a single edge delay is needed (logs) it
	// behaves as the window mean.
	EstimatorDiktyo Estimator = "diktyo"
)

// Valid reports whether the estimator name is known.
func (e Estimator) Valid() bool {
	return e == EstimatorP95 || e == EstimatorMean || e == EstimatorLast || e == EstimatorMarchese ||
		e == EstimatorDiktyo
}

// PathWindow is W_ij(t): the valid RTT samples of one directed path in the
// window [t-T_W, t], plus the summary values needed by the baselines.
type PathWindow struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
	// Samples are the valid RTT samples in ms, sorted ascending.
	Samples []float64 `json:"samples"`
	// LastTS is t^last_ij in Unix seconds (0 if no valid sample).
	LastTS float64 `json:"last_ts"`
	// Last is L_ij(t), the most recent valid sample (ms).
	Last float64 `json:"last_rtt"`
	// Mean is the arithmetic mean of Samples (ms).
	Mean float64 `json:"mean"`
}

// Snapshot is one consistent view of all path windows at time Now.
// Both terms of the predicted gain (Eq. predicted-gain) must be computed
// from the same snapshot.
type Snapshot struct {
	Now   float64                // Unix seconds
	Paths map[string]*PathWindow // key: PathKey(src, dst)
}

// PathKey is the canonical key of a directed path.
func PathKey(src, dst string) string { return src + "->" + dst }

// NewSnapshot indexes path windows and normalises them (sorting, mean).
func NewSnapshot(now float64, windows []PathWindow) *Snapshot {
	s := &Snapshot{Now: now, Paths: make(map[string]*PathWindow, len(windows))}
	for i := range windows {
		w := windows[i]
		if !sort.Float64sAreSorted(w.Samples) {
			w.Samples = append([]float64(nil), w.Samples...)
			sort.Float64s(w.Samples)
		}
		if w.Mean == 0 && len(w.Samples) > 0 {
			sum := 0.0
			for _, x := range w.Samples {
				sum += x
			}
			w.Mean = sum / float64(len(w.Samples))
		}
		s.Paths[PathKey(w.Src, w.Dst)] = &w
	}
	return s
}

// Validity holds the evidence thresholds of Eq. freshness-condition.
type Validity struct {
	// FreshSeconds is T_fresh.
	FreshSeconds float64
	// MinSamples is N_min.
	MinSamples int
}

// path returns the window for (src,dst). For src == dst it returns the
// intra-node window if one is measured, otherwise nil (zero latency).
func (s *Snapshot) path(src, dst string) *PathWindow {
	if s == nil {
		return nil
	}
	return s.Paths[PathKey(src, dst)]
}

// Valid evaluates Valid_ij(t). An unmeasured intra-node path is valid and
// has zero delay (Chapter 3: "otherwise the delay is assumed to be zero").
func (s *Snapshot) Valid(src, dst string, v Validity) bool {
	w := s.path(src, dst)
	if src == dst && w == nil {
		return true
	}
	if w == nil || w.LastTS <= 0 {
		return false
	}
	if s.Now-w.LastTS > v.FreshSeconds {
		return false
	}
	return len(w.Samples) >= v.MinSamples
}

// Quantile returns inf{x : F(x) >= alpha} of a sorted sample.
func Quantile(sorted []float64, alpha float64) float64 {
	n := len(sorted)
	if n == 0 {
		return math.NaN()
	}
	k := int(math.Ceil(alpha*float64(n) - 1e-9))
	if k < 1 {
		k = 1
	}
	if k > n {
		k = n
	}
	return sorted[k-1]
}

// Component is one path of a mixture distribution with weight pi_j.
type Component struct {
	Weight  float64
	Samples []float64 // sorted ascending
}

// MixtureQuantile returns inf{x >= 0 : sum_j w_j F_j(x) >= alpha}
// (Eqs. outgoing-mixture-p95 / incoming-mixture-p95). Weights are
// normalised internally. Components without samples are ignored.
//
// Complexity: O(Omega log Omega) where Omega is the total sample count.
func MixtureQuantile(components []Component, alpha float64) float64 {
	type point struct {
		x float64
		w float64
	}
	total := 0.0
	count := 0
	for _, c := range components {
		if c.Weight > 0 && len(c.Samples) > 0 {
			total += c.Weight
			count += len(c.Samples)
		}
	}
	if total <= 0 || count == 0 {
		return math.NaN()
	}
	points := make([]point, 0, count)
	for _, c := range components {
		if c.Weight <= 0 || len(c.Samples) == 0 {
			continue
		}
		w := c.Weight / total / float64(len(c.Samples))
		for _, x := range c.Samples {
			points = append(points, point{x: x, w: w})
		}
	}
	sort.Slice(points, func(i, j int) bool { return points[i].x < points[j].x })
	cum := 0.0
	for i := 0; i < len(points); i++ {
		cum += points[i].w
		// Accumulate ties so that F is evaluated at x, not inside a tie.
		for i+1 < len(points) && points[i+1].x == points[i].x {
			i++
			cum += points[i].w
		}
		if cum >= alpha-1e-12 {
			return points[i].x
		}
	}
	return points[len(points)-1].x
}
