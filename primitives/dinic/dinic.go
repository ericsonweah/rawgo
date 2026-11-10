package dinic

import (
	"fmt"
	"math"
	"sort"
)

// FlowEdge represents a directed capacitated arc From -> To with capacity >= 0.
type FlowEdge struct {
	From     int     `json:"from"`
	To       int     `json:"to"`
	Capacity float64 `json:"capacity"`
}

// EdgeFlow reports the final optimal flow routed along an input arc.
type EdgeFlow struct {
	From     int     `json:"from"`
	To       int     `json:"to"`
	Capacity float64 `json:"capacity"`
	Flow     float64 `json:"flow"`
}

// BipartitePair represents an undirected edge between Left vertex u in [0, NumLeft) and Right vertex v in [0, NumRight).
type BipartitePair struct {
	Left  int `json:"left"`
	Right int `json:"right"`
}

// KonigCoverResult summarizes bipartite matching & König's minimum vertex cover via Dinic's O(E sqrt(V)) unit-network flow.
type KonigCoverResult struct {
	NumLeft                int             `json:"num_left"`
	NumRight               int             `json:"num_right"`
	MatchingCardinality    int             `json:"matching_cardinality"`
	MatchedPairs           []BipartitePair `json:"matched_pairs"`
	LeftCoverVertices      []int           `json:"left_cover_vertices"`
	RightCoverVertices     []int           `json:"right_cover_vertices"`
	VertexCoverSize        int             `json:"vertex_cover_size"`
	KonigDualityVerified   bool            `json:"konig_duality_verified"`
	AllEdgesCoveredVerified bool           `json:"all_edges_covered_verified"`
}

// MaxFlowRequest configures Dinic's blocking-flow s-t maximum flow / minimum cut solver and optional König bipartite cover.
type MaxFlowRequest struct {
	NumVertices     int             `json:"num_vertices"`
	Source          int             `json:"source"`
	Sink            int             `json:"sink"`
	Edges           []FlowEdge      `json:"edges"`
	CapacityScaling bool            `json:"capacity_scaling,omitempty"`
	NumLeft         int             `json:"num_left,omitempty"`
	NumRight        int             `json:"num_right,omitempty"`
	BipartiteEdges  []BipartitePair `json:"bipartite_edges,omitempty"`
}

// MaxFlowResult summarizes the maximum s-t flow, minimum s-t cut partition, phase statistics,
// optional König bipartite cover, and formal strong-duality certificates.
type MaxFlowResult struct {
	NumVertices                       int               `json:"num_vertices"`
	Source                            int               `json:"source"`
	Sink                              int               `json:"sink"`
	MaxFlowValue                      float64           `json:"max_flow_value"`
	MinCutCapacity                    float64           `json:"min_cut_capacity"`
	BlockingFlowPhases                int               `json:"blocking_flow_phases"`
	ScalingPhases                     int               `json:"scaling_phases"`
	SourceSideVertices                []int             `json:"source_side_vertices"`
	SinkSideVertices                  []int             `json:"sink_side_vertices"`
	SaturatedCutEdges                 []FlowEdge        `json:"saturated_cut_edges"`
	EdgeFlows                         []EdgeFlow        `json:"edge_flows"`
	KonigBipartite                    *KonigCoverResult `json:"konig_bipartite,omitempty"`
	CapacityBoundsVerified            bool              `json:"capacity_bounds_verified"`
	FlowConservationVerified          bool              `json:"flow_conservation_verified"`
	NoAugmentingPathVerified          bool              `json:"no_augmenting_path_verified"`
	MaxFlowMinCutStrongDualityVerified bool             `json:"max_flow_min_cut_strong_duality_verified"`
}

type resArc struct {
	to     int
	rev    int
	cap    float64
	flow   float64
	origID int // >= 0 for forward input edge, -1 for reverse residual edge
}

// SolveMaxFlow computes a maximum s-t flow and minimum s-t cut using Yefim Dinitz's layered
// blocking-flow algorithm with current-arc pointer dead-end pruning (and optional capacity scaling).
func SolveMaxFlow(req MaxFlowRequest) (MaxFlowResult, error) {
	n := req.NumVertices
	if n < 2 {
		return MaxFlowResult{}, fmt.Errorf("dinic: num_vertices must be >= 2 (got %d)", n)
	}
	if req.Source < 0 || req.Source >= n || req.Sink < 0 || req.Sink >= n || req.Source == req.Sink {
		return MaxFlowResult{}, fmt.Errorf("dinic: invalid distinct source=%d sink=%d for n=%d", req.Source, req.Sink, n)
	}

	graph := make([][]resArc, n)
	edgeRefNode := make([]int, len(req.Edges))
	edgeRefIdx := make([]int, len(req.Edges))
	maxCap := 0.0

	for idx, e := range req.Edges {
		if e.From < 0 || e.From >= n || e.To < 0 || e.To >= n {
			return MaxFlowResult{}, fmt.Errorf("dinic: edge %d (%d -> %d) out of range [0, %d)", idx, e.From, e.To, n)
		}
		if math.IsNaN(e.Capacity) || math.IsInf(e.Capacity, 0) || e.Capacity < 0 {
			return MaxFlowResult{}, fmt.Errorf("dinic: invalid capacity %g on edge %d", e.Capacity, idx)
		}
		if e.Capacity > maxCap {
			maxCap = e.Capacity
		}
		fwdIdx := len(graph[e.From])
		revIdx := len(graph[e.To])
		if e.From == e.To {
			revIdx++
		}
		graph[e.From] = append(graph[e.From], resArc{
			to:     e.To,
			rev:    revIdx,
			cap:    e.Capacity,
			origID: idx,
		})
		graph[e.To] = append(graph[e.To], resArc{
			to:     e.From,
			rev:    fwdIdx,
			cap:    0,
			origID: -1,
		})
		edgeRefNode[idx] = e.From
		edgeRefIdx[idx] = fwdIdx
	}

	const eps = 1e-11
	level := make([]int, n)
	ptr := make([]int, n)
	queue := make([]int, 0, n)

	bfsLevel := func(threshold float64) bool {
		for i := range level {
			level[i] = -1
		}
		level[req.Source] = 0
		queue = append(queue[:0], req.Source)
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			for _, arc := range graph[u] {
				rem := arc.cap - arc.flow
				if rem >= threshold && rem > eps && level[arc.to] == -1 {
					level[arc.to] = level[u] + 1
					queue = append(queue, arc.to)
				}
			}
		}
		return level[req.Sink] != -1
	}

	var dfsBlocking func(u int, pushed float64, threshold float64) float64
	dfsBlocking = func(u int, pushed float64, threshold float64) float64 {
		if pushed <= eps || u == req.Sink {
			return pushed
		}
		for ; ptr[u] < len(graph[u]); ptr[u]++ {
			cid := ptr[u]
			arc := &graph[u][cid]
			rem := arc.cap - arc.flow
			if level[arc.to] != level[u]+1 || rem < threshold || rem <= eps {
				continue
			}
			tr := dfsBlocking(arc.to, math.Min(pushed, rem), threshold)
			if tr <= eps {
				continue
			}
			graph[u][cid].flow += tr
			revNode := graph[u][cid].to
			revPos := graph[u][cid].rev
			graph[revNode][revPos].flow -= tr
			return tr
		}
		return 0
	}

	totalFlow := 0.0
	blockingPhases := 0
	scalingPhases := 0

	if req.CapacityScaling && maxCap > 1.0 {
		delta := math.Pow(2.0, math.Floor(math.Log2(maxCap)))
		for delta >= 1.0 {
			scalingPhases++
			for bfsLevel(delta) {
				blockingPhases++
				for i := range ptr {
					ptr[i] = 0
				}
				for {
					pushed := dfsBlocking(req.Source, math.Inf(1), delta)
					if pushed <= eps {
						break
					}
					totalFlow += pushed
				}
			}
			delta *= 0.5
		}
	}

	// Final exact unscaled Dinic cleanup (or full run when CapacityScaling is false)
	scalingPhases++
	for bfsLevel(0) {
		blockingPhases++
		for i := range ptr {
			ptr[i] = 0
		}
		for {
			pushed := dfsBlocking(req.Source, math.Inf(1), 0)
			if pushed <= eps {
				break
			}
			totalFlow += pushed
		}
	}

	// Residual reachability from Source defines minimum s-t cut (S, T)
	inS := make([]bool, n)
	inS[req.Source] = true
	queue = append(queue[:0], req.Source)
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, arc := range graph[u] {
			if arc.cap-arc.flow > eps && !inS[arc.to] {
				inS[arc.to] = true
				queue = append(queue, arc.to)
			}
		}
	}

	var sideS, sideT []int
	for v := 0; v < n; v++ {
		if inS[v] {
			sideS = append(sideS, v)
		} else {
			sideT = append(sideT, v)
		}
	}

	edgeFlows := make([]EdgeFlow, len(req.Edges))
	var satCut []FlowEdge
	minCutCap := 0.0
	capBoundsOK := true
	excess := make([]float64, n)

	for idx, e := range req.Edges {
		arc := graph[edgeRefNode[idx]][edgeRefIdx[idx]]
		fl := arc.flow
		if fl < -1e-9 || fl > e.Capacity+1e-9 {
			capBoundsOK = false
		}
		if fl < 0 {
			fl = 0
		}
		edgeFlows[idx] = EdgeFlow{
			From:     e.From,
			To:       e.To,
			Capacity: e.Capacity,
			Flow:     fl,
		}
		excess[e.From] -= fl
		excess[e.To] += fl
		if inS[e.From] && !inS[e.To] && e.Capacity > 0 {
			minCutCap += e.Capacity
			satCut = append(satCut, e)
		}
	}

	flowConsOK := true
	for v := 0; v < n; v++ {
		if v == req.Source || v == req.Sink {
			continue
		}
		if math.Abs(excess[v]) > 1e-9*(1.0+maxCap) {
			flowConsOK = false
			break
		}
	}
	noAugOK := !inS[req.Sink]
	strongDualOK := math.Abs(totalFlow-minCutCap) <= 1e-9*(1.0+minCutCap) &&
		math.Abs(excess[req.Sink]-totalFlow) <= 1e-9*(1.0+totalFlow)

	var konig *KonigCoverResult
	if req.NumLeft > 0 && req.NumRight > 0 {
		kc, err := SolveBipartiteKonig(req.NumLeft, req.NumRight, req.BipartiteEdges)
		if err != nil {
			return MaxFlowResult{}, err
		}
		konig = &kc
	}

	return MaxFlowResult{
		NumVertices:                        n,
		Source:                             req.Source,
		Sink:                               req.Sink,
		MaxFlowValue:                       totalFlow,
		MinCutCapacity:                     minCutCap,
		BlockingFlowPhases:                 blockingPhases,
		ScalingPhases:                      scalingPhases,
		SourceSideVertices:                 sideS,
		SinkSideVertices:                   sideT,
		SaturatedCutEdges:                  satCut,
		EdgeFlows:                          edgeFlows,
		KonigBipartite:                     konig,
		CapacityBoundsVerified:             capBoundsOK,
		FlowConservationVerified:           flowConsOK,
		NoAugmentingPathVerified:           noAugOK,
		MaxFlowMinCutStrongDualityVerified: strongDualOK,
	}, nil
}

// SolveBipartiteKonig computes a maximum-cardinality bipartite matching and a minimum vertex cover
// in O(E sqrt(V)) time via Dinic's blocking flow on the unit-capacity s-t network and König's theorem.
func SolveBipartiteKonig(numLeft, numRight int, pairs []BipartitePair) (KonigCoverResult, error) {
	if numLeft <= 0 || numRight <= 0 {
		return KonigCoverResult{}, fmt.Errorf("dinic: num_left and num_right must be positive")
	}
	src := 0
	leftBase := 1
	rightBase := 1 + numLeft
	snk := 1 + numLeft + numRight
	totalV := snk + 1

	flowEdges := make([]FlowEdge, 0, numLeft+numRight+len(pairs))
	for u := 0; u < numLeft; u++ {
		flowEdges = append(flowEdges, FlowEdge{From: src, To: leftBase + u, Capacity: 1.0})
	}
	seenPair := make(map[[2]int]struct{}, len(pairs))
	var cleanPairs []BipartitePair
	pairEdgeIdx := make([]int, 0, len(pairs))
	for idx, p := range pairs {
		if p.Left < 0 || p.Left >= numLeft || p.Right < 0 || p.Right >= numRight {
			return KonigCoverResult{}, fmt.Errorf("dinic: bipartite pair %d (%d, %d) out of range", idx, p.Left, p.Right)
		}
		key := [2]int{p.Left, p.Right}
		if _, dup := seenPair[key]; dup {
			continue
		}
		seenPair[key] = struct{}{}
		cleanPairs = append(cleanPairs, p)
		pairEdgeIdx = append(pairEdgeIdx, len(flowEdges))
		flowEdges = append(flowEdges, FlowEdge{
			From:     leftBase + p.Left,
			To:       rightBase + p.Right,
			Capacity: 1.0,
		})
	}
	for v := 0; v < numRight; v++ {
		flowEdges = append(flowEdges, FlowEdge{From: rightBase + v, To: snk, Capacity: 1.0})
	}

	mf, err := SolveMaxFlow(MaxFlowRequest{
		NumVertices: totalV,
		Source:      src,
		Sink:        snk,
		Edges:       flowEdges,
	})
	if err != nil {
		return KonigCoverResult{}, err
	}

	var matched []BipartitePair
	for i, eIdx := range pairEdgeIdx {
		if mf.EdgeFlows[eIdx].Flow > 0.5 {
			matched = append(matched, cleanPairs[i])
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].Left != matched[j].Left {
			return matched[i].Left < matched[j].Left
		}
		return matched[i].Right < matched[j].Right
	})

	inS := make([]bool, totalV)
	for _, v := range mf.SourceSideVertices {
		inS[v] = true
	}

	// König construction from s-t minimum cut: K = (L \ S) U (R n S)
	var leftCover, rightCover []int
	inLeftCover := make([]bool, numLeft)
	inRightCover := make([]bool, numRight)
	for u := 0; u < numLeft; u++ {
		if !inS[leftBase+u] {
			leftCover = append(leftCover, u)
			inLeftCover[u] = true
		}
	}
	for v := 0; v < numRight; v++ {
		if inS[rightBase+v] {
			rightCover = append(rightCover, v)
			inRightCover[v] = true
		}
	}

	coveredOK := true
	for _, p := range cleanPairs {
		if !inLeftCover[p.Left] && !inRightCover[p.Right] {
			coveredOK = false
			break
		}
	}
	coverSize := len(leftCover) + len(rightCover)

	return KonigCoverResult{
		NumLeft:                 numLeft,
		NumRight:                numRight,
		MatchingCardinality:     len(matched),
		MatchedPairs:            matched,
		LeftCoverVertices:       leftCover,
		RightCoverVertices:      rightCover,
		VertexCoverSize:         coverSize,
		KonigDualityVerified:    coverSize == len(matched),
		AllEdgesCoveredVerified: coveredOK,
	}, nil
}

// BuildDinicLayeredNetworkBenchmark constructs a canonical 6-vertex Cormen-Dinitz network
// (optimal max-flow = 23) paired with a 5x5 bipartite König vertex-cover benchmark.
func BuildDinicLayeredNetworkBenchmark() MaxFlowRequest {
	return MaxFlowRequest{
		NumVertices:     6,
		Source:          0,
		Sink:            5,
		CapacityScaling: true,
		Edges: []FlowEdge{
			{From: 0, To: 1, Capacity: 16},
			{From: 0, To: 2, Capacity: 13},
			{From: 1, To: 2, Capacity: 10},
			{From: 2, To: 1, Capacity: 4},
			{From: 1, To: 3, Capacity: 12},
			{From: 3, To: 2, Capacity: 9},
			{From: 2, To: 4, Capacity: 14},
			{From: 4, To: 3, Capacity: 7},
			{From: 3, To: 5, Capacity: 20},
			{From: 4, To: 5, Capacity: 4},
		},
		NumLeft:  5,
		NumRight: 5,
		BipartiteEdges: []BipartitePair{
			{Left: 0, Right: 0}, {Left: 0, Right: 1},
			{Left: 1, Right: 1},
			{Left: 2, Right: 1}, {Left: 2, Right: 2}, {Left: 2, Right: 3},
			{Left: 3, Right: 2}, {Left: 3, Right: 4},
			{Left: 4, Right: 2},
		},
	}
}
