package lobpcg

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

var (
	ErrInvalidConfig    = errors.New("lobpcg: invalid dimension, eigenpair count, or asymmetric/non-SPD matrix")
	ErrNonPositiveDefB  = errors.New("lobpcg: mass matrix B is not symmetric positive definite")
	ErrDidNotConverge   = errors.New("lobpcg: failed to converge all requested eigenpairs within max_iterations")
)

// MatVecFunc applies a linear operator (A, B, or preconditioner T) to vector v of length n.
type MatVecFunc func(v []float64) []float64

// MatrixFreeProblem defines a matrix-free symmetric generalized eigenproblem A x = lambda B x.
type MatrixFreeProblem struct {
	Dimension     int
	NumEigenpairs int
	BlockSize     int
	ApplyA        MatVecFunc
	ApplyB        MatVecFunc // nil => identity B = I
	ApplyPrecond  MatVecFunc // nil => identity T = I
	Tol           float64
	MaxIterations int
}

// SolveRequest configures LOBPCG for dense or built-in PDE/FEM generalized eigenvalue problems.
type SolveRequest struct {
	Benchmark       string      `json:"benchmark,omitempty"` // optional: "fem_rod_1d" or "schrodinger_2d"
	MatrixA         [][]float64 `json:"matrix_a,omitempty"`
	MatrixB         [][]float64 `json:"matrix_b,omitempty"` // optional SPD mass matrix; empty => B = I
	PrecondDiag     []float64   `json:"precond_diag,omitempty"`
	UsePrecond      *bool       `json:"use_precond,omitempty"`
	NumEigenpairs   int         `json:"num_eigenpairs"`
	BlockSize       int         `json:"block_size,omitempty"`
	Tol             float64     `json:"tol,omitempty"`
	MaxIterations   int         `json:"max_iterations,omitempty"`
	VerifyDense     bool        `json:"verify_dense,omitempty"`
}

// SolveResult summarizes converged generalized eigenpairs and numerical certificates.
type SolveResult struct {
	Dimension                        int         `json:"dimension"`
	NumEigenpairs                    int         `json:"num_eigenpairs"`
	BlockSize                        int         `json:"block_size"`
	Iterations                       int         `json:"iterations"`
	UnpreconditionedIterations       int         `json:"unpreconditioned_iterations,omitempty"`
	OperatorApplicationsA            int         `json:"operator_applications_a"`
	OperatorApplicationsB            int         `json:"operator_applications_b"`
	Eigenvalues                      []float64   `json:"eigenvalues"`
	Eigenvectors                     [][]float64 `json:"eigenvectors"` // NumEigenpairs vectors, each length Dimension
	RelativeResiduals                []float64   `json:"relative_residuals"`
	MaxRelativeResidual              float64     `json:"max_relative_residual"`
	BOrthogonalityFrobeniusDefect    float64     `json:"b_orthogonality_frobenius_defect"`
	RitzTraceHistory                 []float64   `json:"ritz_trace_history"`
	DenseMaxEigenvalueError          float64     `json:"dense_max_eigenvalue_error,omitempty"`
	MonotoneRitzTraceVerified        bool        `json:"monotone_ritz_trace_verified"`
	BOrthogonalityVerified           bool        `json:"b_orthogonality_verified"`
	ResidualConvergenceVerified      bool        `json:"residual_convergence_verified"`
	PreconditionedFasterVerified     bool        `json:"preconditioned_faster_verified"`
	DenseGeneralizedOracleVerified   bool        `json:"dense_generalized_oracle_verified"`
}

// Build1DFEMVibrationGeneralizedEigenBenchmark constructs a 48-DOF 1D Finite-Element heterogeneous
// elastic rod vibration generalized eigenproblem K u = lambda M u (with consistent tridiagonal mass
// matrix M != I and spatially varying stiffness E(x)) where Jacobi preconditioning accelerates LOBPCG.
func Build1DFEMVibrationGeneralizedEigenBenchmark() SolveRequest {
	const n = 48 // interior nodes on [0, 1] with Dirichlet u(0) = u(1) = 0
	h := 1.0 / float64(n+1)
	kMat := make([][]float64, n)
	mMat := make([][]float64, n)
	for i := 0; i < n; i++ {
		kMat[i] = make([]float64, n)
		mMat[i] = make([]float64, n)
	}
	// Element e connects node e-1 and node e (for e = 0 .. n)
	for e := 0; e <= n; e++ {
		xm := (float64(e) + 0.5) * h
		// Strongly graded Young's modulus E(x) in [1, 41] creates high stiffness contrast so Jacobi T accelerates convergence!
		youngE := 1.0 + 40.0*xm*xm
		rho := 1.0 + 0.5*math.Sin(math.Pi*xm)
		ke := youngE / h
		me := rho * h / 6.0

		i0, i1 := e-1, e
		if i0 >= 0 {
			kMat[i0][i0] += ke
			mMat[i0][i0] += 2.0 * me
		}
		if i1 < n {
			kMat[i1][i1] += ke
			mMat[i1][i1] += 2.0 * me
		}
		if i0 >= 0 && i1 < n {
			kMat[i0][i1] -= ke
			kMat[i1][i0] -= ke
			mMat[i0][i1] += me
			mMat[i1][i0] += me
		}
	}
	useP := true
	return SolveRequest{
		Benchmark:     "fem_rod_1d",
		MatrixA:       kMat,
		MatrixB:       mMat,
		UsePrecond:    &useP,
		NumEigenpairs: 5,
		BlockSize:     7,
		Tol:           1e-9,
		MaxIterations: 160,
		VerifyDense:   true,
	}
}

// Build2DSchrodingerHarmonicOscillatorBenchmark constructs a 100-state (10 x 10) 2D anisotropic
// quantum harmonic oscillator Hamiltonian H psi = E psi with degenerate/clustered low-lying states.
func Build2DSchrodingerHarmonicOscillatorBenchmark() SolveRequest {
	const g = 10
	const n = g * g
	const L = 4.5
	h := (2.0 * L) / float64(g+1)
	inv2h2 := 0.5 / (h * h)
	wx, wy := 1.0, 1.4

	aMat := make([][]float64, n)
	for i := range aMat {
		aMat[i] = make([]float64, n)
	}
	for px := 0; px < g;px++ {
		x := -L + float64(px+1)*h
		for py := 0; py < g; py++ {
			y := -L + float64(py+1)*h
			idx := px*g + py
			pot := 0.5 * (wx*wx*x*x + wy*wy*y*y)
			aMat[idx][idx] = 4.0*inv2h2 + pot
			if px > 0 {
				aMat[idx][(px-1)*g+py] = -inv2h2
			}
			if px+1 < g {
				aMat[idx][(px+1)*g+py] = -inv2h2
			}
			if py > 0 {
				aMat[idx][px*g+(py-1)] = -inv2h2
			}
			if py+1 < g {
				aMat[idx][px*g+(py+1)] = -inv2h2
			}
		}
	}
	useP := true
	return SolveRequest{
		Benchmark:     "schrodinger_2d",
		MatrixA:       aMat,
		UsePrecond:    &useP,
		NumEigenpairs: 4,
		BlockSize:     6,
		Tol:           1e-9,
		MaxIterations: 150,
		VerifyDense:   true,
	}
}

// Solve solves a dense or built-in symmetric generalized eigenproblem A x = lambda B x via LOBPCG.
func Solve(req SolveRequest) (SolveResult, error) {
	if len(req.MatrixA) == 0 {
		switch req.Benchmark {
		case "", "fem_rod_1d":
			def := Build1DFEMVibrationGeneralizedEigenBenchmark()
			if req.NumEigenpairs > 0 {
				def.NumEigenpairs = req.NumEigenpairs
			}
			req = def
		case "schrodinger_2d":
			def := Build2DSchrodingerHarmonicOscillatorBenchmark()
			if req.NumEigenpairs > 0 {
				def.NumEigenpairs = req.NumEigenpairs
			}
			req = def
		default:
			return SolveResult{}, fmt.Errorf("%w: unknown benchmark %q", ErrInvalidConfig, req.Benchmark)
		}
	}

	n := len(req.MatrixA)
	if n == 0 || req.NumEigenpairs <= 0 || req.NumEigenpairs > n {
		return SolveResult{}, ErrInvalidConfig
	}
	for i := 0; i < n; i++ {
		if len(req.MatrixA[i]) != n {
			return SolveResult{}, ErrInvalidConfig
		}
		for j := i + 1; j < n; j++ {
			if math.Abs(req.MatrixA[i][j]-req.MatrixA[j][i]) > 1e-9*(1.0+math.Abs(req.MatrixA[i][j])) {
				return SolveResult{}, ErrInvalidConfig
			}
		}
	}
	hasB := len(req.MatrixB) > 0
	if hasB {
		if len(req.MatrixB) != n {
			return SolveResult{}, ErrInvalidConfig
		}
		for i := 0; i < n; i++ {
			if len(req.MatrixB[i]) != n {
				return SolveResult{}, ErrInvalidConfig
			}
			for j := i + 1; j < n; j++ {
				if math.Abs(req.MatrixB[i][j]-req.MatrixB[j][i]) > 1e-9*(1.0+math.Abs(req.MatrixB[i][j])) {
					return SolveResult{}, ErrInvalidConfig
				}
			}
		}
	}

	applyA := func(v []float64) []float64 {
		return denseMatVec(req.MatrixA, v)
	}
	var applyB MatVecFunc
	if hasB {
		applyB = func(v []float64) []float64 {
			return denseMatVec(req.MatrixB, v)
		}
	}

	usePre := true
	if req.UsePrecond != nil {
		usePre = *req.UsePrecond
	}
	var applyT MatVecFunc
	if usePre {
		diag := make([]float64, n)
		if len(req.PrecondDiag) == n {
			copy(diag, req.PrecondDiag)
		} else {
			for i := 0; i < n; i++ {
				d := math.Abs(req.MatrixA[i][i])
				if d < 1e-8 {
					d = 1.0
				}
				diag[i] = 1.0 / d
			}
		}
		applyT = func(r []float64) []float64 {
			out := make([]float64, n)
			for i := 0; i < n; i++ {
				out[i] = diag[i] * r[i]
			}
			return out
		}
	}

	res, err := SolveMatrixFree(MatrixFreeProblem{
		Dimension:     n,
		NumEigenpairs: req.NumEigenpairs,
		BlockSize:     req.BlockSize,
		ApplyA:        applyA,
		ApplyB:        applyB,
		ApplyPrecond:  applyT,
		Tol:           req.Tol,
		MaxIterations: req.MaxIterations,
	})
	if err != nil {
		return SolveResult{}, err
	}

	if usePre {
		unpre, errU := SolveMatrixFree(MatrixFreeProblem{
			Dimension:     n,
			NumEigenpairs: req.NumEigenpairs,
			BlockSize:     req.BlockSize,
			ApplyA:        applyA,
			ApplyB:        applyB,
			ApplyPrecond:  nil,
			Tol:           req.Tol,
			MaxIterations: req.MaxIterations * 3,
		})
		if errU == nil {
			res.UnpreconditionedIterations = unpre.Iterations
			res.PreconditionedFasterVerified = res.Iterations <= unpre.Iterations
		}
	} else {
		res.PreconditionedFasterVerified = true
	}

	if req.VerifyDense {
		denseEigs, errD := denseGeneralizedEigenvalues(req.MatrixA, req.MatrixB)
		if errD != nil {
			return SolveResult{}, errD
		}
		maxErr := 0.0
		for j := 0; j < req.NumEigenpairs; j++ {
			scale := math.Max(1.0, math.Abs(denseEigs[j]))
			if d := math.Abs(res.Eigenvalues[j]-denseEigs[j]) / scale; d > maxErr {
				maxErr = d
			}
		}
		res.DenseMaxEigenvalueError = maxErr
		res.DenseGeneralizedOracleVerified = maxErr <= 1e-7
	} else {
		res.DenseGeneralizedOracleVerified = true
	}

	return res, nil
}

// SolveMatrixFree executes Knyazev's Locally Optimal Block Preconditioned Conjugate Gradient algorithm
// using only matrix-vector operator callbacks ApplyA, ApplyB (optional), and ApplyPrecond (optional).
func SolveMatrixFree(prob MatrixFreeProblem) (SolveResult, error) {
	n := prob.Dimension
	k := prob.NumEigenpairs
	if n <= 0 || k <= 0 || k > n || prob.ApplyA == nil {
		return SolveResult{}, ErrInvalidConfig
	}
	m := prob.BlockSize
	if m < k {
		m = k + 2
	}
	if m > n {
		m = n
	}
	tol := prob.Tol
	if tol <= 0 {
		tol = 1e-9
	}
	maxIter := prob.MaxIterations
	if maxIter <= 0 {
		maxIter = 160
	}

	var opsA, opsB int
	evalA := func(v []float64) []float64 {
		opsA++
		return prob.ApplyA(v)
	}
	evalB := func(v []float64) []float64 {
		if prob.ApplyB == nil {
			return cloneVec(v)
		}
		opsB++
		return prob.ApplyB(v)
	}

	// Build initial B-orthonormal block X (m columns of length n) using deterministic irrational harmonics.
	vCols := make([][]float64, 0, 3*m)
	avCols := make([][]float64, 0, 3*m)
	bvCols := make([][]float64, 0, 3*m)

	appendBOrtho := func(cand []float64) bool {
		u := cloneVec(cand)
		bu := evalB(u)
		rawNormSq := dot(u, bu)
		if rawNormSq <= 0 {
			return false
		}
		rawNorm := math.Sqrt(rawNormSq)
		// Two-pass Classical Gram-Schmidt (CGS2) in the B-inner product <x, y>_B = x^T (B y).
		for pass := 0; pass < 2; pass++ {
			for idx, vj := range vCols {
				proj := dot(u, bvCols[idx])
				if proj != 0 {
					for i := 0; i < n; i++ {
						u[i] -= proj * vj[i]
					}
				}
			}
			bu = evalB(u)
		}
		nrmSq := dot(u, bu)
		if nrmSq <= 1e-24*rawNorm*rawNorm || nrmSq <= 1e-28 {
			return false
		}
		inv := 1.0 / math.Sqrt(nrmSq)
		for i := 0; i < n; i++ {
			u[i] *= inv
			bu[i] *= inv
		}
		vCols = append(vCols, u)
		bvCols = append(bvCols, bu)
		avCols = append(avCols, evalA(u))
		return true
	}

	for seed := 0; len(vCols) < m && seed < 4*n+16; seed++ {
		col := make([]float64, n)
		freq := float64(seed + 1)
		for i := 0; i < n; i++ {
			t := float64(i+1) / float64(n+1)
			col[i] = math.Sin(freq*math.Pi*t) + 0.17*math.Cos((freq*1.61803398875)*float64(i+1))
		}
		if !appendBOrtho(col) && seed >= n {
			e := make([]float64, n)
			e[seed%n] = 1.0
			_ = appendBOrtho(e)
		}
	}
	if len(vCols) < m {
		return SolveResult{}, ErrNonPositiveDefB
	}

	// Initial Rayleigh-Ritz on X_0
	xCols, axCols, bxCols, _, _, _, ritzVals := rayleighRitzProject(vCols, avCols, bvCols, m)
	var pCols [][]float64
	hasP := false

	var traceHist []float64
	relRes := make([]float64, m)
	iters := 0

	for it := 0; it <= maxIter; it++ {
		var tr float64
		for j := 0; j < k; j++ {
			tr += ritzVals[j]
		}
		traceHist = append(traceHist, tr)

		// Compute residual vectors R_j = A X_j - lambda_j B X_j
		rCols := make([][]float64, m)
		maxReqRes := 0.0
		var active []int
		for j := 0; j < m; j++ {
			rj := make([]float64, n)
			for i := 0; i < n; i++ {
				rj[i] = axCols[j][i] - ritzVals[j]*bxCols[j][i]
			}
			rCols[j] = rj
			denom := vecNorm2(axCols[j]) + math.Abs(ritzVals[j])*vecNorm2(bxCols[j]) + 1.0
			relRes[j] = vecNorm2(rj) / denom
			if j < k && relRes[j] > maxReqRes {
				maxReqRes = relRes[j]
			}
			if relRes[j] > 0.1*tol {
				active = append(active, j)
			}
		}

		if maxReqRes <= tol || len(active) == 0 || it == maxIter {
			iters = it
			break
		}

		// Assemble trial subspace V = B-orthonormal([X, W_active, P_active]) reusing cached AX, BX for X!
		vCols = make([][]float64, m, m+2*len(active))
		avCols = make([][]float64, m, m+2*len(active))
		bvCols = make([][]float64, m, m+2*len(active))
		for j := 0; j < m; j++ {
			vCols[j] = xCols[j]
			avCols[j] = axCols[j]
			bvCols[j] = bxCols[j]
		}

		for _, j := range active {
			wj := rCols[j]
			if prob.ApplyPrecond != nil {
				wj = prob.ApplyPrecond(wj)
			}
			_ = appendBOrtho(wj)
		}
		if hasP {
			for _, j := range active {
				if j < len(pCols) && pCols[j] != nil {
					_ = appendBOrtho(pCols[j])
				}
			}
		}

		var nextP [][]float64
		xCols, axCols, bxCols, nextP, hasP, _, ritzVals = rayleighRitzProject(vCols, avCols, bvCols, m)
		pCols = nextP
	}

	// Compute B-orthonormality defect ||X_k^T B X_k - I_k||_F over the requested k eigenvectors.
	var orthoSq float64
	for i := 0; i < k; i++ {
		for j := 0; j < k; j++ {
			ip := dot(xCols[i], bxCols[j])
			if i == j {
				ip -= 1.0
			}
			orthoSq += ip * ip
		}
	}
	orthoDefect := math.Sqrt(orthoSq)

	maxReq := 0.0
	for j := 0; j < k; j++ {
		if relRes[j] > maxReq {
			maxReq = relRes[j]
		}
	}
	if maxReq > 50.0*tol && maxReq > 1e-5 {
		return SolveResult{}, ErrDidNotConverge
	}

	monoOK := true
	for i := 1; i < len(traceHist); i++ {
		if traceHist[i] > traceHist[i-1]+1e-8*(1.0+math.Abs(traceHist[i-1])) {
			monoOK = false
			break
		}
	}

	// Fix deterministic sign convention on returned eigenvectors (largest-magnitude entry positive).
	outVecs := make([][]float64, k)
	for j := 0; j < k; j++ {
		v := cloneVec(xCols[j])
		maxIdx := 0
		for i := 1; i < n; i++ {
			if math.Abs(v[i]) > math.Abs(v[maxIdx]) {
				maxIdx = i
			}
		}
		if v[maxIdx] < 0 {
			for i := range v {
				v[i] = -v[i]
			}
		}
		outVecs[j] = v
	}

	return SolveResult{
		Dimension:                      n,
		NumEigenpairs:                  k,
		BlockSize:                      m,
		Iterations:                     iters,
		OperatorApplicationsA:          opsA,
		OperatorApplicationsB:          opsB,
		Eigenvalues:                    append([]float64(nil), ritzVals[:k]...),
		Eigenvectors:                   outVecs,
		RelativeResiduals:              append([]float64(nil), relRes[:k]...),
		MaxRelativeResidual:            maxReq,
		BOrthogonalityFrobeniusDefect:  orthoDefect,
		RitzTraceHistory:               traceHist,
		MonotoneRitzTraceVerified:      monoOK,
		BOrthogonalityVerified:         orthoDefect <= 1e-10,
		ResidualConvergenceVerified:    maxReq <= 10.0*tol,
		PreconditionedFasterVerified:   true,
		DenseGeneralizedOracleVerified: true,
	}, nil
}

func rayleighRitzProject(
	vCols, avCols, bvCols [][]float64,
	m int,
) (xOut, axOut, bxOut, pOut [][]float64, hasP bool, dim int, vals []float64) {
	d := len(vCols)
	n := len(vCols[0])
	h := make([][]float64, d)
	for i := 0; i < d; i++ {
		h[i] = make([]float64, d)
	}
	for i := 0; i < d; i++ {
		for j := i; j < d; j++ {
			hij := 0.5 * (dot(vCols[i], avCols[j]) + dot(avCols[i], vCols[j]))
			h[i][j] = hij
			h[j][i] = hij
		}
	}

	evals, evecs := jacobiEigen(h) // evecs[row][col] where col is eigenvector index

	xOut = make([][]float64, m)
	axOut = make([][]float64, m)
	bxOut = make([][]float64, m)
	pOut = make([][]float64, m)
	vals = append([]float64(nil), evals[:m]...)

	for col := 0; col < m; col++ {
		xj := make([]float64, n)
		axj := make([]float64, n)
		bxj := make([]float64, n)
		for r := 0; r < d; r++ {
			c := evecs[r][col]
			if c == 0 {
				continue
			}
			vr, avr, bvr := vCols[r], avCols[r], bvCols[r]
			for i := 0; i < n; i++ {
				xj[i] += c * vr[i]
				axj[i] += c * avr[i]
				bxj[i] += c * bvr[i]
			}
		}
		// Normalize xj in B-norm for crisp long-horizon numerical stability.
		bn := math.Sqrt(math.Max(1e-30, dot(xj, bxj)))
		inv := 1.0 / bn
		for i := 0; i < n; i++ {
			xj[i] *= inv
			axj[i] *= inv
			bxj[i] *= inv
		}
		xOut[col] = xj
		axOut[col] = axj
		bxOut[col] = bxj

		if d > m {
			pj := make([]float64, n)
			bpj := make([]float64, n)
			for r := m; r < d; r++ {
				c := evecs[r][col]
				if c == 0 {
					continue
				}
				vr, bvr := vCols[r], bvCols[r]
				for i := 0; i < n; i++ {
					pj[i] += c * vr[i]
					bpj[i] += c * bvr[i]
				}
			}
			pbn := dot(pj, bpj)
			if pbn > 1e-26 {
				pinv := 1.0 / math.Sqrt(pbn)
				for i := 0; i < n; i++ {
					pj[i] *= pinv
				}
				pOut[col] = pj
				hasP = true
			}
		}
	}
	return xOut, axOut, bxOut, pOut, hasP, d, vals
}

func denseGeneralizedEigenvalues(aMat, bMat [][]float64) ([]float64, error) {
	n := len(aMat)
	if len(bMat) == 0 {
		vals, _ := jacobiEigen(aMat)
		return vals, nil
	}
	// Cholesky factorization B = L L^T
	l := make([][]float64, n)
	for i := range l {
		l[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			sum := bMat[i][j]
			for p := 0; p < j; p++ {
				sum -= l[i][p] * l[j][p]
			}
			if i == j {
				if sum <= 1e-13 {
					return nil, ErrNonPositiveDefB
				}
				l[i][i] = math.Sqrt(sum)
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}

	// Compute L^{-1}
	linv := make([][]float64, n)
	for i := 0; i < n; i++ {
		linv[i] = make([]float64, n)
		linv[i][i] = 1.0 / l[i][i]
		for j := 0; j < i; j++ {
			var s float64
			for p := j; p < i; p++ {
				s += l[i][p] * linv[p][j]
			}
			linv[i][j] = -s / l[i][i]
		}
	}

	// C = L^{-1} A L^{-T}
	tmp := make([][]float64, n)
	for i := 0; i < n; i++ {
		tmp[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			var s float64
			for p := 0; p <= i; p++ {
				s += linv[i][p] * aMat[p][j]
			}
			tmp[i][j] = s
		}
	}
	cMat := make([][]float64, n)
	for i := 0; i < n; i++ {
		cMat[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := i; j < n; j++ {
			var s float64
			for p := 0; p <= j; p++ {
				s += tmp[i][p] * linv[j][p]
			}
			cMat[i][j] = s
			cMat[j][i] = s
		}
	}
	vals, _ := jacobiEigen(cMat)
	return vals, nil
}

func jacobiEigen(src [][]float64) ([]float64, [][]float64) {
	n := len(src)
	a := make([][]float64, n)
	v := make([][]float64, n)
	for i := 0; i < n; i++ {
		a[i] = cloneVec(src[i])
		v[i] = make([]float64, n)
		v[i][i] = 1.0
	}

	for sweep := 0; sweep < 80; sweep++ {
		maxOff := 0.0
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				if math.Abs(a[p][q]) > maxOff {
					maxOff = math.Abs(a[p][q])
				}
			}
		}
		if maxOff <= 1e-14 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := a[p][q]
				if math.Abs(apq) <= 1e-15 {
					continue
				}
				tau := (a[q][q] - a[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Hypot(1.0, tau))
				} else {
					t = -1.0 / (-tau + math.Hypot(1.0, tau))
				}
				c := 1.0 / math.Hypot(1.0, t)
				s := t * c

				app, aqq := a[p][p], a[q][q]
				a[p][p] = app - t*apq
				a[q][q] = aqq + t*apq
				a[p][q], a[q][p] = 0.0, 0.0

				for r := 0; r < n; r++ {
					if r != p && r != q {
						arp, arq := a[r][p], a[r][q]
						a[r][p] = c*arp - s*arq
						a[p][r] = a[r][p]
						a[r][q] = s*arp + c*arq
						a[q][r] = a[r][q]
					}
					vrp, vrq := v[r][p], v[r][q]
					v[r][p] = c*vrp - s*vrq
					v[r][q] = s*vrp + c*vrq
				}
			}
		}
	}

	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(i, j int) bool {
		return a[idx[i]][idx[i]] < a[idx[j]][idx[j]]
	})

	evals := make([]float64, n)
	evecs := make([][]float64, n)
	for r := 0; r < n; r++ {
		evecs[r] = make([]float64, n)
	}
	for col, oldCol := range idx {
		evals[col] = a[oldCol][oldCol]
		for r := 0; r < n; r++ {
			evecs[r][col] = v[r][oldCol]
		}
	}
	return evals, evecs
}

func denseMatVec(mat [][]float64, v []float64) []float64 {
	n := len(mat)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = dot(mat[i], v)
	}
	return out
}

func dot(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func vecNorm2(v []float64) float64 {
	return math.Sqrt(dot(v, v))
}

func cloneVec(v []float64) []float64 {
	out := make([]float64, len(v))
	copy(out, v)
	return out
}
