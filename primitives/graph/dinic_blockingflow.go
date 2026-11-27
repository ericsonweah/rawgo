package graph

import "math"

// DinicMaxFlowReport summarizes Yefim Dinitz's blocking-flow level-graph maximum flow
// and minimum s-t cut strong-duality verification inside primitives/graph.
type DinicMaxFlowReport struct {
	NumVertices                        int       `json:"num_vertices"`
	Source                             int       `json:"source"`
	Sink                               int       `json:"sink"`
	MaxFlowValue                       float64   `json:"max_flow_value"`
	MinCutCapacity                     float64   `json:"min_cut_capacity"`
	BlockingFlowPhases                 int       `json:"blocking_flow_phases"`
	SourceSideVertices                 []int     `json:"source_side_vertices"`
	SinkSideVertices                   []int     `json:"sink_side_vertices"`
	EdgeFlows                          []float64 `json:"edge_flows"`
	CapacityBoundsVerified             bool      `json:"capacity_bounds_verified"`
	FlowConservationVerified           bool      `json:"flow_conservation_verified"`
	MaxFlowMinCutStrongDualityVerified bool      `json:"max_flow_min_cut_strong_duality_verified"`
}

// DinicArc represents a directed capacitated arc for ComputeGraphMaxFlowDinic.
type DinicArc struct {
	From     int     `json:"from"`
	To       int     `json:"to"`
	Capacity float64 `json:"capacity"`
}

// ComputeGraphMaxFlowDinic computes maximum s-t flow and minimum s-t cut via Dinic's layered
// blocking-flow algorithm with current-arc dead-end pruning inside primitives/graph.
func ComputeGraphMaxFlowDinic(numVertices, source, sink int, arcs []DinicArc) (DinicMaxFlowReport, error) {
	if numVertices < 2 || source < 0 || source >= numVertices || sink < 0 || sink >= numVertices || source == sink {
		return DinicMaxFlowReport{}, ErrInvalidNode
	}
	type rArc struct {
		to, rev int
		cap, fl float64
	}
	adj := make([][]rArc, numVertices)
	refU := make([]int, len(arcs))
	refI := make([]int, len(arcs))
	maxCap := 0.0
	for idx, a := range arcs {
		if a.From < 0 || a.From >= numVertices || a.To < 0 || a.To >= numVertices || a.Capacity < 0 || math.IsNaN(a.Capacity) {
			return DinicMaxFlowReport{}, ErrInvalidEdge
		}
		if a.Capacity > maxCap {
			maxCap = a.Capacity
		}
		fi := len(adj[a.From])
		ri := len(adj[a.To])
		if a.From == a.To {
			ri++
		}
		adj[a.From] = append(adj[a.From], rArc{to: a.To, rev: ri, cap: a.Capacity})
		adj[a.To] = append(adj[a.To], rArc{to: a.From, rev: fi, cap: 0})
		refU[idx], refI[idx] = a.From, fi
	}

	const eps = 1e-11
	level := make([]int, numVertices)
	ptr := make([]int, numVertices)
	q := make([]int, 0, numVertices)

	bfs := func() bool {
		for i := range level {
			level[i] = -1
		}
		level[source] = 0
		q = append(q[:0], source)
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, e := range adj[u] {
				if e.cap-e.fl > eps && level[e.to] == -1 {
					level[e.to] = level[u] + 1
					q = append(q, e.to)
				}
			}
		}
		return level[sink] != -1
	}

	var dfs func(u int, pushed float64) float64
	dfs = func(u int, pushed float64) float64 {
		if pushed <= eps || u == sink {
			return pushed
		}
		for ; ptr[u] < len(adj[u]); ptr[u]++ {
			cid := ptr[u]
			e := adj[u][cid]
			rem := e.cap - e.fl
			if level[e.to] != level[u]+1 || rem <= eps {
				continue
			}
			tr := dfs(e.to, math.Min(pushed, rem))
			if tr <= eps {
				continue
			}
			adj[u][cid].fl += tr
			adj[e.to][e.rev].fl -= tr
			return tr
		}
		return 0
	}

	totalFlow := 0.0
	phases := 0
	for bfs() {
		phases++
		for i := range ptr {
			ptr[i] = 0
		}
		for {
			p := dfs(source, math.Inf(1))
			if p <= eps {
				break
			}
			totalFlow += p
		}
	}

	inS := make([]bool, numVertices)
	inS[source] = true
	q = append(q[:0], source)
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, e := range adj[u] {
			if e.cap-e.fl > eps && !inS[e.to] {
				inS[e.to] = true
				q = append(q, e.to)
			}
		}
	}
	var sideS, sideT []int
	for v := 0; v < numVertices; v++ {
		if inS[v] {
			sideS = append(sideS, v)
		} else {
			sideT = append(sideT, v)
		}
	}

	flows := make([]float64, len(arcs))
	excess := make([]float64, numVertices)
	capOK := true
	cutCap := 0.0
	for idx, a := range arcs {
		fl := adj[refU[idx]][refI[idx]].fl
		if fl < -1e-9 || fl > a.Capacity+1e-9 {
			capOK = false
		}
		if fl < 0 {
			fl = 0
		}
		flows[idx] = fl
		excess[a.From] -= fl
		excess[a.To] += fl
		if inS[a.From] && !inS[a.To] {
			cutCap += a.Capacity
		}
	}
	consOK := true
	for v := 0; v < numVertices; v++ {
		if v != source && v != sink && math.Abs(excess[v]) > 1e-9*(1.0+maxCap) {
			consOK = false
		}
	}
	dualOK := !inS[sink] && math.Abs(totalFlow-cutCap) <= 1e-9*(1.0+cutCap)

	return DinicMaxFlowReport{
		NumVertices:                        numVertices,
		Source:                             source,
		Sink:                               sink,
		MaxFlowValue:                       totalFlow,
		MinCutCapacity:                     cutCap,
		BlockingFlowPhases:                 phases,
		SourceSideVertices:                 sideS,
		SinkSideVertices:                   sideT,
		EdgeFlows:                          flows,
		CapacityBoundsVerified:             capOK,
		FlowConservationVerified:           consOK,
		MaxFlowMinCutStrongDualityVerified: dualOK,
	}, nil
}
