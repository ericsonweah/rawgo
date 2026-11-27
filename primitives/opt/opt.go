package opt

import (
	"errors"
	"math"
	"sort"
)

var (
	ErrInvalidDimensions = errors.New("opt: invalid matrix or vector dimensions")
	ErrInfeasibleBounds  = errors.New("opt: infeasible constraint bounds")
)

// ============================================================================
// 1. O(N^2 * M) Kuhn-Munkres (Hungarian) Minimum-Cost Bipartite Assignment
// ============================================================================

// HungarianResult holds the optimal 1-to-1 worker-to-task assignment and minimum total cost.
type HungarianResult struct {
	Assignment []int     `json:"assignment"` // worker i -> task j (0-indexed)
	TotalCost  float64   `json:"total_cost"`
	Potentials []float64 `json:"potentials"`
}

// SolveHungarianAssignment solves the minimum-cost bipartite assignment problem for an N x M cost matrix (N <= M)
// in O(N^2 * M) time using potentials and shortest augmenting paths.
func SolveHungarianAssignment(cost [][]float64) (HungarianResult, error) {
	n := len(cost)
	if n == 0 {
		return HungarianResult{}, ErrInvalidDimensions
	}
	m := len(cost[0])
	if m < n {
		return HungarianResult{}, ErrInvalidDimensions
	}
	for i := 0; i < n; i++ {
		if len(cost[i]) != m {
			return HungarianResult{}, ErrInvalidDimensions
		}
	}

	// 1-indexed arrays for classic Kuhn-Munkres potential augmentation
	u := make([]float64, n+1)
	v := make([]float64, m+1)
	p := make([]int, m+1)   // p[j] = worker assigned to column j
	way := make([]int, m+1) // augmenting tree predecessor for column j

	for i := 1; i <= n; i++ {
		p[0] = i
		j0 := 0
		minv := make([]float64, m+1)
		used := make([]bool, m+1)
		for j := 1; j <= m; j++ {
			minv[j] = math.Inf(1)
		}
		for {
			used[j0] = true
			i0 := p[j0]
			delta := math.Inf(1)
			j1 := 0
			for j := 1; j <= m; j++ {
				if !used[j] {
					cur := cost[i0-1][j-1] - u[i0] - v[j]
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
			for j := 0; j <= m; j++ {
				if used[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if p[j0] == 0 {
				break
			}
		}
		for {
			j1 := way[j0]
			p[j0] = p[j1]
			j0 = j1
			if j0 == 0 {
				break
			}
		}
	}

	assign := make([]int, n)
	total := 0.0
	for j := 1; j <= m; j++ {
		if p[j] > 0 {
			worker := p[j] - 1
			task := j - 1
			assign[worker] = task
			total += cost[worker][task]
		}
	}
	return HungarianResult{
		Assignment: assign,
		TotalCost:  total,
		Potentials: u[1:],
	}, nil
}

// ============================================================================
// 2. Duchi O(N log N) Euclidean Projection onto the Probability Simplex
// ============================================================================

// ProjectOntoSimplex computes argmin_{x >= 0, sum(x) = radius} 0.5 * ||x - v||_2^2 in O(N log N) time.
func ProjectOntoSimplex(v []float64, radius float64) ([]float64, error) {
	n := len(v)
	if n == 0 || radius <= 0 {
		return nil, ErrInvalidDimensions
	}
	u := make([]float64, n)
	copy(u, v)
	sort.Slice(u, func(i, j int) bool {
		return u[i] > u[j]
	})

	cssv := 0.0
	rho := 0
	for j := 0; j < n; j++ {
		cssv += u[j]
		theta := (cssv - radius) / float64(j+1)
		if u[j]-theta > 0 {
			rho = j + 1
		}
	}
	sumRho := 0.0
	for j := 0; j < rho; j++ {
		sumRho += u[j]
	}
	theta := (sumRho - radius) / float64(rho)

	out := make([]float64, n)
	for i := 0; i < n; i++ {
		val := v[i] - theta
		if val < 0 {
			val = 0
		}
		out[i] = val
	}
	return out, nil
}

// ============================================================================
// 3. Convex Quadratic Programming (Simplex & Box-Constrained QP)
// ============================================================================

// QPResult summarizes the optimal primal solution and objective of a Quadratic Program.
type QPResult struct {
	X          []float64 `json:"x"`
	Objective  float64   `json:"objective"`
	Iterations int       `json:"iterations"`
}

func evalQP(q [][]float64, c, x []float64) (float64, []float64) {
	n := len(x)
	grad := make([]float64, n)
	quad := 0.0
	lin := 0.0
	for i := 0; i < n; i++ {
		qx := 0.0
		for j := 0; j < n; j++ {
			qx += q[i][j] * x[j]
		}
		grad[i] = qx + c[i]
		quad += 0.5 * x[i] * qx
		lin += c[i] * x[i]
	}
	return quad + lin, grad
}

func frobeniusNorm(q [][]float64) float64 {
	sum := 0.0
	for i := range q {
		for _, v := range q[i] {
			sum += v * v
		}
	}
	n := math.Sqrt(sum)
	if n < 1e-6 {
		return 1.0
	}
	return n
}

// SolveSimplexQP minimizes 0.5 * x^T Q x + c^T x subject to x >= 0, sum(x) = 1
// (e.g., Markowitz portfolio variance minimization) using Nesterov Accelerated Projected Gradient Descent.
func SolveSimplexQP(q [][]float64, c []float64, maxIter int, tol float64) (QPResult, error) {
	n := len(c)
	if n == 0 || len(q) != n {
		return QPResult{}, ErrInvalidDimensions
	}
	for i := 0; i < n; i++ {
		if len(q[i]) != n {
			return QPResult{}, ErrInvalidDimensions
		}
	}
	if maxIter <= 0 {
		maxIter = 500
	}
	if tol <= 0 {
		tol = 1e-9
	}

	x := make([]float64, n)
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = 1.0 / float64(n)
		y[i] = x[i]
	}
	step := 1.0 / frobeniusNorm(q)
	tPrev := 1.0

	var iter int
	for iter = 1; iter <= maxIter; iter++ {
		_, grad := evalQP(q, c, y)
		cand := make([]float64, n)
		for i := 0; i < n; i++ {
			cand[i] = y[i] - step*grad[i]
		}
		xNext, err := ProjectOntoSimplex(cand, 1.0)
		if err != nil {
			return QPResult{}, err
		}
		diffNorm := 0.0
		for i := 0; i < n; i++ {
			d := xNext[i] - x[i]
			diffNorm += d * d
		}
		tNext := 0.5 * (1.0 + math.Sqrt(1.0+4.0*tPrev*tPrev))
		beta := (tPrev - 1.0) / tNext
		for i := 0; i < n; i++ {
			y[i] = xNext[i] + beta*(xNext[i]-x[i])
		}
		x = xNext
		tPrev = tNext
		if math.Sqrt(diffNorm) < tol {
			break
		}
	}
	obj, _ := evalQP(q, c, x)
	return QPResult{
		X:          x,
		Objective:  obj,
		Iterations: iter,
	}, nil
}

// SolveBoxQP minimizes 0.5 * x^T Q x + c^T x subject to lower[i] <= x[i] <= upper[i].
func SolveBoxQP(q [][]float64, c, lower, upper []float64, maxIter int, tol float64) (QPResult, error) {
	n := len(c)
	if n == 0 || len(q) != n || len(lower) != n || len(upper) != n {
		return QPResult{}, ErrInvalidDimensions
	}
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		if lower[i] > upper[i] {
			return QPResult{}, ErrInfeasibleBounds
		}
		x[i] = 0.5 * (lower[i] + upper[i])
	}
	if maxIter <= 0 {
		maxIter = 500
	}
	if tol <= 0 {
		tol = 1e-9
	}
	step := 1.0 / frobeniusNorm(q)

	var iter int
	for iter = 1; iter <= maxIter; iter++ {
		_, grad := evalQP(q, c, x)
		diffNorm := 0.0
		for i := 0; i < n; i++ {
			nx := x[i] - step*grad[i]
			if nx < lower[i] {
				nx = lower[i]
			} else if nx > upper[i] {
				nx = upper[i]
			}
			d := nx - x[i]
			diffNorm += d * d
			x[i] = nx
		}
		if math.Sqrt(diffNorm) < tol {
			break
		}
	}
	obj, _ := evalQP(q, c, x)
	return QPResult{
		X:          x,
		Objective:  obj,
		Iterations: iter,
	}, nil
}

// ============================================================================
// 4. Logarithmic-Barrier Interior-Point Solver for Inequality-Constrained QP
// ============================================================================

// SolveLogBarrierQP minimizes 0.5 * x^T Q x + c^T x subject to A*x <= b using a strictly feasible starting point x0.
func SolveLogBarrierQP(q [][]float64, c []float64, a [][]float64, b, x0 []float64) (QPResult, error) {
	n := len(c)
	m := len(b)
	if n == 0 || len(q) != n || len(a) != m || len(x0) != n {
		return QPResult{}, ErrInvalidDimensions
	}
	x := make([]float64, n)
	copy(x, x0)

	// Verify strict feasibility: b_i - a_i^T x > 0
	isFeasible := func(pt []float64) bool {
		for i := 0; i < m; i++ {
			dot := 0.0
			for j := 0; j < n; j++ {
				dot += a[i][j] * pt[j]
			}
			if b[i]-dot <= 1e-12 {
				return false
			}
		}
		return true
	}
	if !isFeasible(x) {
		return QPResult{}, ErrInfeasibleBounds
	}

	barrierValAndGrad := func(pt []float64, t float64) (float64, []float64) {
		fVal, fGrad := evalQP(q, c, pt)
		val := t * fVal
		grad := make([]float64, n)
		for j := 0; j < n; j++ {
			grad[j] = t * fGrad[j]
		}
		for i := 0; i < m; i++ {
			dot := 0.0
			for j := 0; j < n; j++ {
				dot += a[i][j] * pt[j]
			}
			slack := b[i] - dot
			val -= math.Log(slack)
			invSlack := 1.0 / slack
			for j := 0; j < n; j++ {
				grad[j] += a[i][j] * invSlack
			}
		}
		return val, grad
	}

	t := 1.0
	mu := 10.0
	totalIters := 0

	for outer := 0; outer < 8; outer++ {
		for inner := 0; inner < 120; inner++ {
			totalIters++
			curVal, grad := barrierValAndGrad(x, t)
			gNormSq := 0.0
			for _, g := range grad {
				gNormSq += g * g
			}
			if math.Sqrt(gNormSq)/t < 1e-6 {
				break
			}
			// Backtracking Armijo line search preserving strict interior feasibility
			alpha := 1.0 / (t*frobeniusNorm(q) + 10.0)
			cand := make([]float64, n)
			for ls := 0; ls < 40; ls++ {
				for j := 0; j < n; j++ {
					cand[j] = x[j] - alpha*grad[j]
				}
				if isFeasible(cand) {
					nextVal, _ := barrierValAndGrad(cand, t)
					if nextVal <= curVal-1e-4*alpha*gNormSq {
						copy(x, cand)
						break
					}
				}
				alpha *= 0.5
			}
		}
		t *= mu
	}

	obj, _ := evalQP(q, c, x)
	return QPResult{
		X:          x,
		Objective:  obj,
		Iterations: totalIters,
	}, nil
}
