package ot

import (
	"fmt"
	"math"
	"sort"
)

// SparseCouplingEdge represents a non-zero mass transfer in an exact 1D optimal transport plan.
type SparseCouplingEdge struct {
	SourceIdx   int     `json:"source_idx"`
	TargetIdx   int     `json:"target_idx"`
	SourceCoord float64 `json:"source_coord"`
	TargetCoord float64 `json:"target_coord"`
	Mass        float64 `json:"mass"`
}

// Exact1DOTResult summarizes an exact 1D p-Wasserstein quantile solve.
type Exact1DOTResult struct {
	Power            float64              `json:"power"`
	WassersteinDist  float64              `json:"wasserstein_dist"`
	RaisedCost       float64              `json:"raised_cost"`
	Edges            []SparseCouplingEdge `json:"edges"`
	MarginalVerified bool                 `json:"marginal_verified"`
}

type weightedAtom1D struct {
	origIdx int
	coord   float64
	weight  float64
}

func normalizeExactSimplex(v []float64) ([]float64, error) {
	if len(v) == 0 {
		return nil, ErrInvalidDistribution
	}
	out := make([]float64, len(v))
	sum := 0.0
	for i, x := range v {
		if x < 0 || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, ErrInvalidDistribution
		}
		out[i] = x
		sum += x
	}
	if sum <= 0 {
		return nil, ErrInvalidDistribution
	}
	for i := range out {
		out[i] /= sum
	}
	return out, nil
}

// ExactWasserstein1DP computes the exact 1D p-Wasserstein distance W_p(mu, nu) (p >= 1)
// and optimal monotone quantile coupling between arbitrary weighted empirical measures
// mu = sum_i aWeights[i] delta_{xCoords[i]} and nu = sum_j bWeights[j] delta_{yCoords[j]}.
func ExactWasserstein1DP(xCoords, aWeights, yCoords, bWeights []float64, p float64) (Exact1DOTResult, error) {
	if len(xCoords) == 0 || len(xCoords) != len(aWeights) || len(yCoords) == 0 || len(yCoords) != len(bWeights) {
		return Exact1DOTResult{}, ErrInvalidDistribution
	}
	if p < 1.0 || math.IsNaN(p) || math.IsInf(p, 0) {
		return Exact1DOTResult{}, fmt.Errorf("ot: Wasserstein power p=%.4f must be >= 1", p)
	}
	na, err := normalizeExactSimplex(aWeights)
	if err != nil {
		return Exact1DOTResult{}, err
	}
	nb, err := normalizeExactSimplex(bWeights)
	if err != nil {
		return Exact1DOTResult{}, err
	}

	xs := make([]weightedAtom1D, len(xCoords))
	for i := range xCoords {
		if math.IsNaN(xCoords[i]) || math.IsInf(xCoords[i], 0) {
			return Exact1DOTResult{}, ErrInvalidDistribution
		}
		xs[i] = weightedAtom1D{origIdx: i, coord: xCoords[i], weight: na[i]}
	}
	ys := make([]weightedAtom1D, len(yCoords))
	for j := range yCoords {
		if math.IsNaN(yCoords[j]) || math.IsInf(yCoords[j], 0) {
			return Exact1DOTResult{}, ErrInvalidDistribution
		}
		ys[j] = weightedAtom1D{origIdx: j, coord: yCoords[j], weight: nb[j]}
	}
	sort.Slice(xs, func(i, j int) bool {
		if xs[i].coord == xs[j].coord {
			return xs[i].origIdx < xs[j].origIdx
		}
		return xs[i].coord < xs[j].coord
	})
	sort.Slice(ys, func(i, j int) bool {
		if ys[i].coord == ys[j].coord {
			return ys[i].origIdx < ys[j].origIdx
		}
		return ys[i].coord < ys[j].coord
	})

	edges := make([]SparseCouplingEdge, 0, len(xs)+len(ys))
	i, j := 0, 0
	remA := xs[0].weight
	remB := ys[0].weight
	raisedCost := 0.0
	massCheck := 0.0

	for i < len(xs) && j < len(ys) {
		flow := math.Min(remA, remB)
		if flow > 0 {
			diff := math.Abs(xs[i].coord - ys[j].coord)
			var c float64
			if p == 1.0 {
				c = diff
			} else if p == 2.0 {
				c = diff * diff
			} else {
				c = math.Pow(diff, p)
			}
			raisedCost += flow * c
			massCheck += flow
			edges = append(edges, SparseCouplingEdge{
				SourceIdx:   xs[i].origIdx,
				TargetIdx:   ys[j].origIdx,
				SourceCoord: xs[i].coord,
				TargetCoord: ys[j].coord,
				Mass:        flow,
			})
		}
		remA -= flow
		remB -= flow
		if remA <= 1e-16 && i+1 < len(xs) {
			i++
			remA = xs[i].weight
		} else if remB <= 1e-16 && j+1 < len(ys) {
			j++
			remB = ys[j].weight
		} else if remA <= 1e-16 || remB <= 1e-16 {
			i++
			j++
			if i < len(xs) {
				remA = xs[i].weight
			}
			if j < len(ys) {
				remB = ys[j].weight
			}
		}
	}

	var dist float64
	if p == 1.0 {
		dist = raisedCost
	} else if p == 2.0 {
		dist = math.Sqrt(raisedCost)
	} else {
		dist = math.Pow(raisedCost, 1.0/p)
	}
	return Exact1DOTResult{
		Power:            p,
		WassersteinDist:  dist,
		RaisedCost:       raisedCost,
		Edges:            edges,
		MarginalVerified: math.Abs(massCheck-1.0) <= 1e-11,
	}, nil
}

// McCannDisplacement1D evaluates McCann's constant-speed Wasserstein-2 displacement interpolation
// mu_t = ((1-t) pi_1 + t pi_2)_# gamma* at t in [0, 1] from an optimal 1D coupling.
func McCannDisplacement1D(edges []SparseCouplingEdge, t float64) (coords, weights []float64, err error) {
	if len(edges) == 0 || t < 0 || t > 1 || math.IsNaN(t) {
		return nil, nil, ErrInvalidDistribution
	}
	coords = make([]float64, len(edges))
	weights = make([]float64, len(edges))
	for k, e := range edges {
		coords[k] = (1.0-t)*e.SourceCoord + t*e.TargetCoord
		weights[k] = e.Mass
	}
	return coords, weights, nil
}

// ExactWasserstein2Barycenter1D computes the exact Frechet / Wasserstein-2 barycenter
//   argmin_nu sum_{k=1}^K baryWeights[k] * W_2^2(nu, mu_k)
// in 1D via exact quantile-function averaging F_{bary}^{-1}(u) = sum_k w_k F_{mu_k}^{-1}(u)
// discretized at Q midpoint quantiles u_q = (q + 0.5) / Q.
func ExactWasserstein2Barycenter1D(supports [][]float64, weights [][]float64, baryWeights []float64, numQuantiles int) (baryCoords, baryMass []float64, frechetObj float64, err error) {
	K := len(supports)
	if K == 0 || len(weights) != K || len(baryWeights) != K {
		return nil, nil, 0, ErrInvalidDistribution
	}
	if numQuantiles <= 0 {
		numQuantiles = 256
	}
	bw, err := normalizeExactSimplex(baryWeights)
	if err != nil {
		return nil, nil, 0, err
	}

	sortedAtoms := make([][]weightedAtom1D, K)
	cdfs := make([][]float64, K)
	for k := 0; k < K; k++ {
		if len(supports[k]) == 0 || len(supports[k]) != len(weights[k]) {
			return nil, nil, 0, ErrInvalidDistribution
		}
		wk, err := normalizeExactSimplex(weights[k])
		if err != nil {
			return nil, nil, 0, err
		}
		atoms := make([]weightedAtom1D, len(supports[k]))
		for i := range supports[k] {
			atoms[i] = weightedAtom1D{origIdx: i, coord: supports[k][i], weight: wk[i]}
		}
		sort.Slice(atoms, func(i, j int) bool { return atoms[i].coord < atoms[j].coord })
		cdf := make([]float64, len(atoms))
		cum := 0.0
		for i := range atoms {
			cum += atoms[i].weight
			cdf[i] = cum
		}
		cdf[len(cdf)-1] = 1.0
		sortedAtoms[k] = atoms
		cdfs[k] = cdf
	}

	baryCoords = make([]float64, numQuantiles)
	baryMass = make([]float64, numQuantiles)
	invQ := 1.0 / float64(numQuantiles)
	for q := 0; q < numQuantiles; q++ {
		u := (float64(q) + 0.5) * invQ
		qVal := 0.0
		for k := 0; k < K; k++ {
			idx := sort.SearchFloat64s(cdfs[k], u)
			if idx >= len(sortedAtoms[k]) {
				idx = len(sortedAtoms[k]) - 1
			}
			qVal += bw[k] * sortedAtoms[k][idx].coord
		}
		baryCoords[q] = qVal
		baryMass[q] = invQ
	}

	for k := 0; k < K; k++ {
		res, err := ExactWasserstein1DP(baryCoords, baryMass, supports[k], weights[k], 2.0)
		if err != nil {
			return nil, nil, 0, err
		}
		frechetObj += bw[k] * res.RaisedCost
	}
	return baryCoords, baryMass, frechetObj, nil
}

// --- Exact Unregularized Discrete Monge-Kantorovich Primal-Dual Solver (Bipartite Network Simplex) ---

// ExactKantorovichResult summarizes an unregularized (epsilon = 0) exact discrete Optimal Transport solve
// with certified Kantorovich-Rubinstein dual potentials (f*, g*) and zero primal-dual gap.
type ExactKantorovichResult struct {
	Coupling                   [][]float64 `json:"coupling"`
	DualPotentialF             []float64   `json:"dual_potential_f"`
	DualPotentialG             []float64   `json:"dual_potential_g"`
	PrimalCost                 float64     `json:"primal_cost"`
	DualObjective              float64     `json:"dual_objective"`
	DualityGap                 float64     `json:"duality_gap"`
	Pivots                     int         `json:"pivots"`
	PrimalFeasibleVerified     bool        `json:"primal_feasible_verified"`
	DualFeasibleVerified       bool        `json:"dual_feasible_verified"`
	ComplementarySlackVerified bool        `json:"complementary_slack_verified"`
	ZeroDualityGapVerified     bool        `json:"zero_duality_gap_verified"`
}

type treeEdge struct {
	r int
	c int
}

// SolveExactKantorovichOT solves the unregularized (epsilon = 0) discrete Monge-Kantorovich LP:
//   min_{P >= 0} <P, C>   s.t. P 1 = a,  P^T 1 = b
//   max_{f, g}   <f, a> + <g, b>  s.t. f_i + g_j <= C_{ij}
// using Bipartite Spanning-Tree Network Simplex with North-West Corner initialization and
// lexicographic cycle pivoting, returning an exact sparse coupling and zero-gap dual certificate.
func SolveExactKantorovichOT(a, b []float64, cost [][]float64) (ExactKantorovichResult, error) {
	na, err := normalizeExactSimplex(a)
	if err != nil {
		return ExactKantorovichResult{}, err
	}
	nb, err := normalizeExactSimplex(b)
	if err != nil {
		return ExactKantorovichResult{}, err
	}
	n := len(na)
	m := len(nb)
	if len(cost) != n {
		return ExactKantorovichResult{}, ErrInvalidDistribution
	}
	for i := 0; i < n; i++ {
		if len(cost[i]) != m {
			return ExactKantorovichResult{}, ErrInvalidDistribution
		}
		for j := 0; j < m; j++ {
			if math.IsNaN(cost[i][j]) || math.IsInf(cost[i][j], 0) {
				return ExactKantorovichResult{}, ErrInvalidDistribution
			}
		}
	}

	// 1. Construct initial spanning-tree basis of size n + m - 1 via North-West Corner Rule.
	P := make([][]float64, n)
	inBasis := make([][]bool, n)
	for i := 0; i < n; i++ {
		P[i] = make([]float64, m)
		inBasis[i] = make([]bool, m)
	}
	remA := append([]float64(nil), na...)
	remB := append([]float64(nil), nb...)
	r, c := 0, 0
	for r < n && c < m {
		inBasis[r][c] = true
		if r == n-1 && c == m-1 {
			P[r][c] = remA[r]
			break
		}
		if r == n-1 {
			P[r][c] = remB[c]
			remA[r] -= remB[c]
			remB[c] = 0
			c++
		} else if c == m-1 {
			P[r][c] = remA[r]
			remB[c] -= remA[r]
			remA[r] = 0
			r++
		} else if remA[r] <= remB[c] {
			P[r][c] = remA[r]
			remB[c] -= remA[r]
			remA[r] = 0
			r++
		} else {
			P[r][c] = remB[c]
			remA[r] -= remB[c]
			remB[c] = 0
			c++
		}
	}

	f := make([]float64, n)
	g := make([]float64, m)
	maxPivots := (n + m) * n * m * 8
	if maxPivots < 2000 {
		maxPivots = 2000
	}
	pivots := 0

	for piv := 0; piv < maxPivots; piv++ {
		// 2. Solve f_i + g_j = C_{ij} along the spanning tree rooted at row 0 (f[0] = 0).
		visR := make([]bool, n)
		visC := make([]bool, m)
		for root := 0; root < n; root++ {
			if visR[root] {
				continue
			}
			f[root] = 0
			visR[root] = true
			queue := []int{root} // >= 0: row index; < 0: -(col + 1)
			for len(queue) > 0 {
				cur := queue[0]
				queue = queue[1:]
				if cur >= 0 {
					ri := cur
					for cj := 0; cj < m; cj++ {
						if inBasis[ri][cj] && !visC[cj] {
							g[cj] = cost[ri][cj] - f[ri]
							visC[cj] = true
							queue = append(queue, -(cj + 1))
						}
					}
				} else {
					cj := -cur - 1
					for ri := 0; ri < n; ri++ {
						if inBasis[ri][cj] && !visR[ri] {
							f[ri] = cost[ri][cj] - g[cj]
							visR[ri] = true
							queue = append(queue, ri)
						}
					}
				}
			}
		}

		// 3. Find entering non-basic edge with most negative reduced cost C_{ij} - f_i - g_j.
		bestRC := -1e-12
		entR, entC := -1, -1
		for i := 0; i < n; i++ {
			for j := 0; j < m; j++ {
				if inBasis[i][j] {
					continue
				}
				rc := cost[i][j] - f[i] - g[j]
				if rc < bestRC {
					bestRC = rc
					entR, entC = i, j
				}
			}
		}
		if entR < 0 {
			break // Optimal!
		}

		// 4. Find unique path in current spanning tree from col entC back to row entR via BFS.
		// Adding (entR, entC) closes an even alternating cycle:
		//   +(entR, entC), -(r_1, entC), +(r_1, c_1), -(r_2, c_1), ..., -(entR, c_k)
		cycle := findBipartiteTreeCycle(n, m, inBasis, entR, entC)
		if len(cycle) < 4 {
			break
		}

		// Odd indices in `cycle` are minus-edges leaving candidates.
		theta := math.Inf(1)
		leaveIdx := -1
		for idx := 1; idx < len(cycle); idx += 2 {
			e := cycle[idx]
			val := P[e.r][e.c]
			if val < theta-1e-15 || (math.Abs(val-theta) <= 1e-15 && (leaveIdx < 0 || lexSmaller(e, cycle[leaveIdx]))) {
				theta = val
				leaveIdx = idx
			}
		}
		if leaveIdx < 0 {
			break
		}
		if theta < 0 {
			theta = 0
		}

		inBasis[entR][entC] = true
		for idx, e := range cycle {
			if idx%2 == 0 {
				P[e.r][e.c] += theta
			} else {
				P[e.r][e.c] -= theta
				if P[e.r][e.c] < 0 {
					P[e.r][e.c] = 0
				}
			}
		}
		lv := cycle[leaveIdx]
		inBasis[lv.r][lv.c] = false
		pivots++
	}

	// Recompute exact dual potentials on optimal basis and verify all KKT conditions.
	primalCost := 0.0
	rowErr, colErr := 0.0, 0.0
	for i := 0; i < n; i++ {
		rs := 0.0
		for j := 0; j < m; j++ {
			if P[i][j] < 0 {
				P[i][j] = 0
			}
			rs += P[i][j]
			primalCost += P[i][j] * cost[i][j]
		}
		rowErr += math.Abs(rs - na[i])
	}
	for j := 0; j < m; j++ {
		cs := 0.0
		for i := 0; i < n; i++ {
			cs += P[i][j]
		}
		colErr += math.Abs(cs - nb[j])
	}

	dualObj := 0.0
	for i := 0; i < n; i++ {
		dualObj += f[i] * na[i]
	}
	for j := 0; j < m; j++ {
		dualObj += g[j] * nb[j]
	}
	gap := math.Abs(primalCost - dualObj)

	dualFeas := true
	compSlack := true
	for i := 0; i < n; i++ {
		for j := 0; j < m; j++ {
			if f[i]+g[j] > cost[i][j]+1e-9 {
				dualFeas = false
			}
			if P[i][j] > 1e-11 && math.Abs(cost[i][j]-f[i]-g[j]) > 1e-9 {
				compSlack = false
			}
		}
	}

	return ExactKantorovichResult{
		Coupling:                   P,
		DualPotentialF:             f,
		DualPotentialG:             g,
		PrimalCost:                 primalCost,
		DualObjective:              dualObj,
		DualityGap:                 gap,
		Pivots:                     pivots,
		PrimalFeasibleVerified:     rowErr <= 1e-10 && colErr <= 1e-10,
		DualFeasibleVerified:       dualFeas,
		ComplementarySlackVerified: compSlack,
		ZeroDualityGapVerified:     gap <= 1e-10,
	}, nil
}

func lexSmaller(a, b treeEdge) bool {
	if a.r != b.r {
		return a.r < b.r
	}
	return a.c < b.c
}

func findBipartiteTreeCycle(n, m int, inBasis [][]bool, entR, entC int) []treeEdge {
	// BFS in bipartite graph (rows 0..n-1, cols n..n+m-1) from col node (n+entC) to row node entR.
	total := n + m
	parent := make([]int, total)
	for i := range parent {
		parent[i] = -1
	}
	start := n + entC
	goal := entR
	parent[start] = start
	queue := []int{start}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		if u == goal {
			break
		}
		if u < n {
			ri := u
			for cj := 0; cj < m; cj++ {
				v := n + cj
				if inBasis[ri][cj] && parent[v] == -1 {
					parent[v] = u
					queue = append(queue, v)
				}
			}
		} else {
			cj := u - n
			for ri := 0; ri < n; ri++ {
				v := ri
				if inBasis[ri][cj] && parent[v] == -1 {
					parent[v] = u
					queue = append(queue, v)
				}
			}
		}
	}
	if parent[goal] == -1 {
		return nil
	}
	// Reconstruct node sequence from start=(n+entC) -> r_1 -> (n+c_1) -> ... -> goal=entR:
	var revNodes []int
	for cur := goal; ; cur = parent[cur] {
		revNodes = append(revNodes, cur)
		if cur == start {
			break
		}
	}
	// Reverse revNodes so nodes = [n+entC, r_1, n+c_1, r_2, ..., entR]
	nodes := make([]int, len(revNodes))
	for i := range revNodes {
		nodes[i] = revNodes[len(revNodes)-1-i]
	}
	// Build alternating edges starting with +(entR, entC), then -(r_1, entC), +(r_1, c_1), ..., -(entR, c_k)
	cycle := make([]treeEdge, 0, len(nodes))
	cycle = append(cycle, treeEdge{r: entR, c: entC})
	for k := 0; k+1 < len(nodes); k++ {
		u, v := nodes[k], nodes[k+1]
		if u >= n {
			cycle = append(cycle, treeEdge{r: v, c: u - n})
		} else {
			cycle = append(cycle, treeEdge{r: u, c: v - n})
		}
	}
	return cycle
}

// --- Multi-Dimensional Sliced Wasserstein Distance (SWD) ---

// SlicedWassersteinDistance computes the p-Sliced Wasserstein Distance SW_p(mu, nu) between
// d-dimensional empirical point clouds cloudX (N x d) and cloudY (M x d) using L deterministic
// quasi-Monte Carlo Halton normal-direction projections on the unit sphere S^{d-1}.
func SlicedWassersteinDistance(cloudX, cloudY [][]float64, weightsX, weightsY []float64, p float64, numProjections int) (float64, error) {
	if len(cloudX) == 0 || len(cloudY) == 0 {
		return 0, ErrInvalidDistribution
	}
	d := len(cloudX[0])
	if d == 0 {
		return 0, ErrInvalidDistribution
	}
	for _, pt := range cloudX {
		if len(pt) != d {
			return 0, ErrInvalidDistribution
		}
	}
	for _, pt := range cloudY {
		if len(pt) != d {
			return 0, ErrInvalidDistribution
		}
	}
	if len(weightsX) == 0 {
		weightsX = make([]float64, len(cloudX))
		for i := range weightsX {
			weightsX[i] = 1.0 / float64(len(cloudX))
		}
	}
	if len(weightsY) == 0 {
		weightsY = make([]float64, len(cloudY))
		for j := range weightsY {
			weightsY[j] = 1.0 / float64(len(cloudY))
		}
	}
	if p < 1.0 {
		p = 2.0
	}
	if numProjections <= 0 {
		numProjections = 64
	}
	if d == 1 {
		px := make([]float64, len(cloudX))
		py := make([]float64, len(cloudY))
		for i := range cloudX {
			px[i] = cloudX[i][0]
		}
		for j := range cloudY {
			py[j] = cloudY[j][0]
		}
		res, err := ExactWasserstein1DP(px, weightsX, py, weightsY, p)
		return res.WassersteinDist, err
	}

	primes := firstPrimes(2 * d)
	projX := make([]float64, len(cloudX))
	projY := make([]float64, len(cloudY))
	dir := make([]float64, d)
	acc := 0.0

	for l := 0; l < numProjections; l++ {
		if d == 2 {
			theta := math.Pi * float64(l) / float64(numProjections)
			dir[0] = math.Cos(theta)
			dir[1] = math.Sin(theta)
		} else {
			// Deterministic Box-Muller over Halton sequences -> uniform direction on S^{d-1}
			normSq := 0.0
			for k := 0; k < d; k += 2 {
				u1 := math.Max(1e-12, math.Min(1.0-1e-12, haltonRadicalInverse(l+1, primes[k])))
				u2 := haltonRadicalInverse(l+1, primes[k+1])
				rad := math.Sqrt(-2.0 * math.Log(u1))
				ang := 2.0 * math.Pi * u2
				dir[k] = rad * math.Cos(ang)
				normSq += dir[k] * dir[k]
				if k+1 < d {
					dir[k+1] = rad * math.Sin(ang)
					normSq += dir[k+1] * dir[k+1]
				}
			}
			invNorm := 1.0 / math.Sqrt(normSq)
			for k := 0; k < d; k++ {
				dir[k] *= invNorm
			}
		}

		for i, pt := range cloudX {
			s := 0.0
			for k := 0; k < d; k++ {
				s += pt[k] * dir[k]
			}
			projX[i] = s
		}
		for j, pt := range cloudY {
			s := 0.0
			for k := 0; k < d; k++ {
				s += pt[k] * dir[k]
			}
			projY[j] = s
		}
		res1D, err := ExactWasserstein1DP(projX, weightsX, projY, weightsY, p)
		if err != nil {
			return 0, err
		}
		acc += res1D.RaisedCost
	}

	meanRaised := acc / float64(numProjections)
	if p == 1.0 {
		return meanRaised, nil
	}
	if p == 2.0 {
		return math.Sqrt(meanRaised), nil
	}
	return math.Pow(meanRaised, 1.0/p), nil
}

func haltonRadicalInverse(index, base int) float64 {
	result := 0.0
	f := 1.0 / float64(base)
	i := index
	for i > 0 {
		result += f * float64(i%base)
		i /= base
		f /= float64(base)
	}
	return result
}

func firstPrimes(count int) []int {
	out := make([]int, 0, count)
	for cand := 2; len(out) < count; cand++ {
		prime := true
		for p := 2; p*p <= cand; p++ {
			if cand%p == 0 {
				prime = false
				break
			}
		}
		if prime {
			out = append(out, cand)
		}
	}
	return out
}
