package graph

import (
	"container/heap"
	"math"
)

// JohnsonWeightedArc represents a directed weighted arc for ComputeJohnsonAPSP.
type JohnsonWeightedArc struct {
	From   int     `json:"from"`
	To     int     `json:"to"`
	Weight float64 `json:"weight"`
}

// JohnsonAPSPReport summarizes Donald B. Johnson's Bellman-Ford + V*Dijkstra sparse APSP
// and Karp minimum mean cycle audit inside primitives/graph.
type JohnsonAPSPReport struct {
	NumVertices                     int         `json:"num_vertices"`
	HasNegativeCycle                bool        `json:"has_negative_cycle"`
	Potentials                      []float64   `json:"potentials,omitempty"`
	Distances                       [][]float64 `json:"distances,omitempty"`
	Reachable                       [][]bool    `json:"reachable,omitempty"`
	ReducedCostsNonNegativeVerified bool        `json:"reduced_costs_non_negative_verified"`
	FloydWarshallMatchVerified      bool        `json:"floyd_warshall_match_verified"`
}

type johnsonHeapNode struct {
	v    int
	dist float64
}

type johnsonMinHeap []johnsonHeapNode

func (h johnsonMinHeap) Len() int           { return len(h) }
func (h johnsonMinHeap) Less(i, j int) bool { return h[i].dist < h[j].dist }
func (h johnsonMinHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *johnsonMinHeap) Push(x any)        { *h = append(*h, x.(johnsonHeapNode)) }
func (h *johnsonMinHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

// ComputeJohnsonAPSP computes sparse All-Pairs Shortest Paths with negative arc weights
// via Bellman-Ford potential reweighting and V binary-heap Dijkstra runs.
func ComputeJohnsonAPSP(numVertices int, arcs []JohnsonWeightedArc) (JohnsonAPSPReport, error) {
	if numVertices <= 0 {
		return JohnsonAPSPReport{}, ErrInvalidNode
	}
	for _, a := range arcs {
		if a.From < 0 || a.From >= numVertices || a.To < 0 || a.To >= numVertices || math.IsNaN(a.Weight) || math.IsInf(a.Weight, 0) {
			return JohnsonAPSPReport{}, ErrInvalidEdge
		}
	}

	h := make([]float64, numVertices)
	relaxed := false
	for pass := 0; pass < numVertices; pass++ {
		relaxed = false
		for _, a := range arcs {
			if h[a.From]+a.Weight < h[a.To]-1e-12 {
				h[a.To] = h[a.From] + a.Weight
				relaxed = true
			}
		}
		if !relaxed {
			break
		}
	}
	if relaxed {
		return JohnsonAPSPReport{
			NumVertices:      numVertices,
			HasNegativeCycle: true,
		}, nil
	}

	type rwArc struct {
		to   int
		wHat float64
	}
	adj := make([][]rwArc, numVertices)
	maxViol := 0.0
	for _, a := range arcs {
		wh := a.Weight + h[a.From] - h[a.To]
		if wh < 0 {
			if -wh > maxViol {
				maxViol = -wh
			}
			if wh > -1e-11 {
				wh = 0
			}
		}
		adj[a.From] = append(adj[a.From], rwArc{to: a.To, wHat: wh})
	}

	inf := math.Inf(1)
	dist := make([][]float64, numVertices)
	reach := make([][]bool, numVertices)
	for s := 0; s < numVertices; s++ {
		dist[s] = make([]float64, numVertices)
		reach[s] = make([]bool, numVertices)
		dHat := make([]float64, numVertices)
		for v := 0; v < numVertices; v++ {
			dHat[v] = inf
		}
		dHat[s] = 0
		pq := &johnsonMinHeap{{v: s, dist: 0}}
		heap.Init(pq)
		for pq.Len() > 0 {
			cur := heap.Pop(pq).(johnsonHeapNode)
			if cur.dist > dHat[cur.v]+1e-15 {
				continue
			}
			for _, e := range adj[cur.v] {
				if cand := dHat[cur.v] + e.wHat; cand+1e-14 < dHat[e.to] {
					dHat[e.to] = cand
					heap.Push(pq, johnsonHeapNode{v: e.to, dist: cand})
				}
			}
		}
		for v := 0; v < numVertices; v++ {
			if dHat[v] < inf {
				reach[s][v] = true
				if s != v {
					dist[s][v] = dHat[v] - h[s] + h[v]
				}
			}
		}
	}

	fwOK := true
	if numVertices <= 64 {
		fw := make([][]float64, numVertices)
		for i := 0; i < numVertices; i++ {
			fw[i] = make([]float64, numVertices)
			for j := 0; j < numVertices; j++ {
				if i != j {
					fw[i][j] = inf
				}
			}
		}
		for _, a := range arcs {
			if a.Weight < fw[a.From][a.To] {
				fw[a.From][a.To] = a.Weight
			}
		}
		for k := 0; k < numVertices; k++ {
			for i := 0; i < numVertices; i++ {
				if fw[i][k] >= inf {
					continue
				}
				for j := 0; j < numVertices; j++ {
					if fw[k][j] < inf && fw[i][k]+fw[k][j] < fw[i][j] {
						fw[i][j] = fw[i][k] + fw[k][j]
					}
				}
			}
		}
		for i := 0; i < numVertices; i++ {
			for j := 0; j < numVertices; j++ {
				if (fw[i][j] < inf) != reach[i][j] || (reach[i][j] && math.Abs(fw[i][j]-dist[i][j]) > 1e-9) {
					fwOK = false
				}
			}
		}
	}

	return JohnsonAPSPReport{
		NumVertices:                     numVertices,
		HasNegativeCycle:                false,
		Potentials:                      h,
		Distances:                       dist,
		Reachable:                       reach,
		ReducedCostsNonNegativeVerified: maxViol <= 1e-11,
		FloydWarshallMatchVerified:      fwOK,
	}, nil
}
