package solver

import (
	"errors"
	"math"
)

// GMRESReport summarizes Saad-Schultz restarted GMRES(m) with progressive Givens rotations
// and Arnoldi Krylov subspace auditing inside primitives/solver.
type GMRESReport struct {
	Dimension                      int       `json:"dimension"`
	TotalIterations                int       `json:"total_iterations"`
	RestartsUsed                   int       `json:"restarts_used"`
	Solution                       []float64 `json:"solution"`
	InitialResidualNorm            float64   `json:"initial_residual_norm"`
	FinalResidualNorm              float64   `json:"final_residual_norm"`
	RelativeResidual               float64   `json:"relative_residual"`
	OrthonormalityDefectFrob       float64   `json:"orthonormality_defect_frob"`
	KrylovOrthonormalityVerified   bool      `json:"krylov_orthonormality_verified"`
	GivensResidualIdentityVerified bool      `json:"givens_residual_identity_verified"`
	Converged                      bool      `json:"converged"`
}

func arnoldiDot(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func arnoldiNorm(a []float64) float64 {
	return math.Sqrt(arnoldiDot(a, a))
}

func arnoldiGivens(a, b float64) (float64, float64) {
	if b == 0 {
		return 1.0, 0.0
	}
	r := math.Hypot(a, b)
	return a / r, b / r
}

// SolveNonSymmetricGMRES solves a general non-symmetric linear system A*x = b via
// restarted Arnoldi GMRES(restartDim) with two-pass DGKS reorthogonalization.
func SolveNonSymmetricGMRES(A [][]float64, b []float64, restartDim, maxRestarts int, tol float64) (GMRESReport, error) {
	n := len(A)
	if n == 0 || len(b) != n {
		return GMRESReport{}, errors.New("solver: square matrix A and matching RHS b required")
	}
	for i := 0; i < n; i++ {
		if len(A[i]) != n {
			return GMRESReport{}, errors.New("solver: jagged matrix A")
		}
	}
	if restartDim <= 0 || restartDim > n {
		restartDim = n
		if restartDim > 20 {
			restartDim = 20
		}
	}
	if maxRestarts <= 0 {
		maxRestarts = 10
	}
	if tol <= 0 {
		tol = 1e-11
	}

	x := make([]float64, n)
	bScale := math.Max(1.0, arnoldiNorm(b))
	residual := func(xk []float64) []float64 {
		r := make([]float64, n)
		for i := 0; i < n; i++ {
			r[i] = b[i] - arnoldiDot(A[i], xk)
		}
		return r
	}

	initRes := arnoldiNorm(residual(x))
	lastPred := initRes
	totalIters := 0
	restarts := 0
	var orthoDef float64
	captured := false

	for cyc := 0; cyc < maxRestarts; cyc++ {
		r := residual(x)
		beta := arnoldiNorm(r)
		if beta/bScale <= tol {
			lastPred = beta
			break
		}
		if cyc > 0 {
			restarts++
		}
		v0 := make([]float64, n)
		for i := 0; i < n; i++ {
			v0[i] = r[i] / beta
		}
		V := [][]float64{v0}
		R := make([][]float64, restartDim+1)
		for i := range R {
			R[i] = make([]float64, restartDim)
		}
		cs := make([]float64, restartDim)
		sn := make([]float64, restartDim)
		g := make([]float64, restartDim+1)
		g[0] = beta

		kSteps := 0
		for j := 0; j < restartDim; j++ {
			w := make([]float64, n)
			for i := 0; i < n; i++ {
				w[i] = arnoldiDot(A[i], V[j])
			}
			for pass := 0; pass < 2; pass++ {
				for i := 0; i <= j; i++ {
					hij := arnoldiDot(V[i], w)
					R[i][j] += hij
					for idx := 0; idx < n; idx++ {
						w[idx] -= hij * V[i][idx]
					}
				}
			}
			hj1 := arnoldiNorm(w)
			R[j+1][j] = hj1
			vj1 := make([]float64, n)
			if hj1 > 1e-15 {
				for idx := 0; idx < n; idx++ {
					vj1[idx] = w[idx] / hj1
				}
			}
			V = append(V, vj1)

			for i := 0; i < j; i++ {
				p, q := R[i][j], R[i+1][j]
				R[i][j] = cs[i]*p + sn[i]*q
				R[i+1][j] = -sn[i]*p + cs[i]*q
			}
			cj, sj := arnoldiGivens(R[j][j], R[j+1][j])
			cs[j], sn[j] = cj, sj
			R[j][j] = cj*R[j][j] + sj*R[j+1][j]
			R[j+1][j] = 0
			g[j+1] = -sj * g[j]
			g[j] = cj * g[j]

			kSteps = j + 1
			totalIters++
			lastPred = math.Abs(g[j+1])
			if lastPred/bScale <= tol || hj1 <= 1e-15 {
				break
			}
		}

		if !captured && kSteps > 0 {
			captured = true
			var sq float64
			for i := 0; i < kSteps; i++ {
				for j := 0; j < kSteps; j++ {
					ip := arnoldiDot(V[i], V[j])
					if i == j {
						ip -= 1.0
					}
					sq += ip * ip
				}
			}
			orthoDef = math.Sqrt(sq)
		}

		y := make([]float64, kSteps)
		for i := kSteps - 1; i >= 0; i-- {
			s := g[i]
			for j := i + 1; j < kSteps; j++ {
				s -= R[i][j] * y[j]
			}
			if math.Abs(R[i][i]) > 1e-30 {
				y[i] = s / R[i][i]
			}
		}
		for j := 0; j < kSteps; j++ {
			for i := 0; i < n; i++ {
				x[i] += y[j] * V[j][i]
			}
		}
		if lastPred/bScale <= tol {
			break
		}
	}

	finalRes := arnoldiNorm(residual(x))
	rel := finalRes / bScale
	return GMRESReport{
		Dimension:                      n,
		TotalIterations:                totalIters,
		RestartsUsed:                   restarts,
		Solution:                       x,
		InitialResidualNorm:            initRes,
		FinalResidualNorm:              finalRes,
		RelativeResidual:               rel,
		OrthonormalityDefectFrob:       orthoDef,
		KrylovOrthonormalityVerified:   orthoDef <= 1e-12*float64(n),
		GivensResidualIdentityVerified: math.Abs(finalRes-lastPred) <= 1e-10*bScale,
		Converged:                      rel <= tol*10.0,
	}, nil
}
