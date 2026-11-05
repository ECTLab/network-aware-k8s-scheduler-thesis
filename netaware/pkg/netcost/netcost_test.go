package netcost

import (
	"math"
	"testing"

	"thesis.local/netaware/pkg/appgraph"
)

func repeat(x float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = x
	}
	return out
}

func symmetric(now float64, src, dst string, samples []float64) []PathWindow {
	return []PathWindow{
		{Src: src, Dst: dst, Samples: samples, LastTS: now, Last: samples[len(samples)-1]},
		{Src: dst, Dst: src, Samples: samples, LastTS: now, Last: samples[len(samples)-1]},
	}
}

// exampleSnapshot reproduces Table "example-latency" of Chapter 3.
func exampleSnapshot(now float64, n13 float64) *Snapshot {
	var w []PathWindow
	for _, n := range []string{"n1", "n2", "n3"} {
		w = append(w, PathWindow{Src: n, Dst: n, Samples: []float64{0.5}, LastTS: now, Last: 0.5})
	}
	w = append(w, symmetric(now, "n1", "n2", []float64{20})...)
	w = append(w, symmetric(now, "n1", "n3", []float64{n13})...)
	w = append(w, symmetric(now, "n2", "n3", []float64{40})...)
	return NewSnapshot(now, w)
}

func exampleGraph(t *testing.T) *appgraph.Graph {
	t.Helper()
	g, err := appgraph.Parse([]byte(`{
	  "chains": [{"name": "abc", "slo95Ms": 200, "entry": "a",
	    "edges": [{"from": "a", "to": "b", "callsPerRequest": 1},
	              {"from": "b", "to": "c", "callsPerRequest": 2}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

var exampleParams = Params{Estimator: EstimatorP95, Alpha: 0.95, Validity: Validity{FreshSeconds: 10, MinSamples: 1}}

func TestQuantileDefinition(t *testing.T) {
	s := make([]float64, 100)
	for i := range s {
		s[i] = float64(i + 1)
	}
	if got := Quantile(s, 0.95); got != 95 {
		t.Fatalf("Quantile = %v, want 95", got)
	}
	if got := Quantile([]float64{7}, 0.95); got != 7 {
		t.Fatalf("Quantile single = %v", got)
	}
}

// The mixture P95 must follow the slow path's tail, not the mean of P95s
// (Chapter 3, "why the mixture percentile").
func TestMixtureQuantileFollowsTail(t *testing.T) {
	far := make([]float64, 100)
	for i := range far {
		far[i] = float64(i + 1)
	}
	near := repeat(0.5, 100)
	got := MixtureQuantile([]Component{{Weight: 0.5, Samples: near}, {Weight: 0.5, Samples: far}}, 0.95)
	if got != 90 {
		t.Fatalf("mixture P95 = %v, want 90 (P90 of the far path)", got)
	}
	meanOfP95 := (Quantile(near, 0.95) + Quantile(far, 0.95)) / 2
	if meanOfP95 >= got {
		t.Fatalf("mean of percentiles (%v) should underestimate the tail (%v)", meanOfP95, got)
	}
	// One host: mixture equals the path percentile.
	if q := MixtureQuantile([]Component{{Weight: 1, Samples: far}}, 0.95); q != Quantile(far, 0.95) {
		t.Fatalf("single component = %v", q)
	}
}

func TestNumericalExampleInitialPlacement(t *testing.T) {
	g := exampleGraph(t)
	snap := exampleSnapshot(1000, 60)
	placements := map[string]Placement{"a": {"n1": 1}, "c": {"n3": 1}}
	m := BuildPodModel(g, "b", placements, nil)
	if !m.Evaluable() {
		t.Fatal("model not evaluable")
	}
	want := map[string]float64{"n1": 120.5, "n2": 100, "n3": 61}
	costs := map[string]float64{}
	for node, w := range want {
		nc := m.Evaluate(exampleParams, snap, node)
		if !nc.Complete {
			t.Fatalf("%s incomplete", node)
		}
		if math.Abs(nc.N["abc"]-w) > 1e-9 {
			t.Fatalf("N(B,%s) = %v, want %v", node, nc.N["abc"], w)
		}
		if math.Abs(nc.J-w/200) > 1e-12 {
			t.Fatalf("J(B,%s) = %v", node, nc.J)
		}
		costs[node] = nc.J
	}
	scores := Scores([]string{"n1", "n2", "n3"}, costs, 0.05)
	if scores["n3"] != 100 || scores["n2"] != 34 || scores["n1"] != 0 {
		t.Fatalf("scores = %v, want n3=100 n2=34 n1=0", scores)
	}
}

func TestBaselineEstimators(t *testing.T) {
	now := 50.0
	samples := []float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 50} // mean 5.9, P95 50, last 50 after sort
	snap := NewSnapshot(now, []PathWindow{{Src: "x", Dst: "y", Samples: samples, LastTS: now, Last: 1}})
	hosts := Placement{"y": 1}
	v := Validity{FreshSeconds: 5, MinSamples: 5}
	for est, want := range map[Estimator]float64{EstimatorP95: 50, EstimatorMean: 5.9, EstimatorLast: 1} {
		d, ok := EdgeDelay(Params{Estimator: est, Alpha: 0.95, Validity: v}, snap, "x", hosts, Outgoing)
		if !ok || math.Abs(d-want) > 1e-9 {
			t.Fatalf("%s: got %v ok=%v want %v", est, d, ok, want)
		}
	}
}

func TestEvidenceFreshnessAndCount(t *testing.T) {
	now := 100.0
	snap := NewSnapshot(now, []PathWindow{
		{Src: "x", Dst: "y", Samples: repeat(2, 300), LastTS: now - 1, Last: 2},
		{Src: "x", Dst: "z", Samples: repeat(2, 300), LastTS: now - 30, Last: 2}, // stale
		{Src: "x", Dst: "w", Samples: repeat(2, 10), LastTS: now, Last: 2},       // too few
	})
	v := Validity{FreshSeconds: 10, MinSamples: 200}
	if !snap.Valid("x", "y", v) || snap.Valid("x", "z", v) || snap.Valid("x", "w", v) {
		t.Fatal("unexpected validity")
	}
	if !snap.Valid("x", "x", v) {
		t.Fatal("unmeasured intra-node path must be valid with zero delay")
	}
	prm := Params{Estimator: EstimatorP95, Alpha: 0.95, Validity: v}
	if _, ok := EdgeDelay(prm, snap, "x", Placement{"y": 1, "z": 1}, Outgoing); ok {
		t.Fatal("edge with one stale host path must be incomplete")
	}
	if d, ok := EdgeDelay(prm, snap, "x", Placement{"x": 1}, Outgoing); !ok || d != 0 {
		t.Fatalf("co-located edge: d=%v ok=%v", d, ok)
	}
}

func TestScoresFloorAndFallbacks(t *testing.T) {
	// A 1%-of-budget difference must give ~20 points, not 100.
	s := Scores([]string{"a", "b"}, map[string]float64{"a": 0.10, "b": 0.11}, 0.05)
	if s["a"] != 100 || s["b"] != 80 {
		t.Fatalf("floor scores = %v", s)
	}
	// Nodes without evidence get the minimum valid score.
	s = Scores([]string{"a", "b", "c"}, map[string]float64{"a": 0.1, "b": 0.5}, 0.05)
	if s["c"] != s["b"] || s["b"] != 0 {
		t.Fatalf("incomplete-node score = %v", s)
	}
	// No evidence or equal costs: neutral.
	for _, costs := range []map[string]float64{{}, {"a": 0.2, "b": 0.2}} {
		s = Scores([]string{"a", "b"}, costs, 0.05)
		if s["a"] != NeutralScore || s["b"] != NeutralScore {
			t.Fatalf("neutral = %v", s)
		}
	}
}

func TestRatesDeriveCallsPerRequest(t *testing.T) {
	g := exampleGraph(t)
	rates := &Rates{Chains: map[string]float64{"abc": 10}, Edges: map[string]float64{"b->c": 30}}
	m := BuildPodModel(g, "b", map[string]Placement{"a": {"n1": 1}, "c": {"n3": 1}}, rates)
	for _, e := range m.Chains[0].Edges {
		if e.Key == "b->c" && math.Abs(e.M-3) > 1e-12 {
			t.Fatalf("m_bc = %v, want 3 (30/10)", e.M)
		}
		if e.Key == "a->b" && e.M != 1 {
			t.Fatalf("m_ab = %v, want documented 1", e.M)
		}
	}
}

func TestUnreadyPeerExcluded(t *testing.T) {
	g := exampleGraph(t)
	m := BuildPodModel(g, "b", map[string]Placement{"a": {"n1": 1}}, nil)
	if len(m.Chains) != 1 || len(m.Chains[0].Edges) != 1 || m.Chains[0].Edges[0].Peer != "a" {
		t.Fatalf("only a->b should be evaluable: %+v", m.Chains)
	}
	if BuildPodModel(g, "b", map[string]Placement{}, nil).Evaluable() {
		t.Fatal("no ready peers: model must not be evaluable")
	}
}

// TestMarcheseCost checks the baseline cost (ICSOC 2024, Algorithm 1):
// sum over the neighbouring replicas of mean latency * (rps + 1) / S_c with
// the pairwise rate rps = r_e / (K_own * K_peer); no replica-share mixture.
func TestMarcheseCost(t *testing.T) {
	g := exampleGraph(t)
	snap := exampleSnapshot(1000, 60)
	v := Validity{FreshSeconds: 10, MinSamples: 1}
	pl := map[string]Placement{"a": {"n1": 1}, "c": {"n1": 1, "n2": 1}}
	rates := &Rates{Chains: map[string]float64{"abc": 20},
		Edges: map[string]float64{appgraph.EdgeKey("a", "b"): 20, appgraph.EdgeKey("b", "c"): 40}}
	m := BuildPodModel(g, "b", pl, rates)
	// one B replica: rps(B,A) = 20/(1*1) = 20, rps(B,C_j) = 40/(1*2) = 20
	want := map[string]float64{
		"n1": (21*0.5 + 21*0.5 + 21*20) / 200.0,
		"n2": (21*20 + 21*20 + 21*0.5) / 200.0,
		"n3": (21*60 + 21*60 + 21*40) / 200.0,
	}
	for n, w := range want {
		got, ok := m.MarcheseCost(snap, v, n, 1)
		if !ok || math.Abs(got-w) > 1e-9 {
			t.Fatalf("MarcheseCost(%s) = %v,%v want %v", n, got, ok, w)
		}
	}
	// two B replicas halve the pairwise rates: rps = 10
	if got, _ := m.MarcheseCost(snap, v, "n1", 2); math.Abs(got-(11*0.5+11*0.5+11*20)/200.0) > 1e-9 {
		t.Fatalf("two own replicas: cost = %v", got)
	}
	// without rate telemetry the weight is 1/S_c (the "+1" term)
	m0 := BuildPodModel(g, "b", pl, nil)
	if got, _ := m0.MarcheseCost(snap, v, "n1", 1); math.Abs(got-(0.5+0.5+20)/200.0) > 1e-9 {
		t.Fatalf("no-rate cost = %v", got)
	}
	// each replica counts: two C replicas on n2 double that term
	m2 := BuildPodModel(g, "b", map[string]Placement{"a": {"n1": 1}, "c": {"n1": 1, "n2": 2}}, nil)
	if got, _ := m2.MarcheseCost(snap, v, "n1", 1); math.Abs(got-(0.5+0.5+2*20)/200.0) > 1e-9 {
		t.Fatalf("replica counting: cost = %v", got)
	}
	// stale evidence makes the node incomplete
	stale := exampleSnapshot(1000, 60)
	stale.Now = 2000
	if _, ok := m.MarcheseCost(stale, v, "n3", 1); ok {
		t.Fatal("stale evidence must not be complete")
	}
}
