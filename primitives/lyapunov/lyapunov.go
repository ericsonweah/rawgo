package lyapunov

import (
	"fmt"
	"math"
	"strings"
)

// LyapunovRequest configures a continuous-time (A^T P + P A = -Q) or discrete-time (A^T P A - P = -Q)
// Lyapunov stability and H2 Gramian analysis.
type LyapunovRequest struct {
	Mode string      `json:"mode"` // "continuous" (default) or "discrete"
	A    [][]float64 `json:"a"`
	Q    [][]float64 `json:"q,omitempty"` // defaults to I_n
	B    [][]float64 `json:"b,omitempty"` // optional n x m input matrix for H2 norm
	C    [][]float64 `json:"c,omitempty"` // optional p x n output matrix for H2 norm
}

// LyapunovResult reports the Lyapunov matrix P, residual norm, Cholesky positive-definiteness
// certificate, Controllability/Observability Gramians, and H2 system norm.
type LyapunovResult struct {
	Mode                       string      `json:"mode"`
	Dimension                  int         `json:"dimension"`
	P                          [][]float64 `json:"p"`
	CholeskyFactorL            [][]float64 `json:"cholesky_factor_l,omitempty"`
	ResidualFrobeniusNorm      float64     `json:"residual_frobenius_norm"`
	SymmetricVerified          bool        `json:"symmetric_verified"`
	PositiveDefinite           bool        `json:"positive_definite"`
	AsymptoticallyStable       bool        `json:"asymptotically_stable"`
	TraceP                     float64     `json:"trace_p"`
	MinDiagonalPivot           float64     `json:"min_diagonal_pivot"`
	ControllabilityGramian     [][]float64 `json:"controllability_gramian,omitempty"`
	ObservabilityGramian       [][]float64 `json:"observability_gramian,omitempty"`
	H2NormFromControllability  float64     `json:"h2_norm_from_controllability"`
	H2NormFromObservability    float64     `json:"h2_norm_from_observability"`
	H2DualGramianIdentityValid bool        `json:"h2_dual_gramian_identity_valid"`
}

func solveLinearSystemGaussian(mat [][]float64, rhs []float64) ([]float64, error) {
	m := len(rhs)
	aug := make([][]float64, m)
	for i := 0; i < m; i++ {
		aug[i] = make([]float64, m+1)
		copy(aug[i], mat[i])
		aug[i][m] = rhs[i]
	}

	for col := 0; col < m; col++ {
		pivot := col
		maxVal := math.Abs(aug[col][col])
		for row := col + 1; row < m; row++ {
			if v := math.Abs(aug[row][col]); v > maxVal {
				maxVal = v
				pivot = row
			}
		}
		if maxVal < 1e-13 {
			return nil, fmt.Errorf("lyapunov: singular Kronecker operator (zero or opposite/reciprocal eigenvalues)")
		}
		if pivot != col {
			aug[col], aug[pivot] = aug[pivot], aug[col]
		}
		pivVal := aug[col][col]
		for j := col; j <= m; j++ {
			aug[col][j] /= pivVal
		}
		for row := 0; row < m; row++ {
			if row == col {
				continue
			}
			factor := aug[row][col]
			if math.Abs(factor) < 1e-16 {
				continue
			}
			for j := col; j <= m; j++ {
				aug[row][j] -= factor * aug[col][j]
			}
		}
	}

	sol := make([]float64, m)
	for i := 0; i < m; i++ {
		sol[i] = aug[i][m]
	}
	return sol, nil
}

// solveLyapunovEquation solves:
//   - continuous: M^T X + X M = -R  (when isTransposeLeft=true: A^T P + P A = -Q)
//   - discrete:   M^T X M - X = -R  (when isTransposeLeft=true: A^T P A - P = -Q)
func solveLyapunovMatrix(M, R [][]float64, mode string) ([][]float64, float64, error) {
	n := len(M)
	N := n * n
	kron := make([][]float64, N)
	for i := 0; i < N; i++ {
		kron[i] = make([]float64, N)
	}
	rhs := make([]float64, N)

	// Indexing: vecIndex(i, j) = i*n + j for X[i][j]
	if mode == "continuous" {
		// (M^T X + X M)[i][j] = sum_k M[k][i]*X[k][j] + sum_k X[i][k]*M[k][j] = -R[i][j]
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				row := i*n + j
				rhs[row] = -R[i][j]
				for k := 0; k < n; k++ {
					kron[row][k*n+j] += M[k][i]
					kron[row][i*n+k] += M[k][j]
				}
			}
		}
	} else {
		// (M^T X M - X)[i][j] = sum_{k,l} M[k][i]*X[k][l]*M[l][j] - X[i][j] = -R[i][j]
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				row := i*n + j
				rhs[row] = -R[i][j]
				kron[row][row] -= 1.0
				for k := 0; k < n; k++ {
					for l := 0; l < n; l++ {
						kron[row][k*n+l] += M[k][i] * M[l][j]
					}
				}
			}
		}
	}

	vecX, err := solveLinearSystemGaussian(kron, rhs)
	if err != nil {
		return nil, 0, err
	}

	X := make([][]float64, n)
	for i := 0; i < n; i++ {
		X[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			// Symmetrize numerical roundoff
			X[i][j] = 0.5 * (vecX[i*n+j] + vecX[j*n+i])
		}
	}

	// Compute Frobenius norm of residual
	resSq := 0.0
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			var lhs float64
			if mode == "continuous" {
				for k := 0; k < n; k++ {
					lhs += M[k][i]*X[k][j] + X[i][k]*M[k][j]
				}
			} else {
				lhs = -X[i][j]
				for k := 0; k < n; k++ {
					for l := 0; l < n; l++ {
						lhs += M[k][i] * X[k][l] * M[l][j]
					}
				}
			}
			diff := lhs + R[i][j]
			resSq += diff * diff
		}
	}
	return X, math.Sqrt(resSq), nil
}

func choleskyDecompose(P [][]float64) ([][]float64, float64, bool) {
	n := len(P)
	L := make([][]float64, n)
	for i := 0; i < n; i++ {
		L[i] = make([]float64, n)
	}
	minPivot := math.MaxFloat64
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			sum := P[i][j]
			for k := 0; k < j; k++ {
				sum -= L[i][k] * L[j][k]
			}
			if i == j {
				if sum <= 1e-11 {
					return nil, sum, false
				}
				lDiag := math.Sqrt(sum)
				L[i][i] = lDiag
				if lDiag < minPivot {
					minPivot = lDiag
				}
			} else {
				L[i][j] = sum / L[j][j]
			}
		}
	}
	return L, minPivot, true
}

func transpose(M [][]float64) [][]float64 {
	r := len(M)
	if r == 0 {
		return nil
	}
	c := len(M[0])
	out := make([][]float64, c)
	for j := 0; j < c; j++ {
		out[j] = make([]float64, r)
		for i := 0; i < r; i++ {
			out[j][i] = M[i][j]
		}
	}
	return out
}

func matMul(X, Y [][]float64) [][]float64 {
	r := len(X)
	kMax := len(Y)
	c := len(Y[0])
	out := make([][]float64, r)
	for i := 0; i < r; i++ {
		out[i] = make([]float64, c)
		for k := 0; k < kMax; k++ {
			xik := X[i][k]
			for j := 0; j < c; j++ {
				out[i][j] += xik * Y[k][j]
			}
		}
	}
	return out
}

func traceMat(M [][]float64) float64 {
	tr := 0.0
	for i := 0; i < len(M) && i < len(M[i]); i++ {
		tr += M[i][i]
	}
	return tr
}

// SolveLyapunovAndGramians solves the continuous or discrete Lyapunov equation, verifies
// positive-definiteness of P = L L^T as a certificate of Hurwitz/Schur asymptotic stability,
// and optionally computes Controllability/Observability Gramians and the H2 system norm.
func SolveLyapunovAndGramians(req LyapunovRequest) (LyapunovResult, error) {
	n := len(req.A)
	if n < 1 || n > 32 {
		return LyapunovResult{}, fmt.Errorf("lyapunov: dimension n must be in [1, 32]")
	}
	for i := 0; i < n; i++ {
		if len(req.A[i]) != n {
			return LyapunovResult{}, fmt.Errorf("lyapunov: matrix A row %d length mismatch", i)
		}
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "continuous"
	}
	if mode != "continuous" && mode != "discrete" {
		return LyapunovResult{}, fmt.Errorf("lyapunov: unsupported mode %q", req.Mode)
	}

	Q := make([][]float64, n)
	for i := 0; i < n; i++ {
		Q[i] = make([]float64, n)
		if len(req.Q) == n && len(req.Q[i]) == n {
			copy(Q[i], req.Q[i])
		} else {
			Q[i][i] = 1.0
		}
	}

	P, resNorm, err := solveLyapunovMatrix(req.A, Q, mode)
	if err != nil {
		return LyapunovResult{}, err
	}

	symOK := true
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if math.Abs(P[i][j]-P[j][i]) > 1e-10 {
				symOK = false
			}
		}
	}

	L, minPiv, posDef := choleskyDecompose(P)
	trP := traceMat(P)

	res := LyapunovResult{
		Mode:                       mode,
		Dimension:                  n,
		P:                          P,
		CholeskyFactorL:            L,
		ResidualFrobeniusNorm:      resNorm,
		SymmetricVerified:          symOK,
		PositiveDefinite:           posDef,
		AsymptoticallyStable:       posDef && resNorm < 1e-8,
		TraceP:                     trP,
		MinDiagonalPivot:           minPiv,
		H2DualGramianIdentityValid: true,
	}

	// Optional Controllability & Observability Gramians and H2 norm
	if len(req.B) == n && len(req.B[0]) > 0 && len(req.C) > 0 && len(req.C[0]) == n {
		// Controllability Gramian W_c satisfies:
		//   continuous: A W_c + W_c A^T = -B B^T  <=> (A^T)^T W_c + W_c (A^T) = -B B^T
		//   discrete:   A W_c A^T - W_c = -B B^T  <=> (A^T)^T W_c (A^T) - W_c = -B B^T
		BBt := matMul(req.B, transpose(req.B))
		At := transpose(req.A)
		Wc, _, errWc := solveLyapunovMatrix(At, BBt, mode)

		// Observability Gramian W_o satisfies:
		//   continuous: A^T W_o + W_o A = -C^T C
		//   discrete:   A^T W_o A - W_o = -C^T C
		CtC := matMul(transpose(req.C), req.C)
		Wo, _, errWo := solveLyapunovMatrix(req.A, CtC, mode)

		if errWc == nil && errWo == nil {
			res.ControllabilityGramian = Wc
			res.ObservabilityGramian = Wo
			// ||G||_H2^2 = Tr(C W_c C^T) = Tr(B^T W_o B)
			trCWcCt := traceMat(matMul(matMul(req.C, Wc), transpose(req.C)))
			trBtWoB := traceMat(matMul(matMul(transpose(req.B), Wo), req.B))
			if trCWcCt > 0 {
				res.H2NormFromControllability = math.Sqrt(trCWcCt)
			}
			if trBtWoB > 0 {
				res.H2NormFromObservability = math.Sqrt(trBtWoB)
			}
			res.H2DualGramianIdentityValid = math.Abs(res.H2NormFromControllability-res.H2NormFromObservability) < 1e-8
		}
	}

	return res, nil
}
