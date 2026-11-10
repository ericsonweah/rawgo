package blossom

import (
	"fmt"
	"math"
	"sort"
)

// Edge represents an undirected weighted or unweighted edge {U, V}.
type Edge struct {
	U      int     `json:"u"`
	V      int     `json:"v"`
	Weight float64 `json:"weight,omitempty"`
}

// OddBlossomDual records an active non-trivial odd blossom in the Edmonds LP dual certificate.
type OddBlossomDual struct {
	Vertices []int   `json:"vertices"`
	DualZ    float64 `json:"dual_z"`
}

// MatchingRequest configures Edmonds' Blossom Shrinking solver for unweighted or weighted general graphs.
type MatchingRequest struct {
	NumVertices    int    `json:"num_vertices"`
	Edges          []Edge `json:"edges"`
	Weighted       bool   `json:"weighted,omitempty"`
	MaxCardinality bool   `json:"max_cardinality,omitempty"`
}

// MatchingResult summarizes the discovered general-graph matching, Gallai-Edmonds structural
// decomposition, Edmonds LP dual potentials, and formal Tutte-Berge / Strong-Duality certificates.
type MatchingResult struct {
	NumVertices                 int              `json:"num_vertices"`
	Cardinality                 int              `json:"cardinality"`
	TotalWeight                 float64          `json:"total_weight"`
	MatchedEdges                []Edge           `json:"matched_edges"`
	PartnerOf                   []int            `json:"partner_of"`
	ExposedVertices             []int            `json:"exposed_vertices"`
	IsPerfect                   bool             `json:"is_perfect"`
	BlossomsContractedCount     int              `json:"blossoms_contracted_count"`
	BlossomsExpandedCount       int              `json:"blossoms_expanded_count"`
	VertexPotentials            []float64        `json:"vertex_potentials,omitempty"`
	ActiveOddBlossoms           []OddBlossomDual `json:"active_odd_blossoms,omitempty"`
	DualObjective               float64          `json:"dual_objective"`
	DualityGap                  float64          `json:"duality_gap"`
	GallaiDeficientD            []int            `json:"gallai_deficient_d"`
	GallaiBarrierA              []int            `json:"gallai_barrier_a"`
	GallaiEvenC                 []int            `json:"gallai_even_c"`
	OddComponentsWithoutBarrier int              `json:"odd_components_without_barrier"`
	TutteBergeUpperBound        int              `json:"tutte_berge_upper_bound"`
	ValidMatchingVerified       bool             `json:"valid_matching_verified"`
	NoAugmentingPathVerified    bool             `json:"no_augmenting_path_verified"`
	TutteBergeVerified          bool             `json:"tutte_berge_verified"`
	DualFeasibilityVerified     bool             `json:"dual_feasibility_verified"`
	StrongDualityVerified       bool             `json:"strong_duality_verified"`
}

// SolveMatching computes a maximum-cardinality or maximum-weight matching in a general undirected
// graph using Jack Edmonds' Blossom Shrinking & Expansion algorithm, accompanied by Gallai-Edmonds
// Tutte-Berge and Edmonds LP Primal-Dual optimality certificates.
func SolveMatching(req MatchingRequest) (MatchingResult, error) {
	n := req.NumVertices
	if n <= 0 {
		return MatchingResult{}, fmt.Errorf("blossom: num_vertices must be positive (got %d)", n)
	}

	hasNonUnitWeight := req.Weighted
	cleanEdges := make([]Edge, 0, len(req.Edges))
	bestParallel := make(map[[2]int]int, len(req.Edges))

	for idx, e := range req.Edges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n {
			return MatchingResult{}, fmt.Errorf("blossom: edge %d (%d, %d) out of range [0, %d)", idx, e.U, e.V, n)
		}
		if math.IsNaN(e.Weight) || math.IsInf(e.Weight, 0) {
			return MatchingResult{}, fmt.Errorf("blossom: non-finite weight on edge %d", idx)
		}
		if e.U == e.V {
			continue
		}
		w := e.Weight
		if !req.Weighted && w == 0 {
			w = 1.0
		} else if w != 1.0 {
			hasNonUnitWeight = true
		}
		u, v := e.U, e.V
		if u > v {
			u, v = v, u
		}
		key := [2]int{u, v}
		if pos, exists := bestParallel[key]; exists {
			if w > cleanEdges[pos].Weight {
				cleanEdges[pos].Weight = w
			}
		} else {
			bestParallel[key] = len(cleanEdges)
			cleanEdges = append(cleanEdges, Edge{U: u, V: v, Weight: w})
		}
	}

	maxCard := req.MaxCardinality
	if !hasNonUnitWeight {
		maxCard = true
	}

	// Solve unweighted maximum-cardinality matching + Gallai-Edmonds decomposition for Tutte-Berge bound
	cardMatch, dSet, aSet, cSet, oddComp, cardContracted := unweightedEdmondsAndGallai(n, cleanEdges)
	tutteBergeBound := (n - (oddComp - len(aSet))) / 2

	// Solve Primal-Dual Weighted Edmonds Blossom matching
	mateEdge, partner, yPot, activeBlossoms, dualObj, wContracted, wExpanded := solvePrimalDualBlossom(n, cleanEdges, maxCard)

	var matchedEdges []Edge
	var exposed []int
	var totalWeight float64
	seenV := make([]bool, n)
	validMatching := true

	for u := 0; u < n; u++ {
		v := partner[u]
		if v == -1 {
			exposed = append(exposed, u)
			continue
		}
		if v < 0 || v >= n || v == u || partner[v] != u {
			validMatching = false
			continue
		}
		if u < v {
			if seenV[u] || seenV[v] {
				validMatching = false
			}
			seenV[u] = true
			seenV[v] = true
			eIdx := mateEdge[u]
			if eIdx < 0 || eIdx >= len(cleanEdges) {
				validMatching = false
			} else {
				w := cleanEdges[eIdx].Weight
				totalWeight += w
				matchedEdges = append(matchedEdges, Edge{U: u, V: v, Weight: w})
			}
		}
	}

	cardinality := len(matchedEdges)
	maxCardCardinality := 0
	for u := 0; u < n; u++ {
		if cardMatch[u] > u {
			maxCardCardinality++
		}
	}

	tutteBergeOK := maxCardCardinality == tutteBergeBound
	if maxCard && cardinality != tutteBergeBound {
		tutteBergeOK = false
	}

	// Verify Berge's theorem (no augmenting path for max-cardinality mode; no positive-gain single/alternating step)
	noAugPathOK := true
	if maxCard {
		noAugPathOK = !hasUnweightedAugmentingPath(n, cleanEdges, partner) && cardinality == maxCardCardinality
	} else {
		// Verify no unmatched edge between two exposed vertices has positive weight
		for _, e := range cleanEdges {
			if partner[e.U] == -1 && partner[e.V] == -1 && e.Weight > 1e-9 {
				noAugPathOK = false
				break
			}
		}
	}

	// Verify Edmonds Dual Feasibility & Strong LP Duality across ALL edges
	scale := 1.0
	for _, e := range cleanEdges {
		if aw := math.Abs(e.Weight); aw > scale {
			scale = aw
		}
	}
	tol := 1e-7 * scale

	blossomMembership := make([][]bool, len(activeBlossoms))
	for bi, ob := range activeBlossoms {
		if len(ob.Vertices)%2 != 1 || len(ob.Vertices) < 3 || ob.DualZ < -tol {
			validMatching = false
		}
		mem := make([]bool, n)
		for _, v := range ob.Vertices {
			mem[v] = true
		}
		blossomMembership[bi] = mem
	}

	dualFeasible := true
	if !maxCard {
		for _, yv := range yPot {
			if yv < -tol {
				dualFeasible = false
				break
			}
		}
	}
	for _, e := range cleanEdges {
		lhs := yPot[e.U] + yPot[e.V]
		for bi, mem := range blossomMembership {
			if mem[e.U] && mem[e.V] {
				lhs += activeBlossoms[bi].DualZ
			}
		}
		if lhs < e.Weight-tol {
			dualFeasible = false
			break
		}
	}

	dualityGap := dualObj - totalWeight
	strongDualityOK := dualFeasible && math.Abs(dualityGap) <= 10.0*tol*float64(n)

	totalContracted := wContracted
	if cardContracted > totalContracted {
		totalContracted = cardContracted
	}

	return MatchingResult{
		NumVertices:                 n,
		Cardinality:                 cardinality,
		TotalWeight:                 totalWeight,
		MatchedEdges:                matchedEdges,
		PartnerOf:                   partner,
		ExposedVertices:             exposed,
		IsPerfect:                   len(exposed) == 0 && n%2 == 0,
		BlossomsContractedCount:     totalContracted,
		BlossomsExpandedCount:       wExpanded,
		VertexPotentials:            yPot,
		ActiveOddBlossoms:           activeBlossoms,
		DualObjective:               dualObj,
		DualityGap:                  math.Abs(dualityGap),
		GallaiDeficientD:            dSet,
		GallaiBarrierA:              aSet,
		GallaiEvenC:                 cSet,
		OddComponentsWithoutBarrier: oddComp,
		TutteBergeUpperBound:        tutteBergeBound,
		ValidMatchingVerified:       validMatching,
		NoAugmentingPathVerified:    noAugPathOK,
		TutteBergeVerified:          tutteBergeOK,
		DualFeasibilityVerified:     dualFeasible,
		StrongDualityVerified:       strongDualityOK,
	}, nil
}

func unweightedEdmondsAndGallai(n int, edges []Edge) (match []int, dSet, aSet, cSet []int, oddComponents int, contractedCount int) {
	adj := make([][]int, n)
	for _, e := range edges {
		adj[e.U] = append(adj[e.U], e.V)
		adj[e.V] = append(adj[e.V], e.U)
	}
	for u := range adj {
		sort.Ints(adj[u])
	}

	match = make([]int, n)
	for i := range match {
		match[i] = -1
	}
	p := make([]int, n)
	base := make([]int, n)
	used := make([]bool, n)
	inBlossom := make([]bool, n)
	lcaVis := make([]int, n)
	timer := 0

	lca := func(a, b int) int {
		timer++
		for {
			a = base[a]
			lcaVis[a] = timer
			if match[a] == -1 {
				break
			}
			a = p[match[a]]
		}
		for {
			b = base[b]
			if lcaVis[b] == timer {
				return b
			}
			b = p[match[b]]
		}
	}

	markPath := func(v, b, child int) {
		for base[v] != b {
			inBlossom[base[v]] = true
			inBlossom[base[match[v]]] = true
			p[v] = child
			child = match[v]
			v = p[match[v]]
		}
	}

	findAugPath := func(root int) int {
		for i := 0; i < n; i++ {
			used[i] = false
			p[i] = -1
			base[i] = i
		}
		used[root] = true
		q := []int{root}
		for len(q) > 0 {
			v := q[0]
			q = q[1:]
			for _, to := range adj[v] {
				if base[v] == base[to] || match[v] == to {
					continue
				}
				if to == root || (match[to] != -1 && p[match[to]] != -1) {
					cur := lca(v, to)
					contractedCount++
					for i := 0; i < n; i++ {
						inBlossom[i] = false
					}
					markPath(v, cur, to)
					markPath(to, cur, v)
					for i := 0; i < n; i++ {
						if inBlossom[base[i]] {
							base[i] = cur
							if !used[i] {
								used[i] = true
								q = append(q, i)
							}
						}
					}
				} else if p[to] == -1 {
					p[to] = v
					if match[to] == -1 {
						return to
					}
					mTo := match[to]
					used[mTo] = true
					q = append(q, mTo)
				}
			}
		}
		return -1
	}

	for u := 0; u < n; u++ {
		if match[u] == -1 {
			v := findAugPath(u)
			for v != -1 {
				pv := p[v]
				ppv := match[pv]
				match[v] = pv
				match[pv] = v
				v = ppv
			}
		}
	}

	// Gallai-Edmonds Decomposition: run simultaneous multi-source Edmonds forest from ALL exposed vertices.
	// Since match is maximum, no augmenting path exists; outer (even/used) vertices are exactly D(G),
	// inner (odd) vertices are A(G), and unreached vertices are C(G)!
	for i := 0; i < n; i++ {
		used[i] = false
		p[i] = -1
		base[i] = i
	}
	isRoot := make([]bool, n)
	var q []int
	for u := 0; u < n; u++ {
		if match[u] == -1 {
			used[u] = true
			isRoot[u] = true
			q = append(q, u)
		}
	}
	for len(q) > 0 {
		v := q[0]
		q = q[1:]
		for _, to := range adj[v] {
			if base[v] == base[to] || match[v] == to {
				continue
			}
			if isRoot[base[to]] || (match[to] != -1 && p[match[to]] != -1) {
				// Note: since match is maximum, base[v] and base[to] MUST belong to the same tree root
				cur := lca(v, to)
				for i := 0; i < n; i++ {
					inBlossom[i] = false
				}
				markPath(v, cur, to)
				markPath(to, cur, v)
				for i := 0; i < n; i++ {
					if inBlossom[base[i]] {
						base[i] = cur
						if !used[i] {
							used[i] = true
							q = append(q, i)
						}
					}
				}
			} else if p[to] == -1 {
				p[to] = v
				mTo := match[to]
				if mTo != -1 && !used[mTo] {
					used[mTo] = true
					q = append(q, mTo)
				}
			}
		}
	}

	inA := make([]bool, n)
	for u := 0; u < n; u++ {
		if used[u] {
			dSet = append(dSet, u)
		}
	}
	inD := make([]bool, n)
	for _, u := range dSet {
		inD[u] = true
	}
	for _, u := range dSet {
		for _, nb := range adj[u] {
			if !inD[nb] && !inA[nb] {
				inA[nb] = true
				aSet = append(aSet, nb)
			}
		}
	}
	sort.Ints(aSet)
	for u := 0; u < n; u++ {
		if !inD[u] && !inA[u] {
			cSet = append(cSet, u)
		}
	}

	// Count odd-sized connected components of G \ A(G)
	visComp := make([]bool, n)
	for u := 0; u < n; u++ {
		if inA[u] || visComp[u] {
			continue
		}
		compSize := 0
		cq := []int{u}
		visComp[u] = true
		for len(cq) > 0 {
			cur := cq[0]
			cq = cq[1:]
			compSize++
			for _, nb := range adj[cur] {
				if !inA[nb] && !visComp[nb] {
					visComp[nb] = true
					cq = append(cq, nb)
				}
			}
		}
		if compSize%2 == 1 {
			oddComponents++
		}
	}

	return match, dSet, aSet, cSet, oddComponents, contractedCount
}

func hasUnweightedAugmentingPath(n int, edges []Edge, partner []int) bool {
	adj := make([][]int, n)
	for _, e := range edges {
		adj[e.U] = append(adj[e.U], e.V)
		adj[e.V] = append(adj[e.V], e.U)
	}
	p := make([]int, n)
	base := make([]int, n)
	used := make([]bool, n)
	inB := make([]bool, n)
	vis := make([]int, n)
	timer := 0

	lca := func(a, b int) int {
		timer++
		for {
			a = base[a]
			vis[a] = timer
			if partner[a] == -1 {
				break
			}
			a = p[partner[a]]
		}
		for {
			b = base[b]
			if vis[b] == timer {
				return b
			}
			b = p[partner[b]]
		}
	}
	mark := func(v, b, ch int) {
		for base[v] != b {
			inB[base[v]] = true
			inB[base[partner[v]]] = true
			p[v] = ch
			ch = partner[v]
			v = p[partner[v]]
		}
	}

	for root := 0; root < n; root++ {
		if partner[root] != -1 {
			continue
		}
		for i := 0; i < n; i++ {
			used[i] = false
			p[i] = -1
			base[i] = i
		}
		used[root] = true
		q := []int{root}
		for len(q) > 0 {
			v := q[0]
			q = q[1:]
			for _, to := range adj[v] {
				if base[v] == base[to] || partner[v] == to {
					continue
				}
				if to == root || (partner[to] != -1 && p[partner[to]] != -1) {
					cur := lca(v, to)
					for i := 0; i < n; i++ {
						inB[i] = false
					}
					mark(v, cur, to)
					mark(to, cur, v)
					for i := 0; i < n; i++ {
						if inB[base[i]] {
							base[i] = cur
							if !used[i] {
								used[i] = true
								q = append(q, i)
							}
						}
					}
				} else if p[to] == -1 {
					p[to] = v
					if partner[to] == -1 {
						return true
					}
					mTo := partner[to]
					used[mTo] = true
					q = append(q, mTo)
				}
			}
		}
	}
	return false
}

// solvePrimalDualBlossom implements Jack Edmonds' O(N^3) Primal-Dual Weighted Blossom algorithm
// with nested laminar odd blossoms, maintaining y_v = dualVar[v] (v < n) and z_B = 2 * dualVar[b] (b >= n).
func solvePrimalDualBlossom(n int, edges []Edge, maxCardinality bool) (
	mateEdge []int,
	partner []int,
	yPot []float64,
	activeBlossoms []OddBlossomDual,
	dualObj float64,
	contractedCount int,
	expandedCount int,
) {
	m := len(edges)
	mate := make([]int, n)
	for i := range mate {
		mate[i] = -1
	}
	if m == 0 {
		yZero := make([]float64, n)
		pEmpty := make([]int, n)
		mEmpty := make([]int, n)
		for i := range pEmpty {
			pEmpty[i] = -1
			mEmpty[i] = -1
		}
		return mEmpty, pEmpty, yZero, nil, 0, 0, 0
	}

	endpoint := make([]int, 2*m)
	neighbend := make([][]int, n)
	maxWeight := 0.0
	absScale := 1.0
	for k, e := range edges {
		endpoint[2*k] = e.U
		endpoint[2*k+1] = e.V
		neighbend[e.U] = append(neighbend[e.U], 2*k+1)
		neighbend[e.V] = append(neighbend[e.V], 2*k)
		if e.Weight > maxWeight {
			maxWeight = e.Weight
		}
		if aw := math.Abs(e.Weight); aw > absScale {
			absScale = aw
		}
	}
	eps := 1e-11 * absScale

	inBlossom := make([]int, n)
	blossomParent := make([]int, 2*n)
	blossomBase := make([]int, 2*n)
	blossomChilds := make([][]int, 2*n)
	blossomEndps := make([][]int, 2*n)
	label := make([]int, 2*n)    // 0 = unlabeled, 1 = S (outer), 2 = T (inner)
	labelEnd := make([]int, 2*n) // incoming tree endpoint p (endpoint[p] in blossom)
	dualVar := make([]float64, 2*n)

	unusedBlossoms := make([]int, 0, n)
	for i := 0; i < n; i++ {
		inBlossom[i] = i
		blossomParent[i] = -1
		blossomBase[i] = i
		dualVar[i] = 0.5 * maxWeight
	}
	for b := n; b < 2*n; b++ {
		blossomParent[b] = -1
		blossomBase[b] = -1
		unusedBlossoms = append(unusedBlossoms, b)
	}

	var blossomLeaves func(b int) []int
	blossomLeaves = func(b int) []int {
		if b < n {
			return []int{b}
		}
		var out []int
		for _, c := range blossomChilds[b] {
			out = append(out, blossomLeaves(c)...)
		}
		return out
	}

	var queue []int
	var assignLabel func(w, t, p int)
	assignLabel = func(w, t, p int) {
		b := inBlossom[w]
		label[w] = t
		label[b] = t
		labelEnd[w] = p
		labelEnd[b] = p
		if t == 1 {
			queue = append(queue, blossomLeaves(b)...)
		} else if t == 2 {
			base := blossomBase[b]
			mq := mate[base]
			assignLabel(endpoint[mq], 1, mq)
		}
	}

	scanBlossom := func(v, w int) int {
		var path []int
		base := -1
		for v != -1 || w != -1 {
			b := inBlossom[v]
			if (label[b] & 4) != 0 {
				base = blossomBase[b]
				break
			}
			path = append(path, b)
			label[b] = 5
			if labelEnd[b] == -1 {
				v = -1
			} else {
				tVert := endpoint[labelEnd[b]^1]
				tb := inBlossom[tVert]
				v = endpoint[labelEnd[tb]^1]
			}
			if w != -1 {
				v, w = w, v
			}
		}
		for _, b := range path {
			label[b] = 1
		}
		return base
	}

	addBlossom := func(base, k int) {
		v := endpoint[2*k]
		w := endpoint[2*k+1]
		bb := inBlossom[base]
		bv := inBlossom[v]
		bw := inBlossom[w]

		b := unusedBlossoms[len(unusedBlossoms)-1]
		unusedBlossoms = unusedBlossoms[:len(unusedBlossoms)-1]
		contractedCount++

		blossomBase[b] = base
		blossomParent[b] = -1
		blossomParent[bb] = b

		var vPath []int
		var vEndps []int
		for bv != bb {
			blossomParent[bv] = b
			vPath = append(vPath, bv)
			vEndps = append(vEndps, labelEnd[bv])
			bv = inBlossom[endpoint[labelEnd[bv]^1]]
		}

		var wChilds []int
		var wEndps []int
		for bw != bb {
			blossomParent[bw] = b
			wChilds = append(wChilds, bw)
			wEndps = append(wEndps, labelEnd[bw]^1)
			bw = inBlossom[endpoint[labelEnd[bw]^1]]
		}

		// Build cyclic childs = [bb, reverse(vPath)..., wChilds...]
		// and endps = [reverse(vEndps)..., 2*k+1, wEndps...]
		childs := make([]int, 0, 1+len(vPath)+len(wChilds))
		endps := make([]int, 0, 1+len(vEndps)+len(wEndps))
		childs = append(childs, bb)
		for i := len(vPath) - 1; i >= 0; i-- {
			childs = append(childs, vPath[i])
			endps = append(endps, vEndps[i])
		}
		endps = append(endps, 2*k+1)
		childs = append(childs, wChilds...)
		endps = append(endps, wEndps...)

		blossomChilds[b] = childs
		blossomEndps[b] = endps
		label[b] = 1
		labelEnd[b] = labelEnd[bb]
		dualVar[b] = 0

		for _, u := range blossomLeaves(b) {
			if label[inBlossom[u]] == 2 {
				queue = append(queue, u)
			}
			inBlossom[u] = b
		}
	}

	var expandBlossom func(b int, endstage bool)
	expandBlossom = func(b int, endstage bool) {
		expandedCount++
		childs := blossomChilds[b]
		endps := blossomEndps[b]
		for _, s := range childs {
			blossomParent[s] = -1
			if s < n {
				inBlossom[s] = s
			} else if endstage && dualVar[s] <= eps {
				expandBlossom(s, true)
			} else {
				for _, u := range blossomLeaves(s) {
					inBlossom[u] = s
				}
			}
		}

		if !endstage && label[b] == 2 {
			entryChild := inBlossom[endpoint[labelEnd[b]]]
			j := 0
			for idx, c := range childs {
				if c == entryChild {
					j = idx
					break
				}
			}
			L := len(childs)
			p := labelEnd[b]
			if j%2 == 0 {
				// Even index j: walk backwards j -> j-2 -> ... -> 0
				for k := j; k > 0; k -= 2 {
					assignLabel(endpoint[p], 2, p)
					// Internal matched child childs[k-1] was labeled S by assignLabel;
					// advance p to unmatched edge from childs[k-1] into childs[k-2]
					p = endps[k-2] ^ 1
				}
				// Label base child childs[0] as T without re-labeling external matched child
				baseChild := childs[0]
				vEntry := endpoint[p]
				label[vEntry] = 2
				label[baseChild] = 2
				labelEnd[vEntry] = p
				labelEnd[baseChild] = p
			} else {
				// Odd index j: walk forwards j -> j+2 -> ... -> L-1 -> 0
				assignLabel(endpoint[p], 2, p)
				for k := j + 1; k < L-1; k += 2 {
					// childs[k] was labeled S; advance to childs[k+1] via unmatched endps[k]
					q := endps[k]
					assignLabel(endpoint[q], 2, q)
				}
				qLast := endps[L-1]
				baseChild := childs[0]
				vEntry := endpoint[qLast]
				label[vEntry] = 2
				label[baseChild] = 2
				labelEnd[vEntry] = qLast
				labelEnd[baseChild] = qLast
			}
		}

		label[b] = 0
		labelEnd[b] = -1
		blossomChilds[b] = nil
		blossomEndps[b] = nil
		blossomBase[b] = -1
		dualVar[b] = 0
		unusedBlossoms = append(unusedBlossoms, b)
	}

	var augmentBlossom func(b, v int)
	augmentBlossom = func(b, v int) {
		t := v
		for blossomParent[t] != b {
			t = blossomParent[t]
		}
		if t >= n {
			augmentBlossom(t, v)
		}
		childs := blossomChilds[b]
		endps := blossomEndps[b]
		L := len(childs)
		i := 0
		for idx, c := range childs {
			if c == t {
				i = idx
				break
			}
		}
		if i > 0 {
			if i%2 == 0 {
				for j := 0; j < i; j += 2 {
					p := endps[j]
					x := endpoint[p^1]
					y := endpoint[p]
					if childs[j] >= n {
						augmentBlossom(childs[j], x)
					}
					if childs[j+1] >= n {
						augmentBlossom(childs[j+1], y)
					}
					mate[x] = p
					mate[y] = p ^ 1
				}
			} else {
				for j := i + 1; j < L; j += 2 {
					nextJ := (j + 1) % L
					p := endps[j]
					x := endpoint[p^1]
					y := endpoint[p]
					if childs[j] >= n {
						augmentBlossom(childs[j], x)
					}
					if childs[nextJ] >= n {
						augmentBlossom(childs[nextJ], y)
					}
					mate[x] = p
					mate[y] = p ^ 1
				}
			}
			rotChilds := make([]int, L)
			rotEndps := make([]int, L)
			for r := 0; r < L; r++ {
				rotChilds[r] = childs[(i+r)%L]
				rotEndps[r] = endps[(i+r)%L]
			}
			blossomChilds[b] = rotChilds
			blossomEndps[b] = rotEndps
		}
		blossomBase[b] = v
	}

	augmentMatching := func(k int) {
		v := endpoint[2*k]
		w := endpoint[2*k+1]
		pairStarts := [2][2]int{{v, 2*k + 1}, {w, 2 * k}}
		for _, st := range pairStarts {
			s := st[0]
			p := st[1]
			for {
				bs := inBlossom[s]
				if bs >= n {
					augmentBlossom(bs, s)
				}
				mate[s] = p
				if labelEnd[bs] == -1 {
					break
				}
				tVert := endpoint[labelEnd[bs]^1]
				bt := inBlossom[tVert]
				sNext := endpoint[labelEnd[bt]^1]
				jVert := endpoint[labelEnd[bt]]
				if bt >= n {
					augmentBlossom(bt, jVert)
				}
				mate[jVert] = labelEnd[bt] ^ 1
				s = sNext
				p = labelEnd[bt]
			}
		}
	}

	slack := func(k int) float64 {
		e := edges[k]
		return dualVar[e.U] + dualVar[e.V] - e.Weight
	}

	for stage := 0; stage < n; stage++ {
		for i := 0; i < 2*n; i++ {
			label[i] = 0
			labelEnd[i] = -1
		}
		queue = queue[:0]
		exposedCount := 0
		for v := 0; v < n; v++ {
			if mate[v] == -1 && label[inBlossom[v]] == 0 {
				assignLabel(v, 1, -1)
				exposedCount++
			}
		}
		if exposedCount == 0 {
			break
		}

		augmented := false
		for !augmented {
			// Scan queue of S-vertices AND scan any tight cross-blossom edges exposed by blossom expansions
			progress := true
			for progress && !augmented {
				progress = false
				for len(queue) > 0 && !augmented {
					v := queue[0]
					queue = queue[1:]
					if label[inBlossom[v]] != 1 {
						continue
					}
					for _, p := range neighbend[v] {
						k := p >> 1
						w := endpoint[p]
						if inBlossom[v] == inBlossom[w] {
							continue
						}
						if slack(k) <= eps {
							lw := label[inBlossom[w]]
							if lw == 0 {
								assignLabel(w, 2, p)
								progress = true
							} else if lw == 1 {
								base := scanBlossom(v, w)
								if base >= 0 {
									addBlossom(base, k)
									progress = true
								} else {
									augmentMatching(k)
									augmented = true
									break
								}
							}
						}
					}
				}
				if augmented {
					break
				}
				// Catch any tight edges from existing S-vertices to sub-blossoms revealed by expandBlossom
				for k := 0; k < m && !augmented; k++ {
					u := edges[k].U
					v := edges[k].V
					bu := inBlossom[u]
					bv := inBlossom[v]
					if bu == bv || slack(k) > eps {
						continue
					}
					lu, lv := label[bu], label[bv]
					if lu == 1 && lv == 0 {
						assignLabel(v, 2, 2*k+1)
						progress = true
					} else if lv == 1 && lu == 0 {
						assignLabel(u, 2, 2*k)
						progress = true
					} else if lu == 1 && lv == 1 {
						base := scanBlossom(u, v)
						if base >= 0 {
							addBlossom(base, k)
							progress = true
						} else {
							augmentMatching(k)
							augmented = true
							break
						}
					}
				}
			}
			if augmented {
				break
			}

			// Compute exact primal-dual step delta = min(delta1, delta2, delta3, delta4)
			deltaType := -1
			delta := math.Inf(1)
			var deltaEdge int
			var deltaBlossom int

			if !maxCardinality {
				deltaType = 1
				for v := 0; v < n; v++ {
					if label[inBlossom[v]] == 1 && dualVar[v] < delta {
						delta = dualVar[v]
					}
				}
			}

			for k := 0; k < m; k++ {
				u, v := edges[k].U, edges[k].V
				bu, bv := inBlossom[u], inBlossom[v]
				if bu == bv {
					continue
				}
				lu, lv := label[bu], label[bv]
				if (lu == 1 && lv == 0) || (lv == 1 && lu == 0) {
					d := slack(k)
					if d < delta {
						delta = d
						deltaType = 2
						deltaEdge = k
					}
				} else if lu == 1 && lv == 1 {
					d := 0.5 * slack(k)
					if d < delta {
						delta = d
						deltaType = 3
						deltaEdge = k
					}
				}
			}

			for b := n; b < 2*n; b++ {
				if blossomParent[b] == -1 && blossomBase[b] >= 0 && label[b] == 2 {
					if dualVar[b] < delta {
						delta = dualVar[b]
						deltaType = 4
						deltaBlossom = b
					}
				}
			}

			if deltaType == -1 || math.IsInf(delta, 1) {
				// No further augmenting path exists in the graph (even under MaxCardinality)
				deltaType = 1
				delta = 0
				if !maxCardinality {
					for v := 0; v < n; v++ {
						if label[inBlossom[v]] == 1 && dualVar[v] < delta {
							delta = dualVar[v]
						}
					}
				}
				break
			}

			// Apply dual step delta
			for v := 0; v < n; v++ {
				lv := label[inBlossom[v]]
				if lv == 1 {
					dualVar[v] -= delta
				} else if lv == 2 {
					dualVar[v] += delta
				}
			}
			for b := n; b < 2*n; b++ {
				if blossomParent[b] == -1 && blossomBase[b] >= 0 {
					if label[b] == 1 {
						dualVar[b] += delta
					} else if label[b] == 2 {
						dualVar[b] -= delta
					}
				}
			}

			if deltaType == 1 {
				break
			} else if deltaType == 2 {
				u, v := edges[deltaEdge].U, edges[deltaEdge].V
				if label[inBlossom[u]] == 1 {
					queue = append(queue, u)
				} else {
					queue = append(queue, v)
				}
			} else if deltaType == 3 {
				queue = append(queue, edges[deltaEdge].U)
			} else if deltaType == 4 {
				expandBlossom(deltaBlossom, false)
			}
		}

		if !augmented {
			break
		}

		// Expand zero-dual top-level S-blossoms at end of stage
		for b := n; b < 2*n; b++ {
			if blossomParent[b] == -1 && blossomBase[b] >= 0 && label[b] == 1 && dualVar[b] <= eps {
				expandBlossom(b, true)
			}
		}
	}

	mateEdge = make([]int, n)
	partner = make([]int, n)
	for v := 0; v < n; v++ {
		if mate[v] == -1 {
			mateEdge[v] = -1
			partner[v] = -1
		} else {
			mateEdge[v] = mate[v] >> 1
			partner[v] = endpoint[mate[v]]
		}
	}

	yPot = make([]float64, n)
	var sumY float64
	for v := 0; v < n; v++ {
		yv := dualVar[v]
		if !maxCardinality && math.Abs(yv) <= eps {
			yv = 0
		}
		yPot[v] = yv
		sumY += yv
	}

	var sumBlossomDual float64
	for b := n; b < 2*n; b++ {
		if blossomBase[b] >= 0 && dualVar[b] > eps {
			leaves := blossomLeaves(b)
			sort.Ints(leaves)
			zB := 2.0 * dualVar[b]
			activeBlossoms = append(activeBlossoms, OddBlossomDual{
				Vertices: leaves,
				DualZ:    zB,
			})
			sumBlossomDual += float64((len(leaves)-1)/2) * zB
		}
	}
	dualObj = sumY + sumBlossomDual

	return mateEdge, partner, yPot, activeBlossoms, dualObj, contractedCount, expandedCount
}

// BuildWeightedBlossomBenchmark constructs an 8-vertex non-bipartite benchmark consisting of two
// odd triangles {0,1,2} and {5,6,7} coupled through an internal bridge {2,3,4,5} where greedy
// matching is suboptimal and Edmonds' odd-blossom dual variables z_B > 0 are actively exercised.
func BuildWeightedBlossomBenchmark() (int, []Edge) {
	edges := []Edge{
		// Left odd triangle {0, 1, 2} with high-symmetry weights
		{U: 0, V: 1, Weight: 10.0},
		{U: 1, V: 2, Weight: 10.0},
		{U: 0, V: 2, Weight: 10.0},
		// Right odd triangle {5, 6, 7}
		{U: 5, V: 6, Weight: 10.0},
		{U: 6, V: 7, Weight: 10.0},
		{U: 5, V: 7, Weight: 10.0},
		// Central alternating stem forcing blossom rotation & expansion
		{U: 2, V: 3, Weight: 9.0},
		{U: 3, V: 4, Weight: 4.0},
		{U: 4, V: 5, Weight: 9.0},
		// Cross-chord creating a 5-cycle blossom {1, 2, 3, 4, 6}
		{U: 1, V: 4, Weight: 6.5},
		{U: 3, V: 6, Weight: 6.5},
	}
	return 8, edges
}
