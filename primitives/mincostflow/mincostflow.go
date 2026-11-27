package mincostflow

import (
	"fmt"
	"math"
)

// Version identifies the standalone release version of primitives/mincostflow.
const Version = "v0.2.0"

// Arc specifies a directed edge u -> v with integer capacity and unit cost.
type Arc struct {
	From     int   `json:"from"`
	To       int   `json:"to"`
	Capacity int64 `json:"capacity"`
	Cost     int64 `json:"cost"`
}

// FlowArc reports the optimal flow, residual capacity, and reduced cost on a directed arc.
type FlowArc struct {
	From             int   `json:"from"`
	To               int   `json:"to"`
	Capacity         int64 `json:"capacity"`
	Flow             int64 `json:"flow"`
	ResidualCapacity int64 `json:"residual_capacity"`
	Cost             int64 `json:"cost"`
	ReducedCost      int64 `json:"reduced_cost"`
}

// FlowRequest specifies a network for Minimum-Cost Maximum Flow (or fixed target flow).
type FlowRequest struct {
	NumNodes   int   `json:"num_nodes"`
	Source     int   `json:"source"`
	Sink       int   `json:"sink"`
	TargetFlow int64 `json:"target_flow"` // <= 0 means push maximum possible flow
	Arcs       []Arc `json:"arcs"`
}

// FlowResult reports the minimum-cost flow assignment, Johnson node potentials, and optimality certificates.
type FlowResult struct {
	NumNodes                       int       `json:"num_nodes"`
	Source                         int       `json:"source"`
	Sink                           int       `json:"sink"`
	MaxFlow                        int64     `json:"max_flow"`
	MinCost                        int64     `json:"min_cost"`
	AugmentingSteps                int       `json:"augmenting_steps"`
	Potentials                     []int64   `json:"potentials"`
	ArcFlows                       []FlowArc `json:"arc_flows"`
	FlowConservationVerified       bool      `json:"flow_conservation_verified"`
	ComplementarySlacknessVerified bool      `json:"complementary_slackness_verified"`
}

type resEdge struct {
	to      int
	rev     int
	cap     int64
	flow    int64
	cost    int64
	origIdx int // >= 0 for forward edges, -1 for reverse residual edges
}

// SolveMinCostMaxFlow computes the minimum-cost maximum flow (or minimum-cost flow up to TargetFlow)
// using the Successive Shortest Path algorithm with Johnson node potentials and verifies
// both flow conservation and linear programming complementary slackness.
func SolveMinCostMaxFlow(req FlowRequest) (FlowResult, error) {
	n := req.NumNodes
	if n < 2 || n > 10000 {
		return FlowResult{}, fmt.Errorf("mincostflow: num_nodes must be in [2, 10000]")
	}
	if req.Source < 0 || req.Source >= n || req.Sink < 0 || req.Sink >= n || req.Source == req.Sink {
		return FlowResult{}, fmt.Errorf("mincostflow: invalid source %d or sink %d for %d nodes", req.Source, req.Sink, n)
	}
	if len(req.Arcs) == 0 {
		return FlowResult{}, fmt.Errorf("mincostflow: at least one arc is required")
	}

	adj := make([][]resEdge, n)
	for idx, a := range req.Arcs {
		if a.From < 0 || a.From >= n || a.To < 0 || a.To >= n {
			return FlowResult{}, fmt.Errorf("mincostflow: arc %d endpoints (%d -> %d) out of range", idx, a.From, a.To)
		}
		if a.Capacity < 0 {
			return FlowResult{}, fmt.Errorf("mincostflow: arc %d has negative capacity %d", idx, a.Capacity)
		}
		u, v := a.From, a.To
		fwdIdx := len(adj[u])
		revIdx := len(adj[v])
		if u == v {
			revIdx++
		}
		adj[u] = append(adj[u], resEdge{
			to:      v,
			rev:     revIdx,
			cap:     a.Capacity,
			flow:    0,
			cost:    a.Cost,
			origIdx: idx,
		})
		adj[v] = append(adj[v], resEdge{
			to:      u,
			rev:     fwdIdx,
			cap:     0,
			flow:    0,
			cost:    -a.Cost,
			origIdx: -1,
		})
	}

	const inf int64 = math.MaxInt64 / 4
	pot := make([]int64, n)
	for i := range pot {
		pot[i] = inf
	}
	pot[req.Source] = 0

	// Initial Bellman-Ford pass to support initial negative-cost forward arcs (without negative cycles)
	for pass := 0; pass < n; pass++ {
		updated := false
		for u := 0; u < n; u++ {
			if pot[u] == inf {
				continue
			}
			for _, e := range adj[u] {
				if e.cap-e.flow > 0 && pot[u]+e.cost < pot[e.to] {
					pot[e.to] = pot[u] + e.cost
					updated = true
					if pass == n-1 {
						return FlowResult{}, fmt.Errorf("mincostflow: negative-cost cycle detected in initial network")
					}
				}
			}
		}
		if !updated {
			break
		}
	}
	for i := range pot {
		if pot[i] == inf {
			pot[i] = 0
		}
	}

	target := req.TargetFlow
	if target <= 0 {
		target = inf
	}

	var totalFlow, totalCost int64
	steps := 0

	dist := make([]int64, n)
	used := make([]bool, n)
	parentNode := make([]int, n)
	parentEdge := make([]int, n)

	for totalFlow < target {
		for i := 0; i < n; i++ {
			dist[i] = inf
			used[i] = false
			parentNode[i] = -1
			parentEdge[i] = -1
		}
		dist[req.Source] = 0

		// O(V^2 + E) Dijkstra over non-negative reduced costs c_pi(u,v) = c(u,v) + pot[u] - pot[v]
		for iter := 0; iter < n; iter++ {
			u := -1
			bestD := inf
			for v := 0; v < n; v++ {
				if !used[v] && dist[v] < bestD {
					bestD = dist[v]
					u = v
				}
			}
			if u == -1 {
				break
			}
			used[u] = true
			for ei, e := range adj[u] {
				if e.cap-e.flow <= 0 {
					continue
				}
				rc := e.cost + pot[u] - pot[e.to]
				if rc < 0 {
					rc = 0
				}
				if dist[u]+rc < dist[e.to] {
					dist[e.to] = dist[u] + rc
					parentNode[e.to] = u
					parentEdge[e.to] = ei
				}
			}
		}

		if dist[req.Sink] == inf {
			break
		}

		// Update Johnson potentials for all reachable vertices
		for v := 0; v < n; v++ {
			if dist[v] < inf {
				pot[v] += dist[v]
			}
		}

		// Find bottleneck residual capacity along shortest augmenting path
		push := target - totalFlow
		for v := req.Sink; v != req.Source; v = parentNode[v] {
			u := parentNode[v]
			ei := parentEdge[v]
			rem := adj[u][ei].cap - adj[u][ei].flow
			if rem < push {
				push = rem
			}
		}

		// Augment flow and accumulate cost
		for v := req.Sink; v != req.Source; v = parentNode[v] {
			u := parentNode[v]
			ei := parentEdge[v]
			rev := adj[u][ei].rev
			adj[u][ei].flow += push
			adj[v][rev].flow -= push
			totalCost += push * adj[u][ei].cost
		}
		totalFlow += push
		steps++
	}

	// Reconstruct arc flows and verify complementary slackness & flow conservation
	arcFlows := make([]FlowArc, len(req.Arcs))
	netInflow := make([]int64, n)
	compSlackOK := true

	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			rem := e.cap - e.flow
			rc := e.cost + pot[u] - pot[e.to]
			if rem > 0 && rc < 0 {
				// Any residual edge with positive remaining capacity must have non-negative reduced cost
				// (for vertices reachable from Source; unreachable vertices can have pot adjusted)
				if dist[u] < inf && dist[e.to] < inf {
					compSlackOK = false
				}
			}
			if e.origIdx >= 0 {
				arcFlows[e.origIdx] = FlowArc{
					From:             u,
					To:               e.to,
					Capacity:         e.cap,
					Flow:             e.flow,
					ResidualCapacity: rem,
					Cost:             e.cost,
					ReducedCost:      rc,
				}
				netInflow[u] -= e.flow
				netInflow[e.to] += e.flow
			}
		}
	}

	flowConsOK := netInflow[req.Source] == -totalFlow && netInflow[req.Sink] == totalFlow
	for v := 0; v < n; v++ {
		if v != req.Source && v != req.Sink && netInflow[v] != 0 {
			flowConsOK = false
		}
	}

	return FlowResult{
		NumNodes:                       n,
		Source:                         req.Source,
		Sink:                           req.Sink,
		MaxFlow:                        totalFlow,
		MinCost:                        totalCost,
		AugmentingSteps:                steps,
		Potentials:                     pot,
		ArcFlows:                       arcFlows,
		FlowConservationVerified:       flowConsOK,
		ComplementarySlacknessVerified: compSlackOK,
	}, nil
}
