// Package arnoldi implements zero-dependency Walter Edwin Arnoldi (1951) non-symmetric
// Krylov upper-Hessenberg reduction, Youcef Saad & Martin Schultz (1986) restarted
// Generalized Minimal Residual (GMRES(m)) with progressive Givens plane rotations,
// and shifted Hessenberg Real-Schur complex Ritz eigenvalue extraction.
package arnoldi

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// ComplexRitz represents a possibly complex Ritz eigenvalue Re + i*Im of H_m.
type ComplexRitz struct {
	Re        float64 `json:"re"`
	Im        float64 `json:"im"`
	Magnitude float64 `json:"magnitude"`
}

// SolveRequest configures Arnoldi Hessenberg reduction, complex Ritz analysis, and GMRES(m) linear solving.
type SolveRequest struct {
	Matrix         [][]float64 `json:"matrix"`         // square N x N non-symmetric real matrix A
	RHS            []float64   `json:"rhs,omitempty"`  // optional right-hand side b for GMRES(m); defaults to ones if empty
	InitialGuess   []float64   `json:"initial_guess,omitempty"`
	RestartDim     int         `json:"restart_dim"`    // Krylov subspace dimension m per cycle (default min(N, 20))
	MaxRestarts    int         `json:"max_restarts"`   // maximum GMRES(m) outer restarts (default 10)
	Tolerance      float64     `json:"tolerance"`      // relative residual tolerance ||b - Ax|| / max(1, ||b||) (default 1e-11)
	Preconditioner string      `json:"preconditioner"` // "none" (default) or "jacobi"
}

// SolveResult reports the GMRES solution x, residual history, first-cycle Arnoldi Hessenberg
// invariants, complex Ritz spectrum, and formal verification certificates.
type SolveResult struct {
	Dimension                      int           `json:"dimension"`
	RestartDimUsed                 int           `json:"restart_dim_used"`
	TotalIterations                int           `json:"total_iterations"`
	RestartsUsed                   int           `json:"restarts_used"`
	Preconditioner                 string        `json:"preconditioner"`
	Solution                       []float64     `json:"solution"`
	InitialResidualNorm            float64       `json:"initial_residual_norm"`
	FinalResidualNorm              float64       `json:"final_residual_norm"`
	RelativeResidual               float64       `json:"relative_residual"`
	GivensPredictedResidual        float64       `json:"givens_predicted_residual"`
	ResidualHistory                []float64     `json:"residual_history"`
	HessenbergDim                  int           `json:"hessenberg_dim"`
	RitzEigenvalues                []ComplexRitz `json:"ritz_eigenvalues"`
	OrthonormalityDefectFrob       float64       `json:"orthonormality_defect_frob"`
	ArnoldiRelationDefectFrob      float64       `json:"arnoldi_relation_defect_frob"`
	RitzTraceDiscrepancy           float64       `json:"ritz_trace_discrepancy"`
	KrylovOrthonormalityVerified   bool          `json:"krylov_orthonormality_verified"`
	ArnoldiRelationVerified        bool          `json:"arnoldi_relation_verified"`
	MonotonicResidualVerified      bool          `json:"monotonic_residual_verified"`
	GivensResidualIdentityVerified bool          `json:"givens_residual_identity_verified"`
	RitzTraceInvariantVerified     bool          `json:"ritz_trace_invariant_verified"`
	LinearSystemConvergedVerified  bool          `json:"linear_system_converged_verified"`
}

func dotVec(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func normVec(a []float64) float64 {
	return math.Sqrt(dotVec(a, a))
}

func givensRotation(a, b float64) (c, s float64) {
	if b == 0 {
		return 1.0, 0.0
	}
	r := math.Hypot(a, b)
	return a / r, b / r
}

// ComputeHessenbergRitzEigenvalues reduces an m x m upper-Hessenberg matrix H to Real Schur
// quasi-upper-triangular form via Wilkinson-shifted QR steps with Givens rotations and extracts
// all real (1x1) and complex-conjugate (2x2) Ritz eigenvalues.
func ComputeHessenbergRitzEigenvalues(H [][]float64) []ComplexRitz {
	m := len(H)
	if m == 0 {
		return nil
	}
	T := make([][]float64, m)
	for i := 0; i < m; i++ {
		T[i] = make([]float64, m)
		copy(T[i], H[i])
	}

	const eps = 1e-14
	hi := m - 1
	iters := 0
	maxTotalIters := 80 * m

	extract2x2 := func(a, b, c, d float64) (ComplexRitz, ComplexRitz) {
		tr := a + d
		det := a*d - b*c
		disc := tr*tr - 4.0*det
		if disc >= 0 {
			sq := math.Sqrt(disc)
			var r1, r2 float64
			if tr >= 0 {
				r1 = 0.5 * (tr + sq)
			} else {
				r1 = 0.5 * (tr - sq)
			}
			if math.Abs(r1) > 1e-30 {
				r2 = det / r1
			} else {
				r2 = 0.5 * (tr - sq)
			}
			return ComplexRitz{Re: r1, Im: 0, Magnitude: math.Abs(r1)},
				ComplexRitz{Re: r2, Im: 0, Magnitude: math.Abs(r2)}
		}
		re := 0.5 * tr
		im := 0.5 * math.Sqrt(-disc)
		mag := math.Hypot(re, im)
		return ComplexRitz{Re: re, Im: im, Magnitude: mag},
			ComplexRitz{Re: re, Im: -im, Magnitude: mag}
	}

	var eigs []ComplexRitz
	cs := make([]float64, m)
	sn := make([]float64, m)

	for hi >= 0 && iters < maxTotalIters {
		if hi == 0 {
			v := T[0][0]
			eigs = append(eigs, ComplexRitz{Re: v, Im: 0, Magnitude: math.Abs(v)})
			hi = -1
			break
		}
		scale1 := math.Abs(T[hi-1][hi-1]) + math.Abs(T[hi][hi])
		if scale1 == 0 {
			scale1 = 1.0
		}
		if math.Abs(T[hi][hi-1]) <= eps*scale1 {
			v := T[hi][hi]
			eigs = append(eigs, ComplexRitz{Re: v, Im: 0, Magnitude: math.Abs(v)})
			hi--
			continue
		}
		if hi == 1 {
			e1, e2 := extract2x2(T[0][0], T[0][1], T[1][0], T[1][1])
			eigs = append(eigs, e1, e2)
			hi = -1
			break
		}
		scale2 := math.Abs(T[hi-2][hi-2]) + math.Abs(T[hi-1][hi-1])
		if scale2 == 0 {
			scale2 = 1.0
		}
		if math.Abs(T[hi-1][hi-2]) <= eps*scale2 {
			e1, e2 := extract2x2(T[hi-1][hi-1], T[hi-1][hi], T[hi][hi-1], T[hi][hi])
			eigs = append(eigs, e1, e2)
			hi -= 2
			continue
		}

		// Find active unreduced Hessenberg subblock [lo..hi]
		lo := hi - 1
		for lo > 0 {
			sc := math.Abs(T[lo-1][lo-1]) + math.Abs(T[lo][lo])
			if sc == 0 {
				sc = 1.0
			}
			if math.Abs(T[lo][lo-1]) <= eps*sc {
				T[lo][lo-1] = 0
				break
			}
			lo--
		}

		iters++
		// Exceptional shift if stalling on complex-conjugate pair, else Wilkinson / Francis double shift
		if iters%15 == 0 {
			// Implicit double-shift Francis QR step on T[lo..hi, lo..hi] for complex pairs
			francisDoubleShiftStep(T, lo, hi)
			continue
		}

		a, b, c, d := T[hi-1][hi-1], T[hi-1][hi], T[hi][hi-1], T[hi][hi]
		disc := (a-d)*(a-d) + 4.0*b*c
		if disc < 0 {
			// Complex pair at trailing 2x2: run real Francis double-shift Hessenberg step!
			francisDoubleShiftStep(T, lo, hi)
			continue
		}

		// Real Wilkinson shift closest to d = T[hi][hi]
		tr := a + d
		sq := math.Sqrt(disc)
		l1 := 0.5 * (tr + sq)
		l2 := 0.5 * (tr - sq)
		mu := l1
		if math.Abs(l2-d) < math.Abs(l1-d) {
			mu = l2
		}

		for i := lo; i <= hi; i++ {
			T[i][i] -= mu
		}
		for i := lo; i < hi; i++ {
			ci, si := givensRotation(T[i][i], T[i+1][i])
			cs[i], sn[i] = ci, si
			for col := i; col <= hi; col++ {
				x, y := T[i][col], T[i+1][col]
				T[i][col] = ci*x + si*y
				T[i+1][col] = -si*x + ci*y
			}
		}
		for i := lo; i < hi; i++ {
			ci, si := cs[i], sn[i]
			for row := lo; row <= i+1; row++ {
				x, y := T[row][i], T[row][i+1]
				T[row][i] = ci*x + si*y
				T[row][i+1] = -si*x + ci*y
			}
		}
		for i := lo; i <= hi; i++ {
			T[i][i] += mu
		}
	}

	// Fallback if maxTotalIters exhausted: extract remaining diagonal / 2x2 blocks
	for hi >= 0 {
		if hi == 0 {
			v := T[0][0]
			eigs = append(eigs, ComplexRitz{Re: v, Im: 0, Magnitude: math.Abs(v)})
			break
		}
		e1, e2 := extract2x2(T[hi-1][hi-1], T[hi-1][hi], T[hi][hi-1], T[hi][hi])
		eigs = append(eigs, e1, e2)
		hi -= 2
	}

	sort.Slice(eigs, func(i, j int) bool {
		if math.Abs(eigs[i].Re-eigs[j].Re) > 1e-10 {
			return eigs[i].Re > eigs[j].Re
		}
		return eigs[i].Im > eigs[j].Im
	})
	return eigs
}

// francisDoubleShiftStep performs one implicit real Francis double-shift bulge-chasing step
// on the unreduced upper-Hessenberg submatrix T[lo..hi, lo..hi].
func francisDoubleShiftStep(T [][]float64, lo, hi int) {
	nSub := hi - lo + 1
	if nSub < 3 {
		return
	}
	s := T[hi-1][hi-1] + T[hi][hi]
	t := T[hi-1][hi-1]*T[hi][hi] - T[hi-1][hi]*T[hi][hi-1]

	x := T[lo][lo]*T[lo][lo] + T[lo][lo+1]*T[lo+1][lo] - s*T[lo][lo] + t
	y := T[lo+1][lo] * (T[lo][lo] + T[lo+1][lo+1] - s)
	z := T[lo+1][lo] * T[lo+2][lo+1]

	for k := lo; k <= hi-2; k++ {
		var v []float64
		if k < hi-2 {
			v = []float64{x, y, z}
		} else {
			v = []float64{x, y}
		}
		normV := normVec(v)
		if normV > 0 {
			if v[0] >= 0 {
				v[0] += normV
			} else {
				v[0] -= normV
			}
			nv2 := normVec(v)
			if nv2 > 0 {
				for i := range v {
					v[i] /= nv2
				}
				r := len(v)
				colStart := k - 1
				if colStart < lo {
					colStart = lo
				}
				// Apply Householder P = I - 2 v v^T from left to rows k..k+r-1, cols colStart..len(T)-1
				for col := colStart; col < len(T); col++ {
					var dot float64
					for i := 0; i < r; i++ {
						dot += v[i] * T[k+i][col]
					}
					for i := 0; i < r; i++ {
						T[k+i][col] -= 2.0 * v[i] * dot
					}
				}
				// Apply P from right to rows 0..rowEnd, cols k..k+r-1
				rowEnd := k + 3
				if rowEnd > hi {
					rowEnd = hi
				}
				for row := 0; row <= rowEnd; row++ {
					var dot float64
					for i := 0; i < r; i++ {
						dot += T[row][k+i] * v[i]
					}
					for i := 0; i < r; i++ {
						T[row][k+i] -= 2.0 * dot * v[i]
					}
				}
			}
		}
		x = T[k+1][k]
		y = T[k+2][k]
		if k+3 <= hi {
			z = T[k+3][k]
		}
	}

	// Final 2x2 Givens cleanup on (hi-1, hi) if needed
	if hi-1 > lo {
		c, sn := givensRotation(T[hi-1][hi-2], T[hi][hi-2])
		for col := hi - 2; col < len(T); col++ {
			p, q := T[hi-1][col], T[hi][col]
			T[hi-1][col] = c*p + sn*q
			T[hi][col] = -sn*p + c*q
		}
		for row := 0; row <= hi; row++ {
			p, q := T[row][hi-1], T[row][hi]
			T[row][hi-1] = c*p + sn*q
			T[row][hi] = -sn*p + c*q
		}
	}
}

// Solve executes restarted Saad-Schultz GMRES(m) on A*x = b together with Arnoldi
// upper-Hessenberg invariance auditing and Real-Schur complex Ritz eigenvalue extraction.
func Solve(req SolveRequest) (SolveResult, error) {
	n := len(req.Matrix)
	if n == 0 {
		return SolveResult{}, fmt.Errorf("arnoldi: non-empty square matrix required")
	}
	var matFrobSq float64
	for i := 0; i < n; i++ {
		if len(req.Matrix[i]) != n {
			return SolveResult{}, fmt.Errorf("arnoldi: matrix must be square (row %d has length %d, expected %d)", i, len(req.Matrix[i]), n)
		}
		for j := 0; j < n; j++ {
			v := req.Matrix[i][j]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return SolveResult{}, fmt.Errorf("arnoldi: non-finite matrix entry at (%d, %d)", i, j)
			}
			matFrobSq += v * v
		}
	}
	matFrob := math.Sqrt(matFrobSq)

	b := make([]float64, n)
	if len(req.RHS) == 0 {
		for i := 0; i < n; i++ {
			b[i] = 1.0
		}
	} else {
		if len(req.RHS) != n {
			return SolveResult{}, fmt.Errorf("arnoldi: rhs length %d does not match matrix dimension %d", len(req.RHS), n)
		}
		copy(b, req.RHS)
	}

	x := make([]float64, n)
	if len(req.InitialGuess) > 0 {
		if len(req.InitialGuess) != n {
			return SolveResult{}, fmt.Errorf("arnoldi: initial_guess length %d does not match %d", len(req.InitialGuess), n)
		}
		copy(x, req.InitialGuess)
	}

	prec := strings.ToLower(strings.TrimSpace(req.Preconditioner))
	if prec == "" {
		prec = "none"
	}
	if prec != "none" && prec != "jacobi" {
		return SolveResult{}, fmt.Errorf("arnoldi: unsupported preconditioner %q", req.Preconditioner)
	}
	invDiag := make([]float64, n)
	for i := 0; i < n; i++ {
		if prec == "jacobi" && math.Abs(req.Matrix[i][i]) > 1e-14 {
			invDiag[i] = 1.0 / req.Matrix[i][i]
		} else {
			invDiag[i] = 1.0
		}
	}

	m := req.RestartDim
	if m <= 0 {
		m = n
		if m > 20 {
			m = 20
		}
	}
	if m > n {
		m = n
	}
	maxRestarts := req.MaxRestarts
	if maxRestarts <= 0 {
		maxRestarts = 10
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-11
	}

	applyOp := func(v []float64) []float64 {
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			out[i] = invDiag[i] * dotVec(req.Matrix[i], v)
		}
		return out
	}
	evalResidual := func(xk []float64) []float64 {
		r := make([]float64, n)
		for i := 0; i < n; i++ {
			r[i] = invDiag[i] * (b[i] - dotVec(req.Matrix[i], xk))
		}
		return r
	}

	bPre := make([]float64, n)
	for i := 0; i < n; i++ {
		bPre[i] = invDiag[i] * b[i]
	}
	bScale := math.Max(1.0, normVec(bPre))

	r0 := evalResidual(x)
	initRes := normVec(r0)
	resHistory := []float64{initRes}

	var firstH [][]float64
	var orthoDefect, arnoldiDefect float64
	capturedFirstCycle := false

	totalIters := 0
	restartsUsed := 0
	lastGivensPred := initRes

	for cycle := 0; cycle < maxRestarts; cycle++ {
		r := evalResidual(x)
		beta := normVec(r)
		if beta/bScale <= tol {
			lastGivensPred = beta
			break
		}
		if cycle > 0 {
			restartsUsed++
		}

		V := make([][]float64, 0, m+1)
		v0 := make([]float64, n)
		for i := 0; i < n; i++ {
			v0[i] = r[i] / beta
		}
		V = append(V, v0)

		// Hbar is (m+1) x m: Hbar[row][col] holds raw Arnoldi entries, R[row][col] holds Givens-rotated upper-triangular entries
		Hraw := make([][]float64, m+1)
		R := make([][]float64, m+1)
		for i := 0; i <= m; i++ {
			Hraw[i] = make([]float64, m)
			R[i] = make([]float64, m)
		}
		cs := make([]float64, m)
		sn := make([]float64, m)
		g := make([]float64, m+1)
		g[0] = beta

		kSteps := 0
		for j := 0; j < m; j++ {
			w := applyOp(V[j])
			// Two-pass DGKS Modified Gram-Schmidt orthogonalization
			for pass := 0; pass < 2; pass++ {
				for i := 0; i <= j; i++ {
					hij := dotVec(V[i], w)
					Hraw[i][j] += hij
					for idx := 0; idx < n; idx++ {
						w[idx] -= hij * V[i][idx]
					}
				}
			}
			hj1 := normVec(w)
			Hraw[j+1][j] = hj1
			vj1 := make([]float64, n)
			if hj1 > 1e-15 {
				for idx := 0; idx < n; idx++ {
					vj1[idx] = w[idx] / hj1
				}
			}
			V = append(V, vj1)

			// Copy column j into R and apply previous Givens rotations 0..j-1
			for i := 0; i <= j+1; i++ {
				R[i][j] = Hraw[i][j]
			}
			for i := 0; i < j; i++ {
				p, q := R[i][j], R[i+1][j]
				R[i][j] = cs[i]*p + sn[i]*q
				R[i+1][j] = -sn[i]*p + cs[i]*q
			}

			// New Givens rotation eliminating R[j+1][j]
			cj, sj := givensRotation(R[j][j], R[j+1][j])
			cs[j], sn[j] = cj, sj
			R[j][j] = cj*R[j][j] + sj*R[j+1][j]
			R[j+1][j] = 0.0

			g[j+1] = -sj * g[j]
			g[j] = cj * g[j]

			kSteps = j + 1
			totalIters++
			predRes := math.Abs(g[j+1])
			lastGivensPred = predRes
			resHistory = append(resHistory, predRes)

			if predRes/bScale <= tol || hj1 <= 1e-15 {
				break
			}
		}

		if !capturedFirstCycle && kSteps > 0 {
			capturedFirstCycle = true
			firstH = make([][]float64, kSteps)
			for i := 0; i < kSteps; i++ {
				firstH[i] = make([]float64, kSteps)
				for j := 0; j < kSteps; j++ {
					firstH[i][j] = Hraw[i][j]
				}
			}
			// Audit ||V_k^T V_k - I_k||_F and ||Op*V_k - V_{k+1}*Hbar_k||_F
			var oSq, relSq float64
			for i := 0; i < kSteps; i++ {
				for j := 0; j < kSteps; j++ {
					ip := dotVec(V[i], V[j])
					if i == j {
						ip -= 1.0
					}
					oSq += ip * ip
				}
			}
			orthoDefect = math.Sqrt(oSq)

			for j := 0; j < kSteps; j++ {
				av := applyOp(V[j])
				for rIdx := 0; rIdx < n; rIdx++ {
					var rhs float64
					for i := 0; i <= j+1; i++ {
						rhs += V[i][rIdx] * Hraw[i][j]
					}
					d := av[rIdx] - rhs
					relSq += d * d
				}
			}
			arnoldiDefect = math.Sqrt(relSq)
		}

		// Back-substitute kSteps x kSteps upper-triangular R * y = g[0:kSteps]
		y := make([]float64, kSteps)
		for i := kSteps - 1; i >= 0; i-- {
			sum := g[i]
			for j := i + 1; j < kSteps; j++ {
				sum -= R[i][j] * y[j]
			}
			if math.Abs(R[i][i]) > 1e-30 {
				y[i] = sum / R[i][i]
			}
		}
		for j := 0; j < kSteps; j++ {
			yj := y[j]
			for i := 0; i < n; i++ {
				x[i] += yj * V[j][i]
			}
		}

		if lastGivensPred/bScale <= tol {
			break
		}
	}

	// If initial guess already solved the system, run 1 Arnoldi step to populate Hessenberg/Ritz diagnostics
	if !capturedFirstCycle {
		v0 := make([]float64, n)
		v0[0] = 1.0
		av := applyOp(v0)
		h00 := dotVec(v0, av)
		firstH = [][]float64{{h00}}
	}

	finalPreRes := normVec(evalResidual(x))
	// Also measure unpreconditioned residual ||b - Ax||_2
	rawResSq := 0.0
	rawBSq := 0.0
	for i := 0; i < n; i++ {
		ri := b[i] - dotVec(req.Matrix[i], x)
		rawResSq += ri * ri
		rawBSq += b[i] * b[i]
	}
	finalRawRes := math.Sqrt(rawResSq)
	relRes := finalRawRes / math.Max(1.0, math.Sqrt(rawBSq))

	ritz := ComputeHessenbergRitzEigenvalues(firstH)
	var trH, trRitz float64
	for i := range firstH {
		trH += firstH[i][i]
	}
	for _, ev := range ritz {
		trRitz += ev.Re
	}
	traceDisc := math.Abs(trH - trRitz)

	monoOK := true
	for i := 1; i < len(resHistory); i++ {
		if resHistory[i] > resHistory[i-1]+1e-12*bScale {
			monoOK = false
			break
		}
	}

	opScale := 1.0 + matFrob
	kDim := len(firstH)

	return SolveResult{
		Dimension:                      n,
		RestartDimUsed:                 m,
		TotalIterations:                totalIters,
		RestartsUsed:                   restartsUsed,
		Preconditioner:                 prec,
		Solution:                       x,
		InitialResidualNorm:            initRes,
		FinalResidualNorm:              finalRawRes,
		RelativeResidual:               relRes,
		GivensPredictedResidual:        lastGivensPred,
		ResidualHistory:                resHistory,
		HessenbergDim:                  kDim,
		RitzEigenvalues:                ritz,
		OrthonormalityDefectFrob:       orthoDefect,
		ArnoldiRelationDefectFrob:      arnoldiDefect,
		RitzTraceDiscrepancy:           traceDisc,
		KrylovOrthonormalityVerified:   orthoDefect <= 1e-12*float64(math.Max(1, float64(kDim))),
		ArnoldiRelationVerified:        arnoldiDefect <= 1e-11*opScale,
		MonotonicResidualVerified:      monoOK,
		GivensResidualIdentityVerified: math.Abs(finalPreRes-lastGivensPred) <= 1e-10*bScale,
		RitzTraceInvariantVerified:     traceDisc <= 1e-9*opScale,
		LinearSystemConvergedVerified:  finalPreRes/bScale <= tol*10.0,
	}, nil
}

// BuildConvectionDiffusionGMRESBenchmark constructs a 20x20 strongly non-symmetric
// advection-diffusion finite-difference operator (-nu * d^2/dx^2 + c * d/dx) whose
// skew-symmetric convection term produces genuinely complex-conjugate eigenvalues.
func BuildConvectionDiffusionGMRESBenchmark() SolveRequest {
	const n = 20
	A := make([][]float64, n)
	b := make([]float64, n)
	const diff = 1.0
	const conv = 2.25 // cell Peclet > 2: (-diff - conv)*(-diff + conv) < 0 produces genuine complex-conjugate eigenvalues
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
		A[i][i] = 2.0 * diff
		if i > 0 {
			A[i][i-1] = -diff - conv
		}
		if i+1 < n {
			A[i][i+1] = -diff + conv
		}
		b[i] = math.Sin(float64(i+1) * math.Pi / float64(n+1))
	}
	return SolveRequest{
		Matrix:      A,
		RHS:         b,
		RestartDim:  16,
		MaxRestarts: 16,
		Tolerance:   1e-12,
	}
}
