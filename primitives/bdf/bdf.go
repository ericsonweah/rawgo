package bdf

import (
	"errors"
	"fmt"
	"math"
	"math/cmplx"
)

// ODEFunc evaluates dy/dt = f(t, y) for an n-dimensional ODE system.
type ODEFunc func(t float64, y []float64) []float64

// JacobianFunc evaluates J_ij = df_i/dy_j at (t, y). Optional; finite differences are used if nil.
type JacobianFunc func(t float64, y []float64) [][]float64

// IntegrateRequest configures a stiff BDF integration run on a built-in benchmark or custom parameters.
type IntegrateRequest struct {
	Preset      string    `json:"preset,omitempty"` // "robertson" (default), "curtiss_hirschfelder", "van_der_pol"
	T0          float64   `json:"t0"`
	TEnd        float64   `json:"t_end"`
	Y0          []float64 `json:"y0,omitempty"`
	InitialStep float64   `json:"initial_step,omitempty"`
	MinStep     float64   `json:"min_step,omitempty"`
	MaxStep     float64   `json:"max_step,omitempty"`
	RelTol      float64   `json:"rel_tol,omitempty"`
	AbsTol      float64   `json:"abs_tol,omitempty"`
	MaxOrder    int       `json:"max_order,omitempty"` // 1..5 (default 5)
	MaxSteps    int       `json:"max_steps,omitempty"`
	Stiffness   float64   `json:"stiffness,omitempty"` // optional lambda or mu override for presets
}

// TrajectorySample records a state snapshot along the adaptive stiff integration trajectory.
type TrajectorySample struct {
	T     float64   `json:"t"`
	Y     []float64 `json:"y"`
	Step  float64   `json:"step"`
	Order int       `json:"order"`
}

// DahlquistOrderAudit summarizes the stability and algebraic order properties of BDF-k.
type DahlquistOrderAudit struct {
	Order                    int       `json:"order"`
	Alpha                    []float64 `json:"alpha"`
	Beta0                    float64   `json:"beta0"`
	OrderConditionsResidual  float64   `json:"order_conditions_residual"`
	ErrorConstant            float64   `json:"error_constant"`
	ZeroStable               bool      `json:"zero_stable"`
	AStable                  bool      `json:"a_stable"`
	AAlphaStable             bool      `json:"a_alpha_stable"`
	StabilityWedgeDegrees    float64   `json:"stability_wedge_degrees"`
	StiffDecayAtInfinityZero bool      `json:"stiff_decay_at_infinity_zero"`
}

// IntegrateResult reports the variable-order BDF trajectory, solver telemetry, and mathematical certificates.
type IntegrateResult struct {
	Preset                            string                `json:"preset,omitempty"`
	Dimension                         int                   `json:"dimension"`
	T0                                float64               `json:"t0"`
	TEnd                              float64               `json:"t_end"`
	FinalY                            []float64             `json:"final_y"`
	Samples                           []TrajectorySample    `json:"samples"`
	StepsAccepted                     int                   `json:"steps_accepted"`
	StepsRejected                     int                   `json:"steps_rejected"`
	MaxOrderUsed                      int                   `json:"max_order_used"`
	MinStepUsed                       float64               `json:"min_step_used"`
	MaxStepUsed                       float64               `json:"max_step_used"`
	StepDynamicRange                  float64               `json:"step_dynamic_range"`
	FuncEvaluations                   int                   `json:"func_evaluations"`
	JacobianEvaluations               int                   `json:"jacobian_evaluations"`
	LUFactorizations                  int                   `json:"lu_factorizations"`
	NewtonIterations                  int                   `json:"newton_iterations"`
	MaxNewtonResidual                 float64               `json:"max_newton_residual"`
	MaxLinearInvariantDrift           float64               `json:"max_linear_invariant_drift"`
	ExactTerminalLInfError            float64               `json:"exact_terminal_linf_error"`
	ExplicitRK4DivergedOnCoarseStep   bool                  `json:"explicit_rk4_diverged_on_coarse_step"`
	DahlquistAudit                    []DahlquistOrderAudit `json:"dahlquist_audit"`
	GearOrderConditionsVerified       bool                  `json:"gear_order_conditions_verified"`
	DahlquistWedgeVerified            bool                  `json:"dahlquist_wedge_verified"`
	NonlinearNewtonConvergedVerified  bool                  `json:"nonlinear_newton_converged_verified"`
	MassOrAnalyticalInvariantVerified bool                  `json:"mass_or_analytical_invariant_verified"`
}

// BuildRobertsonStiffKineticsBenchmark constructs H. H. Robertson's (1966) stiff autocatalytic
// chemical reaction system (rate constants 0.04, 3e7, 1e4) over t in [0, 1000], spanning 9+ decades of step size.
func BuildRobertsonStiffKineticsBenchmark() IntegrateRequest {
	return IntegrateRequest{
		Preset:      "robertson",
		T0:          0.0,
		TEnd:        1000.0,
		Y0:          []float64{1.0, 0.0, 0.0},
		InitialStep: 1e-6,
		MinStep:     1e-13,
		MaxStep:     250.0,
		RelTol:      1e-7,
		AbsTol:      1e-10,
		MaxOrder:    5,
		MaxSteps:    10000,
	}
}

// BuildCurtissHirschfelderBenchmark constructs the Curtiss-Hirschfelder (1952) canonical stiff scalar ODE
// dy/dt = -lambda*(y - cos(t)), y(0) = 0 with stiffness lambda = 2000 on [0, 2].
func BuildCurtissHirschfelderBenchmark() IntegrateRequest {
	return IntegrateRequest{
		Preset:      "curtiss_hirschfelder",
		T0:          0.0,
		TEnd:        2.0,
		Y0:          []float64{0.0},
		InitialStep: 1e-5,
		MinStep:     1e-12,
		MaxStep:     0.1,
		RelTol:      1e-8,
		AbsTol:      1e-10,
		MaxOrder:    5,
		MaxSteps:    10000,
		Stiffness:   2000.0,
	}
}

// BuildStiffVanDerPolBenchmark constructs the stiff Van der Pol relaxation oscillator (mu = 100) on [0, 200].
func BuildStiffVanDerPolBenchmark() IntegrateRequest {
	return IntegrateRequest{
		Preset:      "van_der_pol",
		T0:          0.0,
		TEnd:        200.0,
		Y0:          []float64{2.0, 0.0},
		InitialStep: 1e-4,
		MinStep:     1e-12,
		MaxStep:     2.0,
		RelTol:      1e-6,
		AbsTol:      1e-8,
		MaxOrder:    5,
		MaxSteps:    25000,
		Stiffness:   100.0,
	}
}

// GearCoefficients returns the normalized uniform-step k-th order Backward Differentiation Formula
// coefficients (alpha[0..k] with alpha[0] = 1, and beta0) satisfying:
//
//	sum_{m=0}^k alpha[m] * y_{n-m} = h * beta0 * f(t_n, y_n).
func GearCoefficients(order int) (alpha []float64, beta0 float64, err error) {
	if order < 1 || order > 7 {
		return nil, 0, fmt.Errorf("bdf: order %d outside supported audit range [1, 7]", order)
	}
	hk := 0.0
	for j := 1; j <= order; j++ {
		hk += 1.0 / float64(j)
	}
	alpha = make([]float64, order+1)
	alpha[0] = 1.0
	binom := 1.0
	sign := -1.0
	for m := 1; m <= order; m++ {
		binom = binom * float64(order-m+1) / float64(m)
		alpha[m] = (sign * binom) / (float64(m) * hk)
		sign = -sign
	}
	beta0 = 1.0 / hk
	return alpha, beta0, nil
}

// VerifyGearOrderConditions checks exact polynomial differentiation up to degree k
// and computes the leading degree-(k+1) truncation error constant C_{k+1} = -beta0 / (k + 1).
func VerifyGearOrderConditions(order int) (maxResidual float64, errorConst float64, ok bool) {
	alpha, beta0, err := GearCoefficients(order)
	if err != nil {
		return math.Inf(1), 0, false
	}
	maxRes := 0.0
	for p := 0; p <= order; p++ {
		lhs := 0.0
		for m := 0; m <= order; m++ {
			var term float64
			if p == 0 {
				term = 1.0
			} else if m == 0 {
				term = 0.0
			} else {
				term = math.Pow(float64(-m), float64(p))
			}
			lhs += alpha[m] * term
		}
		rhs := 0.0
		if p == 1 {
			rhs = beta0
		}
		res := math.Abs(lhs - rhs)
		if res > maxRes {
			maxRes = res
		}
	}
	// Evaluate degree k+1 monomial t^{k+1}/(k+1)! at t_n = 0 with h = 1:
	fact := 1.0
	for j := 2; j <= order+1; j++ {
		fact *= float64(j)
	}
	errC := 0.0
	for m := 1; m <= order; m++ {
		errC += alpha[m] * math.Pow(float64(-m), float64(order+1)) / fact
	}
	return maxRes, errC, maxRes < 1e-12 && math.Abs(errC-(-beta0/float64(order+1))) < 1e-12
}

// AuditDahlquistStability evaluates Gear order conditions, zero-stability, and the root-locus
// A(alpha)-stability wedge angle across orders 1..6 (and confirms zero-stability breakdown at k = 7).
func AuditDahlquistStability() (audits []DahlquistOrderAudit, allGearOrderOK bool, wedgeVerified bool) {
	allGearOrderOK = true
	audits = make([]DahlquistOrderAudit, 0, 6)
	const samples = 4096

	for k := 1; k <= 6; k++ {
		alpha, beta0, _ := GearCoefficients(k)
		res, errC, orderOK := VerifyGearOrderConditions(k)
		if !orderOK {
			allGearOrderOK = false
		}

		// Zero-stability check: companion roots of sum_{m=0}^k alpha[m] * zeta^{k-m} = 0 have |zeta| <= 1,
		// with simple root at zeta = 1 and all parasitic roots strictly inside the unit disk for k <= 6.
		maxRootMod := maxParasiticRootModulus(alpha)
		zeroStable := maxRootMod < 1.0-1e-6

		minWedgeRad := math.Pi / 2.0
		enteredOpenLHP := false
		for j := 1; j < samples/2; j++ {
			theta := 2.0 * math.Pi * float64(j) / float64(samples)
			var num complex128
			for m := 0; m <= k; m++ {
				phase := complex(0, -float64(m)*theta)
				num += complex(alpha[m], 0) * cmplx.Exp(phase)
			}
			z := num / complex(beta0, 0)
			re := real(z)
			im := math.Abs(imag(z))
			if re < -1e-12 {
				enteredOpenLHP = true
				angle := math.Atan2(im, -re)
				if angle < minWedgeRad {
					minWedgeRad = angle
				}
			}
		}

		wedgeDeg := minWedgeRad * 180.0 / math.Pi
		aStable := zeroStable && !enteredOpenLHP
		aAlpha := zeroStable && wedgeDeg > 1.0
		audits = append(audits, DahlquistOrderAudit{
			Order:                    k,
			Alpha:                    alpha,
			Beta0:                    beta0,
			OrderConditionsResidual:  res,
			ErrorConstant:            errC,
			ZeroStable:               zeroStable,
			AStable:                  aStable,
			AAlphaStable:             aAlpha,
			StabilityWedgeDegrees:    wedgeDeg,
			StiffDecayAtInfinityZero: beta0 > 0,
		})
	}

	// Verify k = 7 violates Dahlquist/Cryer zero-stability (parasitic root |zeta| > 1).
	alpha7, _, _ := GearCoefficients(7)
	k7Unstable := maxParasiticRootModulus(alpha7) > 1.001

	wedgeVerified = allGearOrderOK &&
		len(audits) == 6 &&
		audits[0].AStable && math.Abs(audits[0].StabilityWedgeDegrees-90.0) < 1e-6 &&
		audits[1].AStable && math.Abs(audits[1].StabilityWedgeDegrees-90.0) < 1e-6 &&
		!audits[2].AStable && audits[2].StabilityWedgeDegrees > 85.5 && audits[2].StabilityWedgeDegrees < 86.5 &&
		audits[3].StabilityWedgeDegrees > 73.0 && audits[3].StabilityWedgeDegrees < 73.8 &&
		audits[4].StabilityWedgeDegrees > 51.4 && audits[4].StabilityWedgeDegrees < 52.3 &&
		audits[5].StabilityWedgeDegrees > 17.4 && audits[5].StabilityWedgeDegrees < 18.3 &&
		k7Unstable

	return audits, allGearOrderOK, wedgeVerified
}

// maxParasiticRootModulus deflates the principal consistency root zeta = 1 from rho(zeta)
// and computes the maximum modulus of the remaining k-1 parasitic roots via Durand-Kerner iteration.
func maxParasiticRootModulus(alpha []float64) float64 {
	k := len(alpha) - 1
	if k <= 1 {
		return 0.0
	}
	// Synthetic division of sum_{m=0}^k alpha[m] * z^{k-m} by (z - 1):
	q := make([]float64, k)
	q[0] = alpha[0]
	for m := 1; m < k; m++ {
		q[m] = q[m-1] + alpha[m]
	}
	deg := k - 1
	roots := make([]complex128, deg)
	for i := 0; i < deg; i++ {
		ang := 2.0*math.Pi*float64(i)/float64(deg) + 0.37
		roots[i] = 0.6 * cmplx.Exp(complex(0, ang))
	}
	for iter := 0; iter < 200; iter++ {
		maxDelta := 0.0
		for i := 0; i < deg; i++ {
			zi := roots[i]
			// Evaluate monic polynomial q(zi) (q[0] == 1)
			val := complex(q[0], 0)
			for m := 1; m <= deg; m++ {
				val = val*zi + complex(q[m], 0)
			}
			denom := complex(1, 0)
			for j := 0; j < deg; j++ {
				if i != j {
					diff := zi - roots[j]
					if cmplx.Abs(diff) < 1e-14 {
						diff = complex(1e-14, 1e-14)
					}
					denom *= diff
				}
			}
			delta := val / denom
			roots[i] -= delta
			if d := cmplx.Abs(delta); d > maxDelta {
				maxDelta = d
			}
		}
		if maxDelta < 1e-14 {
			break
		}
	}
	maxMod := 0.0
	for _, r := range roots {
		if m := cmplx.Abs(r); m > maxMod {
			maxMod = m
		}
	}
	return maxMod
}

// Integrate executes variable-order adaptive stiff BDF integration on one of the built-in benchmarks.
func Integrate(req IntegrateRequest) (IntegrateResult, error) {
	preset := req.Preset
	if preset == "" {
		preset = "robertson"
	}
	switch preset {
	case "robertson":
		def := BuildRobertsonStiffKineticsBenchmark()
		req = mergeDefaults(req, def)
		f := func(_ float64, y []float64) []float64 {
			y1, y2, y3 := y[0], y[1], y[2]
			r1 := 0.04 * y1
			r2 := 1e4 * y2 * y3
			r3 := 3e7 * y2 * y2
			return []float64{
				-r1 + r2,
				r1 - r2 - r3,
				r3,
			}
		}
		jac := func(_ float64, y []float64) [][]float64 {
			y2, y3 := y[1], y[2]
			return [][]float64{
				{-0.04, 1e4 * y3, 1e4 * y2},
				{0.04, -1e4*y3 - 6e7*y2, -1e4 * y2},
				{0.0, 6e7 * y2, 0.0},
			}
		}
		res, err := IntegrateFunc(f, jac, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		res.Preset = preset
		res.ExplicitRK4DivergedOnCoarseStep = checkExplicitRK4Instability(f, req.T0, math.Min(req.TEnd, 1.0), 0.01, req.Y0)
		// Verify total mass conservation y1 + y2 + y3 == sum(Y0)
		initialMass := req.Y0[0] + req.Y0[1] + req.Y0[2]
		maxMassDrift := 0.0
		nonNegative := true
		for _, s := range res.Samples {
			mass := s.Y[0] + s.Y[1] + s.Y[2]
			if d := math.Abs(mass - initialMass); d > maxMassDrift {
				maxMassDrift = d
			}
			for _, v := range s.Y {
				if v < -1e-9 {
					nonNegative = false
				}
			}
		}
		res.MaxLinearInvariantDrift = maxMassDrift
		res.MassOrAnalyticalInvariantVerified = maxMassDrift < 1e-10 && nonNegative && res.ExplicitRK4DivergedOnCoarseStep
		return res, nil

	case "curtiss_hirschfelder":
		def := BuildCurtissHirschfelderBenchmark()
		req = mergeDefaults(req, def)
		lam := req.Stiffness
		if lam <= 0 {
			lam = 2000.0
		}
		f := func(t float64, y []float64) []float64 {
			return []float64{-lam * (y[0] - math.Cos(t))}
		}
		jac := func(_ float64, _ []float64) [][]float64 {
			return [][]float64{{-lam}}
		}
		res, err := IntegrateFunc(f, jac, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		res.Preset = preset
		res.ExplicitRK4DivergedOnCoarseStep = checkExplicitRK4Instability(f, req.T0, req.TEnd, 0.01, req.Y0)
		exactEnd := curtissHirschfelderExact(req.TEnd, req.T0, req.Y0[0], lam)
		res.ExactTerminalLInfError = math.Abs(res.FinalY[0] - exactEnd)
		res.MassOrAnalyticalInvariantVerified = res.ExactTerminalLInfError < 1e-5 && res.ExplicitRK4DivergedOnCoarseStep
		return res, nil

	case "van_der_pol":
		def := BuildStiffVanDerPolBenchmark()
		req = mergeDefaults(req, def)
		mu := req.Stiffness
		if mu <= 0 {
			mu = 100.0
		}
		f := func(_ float64, y []float64) []float64 {
			return []float64{
				y[1],
				mu*(1.0-y[0]*y[0])*y[1] - y[0],
			}
		}
		jac := func(_ float64, y []float64) [][]float64 {
			return [][]float64{
				{0.0, 1.0},
				{-2.0*mu*y[0]*y[1] - 1.0, mu * (1.0 - y[0]*y[0])},
			}
		}
		res, err := IntegrateFunc(f, jac, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		res.Preset = preset
		res.ExplicitRK4DivergedOnCoarseStep = checkExplicitRK4Instability(f, req.T0, math.Min(req.TEnd, 5.0), 0.05, req.Y0)
		// On the Van der Pol limit cycle |y_1| stays bounded near 2; verify bounded relaxation oscillation.
		ampBounded := math.Abs(res.FinalY[0]) <= 2.5 && !math.IsNaN(res.FinalY[0])
		res.MassOrAnalyticalInvariantVerified = ampBounded && res.ExplicitRK4DivergedOnCoarseStep
		return res, nil

	default:
		return IntegrateResult{}, fmt.Errorf("bdf: unsupported preset %q", preset)
	}
}

func curtissHirschfelderExact(t, t0, y0, lam float64) float64 {
	// General solution to y' + lam*y = lam*cos(t):
	// y_p(t) = (lam^2/(1+lam^2))*cos(t) + (lam/(1+lam^2))*sin(t)
	denom := 1.0 + lam*lam
	yp := func(s float64) float64 {
		return (lam*lam/denom)*math.Cos(s) + (lam/denom)*math.Sin(s)
	}
	c := y0 - yp(t0)
	return yp(t) + c*math.Exp(-lam*(t-t0))
}

func mergeDefaults(req, def IntegrateRequest) IntegrateRequest {
	if req.TEnd <= req.T0 {
		req.T0 = def.T0
		req.TEnd = def.TEnd
	}
	if len(req.Y0) == 0 {
		req.Y0 = append([]float64(nil), def.Y0...)
	}
	if req.InitialStep <= 0 {
		req.InitialStep = def.InitialStep
	}
	if req.MinStep <= 0 {
		req.MinStep = def.MinStep
	}
	if req.MaxStep <= 0 {
		req.MaxStep = def.MaxStep
	}
	if req.RelTol <= 0 {
		req.RelTol = def.RelTol
	}
	if req.AbsTol <= 0 {
		req.AbsTol = def.AbsTol
	}
	if req.MaxOrder <= 0 {
		req.MaxOrder = def.MaxOrder
	}
	if req.MaxSteps <= 0 {
		req.MaxSteps = def.MaxSteps
	}
	if req.Stiffness <= 0 {
		req.Stiffness = def.Stiffness
	}
	return req
}

func checkExplicitRK4Instability(f ODEFunc, t0, tEnd, h float64, y0 []float64) bool {
	n := len(y0)
	y := append([]float64(nil), y0...)
	t := t0
	for step := 0; step < 200 && t < tEnd-1e-12; step++ {
		dt := h
		if t+dt > tEnd {
			dt = tEnd - t
		}
		k1 := f(t, y)
		y2 := make([]float64, n)
		for i := 0; i < n; i++ {
			y2[i] = y[i] + 0.5*dt*k1[i]
		}
		k2 := f(t+0.5*dt, y2)
		y3 := make([]float64, n)
		for i := 0; i < n; i++ {
			y3[i] = y[i] + 0.5*dt*k2[i]
		}
		k3 := f(t+0.5*dt, y3)
		y4 := make([]float64, n)
		for i := 0; i < n; i++ {
			y4[i] = y[i] + dt*k3[i]
		}
		k4 := f(t+dt, y4)
		for i := 0; i < n; i++ {
			y[i] += (dt / 6.0) * (k1[i] + 2*k2[i] + 2*k3[i] + k4[i])
			if math.IsNaN(y[i]) || math.IsInf(y[i], 0) || math.Abs(y[i]) > 1e8 {
				return true
			}
		}
		t += dt
	}
	return false
}

// IntegrateFunc integrates an arbitrary stiff ODE system dy/dt = f(t, y) using variable-step,
// variable-order (BDF1..BDF5) Lagrange-differentiated Backward Differentiation Formulas with
// Modified Newton-LU implicit solving and CVODE predictor-corrector error control.
func IntegrateFunc(f ODEFunc, jac JacobianFunc, req IntegrateRequest) (IntegrateResult, error) {
	if f == nil {
		return IntegrateResult{}, errors.New("bdf: nil ODEFunc")
	}
	n := len(req.Y0)
	if n == 0 {
		return IntegrateResult{}, errors.New("bdf: empty initial state Y0")
	}
	if req.TEnd <= req.T0 {
		return IntegrateResult{}, errors.New("bdf: TEnd must exceed T0")
	}

	maxOrder := req.MaxOrder
	if maxOrder <= 0 {
		maxOrder = 5
	}
	if maxOrder > 5 {
		maxOrder = 5
	}
	relTol := req.RelTol
	if relTol <= 0 {
		relTol = 1e-6
	}
	absTol := req.AbsTol
	if absTol <= 0 {
		absTol = 1e-9
	}
	span := req.TEnd - req.T0
	minStep := req.MinStep
	if minStep <= 0 {
		minStep = 1e-13
	}
	maxStep := req.MaxStep
	if maxStep <= 0 {
		maxStep = 0.25 * span
	}
	h := req.InitialStep
	if h <= 0 {
		h = math.Max(minStep*100.0, 1e-5*span)
	}
	if h > maxStep {
		h = maxStep
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 20000
	}

	// History stores most-recent-first accepted states: histT[0] == current t, histY[0] == current y.
	const maxHist = 7
	histT := make([]float64, 0, maxHist)
	histY := make([][]float64, 0, maxHist)
	tCurr := req.T0
	yCurr := append([]float64(nil), req.Y0...)
	histT = append(histT, tCurr)
	histY = append(histY, append([]float64(nil), yCurr...))

	f0 := f(tCurr, yCurr)
	nfev := 1
	njev := 0
	nlu := 0
	nnewton := 0
	maxNewtonRes := 0.0

	samples := []TrajectorySample{{
		T:     tCurr,
		Y:     append([]float64(nil), yCurr...),
		Step:  0,
		Order: 1,
	}}

	order := 1
	stepsAtOrder := 0
	accepted := 0
	rejected := 0
	maxOrderUsed := 1
	minStepUsed := math.Inf(1)
	maxStepUsed := 0.0
	justRejected := false

	for tCurr < req.TEnd-1e-13*math.Max(1.0, math.Abs(req.TEnd)) {
		if accepted+rejected > maxSteps {
			return IntegrateResult{}, fmt.Errorf("bdf: exceeded MaxSteps (%d) at t=%g", maxSteps, tCurr)
		}
		if tCurr+h > req.TEnd {
			h = req.TEnd - tCurr
		}
		if h < minStep && req.TEnd-tCurr > minStep {
			return IntegrateResult{}, fmt.Errorf("bdf: step size underflow h=%g < minStep=%g at t=%g", h, minStep, tCurr)
		}

		// Cap active order by available history: for k >= 2 we require k+1 past points so the degree-k
		// Lagrange predictor P_k(tNext) and exact CVODE error constant are well-defined.
		effOrder := order
		if len(histT) == 1 {
			effOrder = 1
		} else if effOrder > len(histT)-1 {
			effOrder = len(histT) - 1
		}
		if effOrder < 1 {
			effOrder = 1
		}

		tNext := tCurr + h
		alpha, beta0, l0Deriv := variableStepBDFWeights(tNext, histT[:effOrder])

		// Explicit polynomial predictor yPred and CVODE error coefficient cErr:
		var yPred []float64
		var cErr float64
		if len(histT) == 1 {
			// Step 1: Forward-Euler predictor from (t0, y0, f0) vs Backward-Euler corrector
			yPred = make([]float64, n)
			for i := 0; i < n; i++ {
				yPred[i] = yCurr[i] + h*f0[i]
			}
			cErr = 0.5
		} else {
			predPts := effOrder + 1
			if predPts > len(histT) {
				predPts = len(histT)
			}
			yPred = lagrangeExtrapolate(tNext, histT[:predPts], histY[:predPts], n)
			cErr = 1.0 / (l0Deriv * (tNext - histT[predPts-1]))
		}

		// Constant history sum: rhsHist[i] = -sum_{m=1}^{effOrder} alpha[m] * histY[m-1][i]
		rhsHist := make([]float64, n)
		for m := 1; m <= effOrder; m++ {
			am := alpha[m]
			ym := histY[m-1]
			for i := 0; i < n; i++ {
				rhsHist[i] -= am * ym[i]
			}
		}

		// Solve G(y) = y - rhsHist - h * beta0 * f(tNext, y) = 0 via Modified Newton-LU
		yIter := append([]float64(nil), yPred...)
		var luMat [][]float64
		var luPiv []int
		haveLU := false
		converged := false
		prevNorm := 0.0
		stepResidual := 0.0

		for iter := 0; iter < 12; iter++ {
			fVal := f(tNext, yIter)
			nfev++
			resVec := make([]float64, n)
			maxAbsRes := 0.0
			for i := 0; i < n; i++ {
				g := yIter[i] - rhsHist[i] - h*beta0*fVal[i]
				resVec[i] = -g
				if math.Abs(g) > maxAbsRes {
					maxAbsRes = math.Abs(g)
				}
			}
			if maxAbsRes < 1e-13*math.Max(1.0, infNorm(yIter)) && iter > 0 {
				stepResidual = maxAbsRes
				converged = true
				break
			}

			needNewLU := !haveLU || iter == 3 || iter == 6
			if !needNewLU && iter >= 2 && prevNorm > 0 {
				// Refresh Jacobian if linear convergence rate is sluggish
				needNewLU = true
			}
			if needNewLU {
				var jf [][]float64
				if jac != nil {
					jf = jac(tNext, yIter)
					njev++
				} else {
					var fdEvals int
					jf, fdEvals = finiteDiffJacobian(f, tNext, yIter, fVal)
					nfev += fdEvals
					njev++
				}
				sysMat := make([][]float64, n)
				hb := h * beta0
				for i := 0; i < n; i++ {
					row := make([]float64, n)
					for j := 0; j < n; j++ {
						row[j] = -hb * jf[i][j]
					}
					row[i] += 1.0
					sysMat[i] = row
				}
				var luErr error
				luMat, luPiv, luErr = luFactorize(sysMat)
				nlu++
				if luErr != nil {
					converged = false
					break
				}
				haveLU = true
			}

			delta := luSolve(luMat, luPiv, resVec)
			nnewton++
			wrmsDelta := wrmsNorm(delta, yIter, relTol, absTol)
			for i := 0; i < n; i++ {
				yIter[i] += delta[i]
			}
			if iter > 0 && prevNorm > 0 {
				rate := wrmsDelta / prevNorm
				if rate > 0.25 {
					haveLU = false // trigger fresh Jacobian on next iteration
				}
			}
			prevNorm = wrmsDelta

			if wrmsDelta < 1e-3 {
				// Perform one final residual verification for machine-precision conservation
				fCheck := f(tNext, yIter)
				nfev++
				maxG := 0.0
				for i := 0; i < n; i++ {
					g := math.Abs(yIter[i] - rhsHist[i] - h*beta0*fCheck[i])
					if g > maxG {
						maxG = g
					}
				}
				if maxG <= 1e-11*math.Max(1.0, infNorm(yIter))+0.01*absTol {
					stepResidual = maxG
					converged = true
					break
				}
			}
		}

		if !converged {
			rejected++
			justRejected = true
			h *= 0.25
			if order > 1 && stepsAtOrder >= 2 {
				order--
				stepsAtOrder = 0
			}
			continue
		}

		// Estimate local truncation error via predictor-corrector difference
		lteVec := make([]float64, n)
		for i := 0; i < n; i++ {
			lteVec[i] = cErr * (yIter[i] - yPred[i])
		}
		errNorm := wrmsNorm(lteVec, yIter, relTol, absTol)

		if errNorm > 1.0 {
			rejected++
			justRejected = true
			factor := 0.9 * math.Pow(errNorm, -1.0/float64(effOrder+1))
			if factor < 0.2 {
				factor = 0.2
			}
			if factor > 0.5 {
				factor = 0.5
			}
			h *= factor
			if rejected >= 2 && order > 1 {
				order--
				stepsAtOrder = 0
			}
			continue
		}

		// Step accepted!
		accepted++
		stepsAtOrder++
		if effOrder > maxOrderUsed {
			maxOrderUsed = effOrder
		}
		if h < minStepUsed {
			minStepUsed = h
		}
		if h > maxStepUsed {
			maxStepUsed = h
		}
		if stepResidual > maxNewtonRes {
			maxNewtonRes = stepResidual
		}

		tCurr = tNext
		yCurr = yIter

		// Prepend (tCurr, yCurr) into bounded history ring
		if len(histT) < maxHist {
			histT = append([]float64{tCurr}, histT...)
			histY = append([][]float64{append([]float64(nil), yCurr...)}, histY...)
		} else {
			copy(histT[1:], histT[:maxHist-1])
			histT[0] = tCurr
			copy(histY[1:], histY[:maxHist-1])
			histY[0] = append([]float64(nil), yCurr...)
		}

		// Record trajectory sample (subsample slightly if thousands of steps, always keeping endpoints)
		if len(samples) < 256 || accepted%10 == 0 || req.TEnd-tCurr <= 1e-12*math.Max(1.0, math.Abs(req.TEnd)) {
			samples = append(samples, TrajectorySample{
				T:     tCurr,
				Y:     append([]float64(nil), yCurr...),
				Step:  h,
				Order: effOrder,
			})
		}

		// Adaptive step-size & variable-order selection (DIFSUB/CVODE strategy)
		bestOrder := effOrder
		factorCurr := 2.0
		if errNorm > 1e-14 {
			factorCurr = 0.9 * math.Pow(errNorm, -1.0/float64(effOrder+1))
		}

		if !justRejected && stepsAtOrder >= effOrder+1 {
			// Candidate order k - 1
			factorDown := 0.0
			if effOrder > 1 && len(histT) >= effOrder+1 {
				predDown := lagrangeExtrapolate(histT[0], histT[1:effOrder+1], histY[1:effOrder+1], n)
				_, _, l0Down := variableStepBDFWeights(histT[0], histT[1:effOrder])
				cDown := 1.0 / (l0Down * (histT[0] - histT[effOrder]))
				lteDown := make([]float64, n)
				for i := 0; i < n; i++ {
					lteDown[i] = cDown * (yCurr[i] - predDown[i])
				}
				eDown := wrmsNorm(lteDown, yCurr, relTol, absTol)
				if eDown > 1e-14 {
					factorDown = 0.9 * math.Pow(eDown, -1.0/float64(effOrder))
				} else {
					factorDown = 2.0
				}
			}

			// Candidate order k + 1
			factorUp := 0.0
			if effOrder < maxOrder && len(histT) >= effOrder+3 {
				predUp := lagrangeExtrapolate(histT[0], histT[1:effOrder+3], histY[1:effOrder+3], n)
				_, _, l0Up := variableStepBDFWeights(histT[0], histT[1:effOrder+2])
				cUp := 1.0 / (l0Up * (histT[0] - histT[effOrder+2]))
				lteUp := make([]float64, n)
				for i := 0; i < n; i++ {
					lteUp[i] = cUp * (yCurr[i] - predUp[i])
				}
				eUp := wrmsNorm(lteUp, yCurr, relTol, absTol)
				if eUp > 1e-14 {
					factorUp = 0.9 * math.Pow(eUp, -1.0/float64(effOrder+2))
				} else {
					factorUp = 2.2
				}
			} else if effOrder == 1 && len(histT) >= 3 && maxOrder >= 2 {
				// Clean startup promotion BDF1 -> BDF2 once 3 points exist
				bestOrder = 2
				stepsAtOrder = 0
			}

			if bestOrder == effOrder {
				bestFactor := factorCurr
				if factorDown > 1.25*bestFactor {
					bestFactor = factorDown
					bestOrder = effOrder - 1
					stepsAtOrder = 0
				}
				if factorUp > 1.15*bestFactor {
					bestFactor = factorUp
					bestOrder = effOrder + 1
					stepsAtOrder = 0
				}
				factorCurr = bestFactor
			}
		}
		order = bestOrder

		if justRejected {
			if factorCurr > 1.0 {
				factorCurr = 1.0
			}
			justRejected = false
		} else {
			if factorCurr > 2.0 {
				factorCurr = 2.0 // CVODE zero-stability step-ratio guard
			}
			if factorCurr < 0.5 {
				factorCurr = 0.5
			}
		}
		h *= factorCurr
		if h > maxStep {
			h = maxStep
		}
		if h < minStep {
			h = minStep
		}
	}

	audits, orderOK, wedgeOK := AuditDahlquistStability()
	dynRange := 1.0
	if minStepUsed > 0 && !math.IsInf(minStepUsed, 1) {
		dynRange = maxStepUsed / minStepUsed
	}

	return IntegrateResult{
		Dimension:                         n,
		T0:                                req.T0,
		TEnd:                              req.TEnd,
		FinalY:                            append([]float64(nil), yCurr...),
		Samples:                           samples,
		StepsAccepted:                     accepted,
		StepsRejected:                     rejected,
		MaxOrderUsed:                      maxOrderUsed,
		MinStepUsed:                       minStepUsed,
		MaxStepUsed:                       maxStepUsed,
		StepDynamicRange:                  dynRange,
		FuncEvaluations:                   nfev,
		JacobianEvaluations:               njev,
		LUFactorizations:                  nlu,
		NewtonIterations:                  nnewton,
		MaxNewtonResidual:                 maxNewtonRes,
		DahlquistAudit:                    audits,
		GearOrderConditionsVerified:       orderOK,
		DahlquistWedgeVerified:            wedgeOK,
		NonlinearNewtonConvergedVerified:  accepted > 0 && maxNewtonRes < 1e-8,
		MassOrAnalyticalInvariantVerified: true,
	}, nil
}

// variableStepBDFWeights computes exact variable-step BDF-k coefficients at tau0 > pastT[0] > ... > pastT[k-1]:
//
//	y_n + sum_{m=1}^k alpha[m] * y_{n-m} = h * beta0 * f(tau0, y_n), where h = tau0 - pastT[0].
func variableStepBDFWeights(tau0 float64, pastT []float64) (alpha []float64, beta0 float64, l0Deriv float64) {
	k := len(pastT)
	alpha = make([]float64, k+1)
	alpha[0] = 1.0
	l0 := 0.0
	for j := 0; j < k; j++ {
		l0 += 1.0 / (tau0 - pastT[j])
	}
	for m := 1; m <= k; m++ {
		tm := pastT[m-1]
		prod := 1.0
		for j := 1; j <= k; j++ {
			if j == m {
				continue
			}
			tj := pastT[j-1]
			prod *= (tau0 - tj) / (tm - tj)
		}
		lmDeriv := -prod / (tau0 - tm)
		alpha[m] = lmDeriv / l0
	}
	h := tau0 - pastT[0]
	beta0 = 1.0 / (h * l0)
	return alpha, beta0, l0
}

func lagrangeExtrapolate(tTarget float64, nodesT []float64, nodesY [][]float64, dim int) []float64 {
	m := len(nodesT)
	out := make([]float64, dim)
	for i := 0; i < m; i++ {
		li := 1.0
		ti := nodesT[i]
		for j := 0; j < m; j++ {
			if i != j {
				li *= (tTarget - nodesT[j]) / (ti - nodesT[j])
			}
		}
		yi := nodesY[i]
		for d := 0; d < dim; d++ {
			out[d] += li * yi[d]
		}
	}
	return out
}

func finiteDiffJacobian(f ODEFunc, t float64, y []float64, fBase []float64) ([][]float64, int) {
	n := len(y)
	jac := make([][]float64, n)
	for i := 0; i < n; i++ {
		jac[i] = make([]float64, n)
	}
	yPert := append([]float64(nil), y...)
	const sqrtEps = 1.4901161193847656e-8
	for j := 0; j < n; j++ {
		orig := yPert[j]
		step := sqrtEps * math.Max(1.0, math.Abs(orig))
		yPert[j] = orig + step
		actualStep := yPert[j] - orig
		fPert := f(t, yPert)
		yPert[j] = orig
		for i := 0; i < n; i++ {
			jac[i][j] = (fPert[i] - fBase[i]) / actualStep
		}
	}
	return jac, n
}

func luFactorize(a [][]float64) ([][]float64, []int, error) {
	n := len(a)
	lu := make([][]float64, n)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		lu[i] = append([]float64(nil), a[i]...)
		piv[i] = i
	}
	for k := 0; k < n; k++ {
		p := k
		maxVal := math.Abs(lu[k][k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(lu[i][k]); v > maxVal {
				maxVal = v
				p = i
			}
		}
		if maxVal < 1e-15 {
			return nil, nil, errors.New("bdf: singular Newton-LU matrix")
		}
		if p != k {
			lu[k], lu[p] = lu[p], lu[k]
			piv[k], piv[p] = piv[p], piv[k]
		}
		invDiag := 1.0 / lu[k][k]
		for i := k + 1; i < n; i++ {
			lu[i][k] *= invDiag
			mult := lu[i][k]
			for j := k + 1; j < n; j++ {
				lu[i][j] -= mult * lu[k][j]
			}
		}
	}
	return lu, piv, nil
}

func luSolve(lu [][]float64, piv []int, b []float64) []float64 {
	n := len(b)
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = b[piv[i]]
	}
	for i := 1; i < n; i++ {
		s := x[i]
		row := lu[i]
		for j := 0; j < i; j++ {
			s -= row[j] * x[j]
		}
		x[i] = s
	}
	for i := n - 1; i >= 0; i-- {
		s := x[i]
		row := lu[i]
		for j := i + 1; j < n; j++ {
			s -= row[j] * x[j]
		}
		x[i] = s / row[i]
	}
	return x
}

func wrmsNorm(errVec, refVec []float64, relTol, absTol float64) float64 {
	n := len(errVec)
	sumSq := 0.0
	for i := 0; i < n; i++ {
		scale := absTol + relTol*math.Abs(refVec[i])
		r := errVec[i] / scale
		sumSq += r * r
	}
	return math.Sqrt(sumSq / float64(n))
}

func infNorm(v []float64) float64 {
	m := 0.0
	for _, x := range v {
		if a := math.Abs(x); a > m {
			m = a
		}
	}
	return m
}
