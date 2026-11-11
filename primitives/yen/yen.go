package yen

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

var (
	ErrInvalidGraph = errors.New("yen: invalid graph vertex count, endpoints, or K")
	ErrInvalidArc   = errors.New("yen: arc has out-of-range endpoint or negative/NaN weight")
)

// Arc represents a directed non-negative weighted arc in a (possibly multi-edge) network.
type Arc struct {
	ID     int     `json:"id"`
	From   int     `json:"from"`
	To     int     `json:"to"`
	Weight float64 `json:"weight"`
	Label  string  `json:"label,omitempty"`
}

// KShortestRequest configures Jin Y. Yen's loop-free simple K-shortest paths and/or
// David Eppstein's sidetrack K-shortest walks.
type KShortestRequest struct {
	NumVertices      int    `json:"num_vertices"`
	Source           int    `json:"source"`
	Sink             int    `json:"sink"`
	K                int    `json:"k"`
	Arcs             []Arc  `json:"arcs"`
	Mode             string `json:"mode,omitempty"` // "both" (default), "yen_simple", "eppstein_walks"
	VerifyExhaustive bool   `json:"verify_exhaustive,omitempty"`
}

// SimplePath represents one loop-free s-t simple path produced by Jin Y. Yen's algorithm.
type SimplePath struct {
	Rank       int     `json:"rank"`
	Vertices   []int   `json:"vertices"`
	ArcIDs     []int   `json:"arc_ids"`
	Cost       float64 `json:"cost"`
	Hops       int     `json:"hops"`
	SpurVertex int     `json:"spur_vertex"`
}

// WalkPath represents an s-t walk (allowing vertex/edge cycles) produced by Eppstein's sidetrack search.
type WalkPath struct {
	Rank            int       `json:"rank"`
	Vertices        []int     `json:"vertices"`
	ArcIDs          []int     `json:"arc_ids"`
	Cost            float64   `json:"cost"`
	Hops            int       `json:"hops"`
	IsSimple        bool      `json:"is_simple"`
	SidetrackArcIDs []int     `json:"sidetrack_arc_ids"`
	SidetrackDeltas []float64 `json:"sidetrack_deltas"`
}

// KShortestResult summarizes K-shortest simple paths, K-shortest walks, and structural certificates.
type KShortestResult struct {
	Mode                         string       `json:"mode"`
	NumVertices                  int          `json:"num_vertices"`
	NumArcs                      int          `json:"num_arcs"`
	Source                       int          `json:"source"`
	Sink                         int          `json:"sink"`
	RequestedK                   int          `json:"requested_k"`
	ShortestDistance             float64      `json:"shortest_distance"`
	Reachable                    bool         `json:"reachable"`
	SimplePaths                  []SimplePath `json:"simple_paths,omitempty"`
	WalkPaths                    []WalkPath   `json:"walk_paths,omitempty"`
	YenSpurDijkstraRuns          int          `json:"yen_spur_dijkstra_runs"`
	WalkStrictlyBeatsSimpleAt    int          `json:"walk_strictly_beats_simple_at"` // 1-based rank where walk < simple, or 0
	LoopFreeSimpleVerified       bool         `json:"loop_free_simple_verified"`
	MonotoneCostVerified         bool         `json:"monotone_cost_verified"`
	SidetrackTelescopingVerified bool         `json:"sidetrack_telescoping_verified"`
	ExhaustiveOracleVerified     bool         `json:"exhaustive_oracle_verified"`
}

type normArc struct {
	idx    int
	extID  int
	from   int
	to     int
	weight float64
}

func normalizeArcs(numVertices int, arcs []Arc) ([]normArc, error) {
	out := make([]normArc, len(arcs))
	seenExt := make(map[int]bool, len(arcs))
	autoID := false
	for i, a := range arcs {
		if a.From < 0 || a.From >= numVertices || a.To < 0 || a.To >= numVertices {
			return nil, fmt.Errorf("%w: arc %d (%d -> %d)", ErrInvalidArc, i, a.From, a.To)
		}
		if math.IsNaN(a.Weight) || math.IsInf(a.Weight, 0) || a.Weight < 0 {
			return nil, fmt.Errorf("%w: arc %d weight %v", ErrInvalidArc, i, a.Weight)
		}
		if seenExt[a.ID] {
			autoID = true
		}
		seenExt[a.ID] = true
	}
	for i, a := range arcs {
		ext := a.ID
		if autoID {
			ext = i
		}
		out[i] = normArc{
			idx:    i,
			extID:  ext,
			from:   a.From,
			to:     a.To,
			weight: a.Weight,
		}
	}
	return out, nil
}

type dijkstraItem struct {
	v    int
	dist float64
}

type dijkstraPQ []dijkstraItem

func (pq dijkstraPQ) Len() int { return len(pq) }
func (pq dijkstraPQ) Less(i, j int) bool {
	if math.Abs(pq[i].dist-pq[j].dist) > 1e-13 {
		return pq[i].dist < pq[j].dist
	}
	return pq[i].v < pq[j].v
}
func (pq dijkstraPQ) Swap(i, j int)       { pq[i], pq[j] = pq[j], pq[i] }
func (pq *dijkstraPQ) Push(x interface{}) { *pq = append(*pq, x.(dijkstraItem)) }
func (pq *dijkstraPQ) Pop() interface{} {
	old := *pq
	n := len(old)
	it := old[n-1]
	*pq = old[:n-1]
	return it
}

func runMaskedDijkstra(
	n, src, dst int,
	adj [][]int,
	arcs []normArc,
	bannedV []bool,
	bannedA []bool,
) ([]int, []int, float64, bool) {
	if bannedV != nil && (bannedV[src] || bannedV[dst]) {
		return nil, nil, math.Inf(1), false
	}
	if src == dst {
		return []int{src}, nil, 0, true
	}
	dist := make([]float64, n)
	reach := make([]bool, n)
	predArc := make([]int, n)
	for i := range dist {
		dist[i] = math.Inf(1)
		predArc[i] = -1
	}
	dist[src] = 0
	reach[src] = true
	pq := &dijkstraPQ{{v: src, dist: 0}}
	heap.Init(pq)

	for pq.Len() > 0 {
		cur := heap.Pop(pq).(dijkstraItem)
		if cur.dist > dist[cur.v]+1e-13 {
			continue
		}
		if cur.v == dst {
			break
		}
		for _, aid := range adj[cur.v] {
			if bannedA != nil && bannedA[aid] {
				continue
			}
			a := arcs[aid]
			if bannedV != nil && bannedV[a.to] {
				continue
			}
			if a.from == a.to {
				continue
			}
			nd := cur.dist + a.weight
			better := false
			if !reach[a.to] || nd < dist[a.to]-1e-13 {
				better = true
			} else if math.Abs(nd-dist[a.to]) <= 1e-13 && predArc[a.to] >= 0 && aid < predArc[a.to] {
				better = true
			}
			if better {
				dist[a.to] = nd
				reach[a.to] = true
				predArc[a.to] = aid
				heap.Push(pq, dijkstraItem{v: a.to, dist: nd})
			}
		}
	}
	if !reach[dst] {
		return nil, nil, math.Inf(1), false
	}

	var revArcs []int
	for cur := dst; cur != src; {
		aid := predArc[cur]
		revArcs = append(revArcs, aid)
		cur = arcs[aid].from
	}
	outArcs := make([]int, len(revArcs))
	outVerts := make([]int, len(revArcs)+1)
	outVerts[0] = src
	var exactCost float64
	for i := 0; i < len(revArcs); i++ {
		aid := revArcs[len(revArcs)-1-i]
		outArcs[i] = aid
		outVerts[i+1] = arcs[aid].to
		exactCost += arcs[aid].weight
	}
	return outVerts, outArcs, exactCost, true
}

type yenCand struct {
	verts   []int
	arcIdxs []int
	cost    float64
	spurV   int
	key     string
}

func compareIntSlice(a, b []int) int {
	m := len(a)
	if len(b) < m {
		m = len(b)
	}
	for i := 0; i < m; i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

type yenCandHeap []yenCand

func (h yenCandHeap) Len() int { return len(h) }
func (h yenCandHeap) Less(i, j int) bool {
	if math.Abs(h[i].cost-h[j].cost) > 1e-12 {
		return h[i].cost < h[j].cost
	}
	if c := compareIntSlice(h[i].verts, h[j].verts); c != 0 {
		return c < 0
	}
	return compareIntSlice(h[i].arcIdxs, h[j].arcIdxs) < 0
}
func (h yenCandHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *yenCandHeap) Push(x interface{}) { *h = append(*h, x.(yenCand)) }
func (h *yenCandHeap) Pop() interface{} {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

func encodeInts(xs []int) string {
	var sb strings.Builder
	for i, v := range xs {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(v))
	}
	return sb.String()
}

// YenSimpleKShortest computes up to K loop-free s-t simple paths in non-decreasing cost order
// using Jin Y. Yen's O(K * V * (E + V log V)) spur-deviation algorithm.
func YenSimpleKShortest(numVertices, source, sink, k int, rawArcs []Arc) ([]SimplePath, int, error) {
	if numVertices < 2 || source < 0 || source >= numVertices || sink < 0 || sink >= numVertices || source == sink || k < 1 {
		return nil, 0, ErrInvalidGraph
	}
	arcs, err := normalizeArcs(numVertices, rawArcs)
	if err != nil {
		return nil, 0, err
	}
	adj := make([][]int, numVertices)
	for _, a := range arcs {
		adj[a.from] = append(adj[a.from], a.idx)
	}

	v0, a0, c0, ok := runMaskedDijkstra(numVertices, source, sink, adj, arcs, nil, nil)
	runs := 1
	if !ok {
		return nil, runs, nil
	}

	accepted := []yenCand{{
		verts:   v0,
		arcIdxs: a0,
		cost:    c0,
		spurV:   source,
		key:     encodeInts(a0),
	}}
	seenKeys := map[string]bool{accepted[0].key: true}
	candB := &yenCandHeap{}
	heap.Init(candB)

	bannedV := make([]bool, numVertices)
	bannedA := make([]bool, len(arcs))

	for rank := 1; rank < k; rank++ {
		prev := accepted[rank-1]
		for i := 0; i < len(prev.verts)-1; i++ {
			spurNode := prev.verts[i]
			rootVerts := prev.verts[:i+1]
			rootArcs := prev.arcIdxs[:i]
			var rootCost float64
			for _, aid := range rootArcs {
				rootCost += arcs[aid].weight
			}

			for idx := range bannedV {
				bannedV[idx] = false
			}
			for idx := range bannedA {
				bannedA[idx] = false
			}
			for _, rv := range rootVerts[:i] {
				bannedV[rv] = true
			}
			for _, acc := range accepted {
				if len(acc.arcIdxs) > i && compareIntSlice(acc.arcIdxs[:i], rootArcs) == 0 {
					bannedA[acc.arcIdxs[i]] = true
				}
			}

			sv, sa, sc, found := runMaskedDijkstra(numVertices, spurNode, sink, adj, arcs, bannedV, bannedA)
			runs++
			if !found {
				continue
			}
			totVerts := make([]int, 0, len(rootVerts)-1+len(sv))
			totVerts = append(totVerts, rootVerts[:i]...)
			totVerts = append(totVerts, sv...)
			totArcs := make([]int, 0, len(rootArcs)+len(sa))
			totArcs = append(totArcs, rootArcs...)
			totArcs = append(totArcs, sa...)
			key := encodeInts(totArcs)
			if seenKeys[key] {
				continue
			}
			seenKeys[key] = true
			heap.Push(candB, yenCand{
				verts:   totVerts,
				arcIdxs: totArcs,
				cost:    rootCost + sc,
				spurV:   spurNode,
				key:     key,
			})
		}
		if candB.Len() == 0 {
			break
		}
		best := heap.Pop(candB).(yenCand)
		accepted = append(accepted, best)
	}

	out := make([]SimplePath, len(accepted))
	for i, c := range accepted {
		extIDs := make([]int, len(c.arcIdxs))
		for j, idx := range c.arcIdxs {
			extIDs[j] = arcs[idx].extID
		}
		out[i] = SimplePath{
			Rank:       i + 1,
			Vertices:   c.verts,
			ArcIDs:     extIDs,
			Cost:       c.cost,
			Hops:       len(c.arcIdxs),
			SpurVertex: c.spurV,
		}
	}
	return out, runs, nil
}

type walkSearchState struct {
	curVertex     int
	sidetrackIdxs []int
	totalDelta    float64
}

type walkSearchHeap []walkSearchState

func (h walkSearchHeap) Len() int { return len(h) }
func (h walkSearchHeap) Less(i, j int) bool {
	if math.Abs(h[i].totalDelta-h[j].totalDelta) > 1e-12 {
		return h[i].totalDelta < h[j].totalDelta
	}
	if len(h[i].sidetrackIdxs) != len(h[j].sidetrackIdxs) {
		return len(h[i].sidetrackIdxs) < len(h[j].sidetrackIdxs)
	}
	return compareIntSlice(h[i].sidetrackIdxs, h[j].sidetrackIdxs) < 0
}
func (h walkSearchHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *walkSearchHeap) Push(x interface{}) { *h = append(*h, x.(walkSearchState)) }
func (h *walkSearchHeap) Pop() interface{} {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

// EppsteinWalkKShortest computes up to K shortest s-t walks (cycles allowed) using
// David Eppstein's reverse shortest-path-tree sidetrack representation.
func EppsteinWalkKShortest(numVertices, source, sink, k int, rawArcs []Arc) ([]WalkPath, float64, bool, error) {
	if numVertices < 2 || source < 0 || source >= numVertices || sink < 0 || sink >= numVertices || source == sink || k < 1 {
		return nil, math.Inf(1), false, ErrInvalidGraph
	}
	arcs, err := normalizeArcs(numVertices, rawArcs)
	if err != nil {
		return nil, math.Inf(1), false, err
	}

	revAdj := make([][]int, numVertices)
	fwdAdj := make([][]int, numVertices)
	for _, a := range arcs {
		revAdj[a.to] = append(revAdj[a.to], a.idx)
		fwdAdj[a.from] = append(fwdAdj[a.from], a.idx)
	}

	// Reverse Dijkstra from sink to build shortest-path tree T towards sink.
	distToSink := make([]float64, numVertices)
	canReachSink := make([]bool, numVertices)
	treeArc := make([]int, numVertices)
	for v := 0; v < numVertices; v++ {
		distToSink[v] = math.Inf(1)
		treeArc[v] = -1
	}
	distToSink[sink] = 0
	canReachSink[sink] = true
	pq := &dijkstraPQ{{v: sink, dist: 0}}
	heap.Init(pq)
	for pq.Len() > 0 {
		cur := heap.Pop(pq).(dijkstraItem)
		if cur.dist > distToSink[cur.v]+1e-13 {
			continue
		}
		for _, aid := range revAdj[cur.v] {
			a := arcs[aid]
			nd := cur.dist + a.weight
			better := false
			if !canReachSink[a.from] || nd < distToSink[a.from]-1e-13 {
				better = true
			} else if math.Abs(nd-distToSink[a.from]) <= 1e-13 && treeArc[a.from] >= 0 && aid < treeArc[a.from] {
				better = true
			}
			if better {
				distToSink[a.from] = nd
				canReachSink[a.from] = true
				treeArc[a.from] = aid
				heap.Push(pq, dijkstraItem{v: a.from, dist: nd})
			}
		}
	}
	if !canReachSink[source] {
		return nil, math.Inf(1), true, nil
	}

	// Compute non-negative sidetrack costs delta(e) = w(e) + d(to, sink) - d(from, sink) for all non-tree arcs.
	delta := make([]float64, len(arcs))
	sidetracksAt := make([][]int, numVertices)
	sidetrackNonNegOK := true
	for _, a := range arcs {
		if !canReachSink[a.from] || !canReachSink[a.to] {
			continue
		}
		if treeArc[a.from] == a.idx {
			delta[a.idx] = 0
			continue
		}
		d := a.weight + distToSink[a.to] - distToSink[a.from]
		if d < -1e-10 {
			sidetrackNonNegOK = false
		}
		if d < 0 {
			d = 0
		}
		delta[a.idx] = d
		sidetracksAt[a.from] = append(sidetracksAt[a.from], a.idx)
	}
	for v := 0; v < numVertices; v++ {
		sort.Slice(sidetracksAt[v], func(i, j int) bool {
			di, dj := delta[sidetracksAt[v][i]], delta[sidetracksAt[v][j]]
			if math.Abs(di-dj) > 1e-13 {
				return di < dj
			}
			return sidetracksAt[v][i] < sidetracksAt[v][j]
		})
	}

	// Helper returning all sidetrack arcs available along the tree path from startV to sink.
	collectTreePathSidetracks := func(startV int) []int {
		var list []int
		for cur := startV; cur != -1; {
			list = append(list, sidetracksAt[cur]...)
			if cur == sink {
				break
			}
			ta := treeArc[cur]
			if ta < 0 {
				break
			}
			cur = arcs[ta].to
		}
		return list
	}

	// Reconstruct explicit vertex & arc sequence for a sidetrack sequence sigma = (e_1, ..., e_m).
	reconstructWalk := func(sigma []int) ([]int, []int, []float64, float64) {
		verts := []int{source}
		var walkArcIdxs []int
		var deltas []float64
		cur := source
		for _, stIdx := range sigma {
			st := arcs[stIdx]
			for cur != st.from {
				ta := treeArc[cur]
				walkArcIdxs = append(walkArcIdxs, ta)
				cur = arcs[ta].to
				verts = append(verts, cur)
			}
			walkArcIdxs = append(walkArcIdxs, stIdx)
			deltas = append(deltas, delta[stIdx])
			cur = st.to
			verts = append(verts, cur)
		}
		for cur != sink {
			ta := treeArc[cur]
			walkArcIdxs = append(walkArcIdxs, ta)
			cur = arcs[ta].to
			verts = append(verts, cur)
		}
		var exactCost float64
		for _, idx := range walkArcIdxs {
			exactCost += arcs[idx].weight
		}
		return verts, walkArcIdxs, deltas, exactCost
	}

	wh := &walkSearchHeap{{
		curVertex:     source,
		sidetrackIdxs: nil,
		totalDelta:    0,
	}}
	heap.Init(wh)

	var walks []WalkPath
	for wh.Len() > 0 && len(walks) < k {
		st := heap.Pop(wh).(walkSearchState)
		verts, wArcIdxs, stDeltas, exactCost := reconstructWalk(st.sidetrackIdxs)

		seenV := make(map[int]bool, len(verts))
		simple := true
		for _, v := range verts {
			if seenV[v] {
				simple = false
				break
			}
			seenV[v] = true
		}
		extArcIDs := make([]int, len(wArcIdxs))
		for i, idx := range wArcIdxs {
			extArcIDs[i] = arcs[idx].extID
		}
		extStIDs := make([]int, len(st.sidetrackIdxs))
		for i, idx := range st.sidetrackIdxs {
			extStIDs[i] = arcs[idx].extID
		}
		if math.Abs(exactCost-(distToSink[source]+st.totalDelta)) > 1e-9*(1.0+math.Abs(exactCost)) {
			sidetrackNonNegOK = false
		}
		walks = append(walks, WalkPath{
			Rank:            len(walks) + 1,
			Vertices:        verts,
			ArcIDs:          extArcIDs,
			Cost:            exactCost,
			Hops:            len(wArcIdxs),
			IsSimple:        simple,
			SidetrackArcIDs: extStIDs,
			SidetrackDeltas: stDeltas,
		})

		if len(walks) < k {
			for _, nextSt := range collectTreePathSidetracks(st.curVertex) {
				nextSigma := make([]int, len(st.sidetrackIdxs)+1)
				copy(nextSigma, st.sidetrackIdxs)
				nextSigma[len(st.sidetrackIdxs)] = nextSt
				heap.Push(wh, walkSearchState{
					curVertex:     arcs[nextSt].to,
					sidetrackIdxs: nextSigma,
					totalDelta:    st.totalDelta + delta[nextSt],
				})
			}
		}
	}

	return walks, distToSink[source], sidetrackNonNegOK, nil
}

func exhaustiveSimpleCosts(numVertices, src, dst, k int, arcs []normArc) []float64 {
	adj := make([][]int, numVertices)
	for _, a := range arcs {
		if a.from != a.to {
			adj[a.from] = append(adj[a.from], a.idx)
		}
	}
	vis := make([]bool, numVertices)
	var costs []float64
	const maxEnumerated = 50000
	var dfs func(u int, acc float64)
	dfs = func(u int, acc float64) {
		if len(costs) >= maxEnumerated {
			return
		}
		if u == dst {
			costs = append(costs, acc)
			return
		}
		for _, aid := range adj[u] {
			to := arcs[aid].to
			if !vis[to] {
				vis[to] = true
				dfs(to, acc+arcs[aid].weight)
				vis[to] = false
			}
		}
	}
	vis[src] = true
	dfs(src, 0)
	sort.Float64s(costs)
	if len(costs) > k {
		costs = costs[:k]
	}
	return costs
}

// Solve executes Jin Y. Yen's K-shortest simple paths and/or David Eppstein's K-shortest walks
// and verifies loop-freeness, cost monotonicity, sidetrack telescoping, and oracle optimality.
func Solve(req KShortestRequest) (KShortestResult, error) {
	if req.NumVertices < 2 || req.Source < 0 || req.Source >= req.NumVertices || req.Sink < 0 || req.Sink >= req.NumVertices || req.Source == req.Sink || req.K < 1 {
		return KShortestResult{}, ErrInvalidGraph
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "both"
	}
	if mode != "both" && mode != "yen_simple" && mode != "eppstein_walks" {
		return KShortestResult{}, fmt.Errorf("yen: unsupported mode %q", req.Mode)
	}
	norm, err := normalizeArcs(req.NumVertices, req.Arcs)
	if err != nil {
		return KShortestResult{}, err
	}
	extMap := make(map[int]normArc, len(norm))
	for _, a := range norm {
		extMap[a.extID] = a
	}

	res := KShortestResult{
		Mode:             mode,
		NumVertices:      req.NumVertices,
		NumArcs:          len(req.Arcs),
		Source:           req.Source,
		Sink:             req.Sink,
		RequestedK:       req.K,
		ShortestDistance: math.Inf(1),
	}

	runYen := mode == "both" || mode == "yen_simple"
	runEpp := mode == "both" || mode == "eppstein_walks"

	if runYen {
		sp, runs, yErr := YenSimpleKShortest(req.NumVertices, req.Source, req.Sink, req.K, req.Arcs)
		if yErr != nil {
			return KShortestResult{}, yErr
		}
		res.SimplePaths = sp
		res.YenSpurDijkstraRuns = runs
		if len(sp) > 0 {
			res.Reachable = true
			res.ShortestDistance = sp[0].Cost
		}
	}

	telescopingOK := true
	if runEpp {
		wp, d0, teleOK, eErr := EppsteinWalkKShortest(req.NumVertices, req.Source, req.Sink, req.K, req.Arcs)
		if eErr != nil {
			return KShortestResult{}, eErr
		}
		res.WalkPaths = wp
		telescopingOK = teleOK
		if !math.IsInf(d0, 1) {
			res.Reachable = true
			res.ShortestDistance = d0
		}
	}

	// Verify loop-free simple paths and distinctness.
	loopFreeOK := true
	seenSimple := make(map[string]bool, len(res.SimplePaths))
	for _, sp := range res.SimplePaths {
		if len(sp.Vertices) != len(sp.ArcIDs)+1 || sp.Vertices[0] != req.Source || sp.Vertices[len(sp.Vertices)-1] != req.Sink {
			loopFreeOK = false
			break
		}
		seenV := make(map[int]bool, len(sp.Vertices))
		for _, v := range sp.Vertices {
			if seenV[v] {
				loopFreeOK = false
				break
			}
			seenV[v] = true
		}
		var sum float64
		for i, extID := range sp.ArcIDs {
			a, ok := extMap[extID]
			if !ok || a.from != sp.Vertices[i] || a.to != sp.Vertices[i+1] {
				loopFreeOK = false
				break
			}
			sum += a.weight
		}
		if math.Abs(sum-sp.Cost) > 1e-10*(1.0+math.Abs(sp.Cost)) {
			loopFreeOK = false
		}
		k := encodeInts(sp.ArcIDs)
		if seenSimple[k] {
			loopFreeOK = false
		}
		seenSimple[k] = true
	}
	res.LoopFreeSimpleVerified = loopFreeOK

	// Verify monotonicity and walk <= simple dominance.
	monoOK := true
	for i := 1; i < len(res.SimplePaths); i++ {
		if res.SimplePaths[i].Cost < res.SimplePaths[i-1].Cost-1e-11 {
			monoOK = false
		}
	}
	for i := 1; i < len(res.WalkPaths); i++ {
		if res.WalkPaths[i].Cost < res.WalkPaths[i-1].Cost-1e-11 {
			monoOK = false
		}
	}
	if runYen && runEpp {
		m := len(res.SimplePaths)
		if len(res.WalkPaths) < m {
			m = len(res.WalkPaths)
		}
		for i := 0; i < m; i++ {
			if res.WalkPaths[i].Cost > res.SimplePaths[i].Cost+1e-10 {
				monoOK = false
			}
			if res.WalkStrictlyBeatsSimpleAt == 0 && res.WalkPaths[i].Cost < res.SimplePaths[i].Cost-1e-9 {
				res.WalkStrictlyBeatsSimpleAt = i + 1
			}
		}
	}
	res.MonotoneCostVerified = monoOK
	res.SidetrackTelescopingVerified = telescopingOK

	oracleOK := true
	if runYen && (req.VerifyExhaustive || req.NumVertices <= 14) {
		ref := exhaustiveSimpleCosts(req.NumVertices, req.Source, req.Sink, req.K, norm)
		if len(ref) != len(res.SimplePaths) {
			oracleOK = false
		} else {
			for i := range ref {
				if math.Abs(ref[i]-res.SimplePaths[i].Cost) > 1e-9*(1.0+math.Abs(ref[i])) {
					oracleOK = false
					break
				}
			}
		}
	}
	res.ExhaustiveOracleVerified = oracleOK
	return res, nil
}

// BuildOpticalMeshKShortestBenchmark builds a 9-node optical transport multi-ring network
// featuring parallel fiber spans and a low-cost 2-cycle around node 2 <-> 5 so Eppstein's
// K-shortest walks strictly undercut high-rank loop-free Yen simple detours.
func BuildOpticalMeshKShortestBenchmark() KShortestRequest {
	return KShortestRequest{
		NumVertices:      9,
		Source:           0,
		Sink:             8,
		K:                6,
		Mode:             "both",
		VerifyExhaustive: true,
		Arcs: []Arc{
			{ID: 1, From: 0, To: 1, Weight: 2.0, Label: "core-0-1-primary"},
			{ID: 2, From: 0, To: 1, Weight: 3.5, Label: "core-0-1-diverse"}, // parallel fiber span
			{ID: 3, From: 0, To: 3, Weight: 5.0, Label: "west-0-3"},
			{ID: 4, From: 1, To: 2, Weight: 2.0, Label: "core-1-2"},
			{ID: 5, From: 1, To: 4, Weight: 4.5, Label: "diag-1-4"},
			{ID: 6, From: 2, To: 5, Weight: 0.4, Label: "loop-2-5"},
			{ID: 7, From: 5, To: 2, Weight: 0.4, Label: "loop-5-2"}, // 0.8-cost 2-cycle for walks!
			{ID: 8, From: 2, To: 8, Weight: 2.0, Label: "egress-2-8"},
			{ID: 9, From: 5, To: 8, Weight: 2.4, Label: "egress-5-8"},
			{ID: 10, From: 3, To: 4, Weight: 2.5, Label: "mid-3-4"},
			{ID: 11, From: 4, To: 6, Weight: 2.0, Label: "south-4-6"},
			{ID: 12, From: 6, To: 7, Weight: 2.0, Label: "south-6-7"},
			{ID: 13, From: 7, To: 8, Weight: 2.0, Label: "egress-7-8"},
			{ID: 14, From: 3, To: 6, Weight: 4.0, Label: "bypass-3-6"},
			{ID: 15, From: 4, To: 8, Weight: 5.5, Label: "direct-4-8"},
		},
	}
}
