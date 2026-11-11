package riccati

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrInvalidDimensions indicates incompatible or empty A, B, Q, R matrices.
	ErrInvalidDimensions = errors.New("riccati: invalid or incompatible matrix dimensions")
	// ErrNonPositiveR indicates R is not symmetric positive-definite.
	ErrNonPositiveR = errors.New("riccati: control weight matrix R must be symmetric positive-definite")
	// ErrSingularIteration indicates a singular matrix during Sign-Function or Symplectic Doubling iteration.
	ErrSingularIteration = errors.New("riccati: singular matrix encountered (system may not be stabilizable/detectable)")
)

// SolveRequest configures Continuous-Time CARE ("continuous") or Discrete-Time DARE ("discrete")
// Algebraic Riccati Equation solving and Infinite-Horizon LQR synthesis.
type SolveRequest struct {
	Mode          string      `json:"mode,omitempty"`           // "continuous" (CARE, default) or "discrete" (DARE)
	A             [][]float64 `json:"a"`                        // n x n state dynamics matrix
	B             [][]float64 `json:"b"`                        // n x m control input matrix
	Q             [][]float64 `json:"q"`                        // n x n state cost matrix (symmetric PSD)
	R             [][]float64 `json:"r"`                        // m x m input cost matrix (symmetric PD)
	InitialState  []float64   `json:"initial_state,omitempty"`  // optional x_0 in R^n for Bellman cost verification
	MaxIterations int         `json:"max_iterations,omitempty"` // default 50
	Tolerance     float64     `json:"tolerance,omitempty"`      // default 1e-12
}

// SolveResult summarizes the stabilizing Riccati solution X, optimal LQR gain K, closed-loop A - BK,
// Bellman infinite-horizon cost x_0^T X x_0 vs trajectory rollout, and formal stability certificates.
type SolveResult struct {
	Mode                        string      `json:"mode"`
	Algorithm                   string      `json:"algorithm"`
	StateDim                    int         `json:"state_dim"`
	InputDim                    int         `json:"input_dim"`
	Iterations                  int         `json:"iterations"`
	SolutionX                   [][]float64 `json:"solution_x"`
	OptimalGainK                [][]float64 `json:"optimal_gain_k"`
	ClosedLoopMatrix            [][]float64 `json:"closed_loop_matrix"`
	RiccatiResidualFrobenius    float64     `json:"riccati_residual_frobenius"`
	SymmetryDefectFrobenius     float64     `json:"symmetry_defect_frobenius"`
	MinEigenvalueX              float64     `json:"min_eigenvalue_x"`
	StabilityMargin             float64     `json:"stability_margin"` // max Re(lambda) < 0 for CARE; spectral radius rho < 1 for DARE
	BellmanQuadraticCost        float64     `json:"bellman_quadratic_cost"`
	SimulatedRolloutCost        float64     `json:"simulated_rollout_cost"`
	BellmanRolloutAbsError      float64     `json:"bellman_rollout_abs_error"`
	SymmetricPSDVerified        bool        `json:"symmetric_psd_verified"`
	RiccatiResidualVerified     bool        `json:"riccati_residual_verified"`
	ClosedLoopStabilityVerified bool        `json:"closed_loop_stability_verified"`
	BellmanCostIdentityVerified bool        `json:"bellman_cost_identity_verified"`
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
		out[i] = make([]float64, len(a[i]))
		copy(out[i], a[i])
	}
	return out
}

func transposeMat(a [][]float64) [][]float64 {
	if len(a) == 0 {
		return nil
	}
	r, c := len(a), len(a[0])
	out := zerosMat(c, r)
	for i := 0; i < r; i++ {
		for j := 0; j < c; j++ {
			out[j][i] = a[i][j]
		}
	}
	return out
}

func addMat(a, b [][]float64, scaleB float64) [][]float64 {
	r, c := len(a), len(a[0])
	out := zerosMat(r, c)
	for i := 0; i < r; i++ {
		for j := 0; j < c; j++ {
			out[i][j] = a[i][j] + scaleB*b[i][j]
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

func symmetrizeMat(a [][]float64) [][]float64 {
	n := len(a)
	out := zerosMat(n, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			out[i][j] = 0.5 * (a[i][j] + a[j][i])
		}
	}
	return out
}

func frobeniusNorm(a [][]float64) float64 {
	var s float64
	for i := range a {
		for _, v := range a[i] {
			s += v * v
		}
	}
	return math.Sqrt(s)
}

func matVec(a [][]float64, x []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		var s float64
		for j, v := range a[i] {
			s += v * x[j]
		}
		out[i] = s
	}
	return out
}

func quadForm(x []float64, m [][]float64) float64 {
	mx := matVec(m, x)
	var s float64
	for i, xi := range x {
		s += xi * mx[i]
	}
	return s
}

// solveLinearMatrix solves M * X = RHS (n x n times n x k) via Gaussian elimination with partial pivoting.
func solveLinearMatrix(m, rhs [][]float64) ([][]float64, error) {
	n := len(m)
	cols := len(rhs[0])
	aug := zerosMat(n, n+cols)
	for i := 0; i < n; i++ {
		copy(aug[i][:n], m[i])
		copy(aug[i][n:], rhs[i])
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
		if best < 1e-14 {
			return nil, ErrSingularIteration
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		pv := aug[col][col]
		for j := col; j < n+cols; j++ {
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
			for j := col; j < n+cols; j++ {
				aug[r][j] -= f * aug[col][j]
			}
		}
	}
	out := zerosMat(n, cols)
	for i := 0; i < n; i++ {
		copy(out[i], aug[i][n:])
	}
	return out, nil
}

func invertMat(m [][]float64) ([][]float64, error) {
	return solveLinearMatrix(m, eyeMat(len(m)))
}

// isCholeskyPD checks if S is symmetric positive-definite.
func isCholeskyPD(s [][]float64) bool {
	n := len(s)
	l := zerosMat(n, n)
	for i := 0; i < n; i++ {
		if math.Abs(s[i][i]-s[i][i]) > 0 {
			return false
		}
		for j := 0; j <= i; j++ {
			if math.Abs(s[i][j]-s[j][i]) > 1e-9*(1.0+math.Abs(s[i][j])) {
				return false
			}
			sum := s[i][j]
			for k := 0; k < j; k++ {
				sum -= l[i][k] * l[j][k]
			}
			if i == j {
				if sum <= 1e-13 {
					return false
				}
				l[i][j] = math.Sqrt(sum)
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}
	return true
}

// jacobiMinEigenvalue computes the minimum eigenvalue of a symmetric matrix via cyclic Jacobi rotations.
func jacobiMinEigenvalue(s [][]float64) float64 {
	n := len(s)
	a := symmetrizeMat(s)
	for sweep := 0; sweep < 60; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if v := math.Abs(a[i][j]); v > maxOff {
					maxOff = v
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-15 {
			break
		}
		tau := (a[q][q] - a[p][p]) / (2.0 * a[p][q])
		var t float64
		if tau >= 0 {
			t = 1.0 / (tau + math.Hypot(1.0, tau))
		} else {
			t = -1.0 / (-tau + math.Hypot(1.0, tau))
		}
		c := 1.0 / math.Hypot(1.0, t)
		sn := t * c
		app, aqq, apq := a[p][p], a[q][q], a[p][q]
		a[p][p] = app - t*apq
		a[q][q] = aqq + t*apq
		a[p][q], a[q][p] = 0, 0
		for k := 0; k < n; k++ {
			if k == p || k == q {
				continue
			}
			akp, akq := a[k][p], a[k][q]
			a[k][p] = c*akp - sn*akq
			a[p][k] = a[k][p]
			a[k][q] = sn*akp + c*akq
			a[q][k] = a[k][q]
		}
	}
	minEv := a[0][0]
	for i := 1; i < n; i++ {
		if a[i][i] < minEv {
			minEv = a[i][i]
		}
	}
	return minEv
}

// solveContinuousLyapunov solves A^T P + P A = -C for symmetric C via Kronecker linear system.
func solveContinuousLyapunov(a, cMat [][]float64) ([][]float64, error) {
	n := len(a)
	N := n * n
	lhs := zerosMat(N, N)
	rhs := zerosMat(N, 1)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			row := i*n + j
			rhs[row][0] = -cMat[i][j]
			for k := 0; k < n; k++ {
				lhs[row][k*n+j] += a[k][i]
				lhs[row][i*n+k] += a[k][j]
			}
		}
	}
	vec, err := solveLinearMatrix(lhs, rhs)
	if err != nil {
		return nil, err
	}
	p := zerosMat(n, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			p[i][j] = 0.5 * (vec[i*n+j][0] + vec[j*n+i][0])
		}
	}
	return p, nil
}

// solveDiscreteLyapunov solves P - A^T P A = C for symmetric C via Kronecker linear system.
func solveDiscreteLyapunov(a, cMat [][]float64) ([][]float64, error) {
	n := len(a)
	N := n * n
	lhs := eyeMat(N)
	rhs := zerosMat(N, 1)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			row := i*n + j
			rhs[row][0] = cMat[i][j]
			for p := 0; p < n; p++ {
				for q := 0; q < n; q++ {
					lhs[row][p*n+q] -= a[p][i] * a[q][j]
				}
			}
		}
	}
	vec, err := solveLinearMatrix(lhs, rhs)
	if err != nil {
		return nil, err
	}
	out := zerosMat(n, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			out[i][j] = 0.5 * (vec[i*n+j][0] + vec[j*n+i][0])
		}
	}
	return out, nil
}

// estimateSpectralRadiusGelfand estimates rho(M) = lim ||M^(2^k)||_F^(1/2^k) accurately via matrix squaring.
func estimateSpectralRadiusGelfand(m [][]float64) float64 {
	cur := cloneMat(m)
	nrm := frobeniusNorm(cur)
	if nrm == 0 {
		return 0
	}
	logScale := 0.0
	for k := 0; k < 10; k++ {
		cur = mulMat(cur, cur)
		fn := frobeniusNorm(cur)
		if fn == 0 {
			return 0
		}
		// Normalize to avoid overflow/underflow while accumulating log(fn)
		for i := range cur {
			for j := range cur[i] {
				cur[i][j] /= fn
			}
		}
		logScale = 2.0*logScale + math.Log(fn)
	}
	return math.Exp(logScale / 1024.0)
}

func validateInputs(req SolveRequest) (int, int, []float64, int, float64, error) {
	n := len(req.A)
	if n == 0 || len(req.B) != n || len(req.Q) != n || len(req.R) == 0 {
		return 0, 0, nil, 0, 0, ErrInvalidDimensions
	}
	m := len(req.B[0])
	if m == 0 || len(req.R) != m {
		return 0, 0, nil, 0, 0, ErrInvalidDimensions
	}
	for i := 0; i < n; i++ {
		if len(req.A[i]) != n || len(req.B[i]) != m || len(req.Q[i]) != n {
			return 0, 0, nil, 0, 0, ErrInvalidDimensions
		}
	}
	for j := 0; j < m; j++ {
		if len(req.R[j]) != m {
			return 0, 0, nil, 0, 0, ErrInvalidDimensions
		}
	}
	if !isCholeskyPD(req.R) {
		return 0, 0, nil, 0, 0, ErrNonPositiveR
	}
	x0 := req.InitialState
	if len(x0) == 0 {
		x0 = make([]float64, n)
		for i := 0; i < n; i++ {
			x0[i] = 1.0 - 0.25*float64(i%3)
		}
	} else if len(x0) != n {
		return 0, 0, nil, 0, 0, ErrInvalidDimensions
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 50
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-12
	}
	return n, m, x0, maxIter, tol, nil
}

// Solve solves either the Continuous-Time Algebraic Riccati Equation (CARE) via Roberts'
// Frobenius-scaled Hamiltonian Matrix Sign-Function + Kleinman Newton-Lyapunov polish, or the
// Discrete-Time Algebraic Riccati Equation (DARE) via Structure-Preserving Symplectic Doubling + Hewer polish.
func Solve(req SolveRequest) (SolveResult, error) {
	n, m, x0, maxIter, tol, err := validateInputs(req)
	if err != nil {
		return SolveResult{}, err
	}
	mode := req.Mode
	if mode == "" {
		mode = "continuous"
	}
	qSym := symmetrizeMat(req.Q)
	rSym := symmetrizeMat(req.R)
	rInv, err := invertMat(rSym)
	if err != nil {
		return SolveResult{}, ErrNonPositiveR
	}
	bt := transposeMat(req.B)
	at := transposeMat(req.A)
	gMat := symmetrizeMat(mulMat(mulMat(req.B, rInv), bt))

	switch mode {
	case "continuous":
		// 2n x 2n Hamiltonian H = [[A, -G], [-Q, -A^T]]
		z := zerosMat(2*n, 2*n)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				z[i][j] = req.A[i][j]
				z[i][n+j] = -gMat[i][j]
				z[n+i][j] = -qSym[i][j]
				z[n+i][n+j] = -at[i][j]
			}
		}
		iters := 0
		for it := 0; it < maxIter; it++ {
			iters++
			zInv, err := invertMat(z)
			if err != nil {
				return SolveResult{}, err
			}
			nz := frobeniusNorm(z)
			nzi := frobeniusNorm(zInv)
			gamma := 1.0
			if nz > 0 && nzi > 0 && math.Abs(nz-nzi)/(1.0+nz) > 1e-2 {
				gamma = math.Sqrt(nzi / nz)
			}
			nextZ := zerosMat(2*n, 2*n)
			diffSq := 0.0
			for i := 0; i < 2*n; i++ {
				for j := 0; j < 2*n; j++ {
					v := 0.5 * (gamma*z[i][j] + zInv[i][j]/gamma)
					d := v - z[i][j]
					diffSq += d * d
					nextZ[i][j] = v
				}
			}
			z = nextZ
			if math.Sqrt(diffSq)/(1.0+frobeniusNorm(z)) <= tol {
				break
			}
		}

		// Extract X from stable subspace: [[W12], [W22 + I]] * X = -[[W11 + I], [W21]]
		mStack := zerosMat(2*n, n)
		rhsStack := zerosMat(2*n, n)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				mStack[i][j] = z[i][n+j]
				mStack[n+i][j] = z[n+i][n+j]
				rhsStack[i][j] = -z[i][j]
				rhsStack[n+i][j] = -z[n+i][j]
			}
			mStack[n+i][i] += 1.0
			rhsStack[i][i] -= 1.0
		}
		mt := transposeMat(mStack)
		xRaw, err := solveLinearMatrix(mulMat(mt, mStack), mulMat(mt, rhsStack))
		if err != nil {
			return SolveResult{}, err
		}
		xSol := symmetrizeMat(xRaw)

		// 2 steps of Kleinman's Newton-Lyapunov quadratic polish
		for pol := 0; pol < 2; pol++ {
			kTry := mulMat(mulMat(rInv, bt), xSol)
			aClTry := addMat(req.A, mulMat(req.B, kTry), -1.0)
			rhsLyap := addMat(qSym, mulMat(mulMat(transposeMat(kTry), rSym), kTry), 1.0)
			if xPol, errPol := solveContinuousLyapunov(aClTry, rhsLyap); errPol == nil {
				xSol = xPol
			}
		}

		symDefect := frobeniusNorm(addMat(xSol, transposeMat(xSol), -1.0))
		xSol = symmetrizeMat(xSol)
		gainK := mulMat(mulMat(rInv, bt), xSol)
		aCl := addMat(req.A, mulMat(req.B, gainK), -1.0)

		// CARE residual: A^T X + X A - X G X + Q
		careResMat := addMat(addMat(mulMat(at, xSol), mulMat(xSol, req.A), 1.0), mulMat(mulMat(xSol, gMat), xSol), -1.0)
		careResMat = addMat(careResMat, qSym, 1.0)
		resNorm := frobeniusNorm(careResMat)

		// Certify closed-loop Hurwitz stability via Lyapunov equation A_cl^T P + P A_cl = -I => P > 0
		lyapP, errLyap := solveContinuousLyapunov(aCl, eyeMat(n))
		hurwitzOK := errLyap == nil && isCholeskyPD(lyapP)
		// Stability margin upper bound: max Re(lambda(A_cl)) <= -1 / (2 * ||P||_F) < 0 when P > 0
		stabMargin := 1.0
		if hurwitzOK {
			stabMargin = -1.0 / (2.0 * math.Max(frobeniusNorm(lyapP), 1e-12))
		}

		// Bellman infinite-horizon integral cost rollout via 4th-order Runge-Kutta
		bellmanCost := quadForm(x0, xSol)
		costRate := addMat(qSym, mulMat(mulMat(transposeMat(gainK), rSym), gainK), 1.0)
		dt := 0.005
		steps := 6000
		xCur := make([]float64, n)
		copy(xCur, x0)
		simCost := 0.0
		evalF := func(st []float64) ([]float64, float64) {
			return matVec(aCl, st), quadForm(st, costRate)
		}
		for s := 0; s < steps; s++ {
			k1x, k1j := evalF(xCur)
			s2 := make([]float64, n)
			for i := 0; i < n; i++ {
				s2[i] = xCur[i] + 0.5*dt*k1x[i]
			}
			k2x, k2j := evalF(s2)
			s3 := make([]float64, n)
			for i := 0; i < n; i++ {
				s3[i] = xCur[i] + 0.5*dt*k2x[i]
			}
			k3x, k3j := evalF(s3)
			s4 := make([]float64, n)
			for i := 0; i < n; i++ {
				s4[i] = xCur[i] + dt*k3x[i]
			}
			k4x, k4j := evalF(s4)
			for i := 0; i < n; i++ {
				xCur[i] += (dt / 6.0) * (k1x[i] + 2*k2x[i] + 2*k3x[i] + k4x[i])
			}
			simCost += (dt / 6.0) * (k1j + 2*k2j + 2*k3j + k4j)
		}
		// Add exact tail x(T)^T X x(T) so finite-horizon truncation is machine-exact
		simCost += quadForm(xCur, xSol)
		bellmanErr := math.Abs(simCost - bellmanCost)
		minEvX := jacobiMinEigenvalue(xSol)

		return SolveResult{
			Mode:                        "continuous",
			Algorithm:                   "roberts_hamiltonian_sign_kleinman",
			StateDim:                    n,
			InputDim:                    m,
			Iterations:                  iters,
			SolutionX:                   xSol,
			OptimalGainK:                gainK,
			ClosedLoopMatrix:            aCl,
			RiccatiResidualFrobenius:    resNorm,
			SymmetryDefectFrobenius:     symDefect,
			MinEigenvalueX:              minEvX,
			StabilityMargin:             stabMargin,
			BellmanQuadraticCost:        bellmanCost,
			SimulatedRolloutCost:        simCost,
			BellmanRolloutAbsError:      bellmanErr,
			SymmetricPSDVerified:        symDefect < 1e-11 && minEvX >= -1e-10,
			RiccatiResidualVerified:     resNorm < 1e-10,
			ClosedLoopStabilityVerified: hurwitzOK && stabMargin < 0,
			BellmanCostIdentityVerified: bellmanErr <= 1e-6*(1.0+bellmanCost),
		}, nil

	case "discrete":
		// Structure-Preserving Symplectic Doubling Algorithm (SDA)
		ak := cloneMat(req.A)
		gk := cloneMat(gMat)
		hk := cloneMat(qSym)
		idN := eyeMat(n)
		iters := 0
		for it := 0; it < maxIter; it++ {
			iters++
			ig := addMat(idN, mulMat(gk, hk), 1.0)
			mk, err := invertMat(ig)
			if err != nil {
				return SolveResult{}, err
			}
			akNext := mulMat(mulMat(ak, mk), ak)
			gkNext := symmetrizeMat(addMat(gk, mulMat(mulMat(mulMat(ak, mk), gk), transposeMat(ak)), 1.0))
			hkNext := symmetrizeMat(addMat(hk, mulMat(mulMat(mulMat(transposeMat(ak), hk), mk), ak), 1.0))
			diff := frobeniusNorm(addMat(hkNext, hk, -1.0))
			ak, gk, hk = akNext, gkNext, hkNext
			if diff/(1.0+frobeniusNorm(hk)) <= tol {
				break
			}
		}
		xSol := symmetrizeMat(hk)

		// 2 steps of Hewer's Discrete Kleinman Stein-Lyapunov polish
		for pol := 0; pol < 2; pol++ {
			rbxb := addMat(rSym, mulMat(mulMat(bt, xSol), req.B), 1.0)
			rbxbInv, errInv := invertMat(rbxb)
			if errInv != nil {
				break
			}
			kd := mulMat(rbxbInv, mulMat(mulMat(bt, xSol), req.A))
			aClD := addMat(req.A, mulMat(req.B, kd), -1.0)
			rhsStein := addMat(qSym, mulMat(mulMat(transposeMat(kd), rSym), kd), 1.0)
			if xPol, errPol := solveDiscreteLyapunov(aClD, rhsStein); errPol == nil {
				xSol = xPol
			}
		}

		symDefect := frobeniusNorm(addMat(xSol, transposeMat(xSol), -1.0))
		xSol = symmetrizeMat(xSol)
		rbxb := addMat(rSym, mulMat(mulMat(bt, xSol), req.B), 1.0)
		rbxbInv, err := invertMat(rbxb)
		if err != nil {
			return SolveResult{}, err
		}
		btxa := mulMat(mulMat(bt, xSol), req.A)
		gainK := mulMat(rbxbInv, btxa)
		aCl := addMat(req.A, mulMat(req.B, gainK), -1.0)

		// DARE residual: X - (A^T X A - A^T X B (R + B^T X B)^-1 B^T X A + Q)
		atxa := mulMat(mulMat(at, xSol), req.A)
		corr := mulMat(mulMat(transposeMat(btxa), rbxbInv), btxa)
		rhsDare := addMat(addMat(atxa, corr, -1.0), qSym, 1.0)
		resNorm := frobeniusNorm(addMat(xSol, rhsDare, -1.0))

		// Discrete Stein stability certificate P - A_cl^T P A_cl = I => P > 0 iff rho(A_cl) < 1
		steinP, errStein := solveDiscreteLyapunov(aCl, eyeMat(n))
		rho := estimateSpectralRadiusGelfand(aCl)
		schurOK := errStein == nil && isCholeskyPD(steinP) && rho < 1.0-1e-9

		bellmanCost := quadForm(x0, xSol)
		xCur := make([]float64, n)
		copy(xCur, x0)
		simCost := 0.0
		for t := 0; t < 400; t++ {
			u := matVec(gainK, xCur)
			for j := range u {
				u[j] = -u[j]
			}
			simCost += quadForm(xCur, qSym) + quadForm(u, rSym)
			xCur = matVec(aCl, xCur)
		}
		simCost += quadForm(xCur, xSol)
		bellmanErr := math.Abs(simCost - bellmanCost)
		minEvX := jacobiMinEigenvalue(xSol)

		return SolveResult{
			Mode:                        "discrete",
			Algorithm:                   "symplectic_doubling_hewer",
			StateDim:                    n,
			InputDim:                    m,
			Iterations:                  iters,
			SolutionX:                   xSol,
			OptimalGainK:                gainK,
			ClosedLoopMatrix:            aCl,
			RiccatiResidualFrobenius:    resNorm,
			SymmetryDefectFrobenius:     symDefect,
			MinEigenvalueX:              minEvX,
			StabilityMargin:             rho,
			BellmanQuadraticCost:        bellmanCost,
			SimulatedRolloutCost:        simCost,
			BellmanRolloutAbsError:      bellmanErr,
			SymmetricPSDVerified:        symDefect < 1e-11 && minEvX >= -1e-10,
			RiccatiResidualVerified:     resNorm < 1e-10,
			ClosedLoopStabilityVerified: schurOK,
			BellmanCostIdentityVerified: bellmanErr <= 1e-10*(1.0+bellmanCost),
		}, nil

	default:
		return SolveResult{}, fmt.Errorf("riccati: unsupported mode %q (expected \"continuous\" or \"discrete\")", mode)
	}
}

// BuildInvertedPendulumCAREBenchmark returns an open-loop unstable 4-state linearized cart-pole
// inverted pendulum continuous-time LQR problem stabilized via Roberts Hamiltonian Sign CARE.
func BuildInvertedPendulumCAREBenchmark() SolveRequest {
	return SolveRequest{
		Mode: "continuous",
		A: [][]float64{
			{0, 1, 0, 0},
			{0, -0.1, 2.94, 0},
			{0, 0, 0, 1},
			{0, -0.2, 15.68, 0}, // open-loop unstable pole > +3.9 rad/s
		},
		B: [][]float64{
			{0},
			{1.0},
			{0},
			{2.0},
		},
		Q: [][]float64{
			{10, 0, 0, 0},
			{0, 1, 0, 0},
			{0, 0, 50, 0},
			{0, 0, 0, 5},
		},
		R:            [][]float64{{0.5}},
		InitialState: []float64{0.4, 0.0, 0.25, 0.0},
	}
}

// BuildUnstableAircraftDAREBenchmark returns a discrete-time 3-state open-loop unstable pitch/altitude
// system (including a singular/near-singular delay mode) stabilized via Symplectic Doubling DARE.
func BuildUnstableAircraftDAREBenchmark() SolveRequest {
	return SolveRequest{
		Mode: "discrete",
		A: [][]float64{
			{1.15, 0.12, 0.0},
			{0.08, 0.96, 1.0},
			{0.0, 0.0, 0.0}, // singular zero eigenvalue (det(A) == 0), handled effortlessly by SDA!
		},
		B: [][]float64{
			{0.05, 0.0},
			{0.25, 0.10},
			{1.0, -0.5},
		},
		Q: [][]float64{
			{8, 0, 0},
			{0, 4, 0},
			{0, 0, 1},
		},
		R: [][]float64{
			{1.0, 0.1},
			{0.1, 0.8},
		},
		InitialState: []float64{1.2, -0.5, 0.3},
	}
}
