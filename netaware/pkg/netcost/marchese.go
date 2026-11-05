package netcost

import "sort"

// MarcheseCost is the communication cost of placing the Pod on `node` in
// the Marchese-Tomarchio baseline (ICSOC 2024, Algorithm 1 "Score()"):
//
//	cmc = sum over neighbouring Pods cnp (each replica of a predecessor or
//	      successor microservice in a chain c of p) of
//	      nl(n, node(cnp)) * (rps_{c,cnp} + 1) / c.slo
//
// with nl the mean latency between the nodes and rps_{c,cnp} the requests
// per second exchanged between p and cnp. Pairwise rates are not observed
// per Pod here; with requests spread evenly over the replicas, the rate
// between one Pod of p's microservice and one Pod of q is
// r_e / (ownReplicas * K_q), where r_e is the edge rate, ownReplicas the
// number of replicas of p's microservice (p included) and K_q that of q.
// The plugin score is -cmc (min-max normalised, as kube-scheduler requires
// scores in [0,100]); the descheduler uses dscore = cmc(cur) - min cmc.
//
// The virtual ingress edge of the proposed method is not part of the
// baseline. The evidence rule (freshness, N_min) is applied as for all
// estimators. ok=false when a required path lacks valid evidence or the
// Pod has no neighbouring replica.
func (m *PodModel) MarcheseCost(snap *Snapshot, v Validity, node string, ownReplicas int) (float64, bool) {
	if !m.Evaluable() {
		return 0, false
	}
	if ownReplicas < 1 {
		ownReplicas = 1
	}
	total, terms := 0.0, 0
	for _, ct := range m.Chains {
		for _, e := range ct.Edges {
			if e.Peer == IngressPeer {
				continue
			}
			kPeer := 0
			for _, k := range e.Hosts {
				if k > 0 {
					kPeer += k
				}
			}
			if kPeer == 0 {
				continue
			}
			alpha := e.Rate/float64(ownReplicas*kPeer) + 1 // rps_{c,cnp} + 1
			hosts := e.Hosts.Hosts()
			sort.Strings(hosts)
			for _, nj := range hosts {
				src, dst := node, nj
				if e.Dir == Incoming {
					src, dst = nj, node
				}
				if !snap.Valid(src, dst, v) {
					return 0, false
				}
				mean := 0.0
				if w := snap.path(src, dst); w != nil {
					mean = w.Mean
				}
				total += float64(e.Hosts[nj]) * mean * alpha / ct.SLO
				terms++
			}
		}
	}
	if terms == 0 {
		return 0, false
	}
	return total, true
}
