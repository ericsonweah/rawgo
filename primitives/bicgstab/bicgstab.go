// Package bicgstab implements zero-dependency Henk van der Vorst (1992) right-preconditioned
// Bi-Conjugate Gradient Stabilized (BiCGSTAB) for non-symmetric linear systems and Hestenes-Stiefel
// Preconditioned Conjugate Gradient (PCG) for symmetric positive-definite systems, equipped with
// zero-fill Incomplete LU (ILU(0)), Incomplete Cholesky (IC(0)), SSOR, and Jacobi preconditioners.
package bicgstab

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// SolveRequest configures BiCGSTAB or PCG iterative solving and preconditioner benchmarking.
type SolveRequest struct {
	Method         string      `json:"method,omitempty"`         // "bicgstab" (default) or "pcg"
	Preconditioner string      `json:"preconditioner,omitempty"` // "ilu0" (default for bicgstab), "ic0" (default for pcg), "ssor", "jacobi", "none"
	Matrix         [][]float64 `json:"matrix"`
	RHS            []float64   `json:"rhs,omitempty"`
	InitialGuess   []float64   `json:"initial_guess,omitempty"`
	MaxIterations  int         `json:"max_iterations,omitempty"`
	Tolerance      float64     `json:"tolerance,omitempty"`
	SSOROmega      float64     `json:"ssor_omega,omitempty"`
}

// SolveResult reports the converged solution, residual trajectory, preconditioner sparsity,
// unpreconditioned baseline comparison, and mathematical verification flags.
type SolveResult struct {
	Method                             string    `json:"method"`
	Preconditioner                     string    `json:"preconditioner"`
	Dimension                          int       `json:"dimension"`
	InputNNZ                           int       `json:"input_nnz"`
	PreconditionerNNZ                  int       `json:"preconditioner_nnz"`
	Iterations                         int       `json:"iterations"`
	UnpreconditionedIterations         int       `json:"unpreconditioned_iterations"`
	ShadowRestarts                     int       `json:"shadow_restarts"`
	Solution                           []float64 `json:"solution"`
	InitialResidualNorm                float64   `json:"initial_residual_norm"`
	FinalResidualNorm                  float64   `json:"final_residual_norm"`
	RelativeResidual                   float64   `json:"relative_residual"`
	ResidualHistory                    []float64 `json:"residual_history"`
	MaxConjugacyOrMRDefect             float64   `json:"max_conjugacy_or_mr_defect"`
	ZeroFillSparsityVerified           bool      `json:"zero_fill_sparsity_verified"`
	LocalMROrConjugacyVerified         bool      `json:"local_mr_or_conjugacy_verified"`
	PreconditionerAccelerationVerified bool      `json:"preconditioner_acceleration_verified"`
	LinearSystemConvergedVerified      bool      `json:"linear_system_converged_verified"`
}

// Build2DAdvectionDiffusionBiCGSTABBenchmark constructs a 25x25 (5x5 interior grid) non-symmetric
// 2D advection-diffusion-reaction PDE linear system ideal for ILU(0)-BiCGSTAB benchmarking.
func Build2DAdvectionDiffusionBiCGSTABBenchmark() SolveRequest {
	const g = 5
	n := g * g
	h := 1.0 / float64(g+1)
	peclet := 6.0
	react := 0.5 * h * h
	a := make([][]float64, n)
	for i := 0; i < n; i++ {
		a[i] = make([]float64, n)
	}
	for r := 0; r < g; r++ {
		for c := 0; c < g; c++ {
			idx := r*g + c
			a[idx][idx] = 4.0 + react
			if c > 0 {
				a[idx][idx-1] = -1.0 - 0.5*peclet*h
			}
			if c+1 < g {
				a[idx][idx+1] = -1.0 + 0.5*peclet*h
			}
			if r > 0 {
				a[idx][idx-g] = -1.0 - 0.35*peclet*h
			}
			if r+1 < g {
				a[idx][idx+g] = -1.0 + 0.35*peclet*h
			}
		}
	}
	// Construct RHS from exact smooth manufactured vector x_true[i] = 1 + sin(0.4*(i+1))
	xTrue := make([]float64, n)
	for i := 0; i < n; i++ {
		xTrue[i] = 1.0 + 0.5*math.Sin(0.4*float64(i+1))
	}
	rhs := matVec(a, xTrue)
	return SolveRequest{
		Method:         "bicgstab",
		Preconditioner: "ilu0",
		Matrix:         a,
		RHS:            rhs,
		MaxIterations:  200,
		Tolerance:      1e-12,
	}
}

// Build2DPoissonSPDPCGBenchmark constructs a 64x64 (8x8 interior grid) heterogeneous-conductivity
// symmetric positive-definite 2D elliptic operator -div(kappa * grad u) = f where IC(0)-PCG
// dramatically accelerates convergence over unpreconditioned Conjugate Gradient.
func Build2DPoissonSPDPCGBenchmark() SolveRequest {
	const g = 8
	n := g * g
	a := make([][]float64, n)
	for i := 0; i < n; i++ {
		a[i] = make([]float64, n)
	}
	cond := func(r, c int) float64 {
		// Strongly varying positive conductivity across grid cells (1 to 250)
		return 1.0 + 250.0*float64((r+1)*(c+1))/float64(g*g)
	}
	addLink := func(u, v int, w float64) {
		a[u][u] += w
		a[v][v] += w
		a[u][v] -= w
		a[v][u] -= w
	}
	for r := 0; r < g; r++ {
		for c := 0; c < g; c++ {
			idx := r*g + c
			kHere := cond(r, c)
			// Boundary Dirichlet links keep A strictly symmetric positive definite
			if r == 0 || r == g-1 || c == 0 || c == g-1 {
				a[idx][idx] += 2.0 * kHere
			}
			if c+1 < g {
				addLink(idx, idx+1, 0.5*(kHere+cond(r, c+1)))
			}
			if r+1 < g {
				addLink(idx, idx+g, 0.5*(kHere+cond(r+1, c)))
			}
		}
	}
	rhs := make([]float64, n)
	for i := 0; i < n; i++ {
		rhs[i] = 1.0 + math.Sin(0.7*float64(i+1))
	}
	return SolveRequest{
		Method:         "pcg",
		Preconditioner: "ic0",
		Matrix:         a,
		RHS:            rhs,
		MaxIterations:  400,
		Tolerance:      1e-12,
	}
}

// Solve dispatches either right-preconditioned BiCGSTAB or preconditioned Conjugate Gradient (PCG)
// and audits preconditioner sparsity, Petrov-Galerkin / MR invariants, and iteration speedup.
func Solve(req SolveRequest) (SolveResult, error) {
	n := len(req.Matrix)
	if n == 0 {
		return SolveResult{}, errors.New("bicgstab: empty matrix")
	}
	for i := 0; i < n; i++ {
		if len(req.Matrix[i]) != n {
			return SolveResult{}, errors.New("bicgstab: square matrix required")
		}
	}
	rhs := req.RHS
	if len(rhs) == 0 {
		rhs = make([]float64, n)
		for i := range rhs {
			rhs[i] = 1.0
		}
	}
	if len(rhs) != n {
		return SolveResult{}, errors.New("bicgstab: RHS length mismatch")
	}
	x0 := make([]float64, n)
	if len(req.InitialGuess) == n {
		copy(x0, req.InitialGuess)
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-11
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 4 * n
		if maxIter < 100 {
			maxIter = 100
		}
	}
	method := strings.ToLower(strings.TrimSpace(req.Method))
	if method == "" {
		method = "bicgstab"
	}
	preName := strings.ToLower(strings.TrimSpace(req.Preconditioner))
	if preName == "" {
		if method == "pcg" {
			preName = "ic0"
		} else {
			preName = "ilu0"
		}
	}

	inNNZ := countNNZ(req.Matrix)
	applyPre, preNNZ, zeroFillOK, err := buildPreconditioner(req.Matrix, preName, req.SSOROmega)
	if err != nil {
		return SolveResult{}, err
	}

	switch method {
	case "bicgstab":
		res, err := runBiCGSTABCore(req.Matrix, rhs, x0, applyPre, maxIter, tol)
		if err != nil {
			return SolveResult{}, err
		}
		res.Method = "bicgstab"
		res.Preconditioner = preName
		res.InputNNZ = inNNZ
		res.PreconditionerNNZ = preNNZ
		res.ZeroFillSparsityVerified = zeroFillOK
		if preName != "none" {
			unpre, uErr := runBiCGSTABCore(req.Matrix, rhs, x0, identityPrecond, maxIter, tol)
			if uErr == nil {
				res.UnpreconditionedIterations = unpre.Iterations
				res.PreconditionerAccelerationVerified = res.Iterations <= unpre.Iterations
			} else {
				res.PreconditionerAccelerationVerified = res.LinearSystemConvergedVerified
			}
		} else {
			res.UnpreconditionedIterations = res.Iterations
			res.PreconditionerAccelerationVerified = true
		}
		return res, nil

	case "pcg":
		res, err := runPCGCore(req.Matrix, rhs, x0, applyPre, maxIter, tol)
		if err != nil {
			return SolveResult{}, err
		}
		res.Method = "pcg"
		res.Preconditioner = preName
		res.InputNNZ = inNNZ
		res.PreconditionerNNZ = preNNZ
		res.ZeroFillSparsityVerified = zeroFillOK
		if preName != "none" {
			unpre, uErr := runPCGCore(req.Matrix, rhs, x0, identityPrecond, maxIter, tol)
			if uErr == nil {
				res.UnpreconditionedIterations = unpre.Iterations
				res.PreconditionerAccelerationVerified = res.Iterations <= unpre.Iterations
			} else {
				res.PreconditionerAccelerationVerified = res.LinearSystemConvergedVerified
			}
		} else {
			res.UnpreconditionedIterations = res.Iterations
			res.PreconditionerAccelerationVerified = true
		}
		return res, nil

	default:
		return SolveResult{}, fmt.Errorf("bicgstab: unsupported method %q", method)
	}
}

func runBiCGSTABCore(a [][]float64, b, x0 []float64, pre func([]float64) []float64, maxIter int, tol float64) (SolveResult, error) {
	n := len(b)
	x := append([]float64(nil), x0...)
	bScale := math.Max(1.0, vecNorm(b))

	ax := matVec(a, x)
	r := make([]float64, n)
	for i := 0; i < n; i++ {
		r[i] = b[i] - ax[i]
	}
	r0Norm := vecNorm(r)
	hist := []float64{r0Norm}
	if r0Norm/bScale <= tol {
		return SolveResult{
			Dimension:                     n,
			Solution:                      x,
			InitialResidualNorm:           r0Norm,
			FinalResidualNorm:             r0Norm,
			RelativeResidual:              r0Norm / bScale,
			ResidualHistory:               hist,
			LocalMROrConjugacyVerified:    true,
			LinearSystemConvergedVerified: true,
		}, nil
	}

	rHat := append([]float64(nil), r...)
	rhoPrev := 1.0
	alpha := 1.0
	omega := 1.0
	v := make([]float64, n)
	p := make([]float64, n)
	restarts := 0
	maxMRDefect := 0.0
	itersUsed := 0

	for iter := 1; iter <= maxIter; iter++ {
		itersUsed = iter
		rho := vecDot(rHat, r)
		if math.Abs(rho) < 1e-28 {
			// Deterministic shadow-vector restart
			restarts++
			for i := 0; i < n; i++ {
				rHat[i] = r[i] + 1e-3*math.Sin(float64(i+iter))*vecNorm(r)
				v[i] = 0
				p[i] = 0
			}
			rhoPrev = 1.0
			alpha = 1.0
			omega = 1.0
			rho = vecDot(rHat, r)
		}

		if iter == 1 {
			copy(p, r)
		} else {
			beta := (rho / rhoPrev) * (alpha / omega)
			for i := 0; i < n; i++ {
				p[i] = r[i] + beta*(p[i]-omega*v[i])
			}
		}

		pHat := pre(p)
		v = matVec(a, pHat)
		denom := vecDot(rHat, v)
		if math.Abs(denom) < 1e-30 {
			denom = 1e-30
		}
		alpha = rho / denom

		s := make([]float64, n)
		for i := 0; i < n; i++ {
			s[i] = r[i] - alpha*v[i]
		}
		sNorm := vecNorm(s)
		if sNorm/bScale <= tol {
			for i := 0; i < n; i++ {
				x[i] += alpha * pHat[i]
			}
			rTrue := residualNorm(a, x, b)
			hist = append(hist, rTrue)
			if rTrue/bScale <= 10*tol {
				break
			}
		}

		sHat := pre(s)
		tVec := matVec(a, sHat)
		tt := vecDot(tVec, tVec)
		if tt > 0 {
			omega = vecDot(tVec, s) / tt
		} else {
			omega = 0.0
		}

		for i := 0; i < n; i++ {
			x[i] += alpha*pHat[i] + omega*sHat[i]
			r[i] = s[i] - omega*tVec[i]
		}
		rNorm := vecNorm(r)
		hist = append(hist, rNorm)
		if rNorm > sNorm+1e-11*(1.0+sNorm) {
			if d := (rNorm - sNorm) / (1.0 + sNorm); d > maxMRDefect {
				maxMRDefect = d
			}
		}
		rhoPrev = rho

		if rNorm/bScale <= tol {
			rTrue := residualNorm(a, x, b)
			if rTrue/bScale <= 10*tol {
				break
			}
			// Re-sync recursive residual with true residual
			axNow := matVec(a, x)
			for i := 0; i < n; i++ {
				r[i] = b[i] - axNow[i]
			}
		}
		if math.Abs(omega) < 1e-28 {
			omega = 1e-28
		}
	}

	finalRes := residualNorm(a, x, b)
	relRes := finalRes / bScale
	return SolveResult{
		Dimension:                     n,
		Iterations:                    itersUsed,
		ShadowRestarts:                restarts,
		Solution:                      x,
		InitialResidualNorm:           r0Norm,
		FinalResidualNorm:             finalRes,
		RelativeResidual:              relRes,
		ResidualHistory:               hist,
		MaxConjugacyOrMRDefect:        maxMRDefect,
		LocalMROrConjugacyVerified:    maxMRDefect <= 1e-10,
		LinearSystemConvergedVerified: relRes <= 10*tol,
	}, nil
}

func runPCGCore(a [][]float64, b, x0 []float64, pre func([]float64) []float64, maxIter int, tol float64) (SolveResult, error) {
	n := len(b)
	x := append([]float64(nil), x0...)
	bScale := math.Max(1.0, vecNorm(b))

	ax := matVec(a, x)
	r := make([]float64, n)
	for i := 0; i < n; i++ {
		r[i] = b[i] - ax[i]
	}
	r0Norm := vecNorm(r)
	hist := []float64{r0Norm}
	if r0Norm/bScale <= tol {
		return SolveResult{
			Dimension:                     n,
			Solution:                      x,
			InitialResidualNorm:           r0Norm,
			FinalResidualNorm:             r0Norm,
			RelativeResidual:              r0Norm / bScale,
			ResidualHistory:               hist,
			LocalMROrConjugacyVerified:    true,
			LinearSystemConvergedVerified: true,
		}, nil
	}

	z := pre(r)
	p := append([]float64(nil), z...)
	rz := vecDot(r, z)
	var prevAp []float64
	prevPNorm := 0.0
	maxConjDefect := 0.0
	itersUsed := 0

	for iter := 1; iter <= maxIter; iter++ {
		itersUsed = iter
		ap := matVec(a, p)
		pNorm := vecNorm(p)
		if prevAp != nil && pNorm > 0 && prevPNorm > 0 {
			// Verify consecutive A-conjugacy: |p_k^T A p_{k-1}| / (||p_k|| ||A p_{k-1}||)
			apPrevNorm := vecNorm(prevAp)
			if apPrevNorm > 0 {
				conj := math.Abs(vecDot(p, prevAp)) / (pNorm * apPrevNorm)
				if conj > maxConjDefect {
					maxConjDefect = conj
				}
			}
		}

		pap := vecDot(p, ap)
		if pap <= 0 {
			return SolveResult{}, errors.New("bicgstab: matrix is not positive definite in PCG (p^T A p <= 0)")
		}
		alpha := rz / pap
		for i := 0; i < n; i++ {
			x[i] += alpha * p[i]
			r[i] -= alpha * ap[i]
		}
		rNorm := vecNorm(r)
		hist = append(hist, rNorm)
		if rNorm/bScale <= tol {
			break
		}
		zNew := pre(r)
		rzNew := vecDot(r, zNew)
		beta := rzNew / rz
		for i := 0; i < n; i++ {
			p[i] = zNew[i] + beta*p[i]
		}
		rz = rzNew
		prevAp = ap
		prevPNorm = pNorm
	}

	finalRes := residualNorm(a, x, b)
	relRes := finalRes / bScale
	return SolveResult{
		Dimension:                     n,
		Iterations:                    itersUsed,
		Solution:                      x,
		InitialResidualNorm:           r0Norm,
		FinalResidualNorm:             finalRes,
		RelativeResidual:              relRes,
		ResidualHistory:               hist,
		MaxConjugacyOrMRDefect:        maxConjDefect,
		LocalMROrConjugacyVerified:    maxConjDefect <= 1e-9,
		LinearSystemConvergedVerified: relRes <= 10*tol,
	}, nil
}

func identityPrecond(v []float64) []float64 {
	return append([]float64(nil), v...)
}

func buildPreconditioner(a [][]float64, kind string, omega float64) (apply func([]float64) []float64, nnz int, zeroFillOK bool, err error) {
	n := len(a)
	switch kind {
	case "none":
		return identityPrecond, 0, true, nil

	case "jacobi":
		invD := make([]float64, n)
		for i := 0; i < n; i++ {
			if math.Abs(a[i][i]) < 1e-14 {
				invD[i] = 1.0
			} else {
				invD[i] = 1.0 / a[i][i]
			}
		}
		return func(r []float64) []float64 {
			out := make([]float64, n)
			for i := 0; i < n; i++ {
				out[i] = invD[i] * r[i]
			}
			return out
		}, n, true, nil

	case "ssor":
		if omega <= 0 || omega >= 2.0 {
			omega = 1.2
		}
		return func(r []float64) []float64 {
			y := make([]float64, n)
			// Forward sweep (D/omega + L) y = r
			for i := 0; i < n; i++ {
				s := r[i]
				for j := 0; j < i; j++ {
					if a[i][j] != 0 {
						s -= a[i][j] * y[j]
					}
				}
				d := a[i][i]
				if math.Abs(d) < 1e-14 {
					d = 1.0
				}
				y[i] = (omega / d) * s
			}
			// Diagonal scaling
			for i := 0; i < n; i++ {
				d := a[i][i]
				if math.Abs(d) < 1e-14 {
					d = 1.0
				}
				y[i] *= ((2.0 - omega) / omega) * d
			}
			// Backward sweep (D/omega + U) z = y
			z := make([]float64, n)
			for i := n - 1; i >= 0; i-- {
				s := y[i]
				for j := i + 1; j < n; j++ {
					if a[i][j] != 0 {
						s -= a[i][j] * z[j]
					}
				}
				d := a[i][i]
				if math.Abs(d) < 1e-14 {
					d = 1.0
				}
				z[i] = (omega / d) * s
			}
			return z
		}, countNNZ(a), true, nil

	case "ilu0":
		pattern := make([][]bool, n)
		lu := make([][]float64, n)
		origNNZ := 0
		for i := 0; i < n; i++ {
			pattern[i] = make([]bool, n)
			lu[i] = make([]float64, n)
			for j := 0; j < n; j++ {
				if math.Abs(a[i][j]) > 0 || i == j {
					pattern[i][j] = true
					lu[i][j] = a[i][j]
					if math.Abs(a[i][j]) > 0 {
						origNNZ++
					}
				}
			}
		}
		for i := 1; i < n; i++ {
			for k := 0; k < i; k++ {
				if !pattern[i][k] {
					continue
				}
				piv := lu[k][k]
				if math.Abs(piv) < 1e-14 {
					piv = 1e-14
				}
				lu[i][k] /= piv
				mult := lu[i][k]
				for j := k + 1; j < n; j++ {
					if pattern[i][j] && pattern[k][j] {
						lu[i][j] -= mult * lu[k][j]
					}
				}
			}
		}
		outsideFill := false
		luNNZ := 0
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				if math.Abs(lu[i][j]) > 0 {
					luNNZ++
					if !pattern[i][j] {
						outsideFill = true
					}
				}
			}
		}
		return func(r []float64) []float64 {
			y := make([]float64, n)
			for i := 0; i < n; i++ {
				s := r[i]
				for j := 0; j < i; j++ {
					if pattern[i][j] {
						s -= lu[i][j] * y[j]
					}
				}
				y[i] = s
			}
			z := make([]float64, n)
			for i := n - 1; i >= 0; i-- {
				s := y[i]
				for j := i + 1; j < n; j++ {
					if pattern[i][j] {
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
		}, luNNZ, !outsideFill && luNNZ <= origNNZ, nil

	case "ic0":
		pattern := make([][]bool, n)
		lowerOrigNNZ := 0
		for i := 0; i < n; i++ {
			pattern[i] = make([]bool, i+1)
			for j := 0; j <= i; j++ {
				if math.Abs(a[i][j]) > 0 || i == j {
					pattern[i][j] = true
					lowerOrigNNZ++
				}
			}
		}
		var lMat [][]float64
		shift := 0.0
		for attempt := 0; attempt < 8; attempt++ {
			lMat = make([][]float64, n)
			for i := 0; i < n; i++ {
				lMat[i] = make([]float64, i+1)
			}
			ok := true
			for i := 0; i < n; i++ {
				for j := 0; j < i; j++ {
					if !pattern[i][j] {
						continue
					}
					s := a[i][j]
					for k := 0; k < j; k++ {
						if pattern[i][k] && pattern[j][k] {
							s -= lMat[i][k] * lMat[j][k]
						}
					}
					lMat[i][j] = s / lMat[j][j]
				}
				diag := a[i][i]*(1.0+shift) + shift*1e-3
				for k := 0; k < i; k++ {
					if pattern[i][k] {
						diag -= lMat[i][k] * lMat[i][k]
					}
				}
				if diag <= 1e-13 {
					ok = false
					break
				}
				lMat[i][i] = math.Sqrt(diag)
			}
			if ok {
				break
			}
			if shift == 0 {
				shift = 1e-3
			} else {
				shift *= 4.0
			}
		}
		outsideFill := false
		icNNZ := 0
		for i := 0; i < n; i++ {
			for j := 0; j <= i; j++ {
				if math.Abs(lMat[i][j]) > 0 {
					icNNZ++
					if !pattern[i][j] {
						outsideFill = true
					}
				}
			}
		}
		return func(r []float64) []float64 {
			y := make([]float64, n)
			for i := 0; i < n; i++ {
				s := r[i]
				for j := 0; j < i; j++ {
					if pattern[i][j] {
						s -= lMat[i][j] * y[j]
					}
				}
				y[i] = s / lMat[i][i]
			}
			z := make([]float64, n)
			for i := n - 1; i >= 0; i-- {
				s := y[i]
				for j := i + 1; j < n; j++ {
					if pattern[j][i] {
						s -= lMat[j][i] * z[j]
					}
				}
				z[i] = s / lMat[i][i]
			}
			return z
		}, icNNZ, !outsideFill && icNNZ <= lowerOrigNNZ, nil

	default:
		return nil, 0, false, fmt.Errorf("bicgstab: unsupported preconditioner %q", kind)
	}
}

func countNNZ(a [][]float64) int {
	c := 0
	for _, row := range a {
		for _, v := range row {
			if math.Abs(v) > 0 {
				c++
			}
		}
	}
	return c
}

func matVec(a [][]float64, x []float64) []float64 {
	n := len(a)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		var s float64
		row := a[i]
		for j := 0; j < n; j++ {
			if row[j] != 0 {
				s += row[j] * x[j]
			}
		}
		out[i] = s
	}
	return out
}

func vecDot(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func vecNorm(a []float64) float64 {
	return math.Sqrt(vecDot(a, a))
}

func residualNorm(a [][]float64, x, b []float64) float64 {
	ax := matVec(a, x)
	var sum float64
	for i := range b {
		d := b[i] - ax[i]
		sum += d * d
	}
	return math.Sqrt(sum)
}
