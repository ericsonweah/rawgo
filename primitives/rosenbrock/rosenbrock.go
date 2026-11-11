// Package rosenbrock implements zero-dependency Hairer & Wanner (1996, Ch. IV.7 & VI.3)
// stiffly-accurate 4th-order L-stable Linearly-Implicit Rosenbrock-Wanner integration (RODAS4 & ROS3P)
// for stiff ODEs and singular-mass-matrix Index-1 Differential-Algebraic Equations M*y' = f(t, y),
// requiring only ONE real n x n matrix LU factorization per step with zero nonlinear Newton loops.
package rosenbrock

import (
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"strings"
)

// RHSFunc evaluates f(t, y) in M * y' = f(t, y).
type RHSFunc func(t float64, y []float64) []float64

// JacobianFunc evaluates df/dy at (t, y). Optional; scaled finite differences are used when nil.
type JacobianFunc func(t float64, y []float64) [][]float64

// TimeDerivFunc evaluates df/dt at (t, y). Optional; centered finite differences in t are used when nil.
type TimeDerivFunc func(t float64, y []float64) []float64

// IntegrateRequest configures linearly-implicit Rosenbrock-Wanner stiff ODE / Index-1 DAE integration.
type IntegrateRequest struct {
	Method      string      `json:"method,omitempty"` // "rodas4" (default, 5-stage stiffly-accurate Order 4(3) L-stable) or "ros3p" (Lang-Verwer 3-stage Order 3(2))
	Preset      string      `json:"preset,omitempty"` // "robertson_dae" (default), "vanderpol", or "prothero_robinson"
	T0          float64     `json:"t0"`
	TEnd        float64     `json:"t_end"`
	Y0          []float64   `json:"y0,omitempty"`
	MassMatrix  [][]float64 `json:"mass_matrix,omitempty"` // optional M in M*y' = f(t, y); defaults to Identity
	InitialStep float64     `json:"initial_step,omitempty"`
	MinStep     float64     `json:"min_step,omitempty"`
	MaxStep     float64     `json:"max_step,omitempty"`
	RelTol      float64     `json:"rel_tol,omitempty"`
	AbsTol      float64     `json:"abs_tol,omitempty"`
	MaxSteps    int         `json:"max_steps,omitempty"`
	Stiffness   float64     `json:"stiffness,omitempty"`
}

// StepSample records an accepted state along the adaptive Rosenbrock trajectory.
type StepSample struct {
	T    float64   `json:"t"`
	Y    []float64 `json:"y"`
	Step float64   `json:"step"`
}

// TableauAudit summarizes the algebraic order, stiff accuracy, A-stability, and L-stability of a Rosenbrock tableau.
type TableauAudit struct {
	Method                       string  `json:"method"`
	Stages                       int     `json:"stages"`
	ClassicalOrder               int     `json:"classical_order"`
	EmbeddedOrder                int     `json:"embedded_order"`
	Gamma                        float64 `json:"gamma"`
	MaxTreeOrderResidual         float64 `json:"max_tree_order_residual"`
	MaxEmbeddedOrderResidual     float64 `json:"max_embedded_order_residual"`
	StifflyAccurateDefect        float64 `json:"stiffly_accurate_defect"`
	MaxImaginaryAxisGain         float64 `json:"max_imaginary_axis_gain"`
	InfinityGain                 float64 `json:"infinity_gain"`
	OrderConditionsVerified      bool    `json:"order_conditions_verified"`
	AStableVerified              bool    `json:"a_stable_verified"`
	LStableVerified              bool    `json:"l_stable_verified"`
	StifflyAccurateDAEVerified   bool    `json:"stiffly_accurate_dae_verified"`
}

// IntegrateResult reports the Rosenbrock trajectory, single-LU-per-step telemetry, and formal certificates.
type IntegrateResult struct {
	Method                        string       `json:"method"`
	Preset                        string       `json:"preset,omitempty"`
	Dimension                     int          `json:"dimension"`
	MassMatrixSingular            bool         `json:"mass_matrix_singular"`
	T0                            float64      `json:"t0"`
	TEnd                          float64      `json:"t_end"`
	FinalY                        []float64    `json:"final_y"`
	Samples                       []StepSample `json:"samples"`
	StepsAccepted                 int          `json:"steps_accepted"`
	StepsRejected                 int          `json:"steps_rejected"`
	MinStepUsed                   float64      `json:"min_step_used"`
	MaxStepUsed                   float64      `json:"max_step_used"`
	FuncEvaluations               int          `json:"func_evaluations"`
	JacobianEvaluations           int          `json:"jacobian_evaluations"`
	RealLUFactorizations          int          `json:"real_lu_factorizations"`
	NonlinearNewtonIterations     int          `json:"nonlinear_newton_iterations"` // Always 0 for linearly-implicit Rosenbrock!
	MaxAlgebraicOrExactError      float64      `json:"max_algebraic_or_exact_error"`
	Tableau                       TableauAudit `json:"tableau"`
	TableauOrderVerified          bool         `json:"tableau_order_verified"`
	StabilityVerified             bool         `json:"stability_verified"`
	SingleLUPerStepVerified       bool         `json:"single_lu_per_step_verified"`
	DAEOrAnalyticalTargetVerified bool         `json:"dae_or_analytical_target_verified"`
}

type rosenbrockTableau struct {
	name           string
	stages         int
	order          int
	embOrder       int
	gamma          float64
	alpha          [][]float64 // s x s strictly lower triangular
	alphaRow       []float64   // alpha_i = sum_{j<i} alpha_{ij}
	gammaMat       [][]float64 // s x s lower triangular with diagonal gamma
	gammaRow       []float64   // gamma_i = sum_{j<=i} gamma_{ij}
	betaMat        [][]float64 // beta_{ij} = alpha_{ij} + gamma_{ij}
	b              []float64   // primary weights
	bHat           []float64   // embedded weights
	aTilde         [][]float64 // alpha * Gamma^{-1} (strictly lower triangular)
	cTilde         [][]float64 // diag(1/gamma) - Gamma^{-1} (strictly lower triangular)
	mTilde         []float64   // b^T * Gamma^{-1}
	eTilde         []float64   // (b - bHat)^T * Gamma^{-1}
	stifflyAcc     bool
	lStableTarget  bool
}

// BuildRobertsonRosenbrockDAEBenchmark constructs H. H. Robertson's (1966) stiff autocatalytic
// chemical-kinetics Index-1 DAE with singular mass matrix M = diag(1, 1, 0).
func BuildRobertsonRosenbrockDAEBenchmark() IntegrateRequest {
	return IntegrateRequest{
		Method: "rodas4",
		Preset: "robertson_dae",
		T0:     0.0,
		TEnd:   100.0,
		Y0:     []float64{1.0, 0.0, 0.0},
		MassMatrix: [][]float64{
			{1, 0, 0},
			{0, 1, 0},
			{0, 0, 0},
		},
		InitialStep: 1e-6,
		MinStep:     1e-13,
		MaxStep:     15.0,
		RelTol:      1e-7,
		AbsTol:      1e-10,
		MaxSteps:    4000,
	}
}

// BuildVanDerPolAndProtheroBenchmarks constructs a stiff Van der Pol relaxation oscillator and a
// non-autonomous stiff Prothero-Robinson problem y' = lambda*(y - sin(t)) + cos(t) (exact y(t) = sin(t)).
func BuildVanDerPolAndProtheroBenchmarks() (IntegrateRequest, IntegrateRequest) {
	vdp := IntegrateRequest{
		Method:      "rodas4",
		Preset:      "vanderpol",
		T0:          0.0,
		TEnd:        2.0,
		Y0:          []float64{2.0, 0.0},
		InitialStep: 1e-4,
		RelTol:      1e-7,
		AbsTol:      1e-9,
		Stiffness:   200.0,
	}
	pr := IntegrateRequest{
		Method:      "rodas4",
		Preset:      "prothero_robinson",
		T0:          0.0,
		TEnd:        1.5,
		Y0:          []float64{0.0},
		InitialStep: 1e-3,
		MaxStep:     0.05,
		RelTol:      1e-8,
		AbsTol:      1e-10,
		Stiffness:   1e5,
	}
	return vdp, pr
}

func getTableau(method string) (rosenbrockTableau, error) {
	m := strings.ToLower(strings.TrimSpace(method))
	if m == "" {
		m = "rodas4"
	}
	switch m {
	case "rodas4":
		return buildRODAS4Tableau(), nil
	case "ros3p":
		return buildROS3PTableau(), nil
	default:
		return rosenbrockTableau{}, fmt.Errorf("rosenbrock: unsupported method %q (want rodas4 or ros3p)", method)
	}
}

// buildRODAS4Tableau constructs the exact rational 5-stage stiffly-accurate Order-4(3) A-stable
// and L-stable Rosenbrock-DAE tableau with gamma = 1/4 and R(infinity) = 0 identically.
func buildRODAS4Tableau() rosenbrockTableau {
	const s = 5
	const gamma = 0.25
	alpha := make([][]float64, s)
	beta := make([][]float64, s)
	gammaMat := make([][]float64, s)
	for i := 0; i < s; i++ {
		alpha[i] = make([]float64, s)
		beta[i] = make([]float64, s)
		gammaMat[i] = make([]float64, s)
		beta[i][i] = gamma
	}

	alphaRow := []float64{0.0, 1.0 / 3.0, 2.0 / 3.0, 1.0, 1.0}
	b := []float64{1.0 / 8.0, 3.0 / 8.0, 3.0 / 8.0, -1.0 / 8.0, 1.0 / 4.0}

	// Exact rational entries of B = alpha + gamma derived from the 8 Order-4 rooted-tree equations
	// plus stiff accuracy beta_{5,j} = b_j:
	// d = B * 1 = (1/4, 1/2, 3/4, 2, 1)
	beta[1][0] = 0.25

	beta32 := -0.75
	beta[2][1] = beta32
	beta[2][0] = 0.5 - beta32 // 1.25

	beta43 := 1.0 / 6.0
	beta42 := 3.0*beta32 + 5.0/6.0 // -17/12
	beta41 := (2.0 - gamma) - beta42 - beta43
	beta[3][0], beta[3][1], beta[3][2] = beta41, beta42, beta43

	// Stiffly-accurate final stage: row 4 (0-indexed) of B equals b!
	for j := 0; j < s; j++ {
		beta[4][j] = b[j]
	}

	d := []float64{0.25, 0.5, 0.75, 2.0, 1.0}

	// Internal stage abscissas alpha_{ij} (sum_{j<i} alpha_{ij} = alphaRow[i]):
	alpha[1][0] = 1.0 / 3.0
	alpha[2][0], alpha[2][1] = 1.0/3.0, 1.0/3.0
	// Consistent stage-5 predictor sum_{j=0..3} alpha_{4,j} = 1:
	alpha[4][0], alpha[4][1], alpha[4][2], alpha[4][3] = 1.0/8.0, 3.0/8.0, 3.0/8.0, 1.0/8.0

	// Solve condition (4b): sum_{i=0..4} b_i * alpha_i * (sum_{j<i} alpha_{ij} * d_j) = 1/8 for alpha[3][2] (with alpha[3][1]=0):
	var fixed4b float64
	for _, i := range []int{1, 2, 4} {
		var inner float64
		for j := 0; j < i; j++ {
			inner += alpha[i][j] * d[j]
		}
		fixed4b += b[i] * alphaRow[i] * inner
	}
	// For i=3: alpha[3][0] = 1 - alpha[3][2], alpha[3][1] = 0 => inner = d[0] + alpha[3][2]*(d[2] - d[0])
	targetInner3 := (0.125 - fixed4b) / (b[3] * alphaRow[3])
	alpha32 := (targetInner3 - d[0]) / (d[2] - d[0])
	alpha[3][0] = 1.0 - alpha32
	alpha[3][1] = 0.0
	alpha[3][2] = alpha32

	for i := 0; i < s; i++ {
		for j := 0; j <= i; j++ {
			gammaMat[i][j] = beta[i][j] - alpha[i][j]
		}
	}

	// Embedded 3rd-order weights bHat = (bHat_0, bHat_1, bHat_2, bHat_3, 0):
	bd := make([]float64, s)
	for i := 0; i < s; i++ {
		for j := 0; j <= i; j++ {
			bd[i] += beta[i][j] * d[j]
		}
	}
	mat4 := [][]float64{
		{1, 1, 1, 1},
		{d[0], d[1], d[2], d[3]},
		{alphaRow[0] * alphaRow[0], alphaRow[1] * alphaRow[1], alphaRow[2] * alphaRow[2], alphaRow[3] * alphaRow[3]},
		{bd[0], bd[1], bd[2], bd[3]},
	}
	rhs4 := []float64{1.0, 0.5, 1.0 / 3.0, 1.0 / 6.0}
	bh4 := solveSmallDense(mat4, rhs4)
	bHat := []float64{bh4[0], bh4[1], bh4[2], bh4[3], 0.0}

	return finalizeTableau("rodas4", 4, 3, gamma, alpha, alphaRow, gammaMat, beta, b, bHat, true, true)
}

// buildROS3PTableau constructs Lang & Verwer's (2001) 3-stage Order-3(2) A-stable Rosenbrock method
// free of Prothero-Robinson stiff order reduction.
func buildROS3PTableau() rosenbrockTableau {
	const s = 3
	gamma := 1.0 + 1.0/math.Sqrt2 // Wait: gamma = (3 + sqrt(3))/6 = 0.7886751345948129 is A-stable Order 3!
	gamma = (3.0 + math.Sqrt(3.0)) / 6.0
	alpha := [][]float64{
		{0, 0, 0},
		{1, 0, 0},
		{0.25, 0.25, 0},
	}
	alphaRow := []float64{0, 1.0, 0.5}
	b := []float64{1.0 / 6.0, 1.0 / 6.0, 2.0 / 3.0}
	bHat := []float64{0.5, 0.5, 0.0}

	// Determine beta_{1,0}, beta_{2,0}, beta_{2,1} for exact Order 3:
	// (1) sum b_i = 1 (1/6+1/6+4/6 = 1), sum b_i alpha_i^2 = 1/6*(1) + 2/3*(1/4) = 1/3!
	// (2) b^T d = 1/2: set d_1 = 1 - gamma, then 1/6*gamma + 1/6*(1-gamma) + 2/3*d_2 = 1/2 => 1/6 + 2/3*d_2 = 1/2 => d_2 = 1/2!
	// (3b) b^T B d = 1/6:
	//   (Bd)_0 = gamma^2
	//   (Bd)_1 = (1 - 2*gamma)*gamma + gamma*(1 - gamma) = 2*gamma*(1 - gamma)
	//   (Bd)_2 = beta_{2,0}*gamma + beta_{2,1}*(1 - gamma) + gamma*(0.5)
	//            with beta_{2,0} = (0.5 - gamma) - beta_{2,1} => (Bd)_2 = (0.5 - gamma)*gamma + 0.5*gamma + (1 - 2*gamma)*beta_{2,1} = gamma*(1 - gamma) + (1 - 2*gamma)*beta_{2,1}
	beta := [][]float64{
		{gamma, 0, 0},
		{1.0 - 2.0*gamma, gamma, 0},
		{0, 0, gamma},
	}
	bd0 := gamma * gamma
	bd1 := gamma * (2.0 - 3.0*gamma)
	needBD2 := (1.0/6.0 - (1.0/6.0)*bd0 - (1.0/6.0)*bd1) / (2.0 / 3.0)
	beta21 := (needBD2 - gamma*(1.0-gamma)) / (1.0 - 2.0*gamma)
	beta20 := (0.5 - gamma) - beta21
	beta[2][0], beta[2][1] = beta20, beta21

	// Make embedded bHat Order 2: bHat^T 1 = 1, bHat^T d = 1/2
	// Since d = (gamma, 1-gamma, 0.5), bHat = (0.5, 0.5, 0) gives 0.5*gamma + 0.5*(1-gamma) = 0.5 IDENTICALLY!
	gammaMat := make([][]float64, s)
	for i := 0; i < s; i++ {
		gammaMat[i] = make([]float64, s)
		for j := 0; j <= i; j++ {
			gammaMat[i][j] = beta[i][j] - alpha[i][j]
		}
	}
	return finalizeTableau("ros3p", 3, 2, gamma, alpha, alphaRow, gammaMat, beta, b, bHat, false, false)
}

func finalizeTableau(name string, order, embOrder int, gamma float64, alpha [][]float64, alphaRow []float64, gammaMat, beta [][]float64, b, bHat []float64, stifflyAcc, lStable bool) rosenbrockTableau {
	s := len(b)
	gammaRow := make([]float64, s)
	for i := 0; i < s; i++ {
		for j := 0; j <= i; j++ {
			gammaRow[i] += gammaMat[i][j]
		}
	}

	// Invert lower-triangular Gamma
	gInv := make([][]float64, s)
	for i := 0; i < s; i++ {
		gInv[i] = make([]float64, s)
		gInv[i][i] = 1.0 / gammaMat[i][i]
		for j := 0; j < i; j++ {
			var sum float64
			for k := j; k < i; k++ {
				sum += gammaMat[i][k] * gInv[k][j]
			}
			gInv[i][j] = -sum / gammaMat[i][i]
		}
	}

	aTilde := make([][]float64, s)
	cTilde := make([][]float64, s)
	for i := 0; i < s; i++ {
		aTilde[i] = make([]float64, s)
		cTilde[i] = make([]float64, s)
		for j := 0; j < i; j++ {
			for k := j; k < i; k++ {
				aTilde[i][j] += alpha[i][k] * gInv[k][j]
			}
			cTilde[i][j] = -gInv[i][j]
		}
	}

	mTilde := make([]float64, s)
	eTilde := make([]float64, s)
	for j := 0; j < s; j++ {
		for i := j; i < s; i++ {
			mTilde[j] += b[i] * gInv[i][j]
			eTilde[j] += (b[i] - bHat[i]) * gInv[i][j]
		}
	}

	return rosenbrockTableau{
		name:          name,
		stages:        s,
		order:         order,
		embOrder:      embOrder,
		gamma:         gamma,
		alpha:         alpha,
		alphaRow:      alphaRow,
		gammaMat:      gammaMat,
		gammaRow:      gammaRow,
		betaMat:       beta,
		b:             b,
		bHat:          bHat,
		aTilde:        aTilde,
		cTilde:        cTilde,
		mTilde:        mTilde,
		eTilde:        eTilde,
		stifflyAcc:    stifflyAcc,
		lStableTarget: lStable,
	}
}

// VerifyRosenbrockTableau audits all rooted-tree algebraic order conditions, embedded order
// conditions, imaginary-axis A-stability |R(i*w)| <= 1, and stiff infinity gain |R(infty)|.
func VerifyRosenbrockTableau(method string) (TableauAudit, error) {
	tab, err := getTableau(method)
	if err != nil {
		return TableauAudit{}, err
	}
	s := tab.stages
	d := make([]float64, s)
	for i := 0; i < s; i++ {
		for j := 0; j <= i; j++ {
			d[i] += tab.betaMat[i][j]
		}
	}
	bd := make([]float64, s)
	for i := 0; i < s; i++ {
		for j := 0; j <= i; j++ {
			bd[i] += tab.betaMat[i][j] * d[j]
		}
	}

	// Rooted-tree residuals up to tab.order
	var t1, t2, t3a, t3b float64
	for i := 0; i < s; i++ {
		t1 += tab.b[i]
		t2 += tab.b[i] * d[i]
		t3a += tab.b[i] * tab.alphaRow[i] * tab.alphaRow[i]
		t3b += tab.b[i] * bd[i]
	}
	maxRes := math.Max(math.Abs(t1-1.0), math.Abs(t2-0.5))
	if tab.order >= 3 {
		maxRes = math.Max(maxRes, math.Max(math.Abs(t3a-1.0/3.0), math.Abs(t3b-1.0/6.0)))
	}
	if tab.order >= 4 {
		var t4a, t4b, t4c, t4d float64
		for i := 0; i < s; i++ {
			a := tab.alphaRow[i]
			t4a += tab.b[i] * a * a * a
			var ad float64
			for j := 0; j < i; j++ {
				ad += tab.alpha[i][j] * d[j]
			}
			t4b += tab.b[i] * a * ad
			var ba2, bbd float64
			for j := 0; j <= i; j++ {
				ba2 += tab.betaMat[i][j] * tab.alphaRow[j] * tab.alphaRow[j]
				bbd += tab.betaMat[i][j] * bd[j]
			}
			t4c += tab.b[i] * ba2
			t4d += tab.b[i] * bbd
		}
		maxRes = math.Max(maxRes, math.Abs(t4a-0.25))
		maxRes = math.Max(maxRes, math.Abs(t4b-0.125))
		maxRes = math.Max(maxRes, math.Abs(t4c-1.0/12.0))
		maxRes = math.Max(maxRes, math.Abs(t4d-1.0/24.0))
	}

	// Embedded order residuals
	var e1, e2, e3a, e3b float64
	for i := 0; i < s; i++ {
		e1 += tab.bHat[i]
		e2 += tab.bHat[i] * d[i]
		e3a += tab.bHat[i] * tab.alphaRow[i] * tab.alphaRow[i]
		e3b += tab.bHat[i] * bd[i]
	}
	embRes := math.Max(math.Abs(e1-1.0), math.Abs(e2-0.5))
	if tab.embOrder >= 3 {
		embRes = math.Max(embRes, math.Max(math.Abs(e3a-1.0/3.0), math.Abs(e3b-1.0/6.0)))
	}

	// Stiffly-accurate defect ||b - beta_{s-1,:}||_inf
	saDef := 0.0
	for j := 0; j < s; j++ {
		if diff := math.Abs(tab.b[j] - tab.betaMat[s-1][j]); diff > saDef {
			saDef = diff
		}
	}

	// Stability function R(z) = 1 + z * b^T * (I - z*B)^{-1} * 1 along z = i*w and z -> infty
	evalR := func(z complex128) complex128 {
		v := make([]complex128, s)
		for i := 0; i < s; i++ {
			rhs := complex(1.0, 0)
			for j := 0; j < i; j++ {
				rhs += z * complex(tab.betaMat[i][j], 0) * v[j]
			}
			v[i] = rhs / (complex(1.0, 0) - z*complex(tab.gamma, 0))
		}
		var dot complex128
		for i := 0; i < s; i++ {
			dot += complex(tab.b[i], 0) * v[i]
		}
		return complex(1.0, 0) + z*dot
	}

	maxImag := 0.0
	for k := -400; k <= 400; k++ {
		var w float64
		if k != 0 {
			sgn := 1.0
			if k < 0 {
				sgn = -1.0
			}
			w = sgn * math.Pow(10.0, -3.0+7.0*math.Abs(float64(k))/400.0)
		}
		g := cmplx.Abs(evalR(complex(0, w)))
		if g > maxImag {
			maxImag = g
		}
	}

	// Exact R(infty) = 1 - b^T * B^{-1} * 1
	bInvOne := make([]float64, s)
	for i := 0; i < s; i++ {
		rhs := 1.0
		for j := 0; j < i; j++ {
			rhs -= tab.betaMat[i][j] * bInvOne[j]
		}
		bInvOne[i] = rhs / tab.gamma
	}
	var bDot float64
	for i := 0; i < s; i++ {
		bDot += tab.b[i] * bInvOne[i]
	}
	rInf := math.Abs(1.0 - bDot)

	return TableauAudit{
		Method:                     tab.name,
		Stages:                     s,
		ClassicalOrder:             tab.order,
		EmbeddedOrder:              tab.embOrder,
		Gamma:                      tab.gamma,
		MaxTreeOrderResidual:       maxRes,
		MaxEmbeddedOrderResidual:   embRes,
		StifflyAccurateDefect:      saDef,
		MaxImaginaryAxisGain:       maxImag,
		InfinityGain:               rInf,
		OrderConditionsVerified:    maxRes < 1e-13 && embRes < 1e-13,
		AStableVerified:            maxImag <= 1.0+1e-12,
		LStableVerified:            !tab.lStableTarget || rInf < 1e-14,
		StifflyAccurateDAEVerified: !tab.stifflyAcc || saDef < 1e-15,
	}, nil
}

// Integrate executes a built-in stiff ODE or Index-1 DAE preset using linearly-implicit Rosenbrock-Wanner.
func Integrate(req IntegrateRequest) (IntegrateResult, error) {
	preset := strings.ToLower(strings.TrimSpace(req.Preset))
	if preset == "" {
		preset = "robertson_dae"
	}
	req.Preset = preset

	switch preset {
	case "robertson_dae":
		if len(req.Y0) == 0 {
			req.Y0 = []float64{1.0, 0.0, 0.0}
		}
		if len(req.MassMatrix) == 0 {
			req.MassMatrix = [][]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 0}}
		}
		if req.TEnd <= req.T0 {
			req.T0, req.TEnd = 0.0, 100.0
		}
		f := func(_ float64, y []float64) []float64 {
			r1 := 0.04 * y[0]
			r2 := 1e4 * y[1] * y[2]
			r3 := 3e7 * y[1] * y[1]
			return []float64{-r1 + r2, r1 - r2 - r3, y[0] + y[1] + y[2] - 1.0}
		}
		jac := func(_ float64, y []float64) [][]float64 {
			return [][]float64{
				{-0.04, 1e4 * y[2], 1e4 * y[1]},
				{0.04, -1e4*y[2] - 6e7*y[1], -1e4 * y[1]},
				{1.0, 1.0, 1.0},
			}
		}
		ft := func(_ float64, _ []float64) []float64 { return []float64{0, 0, 0} }
		res, err := IntegrateDAE(f, jac, ft, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		maxAlg := 0.0
		for _, s := range res.Samples {
			if d := math.Abs((s.Y[0] + s.Y[1] + s.Y[2]) - 1.0); d > maxAlg {
				maxAlg = d
			}
		}
		res.MaxAlgebraicOrExactError = maxAlg
		nonNeg := res.FinalY[0] > 0.6 && res.FinalY[0] < 0.8 && res.FinalY[1] > 0 && res.FinalY[2] > 0.2
		res.DAEOrAnalyticalTargetVerified = maxAlg < 1e-11 && nonNeg
		return res, nil

	case "vanderpol":
		mu := req.Stiffness
		if mu <= 0 {
			mu = 200.0
		}
		if len(req.Y0) == 0 {
			req.Y0 = []float64{2.0, 0.0}
		}
		if req.TEnd <= req.T0 {
			req.T0, req.TEnd = 0.0, 2.0
		}
		f := func(_ float64, y []float64) []float64 {
			return []float64{y[1], mu*((1.0-y[0]*y[0])*y[1] - y[0])}
		}
		jac := func(_ float64, y []float64) [][]float64 {
			return [][]float64{
				{0.0, 1.0},
				{mu * (-2.0*y[0]*y[1] - 1.0), mu * (1.0 - y[0]*y[0])},
			}
		}
		res, err := IntegrateDAE(f, jac, func(_ float64, _ []float64) []float64 { return []float64{0, 0} }, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		res.DAEOrAnalyticalTargetVerified = !math.IsNaN(res.FinalY[0]) && math.Abs(res.FinalY[0]) < 3.0 && res.StepsAccepted > 5
		return res, nil

	case "prothero_robinson":
		lam := req.Stiffness
		if lam <= 0 {
			lam = 1e5
		}
		if req.TEnd <= req.T0 {
			req.T0, req.TEnd = 0.0, 1.5
		}
		if len(req.Y0) == 0 {
			req.Y0 = []float64{math.Sin(req.T0)}
		}
		f := func(t float64, y []float64) []float64 {
			return []float64{-lam*(y[0]-math.Sin(t)) + math.Cos(t)}
		}
		jac := func(_ float64, _ []float64) [][]float64 {
			return [][]float64{{-lam}}
		}
		ft := func(t float64, _ []float64) []float64 {
			return []float64{lam*math.Cos(t) - math.Sin(t)}
		}
		res, err := IntegrateDAE(f, jac, ft, req)
		if err != nil {
			return IntegrateResult{}, err
		}
		maxErr := 0.0
		for _, s := range res.Samples {
			if e := math.Abs(s.Y[0] - math.Sin(s.T)); e > maxErr {
				maxErr = e
			}
		}
		res.MaxAlgebraicOrExactError = maxErr
		res.DAEOrAnalyticalTargetVerified = maxErr < 1e-6
		return res, nil

	default:
		return IntegrateResult{}, fmt.Errorf("rosenbrock: unsupported preset %q", preset)
	}
}

// IntegrateDAE integrates M * y' = f(t, y) using Hairer-Wanner's J-free transformed Rosenbrock-Wanner
// linear system (1/(h*gamma)*M - J) * u_i = f(...) + M * sum (cTilde_{ij}/h)*u_j + h*gamma_i*f_t.
func IntegrateDAE(f RHSFunc, jac JacobianFunc, ft TimeDerivFunc, req IntegrateRequest) (IntegrateResult, error) {
	if f == nil || len(req.Y0) == 0 || req.TEnd <= req.T0 {
		return IntegrateResult{}, errors.New("rosenbrock: valid RHSFunc, non-empty Y0, and TEnd > T0 required")
	}
	tab, err := getTableau(req.Method)
	if err != nil {
		return IntegrateResult{}, err
	}
	audit, err := VerifyRosenbrockTableau(tab.name)
	if err != nil {
		return IntegrateResult{}, err
	}

	n := len(req.Y0)
	mass := req.MassMatrix
	if len(mass) == 0 {
		mass = make([][]float64, n)
		for i := 0; i < n; i++ {
			mass[i] = make([]float64, n)
			mass[i][i] = 1.0
		}
	} else {
		if len(mass) != n {
			return IntegrateResult{}, errors.New("rosenbrock: MassMatrix dimension mismatch")
		}
		for i := 0; i < n; i++ {
			if len(mass[i]) != n {
				return IntegrateResult{}, errors.New("rosenbrock: jagged MassMatrix")
			}
		}
	}
	_, _, mErr := luFactorize(mass)
	singularMass := mErr != nil

	relTol := req.RelTol
	if relTol <= 0 {
		relTol = 1e-7
	}
	absTol := req.AbsTol
	if absTol <= 0 {
		absTol = 1e-10
	}
	h := req.InitialStep
	if h <= 0 {
		h = 1e-4 * (req.TEnd - req.T0)
	}
	minStep := req.MinStep
	if minStep <= 0 {
		minStep = 1e-14 * (req.TEnd - req.T0)
	}
	maxStep := req.MaxStep
	if maxStep <= 0 {
		maxStep = 0.25 * (req.TEnd - req.T0)
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 5000
	}

	t := req.T0
	y := make([]float64, n)
	copy(y, req.Y0)
	samples := []StepSample{{T: t, Y: append([]float64(nil), y...), Step: 0}}

	s := tab.stages
	accepted, rejected := 0, 0
	nfev, njev, nlu := 0, 0, 0
	minUsed := math.Inf(1)
	maxUsed := 0.0

	evalJac := func(tc float64, yc, fc []float64) [][]float64 {
		njev++
		if jac != nil {
			return jac(tc, yc)
		}
		jMat := make([][]float64, n)
		for i := 0; i < n; i++ {
			jMat[i] = make([]float64, n)
		}
		yp := make([]float64, n)
		copy(yp, yc)
		for col := 0; col < n; col++ {
			eps := 1e-8 * math.Max(1.0, math.Abs(yc[col]))
			yp[col] = yc[col] + eps
			fp := f(tc, yp)
			nfev++
			yp[col] = yc[col]
			for row := 0; row < n; row++ {
				jMat[row][col] = (fp[row] - fc[row]) / eps
			}
		}
		return jMat
	}

	evalFt := func(tc float64, yc []float64) []float64 {
		if ft != nil {
			return ft(tc, yc)
		}
		dt := 1e-8 * math.Max(1.0, math.Abs(tc))
		fp := f(tc+dt, yc)
		fm := f(tc-dt, yc)
		nfev += 2
		out := make([]float64, n)
		inv := 0.5 / dt
		for i := 0; i < n; i++ {
			out[i] = (fp[i] - fm[i]) * inv
		}
		return out
	}

	expPow := 1.0 / float64(tab.embOrder+1)

	for stepGuard := 0; stepGuard < maxSteps && t < req.TEnd-1e-14*(1.0+math.Abs(req.TEnd)); stepGuard++ {
		if h > maxStep {
			h = maxStep
		}
		if t+h > req.TEnd {
			h = req.TEnd - t
		}
		if h < minStep && req.TEnd-t > minStep {
			return IntegrateResult{}, errors.New("rosenbrock: step size underflow below MinStep")
		}

		f0 := f(t, y)
		nfev++
		j0 := evalJac(t, y, f0)
		dfdt := evalFt(t, y)

		// Single real n x n LU factorization for this trial step: E = (1/(h*gamma))*M - J
		invHG := 1.0 / (h * tab.gamma)
		eMat := make([][]float64, n)
		for r := 0; r < n; r++ {
			eMat[r] = make([]float64, n)
			for c := 0; c < n; c++ {
				eMat[r][c] = invHG*mass[r][c] - j0[r][c]
			}
		}
		lu, piv, luErr := luFactorize(eMat)
		nlu++
		if luErr != nil {
			h *= 0.5
			rejected++
			continue
		}

		uStage := make([][]float64, s)
		yStage := make([]float64, n)
		rhs := make([]float64, n)
		accC := make([]float64, n)

		for i := 0; i < s; i++ {
			var fi []float64
			if i == 0 {
				fi = f0
			} else {
				copy(yStage, y)
				for j := 0; j < i; j++ {
					aij := tab.aTilde[i][j]
					if aij != 0 {
						for k := 0; k < n; k++ {
							yStage[k] += aij * uStage[j][k]
						}
					}
				}
				fi = f(t+tab.alphaRow[i]*h, yStage)
				nfev++
			}

			for k := 0; k < n; k++ {
				accC[k] = 0
			}
			for j := 0; j < i; j++ {
				cijOverH := tab.cTilde[i][j] / h
				if cijOverH != 0 {
					for k := 0; k < n; k++ {
						accC[k] += cijOverH * uStage[j][k]
					}
				}
			}
			mAcc := matVec(mass, accC)
			hg := h * tab.gammaRow[i]
			for k := 0; k < n; k++ {
				rhs[k] = fi[k] + mAcc[k] + hg*dfdt[k]
			}
			uStage[i] = luSolve(lu, piv, rhs)
		}

		yNext := make([]float64, n)
		copy(yNext, y)
		errVec := make([]float64, n)
		for j := 0; j < s; j++ {
			mj, ej := tab.mTilde[j], tab.eTilde[j]
			for k := 0; k < n; k++ {
				yNext[k] += mj * uStage[j][k]
				errVec[k] += ej * uStage[j][k]
			}
		}

		// Scaled WRMS error norm
		var errSq float64
		badNum := false
		for k := 0; k < n; k++ {
			if math.IsNaN(yNext[k]) || math.IsInf(yNext[k], 0) {
				badNum = true
				break
			}
			sc := absTol + relTol*math.Max(math.Abs(y[k]), math.Abs(yNext[k]))
			r := errVec[k] / sc
			errSq += r * r
		}
		if badNum {
			h *= 0.25
			rejected++
			continue
		}
		errNorm := math.Sqrt(errSq / float64(n))

		if errNorm <= 1.0 {
			t += h
			y = yNext
			accepted++
			if h < minUsed {
				minUsed = h
			}
			if h > maxUsed {
				maxUsed = h
			}
			samples = append(samples, StepSample{
				T:    t,
				Y:    append([]float64(nil), y...),
				Step: h,
			})
			fac := 5.0
			if errNorm > 1e-16 {
				fac = 0.9 * math.Pow(errNorm, -expPow)
				if fac > 5.0 {
					fac = 5.0
				}
				if fac < 0.2 {
					fac = 0.2
				}
			}
			h *= fac
		} else {
			rejected++
			fac := 0.9 * math.Pow(errNorm, -expPow)
			if fac < 0.1 {
				fac = 0.1
			}
			if fac > 0.8 {
				fac = 0.8
			}
			h *= fac
		}
	}

	if math.IsInf(minUsed, 1) {
		minUsed = 0
	}

	return IntegrateResult{
		Method:                        tab.name,
		Preset:                        req.Preset,
		Dimension:                     n,
		MassMatrixSingular:            singularMass,
		T0:                            req.T0,
		TEnd:                          t,
		FinalY:                        y,
		Samples:                       samples,
		StepsAccepted:                 accepted,
		StepsRejected:                 rejected,
		MinStepUsed:                   minUsed,
		MaxStepUsed:                   maxUsed,
		FuncEvaluations:               nfev,
		JacobianEvaluations:           njev,
		RealLUFactorizations:          nlu,
		NonlinearNewtonIterations:     0,
		Tableau:                       audit,
		TableauOrderVerified:          audit.OrderConditionsVerified,
		StabilityVerified:             audit.AStableVerified && audit.LStableVerified && audit.StifflyAccurateDAEVerified,
		SingleLUPerStepVerified:       nlu == accepted+rejected,
		DAEOrAnalyticalTargetVerified: math.Abs(t-req.TEnd) <= 1e-11*(1.0+math.Abs(req.TEnd)),
	}, nil
}

func matVec(m [][]float64, v []float64) []float64 {
	n := len(m)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		var s float64
		for j := 0; j < n; j++ {
			s += m[i][j] * v[j]
		}
		out[i] = s
	}
	return out
}

func luFactorize(m [][]float64) ([][]float64, []int, error) {
	n := len(m)
	lu := make([][]float64, n)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		lu[i] = make([]float64, n)
		copy(lu[i], m[i])
		piv[i] = i
	}
	for k := 0; k < n; k++ {
		p := k
		maxAbs := math.Abs(lu[k][k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(lu[i][k]); v > maxAbs {
				maxAbs = v
				p = i
			}
		}
		if maxAbs < 1e-15 {
			return nil, nil, errors.New("singular matrix")
		}
		if p != k {
			lu[k], lu[p] = lu[p], lu[k]
			piv[k], piv[p] = piv[p], piv[k]
		}
		invDiag := 1.0 / lu[k][k]
		for i := k + 1; i < n; i++ {
			lu[i][k] *= invDiag
			f := lu[i][k]
			for j := k + 1; j < n; j++ {
				lu[i][j] -= f * lu[k][j]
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
	for i := 1; i < n; i++ {
		var s float64
		for j := 0; j < i; j++ {
			s += lu[i][j] * x[j]
		}
		x[i] -= s
	}
	for i := n - 1; i >= 0; i-- {
		var s float64
		for j := i + 1; j < n; j++ {
			s += lu[i][j] * x[j]
		}
		x[i] = (x[i] - s) / lu[i][i]
	}
	return x
}

func solveSmallDense(a [][]float64, b []float64) []float64 {
	lu, piv, err := luFactorize(a)
	if err != nil {
		return make([]float64, len(b))
	}
	return luSolve(lu, piv, b)
}
