package tensor

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

const (
	// MaxMatrixDim is the explicit upper bound on dense and sparse matrix dimensions.
	MaxMatrixDim = 4096
	// IllConditionedRCondThreshold flags linear systems whose reciprocal condition number falls below 1e-12.
	IllConditionedRCondThreshold = 1e-12

	scicompMachEps = 2.220446049250313e-16
)

var (
	// ErrDimensionExceedsMax indicates a matrix or vector dimension exceeds MaxMatrixDim (4096).
	ErrDimensionExceedsMax = errors.New("tensor: matrix or vector dimension exceeds MaxMatrixDim (4096)")
	// ErrInvalidDimensions indicates zero, negative, ragged, or incompatible matrix/vector dimensions.
	ErrInvalidDimensions = errors.New("tensor: invalid or incompatible matrix/vector dimensions")
	// ErrNonFiniteInput indicates an input matrix, vector, or scalar contains NaN or +-Inf.
	ErrNonFiniteInput = errors.New("tensor: input contains non-finite (NaN or Inf) value")
	// ErrSingularMatrix indicates a matrix is singular to working precision.
	ErrSingularMatrix = errors.New("tensor: matrix is singular to working precision")
	// ErrNotPositiveDefinite indicates a matrix is not symmetric positive definite.
	ErrNotPositiveDefinite = errors.New("tensor: matrix is not symmetric positive definite")
	// ErrDomain indicates a special function or statistical parameter is outside its valid domain.
	ErrDomain = errors.New("tensor: argument out of mathematical domain")
	// ErrNonConvergence indicates an iterative or spectral decomposition did not converge within limits.
	ErrNonConvergence = errors.New("tensor: algorithm did not converge within maximum iterations")
)

// ============================================================================
// Input Guards, Norms & Hager-Higham Conditioning Estimators
// ============================================================================

func validateDenseMatrix(A [][]float64) (int, int, error) {
	m := len(A)
	if m < 1 {
		return 0, 0, ErrInvalidDimensions
	}
	if m > MaxMatrixDim {
		return 0, 0, fmt.Errorf("%w: rows=%d", ErrDimensionExceedsMax, m)
	}
	n := len(A[0])
	if n < 1 {
		return 0, 0, ErrInvalidDimensions
	}
	if n > MaxMatrixDim {
		return 0, 0, fmt.Errorf("%w: cols=%d", ErrDimensionExceedsMax, n)
	}
	for i := 0; i < m; i++ {
		if len(A[i]) != n {
			return 0, 0, fmt.Errorf("%w: ragged row %d (len %d != %d)", ErrInvalidDimensions, i, len(A[i]), n)
		}
		for j := 0; j < n; j++ {
			v := A[i][j]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return 0, 0, fmt.Errorf("%w at [%d][%d]", ErrNonFiniteInput, i, j)
			}
		}
	}
	return m, n, nil
}

func validateSquareMatrix(A [][]float64) (int, error) {
	m, n, err := validateDenseMatrix(A)
	if err != nil {
		return 0, err
	}
	if m != n {
		return 0, fmt.Errorf("%w: expected square matrix, got %dx%d", ErrInvalidDimensions, m, n)
	}
	return n, nil
}

func validateVector(v []float64, expectedLen int) error {
	if len(v) < 1 {
		return ErrInvalidDimensions
	}
	if len(v) > MaxMatrixDim {
		return fmt.Errorf("%w: len=%d", ErrDimensionExceedsMax, len(v))
	}
	if expectedLen > 0 && len(v) != expectedLen {
		return fmt.Errorf("%w: vector len %d != %d", ErrInvalidDimensions, len(v), expectedLen)
	}
	for i, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Errorf("%w at [%d]", ErrNonFiniteInput, i)
		}
	}
	return nil
}

func allocDenseSlab(m, n int) ([][]float64, []float64) {
	flat := make([]float64, m*n)
	rows := make([][]float64, m)
	for i := 0; i < m; i++ {
		rows[i] = flat[i*n : (i+1)*n : (i+1)*n]
	}
	return rows, flat
}

func cloneMatrix(A [][]float64) [][]float64 {
	m := len(A)
	if m == 0 {
		return nil
	}
	n := len(A[0])
	out, flat := allocDenseSlab(m, n)
	for i := 0; i < m; i++ {
		copy(flat[i*n:(i+1)*n], A[i])
	}
	return out
}

func dotFloat64(a, b []float64) float64 {
	n := len(a)
	if n == 0 {
		return 0
	}
	_ = b[n-1]
	var s0, s1, s2, s3 float64
	i := 0
	for ; i <= n-4; i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	s := (s0 + s1) + (s2 + s3)
	for ; i < n; i++ {
		s += a[i] * b[i]
	}
	return s
}

func daxpyFloat64(dst []float64, alpha float64, x []float64) {
	n := len(dst)
	if n == 0 || alpha == 0 {
		return
	}
	_ = x[n-1]
	i := 0
	for ; i <= n-4; i += 4 {
		dst[i] += alpha * x[i]
		dst[i+1] += alpha * x[i+1]
		dst[i+2] += alpha * x[i+2]
		dst[i+3] += alpha * x[i+3]
	}
	for ; i < n; i++ {
		dst[i] += alpha * x[i]
	}
}

func givensRotRows(r1, r2 []float64, cs, sn float64) {
	n := len(r1)
	if n == 0 {
		return
	}
	_ = r2[n-1]
	i := 0
	for ; i <= n-4; i += 4 {
		a0, b0 := r1[i], r2[i]
		a1, b1 := r1[i+1], r2[i+1]
		a2, b2 := r1[i+2], r2[i+2]
		a3, b3 := r1[i+3], r2[i+3]
		r1[i] = cs*a0 + sn*b0
		r2[i] = -sn*a0 + cs*b0
		r1[i+1] = cs*a1 + sn*b1
		r2[i+1] = -sn*a1 + cs*b1
		r1[i+2] = cs*a2 + sn*b2
		r2[i+2] = -sn*a2 + cs*b2
		r1[i+3] = cs*a3 + sn*b3
		r2[i+3] = -sn*a3 + cs*b3
	}
	for ; i < n; i++ {
		a, b := r1[i], r2[i]
		r1[i] = cs*a + sn*b
		r2[i] = -sn*a + cs*b
	}
}

func transposeBlockedInto(dst, src [][]float64) {
	rows := len(src)
	if rows == 0 {
		return
	}
	cols := len(src[0])
	const tile = 16
	for ii := 0; ii < rows; ii += tile {
		iEnd := ii + tile
		if iEnd > rows {
			iEnd = rows
		}
		for jj := 0; jj < cols; jj += tile {
			jEnd := jj + tile
			if jEnd > cols {
				jEnd = cols
			}
			for i := ii; i < iEnd; i++ {
				srcRow := src[i]
				for j := jj; j < jEnd; j++ {
					dst[j][i] = srcRow[j]
				}
			}
		}
	}
}

func matrixNorm1(A [][]float64) float64 {
	if len(A) == 0 || len(A[0]) == 0 {
		return 0
	}
	m, n := len(A), len(A[0])
	var stackSums [256]float64
	var colSums []float64
	if n <= len(stackSums) {
		colSums = stackSums[:n]
	} else {
		colSums = make([]float64, n)
	}
	for i := 0; i < m; i++ {
		row := A[i]
		for j := 0; j < n; j++ {
			colSums[j] += math.Abs(row[j])
		}
	}
	maxCol := 0.0
	for _, s := range colSums {
		if s > maxCol {
			maxCol = s
		}
	}
	return maxCol
}

func vecNorm2(v []float64) float64 {
	maxAbs := 0.0
	for _, x := range v {
		if a := math.Abs(x); a > maxAbs {
			maxAbs = a
		}
	}
	if maxAbs == 0 {
		return 0
	}
	invMax := 1.0 / maxAbs
	sumSq := 0.0
	for _, x := range v {
		u := x * invMax
		sumSq += u * u
	}
	return maxAbs * math.Sqrt(sumSq)
}

func denseRelativeResidual2(A [][]float64, x, b []float64) (absRes, relRes float64) {
	m := len(A)
	var stackR [256]float64
	var r []float64
	if m <= len(stackR) {
		r = stackR[:m]
	} else {
		r = make([]float64, m)
	}
	for i := 0; i < m; i++ {
		r[i] = dotFloat64(A[i], x) - b[i]
	}
	absRes = vecNorm2(r)
	bNorm := vecNorm2(b)
	if bNorm == 0 {
		return absRes, absRes
	}
	return absRes, absRes / bNorm
}

// hagerHighamInvNorm1 estimates ||A^{-1}||_1 in O(n^2) time using Hager (1984) / Higham (1988)
// convex 1-norm maximization via linear solves with A and A^T.
func hagerHighamInvNorm1Into(n int, solveAInto, solveATInto func(dst, b []float64)) float64 {
	if n == 1 {
		var y, b [1]float64
		b[0] = 1.0
		solveAInto(y[:], b[:])
		return math.Abs(y[0])
	}
	var stackBuf [4 * 256]float64
	var buf []float64
	if 4*n <= len(stackBuf) {
		buf = stackBuf[:4*n]
	} else {
		buf = make([]float64, 4*n)
	}
	x := buf[:n]
	xi := buf[n : 2*n]
	y := buf[2*n : 3*n]
	z := buf[3*n : 4*n]

	invN := 1.0 / float64(n)
	for i := range x {
		x[i] = invN
	}
	est := 0.0
	for iter := 1; iter <= 5; iter++ {
		solveAInto(y, x)
		gamma := 0.0
		for i, v := range y {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return math.Inf(1)
			}
			gamma += math.Abs(v)
			if v >= 0 {
				xi[i] = 1.0
			} else {
				xi[i] = -1.0
			}
		}
		est = gamma
		solveATInto(z, xi)
		maxIdx := 0
		maxVal := math.Abs(z[0])
		zDotX := 0.0
		for i, zv := range z {
			if math.IsNaN(zv) || math.IsInf(zv, 0) {
				return math.Inf(1)
			}
			if az := math.Abs(zv); az > maxVal {
				maxVal = az
				maxIdx = i
			}
			zDotX += zv * x[i]
		}
		if iter >= 2 && maxVal <= zDotX {
			break
		}
		clear(x)
		x[maxIdx] = 1.0
	}
	return est
}

// RCond computes the Hager-Higham 1-norm reciprocal condition number estimate of square matrix A
// and reports whether the system is ill-conditioned (rcond < 1e-12).
func RCond(A [][]float64) (float64, bool, error) {
	lu, err := DecomposeLU(A)
	if err != nil {
		if errors.Is(err, ErrSingularMatrix) {
			return 0, true, nil
		}
		return 0, false, err
	}
	return lu.RCond1, lu.IllConditioned, nil
}

// ConditionNumber2 computes the exact 2-norm condition number sigma_max / sigma_min of A via SVD
// and reports whether the reciprocal 2-norm condition number is below 1e-12.
func ConditionNumber2(A [][]float64) (float64, bool, error) {
	svd, err := DecomposeSVD(A)
	if err != nil {
		return 0, false, err
	}
	cond := svd.ConditionNumber2()
	return cond, svd.IllConditioned, nil
}

// ============================================================================
// 1. LU Decomposition with Partial Pivoting (PA = LU)
// ============================================================================

// LUDecomposition holds PA = LU with partial pivoting and Hager-Higham 1-norm conditioning diagnostics.
type LUDecomposition struct {
	N              int         `json:"n"`
	LU             [][]float64 `json:"lu"`
	Pivot          []int       `json:"pivot"`
	PivotSign      int         `json:"pivot_sign"`
	Norm1          float64     `json:"norm_1"`
	RCond1         float64     `json:"rcond_1"`
	IllConditioned bool        `json:"ill_conditioned"`
	origA          [][]float64
}

// DecomposeLU computes PA = LU with partial pivoting, rejecting singular or non-finite matrices.
func DecomposeLU(A [][]float64) (*LUDecomposition, error) {
	n, err := validateSquareMatrix(A)
	if err != nil {
		return nil, err
	}
	norm1 := matrixNorm1(A)
	if norm1 == 0 {
		return nil, ErrSingularMatrix
	}

	lu := cloneMatrix(A)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		piv[i] = i
	}
	pivSign := 1
	singTol := float64(n) * scicompMachEps * norm1

	for k := 0; k < n; k++ {
		pRow := k
		maxAbs := math.Abs(lu[k][k])
		for i := k + 1; i < n; i++ {
			if a := math.Abs(lu[i][k]); a > maxAbs {
				maxAbs = a
				pRow = i
			}
		}
		if maxAbs <= singTol {
			return nil, ErrSingularMatrix
		}
		if pRow != k {
			lu[k], lu[pRow] = lu[pRow], lu[k]
			piv[k], piv[pRow] = piv[pRow], piv[k]
			pivSign = -pivSign
		}
		invDiag := 1.0 / lu[k][k]
		rowKTail := lu[k][k+1 : n]
		for i := k + 1; i < n; i++ {
			rowI := lu[i]
			mult := rowI[k] * invDiag
			rowI[k] = mult
			daxpyFloat64(rowI[k+1:n], -mult, rowKTail)
		}
	}

	dec := &LUDecomposition{
		N:         n,
		LU:        lu,
		Pivot:     piv,
		PivotSign: pivSign,
		Norm1:     norm1,
		origA:     cloneMatrix(A),
	}

	invNorm1 := hagerHighamInvNorm1Into(n, dec.solveRawInto, dec.solveTransposeRawInto)
	if math.IsInf(invNorm1, 0) || math.IsNaN(invNorm1) || invNorm1 <= 0 {
		dec.RCond1 = 0
	} else {
		dec.RCond1 = 1.0 / (norm1 * invNorm1)
	}
	dec.IllConditioned = dec.RCond1 < IllConditionedRCondThreshold
	return dec, nil
}

func (d *LUDecomposition) solveRawInto(x, b []float64) {
	n := d.N
	for i := 0; i < n; i++ {
		x[i] = b[d.Pivot[i]]
	}
	// Forward substitution L y = P b (unit diagonal)
	for i := 1; i < n; i++ {
		x[i] -= dotFloat64(d.LU[i][:i], x[:i])
	}
	// Back substitution U x = y
	for i := n - 1; i >= 0; i-- {
		row := d.LU[i]
		x[i] = (x[i] - dotFloat64(row[i+1:n], x[i+1:n])) / row[i]
	}
}

func (d *LUDecomposition) solveRaw(b []float64) []float64 {
	x := make([]float64, d.N)
	d.solveRawInto(x, b)
	return x
}

func (d *LUDecomposition) solveTransposeRawInto(z, b []float64) {
	// Solve A^T z = b <=> U^T L^T (P z) = b using unit-stride row updates.
	n := d.N
	var stackU [256]float64
	var u []float64
	if n <= len(stackU) {
		u = stackU[:n]
	} else {
		u = make([]float64, n)
	}
	copy(u, b)
	// Solve U^T v = b via row-wise SAXPY
	for j := 0; j < n; j++ {
		row := d.LU[j]
		uj := u[j] / row[j]
		u[j] = uj
		if uj != 0 && j+1 < n {
			daxpyFloat64(u[j+1:n], -uj, row[j+1:n])
		}
	}
	// Solve L^T u = v (unit diagonal) via reverse row-wise SAXPY
	for j := n - 1; j >= 1; j-- {
		uj := u[j]
		if uj != 0 {
			daxpyFloat64(u[:j], -uj, d.LU[j][:j])
		}
	}
	for i := 0; i < n; i++ {
		z[d.Pivot[i]] = u[i]
	}
}

func (d *LUDecomposition) solveTransposeRaw(b []float64) []float64 {
	z := make([]float64, d.N)
	d.solveTransposeRawInto(z, b)
	return z
}

// Solve solves A x = b with one step of safeguarded iterative refinement and returns x and ||Ax - b||_2 / ||b||_2.
func (d *LUDecomposition) Solve(b []float64) ([]float64, float64, error) {
	if err := validateVector(b, d.N); err != nil {
		return nil, 0, err
	}
	n := d.N
	x := d.solveRaw(b)
	_, relRes := denseRelativeResidual2(d.origA, x, b)

	// One step of iterative refinement when residual > eps
	if relRes > scicompMachEps {
		var stackBuf [2 * 256]float64
		var r, corr []float64
		if 2*n <= len(stackBuf) {
			r = stackBuf[:n]
			corr = stackBuf[n : 2*n]
		} else {
			r = make([]float64, n)
			corr = make([]float64, n)
		}
		for i := 0; i < n; i++ {
			r[i] = b[i] - dotFloat64(d.origA[i], x)
		}
		d.solveRawInto(corr, r)
		xRef := make([]float64, n)
		finite := true
		for i := 0; i < n; i++ {
			xRef[i] = x[i] + corr[i]
			if math.IsNaN(xRef[i]) || math.IsInf(xRef[i], 0) {
				finite = false
			}
		}
		if finite {
			if _, refRel := denseRelativeResidual2(d.origA, xRef, b); refRel < relRes {
				x = xRef
				relRes = refRel
			}
		}
	}
	return x, relRes, nil
}

// Determinant returns det(A) = PivotSign * prod_k U[k][k].
func (d *LUDecomposition) Determinant() float64 {
	det := float64(d.PivotSign)
	for i := 0; i < d.N; i++ {
		det *= d.LU[i][i]
	}
	return det
}

// LogAbsDet returns ln(|det(A)|) and sign(det(A)) in {-1, +1}.
func (d *LUDecomposition) LogAbsDet() (float64, int) {
	sign := d.PivotSign
	var logSum float64
	for i := 0; i < d.N; i++ {
		u := d.LU[i][i]
		if u < 0 {
			sign = -sign
			u = -u
		}
		logSum += math.Log(u)
	}
	return logSum, sign
}

// ============================================================================
// 2. Cholesky Decomposition (A = L L^T)
// ============================================================================

// CholeskyDecomposition holds the lower-triangular Cholesky factor L of SPD matrix A = L L^T.
type CholeskyDecomposition struct {
	N              int         `json:"n"`
	L              [][]float64 `json:"l"`
	Norm1          float64     `json:"norm_1"`
	RCond1         float64     `json:"rcond_1"`
	IllConditioned bool        `json:"ill_conditioned"`
	origA          [][]float64
}

// DecomposeCholesky computes A = L L^T for a real symmetric positive-definite matrix A.
func DecomposeCholesky(A [][]float64) (*CholeskyDecomposition, error) {
	n, err := validateSquareMatrix(A)
	if err != nil {
		return nil, err
	}
	// Verify symmetry within working tolerance
	for i := 0; i < n; i++ {
		rowI := A[i]
		for j := i + 1; j < n; j++ {
			aij, aji := rowI[j], A[j][i]
			scale := math.Max(1.0, math.Max(math.Abs(aij), math.Abs(aji)))
			if math.Abs(aij-aji) > 1e-12*scale {
				return nil, ErrNotPositiveDefinite
			}
		}
	}

	L, _ := allocDenseSlab(n, n)
	for i := 0; i < n; i++ {
		rowI := L[i]
		aRowI := A[i]
		for j := 0; j < i; j++ {
			s := 0.5*(aRowI[j]+A[j][i]) - dotFloat64(rowI[:j], L[j][:j])
			rowI[j] = s / L[j][j]
		}
		diag := aRowI[i] - dotFloat64(rowI[:i], rowI[:i])
		if diag <= 0 || math.IsNaN(diag) {
			return nil, ErrNotPositiveDefinite
		}
		rowI[i] = math.Sqrt(diag)
	}

	norm1 := matrixNorm1(A)
	dec := &CholeskyDecomposition{
		N:     n,
		L:     L,
		Norm1: norm1,
		origA: cloneMatrix(A),
	}
	invNorm1 := hagerHighamInvNorm1Into(n, dec.solveRawInto, dec.solveRawInto)
	if invNorm1 > 0 && !math.IsInf(invNorm1, 0) {
		dec.RCond1 = 1.0 / (norm1 * invNorm1)
	}
	dec.IllConditioned = dec.RCond1 < IllConditionedRCondThreshold
	return dec, nil
}

func (c *CholeskyDecomposition) solveRawInto(x, b []float64) {
	n := c.N
	copy(x, b)
	// Solve L y = b
	for i := 0; i < n; i++ {
		row := c.L[i]
		x[i] = (x[i] - dotFloat64(row[:i], x[:i])) / row[i]
	}
	// Solve L^T x = y via reverse row-wise SAXPY
	for k := n - 1; k >= 0; k-- {
		row := c.L[k]
		xk := x[k] / row[k]
		x[k] = xk
		if xk != 0 && k > 0 {
			daxpyFloat64(x[:k], -xk, row[:k])
		}
	}
}

func (c *CholeskyDecomposition) solveRaw(b []float64) []float64 {
	x := make([]float64, c.N)
	c.solveRawInto(x, b)
	return x
}

// Solve solves L L^T x = b and returns x and relative residual ||Ax - b||_2 / ||b||_2.
func (c *CholeskyDecomposition) Solve(b []float64) ([]float64, float64, error) {
	if err := validateVector(b, c.N); err != nil {
		return nil, 0, err
	}
	x := c.solveRaw(b)
	_, relRes := denseRelativeResidual2(c.origA, x, b)
	return x, relRes, nil
}

// Determinant returns det(A) = (prod_i L[i][i])^2.
func (c *CholeskyDecomposition) Determinant() float64 {
	root := 1.0
	for i := 0; i < c.N; i++ {
		root *= c.L[i][i]
	}
	return root * root
}

// LogAbsDet returns ln(det(A)) = 2 * sum_i ln(L[i][i]).
func (c *CholeskyDecomposition) LogAbsDet() float64 {
	var s float64
	for i := 0; i < c.N; i++ {
		s += math.Log(c.L[i][i])
	}
	return 2.0 * s
}

// ============================================================================
// 3. Householder QR with Optional Column Pivoting (A P = Q R)
// ============================================================================

// QRDecomposition holds the full orthogonal Q (m x m), upper-trapezoidal R (m x n),
// column permutation Perm, and numerical rank of m x n matrix A (A[:, Perm] = Q R).
type QRDecomposition struct {
	M       int         `json:"m"`
	N       int         `json:"n"`
	Q       [][]float64 `json:"q"`
	R       [][]float64 `json:"r"`
	Perm    []int       `json:"perm"`
	Rank    int         `json:"rank"`
	Pivoted bool        `json:"pivoted"`
	origA   [][]float64
}

// DecomposeQR computes the Householder QR factorization A P = Q R with optional Businger-Golub column pivoting.
func DecomposeQR(A [][]float64, pivot bool) (*QRDecomposition, error) {
	m, n, err := validateDenseMatrix(A)
	if err != nil {
		return nil, err
	}
	R := cloneMatrix(A)
	Q, _ := allocDenseSlab(m, m)
	for i := 0; i < m; i++ {
		Q[i][i] = 1.0
	}
	perm := make([]int, n)
	for j := 0; j < n; j++ {
		perm[j] = j
	}

	kMax := m
	if n < kMax {
		kMax = n
	}

	work := make([]float64, m+n)
	colBuf := work[:m]
	dots := work[m : m+n]

	for k := 0; k < kMax; k++ {
		if pivot {
			dNorms := dots[k:n]
			clear(dNorms)
			for i := k; i < m; i++ {
				rowR := R[i][k:n]
				for idx, v := range rowR {
					dNorms[idx] += v * v
				}
			}
			bestCol := k
			bestSq := -1.0
			for idx, sq := range dNorms {
				if sq > bestSq {
					bestSq = sq
					bestCol = k + idx
				}
			}
			if bestCol != k {
				perm[k], perm[bestCol] = perm[bestCol], perm[k]
				for i := 0; i < m; i++ {
					R[i][k], R[i][bestCol] = R[i][bestCol], R[i][k]
				}
			}
		}

		// Householder reflector on R[k:m, k]
		colSlice := colBuf[:m-k]
		for i := k; i < m; i++ {
			colSlice[i-k] = R[i][k]
		}
		sigma := vecNorm2(colSlice)
		if sigma == 0 {
			continue
		}
		alpha := -math.Copysign(sigma, colSlice[0])
		if colSlice[0] == 0 {
			alpha = -sigma
		}
		colSlice[0] -= alpha
		vNorm := vecNorm2(colSlice)
		if vNorm == 0 {
			continue
		}
		invVNorm := 1.0 / vNorm
		for i := range colSlice {
			colSlice[i] *= invVNorm
		}

		// R[k:m, k:n] <- (I - 2 u u^T) R[k:m, k:n] via unit-stride row passes
		R[k][k] = alpha
		for i := k + 1; i < m; i++ {
			R[i][k] = 0
		}
		if k+1 < n {
			dSlice := dots[k+1 : n]
			clear(dSlice)
			for i := k; i < m; i++ {
				daxpyFloat64(dSlice, colSlice[i-k], R[i][k+1:n])
			}
			for idx := range dSlice {
				dSlice[idx] *= -2.0
			}
			for i := k; i < m; i++ {
				daxpyFloat64(R[i][k+1:n], colSlice[i-k], dSlice)
			}
		}

		// Q[:, k:m] <- Q[:, k:m] (I - 2 u u^T)
		for i := 0; i < m; i++ {
			rowQ := Q[i][k:m]
			daxpyFloat64(rowQ, -2.0*dotFloat64(rowQ, colSlice), colSlice)
		}
	}

	maxDiag := 0.0
	for i := 0; i < kMax; i++ {
		if a := math.Abs(R[i][i]); a > maxDiag {
			maxDiag = a
		}
	}
	dimMax := m
	if n > dimMax {
		dimMax = n
	}
	tol := float64(dimMax) * scicompMachEps * maxDiag
	rank := 0
	if maxDiag > 0 {
		if pivot {
			for i := 0; i < kMax; i++ {
				if math.Abs(R[i][i]) > tol {
					rank++
				} else {
					break
				}
			}
		} else {
			for i := 0; i < kMax; i++ {
				if math.Abs(R[i][i]) > tol {
					rank++
				}
			}
		}
	}

	return &QRDecomposition{
		M:       m,
		N:       n,
		Q:       Q,
		R:       R,
		Perm:    perm,
		Rank:    rank,
		Pivoted: pivot,
		origA:   cloneMatrix(A),
	}, nil
}

// SolveLeastSquares computes the rank-revealing minimum-norm least-squares solution min ||Ax - b||_2
// and returns x together with the Euclidean residual norm ||Ax - b||_2.
func (qr *QRDecomposition) SolveLeastSquares(b []float64) ([]float64, float64, error) {
	if err := validateVector(b, qr.M); err != nil {
		return nil, 0, err
	}
	if qr.Rank == 0 {
		return make([]float64, qr.N), vecNorm2(b), nil
	}

	// If unpivoted and rank-deficient or underdetermined, re-run pivoted QR internally for clean rank revealing.
	workQR := qr
	if (!qr.Pivoted && qr.Rank < qr.N) || (qr.M < qr.N && !qr.Pivoted) {
		var err error
		workQR, err = DecomposeQR(qr.origA, true)
		if err != nil {
			return nil, 0, err
		}
	}

	r := workQR.Rank
	if r == 0 {
		return make([]float64, qr.N), vecNorm2(b), nil
	}

	// c = Q^T b via unit-stride row SAXPY
	c := make([]float64, workQR.M)
	for i := 0; i < workQR.M; i++ {
		if bi := b[i]; bi != 0 {
			daxpyFloat64(c, bi, workQR.Q[i])
		}
	}

	y := make([]float64, workQR.N)
	if r == workQR.N {
		// Full column rank: standard upper-triangular back substitution
		for i := r - 1; i >= 0; i-- {
			rowR := workQR.R[i]
			y[i] = (c[i] - dotFloat64(rowR[i+1:r], y[i+1:r])) / rowR[i]
		}
	} else {
		// Rank-deficient or underdetermined (r < N): Complete Orthogonal Decomposition (right Householder)
		// Zero out W[0:r, r:N] from bottom row i = r-1 up to 0 so y has minimum 2-norm.
		W, _ := allocDenseSlab(r, workQR.N)
		for i := 0; i < r; i++ {
			copy(W[i], workQR.R[i])
		}
		rightVecs := make([][]float64, r) // each has length 1 + (N - r) acting on cols {i} U {r..N-1}
		tailLen := workQR.N - r
		for i := r - 1; i >= 0; i-- {
			u := make([]float64, 1+tailLen)
			u[0] = W[i][i]
			copy(u[1:], W[i][r:])
			sig := vecNorm2(u)
			if sig == 0 {
				continue
			}
			alpha := -math.Copysign(sig, u[0])
			if u[0] == 0 {
				alpha = -sig
			}
			u[0] -= alpha
			un := vecNorm2(u)
			if un == 0 {
				continue
			}
			for k := range u {
				u[k] /= un
			}
			rightVecs[i] = u

			// Apply right reflector to rows 0..i of W on columns {i} U {r..N-1}
			W[i][i] = alpha
			clear(W[i][r : r+tailLen])
			for row := 0; row < i; row++ {
				wRow := W[row]
				dot := wRow[i]*u[0] + dotFloat64(wRow[r:r+tailLen], u[1:])
				twoDot := 2.0 * dot
				wRow[i] -= twoDot * u[0]
				daxpyFloat64(wRow[r:r+tailLen], -twoDot, u[1:])
			}
		}

		// Solve upper-triangular T z = c[0:r]
		for i := r - 1; i >= 0; i-- {
			wRow := W[i]
			y[i] = (c[i] - dotFloat64(wRow[i+1:r], y[i+1:r])) / wRow[i]
		}
		// Apply right Householder reflectors i = 0 .. r-1 to [z; 0] to map back into row space
		for i := 0; i < r; i++ {
			u := rightVecs[i]
			if u == nil {
				continue
			}
			dot := y[i]*u[0] + dotFloat64(y[r:r+tailLen], u[1:])
			twoDot := 2.0 * dot
			y[i] -= twoDot * u[0]
			daxpyFloat64(y[r:r+tailLen], -twoDot, u[1:])
		}
	}

	x := make([]float64, workQR.N)
	for j := 0; j < workQR.N; j++ {
		x[workQR.Perm[j]] = y[j]
	}
	resNorm, _ := denseRelativeResidual2(qr.origA, x, b)
	return x, resNorm, nil
}

// ============================================================================
// 4. Golub-Kahan Singular Value Decomposition (A = U * diag(S) * Vt)
// ============================================================================

// SVDDecomposition holds thin singular vectors U (m x k), descending singular values S (k),
// and right singular rows Vt (k x n) where k = min(m, n) and A = U * diag(S) * Vt.
type SVDDecomposition struct {
	M              int         `json:"m"`
	N              int         `json:"n"`
	U              [][]float64 `json:"u"`
	S              []float64   `json:"s"`
	Vt             [][]float64 `json:"vt"`
	IllConditioned bool        `json:"ill_conditioned"`
	origA          [][]float64
}

// DecomposeSVD computes the thin SVD A = U * diag(S) * Vt using Golub-Kahan Householder
// bidiagonalization followed by Wilkinson-shift implicit QR iteration.
func DecomposeSVD(A [][]float64) (*SVDDecomposition, error) {
	m, n, err := validateDenseMatrix(A)
	if err != nil {
		return nil, err
	}
	if m < n {
		AT, _ := allocDenseSlab(n, m)
		transposeBlockedInto(AT, A)
		sub, err := decomposeSVDTall(AT)
		if err != nil {
			return nil, err
		}
		// AT = sub.U (n x m) * diag(S) * sub.Vt (m x m) => A = sub.Vt^T * diag(S) * sub.U^T
		U, _ := allocDenseSlab(m, m)
		transposeBlockedInto(U, sub.Vt)
		Vt, _ := allocDenseSlab(m, n)
		transposeBlockedInto(Vt, sub.U)
		out := &SVDDecomposition{
			M:              m,
			N:              n,
			U:              U,
			S:              sub.S,
			Vt:             Vt,
			IllConditioned: sub.IllConditioned,
			origA:          cloneMatrix(A),
		}
		return out, nil
	}

	out, err := decomposeSVDTall(A)
	if err != nil {
		return nil, err
	}
	out.origA = cloneMatrix(A)
	return out, nil
}

func decomposeSVDTall(A [][]float64) (*SVDDecomposition, error) {
	m, n := len(A), len(A[0]) // m >= n >= 1
	W := cloneMatrix(A)

	// Ut holds U^T (n rows of length m) and Vt holds V^T (n rows of length n) so all
	// Householder accumulations and Golub-Kahan Givens rotations operate on contiguous rows.
	Ut, _ := allocDenseSlab(n, m)
	Vt, _ := allocDenseSlab(n, n)

	s := make([]float64, n)
	e := make([]float64, n)
	work := make([]float64, m+n)
	colBuf := work[:m]
	dots := work[m : m+n]
	flags := make([]uint8, n) // bit 0: hasLeft, bit 1: hasRight

	// Step 1: Householder reduction to upper bidiagonal form B (A = U * B * V^T)
	for k := 0; k < n; k++ {
		// Left Householder on W[k:m, k], staged temporarily in Ut[k][k:m]
		col := Ut[k][k:m]
		for i := k; i < m; i++ {
			col[i-k] = W[i][k]
		}
		sig := vecNorm2(col)
		if sig > 0 {
			alpha := -math.Copysign(sig, col[0])
			if col[0] == 0 {
				alpha = -sig
			}
			col[0] -= alpha
			vn := vecNorm2(col)
			if vn > 0 {
				invVN := 1.0 / vn
				for i := range col {
					col[i] *= invVN
				}
				s[k] = alpha
				flags[k] |= 1
				if k+1 < n {
					dSlice := dots[k+1 : n]
					clear(dSlice)
					for i := k; i < m; i++ {
						daxpyFloat64(dSlice, col[i-k], W[i][k+1:n])
					}
					for idx := range dSlice {
						dSlice[idx] *= -2.0
					}
					for i := k; i < m; i++ {
						daxpyFloat64(W[i][k+1:n], col[i-k], dSlice)
					}
				}
			} else {
				s[k] = W[k][k]
			}
		}

		// Right Householder on W[k, k+1:n], stored in-place in W[k][k+1:n]
		if k < n-2 {
			rSlice := W[k][k+1 : n]
			sigR := vecNorm2(rSlice)
			if sigR > 0 {
				orig0 := rSlice[0]
				alphaR := -math.Copysign(sigR, orig0)
				if orig0 == 0 {
					alphaR = -sigR
				}
				rSlice[0] = orig0 - alphaR
				rn := vecNorm2(rSlice)
				if rn > 0 {
					invRN := 1.0 / rn
					for j := range rSlice {
						rSlice[j] *= invRN
					}
					e[k] = alphaR
					flags[k] |= 2
					for i := k + 1; i < m; i++ {
						wRow := W[i][k+1 : n]
						daxpyFloat64(wRow, -2.0*dotFloat64(wRow, rSlice), rSlice)
					}
				} else {
					e[k] = orig0
				}
			}
		} else if k == n-2 {
			e[n-2] = W[n-2][n-1]
		}
	}
	e[n-1] = 0.0

	// Backward-accumulate Ut = [I_n, 0] * H_{n-1} * ... * H_0
	for k := n - 1; k >= 0; k-- {
		if flags[k]&1 == 0 {
			clear(Ut[k][k:m])
			Ut[k][k] = 1.0
			continue
		}
		u := colBuf[:m-k]
		copy(u, Ut[k][k:m])
		u0 := u[0]
		twoU0 := -2.0 * u0
		ukRow := Ut[k][k:m]
		ukRow[0] = 1.0 + twoU0*u0
		for l := 1; l < len(u); l++ {
			ukRow[l] = twoU0 * u[l]
		}
		for i := k + 1; i < n; i++ {
			rowU := Ut[i][k:m]
			daxpyFloat64(rowU, -2.0*dotFloat64(rowU, u), u)
		}
	}

	// Backward-accumulate Vt = I_n * G_{n-3} * ... * G_0
	Vt[n-1][n-1] = 1.0
	if n >= 2 {
		Vt[n-2][n-2] = 1.0
	}
	for k := n - 3; k >= 0; k-- {
		Vt[k][k] = 1.0
		if flags[k]&2 != 0 {
			rSlice := W[k][k+1 : n]
			for i := k + 1; i < n; i++ {
				vRow := Vt[i][k+1 : n]
				daxpyFloat64(vRow, -2.0*dotFloat64(vRow, rSlice), rSlice)
			}
		}
	}

	// Step 2: Golub-Kahan Implicit Wilkinson-Shift QR Iteration on upper bidiagonal (s, e)
	const tiny = 1e-300
	p := n
	iter := 0
	maxIter := 100 * n
	if maxIter < 200 {
		maxIter = 200
	}

	for p > 0 {
		iter++
		if iter > maxIter {
			return nil, ErrNonConvergence
		}

		var k, kase int
		for k = p - 2; k >= -1; k-- {
			if k == -1 {
				break
			}
			if math.Abs(e[k]) <= tiny+scicompMachEps*(math.Abs(s[k])+math.Abs(s[k+1])) {
				e[k] = 0.0
				break
			}
		}

		if k == p-2 {
			kase = 4
		} else {
			var ks int
			for ks = p - 1; ks >= k; ks-- {
				if ks == k {
					break
				}
				t := 0.0
				if ks != p {
					t += math.Abs(e[ks])
				}
				if ks != k+1 {
					t += math.Abs(e[ks-1])
				}
				if math.Abs(s[ks]) <= tiny+scicompMachEps*t {
					s[ks] = 0.0
					break
				}
			}
			if ks == k {
				kase = 3
			} else if ks == p-1 {
				kase = 1
			} else {
				kase = 2
				k = ks
			}
		}
		k++

		switch kase {
		case 1:
			// Deflate negligible s[p-1]
			f := e[p-2]
			e[p-2] = 0.0
			for j := p - 2; j >= k; j-- {
				t := math.Hypot(s[j], f)
				cs := s[j] / t
				sn := f / t
				s[j] = t
				if j != k {
					f = -sn * e[j-1]
					e[j-1] = cs * e[j-1]
				}
				givensRotRows(Vt[j], Vt[p-1], cs, sn)
			}

		case 2:
			// Split at negligible s[k-1]
			f := e[k-1]
			e[k-1] = 0.0
			for j := k; j < p; j++ {
				t := math.Hypot(s[j], f)
				cs := s[j] / t
				sn := f / t
				s[j] = t
				f = -sn * e[j]
				e[j] = cs * e[j]
				givensRotRows(Ut[j], Ut[k-1], cs, sn)
			}

		case 3:
			// Perform one implicit Wilkinson-shifted Golub-Kahan QR step
			scale := math.Max(math.Max(math.Max(math.Max(
				math.Abs(s[p-1]), math.Abs(s[p-2])), math.Abs(e[p-2])), math.Abs(s[k])), math.Abs(e[k]))
			if scale == 0 {
				p--
				continue
			}
			sp := s[p-1] / scale
			spm1 := s[p-2] / scale
			epm1 := e[p-2] / scale
			sk := s[k] / scale
			ek := e[k] / scale

			b := ((spm1+sp)*(spm1-sp) + epm1*epm1) * 0.5
			c := (sp * epm1) * (sp * epm1)
			shift := 0.0
			if b != 0.0 || c != 0.0 {
				shift = math.Sqrt(b*b + c)
				if b < 0.0 {
					shift = -shift
				}
				shift = c / (b + shift)
			}
			f := (sk+sp)*(sk-sp) + shift
			g := sk * ek

			for j := k; j < p-1; j++ {
				t := math.Hypot(f, g)
				cs := f / t
				sn := g / t
				if j != k {
					e[j-1] = t
				}
				f = cs*s[j] + sn*e[j]
				e[j] = cs*e[j] - sn*s[j]
				g = sn * s[j+1]
				s[j+1] = cs * s[j+1]
				givensRotRows(Vt[j], Vt[j+1], cs, sn)

				t = math.Hypot(f, g)
				cs = f / t
				sn = g / t
				s[j] = t
				f = cs*e[j] + sn*s[j+1]
				s[j+1] = -sn*e[j] + cs*s[j+1]
				g = sn * e[j+1]
				e[j+1] = cs * e[j+1]
				givensRotRows(Ut[j], Ut[j+1], cs, sn)
			}
			e[p-2] = f

		case 4:
			// Make singular value non-negative and sort descending
			if s[k] <= 0.0 {
				if s[k] < 0.0 {
					s[k] = -s[k]
				} else {
					s[k] = 0.0
				}
				vkRow := Vt[k]
				for i := range vkRow {
					vkRow[i] = -vkRow[i]
				}
			}
			for k < n-1 && s[k] < s[k+1] {
				s[k], s[k+1] = s[k+1], s[k]
				Vt[k], Vt[k+1] = Vt[k+1], Vt[k]
				Ut[k], Ut[k+1] = Ut[k+1], Ut[k]
				k++
			}
			p--
		}
	}

	U, _ := allocDenseSlab(m, n)
	transposeBlockedInto(U, Ut)

	ill := true
	if s[0] > 0 && s[n-1] > 0 {
		ill = (s[n-1] / s[0]) < IllConditionedRCondThreshold
	}

	return &SVDDecomposition{
		M:              m,
		N:              n,
		U:              U,
		S:              s,
		Vt:             Vt,
		IllConditioned: ill,
	}, nil
}

// ConditionNumber2 returns sigma_max / sigma_min (or +Inf if rank-deficient).
func (s *SVDDecomposition) ConditionNumber2() float64 {
	if len(s.S) == 0 || s.S[0] == 0 || s.S[len(s.S)-1] == 0 {
		return math.Inf(1)
	}
	return s.S[0] / s.S[len(s.S)-1]
}

// RCond2 returns sigma_min / sigma_max (or 0 if rank-deficient).
func (s *SVDDecomposition) RCond2() float64 {
	if len(s.S) == 0 || s.S[0] == 0 {
		return 0
	}
	return s.S[len(s.S)-1] / s.S[0]
}

// PseudoInverseSolve solves min_x ||x||_2 subject to min ||Ax - b||_2 via truncated SVD
// discarding singular values <= cutoff (defaults to max(m,n)*eps*sigma_max when cutoff <= 0).
func (s *SVDDecomposition) PseudoInverseSolve(b []float64, cutoff float64) ([]float64, float64, int, error) {
	if err := validateVector(b, s.M); err != nil {
		return nil, 0, 0, err
	}
	x := make([]float64, s.N)
	if len(s.S) == 0 || s.S[0] == 0 {
		return x, vecNorm2(b), 0, nil
	}
	if cutoff <= 0 {
		dim := s.M
		if s.N > dim {
			dim = s.N
		}
		cutoff = float64(dim) * scicompMachEps * s.S[0]
	}

	effRank := 0
	for k, sig := range s.S {
		if sig <= cutoff {
			continue
		}
		effRank++
		var utb float64
		for i := 0; i < s.M; i++ {
			utb += s.U[i][k] * b[i]
		}
		coeff := utb / sig
		for j := 0; j < s.N; j++ {
			x[j] += coeff * s.Vt[k][j]
		}
	}
	resNorm, _ := denseRelativeResidual2(s.origA, x, b)
	return x, resNorm, effRank, nil
}

// ============================================================================
// 5. Real Symmetric Eigenvalue Decomposition (Householder Tridiagonal + Implicit QL)
// ============================================================================

// SymmetricEigen holds ascending real eigenvalues Values and orthonormal eigenvector columns Vectors
// such that A * Vectors = Vectors * diag(Values) and Vectors^T * Vectors = I.
type SymmetricEigen struct {
	N       int         `json:"n"`
	Values  []float64   `json:"values"`
	Vectors [][]float64 `json:"vectors"`
}

// EigenSymmetric computes all eigenvalues and orthonormal eigenvectors of a real symmetric matrix
// via Martin-Reinsch-Wilkinson Householder tridiagonalization (`tred2`) and implicit QL shifts (`tql2`).
func EigenSymmetric(A [][]float64) (*SymmetricEigen, error) {
	n, err := validateSquareMatrix(A)
	if err != nil {
		return nil, err
	}
	Z := make([][]float64, n)
	for i := 0; i < n; i++ {
		Z[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			scale := math.Max(1.0, math.Max(math.Abs(A[i][j]), math.Abs(A[j][i])))
			if math.Abs(A[i][j]-A[j][i]) > 1e-12*scale {
				return nil, fmt.Errorf("%w: matrix is not symmetric at [%d][%d]", ErrInvalidDimensions, i, j)
			}
			Z[i][j] = 0.5 * (A[i][j] + A[j][i])
		}
	}

	d := make([]float64, n)
	e := make([]float64, n)
	for j := 0; j < n; j++ {
		d[j] = Z[n-1][j]
	}

	// Householder reduction to symmetric tridiagonal form (`tred2`)
	for i := n - 1; i > 0; i-- {
		scale := 0.0
		h := 0.0
		for k := 0; k < i; k++ {
			scale += math.Abs(d[k])
		}
		if scale == 0.0 {
			e[i] = d[i-1]
			for j := 0; j < i; j++ {
				d[j] = Z[i-1][j]
				Z[i][j] = 0.0
				Z[j][i] = 0.0
			}
		} else {
			for k := 0; k < i; k++ {
				d[k] /= scale
				h += d[k] * d[k]
			}
			f := d[i-1]
			g := math.Sqrt(h)
			if f > 0 {
				g = -g
			}
			e[i] = scale * g
			h -= f * g
			d[i-1] = f - g
			for j := 0; j < i; j++ {
				e[j] = 0.0
			}
			for j := 0; j < i; j++ {
				f = d[j]
				Z[j][i] = f
				g = e[j] + Z[j][j]*f
				for k := j + 1; k <= i-1; k++ {
					g += Z[k][j] * d[k]
					e[k] += Z[k][j] * f
				}
				e[j] = g
			}
			f = 0.0
			for j := 0; j < i; j++ {
				e[j] /= h
				f += e[j] * d[j]
			}
			hh := f / (h + h)
			for j := 0; j < i; j++ {
				e[j] -= hh * d[j]
			}
			for j := 0; j < i; j++ {
				f = d[j]
				g = e[j]
				for k := j; k <= i-1; k++ {
					Z[k][j] -= f*e[k] + g*d[k]
				}
				d[j] = Z[i-1][j]
				Z[i][j] = 0.0
			}
		}
		d[i] = h
	}

	// Accumulate orthogonal Householder transformations into Z
	for i := 0; i < n-1; i++ {
		Z[n-1][i] = Z[i][i]
		Z[i][i] = 1.0
		h := d[i+1]
		if h != 0.0 {
			for k := 0; k <= i; k++ {
				d[k] = Z[k][i+1] / h
			}
			for j := 0; j <= i; j++ {
				g := 0.0
				for k := 0; k <= i; k++ {
					g += Z[k][i+1] * Z[k][j]
				}
				for k := 0; k <= i; k++ {
					Z[k][j] -= g * d[k]
				}
			}
		}
		for k := 0; k <= i; k++ {
			Z[k][i+1] = 0.0
		}
	}
	for j := 0; j < n; j++ {
		d[j] = Z[n-1][j]
		Z[n-1][j] = 0.0
	}
	Z[n-1][n-1] = 1.0
	e[0] = 0.0

	// Implicit Wilkinson-shifted QL algorithm (`tql2`)
	for i := 1; i < n; i++ {
		e[i-1] = e[i]
	}
	e[n-1] = 0.0

	for l := 0; l < n; l++ {
		iter := 0
		for {
			m := l
			for m < n-1 {
				dd := math.Abs(d[m]) + math.Abs(d[m+1])
				if math.Abs(e[m]) <= scicompMachEps*dd+1e-300 {
					break
				}
				m++
			}
			if m == l {
				break
			}
			iter++
			if iter > 100 {
				return nil, ErrNonConvergence
			}
			g := (d[l+1] - d[l]) / (2.0 * e[l])
			r := math.Hypot(g, 1.0)
			if g >= 0 {
				g = d[m] - d[l] + e[l]/(g+r)
			} else {
				g = d[m] - d[l] + e[l]/(g-r)
			}
			s, c, p := 1.0, 1.0, 0.0
			underflow := false
			for i := m - 1; i >= l; i-- {
				f := s * e[i]
				b := c * e[i]
				r = math.Hypot(f, g)
				e[i+1] = r
				if r == 0.0 {
					d[i+1] -= p
					e[m] = 0.0
					underflow = true
					break
				}
				s = f / r
				c = g / r
				g = d[i+1] - p
				r = (d[i]-g)*s + 2.0*c*b
				p = s * r
				d[i+1] = g + p
				g = c*r - b
				for k := 0; k < n; k++ {
					fZ := Z[k][i+1]
					Z[k][i+1] = s*Z[k][i] + c*fZ
					Z[k][i] = c*Z[k][i] - s*fZ
				}
			}
			if !underflow {
				d[l] -= p
				e[l] = g
				e[m] = 0.0
			}
		}
	}

	// Sort eigenvalues ascending and reorder eigenvector columns accordingly
	ord := make([]int, n)
	for i := range ord {
		ord[i] = i
	}
	sort.Slice(ord, func(a, b int) bool { return d[ord[a]] < d[ord[b]] })

	vals := make([]float64, n)
	vecs := make([][]float64, n)
	for i := 0; i < n; i++ {
		vecs[i] = make([]float64, n)
	}
	for k, old := range ord {
		vals[k] = d[old]
		for i := 0; i < n; i++ {
			vecs[i][k] = Z[i][old]
		}
	}

	return &SymmetricEigen{
		N:       n,
		Values:  vals,
		Vectors: vecs,
	}, nil
}

// ============================================================================
// 6. Compressed Sparse Row (CSR) Matrices & Jacobi-Preconditioned Krylov Solvers
// ============================================================================

// CSRMatrix stores a sparse m x n matrix in Compressed Sparse Row format.
type CSRMatrix struct {
	Rows   int       `json:"rows"`
	Cols   int       `json:"cols"`
	RowPtr []int     `json:"row_ptr"`
	ColIdx []int     `json:"col_idx"`
	Values []float64 `json:"values"`
}

// NewCSRMatrix validates and constructs a CSRMatrix from row pointers, column indices, and non-zero values.
func NewCSRMatrix(rows, cols int, rowPtr, colIdx []int, values []float64) (*CSRMatrix, error) {
	if rows < 1 || cols < 1 {
		return nil, ErrInvalidDimensions
	}
	if rows > MaxMatrixDim || cols > MaxMatrixDim {
		return nil, ErrDimensionExceedsMax
	}
	if len(rowPtr) != rows+1 || rowPtr[0] != 0 || len(colIdx) != len(values) || rowPtr[rows] != len(values) {
		return nil, ErrInvalidDimensions
	}
	for r := 0; r < rows; r++ {
		if rowPtr[r] < 0 || rowPtr[r+1] < rowPtr[r] {
			return nil, ErrInvalidDimensions
		}
		for k := rowPtr[r]; k < rowPtr[r+1]; k++ {
			c := colIdx[k]
			if c < 0 || c >= cols {
				return nil, fmt.Errorf("%w: colIdx[%d]=%d out of [0,%d)", ErrInvalidDimensions, k, c, cols)
			}
			v := values[k]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("%w at nz %d", ErrNonFiniteInput, k)
			}
		}
	}
	rp := append([]int(nil), rowPtr...)
	ci := append([]int(nil), colIdx...)
	vs := append([]float64(nil), values...)
	return &CSRMatrix{
		Rows:   rows,
		Cols:   cols,
		RowPtr: rp,
		ColIdx: ci,
		Values: vs,
	}, nil
}

// DenseToCSR converts a dense 2D matrix into CSR format, dropping entries with |A[i][j]| <= dropTol.
func DenseToCSR(A [][]float64, dropTol float64) (*CSRMatrix, error) {
	m, n, err := validateDenseMatrix(A)
	if err != nil {
		return nil, err
	}
	rowPtr := make([]int, m+1)
	var colIdx []int
	var values []float64
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			v := A[i][j]
			if math.Abs(v) > dropTol {
				colIdx = append(colIdx, j)
				values = append(values, v)
			}
		}
		rowPtr[i+1] = len(values)
	}
	return NewCSRMatrix(m, n, rowPtr, colIdx, values)
}

// MatVec computes y = A * x for a CSRMatrix.
func (m *CSRMatrix) MatVec(x []float64) ([]float64, error) {
	if m == nil {
		return nil, ErrInvalidDimensions
	}
	if err := validateVector(x, m.Cols); err != nil {
		return nil, err
	}
	y := make([]float64, m.Rows)
	m.matVecInto(x, y)
	return y, nil
}

func (m *CSRMatrix) matVecInto(x, y []float64) {
	for i := 0; i < m.Rows; i++ {
		var s float64
		start, end := m.RowPtr[i], m.RowPtr[i+1]
		for k := start; k < end; k++ {
			s += m.Values[k] * x[m.ColIdx[k]]
		}
		y[i] = s
	}
}

// Transpose returns B = A^T as a new CSRMatrix.
func (m *CSRMatrix) Transpose() *CSRMatrix {
	nnz := len(m.Values)
	tRowPtr := make([]int, m.Cols+1)
	for _, c := range m.ColIdx {
		tRowPtr[c+1]++
	}
	for c := 0; c < m.Cols; c++ {
		tRowPtr[c+1] += tRowPtr[c]
	}
	cursor := append([]int(nil), tRowPtr[:m.Cols]...)
	tColIdx := make([]int, nnz)
	tValues := make([]float64, nnz)
	for r := 0; r < m.Rows; r++ {
		for k := m.RowPtr[r]; k < m.RowPtr[r+1]; k++ {
			c := m.ColIdx[k]
			pos := cursor[c]
			tColIdx[pos] = r
			tValues[pos] = m.Values[k]
			cursor[c]++
		}
	}
	return &CSRMatrix{
		Rows:   m.Cols,
		Cols:   m.Rows,
		RowPtr: tRowPtr,
		ColIdx: tColIdx,
		Values: tValues,
	}
}

func (m *CSRMatrix) extractDiagonal() []float64 {
	n := m.Rows
	if m.Cols < n {
		n = m.Cols
	}
	diag := make([]float64, n)
	for r := 0; r < n; r++ {
		for k := m.RowPtr[r]; k < m.RowPtr[r+1]; k++ {
			if m.ColIdx[k] == r {
				diag[r] += m.Values[k]
			}
		}
	}
	return diag
}

// SparseSolverOptions configures Krylov iterative sparse linear solvers.
type SparseSolverOptions struct {
	Tol     float64 `json:"tol,omitempty"`
	MaxIter int     `json:"max_iter,omitempty"`
}

// SparseSolveResult reports the iterative Krylov solution vector, iteration count, and exact relative residual.
type SparseSolveResult struct {
	X                []float64 `json:"x"`
	Iterations       int       `json:"iterations"`
	RelativeResidual float64   `json:"relative_residual"`
	Converged        bool      `json:"converged"`
}

func dotVec(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

// SolveSparseCG solves symmetric positive-definite sparse system A x = b using Jacobi-preconditioned
// Conjugate Gradient (PCG).
func SolveSparseCG(A *CSRMatrix, b []float64, opts SparseSolverOptions) (SparseSolveResult, error) {
	if A == nil || A.Rows != A.Cols {
		return SparseSolveResult{}, ErrInvalidDimensions
	}
	n := A.Rows
	if err := validateVector(b, n); err != nil {
		return SparseSolveResult{}, err
	}
	diag := A.extractDiagonal()
	invDiag := make([]float64, n)
	for i, d := range diag {
		if d <= 0 {
			return SparseSolveResult{}, ErrNotPositiveDefinite
		}
		invDiag[i] = 1.0 / d
	}

	tol := opts.Tol
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := opts.MaxIter
	if maxIter <= 0 {
		maxIter = 4 * n
		if maxIter < 200 {
			maxIter = 200
		}
	}

	x := make([]float64, n)
	bNorm := vecNorm2(b)
	if bNorm == 0 {
		return SparseSolveResult{X: x, Converged: true}, nil
	}

	r := append([]float64(nil), b...)
	z := make([]float64, n)
	p := make([]float64, n)
	ap := make([]float64, n)
	for i := 0; i < n; i++ {
		z[i] = invDiag[i] * r[i]
		p[i] = z[i]
	}
	rz := dotVec(r, z)

	for iter := 1; iter <= maxIter; iter++ {
		A.matVecInto(p, ap)
		pAp := dotVec(p, ap)
		if pAp <= 0 || math.IsNaN(pAp) {
			return SparseSolveResult{}, ErrNotPositiveDefinite
		}
		alpha := rz / pAp
		for i := 0; i < n; i++ {
			x[i] += alpha * p[i]
			r[i] -= alpha * ap[i]
		}
		relRes := vecNorm2(r) / bNorm
		if relRes <= tol {
			// Verify true residual r_true = b - A*x
			A.matVecInto(x, ap)
			for i := 0; i < n; i++ {
				r[i] = b[i] - ap[i]
			}
			trueRel := vecNorm2(r) / bNorm
			if trueRel <= tol {
				return SparseSolveResult{
					X:                x,
					Iterations:       iter,
					RelativeResidual: trueRel,
					Converged:        true,
				}, nil
			}
		}
		for i := 0; i < n; i++ {
			z[i] = invDiag[i] * r[i]
		}
		rzNew := dotVec(r, z)
		beta := rzNew / rz
		rz = rzNew
		for i := 0; i < n; i++ {
			p[i] = z[i] + beta*p[i]
		}
	}

	A.matVecInto(x, ap)
	for i := 0; i < n; i++ {
		r[i] = b[i] - ap[i]
	}
	return SparseSolveResult{
		X:                x,
		Iterations:       maxIter,
		RelativeResidual: vecNorm2(r) / bNorm,
		Converged:        false,
	}, ErrNonConvergence
}

// SolveSparseBiCGSTAB solves general non-symmetric square sparse system A x = b using right
// Jacobi-preconditioned BiCGSTAB (van der Vorst 1992).
func SolveSparseBiCGSTAB(A *CSRMatrix, b []float64, opts SparseSolverOptions) (SparseSolveResult, error) {
	if A == nil || A.Rows != A.Cols {
		return SparseSolveResult{}, ErrInvalidDimensions
	}
	n := A.Rows
	if err := validateVector(b, n); err != nil {
		return SparseSolveResult{}, err
	}
	diag := A.extractDiagonal()
	invDiag := make([]float64, n)
	for i, d := range diag {
		if math.Abs(d) > 1e-30 {
			invDiag[i] = 1.0 / d
		} else {
			invDiag[i] = 1.0
		}
	}

	tol := opts.Tol
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := opts.MaxIter
	if maxIter <= 0 {
		maxIter = 6 * n
		if maxIter < 300 {
			maxIter = 300
		}
	}

	x := make([]float64, n)
	bNorm := vecNorm2(b)
	if bNorm == 0 {
		return SparseSolveResult{X: x, Converged: true}, nil
	}

	r := append([]float64(nil), b...)
	rHat := make([]float64, n)
	for i := 0; i < n; i++ {
		// Deterministic non-orthogonal shadow residual to prevent accidental rHat^T r == 0 breakdown
		rHat[i] = r[i] + 1e-3*bNorm*math.Sin(float64(i+1)*1.37)
	}
	p := make([]float64, n)
	v := make([]float64, n)
	y := make([]float64, n)
	z := make([]float64, n)
	s := make([]float64, n)
	tVec := make([]float64, n)

	rhoPrev := 1.0
	alpha := 1.0
	omega := 1.0

	trueRelRes := func() float64 {
		A.matVecInto(x, tVec)
		for i := 0; i < n; i++ {
			tVec[i] = b[i] - tVec[i]
		}
		return vecNorm2(tVec) / bNorm
	}

	for iter := 1; iter <= maxIter; iter++ {
		rho := dotVec(rHat, r)
		if math.Abs(rho) <= 1e-300 {
			return SparseSolveResult{X: x, Iterations: iter, RelativeResidual: trueRelRes()}, ErrNonConvergence
		}
		if iter == 1 {
			copy(p, r)
		} else {
			if math.Abs(omega) <= 1e-300 {
				return SparseSolveResult{X: x, Iterations: iter, RelativeResidual: trueRelRes()}, ErrNonConvergence
			}
			beta := (rho / rhoPrev) * (alpha / omega)
			for i := 0; i < n; i++ {
				p[i] = r[i] + beta*(p[i]-omega*v[i])
			}
		}
		for i := 0; i < n; i++ {
			y[i] = invDiag[i] * p[i]
		}
		A.matVecInto(y, v)
		rHatV := dotVec(rHat, v)
		if math.Abs(rHatV) <= 1e-300 {
			return SparseSolveResult{X: x, Iterations: iter, RelativeResidual: trueRelRes()}, ErrNonConvergence
		}
		alpha = rho / rHatV
		for i := 0; i < n; i++ {
			s[i] = r[i] - alpha*v[i]
		}
		if vecNorm2(s)/bNorm <= tol {
			for i := 0; i < n; i++ {
				x[i] += alpha * y[i]
			}
			tr := trueRelRes()
			if tr <= tol {
				return SparseSolveResult{
					X:                x,
					Iterations:       iter,
					RelativeResidual: tr,
					Converged:        true,
				}, nil
			}
		}

		for i := 0; i < n; i++ {
			z[i] = invDiag[i] * s[i]
		}
		A.matVecInto(z, tVec)
		tt := dotVec(tVec, tVec)
		if tt <= 1e-300 {
			omega = 0
		} else {
			omega = dotVec(tVec, s) / tt
		}
		for i := 0; i < n; i++ {
			x[i] += alpha*y[i] + omega*z[i]
			r[i] = s[i] - omega*tVec[i]
		}

		if vecNorm2(r)/bNorm <= tol {
			tr := trueRelRes()
			if tr <= tol {
				return SparseSolveResult{
					X:                x,
					Iterations:       iter,
					RelativeResidual: tr,
					Converged:        true,
				}, nil
			}
		}
		rhoPrev = rho
	}

	return SparseSolveResult{
		X:                x,
		Iterations:       maxIter,
		RelativeResidual: trueRelRes(),
		Converged:        false,
	}, ErrNonConvergence
}
