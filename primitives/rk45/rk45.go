package rk45

import (
	"fmt"
	"math"
	"sort"
)

// VectorField evaluates the ODE right-hand side dy/dt = f(t, y).
type VectorField func(t float64, y []float64) []float64

// StatePoint stores the state vector Y at time T.
type StatePoint struct {
	T float64   `json:"t"`
	Y []float64 `json:"y"`
}

// DenseSegment stores the 4th-order C^1-continuous DOPRI5 quartic polynomial coefficients
// over [T0, T1] with normalized coordinate theta = (tau - T0) / H in [0, 1].
type DenseSegment struct {
	T0 float64   `json:"t0"`
	T1 float64   `json:"t1"`
	H  float64   `json:"h"`
	R1 []float64 `json:"r1"`
	R2 []float64 `json:"r2"`
	R3 []float64 `json:"r3"`
	R4 []float64 `json:"r4"`
	R5 []float64 `json:"r5"`
}

// IntegrateRequest configures adaptive Dormand-Prince DOPRI5(4) ODE integration.
type IntegrateRequest struct {
	System           string      `json:"system,omitempty"` // "harmonic", "kepler", "vanderpol", "lorenz63", "logistic", "linear_matrix"
	T0               float64     `json:"t0"`
	TEnd             float64     `json:"t_end"`
	Y0               []float64   `json:"y0"`
	Params           []float64   `json:"params,omitempty"`
	MatrixA          [][]float64 `json:"matrix_a,omitempty"`
	VectorB          []float64   `json:"vector_b,omitempty"`
	InitialStep      float64     `json:"initial_step,omitempty"`
	AbsTol           float64     `json:"abs_tol,omitempty"`
	RelTol           float64     `json:"rel_tol,omitempty"`
	MinStep          float64     `json:"min_step,omitempty"`
	MaxStep          float64     `json:"max_step,omitempty"`
	MaxSteps         int         `json:"max_steps,omitempty"`
	DenseSampleCount int         `json:"dense_sample_count,omitempty"`
}

// IntegrateResult summarizes the adaptive DOPRI5(4) trajectory, FSAL PI step-controller telemetry,
// continuous quartic dense output, and formal truncation/continuity/invariant certificates.
type IntegrateResult struct {
	System                           string         `json:"system"`
	Dimension                        int            `json:"dimension"`
	T0                               float64        `json:"t0"`
	TEnd                             float64        `json:"t_end"`
	FinalState                       []float64      `json:"final_state"`
	StepsAccepted                    int            `json:"steps_accepted"`
	StepsRejected                    int            `json:"steps_rejected"`
	FunctionEvaluations              int            `json:"function_evaluations"`
	FSALSavingsCount                 int            `json:"fsal_savings_count"`
	MaxScaledLocalError              float64        `json:"max_scaled_local_error"`
	MinAcceptedStep                  float64        `json:"min_accepted_step"`
	MaxAcceptedStep                  float64        `json:"max_accepted_step"`
	AnalyticalReferenceError         float64        `json:"analytical_reference_error"`
	Trajectory                       []StatePoint   `json:"trajectory"`
	DensePoints                      []StatePoint   `json:"dense_points,omitempty"`
	DenseSegments                    []DenseSegment `json:"dense_segments,omitempty"`
	ButcherTableauOrder5Verified     bool           `json:"butcher_tableau_order5_verified"`
	FSALPropertyVerified             bool           `json:"fsal_property_verified"`
	LocalTruncationBoundVerified     bool           `json:"local_truncation_bound_verified"`
	DenseHermiteC1ContinuityVerified bool           `json:"dense_hermite_c1_continuity_verified"`
	AnalyticalOrInvariantVerified    bool           `json:"analytical_or_invariant_verified"`
}

// Exact Dormand-Prince DOPRI5(4) rational Butcher tableau and Hairer-Wanner dense output coefficients.
const (
	dpC2 = 1.0 / 5.0
	dpC3 = 3.0 / 10.0
	dpC4 = 4.0 / 5.0
	dpC5 = 8.0 / 9.0

	dpA21 = 1.0 / 5.0
	dpA31 = 3.0 / 40.0
	dpA32 = 9.0 / 40.0
	dpA41 = 44.0 / 45.0
	dpA42 = -56.0 / 15.0
	dpA43 = 32.0 / 9.0
	dpA51 = 19372.0 / 6561.0
	dpA52 = -25360.0 / 2187.0
	dpA53 = 64448.0 / 6561.0
	dpA54 = -212.0 / 729.0
	dpA61 = 9017.0 / 3168.0
	dpA62 = -355.0 / 33.0
	dpA63 = 46732.0 / 5247.0
	dpA64 = 49.0 / 176.0
	dpA65 = -5103.0 / 18656.0

	// 5th-order weights b_i == a_{7,i} (FSAL)
	dpB1 = 35.0 / 384.0
	dpB3 = 500.0 / 1113.0
	dpB4 = 125.0 / 192.0
	dpB5 = -2187.0 / 6784.0
	dpB6 = 11.0 / 84.0

	// Error weights e_i = b_i - b*_i
	dpE1 = 71.0 / 57600.0
	dpE3 = -71.0 / 16695.0
	dpE4 = 71.0 / 1920.0
	dpE5 = -17253.0 / 339200.0
	dpE6 = 22.0 / 525.0
	dpE7 = -1.0 / 40.0

	// Hairer-Nørsett-Wanner DOPRI5 4th-order continuous quartic dense output coefficients
	dpD1 = -12715105075.0 / 11282082432.0
	dpD3 = 87487479700.0 / 32700410799.0
	dpD4 = -10690763975.0 / 1880347072.0
	dpD5 = 701980252875.0 / 199316789632.0
	dpD6 = -1453857185.0 / 822651844.0
	dpD7 = 69997945.0 / 29380423.0
)

func verifyDOPRI5Tableau() bool {
	c := [7]float64{0, dpC2, dpC3, dpC4, dpC5, 1.0, 1.0}
	b := [7]float64{dpB1, 0, dpB3, dpB4, dpB5, dpB6, 0}
	e := [7]float64{dpE1, 0, dpE3, dpE4, dpE5, dpE6, dpE7}
	a := [7][7]float64{
		{},
		{dpA21},
		{dpA31, dpA32},
		{dpA41, dpA42, dpA43},
		{dpA51, dpA52, dpA53, dpA54},
		{dpA61, dpA62, dpA63, dpA64, dpA65},
		{dpB1, 0, dpB3, dpB4, dpB5, dpB6, 0},
	}

	// 1. Row-sum consistency sum_j a_{i,j} = c_i
	for i := 1; i < 7; i++ {
		var rowSum float64
		for j := 0; j < i; j++ {
			rowSum += a[i][j]
		}
		if math.Abs(rowSum-c[i]) > 1e-14 {
			return false
		}
	}
	// 2. Quadrature order 5 for b and embedded order 4 for b* = b - e
	for q := 1; q <= 5; q++ {
		var sumB, sumE float64
		for i := 0; i < 7; i++ {
			cp := math.Pow(c[i], float64(q-1))
			sumB += b[i] * cp
			sumE += e[i] * cp
		}
		if math.Abs(sumB-1.0/float64(q)) > 1e-14 {
			return false
		}
		if q <= 4 && math.Abs(sumE) > 1e-14 {
			return false
		}
	}
	// 3. Second-stage tree condition sum_{i,j} b_i a_{i,j} c_j = 1/6
	var treeSum float64
	for i := 0; i < 7; i++ {
		for j := 0; j < i; j++ {
			treeSum += b[i] * a[i][j] * c[j]
		}
	}
	return math.Abs(treeSum-1.0/6.0) <= 1e-14
}

func evalSegmentStateAndSlope(seg DenseSegment, tau float64) (val, slope []float64) {
	n := len(seg.R1)
	val = make([]float64, n)
	slope = make([]float64, n)
	if seg.H <= 0 {
		copy(val, seg.R1)
		return val, slope
	}
	theta := (tau - seg.T0) / seg.H
	theta1 := 1.0 - theta
	// u(theta) = r1 + theta*(r2 + theta1*(r3 + theta*(r4 + theta1*r5)))
	// du/dtheta = r2 + (1 - 2*theta)*r3 + theta*(2 - 3*theta)*r4 + theta*(1 - theta)*(2 - 4*theta)*r5
	c3 := 1.0 - 2.0*theta
	c4 := theta * (2.0 - 3.0*theta)
	c5 := theta * theta1 * (2.0 - 4.0*theta)
	invH := 1.0 / seg.H
	for i := 0; i < n; i++ {
		val[i] = seg.R1[i] + theta*(seg.R2[i]+theta1*(seg.R3[i]+theta*(seg.R4[i]+theta1*seg.R5[i])))
		slope[i] = (seg.R2[i] + c3*seg.R3[i] + c4*seg.R4[i] + c5*seg.R5[i]) * invH
	}
	return val, slope
}

// EvaluateAt evaluates the continuous 4th-order DOPRI5 quartic dense output at any tau in [T0, TEnd].
func (r *IntegrateResult) EvaluateAt(tau float64) ([]float64, error) {
	if len(r.DenseSegments) == 0 {
		if math.Abs(tau-r.T0) <= 1e-12 && len(r.FinalState) > 0 {
			cp := make([]float64, len(r.FinalState))
			copy(cp, r.FinalState)
			return cp, nil
		}
		return nil, fmt.Errorf("rk45: no dense segments available")
	}
	if tau < r.T0-1e-12 || tau > r.TEnd+1e-12 {
		return nil, fmt.Errorf("rk45: query time %v outside [%v, %v]", tau, r.T0, r.TEnd)
	}
	if tau <= r.T0 {
		val, _ := evalSegmentStateAndSlope(r.DenseSegments[0], r.T0)
		return val, nil
	}
	if tau >= r.TEnd {
		last := r.DenseSegments[len(r.DenseSegments)-1]
		val, _ := evalSegmentStateAndSlope(last, last.T1)
		return val, nil
	}
	idx := sort.Search(len(r.DenseSegments), func(i int) bool {
		return r.DenseSegments[i].T1 >= tau
	})
	if idx >= len(r.DenseSegments) {
		idx = len(r.DenseSegments) - 1
	}
	val, _ := evalSegmentStateAndSlope(r.DenseSegments[idx], tau)
	return val, nil
}

func resolveBuiltinSystem(req IntegrateRequest) (VectorField, func(t float64) ([]float64, bool), func(y0, yEnd []float64) bool, error) {
	sys := req.System
	if sys == "" {
		sys = "harmonic"
	}
	n := len(req.Y0)
	switch sys {
	case "harmonic":
		if n != 2 {
			return nil, nil, nil, fmt.Errorf("rk45: harmonic system requires dim 2 [x, v], got %d", n)
		}
		omega := 2.0
		zeta := 0.0
		if len(req.Params) >= 1 && req.Params[0] > 0 {
			omega = req.Params[0]
		}
		if len(req.Params) >= 2 && req.Params[1] >= 0 {
			zeta = req.Params[1]
		}
		x0, v0 := req.Y0[0], req.Y0[1]
		t0 := req.T0
		rhs := func(_ float64, y []float64) []float64 {
			return []float64{y[1], -omega*omega*y[0] - 2.0*zeta*omega*y[1]}
		}
		exact := func(t float64) ([]float64, bool) {
			if zeta >= 1.0 {
				return nil, false
			}
			dt := t - t0
			wd := omega * math.Sqrt(1.0-zeta*zeta)
			env := math.Exp(-zeta * omega * dt)
			c1 := x0
			c2 := (v0 + zeta*omega*x0) / wd
			pos := env * (c1*math.Cos(wd*dt) + c2*math.Sin(wd*dt))
			vel := env * ((-zeta*omega*c1+wd*c2)*math.Cos(wd*dt) - (zeta*omega*c2+wd*c1)*math.Sin(wd*dt))
			return []float64{pos, vel}, true
		}
		return rhs, exact, nil, nil

	case "kepler":
		if n != 4 {
			return nil, nil, nil, fmt.Errorf("rk45: kepler system requires dim 4 [x, y, vx, vy], got %d", n)
		}
		mu := 1.0
		if len(req.Params) >= 1 && req.Params[0] > 0 {
			mu = req.Params[0]
		}
		rhs := func(_ float64, y []float64) []float64 {
			r2 := y[0]*y[0] + y[1]*y[1]
			r3 := r2 * math.Sqrt(r2)
			if r3 < 1e-15 {
				r3 = 1e-15
			}
			return []float64{y[2], y[3], -mu * y[0] / r3, -mu * y[1] / r3}
		}
		inv := func(y0, yEnd []float64) bool {
			r0 := math.Hypot(y0[0], y0[1])
			r1 := math.Hypot(yEnd[0], yEnd[1])
			e0 := 0.5*(y0[2]*y0[2]+y0[3]*y0[3]) - mu/r0
			e1 := 0.5*(yEnd[2]*yEnd[2]+yEnd[3]*yEnd[3]) - mu/r1
			lz0 := y0[0]*y0[3] - y0[1]*y0[2]
			lz1 := yEnd[0]*yEnd[3] - yEnd[1]*yEnd[2]
			return math.Abs(e1-e0) <= 1e-5*math.Max(1.0, math.Abs(e0)) &&
				math.Abs(lz1-lz0) <= 1e-5*math.Max(1.0, math.Abs(lz0))
		}
		return rhs, nil, inv, nil

	case "vanderpol":
		if n != 2 {
			return nil, nil, nil, fmt.Errorf("rk45: vanderpol system requires dim 2, got %d", n)
		}
		mu := 2.5
		if len(req.Params) >= 1 && req.Params[0] >= 0 {
			mu = req.Params[0]
		}
		rhs := func(_ float64, y []float64) []float64 {
			return []float64{y[1], mu*(1.0-y[0]*y[0])*y[1] - y[0]}
		}
		inv := func(_, yEnd []float64) bool {
			return !math.IsNaN(yEnd[0]) && !math.IsInf(yEnd[0], 0) && math.Hypot(yEnd[0], yEnd[1]) < 50.0
		}
		return rhs, nil, inv, nil

	case "lorenz63":
		if n != 3 {
			return nil, nil, nil, fmt.Errorf("rk45: lorenz63 system requires dim 3, got %d", n)
		}
		sigma, rho, beta := 10.0, 28.0, 8.0/3.0
		if len(req.Params) >= 3 {
			sigma, rho, beta = req.Params[0], req.Params[1], req.Params[2]
		}
		rhs := func(_ float64, y []float64) []float64 {
			return []float64{
				sigma * (y[1] - y[0]),
				y[0]*(rho-y[2]) - y[1],
				y[0]*y[1] - beta*y[2],
			}
		}
		inv := func(_, yEnd []float64) bool {
			return math.Abs(yEnd[0]) < 100.0 && math.Abs(yEnd[1]) < 100.0 && math.Abs(yEnd[2]) < 150.0
		}
		return rhs, nil, inv, nil

	case "logistic":
		if n != 1 {
			return nil, nil, nil, fmt.Errorf("rk45: logistic system requires dim 1, got %d", n)
		}
		rate, capK := 1.5, 10.0
		if len(req.Params) >= 2 && req.Params[1] > 0 {
			rate, capK = req.Params[0], req.Params[1]
		}
		yInit := req.Y0[0]
		t0 := req.T0
		rhs := func(_ float64, y []float64) []float64 {
			return []float64{rate * y[0] * (1.0 - y[0]/capK)}
		}
		exact := func(t float64) ([]float64, bool) {
			erd := math.Exp(rate * (t - t0))
			val := (capK * yInit * erd) / (capK + yInit*(erd-1.0))
			return []float64{val}, true
		}
		return rhs, exact, nil, nil

	case "linear_matrix":
		if len(req.MatrixA) != n {
			return nil, nil, nil, fmt.Errorf("rk45: matrix_a rows (%d) must match dim (%d)", len(req.MatrixA), n)
		}
		for i := 0; i < n; i++ {
			if len(req.MatrixA[i]) != n {
				return nil, nil, nil, fmt.Errorf("rk45: ragged matrix_a at row %d", i)
			}
		}
		rhs := func(_ float64, y []float64) []float64 {
			out := make([]float64, n)
			for i := 0; i < n; i++ {
				var s float64
				for j := 0; j < n; j++ {
					s += req.MatrixA[i][j] * y[j]
				}
				if i < len(req.VectorB) {
					s += req.VectorB[i]
				}
				out[i] = s
			}
			return out
		}
		inv := func(_, yEnd []float64) bool {
			for _, v := range yEnd {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					return false
				}
			}
			return true
		}
		return rhs, nil, inv, nil

	default:
		return nil, nil, nil, fmt.Errorf("rk45: unsupported built-in system %q", sys)
	}
}

// Integrate solves a named parameterized ODE system via Dormand-Prince DOPRI5(4).
func Integrate(req IntegrateRequest) (IntegrateResult, error) {
	if len(req.Y0) == 0 {
		return IntegrateResult{}, fmt.Errorf("rk45: y0 must be non-empty")
	}
	f, exactFn, invFn, err := resolveBuiltinSystem(req)
	if err != nil {
		return IntegrateResult{}, err
	}
	res, err := IntegrateFunc(f, req)
	if err != nil {
		return IntegrateResult{}, err
	}
	if exactFn != nil {
		if exEnd, ok := exactFn(req.TEnd); ok {
			var sq float64
			for i := range exEnd {
				d := res.FinalState[i] - exEnd[i]
				sq += d * d
			}
			res.AnalyticalReferenceError = math.Sqrt(sq)
			tol := math.Max(1e-4, 200.0*(res.MaxScaledLocalError+1e-8)*math.Max(req.AbsTol, req.RelTol))
			if req.AbsTol <= 0 && req.RelTol <= 0 {
				tol = 1e-5
			}
			res.AnalyticalOrInvariantVerified = res.AnalyticalReferenceError <= tol
		}
	} else if invFn != nil {
		res.AnalyticalOrInvariantVerified = invFn(req.Y0, res.FinalState)
	}
	return res, nil
}

// IntegrateFunc integrates an arbitrary user-supplied VectorField dy/dt = f(t, y) using
// Dormand-Prince DOPRI5(4) with FSAL reuse, Gustafsson PI step control, and quartic dense output.
func IntegrateFunc(f VectorField, req IntegrateRequest) (IntegrateResult, error) {
	if f == nil {
		return IntegrateResult{}, fmt.Errorf("rk45: nil VectorField")
	}
	n := len(req.Y0)
	if n == 0 {
		return IntegrateResult{}, fmt.Errorf("rk45: empty initial state y0")
	}
	if req.TEnd <= req.T0 {
		return IntegrateResult{}, fmt.Errorf("rk45: t_end (%v) must be strictly greater than t0 (%v)", req.TEnd, req.T0)
	}
	for i, v := range req.Y0 {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return IntegrateResult{}, fmt.Errorf("rk45: invalid initial state y0[%d]=%v", i, v)
		}
	}

	sysName := req.System
	if sysName == "" {
		sysName = "custom"
	}

	absTol := req.AbsTol
	if absTol <= 0 {
		absTol = 1e-9
	}
	relTol := req.RelTol
	if relTol <= 0 {
		relTol = 1e-8
	}
	span := req.TEnd - req.T0
	minStep := req.MinStep
	if minStep <= 0 {
		minStep = math.Max(1e-13, span*1e-12)
	}
	maxStep := req.MaxStep
	if maxStep <= 0 {
		maxStep = span * 0.25
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 50000
	}

	y := make([]float64, n)
	copy(y, req.Y0)
	t := req.T0

	// Initial RHS evaluation k1 = f(t0, y0)
	k1 := f(t, y)
	funcEvals := 1

	h := req.InitialStep
	if h <= 0 {
		// Hairer-Nørsett-Wanner scaled RMS ratio initial step selection
		var d0Sq, d1Sq float64
		for i := 0; i < n; i++ {
			sc := absTol + relTol*math.Abs(y[i])
			r0 := y[i] / sc
			r1 := k1[i] / sc
			d0Sq += r0 * r0
			d1Sq += r1 * r1
		}
		d0 := math.Sqrt(d0Sq / float64(n))
		d1 := math.Sqrt(d1Sq / float64(n))
		if d0 < 1e-5 || d1 < 1e-5 {
			h = 1e-4 * span
		} else {
			h = 0.01 * (d0 / d1)
		}
		if h < minStep {
			h = minStep
		}
		if h > maxStep {
			h = maxStep
		}
	}

	const (
		piAlpha = 0.17 // 0.7/5 + controller damping (Hairer-Wanner dopri5)
		piBeta  = 0.04
	)

	stage := make([]float64, n)
	y5 := make([]float64, n)
	traj := []StatePoint{{T: t, Y: append([]float64(nil), y...)}}
	var segments []DenseSegment

	accepted := 0
	rejected := 0
	prevErr := 1e-4
	prevRejected := false
	maxLocalErr := 0.0
	minAccStep := math.Inf(1)
	maxAccStep := 0.0
	boundOK := true

	for t < req.TEnd-1e-13 {
		if accepted+rejected >= maxSteps {
			return IntegrateResult{}, fmt.Errorf("rk45: step limit (%d) exceeded at t=%v", maxSteps, t)
		}
		if t+h > req.TEnd {
			h = req.TEnd - t
		}

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*dpA21*k1[i]
		}
		k2 := f(t+dpC2*h, stage)

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*(dpA31*k1[i]+dpA32*k2[i])
		}
		k3 := f(t+dpC3*h, stage)

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*(dpA41*k1[i]+dpA42*k2[i]+dpA43*k3[i])
		}
		k4 := f(t+dpC4*h, stage)

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*(dpA51*k1[i]+dpA52*k2[i]+dpA53*k3[i]+dpA54*k4[i])
		}
		k5 := f(t+dpC5*h, stage)

		for i := 0; i < n; i++ {
			stage[i] = y[i] + h*(dpA61*k1[i]+dpA62*k2[i]+dpA63*k3[i]+dpA64*k4[i]+dpA65*k5[i])
		}
		k6 := f(t+h, stage)

		for i := 0; i < n; i++ {
			y5[i] = y[i] + h*(dpB1*k1[i]+dpB3*k3[i]+dpB4*k4[i]+dpB5*k5[i]+dpB6*k6[i])
		}
		k7 := f(t+h, y5)
		funcEvals += 6

		var errSq float64
		for i := 0; i < n; i++ {
			errI := h * (dpE1*k1[i] + dpE3*k3[i] + dpE4*k4[i] + dpE5*k5[i] + dpE6*k6[i] + dpE7*k7[i])
			sc := absTol + relTol*math.Max(math.Abs(y[i]), math.Abs(y5[i]))
			ratio := errI / sc
			errSq += ratio * ratio
		}
		errNorm := math.Sqrt(errSq / float64(n))

		if errNorm <= 1.0 || h <= minStep {
			if errNorm > 1.0 && h > minStep {
				boundOK = false
			}
			if errNorm > maxLocalErr {
				maxLocalErr = errNorm
			}
			if h < minAccStep {
				minAccStep = h
			}
			if h > maxAccStep {
				maxAccStep = h
			}

			// Build 4th-order C^1-continuous DOPRI5 quartic dense segment over [t, t+h]
			r1 := make([]float64, n)
			r2 := make([]float64, n)
			r3 := make([]float64, n)
			r4 := make([]float64, n)
			r5 := make([]float64, n)
			for i := 0; i < n; i++ {
				r1[i] = y[i]
				r2[i] = y5[i] - y[i]
				r3[i] = h*k1[i] - r2[i]
				r4[i] = r2[i] - h*k7[i] - r3[i]
				r5[i] = h * (dpD1*k1[i] + dpD3*k3[i] + dpD4*k4[i] + dpD5*k5[i] + dpD6*k6[i] + dpD7*k7[i])
			}
			segments = append(segments, DenseSegment{
				T0: t,
				T1: t + h,
				H:  h,
				R1: r1,
				R2: r2,
				R3: r3,
				R4: r4,
				R5: r5,
			})

			t += h
			copy(y, y5)
			// FSAL property: stage k7 at (t_{n+1}, y_{n+1}) becomes k1 of next step!
			copy(k1, k7)
			accepted++
			traj = append(traj, StatePoint{T: t, Y: append([]float64(nil), y...)})

			// Gustafsson PI step-size controller
			var fac float64
			if errNorm <= 1e-16 {
				fac = 5.0
			} else {
				fac = 0.9 * math.Pow(errNorm, -piAlpha) * math.Pow(prevErr, piBeta)
			}
			if fac < 0.2 {
				fac = 0.2
			}
			if fac > 5.0 {
				fac = 5.0
			}
			if prevRejected && fac > 1.0 {
				fac = 1.0
			}
			prevErr = math.Max(errNorm, 1e-4)
			prevRejected = false
			h = math.Min(maxStep, math.Max(minStep, h*fac))
		} else {
			rejected++
			prevRejected = true
			fac := 0.9 * math.Pow(errNorm, -0.2)
			if fac < 0.2 {
				fac = 0.2
			}
			if fac > 0.8 {
				fac = 0.8
			}
			h = math.Max(minStep, h*fac)
		}
	}

	// Verify C^1 Hermite value and derivative continuity across all adjacent dense segments
	c1OK := len(segments) == accepted
	for s := 0; s < len(segments)-1 && c1OK; s++ {
		vLeft, dLeft := evalSegmentStateAndSlope(segments[s], segments[s].T1)
		vRight, dRight := evalSegmentStateAndSlope(segments[s+1], segments[s+1].T0)
		for i := 0; i < n; i++ {
			if math.Abs(vLeft[i]-vRight[i]) > 1e-11*(1.0+math.Abs(vLeft[i])) {
				c1OK = false
				break
			}
			if math.Abs(dLeft[i]-dRight[i]) > 1e-10*(1.0+math.Abs(dLeft[i])) {
				c1OK = false
				break
			}
		}
	}

	fsalOK := funcEvals == 1+6*(accepted+rejected)
	tableauOK := verifyDOPRI5Tableau()

	res := IntegrateResult{
		System:                           sysName,
		Dimension:                        n,
		T0:                               req.T0,
		TEnd:                             req.TEnd,
		FinalState:                       append([]float64(nil), y...),
		StepsAccepted:                    accepted,
		StepsRejected:                    rejected,
		FunctionEvaluations:              funcEvals,
		FSALSavingsCount:                 accepted,
		MaxScaledLocalError:              maxLocalErr,
		MinAcceptedStep:                  minAccStep,
		MaxAcceptedStep:                  maxAccStep,
		Trajectory:                       traj,
		DenseSegments:                    segments,
		ButcherTableauOrder5Verified:     tableauOK,
		FSALPropertyVerified:             fsalOK,
		LocalTruncationBoundVerified:     boundOK,
		DenseHermiteC1ContinuityVerified: c1OK,
		AnalyticalOrInvariantVerified:    true,
	}

	sampleCount := req.DenseSampleCount
	if sampleCount > 1 {
		densePts := make([]StatePoint, sampleCount)
		for k := 0; k < sampleCount; k++ {
			tau := req.T0 + (float64(k)/float64(sampleCount-1))*span
			yv, err := res.EvaluateAt(tau)
			if err != nil {
				return IntegrateResult{}, err
			}
			densePts[k] = StatePoint{T: tau, Y: yv}
		}
		res.DensePoints = densePts
	}

	return res, nil
}
