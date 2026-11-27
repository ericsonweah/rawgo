package pushrelabel

import "fmt"

// Edge specifies a directed capacity arc u -> v.
type Edge struct {
	From     int   `json:"from"`
	To       int   `json:"to"`
	Capacity int64 `json:"capacity"`
}

// FlowEdge reports the final valid flow and residual capacity on an input edge.
type FlowEdge struct {
	From             int   `json:"from"`
	To               int   `json:"to"`
	Capacity         int64 `json:"capacity"`
	Flow             int64 `json:"flow"`
	ResidualCapacity int64 `json:"residual_capacity"`
	InMinCut         bool  `json:"in_min_cut"`
}

// MaxFlowRequest specifies a directed network for Goldberg-Tarjan Push-Relabel max-flow/min-cut.
type MaxFlowRequest struct {
	NumNodes int    `json:"num_nodes"`
	Source   int    `json:"source"`
	Sink     int    `json:"sink"`
	Edges    []Edge `json:"edges"`
}

// MaxFlowResult reports the maximum flow, minimum s-t cut partition, operation counts, and duality verification.
type MaxFlowResult struct {
	NumNodes                   int        `json:"num_nodes"`
	Source                     int        `json:"source"`
	Sink                       int        `json:"sink"`
	MaxFlow                    int64      `json:"max_flow"`
	MinCutCapacity             int64      `json:"min_cut_capacity"`
	SourceSideNodes            []int      `json:"source_side_nodes"`
	SinkSideNodes              []int      `json:"sink_side_nodes"`
	EdgeFlows                  []FlowEdge `json:"edge_flows"`
	PushCount                  int        `json:"push_count"`
	RelabelCount               int        `json:"relabel_count"`
	GapRelabels                int        `json:"gap_relabels"`
	MaxFlowMinCutDualityValid  bool       `json:"max_flow_min_cut_duality_valid"`
	FlowConservationValid      bool       `json:"flow_conservation_valid"`
}

type prArc struct {
	to      int
	rev     int
	cap     int64
	flow    int64
	origIdx int
}

// SolvePushRelabelMaxFlow computes the maximum s-t flow and minimum s-t cut using the two-phase
// Goldberg-Tarjan Push-Relabel algorithm with highest-label active vertex selection and gap relabeling.
func SolvePushRelabelMaxFlow(req MaxFlowRequest) (MaxFlowResult, error) {
	n := req.NumNodes
	if n < 2 || n > 10000 {
		return MaxFlowResult{}, fmt.Errorf("pushrelabel: num_nodes must be in [2, 10000]")
	}
	s, t := req.Source, req.Sink
	if s < 0 || s >= n || t < 0 || t >= n || s == t {
		return MaxFlowResult{}, fmt.Errorf("pushrelabel: invalid source %d or sink %d", s, t)
	}
	if len(req.Edges) == 0 {
		return MaxFlowResult{}, fmt.Errorf("pushrelabel: at least one edge is required")
	}

	adj := make([][]prArc, n)
	for idx, e := range req.Edges {
		if e.From < 0 || e.From >= n || e.To < 0 || e.To >= n {
			return MaxFlowResult{}, fmt.Errorf("pushrelabel: edge %d endpoints out of range", idx)
		}
		if e.Capacity < 0 {
			return MaxFlowResult{}, fmt.Errorf("pushrelabel: edge %d negative capacity", idx)
		}
		u, v := e.From, e.To
		fu := len(adj[u])
		rv := len(adj[v])
		if u == v {
			rv++
		}
		adj[u] = append(adj[u], prArc{to: v, rev: rv, cap: e.Capacity, flow: 0, origIdx: idx})
		adj[v] = append(adj[v], prArc{to: u, rev: fu, cap: 0, flow: 0, origIdx: -1})
	}

	height := make([]int, n)
	excess := make([]int64, n)
	countH := make([]int, 2*n+2)
	curArc := make([]int, n)

	height[s] = n
	countH[0] = n - 1
	countH[n] = 1

	var pushCount, relabelCount, gapRelabels int

	// Saturate all outgoing arcs from source s
	for ei := range adj[s] {
		c := adj[s][ei].cap
		if c > 0 {
			v := adj[s][ei].to
			rev := adj[s][ei].rev
			adj[s][ei].flow += c
			adj[v][rev].flow -= c
			excess[s] -= c
			excess[v] += c
			pushCount++
		}
	}

	push := func(u, ei int) {
		v := adj[u][ei].to
		rem := adj[u][ei].cap - adj[u][ei].flow
		delta := excess[u]
		if rem < delta {
			delta = rem
		}
		rev := adj[u][ei].rev
		adj[u][ei].flow += delta
		adj[v][rev].flow -= delta
		excess[u] -= delta
		excess[v] += delta
		pushCount++
	}

	relabel := func(u int) {
		oldH := height[u]
		minH := 2 * n
		for _, e := range adj[u] {
			if e.cap-e.flow > 0 && height[e.to]+1 < minH {
				minH = height[e.to] + 1
			}
		}
		countH[oldH]--
		height[u] = minH
		if minH < len(countH) {
			countH[minH]++
		}
		relabelCount++

		// Gap relabeling heuristic (Phase I: when oldH < n has no remaining vertices)
		if oldH > 0 && oldH < n && countH[oldH] == 0 {
			for v := 0; v < n; v++ {
				if v != s && height[v] > oldH && height[v] < n {
					countH[height[v]]--
					height[v] = n + 1
					countH[height[v]]++
					curArc[v] = 0
					gapRelabels++
				}
			}
		}
	}

	discharge := func(u int) {
		for excess[u] > 0 {
			if curArc[u] < len(adj[u]) {
				ei := curArc[u]
				e := adj[u][ei]
				if e.cap-e.flow > 0 && height[u] == height[e.to]+1 {
					push(u, ei)
				} else {
					curArc[u]++
				}
			} else {
				relabel(u)
				curArc[u] = 0
			}
		}
	}

	// Phase I: push preflow toward sink t (active vertices u != s, t with height[u] < n and excess[u] > 0)
	for {
		bestU := -1
		bestH := -1
		for u := 0; u < n; u++ {
			if u != s && u != t && excess[u] > 0 && height[u] < n && height[u] > bestH {
				bestH = height[u]
				bestU = u
			}
		}
		if bestU == -1 {
			break
		}
		discharge(bestU)
	}

	// Phase II: return any remaining excess in vertices with height[u] >= n back to source s
	// First run reverse BFS from source s in residual graph to assign exact heights >= n
	for u := 0; u < n; u++ {
		if u != s && u != t && excess[u] > 0 && height[u] < n {
			height[u] = n + 1
		}
	}
	for {
		bestU := -1
		bestH := -1
		for u := 0; u < n; u++ {
			if u != s && u != t && excess[u] > 0 && height[u] > bestH {
				bestH = height[u]
				bestU = u
			}
		}
		if bestU == -1 {
			break
		}
		discharge(bestU)
	}

	maxFlow := excess[t]

	// Identify minimum s-t cut via residual reachability BFS from source s
	inSourceSide := make([]bool, n)
	inSourceSide[s] = true
	queue := []int{s}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, e := range adj[u] {
			if e.cap-e.flow > 0 && !inSourceSide[e.to] {
				inSourceSide[e.to] = true
				queue = append(queue, e.to)
			}
		}
	}

	srcNodes := make([]int, 0, n)
	snkNodes := make([]int, 0, n)
	for v := 0; v < n; v++ {
		if inSourceSide[v] {
			srcNodes = append(srcNodes, v)
		} else {
			snkNodes = append(snkNodes, v)
		}
	}

	edgeFlows := make([]FlowEdge, len(req.Edges))
	netIn := make([]int64, n)
	var minCutCap int64

	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.origIdx >= 0 {
				crossesCut := inSourceSide[u] && !inSourceSide[e.to]
				if crossesCut {
					minCutCap += e.cap
				}
				edgeFlows[e.origIdx] = FlowEdge{
					From:             u,
					To:               e.to,
					Capacity:         e.cap,
					Flow:             e.flow,
					ResidualCapacity: e.cap - e.flow,
					InMinCut:         crossesCut,
				}
				netIn[u] -= e.flow
				netIn[e.to] += e.flow
			}
		}
	}

	flowConsOK := netIn[s] == -maxFlow && netIn[t] == maxFlow
	for v := 0; v < n; v++ {
		if v != s && v != t && netIn[v] != 0 {
			flowConsOK = false
		}
	}

	return MaxFlowResult{
		NumNodes:                  n,
		Source:                    s,
		Sink:                      t,
		MaxFlow:                   maxFlow,
		MinCutCapacity:            minCutCap,
		SourceSideNodes:           srcNodes,
		SinkSideNodes:             snkNodes,
		EdgeFlows:                 edgeFlows,
		PushCount:                 pushCount,
		RelabelCount:              relabelCount,
		GapRelabels:               gapRelabels,
		MaxFlowMinCutDualityValid: maxFlow == minCutCap && !inSourceSide[t],
		FlowConservationValid:     flowConsOK,
	}, nil
}
