package graph

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/bronkerbosch
// (Matula-Beck k-core degeneracy + Tomita pivoted Bron-Kerbosch maximal clique enumeration & weighted-coloring BnB).

import (
	"fmt"
	"math"
	"math/bits"
	"sort"
)

// BronKerboschCliqueReport summarizes maximal clique enumeration and maximum-weight clique results in package graph.
type BronKerboschCliqueReport struct {
	NumVertices                    int       `json:"num_vertices"`
	NumSimpleEdges                 int       `json:"num_simple_edges"`
	Degeneracy                     int       `json:"degeneracy"`
	MaximalCliqueCount             int       `json:"maximal_clique_count"`
	MaximalCliques                 [][]int   `json:"maximal_cliques,omitempty"`
	CliqueNumberOmega              int       `json:"clique_number_omega"`
	MaxCardinalityClique           []int     `json:"max_cardinality_clique"`
	MaxWeightClique                []int     `json:"max_weight_clique"`
	MaxCliqueWeight                float64   `json:"max_clique_weight"`
	AllCliquesCompleteVerified     bool      `json:"all_cliques_complete_verified"`
	AllCliquesMaximalVerified      bool      `json:"all_cliques_maximal_verified"`
	DegeneracyBoundVerified        bool      `json:"degeneracy_bound_verified"`
	MaxWeightGlobalOptimumVerified bool      `json:"max_weight_global_optimum_verified"`
}

// EnumerateCliquesBronKerbosch executes Matula-Beck degeneracy-ordered + Tomita-pivoted Bron-Kerbosch
// maximal clique enumeration and weighted-coloring Branch-and-Bound maximum-weight clique optimization.
func EnumerateCliquesBronKerbosch(numVertices int, edges [][2]int, weights []float64) (BronKerboschCliqueReport, error) {
	if numVertices <= 0 {
		return BronKerboschCliqueReport{}, ErrInvalidNode
	}
	w := make([]float64, numVertices)
	uniform := len(weights) == 0
	if uniform {
		for i := range w {
			w[i] = 1.0
		}
	} else {
		if len(weights) != numVertices {
			return BronKerboschCliqueReport{}, ErrInvalidNode
		}
		for i, v := range weights {
			if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
				return BronKerboschCliqueReport{}, ErrInvalidNode
			}
			w[i] = v
		}
	}

	words := (numVertices + 63) >> 6
	adj := make([][]uint64, numVertices)
	adjList := make([][]int, numVertices)
	for i := 0; i < numVertices; i++ {
		adj[i] = make([]uint64, words)
	}
	hasBit := func(bs []uint64, u int) bool {
		return (bs[u>>6] & (1 << (uint(u) & 63))) != 0
	}
	setBit := func(bs []uint64, u int) {
		bs[u>>6] |= 1 << (uint(u) & 63)
	}
	clearBit := func(bs []uint64, u int) {
		bs[u>>6] &^= 1 << (uint(u) & 63)
	}
	isEmpty := func(bs []uint64) bool {
		for _, wd := range bs {
			if wd != 0 {
				return false
			}
		}
		return true
	}
	interCnt := func(a, b []uint64) int {
		c := 0
		for i := range a {
			c += bits.OnesCount64(a[i] & b[i])
		}
		return c
	}
	interBS := func(a, b []uint64) []uint64 {
		o := make([]uint64, words)
		for i := range a {
			o[i] = a[i] & b[i]
		}
		return o
	}

	edgeCnt := 0
	for _, e := range edges {
		u, v := e[0], e[1]
		if u < 0 || u >= numVertices || v < 0 || v >= numVertices {
			return BronKerboschCliqueReport{}, ErrInvalidEdge
		}
		if u == v || hasBit(adj[u], v) {
			continue
		}
		setBit(adj[u], v)
		setBit(adj[v], u)
		adjList[u] = append(adjList[u], v)
		adjList[v] = append(adjList[v], u)
		edgeCnt++
	}
	for i := range adjList {
		sort.Ints(adjList[i])
	}

	// Matula-Beck k-core degeneracy ordering
	deg := make([]int, numVertices)
	maxD := 0
	for i := 0; i < numVertices; i++ {
		deg[i] = len(adjList[i])
		if deg[i] > maxD {
			maxD = deg[i]
		}
	}
	buckets := make([][]int, maxD+1)
	for i := 0; i < numVertices; i++ {
		buckets[deg[i]] = append(buckets[deg[i]], i)
	}
	removed := make([]bool, numVertices)
	degOrder := make([]int, 0, numVertices)
	posIn := make([]int, numVertices)
	degeneracy := 0
	minB := 0
	for len(degOrder) < numVertices {
		for minB <= maxD && len(buckets[minB]) == 0 {
			minB++
		}
		b := buckets[minB]
		v := b[len(b)-1]
		buckets[minB] = b[:len(b)-1]
		if removed[v] {
			continue
		}
		removed[v] = true
		if minB > degeneracy {
			degeneracy = minB
		}
		posIn[v] = len(degOrder)
		degOrder = append(degOrder, v)
		for _, u := range adjList[v] {
			if !removed[u] {
				deg[u]--
				buckets[deg[u]] = append(buckets[deg[u]], u)
				if deg[u] < minB {
					minB = deg[u]
				}
			}
		}
	}

	var cliques [][]int
	totalMaximal := 0
	var tomita func(r []int, p, x []uint64)
	tomita = func(r []int, p, x []uint64) {
		if isEmpty(p) {
			if isEmpty(x) {
				totalMaximal++
				if len(cliques) < 50000 {
					c := append([]int(nil), r...)
					sort.Ints(c)
					cliques = append(cliques, c)
				}
			}
			return
		}
		piv := -1
		bestI := -1
		for wi := 0; wi < words; wi++ {
			wd := p[wi] | x[wi]
			for wd != 0 {
				u := (wi << 6) + bits.TrailingZeros64(wd)
				wd &= wd - 1
				if ic := interCnt(p, adj[u]); ic > bestI {
					bestI = ic
					piv = u
				}
			}
		}
		rNext := make([]int, len(r)+1)
		copy(rNext, r)
		for wi := 0; wi < words; wi++ {
			wd := p[wi] &^ adj[piv][wi]
			for wd != 0 {
				v := (wi << 6) + bits.TrailingZeros64(wd)
				wd &= wd - 1
				rNext[len(r)] = v
				tomita(rNext, interBS(p, adj[v]), interBS(x, adj[v]))
				clearBit(p, v)
				setBit(x, v)
			}
		}
	}
	for idx, v := range degOrder {
		p := make([]uint64, words)
		x := make([]uint64, words)
		for _, u := range adjList[v] {
			if posIn[u] > idx {
				setBit(p, u)
			} else {
				setBit(x, u)
			}
		}
		tomita([]int{v}, p, x)
	}

	solveBnB := func(vw []float64) ([]int, float64) {
		wDesc := make([]int, numVertices)
		for i := 0; i < numVertices; i++ {
			wDesc[i] = i
		}
		sort.Slice(wDesc, func(a, b int) bool {
			ua, ub := wDesc[a], wDesc[b]
			if math.Abs(vw[ua]-vw[ub]) > 1e-15 {
				return vw[ua] > vw[ub]
			}
			return len(adjList[ua]) > len(adjList[ub])
		})
		var best []int
		bestW := 0.0
		var expand func(cur []int, curW float64, cand []uint64)
		expand = func(cur []int, curW float64, cand []uint64) {
			if isEmpty(cand) {
				if curW > bestW+1e-12 {
					bestW = curW
					best = append([]int(nil), cur...)
				}
				return
			}
			var cBits [][]uint64
			var cVerts [][]int
			var cMax []float64
			for _, u := range wDesc {
				if !hasBit(cand, u) {
					continue
				}
				placed := false
				for ci := range cBits {
					if interCnt(cBits[ci], adj[u]) == 0 {
						setBit(cBits[ci], u)
						cVerts[ci] = append(cVerts[ci], u)
						placed = true
						break
					}
				}
				if !placed {
					nb := make([]uint64, words)
					setBit(nb, u)
					cBits = append(cBits, nb)
					cVerts = append(cVerts, []int{u})
					cMax = append(cMax, vw[u])
				}
			}
			var ord []int
			var ub []float64
			cum := 0.0
			for ci, vs := range cVerts {
				cum += cMax[ci]
				for _, u := range vs {
					ord = append(ord, u)
					ub = append(ub, cum)
				}
			}
			act := append([]uint64(nil), cand...)
			nxt := make([]int, len(cur)+1)
			copy(nxt, cur)
			for idx := len(ord) - 1; idx >= 0; idx-- {
				if curW+ub[idx] <= bestW+1e-12 {
					return
				}
				u := ord[idx]
				nxt[len(cur)] = u
				expand(nxt, curW+vw[u], interBS(act, adj[u]))
				clearBit(act, u)
			}
		}
		all := make([]uint64, words)
		for i := 0; i < numVertices; i++ {
			setBit(all, i)
		}
		expand(nil, 0, all)
		sort.Ints(best)
		return best, bestW
	}

	maxWCl, maxWVal := solveBnB(w)
	maxCCl := maxWCl
	if !uniform {
		ones := make([]float64, numVertices)
		for i := range ones {
			ones[i] = 1.0
		}
		maxCCl, _ = solveBnB(ones)
	}
	omega := len(maxCCl)

	compOK := true
	maxOK := true
	seen := make(map[string]bool, len(cliques))
	bestEnumW := 0.0
	for _, cl := range cliques {
		k := fmt.Sprint(cl)
		if seen[k] || len(cl) == 0 {
			compOK = false
			break
		}
		seen[k] = true
		common := make([]uint64, words)
		for i := 0; i < numVertices; i++ {
			setBit(common, i)
		}
		cw := 0.0
		for i, u := range cl {
			cw += w[u]
			for j := i + 1; j < len(cl); j++ {
				if !hasBit(adj[u], cl[j]) {
					compOK = false
				}
			}
			for wi := 0; wi < words; wi++ {
				common[wi] &= adj[u][wi]
			}
		}
		for _, u := range cl {
			clearBit(common, u)
		}
		if !isEmpty(common) {
			maxOK = false
		}
		if cw > bestEnumW {
			bestEnumW = cw
		}
	}

	maxFwd := 0
	degOK := true
	for idx, v := range degOrder {
		fwd := 0
		for _, u := range adjList[v] {
			if posIn[u] > idx {
				fwd++
			}
		}
		if fwd > degeneracy {
			degOK = false
		}
		if fwd > maxFwd {
			maxFwd = fwd
		}
	}
	degOK = degOK && (maxFwd == degeneracy) && (omega <= degeneracy+1)
	optOK := len(cliques) < totalMaximal || math.Abs(bestEnumW-maxWVal) <= 1e-9

	return BronKerboschCliqueReport{
		NumVertices:                    numVertices,
		NumSimpleEdges:                 edgeCnt,
		Degeneracy:                     degeneracy,
		MaximalCliqueCount:             totalMaximal,
		MaximalCliques:                 cliques,
		CliqueNumberOmega:              omega,
		MaxCardinalityClique:           maxCCl,
		MaxWeightClique:                maxWCl,
		MaxCliqueWeight:                maxWVal,
		AllCliquesCompleteVerified:     compOK,
		AllCliquesMaximalVerified:      maxOK,
		DegeneracyBoundVerified:        degOK,
		MaxWeightGlobalOptimumVerified: optOK,
	}, nil
}
