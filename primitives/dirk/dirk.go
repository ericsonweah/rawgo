package dirk

import (
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"strings"
)

var (
	ErrInvalidConfig    = errors.New("dirk: invalid state dimension, time span, or tolerances")
	ErrUnsupportedModel = errors.New("dirk: unsupported built-in model or method")
	ErrStepUnderflow    = errors.New("dirk: step size collapsed below minimum step")
)

// EvalFunc evaluates the right-hand side f(t, y) in M * y' = f(t, y).
type EvalFunc func(t float64, y []float64) []float64

// JacobianFunc evaluates df/dy(t, y). When nil, forward finite differences are used.
type JacobianFunc func(t float64, y []float64) [][]float64

// IntegrateRequest configures adaptive SDIRK4(3) or ESDIRK3(2) integration.
type IntegrateRequest struct {
	Method          string      `json:"method,omitempty"` // "sdirk4" (default, 5-stage Order 4(3) L-stable) or "esdirk32" (4-stage Stage-Order-2 FSAL Order 3(2) L-stable)
	System          string      `json:"system,omitempty"` // "robertson_dae", "vanderpol", "prothero_robinson", "linear_custom"
	T0              float64     `json:"t0"`
	TEnd            float64     `json:"t_end"`
	Y0              []float64   `json:"y0"`
	MassMatrix      [][]float64 `json:"mass_matrix,omitempty"`
	LinearMatrix    [][]float64 `json:"linear_matrix,omitempty"`
	StiffnessMu     float64     `json:"stiffness_mu,omitempty"`
	InitialStep     float64     `json:"initial_step,omitempty"`
	MinStep         float64     `json:"min_step,omitempty"`
	MaxStep         float64     `json:"max_step,omitempty"`
	RelTol          float64     `json:"rel_tol,omitempty"`
	AbsTol          float64     `json:"abs_tol,omitempty"`
	NewtonTol       float64     `json:"newton_tol,omitempty"`
	MaxNewtonIters  int         `json:"max_newton_iters,omitempty"`
	MaxSteps        int         `json:"max_steps,omitempty"`
	MaxRecordedPts  int         `json:"max_recorded_pts,omitempty"`
}

// TrajectorySample records one accepted integration state along [T0, TEnd].
type TrajectorySample struct {
	T float64   `json:"t"`
	Y []float64 `json:"y"`
}

// TableauVerification summarizes algebraic order, stage order, A-stability, and L-stability of a DIRK tableau.
type TableauVerification struct {
	Method               string  `json:"method"`
	Stages               int     `json:"stages"`
	ClassicalOrder       int     `json:"classical_order"`
	EmbeddedOrder        int     `json:"embedded_order"`
	StageOrder           int     `json:"stage_order"`
	DiagonalGamma        float64 `json:"diagonal_gamma"`
	ExplicitFirstStage   bool    `json:"explicit_first_stage"`
	StifflyAccurate      bool    `json:"stiffly_accurate"`
	MaxTreeOrderResidual float64 `json:"max_tree_order_residual"`
	RInfinityMagnitude   float64 `json:"r_infinity_magnitude"`
	MaxImagAxisGain      float64 `json:"max_imag_axis_gain"`
	OrderVerified        bool    `json:"order_verified"`
	AStableVerified      bool    `json:"a_stable_verified"`
	LStableVerified      bool    `json:"l_stable_verified"`
}

// IntegrateResult summarizes an adaptive SDIRK/ESDIRK trajectory and solver certificates.
type IntegrateResult struct {
	Method                         string              `json:"method"`
	System                         string              `json:"system"`
	Dimension                      int                 `json:"dimension"`
	MassMatrixSingular             bool                `json:"mass_matrix_singular"`
	FinalT                         float64             `json:"final_t"`
	FinalY                         []float64           `json:"final_y"`
	AcceptedSteps                  int                 `json:"accepted_steps"`
	RejectedSteps                  int                 `json:"rejected_steps"`
	FunctionEvaluations            int                 `json:"function_evaluations"`
	JacobianEvaluations            int                 `json:"jacobian_evaluations"`
	RealLUFactorizations           int                 `json:"real_lu_factorizations"`
	TotalNewtonIterations          int                 `json:"total_newton_iterations"`
	MaxStageResidualInf            float64             `json:"max_stage_residual_inf"`
	AnalyticalLInfError            float64             `json:"analytical_linf_error,omitempty"`
	ConservationDefect             float64             `json:"conservation_defect,omitempty"`
	Samples                        []TrajectorySample  `json:"samples,omitempty"`
	Tableau                        TableauVerification `json:"tableau"`
	TableauOrderVerified           bool                `json:"tableau_order_verified"`
	LStabilityVerified             bool                `json:"l_stability_verified"`
	SharedStageLUVerified          bool                `json:"shared_stage_lu_verified"`
	NonlinearStageResidualVerified bool                `json:"nonlinear_stage_residual_verified"`
	TargetAccuracyVerified         bool                `json:"target_accuracy_verified"`
}

type dirkTableau struct {
	name          string
	stages        int
	order         int
	embOrder      int
	stageOrder    int
	gamma         float64
	explicitFirst bool
	a             [][]float64
	b             []float64
	bHat          []float64
	c             []float64
}

func buildDIRKTableau(method string) (dirkTableau, error) {
	m := strings.ToLower(strings.TrimSpace(method))
	if m == "" {
		m = "sdirk4"
	}
	switch m {
	case "sdirk4":
		// Hairer & Wanner, Solving ODEs II, Ch. IV.6 Table 6.5:
		// 5-stage Order-4(3) stiffly-accurate A-stable & L-stable SDIRK with gamma = 1/4.
		const g = 0.25
		c := []float64{0.25, 0.75, 11.0 / 20.0, 0.5, 1.0}
		b := []float64{25.0 / 24.0, -49.0 / 48.0, 125.0 / 16.0, -85.0 / 12.0, 0.25}
		bHat := []float64{59.0 / 48.0, -17.0 / 96.0, 225.0 / 32.0, -85.0 / 12.0, 0.0}
		a := [][]float64{
			{g, 0, 0, 0, 0},
			{0.5, g, 0, 0, 0},
			{17.0 / 50.0, -1.0 / 25.0, g, 0, 0},
			{371.0 / 1360.0, -137.0 / 2720.0, 15.0 / 544.0, g, 0},
			{b[0], b[1], b[2], b[3], b[4]},
		}
		return dirkTableau{
			name:          "sdirk4",
			stages:        5,
			order:         4,
			embOrder:      3,
			stageOrder:    1,
			gamma:         g,
			explicitFirst: false,
			a:             a,
			b:             b,
			bHat:          bHat,
			c:             c,
		}, nil

	case "esdirk32":
		// 4-stage explicit-first-stage stiffly-accurate Stage-Order-2 Order-3(2) A-stable & L-stable ESDIRK.
		// gamma is Alexander's L-stable root of gamma^3 - 3*gamma^2 + (3/2)*gamma - 1/6 = 0.
		const g = 0.43586652150845899941601945
		c2 := 2.0 * g
		c3 := 0.6
		c := []float64{0.0, c2, c3, 1.0}

		// Stage 3 coefficients from C(2): a32*c2 + g*c3 = 0.5*c3^2, a31 + a32 + g = c3.
		a32 := (0.5*c3*c3 - g*c3) / c2
		a31 := c3 - g - a32

		// Stiffly-accurate Stage 4 (= b) with b4 = g from quadrature B(3):
		// b2*c2 + b3*c3 = 0.5 - g
		// b2*c2^2 + b3*c3^2 = 1/3 - g
		rhs1 := 0.5 - g
		rhs2 := 1.0/3.0 - g
		det := c2*c3*c3 - c2*c2*c3
		b2 := (rhs1*c3*c3 - rhs2*c3) / det
		b3 := (c2*rhs2 - c2*c2*rhs1) / det
		b1 := 1.0 - g - b2 - b3
		b := []float64{b1, b2, b3, g}

		// Embedded 2nd-order estimator on stages 1..3: bHat1 + bHat2 = 1, bHat2*c2 = 0.5.
		bHat2 := 0.5 / c2
		bHat := []float64{1.0 - bHat2, bHat2, 0.0, 0.0}

		a := [][]float64{
			{0, 0, 0, 0},
			{g, g, 0, 0},
			{a31, a32, g, 0},
			{b[0], b[1], b[2], b[3]},
		}
		return dirkTableau{
			name:          "esdirk32",
			stages:        4,
			order:         3,
			embOrder:      2,
			stageOrder:    2,
			gamma:         g,
			explicitFirst: true,
			a:             a,
			b:             b,
			bHat:          bHat,
			c:             c,
		}, nil
	default:
		return dirkTableau{}, fmt.Errorf("%w: %q", ErrUnsupportedModel, method)
	}
}

func luFactorize(mat [][]float64) ([][]float64, []int, error) {
	n := len(mat)
	lu := make([][]float64, n)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		lu[i] = make([]float64, n)
		copy(lu[i], mat[i])
		piv[i] = i
	}
	for k := 0; k < n; k++ {
		maxVal := math.Abs(lu[k][k])
		pRow := k
		for r := k + 1; r < n; r++ {
			if v := math.Abs(lu[r][k]); v > maxVal {
				maxVal = v
				pRow = r
			}
		}
		if maxVal <= 1e-15 {
			return nil, nil, errors.New("dirk: singular matrix in LU factorization")
		}
		if pRow != k {
			lu[k], lu[pRow] = lu[pRow], lu[k]
			piv[k], piv[pRow] = piv[pRow], piv[k]
		}
		invDiag := 1.0 / lu[k][k]
		for r := k + 1; r < n; r++ {
			lu[r][k] *= invDiag
			mult := lu[r][k]
			for c := k + 1; c < n; c++ {
				lu[r][c] -= mult * lu[k][c]
			}
		}
	}
	return lu, piv, nil
}

func luSolve(lu [][]float64, piv []int, rhs []float64) []float64 {
	n := len(lu)
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = rhs[piv[i]]
	}
	for i := 0; i < n; i++ {
		s := x[i]
		for j := 0; j < i; j++ {
			s -= lu[i][j] * x[j]
		}
		x[i] = s
	}
	for i := n - 1; i >= 0; i-- {
		s := x[i]
		for j := i + 1; j < n; j++ {
			s -= lu[i][j] * x[j]
		}
		x[i] = s / lu[i][i]
	}
	return x
}

// VerifyDIRKTableau algebraically verifies classical Runge-Kutta tree order conditions,
// stage order C(q), imaginary-axis A-stability |R(i*w)| <= 1, and L-stability R(infinity) = 0.
func VerifyDIRKTableau(method string) (TableauVerification, error) {
	tab, err := buildDIRKTableau(method)
	if err != nil {
		return TableauVerification{}, err
	}
	s := tab.stages
	maxRes := 0.0
	upd := func(v float64) {
		if a := math.Abs(v); a > maxRes {
			maxRes = a
		}
	}

	// Row-sum condition C(1): sum_j a_ij = c_i.
	for i := 0; i < s; i++ {
		var rs float64
		for j := 0; j < s; j++ {
			rs += tab.a[i][j]
		}
		upd(rs - tab.c[i])
	}
	// Stage order 2 condition C(2) if stageOrder >= 2: sum_j a_ij * c_j = 0.5 * c_i^2.
	ac := make([]float64, s)
	ac2 := make([]float64, s)
	for i := 0; i < s; i++ {
		for j := 0; j < s; j++ {
			ac[i] += tab.a[i][j] * tab.c[j]
			ac2[i] += tab.a[i][j] * tab.c[j] * tab.c[j]
		}
		if tab.stageOrder >= 2 {
			upd(ac[i] - 0.5*tab.c[i]*tab.c[i])
		}
	}
	aac := make([]float64, s)
	for i := 0; i < s; i++ {
		for j := 0; j < s; j++ {
			aac[i] += tab.a[i][j] * ac[j]
		}
	}

	var b1, bc, bc2, bc3, bAC, bcAC, bAC2, bAAC float64
	var bh1, bhc, bhc2, bhAC float64
	stiffAcc := true
	for i := 0; i < s; i++ {
		if math.Abs(tab.a[s-1][i]-tab.b[i]) > 1e-14 {
			stiffAcc = false
		}
		b1 += tab.b[i]
		bc += tab.b[i] * tab.c[i]
		bc2 += tab.b[i] * tab.c[i] * tab.c[i]
		bc3 += tab.b[i] * tab.c[i] * tab.c[i] * tab.c[i]
		bAC += tab.b[i] * ac[i]
		bcAC += tab.b[i] * tab.c[i] * ac[i]
		bAC2 += tab.b[i] * ac2[i]
		bAAC += tab.b[i] * aac[i]

		bh1 += tab.bHat[i]
		bhc += tab.bHat[i] * tab.c[i]
		bhc2 += tab.bHat[i] * tab.c[i] * tab.c[i]
		bhAC += tab.bHat[i] * ac[i]
	}

	upd(b1 - 1.0)
	upd(bc - 0.5)
	if tab.order >= 3 {
		upd(bc2 - 1.0/3.0)
		upd(bAC - 1.0/6.0)
	}
	if tab.order >= 4 {
		upd(bc3 - 0.25)
		upd(bcAC - 0.125)
		upd(bAC2 - 1.0/12.0)
		upd(bAAC - 1.0/24.0)
	}

	upd(bh1 - 1.0)
	if tab.embOrder >= 2 {
		upd(bhc - 0.5)
	}
	if tab.embOrder >= 3 {
		upd(bhc2 - 1.0/3.0)
		upd(bhAC - 1.0/6.0)
	}

	// Evaluate stability function R(z) = 1 + z * b^T * (I - z*A)^{-1} * 1 via forward substitution
	// (since A is lower triangular!).
	evalRZ := func(z complex128) complex128 {
		v := make([]complex128, s)
		for i := 0; i < s; i++ {
			rhs := complex(1.0, 0)
			for j := 0; j < i; j++ {
				rhs += z * complex(tab.a[i][j], 0) * v[j]
			}
			v[i] = rhs / (complex(1.0, 0) - z*complex(tab.a[i][i], 0))
		}
		var dot complex128
		for i := 0; i < s; i++ {
			dot += complex(tab.b[i], 0) * v[i]
		}
		return complex(1.0, 0) + z*dot
	}

	maxGain := 0.0
	for k := 0; k <= 400; k++ {
		w := 0.05 * float64(k)
		if k > 200 {
			w = 10.0 * math.Pow(10.0, float64(k-200)/50.0)
		}
		gain := cmplx.Abs(evalRZ(complex(0, w)))
		if gain > maxGain {
			maxGain = gain
		}
	}

	// Exact algebraic limit R(infinity) = lim_{|z| -> inf} (1 + z * b^T * (I - z*A)^{-1} * 1)
	// without catastrophic O(z * eps_mach) cancellation.
	var rInf float64
	if !tab.explicitFirst {
		w := make([]float64, s)
		for i := 0; i < s; i++ {
			rhs := 1.0
			for j := 0; j < i; j++ {
				rhs -= tab.a[i][j] * w[j]
			}
			w[i] = rhs / tab.a[i][i]
		}
		var bw float64
		for i := 0; i < s; i++ {
			bw += tab.b[i] * w[i]
		}
		rInf = math.Abs(1.0 - bw)
	} else {
		alpha := make([]float64, s)
		alpha[0] = 1.0
		for i := 1; i < s; i++ {
			var sum float64
			for j := 0; j < i; j++ {
				sum += tab.a[i][j] * alpha[j]
			}
			alpha[i] = -sum / tab.a[i][i]
		}
		var bAlpha float64
		for i := 0; i < s; i++ {
			bAlpha += tab.b[i] * alpha[i]
		}
		if math.Abs(bAlpha) > 1e-12 {
			rInf = math.Inf(1)
		} else {
			beta := make([]float64, s)
			for i := 1; i < s; i++ {
				rhs := alpha[i] - 1.0
				for j := 1; j < i; j++ {
					rhs -= tab.a[i][j] * beta[j]
				}
				beta[i] = rhs / tab.a[i][i]
			}
			var bBeta float64
			for i := 0; i < s; i++ {
				bBeta += tab.b[i] * beta[i]
			}
			rInf = math.Abs(1.0 + bBeta)
		}
	}

	return TableauVerification{
		Method:               tab.name,
		Stages:               s,
		ClassicalOrder:       tab.order,
		EmbeddedOrder:        tab.embOrder,
		StageOrder:           tab.stageOrder,
		DiagonalGamma:        tab.gamma,
		ExplicitFirstStage:   tab.explicitFirst,
		StifflyAccurate:      stiffAcc,
		MaxTreeOrderResidual: maxRes,
		RInfinityMagnitude:   rInf,
		MaxImagAxisGain:      maxGain,
		OrderVerified:        maxRes <= 1e-13,
		AStableVerified:      maxGain <= 1.0+1e-11,
		LStableVerified:      stiffAcc && rInf <= 1e-13,
	}, nil
}

func buildBuiltInSystem(req IntegrateRequest) (string, EvalFunc, JacobianFunc, [][]float64, []float64, func(float64) []float64, error) {
	sys := strings.ToLower(strings.TrimSpace(req.System))
	if sys == "" {
		sys = "robertson_dae"
	}
	switch sys {
	case "robertson_dae":
		y0 := req.Y0
		if len(y0) == 0 {
			y0 = []float64{1.0, 0.0, 0.0}
		}
		if len(y0) != 3 {
			return "", nil, nil, nil, nil, nil, ErrInvalidConfig
		}
		mass := req.MassMatrix
		if len(mass) == 0 {
			mass = [][]float64{
				{1, 0, 0},
				{0, 1, 0},
				{0, 0, 0},
			}
		}
		fn := func(_ float64, y []float64) []float64 {
			return []float64{
				-0.04*y[0] + 1e4*y[1]*y[2],
				0.04*y[0] - 1e4*y[1]*y[2] - 3e7*y[1]*y[1],
				y[0] + y[1] + y[2] - 1.0,
			}
		}
		jac := func(_ float64, y []float64) [][]float64 {
			return [][]float64{
				{-0.04, 1e4 * y[2], 1e4 * y[1]},
				{0.04, -1e4*y[2] - 6e7*y[1], -1e4 * y[1]},
				{1.0, 1.0, 1.0},
			}
		}
		return sys, fn, jac, mass, y0, nil, nil

	case "prothero_robinson":
		// Stiff Prothero-Robinson test problem: y' = lambda*(y - sin(t)) + cos(t), exact y(t) = sin(t).
		lam := -req.StiffnessMu
		if req.StiffnessMu == 0 {
			lam = -1e5
		} else if req.StiffnessMu < 0 {
			lam = req.StiffnessMu
		}
		y0 := req.Y0
		if len(y0) == 0 {
			y0 = []float64{math.Sin(req.T0)}
		}
		fn := func(t float64, y []float64) []float64 {
			return []float64{lam*(y[0]-math.Sin(t)) + math.Cos(t)}
		}
		jac := func(_ float64, _ []float64) [][]float64 {
			return [][]float64{{lam}}
		}
		exact := func(t float64) []float64 {
			return []float64{math.Sin(t)}
		}
		return sys, fn, jac, nil, y0, exact, nil

	case "vanderpol":
		mu := req.StiffnessMu
		if mu <= 0 {
			mu = 500.0
		}
		y0 := req.Y0
		if len(y0) == 0 {
			y0 = []float64{2.0, 0.0}
		}
		if len(y0) != 2 {
			return "", nil, nil, nil, nil, nil, ErrInvalidConfig
		}
		fn := func(_ float64, y []float64) []float64 {
			return []float64{
				y[1],
				mu*(1.0-y[0]*y[0])*y[1] - y[0],
			}
		}
		jac := func(_ float64, y []float64) [][]float64 {
			return [][]float64{
				{0, 1.0},
				{-2.0*mu*y[0]*y[1] - 1.0, mu * (1.0 - y[0]*y[0])},
			}
		}
		return sys, fn, jac, nil, y0, nil, nil

	case "linear_custom":
		n := len(req.Y0)
		if n == 0 || len(req.LinearMatrix) != n {
			return "", nil, nil, nil, nil, nil, ErrInvalidConfig
		}
		for i := 0; i < n; i++ {
			if len(req.LinearMatrix[i]) != n {
				return "", nil, nil, nil, nil, nil, ErrInvalidConfig
			}
		}
		fn := func(_ float64, y []float64) []float64 {
			out := make([]float64, n)
			for i := 0; i < n; i++ {
				var s float64
				for j := 0; j < n; j++ {
					s += req.LinearMatrix[i][j] * y[j]
				}
				out[i] = s
			}
			return out
		}
		jac := func(_ float64, _ []float64) [][]float64 {
			return req.LinearMatrix
		}
		return sys, fn, jac, req.MassMatrix, req.Y0, nil, nil

	default:
		return "", nil, nil, nil, nil, nil, fmt.Errorf("%w: %q", ErrUnsupportedModel, req.System)
	}
}

// Integrate solves a named stiff ODE or singular-mass Index-1 DAE benchmark using SDIRK4(3) or ESDIRK3(2).
func Integrate(req IntegrateRequest) (IntegrateResult, error) {
	if req.TEnd <= req.T0 {
		return IntegrateResult{}, ErrInvalidConfig
	}
	sys, fn, jac, mass, y0, exact, err := buildBuiltInSystem(req)
	if err != nil {
		return IntegrateResult{}, err
	}
	req.System = sys
	req.Y0 = y0
	req.MassMatrix = mass
	return integrateCore(fn, jac, exact, req)
}

// IntegrateDAE solves a custom stiff ODE or Index-1 DAE M * y' = f(t, y) with optional analytical Jacobian.
func IntegrateDAE(fn EvalFunc, jac JacobianFunc, mass [][]float64, req IntegrateRequest) (IntegrateResult, error) {
	if fn == nil || len(req.Y0) == 0 || req.TEnd <= req.T0 {
		return IntegrateResult{}, ErrInvalidConfig
	}
	if req.System == "" {
		req.System = "custom_dae"
	}
	req.MassMatrix = mass
	return integrateCore(fn, jac, nil, req)
}

func matVec(m [][]float64, x []float64) []float64 {
	out := make([]float64, len(m))
	for i := range m {
		var s float64
		for j, v := range m[i] {
			s += v * x[j]
		}
		out[i] = s
	}
	return out
}

func integrateCore(fn EvalFunc, jac JacobianFunc, exactFn func(float64) []float64, req IntegrateRequest) (IntegrateResult, error) {
	tabVer, err := VerifyDIRKTableau(req.Method)
	if err != nil {
		return IntegrateResult{}, err
	}
	tab, _ := buildDIRKTableau(req.Method)

	n := len(req.Y0)
	mass := req.MassMatrix
	if len(mass) == 0 {
		mass = make([][]float64, n)
		for i := 0; i < n; i++ {
			mass[i] = make([]float64, n)
			mass[i][i] = 1.0
		}
	} else if len(mass) != n {
		return IntegrateResult{}, ErrInvalidConfig
	}
	_, _, mLUerr := luFactorize(mass)
	massSingular := mLUerr != nil

	relTol := req.RelTol
	if relTol <= 0 {
		relTol = 1e-7
	}
	absTol := req.AbsTol
	if absTol <= 0 {
		absTol = 1e-10
	}
	newtonTol := req.NewtonTol
	if newtonTol <= 0 {
		newtonTol = math.Max(1e-12, 0.02*absTol)
	}
	maxNewton := req.MaxNewtonIters
	if maxNewton <= 0 {
		maxNewton = 12
	}
	span := req.TEnd - req.T0
	h := req.InitialStep
	if h <= 0 {
		h = 1e-5 * span
		if h > 1e-3 {
			h = 1e-3
		}
	}
	minStep := req.MinStep
	if minStep <= 0 {
		minStep = 1e-15 * span
	}
	maxStep := req.MaxStep
	if maxStep <= 0 {
		maxStep = 0.25 * span
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 8000
	}
	maxRec := req.MaxRecordedPts
	if maxRec <= 0 {
		maxRec = 64
	}

	fevals, jevals, luCount, newtonTotal := 0, 0, 0, 0
	evalRHS := func(t float64, y []float64) []float64 {
		fevals++
		return fn(t, y)
	}
	evalJac := func(t float64, y []float64, fBase []float64) [][]float64 {
		jevals++
		if jac != nil {
			return jac(t, y)
		}
		jMat := make([][]float64, n)
		for r := 0; r < n; r++ {
			jMat[r] = make([]float64, n)
		}
		yp := append([]float64(nil), y...)
		for col := 0; col < n; col++ {
			eps := 1e-8 * math.Max(1.0, math.Abs(y[col]))
			yp[col] = y[col] + eps
			fp := evalRHS(t, yp)
			yp[col] = y[col]
			for row := 0; row < n; row++ {
				jMat[row][col] = (fp[row] - fBase[row]) / eps
			}
		}
		return jMat
	}

	t := req.T0
	y := append([]float64(nil), req.Y0...)
	samples := []TrajectorySample{{T: t, Y: append([]float64(nil), y...)}}

	// Consistent initial stage derivative K1 for ESDIRK explicit first stage (FSAL reuses K_s thereafter).
	var fsalK []float64
	if tab.explicitFirst {
		f0 := evalRHS(t, y)
		if !massSingular {
			mLU, mPiv, _ := luFactorize(mass)
			fsalK = luSolve(mLU, mPiv, f0)
		} else {
			j0 := evalJac(t, y, f0)
			dt := 1e-8 * math.Max(1.0, math.Abs(t))
			fp := evalRHS(t+dt, y)
			sysMat := make([][]float64, n)
			rhs := make([]float64, n)
			for r := 0; r < n; r++ {
				sysMat[r] = make([]float64, n)
				var rowNorm float64
				for c := 0; c < n; c++ {
					rowNorm += math.Abs(mass[r][c])
				}
				if rowNorm > 1e-14 {
					copy(sysMat[r], mass[r])
					rhs[r] = f0[r]
				} else {
					for c := 0; c < n; c++ {
						sysMat[r][c] = -j0[r][c]
					}
					rhs[r] = (fp[r] - f0[r]) / dt
				}
			}
			cLU, cPiv, cErr := luFactorize(sysMat)
			if cErr == nil {
				fsalK = luSolve(cLU, cPiv, rhs)
			} else {
				fsalK = make([]float64, n)
			}
		}
	}

	accepted, rejected := 0, 0
	maxStageRes := 0.0
	recordStride := 1

	for guard := 0; guard < maxSteps && t < req.TEnd-1e-14*(1.0+math.Abs(req.TEnd)); guard++ {
		if h > maxStep {
			h = maxStep
		}
		if t+h > req.TEnd {
			h = req.TEnd - t
		}
		if h < minStep && req.TEnd-t > minStep {
			return IntegrateResult{}, ErrStepUnderflow
		}

		fBase := evalRHS(t, y)
		jMat := evalJac(t, y, fBase)

		// Single real n x n LU factorization W = M - h * gamma * J shared across all implicit stages!
		hg := h * tab.gamma
		wMat := make([][]float64, n)
		for r := 0; r < n; r++ {
			wMat[r] = make([]float64, n)
			for c := 0; c < n; c++ {
				wMat[r][c] = mass[r][c] - hg*jMat[r][c]
			}
		}
		wLU, wPiv, luErr := luFactorize(wMat)
		luCount++
		if luErr != nil {
			rejected++
			h *= 0.5
			continue
		}

		kStages := make([][]float64, tab.stages)
		stageFailed := false
		stepMaxRes := 0.0

		for stg := 0; stg < tab.stages; stg++ {
			if stg == 0 && tab.explicitFirst {
				kStages[0] = append([]float64(nil), fsalK...)
				continue
			}

			// Base state Z_i = y + h * sum_{j < stg} a_{stg,j} * K_j.
			zBase := append([]float64(nil), y...)
			for j := 0; j < stg; j++ {
				aij := h * tab.a[stg][j]
				if aij == 0 {
					continue
				}
				for d := 0; d < n; d++ {
					zBase[d] += aij * kStages[j][d]
				}
			}

			// Warm-start K_stg from previous stage derivative (or FSAL).
			kCur := make([]float64, n)
			if stg > 0 && kStages[stg-1] != nil {
				copy(kCur, kStages[stg-1])
			} else if fsalK != nil {
				copy(kCur, fsalK)
			}

			tStg := t + tab.c[stg]*h
			converged := false
			var lastResInf float64

			for it := 0; it < maxNewton; it++ {
				yStg := make([]float64, n)
				for d := 0; d < n; d++ {
					yStg[d] = zBase[d] + hg*kCur[d]
				}
				fStg := evalRHS(tStg, yStg)
				mk := matVec(mass, kCur)
				negRes := make([]float64, n)
				lastResInf = 0.0
				for d := 0; d < n; d++ {
					rVal := mk[d] - fStg[d]
					negRes[d] = -rVal
					if math.Abs(rVal) > lastResInf {
						lastResInf = math.Abs(rVal)
					}
				}
				if it > 0 && lastResInf <= newtonTol {
					converged = true
					break
				}
				deltaK := luSolve(wLU, wPiv, negRes)
				newtonTotal++
				var wrms float64
				for d := 0; d < n; d++ {
					kCur[d] += deltaK[d]
					sc := absTol + relTol*math.Max(1.0, math.Abs(yStg[d]))
					u := (hg * deltaK[d]) / sc
					wrms += u * u
				}
				wrms = math.Sqrt(wrms / float64(n))
				if wrms <= 0.02 {
					// Re-measure exact stage residual at updated kCur.
					for d := 0; d < n; d++ {
						yStg[d] = zBase[d] + hg*kCur[d]
					}
					fStg2 := evalRHS(tStg, yStg)
					mk2 := matVec(mass, kCur)
					lastResInf = 0.0
					for d := 0; d < n; d++ {
						if a := math.Abs(mk2[d] - fStg2[d]); a > lastResInf {
							lastResInf = a
						}
					}
					if lastResInf <= 10.0*newtonTol || (it >= 2 && wrms <= 1e-4) {
						converged = true
						break
					}
				}
			}
			if !converged {
				stageFailed = true
				break
			}
			if lastResInf > stepMaxRes {
				stepMaxRes = lastResInf
			}
			kStages[stg] = kCur
		}

		if stageFailed {
			rejected++
			h *= 0.5
			continue
		}

		// Stiffly-accurate state update yNext = y + h * sum_j b_j * K_j (= Y_s) and embedded error estimate.
		yNext := append([]float64(nil), y...)
		errVec := make([]float64, n)
		for j := 0; j < tab.stages; j++ {
			hb := h * tab.b[j]
			he := h * (tab.b[j] - tab.bHat[j])
			for d := 0; d < n; d++ {
				yNext[d] += hb * kStages[j][d]
				errVec[d] += he * kStages[j][d]
			}
		}

		var errSq float64
		for d := 0; d < n; d++ {
			sc := absTol + relTol*math.Max(math.Abs(y[d]), math.Abs(yNext[d]))
			r := errVec[d] / sc
			errSq += r * r
		}
		errNorm := math.Sqrt(errSq / float64(n))

		if errNorm <= 1.0 {
			t += h
			y = yNext
			accepted++
			if stepMaxRes > maxStageRes {
				maxStageRes = stepMaxRes
			}
			if tab.explicitFirst {
				fsalK = kStages[tab.stages-1]
			}
			if accepted%recordStride == 0 || t >= req.TEnd-1e-14*(1.0+math.Abs(req.TEnd)) {
				samples = append(samples, TrajectorySample{T: t, Y: append([]float64(nil), y...)})
				if len(samples) > maxRec*2 {
					compacted := make([]TrajectorySample, 0, maxRec+1)
					for idx := 0; idx < len(samples); idx += 2 {
						compacted = append(compacted, samples[idx])
					}
					if compacted[len(compacted)-1].T != samples[len(samples)-1].T {
						compacted = append(compacted, samples[len(samples)-1])
					}
					samples = compacted
					recordStride *= 2
				}
			}
			exp := -1.0 / float64(tab.embOrder+1)
			fac := 4.0
			if errNorm > 1e-16 {
				fac = math.Min(4.0, math.Max(0.2, 0.9*math.Pow(errNorm, exp)))
			}
			h *= fac
		} else {
			rejected++
			exp := -1.0 / float64(tab.embOrder+1)
			h *= math.Min(0.8, math.Max(0.1, 0.9*math.Pow(errNorm, exp)))
		}
	}

	var anaErr, consDefect float64
	targetOK := math.Abs(t-req.TEnd) <= 1e-11*(1.0+math.Abs(req.TEnd))
	if exactFn != nil {
		ex := exactFn(t)
		for i := 0; i < n; i++ {
			if d := math.Abs(y[i] - ex[i]); d > anaErr {
				anaErr = d
			}
		}
		if anaErr > math.Max(1e-4, 50.0*relTol) {
			targetOK = false
		}
	}
	if req.System == "robertson_dae" && len(y) == 3 {
		consDefect = math.Abs(y[0] + y[1] + y[2] - 1.0)
		if consDefect > 1e-10 || y[0] < -1e-12 || y[1] < -1e-12 || y[2] < -1e-12 {
			targetOK = false
		}
	}

	sharedLUOK := luCount == accepted+rejected
	resOK := maxStageRes <= math.Max(1e-7, 100.0*newtonTol)

	return IntegrateResult{
		Method:                         tab.name,
		System:                         req.System,
		Dimension:                      n,
		MassMatrixSingular:             massSingular,
		FinalT:                         t,
		FinalY:                         y,
		AcceptedSteps:                  accepted,
		RejectedSteps:                  rejected,
		FunctionEvaluations:            fevals,
		JacobianEvaluations:            jevals,
		RealLUFactorizations:           luCount,
		TotalNewtonIterations:          newtonTotal,
		MaxStageResidualInf:            maxStageRes,
		AnalyticalLInfError:            anaErr,
		ConservationDefect:             consDefect,
		Samples:                        samples,
		Tableau:                        tabVer,
		TableauOrderVerified:           tabVer.OrderVerified,
		LStabilityVerified:             tabVer.AStableVerified && tabVer.LStableVerified,
		SharedStageLUVerified:          sharedLUOK,
		NonlinearStageResidualVerified: resOK,
		TargetAccuracyVerified:         targetOK,
	}, nil
}

// BuildRobertsonSDIRKDAEBenchmark configures Robertson's stiff chemical kinetics Index-1 DAE
// (singular mass matrix diag(1, 1, 0), rate constants spanning 11 orders of magnitude) solved with SDIRK4(3).
func BuildRobertsonSDIRKDAEBenchmark() IntegrateRequest {
	return IntegrateRequest{
		Method:      "sdirk4",
		System:      "robertson_dae",
		T0:          0.0,
		TEnd:        100.0,
		Y0:          []float64{1.0, 0.0, 0.0},
		InitialStep: 1e-6,
		MaxStep:     20.0,
		RelTol:      1e-7,
		AbsTol:      1e-10,
	}
}

// BuildProtheroRobinsonESDIRKStageOrderBenchmark configures the stiff Prothero-Robinson problem
// (lambda = -10^5) solved with Stage-Order-2 ESDIRK3(2) without boundary-layer order reduction.
func BuildProtheroRobinsonESDIRKStageOrderBenchmark() IntegrateRequest {
	return IntegrateRequest{
		Method:      "esdirk32",
		System:      "prothero_robinson",
		T0:          0.0,
		TEnd:        2.0,
		StiffnessMu: 1e5,
		InitialStep: 1e-3,
		MaxStep:     0.05,
		RelTol:      1e-7,
		AbsTol:      1e-10,
	}
}
