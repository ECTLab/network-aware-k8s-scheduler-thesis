// Package appgraph describes the request chains of the experimental
// application (Chapter 3, "chains and dependencies").
//
// The graph is stored as JSON in a ConfigMap and read by both decision
// layers (scheduler plugin and redeployment controller), so that both use
// exactly the same chains, edges and SLOs. It plays the role of the
// AppGroup custom resource used by Diktyo, without requiring a CRD.
package appgraph

import (
	"encoding/json"
	"fmt"
	"sort"
)

// DefaultServiceLabel is the Pod label that identifies the microservice
// a Pod belongs to.
const DefaultServiceLabel = "app"

// Edge is a directed call edge e = (From -> To) inside a chain.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	// CallsPerRequest is the documented m_e used when no valid rate
	// telemetry exists (Eq. calls-per-request).
	CallsPerRequest float64 `json:"callsPerRequest"`
	// MaxNetworkCostMs is the maxNetworkCost requirement of the dependency
	// in Diktyo's AppGroup (also used by Kinitos): the largest acceptable
	// network cost between the two Pods. It is read only by the Diktyo and
	// Kinitos baselines; 0 means no requirement.
	MaxNetworkCostMs float64 `json:"maxNetworkCostMs,omitempty"`
}

// Key returns the canonical "from->to" identifier used by telemetry.
func (e Edge) Key() string { return EdgeKey(e.From, e.To) }

// EdgeKey builds the canonical edge identifier.
func EdgeKey(from, to string) string { return from + "->" + to }

// Chain is one request chain c with its SLO S_95,c.
type Chain struct {
	Name string `json:"name"`
	// SLO95Ms is the 95th percentile response-time objective (ms).
	SLO95Ms float64 `json:"slo95Ms"`
	// Entry is the entry-point microservice of the chain.
	Entry string `json:"entry"`
	Edges []Edge `json:"edges"`
}

// Graph is the full application description.
type Graph struct {
	// ServiceLabel is the Pod label holding the microservice name.
	ServiceLabel string `json:"serviceLabel"`
	// IngressNode (n_in) optionally adds a virtual edge
	// ingress -> entry with m_e = 1 for the entry microservice.
	IngressNode string  `json:"ingressNode"`
	Chains      []Chain `json:"chains"`
}

// Parse decodes and validates a JSON graph.
func Parse(raw []byte) (*Graph, error) {
	var g Graph
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, fmt.Errorf("invalid app graph JSON: %w", err)
	}
	if g.ServiceLabel == "" {
		g.ServiceLabel = DefaultServiceLabel
	}
	seen := map[string]bool{}
	for i := range g.Chains {
		c := &g.Chains[i]
		if c.Name == "" {
			return nil, fmt.Errorf("chain %d has no name", i)
		}
		if seen[c.Name] {
			return nil, fmt.Errorf("duplicate chain %q", c.Name)
		}
		seen[c.Name] = true
		if c.SLO95Ms <= 0 {
			return nil, fmt.Errorf("chain %q: slo95Ms must be > 0", c.Name)
		}
		for j := range c.Edges {
			e := &c.Edges[j]
			if e.From == "" || e.To == "" || e.From == e.To {
				return nil, fmt.Errorf("chain %q: invalid edge %d", c.Name, j)
			}
			if e.CallsPerRequest <= 0 {
				e.CallsPerRequest = 1
			}
			if e.MaxNetworkCostMs < 0 {
				return nil, fmt.Errorf("chain %q: edge %d: maxNetworkCostMs must be >= 0", c.Name, j)
			}
		}
	}
	return &g, nil
}

// Chain returns the chain with the given name.
func (g *Graph) Chain(name string) (*Chain, bool) {
	for i := range g.Chains {
		if g.Chains[i].Name == name {
			return &g.Chains[i], true
		}
	}
	return nil, false
}

// HasService reports whether a microservice appears in any chain.
func (g *Graph) HasService(service string) bool {
	return len(g.ChainsOf(service)) > 0
}

// ChainsOf returns C(p): the chains in which the service takes part.
func (g *Graph) ChainsOf(service string) []*Chain {
	var out []*Chain
	for i := range g.Chains {
		c := &g.Chains[i]
		if c.Entry == service {
			out = append(out, c)
			continue
		}
		for _, e := range c.Edges {
			if e.From == service || e.To == service {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// Services returns all microservices of a chain.
func (c *Chain) Services() []string {
	set := map[string]bool{}
	if c.Entry != "" {
		set[c.Entry] = true
	}
	for _, e := range c.Edges {
		set[e.From] = true
		set[e.To] = true
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// IncidentEdges returns E_c(p): incoming and outgoing edges of the service.
func (c *Chain) IncidentEdges(service string) []Edge {
	var out []Edge
	for _, e := range c.Edges {
		if e.From == service || e.To == service {
			out = append(out, e)
		}
	}
	return out
}

// Predecessors returns Pred(p) in all chains of the service: the
// microservices that call it. They must be deployed first (PreFilter).
func (g *Graph) Predecessors(service string) []string {
	set := map[string]bool{}
	for _, c := range g.ChainsOf(service) {
		for _, e := range c.Edges {
			if e.To == service {
				set[e.From] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Dependency is one entry of the dependency list of a workload in
// Diktyo's AppGroup: a microservice called by it, with its maxNetworkCost.
type Dependency struct {
	Service          string
	MaxNetworkCostMs float64 // 0 = no requirement
}

// Dependencies returns the dependency list of a microservice as defined by
// Diktyo's AppGroup: the microservices it calls (outgoing edges of all its
// chains), each listed once. When the same call appears in several chains,
// the tightest positive maxNetworkCost is kept.
func (g *Graph) Dependencies(service string) []Dependency {
	idx := map[string]int{}
	var out []Dependency
	for _, c := range g.Chains {
		for _, e := range c.Edges {
			if e.From != service {
				continue
			}
			i, ok := idx[e.To]
			if !ok {
				idx[e.To] = len(out)
				out = append(out, Dependency{Service: e.To, MaxNetworkCostMs: e.MaxNetworkCostMs})
				continue
			}
			if m := e.MaxNetworkCostMs; m > 0 && (out[i].MaxNetworkCostMs == 0 || m < out[i].MaxNetworkCostMs) {
				out[i].MaxNetworkCostMs = m
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Service < out[j].Service })
	return out
}
