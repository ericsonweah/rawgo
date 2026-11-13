package graph

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/yen
// (Jin Y. Yen O(K*V*(E + V log V)) loop-free K-shortest simple paths and Eppstein sidetrack walks).

import (
	"container/heap"
	"math"
	"strconv"
	"strings"
)

// YenArc represents a directed weighted arc for ComputeYenKShortestSimplePaths.
type YenArc struct {
	ID     int     `json:"id"`
	From   int     `json:"from"`
	To     int     `json:"to"`
	Weight float64 `json:"weight"`
}

// YenSimplePathEntry describes one loop-free s-t simple path in primitives/graph.
type YenSimplePathEntry struct {
	Rank     int     `json:"rank"`
	Vertices []int   `json:"vertices"`
	ArcIDs   []int   `json:"arc_ids"`
	Cost     float64 `json:"cost"`
}

// YenKShortestReport summarizes Jin Y. Yen's loop-free K-shortest simple path routing in primitives/graph.
type YenKShortestReport struct {
	NumVertices            int                  `json:"num_vertices"`
	RequestedK             int                  `json:"requested_k"`
	Paths                  []YenSimplePathEntry `json:"paths"`
	SpurDijkstraRuns       int                  `json:"spur_dijkstra_runs"`
	LoopFreeSimpleVerified bool                 `json:"loop_free_simple_verified"`
	MonotoneCostsVerified  bool                 `json:"monotone_costs_verified"`
}

type yenCompCand struct {
	verts []int
	arcs  []int
	cost  float64
	key   string
}

type yenCompHeap []yenCompCand

func (h yenCompHeap) Len() int { return len(h) }
func (h yenCompHeap) Less(i, j int) bool {
	if math.Abs(h[i].cost-h[j].cost) > 1e-12 {
		return h[i].cost < h[j].cost
	}
	return h[i].key < h[j].key
}
func (h yenCompHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *yenCompHeap) Push(x interface{}) { *h = append(*h, x.(yenCompCand)) }
func (h *yenCompHeap) Pop() interface{} {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

// ComputeYenKShortestSimplePaths computes up to K loop-free s-t simple paths in non-decreasing cost order.
func ComputeYenKShortestSimplePaths(numVertices, source, sink, k int, arcs []YenArc) (YenKShortestReport, error) {
	if numVertices < 2 || source < 0 || source >= numVertices || sink < 0 || sink >= numVertices || source == sink || k < 1 {
		return YenKShortestReport{}, ErrInvalidNode
	}
	seenID := make(map[int]bool, len(arcs))
	autoID := false
	for _, a := range arcs {
		if a.From < 0 || a.From >= numVertices || a.To < 0 || a.To >= numVertices || math.IsNaN(a.Weight) || math.IsInf(a.Weight, 0) || a.Weight < 0 {
			return YenKShortestReport{}, ErrInvalidEdge
		}
		if seenID[a.ID] {
			autoID = true
		}
		seenID[a.ID] = true
	}
	extIDs := make([]int, len(arcs))
	adj := make([][]int, numVertices)
	for i, a := range arcs {
		if autoID {
			extIDs[i] = i
		} else {
			extIDs[i] = a.ID
		}
		adj[a.From] = append(adj[a.From], i)
	}

	dijkstraMasked := func(src int, banV, banA []bool) ([]int, []int, float64, bool) {
		if banV != nil && (banV[src] || banV[sink]) {
			return nil, nil, math.Inf(1), false
		}
		if src == sink {
			return []int{src}, nil, 0, true
		}
		dist := make([]float64, numVertices)
		reach := make([]bool, numVertices)
		pred := make([]int, numVertices)
		for i := range dist {
			dist[i] = math.Inf(1)
			pred[i] = -1
		}
		dist[src] = 0
		reach[src] = true
		pq := &johnsonMinHeap{{v: src, dist: 0}}
		heap.Init(pq)
		for pq.Len() > 0 {
			top := heap.Pop(pq).(johnsonHeapNode)
			if top.dist > dist[top.v]+1e-13 {
				continue
			}
			if top.v == sink {
				break
			}
			for _, id := range adj[top.v] {
				if banA != nil && banA[id] {
					continue
				}
				a := arcs[id]
				if a.From == a.To || (banV != nil && banV[a.To]) {
					continue
				}
				nd := top.dist + a.Weight
				if !reach[a.To] || nd < dist[a.To]-1e-13 {
					dist[a.To] = nd
					reach[a.To] = true
					pred[a.To] = id
					heap.Push(pq, johnsonHeapNode{v: a.To, dist: nd})
				}
			}
		}
		if !reach[sink] {
			return nil, nil, math.Inf(1), false
		}
		var rev []int
		for cur := sink; cur != src; {
			id := pred[cur]
			rev = append(rev, id)
			cur = arcs[id].From
		}
		verts := make([]int, len(rev)+1)
		aids := make([]int, len(rev))
		verts[0] = src
		var cost float64
		for i := range rev {
			id := rev[len(rev)-1-i]
			aids[i] = id
			verts[i+1] = arcs[id].To
			cost += arcs[id].Weight
		}
		return verts, aids, cost, true
	}

	enc := func(xs []int) string {
		var sb strings.Builder
		for i, v := range xs {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(strconv.Itoa(v))
		}
		return sb.String()
	}
	eqSlice := func(a, b []int) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	v0, a0, c0, ok := dijkstraMasked(source, nil, nil)
	runs := 1
	if !ok {
		return YenKShortestReport{
			NumVertices:            numVertices,
			RequestedK:             k,
			SpurDijkstraRuns:       runs,
			LoopFreeSimpleVerified: true,
			MonotoneCostsVerified:  true,
		}, nil
	}

	acc := []yenCompCand{{verts: v0, arcs: a0, cost: c0, key: enc(a0)}}
	seen := map[string]bool{acc[0].key: true}
	candB := &yenCompHeap{}
	heap.Init(candB)
	banV := make([]bool, numVertices)
	banA := make([]bool, len(arcs))

	for r := 1; r < k; r++ {
		prev := acc[r-1]
		for i := 0; i < len(prev.verts)-1; i++ {
			spur := prev.verts[i]
			rootArcs := prev.arcs[:i]
			var rootCost float64
			for _, id := range rootArcs {
				rootCost += arcs[id].Weight
			}
			for j := range banV {
				banV[j] = false
			}
			for j := range banA {
				banA[j] = false
			}
			for _, rv := range prev.verts[:i] {
				banV[rv] = true
			}
			for _, p := range acc {
				if len(p.arcs) > i && eqSlice(p.arcs[:i], rootArcs) {
					banA[p.arcs[i]] = true
				}
			}
			sv, sa, sc, found := dijkstraMasked(spur, banV, banA)
			runs++
			if !found {
				continue
			}
			tv := append(append([]int(nil), prev.verts[:i]...), sv...)
			ta := append(append([]int(nil), rootArcs...), sa...)
			key := enc(ta)
			if seen[key] {
				continue
			}
			seen[key] = true
			heap.Push(candB, yenCompCand{verts: tv, arcs: ta, cost: rootCost + sc, key: key})
		}
		if candB.Len() == 0 {
			break
		}
		acc = append(acc, heap.Pop(candB).(yenCompCand))
	}

	paths := make([]YenSimplePathEntry, len(acc))
	loopOK := true
	monoOK := true
	for i, c := range acc {
		eids := make([]int, len(c.arcs))
		for j, id := range c.arcs {
			eids[j] = extIDs[id]
		}
		paths[i] = YenSimplePathEntry{
			Rank:     i + 1,
			Vertices: c.verts,
			ArcIDs:   eids,
			Cost:     c.cost,
		}
		if i > 0 && c.cost < acc[i-1].cost-1e-11 {
			monoOK = false
		}
		vis := make(map[int]bool, len(c.verts))
		for _, v := range c.verts {
			if vis[v] {
				loopOK = false
			}
			vis[v] = true
		}
	}

	return YenKShortestReport{
		NumVertices:            numVertices,
		RequestedK:             k,
		Paths:                  paths,
		SpurDijkstraRuns:       runs,
		LoopFreeSimpleVerified: loopOK,
		MonotoneCostsVerified:  monoOK,
	}, nil
}
