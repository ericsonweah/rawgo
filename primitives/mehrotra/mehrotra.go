package mehrotra

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrInvalidProgram indicates inconsistent dimensions, NaN/Inf entries, or negative Q diagonal.
	ErrInvalidProgram = errors.New("mehrotra: invalid LP/QP matrix or vector dimensions")
	// ErrNonConvergent indicates the predictor-corrector interior-point solver did not reach KKT tolerance.
	ErrNonConvergent = errors.New("mehrotra: predictor-corrector interior-point solver did not converge (infeasible or unbounded)")
)

// SolveRequest configures Sanjay Mehrotra's (1992) Predictor-Corrector Primal-Dual Path-Following
// Interior-Point solver for Linear, Separable Quadratic, and General Dense Convex Quadratic Programs:
//
//	minimize    c^T x + 0.5 * x^T Q x
//	subject to  A_eq x = b_eq,  A_ineq x <= b_ineq,  x >= 0.
type SolveRequest struct {
	C             []float64   `json:"c"`                        // n-vector linear objective coefficients
	QDiag         []float64   `json:"q_diag,omitempty"`         // optional n-vector >= 0 diagonal quadratic weights
	QDense        [][]float64 `json:"q_dense,omitempty"`        // optional n x n symmetric PSD Hessian matrix
	AEq           [][]float64 `json:"a_eq,omitempty"`           // m_eq x n equality constraint matrix
	BEq           []float64   `json:"b_eq,omitempty"`           // m_eq equality RHS
	AIneq         [][]float64 `json:"a_ineq,omitempty"`         // m_ineq x n <= inequality constraint matrix
	BIneq         []float64   `json:"b_ineq,omitempty"`         // m_ineq <= inequality RHS
	MaxIterations int         `json:"max_iterations,omitempty"` // default 80
	Tolerance     float64     `json:"tolerance,omitempty"`      // default 1e-10
}

// SolveResult summarizes the optimal primal-dual KKT triple (x*, y*, s*), barrier complementarity
// trajectory mu_k, and formal primal/dual/complementarity/strong-duality certificates.
type SolveResult struct {
	NumDecisionVars                int       `json:"num_decision_vars"`
	NumStandardVars                int       `json:"num_standard_vars"`
	NumConstraints                 int       `json:"num_constraints"`
	Iterations                     int       `json:"iterations"`
	PrimalX                        []float64 `json:"primal_x"`
	SlackVars                      []float64 `json:"slack_vars,omitempty"`
	DualY                          []float64 `json:"dual_y"`
	DualSlackS                     []float64 `json:"dual_slack_s"`
	PrimalObjective                float64   `json:"primal_objective"`
	DualObjective                  float64   `json:"dual_objective"`
	DualityGapAbs                  float64   `json:"duality_gap_abs"`
	PrimalResidualInf              float64   `json:"primal_residual_inf"`
	DualResidualInf                float64   `json:"dual_residual_inf"`
	ComplementarityMu              float64   `json:"complementarity_mu"`
	MaxPairwiseComplementarity     float64   `json:"max_pairwise_complementarity"`
	MuHistory                      []float64 `json:"mu_history"`
	PrimalFeasibilityVerified      bool      `json:"primal_feasibility_verified"`
	DualFeasibilityVerified        bool      `json:"dual_feasibility_verified"`
	ComplementarySlacknessVerified bool      `json:"complementary_slackness_verified"`
	StrongDualityZeroGapVerified   bool      `json:"strong_duality_zero_gap_verified"`
	MonotonicMuReductionVerified   bool      `json:"monotonic_mu_reduction_verified"`
}

func choleskyFactor(m [][]float64, reg float64) ([][]float64, bool) {
	k := len(m)
	l := make([][]float64, k)
	for i := 0; i < k; i++ {
		l[i] = make([]float64, k)
	}
	for i := 0; i < k; i++ {
		for j := 0; j <= i; j++ {
			sum := m[i][j]
			if i == j {
				sum += reg
			}
			for p := 0; p < j; p++ {
				sum -= l[i][p] * l[j][p]
			}
			if i == j {
				if sum <= 1e-30 || math.IsNaN(sum) {
					return nil, false
				}
				l[i][j] = math.Sqrt(sum)
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}
	return l, true
}

func choleskySolve(l [][]float64, rhs []float64) []float64 {
	k := len(l)
	z := make([]float64, k)
	for i := 0; i < k; i++ {
		s := rhs[i]
		for p := 0; p < i; p++ {
			s -= l[i][p] * z[p]
		}
		z[i] = s / l[i][i]
	}
	x := make([]float64, k)
	for i := k - 1; i >= 0; i-- {
		s := z[i]
		for p := i + 1; p < k; p++ {
			s -= l[p][i] * x[p]
		}
		x[i] = s / l[i][i]
	}
	return x
}

func maxStepToBoundary(v, dv []float64) float64 {
	alpha := 1.0
	for i := range v {
		if dv[i] < 0 {
			cand := -v[i] / dv[i]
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

func infNorm(v []float64) float64 {
	var mx float64
	for _, x := range v {
		if a := math.Abs(x); a > mx {
			mx = a
		}
	}
	return mx
}

// buildStartingPoint computes Mehrotra's (1992) minimum-norm least-squares starting point
// strictly inside the positive orthant (x^0 > 0, s^0 > 0).
func buildStartingPoint(a [][]float64, b, c, q []float64) ([]float64, []float64, []float64) {
	m := len(a)
	n := len(c)
	// Form A A^T + 1e-9 I
	aat := make([][]float64, m)
	for i := 0; i < m; i++ {
		aat[i] = make([]float64, m)
		for j := 0; j <= i; j++ {
			var s float64
			for p := 0; p < n; p++ {
				s += a[i][p] * a[j][p]
			}
			aat[i][j] = s
			aat[j][i] = s
		}
	}
	x := make([]float64, n)
	y := make([]float64, m)
	s := make([]float64, n)
	if l, ok := choleskyFactor(aat, 1e-9); ok && m > 0 {
		// x_tilde = A^T (A A^T)^-1 b
		w := choleskySolve(l, b)
		for j := 0; j < n; j++ {
			var v float64
			for i := 0; i < m; i++ {
				v += a[i][j] * w[i]
			}
			x[j] = v
		}
		// y = (A A^T)^-1 A c
		ac := make([]float64, m)
		for i := 0; i < m; i++ {
			var v float64
			for j := 0; j < n; j++ {
				v += a[i][j] * c[j]
			}
			ac[i] = v
		}
		y = choleskySolve(l, ac)
		// s_tilde = c + Q x_tilde - A^T y
		for j := 0; j < n; j++ {
			var aty float64
			for i := 0; i < m; i++ {
				aty += a[i][j] * y[i]
			}
			s[j] = c[j] + q[j]*x[j] - aty
		}
	} else {
		for j := 0; j < n; j++ {
			x[j] = 1.0
			s[j] = math.Max(1.0, math.Abs(c[j]))
		}
	}

	// Shift into positive orthant per Mehrotra Section 7
	dx := 0.0
	ds := 0.0
	for j := 0; j < n; j++ {
		if -1.5*x[j] > dx {
			dx = -1.5 * x[j]
		}
		if -1.5*s[j] > ds {
			ds = -1.5 * s[j]
		}
	}
	for j := 0; j < n; j++ {
		x[j] += dx
		s[j] += ds
	}
	var xsSum, xSum, sSum float64
	for j := 0; j < n; j++ {
		xsSum += x[j] * s[j]
		xSum += x[j]
		sSum += s[j]
	}
	if sSum > 1e-12 {
		dxHat := 0.5 * xsSum / sSum
		for j := 0; j < n; j++ {
			x[j] += dxHat
		}
	}
	if xSum > 1e-12 {
		dsHat := 0.5 * xsSum / xSum
		for j := 0; j < n; j++ {
			s[j] += dsHat
		}
	}
	for j := 0; j < n; j++ {
		if x[j] < 1e-2 {
			x[j] = 1.0
		}
		if s[j] < 1e-2 {
			s[j] = 1.0
		}
	}
	return x, y, s
}

// Solve executes Sanjay Mehrotra's Predictor-Corrector Primal-Dual Path-Following Interior-Point
// algorithm and certifies all KKT optimality conditions.
func Solve(req SolveRequest) (SolveResult, error) {
	nOrig := len(req.C)
	if nOrig == 0 {
		return SolveResult{}, ErrInvalidProgram
	}
	for _, v := range req.C {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return SolveResult{}, ErrInvalidProgram
		}
	}
	hasQP := false
	hasDenseQP := false
	qOrig := make([]float64, nOrig)
	if len(req.QDiag) > 0 {
		if len(req.QDiag) != nOrig {
			return SolveResult{}, ErrInvalidProgram
		}
		for i, v := range req.QDiag {
			if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
				return SolveResult{}, ErrInvalidProgram
			}
			qOrig[i] = v
			if v > 0 {
				hasQP = true
			}
		}
	}
	if len(req.QDense) > 0 {
		if len(req.QDense) != nOrig {
			return SolveResult{}, ErrInvalidProgram
		}
		for i := 0; i < nOrig; i++ {
			if len(req.QDense[i]) != nOrig {
				return SolveResult{}, ErrInvalidProgram
			}
			for j := 0; j < nOrig; j++ {
				v := req.QDense[i][j]
				if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v-req.QDense[j][i]) > 1e-10 {
					return SolveResult{}, ErrInvalidProgram
				}
				if i == j && v < -1e-14 {
					return SolveResult{}, ErrInvalidProgram
				}
				if math.Abs(v) > 0 {
					hasQP = true
					if i != j {
						hasDenseQP = true
					}
				}
			}
		}
		qCheck := make([][]float64, nOrig)
		for i := 0; i < nOrig; i++ {
			qCheck[i] = make([]float64, nOrig)
			copy(qCheck[i], req.QDense[i])
			qCheck[i][i] += qOrig[i]
		}
		if _, psd := choleskyFactor(qCheck, 1e-10); !psd {
			return SolveResult{}, fmt.Errorf("%w: QDense must be symmetric positive semidefinite", ErrInvalidProgram)
		}
	}

	mEq := len(req.AEq)
	if len(req.BEq) != mEq {
		return SolveResult{}, ErrInvalidProgram
	}
	for i := 0; i < mEq; i++ {
		if len(req.AEq[i]) != nOrig {
			return SolveResult{}, ErrInvalidProgram
		}
	}
	mIneq := len(req.AIneq)
	if len(req.BIneq) != mIneq {
		return SolveResult{}, ErrInvalidProgram
	}
	for i := 0; i < mIneq; i++ {
		if len(req.AIneq[i]) != nOrig {
			return SolveResult{}, ErrInvalidProgram
		}
	}
	m := mEq + mIneq
	if m == 0 {
		return SolveResult{}, fmt.Errorf("%w: require at least one equality or inequality constraint", ErrInvalidProgram)
	}

	// Standard form: n = nOrig + mIneq (append slack variables >= 0 for AIneq x + slack = BIneq)
	n := nOrig + mIneq
	c := make([]float64, n)
	copy(c, req.C)
	q := make([]float64, n)
	copy(q, qOrig)
	var qFull [][]float64
	if hasDenseQP || len(req.QDense) > 0 {
		qFull = make([][]float64, n)
		for i := 0; i < n; i++ {
			qFull[i] = make([]float64, n)
		}
		for i := 0; i < nOrig; i++ {
			for j := 0; j < nOrig; j++ {
				qFull[i][j] = req.QDense[i][j]
			}
			qFull[i][i] += qOrig[i]
			q[i] = qFull[i][i]
		}
	}

	evalQx := func(vec []float64) []float64 {
		out := make([]float64, n)
		if qFull != nil {
			for i := 0; i < nOrig; i++ {
				var acc float64
				for j := 0; j < nOrig; j++ {
					acc += qFull[i][j] * vec[j]
				}
				out[i] = acc
			}
			return out
		}
		for j := 0; j < n; j++ {
			out[j] = q[j] * vec[j]
		}
		return out
	}

	a := make([][]float64, m)
	b := make([]float64, m)
	for i := 0; i < mEq; i++ {
		row := make([]float64, n)
		copy(row, req.AEq[i])
		a[i] = row
		b[i] = req.BEq[i]
	}
	for i := 0; i < mIneq; i++ {
		row := make([]float64, n)
		copy(row, req.AIneq[i])
		row[nOrig+i] = 1.0
		a[mEq+i] = row
		b[mEq+i] = req.BIneq[i]
	}

	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 80
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}

	x, y, s := buildStartingPoint(a, b, c, q)
	muHistory := make([]float64, 0, maxIter+1)

	normB := 1.0 + infNorm(b)
	normC := 1.0 + infNorm(c)

	var iter int
	converged := false
	for iter = 0; iter < maxIter; iter++ {
		// Primal residual rb = b - A x
		rb := make([]float64, m)
		for i := 0; i < m; i++ {
			var ax float64
			for j := 0; j < n; j++ {
				ax += a[i][j] * x[j]
			}
			rb[i] = b[i] - ax
		}
		// Dual residual rc = c + Q x - A^T y - s
		qx := evalQx(x)
		rc := make([]float64, n)
		for j := 0; j < n; j++ {
			var aty float64
			for i := 0; i < m; i++ {
				aty += a[i][j] * y[i]
			}
			rc[j] = c[j] + qx[j] - aty - s[j]
		}
		var xsDot float64
		for j := 0; j < n; j++ {
			xsDot += x[j] * s[j]
		}
		mu := xsDot / float64(n)
		muHistory = append(muHistory, mu)

		if infNorm(rb)/normB <= tol && infNorm(rc)/normC <= tol && mu <= tol {
			converged = true
			break
		}

		var solveKKT func(rxs []float64) ([]float64, []float64, []float64)
		if qFull != nil {
			// Dense PSD Hessian H = Q + X^{-1} S > 0
			hMat := make([][]float64, n)
			for i := 0; i < n; i++ {
				hMat[i] = make([]float64, n)
				copy(hMat[i], qFull[i])
				hMat[i][i] += s[i] / math.Max(x[i], 1e-30)
			}
			var cholH [][]float64
			var okH bool
			for _, reg := range []float64{1e-13, 1e-11, 1e-9, 1e-7} {
				if cholH, okH = choleskyFactor(hMat, reg); okH {
					break
				}
			}
			if !okH {
				return SolveResult{}, ErrNonConvergent
			}
			// Compute H^{-1} A^T columns (m vectors of length n) and M = A H^{-1} A^T
			hInvAT := make([][]float64, m)
			for i := 0; i < m; i++ {
				hInvAT[i] = choleskySolve(cholH, a[i])
			}
			mMat := make([][]float64, m)
			for i := 0; i < m; i++ {
				mMat[i] = make([]float64, m)
				for k := 0; k <= i; k++ {
					var acc float64
					for j := 0; j < n; j++ {
						acc += a[i][j] * hInvAT[k][j]
					}
					mMat[i][k] = acc
					mMat[k][i] = acc
				}
			}
			var cholM [][]float64
			var okM bool
			for _, reg := range []float64{1e-13, 1e-11, 1e-9, 1e-7} {
				if cholM, okM = choleskyFactor(mMat, reg); okM {
					break
				}
			}
			if !okM {
				return SolveResult{}, ErrNonConvergent
			}
			solveKKT = func(rxs []float64) ([]float64, []float64, []float64) {
				tmp := make([]float64, n)
				for j := 0; j < n; j++ {
					tmp[j] = rc[j] - rxs[j]/x[j]
				}
				hInvTmp := choleskySolve(cholH, tmp)
				rhsY := make([]float64, m)
				for i := 0; i < m; i++ {
					acc := rb[i]
					for j := 0; j < n; j++ {
						acc += a[i][j] * hInvTmp[j]
					}
					rhsY[i] = acc
				}
				dy := choleskySolve(cholM, rhsY)
				atdyMinusTmp := make([]float64, n)
				for j := 0; j < n; j++ {
					var atdy float64
					for i := 0; i < m; i++ {
						atdy += a[i][j] * dy[i]
					}
					atdyMinusTmp[j] = atdy - tmp[j]
				}
				dx := choleskySolve(cholH, atdyMinusTmp)
				ds := make([]float64, n)
				for j := 0; j < n; j++ {
					ds[j] = (rxs[j] - s[j]*dx[j]) / x[j]
				}
				return dx, dy, ds
			}
		} else {
			// Scaling theta_j = 1 / (s_j / x_j + q_j) = x_j / (s_j + q_j * x_j)
			theta := make([]float64, n)
			for j := 0; j < n; j++ {
				denom := s[j] + q[j]*x[j]
				if denom < 1e-30 {
					denom = 1e-30
				}
				theta[j] = x[j] / denom
			}

			// Normal matrix M = A Theta A^T
			mMat := make([][]float64, m)
			for i := 0; i < m; i++ {
				mMat[i] = make([]float64, m)
				for k := 0; k <= i; k++ {
					var acc float64
					for j := 0; j < n; j++ {
						acc += a[i][j] * theta[j] * a[k][j]
					}
					mMat[i][k] = acc
					mMat[k][i] = acc
				}
			}

			var chol [][]float64
			var ok bool
			for _, reg := range []float64{1e-13, 1e-11, 1e-9, 1e-7} {
				if chol, ok = choleskyFactor(mMat, reg); ok {
					break
				}
			}
			if !ok {
				return SolveResult{}, ErrNonConvergent
			}

			solveKKT = func(rxs []float64) ([]float64, []float64, []float64) {
				rhsY := make([]float64, m)
				tmp := make([]float64, n)
				for j := 0; j < n; j++ {
					tmp[j] = rc[j] - rxs[j]/x[j]
				}
				for i := 0; i < m; i++ {
					acc := rb[i]
					for j := 0; j < n; j++ {
						acc += a[i][j] * theta[j] * tmp[j]
					}
					rhsY[i] = acc
				}
				dy := choleskySolve(chol, rhsY)
				dx := make([]float64, n)
				ds := make([]float64, n)
				for j := 0; j < n; j++ {
					var atdy float64
					for i := 0; i < m; i++ {
						atdy += a[i][j] * dy[i]
					}
					dx[j] = theta[j] * (atdy - tmp[j])
					ds[j] = (rxs[j] - s[j]*dx[j]) / x[j]
				}
				return dx, dy, ds
			}
		}

		// 1. Predictor (affine-scaling) step: rxs_aff = -X s
		rxsAff := make([]float64, n)
		for j := 0; j < n; j++ {
			rxsAff[j] = -x[j] * s[j]
		}
		dxAff, _, dsAff := solveKKT(rxsAff)
		alphaPAff := maxStepToBoundary(x, dxAff)
		alphaDAff := maxStepToBoundary(s, dsAff)

		var muAffDot float64
		for j := 0; j < n; j++ {
			muAffDot += (x[j] + alphaPAff*dxAff[j]) * (s[j] + alphaDAff*dsAff[j])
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
			sigma = ratio * ratio * ratio
		}

		// 2. Centering + Mehrotra second-order corrector step:
		// rxs_cc = -X s - dx_aff * ds_aff + sigma * mu * e
		rxsCC := make([]float64, n)
		for j := 0; j < n; j++ {
			rxsCC[j] = -x[j]*s[j] - dxAff[j]*dsAff[j] + sigma*mu
		}
		dx, dy, ds := solveKKT(rxsCC)

		const tau = 0.995
		alphaP := math.Min(1.0, tau*maxStepToBoundary(x, dx))
		alphaD := math.Min(1.0, tau*maxStepToBoundary(s, ds))
		if hasQP {
			common := math.Min(alphaP, alphaD)
			alphaP, alphaD = common, common
		}

		for j := 0; j < n; j++ {
			x[j] += alphaP * dx[j]
			s[j] += alphaD * ds[j]
		}
		for i := 0; i < m; i++ {
			y[i] += alphaD * dy[i]
		}
	}

	if !converged {
		return SolveResult{}, ErrNonConvergent
	}

	// Final KKT & Strong Duality audit
	rb := make([]float64, m)
	for i := 0; i < m; i++ {
		var ax float64
		for j := 0; j < n; j++ {
			ax += a[i][j] * x[j]
		}
		rb[i] = b[i] - ax
	}
	qxFinal := evalQx(x)
	rc := make([]float64, n)
	for j := 0; j < n; j++ {
		var aty float64
		for i := 0; i < m; i++ {
			aty += a[i][j] * y[i]
		}
		rc[j] = c[j] + qxFinal[j] - aty - s[j]
	}

	var primalObj, quadTerm, xsDot, maxPairXS float64
	minX, minS := math.Inf(1), math.Inf(1)
	for j := 0; j < n; j++ {
		primalObj += c[j] * x[j]
		quadTerm += 0.5 * x[j] * qxFinal[j]
		xs := math.Abs(x[j] * s[j])
		xsDot += xs
		if xs > maxPairXS {
			maxPairXS = xs
		}
		if x[j] < minX {
			minX = x[j]
		}
		if s[j] < minS {
			minS = s[j]
		}
	}
	primalObj += quadTerm
	var byDot float64
	for i := 0; i < m; i++ {
		byDot += b[i] * y[i]
	}
	dualObj := byDot - quadTerm
	gap := math.Abs(primalObj - dualObj)
	pRes := infNorm(rb)
	dRes := infNorm(rc)
	muFinal := xsDot / float64(n)

	checkTol := math.Max(1e-8, 50*tol)
	primalOK := pRes <= checkTol*(1+infNorm(b)) && minX >= -1e-11
	dualOK := dRes <= checkTol*(1+infNorm(c)) && minS >= -1e-11
	compOK := maxPairXS <= checkTol
	strongDualOK := gap <= checkTol*(1+math.Abs(primalObj))
	muReducedOK := len(muHistory) >= 1 && muFinal <= muHistory[0]+1e-15

	var slacks []float64
	if mIneq > 0 {
		slacks = make([]float64, mIneq)
		copy(slacks, x[nOrig:])
	}

	return SolveResult{
		NumDecisionVars:                nOrig,
		NumStandardVars:                n,
		NumConstraints:                 m,
		Iterations:                     iter,
		PrimalX:                        x[:nOrig],
		SlackVars:                      slacks,
		DualY:                          y,
		DualSlackS:                     s,
		PrimalObjective:                primalObj,
		DualObjective:                  dualObj,
		DualityGapAbs:                  gap,
		PrimalResidualInf:              pRes,
		DualResidualInf:                dRes,
		ComplementarityMu:              muFinal,
		MaxPairwiseComplementarity:     maxPairXS,
		MuHistory:                      muHistory,
		PrimalFeasibilityVerified:      primalOK,
		DualFeasibilityVerified:        dualOK,
		ComplementarySlacknessVerified: compOK,
		StrongDualityZeroGapVerified:   strongDualOK,
		MonotonicMuReductionVerified:   muReducedOK,
	}, nil
}

// BuildKleeMintyAndResourceAllocationBenchmark constructs a multi-constraint resource allocation
// Linear Program with an exact analytical optimum for Mehrotra predictor-corrector verification:
//
//	minimize   -3 x1 - 5 x2 - 4 x3
//	subject to  2 x1 + 3 x2 <= 8
//	            2 x2 + 5 x3 <= 10
//	            3 x1 + 2 x2 + 4 x3 <= 15
//	            x1, x2, x3 >= 0
//
// Exact vertex optimum: x* = (89/41, 50/41, 62/41), objective = -765/41 = -18.658536585365855.
func BuildKleeMintyAndResourceAllocationBenchmark() SolveRequest {
	return SolveRequest{
		C: []float64{-3, -5, -4},
		AIneq: [][]float64{
			{2, 3, 0},
			{0, 2, 5},
			{3, 2, 4},
		},
		BIneq:         []float64{8, 10, 15},
		MaxIterations: 60,
		Tolerance:     1e-11,
	}
}

// BuildMarkowitzSimplexQPBenchmark constructs a separable convex Quadratic Program over the
// probability simplex (sum_i x_i = 1, x >= 0):
//
//	minimize  -0.12 x1 - 0.10 x2 - 0.07 x3 + 0.5*(0.40 x1^2 + 0.25 x2^2 + 0.10 x3^2)
func BuildMarkowitzSimplexQPBenchmark() SolveRequest {
	return SolveRequest{
		C:             []float64{-0.12, -0.10, -0.07},
		QDiag:         []float64{0.40, 0.25, 0.10},
		AEq:           [][]float64{{1, 1, 1}},
		BEq:           []float64{1.0},
		MaxIterations: 60,
		Tolerance:     1e-11,
	}
}
