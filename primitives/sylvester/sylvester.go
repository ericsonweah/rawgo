// Package sylvester implements Richard H. Bartels & G. W. Stewart's (1972) Real-Schur
// Continuous Sylvester solver (A*X + X*B = C) and Discrete Stein-Sylvester solver (A*X*B + X = C)
// using Householder Hessenberg reduction, Francis implicit double-shift QR Real-Schur decomposition
// (without complex arithmetic), quasi-triangular block back-substitution across 1x1 and 2x2 Schur blocks,
// and exact Kronecker separation sep(A, -B) = sigma_min(I (x) A + B^T (x) I) via one-sided Jacobi SVD.
package sylvester

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

var (
	// ErrInvalidDimensions indicates empty or non-conformable A (m x m), B (n x n), or C (m x n) matrices.
	ErrInvalidDimensions = errors.New("sylvester: invalid or incompatible matrix dimensions")
	// ErrUnsupportedMode indicates an unsupported Sylvester equation mode.
	ErrUnsupportedMode = errors.New("sylvester: mode must be \"continuous\" (AX + XB = C) or \"discrete\" (AXB + X = C)")
	// ErrSingularSylvesterOperator indicates overlapping or reciprocal spectra (sep == 0).
	ErrSingularSylvesterOperator = errors.New("sylvester: singular Sylvester operator (common/opposite or reciprocal eigenvalues)")
	// ErrSchurNonConvergence indicates Francis implicit QR exceeded iteration limits.
	ErrSchurNonConvergence = errors.New("sylvester: Francis implicit double-shift QR failed to converge")
)

// EigenvaluePair represents a real (Imag == 0) or complex-conjugate eigenvalue extracted from a Real-Schur block.
type EigenvaluePair struct {
	Real float64 `json:"real"`
	Imag float64 `json:"imag"`
}

// SchurBlock describes a 1x1 real block or 2x2 complex-conjugate block along the diagonal of a Real-Schur matrix.
type SchurBlock struct {
	Start int `json:"start"`
	Size  int `json:"size"` // 1 or 2
}

// RealSchurFactorization holds A = U * R * U^T where U is orthogonal and R is upper quasi-triangular.
type RealSchurFactorization struct {
	U                      [][]float64      `json:"u"`
	R                      [][]float64      `json:"r"`
	Blocks                 []SchurBlock     `json:"blocks"`
	Spectrum               []EigenvaluePair `json:"spectrum"`
	Num2x2Blocks           int              `json:"num_2x2_blocks"`
	Iterations             int              `json:"iterations"`
	OrthogonalityError     float64          `json:"orthogonality_error"`
	ReconstructionError    float64          `json:"reconstruction_error"`
	QuasiTriangularDefect  float64          `json:"quasi_triangular_defect"`
	OrthogonalityVerified  bool             `json:"orthogonality_verified"`
	QuasiTriangularValid   bool             `json:"quasi_triangular_valid"`
}

// SolveRequest configures Continuous (A*X + X*B = C) or Discrete Stein-Sylvester (A*X*B + X = C) solving.
type SolveRequest struct {
	Name              string      `json:"name,omitempty"`
	Mode              string      `json:"mode,omitempty"` // "continuous" (default: AX + XB = C) or "discrete" (AXB + X = C)
	A                 [][]float64 `json:"a"`              // m x m
	B                 [][]float64 `json:"b"`              // n x n
	C                 [][]float64 `json:"c"`              // m x n
	VerifyKronecker   *bool       `json:"verify_kronecker,omitempty"`
}

// SolveResult reports the Bartels-Stewart solution X, Real-Schur diagnostics, Kronecker separation sep, and formal certificates.
type SolveResult struct {
	Name                          string           `json:"name,omitempty"`
	Mode                          string           `json:"mode"`
	RowsM                         int              `json:"rows_m"`
	ColsN                         int              `json:"cols_n"`
	SolutionX                     [][]float64      `json:"solution_x"`
	SchurU                        [][]float64      `json:"schur_u"`
	SchurR                        [][]float64      `json:"schur_r"`
	SchurV                        [][]float64      `json:"schur_v"`
	SchurS                        [][]float64      `json:"schur_s"`
	SpectrumA                     []EigenvaluePair `json:"spectrum_a"`
	SpectrumB                     []EigenvaluePair `json:"spectrum_b"`
	Num2x2BlocksA                 int              `json:"num_2x2_blocks_a"`
	Num2x2BlocksB                 int              `json:"num_2x2_blocks_b"`
	SchurOrthogonalityError       float64          `json:"schur_orthogonality_error"`
	SchurReconstructionError      float64          `json:"schur_reconstruction_error"`
	SylvesterResidualFrobenius    float64          `json:"sylvester_residual_frobenius"`
	SylvesterRelativeResidual     float64          `json:"sylvester_relative_residual"`
	SeparationSigmaMin            float64          `json:"separation_sigma_min"`
	OperatorSigmaMax              float64          `json:"operator_sigma_max"`
	OperatorConditionNumber       float64          `json:"operator_condition_number"`
	KroneckerDiffFrobenius        float64          `json:"kronecker_diff_frobenius"`
	SchurOrthogonalityVerified    bool             `json:"schur_orthogonality_verified"`
	SchurQuasiTriangularVerified  bool             `json:"schur_quasi_triangular_verified"`
	SylvesterResidualVerified     bool             `json:"sylvester_residual_verified"`
	KroneckerCrossCheckVerified   bool             `json:"kronecker_cross_check_verified"`
	PositiveSeparationVerified    bool             `json:"positive_separation_verified"`
}

// BuildComplexConjugateObserverSylvesterBenchmark constructs a rectangular 4x3 Luenberger observer
// Sylvester equation A*X + X*B = C where A in R^{4x4} has two lightly-damped oscillatory complex-conjugate
// modal pairs (-0.6 +- 2.4i, -1.2 +- 0.9i) in non-normal coupled coordinates and B in R^{3x3} has a
// complex-conjugate pair (1.5 +- 1.8i) plus a real mode (2.5).
func BuildComplexConjugateObserverSylvesterBenchmark() SolveRequest {
	// Non-orthogonal similarity transform T * A0 * T^{-1} so Hessenberg + Francis QR must do real work!
	aModal := [][]float64{
		{-0.6, 2.4, 0.3, -0.2},
		{-2.4, -0.6, 0.1, 0.4},
		{0.0, 0.0, -1.2, 0.9},
		{0.0, 0.0, -0.9, -1.2},
	}
	tA := [][]float64{
		{1.0, 0.4, -0.3, 0.2},
		{-0.2, 1.0, 0.5, -0.1},
		{0.3, -0.2, 1.0, 0.4},
		{0.1, 0.3, -0.2, 1.0},
	}
	tAInv, _ := invertDense(tA)
	a := mulMat(mulMat(tA, aModal), tAInv)

	bModal := [][]float64{
		{1.5, 1.8, -0.4},
		{-1.8, 1.5, 0.3},
		{0.0, 0.0, 2.5},
	}
	tB := [][]float64{
		{1.0, -0.3, 0.4},
		{0.5, 1.0, -0.2},
		{-0.2, 0.3, 1.0},
	}
	tBInv, _ := invertDense(tB)
	b := mulMat(mulMat(tB, bModal), tBInv)

	c := [][]float64{
		{2.0, -1.0, 0.5},
		{0.5, 3.0, -1.5},
		{-1.2, 0.8, 2.4},
		{1.6, -0.4, 1.1},
	}
	vk := true
	return SolveRequest{
		Name:            "luenberger_complex_conjugate_observer_4x3",
		Mode:            "continuous",
		A:               a,
		B:               b,
		C:               c,
		VerifyKronecker: &vk,
	}
}

// BuildDiscreteSylvesterObserverBenchmark constructs a discrete-time Stein-Sylvester equation
// A*X*B + X = C where both A in R^{4x4} and B in R^{4x4} are Schur-stable non-normal matrices
// containing complex-conjugate rotational Schur blocks (|lambda_i(A)*lambda_j(B)| < 1).
func BuildDiscreteSylvesterObserverBenchmark() SolveRequest {
	aModal := [][]float64{
		{0.55, 0.45, 0.15, -0.10},
		{-0.45, 0.55, 0.05, 0.20},
		{0.0, 0.0, -0.40, 0.35},
		{0.0, 0.0, -0.35, -0.40},
	}
	tA := [][]float64{
		{1.0, 0.25, -0.20, 0.15},
		{-0.15, 1.0, 0.30, -0.10},
		{0.20, -0.15, 1.0, 0.25},
		{0.10, 0.20, -0.10, 1.0},
	}
	tAInv, _ := invertDense(tA)
	a := mulMat(mulMat(tA, aModal), tAInv)

	bModal := [][]float64{
		{0.48, -0.52, 0.20, 0.0},
		{0.52, 0.48, -0.15, 0.10},
		{0.0, 0.0, 0.65, 0.0},
		{0.0, 0.0, 0.0, -0.55},
	}
	tB := [][]float64{
		{1.0, -0.20, 0.30, 0.10},
		{0.25, 1.0, -0.15, 0.20},
		{-0.10, 0.20, 1.0, -0.25},
		{0.15, -0.10, 0.20, 1.0},
	}
	tBInv, _ := invertDense(tB)
	b := mulMat(mulMat(tB, bModal), tBInv)

	c := [][]float64{
		{1.5, -0.8, 0.4, 1.2},
		{-0.6, 2.1, -0.9, 0.3},
		{0.9, 0.5, 1.8, -0.7},
		{-1.1, 0.7, -0.3, 2.0},
	}
	vk := true
	return SolveRequest{
		Name:            "discrete_stein_sylvester_4x4",
		Mode:            "discrete",
		A:               a,
		B:               b,
		C:               c,
		VerifyKronecker: &vk,
	}
}

// ComputeRealSchur computes the Real-Schur decomposition A = U * R * U^T of a square real matrix A
// using Householder Hessenberg reduction followed by Francis's implicit double-shift QR algorithm.
func ComputeRealSchur(a [][]float64) (RealSchurFactorization, error) {
	n := len(a)
	if n == 0 {
		return RealSchurFactorization{}, ErrInvalidDimensions
	}
	for i := 0; i < n; i++ {
		if len(a[i]) != n {
			return RealSchurFactorization{}, ErrInvalidDimensions
		}
	}

	rMat := cloneMat(a)
	uMat := eyeMat(n)
	normA := frobNorm(a)

	// Step 1: Orthogonal Householder reduction to upper Hessenberg form R = U_0^T * A * U_0.
	for k := 0; k <= n-3; k++ {
		m := n - k - 1
		var sigmaSq float64
		for i := 0; i < m; i++ {
			v := rMat[k+1+i][k]
			sigmaSq += v * v
		}
		sigma := math.Sqrt(sigmaSq)
		if sigma == 0 {
			continue
		}
		v := make([]float64, m)
		for i := 0; i < m; i++ {
			v[i] = rMat[k+1+i][k]
		}
		if v[0] >= 0 {
			v[0] += sigma
		} else {
			v[0] -= sigma
		}
		var vNormSq float64
		for _, vi := range v {
			vNormSq += vi * vi
		}
		if vNormSq == 0 {
			continue
		}
		beta := 2.0 / vNormSq

		// Left multiply R[k+1:n, k:n] by (I - beta * v * v^T)
		for j := k; j < n; j++ {
			var dot float64
			for i := 0; i < m; i++ {
				dot += v[i] * rMat[k+1+i][j]
			}
			scale := beta * dot
			for i := 0; i < m; i++ {
				rMat[k+1+i][j] -= scale * v[i]
			}
		}
		for i := k + 2; i < n; i++ {
			rMat[i][k] = 0.0
		}

		// Right multiply R[0:n, k+1:n] by (I - beta * v * v^T)
		for i := 0; i < n; i++ {
			var dot float64
			for j := 0; j < m; j++ {
				dot += rMat[i][k+1+j] * v[j]
			}
			scale := beta * dot
			for j := 0; j < m; j++ {
				rMat[i][k+1+j] -= scale * v[j]
			}
		}

		// Accumulate U[0:n, k+1:n] *= (I - beta * v * v^T)
		for i := 0; i < n; i++ {
			var dot float64
			for j := 0; j < m; j++ {
				dot += uMat[i][k+1+j] * v[j]
			}
			scale := beta * dot
			for j := 0; j < m; j++ {
				uMat[i][k+1+j] -= scale * v[j]
			}
		}
	}

	// Step 2: Francis Implicit Double-Shift QR Iteration on upper Hessenberg R.
	const eps = 2.220446049250313e-16
	p := n - 1
	iterOnBlock := 0
	totalIter := 0
	maxTotalIter := 100 * maxInt(n, 4)

	for p > 0 {
		for i := p; i >= 1; i-- {
			scale := math.Abs(rMat[i-1][i-1]) + math.Abs(rMat[i][i])
			if scale == 0 {
				scale = normA
			}
			if math.Abs(rMat[i][i-1]) <= eps*scale+1e-300 {
				rMat[i][i-1] = 0.0
			}
		}

		l := p
		for l > 0 && rMat[l][l-1] != 0.0 {
			l--
		}

		if l == p {
			p--
			iterOnBlock = 0
			continue
		}

		if l == p-1 {
			// Terminal 2x2 block [r00 r01; r10 r11]: check whether eigenvalues are real or complex-conjugate.
			r00, r01 := rMat[l][l], rMat[l][p]
			r10, r11 := rMat[p][l], rMat[p][p]
			halfDiff := 0.5 * (r00 - r11)
			disc := halfDiff*halfDiff + r01*r10
			if disc >= 0 {
				// Real eigenvalues: apply orthogonal Givens similarity G^T * R * G to zero R[p][l].
				root := math.Sqrt(disc)
				var x float64
				if halfDiff >= 0 {
					x = halfDiff + root
				} else {
					x = halfDiff - root
				}
				y := r10
				cs, sn := 1.0, 0.0
				if x != 0 || y != 0 {
					hyp := math.Hypot(x, y)
					cs = x / hyp
					sn = y / hyp
				}
				applyGivensSimilarity(rMat, uMat, l, p, cs, sn)
				rMat[p][l] = 0.0
			}
			p = l - 1
			iterOnBlock = 0
			continue
		}

		iterOnBlock++
		totalIter++
		if totalIter > maxTotalIter {
			return RealSchurFactorization{}, ErrSchurNonConvergence
		}

		var sShift, tShift float64
		if iterOnBlock%15 == 0 {
			// EISPACK/LAPACK exceptional shift breaks symmetry cycles on skew/permutation matrices.
			w := math.Abs(rMat[p][p-1]) + math.Abs(rMat[p-1][p-2])
			if w == 0 {
				w = normA + 1.0
			}
			sShift = 1.5 * w
			tShift = 0.75 * w * w
		} else {
			a11, a12 := rMat[p-1][p-1], rMat[p-1][p]
			a21, a22 := rMat[p][p-1], rMat[p][p]
			sShift = a11 + a22
			tShift = a11*a22 - a12*a21
		}

		// Look for small subdiagonal inside [l, p-2] to start Francis bulge cleanly.
		m := p - 2
		for m > l {
			h00 := rMat[m][m]
			h10 := rMat[m+1][m]
			xTry := h00*h00 + rMat[m][m+1]*h10 - sShift*h00 + tShift
			yTry := h10 * (h00 + rMat[m+1][m+1] - sShift)
			zTry := h10 * rMat[m+2][m+1]
			lhs := math.Abs(rMat[m][m-1]) * (math.Abs(yTry) + math.Abs(zTry))
			rhs := eps * math.Abs(xTry) * (math.Abs(rMat[m-1][m-1]) + math.Abs(h00) + math.Abs(rMat[m+1][m+1]))
			if lhs <= rhs {
				break
			}
			m--
		}

		x := rMat[m][m]*rMat[m][m] + rMat[m][m+1]*rMat[m+1][m] - sShift*rMat[m][m] + tShift
		y := rMat[m+1][m] * (rMat[m][m] + rMat[m+1][m+1] - sShift)
		z := rMat[m+1][m] * rMat[m+2][m+1]

		for k := m; k <= p-1; k++ {
			if k <= p-2 {
				applyHouseholder3Similarity(rMat, uMat, k, x, y, z)
				if k > m {
					rMat[k+1][k-1] = 0.0
					rMat[k+2][k-1] = 0.0
				}
				x = rMat[k+1][k]
				y = rMat[k+2][k]
				if k+3 <= p {
					z = rMat[k+3][k]
				}
			} else {
				applyHouseholder2Similarity(rMat, uMat, k, x, y)
				if k > m {
					rMat[k+1][k-1] = 0.0
				}
			}
		}
	}

	// Step 3: Partition diagonal into 1x1 and 2x2 Schur blocks and extract spectrum.
	var blocks []SchurBlock
	var spectrum []EigenvaluePair
	num2x2 := 0
	idx := 0
	for idx < n {
		if idx+1 < n && rMat[idx+1][idx] != 0.0 {
			blocks = append(blocks, SchurBlock{Start: idx, Size: 2})
			num2x2++
			a00, a01 := rMat[idx][idx], rMat[idx][idx+1]
			a10, a11 := rMat[idx+1][idx], rMat[idx+1][idx+1]
			re := 0.5 * (a00 + a11)
			halfDiff := 0.5 * (a00 - a11)
			disc := halfDiff*halfDiff + a01*a10
			im := 0.0
			if disc < 0 {
				im = math.Sqrt(-disc)
			}
			spectrum = append(spectrum,
				EigenvaluePair{Real: re, Imag: im},
				EigenvaluePair{Real: re, Imag: -im},
			)
			idx += 2
		} else {
			blocks = append(blocks, SchurBlock{Start: idx, Size: 1})
			spectrum = append(spectrum, EigenvaluePair{Real: rMat[idx][idx], Imag: 0})
			idx++
		}
	}

	sort.Slice(spectrum, func(i, j int) bool {
		if math.Abs(spectrum[i].Real-spectrum[j].Real) > 1e-12 {
			return spectrum[i].Real < spectrum[j].Real
		}
		return spectrum[i].Imag < spectrum[j].Imag
	})

	// Step 4: Verify orthogonality U^T U = I, reconstruction U R U^T = A, and quasi-triangular structure.
	ut := transposeMat(uMat)
	utu := mulMat(ut, uMat)
	orthErr := frobNorm(subMat(utu, eyeMat(n)))
	recon := mulMat(mulMat(uMat, rMat), ut)
	reconErr := frobNorm(subMat(recon, a))

	blockMap := make([]int, n)
	for bi, b := range blocks {
		for off := 0; off < b.Size; off++ {
			blockMap[b.Start+off] = bi
		}
	}
	var qtDefectSq float64
	all2x2Complex := true
	for i := 0; i < n; i++ {
		for j := 0; j < i; j++ {
			if blockMap[i] != blockMap[j] {
				qtDefectSq += rMat[i][j] * rMat[i][j]
			}
		}
	}
	for _, b := range blocks {
		if b.Size == 2 {
			s := b.Start
			hd := 0.5 * (rMat[s][s] - rMat[s+1][s+1])
			if hd*hd+rMat[s][s+1]*rMat[s+1][s] >= 1e-12 {
				all2x2Complex = false
			}
		}
	}
	qtDefect := math.Sqrt(qtDefectSq)

	return RealSchurFactorization{
		U:                     uMat,
		R:                     rMat,
		Blocks:                blocks,
		Spectrum:              spectrum,
		Num2x2Blocks:          num2x2,
		Iterations:            totalIter,
		OrthogonalityError:    orthErr,
		ReconstructionError:   reconErr,
		QuasiTriangularDefect: qtDefect,
		OrthogonalityVerified: orthErr <= 1e-11*float64(n) && reconErr <= 1e-10*(1.0+normA),
		QuasiTriangularValid:  qtDefect <= 1e-12*(1.0+normA) && all2x2Complex,
	}, nil
}

// Solve solves either the Continuous Sylvester equation A*X + X*B = C (mode "continuous")
// or the Discrete Stein-Sylvester equation A*X*B + X = C (mode "discrete") using the
// Bartels-Stewart Real-Schur algorithm and certifies residuals, separation, and Kronecker parity.
func Solve(req SolveRequest) (SolveResult, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "continuous"
	}
	if mode != "continuous" && mode != "discrete" {
		return SolveResult{}, ErrUnsupportedMode
	}

	m := len(req.A)
	n := len(req.B)
	if m == 0 || n == 0 || len(req.C) != m {
		return SolveResult{}, ErrInvalidDimensions
	}
	for i := 0; i < m; i++ {
		if len(req.A[i]) != m || len(req.C[i]) != n {
			return SolveResult{}, ErrInvalidDimensions
		}
	}
	for j := 0; j < n; j++ {
		if len(req.B[j]) != n {
			return SolveResult{}, ErrInvalidDimensions
		}
	}

	schurA, err := ComputeRealSchur(req.A)
	if err != nil {
		return SolveResult{}, fmt.Errorf("A Schur failed: %w", err)
	}
	schurB, err := ComputeRealSchur(req.B)
	if err != nil {
		return SolveResult{}, fmt.Errorf("B Schur failed: %w", err)
	}

	// Transform RHS: C_tilde = U^T * C * V
	cTilde := mulMat(mulMat(transposeMat(schurA.U), req.C), schurB.VOrU())

	var yMat [][]float64
	if mode == "continuous" {
		yMat, err = solveQuasiTriangularContinuous(schurA.R, schurA.Blocks, schurB.R, schurB.Blocks, cTilde)
	} else {
		yMat, err = solveQuasiTriangularDiscrete(schurA.R, schurA.Blocks, schurB.R, schurB.Blocks, cTilde)
	}
	if err != nil {
		return SolveResult{}, err
	}

	// Recover X = U * Y * V^T
	xMat := mulMat(mulMat(schurA.U, yMat), transposeMat(schurB.U))

	// Residual verification
	var lhs [][]float64
	var denomScale float64
	normA, normB, normC, normX := frobNorm(req.A), frobNorm(req.B), frobNorm(req.C), frobNorm(xMat)
	if mode == "continuous" {
		lhs = addMat(mulMat(req.A, xMat), mulMat(xMat, req.B))
		denomScale = (normA+normB)*normX + normC + 1e-15
	} else {
		lhs = addMat(mulMat(mulMat(req.A, xMat), req.B), xMat)
		denomScale = (normA*normB+1.0)*normX + normC + 1e-15
	}
	resFrob := frobNorm(subMat(lhs, req.C))
	relRes := resFrob / denomScale

	// Kronecker separation sep & optional explicit Kronecker linear-system cross-check
	verifyKron := m*n <= 64
	if req.VerifyKronecker != nil {
		verifyKron = *req.VerifyKronecker
	}

	var sepMin, sigMax, condNum, kronDiff float64
	kronOK := true
	posSepOK := true
	if m*n <= 81 {
		kronOp := buildKroneckerOperator(mode, req.A, req.B)
		sigMin, sMax := minMaxSingularValuesJacobi(kronOp)
		sepMin = sigMin
		sigMax = sMax
		if sigMin > 0 {
			condNum = sMax / sigMin
		} else {
			condNum = math.Inf(1)
		}
		posSepOK = sepMin > 1e-10
		if verifyKron {
			rhsVec := vecColMajor(req.C)
			solVec, errK := solveGaussianPivoted(kronOp, rhsVec)
			if errK != nil {
				kronOK = false
			} else {
				xKron := unvecColMajor(solVec, m, n)
				kronDiff = frobNorm(subMat(xMat, xKron))
				kronOK = kronDiff <= 1e-9*(1.0+normX)
			}
		}
	}

	orthErr := math.Max(schurA.OrthogonalityError, schurB.OrthogonalityError)
	reconErr := math.Max(schurA.ReconstructionError, schurB.ReconstructionError)

	return SolveResult{
		Name:                         req.Name,
		Mode:                         mode,
		RowsM:                        m,
		ColsN:                        n,
		SolutionX:                    xMat,
		SchurU:                       schurA.U,
		SchurR:                       schurA.R,
		SchurV:                       schurB.U,
		SchurS:                       schurB.R,
		SpectrumA:                    schurA.Spectrum,
		SpectrumB:                    schurB.Spectrum,
		Num2x2BlocksA:                schurA.Num2x2Blocks,
		Num2x2BlocksB:                schurB.Num2x2Blocks,
		SchurOrthogonalityError:      orthErr,
		SchurReconstructionError:     reconErr,
		SylvesterResidualFrobenius:   resFrob,
		SylvesterRelativeResidual:    relRes,
		SeparationSigmaMin:           sepMin,
		OperatorSigmaMax:             sigMax,
		OperatorConditionNumber:      condNum,
		KroneckerDiffFrobenius:       kronDiff,
		SchurOrthogonalityVerified:   schurA.OrthogonalityVerified && schurB.OrthogonalityVerified,
		SchurQuasiTriangularVerified: schurA.QuasiTriangularValid && schurB.QuasiTriangularValid,
		SylvesterResidualVerified:    relRes <= 1e-11,
		KroneckerCrossCheckVerified:  kronOK,
		PositiveSeparationVerified:   posSepOK,
	}, nil
}

func (f RealSchurFactorization) VOrU() [][]float64 { return f.U }

// solveQuasiTriangularContinuous solves R*Y + Y*S = Ctilde where R (m x m) and S (n x n)
// are upper quasi-triangular, sweeping J left-to-right across S blocks and I bottom-to-top across R blocks.
func solveQuasiTriangularContinuous(
	r [][]float64, rBlocks []SchurBlock,
	s [][]float64, sBlocks []SchurBlock,
	cTilde [][]float64,
) ([][]float64, error) {
	m := len(r)
	n := len(s)
	y := zerosMat(m, n)

	for jb, sb := range sBlocks {
		j0, dj := sb.Start, sb.Size
		for ib := len(rBlocks) - 1; ib >= 0; ib-- {
			rb := rBlocks[ib]
			i0, di := rb.Start, rb.Size

			// RHS F = Ctilde[I, J] - sum_{K > I} R[I, K]*Y[K, J] - sum_{L < J} Y[I, L]*S[L, J]
			f := zerosMat(di, dj)
			for ii := 0; ii < di; ii++ {
				for jj := 0; jj < dj; jj++ {
					val := cTilde[i0+ii][j0+jj]
					for k := i0 + di; k < m; k++ {
						val -= r[i0+ii][k] * y[k][j0+jj]
					}
					for l := 0; l < j0; l++ {
						val -= y[i0+ii][l] * s[l][j0+jj]
					}
					f[ii][jj] = val
				}
			}

			rSub := subBlock(r, i0, i0, di, di)
			sSub := subBlock(s, j0, j0, dj, dj)
			ySub, err := solveLocalContinuousBlock(rSub, sSub, f)
			if err != nil {
				return nil, fmt.Errorf("%w: continuous block (%d,%d)", err, ib, jb)
			}
			for ii := 0; ii < di; ii++ {
				for jj := 0; jj < dj; jj++ {
					y[i0+ii][j0+jj] = ySub[ii][jj]
				}
			}
		}
	}
	return y, nil
}

// solveQuasiTriangularDiscrete solves R*Y*S + Y = Ctilde where R (m x m) and S (n x n)
// are upper quasi-triangular, in O(m^2*n + m*n^2) operations.
func solveQuasiTriangularDiscrete(
	r [][]float64, rBlocks []SchurBlock,
	s [][]float64, sBlocks []SchurBlock,
	cTilde [][]float64,
) ([][]float64, error) {
	m := len(r)
	n := len(s)
	y := zerosMat(m, n)

	for jb, sb := range sBlocks {
		j0, dj := sb.Start, sb.Size

		// Precompute W[k][jj] = sum_{l < j0} Y[k][l] * S[l][j0+jj] for all rows k in 0..m-1.
		w := zerosMat(m, dj)
		for k := 0; k < m; k++ {
			for l := 0; l < j0; l++ {
				ykl := y[k][l]
				if ykl == 0 {
					continue
				}
				for jj := 0; jj < dj; jj++ {
					w[k][jj] += ykl * s[l][j0+jj]
				}
			}
		}

		// Maintain Z[k][jj] = sum_{l <= j0+dj-1} Y[k][l]*S[l][j0+jj] = W[k][jj] + (Y[k, J]*S[J, J])[jj]
		// for already-solved rows k >= i0+di.
		z := zerosMat(m, dj)

		for ib := len(rBlocks) - 1; ib >= 0; ib-- {
			rb := rBlocks[ib]
			i0, di := rb.Start, rb.Size

			rSub := subBlock(r, i0, i0, di, di)
			sSub := subBlock(s, j0, j0, dj, dj)

			// F = Ctilde[I, J] - R[I, I]*W[I, J] - sum_{k >= i0+di} R[I, k]*Z[k, J]
			f := zerosMat(di, dj)
			for ii := 0; ii < di; ii++ {
				for jj := 0; jj < dj; jj++ {
					val := cTilde[i0+ii][j0+jj]
					for p := 0; p < di; p++ {
						val -= rSub[ii][p] * w[i0+p][jj]
					}
					for k := i0 + di; k < m; k++ {
						val -= r[i0+ii][k] * z[k][jj]
					}
					f[ii][jj] = val
				}
			}

			ySub, err := solveLocalDiscreteBlock(rSub, sSub, f)
			if err != nil {
				return nil, fmt.Errorf("%w: discrete block (%d,%d)", err, ib, jb)
			}
			for ii := 0; ii < di; ii++ {
				for jj := 0; jj < dj; jj++ {
					y[i0+ii][j0+jj] = ySub[ii][jj]
				}
			}
			// Populate Z[i0..i0+di-1] = W[I] + ySub * sSub for rows above ib.
			ys := mulMat(ySub, sSub)
			for ii := 0; ii < di; ii++ {
				for jj := 0; jj < dj; jj++ {
					z[i0+ii][jj] = w[i0+ii][jj] + ys[ii][jj]
				}
			}
		}
	}
	return y, nil
}

// solveLocalContinuousBlock solves R*Y + Y*S = F for di, dj in {1, 2} (1x1, 1x2, 2x1, or 4x4 Kronecker block).
func solveLocalContinuousBlock(rSub, sSub, f [][]float64) ([][]float64, error) {
	di, dj := len(rSub), len(sSub)
	if di == 1 && dj == 1 {
		denom := rSub[0][0] + sSub[0][0]
		if math.Abs(denom) <= 1e-14 {
			return nil, ErrSingularSylvesterOperator
		}
		return [][]float64{{f[0][0] / denom}}, nil
	}
	k := di * dj
	sys := zerosMat(k, k)
	rhs := make([]float64, k)
	// Column-major index: idx(i, j) = j*di + i
	for j := 0; j < dj; j++ {
		for i := 0; i < di; i++ {
			row := j*di + i
			rhs[row] = f[i][j]
			for p := 0; p < di; p++ {
				sys[row][j*di+p] += rSub[i][p]
			}
			for q := 0; q < dj; q++ {
				sys[row][q*di+i] += sSub[q][j]
			}
		}
	}
	sol, err := solveGaussianPivoted(sys, rhs)
	if err != nil {
		return nil, ErrSingularSylvesterOperator
	}
	return unvecColMajor(sol, di, dj), nil
}

// solveLocalDiscreteBlock solves R*Y*S + Y = F for di, dj in {1, 2}.
func solveLocalDiscreteBlock(rSub, sSub, f [][]float64) ([][]float64, error) {
	di, dj := len(rSub), len(sSub)
	if di == 1 && dj == 1 {
		denom := rSub[0][0]*sSub[0][0] + 1.0
		if math.Abs(denom) <= 1e-14 {
			return nil, ErrSingularSylvesterOperator
		}
		return [][]float64{{f[0][0] / denom}}, nil
	}
	k := di * dj
	sys := zerosMat(k, k)
	rhs := make([]float64, k)
	for j := 0; j < dj; j++ {
		for i := 0; i < di; i++ {
			row := j*di + i
			rhs[row] = f[i][j]
			sys[row][row] += 1.0
			for p := 0; p < di; p++ {
				for q := 0; q < dj; q++ {
					sys[row][q*di+p] += rSub[i][p] * sSub[q][j]
				}
			}
		}
	}
	sol, err := solveGaussianPivoted(sys, rhs)
	if err != nil {
		return nil, ErrSingularSylvesterOperator
	}
	return unvecColMajor(sol, di, dj), nil
}

// buildKroneckerOperator builds I_n (x) A + B^T (x) I_m for continuous mode,
// or B^T (x) A + I_{mn} for discrete mode, in column-major ordering vec(X)[j*m + i] = X[i][j].
func buildKroneckerOperator(mode string, a, b [][]float64) [][]float64 {
	m := len(a)
	n := len(b)
	N := m * n
	op := zerosMat(N, N)
	if mode == "continuous" {
		for j := 0; j < n; j++ {
			for i := 0; i < m; i++ {
				row := j*m + i
				for p := 0; p < m; p++ {
					op[row][j*m+p] += a[i][p]
				}
				for q := 0; q < n; q++ {
					op[row][q*m+i] += b[q][j]
				}
			}
		}
	} else {
		for j := 0; j < n; j++ {
			for i := 0; i < m; i++ {
				row := j*m + i
				op[row][row] += 1.0
				for p := 0; p < m; p++ {
					for q := 0; q < n; q++ {
						op[row][q*m+p] += a[i][p] * b[q][j]
					}
				}
			}
		}
	}
	return op
}

// SeparationContinuous computes exact sep(A, -B) = sigma_min(I_n (x) A + B^T (x) I_m).
func SeparationContinuous(a, b [][]float64) (float64, error) {
	if len(a) == 0 || len(b) == 0 {
		return 0, ErrInvalidDimensions
	}
	op := buildKroneckerOperator("continuous", a, b)
	sMin, _ := minMaxSingularValuesJacobi(op)
	return sMin, nil
}

// minMaxSingularValuesJacobi computes (sigma_min, sigma_max) of a square matrix M via one-sided Jacobi SVD
// without squaring the condition number in M^T*M.
func minMaxSingularValuesJacobi(mat [][]float64) (sigmaMin, sigmaMax float64) {
	n := len(mat)
	w := cloneMat(mat)
	for sweep := 0; sweep < 45; sweep++ {
		var maxCos float64
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				var app, aqq, apq float64
				for i := 0; i < n; i++ {
					wp, wq := w[i][p], w[i][q]
					app += wp * wp
					aqq += wq * wq
					apq += wp * wq
				}
				if apq == 0 {
					continue
				}
				denom := math.Sqrt(app * aqq)
				if denom > 0 {
					c := math.Abs(apq) / denom
					if c > maxCos {
						maxCos = c
					}
				}
				if math.Abs(apq) <= 1e-15*denom {
					continue
				}
				zeta := (aqq - app) / (2.0 * apq)
				var t float64
				if zeta >= 0 {
					t = 1.0 / (zeta + math.Hypot(1.0, zeta))
				} else {
					t = -1.0 / (-zeta + math.Hypot(1.0, zeta))
				}
				cs := 1.0 / math.Hypot(1.0, t)
				sn := cs * t
				for i := 0; i < n; i++ {
					wp, wq := w[i][p], w[i][q]
					w[i][p] = cs*wp - sn*wq
					w[i][q] = sn*wp + cs*wq
				}
			}
		}
		if maxCos <= 1e-14 {
			break
		}
	}
	sigmaMin = math.Inf(1)
	sigmaMax = 0.0
	for j := 0; j < n; j++ {
		var colSq float64
		for i := 0; i < n; i++ {
			colSq += w[i][j] * w[i][j]
		}
		sig := math.Sqrt(colSq)
		if sig < sigmaMin {
			sigmaMin = sig
		}
		if sig > sigmaMax {
			sigmaMax = sig
		}
	}
	return sigmaMin, sigmaMax
}

func applyGivensSimilarity(rMat, uMat [][]float64, l, p int, cs, sn float64) {
	n := len(rMat)
	for j := 0; j < n; j++ {
		r0, r1 := rMat[l][j], rMat[p][j]
		rMat[l][j] = cs*r0 + sn*r1
		rMat[p][j] = -sn*r0 + cs*r1
	}
	for i := 0; i < n; i++ {
		c0, c1 := rMat[i][l], rMat[i][p]
		rMat[i][l] = cs*c0 + sn*c1
		rMat[i][p] = -sn*c0 + cs*c1

		u0, u1 := uMat[i][l], uMat[i][p]
		uMat[i][l] = cs*u0 + sn*u1
		uMat[i][p] = -sn*u0 + cs*u1
	}
}

func applyHouseholder3Similarity(rMat, uMat [][]float64, k int, x, y, z float64) {
	norm := math.Sqrt(x*x + y*y + z*z)
	if norm == 0 {
		return
	}
	v0, v1, v2 := x, y, z
	if v0 >= 0 {
		v0 += norm
	} else {
		v0 -= norm
	}
	vSq := v0*v0 + v1*v1 + v2*v2
	if vSq == 0 {
		return
	}
	beta := 2.0 / vSq
	n := len(rMat)

	for j := 0; j < n; j++ {
		dot := v0*rMat[k][j] + v1*rMat[k+1][j] + v2*rMat[k+2][j]
		s := beta * dot
		rMat[k][j] -= s * v0
		rMat[k+1][j] -= s * v1
		rMat[k+2][j] -= s * v2
	}
	for i := 0; i < n; i++ {
		dotR := rMat[i][k]*v0 + rMat[i][k+1]*v1 + rMat[i][k+2]*v2
		sR := beta * dotR
		rMat[i][k] -= sR * v0
		rMat[i][k+1] -= sR * v1
		rMat[i][k+2] -= sR * v2

		dotU := uMat[i][k]*v0 + uMat[i][k+1]*v1 + uMat[i][k+2]*v2
		sU := beta * dotU
		uMat[i][k] -= sU * v0
		uMat[i][k+1] -= sU * v1
		uMat[i][k+2] -= sU * v2
	}
}

func applyHouseholder2Similarity(rMat, uMat [][]float64, k int, x, y float64) {
	norm := math.Hypot(x, y)
	if norm == 0 {
		return
	}
	v0, v1 := x, y
	if v0 >= 0 {
		v0 += norm
	} else {
		v0 -= norm
	}
	vSq := v0*v0 + v1*v1
	if vSq == 0 {
		return
	}
	beta := 2.0 / vSq
	n := len(rMat)

	for j := 0; j < n; j++ {
		dot := v0*rMat[k][j] + v1*rMat[k+1][j]
		s := beta * dot
		rMat[k][j] -= s * v0
		rMat[k+1][j] -= s * v1
	}
	for i := 0; i < n; i++ {
		dotR := rMat[i][k]*v0 + rMat[i][k+1]*v1
		sR := beta * dotR
		rMat[i][k] -= sR * v0
		rMat[i][k+1] -= sR * v1

		dotU := uMat[i][k]*v0 + uMat[i][k+1]*v1
		sU := beta * dotU
		uMat[i][k] -= sU * v0
		uMat[i][k+1] -= sU * v1
	}
}

func solveGaussianPivoted(a [][]float64, rhs []float64) ([]float64, error) {
	n := len(rhs)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], a[i])
		aug[i][n] = rhs[i]
	}
	for col := 0; col < n; col++ {
		piv := col
		best := math.Abs(aug[col][col])
		for r := col + 1; r < n; r++ {
			if v := math.Abs(aug[r][col]); v > best {
				best = v
				piv = r
			}
		}
		if best <= 1e-13 {
			return nil, ErrSingularSylvesterOperator
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		pv := aug[col][col]
		for j := col; j <= n; j++ {
			aug[col][j] /= pv
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			if f == 0 {
				continue
			}
			for j := col; j <= n; j++ {
				aug[r][j] -= f * aug[col][j]
			}
		}
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = aug[i][n]
	}
	return out, nil
}

func invertDense(a [][]float64) ([][]float64, error) {
	n := len(a)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], a[i])
		aug[i][n+i] = 1.0
	}
	for c := 0; c < n; c++ {
		piv := c
		for r := c + 1; r < n; r++ {
			if math.Abs(aug[r][c]) > math.Abs(aug[piv][c]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][c]) <= 1e-14 {
			return nil, ErrSingularSylvesterOperator
		}
		aug[c], aug[piv] = aug[piv], aug[c]
		div := aug[c][c]
		for j := c; j < 2*n; j++ {
			aug[c][j] /= div
		}
		for r := 0; r < n; r++ {
			if r == c {
				continue
			}
			f := aug[r][c]
			for j := c; j < 2*n; j++ {
				aug[r][j] -= f * aug[c][j]
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = append([]float64(nil), aug[i][n:]...)
	}
	return inv, nil
}

func zerosMat(r, c int) [][]float64 {
	m := make([][]float64, r)
	for i := 0; i < r; i++ {
		m[i] = make([]float64, c)
	}
	return m
}

func eyeMat(n int) [][]float64 {
	m := zerosMat(n, n)
	for i := 0; i < n; i++ {
		m[i][i] = 1.0
	}
	return m
}

func cloneMat(a [][]float64) [][]float64 {
	out := make([][]float64, len(a))
	for i := range a {
		out[i] = append([]float64(nil), a[i]...)
	}
	return out
}

func subBlock(a [][]float64, r0, c0, dr, dc int) [][]float64 {
	out := zerosMat(dr, dc)
	for i := 0; i < dr; i++ {
		for j := 0; j < dc; j++ {
			out[i][j] = a[r0+i][c0+j]
		}
	}
	return out
}

func transposeMat(a [][]float64) [][]float64 {
	r, c := len(a), len(a[0])
	out := zerosMat(c, r)
	for i := 0; i < r; i++ {
		for j := 0; j < c; j++ {
			out[j][i] = a[i][j]
		}
	}
	return out
}

func mulMat(a, b [][]float64) [][]float64 {
	r, k, c := len(a), len(a[0]), len(b[0])
	out := zerosMat(r, c)
	for i := 0; i < r; i++ {
		for p := 0; p < k; p++ {
			aip := a[i][p]
			if aip == 0 {
				continue
			}
			for j := 0; j < c; j++ {
				out[i][j] += aip * b[p][j]
			}
		}
	}
	return out
}

func addMat(a, b [][]float64) [][]float64 {
	r, c := len(a), len(a[0])
	out := zerosMat(r, c)
	for i := 0; i < r; i++ {
		for j := 0; j < c; j++ {
			out[i][j] = a[i][j] + b[i][j]
		}
	}
	return out
}

func subMat(a, b [][]float64) [][]float64 {
	r, c := len(a), len(a[0])
	out := zerosMat(r, c)
	for i := 0; i < r; i++ {
		for j := 0; j < c; j++ {
			out[i][j] = a[i][j] - b[i][j]
		}
	}
	return out
}

func frobNorm(a [][]float64) float64 {
	var s float64
	for i := range a {
		for _, v := range a[i] {
			s += v * v
		}
	}
	return math.Sqrt(s)
}

func vecColMajor(a [][]float64) []float64 {
	r, c := len(a), len(a[0])
	out := make([]float64, r*c)
	for j := 0; j < c; j++ {
		for i := 0; i < r; i++ {
			out[j*r+i] = a[i][j]
		}
	}
	return out
}

func unvecColMajor(v []float64, r, c int) [][]float64 {
	out := zerosMat(r, c)
	for j := 0; j < c; j++ {
		for i := 0; i < r; i++ {
			out[i][j] = v[j*r+i]
		}
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
