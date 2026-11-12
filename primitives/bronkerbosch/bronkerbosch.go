// Package bronkerbosch implements Coen Bron & Joep Kerbosch (1973), Etsuji Tomita,
// Akira Tanaka & Haruhisa Takahashi (2006), and David Eppstein, Maarten Loffler &
// Darren Strash (2010) Degeneracy-Ordered Pivoted Maximal Clique Enumeration alongside
// Patric R. J. Ostergard / Tomita-Seki / DSATUR Weighted-Coloring Branch-and-Bound
// Maximum Cardinality and Maximum-Weight Clique Optimization with 100% Go stdlib.
package bronkerbosch

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"sort"
)

var (
	// ErrInvalidGraph indicates invalid vertex count, out-of-range edge endpoints, or non-positive vertex weights.
	ErrInvalidGraph = errors.New("bronkerbosch: invalid vertex count, edge endpoint, or vertex weights")
)

// Edge represents an undirected simple graph edge {U, V}.
type Edge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// Clique summarizes a complete subgraph and its total vertex weight.
type Clique struct {
	Vertices []int   `json:"vertices"`
	Size     int     `json:"size"`
	Weight   float64 `json:"weight"`
}

// SolveRequest configures Degeneracy-Ordered + Tomita-Pivoted Bron-Kerbosch maximal clique
// enumeration and DSATUR / Weighted-Coloring Branch-and-Bound Maximum-Weight Clique optimization.
type SolveRequest struct {
	Name                  string    `json:"name,omitempty"`
	NumVertices           int       `json:"num_vertices"`
	Edges                 []Edge    `json:"edges"`
	VertexWeights         []float64 `json:"vertex_weights,omitempty"`          // optional positive weights (default 1.0)
	SkipEnumeration       bool      `json:"skip_enumeration,omitempty"`        // if true, runs only BnB max-clique/max-weight-clique
	MaxEnumeratedCliques  int       `json:"max_enumerated_cliques,omitempty"`  // cap on stored MaximalCliques (0 = 100000)
	VerifyExactBruteForce bool      `json:"verify_exact_brute_force,omitempty"` // independent 2^n verification when n <= 22
}

// SolveResult reports maximal cliques, k-core degeneracy ordering, DSATUR chromatic bounds,
// exact maximum-cardinality and maximum-weight cliques, and formal mathematical certificates.
type SolveResult struct {
	Name                           string    `json:"name,omitempty"`
	NumVertices                    int       `json:"num_vertices"`
	NumSimpleEdges                 int       `json:"num_simple_edges"`
	Degeneracy                     int       `json:"degeneracy"`
	DegeneracyOrder                []int     `json:"degeneracy_order"`
	CoreNumbers                    []int     `json:"core_numbers"`
	DSATURChromaticBound           int       `json:"dsatur_chromatic_bound"`
	DSATURColoring                 []int     `json:"dsatur_coloring"`
	WeightedColorBound             float64   `json:"weighted_color_bound"`
	MaximalCliqueCount             int       `json:"maximal_clique_count"`
	MaximalCliques                 [][]int   `json:"maximal_cliques,omitempty"`
	CliqueNumberOmega              int       `json:"clique_number_omega"`
	MaximumCardinalityClique       []int     `json:"maximum_cardinality_clique"`
	MaxWeightClique                Clique    `json:"max_weight_clique"`
	TomitaRecursiveCalls           int       `json:"tomita_recursive_calls"`
	BranchAndBoundNodes            int       `json:"branch_and_bound_nodes"`
	ColorBoundPrunes               int       `json:"color_bound_prunes"`
	AllCliquesCompleteVerified     bool      `json:"all_cliques_complete_verified"`
	AllCliquesMaximalVerified      bool      `json:"all_cliques_maximal_verified"`
	DegeneracyBoundVerified        bool      `json:"degeneracy_bound_verified"`
	MaxWeightGlobalOptimumVerified bool      `json:"max_weight_global_optimum_verified"`
	ChromaticUpperBoundVerified    bool      `json:"chromatic_upper_bound_verified"`
}

// ComplementEdges returns the simple complement edge set E(G^c) over 0..numVertices-1,
// reducing Maximum-Weight Independent Set (MWIS) on G directly to Maximum-Weight Clique on G^c.
func ComplementEdges(numVertices int, edges []Edge) ([]Edge, error) {
	if numVertices <= 0 {
		return nil, ErrInvalidGraph
	}
	adj := make([][]bool, numVertices)
	for i := range adj {
		adj[i] = make([]bool, numVertices)
	}
	for _, e := range edges {
		if e.U < 0 || e.U >= numVertices || e.V < 0 || e.V >= numVertices {
			return nil, fmt.Errorf("%w: edge (%d,%d) out of [0,%d)", ErrInvalidGraph, e.U, e.V, numVertices)
		}
		if e.U != e.V {
			adj[e.U][e.V] = true
			adj[e.V][e.U] = true
		}
	}
	var comp []Edge
	for u := 0; u < numVertices; u++ {
		for v := u + 1; v < numVertices; v++ {
			if !adj[u][v] {
				comp = append(comp, Edge{U: u, V: v})
			}
		}
	}
	return comp, nil
}

// BuildMoonMoserGraph constructs the extremal Moon-Moser complete k-partite graph K_{3,3,...,3}
// on n = 3*kParts vertices, which possesses the theoretical maximum 3^(n/3) maximal cliques
// over all n-vertex graphs (Moon & Moser, Israel J. Math. 1965).
func BuildMoonMoserGraph(kParts int) SolveRequest {
	if kParts < 1 {
		kParts = 3
	}
	n := 3 * kParts
	var edges []Edge
	for p1 := 0; p1 < kParts; p1++ {
		for p2 := p1 + 1; p2 < kParts; p2++ {
			for a := 0; a < 3; a++ {
				u := 3*p1 + a
				for b := 0; b < 3; b++ {
					v := 3*p2 + b
					edges = append(edges, Edge{U: u, V: v})
				}
			}
		}
	}
	return SolveRequest{
		Name:                  fmt.Sprintf("moon_moser_K3x%d", kParts),
		NumVertices:           n,
		Edges:                 edges,
		VerifyExactBruteForce: n <= 18,
	}
}

// BuildMoonMoser3n3Benchmark constructs the canonical 9-vertex Moon-Moser tripartite graph K_{3,3,3}
// possessing exactly 3^(9/3) = 27 maximal cliques, degeneracy d = 6, omega = 3, and chi = 3.
func BuildMoonMoser3n3Benchmark() SolveRequest {
	return BuildMoonMoserGraph(3)
}

// BuildWeightedComplementIndependentSetBenchmark constructs a 14-vertex conflict graph G and
// converts it via graph complementation into G^c so Maximum-Weight Clique solves exact
// Maximum-Weight Independent Set (MWIS), featuring a decoupled topology where the maximum-cardinality
// clique (size 5, weight 21.0) is strictly suboptimal compared to the unique maximum-weight clique
// (size 4, weight 29.5).
func BuildWeightedComplementIndependentSetBenchmark() SolveRequest {
	const n = 14
	// Conflict graph H:
	// - Independent set S_heavy = {1, 4, 8, 12} of size 4 has zero internal conflicts and weight 7.5+8.0+7.2+6.8 = 29.5
	// - Independent set S_card  = {0, 2, 5, 9, 13} of size 5 has zero internal conflicts and weight 4.0+4.2+4.1+4.4+4.3 = 21.0
	// Add dense cross-conflicts between S_heavy, S_card, and bridge nodes {3, 6, 7, 10, 11}.
	weights := []float64{
		4.0, // 0 (S_card)
		7.5, // 1 (S_heavy)
		4.2, // 2 (S_card)
		5.1, // 3 (bridge)
		8.0, // 4 (S_heavy)
		4.1, // 5 (S_card)
		5.4, // 6 (bridge)
		4.9, // 7 (bridge)
		7.2, // 8 (S_heavy)
		4.4, // 9 (S_card)
		5.6, // 10 (bridge)
		5.0, // 11 (bridge)
		6.8, // 12 (S_heavy)
		4.3, // 13 (S_card)
	}
	sHeavy := map[int]bool{1: true, 4: true, 8: true, 12: true}
	sCard := map[int]bool{0: true, 2: true, 5: true, 9: true, 13: true}

	var conflicts []Edge
	// Every vertex in S_heavy conflicts with every vertex in S_card except (1,0) to create non-trivial overlap
	for h := range sHeavy {
		for c := range sCard {
			if !(h == 1 && c == 0) {
				conflicts = append(conflicts, Edge{U: h, V: c})
			}
		}
	}
	// Bridge conflicts ensuring no bridge vertex can augment S_heavy or S_card into a heavier independent set
	bridgePairs := [][2]int{
		{3, 1}, {3, 4}, {3, 0}, {3, 2}, {3, 5}, {3, 6},
		{6, 4}, {6, 8}, {6, 2}, {6, 5}, {6, 9}, {6, 7},
		{7, 1}, {7, 12}, {7, 0}, {7, 9}, {7, 13}, {7, 10},
		{10, 8}, {10, 12}, {10, 5}, {10, 9}, {10, 13}, {10, 11},
		{11, 1}, {11, 4}, {11, 8}, {11, 0}, {11, 2}, {11, 13},
		{0, 12}, // block {0, 1, 4, 8, 12} since (0,4),(0,8),(0,12) already conflict
	}
	for _, bp := range bridgePairs {
		conflicts = append(conflicts, Edge{U: bp[0], V: bp[1]})
	}
	compEdges, _ := ComplementEdges(n, conflicts)
	return SolveRequest{
		Name:                  "weighted_complement_mwis_14",
		NumVertices:           n,
		Edges:                 compEdges,
		VertexWeights:         weights,
		VerifyExactBruteForce: true,
	}
}

// ============================================================================
// Word-Sliced Bitset Helpers
// ============================================================================

type bitset []uint64

func newBitset(words int) bitset {
	return make([]uint64, words)
}

func (b bitset) set(u int) {
	b[u>>6] |= 1 << (uint(u) & 63)
}

func (b bitset) clear(u int) {
	b[u>>6] &^= 1 << (uint(u) & 63)
}

func (b bitset) has(u int) bool {
	return (b[u>>6] & (1 << (uint(u) & 63))) != 0
}

func (b bitset) isEmpty() bool {
	for _, w := range b {
		if w != 0 {
			return false
		}
	}
	return true
}

func intersectBitset(a, b bitset) bitset {
	out := make([]uint64, len(a))
	for i := range a {
		out[i] = a[i] & b[i]
	}
	return out
}

func intersectCount(a, b bitset) int {
	cnt := 0
	for i := range a {
		cnt += bits.OnesCount64(a[i] & b[i])
	}
	return cnt
}

func diffBitset(a, b bitset) bitset {
	out := make([]uint64, len(a))
	for i := range a {
		out[i] = a[i] &^ b[i]
	}
	return out
}

func unionBitset(a, b bitset) bitset {
	out := make([]uint64, len(a))
	for i := range a {
		out[i] = a[i] | b[i]
	}
	return out
}

func cloneBitset(a bitset) bitset {
	out := make([]uint64, len(a))
	copy(out, a)
	return out
}

// Solve executes Matula-Beck k-core degeneracy ordering, Eppstein-Loffler-Strash + Tomita
// pivoted maximal clique enumeration, DSATUR proper vertex coloring, and Ostergard / Weighted-Coloring
// Branch-and-Bound maximum-cardinality and maximum-weight clique optimization.
func Solve(req SolveRequest) (SolveResult, error) {
	n := req.NumVertices
	if n <= 0 {
		return SolveResult{}, ErrInvalidGraph
	}
	weights := make([]float64, n)
	uniformWeights := len(req.VertexWeights) == 0
	if uniformWeights {
		for i := 0; i < n; i++ {
			weights[i] = 1.0
		}
	} else {
		if len(req.VertexWeights) != n {
			return SolveResult{}, fmt.Errorf("%w: vertex_weights length %d != %d", ErrInvalidGraph, len(req.VertexWeights), n)
		}
		for i, w := range req.VertexWeights {
			if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
				return SolveResult{}, fmt.Errorf("%w: vertex weight[%d]=%v must be finite > 0", ErrInvalidGraph, i, w)
			}
			weights[i] = w
		}
	}

	words := (n + 63) >> 6
	adj := make([]bitset, n)
	adjList := make([][]int, n)
	for i := 0; i < n; i++ {
		adj[i] = newBitset(words)
	}
	numEdges := 0
	for _, e := range req.Edges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n {
			return SolveResult{}, fmt.Errorf("%w: edge (%d,%d) out of range [0,%d)", ErrInvalidGraph, e.U, e.V, n)
		}
		if e.U == e.V || adj[e.U].has(e.V) {
			continue
		}
		adj[e.U].set(e.V)
		adj[e.V].set(e.U)
		adjList[e.U] = append(adjList[e.U], e.V)
		adjList[e.V] = append(adjList[e.V], e.U)
		numEdges++
	}
	for i := 0; i < n; i++ {
		sort.Ints(adjList[i])
	}

	// 1. Matula-Beck O(V + E) smallest-last k-core degeneracy ordering
	degOrder, coreNums, degeneracy := computeMatulaBeckDegeneracy(n, adjList)
	posInDeg := make([]int, n)
	for idx, v := range degOrder {
		posInDeg[v] = idx
	}

	// 2. DSATUR proper vertex coloring + weighted color-class upper bound
	dsaturColors, numColors, weightedColorUB := computeDSATURColoring(n, adjList, weights)

	// 3. Eppstein-Loffler-Strash outer degeneracy loop + Tomita-Tanaka-Takahashi pivoted inner expansion
	maxCliquesCap := req.MaxEnumeratedCliques
	if maxCliquesCap <= 0 {
		maxCliquesCap = 100000
	}
	var maximalCliques [][]int
	totalMaximalCount := 0
	tomitaCalls := 0

	if !req.SkipEnumeration {
		var tomitaExpand func(r []int, p, x bitset)
		tomitaExpand = func(r []int, p, x bitset) {
			tomitaCalls++
			if p.isEmpty() {
				if x.isEmpty() {
					totalMaximalCount++
					if len(maximalCliques) < maxCliquesCap {
						c := append([]int(nil), r...)
						sort.Ints(c)
						maximalCliques = append(maximalCliques, c)
					}
				}
				return
			}
			// Choose pivot u in P union X maximizing |P intersect N(u)|
			px := unionBitset(p, x)
			pivot := -1
			bestInter := -1
			for wi, word := range px {
				for word != 0 {
					tz := bits.TrailingZeros64(word)
					u := (wi << 6) + tz
					word &= word - 1
					if cnt := intersectCount(p, adj[u]); cnt > bestInter {
						bestInter = cnt
						pivot = u
					}
				}
			}

			cands := diffBitset(p, adj[pivot])
			rNext := make([]int, len(r)+1)
			copy(rNext, r)
			for wi, word := range cands {
				for word != 0 {
					tz := bits.TrailingZeros64(word)
					v := (wi << 6) + tz
					word &= word - 1

					rNext[len(r)] = v
					tomitaExpand(rNext, intersectBitset(p, adj[v]), intersectBitset(x, adj[v]))
					p.clear(v)
					x.set(v)
				}
			}
		}

		for idx, v := range degOrder {
			p := newBitset(words)
			x := newBitset(words)
			for _, u := range adjList[v] {
				if posInDeg[u] > idx {
					p.set(u)
				} else {
					x.set(u)
				}
			}
			tomitaExpand([]int{v}, p, x)
		}

		sort.Slice(maximalCliques, func(a, b int) bool {
			if len(maximalCliques[a]) != len(maximalCliques[b]) {
				return len(maximalCliques[a]) > len(maximalCliques[b])
			}
			for k := range maximalCliques[a] {
				if maximalCliques[a][k] != maximalCliques[b][k] {
					return maximalCliques[a][k] < maximalCliques[b][k]
				}
			}
			return false
		})
	}

	// 4. Weighted-Coloring Branch-and-Bound Maximum-Weight Clique & Maximum-Cardinality Clique
	maxWeightVerts, maxWeightVal, bnbNodesW, prunesW := solveMaxWeightCliqueBnB(n, words, adj, weights)
	var maxCardVerts []int
	bnbNodesTotal := bnbNodesW
	prunesTotal := prunesW
	if uniformWeights {
		maxCardVerts = append([]int(nil), maxWeightVerts...)
	} else {
		unitWeights := make([]float64, n)
		for i := range unitWeights {
			unitWeights[i] = 1.0
		}
		var bnbC, prC int
		maxCardVerts, _, bnbC, prC = solveMaxWeightCliqueBnB(n, words, adj, unitWeights)
		bnbNodesTotal += bnbC
		prunesTotal += prC
	}
	omega := len(maxCardVerts)

	// 5. Formal Mathematical Invariant & Certificate Verification
	completeOK := verifyClique(n, adj, maxWeightVerts) && verifyClique(n, adj, maxCardVerts)
	maximalOK := true
	if !req.SkipEnumeration && len(maximalCliques) == totalMaximalCount {
		seen := make(map[string]bool, len(maximalCliques))
		for _, cl := range maximalCliques {
			if !verifyClique(n, adj, cl) {
				completeOK = false
				break
			}
			key := fmt.Sprint(cl)
			if seen[key] {
				completeOK = false
				break
			}
			seen[key] = true
			if !verifyMaximal(n, words, adj, cl) {
				maximalOK = false
				break
			}
		}
	}

	degOK := verifyDegeneracy(n, adjList, degOrder, posInDeg, coreNums, degeneracy) && (omega <= degeneracy+1)
	chromOK := verifyProperColoring(n, adjList, dsaturColors, numColors) &&
		(omega <= numColors) &&
		(maxWeightVal <= weightedColorUB+1e-9)

	// Cross-verify global optimum of MaxWeightClique
	sumW := 0.0
	for _, v := range maxWeightVerts {
		sumW += weights[v]
	}
	optOK := verifyClique(n, adj, maxWeightVerts) && math.Abs(sumW-maxWeightVal) <= 1e-11
	if optOK && !req.SkipEnumeration && len(maximalCliques) == totalMaximalCount {
		// Because all weights > 0, every maximum-weight clique is a maximal clique!
		bestEnumW := 0.0
		bestEnumCard := 0
		for _, cl := range maximalCliques {
			if len(cl) > bestEnumCard {
				bestEnumCard = len(cl)
			}
			cw := 0.0
			for _, v := range cl {
				cw += weights[v]
			}
			if cw > bestEnumW {
				bestEnumW = cw
			}
		}
		if math.Abs(bestEnumW-maxWeightVal) > 1e-9 || bestEnumCard != omega {
			optOK = false
		}
	}
	if optOK && (req.VerifyExactBruteForce || n <= 16) && n <= 22 {
		bfW, bfCard, bfMaximal := bruteForceVerify(n, adj, weights)
		if math.Abs(bfW-maxWeightVal) > 1e-9 || bfCard != omega {
			optOK = false
		}
		if !req.SkipEnumeration && bfMaximal != totalMaximalCount {
			maximalOK = false
		}
	}

	return SolveResult{
		Name:                           req.Name,
		NumVertices:                    n,
		NumSimpleEdges:                 numEdges,
		Degeneracy:                     degeneracy,
		DegeneracyOrder:                degOrder,
		CoreNumbers:                    coreNums,
		DSATURChromaticBound:           numColors,
		DSATURColoring:                 dsaturColors,
		WeightedColorBound:             weightedColorUB,
		MaximalCliqueCount:             totalMaximalCount,
		MaximalCliques:                 maximalCliques,
		CliqueNumberOmega:              omega,
		MaximumCardinalityClique:       maxCardVerts,
		MaxWeightClique:                Clique{Vertices: maxWeightVerts, Size: len(maxWeightVerts), Weight: maxWeightVal},
		TomitaRecursiveCalls:           tomitaCalls,
		BranchAndBoundNodes:            bnbNodesTotal,
		ColorBoundPrunes:               prunesTotal,
		AllCliquesCompleteVerified:     completeOK,
		AllCliquesMaximalVerified:      maximalOK,
		DegeneracyBoundVerified:        degOK,
		MaxWeightGlobalOptimumVerified: optOK,
		ChromaticUpperBoundVerified:    chromOK,
	}, nil
}

func computeMatulaBeckDegeneracy(n int, adjList [][]int) (order []int, core []int, degeneracy int) {
	deg := make([]int, n)
	maxDeg := 0
	for v := 0; v < n; v++ {
		deg[v] = len(adjList[v])
		if deg[v] > maxDeg {
			maxDeg = deg[v]
		}
	}
	buckets := make([][]int, maxDeg+1)
	for v := 0; v < n; v++ {
		buckets[deg[v]] = append(buckets[deg[v]], v)
	}
	removed := make([]bool, n)
	core = make([]int, n)
	order = make([]int, 0, n)
	minBucket := 0

	for len(order) < n {
		for minBucket <= maxDeg && len(buckets[minBucket]) == 0 {
			minBucket++
		}
		b := buckets[minBucket]
		v := b[len(b)-1]
		buckets[minBucket] = b[:len(b)-1]
		if removed[v] {
			continue
		}
		removed[v] = true
		if minBucket > degeneracy {
			degeneracy = minBucket
		}
		core[v] = degeneracy
		order = append(order, v)

		for _, u := range adjList[v] {
			if !removed[u] {
				deg[u]--
				buckets[deg[u]] = append(buckets[deg[u]], u)
				if deg[u] < minBucket {
					minBucket = deg[u]
				}
			}
		}
	}
	return order, core, degeneracy
}

func computeDSATURColoring(n int, adjList [][]int, weights []float64) ([]int, int, float64) {
	colors := make([]int, n)
	for i := range colors {
		colors[i] = -1
	}
	adjColorSet := make([]map[int]bool, n)
	for i := 0; i < n; i++ {
		adjColorSet[i] = make(map[int]bool)
	}
	numColors := 0
	used := make([]bool, n+1)

	for step := 0; step < n; step++ {
		bestV := -1
		bestSat := -1
		bestDeg := -1
		bestW := -1.0
		for v := 0; v < n; v++ {
			if colors[v] != -1 {
				continue
			}
			sat := len(adjColorSet[v])
			d := len(adjList[v])
			w := weights[v]
			if sat > bestSat ||
				(sat == bestSat && d > bestDeg) ||
				(sat == bestSat && d == bestDeg && w > bestW) {
				bestV = v
				bestSat = sat
				bestDeg = d
				bestW = w
			}
		}
		for i := 0; i <= numColors; i++ {
			used[i] = false
		}
		for c := range adjColorSet[bestV] {
			if c <= numColors {
				used[c] = true
			}
		}
		chosen := 0
		for used[chosen] {
			chosen++
		}
		colors[bestV] = chosen
		if chosen+1 > numColors {
			numColors = chosen + 1
		}
		for _, u := range adjList[bestV] {
			if colors[u] == -1 {
				adjColorSet[u][chosen] = true
			}
		}
	}

	maxClassW := make([]float64, numColors)
	for v, c := range colors {
		if weights[v] > maxClassW[c] {
			maxClassW[c] = weights[v]
		}
	}
	totalBound := 0.0
	for _, mw := range maxClassW {
		totalBound += mw
	}
	return colors, numColors, totalBound
}

func solveMaxWeightCliqueBnB(n, words int, adj []bitset, weights []float64) ([]int, float64, int, int) {
	// Pre-sort vertices by weight descending (tie-break by degree descending) for tight weighted color classes!
	weightDesc := make([]int, n)
	for i := 0; i < n; i++ {
		weightDesc[i] = i
	}
	sort.Slice(weightDesc, func(a, b int) bool {
		ua, ub := weightDesc[a], weightDesc[b]
		if math.Abs(weights[ua]-weights[ub]) > 1e-15 {
			return weights[ua] > weights[ub]
		}
		if cntA, cntB := intersectCount(adj[ua], adj[ua]), intersectCount(adj[ub], adj[ub]); cntA != cntB {
			return cntA > cntB
		}
		return ua < ub
	})

	var bestClique []int
	bestWeight := 0.0
	// Seed bestWeight with heaviest single vertex (and heaviest greedy clique from each vertex)
	for _, start := range weightDesc {
		cur := []int{start}
		cw := weights[start]
		cand := cloneBitset(adj[start])
		for _, u := range weightDesc {
			if cand.has(u) {
				cur = append(cur, u)
				cw += weights[u]
				for i := range cand {
					cand[i] &= adj[u][i]
				}
			}
		}
		if cw > bestWeight+1e-12 {
			bestWeight = cw
			bestClique = cur
		}
	}

	nodes := 0
	prunes := 0

	var expand func(cur []int, curW float64, cand bitset)
	expand = func(cur []int, curW float64, cand bitset) {
		nodes++
		if cand.isEmpty() {
			if curW > bestWeight+1e-12 {
				bestWeight = curW
				bestClique = append([]int(nil), cur...)
			}
			return
		}

		// Partition cand into independent color classes scanning vertices in descending weight order.
		var classBits []bitset
		var classVerts [][]int
		var classMaxW []float64

		for _, u := range weightDesc {
			if !cand.has(u) {
				continue
			}
			placed := false
			for ci := range classBits {
				if intersectCount(classBits[ci], adj[u]) == 0 {
					classBits[ci].set(u)
					classVerts[ci] = append(classVerts[ci], u)
					placed = true
					break
				}
			}
			if !placed {
				nb := newBitset(words)
				nb.set(u)
				classBits = append(classBits, nb)
				classVerts = append(classVerts, []int{u})
				classMaxW = append(classMaxW, weights[u])
			}
		}

		orderedU := make([]int, 0, len(weightDesc))
		ubAt := make([]float64, 0, len(weightDesc))
		cumBound := 0.0
		for ci, vs := range classVerts {
			cumBound += classMaxW[ci]
			for _, u := range vs {
				orderedU = append(orderedU, u)
				ubAt = append(ubAt, cumBound)
			}
		}

		active := cloneBitset(cand)
		nextClique := make([]int, len(cur)+1)
		copy(nextClique, cur)

		for idx := len(orderedU) - 1; idx >= 0; idx-- {
			if curW+ubAt[idx] <= bestWeight+1e-12 {
				prunes++
				return
			}
			u := orderedU[idx]
			nextClique[len(cur)] = u
			nextCand := intersectBitset(active, adj[u])
			if nextCand.isEmpty() {
				if curW+weights[u] > bestWeight+1e-12 {
					bestWeight = curW + weights[u]
					bestClique = append([]int(nil), nextClique...)
				}
			} else {
				expand(nextClique, curW+weights[u], nextCand)
			}
			active.clear(u)
		}
	}

	rootCand := newBitset(words)
	for i := 0; i < n; i++ {
		rootCand.set(i)
	}
	expand(nil, 0.0, rootCand)
	sort.Ints(bestClique)
	return bestClique, bestWeight, nodes, prunes
}

func verifyClique(n int, adj []bitset, cl []int) bool {
	if len(cl) == 0 {
		return false
	}
	for i, u := range cl {
		if u < 0 || u >= n {
			return false
		}
		if i > 0 && cl[i-1] >= u {
			return false
		}
		for j := i + 1; j < len(cl); j++ {
			if !adj[u].has(cl[j]) {
				return false
			}
		}
	}
	return true
}

func verifyMaximal(n, words int, adj []bitset, cl []int) bool {
	common := newBitset(words)
	for i := 0; i < n; i++ {
		common.set(i)
	}
	for _, u := range cl {
		for w := 0; w < words; w++ {
			common[w] &= adj[u][w]
		}
	}
	for _, u := range cl {
		common.clear(u)
	}
	return common.isEmpty()
}

func verifyDegeneracy(n int, adjList [][]int, order, pos, core []int, deg int) bool {
	if len(order) != n {
		return false
	}
	maxFwd := 0
	for idx, v := range order {
		fwd := 0
		for _, u := range adjList[v] {
			if pos[u] > idx {
				fwd++
			}
		}
		if fwd > deg {
			return false
		}
		if fwd > maxFwd {
			maxFwd = fwd
		}
	}
	if maxFwd != deg {
		return false
	}
	if deg > 0 {
		inDCore := make([]bool, n)
		cnt := 0
		for v := 0; v < n; v++ {
			if core[v] >= deg {
				inDCore[v] = true
				cnt++
			}
		}
		if cnt == 0 {
			return false
		}
		for v := 0; v < n; v++ {
			if !inDCore[v] {
				continue
			}
			degInCore := 0
			for _, u := range adjList[v] {
				if inDCore[u] {
					degInCore++
				}
			}
			if degInCore < deg {
				return false
			}
		}
	}
	return true
}

func verifyProperColoring(n int, adjList [][]int, colors []int, numColors int) bool {
	if len(colors) != n || numColors < 1 {
		return false
	}
	for u := 0; u < n; u++ {
		if colors[u] < 0 || colors[u] >= numColors {
			return false
		}
		for _, v := range adjList[u] {
			if colors[u] == colors[v] {
				return false
			}
		}
	}
	return true
}

func bruteForceVerify(n int, adj []bitset, weights []float64) (bestW float64, bestCard int, maximalCnt int) {
	adjMask := make([]uint32, n)
	for u := 0; u < n; u++ {
		var m uint32
		for v := 0; v < n; v++ {
			if adj[u].has(v) {
				m |= 1 << uint(v)
			}
		}
		adjMask[u] = m
	}
	allMask := (uint32(1) << uint(n)) - 1
	limit := uint32(1) << uint(n)
	for mask := uint32(1); mask < limit; mask++ {
		isCl := true
		common := allMask
		wSum := 0.0
		card := 0
		rem := mask
		for rem != 0 {
			tz := bits.TrailingZeros32(rem)
			rem &= rem - 1
			card++
			wSum += weights[tz]
			if (mask &^ (1 << uint(tz)) &^ adjMask[tz]) != 0 {
				isCl = false
				break
			}
			common &= adjMask[tz]
		}
		if !isCl {
			continue
		}
		if card > bestCard {
			bestCard = card
		}
		if wSum > bestW {
			bestW = wSum
		}
		if (common &^ mask) == 0 {
			maximalCnt++
		}
	}
	return bestW, bestCard, maximalCnt
}
