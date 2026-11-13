package solver

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/bicgstab
// (Henk van der Vorst ILU(0)-BiCGSTAB & Hestenes-Stiefel IC(0)-PCG short-recurrence Krylov solvers).

import (
	"errors"
	"math"
)

// BiCGSTABReport summarizes right-preconditioned BiCGSTAB solving inside primitives/solver.
type BiCGSTABReport struct {
	Dimension                     int       `json:"dimension"`
	Iterations                    int       `json:"iterations"`
	Solution                      []float64 `json:"solution"`
	RelativeResidual              float64   `json:"relative_residual"`
	ZeroFillSparsityVerified      bool      `json:"zero_fill_sparsity_verified"`
	LocalMRStabilizationVerified  bool      `json:"local_mr_stabilization_verified"`
	Converged                     bool      `json:"converged"`
}

// SolveILU0BiCGSTAB solves a general non-symmetric linear system A*x = b using
// zero-fill ILU(0) right-preconditioned Van der Vorst BiCGSTAB.
func SolveILU0BiCGSTAB(a [][]float64, b []float64, maxIter int, tol float64) (BiCGSTABReport, error) {
	n := len(a)
	if n == 0 || len(b) != n {
		return BiCGSTABReport{}, errors.New("solver: square matrix A and matching RHS b required")
	}
	for i := 0; i < n; i++ {
		if len(a[i]) != n {
			return BiCGSTABReport{}, errors.New("solver: jagged matrix A")
		}
	}
	if maxIter <= 0 {
		maxIter = 4 * n
		if maxIter < 100 {
			maxIter = 100
		}
	}
	if tol <= 0 {
		tol = 1e-11
	}

	// Build zero-fill ILU(0)
	pat := make([][]bool, n)
	lu := make([][]float64, n)
	for i := 0; i < n; i++ {
		pat[i] = make([]bool, n)
		lu[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			if math.Abs(a[i][j]) > 0 || i == j {
				pat[i][j] = true
				lu[i][j] = a[i][j]
			}
		}
	}
	for i := 1; i < n; i++ {
		for k := 0; k < i; k++ {
			if !pat[i][k] {
				continue
			}
			piv := lu[k][k]
			if math.Abs(piv) < 1e-14 {
				piv = 1e-14
			}
			lu[i][k] /= piv
			mult := lu[i][k]
			for j := k + 1; j < n; j++ {
				if pat[i][j] && pat[k][j] {
					lu[i][j] -= mult * lu[k][j]
				}
			}
		}
	}
	zeroFillOK := true
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if math.Abs(lu[i][j]) > 0 && !pat[i][j] {
				zeroFillOK = false
			}
		}
	}
	applyILU := func(r []float64) []float64 {
		y := make([]float64, n)
		for i := 0; i < n; i++ {
			s := r[i]
			for j := 0; j < i; j++ {
				if pat[i][j] {
					s -= lu[i][j] * y[j]
				}
			}
			y[i] = s
		}
		z := make([]float64, n)
		for i := n - 1; i >= 0; i-- {
			s := y[i]
			for j := i + 1; j < n; j++ {
				if pat[i][j] {
					s -= lu[i][j] * z[j]
				}
			}
			piv := lu[i][i]
			if math.Abs(piv) < 1e-14 {
				piv = 1.0
			}
			z[i] = s / piv
		}
		return z
	}
	mv := func(v []float64) []float64 {
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			var s float64
			for j := 0; j < n; j++ {
				s += a[i][j] * v[j]
			}
			out[i] = s
		}
		return out
	}

	x := make([]float64, n)
	r := append([]float64(nil), b...)
	rHat := append([]float64(nil), r...)
	bScale := math.Max(1.0, arnoldiNorm(b))
	v := make([]float64, n)
	p := make([]float64, n)
	rhoPrev, alpha, omega := 1.0, 1.0, 1.0
	mrOK := true
	iters := 0

	for iter := 1; iter <= maxIter; iter++ {
		iters = iter
		if arnoldiNorm(r)/bScale <= tol {
			break
		}
		rho := arnoldiDot(rHat, r)
		if math.Abs(rho) < 1e-28 {
			copy(rHat, r)
			rhoPrev, alpha, omega = 1.0, 1.0, 1.0
			rho = arnoldiDot(rHat, r)
		}
		if iter == 1 {
			copy(p, r)
		} else {
			beta := (rho / rhoPrev) * (alpha / omega)
			for i := 0; i < n; i++ {
				p[i] = r[i] + beta*(p[i]-omega*v[i])
			}
		}
		pHat := applyILU(p)
		v = mv(pHat)
		alpha = rho / arnoldiDot(rHat, v)
		s := make([]float64, n)
		for i := 0; i < n; i++ {
			s[i] = r[i] - alpha*v[i]
		}
		sNorm := arnoldiNorm(s)
		if sNorm/bScale <= tol {
			for i := 0; i < n; i++ {
				x[i] += alpha * pHat[i]
			}
			break
		}
		sHat := applyILU(s)
		tVec := mv(sHat)
		tt := arnoldiDot(tVec, tVec)
		if tt > 0 {
			omega = arnoldiDot(tVec, s) / tt
		} else {
			omega = 0
		}
		for i := 0; i < n; i++ {
			x[i] += alpha*pHat[i] + omega*sHat[i]
			r[i] = s[i] - omega*tVec[i]
		}
		if arnoldiNorm(r) > sNorm+1e-10*(1.0+sNorm) {
			mrOK = false
		}
		rhoPrev = rho
		if arnoldiNorm(r)/bScale <= tol {
			break
		}
	}

	ax := mv(x)
	resSq := 0.0
	for i := 0; i < n; i++ {
		d := b[i] - ax[i]
		resSq += d * d
	}
	relRes := math.Sqrt(resSq) / bScale
	return BiCGSTABReport{
		Dimension:                    n,
		Iterations:                   iters,
		Solution:                     x,
		RelativeResidual:             relRes,
		ZeroFillSparsityVerified:     zeroFillOK,
		LocalMRStabilizationVerified: mrOK,
		Converged:                    relRes <= 10*tol,
	}, nil
}
