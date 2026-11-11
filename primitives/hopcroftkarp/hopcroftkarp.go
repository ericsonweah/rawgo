// Package hopcroftkarp implements zero-dependency John E. Hopcroft & Richard M. Karp (1973)
// O(E * sqrt(V)) multi-source shortest-augmenting-path maximum bipartite matching, Konig minimum
// vertex cover and maximum independent set, Gallai minimum edge cover, Hall's Marriage Theorem
// maximum-deficiency witness extraction, and Dulmage-Mendelsohn (Pothen & Fan 1990) canonical
// coarse and fine block-upper-triangular structural decomposition.
package hopcroftkarp

import (
	"errors"
	"fmt"
	"sort"
)

// BipartiteEdge connects Left vertex U in [0, LeftSize) to Right vertex V in [0, RightSize).
type BipartiteEdge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// MatchingRequest configures Hopcroft-Karp bipartite matching and Dulmage-Mendelsohn analysis.
type MatchingRequest struct {
	LeftSize  int             `json:"left_size"`
	RightSize int             `json:"right_size"`
	Edges     []BipartiteEdge `json:"edges"`
}

// FineDMBlock describes one minimal square Hall block inside the well-determined Dulmage-Mendelsohn core.
type FineDMBlock struct {
	Index         int   `json:"index"`
	LeftVertices  []int `json:"left_vertices"`
	RightVertices []int `json:"right_vertices"`
	Dimension     int   `json:"dimension"`
}

// DulmageMendelsohnDecomposition partitions Left (rows/equations) and Right (columns/variables)
// into Underdetermined, Well-Determined (with fine square SCC blocks), and Overdetermined regions
// such that the permuted biadjacency matrix [L_U, L_W1..L_Ws, L_O] x [R_U, R_W1..R_Ws, R_O] is
// strictly block upper-triangular (zero below the block diagonal).
type DulmageMendelsohnDecomposition struct {
	UnderdeterminedLeft  []int         `json:"underdetermined_left"`
	UnderdeterminedRight []int         `json:"underdetermined_right"`
	WellDeterminedLeft   []int         `json:"well_determined_left"`
	WellDeterminedRight  []int         `json:"well_determined_right"`
	OverdeterminedLeft   []int         `json:"overdetermined_left"`
	OverdeterminedRight  []int         `json:"overdetermined_right"`
	FineSquareBlocks     []FineDMBlock `json:"fine_square_blocks"`
	RowPermutation       []int         `json:"row_permutation"`
	ColPermutation       []int         `json:"col_permutation"`
}

// MatchingResult summarizes the maximum bipartite matching, phase telemetry, dual covers,
// Hall deficiency certificate, Dulmage-Mendelsohn structural blocks, and formal verifiers.
type MatchingResult struct {
	LeftSize                                int                            `json:"left_size"`
	RightSize                               int                            `json:"right_size"`
	NumEdges                                int                            `json:"num_edges"`
	Cardinality                             int                            `json:"cardinality"`
	StructuralRankDeficiency                int                            `json:"structural_rank_deficiency"`
	MatchedPairs                            []BipartiteEdge                `json:"matched_pairs"`
	LeftMate                                []int                          `json:"left_mate"`
	RightMate                               []int                          `json:"right_mate"`
	PhaseCount                              int                            `json:"phase_count"`
	PhaseLengths                            []int                          `json:"phase_lengths"`
	PhaseAugmentations                      []int                          `json:"phase_augmentations"`
	KonigLeftVertexCover                    []int                          `json:"konig_left_vertex_cover"`
	KonigRightVertexCover                   []int                          `json:"konig_right_vertex_cover"`
	KonigCoverSize                          int                            `json:"konig_cover_size"`
	MaxIndependentLeft                      []int                          `json:"max_independent_left"`
	MaxIndependentRight                     []int                          `json:"max_independent_right"`
	MaxIndependentSetSize                   int                            `json:"max_independent_set_size"`
	HasIsolatedVertices                     bool                           `json:"has_isolated_vertices"`
	MinEdgeCover                            []BipartiteEdge                `json:"min_edge_cover,omitempty"`
	HallMarriageSatisfiedForLeft            bool                           `json:"hall_marriage_satisfied_for_left"`
	HallViolatedLeftSubset                  []int                          `json:"hall_violated_left_subset,omitempty"`
	HallViolatedRightNeighbors              []int                          `json:"hall_violated_right_neighbors,omitempty"`
	HallDeficiency                          int                            `json:"hall_deficiency"`
	DulmageMendelsohn                       DulmageMendelsohnDecomposition `json:"dulmage_mendelsohn"`
	ValidDisjointMatchingVerified           bool                           `json:"valid_disjoint_matching_verified"`
	StrictlyIncreasingPhaseLengthsVerified  bool                           `json:"strictly_increasing_phase_lengths_verified"`
	KonigStrongDualityVerified              bool                           `json:"konig_strong_duality_verified"`
	HallDeficiencyCertificateVerified       bool                           `json:"hall_deficiency_certificate_verified"`
	DMBlockUpperTriangularVerified          bool                           `json:"dm_block_upper_triangular_verified"`
}

// BuildSparseDAEBlockTriangularBenchmark builds an 8x8 sparse structural Jacobian with 3 coupled
// fine square Hall blocks (sizes 2, 3, 3) scrambled by row/column permutations so Dulmage-Mendelsohn
// recovers the exact 3-block upper-triangular Pothen-Fan form.
func BuildSparseDAEBlockTriangularBenchmark() MatchingRequest {
	// Canonical upper-triangular blocks before scrambling:
	// Block A: rows {0,1}, cols {0,1} (2-cycle)
	// Block B: rows {2,3,4}, cols {2,3,4} (3-cycle) with coupling (0,2), (1,4)
	// Block C: rows {5,6,7}, cols {5,6,7} (3-cycle) with coupling (3,5), (4,7)
	rowPerm := []int{5, 1, 7, 3, 0, 6, 2, 4}
	colPerm := []int{6, 2, 0, 7, 4, 1, 5, 3}
	canon := [][2]int{
		// Block A (2x2 irreducible)
		{0, 0}, {0, 1}, {1, 0}, {1, 1},
		// Block B (3x3 irreducible)
		{2, 2}, {2, 3}, {3, 3}, {3, 4}, {4, 4}, {4, 2},
		// Block C (3x3 irreducible)
		{5, 5}, {5, 6}, {6, 6}, {6, 7}, {7, 7}, {7, 5},
		// Upper off-diagonal couplings A -> B and B -> C
		{0, 2}, {1, 4}, {3, 5}, {4, 7},
	}
	edges := make([]BipartiteEdge, len(canon))
	for i, e := range canon {
		edges[i] = BipartiteEdge{U: rowPerm[e[0]], V: colPerm[e[1]]}
	}
	return MatchingRequest{
		LeftSize:  8,
		RightSize: 8,
		Edges:     edges,
	}
}

// BuildOverconstrainedHallDeficiencyBenchmark builds a rectangular/singular 7x7 bipartite system
// containing simultaneously an underdetermined block (1 row, 2 cols), a well-determined 3x3 block,
// and an overdetermined Hall-violating block (3 rows competing for only 2 cols).
func BuildOverconstrainedHallDeficiencyBenchmark() MatchingRequest {
	return MatchingRequest{
		LeftSize:  7,
		RightSize: 7,
		Edges: []BipartiteEdge{
			// Underdetermined region: Left {0} -> Right {0, 1}
			{U: 0, V: 0}, {U: 0, V: 1},
			// Coupling from Underdetermined cols to Well-determined? No: in [U, W, O] upper-triangular,
			// U rows can connect to W and O cols:
			{U: 0, V: 2},
			// Well-determined 3x3 cycle: Left {1,2,3} <-> Right {2,3,4}
			{U: 1, V: 2}, {U: 1, V: 3},
			{U: 2, V: 3}, {U: 2, V: 4},
			{U: 3, V: 4}, {U: 3, V: 2},
			// Coupling W rows -> O cols:
			{U: 2, V: 5},
			// Overdetermined Hall bottleneck: Left {4,5,6} only touch Right {5,6} (3 > 2, deficiency = 1)
			{U: 4, V: 5}, {U: 4, V: 6},
			{U: 5, V: 5},
			{U: 6, V: 6}, {U: 6, V: 5},
		},
	}
}

// Solve runs Hopcroft-Karp O(E*sqrt(V)) matching, Konig/Gallai dual extraction, Hall deficiency
// certification, and Dulmage-Mendelsohn coarse + fine block-upper-triangular decomposition.
func Solve(req MatchingRequest) (MatchingResult, error) {
	if req.LeftSize <= 0 || req.RightSize <= 0 {
		return MatchingResult{}, errors.New("hopcroftkarp: LeftSize and RightSize must be positive")
	}
	adjL := make([][]int, req.LeftSize)
	adjR := make([][]int, req.RightSize)
	seen := make(map[[2]int]bool, len(req.Edges))
	var cleanEdges []BipartiteEdge
	for _, e := range req.Edges {
		if e.U < 0 || e.U >= req.LeftSize || e.V < 0 || e.V >= req.RightSize {
			return MatchingResult{}, fmt.Errorf("hopcroftkarp: edge (%d, %d) out of range [0,%d)x[0,%d)", e.U, e.V, req.LeftSize, req.RightSize)
		}
		key := [2]int{e.U, e.V}
		if seen[key] {
			continue
		}
		seen[key] = true
		cleanEdges = append(cleanEdges, e)
		adjL[e.U] = append(adjL[e.U], e.V)
		adjR[e.V] = append(adjR[e.V], e.U)
	}
	for u := range adjL {
		sort.Ints(adjL[u])
	}
	for v := range adjR {
		sort.Ints(adjR[v])
	}

	pairU := make([]int, req.LeftSize)
	pairV := make([]int, req.RightSize)
	for i := range pairU {
		pairU[i] = -1
	}
	for i := range pairV {
		pairV[i] = -1
	}

	const inf = 1 << 29
	dist := make([]int, req.LeftSize)
	ptr := make([]int, req.LeftSize)
	var phaseLengths []int
	var phaseAugs []int

	bfs := func() (bool, int) {
		q := make([]int, 0, req.LeftSize)
		for u := 0; u < req.LeftSize; u++ {
			if pairU[u] == -1 {
				dist[u] = 0
				q = append(q, u)
			} else {
				dist[u] = inf
			}
		}
		shortestAugEdges := inf
		for head := 0; head < len(q); head++ {
			u := q[head]
			if dist[u] >= shortestAugEdges {
				continue
			}
			for _, v := range adjL[u] {
				pu := pairV[v]
				if pu == -1 {
					if 2*dist[u]+1 < shortestAugEdges {
						shortestAugEdges = 2*dist[u] + 1
					}
				} else if dist[pu] == inf {
					dist[pu] = dist[u] + 1
					q = append(q, pu)
				}
			}
		}
		return shortestAugEdges < inf, shortestAugEdges
	}

	var dfs func(u, targetDepth int) bool
	dfs = func(u, targetDepth int) bool {
		for ptr[u] < len(adjL[u]) {
			v := adjL[u][ptr[u]]
			ptr[u]++
			pu := pairV[v]
			if pu == -1 {
				if 2*dist[u]+1 == targetDepth {
					pairU[u] = v
					pairV[v] = u
					return true
				}
			} else if dist[pu] == dist[u]+1 && 2*dist[pu]+1 <= targetDepth {
				if dfs(pu, targetDepth) {
					pairU[u] = v
					pairV[v] = u
					return true
				}
			}
		}
		dist[u] = inf
		return false
	}

	cardinality := 0
	for {
		ok, augLen := bfs()
		if !ok {
			break
		}
		for u := range ptr {
			ptr[u] = 0
		}
		augs := 0
		for u := 0; u < req.LeftSize; u++ {
			if pairU[u] == -1 && dfs(u, augLen) {
				augs++
				cardinality++
			}
		}
		phaseLengths = append(phaseLengths, augLen)
		phaseAugs = append(phaseAugs, augs)
	}

	var matched []BipartiteEdge
	for u := 0; u < req.LeftSize; u++ {
		if pairU[u] != -1 {
			matched = append(matched, BipartiteEdge{U: u, V: pairU[u]})
		}
	}

	// 1. Alternating reachability from exposed Left vertices -> Overdetermined DM region (L_O, R_O) & Konig/Hall sets
	visLO := make([]bool, req.LeftSize)
	visRO := make([]bool, req.RightSize)
	qL := make([]int, 0, req.LeftSize)
	for u := 0; u < req.LeftSize; u++ {
		if pairU[u] == -1 {
			visLO[u] = true
			qL = append(qL, u)
		}
	}
	for head := 0; head < len(qL); head++ {
		u := qL[head]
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

	var konigL, konigR, indepL, indepR []int
	for u := 0; u < req.LeftSize; u++ {
		if !visLO[u] {
			konigL = append(konigL, u)
		} else {
			indepL = append(indepL, u)
		}
	}
	for v := 0; v < req.RightSize; v++ {
		if visRO[v] {
			konigR = append(konigR, v)
		} else {
			indepR = append(indepR, v)
		}
	}

	// Hall marriage deficiency certificate for Left
	hallOK := cardinality == req.LeftSize
	var hallS, hallNS []int
	hallDef := 0
	if !hallOK {
		hallS = append(hallS, indepL...)
		hallNS = append(hallNS, konigR...)
		hallDef = len(hallS) - len(hallNS)
	}

	// Gallai Minimum Edge Cover (defined iff no isolated vertices exist; size = |L| + |R| - |M*|)
	isolated := false
	for u := 0; u < req.LeftSize; u++ {
		if len(adjL[u]) == 0 {
			isolated = true
			break
		}
	}
	if !isolated {
		for v := 0; v < req.RightSize; v++ {
			if len(adjR[v]) == 0 {
				isolated = true
				break
			}
		}
	}
	var edgeCover []BipartiteEdge
	if !isolated {
		edgeCover = append(edgeCover, matched...)
		for u := 0; u < req.LeftSize; u++ {
			if pairU[u] == -1 {
				edgeCover = append(edgeCover, BipartiteEdge{U: u, V: adjL[u][0]})
			}
		}
		for v := 0; v < req.RightSize; v++ {
			if pairV[v] == -1 {
				edgeCover = append(edgeCover, BipartiteEdge{U: adjR[v][0], V: v})
			}
		}
	}

	// 2. Reverse alternating reachability from exposed Right vertices -> Underdetermined DM region (L_U, R_U)
	visLU := make([]bool, req.LeftSize)
	visRU := make([]bool, req.RightSize)
	qR := make([]int, 0, req.RightSize)
	for v := 0; v < req.RightSize; v++ {
		if pairV[v] == -1 {
			visRU[v] = true
			qR = append(qR, v)
		}
	}
	for head := 0; head < len(qR); head++ {
		v := qR[head]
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

	dm := buildDulmageMendelsohn(req.LeftSize, req.RightSize, adjL, pairU, visLO, visRO, visLU, visRU)

	// Formal verification checks
	validMatch := verifyValidMatching(req.LeftSize, req.RightSize, seen, pairU, pairV, cardinality)
	monoPhases := true
	for i := 1; i < len(phaseLengths); i++ {
		if phaseLengths[i] <= phaseLengths[i-1] {
			monoPhases = false
			break
		}
	}
	konigValid := verifyKonigAndIndependentSet(cleanEdges, konigL, konigR, indepL, indepR, cardinality, req.LeftSize, req.RightSize)
	hallValid := verifyHallCertificate(req.LeftSize, adjL, cardinality, hallOK, hallS, hallNS, hallDef)
	dmValid := verifyDMBlockUpperTriangular(req.LeftSize, req.RightSize, cleanEdges, dm)

	minDim := req.LeftSize
	if req.RightSize < minDim {
		minDim = req.RightSize
	}

	return MatchingResult{
		LeftSize:                               req.LeftSize,
		RightSize:                              req.RightSize,
		NumEdges:                               len(cleanEdges),
		Cardinality:                            cardinality,
		StructuralRankDeficiency:               minDim - cardinality,
		MatchedPairs:                           matched,
		LeftMate:                               pairU,
		RightMate:                              pairV,
		PhaseCount:                             len(phaseLengths),
		PhaseLengths:                           phaseLengths,
		PhaseAugmentations:                     phaseAugs,
		KonigLeftVertexCover:                   konigL,
		KonigRightVertexCover:                  konigR,
		KonigCoverSize:                         len(konigL) + len(konigR),
		MaxIndependentLeft:                     indepL,
		MaxIndependentRight:                    indepR,
		MaxIndependentSetSize:                  len(indepL) + len(indepR),
		HasIsolatedVertices:                    isolated,
		MinEdgeCover:                           edgeCover,
		HallMarriageSatisfiedForLeft:           hallOK,
		HallViolatedLeftSubset:                 hallS,
		HallViolatedRightNeighbors:             hallNS,
		HallDeficiency:                         hallDef,
		DulmageMendelsohn:                      dm,
		ValidDisjointMatchingVerified:          validMatch,
		StrictlyIncreasingPhaseLengthsVerified: monoPhases,
		KonigStrongDualityVerified:             konigValid,
		HallDeficiencyCertificateVerified:      hallValid,
		DMBlockUpperTriangularVerified:         dmValid,
	}, nil
}

func buildDulmageMendelsohn(leftSize, rightSize int, adjL [][]int, pairU []int, visLO, visRO, visLU, visRU []bool) DulmageMendelsohnDecomposition {
	var lU, rU, lW, rW, lO, rO []int
	coreIdxOfRight := make([]int, rightSize)
	for i := range coreIdxOfRight {
		coreIdxOfRight[i] = -1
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
			coreIdxOfRight[v] = idx
		}
	}
	for v := 0; v < rightSize; v++ {
		if visRU[v] {
			rU = append(rU, v)
		} else if visRO[v] {
			rO = append(rO, v)
		}
	}

	// Fine decomposition on the k x k well-determined core:
	// Node i represents matched pair (lW[i], rW[i]). An off-matching edge (lW[i], rW[j]) creates i -> j.
	// In Tarjan's DFS, SCCs are emitted in reverse topological order (sinks first).
	// Reversing the emitted list puts sources first (so every edge i -> j goes from earlier block p to later block q, p <= q),
	// making the permuted matrix block UPPER-triangular!
	k := len(lW)
	var fineBlocks []FineDMBlock
	if k > 0 {
		dag := make([][]int, k)
		for i, u := range lW {
			for _, v := range adjL[u] {
				j := coreIdxOfRight[v]
				if j >= 0 && j != i {
					dag[i] = append(dag[i], j)
				}
			}
		}
		dfn := make([]int, k)
		low := make([]int, k)
		onStack := make([]bool, k)
		var stack []int
		timer := 0
		var rawSCCs [][]int

		var strongConnect func(v int)
		strongConnect = func(v int) {
			timer++
			dfn[v] = timer
			low[v] = timer
			stack = append(stack, v)
			onStack[v] = true
			for _, w := range dag[v] {
				if dfn[w] == 0 {
					strongConnect(w)
					if low[w] < low[v] {
						low[v] = low[w]
					}
				} else if onStack[w] && dfn[w] < low[v] {
					low[v] = dfn[w]
				}
			}
			if low[v] == dfn[v] {
				var comp []int
				for {
					top := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					onStack[top] = false
					comp = append(comp, top)
					if top == v {
						break
					}
				}
				sort.Ints(comp)
				rawSCCs = append(rawSCCs, comp)
			}
		}

		for i := 0; i < k; i++ {
			if dfn[i] == 0 {
				strongConnect(i)
			}
		}

		// Reverse rawSCCs so source SCCs come first (p <= q for edges p -> q => upper-triangular).
		lWOrdered := make([]int, 0, k)
		rWOrdered := make([]int, 0, k)
		for idx := len(rawSCCs) - 1; idx >= 0; idx-- {
			comp := rawSCCs[idx]
			bl := make([]int, len(comp))
			br := make([]int, len(comp))
			for p, node := range comp {
				bl[p] = lW[node]
				br[p] = rW[node]
			}
			lWOrdered = append(lWOrdered, bl...)
			rWOrdered = append(rWOrdered, br...)
			fineBlocks = append(fineBlocks, FineDMBlock{
				Index:         len(fineBlocks),
				LeftVertices:  bl,
				RightVertices: br,
				Dimension:     len(comp),
			})
		}
		lW = lWOrdered
		rW = rWOrdered
	}

	rowPerm := make([]int, 0, leftSize)
	rowPerm = append(rowPerm, lU...)
	rowPerm = append(rowPerm, lW...)
	rowPerm = append(rowPerm, lO...)

	colPerm := make([]int, 0, rightSize)
	colPerm = append(colPerm, rU...)
	colPerm = append(colPerm, rW...)
	colPerm = append(colPerm, rO...)

	return DulmageMendelsohnDecomposition{
		UnderdeterminedLeft:  lU,
		UnderdeterminedRight: rU,
		WellDeterminedLeft:   lW,
		WellDeterminedRight:  rW,
		OverdeterminedLeft:   lO,
		OverdeterminedRight:  rO,
		FineSquareBlocks:     fineBlocks,
		RowPermutation:       rowPerm,
		ColPermutation:       colPerm,
	}
}

func verifyValidMatching(leftSize, rightSize int, seen map[[2]int]bool, pairU, pairV []int, card int) bool {
	cnt := 0
	for u := 0; u < leftSize; u++ {
		v := pairU[u]
		if v == -1 {
			continue
		}
		if v < 0 || v >= rightSize || pairV[v] != u || !seen[[2]int{u, v}] {
			return false
		}
		cnt++
	}
	for v := 0; v < rightSize; v++ {
		u := pairV[v]
		if u != -1 && (u < 0 || u >= leftSize || pairU[u] != v) {
			return false
		}
	}
	return cnt == card
}

func verifyKonigAndIndependentSet(edges []BipartiteEdge, kL, kR, iL, iR []int, card, leftSize, rightSize int) bool {
	if len(kL)+len(kR) != card {
		return false
	}
	if len(iL)+len(iR) != leftSize+rightSize-card {
		return false
	}
	inKL := make([]bool, leftSize)
	for _, u := range kL {
		inKL[u] = true
	}
	inKR := make([]bool, rightSize)
	for _, v := range kR {
		inKR[v] = true
	}
	inIL := make([]bool, leftSize)
	for _, u := range iL {
		inIL[u] = true
	}
	inIR := make([]bool, rightSize)
	for _, v := range iR {
		inIR[v] = true
	}
	for _, e := range edges {
		if !inKL[e.U] && !inKR[e.V] {
			return false
		}
		if inIL[e.U] && inIR[e.V] {
			return false
		}
	}
	return true
}

func verifyHallCertificate(leftSize int, adjL [][]int, card int, hallOK bool, hallS, hallNS []int, hallDef int) bool {
	if hallOK {
		return card == leftSize && hallDef == 0 && len(hallS) == 0
	}
	if card >= leftSize || len(hallS) == 0 {
		return false
	}
	nb := make(map[int]bool)
	for _, u := range hallS {
		for _, v := range adjL[u] {
			nb[v] = true
		}
	}
	if len(nb) != len(hallNS) {
		return false
	}
	for _, v := range hallNS {
		if !nb[v] {
			return false
		}
	}
	expectedDef := leftSize - card
	return len(hallS)-len(hallNS) == expectedDef && hallDef == expectedDef
}

func verifyDMBlockUpperTriangular(leftSize, rightSize int, edges []BipartiteEdge, dm DulmageMendelsohnDecomposition) bool {
	if len(dm.RowPermutation) != leftSize || len(dm.ColPermutation) != rightSize {
		return false
	}
	// Assign ordered block IDs:
	// 0 = Underdetermined (U)
	// 1..s = FineSquareBlocks[0..s-1]
	// s+1 = Overdetermined (O)
	s := len(dm.FineSquareBlocks)
	rowBlock := make([]int, leftSize)
	colBlock := make([]int, rightSize)
	for i := range rowBlock {
		rowBlock[i] = -1
	}
	for j := range colBlock {
		colBlock[j] = -1
	}
	for _, u := range dm.UnderdeterminedLeft {
		if rowBlock[u] != -1 {
			return false
		}
		rowBlock[u] = 0
	}
	for _, v := range dm.UnderdeterminedRight {
		if colBlock[v] != -1 {
			return false
		}
		colBlock[v] = 0
	}
	for bIdx, blk := range dm.FineSquareBlocks {
		if len(blk.LeftVertices) != len(blk.RightVertices) || len(blk.LeftVertices) == 0 {
			return false
		}
		for _, u := range blk.LeftVertices {
			if rowBlock[u] != -1 {
				return false
			}
			rowBlock[u] = 1 + bIdx
		}
		for _, v := range blk.RightVertices {
			if colBlock[v] != -1 {
				return false
			}
			colBlock[v] = 1 + bIdx
		}
	}
	for _, u := range dm.OverdeterminedLeft {
		if rowBlock[u] != -1 {
			return false
		}
		rowBlock[u] = s + 1
	}
	for _, v := range dm.OverdeterminedRight {
		if colBlock[v] != -1 {
			return false
		}
		colBlock[v] = s + 1
	}
	for u := 0; u < leftSize; u++ {
		if rowBlock[u] == -1 {
			return false
		}
	}
	for v := 0; v < rightSize; v++ {
		if colBlock[v] == -1 {
			return false
		}
		// Every vertex must be placed in exactly 1 block
	}
	// Upper-triangular block condition: for every edge (u, v), rowBlock[u] <= colBlock[v]!
	for _, e := range edges {
		if rowBlock[e.U] > colBlock[e.V] {
			return false
		}
	}
	return true
}
