package mehrotra

import (
	"fmt"
	"math"
	"sort"
)

// SDPRequest specifies a standard-form Primal-Dual Semidefinite Program over the symmetric
// positive-semidefinite matrix cone S^n_+ (or a direct sum of diagonal PSD blocks when Blocks is set):
//
//	Primal: minimize    <C, X>
//	        subject to  <A_i, X> = b_i  (i = 1..m),  X >=_PSD 0
//
//	Dual:   maximize    b^T y
//	        subject to  Z = C - sum_{i=1}^m y_i A_i >=_PSD 0
//
// where <U, V> = tr(U^T V) = sum_{p,q} U_{pq} V_{pq}.
type SDPRequest struct {
	C             [][]float64   `json:"c"`                        // n x n symmetric objective matrix
	A             [][][]float64 `json:"a"`                        // m symmetric n x n constraint matrices A_i
	B             []float64     `json:"b"`                        // m equality RHS scalars b_i
	Blocks        []int         `json:"blocks,omitempty"`         // optional block sizes summing to n (defaults to []int{n})
	MaxIterations int           `json:"max_iterations,omitempty"` // default 100
	Tolerance     float64       `json:"tolerance,omitempty"`      // default 1e-9
}

// SDPResult reports the optimal primal-dual SDP triple (X*, y*, Z*), spectral margins,
// primal/dual residuals, and formal KKT / zero-duality-gap certificates.
type SDPResult struct {
	Dimension              int         `json:"dimension"`
	NumConstraints         int         `json:"num_constraints"`
	Blocks                 []int       `json:"blocks"`
	PrimalX                [][]float64 `json:"primal_x"`
	DualY                  []float64   `json:"dual_y"`
	DualSlackZ             [][]float64 `json:"dual_slack_z"`
	PrimalObjective        float64     `json:"primal_objective"`
	DualObjective          float64     `json:"dual_objective"`
	DualityGapAbs          float64     `json:"duality_gap_abs"`
	ComplementarityMu      float64     `json:"complementarity_mu"`
	PrimalResidualInf      float64     `json:"primal_residual_inf"`
	DualResidualFrobenius  float64     `json:"dual_residual_frobenius"`
	MinEigX                float64     `json:"min_eig_x"`
	MinEigZ                float64     `json:"min_eig_z"`
	Iterations             int         `json:"iterations"`
	PrimalFeasible         bool        `json:"primal_feasible"`
	DualFeasible           bool        `json:"dual_feasible"`
	PSDVerified            bool        `json:"psd_verified"`
	ZeroDualityGapVerified bool        `json:"zero_duality_gap_verified"`
}

type sdpSparseEntry struct {
	r, c int
	val  float64
}

func allocMatrix(n int) [][]float64 {
	m := make([][]float64, n)
	buf := make([]float64, n*n)
	for i := 0; i < n; i++ {
		m[i] = buf[i*n : (i+1)*n]
	}
	return m
}

func cloneMatrix(src [][]float64) [][]float64 {
	n := len(src)
	dst := allocMatrix(n)
	for i := 0; i < n; i++ {
		copy(dst[i], src[i])
	}
	return dst
}

func validateSymmetricMatrix(m [][]float64, n int) bool {
	if len(m) != n {
		return false
	}
	for i := 0; i < n; i++ {
		if len(m[i]) != n {
			return false
		}
	}
	for i := 0; i < n; i++ {
		for j := i; j < n; j++ {
			vij := m[i][j]
			vji := m[j][i]
			if math.IsNaN(vij) || math.IsInf(vij, 0) || math.IsNaN(vji) || math.IsInf(vji, 0) {
				return false
			}
			scale := 1.0 + math.Max(math.Abs(vij), math.Abs(vji))
			if math.Abs(vij-vji) > 1e-8*scale {
				return false
			}
		}
	}
	return true
}

func projectBlockSym(src [][]float64, offsets, sizes []int) [][]float64 {
	n := len(src)
	out := allocMatrix(n)
	for b := range sizes {
		off := offsets[b]
		sz := sizes[b]
		for i := 0; i < sz; i++ {
			for j := i; j < sz; j++ {
				avg := 0.5 * (src[off+i][off+j] + src[off+j][off+i])
				out[off+i][off+j] = avg
				out[off+j][off+i] = avg
			}
		}
	}
	return out
}

func extractSparseEntries(m [][]float64, offsets, sizes []int) []sdpSparseEntry {
	var out []sdpSparseEntry
	for b := range sizes {
		off := offsets[b]
		sz := sizes[b]
		for i := 0; i < sz; i++ {
			for j := 0; j < sz; j++ {
				v := m[off+i][off+j]
				if math.Abs(v) > 1e-16 {
					out = append(out, sdpSparseEntry{r: off + i, c: off + j, val: v})
				}
			}
		}
	}
	return out
}

func matInner(u, v [][]float64, offsets, sizes []int) float64 {
	var sum float64
	for b := range sizes {
		off := offsets[b]
		sz := sizes[b]
		for i := 0; i < sz; i++ {
			ui := u[off+i]
			vi := v[off+i]
			for j := 0; j < sz; j++ {
				sum += ui[off+j] * vi[off+j]
			}
		}
	}
	return sum
}

func sparseMatInner(entries []sdpSparseEntry, m [][]float64) float64 {
	var sum float64
	for _, e := range entries {
		sum += e.val * m[e.r][e.c]
	}
	return sum
}

func frobNormBlocks(m [][]float64, offsets, sizes []int) float64 {
	return math.Sqrt(math.Max(0, matInner(m, m, offsets, sizes)))
}

func blockMatMul(a, b [][]float64, offsets, sizes []int) [][]float64 {
	n := len(a)
	out := allocMatrix(n)
	for blk := range sizes {
		off := offsets[blk]
		sz := sizes[blk]
		for i := 0; i < sz; i++ {
			ai := a[off+i]
			oi := out[off+i]
			for k := 0; k < sz; k++ {
				aik := ai[off+k]
				if aik == 0 {
					continue
				}
				bk := b[off+k]
				for j := 0; j < sz; j++ {
					oi[off+j] += aik * bk[off+j]
				}
			}
		}
	}
	return out
}

// blockSparseSandwich computes X * A_sparse * ZInv exploiting the sparsity of A_sparse.
func blockSparseSandwich(x [][]float64, aEntries []sdpSparseEntry, zInv [][]float64, offsets, sizes, blockOf []int) [][]float64 {
	n := len(x)
	// First form tmp = A_sparse * ZInv within blocks.
	tmp := allocMatrix(n)
	rowUsed := make([]bool, n)
	for _, e := range aEntries {
		blk := blockOf[e.r]
		off := offsets[blk]
		sz := sizes[blk]
		tr := tmp[e.r]
		zc := zInv[e.c]
		val := e.val
		rowUsed[e.r] = true
		for j := 0; j < sz; j++ {
			tr[off+j] += val * zc[off+j]
		}
	}
	out := allocMatrix(n)
	for blk := range sizes {
		off := offsets[blk]
		sz := sizes[blk]
		for k := 0; k < sz; k++ {
			if !rowUsed[off+k] {
				continue
			}
			tk := tmp[off+k]
			for i := 0; i < sz; i++ {
				xik := x[off+i][off+k]
				if xik == 0 {
					continue
				}
				oi := out[off+i]
				for j := 0; j < sz; j++ {
					oi[off+j] += xik * tk[off+j]
				}
			}
		}
	}
	return out
}

func blockCholesky(m [][]float64, offsets, sizes []int, reg float64) ([][]float64, bool) {
	n := len(m)
	l := allocMatrix(n)
	for blk := range sizes {
		off := offsets[blk]
		sz := sizes[blk]
		for i := 0; i < sz; i++ {
			for j := 0; j <= i; j++ {
				sum := m[off+i][off+j]
				if i == j {
					sum += reg
				}
				for p := 0; p < j; p++ {
					sum -= l[off+i][off+p] * l[off+j][off+p]
				}
				if i == j {
					if sum <= 1e-30 || math.IsNaN(sum) || math.IsInf(sum, 0) {
						return nil, false
					}
					l[off+i][off+j] = math.Sqrt(sum)
				} else {
					l[off+i][off+j] = sum / l[off+j][off+j]
				}
			}
		}
	}
	return l, true
}

func blockInvFromCholesky(l [][]float64, offsets, sizes []int) [][]float64 {
	n := len(l)
	inv := allocMatrix(n)
	for blk := range sizes {
		off := offsets[blk]
		sz := sizes[blk]
		if sz == 1 {
			d := l[off][off]
			inv[off][off] = 1.0 / (d * d)
			continue
		}
		// Compute L_blk^{-1} (lower triangular) first.
		linv := allocMatrix(sz)
		for i := 0; i < sz; i++ {
			linv[i][i] = 1.0 / l[off+i][off+i]
			for j := 0; j < i; j++ {
				var sum float64
				for p := j; p < i; p++ {
					sum += l[off+i][off+p] * linv[p][j]
				}
				linv[i][j] = -sum / l[off+i][off+i]
			}
		}
		// M_blk^{-1} = L_blk^{-T} L_blk^{-1}.
		for i := 0; i < sz; i++ {
			for j := 0; j <= i; j++ {
				var sum float64
				for p := i; p < sz; p++ {
					sum += linv[p][i] * linv[p][j]
				}
				inv[off+i][off+j] = sum
				inv[off+j][off+i] = sum
			}
		}
	}
	return inv
}

// SymmetricJacobiEigen computes the full eigenvalue decomposition A = V * diag(eigenvalues) * V^T
// of a real symmetric n x n matrix using cyclic Jacobi Givens rotations with Rutishauser's tangent
// updates. Eigenvalues (and corresponding columns of V) are returned sorted in ascending order.
func SymmetricJacobiEigen(a [][]float64) ([]float64, [][]float64, error) {
	n := len(a)
	if n == 0 || !validateSymmetricMatrix(a, n) {
		return nil, nil, ErrInvalidProgram
	}
	d := allocMatrix(n)
	v := allocMatrix(n)
	var scale float64
	for i := 0; i < n; i++ {
		v[i][i] = 1.0
		for j := i; j < n; j++ {
			avg := 0.5 * (a[i][j] + a[j][i])
			d[i][j] = avg
			d[j][i] = avg
			if math.Abs(avg) > scale {
				scale = math.Abs(avg)
			}
		}
	}
	if n == 1 {
		return []float64{d[0][0]}, v, nil
	}
	eps := 1e-15 * (1.0 + scale)
	const maxSweeps = 80
	for sweep := 0; sweep < maxSweeps; sweep++ {
		var maxOff float64
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				if absPQ := math.Abs(d[p][q]); absPQ > maxOff {
					maxOff = absPQ
				}
			}
		}
		if maxOff <= eps {
			break
		}
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				apq := d[p][q]
				if math.Abs(apq) <= 1e-16*(math.Abs(d[p][p])+math.Abs(d[q][q])) && sweep >= 3 {
					d[p][q] = 0
					d[q][p] = 0
					continue
				}
				if apq == 0 {
					continue
				}
				tau := (d[q][q] - d[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Hypot(1.0, tau))
				} else {
					t = -1.0 / (-tau + math.Hypot(1.0, tau))
				}
				c := 1.0 / math.Hypot(1.0, t)
				s := t * c

				d[p][p] -= t * apq
				d[q][q] += t * apq
				d[p][q] = 0
				d[q][p] = 0

				for r := 0; r < n; r++ {
					if r == p || r == q {
						continue
					}
					drp := d[r][p]
					drq := d[r][q]
					newRP := c*drp - s*drq
					newRQ := s*drp + c*drq
					d[r][p] = newRP
					d[p][r] = newRP
					d[r][q] = newRQ
					d[q][r] = newRQ
				}
				for r := 0; r < n; r++ {
					vrp := v[r][p]
					vrq := v[r][q]
					v[r][p] = c*vrp - s*vrq
					v[r][q] = s*vrp + c*vrq
				}
			}
		}
	}

	order := make([]int, n)
	for i := 0; i < n; i++ {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		return d[order[i]][order[i]] < d[order[j]][order[j]]
	})
	eigs := make([]float64, n)
	vSorted := allocMatrix(n)
	for col, srcCol := range order {
		eigs[col] = d[srcCol][srcCol]
		for row := 0; row < n; row++ {
			vSorted[row][col] = v[row][srcCol]
		}
	}
	return eigs, vSorted, nil
}

func blockMinMaxEigenvalues(m [][]float64, offsets, sizes []int) (float64, float64) {
	minEig := math.Inf(1)
	maxEig := math.Inf(-1)
	for blk := range sizes {
		off := offsets[blk]
		sz := sizes[blk]
		if sz == 1 {
			val := m[off][off]
			if val < minEig {
				minEig = val
			}
			if val > maxEig {
				maxEig = val
			}
			continue
		}
		sub := allocMatrix(sz)
		for i := 0; i < sz; i++ {
			copy(sub[i], m[off+i][off:off+sz])
		}
		eigs, _, err := SymmetricJacobiEigen(sub)
		if err != nil || len(eigs) == 0 {
			continue
		}
		if eigs[0] < minEig {
			minEig = eigs[0]
		}
		if eigs[len(eigs)-1] > maxEig {
			maxEig = eigs[len(eigs)-1]
		}
	}
	return minEig, maxEig
}

// blockMaxStepToPSDBoundary computes the exact maximum step alpha in [0, 1] such that
// M + alpha * dM >=_PSD 0 using the congruence transformation L^{-1} dM L^{-T} (where M = L L^T).
func blockMaxStepToPSDBoundary(m, cholL, dm [][]float64, offsets, sizes []int) float64 {
	alpha := 1.0
	for blk := range sizes {
		off := offsets[blk]
		sz := sizes[blk]
		if sz == 1 {
			dv := dm[off][off]
			if dv < -1e-30 {
				cand := -m[off][off] / dv
				if cand < alpha {
					alpha = cand
				}
			}
			continue
		}
		// Compute Y = L_blk^{-1} dM_blk via forward substitution on each column.
		y := allocMatrix(sz)
		for col := 0; col < sz; col++ {
			for row := 0; row < sz; row++ {
				sum := dm[off+row][off+col]
				for p := 0; p < row; p++ {
					sum -= cholL[off+row][off+p] * y[p][col]
				}
				y[row][col] = sum / cholL[off+row][off+row]
			}
		}
		// Compute S = Y L_blk^{-T} <=> S^T = L_blk^{-1} Y^T; since S is symmetric, forward-solve rows of Y.
		s := allocMatrix(sz)
		for row := 0; row < sz; row++ {
			for col := 0; col < sz; col++ {
				sum := y[row][col]
				for p := 0; p < col; p++ {
					sum -= cholL[off+col][off+p] * s[row][p]
				}
				s[row][col] = sum / cholL[off+col][off+col]
			}
		}
		for i := 0; i < sz; i++ {
			for j := i + 1; j < sz; j++ {
				avg := 0.5 * (s[i][j] + s[j][i])
				s[i][j] = avg
				s[j][i] = avg
			}
		}
		eigs, _, err := SymmetricJacobiEigen(s)
		if err != nil || len(eigs) == 0 {
			return 0
		}
		minLam := eigs[0]
		if minLam < -1e-15 {
			cand := -1.0 / minLam
			if cand < alpha {
				alpha = cand
			}
		}
	}
	if alpha < 0 {
		return 0
	}
	return alpha
}

func gaussianSolvePartialPivot(mat [][]float64, rhs []float64, reg float64) ([]float64, bool) {
	n := len(rhs)
	if n == 0 {
		return nil, true
	}
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		row := make([]float64, n+1)
		copy(row, mat[i])
		row[i] += reg
		row[n] = rhs[i]
		aug[i] = row
	}
	for col := 0; col < n; col++ {
		piv := col
		maxVal := math.Abs(aug[col][col])
		for r := col + 1; r < n; r++ {
			if v := math.Abs(aug[r][col]); v > maxVal {
				maxVal = v
				piv = r
			}
		}
		if maxVal <= 1e-30 || math.IsNaN(maxVal) {
			return nil, false
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		diag := aug[col][col]
		for r := col + 1; r < n; r++ {
			factor := aug[r][col] / diag
			if factor == 0 {
				continue
			}
			for c := col; c <= n; c++ {
				aug[r][c] -= factor * aug[col][c]
			}
		}
	}
	sol := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		sum := aug[i][n]
		for j := i + 1; j < n; j++ {
			sum -= aug[i][j] * sol[j]
		}
		sol[i] = sum / aug[i][i]
	}
	return sol, true
}

func buildSchurSolver(mMat [][]float64) (func(rhs []float64) []float64, bool) {
	m := len(mMat)
	if m == 0 {
		return func([]float64) []float64 { return nil }, true
	}
	var tr float64
	for i := 0; i < m; i++ {
		tr += math.Abs(mMat[i][i])
	}
	scale := math.Max(1.0, tr/float64(m))

	for _, relReg := range []float64{0, 1e-14, 1e-12, 1e-10, 1e-8, 1e-6} {
		reg := relReg * scale
		if chol, ok := choleskyFactor(mMat, reg); ok {
			return func(rhs []float64) []float64 {
				sol := choleskySolve(chol, rhs)
				// One step of iterative refinement against mMat + reg*I (or exact mMat when reg <= 1e-11*scale).
				refReg := 0.0
				if reg > 1e-10*scale {
					refReg = reg
				}
				res := make([]float64, m)
				for i := 0; i < m; i++ {
					acc := rhs[i] - refReg*sol[i]
					row := mMat[i]
					for j := 0; j < m; j++ {
						acc -= row[j] * sol[j]
					}
					res[i] = acc
				}
				corr := choleskySolve(chol, res)
				var corrNorm, solNorm float64
				for i := 0; i < m; i++ {
					corrNorm += corr[i] * corr[i]
					solNorm += sol[i] * sol[i]
				}
				if corrNorm <= 0.25*(1.0+solNorm) {
					for i := 0; i < m; i++ {
						sol[i] += corr[i]
					}
				}
				return sol
			}, true
		}
	}

	for _, relReg := range []float64{1e-11, 1e-8, 1e-6} {
		reg := relReg * scale
		if _, ok := gaussianSolvePartialPivot(mMat, make([]float64, m), reg); ok {
			return func(rhs []float64) []float64 {
				sol, okSolve := gaussianSolvePartialPivot(mMat, rhs, reg)
				if !okSolve {
					return make([]float64, m)
				}
				return sol
			}, true
		}
	}
	return nil, false
}

// SolveSDP solves a standard-form Semidefinite Program via the Helmberg-Rendl-Vanderbei-Wolkowicz
// / Kojima-Shindoh-Hara / Monteiro (HRVW/HKM) Mehrotra Predictor-Corrector Primal-Dual
// Path-Following Interior-Point method, preserving strict X >_PSD 0 and Z >_PSD 0 at every step.
func SolveSDP(req SDPRequest) (SDPResult, error) {
	n := len(req.C)
	mOrig := len(req.A)
	if n == 0 || mOrig == 0 || len(req.B) != mOrig {
		return SDPResult{}, ErrInvalidProgram
	}
	if !validateSymmetricMatrix(req.C, n) {
		return SDPResult{}, ErrInvalidProgram
	}
	for i := 0; i < mOrig; i++ {
		if math.IsNaN(req.B[i]) || math.IsInf(req.B[i], 0) {
			return SDPResult{}, ErrInvalidProgram
		}
		if !validateSymmetricMatrix(req.A[i], n) {
			return SDPResult{}, ErrInvalidProgram
		}
	}

	blocks := make([]int, len(req.Blocks))
	if len(req.Blocks) == 0 {
		blocks = []int{n}
	} else {
		copy(blocks, req.Blocks)
		var sum int
		for _, sz := range blocks {
			if sz <= 0 {
				return SDPResult{}, ErrInvalidProgram
			}
			sum += sz
		}
		if sum != n {
			return SDPResult{}, fmt.Errorf("%w: sum(Blocks)=%d does not match matrix dimension %d", ErrInvalidProgram, sum, n)
		}
	}
	offsets := make([]int, len(blocks))
	blockOf := make([]int, n)
	var curOff int
	for bIdx, sz := range blocks {
		offsets[bIdx] = curOff
		for k := 0; k < sz; k++ {
			blockOf[curOff+k] = bIdx
		}
		curOff += sz
	}

	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 100
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-9
	}

	cMat := projectBlockSym(req.C, offsets, blocks)

	// Filter out identically zero constraint matrices after verifying RHS consistency.
	activeOrigIdx := make([]int, 0, mOrig)
	aMats := make([][][]float64, 0, mOrig)
	aSparse := make([][]sdpSparseEntry, 0, mOrig)
	bVec := make([]float64, 0, mOrig)
	var sumAFrobSq float64

	for i := 0; i < mOrig; i++ {
		ai := projectBlockSym(req.A[i], offsets, blocks)
		nrm := frobNormBlocks(ai, offsets, blocks)
		if nrm <= 1e-15 {
			if math.Abs(req.B[i]) > math.Max(1e-9, 10*tol) {
				return SDPResult{}, ErrNonConvergent
			}
			continue
		}
		activeOrigIdx = append(activeOrigIdx, i)
		aMats = append(aMats, ai)
		aSparse = append(aSparse, extractSparseEntries(ai, offsets, blocks))
		bVec = append(bVec, req.B[i])
		sumAFrobSq += nrm * nrm
	}
	m := len(aMats)

	// Well-centered interior starting point (X^0 = xi_p I, y^0 = 0, Z^0 = xi_d I).
	var bNorm2 float64
	for _, bv := range bVec {
		bNorm2 += bv * bv
	}
	cFrob := frobNormBlocks(cMat, offsets, blocks)
	xiP := math.Max(1.0, math.Sqrt(float64(n))*(1.0+math.Sqrt(bNorm2))/(1.0+math.Sqrt(sumAFrobSq)))
	if xiP > 1e3 {
		xiP = 1e3
	}
	xiD := math.Max(1.0, (1.0+cFrob)/math.Sqrt(float64(n)))
	if xiD > 1e3 {
		xiD = 1e3
	}

	x := allocMatrix(n)
	z := allocMatrix(n)
	for i := 0; i < n; i++ {
		x[i][i] = xiP
		z[i][i] = xiD
	}
	y := make([]float64, m)

	normB := 1.0 + infNorm(bVec)
	normC := 1.0 + cFrob

	addLinearCombo := func(dst [][]float64, coeff float64, weights []float64) {
		for i, w := range weights {
			scale := coeff * w
			if scale == 0 {
				continue
			}
			for _, e := range aSparse[i] {
				dst[e.r][e.c] += scale * e.val
			}
		}
	}

	backtrackStep := func(cur, delta [][]float64, alphaInit float64) float64 {
		alpha := alphaInit
		trial := allocMatrix(n)
		for attempt := 0; attempt < 40; attempt++ {
			for bIdx, sz := range blocks {
				off := offsets[bIdx]
				for i := 0; i < sz; i++ {
					for j := 0; j < sz; j++ {
						trial[off+i][off+j] = cur[off+i][off+j] + alpha*delta[off+i][off+j]
					}
				}
			}
			if _, ok := blockCholesky(trial, offsets, blocks, 0); ok {
				return alpha
			}
			alpha *= 0.75
		}
		return 0
	}

	var iter int
	converged := false

	for iter = 0; iter < maxIter; iter++ {
		// Primal residual r_p[i] = b[i] - <A_i, X>
		rp := make([]float64, m)
		for i := 0; i < m; i++ {
			rp[i] = bVec[i] - sparseMatInner(aSparse[i], x)
		}
		// Dual residual R_d = C - Z - sum_i y_i A_i
		rd := allocMatrix(n)
		for bIdx, sz := range blocks {
			off := offsets[bIdx]
			for i := 0; i < sz; i++ {
				for j := 0; j < sz; j++ {
					rd[off+i][off+j] = cMat[off+i][off+j] - z[off+i][off+j]
				}
			}
		}
		addLinearCombo(rd, -1.0, y)
		rd = projectBlockSym(rd, offsets, blocks)

		pObj := matInner(cMat, x, offsets, blocks)
		var dObj float64
		for i := 0; i < m; i++ {
			dObj += bVec[i] * y[i]
		}
		xzInner := matInner(x, z, offsets, blocks)
		mu := xzInner / float64(n)
		pRes := infNorm(rp)
		dRes := frobNormBlocks(rd, offsets, blocks)
		gapAbs := math.Abs(pObj - dObj)

		relP := pRes / normB
		relD := dRes / normC
		objScale := 1.0 + math.Abs(pObj) + math.Abs(dObj)
		relGap := math.Max(gapAbs, math.Abs(xzInner)) / objScale

		if relP <= tol && relD <= tol && relGap <= tol {
			converged = true
			break
		}
		if iter >= 25 && relP <= 8*tol && relD <= 8*tol && relGap <= 8*tol {
			converged = true
			break
		}

		cholX, okX := blockCholesky(x, offsets, blocks, 0)
		cholZ, okZ := blockCholesky(z, offsets, blocks, 0)
		if !okX || !okZ {
			return SDPResult{}, ErrNonConvergent
		}
		zInv := blockInvFromCholesky(cholZ, offsets, blocks)

		// Assemble HKM Schur complement M_{ij} = tr(A_i X A_j Z^{-1}) using sparse A_j sandwiches.
		wMats := make([][][]float64, m)
		for j := 0; j < m; j++ {
			wMats[j] = blockSparseSandwich(x, aSparse[j], zInv, offsets, blocks, blockOf)
		}
		mMat := make([][]float64, m)
		for i := 0; i < m; i++ {
			mMat[i] = make([]float64, m)
		}
		for i := 0; i < m; i++ {
			for j := 0; j <= i; j++ {
				mij := 0.5 * (sparseMatInner(aSparse[i], wMats[j]) + sparseMatInner(aSparse[j], wMats[i]))
				mMat[i][j] = mij
				mMat[j][i] = mij
			}
		}

		solveM, okM := buildSchurSolver(mMat)
		if !okM {
			return SDPResult{}, ErrNonConvergent
		}

		xRdZInv := blockMatMul(blockMatMul(x, rd, offsets, blocks), zInv, offsets, blocks)

		// solveHKM solves for (dX, dy, dZ) given complementarity target matrix K:
		//   dZ = R_d - sum_i dy_i A_i
		//   dX = sym(K - X dZ Z^{-1})
		solveHKM := func(kMat [][]float64) ([][]float64, []float64, [][]float64) {
			u := allocMatrix(n)
			for bIdx, sz := range blocks {
				off := offsets[bIdx]
				for i := 0; i < sz; i++ {
					for j := 0; j < sz; j++ {
						u[off+i][off+j] = kMat[off+i][off+j] - xRdZInv[off+i][off+j]
					}
				}
			}
			uSym := projectBlockSym(u, offsets, blocks)
			rhs := make([]float64, m)
			for i := 0; i < m; i++ {
				rhs[i] = rp[i] - sparseMatInner(aSparse[i], uSym)
			}
			dy := solveM(rhs)

			dz := cloneMatrix(rd)
			addLinearCombo(dz, -1.0, dy)
			dz = projectBlockSym(dz, offsets, blocks)

			xDzZInv := blockMatMul(blockMatMul(x, dz, offsets, blocks), zInv, offsets, blocks)
			dxRaw := allocMatrix(n)
			for bIdx, sz := range blocks {
				off := offsets[bIdx]
				for i := 0; i < sz; i++ {
					for j := 0; j < sz; j++ {
						dxRaw[off+i][off+j] = kMat[off+i][off+j] - xDzZInv[off+i][off+j]
					}
				}
			}
			dx := projectBlockSym(dxRaw, offsets, blocks)
			return dx, dy, dz
		}

		// 1. Predictor (affine-scaling) direction: K_aff = -X
		kAff := allocMatrix(n)
		for bIdx, sz := range blocks {
			off := offsets[bIdx]
			for i := 0; i < sz; i++ {
				for j := 0; j < sz; j++ {
					kAff[off+i][off+j] = -x[off+i][off+j]
				}
			}
		}
		dxAff, _, dzAff := solveHKM(kAff)
		alphaPAff := blockMaxStepToPSDBoundary(x, cholX, dxAff, offsets, blocks)
		alphaDAff := blockMaxStepToPSDBoundary(z, cholZ, dzAff, offsets, blocks)

		var muAffDot float64
		for bIdx, sz := range blocks {
			off := offsets[bIdx]
			for i := 0; i < sz; i++ {
				for j := 0; j < sz; j++ {
					xAffIJ := x[off+i][off+j] + alphaPAff*dxAff[off+i][off+j]
					zAffIJ := z[off+i][off+j] + alphaDAff*dzAff[off+i][off+j]
					muAffDot += xAffIJ * zAffIJ
				}
			}
		}
		muAff := muAffDot / float64(n)
		sigma := 0.0
		if mu > 1e-30 {
			ratio := muAff / mu
			if ratio < 0 {
				ratio = 0
			}
			if ratio > 1 {
				ratio = 1
			}
			exp := 3.0
			if math.Min(alphaPAff, alphaDAff) < 0.5 {
				exp = math.Max(1.0, 3.0*math.Min(alphaPAff, alphaDAff))
			}
			sigma = math.Pow(ratio, exp)
		}

		// 2. Mehrotra centering + second-order HKM corrector:
		// K_cc = -X + sigma * mu * Z^{-1} - dX_aff * dZ_aff * Z^{-1}
		secondOrder := blockMatMul(blockMatMul(dxAff, dzAff, offsets, blocks), zInv, offsets, blocks)
		kCC := allocMatrix(n)
		for bIdx, sz := range blocks {
			off := offsets[bIdx]
			for i := 0; i < sz; i++ {
				for j := 0; j < sz; j++ {
					kCC[off+i][off+j] = -x[off+i][off+j] + sigma*mu*zInv[off+i][off+j] - secondOrder[off+i][off+j]
				}
			}
		}
		dx, dy, dz := solveHKM(kCC)

		stepFrac := 0.98
		if mu < 1e-2 && relP < 1e-3 && relD < 1e-3 {
			stepFrac = 0.992
		}
		alphaPMax := blockMaxStepToPSDBoundary(x, cholX, dx, offsets, blocks)
		alphaDMax := blockMaxStepToPSDBoundary(z, cholZ, dz, offsets, blocks)

		// Safeguard: if the nonlinear corrector term severely collapses step length compared to predictor,
		// fall back to pure first-order centering K_cent = -X + max(sigma, 0.2)*mu*Z^{-1} using the same M.
		if math.Min(alphaPMax, alphaDMax) < 0.15*math.Min(alphaPAff, alphaDAff) || math.Min(alphaPMax, alphaDMax) < 1e-3 {
			sigSafe := math.Max(sigma, 0.25)
			kCent := allocMatrix(n)
			for bIdx, sz := range blocks {
				off := offsets[bIdx]
				for i := 0; i < sz; i++ {
					for j := 0; j < sz; j++ {
						kCent[off+i][off+j] = -x[off+i][off+j] + sigSafe*mu*zInv[off+i][off+j]
					}
				}
			}
			dxCent, dyCent, dzCent := solveHKM(kCent)
			aPCent := blockMaxStepToPSDBoundary(x, cholX, dxCent, offsets, blocks)
			aDCent := blockMaxStepToPSDBoundary(z, cholZ, dzCent, offsets, blocks)
			if math.Min(aPCent, aDCent) > math.Min(alphaPMax, alphaDMax) {
				dx, dy, dz = dxCent, dyCent, dzCent
				alphaPMax, alphaDMax = aPCent, aDCent
			}
		}

		alphaP := backtrackStep(x, dx, math.Min(1.0, stepFrac*alphaPMax))
		alphaD := backtrackStep(z, dz, math.Min(1.0, stepFrac*alphaDMax))
		if alphaP <= 1e-14 && alphaD <= 1e-14 {
			return SDPResult{}, ErrNonConvergent
		}

		for bIdx, sz := range blocks {
			off := offsets[bIdx]
			for i := 0; i < sz; i++ {
				for j := 0; j < sz; j++ {
					x[off+i][off+j] += alphaP * dx[off+i][off+j]
					z[off+i][off+j] += alphaD * dz[off+i][off+j]
				}
			}
		}
		x = projectBlockSym(x, offsets, blocks)
		z = projectBlockSym(z, offsets, blocks)
		for i := 0; i < m; i++ {
			y[i] += alphaD * dy[i]
		}
	}

	if !converged {
		return SDPResult{}, ErrNonConvergent
	}

	// Reconstruct full DualY of length mOrig (zero for stripped identically-zero constraint rows).
	yFull := make([]float64, mOrig)
	for k, origIdx := range activeOrigIdx {
		yFull[origIdx] = y[k]
	}

	// Final independent KKT and spectral audit against original problem data.
	rpFinal := make([]float64, mOrig)
	for i := 0; i < mOrig; i++ {
		ai := projectBlockSym(req.A[i], offsets, blocks)
		rpFinal[i] = req.B[i] - matInner(ai, x, offsets, blocks)
	}
	rdFinal := cloneMatrix(cMat)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			rdFinal[i][j] -= z[i][j]
		}
	}
	addLinearCombo(rdFinal, -1.0, y)
	rdFinal = projectBlockSym(rdFinal, offsets, blocks)

	pObj := matInner(cMat, x, offsets, blocks)
	var dObj float64
	for i := 0; i < mOrig; i++ {
		dObj += req.B[i] * yFull[i]
	}
	gapAbs := math.Abs(pObj - dObj)
	muFinal := matInner(x, z, offsets, blocks) / float64(n)
	pRes := infNorm(rpFinal)
	dRes := frobNormBlocks(rdFinal, offsets, blocks)
	minEigX, _ := blockMinMaxEigenvalues(x, offsets, blocks)
	minEigZ, _ := blockMinMaxEigenvalues(z, offsets, blocks)

	checkTol := math.Max(1e-7, 50*tol)
	psdOK := minEigX >= -1e-9 && minEigZ >= -1e-9
	primalOK := pRes <= checkTol*(1.0+infNorm(req.B)) && minEigX >= -1e-9
	dualOK := dRes <= checkTol*normC && minEigZ >= -1e-9
	zeroGapOK := gapAbs <= checkTol*(1.0+math.Abs(pObj)+math.Abs(dObj))

	return SDPResult{
		Dimension:              n,
		NumConstraints:         mOrig,
		Blocks:                 blocks,
		PrimalX:                x,
		DualY:                  yFull,
		DualSlackZ:             z,
		PrimalObjective:        pObj,
		DualObjective:          dObj,
		DualityGapAbs:          gapAbs,
		ComplementarityMu:      muFinal,
		PrimalResidualInf:      pRes,
		DualResidualFrobenius:  dRes,
		MinEigX:                minEigX,
		MinEigZ:                minEigZ,
		Iterations:             iter,
		PrimalFeasible:         primalOK,
		DualFeasible:           dualOK,
		PSDVerified:            psdOK,
		ZeroDualityGapVerified: zeroGapOK,
	}, nil
}

// MaxCutEdge represents an weighted undirected graph edge {U, V} with weight Weight >= 0.
type MaxCutEdge struct {
	U      int     `json:"u"`
	V      int     `json:"v"`
	Weight float64 `json:"weight"`
}

// MaxCutSDPResult reports the Goemans-Williamson (1995) Max-Cut SDP relaxation value
// max_{diag(X)=1, X >=_PSD 0} (1/4) <L, X> and optimal correlation Gram matrix X*.
type MaxCutSDPResult struct {
	NumVertices int         `json:"num_vertices"`
	SDPBound    float64     `json:"sdp_bound"`
	GramMatrixX [][]float64 `json:"gram_matrix_x"`
	SDPResult   SDPResult   `json:"sdp_result"`
}

// SolveGoemansWilliamsonMaxCutSDP solves the Goemans-Williamson Max-Cut SDP relaxation
// on an undirected weighted graph with vertex indices in [0, numVertices).
func SolveGoemansWilliamsonMaxCutSDP(numVertices int, edges []MaxCutEdge, tol float64) (MaxCutSDPResult, error) {
	if numVertices <= 0 || len(edges) == 0 {
		return MaxCutSDPResult{}, ErrInvalidProgram
	}
	lap := allocMatrix(numVertices)
	for _, e := range edges {
		if e.U < 0 || e.U >= numVertices || e.V < 0 || e.V >= numVertices || e.U == e.V || e.Weight < 0 || math.IsNaN(e.Weight) || math.IsInf(e.Weight, 0) {
			return MaxCutSDPResult{}, ErrInvalidProgram
		}
		lap[e.U][e.U] += e.Weight
		lap[e.V][e.V] += e.Weight
		lap[e.U][e.V] -= e.Weight
		lap[e.V][e.U] -= e.Weight
	}
	cMat := allocMatrix(numVertices)
	for i := 0; i < numVertices; i++ {
		for j := 0; j < numVertices; j++ {
			cMat[i][j] = -0.25 * lap[i][j]
		}
	}
	aMats := make([][][]float64, numVertices)
	bVec := make([]float64, numVertices)
	for i := 0; i < numVertices; i++ {
		ai := allocMatrix(numVertices)
		ai[i][i] = 1.0
		aMats[i] = ai
		bVec[i] = 1.0
	}
	res, err := SolveSDP(SDPRequest{
		C:         cMat,
		A:         aMats,
		B:         bVec,
		Tolerance: tol,
	})
	if err != nil {
		return MaxCutSDPResult{}, err
	}
	return MaxCutSDPResult{
		NumVertices: numVertices,
		SDPBound:    -res.PrimalObjective,
		GramMatrixX: res.PrimalX,
		SDPResult:   res,
	}, nil
}

// UnivariateSOSRequest configures Parrilo-Lasserre Sum-of-Squares global minimization of a
// degree-2d univariate polynomial p(x) = sum_{k=0}^{2d} Coeffs[k] * x^k:
//
//	maximize    gamma
//	subject to  p(x) - gamma = v_d(x)^T Q v_d(x),   Q in S^{d+1}_+
//
// where v_d(x) = [1, x, x^2, ..., x^d]^T. By Hilbert's 1888 theorem, every globally non-negative
// univariate polynomial is an exact sum of squares, so gamma* = min_{x in R} p(x).
type UnivariateSOSRequest struct {
	Coeffs    []float64 `json:"coeffs"` // ascending power coefficients [c_0, c_1, ..., c_{2d}]
	Tolerance float64   `json:"tolerance,omitempty"`
}

// UnivariateSOSResult contains the exact global minimum gamma*, the PSD Gram matrix Q*,
// Lasserre's dual Hankel moment matrix Z*, explicit squared polynomial factors q_r(x) satisfying
// p(x) - gamma* = sum_r (q_r(x))^2, and machine-checked polynomial reconstruction error.
type UnivariateSOSResult struct {
	Degree                      int           `json:"degree"`
	HalfDegree                  int           `json:"half_degree"`
	GlobalLowerBound            float64       `json:"global_lower_bound"`
	ExtractedMinimizerX         float64       `json:"extracted_minimizer_x"`
	ObjectiveAtMinimizer        float64       `json:"objective_at_minimizer"`
	GramMatrixQ                 [][]float64   `json:"gram_matrix_q"`
	MomentMatrixZ               [][]float64   `json:"moment_matrix_z"`
	SquaredPolynomials          [][]float64   `json:"squared_polynomials"`
	ReconstructedCoeffs         []float64     `json:"reconstructed_coeffs"`
	MaxCoeffReconstructionError float64       `json:"max_coeff_reconstruction_error"`
	SOSCertificateVerified      bool          `json:"sos_certificate_verified"`
	SDPResult                   SDPResult     `json:"sdp_result"`
}

func evalUnivariatePoly(coeffs []float64, x float64) float64 {
	var acc float64
	for k := len(coeffs) - 1; k >= 0; k-- {
		acc = acc*x + coeffs[k]
	}
	return acc
}

// MinimizeUnivariatePolynomialSOS computes the exact global minimum of a degree-2d univariate
// polynomial via primal-dual Hankel/Gram SDP and extracts an explicit Sum-of-Squares Positivstellensatz
// certificate p(x) - gamma* = sum_r q_r(x)^2 via Jacobi spectral factorization of Q*.
func MinimizeUnivariatePolynomialSOS(req UnivariateSOSRequest) (UnivariateSOSResult, error) {
	deg := len(req.Coeffs) - 1
	if deg < 2 || deg%2 != 0 {
		return UnivariateSOSResult{}, fmt.Errorf("%w: univariate SOS requires an even-degree polynomial of degree >= 2", ErrInvalidProgram)
	}
	for _, c := range req.Coeffs {
		if math.IsNaN(c) || math.IsInf(c, 0) {
			return UnivariateSOSResult{}, ErrInvalidProgram
		}
	}
	if req.Coeffs[deg] <= 0 {
		return UnivariateSOSResult{}, fmt.Errorf("%w: leading even-degree coefficient must be > 0 for global lower boundedness", ErrInvalidProgram)
	}

	d := deg / 2
	dim := d + 1
	// Primal variable Q in S^{d+1}_+:
	//   p(x) - gamma = v_d(x)^T Q v_d(x)  <=>  Q_{00} = c_0 - gamma  and  <H_k, Q> = c_k (k = 1..2d)
	// Maximizing gamma = c_0 - Q_{00} is equivalent to minimizing <H_0, Q> = Q_{00}.
	// Dual variable y in R^{2d} produces Z = H_0 - sum_{k=1}^{2d} y_k H_k >=_PSD 0, which is
	// Lasserre's Hankel moment matrix M_d(mu) with mu_0 = 1 and mu_k = -y_k!
	cMat := allocMatrix(dim)
	cMat[0][0] = 1.0

	aMats := make([][][]float64, deg)
	bVec := make([]float64, deg)
	for k := 1; k <= deg; k++ {
		hk := allocMatrix(dim)
		for p := 0; p <= d; p++ {
			q := k - p
			if q >= 0 && q <= d {
				hk[p][q] = 1.0
			}
		}
		aMats[k-1] = hk
		bVec[k-1] = req.Coeffs[k]
	}

	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}
	sdpRes, err := SolveSDP(SDPRequest{
		C:             cMat,
		A:             aMats,
		B:             bVec,
		MaxIterations: 120,
		Tolerance:     tol,
	})
	if err != nil {
		return UnivariateSOSResult{}, err
	}

	gammaStar := req.Coeffs[0] - sdpRes.PrimalObjective
	qGram := sdpRes.PrimalX
	zMom := sdpRes.DualSlackZ
	xStar := 0.0
	if dim >= 2 {
		if zMom[0][0] > 1e-12 {
			xStar = zMom[0][1] / zMom[0][0]
		} else {
			xStar = zMom[0][1]
		}
		if zEigs, zVecs, zErr := SymmetricJacobiEigen(zMom); zErr == nil && len(zEigs) >= 2 {
			topCol := len(zEigs) - 1
			if math.Abs(zVecs[0][topCol]) > 1e-10 {
				cand := zVecs[1][topCol] / zVecs[0][topCol]
				if evalUnivariatePoly(req.Coeffs, cand) < evalUnivariatePoly(req.Coeffs, xStar) {
					xStar = cand
				}
			}
		}
		// Monotone safeguarded Newton refinement within the Lasserre-localized global basin.
		curVal := evalUnivariatePoly(req.Coeffs, xStar)
		for polish := 0; polish < 8; polish++ {
			var fp, fpp float64
			for k := deg; k >= 1; k-- {
				fp = fp*xStar + float64(k)*req.Coeffs[k]
			}
			for k := deg; k >= 2; k-- {
				fpp = fpp*xStar + float64(k*(k-1))*req.Coeffs[k]
			}
			if math.Abs(fp) <= 1e-15 || fpp <= 1e-14 {
				break
			}
			step := fp / fpp
			for damp := 1.0; damp >= 1.0/64.0; damp *= 0.5 {
				cand := xStar - damp*step
				candVal := evalUnivariatePoly(req.Coeffs, cand)
				if candVal <= curVal {
					xStar = cand
					curVal = candVal
					break
				}
			}
		}
	}

	// Factor Q* = V * diag(lambda_+) * V^T into explicit squared polynomials q_r(x).
	eigs, vecs, err := SymmetricJacobiEigen(qGram)
	if err != nil {
		return UnivariateSOSResult{}, err
	}
	maxEig := 1.0
	if len(eigs) > 0 && eigs[len(eigs)-1] > maxEig {
		maxEig = eigs[len(eigs)-1]
	}
	eigCutoff := 1e-12 * maxEig

	var squares [][]float64
	for r := len(eigs) - 1; r >= 0; r-- {
		if eigs[r] <= eigCutoff {
			continue
		}
		scale := math.Sqrt(eigs[r])
		poly := make([]float64, dim)
		for j := 0; j < dim; j++ {
			poly[j] = scale * vecs[j][r]
		}
		squares = append(squares, poly)
	}

	// Machine-verify coefficient-by-coefficient that sum_r (q_r(x))^2 == p(x) - gamma*.
	reconstructed := make([]float64, deg+1)
	for _, qr := range squares {
		for i := 0; i < len(qr); i++ {
			for j := 0; j < len(qr); j++ {
				reconstructed[i+j] += qr[i] * qr[j]
			}
		}
	}
	var maxErr float64
	for k := 0; k <= deg; k++ {
		want := req.Coeffs[k]
		if k == 0 {
			want -= gammaStar
		}
		if diff := math.Abs(reconstructed[k] - want); diff > maxErr {
			maxErr = diff
		}
	}

	verified := sdpRes.PSDVerified && sdpRes.PrimalFeasible && sdpRes.DualFeasible &&
		sdpRes.ZeroDualityGapVerified && maxErr < 1e-6

	return UnivariateSOSResult{
		Degree:                      deg,
		HalfDegree:                  d,
		GlobalLowerBound:            gammaStar,
		ExtractedMinimizerX:         xStar,
		ObjectiveAtMinimizer:        evalUnivariatePoly(req.Coeffs, xStar),
		GramMatrixQ:                 qGram,
		MomentMatrixZ:               zMom,
		SquaredPolynomials:          squares,
		ReconstructedCoeffs:         reconstructed,
		MaxCoeffReconstructionError: maxErr,
		SOSCertificateVerified:      verified,
		SDPResult:                   sdpRes,
	}, nil
}

// BivariateMonomial represents x1^DegX1 * x2^DegX2.
type BivariateMonomial struct {
	DegX1 int `json:"deg_x1"`
	DegX2 int `json:"deg_x2"`
}

// BivariateTerm represents Coeff * x1^DegX1 * x2^DegX2 in a bivariate polynomial P(x1, x2).
type BivariateTerm struct {
	DegX1 int     `json:"deg_x1"`
	DegX2 int     `json:"deg_x2"`
	Coeff float64 `json:"coeff"`
}

// BivariateSOSRequest configures Sum-of-Squares non-negativity certification for a bivariate
// polynomial P(x1, x2) = v(x1, x2)^T Q v(x1, x2) with Q >=_PSD 0.
type BivariateSOSRequest struct {
	Polynomial []BivariateTerm     `json:"polynomial"`
	Basis      []BivariateMonomial `json:"basis,omitempty"` // optional custom monomial basis; defaults to graded-lexicographic basis
	Tolerance  float64             `json:"tolerance,omitempty"`
}

// BivariateSOSResult reports the PSD Gram certificate Q >=_PSD 0, explicit squared bivariate
// polynomials q_r(x1, x2) satisfying P(x1, x2) = sum_r (q_r(x1, x2))^2, and reconstruction error.
type BivariateSOSResult struct {
	Basis                       []BivariateMonomial `json:"basis"`
	GramMatrixQ                 [][]float64         `json:"gram_matrix_q"`
	MinEigenvalueMargin         float64             `json:"min_eigenvalue_margin"`
	MinGramEigenvalue           float64             `json:"min_gram_eigenvalue"`
	SquaredPolynomials          [][]BivariateTerm   `json:"squared_polynomials"`
	MaxCoeffReconstructionError float64             `json:"max_coeff_reconstruction_error"`
	IsSOS                       bool                `json:"is_sos"`
	SOSCertificateVerified      bool                `json:"sos_certificate_verified"`
	SDPResult                   SDPResult           `json:"sdp_result"`
}

func compareMonomialGradedLex(a, b BivariateMonomial) int {
	ta := a.DegX1 + a.DegX2
	tb := b.DegX1 + b.DegX2
	if ta != tb {
		if ta < tb {
			return -1
		}
		return 1
	}
	// Within the same total degree, order higher DegX1 first: [x1, x2], [x1^2, x1*x2, x2^2].
	if a.DegX1 != b.DegX1 {
		if a.DegX1 > b.DegX1 {
			return -1
		}
		return 1
	}
	return 0
}

func canonicalizeBivariate(terms []BivariateTerm) ([]BivariateTerm, error) {
	acc := make(map[BivariateMonomial]float64, len(terms))
	for _, t := range terms {
		if t.DegX1 < 0 || t.DegX2 < 0 || math.IsNaN(t.Coeff) || math.IsInf(t.Coeff, 0) {
			return nil, ErrInvalidProgram
		}
		if t.Coeff == 0 {
			continue
		}
		key := BivariateMonomial{DegX1: t.DegX1, DegX2: t.DegX2}
		acc[key] += t.Coeff
	}
	out := make([]BivariateTerm, 0, len(acc))
	for k, v := range acc {
		if math.Abs(v) > 1e-15 {
			out = append(out, BivariateTerm{DegX1: k.DegX1, DegX2: k.DegX2, Coeff: v})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return compareMonomialGradedLex(
			BivariateMonomial{out[i].DegX1, out[i].DegX2},
			BivariateMonomial{out[j].DegX1, out[j].DegX2},
		) < 0
	})
	return out, nil
}

func buildGradedLexBasis(minDeg, maxDeg int) []BivariateMonomial {
	var basis []BivariateMonomial
	for d := minDeg; d <= maxDeg; d++ {
		for d1 := d; d1 >= 0; d1-- {
			basis = append(basis, BivariateMonomial{DegX1: d1, DegX2: d - d1})
		}
	}
	return basis
}

func addBivariatePoly(a, b []BivariateTerm, scaleB float64) []BivariateTerm {
	combined := make([]BivariateTerm, 0, len(a)+len(b))
	combined = append(combined, a...)
	for _, t := range b {
		combined = append(combined, BivariateTerm{DegX1: t.DegX1, DegX2: t.DegX2, Coeff: scaleB * t.Coeff})
	}
	res, _ := canonicalizeBivariate(combined)
	return res
}

func mulBivariatePoly(a, b []BivariateTerm) []BivariateTerm {
	raw := make([]BivariateTerm, 0, len(a)*len(b))
	for _, ta := range a {
		for _, tb := range b {
			raw = append(raw, BivariateTerm{
				DegX1: ta.DegX1 + tb.DegX1,
				DegX2: ta.DegX2 + tb.DegX2,
				Coeff: ta.Coeff * tb.Coeff,
			})
		}
	}
	res, _ := canonicalizeBivariate(raw)
	return res
}

func partialDerivBivariate(p []BivariateTerm, wrtX1 bool) []BivariateTerm {
	var raw []BivariateTerm
	for _, t := range p {
		if wrtX1 {
			if t.DegX1 > 0 {
				raw = append(raw, BivariateTerm{
					DegX1: t.DegX1 - 1,
					DegX2: t.DegX2,
					Coeff: float64(t.DegX1) * t.Coeff,
				})
			}
		} else {
			if t.DegX2 > 0 {
				raw = append(raw, BivariateTerm{
					DegX1: t.DegX1,
					DegX2: t.DegX2 - 1,
					Coeff: float64(t.DegX2) * t.Coeff,
				})
			}
		}
	}
	res, _ := canonicalizeBivariate(raw)
	return res
}

// VerifyBivariateSOS solves a primal-dual maximum-eigenvalue-margin SDP over a graded-lexicographic
// (or user-supplied) bivariate monomial basis with exact Permenter-Parrilo facial reduction to
// certify P(x1, x2) = v(x)^T Q v(x) in Sigma[x1, x2] and extract explicit squared polynomials q_r(x).
func VerifyBivariateSOS(req BivariateSOSRequest) (BivariateSOSResult, error) {
	if req.Polynomial == nil {
		return BivariateSOSResult{}, ErrInvalidProgram
	}
	poly, err := canonicalizeBivariate(req.Polynomial)
	if err != nil {
		return BivariateSOSResult{}, err
	}
	if len(poly) == 0 {
		basis := req.Basis
		if len(basis) == 0 {
			basis = []BivariateMonomial{{0, 0}}
		}
		return BivariateSOSResult{
			Basis:                  basis,
			GramMatrixQ:            allocMatrix(len(basis)),
			IsSOS:                  true,
			SOSCertificateVerified: true,
		}, nil
	}

	polyMap := make(map[BivariateMonomial]float64, len(poly))
	maxTotalDeg := 0
	minTotalDeg := math.MaxInt
	for _, t := range poly {
		m := BivariateMonomial{t.DegX1, t.DegX2}
		polyMap[m] = t.Coeff
		td := t.DegX1 + t.DegX2
		if td > maxTotalDeg {
			maxTotalDeg = td
		}
		if td < minTotalDeg {
			minTotalDeg = td
		}
	}

	var fullBasis []BivariateMonomial
	if len(req.Basis) > 0 {
		seen := make(map[BivariateMonomial]bool, len(req.Basis))
		for _, m := range req.Basis {
			if m.DegX1 < 0 || m.DegX2 < 0 || seen[m] {
				return BivariateSOSResult{}, ErrInvalidProgram
			}
			seen[m] = true
			fullBasis = append(fullBasis, m)
		}
	} else {
		if maxTotalDeg%2 != 0 {
			// A polynomial of odd total degree cannot be globally non-negative or SOS on R^2.
			return BivariateSOSResult{
				Basis:               buildGradedLexBasis(0, (maxTotalDeg+1)/2),
				MinEigenvalueMargin: -1.0,
				IsSOS:               false,
			}, nil
		}
		minHalf := minTotalDeg / 2
		maxHalf := maxTotalDeg / 2
		fullBasis = buildGradedLexBasis(minHalf, maxHalf)
	}

	// Check whether fullBasis * fullBasis^T covers every nonzero monomial in poly.
	coveredByBasis := func(indices []int) bool {
		generated := make(map[BivariateMonomial]bool, len(indices)*len(indices))
		for _, i := range indices {
			for _, j := range indices {
				generated[BivariateMonomial{
					DegX1: fullBasis[i].DegX1 + fullBasis[j].DegX1,
					DegX2: fullBasis[i].DegX2 + fullBasis[j].DegX2,
				}] = true
			}
		}
		for m := range polyMap {
			if !generated[m] {
				return false
			}
		}
		return true
	}

	allIdx := make([]int, len(fullBasis))
	for i := range fullBasis {
		allIdx[i] = i
	}
	if !coveredByBasis(allIdx) {
		return BivariateSOSResult{
			Basis:               fullBasis,
			GramMatrixQ:         allocMatrix(len(fullBasis)),
			MinEigenvalueMargin: -1.0,
			IsSOS:               false,
		}, nil
	}

	// Exact Permenter-Parrilo zero-diagonal facial reduction:
	// If m_i^2 is uniquely formed by (i, i) among active basis elements AND its coefficient in P is 0,
	// then Q_{ii} = 0 in every PSD Gram matrix, forcing row i and column i of Q to be identically 0.
	active := make([]int, len(allIdx))
	copy(active, allIdx)
	for {
		changed := false
		next := make([]int, 0, len(active))
		for pos, idx := range active {
			sq := BivariateMonomial{2 * fullBasis[idx].DegX1, 2 * fullBasis[idx].DegX2}
			otherPair := false
			for p1 := 0; p1 < len(active) && !otherPair; p1++ {
				for p2 := p1 + 1; p2 < len(active); p2++ {
					i1, i2 := active[p1], active[p2]
					if fullBasis[i1].DegX1+fullBasis[i2].DegX1 == sq.DegX1 &&
						fullBasis[i1].DegX2+fullBasis[i2].DegX2 == sq.DegX2 {
						otherPair = true
						break
					}
				}
			}
			if !otherPair && math.Abs(polyMap[sq]) <= 1e-13 {
				// Prune idx and restart check so cascading zero-diagonals are also detected.
				next = append(next, active[pos+1:]...)
				active = next
				changed = true
				break
			}
			next = append(next, idx)
		}
		if !changed {
			break
		}
	}

	// If facial reduction uncovered a Newton-polytope cross-term obstruction (so P cannot be SOS),
	// solve the eigenvalue-margin SDP on the unpruned fullBasis so SolveSDP still produces a dual witness.
	workIdx := active
	if len(workIdx) == 0 || !coveredByBasis(workIdx) {
		workIdx = allIdx
	}

	r := len(workIdx)
	monoPairs := make(map[BivariateMonomial][][2]int)
	var monoOrder []BivariateMonomial
	for i := 0; i < r; i++ {
		for j := 0; j < r; j++ {
			prod := BivariateMonomial{
				DegX1: fullBasis[workIdx[i]].DegX1 + fullBasis[workIdx[j]].DegX1,
				DegX2: fullBasis[workIdx[i]].DegX2 + fullBasis[workIdx[j]].DegX2,
			}
			if _, exists := monoPairs[prod]; !exists {
				monoOrder = append(monoOrder, prod)
			}
			monoPairs[prod] = append(monoPairs[prod], [2]int{i, j})
		}
	}
	sort.Slice(monoOrder, func(i, j int) bool {
		return compareMonomialGradedLex(monoOrder[i], monoOrder[j]) < 0
	})

	// Minimum-Frobenius-norm particular symmetric matrix Q0 matching <A_alpha, Q0> = P_alpha
	// exploiting exact pairwise orthogonality <A_alpha, A_beta> = 0 for alpha != beta.
	q0 := allocMatrix(r)
	for _, alpha := range monoOrder {
		pairs := monoPairs[alpha]
		val := polyMap[alpha] / float64(len(pairs))
		for _, pr := range pairs {
			q0[pr[0]][pr[1]] = val
		}
	}
	eigsQ0, _, err := SymmetricJacobiEigen(q0)
	if err != nil {
		return BivariateSOSResult{}, err
	}
	shift := math.Max(0, -eigsQ0[0]) + 2.0

	// Solve 2-block eigenvalue-margin SDP over X = diag(S, t) with Blocks = [r, 1]:
	//   maximize    t
	//   subject to  <A_alpha, S> + tr(A_alpha)*t = P_alpha + shift*tr(A_alpha),  S in S^r_+, t >= 0
	// where Q_red = S - (shift - t)*I_r has minimum eigenvalue margin lambda* = t* - shift.
	dimSDP := r + 1
	cSDP := allocMatrix(dimSDP)
	cSDP[r][r] = -1.0

	aSDP := make([][][]float64, len(monoOrder))
	bSDP := make([]float64, len(monoOrder))
	for k, alpha := range monoOrder {
		ak := allocMatrix(dimSDP)
		var trAlpha float64
		for _, pr := range monoPairs[alpha] {
			ak[pr[0]][pr[1]] = 1.0
			if pr[0] == pr[1] {
				trAlpha += 1.0
			}
		}
		ak[r][r] = trAlpha
		aSDP[k] = ak
		bSDP[k] = polyMap[alpha] + shift*trAlpha
	}

	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-9
	}
	sdpRes, err := SolveSDP(SDPRequest{
		C:             cSDP,
		A:             aSDP,
		B:             bSDP,
		Blocks:        []int{r, 1},
		MaxIterations: 120,
		Tolerance:     tol,
	})
	if err != nil {
		return BivariateSOSResult{}, err
	}

	tStar := sdpRes.PrimalX[r][r]
	margin := tStar - shift
	qRed := allocMatrix(r)
	for i := 0; i < r; i++ {
		for j := 0; j < r; j++ {
			qRed[i][j] = sdpRes.PrimalX[i][j]
			if i == j {
				qRed[i][j] += margin
			}
		}
	}

	nFull := len(fullBasis)
	qFull := allocMatrix(nFull)
	for i := 0; i < r; i++ {
		for j := 0; j < r; j++ {
			qFull[workIdx[i]][workIdx[j]] = qRed[i][j]
		}
	}

	eigsFull, vecsFull, err := SymmetricJacobiEigen(qFull)
	if err != nil {
		return BivariateSOSResult{}, err
	}
	minGramEig := eigsFull[0]
	isSOS := margin >= -1e-6 && minGramEig >= -1e-6

	var squares [][]BivariateTerm
	var recon []BivariateTerm
	if isSOS {
		maxEig := 1.0
		if eigsFull[nFull-1] > maxEig {
			maxEig = eigsFull[nFull-1]
		}
		cutoff := 1e-12 * maxEig
		for col := nFull - 1; col >= 0; col-- {
			if eigsFull[col] <= cutoff {
				continue
			}
			scale := math.Sqrt(eigsFull[col])
			var qPoly []BivariateTerm
			for row := 0; row < nFull; row++ {
				c := scale * vecsFull[row][col]
				if math.Abs(c) > 1e-14 {
					qPoly = append(qPoly, BivariateTerm{
						DegX1: fullBasis[row].DegX1,
						DegX2: fullBasis[row].DegX2,
						Coeff: c,
					})
				}
			}
			qCanon, _ := canonicalizeBivariate(qPoly)
			if len(qCanon) > 0 {
				squares = append(squares, qCanon)
				recon = addBivariatePoly(recon, mulBivariatePoly(qCanon, qCanon), 1.0)
			}
		}
	}

	diffPoly := addBivariatePoly(recon, poly, -1.0)
	var maxReconErr float64
	for _, t := range diffPoly {
		if math.Abs(t.Coeff) > maxReconErr {
			maxReconErr = math.Abs(t.Coeff)
		}
	}

	verified := isSOS && sdpRes.PrimalFeasible && sdpRes.DualFeasible &&
		sdpRes.ZeroDualityGapVerified && maxReconErr < 1e-6

	return BivariateSOSResult{
		Basis:                       fullBasis,
		GramMatrixQ:                 qFull,
		MinEigenvalueMargin:         margin,
		MinGramEigenvalue:           minGramEig,
		SquaredPolynomials:          squares,
		MaxCoeffReconstructionError: maxReconErr,
		IsSOS:                       isSOS,
		SOSCertificateVerified:      verified,
		SDPResult:                   sdpRes,
	}, nil
}

// SOSLyapunovRequest2D configures global asymptotic stability verification (and optional automatic
// SDP Lyapunov function synthesis) for a 2D nonlinear polynomial dynamical system
//
//	dx1/dt = F1(x1, x2),   dx2/dt = F2(x1, x2)   with equilibrium (0, 0)
//
// by certifying both:
//
//	1) V(x) - Epsilon*(x1^2 + x2^2)  in Sigma[x1, x2]
//	2) -dV/dt(x) - Epsilon*(x1^2 + x2^2) = -(dV/dx1 * F1 + dV/dx2 * F2) - Epsilon*(x1^2 + x2^2) in Sigma[x1, x2].
type SOSLyapunovRequest2D struct {
	F1              []BivariateTerm `json:"f1"`
	F2              []BivariateTerm `json:"f2"`
	CandidateV      []BivariateTerm `json:"candidate_v,omitempty"`      // if empty, synthesized automatically via SDP
	SynthesisDegree int             `json:"synthesis_degree,omitempty"` // even degree >= 2 when synthesizing V (default 2)
	Epsilon         float64         `json:"epsilon,omitempty"`          // radial positivity margin > 0 (default 0.1)
	Tolerance       float64         `json:"tolerance,omitempty"`
}

// SOSLyapunovResult2D reports the polynomial Lyapunov function V(x1, x2), its negated Lie derivative
// -dV/dt(x1, x2), explicit PSD SOS certificates for both V - eps*||x||^2 and -dV/dt - eps*||x||^2,
// and whether global asymptotic stability of (0, 0) is certified.
type SOSLyapunovResult2D struct {
	LyapunovV                  []BivariateTerm    `json:"lyapunov_v"`
	NegLieDerivativeVdot       []BivariateTerm    `json:"neg_lie_derivative_vdot"`
	Epsilon                    float64            `json:"epsilon"`
	PositivityCertificate      BivariateSOSResult `json:"positivity_certificate"`
	DecreaseCertificate        BivariateSOSResult `json:"decrease_certificate"`
	GloballyAsymptoticallyStable bool             `json:"globally_asymptotically_stable"`
}

func synthesizeSOSLyapunov2D(f1, f2 []BivariateTerm, degV int, eps, tol float64) ([]BivariateTerm, bool, error) {
	if degV < 2 || degV%2 != 0 {
		return nil, false, ErrInvalidProgram
	}
	vBasis := buildGradedLexBasis(1, degV/2)
	nV := len(vBasis)

	// Map each unique monomial beta in vBasis * vBasis^T to its indicator pairs in Q_V.
	vMonoPairs := make(map[BivariateMonomial][][2]int)
	var vMonos []BivariateMonomial
	for i := 0; i < nV; i++ {
		for j := 0; j < nV; j++ {
			m := BivariateMonomial{vBasis[i].DegX1 + vBasis[j].DegX1, vBasis[i].DegX2 + vBasis[j].DegX2}
			if _, ok := vMonoPairs[m]; !ok {
				vMonos = append(vMonos, m)
			}
			vMonoPairs[m] = append(vMonoPairs[m], [2]int{i, j})
		}
	}
	sort.Slice(vMonos, func(i, j int) bool {
		return compareMonomialGradedLex(vMonos[i], vMonos[j]) < 0
	})

	radial := []BivariateTerm{{2, 0, eps}, {0, 2, eps}}
	// L_0(x) = -eps*(d(x1^2+x2^2)/dx1 * f1 + d(x1^2+x2^2)/dx2 * f2) - eps*(x1^2 + x2^2)
	l0 := addBivariatePoly(
		addBivariatePoly(
			mulBivariatePoly(partialDerivBivariate(radial, true), f1),
			mulBivariatePoly(partialDerivBivariate(radial, false), f2),
			1.0,
		),
		radial,
		1.0,
	)
	l0 = addBivariatePoly(nil, l0, -1.0)

	lBetaMap := make([]map[BivariateMonomial]float64, len(vMonos))
	allDecMonos := make(map[BivariateMonomial]bool)
	maxDecDeg := 2
	for _, t := range l0 {
		m := BivariateMonomial{t.DegX1, t.DegX2}
		allDecMonos[m] = true
		if td := t.DegX1 + t.DegX2; td > maxDecDeg {
			maxDecDeg = td
		}
	}
	for k, beta := range vMonos {
		monoPoly := []BivariateTerm{{beta.DegX1, beta.DegX2, 1.0}}
		lieNeg := addBivariatePoly(
			mulBivariatePoly(partialDerivBivariate(monoPoly, true), f1),
			mulBivariatePoly(partialDerivBivariate(monoPoly, false), f2),
			1.0,
		)
		lieNeg = addBivariatePoly(nil, lieNeg, -1.0)
		mp := make(map[BivariateMonomial]float64, len(lieNeg))
		for _, t := range lieNeg {
			m := BivariateMonomial{t.DegX1, t.DegX2}
			mp[m] = t.Coeff
			allDecMonos[m] = true
			if td := t.DegX1 + t.DegX2; td > maxDecDeg {
				maxDecDeg = td
			}
		}
		lBetaMap[k] = mp
	}
	if maxDecDeg%2 != 0 {
		maxDecDeg++
	}
	wBasis := buildGradedLexBasis(1, maxDecDeg/2)
	nW := len(wBasis)

	wMonoPairs := make(map[BivariateMonomial][][2]int)
	for i := 0; i < nW; i++ {
		for j := 0; j < nW; j++ {
			m := BivariateMonomial{wBasis[i].DegX1 + wBasis[j].DegX1, wBasis[i].DegX2 + wBasis[j].DegX2}
			wMonoPairs[m] = append(wMonoPairs[m], [2]int{i, j})
			allDecMonos[m] = true
		}
	}

	var gammaOrder []BivariateMonomial
	for m := range allDecMonos {
		gammaOrder = append(gammaOrder, m)
	}
	sort.Slice(gammaOrder, func(i, j int) bool {
		return compareMonomialGradedLex(gammaOrder[i], gammaOrder[j]) < 0
	})

	l0Map := make(map[BivariateMonomial]float64, len(l0))
	for _, t := range l0 {
		l0Map[BivariateMonomial{t.DegX1, t.DegX2}] = t.Coeff
	}

	dim := nV + nW
	cMat := allocMatrix(dim)
	for i := 0; i < dim; i++ {
		cMat[i][i] = 1.0
	}
	aMats := make([][][]float64, len(gammaOrder))
	bVec := make([]float64, len(gammaOrder))
	for idx, gamma := range gammaOrder {
		ak := allocMatrix(dim)
		for _, pr := range wMonoPairs[gamma] {
			ak[nV+pr[0]][nV+pr[1]] += 1.0
		}
		for k, beta := range vMonos {
			coeff := lBetaMap[k][gamma]
			if coeff == 0 {
				continue
			}
			for _, pr := range vMonoPairs[beta] {
				ak[pr[0]][pr[1]] -= coeff
			}
		}
		aMats[idx] = ak
		bVec[idx] = l0Map[gamma]
	}

	sdpRes, err := SolveSDP(SDPRequest{
		C:             cMat,
		A:             aMats,
		B:             bVec,
		Blocks:        []int{nV, nW},
		MaxIterations: 120,
		Tolerance:     tol,
	})
	if err != nil {
		return nil, false, nil
	}

	vTerms := append([]BivariateTerm{}, radial...)
	for _, beta := range vMonos {
		var sum float64
		for _, pr := range vMonoPairs[beta] {
			sum += sdpRes.PrimalX[pr[0]][pr[1]]
		}
		if math.Abs(sum) > 1e-13 {
			vTerms = append(vTerms, BivariateTerm{DegX1: beta.DegX1, DegX2: beta.DegX2, Coeff: sum})
		}
	}
	vCanon, _ := canonicalizeBivariate(vTerms)
	return vCanon, true, nil
}

// VerifySOSLyapunovStability2D certifies global asymptotic stability of the origin for a 2D
// nonlinear polynomial system dx1/dt = F1(x1, x2), dx2/dt = F2(x1, x2) via Parrilo SOS Lyapunov
// Positivstellensatz certificates on V(x) - eps*||x||^2 and -dV/dt(x) - eps*||x||^2.
func VerifySOSLyapunovStability2D(req SOSLyapunovRequest2D) (SOSLyapunovResult2D, error) {
	if len(req.F1) == 0 && len(req.F2) == 0 {
		return SOSLyapunovResult2D{}, ErrInvalidProgram
	}
	f1, err := canonicalizeBivariate(req.F1)
	if err != nil {
		return SOSLyapunovResult2D{}, err
	}
	f2, err := canonicalizeBivariate(req.F2)
	if err != nil {
		return SOSLyapunovResult2D{}, err
	}
	for _, t := range f1 {
		if t.DegX1 == 0 && t.DegX2 == 0 && math.Abs(t.Coeff) > 1e-12 {
			return SOSLyapunovResult2D{}, fmt.Errorf("%w: F1(0,0) must vanish at equilibrium (0,0)", ErrInvalidProgram)
		}
	}
	for _, t := range f2 {
		if t.DegX1 == 0 && t.DegX2 == 0 && math.Abs(t.Coeff) > 1e-12 {
			return SOSLyapunovResult2D{}, fmt.Errorf("%w: F2(0,0) must vanish at equilibrium (0,0)", ErrInvalidProgram)
		}
	}

	eps := req.Epsilon
	if eps <= 0 {
		eps = 0.1
	}
	if math.IsNaN(eps) || math.IsInf(eps, 0) {
		return SOSLyapunovResult2D{}, ErrInvalidProgram
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-9
	}

	var vPoly []BivariateTerm
	if len(req.CandidateV) > 0 {
		vPoly, err = canonicalizeBivariate(req.CandidateV)
		if err != nil || len(vPoly) == 0 {
			return SOSLyapunovResult2D{}, ErrInvalidProgram
		}
	} else {
		degV := req.SynthesisDegree
		if degV <= 0 {
			degV = 2
		}
		if degV < 2 || degV%2 != 0 {
			return SOSLyapunovResult2D{}, ErrInvalidProgram
		}
		synthV, ok, synthErr := synthesizeSOSLyapunov2D(f1, f2, degV, eps, tol)
		if synthErr != nil {
			return SOSLyapunovResult2D{}, synthErr
		}
		if !ok {
			return SOSLyapunovResult2D{
				Epsilon:                      eps,
				GloballyAsymptoticallyStable: false,
			}, nil
		}
		vPoly = synthV
	}

	radial := []BivariateTerm{{2, 0, eps}, {0, 2, eps}}
	vMinusEps := addBivariatePoly(vPoly, radial, -1.0)

	dvdx1 := partialDerivBivariate(vPoly, true)
	dvdx2 := partialDerivBivariate(vPoly, false)
	vDot := addBivariatePoly(mulBivariatePoly(dvdx1, f1), mulBivariatePoly(dvdx2, f2), 1.0)
	negVDot := addBivariatePoly(nil, vDot, -1.0)
	negVDotMinusEps := addBivariatePoly(negVDot, radial, -1.0)

	posCert, err := VerifyBivariateSOS(BivariateSOSRequest{
		Polynomial: vMinusEps,
		Tolerance:  tol,
	})
	if err != nil {
		return SOSLyapunovResult2D{}, err
	}
	decCert, err := VerifyBivariateSOS(BivariateSOSRequest{
		Polynomial: negVDotMinusEps,
		Tolerance:  tol,
	})
	if err != nil {
		return SOSLyapunovResult2D{}, err
	}

	stable := posCert.SOSCertificateVerified && decCert.SOSCertificateVerified
	return SOSLyapunovResult2D{
		LyapunovV:                    vPoly,
		NegLieDerivativeVdot:         negVDot,
		Epsilon:                      eps,
		PositivityCertificate:        posCert,
		DecreaseCertificate:          decCert,
		GloballyAsymptoticallyStable: stable,
	}, nil
}
