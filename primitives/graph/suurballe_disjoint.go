package graph

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/suurballe
// (J. W. Suurballe & R. E. Tarjan O(E + V log V) reduced-cost uncrossing disjoint shortest path pairs).

import (
	"container/heap"
	"math"
)

// SuurballeArc represents a directed weighted arc for ComputeSuurballeDisjointPaths.
type SuurballeArc struct {
	From   int     `json:"from"`
	To     int     `json:"to"`
	Weight float64 `json:"weight"`
}

// SuurballeDisjointReport summarizes 1+1 edge- or vertex-disjoint shortest path routing in primitives/graph.
type SuurballeDisjointReport struct {
	FoundPair                       bool      `json:"found_pair"`
	PrimaryVertices                 []int     `json:"primary_vertices,omitempty"`
	BackupVertices                  []int     `json:"backup_vertices,omitempty"`
	TotalCost                       float64   `json:"total_cost"`
	SharedReversedArcsUncrossed     int       `json:"shared_reversed_arcs_uncrossed"`
	ReducedCostsNonNegativeVerified bool      `json:"reduced_costs_non_negative_verified"`
	DisjointnessVerified            bool      `json:"disjointness_verified"`
	PotentialTelescopingVerified    bool      `json:"potential_telescoping_verified"`
}

// ComputeSuurballeDisjointPaths computes a minimum-total-cost pair of edge-disjoint (vertexDisjoint=false)
// or internally vertex-disjoint (vertexDisjoint=true) paths from source to sink.
func ComputeSuurballeDisjointPaths(numVertices, source, sink int, arcs []SuurballeArc, vertexDisjoint bool) (SuurballeDisjointReport, error) {
	if numVertices < 2 || source < 0 || source >= numVertices || sink < 0 || sink >= numVertices || source == sink {
		return SuurballeDisjointReport{}, ErrInvalidNode
	}
	for _, a := range arcs {
		if a.From < 0 || a.From >= numVertices || a.To < 0 || a.To >= numVertices || math.IsNaN(a.Weight) || a.Weight < 0 {
			return SuurballeDisjointReport{}, ErrInvalidEdge
		}
	}

	type wArc struct {
		from, to int
		w        float64
		origIdx  int
	}
	var nW, sW, tW int
	var work []wArc
	if !vertexDisjoint {
		nW, sW, tW = numVertices, source, sink
		for i, a := range arcs {
			if a.From != a.To {
				work = append(work, wArc{a.From, a.To, a.Weight, i})
			}
		}
	} else {
		nW = 2 * numVertices
		sW = 2*source + 1
		tW = 2 * sink
		for v := 0; v < numVertices; v++ {
			if v != source && v != sink {
				work = append(work, wArc{2 * v, 2*v + 1, 0, -1})
			}
		}
		for i, a := range arcs {
			if a.From != a.To {
				work = append(work, wArc{2*a.From + 1, 2 * a.To, a.Weight, i})
			}
		}
	}

	adj1 := make([][]int, nW)
	for id, a := range work {
		adj1[a.from] = append(adj1[a.from], id)
	}
	dist := make([]float64, nW)
	reach := make([]bool, nW)
	pred := make([]int, nW)
	for i := range dist {
		dist[i] = math.Inf(1)
		pred[i] = -1
	}
	dist[sW] = 0
	reach[sW] = true
	pq := &johnsonMinHeap{{v: sW, dist: 0}}
	heap.Init(pq)
	for pq.Len() > 0 {
		top := heap.Pop(pq).(johnsonHeapNode)
		if top.dist > dist[top.v]+1e-14 {
			continue
		}
		for _, id := range adj1[top.v] {
			a := work[id]
			nd := top.dist + a.w
			if !reach[a.to] || nd < dist[a.to]-1e-13 {
				dist[a.to] = nd
				reach[a.to] = true
				pred[a.to] = id
				heap.Push(pq, johnsonHeapNode{v: a.to, dist: nd})
			}
		}
	}
	if !reach[tW] {
		return SuurballeDisjointReport{FoundPair: false, ReducedCostsNonNegativeVerified: true, DisjointnessVerified: true, PotentialTelescopingVerified: true}, nil
	}

	inP1 := make([]bool, len(work))
	for cur := tW; cur != sW; {
		id := pred[cur]
		inP1[id] = true
		cur = work[id].from
	}

	type rArc struct {
		from, to int
		rc       float64
		wid      int
		rev      bool
	}
	rAdj := make([][]int, nW)
	var rArcs []rArc
	redOK := true
	for id, a := range work {
		if !reach[a.from] || !reach[a.to] {
			continue
		}
		rc := a.w + dist[a.from] - dist[a.to]
		if rc < -1e-10 {
			redOK = false
		}
		if rc < 0 {
			rc = 0
		}
		if inP1[id] {
			rid := len(rArcs)
			rArcs = append(rArcs, rArc{a.to, a.from, 0, id, true})
			rAdj[a.to] = append(rAdj[a.to], rid)
		} else {
			rid := len(rArcs)
			rArcs = append(rArcs, rArc{a.from, a.to, rc, id, false})
			rAdj[a.from] = append(rAdj[a.from], rid)
		}
	}

	dist2 := make([]float64, nW)
	reach2 := make([]bool, nW)
	pred2 := make([]int, nW)
	for i := range dist2 {
		dist2[i] = math.Inf(1)
		pred2[i] = -1
	}
	dist2[sW] = 0
	reach2[sW] = true
	pq2 := &johnsonMinHeap{{v: sW, dist: 0}}
	heap.Init(pq2)
	for pq2.Len() > 0 {
		top := heap.Pop(pq2).(johnsonHeapNode)
		if top.dist > dist2[top.v]+1e-14 {
			continue
		}
		for _, rid := range rAdj[top.v] {
			ra := rArcs[rid]
			nd := top.dist + ra.rc
			if !reach2[ra.to] || nd < dist2[ra.to]-1e-13 {
				dist2[ra.to] = nd
				reach2[ra.to] = true
				pred2[ra.to] = rid
				heap.Push(pq2, johnsonHeapNode{v: ra.to, dist: nd})
			}
		}
	}
	if !reach2[tW] {
		return SuurballeDisjointReport{FoundPair: false, ReducedCostsNonNegativeVerified: redOK, DisjointnessVerified: true, PotentialTelescopingVerified: true}, nil
	}

	active := append([]bool(nil), inP1...)
	uncrossed := 0
	for cur := tW; cur != sW; {
		ra := rArcs[pred2[cur]]
		if ra.rev {
			active[ra.wid] = false
			uncrossed++
		} else {
			active[ra.wid] = true
		}
		cur = ra.from
	}

	used := make([]bool, len(work))
	fAdj := make([][]int, nW)
	for id, a := range work {
		if active[id] {
			fAdj[a.from] = append(fAdj[a.from], id)
		}
	}
	peel := func() ([]int, []int, float64) {
		vis := make([]bool, nW)
		par := make([]int, nW)
		for i := range par {
			par[i] = -1
		}
		q := []int{sW}
		vis[sW] = true
		for len(q) > 0 && !vis[tW] {
			u := q[0]
			q = q[1:]
			for _, id := range fAdj[u] {
				if !used[id] && !vis[work[id].to] {
					vis[work[id].to] = true
					par[work[id].to] = id
					q = append(q, work[id].to)
				}
			}
		}
		var rev []int
		for cur := tW; cur != sW; {
			id := par[cur]
			used[id] = true
			rev = append(rev, id)
			cur = work[id].from
		}
		verts := []int{source}
		var oids []int
		c := 0.0
		for i := len(rev) - 1; i >= 0; i-- {
			wa := work[rev[i]]
			if wa.origIdx >= 0 {
				oids = append(oids, wa.origIdx)
				verts = append(verts, arcs[wa.origIdx].To)
				c += arcs[wa.origIdx].Weight
			}
		}
		return verts, oids, c
	}

	v1, a1, c1 := peel()
	v2, a2, c2 := peel()
	if c2 < c1 {
		v1, v2 = v2, v1
		a1, a2 = a2, a1
		c1, c2 = c2, c1
	}

	disjOK := true
	seenA := make(map[int]bool, len(a1))
	for _, x := range a1 {
		seenA[x] = true
	}
	for _, x := range a2 {
		if seenA[x] {
			disjOK = false
		}
	}
	if vertexDisjoint {
		seenV := make(map[int]bool, len(v1))
		for _, x := range v1[1 : len(v1)-1] {
			seenV[x] = true
		}
		for _, x := range v2[1 : len(v2)-1] {
			if seenV[x] {
				disjOK = false
			}
		}
	}
	tot := c1 + c2
	return SuurballeDisjointReport{
		FoundPair:                       true,
		PrimaryVertices:                 v1,
		BackupVertices:                  v2,
		TotalCost:                       tot,
		SharedReversedArcsUncrossed:     uncrossed,
		ReducedCostsNonNegativeVerified: redOK,
		DisjointnessVerified:            disjOK,
		PotentialTelescopingVerified:    math.Abs(tot-(2*dist[tW]+dist2[tW])) <= 1e-9,
	}, nil
}
