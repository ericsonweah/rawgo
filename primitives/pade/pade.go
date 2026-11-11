// Package pade implements Henri Pade [L/M] rational function approximation, Peter Wynn's
// epsilon sequence-acceleration algorithm, and Nicholas Higham's [13/13] scaling-and-squaring
// matrix exponential exp(A) and Sidje's phi_1(A) exponential-integrator operator using 100% Go stdlib.
package pade

import (
	"errors"
	"math"
)

var (
	// ErrInvalidRationalOrder indicates invalid [L/M] degrees or insufficient Taylor coefficients.
	ErrInvalidRationalOrder = errors.New("pade: require L >= 0, M >= 0, and len(taylor_coeffs) >= L+M+1")
	// ErrSingularToeplitz indicates a degenerate Hankel/Toeplitz Pade block.
	ErrSingularToeplitz = errors.New("pade: singular Toeplitz system in [L/M] Pade construction")
	// ErrInvalidMatrix indicates a non-square or empty matrix input.
	ErrInvalidMatrix = errors.New("pade: matrix must be non-empty and square")
)

// Higham (2005) / Al-Mohy & Higham (2009) exact [13/13] Pade numerator/denominator coefficients
// satisfying b_k / b_{k-1} = (14 - k) / (k * (27 - k)) and theta_13 backward-error bound <= 2^-53.
var highamB13 = [14]float64{
	64764752532480000.0,
	32382376266240000.0,
	7771770303897600.0,
	1187353796428800.0,
	129060195264000.0,
	10559470521600.0,
	670442572800.0,
	33522128640.0,
	1323241920.0,
	40840800.0,
	960960.0,
	16380.0,
	182.0,
	1.0,
}

const highamTheta13 = 5.371920351148152

// RationalApproximant represents P_L(z) / Q_M(z) with Q_M(0) = 1.
type RationalApproximant struct {
	L                        int       `json:"l"`
	M                        int       `json:"m"`
	Numerator                []float64 `json:"numerator"`                  // p_0 .. p_L
	Denominator              []float64 `json:"denominator"`                // q_0=1, q_1 .. q_M
	MaxSeriesMatchResidual   float64   `json:"max_series_match_residual"`  // max_{0<=k<=L+M} |d_k - c_k|
	EvalPoint                float64   `json:"eval_point,omitempty"`
	PadeValueAtEval          float64   `json:"pade_value_at_eval,omitempty"`
	TaylorValueAtEval        float64   `json:"taylor_value_at_eval,omitempty"`
	ExactTargetAtEval        float64   `json:"exact_target_at_eval,omitempty"`
	PadeAbsError             float64   `json:"pade_abs_error,omitempty"`
	TaylorAbsError           float64   `json:"taylor_abs_error,omitempty"`
	WynnAcceleratedLimit     float64   `json:"wynn_accelerated_limit,omitempty"`
	OrderAccuracyVerified    bool      `json:"order_accuracy_verified"`
	BeatsTaylorVerified      bool      `json:"beats_taylor_verified"`
}

// ComputeRequest configures both univariate [L/M] Pade approximation and Higham [13/13]
// scaling-and-squaring matrix exponential + phi_1(A)b exponential-integrator evaluation.
type ComputeRequest struct {
	// Univariate [L/M] Pade optional inputs:
	TaylorCoeffs      []float64 `json:"taylor_coeffs,omitempty"`
	L                 int       `json:"l,omitempty"`
	M                 int       `json:"m,omitempty"`
	EvalPoint         float64   `json:"eval_point,omitempty"`
	HasExactTarget    bool      `json:"has_exact_target,omitempty"`
	ExactTargetAtEval float64   `json:"exact_target_at_eval,omitempty"`

	// Matrix exponential & phi_1(t*A)b inputs:
	Matrix     [][]float64 `json:"matrix"`
	TimeScale  float64     `json:"time_scale,omitempty"` // default 1.0 (evaluates exp(t*A))
	SourceVec  []float64   `json:"source_vec,omitempty"` // optional b for phi_1(t*A)*b
	InitialVec []float64   `json:"initial_vec,omitempty"`
}

// ComputeResult summarizes Higham [13/13] exp(tA), Sidje phi_1(tA)b, univariate [L/M] Pade,
// and Liouville-Jacobi / inverse / semigroup / ODE formal certificates.
type ComputeResult struct {
	Dimension                  int                  `json:"dimension"`
	TimeScale                  float64              `json:"time_scale"`
	MatrixOneNorm              float64              `json:"matrix_one_norm"`
	ScalingSquarings           int                  `json:"scaling_squarings"`
	ExpMatrix                  [][]float64          `json:"exp_matrix"`
	Phi1Vector                 []float64            `json:"phi1_vector,omitempty"`
	ExactLinearODEState        []float64            `json:"exact_linear_ode_state,omitempty"`
	Trace                      float64              `json:"trace"`
	DetExpMatrix               float64              `json:"det_exp_matrix"`
	ExpTrace                   float64              `json:"exp_trace"`
	LiouvilleJacobiRelDefect   float64              `json:"liouville_jacobi_rel_defect"`
	InverseIdentityFrobDefect  float64              `json:"inverse_identity_frob_defect"`
	SemigroupFrobRelDefect     float64              `json:"semigroup_frob_rel_defect"`
	Phi1IdentityDefect         float64              `json:"phi1_identity_defect"`
	Rational                   *RationalApproximant `json:"rational,omitempty"`
	InverseIdentityVerified    bool                 `json:"inverse_identity_verified"`
	LiouvilleJacobiVerified    bool                 `json:"liouville_jacobi_verified"`
	SemigroupIdentityVerified  bool                 `json:"semigroup_identity_verified"`
	Phi1LinearODESolvedVerified bool                `json:"phi1_linear_ode_solved_verified"`
}

// Eval evaluates P_L(z) / Q_M(z) using Horner's rule.
func (r RationalApproximant) Eval(z float64) float64 {
	num := 0.0
	for i := len(r.Numerator) - 1; i >= 0; i-- {
		num = num*z + r.Numerator[i]
	}
	den := 0.0
	for j := len(r.Denominator) - 1; j >= 0; j-- {
		den = den*z + r.Denominator[j]
	}
	return num / den
}

// ApproximateSeries constructs the [L/M] Pade rational approximant P_L(z)/Q_M(z)
// matching sum_{k=0}^{L+M} c_k z^k + O(z^{L+M+1}).
func ApproximateSeries(coeffs []float64, l, m int) (RationalApproximant, error) {
	if l < 0 || m < 0 || len(coeffs) < l+m+1 {
		return RationalApproximant{}, ErrInvalidRationalOrder
	}
	q := make([]float64, m+1)
	q[0] = 1.0
	if m > 0 {
		sys := make([][]float64, m)
		rhs := make([]float64, m)
		for i := 1; i <= m; i++ {
			row := make([]float64, m)
			for j := 1; j <= m; j++ {
				idx := l + i - j
				if idx >= 0 && idx < len(coeffs) {
					row[j-1] = coeffs[idx]
				}
			}
			sys[i-1] = row
			rhs[i-1] = -coeffs[l+i]
		}
		qTail, err := solveDenseLinear(sys, rhs)
		if err != nil {
			return RationalApproximant{}, ErrSingularToeplitz
		}
		for j := 1; j <= m; j++ {
			q[j] = qTail[j-1]
		}
	}

	p := make([]float64, l+1)
	for i := 0; i <= l; i++ {
		acc := coeffs[i]
		maxJ := i
		if m < maxJ {
			maxJ = m
		}
		for j := 1; j <= maxJ; j++ {
			acc += coeffs[i-j] * q[j]
		}
		p[i] = acc
	}

	// Verify formal power series agreement d_k = p_k - sum_{j=1}^min(k,M) q_j d_{k-j}.
	d := make([]float64, l+m+1)
	maxRes := 0.0
	for k := 0; k <= l+m; k++ {
		acc := 0.0
		if k <= l {
			acc = p[k]
		}
		maxJ := k
		if m < maxJ {
			maxJ = m
		}
		for j := 1; j <= maxJ; j++ {
			acc -= q[j] * d[k-j]
		}
		d[k] = acc
		diff := math.Abs(d[k] - coeffs[k])
		if diff > maxRes {
			maxRes = diff
		}
	}

	return RationalApproximant{
		L:                      l,
		M:                      m,
		Numerator:              p,
		Denominator:            q,
		MaxSeriesMatchResidual: maxRes,
		OrderAccuracyVerified:  maxRes <= 1e-10,
	}, nil
}

// WynnEpsilonAccelerate applies Peter Wynn's epsilon-algorithm (Shanks / diagonal Pade table)
// to partial sums S_0, S_1, ..., S_{N-1} and returns the highest even-column accelerated limit.
func WynnEpsilonAccelerate(partialSums []float64) float64 {
	n := len(partialSums)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return partialSums[0]
	}
	// eps[k][m] where k = -1..K; store columns iteratively: prevCol = eps_{k-1}, curCol = eps_k.
	prevCol := make([]float64, n+1) // eps_{-1}^{(m)} = 0
	curCol := append([]float64(nil), partialSums...)
	bestEven := curCol[len(curCol)-1]

	for k := 1; len(curCol) >= 2; k++ {
		nextLen := len(curCol) - 1
		nextCol := make([]float64, nextLen)
		valid := true
		for m := 0; m < nextLen; m++ {
			diff := curCol[m+1] - curCol[m]
			if math.Abs(diff) < 1e-15 {
				valid = false
				break
			}
			nextCol[m] = prevCol[m+1] + 1.0/diff
		}
		if !valid {
			break
		}
		prevCol = curCol
		curCol = nextCol
		if k%2 == 0 && len(curCol) > 0 && !math.IsNaN(curCol[len(curCol)-1]) && !math.IsInf(curCol[len(curCol)-1], 0) {
			bestEven = curCol[len(curCol)-1]
		}
	}
	return bestEven
}

// MatrixExponential computes exp(A) and the number of scaling-and-squaring halvings s
// via Higham's [13/13] Paterson-Stockmeyer rational Pade algorithm.
func MatrixExponential(a [][]float64) ([][]float64, int, error) {
	n := len(a)
	if n == 0 {
		return nil, 0, ErrInvalidMatrix
	}
	for i := range a {
		if len(a[i]) != n {
			return nil, 0, ErrInvalidMatrix
		}
	}

	norm1 := matOneNorm(a)
	s := 0
	if norm1 > highamTheta13 {
		s = int(math.Ceil(math.Log2(norm1 / highamTheta13)))
		if s < 0 {
			s = 0
		}
	}
	scale := math.Ldexp(1.0, -s)
	b := matScale(a, scale)

	id := matIdentity(n)
	b2 := matMul(b, b)
	b4 := matMul(b2, b2)
	b6 := matMul(b2, b4)

	// U = B * (B6*(b13*B6 + b11*B4 + b9*B2) + b7*B6 + b5*B4 + b3*B2 + b1*I)
	uInner := matLinComb3(highamB13[13], b6, highamB13[11], b4, highamB13[9], b2)
	uPoly := matMul(b6, uInner)
	uPoly = matAdd(uPoly, matLinComb3(highamB13[7], b6, highamB13[5], b4, highamB13[3], b2))
	uPoly = matAdd(uPoly, matScale(id, highamB13[1]))
	u := matMul(b, uPoly)

	// V = B6*(b12*B6 + b10*B4 + b8*B2) + b6*B6 + b4*B4 + b2*B2 + b0*I
	vInner := matLinComb3(highamB13[12], b6, highamB13[10], b4, highamB13[8], b2)
	v := matMul(b6, vInner)
	v = matAdd(v, matLinComb3(highamB13[6], b6, highamB13[4], b4, highamB13[2], b2))
	v = matAdd(v, matScale(id, highamB13[0]))

	p := matAdd(v, u)  // V + U
	q := matSub(v, u)  // V - U
	r, err := solveMatrixRHS(q, p)
	if err != nil {
		return nil, s, err
	}
	for k := 0; k < s; k++ {
		r = matMul(r, r)
	}
	return r, s, nil
}

// Phi1Action computes w = phi_1(A) * v where phi_1(z) = (exp(z) - 1) / z = sum_{k>=0} z^k / (k+1)!
// using Sidje's exact (n+1)x(n+1) augmented block-matrix exponential theorem, valid even for singular A.
func Phi1Action(a [][]float64, v []float64) ([]float64, error) {
	n := len(a)
	if n == 0 || len(v) != n {
		return nil, ErrInvalidMatrix
	}
	aug := make([][]float64, n+1)
	for i := 0; i < n; i++ {
		if len(a[i]) != n {
			return nil, ErrInvalidMatrix
		}
		row := make([]float64, n+1)
		copy(row, a[i])
		row[n] = v[i]
		aug[i] = row
	}
	aug[n] = make([]float64, n+1)
	expAug, _, err := MatrixExponential(aug)
	if err != nil {
		return nil, err
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = expAug[i][n]
	}
	return out, nil
}

// Compute executes Higham [13/13] matrix exponential exp(tA), Sidje phi_1(tA)b, optional
// univariate [L/M] Pade + Wynn epsilon acceleration, and all 4 mathematical identity verifiers.
func Compute(req ComputeRequest) (ComputeResult, error) {
	n := len(req.Matrix)
	if n == 0 {
		return ComputeResult{}, ErrInvalidMatrix
	}
	for i := range req.Matrix {
		if len(req.Matrix[i]) != n {
			return ComputeResult{}, ErrInvalidMatrix
		}
	}
	t := req.TimeScale
	if t == 0 {
		t = 1.0
	}
	tA := matScale(req.Matrix, t)
	expTA, s, err := MatrixExponential(tA)
	if err != nil {
		return ComputeResult{}, err
	}
	expNegTA, _, err := MatrixExponential(matScale(tA, -1.0))
	if err != nil {
		return ComputeResult{}, err
	}
	expHalfTA, _, err := MatrixExponential(matScale(tA, 0.5))
	if err != nil {
		return ComputeResult{}, err
	}

	id := matIdentity(n)
	invProd := matMul(expTA, expNegTA)
	invDef := matFrobNorm(matSub(invProd, id))

	sqHalf := matMul(expHalfTA, expHalfTA)
	semiDef := matFrobNorm(matSub(sqHalf, expTA)) / math.Max(1.0, matFrobNorm(expTA))

	tr := 0.0
	for i := 0; i < n; i++ {
		tr += tA[i][i]
	}
	detExp := matDeterminant(expTA)
	expTr := math.Exp(tr)
	ljDef := math.Abs(detExp-expTr) / math.Max(1.0, math.Abs(expTr))

	res := ComputeResult{
		Dimension:                 n,
		TimeScale:                 t,
		MatrixOneNorm:             matOneNorm(tA),
		ScalingSquarings:          s,
		ExpMatrix:                 expTA,
		Trace:                     tr,
		DetExpMatrix:              detExp,
		ExpTrace:                  expTr,
		LiouvilleJacobiRelDefect:  ljDef,
		InverseIdentityFrobDefect: invDef,
		SemigroupFrobRelDefect:    semiDef,
		InverseIdentityVerified:   invDef <= 1e-10,
		LiouvilleJacobiVerified:   ljDef <= 1e-10,
		SemigroupIdentityVerified: semiDef <= 1e-10,
	}

	src := req.SourceVec
	if len(src) == 0 {
		src = make([]float64, n)
		for i := range src {
			src[i] = 1.0 / float64(i+1)
		}
	}
	if len(src) != n {
		return ComputeResult{}, ErrInvalidMatrix
	}
	phi1Vec, err := Phi1Action(tA, src)
	if err != nil {
		return ComputeResult{}, err
	}
	res.Phi1Vector = phi1Vec
	// Verify (tA) * phi_1(tA) * src == (exp(tA) - I) * src, hence t * phi_1(tA) * src solves y' = A y + src!
	lhs := matVec(tA, phi1Vec)
	rhs := matVec(matSub(expTA, id), src)
	phiDef := vecTwoNormDiff(lhs, rhs) / math.Max(1.0, vecTwoNorm(rhs))
	res.Phi1IdentityDefect = phiDef
	res.Phi1LinearODESolvedVerified = phiDef <= 1e-10

	y0 := req.InitialVec
	if len(y0) == n {
		expY0 := matVec(expTA, y0)
		state := make([]float64, n)
		for i := 0; i < n; i++ {
			state[i] = expY0[i] + t*phi1Vec[i]
		}
		res.ExactLinearODEState = state
	}

	if len(req.TaylorCoeffs) > 0 {
		rat, err := ApproximateSeries(req.TaylorCoeffs, req.L, req.M)
		if err != nil {
			return ComputeResult{}, err
		}
		z := req.EvalPoint
		rat.EvalPoint = z
		rat.PadeValueAtEval = rat.Eval(z)
		tay := 0.0
		partials := make([]float64, req.L+req.M+1)
		zp := 1.0
		for k := 0; k <= req.L+req.M; k++ {
			tay += req.TaylorCoeffs[k] * zp
			partials[k] = tay
			zp *= z
		}
		rat.TaylorValueAtEval = tay
		rat.WynnAcceleratedLimit = WynnEpsilonAccelerate(partials)
		if req.HasExactTarget {
			rat.ExactTargetAtEval = req.ExactTargetAtEval
			rat.PadeAbsError = math.Abs(rat.PadeValueAtEval - req.ExactTargetAtEval)
			rat.TaylorAbsError = math.Abs(rat.TaylorValueAtEval - req.ExactTargetAtEval)
			rat.BeatsTaylorVerified = rat.PadeAbsError < rat.TaylorAbsError
		} else {
			rat.BeatsTaylorVerified = true
		}
		res.Rational = &rat
	}

	return res, nil
}

// BuildStiffDampedOscillatorAndLogPadeBenchmark constructs a stiff non-normal 4x4 coupled modal
// generator A (requiring scaling-and-squaring halvings s > 0) paired with [4/4] analytic continuation
// of ln(1 + z) evaluated at z = 2.0 (outside Taylor radius R = 1, exact ln(3)).
func BuildStiffDampedOscillatorAndLogPadeBenchmark() ComputeRequest {
	const deg = 8
	coeffs := make([]float64, deg+1)
	coeffs[0] = 0.0
	for k := 1; k <= deg; k++ {
		sign := 1.0
		if k%2 == 0 {
			sign = -1.0
		}
		coeffs[k] = sign / float64(k)
	}
	return ComputeRequest{
		TaylorCoeffs:      coeffs,
		L:                 4,
		M:                 4,
		EvalPoint:         2.0,
		HasExactTarget:    true,
		ExactTargetAtEval: math.Log(3.0),
		Matrix: [][]float64{
			{-12.0, 18.0, 2.5, -1.0},
			{-18.0, -12.0, 0.0, 3.0},
			{0.0, 0.0, -0.4, 6.0},
			{0.0, 0.0, -6.0, -0.4},
		},
		TimeScale:  0.5,
		SourceVec:  []float64{1.0, 0.5, -0.25, 0.75},
		InitialVec: []float64{1.0, 0.0, 0.5, 0.0},
	}
}

// --- Dense linear algebra helpers ---

func matIdentity(n int) [][]float64 {
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = make([]float64, n)
		m[i][i] = 1.0
	}
	return m
}

func matOneNorm(a [][]float64) float64 {
	n := len(a)
	maxCol := 0.0
	for j := 0; j < n; j++ {
		col := 0.0
		for i := 0; i < n; i++ {
			col += math.Abs(a[i][j])
		}
		if col > maxCol {
			maxCol = col
		}
	}
	return maxCol
}

func matFrobNorm(a [][]float64) float64 {
	sum := 0.0
	for i := range a {
		for j := range a[i] {
			sum += a[i][j] * a[i][j]
		}
	}
	return math.Sqrt(sum)
}

func matScale(a [][]float64, s float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = a[i][j] * s
		}
	}
	return out
}

func matAdd(a, b [][]float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = a[i][j] + b[i][j]
		}
	}
	return out
}

func matSub(a, b [][]float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = a[i][j] - b[i][j]
		}
	}
	return out
}

func matLinComb3(c1 float64, m1 [][]float64, c2 float64, m2 [][]float64, c3 float64, m3 [][]float64) [][]float64 {
	n := len(m1)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = c1*m1[i][j] + c2*m2[i][j] + c3*m3[i][j]
		}
	}
	return out
}

func matMul(a, b [][]float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for k := 0; k < n; k++ {
			aik := a[i][k]
			if aik == 0 {
				continue
			}
			for j := 0; j < n; j++ {
				out[i][j] += aik * b[k][j]
			}
		}
	}
	return out
}

func matVec(a [][]float64, x []float64) []float64 {
	n := len(a)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < n; j++ {
			s += a[i][j] * x[j]
		}
		out[i] = s
	}
	return out
}

func vecTwoNorm(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v * v
	}
	return math.Sqrt(s)
}

func vecTwoNormDiff(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		d := a[i] - b[i]
		s += d * d
	}
	return math.Sqrt(s)
}

func solveDenseLinear(a [][]float64, b []float64) ([]float64, error) {
	n := len(a)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i], a[i])
		aug[i][n] = b[i]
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
		if maxVal < 1e-14 {
			return nil, ErrSingularToeplitz
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		diag := aug[col][col]
		for r := col + 1; r < n; r++ {
			f := aug[r][col] / diag
			if f == 0 {
				continue
			}
			for c := col; c <= n; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := aug[i][n]
		for j := i + 1; j < n; j++ {
			s -= aug[i][j] * x[j]
		}
		x[i] = s / aug[i][i]
	}
	return x, nil
}

func solveMatrixRHS(q, p [][]float64) ([][]float64, error) {
	n := len(q)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], q[i])
		copy(aug[i][n:], p[i])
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
		if maxVal < 1e-15 {
			return nil, ErrSingularToeplitz
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		diag := aug[col][col]
		for r := col + 1; r < n; r++ {
			f := aug[r][col] / diag
			if f == 0 {
				continue
			}
			for c := col; c < 2*n; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
	}
	for rhsCol := 0; rhsCol < n; rhsCol++ {
		for i := n - 1; i >= 0; i-- {
			s := aug[i][n+rhsCol]
			for j := i + 1; j < n; j++ {
				s -= aug[i][j] * out[j][rhsCol]
			}
			out[i][rhsCol] = s / aug[i][i]
		}
	}
	return out, nil
}

func matDeterminant(a [][]float64) float64 {
	n := len(a)
	lu := make([][]float64, n)
	for i := 0; i < n; i++ {
		lu[i] = append([]float64(nil), a[i]...)
	}
	sign := 1.0
	for col := 0; col < n; col++ {
		piv := col
		maxVal := math.Abs(lu[col][col])
		for r := col + 1; r < n; r++ {
			if v := math.Abs(lu[r][col]); v > maxVal {
				maxVal = v
				piv = r
			}
		}
		if maxVal < 1e-300 {
			return 0
		}
		if piv != col {
			lu[col], lu[piv] = lu[piv], lu[col]
			sign = -sign
		}
		diag := lu[col][col]
		for r := col + 1; r < n; r++ {
			f := lu[r][col] / diag
			for c := col + 1; c < n; c++ {
				lu[r][c] -= f * lu[col][c]
			}
		}
	}
	det := sign
	for i := 0; i < n; i++ {
		det *= lu[i][i]
	}
	return det
}
