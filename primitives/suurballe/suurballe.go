// Package suurballe implements zero-dependency J. W. Suurballe (1974) and Suurballe-Tarjan (1984)
// O(E + V log V) minimum-total-cost edge-disjoint and internally vertex-disjoint s-t path pairs
// via shortest-path potential reweighting, residual path uncrossing, Menger 1-cut bottleneck
// witness extraction, and greedy-trap / global-optimality verification.
package suurballe

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
)

// DirectedArc represents an indexed directed link From -> To with Weight.
type DirectedArc struct {
	From   int     `json:"from"`
	To     int     `json:"to"`
	Weight float64 `json:"weight"`
}

// DisjointPairRequest configures Suurballe's 1+1 diverse protection routing solver.
type DisjointPairRequest struct {
	NumVertices int           `json:"num_vertices"`
	Source      int           `json:"source"`
	Sink        int           `json:"sink"`
	Mode        string        `json:"mode,omitempty"` // "edge_disjoint" (default) or "vertex_disjoint"
	Edges       []DirectedArc `json:"edges"`
}

// PathRoute describes a single simple directed s -> t path and its original arc indices.
type PathRoute struct {
	Vertices   []int   `json:"vertices"`
	ArcIndices []int   `json:"arc_indices"`
	Cost       float64 `json:"cost"`
}

// DisjointPairResult reports the optimal disjoint path pair (or Menger bottleneck witness if < 2 exist),
// greedy naive-deletion comparison, and formal verification certificates.
type DisjointPairResult struct {
	NumVertices                     int         `json:"num_vertices"`
	NumEdges                        int         `json:"num_edges"`
	Source                          int         `json:"source"`
	Sink                            int         `json:"sink"`
	Mode                            string      `json:"mode"`
	FoundPair                       bool        `json:"found_pair"`
	MaxDisjointPaths                int         `json:"max_disjoint_paths"` // 0, 1, or 2
	PrimaryPath                     PathRoute   `json:"primary_path,omitempty"`
	BackupPath                      PathRoute   `json:"backup_path,omitempty"`
	TotalCost                       float64     `json:"total_cost"`
	FirstShortestPathCost           float64     `json:"first_shortest_path_cost"`
	AugmentingReducedCost           float64     `json:"augmenting_reduced_cost"`
	SharedReversedArcsUncrossed     int         `json:"shared_reversed_arcs_uncrossed"`
	GreedyDeletionFoundPair         bool        `json:"greedy_deletion_found_pair"`
	GreedyDeletionTotalCost         float64     `json:"greedy_deletion_total_cost"`
	MengerSourceSideCut             []int       `json:"menger_source_side_cut,omitempty"`
	MengerCutCapacity               int         `json:"menger_cut_capacity"`
	MaxReducedCostViolation         float64     `json:"max_reduced_cost_violation"`
	ReducedCostsNonNegativeVerified bool        `json:"reduced_costs_non_negative_verified"`
	DisjointnessVerified            bool        `json:"disjointness_verified"`
	PotentialTelescopingVerified    bool        `json:"potential_telescoping_verified"`
	BeatsOrMatchesGreedyVerified    bool        `json:"beats_or_matches_greedy_verified"`
	MengerOrOptimalityVerified      bool        `json:"menger_or_optimality_verified"`
}

type sbHeapItem struct {
	v    int
	dist float64
}

type sbMinHeap []sbHeapItem

func (h sbMinHeap) Len() int           { return len(h) }
func (h sbMinHeap) Less(i, j int) bool { return h[i].dist < h[j].dist }
func (h sbMinHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *sbMinHeap) Push(x any)        { *h = append(*h, x.(sbHeapItem)) }
func (h *sbMinHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

type splitArc struct {
	from    int
	to      int
	weight  float64
	origIdx int // >= 0 for original graph arc, -1 for internal vertex-split arc v_in -> v_out
}

// BuildSuurballeProtectionTrapBenchmark constructs the canonical 6-node Suurballe Trap network:
// shortest path 0->1->2->5 has cost 3, naive deletion of 0->1->2->5 forces backup onto slow ring
// 0->3->4->5 (cost 18, greedy total = 21), whereas Suurballe reverses bridge 1->2 and uncrosses
// into 0->1->5 (cost 5) + 0->2->5 (cost 5) for optimal total cost 10.
func BuildSuurballeProtectionTrapBenchmark() DisjointPairRequest {
	return DisjointPairRequest{
		NumVertices: 6,
		Source:      0,
		Sink:        5,
		Mode:        "vertex_disjoint",
		Edges: []DirectedArc{
			{From: 0, To: 1, Weight: 1.0}, // 0
			{From: 1, To: 2, Weight: 1.0}, // 1 (central trap bridge)
			{From: 2, To: 5, Weight: 1.0}, // 2
			{From: 0, To: 2, Weight: 4.0}, // 3
			{From: 1, To: 5, Weight: 4.0}, // 4
			{From: 0, To: 3, Weight: 6.0}, // 5 (slow fallback ring)
			{From: 3, To: 4, Weight: 6.0}, // 6
			{From: 4, To: 5, Weight: 6.0}, // 7
		},
	}
}

// SolveDisjointPair computes a minimum-total-cost pair of edge-disjoint or internally vertex-disjoint
// directed paths from Source to Sink using Suurballe's reduced-cost uncrossing algorithm.
func SolveDisjointPair(req DisjointPairRequest) (DisjointPairResult, error) {
	if req.NumVertices < 2 {
		return DisjointPairResult{}, errors.New("suurballe: NumVertices must be >= 2")
	}
	if req.Source < 0 || req.Source >= req.NumVertices || req.Sink < 0 || req.Sink >= req.NumVertices || req.Source == req.Sink {
		return DisjointPairResult{}, errors.New("suurballe: Source and Sink must be distinct valid vertices")
	}
	mode := req.Mode
	if mode == "" {
		mode = "edge_disjoint"
	}
	if mode != "edge_disjoint" && mode != "vertex_disjoint" {
		return DisjointPairResult{}, fmt.Errorf("suurballe: unsupported mode %q", mode)
	}
	hasNegWeight := false
	for _, e := range req.Edges {
		if e.From < 0 || e.From >= req.NumVertices || e.To < 0 || e.To >= req.NumVertices ||
			math.IsNaN(e.Weight) || math.IsInf(e.Weight, 0) {
			return DisjointPairResult{}, errors.New("suurballe: invalid edge endpoint or non-finite weight")
		}
		if e.Weight < 0 {
			hasNegWeight = true
		}
	}

	// Build working graph (either original for edge_disjoint, or 2*V split graph for vertex_disjoint).
	var nWork, sWork, tWork int
	var workArcs []splitArc
	if mode == "edge_disjoint" {
		nWork = req.NumVertices
		sWork = req.Source
		tWork = req.Sink
		workArcs = make([]splitArc, 0, len(req.Edges))
		for i, e := range req.Edges {
			if e.From == e.To {
				continue
			}
			workArcs = append(workArcs, splitArc{from: e.From, to: e.To, weight: e.Weight, origIdx: i})
		}
	} else {
		// Vertex v is split into v_in = 2*v and v_out = 2*v + 1.
		nWork = 2 * req.NumVertices
		sWork = 2*req.Source + 1
		tWork = 2 * req.Sink
		workArcs = make([]splitArc, 0, req.NumVertices+len(req.Edges))
		for v := 0; v < req.NumVertices; v++ {
			if v == req.Source || v == req.Sink {
				continue
			}
			workArcs = append(workArcs, splitArc{from: 2 * v, to: 2*v + 1, weight: 0.0, origIdx: -1})
		}
		for i, e := range req.Edges {
			if e.From == e.To {
				continue
			}
			workArcs = append(workArcs, splitArc{from: 2*e.From + 1, to: 2 * e.To, weight: e.Weight, origIdx: i})
		}
	}

	// Step 1: Shortest path distances d[v] from sWork in working graph.
	dist, reach, predArc, negCycle := shortestTreeFromSource(nWork, sWork, workArcs, hasNegWeight)
	if negCycle {
		return DisjointPairResult{}, errors.New("suurballe: negative-weight directed cycle reachable from source")
	}

	res := DisjointPairResult{
		NumVertices: req.NumVertices,
		NumEdges:    len(req.Edges),
		Source:      req.Source,
		Sink:        req.Sink,
		Mode:        mode,
	}

	if !reach[tWork] {
		// 0 s-t paths exist; Menger cut capacity is 0.
		res.FoundPair = false
		res.MaxDisjointPaths = 0
		res.MengerSourceSideCut = extractOriginalCutSet(req.NumVertices, mode, reach)
		res.MengerCutCapacity = 0
		res.ReducedCostsNonNegativeVerified = true
		res.DisjointnessVerified = true
		res.PotentialTelescopingVerified = true
		res.BeatsOrMatchesGreedyVerified = true
		res.MengerOrOptimalityVerified = verifyMengerCutCapacity(nWork, workArcs, reach, 0)
		return res, nil
	}

	// Reconstruct P1 in working graph
	inP1 := make([]bool, len(workArcs))
	for cur := tWork; cur != sWork; {
		aid := predArc[cur]
		inP1[aid] = true
		cur = workArcs[aid].from
	}
	res.FirstShortestPathCost = dist[tWork]

	// Step 2: Build non-negative reduced-cost residual graph G_d over vertices reachable from sWork.
	type resArc struct {
		from      int
		to        int
		redCost   float64
		workArcID int
		isReverse bool
	}
	resAdj := make([][]int, nWork)
	var resArcs []resArc
	maxRedViol := 0.0
	for id, a := range workArcs {
		if !reach[a.from] || !reach[a.to] {
			continue
		}
		rc := a.weight + dist[a.from] - dist[a.to]
		if rc < -maxRedViol {
			maxRedViol = -rc
		}
		if rc < 0 && rc > -1e-11 {
			rc = 0
		}
		if inP1[id] {
			// Reverse arc along P1 with reduced cost 0
			rid := len(resArcs)
			resArcs = append(resArcs, resArc{
				from:      a.to,
				to:        a.from,
				redCost:   0.0,
				workArcID: id,
				isReverse: true,
			})
			resAdj[a.to] = append(resAdj[a.to], rid)
		} else {
			rid := len(resArcs)
			resArcs = append(resArcs, resArc{
				from:      a.from,
				to:        a.to,
				redCost:   rc,
				workArcID: id,
				isReverse: false,
			})
			resAdj[a.from] = append(resAdj[a.from], rid)
		}
	}
	res.MaxReducedCostViolation = maxRedViol
	res.ReducedCostsNonNegativeVerified = maxRedViol <= 1e-10

	// Step 3: Binary-heap Dijkstra in G_d from sWork to tWork.
	dist2 := make([]float64, nWork)
	reach2 := make([]bool, nWork)
	pred2 := make([]int, nWork)
	for i := 0; i < nWork; i++ {
		dist2[i] = math.Inf(1)
		pred2[i] = -1
	}
	dist2[sWork] = 0
	reach2[sWork] = true
	pq := &sbMinHeap{{v: sWork, dist: 0}}
	heap.Init(pq)
	for pq.Len() > 0 {
		top := heap.Pop(pq).(sbHeapItem)
		if top.dist > dist2[top.v]+1e-14 {
			continue
		}
		for _, rid := range resAdj[top.v] {
			ra := resArcs[rid]
			nd := top.dist + ra.redCost
			if !reach2[ra.to] || nd < dist2[ra.to]-1e-13 {
				dist2[ra.to] = nd
				reach2[ra.to] = true
				pred2[ra.to] = rid
				heap.Push(pq, sbHeapItem{v: ra.to, dist: nd})
			}
		}
	}

	if !reach2[tWork] {
		// Only 1 disjoint path exists; reach2 in residual graph defines an exact capacity-1 Menger s-t cut!
		res.FoundPair = false
		res.MaxDisjointPaths = 1
		p1Route := extractSingleRouteFromMask(req, mode, workArcs, inP1, sWork, tWork)
		res.PrimaryPath = p1Route
		res.TotalCost = p1Route.Cost
		res.MengerSourceSideCut = extractOriginalCutSet(req.NumVertices, mode, reach2)
		res.MengerCutCapacity = 1
		res.DisjointnessVerified = true
		res.PotentialTelescopingVerified = true
		res.BeatsOrMatchesGreedyVerified = true
		res.MengerOrOptimalityVerified = verifyMengerCutCapacity(nWork, workArcs, reach2, 1)
		return res, nil
	}

	// Step 4: Uncross P1 (+) Q by symmetric difference of active working arcs.
	active := append([]bool(nil), inP1...)
	uncrossed := 0
	for cur := tWork; cur != sWork; {
		rid := pred2[cur]
		ra := resArcs[rid]
		if ra.isReverse {
			active[ra.workArcID] = false
			uncrossed++
		} else {
			active[ra.workArcID] = true
		}
		cur = ra.from
	}

	// Decompose the 2-unit acyclic flow in `active` into two simple s -> t paths.
	p1, p2, decompOK := decomposeTwoPaths(req, mode, nWork, sWork, tWork, workArcs, active)
	if !decompOK {
		return DisjointPairResult{}, errors.New("suurballe: internal flow decomposition failed")
	}
	if p2.Cost < p1.Cost {
		p1, p2 = p2, p1
	}

	greedyOK, greedyCost := runNaiveGreedyTwoStep(req, mode, hasNegWeight)
	telescopedCost := 2.0*dist[tWork] + dist2[tWork]
	totalCost := p1.Cost + p2.Cost

	res.FoundPair = true
	res.MaxDisjointPaths = 2
	res.PrimaryPath = p1
	res.BackupPath = p2
	res.TotalCost = totalCost
	res.AugmentingReducedCost = dist2[tWork]
	res.SharedReversedArcsUncrossed = uncrossed
	res.GreedyDeletionFoundPair = greedyOK
	res.GreedyDeletionTotalCost = greedyCost
	res.MengerCutCapacity = 2
	res.DisjointnessVerified = verifyRoutePairDisjoint(req, mode, p1, p2)
	res.PotentialTelescopingVerified = math.Abs(totalCost-telescopedCost) <= 1e-9*(1.0+math.Abs(totalCost))
	res.BeatsOrMatchesGreedyVerified = !greedyOK || totalCost <= greedyCost+1e-9

	if len(req.Edges) <= 24 && req.NumVertices <= 14 {
		optOK, optCost := exhaustiveBestDisjointPair(req, mode)
		res.MengerOrOptimalityVerified = optOK && math.Abs(totalCost-optCost) <= 1e-9*(1.0+math.Abs(optCost))
	} else {
		res.MengerOrOptimalityVerified = res.ReducedCostsNonNegativeVerified && res.PotentialTelescopingVerified
	}
	return res, nil
}

func shortestTreeFromSource(n, src int, arcs []splitArc, useBellmanFord bool) (dist []float64, reach []bool, pred []int, negCycle bool) {
	dist = make([]float64, n)
	reach = make([]bool, n)
	pred = make([]int, n)
	for i := 0; i < n; i++ {
		dist[i] = math.Inf(1)
		pred[i] = -1
	}
	dist[src] = 0
	reach[src] = true

	if !useBellmanFord {
		adj := make([][]int, n)
		for id, a := range arcs {
			adj[a.from] = append(adj[a.from], id)
		}
		pq := &sbMinHeap{{v: src, dist: 0}}
		heap.Init(pq)
		for pq.Len() > 0 {
			top := heap.Pop(pq).(sbHeapItem)
			if top.dist > dist[top.v]+1e-14 {
				continue
			}
			for _, id := range adj[top.v] {
				a := arcs[id]
				nd := top.dist + a.weight
				if !reach[a.to] || nd < dist[a.to]-1e-13 {
					dist[a.to] = nd
					reach[a.to] = true
					pred[a.to] = id
					heap.Push(pq, sbHeapItem{v: a.to, dist: nd})
				}
			}
		}
		return dist, reach, pred, false
	}

	for pass := 0; pass < n; pass++ {
		changed := false
		for id, a := range arcs {
			if !reach[a.from] {
				continue
			}
			nd := dist[a.from] + a.weight
			if !reach[a.to] || nd < dist[a.to]-1e-12 {
				dist[a.to] = nd
				reach[a.to] = true
				pred[a.to] = id
				changed = true
				if pass == n-1 {
					return nil, nil, nil, true
				}
			}
		}
		if !changed {
			break
		}
	}
	return dist, reach, pred, false
}

func decomposeTwoPaths(req DisjointPairRequest, mode string, nWork, sWork, tWork int, workArcs []splitArc, active []bool) (PathRoute, PathRoute, bool) {
	used := make([]bool, len(workArcs))
	adj := make([][]int, nWork)
	for id, a := range workArcs {
		if active[id] {
			adj[a.from] = append(adj[a.from], id)
		}
	}

	extractOne := func() (PathRoute, bool) {
		// Peel a simple sWork -> tWork walk using BFS/parent pointers to automatically bypass any 0-cost cycle
		visited := make([]bool, nWork)
		parentArc := make([]int, nWork)
		for i := range parentArc {
			parentArc[i] = -1
		}
		queue := []int{sWork}
		visited[sWork] = true
		for len(queue) > 0 && !visited[tWork] {
			u := queue[0]
			queue = queue[1:]
			for _, id := range adj[u] {
				if used[id] {
					continue
				}
				v := workArcs[id].to
				if !visited[v] {
					visited[v] = true
					parentArc[v] = id
					queue = append(queue, v)
				}
			}
		}
		if !visited[tWork] {
			return PathRoute{}, false
		}
		var revWork []int
		for cur := tWork; cur != sWork; {
			id := parentArc[cur]
			used[id] = true
			revWork = append(revWork, id)
			cur = workArcs[id].from
		}
		verts := []int{req.Source}
		var origArcs []int
		cost := 0.0
		for i := len(revWork) - 1; i >= 0; i-- {
			wa := workArcs[revWork[i]]
			if wa.origIdx >= 0 {
				origArcs = append(origArcs, wa.origIdx)
				verts = append(verts, req.Edges[wa.origIdx].To)
				cost += req.Edges[wa.origIdx].Weight
			} else if mode == "edge_disjoint" {
				verts = append(verts, wa.to)
			}
		}
		return PathRoute{Vertices: verts, ArcIndices: origArcs, Cost: cost}, true
	}

	r1, ok1 := extractOne()
	if !ok1 {
		return PathRoute{}, PathRoute{}, false
	}
	r2, ok2 := extractOne()
	if !ok2 {
		return PathRoute{}, PathRoute{}, false
	}
	return r1, r2, true
}

func extractSingleRouteFromMask(req DisjointPairRequest, _ string, workArcs []splitArc, mask []bool, sWork, tWork int) PathRoute {
	nextArc := make(map[int]int)
	for id, on := range mask {
		if on {
			nextArc[workArcs[id].from] = id
		}
	}
	verts := []int{req.Source}
	var origArcs []int
	cost := 0.0
	for cur := sWork; cur != tWork; {
		id, ok := nextArc[cur]
		if !ok {
			break
		}
		wa := workArcs[id]
		if wa.origIdx >= 0 {
			origArcs = append(origArcs, wa.origIdx)
			verts = append(verts, req.Edges[wa.origIdx].To)
			cost += req.Edges[wa.origIdx].Weight
		}
		cur = wa.to
	}
	return PathRoute{Vertices: verts, ArcIndices: origArcs, Cost: cost}
}

func extractOriginalCutSet(numVerts int, mode string, reachWork []bool) []int {
	var cut []int
	for v := 0; v < numVerts; v++ {
		if mode == "edge_disjoint" {
			if reachWork[v] {
				cut = append(cut, v)
			}
		} else {
			if reachWork[2*v+1] {
				cut = append(cut, v)
			}
		}
	}
	return cut
}

func verifyMengerCutCapacity(_ int, workArcs []splitArc, inS []bool, expectedCap int) bool {
	crossing := 0
	for _, a := range workArcs {
		if inS[a.from] && !inS[a.to] {
			crossing++
		}
	}
	return crossing == expectedCap
}

func verifyRoutePairDisjoint(req DisjointPairRequest, mode string, p1, p2 PathRoute) bool {
	checkOne := func(p PathRoute) bool {
		if len(p.Vertices) < 2 || len(p.ArcIndices) != len(p.Vertices)-1 {
			return false
		}
		if p.Vertices[0] != req.Source || p.Vertices[len(p.Vertices)-1] != req.Sink {
			return false
		}
		seenV := make(map[int]bool, len(p.Vertices))
		seenV[p.Vertices[0]] = true
		sum := 0.0
		for i, aid := range p.ArcIndices {
			if aid < 0 || aid >= len(req.Edges) {
				return false
			}
			e := req.Edges[aid]
			if e.From != p.Vertices[i] || e.To != p.Vertices[i+1] || seenV[e.To] {
				return false
			}
			seenV[e.To] = true
			sum += e.Weight
		}
		return math.Abs(sum-p.Cost) <= 1e-10*(1.0+math.Abs(sum))
	}
	if !checkOne(p1) || !checkOne(p2) {
		return false
	}
	usedArc := make(map[int]bool, len(p1.ArcIndices))
	for _, aid := range p1.ArcIndices {
		usedArc[aid] = true
	}
	for _, aid := range p2.ArcIndices {
		if usedArc[aid] {
			return false
		}
	}
	if mode == "vertex_disjoint" {
		usedV := make(map[int]bool, len(p1.Vertices))
		for _, v := range p1.Vertices[1 : len(p1.Vertices)-1] {
			usedV[v] = true
		}
		for _, v := range p2.Vertices[1 : len(p2.Vertices)-1] {
			if usedV[v] {
				return false
			}
		}
	}
	return true
}

func runNaiveGreedyTwoStep(req DisjointPairRequest, mode string, useBF bool) (bool, float64) {
	arcs1 := make([]splitArc, len(req.Edges))
	for i, e := range req.Edges {
		arcs1[i] = splitArc{from: e.From, to: e.To, weight: e.Weight, origIdx: i}
	}
	d1, r1, p1, neg := shortestTreeFromSource(req.NumVertices, req.Source, arcs1, useBF)
	if neg || !r1[req.Sink] {
		return false, 0
	}
	blockedArc := make([]bool, len(req.Edges))
	blockedV := make([]bool, req.NumVertices)
	for cur := req.Sink; cur != req.Source; {
		aid := p1[cur]
		blockedArc[aid] = true
		prev := arcs1[aid].from
		if prev != req.Source {
			blockedV[prev] = true
		}
		cur = prev
	}
	var arcs2 []splitArc
	for i, e := range req.Edges {
		if blockedArc[i] {
			continue
		}
		if mode == "vertex_disjoint" && (blockedV[e.From] || blockedV[e.To]) {
			continue
		}
		arcs2 = append(arcs2, splitArc{from: e.From, to: e.To, weight: e.Weight, origIdx: i})
	}
	d2, r2, _, neg2 := shortestTreeFromSource(req.NumVertices, req.Source, arcs2, useBF)
	if neg2 || !r2[req.Sink] {
		return false, 0
	}
	return true, d1[req.Sink] + d2[req.Sink]
}

func exhaustiveBestDisjointPair(req DisjointPairRequest, mode string) (bool, float64) {
	adj := make([][]int, req.NumVertices)
	for i, e := range req.Edges {
		if e.From != e.To {
			adj[e.From] = append(adj[e.From], i)
		}
	}
	type simplePath struct {
		arcMask uint64
		vMask   uint64
		cost    float64
	}
	var paths []simplePath
	var dfs func(u int, vVisited uint64, aMask uint64, vInternal uint64, cost float64)
	dfs = func(u int, vVisited uint64, aMask uint64, vInternal uint64, cost float64) {
		if u == req.Sink {
			paths = append(paths, simplePath{arcMask: aMask, vMask: vInternal, cost: cost})
			return
		}
		for _, aid := range adj[u] {
			v := req.Edges[aid].To
			if (vVisited & (uint64(1) << uint(v))) != 0 {
				continue
			}
			nextInternal := vInternal
			if v != req.Sink {
				nextInternal |= uint64(1) << uint(v)
			}
			dfs(v, vVisited|(uint64(1)<<uint(v)), aMask|(uint64(1)<<uint(aid)), nextInternal, cost+req.Edges[aid].Weight)
		}
	}
	dfs(req.Source, uint64(1)<<uint(req.Source), 0, 0, 0)

	best := math.Inf(1)
	found := false
	for i := 0; i < len(paths); i++ {
		for j := i + 1; j < len(paths); j++ {
			if (paths[i].arcMask & paths[j].arcMask) != 0 {
				continue
			}
			if mode == "vertex_disjoint" && (paths[i].vMask&paths[j].vMask) != 0 {
				continue
			}
			if c := paths[i].cost + paths[j].cost; c < best {
				best = c
				found = true
			}
		}
	}
	return found, best
}
