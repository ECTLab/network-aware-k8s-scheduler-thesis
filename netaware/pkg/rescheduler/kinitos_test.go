package rescheduler

import (
	"testing"

	"thesis.local/netaware/pkg/appgraph"
	"thesis.local/netaware/pkg/netcost"
)

func kinitosSnap(d12, d13, d23 float64) *netcost.Snapshot {
	now := 1000.0
	var w []netcost.PathWindow
	add := func(a, b string, v float64) {
		w = append(w, netcost.PathWindow{Src: a, Dst: b, Samples: []float64{v}, LastTS: now, Last: v},
			netcost.PathWindow{Src: b, Dst: a, Samples: []float64{v}, LastTS: now, Last: v})
	}
	add("w1", "w2", d12)
	add("w1", "w3", d13)
	add("w2", "w3", d23)
	return netcost.NewSnapshot(now, w)
}

var kv = netcost.Validity{FreshSeconds: 10, MinSamples: 1}
var kDeps = []appgraph.Dependency{{Service: "c", MaxNetworkCostMs: 100}}

// Degradation scenario with B co-located with one replica of C: one
// requirement satisfied (same host), one violated -> no eviction, because
// Algorithm 1 needs violated > satisfied.
func TestKinitosNoEvictionWithLocalReplica(t *testing.T) {
	sched := []netcost.ScheduledPod{{Service: "c", Node: "w2"}, {Service: "c", Node: "w3"}}
	ch := KinitosFilter(kinitosSnap(10, 30, 170), kv, "b-0", "b", "w2", kDeps, sched, []string{"w1", "w3"})
	if ch.Evict || ch.Satisfied != 1 || ch.Violated != 1 {
		t.Fatalf("got %+v, want no eviction (1 satisfied, 1 violated)", ch)
	}
}

// Both replicas remote and degraded -> evict, since w2 and w3 host a
// replica of C and are feasible.
func TestKinitosEvictsWhenMajorityViolated(t *testing.T) {
	sched := []netcost.ScheduledPod{{Service: "c", Node: "w2"}, {Service: "c", Node: "w3"}}
	ch := KinitosFilter(kinitosSnap(160, 180, 20), kv, "b-0", "b", "w1", kDeps, sched, []string{"w2", "w3"})
	if !ch.Evict || ch.Violated != 2 || len(ch.Feasible) != 2 {
		t.Fatalf("got %+v, want eviction with feasible w2, w3", ch)
	}
}

// No feasible node -> the Pod stays (existFeasibleNodeToSchedule false).
func TestKinitosNoFeasibleNode(t *testing.T) {
	sched := []netcost.ScheduledPod{{Service: "c", Node: "w2"}, {Service: "c", Node: "w3"}}
	ch := KinitosFilter(kinitosSnap(160, 180, 20), kv, "b-0", "b", "w1", kDeps, sched, nil)
	if ch.Evict {
		t.Fatalf("got %+v, want no eviction without targets", ch)
	}
}
