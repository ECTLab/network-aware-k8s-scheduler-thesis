package rescheduler

import (
	"math"
	"testing"

	"thesis.local/netaware/pkg/appgraph"
	"thesis.local/netaware/pkg/netcost"
)

func snapshot(n13 float64) *netcost.Snapshot {
	now := 1000.0
	var w []netcost.PathWindow
	add := func(a, b string, v float64) {
		w = append(w,
			netcost.PathWindow{Src: a, Dst: b, Samples: []float64{v}, LastTS: now, Last: v},
			netcost.PathWindow{Src: b, Dst: a, Samples: []float64{v}, LastTS: now, Last: v})
	}
	for _, n := range []string{"n1", "n2", "n3"} {
		w = append(w, netcost.PathWindow{Src: n, Dst: n, Samples: []float64{0.5}, LastTS: now, Last: 0.5})
	}
	add("n1", "n2", 20)
	add("n1", "n3", n13)
	add("n2", "n3", 40)
	return netcost.NewSnapshot(now, w)
}

var prm = netcost.Params{Estimator: netcost.EstimatorP95, Alpha: 0.95,
	Validity: netcost.Validity{FreshSeconds: 10, MinSamples: 1}}

func graph(t *testing.T, extra string) *appgraph.Graph {
	t.Helper()
	g, err := appgraph.Parse([]byte(`{"chains": [
	  {"name": "abc", "slo95Ms": 200, "entry": "a",
	   "edges": [{"from": "a", "to": "b", "callsPerRequest": 1},
	             {"from": "b", "to": "c", "callsPerRequest": 2}]}` + extra + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// candidateB returns B on n3 with A on n1 and C on n3 (Chapter 3 example).
func candidateB(g *appgraph.Graph, extraPlacements map[string]netcost.Placement) PodCandidate {
	pl := map[string]netcost.Placement{"a": {"n1": 1}, "c": {"n3": 1}}
	for k, v := range extraPlacements {
		pl[k] = v
	}
	return PodCandidate{Name: "b-0", Service: "b", Node: "n3",
		Model: netcost.BuildPodModel(g, "b", pl, nil), Targets: []string{"n1", "n2"}}
}

func TestNetworkCausedViolationMovesB(t *testing.T) {
	g := graph(t, "")
	view := ChainView{Name: "abc", SLO: 200, R95: 330, Valid: true, Pods: []PodCandidate{candidateB(g, nil)}}
	ch, st := SelectMove(prm, snapshot(150), view, nil, Thresholds{DeltaMs: 5, Rho: 0.3, Beta: 0.5}, nil)
	if ch == nil {
		t.Fatalf("expected a move, stats=%+v", st)
	}
	if ch.To != "n2" || math.Abs(ch.GainMs-51) > 1e-9 || math.Abs(ch.NCurMs-151) > 1e-9 {
		t.Fatalf("got %+v, want B -> n2 with gain 51 (151 -> 100)", ch)
	}
	if math.Abs(st.RequiredGainMs-39) > 1e-9 {
		t.Fatalf("required gain = %v, want max(5, 0.3*130) = 39", st.RequiredGainMs)
	}
}

// Second step of the Chapter 3 example: after B moved to n2 (C still on n3,
// n1-n3 degraded) the remaining violation is 330 - 51 - 200 = 79 ms. The next
// review moves C next to B: gain 2*40 - 2*0.5 = 79 >= max(5, 0.3*79) = 23.7.
func TestSecondMoveOfExampleMovesC(t *testing.T) {
	g := graph(t, "")
	b := PodCandidate{Name: "b-0", Service: "b", Node: "n2",
		Model:   netcost.BuildPodModel(g, "b", map[string]netcost.Placement{"a": {"n1": 1}, "c": {"n3": 1}}, nil),
		Targets: []string{"n1", "n3"}}
	c := PodCandidate{Name: "c-0", Service: "c", Node: "n3",
		Model:   netcost.BuildPodModel(g, "c", map[string]netcost.Placement{"b": {"n2": 1}}, nil),
		Targets: []string{"n1", "n2"}}
	view := ChainView{Name: "abc", SLO: 200, R95: 279, Valid: true, Pods: []PodCandidate{b, c}}
	ch, st := SelectMove(prm, snapshot(150), view, nil, Thresholds{DeltaMs: 5, Rho: 0.3, Beta: 0.5}, nil)
	if ch == nil || ch.Pod != "c-0" || ch.To != "n2" || math.Abs(ch.GainMs-79) > 1e-9 {
		t.Fatalf("got %+v (stats %+v), want C -> n2 with gain 79 (80 -> 1)", ch, st)
	}
	if math.Abs(st.RequiredGainMs-23.7) > 1e-9 {
		t.Fatalf("required gain = %v, want max(5, 0.3*79) = 23.7", st.RequiredGainMs)
	}
}

func TestShareConditionBlocksSmallGain(t *testing.T) {
	g := graph(t, "")
	view := ChainView{Name: "abc", SLO: 200, R95: 330, Valid: true, Pods: []PodCandidate{candidateB(g, nil)}}
	// rho = 0.5 requires 65 ms > 51 ms.
	if ch, st := SelectMove(prm, snapshot(150), view, nil, Thresholds{DeltaMs: 5, Rho: 0.5}, nil); ch != nil {
		t.Fatalf("unexpected move %+v (stats %+v)", ch, st)
	}
}

func TestNonNetworkViolationNoMove(t *testing.T) {
	g := graph(t, "")
	// Network unchanged: B on n3 already has the lowest network cost.
	view := ChainView{Name: "abc", SLO: 200, R95: 330, Valid: true, Pods: []PodCandidate{candidateB(g, nil)}}
	ch, st := SelectMove(prm, snapshot(60), view, nil, Thresholds{DeltaMs: 5, Rho: 0.3}, nil)
	if ch != nil {
		t.Fatalf("unexpected move %+v", ch)
	}
	if st.MaxGainMs >= 0 {
		t.Fatalf("every move should have negative gain, max = %v", st.MaxGainMs)
	}
}

func TestBannedPairSkipped(t *testing.T) {
	g := graph(t, "")
	view := ChainView{Name: "abc", SLO: 200, R95: 330, Valid: true, Pods: []PodCandidate{candidateB(g, nil)}}
	banned := func(svc, node string) bool { return svc == "b" && node == "n2" }
	if ch, _ := SelectMove(prm, snapshot(150), view, nil, Thresholds{DeltaMs: 5, Rho: 0.3}, banned); ch != nil {
		t.Fatalf("banned pair selected: %+v", ch)
	}
}

func TestOtherChainProtected(t *testing.T) {
	// B also serves chain "db": d (on n3) -> b. Moving B to n2 raises the
	// cost of "db" from 0.5 to 40 ms.
	g := graph(t, `,{"name": "db", "slo95Ms": 100, "entry": "d",
	   "edges": [{"from": "d", "to": "b", "callsPerRequest": 1}]}`)
	cand := candidateB(g, map[string]netcost.Placement{"d": {"n3": 1}})
	view := ChainView{Name: "abc", SLO: 200, R95: 330, Valid: true, Pods: []PodCandidate{cand}}
	th := Thresholds{DeltaMs: 5, Rho: 0.3, Beta: 0.5}

	// "db" has 20 ms slack: 0.5*20 = 10 ms < 39.5 ms increase -> blocked.
	tight := map[string]ChainView{"db": {Name: "db", SLO: 100, R95: 80, Valid: true}}
	if ch, st := SelectMove(prm, snapshot(150), view, tight, th, nil); ch != nil || st.OtherChains == 0 {
		t.Fatalf("move should be blocked by condition (c): %+v %+v", ch, st)
	}
	// "db" has 90 ms slack: 45 ms >= 39.5 ms -> allowed.
	loose := map[string]ChainView{"db": {Name: "db", SLO: 100, R95: 10, Valid: true}}
	if ch, _ := SelectMove(prm, snapshot(150), view, loose, th, nil); ch == nil || ch.To != "n2" {
		t.Fatalf("move should be allowed: %+v", ch)
	}
	// Invalid R95 for "db": no increase allowed.
	invalid := map[string]ChainView{"db": {Name: "db", SLO: 100, Valid: false}}
	if ch, _ := SelectMove(prm, snapshot(150), view, invalid, th, nil); ch != nil {
		t.Fatalf("move must be blocked when R95 of the other chain is invalid: %+v", ch)
	}
}

func TestPersistenceCounter(t *testing.T) {
	s := NewState()
	if k := s.UpdateKappa("c", "p@n2"); k != 1 {
		t.Fatalf("first selection kappa = %d", k)
	}
	if k := s.UpdateKappa("c", "p@n2"); k != 2 {
		t.Fatalf("same selection kappa = %d", k)
	}
	if k := s.UpdateKappa("c", "p@n1"); k != 1 {
		t.Fatalf("changed selection kappa = %d", k)
	}
	if k := s.UpdateKappa("c", ""); k != 0 {
		t.Fatalf("no selection kappa = %d", k)
	}
}

func TestSortViolatingByRelativeSeverity(t *testing.T) {
	views := []ChainView{
		{Name: "x", SLO: 100, R95: 150, Valid: true}, // 0.5
		{Name: "y", SLO: 400, R95: 500, Valid: true}, // 0.25
		{Name: "z", SLO: 100, R95: 300, Valid: true, Locked: true},
		{Name: "w", SLO: 100, R95: 300, Valid: false},
		{Name: "v", SLO: 100, R95: 90, Valid: true},
	}
	got := SortViolating(views)
	if len(got) != 2 || got[0].Name != "x" || got[1].Name != "y" {
		t.Fatalf("got %+v", got)
	}
}

func TestMarcheseAnyPositiveImprovement(t *testing.T) {
	g := graph(t, "")
	meanPrm := prm
	meanPrm.Estimator = netcost.EstimatorMean
	// Non-network scenario: B on n1 with A and one replica of C; the other
	// C replica on n2. n1-n3 becomes slightly better than n1-n2 (18 < 20):
	// a tiny positive improvement for the remote C replica.
	pl := map[string]netcost.Placement{"a": {"n1": 1}, "b": {"n1": 1}, "c": {"n1": 1, "n2": 1}}
	c2 := PodCandidate{Name: "c-2", Service: "c", Node: "n2", Replicas: 2,
		Model:   netcost.BuildPodModel(g, "c", map[string]netcost.Placement{"b": {"n1": 1}, "c": {"n1": 1}}, nil),
		Targets: []string{"n3"}}
	b := PodCandidate{Name: "b-0", Service: "b", Node: "n1", Replicas: 1,
		Model:   netcost.BuildPodModel(g, "b", pl, nil),
		Targets: []string{"n2", "n3"}}
	view := ChainView{Name: "abc", SLO: 200, R95: 270, Valid: true, Pods: []PodCandidate{b, c2}}
	ch := SelectMarchese(meanPrm, snapshot(18), view)
	if ch == nil || ch.Pod != "c-2" || ch.To != "n3" {
		t.Fatalf("Marchese should evict the remote C replica towards n3, got %+v", ch)
	}
	// the proposed rule does not move: gain 2*(20-18) = 4 < max(5, 0.3*70)
	if mv, st := SelectMove(prm, snapshot(18), view, nil, Thresholds{DeltaMs: 5, Rho: 0.3, Beta: 0.5}, nil); mv != nil {
		t.Fatalf("proposed rule moved %+v (stats %+v)", mv, st)
	}
}

func TestMarcheseKeepsSingleReplica(t *testing.T) {
	g := graph(t, "")
	meanPrm := prm
	meanPrm.Estimator = netcost.EstimatorMean
	// A (n1 -> n3) would improve, but its Deployment has one replica and the
	// baseline evicts before rescheduling (minReplicas = 2).
	a := PodCandidate{Name: "a-0", Service: "a", Node: "n1", Replicas: 1,
		Model:   netcost.BuildPodModel(g, "a", map[string]netcost.Placement{"b": {"n3": 1}}, nil),
		Targets: []string{"n2", "n3"}}
	view := ChainView{Name: "abc", SLO: 200, R95: 330, Valid: true, Pods: []PodCandidate{a}}
	if ch := SelectMarchese(meanPrm, snapshot(60), view); ch != nil {
		t.Fatalf("single-replica Pod must not be evicted, got %+v", ch)
	}
	a.Replicas = 2
	view.Pods = []PodCandidate{a}
	if ch := SelectMarchese(meanPrm, snapshot(60), view); ch == nil || ch.To != "n3" {
		t.Fatalf("with two replicas A should be evicted towards n3, got %+v", ch)
	}
}

func TestSortByExcess(t *testing.T) {
	v := []ChainView{
		{Name: "x", SLO: 100, R95: 150, Valid: true}, // E = 50, E/S = 0.5
		{Name: "y", SLO: 400, R95: 480, Valid: true}, // E = 80, E/S = 0.2
	}
	if got := SortViolating(v); got[0].Name != "x" {
		t.Fatalf("proposed order by E/S, got %v", got[0].Name)
	}
	if got := SortByExcess(v); got[0].Name != "y" {
		t.Fatalf("baseline order by E, got %v", got[0].Name)
	}
}
