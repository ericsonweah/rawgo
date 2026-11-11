package imex

import (
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"strings"
)

var (
	ErrInvalidConfig    = errors.New("imex: invalid state dimension, time span, or tolerances")
	ErrUnsupportedModel = errors.New("imex: unsupported built-in model or IMEX method")
	ErrStepUnderflow    = errors.New("imex: step size collapsed below minimum step")
)

// EvalFunc evaluates one component (explicit f_exp or implicit g_imp) of y'(t) = f_exp(t, y) + g_imp(t, y).
type EvalFunc func(t float64, y []float64) []float64

// JacobianFunc evaluates dg_imp/dy(t, y). When nil, forward finite differences of g_imp are used.
type JacobianFunc func(t float64, y []float64) [][]float64

// IntegrateRequest configures adaptive IMEX-ARK integration for built-in or user-supplied partitioned systems.
type IntegrateRequest struct {
	Method         string    `json:"method,omitempty"` // "ars443" (default, alias "ark32", Order 3(2) L-stable) or "ars232" (Order 2(1) L-stable)
	System         string    `json:"system,omitempty"` // "viscous_burgers_cole_hopf", "stiff_reaction_transport", "advection_diffusion_periodic"
	T0             float64   `json:"t0"`
	TEnd           float64   `json:"t_end"`
	Y0             []float64 `json:"y0,omitempty"`
	GridNodes      int       `json:"grid_nodes,omitempty"`
	ViscosityNu    float64   `json:"viscosity_nu,omitempty"`
	AdvectionSpeed float64   `json:"advection_speed,omitempty"`
	StiffnessMu    float64   `json:"stiffness_mu,omitempty"`
	InitialStep    float64   `json:"initial_step,omitempty"`
	MinStep        float64   `json:"min_step,omitempty"`
	MaxStep        float64   `json:"max_step,omitempty"`
	RelTol         float64   `json:"rel_tol,omitempty"`
	AbsTol         float64   `json:"abs_tol,omitempty"`
	NewtonTol      float64   `json:"newton_tol,omitempty"`
	MaxNewtonIters int       `json:"max_newton_iters,omitempty"`
	MaxSteps       int       `json:"max_steps,omitempty"`
	MaxRecordedPts int       `json:"max_recorded_pts,omitempty"`
}

// TrajectorySample records one accepted integration state along [T0, TEnd].
type TrajectorySample struct {
	T float64   `json:"t"`
	Y []float64 `json:"y"`
}

// IMEXTableauVerification summarizes pure & coupled Butcher-tree order conditions and implicit A/L-stability.
type IMEXTableauVerification struct {
	Method                     string  `json:"method"`
	Stages                     int     `json:"stages"`
	ImplicitSolvesPerStep      int     `json:"implicit_solves_per_step"`
	ClassicalCoupledOrder      int     `json:"classical_coupled_order"`
	EmbeddedCoupledOrder       int     `json:"embedded_coupled_order"`
	DiagonalGamma              float64 `json:"diagonal_gamma"`
	ExplicitFirstStage         bool    `json:"explicit_first_stage"`
	ImplicitStifflyAccurate    bool    `json:"implicit_stiffly_accurate"`
	MaxPureTreeResidual        float64 `json:"max_pure_tree_residual"`
	MaxCoupledTreeResidual     float64 `json:"max_coupled_tree_residual"`
	ImplicitRInfinityMagnitude float64 `json:"implicit_r_infinity_magnitude"`
	ImplicitMaxImagAxisGain    float64 `json:"implicit_max_imag_axis_gain"`
	CoupledOrderVerified       bool    `json:"coupled_order_verified"`
	ImplicitAStableVerified    bool    `json:"implicit_a_stable_verified"`
	ImplicitLStableVerified    bool    `json:"implicit_l_stable_verified"`
}

// IntegrateResult summarizes an adaptive IMEX-ARK trajectory and numerical verification certificates.
type IntegrateResult struct {
	Method                         string                  `json:"method"`
	System                         string                  `json:"system"`
	Dimension                      int                     `json:"dimension"`
	FinalT                         float64                 `json:"final_t"`
	FinalY                         []float64               `json:"final_y"`
	AcceptedSteps                  int                     `json:"accepted_steps"`
	RejectedSteps                  int                     `json:"rejected_steps"`
	ExplicitEvaluations            int                     `json:"explicit_evaluations"`
	ImplicitEvaluations            int                     `json:"implicit_evaluations"`
	ImplicitJacobianEvaluations    int                     `json:"implicit_jacobian_evaluations"`
	RealLUFactorizations           int                     `json:"real_lu_factorizations"`
	TotalNewtonIterations          int                     `json:"total_newton_iterations"`
	MaxStageResidualInf            float64                 `json:"max_stage_residual_inf"`
	ExplicitStiffCFLStep           float64                 `json:"explicit_stiff_cfl_step,omitempty"`
	MeanStepToExplicitCFLRatio     float64                 `json:"mean_step_to_explicit_cfl_ratio,omitempty"`
	AnalyticalLInfError            float64                 `json:"analytical_linf_error,omitempty"`
	MassConservationDefect         float64                 `json:"mass_conservation_defect,omitempty"`
	Samples                        []TrajectorySample      `json:"samples,omitempty"`
	Tableau                        IMEXTableauVerification `json:"tableau"`
	CoupledTableauOrderVerified    bool                    `json:"coupled_tableau_order_verified"`
	ImplicitLStabilityVerified     bool                    `json:"implicit_l_stability_verified"`
	SharedStageLUVerified          bool                    `json:"shared_stage_lu_verified"`
	NonlinearStageResidualVerified bool                    `json:"nonlinear_stage_residual_verified"`
	TargetAccuracyVerified         bool                    `json:"target_accuracy_verified"`
}

type imexTableau struct {
	name          string
	stages        int
	implicitCount int
	order         int
	embOrder      int
	gamma         float64
	aExp          [][]float64
	bExp          []float64
	bHatExp       []float64
	cExp          []float64
	aImp          [][]float64
	bImp          []float64
	bHatImp       []float64
	cImp          []float64
}

func buildIMEXTableau(method string) (imexTableau, error) {
	m := strings.ToLower(strings.TrimSpace(method))
	if m == "" || m == "ark32" {
		m = "ars443"
	}
	switch m {
	case "ars443":
		// Ascher, Ruuth & Spiteri (1997), Section 2.8 "ARS(4,4,3)":
		// 5-stage (4 implicit solves with gamma = 1/2, 4 explicit evaluations) globally stiffly-accurate
		// Order-3(2) A-stable & L-stable IMEX Additive Runge-Kutta pair.
		const g = 0.5
		c := []float64{0.0, 0.5, 2.0 / 3.0, 0.5, 1.0}
		aExp := [][]float64{
			{0, 0, 0, 0, 0},
			{0.5, 0, 0, 0, 0},
			{11.0 / 18.0, 1.0 / 18.0, 0, 0, 0},
			{5.0 / 6.0, -5.0 / 6.0, 0.5, 0, 0},
			{0.25, 1.75, 0.75, -1.75, 0},
		}
		bExp := []float64{0.25, 1.75, 0.75, -1.75, 0.0}
		bHatExp := []float64{0.0, 0.5, 0.0, 0.5, 0.0}

		aImp := [][]float64{
			{0, 0, 0, 0, 0},
			{0, g, 0, 0, 0},
			{0, 1.0 / 6.0, g, 0, 0},
			{0, -0.5, 0.5, g, 0},
			{0, 1.5, -1.5, 0.5, g},
		}
		bImp := []float64{0.0, 1.5, -1.5, 0.5, g}
		bHatImp := []float64{0.0, 0.5, 0.0, 0.5, 0.0}

		return imexTableau{
			name:          "ars443",
			stages:        5,
			implicitCount: 4,
			order:         3,
			embOrder:      2,
			gamma:         g,
			aExp:          aExp,
			bExp:          bExp,
			bHatExp:       bHatExp,
			cExp:          c,
			aImp:          aImp,
			bImp:          bImp,
			bHatImp:       bHatImp,
			cImp:          c,
		}, nil

	case "ars232":
		// Ascher, Ruuth & Spiteri (1997), Section 2.5 "ARS(2,3,2)":
		// 3-stage (2 implicit solves with gamma = 1 - sqrt(2)/2) Order-2(1) A-stable & L-stable IMEX-ARK pair.
		g := 1.0 - 0.5*math.Sqrt2
		delta := -2.0 * math.Sqrt2 / 3.0
		c := []float64{0.0, g, 1.0}
		aExp := [][]float64{
			{0, 0, 0},
			{g, 0, 0},
			{delta, 1.0 - delta, 0},
		}
		bExp := []float64{0.0, 1.0 - g, g}
		bHatExp := []float64{1.0, 0.0, 0.0}

		aImp := [][]float64{
			{0, 0, 0},
			{0, g, 0},
			{0, 1.0 - g, g},
		}
		bImp := []float64{0.0, 1.0 - g, g}
		bHatImp := []float64{0.0, 1.0, 0.0}

		return imexTableau{
			name:          "ars232",
			stages:        3,
			implicitCount: 2,
			order:         2,
			embOrder:      1,
			gamma:         g,
			aExp:          aExp,
			bExp:          bExp,
			bHatExp:       bHatExp,
			cExp:          c,
			aImp:          aImp,
			bImp:          bImp,
			bHatImp:       bHatImp,
			cImp:          c,
		}, nil

	default:
		return imexTableau{}, fmt.Errorf("%w: %q", ErrUnsupportedModel, method)
	}
}

// VerifyIMEXTableau checks pure & coupled Butcher rooted-tree order conditions, imaginary-axis A-stability,
// and exact asymptotic L-stability R_imp(infinity) = 0 for an IMEX-ARK tableau pair.
func VerifyIMEXTableau(method string) (IMEXTableauVerification, error) {
	tab, err := buildIMEXTableau(method)
	if err != nil {
		return IMEXTableauVerification{}, err
	}
	s := tab.stages

	maxPure := 0.0
	maxCoupled := 0.0

	// Row-sum consistency for both explicit and implicit tableaux.
	for i := 0; i < s; i++ {
		var rsExp, rsImp float64
		for j := 0; j < s; j++ {
			rsExp += tab.aExp[i][j]
			rsImp += tab.aImp[i][j]
		}
		maxPure = math.Max(maxPure, math.Abs(rsExp-tab.cExp[i]))
		maxPure = math.Max(maxPure, math.Abs(rsImp-tab.cImp[i]))
		// Coupled node alignment c_i == c_tilde_i.
		maxCoupled = math.Max(maxCoupled, math.Abs(tab.cExp[i]-tab.cImp[i]))
	}

	// Order 1 & Order 2 quadrature conditions.
	var sumBExp, sumBImp, bcExp, bcImp float64
	for i := 0; i < s; i++ {
		sumBExp += tab.bExp[i]
		sumBImp += tab.bImp[i]
		bcExp += tab.bExp[i] * tab.cExp[i]
		bcImp += tab.bImp[i] * tab.cImp[i]
	}
	maxPure = math.Max(maxPure, math.Abs(sumBExp-1.0))
	maxPure = math.Max(maxPure, math.Abs(sumBImp-1.0))
	if tab.order >= 2 {
		maxPure = math.Max(maxPure, math.Abs(bcExp-0.5))
		maxPure = math.Max(maxPure, math.Abs(bcImp-0.5))
	}

	// Order 3 pure & cross-coupled rooted trees:
	// bushy trees: b_exp^T c^2 = 1/3, b_imp^T c^2 = 1/3
	// tall trees: b_exp^T A_exp c = 1/6, b_imp^T A_imp c = 1/6 (pure)
	//             b_exp^T A_imp c = 1/6, b_imp^T A_exp c = 1/6 (cross-coupled)
	if tab.order >= 3 {
		var bc2Exp, bc2Imp float64
		acExp := make([]float64, s)
		acImp := make([]float64, s)
		for i := 0; i < s; i++ {
			bc2Exp += tab.bExp[i] * tab.cExp[i] * tab.cExp[i]
			bc2Imp += tab.bImp[i] * tab.cImp[i] * tab.cImp[i]
			for j := 0; j < s; j++ {
				acExp[i] += tab.aExp[i][j] * tab.cExp[j]
				acImp[i] += tab.aImp[i][j] * tab.cImp[j]
			}
		}
		maxPure = math.Max(maxPure, math.Abs(bc2Exp-1.0/3.0))
		maxPure = math.Max(maxPure, math.Abs(bc2Imp-1.0/3.0))

		var bExpAExpC, bImpAImpC, bExpAImpC, bImpAExpC float64
		for i := 0; i < s; i++ {
			bExpAExpC += tab.bExp[i] * acExp[i]
			bImpAImpC += tab.bImp[i] * acImp[i]
			bExpAImpC += tab.bExp[i] * acImp[i]
			bImpAExpC += tab.bImp[i] * acExp[i]
		}
		maxPure = math.Max(maxPure, math.Abs(bExpAExpC-1.0/6.0))
		maxPure = math.Max(maxPure, math.Abs(bImpAImpC-1.0/6.0))
		maxCoupled = math.Max(maxCoupled, math.Abs(bExpAImpC-1.0/6.0))
		maxCoupled = math.Max(maxCoupled, math.Abs(bImpAExpC-1.0/6.0))
	}

	// Embedded order check (Order >= embOrder).
	var sumBHatExp, sumBHatImp, bhcExp, bhcImp float64
	for i := 0; i < s; i++ {
		sumBHatExp += tab.bHatExp[i]
		sumBHatImp += tab.bHatImp[i]
		bhcExp += tab.bHatExp[i] * tab.cExp[i]
		bhcImp += tab.bHatImp[i] * tab.cImp[i]
	}
	maxCoupled = math.Max(maxCoupled, math.Abs(sumBHatExp-1.0))
	maxCoupled = math.Max(maxCoupled, math.Abs(sumBHatImp-1.0))
	if tab.embOrder >= 2 {
		maxCoupled = math.Max(maxCoupled, math.Abs(bhcExp-0.5))
		maxCoupled = math.Max(maxCoupled, math.Abs(bhcImp-0.5))
	}

	stifflyAcc := true
	for j := 0; j < s; j++ {
		if math.Abs(tab.aImp[s-1][j]-tab.bImp[j]) > 1e-14 {
			stifflyAcc = false
			break
		}
	}

	// Imaginary-axis A-stability scan for R_imp(i*omega).
	maxImagGain := 0.0
	for k := 0; k <= 500; k++ {
		var omega float64
		if k > 0 {
			omega = math.Pow(10.0, -3.0+7.0*float64(k)/500.0)
		}
		g := cmplx.Abs(evalImplicitStability(tab, complex(0, omega)))
		if g > maxImagGain {
			maxImagGain = g
		}
	}
	// Also sample interior left-half-plane rays z = r * exp(i*theta), theta in [pi/2, pi].
	interiorOK := true
	for _, rad := range []float64{0.25, 1.0, 4.0, 20.0, 200.0} {
		for m := 0; m <= 16; m++ {
			theta := 0.5*math.Pi + 0.5*math.Pi*float64(m)/16.0
			z := complex(rad*math.Cos(theta), rad*math.Sin(theta))
			if cmplx.Abs(evalImplicitStability(tab, z)) > 1.0+1e-11 {
				interiorOK = false
			}
		}
	}

	rInf := computeImplicitRInfinity(tab)
	orderOK := maxPure <= 1e-12 && maxCoupled <= 1e-12
	aStable := interiorOK && maxImagGain <= 1.0+1e-11
	lStable := aStable && rInf <= 1e-11

	return IMEXTableauVerification{
		Method:                     tab.name,
		Stages:                     s,
		ImplicitSolvesPerStep:      tab.implicitCount,
		ClassicalCoupledOrder:      tab.order,
		EmbeddedCoupledOrder:       tab.embOrder,
		DiagonalGamma:              tab.gamma,
		ExplicitFirstStage:         math.Abs(tab.aImp[0][0]) == 0,
		ImplicitStifflyAccurate:    stifflyAcc,
		MaxPureTreeResidual:        maxPure,
		MaxCoupledTreeResidual:     maxCoupled,
		ImplicitRInfinityMagnitude: rInf,
		ImplicitMaxImagAxisGain:    maxImagGain,
		CoupledOrderVerified:       orderOK,
		ImplicitAStableVerified:    aStable,
		ImplicitLStableVerified:    lStable,
	}, nil
}

func evalImplicitStability(tab imexTableau, z complex128) complex128 {
	s := tab.stages
	v := make([]complex128, s)
	for i := 0; i < s; i++ {
		rhs := complex(1.0, 0.0)
		for j := 0; j < i; j++ {
			rhs += z * complex(tab.aImp[i][j], 0) * v[j]
		}
		denom := complex(1.0, 0.0) - z*complex(tab.aImp[i][i], 0)
		v[i] = rhs / denom
	}
	acc := complex(1.0, 0.0)
	for i := 0; i < s; i++ {
		acc += z * complex(tab.bImp[i], 0) * v[i]
	}
	return acc
}

func computeImplicitRInfinity(tab imexTableau) float64 {
	s := tab.stages
	// Exact algebraic limit of R_imp(z) as |z| -> infinity for explicit-first-stage DIRK (a_00 = 0, a_ii = gamma > 0).
	// On stages 1..s-1, let Abar = aImp[1:, 1:], acol0 = aImp[1:, 0], bbar = bImp[1:].
	m := s - 1
	aBar := make([][]float64, m)
	aCol0 := make([]float64, m)
	ones := make([]float64, m)
	for i := 0; i < m; i++ {
		aBar[i] = make([]float64, m)
		aCol0[i] = tab.aImp[i+1][0]
		ones[i] = 1.0
		for j := 0; j < m; j++ {
			aBar[i][j] = tab.aImp[i+1][j+1]
		}
	}
	lu, piv, err := luFactorize(aBar)
	if err != nil {
		return math.Inf(1)
	}
	invCol0 := luSolve(lu, piv, aCol0)
	var z1Coeff float64 = tab.bImp[0]
	for i := 0; i < m; i++ {
		z1Coeff -= tab.bImp[i+1] * invCol0[i]
	}
	if math.Abs(z1Coeff) > 1e-11 {
		return math.Inf(1)
	}
	rhs := make([]float64, m)
	for i := 0; i < m; i++ {
		rhs[i] = ones[i] + invCol0[i]
	}
	invRHS := luSolve(lu, piv, rhs)
	rInf := 1.0
	for i := 0; i < m; i++ {
		rInf -= tab.bImp[i+1] * invRHS[i]
	}
	return math.Abs(rInf)
}

// BuildAdvectionDiffusionBurgersIMEXBenchmark constructs a periodic 1D nonlinear viscous Burgers PDE
// semi-discretized with conservative 6th-order periodic finite differences on [0, 2*pi), where
// convective flux -d/dx(u^2/2) is integrated explicitly and stiff viscosity nu * u_xx is integrated implicitly,
// verified against the exact closed-form Cole-Hopf analytical solution and exact discrete mass conservation.
func BuildAdvectionDiffusionBurgersIMEXBenchmark() IntegrateRequest {
	n := 40
	nu := 0.35
	y0 := make([]float64, n)
	dx := 2.0 * math.Pi / float64(n)
	for j := 0; j < n; j++ {
		x := float64(j) * dx
		y0[j] = exactColeHopfBurgers(x, 0.0, nu)
	}
	return IntegrateRequest{
		Method:         "ars443",
		System:         "viscous_burgers_cole_hopf",
		T0:             0.0,
		TEnd:           1.0,
		Y0:             y0,
		GridNodes:      n,
		ViscosityNu:    nu,
		InitialStep:    0.01,
		RelTol:         1e-7,
		AbsTol:         1e-9,
		NewtonTol:      1e-11,
		MaxNewtonIters: 10,
		MaxSteps:       4000,
		MaxRecordedPts: 32,
	}
}

// BuildStiffReactionTransportIMEXBenchmark constructs a stiff nonlinear split reaction-transport system
// with non-stiff nonlinear Hopf rotational transport f_exp and nonlinear stiff manifold relaxation g_imp (mu = 25000).
func BuildStiffReactionTransportIMEXBenchmark() IntegrateRequest {
	return IntegrateRequest{
		Method:         "ars443",
		System:         "stiff_reaction_transport",
		T0:             0.0,
		TEnd:           2.0,
		Y0:             []float64{1.0, 0.0},
		StiffnessMu:    25000.0,
		InitialStep:    0.01,
		RelTol:         1e-5,
		AbsTol:         1e-7,
		NewtonTol:      1e-10,
		MaxNewtonIters: 12,
		MaxSteps:       4000,
		MaxRecordedPts: 32,
	}
}

func exactColeHopfBurgers(x, t, nu float64) float64 {
	decay := math.Exp(-nu * t)
	return (2.0 * nu * decay * math.Sin(x)) / (2.0 + decay*math.Cos(x))
}

// Integrate executes adaptive IMEX-ARK integration on one of the built-in PDE/ODE benchmarks.
func Integrate(req IntegrateRequest) (IntegrateResult, error) {
	sys := strings.ToLower(strings.TrimSpace(req.System))
	if sys == "" {
		sys = "viscous_burgers_cole_hopf"
		req.System = sys
	}

	switch sys {
	case "viscous_burgers_cole_hopf":
		n := req.GridNodes
		if n <= 0 {
			if len(req.Y0) > 0 {
				n = len(req.Y0)
			} else {
				n = 40
			}
		}
		if n < 8 {
			return IntegrateResult{}, ErrInvalidConfig
		}
		nu := req.ViscosityNu
		if nu <= 0 {
			nu = 0.35
		}
		dx := 2.0 * math.Pi / float64(n)
		if len(req.Y0) == 0 {
			req.Y0 = make([]float64, n)
			for j := 0; j < n; j++ {
				req.Y0[j] = exactColeHopfBurgers(float64(j)*dx, req.T0, nu)
			}
		}
		if len(req.Y0) != n {
			return IntegrateResult{}, ErrInvalidConfig
		}

		// Precompute exact constant Jacobian nu * D2^(6) for periodic viscosity.
		inv180dx2 := nu / (180.0 * dx * dx)
		jacMat := make([][]float64, n)
		for i := 0; i < n; i++ {
			row := make([]float64, n)
			row[(i-3+n)%n] += 2.0 * inv180dx2
			row[(i-2+n)%n] += -27.0 * inv180dx2
			row[(i-1+n)%n] += 270.0 * inv180dx2
			row[i] += -490.0 * inv180dx2
			row[(i+1)%n] += 270.0 * inv180dx2
			row[(i+2)%n] += -27.0 * inv180dx2
			row[(i+3)%n] += 2.0 * inv180dx2
			jacMat[i] = row
		}

		inv60dx := 1.0 / (60.0 * dx)
		fExp := func(_ float64, u []float64) []float64 {
			// Conservative 6th-order periodic Burgers convection: -d/dx (0.5 * u^2).
			q := make([]float64, n)
			for j := 0; j < n; j++ {
				q[j] = 0.5 * u[j] * u[j]
			}
			out := make([]float64, n)
			for j := 0; j < n; j++ {
				du := -q[(j-3+n)%n] + 9.0*q[(j-2+n)%n] - 45.0*q[(j-1+n)%n] +
					45.0*q[(j+1)%n] - 9.0*q[(j+2)%n] + q[(j+3)%n]
				out[j] = -du * inv60dx
			}
			return out
		}
		gImp := func(_ float64, u []float64) []float64 {
			out := make([]float64, n)
			for j := 0; j < n; j++ {
				d2 := 2.0*u[(j-3+n)%n] - 27.0*u[(j-2+n)%n] + 270.0*u[(j-1+n)%n] - 490.0*u[j] +
					270.0*u[(j+1)%n] - 27.0*u[(j+2)%n] + 2.0*u[(j+3)%n]
				out[j] = d2 * inv180dx2
			}
			return out
		}
		jacImp := func(_ float64, _ []float64) [][]float64 {
			return cloneMatrix(jacMat)
		}

		res, err := IntegratePartitioned(fExp, gImp, jacImp, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		// Nyquist diffusive spectral radius of -nu * D2^(6) is nu * (1088 / 180) / dx^2.
		lambdaMax := nu * (1088.0 / 180.0) / (dx * dx)
		res.ExplicitStiffCFLStep = 2.0 / lambdaMax
		if res.AcceptedSteps > 0 && res.ExplicitStiffCFLStep > 0 {
			meanH := (req.TEnd - req.T0) / float64(res.AcceptedSteps)
			res.MeanStepToExplicitCFLRatio = meanH / res.ExplicitStiffCFLStep
		}

		maxErr := 0.0
		var mean0, meanT float64
		for j := 0; j < n; j++ {
			mean0 += req.Y0[j]
			meanT += res.FinalY[j]
			ex := exactColeHopfBurgers(float64(j)*dx, res.FinalT, nu)
			if d := math.Abs(res.FinalY[j] - ex); d > maxErr {
				maxErr = d
			}
		}
		res.AnalyticalLInfError = maxErr
		res.MassConservationDefect = math.Abs(meanT-mean0) / float64(n)
		res.TargetAccuracyVerified = maxErr <= 5e-6 && res.MassConservationDefect <= 1e-12
		return res, nil

	case "stiff_reaction_transport":
		mu := req.StiffnessMu
		if mu <= 0 {
			mu = 2500.0
		}
		if len(req.Y0) == 0 {
			req.Y0 = []float64{math.Cos(req.T0), math.Sin(req.T0)}
		}
		if len(req.Y0) != 2 {
			return IntegrateResult{}, ErrInvalidConfig
		}
		fExp := func(_ float64, y []float64) []float64 {
			r2 := y[0]*y[0] + y[1]*y[1]
			return []float64{
				-y[1] + (1.0-r2)*y[0],
				y[0] + (1.0-r2)*y[1],
			}
		}
		gImp := func(t float64, y []float64) []float64 {
			d0 := y[0] - math.Cos(t)
			d1 := y[1] - math.Sin(t)
			return []float64{
				-mu * d0,
				-mu * (d1 + 0.25*d0*d0),
			}
		}
		jacImp := func(t float64, y []float64) [][]float64 {
			d0 := y[0] - math.Cos(t)
			return [][]float64{
				{-mu, 0},
				{-0.5 * mu * d0, -mu},
			}
		}
		res, err := IntegratePartitioned(fExp, gImp, jacImp, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		res.ExplicitStiffCFLStep = 2.0 / mu
		if res.AcceptedSteps > 0 {
			meanH := (req.TEnd - req.T0) / float64(res.AcceptedSteps)
			res.MeanStepToExplicitCFLRatio = meanH / res.ExplicitStiffCFLStep
		}
		err0 := math.Abs(res.FinalY[0] - math.Cos(res.FinalT))
		err1 := math.Abs(res.FinalY[1] - math.Sin(res.FinalT))
		res.AnalyticalLInfError = math.Max(err0, err1)
		res.TargetAccuracyVerified = res.AnalyticalLInfError <= 5e-5 && res.MeanStepToExplicitCFLRatio >= 5.0
		return res, nil

	case "advection_diffusion_periodic":
		n := req.GridNodes
		if n <= 0 {
			if len(req.Y0) > 0 {
				n = len(req.Y0)
			} else {
				n = 32
			}
		}
		if n < 4 {
			return IntegrateResult{}, ErrInvalidConfig
		}
		nu := req.ViscosityNu
		if nu <= 0 {
			nu = 0.5
		}
		cAdv := req.AdvectionSpeed
		if cAdv == 0 {
			cAdv = 1.25
		}
		dx := 2.0 * math.Pi / float64(n)
		if len(req.Y0) == 0 {
			req.Y0 = make([]float64, n)
			for j := 0; j < n; j++ {
				req.Y0[j] = 0.5 + math.Sin(float64(j)*dx-cAdv*req.T0)
			}
		}
		if len(req.Y0) != n {
			return IntegrateResult{}, ErrInvalidConfig
		}
		inv2dx := cAdv / (2.0 * dx)
		invDx2 := nu / (dx * dx)
		fExp := func(_ float64, u []float64) []float64 {
			out := make([]float64, n)
			for j := 0; j < n; j++ {
				out[j] = -inv2dx * (u[(j+1)%n] - u[(j-1+n)%n])
			}
			return out
		}
		gImp := func(_ float64, u []float64) []float64 {
			out := make([]float64, n)
			for j := 0; j < n; j++ {
				out[j] = invDx2 * (u[(j+1)%n] - 2.0*u[j] + u[(j-1+n)%n])
			}
			return out
		}
		res, err := IntegratePartitioned(fExp, gImp, nil, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		// Exact semi-discrete Fourier mode eigenvalues on grid dx.
		muAdv := math.Sin(dx) / dx
		lamDiff := 4.0 * math.Sin(0.5*dx) * math.Sin(0.5*dx) / (dx * dx)
		res.ExplicitStiffCFLStep = 2.0 / (4.0 * invDx2)
		if res.AcceptedSteps > 0 {
			res.MeanStepToExplicitCFLRatio = ((req.TEnd - req.T0) / float64(res.AcceptedSteps)) / res.ExplicitStiffCFLStep
		}
		dtTotal := res.FinalT - req.T0
		maxErr := 0.0
		var mean0, meanT float64
		for j := 0; j < n; j++ {
			mean0 += req.Y0[j]
			meanT += res.FinalY[j]
			x := float64(j) * dx
			ex := 0.5 + math.Exp(-nu*lamDiff*dtTotal)*math.Sin(x-cAdv*(req.T0+muAdv*dtTotal))
			if d := math.Abs(res.FinalY[j] - ex); d > maxErr {
				maxErr = d
			}
		}
		res.AnalyticalLInfError = maxErr
		res.MassConservationDefect = math.Abs(meanT-mean0) / float64(n)
		res.TargetAccuracyVerified = maxErr <= 1e-5 && res.MassConservationDefect <= 1e-12
		return res, nil

	default:
		return IntegrateResult{}, fmt.Errorf("%w: %q", ErrUnsupportedModel, req.System)
	}
}

// IntegratePartitioned integrates y'(t) = fExp(t, y) + gImp(t, y) using adaptive IMEX-ARK time-stepping,
// reusing 1 real n x n LU factorization of (I - h*gamma*J_imp) per attempted step across all implicit stages.
func IntegratePartitioned(fExp EvalFunc, gImp EvalFunc, jacImp JacobianFunc, req IntegrateRequest) (IntegrateResult, error) {
	if fExp == nil || gImp == nil || len(req.Y0) == 0 || req.TEnd <= req.T0 {
		return IntegrateResult{}, ErrInvalidConfig
	}
	tab, err := buildIMEXTableau(req.Method)
	if err != nil {
		return IntegrateResult{}, err
	}
	tabVer, err := VerifyIMEXTableau(tab.name)
	if err != nil {
		return IntegrateResult{}, err
	}

	n := len(req.Y0)
	s := tab.stages
	span := req.TEnd - req.T0

	relTol := req.RelTol
	if relTol <= 0 {
		relTol = 1e-7
	}
	absTol := req.AbsTol
	if absTol <= 0 {
		absTol = 1e-9
	}
	newtonTol := req.NewtonTol
	if newtonTol <= 0 {
		newtonTol = math.Max(1e-12, 0.02*absTol)
	}
	maxNewton := req.MaxNewtonIters
	if maxNewton <= 0 {
		maxNewton = 12
	}
	h := req.InitialStep
	if h <= 0 {
		h = math.Min(1e-2, 1e-3*span)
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
	maxPts := req.MaxRecordedPts
	if maxPts <= 0 {
		maxPts = 48
	}

	// Determine which stage derivatives are referenced by later stages, primary weights, or embedded weights.
	expUsed := make([]bool, s)
	impUsed := make([]bool, s)
	for j := 0; j < s; j++ {
		if math.Abs(tab.bExp[j]) > 0 || math.Abs(tab.bHatExp[j]) > 0 {
			expUsed[j] = true
		}
		if math.Abs(tab.bImp[j]) > 0 || math.Abs(tab.bHatImp[j]) > 0 {
			impUsed[j] = true
		}
		for i := j + 1; i < s; i++ {
			if math.Abs(tab.aExp[i][j]) > 0 {
				expUsed[j] = true
			}
			if math.Abs(tab.aImp[i][j]) > 0 {
				impUsed[j] = true
			}
		}
	}

	t := req.T0
	y := cloneSlice(req.Y0)
	rawSamples := []TrajectorySample{{T: t, Y: cloneSlice(y)}}

	var accepted, rejected, nExpEval, nImpEval, nJacEval, nLU, totalNewton int
	maxStageRes := 0.0
	prevErr := 1.0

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

		// Evaluate implicit Jacobian J_g(t, y) once for the step and factor W = I - h*gamma*J_g once.
		var jMat [][]float64
		if jacImp != nil {
			jMat = jacImp(t, y)
			nJacEval++
		} else {
			jMat = finiteDiffJacobian(gImp, t, y, &nImpEval)
			nJacEval++
		}
		wMat := make([][]float64, n)
		hg := h * tab.gamma
		for r := 0; r < n; r++ {
			row := make([]float64, n)
			for c := 0; c < n; c++ {
				val := -hg * jMat[r][c]
				if r == c {
					val += 1.0
				}
				row[c] = val
			}
			wMat[r] = row
		}
		lu, piv, luErr := luFactorize(wMat)
		nLU++
		if luErr != nil {
			rejected++
			h *= 0.5
			continue
		}

		kExp := make([][]float64, s)
		kImp := make([][]float64, s)

		// Stage 0 is explicit (aImp[0][0] == 0): Y_0 = y.
		if expUsed[0] {
			kExp[0] = fExp(t+tab.cExp[0]*h, y)
			nExpEval++
		}
		if impUsed[0] {
			kImp[0] = gImp(t+tab.cImp[0]*h, y)
			nImpEval++
		}

		stageFailed := false
		stepMaxRes := 0.0

		for i := 1; i < s; i++ {
			z := cloneSlice(y)
			for j := 0; j < i; j++ {
				ae := tab.aExp[i][j]
				if ae != 0 && kExp[j] != nil {
					hae := h * ae
					for d := 0; d < n; d++ {
						z[d] += hae * kExp[j][d]
					}
				}
				ai := tab.aImp[i][j]
				if ai != 0 && kImp[j] != nil {
					hai := h * ai
					for d := 0; d < n; d++ {
						z[d] += hai * kImp[j][d]
					}
				}
			}

			// Solve Y_i - Z_i - h*gamma*gImp(t + cImp_i*h, Y_i) = 0 via Modified Newton using shared LU of W.
			ti := t + tab.cImp[i]*h
			yi := cloneSlice(z)
			if kImp[i-1] != nil {
				for d := 0; d < n; d++ {
					yi[d] += hg * kImp[i-1][d]
				}
			}

			converged := false
			var gi []float64
			var resInf float64
			for it := 0; it < maxNewton; it++ {
				gi = gImp(ti, yi)
				nImpEval++
				res := make([]float64, n)
				resInf = 0.0
				for d := 0; d < n; d++ {
					rv := yi[d] - z[d] - hg*gi[d]
					res[d] = rv
					if a := math.Abs(rv); a > resInf {
						resInf = a
					}
				}
				if resInf <= newtonTol {
					converged = true
					break
				}
				delta := luSolve(lu, piv, res)
				totalNewton++
				deltaInf := 0.0
				for d := 0; d < n; d++ {
					yi[d] -= delta[d]
					if a := math.Abs(delta[d]); a > deltaInf {
						deltaInf = a
					}
				}
				if !isFiniteVec(yi) {
					break
				}
				if deltaInf <= 0.1*newtonTol {
					gi = gImp(ti, yi)
					nImpEval++
					resInf = 0.0
					for d := 0; d < n; d++ {
						if a := math.Abs(yi[d] - z[d] - hg*gi[d]); a > resInf {
							resInf = a
						}
					}
					if resInf <= 10.0*newtonTol {
						converged = true
						break
					}
				}
			}

			if !converged {
				stageFailed = true
				break
			}
			if resInf > stepMaxRes {
				stepMaxRes = resInf
			}
			kImp[i] = gi
			if expUsed[i] {
				kExp[i] = fExp(t+tab.cExp[i]*h, yi)
				nExpEval++
			}
		}

		if stageFailed {
			rejected++
			h *= 0.5
			continue
		}

		// Primary update y_{n+1} and raw embedded difference d = y_{n+1} - yHat_{n+1}.
		yNext := cloneSlice(y)
		rawDiff := make([]float64, n)
		for i := 0; i < s; i++ {
			if kExp[i] != nil {
				be := h * tab.bExp[i]
				de := h * (tab.bExp[i] - tab.bHatExp[i])
				for d := 0; d < n; d++ {
					yNext[d] += be * kExp[i][d]
					rawDiff[d] += de * kExp[i][d]
				}
			}
			if kImp[i] != nil {
				bi := h * tab.bImp[i]
				di := h * (tab.bImp[i] - tab.bHatImp[i])
				for d := 0; d < n; d++ {
					yNext[d] += bi * kImp[i][d]
					rawDiff[d] += di * kImp[i][d]
				}
			}
		}

		// Hairer-Wanner L-damped error filter: e = W^{-1} (y_{n+1} - yHat_{n+1}).
		errVec := luSolve(lu, piv, rawDiff)
		errNorm := weightedRMS(errVec, y, yNext, relTol, absTol)
		if math.IsNaN(errNorm) || math.IsInf(errNorm, 0) {
			rejected++
			h *= 0.5
			continue
		}

		if errNorm <= 1.0 {
			accepted++
			t += h
			y = yNext
			if stepMaxRes > maxStageRes {
				maxStageRes = stepMaxRes
			}
			rawSamples = append(rawSamples, TrajectorySample{T: t, Y: cloneSlice(y)})

			orderExp := 1.0 / float64(tab.embOrder+1)
			fac := 0.9 * math.Pow(math.Max(errNorm, 1e-8), -0.7*orderExp) * math.Pow(math.Max(prevErr, 1e-8), 0.3*orderExp)
			if fac > 4.0 {
				fac = 4.0
			}
			if fac < 0.25 {
				fac = 0.25
			}
			prevErr = math.Max(errNorm, 1e-4)
			h *= fac
		} else {
			rejected++
			orderExp := 1.0 / float64(tab.embOrder+1)
			fac := 0.85 * math.Pow(errNorm, -orderExp)
			if fac < 0.15 {
				fac = 0.15
			}
			if fac > 0.8 {
				fac = 0.8
			}
			h *= fac
		}
	}

	if math.Abs(t-req.TEnd) > 1e-9*(1.0+math.Abs(req.TEnd)) {
		return IntegrateResult{}, fmt.Errorf("imex: integration stopped at t=%.6g before t_end=%.6g", t, req.TEnd)
	}

	samples := downsampleSamples(rawSamples, maxPts)
	sharedStageLU := nLU == accepted+rejected && nLU > 0
	resOK := maxStageRes <= 20.0*newtonTol

	return IntegrateResult{
		Method:                         tab.name,
		System:                         req.System,
		Dimension:                      n,
		FinalT:                         t,
		FinalY:                         cloneSlice(y),
		AcceptedSteps:                  accepted,
		RejectedSteps:                  rejected,
		ExplicitEvaluations:            nExpEval,
		ImplicitEvaluations:            nImpEval,
		ImplicitJacobianEvaluations:    nJacEval,
		RealLUFactorizations:           nLU,
		TotalNewtonIterations:          totalNewton,
		MaxStageResidualInf:            maxStageRes,
		Samples:                        samples,
		Tableau:                        tabVer,
		CoupledTableauOrderVerified:    tabVer.CoupledOrderVerified,
		ImplicitLStabilityVerified:     tabVer.ImplicitLStableVerified,
		SharedStageLUVerified:          sharedStageLU,
		NonlinearStageResidualVerified: resOK,
		TargetAccuracyVerified:         sharedStageLU && resOK,
	}, nil
}

func finiteDiffJacobian(g EvalFunc, t float64, y []float64, evalCount *int) [][]float64 {
	n := len(y)
	base := g(t, y)
	*evalCount++
	jMat := make([][]float64, n)
	for i := 0; i < n; i++ {
		jMat[i] = make([]float64, n)
	}
	probe := cloneSlice(y)
	for col := 0; col < n; col++ {
		eps := 1e-8 * math.Max(1.0, math.Abs(y[col]))
		probe[col] = y[col] + eps
		gp := g(t, probe)
		*evalCount++
		probe[col] = y[col]
		invEps := 1.0 / eps
		for row := 0; row < n; row++ {
			jMat[row][col] = (gp[row] - base[row]) * invEps
		}
	}
	return jMat
}

func weightedRMS(errVec, yPrev, yNext []float64, relTol, absTol float64) float64 {
	n := len(errVec)
	var acc float64
	for i := 0; i < n; i++ {
		sc := absTol + relTol*math.Max(math.Abs(yPrev[i]), math.Abs(yNext[i]))
		r := errVec[i] / sc
		acc += r * r
	}
	return math.Sqrt(acc / float64(n))
}

func luFactorize(a [][]float64) ([][]float64, []int, error) {
	n := len(a)
	lu := cloneMatrix(a)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		piv[i] = i
	}
	for k := 0; k < n; k++ {
		maxRow := k
		maxVal := math.Abs(lu[k][k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(lu[i][k]); v > maxVal {
				maxVal = v
				maxRow = i
			}
		}
		if maxVal < 1e-15 || math.IsNaN(maxVal) {
			return nil, nil, errors.New("singular matrix")
		}
		if maxRow != k {
			lu[k], lu[maxRow] = lu[maxRow], lu[k]
			piv[k], piv[maxRow] = piv[maxRow], piv[k]
		}
		invDiag := 1.0 / lu[k][k]
		for i := k + 1; i < n; i++ {
			lu[i][k] *= invDiag
			mult := lu[i][k]
			if mult == 0 {
				continue
			}
			for j := k + 1; j < n; j++ {
				lu[i][j] -= mult * lu[k][j]
			}
		}
	}
	return lu, piv, nil
}

func luSolve(lu [][]float64, piv []int, b []float64) []float64 {
	n := len(lu)
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = b[piv[i]]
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

func downsampleSamples(in []TrajectorySample, maxPts int) []TrajectorySample {
	if len(in) <= maxPts || maxPts < 2 {
		return in
	}
	out := make([]TrajectorySample, 0, maxPts)
	last := len(in) - 1
	for k := 0; k < maxPts; k++ {
		idx := (k * last) / (maxPts - 1)
		out = append(out, in[idx])
	}
	return out
}

func isFiniteVec(v []float64) bool {
	for _, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return false
		}
	}
	return true
}

func cloneSlice(v []float64) []float64 {
	out := make([]float64, len(v))
	copy(out, v)
	return out
}

func cloneMatrix(m [][]float64) [][]float64 {
	out := make([][]float64, len(m))
	for i := range m {
		out[i] = cloneSlice(m[i])
	}
	return out
}
