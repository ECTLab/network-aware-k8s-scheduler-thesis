package netcost

import (
	"testing"

	"thesis.local/netaware/pkg/appgraph"
)

// stableSnap builds the RTT windows of the "stable" scenario
// (w1-w2 10 ms, w1-w3 30 ms, w2-w3 d23 ms), one constant sample per path.
func stableSnap(d23 float64) *Snapshot {
	now := 1000.0
	var w []PathWindow
	add := func(a, b string, v float64) {
		w = append(w, PathWindow{Src: a, Dst: b, Samples: []float64{v}, LastTS: now, Last: v},
			PathWindow{Src: b, Dst: a, Samples: []float64{v}, LastTS: now, Last: v})
	}
	add("w1", "w2", 10)
	add("w1", "w3", 30)
	add("w2", "w3", d23)
	return NewSnapshot(now, w)
}

var dv = Validity{FreshSeconds: 10, MinSamples: 1}

var depsB = []appgraph.Dependency{{Service: "c", MaxNetworkCostMs: 100}}

func TestDiktyoPathCostIsP90(t *testing.T) {
	var s []float64
	for i := 1; i <= 10; i++ {
		s = append(s, float64(i))
	}
	snap := NewSnapshot(1000, []PathWindow{{Src: "a", Dst: "b", Samples: s, LastTS: 1000}})
	if c, ok := DiktyoPathCost(snap, dv, "a", "b"); !ok || c != 9 {
		t.Fatalf("p90 of 1..10 = %d (ok=%v), want 9", c, ok)
	}
	if c, ok := DiktyoPathCost(snap, dv, "a", "a"); !ok || c != 0 {
		t.Fatalf("same host cost = %d, want 0", c)
	}
}

func TestDiktyoEvaluateChain(t *testing.T) {
	sched := []ScheduledPod{{"c", "w2"}, {"c", "w3"}, {"a", "w1"}}
	want := map[string]DiktyoNode{
		"w1": {Node: "w1", Cost: 40, Satisfied: 2},
		"w2": {Node: "w2", Cost: 20, Satisfied: 2},
		"w3": {Node: "w3", Cost: 20, Satisfied: 2},
	}
	costs := map[string]int64{}
	for n, w := range want {
		got := DiktyoEvaluate(stableSnap(20), dv, n, depsB, sched)
		if got != w {
			t.Fatalf("%s: got %+v, want %+v", n, got, w)
		}
		costs[n] = got.Cost
	}
	sc := DiktyoScores(costs)
	if sc["w1"] != 0 || sc["w2"] != 100 || sc["w3"] != 100 {
		t.Fatalf("scores %v, want w1=0, w2=w3=100", sc)
	}
}

func TestDiktyoRequirementCounting(t *testing.T) {
	sched := []ScheduledPod{{"c", "w2"}, {"c", "w3"}}
	// w2-w3 degraded to 170 ms > maxNetworkCost: one satisfied (same host),
	// one violated -> still feasible (violated > satisfied is required).
	got := DiktyoEvaluate(stableSnap(170), dv, "w2", depsB, sched)
	if got.Satisfied != 1 || got.Violated != 1 || !got.Feasible() || got.Cost != 170 {
		t.Fatalf("got %+v", got)
	}
	// both replicas remote and above the threshold -> infeasible
	far := DiktyoEvaluate(stableSnap(20), dv, "w1", []appgraph.Dependency{{Service: "c", MaxNetworkCostMs: 5}}, sched)
	if far.Satisfied != 0 || far.Violated != 2 || far.Feasible() {
		t.Fatalf("got %+v", far)
	}
}

func TestDiktyoMissingEvidence(t *testing.T) {
	snap := NewSnapshot(1000, nil)
	got := DiktyoEvaluate(snap, dv, "w1", depsB, []ScheduledPod{{"c", "w2"}})
	if got.Cost != DiktyoMaxCost || got.Satisfied != 0 || got.Violated != 0 {
		t.Fatalf("got %+v, want MaxCost and no requirement counted", got)
	}
}

func TestDiktyoScoresEdgeCases(t *testing.T) {
	if s := DiktyoScores(map[string]int64{"a": 0, "b": 0}); s["a"] != 0 || s["b"] != 0 {
		t.Fatalf("all-zero costs must stay 0, got %v", s)
	}
	if s := DiktyoScores(map[string]int64{"a": 7, "b": 7}); s["a"] != 100 || s["b"] != 100 {
		t.Fatalf("equal costs must give 100, got %v", s)
	}
	// 100*(25-10)/(40-10) = 50 -> 50; 100*(39-10)/30 = 96.67 -> trunc 96 -> 4
	if s := DiktyoScores(map[string]int64{"a": 10, "b": 25, "c": 39, "d": 40}); s["a"] != 100 || s["b"] != 50 || s["c"] != 4 || s["d"] != 0 {
		t.Fatalf("got %v", s)
	}
}

func TestDependenciesFollowAppGroup(t *testing.T) {
	g, err := appgraph.Parse([]byte(`{"chains": [
	  {"name": "x", "slo95Ms": 200, "entry": "a", "edges": [
	    {"from": "a", "to": "b", "maxNetworkCostMs": 80}, {"from": "b", "to": "c", "maxNetworkCostMs": 100}]},
	  {"name": "y", "slo95Ms": 300, "entry": "b", "edges": [
	    {"from": "b", "to": "c", "maxNetworkCostMs": 60}, {"from": "b", "to": "d"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	d := g.Dependencies("b")
	if len(d) != 2 || d[0] != (appgraph.Dependency{Service: "c", MaxNetworkCostMs: 60}) || d[1].Service != "d" {
		t.Fatalf("dependencies of b = %+v, want c (tightest 60) and d", d)
	}
	if len(g.Dependencies("c")) != 0 {
		t.Fatal("leaf has no dependencies")
	}
}
