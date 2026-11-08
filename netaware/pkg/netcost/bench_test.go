package netcost

import (
	"fmt"
	"testing"

	"thesis.local/netaware/pkg/appgraph"
)

// BenchmarkEvaluate measures the PreScore work of the proposed cost for
// one Pod of B (incoming A->B, outgoing B->C with C on two nodes) over all
// N candidate nodes, with 240 RTT samples per path (T_W = 120 s at 0.5 s),
// i.e. the scaling of Algorithm 1 with the cluster size (cf. Diktyo,
// Fig. 13). Run after the experiment campaign:
//
//	go test ./pkg/netcost -run '^$' -bench Evaluate -benchmem
func BenchmarkEvaluate(b *testing.B) {
	g, err := appgraph.Parse([]byte(`{"chains": [{"name": "abc", "slo95Ms": 200, "entry": "a",
	  "edges": [{"from": "a", "to": "b", "callsPerRequest": 1}, {"from": "b", "to": "c", "callsPerRequest": 2}]}]}`))
	if err != nil {
		b.Fatal(err)
	}
	for _, n := range []int{10, 100, 500, 1000} {
		nodes := make([]string, n)
		for i := range nodes {
			nodes[i] = fmt.Sprintf("n%04d", i)
		}
		peers := []string{nodes[0], nodes[1], nodes[2]} // A on n0, C on n1 and n2
		var w []PathWindow
		for _, src := range nodes {
			for _, dst := range peers {
				if src == dst {
					continue
				}
				s := make([]float64, 240)
				for k := range s {
					s[k] = float64(k%40) + 1
				}
				w = append(w, PathWindow{Src: src, Dst: dst, Samples: s, LastTS: 1000},
					PathWindow{Src: dst, Dst: src, Samples: s, LastTS: 1000})
			}
		}
		snap := NewSnapshot(1000, w)
		pl := map[string]Placement{"a": {peers[0]: 1}, "c": {peers[1]: 1, peers[2]: 1}}
		model := BuildPodModel(g, "b", pl, nil)
		prm := Params{Estimator: EstimatorP95, Alpha: 0.95, Validity: Validity{FreshSeconds: 10, MinSamples: 100}}
		b.Run(fmt.Sprintf("nodes=%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				costs := make(map[string]float64, n)
				for _, node := range nodes {
					if nc := model.Evaluate(prm, snap, node); nc.Complete {
						costs[node] = nc.J
					}
				}
				_ = Scores(nodes, costs, 0.05)
			}
		})
	}
}
