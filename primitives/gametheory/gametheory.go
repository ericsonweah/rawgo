package gametheory

import (
	"errors"
	"math"
)

var (
	// ErrInvalidPayoffMatrix is returned when payoff matrices are empty or mismatched.
	ErrInvalidPayoffMatrix = errors.New("gametheory: invalid or mismatched payoff matrix dimensions")
)

// EquilibriumProfile represents a mixed strategy profile (RowStrategy p, ColStrategy q),
// expected payoffs, and exploitability (Nash distance).
type EquilibriumProfile struct {
	RowStrategy    []float64 `json:"row_strategy"`
	ColStrategy    []float64 `json:"col_strategy"`
	RowPayoff      float64   `json:"row_payoff"`
	ColPayoff      float64   `json:"col_payoff"`
	Exploitability float64   `json:"exploitability"`
}

// SolveZeroSumRegretMatching computes the minimax Nash equilibrium of a two-player zero-sum game
// with row payoff matrix A (m x n, column payoff -A) via Hart & Mas-Colell Regret Matching over iterations.
func SolveZeroSumRegretMatching(payoffA [][]float64, iterations int) (EquilibriumProfile, error) {
	m := len(payoffA)
	if m == 0 || len(payoffA[0]) == 0 {
		return EquilibriumProfile{}, ErrInvalidPayoffMatrix
	}
	n := len(payoffA[0])
	for i := 0; i < m; i++ {
		if len(payoffA[i]) != n {
			return EquilibriumProfile{}, ErrInvalidPayoffMatrix
		}
	}
	if iterations <= 0 {
		iterations = 5000
	}

	regretRow := make([]float64, m)
	regretCol := make([]float64, n)
	sumRow := make([]float64, m)
	sumCol := make([]float64, n)
	p := make([]float64, m)
	q := make([]float64, n)

	for it := 0; it < iterations; it++ {
		regretMatchDistribution(regretRow, p)
		regretMatchDistribution(regretCol, q)

		for i := 0; i < m; i++ {
			sumRow[i] += p[i]
		}
		for j := 0; j < n; j++ {
			sumCol[j] += q[j]
		}

		// Row action utilities u_row(i) = sum_j A[i][j] * q[j]
		rowActionUtil := make([]float64, m)
		expectedGameVal := 0.0
		for i := 0; i < m; i++ {
			var u float64
			for j := 0; j < n; j++ {
				u += payoffA[i][j] * q[j]
			}
			rowActionUtil[i] = u
			expectedGameVal += p[i] * u
		}

		// Col action utilities u_col(j) = -sum_i p[i] * A[i][j]
		colActionUtil := make([]float64, n)
		for j := 0; j < n; j++ {
			var u float64
			for i := 0; i < m; i++ {
				u -= p[i] * payoffA[i][j]
			}
			colActionUtil[j] = u
		}

		// Accumulate CFR+ / Regret Matching+ style clipped regrets for faster convergence
		for i := 0; i < m; i++ {
			regretRow[i] = math.Max(0, regretRow[i]+(rowActionUtil[i]-expectedGameVal))
		}
		for j := 0; j < n; j++ {
			regretCol[j] = math.Max(0, regretCol[j]+(colActionUtil[j]-(-expectedGameVal)))
		}
	}

	avgP := normalizeStrategy(sumRow)
	avgQ := normalizeStrategy(sumCol)
	val := bilinearPayoff(avgP, payoffA, avgQ)
	exploit := ZeroSumExploitability(payoffA, avgP, avgQ)

	return EquilibriumProfile{
		RowStrategy:    avgP,
		ColStrategy:    avgQ,
		RowPayoff:      val,
		ColPayoff:      -val,
		Exploitability: exploit,
	}, nil
}

// ZeroSumExploitability computes max_i (A q)_i - min_j (p^T A)_j >= 0.
func ZeroSumExploitability(payoffA [][]float64, p, q []float64) float64 {
	m := len(payoffA)
	n := len(payoffA[0])
	bestRow := math.Inf(-1)
	for i := 0; i < m; i++ {
		var u float64
		for j := 0; j < n; j++ {
			u += payoffA[i][j] * q[j]
		}
		if u > bestRow {
			bestRow = u
		}
	}
	worstColForRow := math.Inf(1)
	for j := 0; j < n; j++ {
		var u float64
		for i := 0; i < m; i++ {
			u += p[i] * payoffA[i][j]
		}
		if u < worstColForRow {
			worstColForRow = u
		}
	}
	return math.Max(0, bestRow-worstColForRow)
}

func regretMatchDistribution(regret, out []float64) {
	var posSum float64
	for _, r := range regret {
		if r > 0 {
			posSum += r
		}
	}
	if posSum > 1e-15 {
		for i, r := range regret {
			if r > 0 {
				out[i] = r / posSum
			} else {
				out[i] = 0
			}
		}
		return
	}
	u := 1.0 / float64(len(out))
	for i := range out {
		out[i] = u
	}
}

func normalizeStrategy(v []float64) []float64 {
	out := make([]float64, len(v))
	var sum float64
	for _, x := range v {
		if x > 0 {
			sum += x
		}
	}
	if sum <= 0 {
		u := 1.0 / float64(len(v))
		for i := range out {
			out[i] = u
		}
		return out
	}
	for i, x := range v {
		if x > 0 {
			out[i] = x / sum
		}
	}
	return out
}

func bilinearPayoff(p []float64, mat [][]float64, q []float64) float64 {
	var total float64
	for i := range p {
		for j := range q {
			total += p[i] * mat[i][j] * q[j]
		}
	}
	return total
}

// SolveBimatrixNashEquilibria finds all pure and fully-mixed/support-enumerated Nash equilibria
// of a general-sum bimatrix game (payoffA, payoffB) of size m x n (up to m, n <= 6).
func SolveBimatrixNashEquilibria(payoffA, payoffB [][]float64) ([]EquilibriumProfile, error) {
	m := len(payoffA)
	if m == 0 || len(payoffB) != m || len(payoffA[0]) == 0 {
		return nil, ErrInvalidPayoffMatrix
	}
	n := len(payoffA[0])
	for i := 0; i < m; i++ {
		if len(payoffA[i]) != n || len(payoffB[i]) != n {
			return nil, ErrInvalidPayoffMatrix
		}
	}

	maxK := m
	if n < maxK {
		maxK = n
	}
	var equilibria []EquilibriumProfile

	// Enumerate equal-sized non-empty supports S1 subset of {0..m-1}, S2 subset of {0..n-1}
	for k := 1; k <= maxK; k++ {
		rowSupports := kSubsets(m, k)
		colSupports := kSubsets(n, k)
		for _, s1 := range rowSupports {
			for _, s2 := range colSupports {
				p, okP := solveIndifferenceColPlayer(payoffB, m, s1, s2)
				if !okP {
					continue
				}
				q, okQ := solveIndifferenceRowPlayer(payoffA, n, s1, s2)
				if !okQ {
					continue
				}
				if isBestResponse(payoffA, payoffB, p, q, 1e-7) {
					uA := bilinearPayoff(p, payoffA, q)
					uB := bilinearPayoff(p, payoffB, q)
					equilibria = append(equilibria, EquilibriumProfile{
						RowStrategy:    p,
						ColStrategy:    q,
						RowPayoff:      uA,
						ColPayoff:      uB,
						Exploitability: bimatrixExploitability(payoffA, payoffB, p, q),
					})
				}
			}
		}
	}
	return equilibria, nil
}

// solveIndifferenceRowPlayer finds q supported on s2 such that sum_{j in s2} A[i][j] q[j] = v for all i in s1
// and sum_{j in s2} q[j] = 1, q[j] >= 0.
func solveIndifferenceRowPlayer(payoffA [][]float64, n int, s1, s2 []int) ([]float64, bool) {
	k := len(s1)
	if k == 1 {
		q := make([]float64, n)
		q[s2[0]] = 1.0
		return q, true
	}
	// Linear system of size k:
	// For r = 0..k-2: sum_{c=0..k-1} (A[s1[r]][s2[c]] - A[s1[k-1]][s2[c]]) * x_c = 0
	// For r = k-1:    sum_{c=0..k-1} 1 * x_c = 1
	mat := make([][]float64, k)
	rhs := make([]float64, k)
	for r := 0; r < k-1; r++ {
		mat[r] = make([]float64, k)
		for c := 0; c < k; c++ {
			mat[r][c] = payoffA[s1[r]][s2[c]] - payoffA[s1[k-1]][s2[c]]
		}
		rhs[r] = 0
	}
	mat[k-1] = make([]float64, k)
	for c := 0; c < k; c++ {
		mat[k-1][c] = 1.0
	}
	rhs[k-1] = 1.0

	sol, ok := solveLinearSystem(mat, rhs)
	if !ok {
		return nil, false
	}
	q := make([]float64, n)
	for c, val := range sol {
		if val < -1e-9 {
			return nil, false
		}
		if val < 0 {
			val = 0
		}
		q[s2[c]] = val
	}
	return normalizeStrategy(q), true
}

// solveIndifferenceColPlayer finds p supported on s1 such that sum_{i in s1} p[i] B[i][j] = v for all j in s2.
func solveIndifferenceColPlayer(payoffB [][]float64, m int, s1, s2 []int) ([]float64, bool) {
	k := len(s2)
	if k == 1 {
		p := make([]float64, m)
		p[s1[0]] = 1.0
		return p, true
	}
	mat := make([][]float64, k)
	rhs := make([]float64, k)
	for r := 0; r < k-1; r++ {
		mat[r] = make([]float64, k)
		for c := 0; c < k; c++ {
			mat[r][c] = payoffB[s1[c]][s2[r]] - payoffB[s1[c]][s2[k-1]]
		}
		rhs[r] = 0
	}
	mat[k-1] = make([]float64, k)
	for c := 0; c < k; c++ {
		mat[k-1][c] = 1.0
	}
	rhs[k-1] = 1.0

	sol, ok := solveLinearSystem(mat, rhs)
	if !ok {
		return nil, false
	}
	p := make([]float64, m)
	for c, val := range sol {
		if val < -1e-9 {
			return nil, false
		}
		if val < 0 {
			val = 0
		}
		p[s1[c]] = val
	}
	return normalizeStrategy(p), true
}

func isBestResponse(payoffA, payoffB [][]float64, p, q []float64, tol float64) bool {
	return bimatrixExploitability(payoffA, payoffB, p, q) <= tol
}

func bimatrixExploitability(payoffA, payoffB [][]float64, p, q []float64) float64 {
	uA := bilinearPayoff(p, payoffA, q)
	uB := bilinearPayoff(p, payoffB, q)

	maxGainA := 0.0
	for i := range payoffA {
		var rowU float64
		for j := range q {
			rowU += payoffA[i][j] * q[j]
		}
		if rowU-uA > maxGainA {
			maxGainA = rowU - uA
		}
	}
	maxGainB := 0.0
	for j := range q {
		var colU float64
		for i := range p {
			colU += p[i] * payoffB[i][j]
		}
		if colU-uB > maxGainB {
			maxGainB = colU - uB
		}
	}
	return maxGainA + maxGainB
}

func solveLinearSystem(a [][]float64, b []float64) ([]float64, bool) {
	n := len(b)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i], a[i])
		aug[i][n] = b[i]
	}
	for col := 0; col < n; col++ {
		pivot := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[pivot][col]) {
				pivot = r
			}
		}
		if math.Abs(aug[pivot][col]) < 1e-11 {
			return nil, false
		}
		aug[col], aug[pivot] = aug[pivot], aug[col]
		div := aug[col][col]
		for c := col; c <= n; c++ {
			aug[col][c] /= div
		}
		for r := 0; r < n; r++ {
			if r != col {
				factor := aug[r][col]
				for c := col; c <= n; c++ {
					aug[r][c] -= factor * aug[col][c]
				}
			}
		}
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = aug[i][n]
	}
	return out, true
}

func kSubsets(n, k int) [][]int {
	var res [][]int
	cur := make([]int, 0, k)
	var rec func(start int)
	rec = func(start int) {
		if len(cur) == k {
			cp := make([]int, k)
			copy(cp, cur)
			res = append(res, cp)
			return
		}
		for i := start; i < n; i++ {
			cur = append(cur, i)
			rec(i + 1)
			cur = cur[:len(cur)-1]
		}
	}
	rec(0)
	return res
}

// SimulateReplicatorDynamics integrates the evolutionary replicator dynamics ODE
// dx_i/dt = x_i * ((A x)_i - x^T A x) on the simplex for steps*dt.
func SimulateReplicatorDynamics(payoffA [][]float64, x0 []float64, dt float64, steps int) ([][]float64, error) {
	m := len(payoffA)
	if m == 0 || len(x0) != m || dt <= 0 || steps <= 0 {
		return nil, ErrInvalidPayoffMatrix
	}
	traj := make([][]float64, steps+1)
	x := normalizeStrategy(x0)
	traj[0] = x

	for s := 1; s <= steps; s++ {
		fitness := make([]float64, m)
		avgFit := 0.0
		for i := 0; i < m; i++ {
			for j := 0; j < m; j++ {
				fitness[i] += payoffA[i][j] * x[j]
			}
			avgFit += x[i] * fitness[i]
		}
		next := make([]float64, m)
		for i := 0; i < m; i++ {
			// Multiplicative / exponential replicator update preserves simplex interior exactly
			next[i] = x[i] * math.Exp(dt*(fitness[i]-avgFit))
		}
		x = normalizeStrategy(next)
		traj[s] = x
	}
	return traj, nil
}
