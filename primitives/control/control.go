package control

import (
	"errors"
	"math"
)

var (
	// ErrInvalidMatrixDimensions is returned when state/measurement matrices have incompatible sizes.
	ErrInvalidMatrixDimensions = errors.New("control: incompatible matrix or vector dimensions")
	// ErrSingularMatrix is returned when matrix inversion fails due to singularity.
	ErrSingularMatrix = errors.New("control: singular matrix encountered")
)

// KalmanFilter implements a linear discrete-time Kalman Filter with Joseph-form covariance updates.
type KalmanFilter struct {
	X [][]float64 // n x 1 state estimate
	P [][]float64 // n x n error covariance
	F [][]float64 // n x n state transition matrix
	B [][]float64 // n x m control input matrix (optional)
	H [][]float64 // k x n observation matrix
	Q [][]float64 // n x n process noise covariance
	R [][]float64 // k x k measurement noise covariance
}

// NewKalmanFilter initializes a discrete-time Kalman Filter.
func NewKalmanFilter(x0 []float64, p0, f, b, h, q, r [][]float64) (*KalmanFilter, error) {
	n := len(x0)
	if n == 0 || len(p0) != n || len(f) != n || len(q) != n || len(h) == 0 || len(r) != len(h) {
		return nil, ErrInvalidMatrixDimensions
	}
	xCol := make([][]float64, n)
	for i := 0; i < n; i++ {
		xCol[i] = []float64{x0[i]}
	}
	return &KalmanFilter{
		X: xCol,
		P: cloneMat(p0),
		F: cloneMat(f),
		B: cloneMat(b),
		H: cloneMat(h),
		Q: cloneMat(q),
		R: cloneMat(r),
	}, nil
}

// Predict advances the state estimate X = F*X + B*u and covariance P = F*P*F^T + Q.
func (kf *KalmanFilter) Predict(u []float64) ([]float64, error) {
	fx, err := matMul(kf.F, kf.X)
	if err != nil {
		return nil, err
	}
	if len(u) > 0 && len(kf.B) > 0 {
		uCol := make([][]float64, len(u))
		for i, v := range u {
			uCol[i] = []float64{v}
		}
		bu, err := matMul(kf.B, uCol)
		if err != nil {
			return nil, err
		}
		fx = matAdd(fx, bu)
	}
	kf.X = fx

	fp, err := matMul(kf.F, kf.P)
	if err != nil {
		return nil, err
	}
	fpft, err := matMul(fp, matTranspose(kf.F))
	if err != nil {
		return nil, err
	}
	kf.P = matAdd(fpft, kf.Q)
	return kf.State(), nil
}

// Update incorporates measurement z using the Joseph-form stabilized covariance update:
// P = (I - K*H)*P*(I - K*H)^T + K*R*K^T.
func (kf *KalmanFilter) Update(z []float64) ([]float64, error) {
	if len(z) != len(kf.H) {
		return nil, ErrInvalidMatrixDimensions
	}
	zCol := make([][]float64, len(z))
	for i, v := range z {
		zCol[i] = []float64{v}
	}
	hx, err := matMul(kf.H, kf.X)
	if err != nil {
		return nil, err
	}
	// Innovation y = z - H*X
	y := matSub(zCol, hx)

	// S = H*P*H^T + R
	hp, err := matMul(kf.H, kf.P)
	if err != nil {
		return nil, err
	}
	ht := matTranspose(kf.H)
	hpht, err := matMul(hp, ht)
	if err != nil {
		return nil, err
	}
	s := matAdd(hpht, kf.R)
	sInv, err := matInvert(s)
	if err != nil {
		return nil, err
	}

	// K = P * H^T * S^{-1}
	pht, err := matMul(kf.P, ht)
	if err != nil {
		return nil, err
	}
	kGain, err := matMul(pht, sInv)
	if err != nil {
		return nil, err
	}

	// X = X + K * y
	ky, err := matMul(kGain, y)
	if err != nil {
		return nil, err
	}
	kf.X = matAdd(kf.X, ky)

	// Joseph form: P = (I - K*H)*P*(I - K*H)^T + K*R*K^T
	n := len(kf.X)
	kh, err := matMul(kGain, kf.H)
	if err != nil {
		return nil, err
	}
	iMinusKH := matSub(matIdentity(n), kh)
	term1a, _ := matMul(iMinusKH, kf.P)
	term1, _ := matMul(term1a, matTranspose(iMinusKH))
	kr, _ := matMul(kGain, kf.R)
	term2, _ := matMul(kr, matTranspose(kGain))
	kf.P = matAdd(term1, term2)

	return kf.State(), nil
}

// State returns a flat slice copy of the current state vector X.
func (kf *KalmanFilter) State() []float64 {
	out := make([]float64, len(kf.X))
	for i := range kf.X {
		out[i] = kf.X[i][0]
	}
	return out
}

// LQRResult holds the solution to the infinite-horizon Discrete Algebraic Riccati Equation (DARE).
type LQRResult struct {
	GainK      [][]float64 `json:"gain_k"`
	CostP      [][]float64 `json:"cost_p"`
	Iterations int         `json:"iterations"`
	Residual   float64     `json:"residual"`
}

// SolveDiscreteLQR solves the infinite-horizon discrete-time LQR problem:
// min sum (x_k^T Q x_k + u_k^T R u_k) s.t. x_{k+1} = A x_k + B u_k
// via fixed-point iteration on the Discrete Algebraic Riccati Equation (DARE), returning K where u_k = -K x_k.
func SolveDiscreteLQR(a, b, q, r [][]float64, maxIter int, tol float64) (LQRResult, error) {
	n := len(a)
	if n == 0 || len(b) != n || len(q) != n || len(r) == 0 {
		return LQRResult{}, ErrInvalidMatrixDimensions
	}
	if maxIter <= 0 {
		maxIter = 500
	}
	if tol <= 0 {
		tol = 1e-10
	}

	p := cloneMat(q)
	at := matTranspose(a)
	bt := matTranspose(b)
	var residual float64
	iters := 0

	for it := 1; it <= maxIter; it++ {
		iters = it
		// P_{t+1} = Q + A^T P A - A^T P B (R + B^T P B)^{-1} B^T P A
		atp, err := matMul(at, p)
		if err != nil {
			return LQRResult{}, err
		}
		atpa, err := matMul(atp, a)
		if err != nil {
			return LQRResult{}, err
		}
		atpb, err := matMul(atp, b)
		if err != nil {
			return LQRResult{}, err
		}
		btp, err := matMul(bt, p)
		if err != nil {
			return LQRResult{}, err
		}
		btpb, err := matMul(btp, b)
		if err != nil {
			return LQRResult{}, err
		}
		rPlusBTPB := matAdd(r, btpb)
		invTerm, err := matInvert(rPlusBTPB)
		if err != nil {
			return LQRResult{}, err
		}
		btpa, err := matMul(btp, a)
		if err != nil {
			return LQRResult{}, err
		}
		mid, err := matMul(atpb, invTerm)
		if err != nil {
			return LQRResult{}, err
		}
		corr, err := matMul(mid, btpa)
		if err != nil {
			return LQRResult{}, err
		}
		pNext := matSub(matAdd(q, atpa), corr)

		residual = matMaxAbsDiff(pNext, p)
		p = pNext
		if residual <= tol {
			break
		}
	}

	// K = (R + B^T P B)^{-1} B^T P A
	btp, _ := matMul(bt, p)
	btpb, _ := matMul(btp, b)
	invTerm, err := matInvert(matAdd(r, btpb))
	if err != nil {
		return LQRResult{}, err
	}
	btpa, _ := matMul(btp, a)
	gainK, err := matMul(invTerm, btpa)
	if err != nil {
		return LQRResult{}, err
	}

	return LQRResult{
		GainK:      gainK,
		CostP:      p,
		Iterations: iters,
		Residual:   residual,
	}, nil
}

// PIDController implements a discrete PID controller with integral clamping anti-windup.
type PIDController struct {
	Kp       float64
	Ki       float64
	Kd       float64
	OutMin   float64
	OutMax   float64
	integral float64
	prevErr  float64
	hasPrev  bool
}

// ZieglerNicholsPID computes classic Ziegler-Nichols closed-loop PID gains from ultimate gain Ku and oscillation period Tu.
func ZieglerNicholsPID(ku, tu, outMin, outMax float64) *PIDController {
	return &PIDController{
		Kp:     0.6 * ku,
		Ki:     1.2 * ku / tu,
		Kd:     0.075 * ku * tu,
		OutMin: outMin,
		OutMax: outMax,
	}
}

// Step computes the control signal u(t) for setpoint - measurement over time step dt with anti-windup.
func (pid *PIDController) Step(setpoint, measurement, dt float64) float64 {
	if dt <= 0 {
		dt = 0.01
	}
	errVal := setpoint - measurement
	deriv := 0.0
	if pid.hasPrev {
		deriv = (errVal - pid.prevErr) / dt
	}
	pid.prevErr = errVal
	pid.hasPrev = true

	candidateInt := pid.integral + errVal*dt
	rawOut := pid.Kp*errVal + pid.Ki*candidateInt + pid.Kd*deriv

	clamped := rawOut
	if pid.OutMax > pid.OutMin {
		if clamped > pid.OutMax {
			clamped = pid.OutMax
		} else if clamped < pid.OutMin {
			clamped = pid.OutMin
		}
	}
	// Anti-windup: only integrate if not saturating in the same direction as the error
	if rawOut == clamped || (rawOut > clamped && errVal < 0) || (rawOut < clamped && errVal > 0) {
		pid.integral = candidateInt
	}
	return clamped
}

func cloneMat(m [][]float64) [][]float64 {
	if len(m) == 0 {
		return nil
	}
	out := make([][]float64, len(m))
	for i := range m {
		out[i] = make([]float64, len(m[i]))
		copy(out[i], m[i])
	}
	return out
}

func matIdentity(n int) [][]float64 {
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		out[i][i] = 1.0
	}
	return out
}

func matTranspose(a [][]float64) [][]float64 {
	r := len(a)
	c := len(a[0])
	out := make([][]float64, c)
	for j := 0; j < c; j++ {
		out[j] = make([]float64, r)
		for i := 0; i < r; i++ {
			out[j][i] = a[i][j]
		}
	}
	return out
}

func matAdd(a, b [][]float64) [][]float64 {
	out := make([][]float64, len(a))
	for i := range a {
		out[i] = make([]float64, len(a[i]))
		for j := range a[i] {
			out[i][j] = a[i][j] + b[i][j]
		}
	}
	return out
}

func matSub(a, b [][]float64) [][]float64 {
	out := make([][]float64, len(a))
	for i := range a {
		out[i] = make([]float64, len(a[i]))
		for j := range a[i] {
			out[i][j] = a[i][j] - b[i][j]
		}
	}
	return out
}

func matMul(a, b [][]float64) ([][]float64, error) {
	if len(a) == 0 || len(b) == 0 || len(a[0]) != len(b) {
		return nil, ErrInvalidMatrixDimensions
	}
	r := len(a)
	k := len(b)
	c := len(b[0])
	out := make([][]float64, r)
	for i := 0; i < r; i++ {
		out[i] = make([]float64, c)
		for p := 0; p < k; p++ {
			aip := a[i][p]
			for j := 0; j < c; j++ {
				out[i][j] += aip * b[p][j]
			}
		}
	}
	return out, nil
}

func matMaxAbsDiff(a, b [][]float64) float64 {
	maxDiff := 0.0
	for i := range a {
		for j := range a[i] {
			if d := math.Abs(a[i][j] - b[i][j]); d > maxDiff {
				maxDiff = d
			}
		}
	}
	return maxDiff
}

func matInvert(a [][]float64) ([][]float64, error) {
	n := len(a)
	if n == 0 || len(a[0]) != n {
		return nil, ErrInvalidMatrixDimensions
	}
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], a[i])
		aug[i][n+i] = 1.0
	}
	for col := 0; col < n; col++ {
		pivot := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[pivot][col]) {
				pivot = r
			}
		}
		if math.Abs(aug[pivot][col]) < 1e-12 {
			return nil, ErrSingularMatrix
		}
		aug[col], aug[pivot] = aug[pivot], aug[col]
		div := aug[col][col]
		for j := 0; j < 2*n; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < n; r++ {
			if r != col {
				f := aug[r][col]
				for j := 0; j < 2*n; j++ {
					aug[r][j] -= f * aug[col][j]
				}
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = make([]float64, n)
		copy(inv[i], aug[i][n:])
	}
	return inv, nil
}
