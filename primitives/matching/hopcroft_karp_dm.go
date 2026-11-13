package matching

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/hopcroftkarp
// (Hopcroft-Karp O(E*sqrt(V)) matching, Hall deficiency witness & Dulmage-Mendelsohn Pothen-Fan decomposition).

import "sort"

// DMFineSquareBlock describes an irreducible square Hall block inside the well-determined core.
type DMFineSquareBlock struct {
	LeftVertices  []int `json:"left_vertices"`
	RightVertices []int `json:"right_vertices"`
	Dimension     int   `json:"dimension"`
}

// DulmageMendelsohnReport summarizes Hopcroft-Karp matching, Hall deficiency witness, and
// Dulmage-Mendelsohn coarse/fine block-upper-triangular decomposition in primitives/matching.
type DulmageMendelsohnReport struct {
	Cardinality                    int                 `json:"cardinality"`
	LeftMate                       []int               `json:"left_mate"`
	RightMate                      []int               `json:"right_mate"`
	HallDeficiency                 int                 `json:"hall_deficiency"`
	HallViolatedLeftSubset         []int               `json:"hall_violated_left_subset,omitempty"`
	HallViolatedRightNeighbors     []int               `json:"hall_violated_right_neighbors,omitempty"`
	UnderdeterminedLeft            []int               `json:"underdetermined_left"`
	UnderdeterminedRight           []int               `json:"underdetermined_right"`
	WellDeterminedLeft             []int               `json:"well_determined_left"`
	WellDeterminedRight            []int               `json:"well_determined_right"`
	OverdeterminedLeft             []int               `json:"overdetermined_left"`
	OverdeterminedRight            []int               `json:"overdetermined_right"`
	FineSquareBlocks               []DMFineSquareBlock `json:"fine_square_blocks"`
	KonigDualityVerified           bool                `json:"konig_duality_verified"`
	HallCertificateVerified        bool                `json:"hall_certificate_verified"`
	BlockUpperTriangularVerified   bool                `json:"block_upper_triangular_verified"`
}

// DecomposeDulmageMendelsohnAndHall computes a Hopcroft-Karp maximum bipartite matching,
// Hall maximum-deficiency subset witness, and Pothen-Fan Dulmage-Mendelsohn block-triangularization.
func DecomposeDulmageMendelsohnAndHall(leftSize, rightSize int, edges []Edge) (DulmageMendelsohnReport, error) {
	if leftSize <= 0 || rightSize <= 0 {
		return DulmageMendelsohnReport{}, ErrInvalidGraph
	}
	adjL := make([][]int, leftSize)
	adjR := make([][]int, rightSize)
	seen := make(map[[2]int]bool, len(edges))
	var clean []Edge
	for _, e := range edges {
		if e.U < 0 || e.U >= leftSize || e.V < 0 || e.V >= rightSize {
			continue
		}
		key := [2]int{e.U, e.V}
		if seen[key] {
			continue
		}
		seen[key] = true
		clean = append(clean, e)
		adjL[e.U] = append(adjL[e.U], e.V)
		adjR[e.V] = append(adjR[e.V], e.U)
	}
	for u := range adjL {
		sort.Ints(adjL[u])
	}
	for v := range adjR {
		sort.Ints(adjR[v])
	}

	pairU := make([]int, leftSize)
	pairV := make([]int, rightSize)
	for i := range pairU {
		pairU[i] = -1
	}
	for j := range pairV {
		pairV[j] = -1
	}

	const inf = 1 << 29
	dist := make([]int, leftSize)
	ptr := make([]int, leftSize)

	bfs := func() (bool, int) {
		q := make([]int, 0, leftSize)
		for u := 0; u < leftSize; u++ {
			if pairU[u] == -1 {
				dist[u] = 0
				q = append(q, u)
			} else {
				dist[u] = inf
			}
		}
		best := inf
		for h := 0; h < len(q); h++ {
			u := q[h]
			if dist[u] >= best {
				continue
			}
			for _, v := range adjL[u] {
				pu := pairV[v]
				if pu == -1 {
					if 2*dist[u]+1 < best {
						best = 2*dist[u] + 1
					}
				} else if dist[pu] == inf {
					dist[pu] = dist[u] + 1
					q = append(q, pu)
				}
			}
		}
		return best < inf, best
	}

	var dfs func(u, target int) bool
	dfs = func(u, target int) bool {
		for ptr[u] < len(adjL[u]) {
			v := adjL[u][ptr[u]]
			ptr[u]++
			pu := pairV[v]
			if pu == -1 {
				if 2*dist[u]+1 == target {
					pairU[u] = v
					pairV[v] = u
					return true
				}
			} else if dist[pu] == dist[u]+1 && 2*dist[pu]+1 <= target {
				if dfs(pu, target) {
					pairU[u] = v
					pairV[v] = u
					return true
				}
			}
		}
		dist[u] = inf
		return false
	}

	card := 0
	for {
		ok, target := bfs()
		if !ok {
			break
		}
		for u := range ptr {
			ptr[u] = 0
		}
		for u := 0; u < leftSize; u++ {
			if pairU[u] == -1 && dfs(u, target) {
				card++
			}
		}
	}

	// Alternating reachability from exposed Left -> Overdetermined (L_O, R_O)
	visLO := make([]bool, leftSize)
	visRO := make([]bool, rightSize)
	qL := make([]int, 0, leftSize)
	for u := 0; u < leftSize; u++ {
		if pairU[u] == -1 {
			visLO[u] = true
			qL = append(qL, u)
		}
	}
	for h := 0; h < len(qL); h++ {
		u := qL[h]
		for _, v := range adjL[u] {
			if pairU[u] != v && !visRO[v] {
				visRO[v] = true
				if pairV[v] != -1 && !visLO[pairV[v]] {
					visLO[pairV[v]] = true
					qL = append(qL, pairV[v])
				}
			}
		}
	}

	// Reverse alternating reachability from exposed Right -> Underdetermined (L_U, R_U)
	visLU := make([]bool, leftSize)
	visRU := make([]bool, rightSize)
	qR := make([]int, 0, rightSize)
	for v := 0; v < rightSize; v++ {
		if pairV[v] == -1 {
			visRU[v] = true
			qR = append(qR, v)
		}
	}
	for h := 0; h < len(qR); h++ {
		v := qR[h]
		for _, u := range adjR[v] {
			if pairV[v] != u && !visLU[u] {
				visLU[u] = true
				if pairU[u] != -1 && !visRU[pairU[u]] {
					visRU[pairU[u]] = true
					qR = append(qR, pairU[u])
				}
			}
		}
	}

	var lU, rU, lW, rW, lO, rO []int
	coreRight := make([]int, rightSize)
	for j := range coreRight {
		coreRight[j] = -1
	}
	for u := 0; u < leftSize; u++ {
		switch {
		case visLU[u]:
			lU = append(lU, u)
		case visLO[u]:
			lO = append(lO, u)
		default:
			idx := len(lW)
			lW = append(lW, u)
			v := pairU[u]
			rW = append(rW, v)
			coreRight[v] = idx
		}
	}
	for v := 0; v < rightSize; v++ {
		if visRU[v] {
			rU = append(rU, v)
		} else if visRO[v] {
			rO = append(rO, v)
		}
	}

	k := len(lW)
	var fine []DMFineSquareBlock
	if k > 0 {
		dag := make([][]int, k)
		for i, u := range lW {
			for _, v := range adjL[u] {
				j := coreRight[v]
				if j >= 0 && j != i {
					dag[i] = append(dag[i], j)
				}
			}
		}
		dfn := make([]int, k)
		low := make([]int, k)
		onStack := make([]bool, k)
		var st []int
		timer := 0
		var raw [][]int
		var scc func(v int)
		scc = func(v int) {
			timer++
			dfn[v] = timer
			low[v] = timer
			st = append(st, v)
			onStack[v] = true
			for _, w := range dag[v] {
				if dfn[w] == 0 {
					scc(w)
					if low[w] < low[v] {
						low[v] = low[w]
					}
				} else if onStack[w] && dfn[w] < low[v] {
					low[v] = dfn[w]
				}
			}
			if low[v] == dfn[v] {
				var c []int
				for {
					top := st[len(st)-1]
					st = st[:len(st)-1]
					onStack[top] = false
					c = append(c, top)
					if top == v {
						break
					}
				}
				sort.Ints(c)
				raw = append(raw, c)
			}
		}
		for i := 0; i < k; i++ {
			if dfn[i] == 0 {
				scc(i)
			}
		}
		var lWO, rWO []int
		for idx := len(raw) - 1; idx >= 0; idx-- {
			c := raw[idx]
			bl := make([]int, len(c))
			br := make([]int, len(c))
			for p, n := range c {
				bl[p] = lW[n]
				br[p] = rW[n]
			}
			lWO = append(lWO, bl...)
			rWO = append(rWO, br...)
			fine = append(fine, DMFineSquareBlock{LeftVertices: bl, RightVertices: br, Dimension: len(c)})
		}
		lW, rW = lWO, rWO
	}

	// Verify Konig cover, Hall deficiency, and block-upper-triangular zero property
	kSize := (leftSize - len(lO)) + len(rO)
	konigOK := kSize == card
	for _, e := range clean {
		if visLO[e.U] && !visRO[e.V] {
			konigOK = false
			break
		}
	}

	var hallS, hallNS []int
	hallDef := leftSize - card
	hallOK := true
	if hallDef > 0 {
		hallS = append(hallS, lO...)
		hallNS = append(hallNS, rO...)
		hallOK = len(hallS)-len(hallNS) == hallDef
	}

	rowBlk := make([]int, leftSize)
	colBlk := make([]int, rightSize)
	for _, u := range lU {
		rowBlk[u] = 0
	}
	for _, v := range rU {
		colBlk[v] = 0
	}
	for idx, b := range fine {
		for _, u := range b.LeftVertices {
			rowBlk[u] = 1 + idx
		}
		for _, v := range b.RightVertices {
			colBlk[v] = 1 + idx
		}
	}
	for _, u := range lO {
		rowBlk[u] = 1 + len(fine)
	}
	for _, v := range rO {
		colBlk[v] = 1 + len(fine)
	}
	triOK := true
	for _, e := range clean {
		if rowBlk[e.U] > colBlk[e.V] {
			triOK = false
			break
		}
	}

	return DulmageMendelsohnReport{
		Cardinality:                  card,
		LeftMate:                     pairU,
		RightMate:                    pairV,
		HallDeficiency:               hallDef,
		HallViolatedLeftSubset:       hallS,
		HallViolatedRightNeighbors:   hallNS,
		UnderdeterminedLeft:          lU,
		UnderdeterminedRight:         rU,
		WellDeterminedLeft:           lW,
		WellDeterminedRight:          rW,
		OverdeterminedLeft:           lO,
		OverdeterminedRight:          rO,
		FineSquareBlocks:             fine,
		KonigDualityVerified:         konigOK,
		HallCertificateVerified:      hallOK,
		BlockUpperTriangularVerified: triOK,
	}, nil
}
