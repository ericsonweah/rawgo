package tda

import (
	"errors"
	"math"
	"sort"
)

var (
	// ErrVertexLimitExceeded indicates that a point cloud exceeds the 15-bit packed simplex index limit.
	ErrVertexLimitExceeded = errors.New("tda: point cloud exceeds 32767 packed simplex vertices")
	// ErrInvalidWassersteinP indicates p < 1.0 for diagram p-Wasserstein distance.
	ErrInvalidWassersteinP = errors.New("tda: Wasserstein exponent p must be >= 1.0")
)

// HomologyV2Summary extends HomologySummary with H_2 void lifetimes and Euler-Poincare verification.
type HomologyV2Summary struct {
	NumSimplices              int                   `json:"num_simplices"`
	SimplexCountsByDim        []int                 `json:"simplex_counts_by_dim"`
	Intervals                 []PersistenceInterval `json:"intervals"`
	MaxH1Lifetime             float64               `json:"max_h1_lifetime"`
	MaxH2Lifetime             float64               `json:"max_h2_lifetime"`
	EntropyH0                 float64               `json:"entropy_h0"`
	EntropyH1                 float64               `json:"entropy_h1"`
	EntropyH2                 float64               `json:"entropy_h2"`
	BettiAtProbeScale         []int                 `json:"betti_at_probe_scale"`
	EulerCharacteristicProbe  int                   `json:"euler_characteristic_probe"`
	EulerPoincareVerified     bool                  `json:"euler_poincare_verified"`
}

// packSimplex4 packs 1..4 sorted vertex indices (< 32768) + length into a collision-free uint64 key.
func packSimplex4(verts []int) uint64 {
	var k uint64 = uint64(len(verts)) << 60
	for i, v := range verts {
		k |= (uint64(v) & 0x7FFF) << (15 * i)
	}
	return k
}

// BuildVietorisRipsComplexUpTo3 builds a filtered Vietoris-Rips simplicial complex up to 3-simplices
// (vertices, edges, triangles, and tetrahedra) with diameter <= maxRadius.
func BuildVietorisRipsComplexUpTo3(points [][]float64, maxSimplexDim int, maxRadius float64) ([]Simplex, error) {
	n := len(points)
	if n == 0 {
		return nil, ErrEmptyPointCloud
	}
	if n > 32767 {
		return nil, ErrVertexLimitExceeded
	}
	dim := len(points[0])
	if dim == 0 {
		return nil, ErrDimensionMismatch
	}
	for i := 1; i < n; i++ {
		if len(points[i]) != dim {
			return nil, ErrDimensionMismatch
		}
	}
	if maxSimplexDim < 1 || maxSimplexDim > 3 {
		return nil, ErrInvalidMaxDim
	}

	dist := make([][]float64, n)
	for i := 0; i < n; i++ {
		dist[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			d := EuclideanDistance(points[i], points[j])
			dist[i][j] = d
			dist[j][i] = d
		}
	}

	var simplices []Simplex
	// 0-simplices
	for i := 0; i < n; i++ {
		simplices = append(simplices, Simplex{Vertices: []int{i}, Dimension: 0, Filtration: 0})
	}
	// 1-simplices
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if dist[i][j] <= maxRadius {
				simplices = append(simplices, Simplex{
					Vertices:   []int{i, j},
					Dimension:  1,
					Filtration: dist[i][j],
				})
			}
		}
	}
	// 2-simplices (triangles)
	if maxSimplexDim >= 2 {
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if dist[i][j] > maxRadius {
					continue
				}
				for k := j + 1; k < n; k++ {
					if dist[i][k] <= maxRadius && dist[j][k] <= maxRadius {
						f2 := math.Max(dist[i][j], math.Max(dist[i][k], dist[j][k]))
						simplices = append(simplices, Simplex{
							Vertices:   []int{i, j, k},
							Dimension:  2,
							Filtration: f2,
						})
						// 3-simplices (tetrahedra, needed to bound 2-cycles in H_2!)
						if maxSimplexDim >= 3 {
							for l := k + 1; l < n; l++ {
								if dist[i][l] <= maxRadius && dist[j][l] <= maxRadius && dist[k][l] <= maxRadius {
									f3 := math.Max(f2, math.Max(dist[i][l], math.Max(dist[j][l], dist[k][l])))
									simplices = append(simplices, Simplex{
										Vertices:   []int{i, j, k, l},
										Dimension:  3,
										Filtration: f3,
									})
								}
							}
						}
					}
				}
			}
		}
	}

	sort.Slice(simplices, func(a, b int) bool {
		if math.Abs(simplices[a].Filtration-simplices[b].Filtration) > 1e-12 {
			return simplices[a].Filtration < simplices[b].Filtration
		}
		if simplices[a].Dimension != simplices[b].Dimension {
			return simplices[a].Dimension < simplices[b].Dimension
		}
		for idx := 0; idx < len(simplices[a].Vertices) && idx < len(simplices[b].Vertices); idx++ {
			if simplices[a].Vertices[idx] != simplices[b].Vertices[idx] {
				return simplices[a].Vertices[idx] < simplices[b].Vertices[idx]
			}
		}
		return len(simplices[a].Vertices) < len(simplices[b].Vertices)
	})
	return simplices, nil
}

// ComputePersistentHomologyUpToDim computes Z_2 persistent homology up to maxHomologyDim in {0, 1, 2}
// (including H_2 enclosed cavities via 3-simplices) and verifies the Euler-Poincare Characteristic Theorem
// sum_{k=0}^K (-1)^k f_k(probeScale) == sum_{k=0}^K (-1)^k beta_k(probeScale) on the truncated K-skeleton!
func ComputePersistentHomologyUpToDim(points [][]float64, maxHomologyDim int, maxRadius, probeScale float64) (*HomologyV2Summary, error) {
	if maxHomologyDim < 0 || maxHomologyDim > 2 {
		return nil, ErrInvalidMaxDim
	}
	topSimplexDim := maxHomologyDim + 1
	if topSimplexDim > 3 {
		topSimplexDim = 3
	}
	simplices, err := BuildVietorisRipsComplexUpTo3(points, topSimplexDim, maxRadius)
	if err != nil {
		return nil, err
	}
	if probeScale <= 0 || probeScale > maxRadius {
		probeScale = maxRadius * 0.5
	}

	m := len(simplices)
	countsByDim := make([]int, topSimplexDim+1)
	indexOf := make(map[uint64]int, m)
	for idx, s := range simplices {
		indexOf[packSimplex4(s.Vertices)] = idx
		if s.Dimension <= topSimplexDim {
			countsByDim[s.Dimension]++
		}
	}

	columns := make([][]int, m)
	for j, s := range simplices {
		if s.Dimension == 0 {
			continue
		}
		k := len(s.Vertices)
		col := make([]int, 0, k)
		face := make([]int, k-1)
		for omit := 0; omit < k; omit++ {
			pos := 0
			for vIdx := 0; vIdx < k; vIdx++ {
				if vIdx != omit {
					face[pos] = s.Vertices[vIdx]
					pos++
				}
			}
			if rowIdx, ok := indexOf[packSimplex4(face)]; ok {
				col = append(col, rowIdx)
			}
		}
		sort.Ints(col)
		columns[j] = col
	}

	pivotOwner := make(map[int]int, m)
	paired := make([]bool, m)
	var allSkeletonIntervals []PersistenceInterval
	var intervals []PersistenceInterval
	var maxH1, maxH2 float64

	for j := 0; j < m; j++ {
		for len(columns[j]) > 0 {
			low := columns[j][len(columns[j])-1]
			owner, exists := pivotOwner[low]
			if !exists {
				break
			}
			columns[j] = xorSortedColumns(columns[j], columns[owner])
		}
		if len(columns[j]) > 0 {
			low := columns[j][len(columns[j])-1]
			pivotOwner[low] = j
			paired[low] = true
			paired[j] = true

			dim := simplices[low].Dimension
			birth := simplices[low].Filtration
			death := simplices[j].Filtration
			pers := death - birth
			if pers > 1e-12 {
				iv := PersistenceInterval{
					Dimension:   dim,
					Birth:       birth,
					Death:       death,
					Persistence: pers,
					IsInfinite:  false,
				}
				allSkeletonIntervals = append(allSkeletonIntervals, iv)
				if dim <= maxHomologyDim {
					intervals = append(intervals, iv)
					if dim == 1 && pers > maxH1 {
						maxH1 = pers
					}
					if dim == 2 && pers > maxH2 {
						maxH2 = pers
					}
				}
			}
		}
	}

	for i := 0; i < m; i++ {
		if !paired[i] && len(columns[i]) == 0 {
			dim := simplices[i].Dimension
			birth := simplices[i].Filtration
			clamped := math.Max(0, maxRadius-birth)
			iv := PersistenceInterval{
				Dimension:   dim,
				Birth:       birth,
				Death:       maxRadius,
				Persistence: clamped,
				IsInfinite:  true,
			}
			allSkeletonIntervals = append(allSkeletonIntervals, iv)
			if dim <= maxHomologyDim {
				intervals = append(intervals, iv)
				if dim == 1 && clamped > maxH1 {
					maxH1 = clamped
				}
				if dim == 2 && clamped > maxH2 {
					maxH2 = clamped
				}
			}
		}
	}

	// Euler-Poincare Theorem check at probeScale on the K-skeleton (K = topSimplexDim):
	//   chi_simplex = sum_{k=0}^K (-1)^k #{sigma_k : filt(sigma_k) <= probeScale}
	//   chi_betti   = sum_{k=0}^K (-1)^k beta_k(K-skeleton at probeScale)
	chiSimplex := 0
	for _, s := range simplices {
		if s.Filtration <= probeScale+1e-12 && s.Dimension <= topSimplexDim {
			if s.Dimension%2 == 0 {
				chiSimplex++
			} else {
				chiSimplex--
			}
		}
	}
	bettiFull := make([]int, topSimplexDim+1)
	for _, iv := range allSkeletonIntervals {
		if iv.Dimension >= 0 && iv.Dimension <= topSimplexDim {
			if iv.Birth <= probeScale+1e-12 && (iv.IsInfinite || probeScale+1e-12 < iv.Death) {
				bettiFull[iv.Dimension]++
			}
		}
	}
	chiBetti := 0
	for k, b := range bettiFull {
		if k%2 == 0 {
			chiBetti += b
		} else {
			chiBetti -= b
		}
	}

	return &HomologyV2Summary{
		NumSimplices:             m,
		SimplexCountsByDim:       countsByDim,
		Intervals:                intervals,
		MaxH1Lifetime:            maxH1,
		MaxH2Lifetime:            maxH2,
		EntropyH0:                PersistenceEntropy(intervals, 0, maxRadius),
		EntropyH1:                PersistenceEntropy(intervals, 1, maxRadius),
		EntropyH2:                PersistenceEntropy(intervals, 2, maxRadius),
		BettiAtProbeScale:        bettiFull[:maxHomologyDim+1],
		EulerCharacteristicProbe: chiSimplex,
		EulerPoincareVerified:    chiSimplex == chiBetti,
	}, nil
}

// --- Exact Bottleneck Distance (Hopcroft-Karp + Binary Search) & Exact Diagram p-Wasserstein (Hungarian) ---

func extractDiagramCoords(diag []PersistenceInterval, dim int, maxScale float64) [][2]float64 {
	var out [][2]float64
	for _, iv := range diag {
		if iv.Dimension != dim {
			continue
		}
		b := iv.Birth
		d := iv.Death
		if iv.IsInfinite || math.IsInf(d, 1) {
			d = maxScale
		}
		if d-b > 1e-12 {
			out = append(out, [2]float64{b, d})
		}
	}
	return out
}

// hopcroftKarpMaxMatching computes maximum cardinality matching on an N x N bipartite graph
// where adj[u] lists admissible right vertices v in [0, N).
func hopcroftKarpMaxMatching(n int, adj [][]int) int {
	pairU := make([]int, n)
	pairV := make([]int, n)
	dist := make([]int, n)
	for i := 0; i < n; i++ {
		pairU[i] = -1
		pairV[i] = -1
	}

	const infDist = 1 << 29
	queue := make([]int, 0, n)

	bfs := func() bool {
		queue = queue[:0]
		foundAug := false
		for u := 0; u < n; u++ {
			if pairU[u] == -1 {
				dist[u] = 0
				queue = append(queue, u)
			} else {
				dist[u] = infDist
			}
		}
		for head := 0; head < len(queue); head++ {
			u := queue[head]
			for _, v := range adj[u] {
				pu := pairV[v]
				if pu == -1 {
					foundAug = true
				} else if dist[pu] == infDist {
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
		dist[u] = infDist
		return false
	}

	matching := 0
	for bfs() {
		for u := 0; u < n; u++ {
			if pairU[u] == -1 && dfs(u) {
				matching++
			}
		}
	}
	return matching
}

// ExactBottleneckDistance computes the exact L_infty Bottleneck distance
//   d_B(D_1, D_2) = inf_{gamma} sup_{x} ||x - gamma(x)||_infty
// between two persistence diagrams in dimension dim using the exact (m+n)x(m+n) skew-diagonal
// bipartite graph reduction + binary search over candidate weights + Hopcroft-Karp matching.
func ExactBottleneckDistance(diagA, diagB []PersistenceInterval, dim int, maxScale float64) float64 {
	ptsA := extractDiagramCoords(diagA, dim, maxScale)
	ptsB := extractDiagramCoords(diagB, dim, maxScale)
	m := len(ptsA)
	n := len(ptsB)
	tot := m + n
	if tot == 0 {
		return 0.0
	}

	type weightedEdge struct {
		u, v int
		w    float64
	}
	var edges []weightedEdge
	weights := []float64{0.0}

	// 1. Off-diagonal matches p_i <-> q_j: cost = max(|b_i - b'_j|, |d_i - d'_j|)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			w := math.Max(math.Abs(ptsA[i][0]-ptsB[j][0]), math.Abs(ptsA[i][1]-ptsB[j][1]))
			edges = append(edges, weightedEdge{u: i, v: j, w: w})
			weights = append(weights, w)
		}
	}
	// 2. Real point p_i -> its diagonal projection v = n + i: cost = (d_i - b_i)/2
	for i := 0; i < m; i++ {
		w := 0.5 * (ptsA[i][1] - ptsA[i][0])
		edges = append(edges, weightedEdge{u: i, v: n + i, w: w})
		weights = append(weights, w)
	}
	// 3. Diagonal projection u = m + j -> real point q_j: cost = (d'_j - b'_j)/2
	for j := 0; j < n; j++ {
		w := 0.5 * (ptsB[j][1] - ptsB[j][0])
		edges = append(edges, weightedEdge{u: m + j, v: j, w: w})
		weights = append(weights, w)
	}
	// 4. Zero-cost diagonal-to-diagonal edges u in [m, m+n), v in [n, m+n)
	for j := 0; j < n; j++ {
		for i := 0; i < m; i++ {
			edges = append(edges, weightedEdge{u: m + j, v: n + i, w: 0.0})
		}
	}

	sort.Float64s(weights)
	uniqW := weights[:0]
	for _, w := range weights {
		if len(uniqW) == 0 || w-uniqW[len(uniqW)-1] > 1e-13 {
			uniqW = append(uniqW, w)
		}
	}

	hasPerfectMatching := func(thresh float64) bool {
		adj := make([][]int, tot)
		for _, e := range edges {
			if e.w <= thresh+1e-13 {
				adj[e.u] = append(adj[e.u], e.v)
			}
		}
		return hopcroftKarpMaxMatching(tot, adj) == tot
	}

	lo, hi := 0, len(uniqW)-1
	ans := uniqW[hi]
	for lo <= hi {
		mid := (lo + hi) / 2
		if hasPerfectMatching(uniqW[mid]) {
			ans = uniqW[mid]
			hi = mid - 1
		} else {
			lo = mid + 1
		}
	}
	return ans
}

// ExactDiagramWassersteinDistance computes the exact p-Wasserstein distance (L_infty ground metric)
//   W_p(D_1, D_2) = ( inf_{gamma} sum_{x} ||x - gamma(x)||_infty^p )^(1/p)
// via the O(N^3) Kuhn-Munkres / Jonker-Volgenant Hungarian augmenting-path solver on the exact
// (m+n) x (m+n) skew-diagonal bipartite cost matrix.
func ExactDiagramWassersteinDistance(diagA, diagB []PersistenceInterval, dim int, p, maxScale float64) (float64, error) {
	if p < 1.0 || math.IsNaN(p) || math.IsInf(p, 0) {
		return 0, ErrInvalidWassersteinP
	}
	ptsA := extractDiagramCoords(diagA, dim, maxScale)
	ptsB := extractDiagramCoords(diagB, dim, maxScale)
	m := len(ptsA)
	n := len(ptsB)
	tot := m + n
	if tot == 0 {
		return 0.0, nil
	}

	// Build 1-indexed (tot+1) x (tot+1) cost matrix for Hungarian algorithm
	bigCost := 1e18
	cost := make([][]float64, tot+1)
	for i := 0; i <= tot; i++ {
		cost[i] = make([]float64, tot+1)
		for j := 0; j <= tot; j++ {
			cost[i][j] = bigCost
		}
	}
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			linf := math.Max(math.Abs(ptsA[i][0]-ptsB[j][0]), math.Abs(ptsA[i][1]-ptsB[j][1]))
			cost[i+1][j+1] = math.Pow(linf, p)
		}
		diagCost := 0.5 * (ptsA[i][1] - ptsA[i][0])
		cost[i+1][n+i+1] = math.Pow(diagCost, p)
	}
	for j := 0; j < n; j++ {
		diagCost := 0.5 * (ptsB[j][1] - ptsB[j][0])
		cost[m+j+1][j+1] = math.Pow(diagCost, p)
		for i := 0; i < m; i++ {
			cost[m+j+1][n+i+1] = 0.0
		}
	}

	// O(N^3) Hungarian shortest augmenting-path potential solver
	u := make([]float64, tot+1)
	v := make([]float64, tot+1)
	pMatch := make([]int, tot+1)
	way := make([]int, tot+1)

	for i := 1; i <= tot; i++ {
		pMatch[0] = i
		j0 := 0
		minv := make([]float64, tot+1)
		used := make([]bool, tot+1)
		for j := 1; j <= tot; j++ {
			minv[j] = math.Inf(1)
		}
		for {
			used[j0] = true
			i0 := pMatch[j0]
			delta := math.Inf(1)
			j1 := 0
			for j := 1; j <= tot; j++ {
				if !used[j] {
					cur := cost[i0][j] - u[i0] - v[j]
					if cur < minv[j] {
						minv[j] = cur
						way[j] = j0
					}
					if minv[j] < delta {
						delta = minv[j]
						j1 = j
					}
				}
			}
			for j := 0; j <= tot; j++ {
				if used[j] {
					u[pMatch[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if pMatch[j0] == 0 {
				break
			}
		}
		for {
			j1 := way[j0]
			pMatch[j0] = pMatch[j1]
			j0 = j1
			if j0 == 0 {
				break
			}
		}
	}

	var sumPow float64
	for j := 1; j <= tot; j++ {
		i := pMatch[j]
		if i >= 1 && i <= tot {
			sumPow += cost[i][j]
		}
	}
	if sumPow < 0 {
		sumPow = 0
	}
	return math.Pow(sumPow, 1.0/p), nil
}

// BottleneckStabilityReport summarizes empirical + exact mathematical verification of
// Cohen-Steiner-Edelsbrunner-Harer Bottleneck Stability: d_B(Dgm(X), Dgm(Y)) <= max_{i,j} |d_X(i,j) - d_Y(i,j)|.
type BottleneckStabilityReport struct {
	Dimension               int     `json:"dimension"`
	MaxPairwiseMetricShift  float64 `json:"max_pairwise_metric_shift"`
	BottleneckDistance      float64 `json:"bottleneck_distance"`
	Wasserstein2Distance    float64 `json:"wasserstein_2_distance"`
	StabilityBoundSatisfied bool    `json:"stability_bound_satisfied"`
}

// VerifyBottleneckStability computes Vietoris-Rips persistence diagrams of cloudX and perturbed cloudY
// (same cardinality) and verifies Cohen-Steiner-Edelsbrunner-Harer Lipschitz stability.
func VerifyBottleneckStability(cloudX, cloudY [][]float64, dim int, maxRadius float64) (BottleneckStabilityReport, error) {
	if len(cloudX) == 0 || len(cloudX) != len(cloudY) {
		return BottleneckStabilityReport{}, ErrEmptyPointCloud
	}
	sX, err := ComputePersistentHomologyUpToDim(cloudX, dim, maxRadius, maxRadius*0.5)
	if err != nil {
		return BottleneckStabilityReport{}, err
	}
	sY, err := ComputePersistentHomologyUpToDim(cloudY, dim, maxRadius, maxRadius*0.5)
	if err != nil {
		return BottleneckStabilityReport{}, err
	}

	maxShift := 0.0
	n := len(cloudX)
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			dx := EuclideanDistance(cloudX[i], cloudX[j])
			dy := EuclideanDistance(cloudY[i], cloudY[j])
			sh := math.Abs(dx - dy)
			if sh > maxShift {
				maxShift = sh
			}
		}
	}

	dB := ExactBottleneckDistance(sX.Intervals, sY.Intervals, dim, maxRadius)
	w2, err := ExactDiagramWassersteinDistance(sX.Intervals, sY.Intervals, dim, 2.0, maxRadius)
	if err != nil {
		return BottleneckStabilityReport{}, err
	}
	return BottleneckStabilityReport{
		Dimension:               dim,
		MaxPairwiseMetricShift:  maxShift,
		BottleneckDistance:      dB,
		Wasserstein2Distance:    w2,
		StabilityBoundSatisfied: dB <= maxShift+1e-9,
	}, nil
}

// --- Peter Bubenik (2015) Persistence Landscapes (Hilbert / Banach Vectorization) ---

// PersistenceLandscape represents the first K piecewise-linear landscape functions lambda_1..lambda_K
// sampled over a uniform domain [MinT, MaxT].
type PersistenceLandscape struct {
	Dimension int         `json:"dimension"`
	MinT      float64     `json:"min_t"`
	MaxT      float64     `json:"max_t"`
	Grid      []float64   `json:"grid"`
	Layers    [][]float64 `json:"layers"` // Layers[k][g] = lambda_{k+1}(Grid[g])
	L1Norm    float64     `json:"l1_norm"`
	L2Norm    float64     `json:"l2_norm"`
}

// ComputePersistenceLandscape evaluates the top numLayers Bubenik persistence landscape functions
// lambda_k(t) = k-th largest value of max(0, min(t - b_i, d_i - t)) across [minT, maxT].
func ComputePersistenceLandscape(diag []PersistenceInterval, dim, numLayers, numGrid int, minT, maxT float64) PersistenceLandscape {
	if numLayers < 1 {
		numLayers = 3
	}
	if numGrid < 2 {
		numGrid = 128
	}
	if maxT <= minT {
		maxT = minT + 1.0
	}
	pts := extractDiagramCoords(diag, dim, maxT)
	dt := (maxT - minT) / float64(numGrid-1)
	grid := make([]float64, numGrid)
	layers := make([][]float64, numLayers)
	for k := 0; k < numLayers; k++ {
		layers[k] = make([]float64, numGrid)
	}

	buf := make([]float64, 0, len(pts))
	for g := 0; g < numGrid; g++ {
		t := minT + float64(g)*dt
		grid[g] = t
		buf = buf[:0]
		for _, iv := range pts {
			tent := math.Min(t-iv[0], iv[1]-t)
			if tent > 0 {
				buf = append(buf, tent)
			}
		}
		if len(buf) > 1 {
			sort.Slice(buf, func(i, j int) bool { return buf[i] > buf[j] })
		}
		for k := 0; k < numLayers && k < len(buf); k++ {
			layers[k][g] = buf[k]
		}
	}

	var l1, l2Sq float64
	for k := 0; k < numLayers; k++ {
		for g := 0; g+1 < numGrid; g++ {
			y0 := layers[k][g]
			y1 := layers[k][g+1]
			l1 += 0.5 * (y0 + y1) * dt
			l2Sq += 0.5 * (y0*y0 + y1*y1) * dt
		}
	}

	return PersistenceLandscape{
		Dimension: dim,
		MinT:      minT,
		MaxT:      maxT,
		Grid:      grid,
		Layers:    layers,
		L1Norm:    l1,
		L2Norm:    math.Sqrt(l2Sq),
	}
}

// LandscapeL2DistanceAndInnerProduct computes the Hilbert-space L^2 distance ||Lambda_A - Lambda_B||_2
// and inner product <Lambda_A, Lambda_B>_{L^2} on compatible grids.
func LandscapeL2DistanceAndInnerProduct(a, b PersistenceLandscape) (distL2, innerProd float64) {
	if len(a.Grid) < 2 || len(a.Grid) != len(b.Grid) {
		return 0, 0
	}
	dt := (a.MaxT - a.MinT) / float64(len(a.Grid)-1)
	maxK := len(a.Layers)
	if len(b.Layers) > maxK {
		maxK = len(b.Layers)
	}
	var diffSq, ip float64
	for k := 0; k < maxK; k++ {
		for g := 0; g+1 < len(a.Grid); g++ {
			var va0, va1, vb0, vb1 float64
			if k < len(a.Layers) {
				va0, va1 = a.Layers[k][g], a.Layers[k][g+1]
			}
			if k < len(b.Layers) {
				vb0, vb1 = b.Layers[k][g], b.Layers[k][g+1]
			}
			d0 := va0 - vb0
			d1 := va1 - vb1
			diffSq += 0.5 * (d0*d0 + d1*d1) * dt
			ip += 0.5 * (va0*vb0 + va1*vb1) * dt
		}
	}
	return math.Sqrt(diffSq), ip
}
