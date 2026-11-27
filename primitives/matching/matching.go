package matching

import (
	"errors"
	"sort"
)

var (
	// ErrInvalidGraph indicates a non-positive vertex count.
	ErrInvalidGraph = errors.New("matching: vertex count must be positive")
)

// Edge represents an undirected edge {U, V}.
type Edge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// BlossomMatchingResult holds the maximum-cardinality general-graph matching produced by Edmonds' Blossom algorithm.
type BlossomMatchingResult struct {
	NumVertices     int    `json:"num_vertices"`
	MatchedPairs    []Edge `json:"matched_pairs"`
	PartnerOf       []int  `json:"partner_of"` // -1 if exposed
	Cardinality     int    `json:"cardinality"`
	ExposedVertices []int  `json:"exposed_vertices"`
	IsPerfect       bool   `json:"is_perfect"`
}

// BipartiteMatchingResult holds the Hopcroft-Karp maximum bipartite matching and Kőnig minimum vertex cover.
type BipartiteMatchingResult struct {
	LeftSize         int    `json:"left_size"`
	RightSize        int    `json:"right_size"`
	MatchedPairs     []Edge `json:"matched_pairs"`
	Cardinality      int    `json:"cardinality"`
	KonigLeftCover   []int  `json:"konig_left_cover"`
	KonigRightCover  []int  `json:"konig_right_cover"`
	KonigCoverSize   int    `json:"konig_cover_size"`
}

// SolveEdmondsBlossomMatching computes a maximum-cardinality matching in a general undirected graph
// on numVertices using Edmonds' Blossom shrinking algorithm.
func SolveEdmondsBlossomMatching(numVertices int, edges []Edge) (BlossomMatchingResult, error) {
	if numVertices <= 0 {
		return BlossomMatchingResult{}, ErrInvalidGraph
	}
	adj := make([][]int, numVertices)
	seen := make(map[[2]int]bool)
	for _, e := range edges {
		u, v := e.U, e.V
		if u < 0 || u >= numVertices || v < 0 || v >= numVertices || u == v {
			continue
		}
		if u > v {
			u, v = v, u
		}
		if seen[[2]int{u, v}] {
			continue
		}
		seen[[2]int{u, v}] = true
		adj[u] = append(adj[u], v)
		adj[v] = append(adj[v], u)
	}
	for i := range adj {
		sort.Ints(adj[i])
	}

	match := make([]int, numVertices)
	for i := range match {
		match[i] = -1
	}
	p := make([]int, numVertices)
	base := make([]int, numVertices)
	used := make([]bool, numVertices)
	blossom := make([]bool, numVertices)
	lcaUsed := make([]int, numVertices)
	lcaTimer := 0

	lca := func(a, b int) int {
		lcaTimer++
		for {
			a = base[a]
			lcaUsed[a] = lcaTimer
			if match[a] == -1 {
				break
			}
			a = p[match[a]]
		}
		for {
			b = base[b]
			if lcaUsed[b] == lcaTimer {
				return b
			}
			b = p[match[b]]
		}
	}

	markPath := func(v, b, children int) {
		for base[v] != b {
			blossom[base[v]] = true
			blossom[base[match[v]]] = true
			p[v] = children
			children = match[v]
			v = p[match[v]]
		}
	}

	findPath := func(root int) int {
		for i := 0; i < numVertices; i++ {
			used[i] = false
			p[i] = -1
			base[i] = i
		}
		used[root] = true
		queue := []int{root}
		for len(queue) > 0 {
			v := queue[0]
			queue = queue[1:]
			for _, to := range adj[v] {
				if base[v] == base[to] || match[v] == to {
					continue
				}
				if to == root || (match[to] != -1 && p[match[to]] != -1) {
					curbase := lca(v, to)
					for i := 0; i < numVertices; i++ {
						blossom[i] = false
					}
					markPath(v, curbase, to)
					markPath(to, curbase, v)
					for i := 0; i < numVertices; i++ {
						if blossom[base[i]] {
							base[i] = curbase
							if !used[i] {
								used[i] = true
								queue = append(queue, i)
							}
						}
					}
				} else if p[to] == -1 {
					p[to] = v
					if match[to] == -1 {
						return to
					}
					toMatch := match[to]
					used[toMatch] = true
					queue = append(queue, toMatch)
				}
			}
		}
		return -1
	}

	for i := 0; i < numVertices; i++ {
		if match[i] == -1 {
			v := findPath(i)
			for v != -1 {
				pv := p[v]
				ppv := match[pv]
				match[v] = pv
				match[pv] = v
				v = ppv
			}
		}
	}

	var pairs []Edge
	var exposed []int
	for u := 0; u < numVertices; u++ {
		if match[u] == -1 {
			exposed = append(exposed, u)
		} else if u < match[u] {
			pairs = append(pairs, Edge{U: u, V: match[u]})
		}
	}

	return BlossomMatchingResult{
		NumVertices:     numVertices,
		MatchedPairs:    pairs,
		PartnerOf:       match,
		Cardinality:     len(pairs),
		ExposedVertices: exposed,
		IsPerfect:       len(exposed) == 0 && numVertices%2 == 0,
	}, nil
}

// SolveHopcroftKarpBipartite computes a maximum-cardinality bipartite matching on L x R
// in O(E sqrt(V)) time and extracts the Kőnig minimum vertex cover.
func SolveHopcroftKarpBipartite(leftSize, rightSize int, edges []Edge) (BipartiteMatchingResult, error) {
	if leftSize <= 0 || rightSize <= 0 {
		return BipartiteMatchingResult{}, ErrInvalidGraph
	}
	adj := make([][]int, leftSize)
	for _, e := range edges {
		if e.U >= 0 && e.U < leftSize && e.V >= 0 && e.V < rightSize {
			adj[e.U] = append(adj[e.U], e.V)
		}
	}
	for u := range adj {
		sort.Ints(adj[u])
	}

	pairU := make([]int, leftSize)
	pairV := make([]int, rightSize)
	for i := range pairU {
		pairU[i] = -1
	}
	for i := range pairV {
		pairV[i] = -1
	}
	dist := make([]int, leftSize)
	const inf = 1 << 29

	bfs := func() bool {
		var queue []int
		for u := 0; u < leftSize; u++ {
			if pairU[u] == -1 {
				dist[u] = 0
				queue = append(queue, u)
			} else {
				dist[u] = inf
			}
		}
		foundAug := false
		for len(queue) > 0 {
			u := queue[0]
			queue = queue[1:]
			for _, v := range adj[u] {
				pu := pairV[v]
				if pu == -1 {
					foundAug = true
				} else if dist[pu] == inf {
					dist[pu] = dist[u] + 1
					queue = append(queue, pu)
				}
			}
		}
		return foundAug
	}

	var dfs func(u int) bool
	dfs = func(u int) bool {
		for _, v := range adj[u] {
			pu := pairV[v]
			if pu == -1 || (dist[pu] == dist[u]+1 && dfs(pu)) {
				pairU[u] = v
				pairV[v] = u
				return true
			}
		}
		dist[u] = inf
		return false
	}

	cardinality := 0
	for bfs() {
		for u := 0; u < leftSize; u++ {
			if pairU[u] == -1 && dfs(u) {
				cardinality++
			}
		}
	}

	var pairs []Edge
	for u := 0; u < leftSize; u++ {
		if pairU[u] != -1 {
			pairs = append(pairs, Edge{U: u, V: pairU[u]})
		}
	}

	// Kőnig's Theorem minimum vertex cover via alternating reachability from unmatched left vertices
	visL := make([]bool, leftSize)
	visR := make([]bool, rightSize)
	var q []int
	for u := 0; u < leftSize; u++ {
		if pairU[u] == -1 {
			visL[u] = true
			q = append(q, u)
		}
	}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, v := range adj[u] {
			if pairU[u] != v && !visR[v] {
				visR[v] = true
				if pairV[v] != -1 && !visL[pairV[v]] {
					visL[pairV[v]] = true
					q = append(q, pairV[v])
				}
			}
		}
	}
	var leftCover, rightCover []int
	for u := 0; u < leftSize; u++ {
		if !visL[u] {
			leftCover = append(leftCover, u)
		}
	}
	for v := 0; v < rightSize; v++ {
		if visR[v] {
			rightCover = append(rightCover, v)
		}
	}

	return BipartiteMatchingResult{
		LeftSize:        leftSize,
		RightSize:       rightSize,
		MatchedPairs:    pairs,
		Cardinality:     cardinality,
		KonigLeftCover:  leftCover,
		KonigRightCover: rightCover,
		KonigCoverSize:  len(leftCover) + len(rightCover),
	}, nil
}
