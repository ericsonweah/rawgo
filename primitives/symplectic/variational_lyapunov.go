package symplectic

import (
	"fmt"
	"math"
	"sort"
)

// VariationalHessians optionally supplies exact symmetric second-derivative matrices
// HessT(p) = d^2 T / dp^2 and HessV(q) = d^2 V / dq^2 for custom separable Hamiltonians.
type VariationalHessians struct {
	HessT func(p []float64) [][]float64
	HessV func(q []float64) [][]float64
}

// VariationalRequest configures simultaneous phase-space + 2d x 2d fundamental tangent-map
// propagation Phi(t) = dz(t)/dz(0) along a separable Hamiltonian flow.
type VariationalRequest struct {
	System   string    `json:"system,omitempty"` // "kepler", "harmonic", "henon_heiles", "pendulum"
	Method   string    `json:"method,omitempty"` // "yoshida4" (default), "yoshida6", "stormer_verlet"
	Q0       []float64 `json:"q0"`
	P0       []float64 `json:"p0"`
	StepSize float64   `json:"step_size"`
	Steps    int       `json:"steps"`
	Params   []float64 `json:"params,omitempty"`
}

// VariationalResult summarizes the terminal phase point, the 2d x 2d fundamental symplectic
// tangent matrix Phi(T), canonical 2-form residual ||Phi^T Omega Phi - Omega||_F, and det(Phi).
type VariationalResult struct {
	System                 string      `json:"system"`
	Method                 string      `json:"method"`
	DegreesOfFreedom       int         `json:"degrees_of_freedom"`
	Steps                  int         `json:"steps"`
	StepSize               float64     `json:"step_size"`
	FinalQ                 []float64   `json:"final_q"`
	FinalP                 []float64   `json:"final_p"`
	InitialEnergy          float64     `json:"initial_energy"`
	FinalEnergy            float64     `json:"final_energy"`
	MaxEnergyDrift         float64     `json:"max_energy_drift"`
	TangentMatrix                [][]float64 `json:"tangent_matrix"`
	SymplecticResidualFrob       float64     `json:"symplectic_residual_frob"`
	NormalizedSymplecticResidual float64     `json:"normalized_symplectic_residual"`
	TangentDeterminant           float64     `json:"tangent_determinant"`
	SymplecticityVerified        bool        `json:"symplecticity_verified"`
	LiouvilleVerified            bool        `json:"liouville_verified"`
}

// LyapunovRequest configures Benettin-Galgani-Giorgilli-Strelcyn (1980) periodic-QR full
// Lyapunov spectrum computation along a symplectic variational trajectory.
type LyapunovRequest struct {
	System         string    `json:"system,omitempty"`         // "kepler", "harmonic", "henon_heiles", "pendulum"
	Method         string    `json:"method,omitempty"`         // "yoshida4" (default), "yoshida6", "stormer_verlet"
	Q0             []float64 `json:"q0"`
	P0             []float64 `json:"p0"`
	StepSize       float64   `json:"step_size"`
	Steps          int       `json:"steps"`
	WarmupSteps    int       `json:"warmup_steps,omitempty"`    // transient steps before accumulating stretching
	ReorthEvery    int       `json:"reorth_every,omitempty"`    // QR re-orthonormalization period in steps (default 10)
	ChaosThreshold float64   `json:"chaos_threshold,omitempty"` // threshold on lambda_max (default 0.015)
	Params         []float64 `json:"params,omitempty"`
}

// LyapunovSpectrumResult reports the full 2d Lyapunov spectrum sorted descending, maximal
// Lyapunov exponent lambda_max, symplectic pairing residual max_i |lambda_i + lambda_{2d-1-i}|,
// Liouville sum residual |sum_i lambda_i|, and chaos classification.
type LyapunovSpectrumResult struct {
	System                  string    `json:"system"`
	Method                  string    `json:"method"`
	DegreesOfFreedom        int       `json:"degrees_of_freedom"`
	EffectiveTime           float64   `json:"effective_time"`
	Reorthonormalizations   int       `json:"reorthonormalizations"`
	InitialEnergy           float64   `json:"initial_energy"`
	MaxEnergyDrift          float64   `json:"max_energy_drift"`
	Exponents               []float64 `json:"exponents"`
	MaxLyapunov             float64   `json:"max_lyapunov"`
	ExponentsSum            float64   `json:"exponents_sum"`
	PairingSymmetryResidual float64   `json:"pairing_symmetry_residual"`
	Regime                  string    `json:"regime"` // "chaotic" or "regular_integrable"
	IsChaotic               bool      `json:"is_chaotic"`
	LiouvilleZeroSumVerified bool     `json:"liouville_zero_sum_verified"`
}

func resolveBuiltinHessians(sys string, d int, params []float64, model HamiltonianModel) VariationalHessians {
	identityHessT := func(_ []float64) [][]float64 {
		I := make([][]float64, d)
		for i := 0; i < d; i++ {
			I[i] = make([]float64, d)
			I[i][i] = 1.0
		}
		return I
	}

	switch sys {
	case "kepler":
		mu := 1.0
		if len(params) >= 1 && params[0] > 0 {
			mu = params[0]
		}
		return VariationalHessians{
			HessT: identityHessT,
			HessV: func(q []float64) [][]float64 {
				r2 := q[0]*q[0] + q[1]*q[1]
				r5 := r2 * r2 * math.Sqrt(r2)
				if r5 < 1e-24 {
					r5 = 1e-24
				}
				c := mu / r5
				off := -3.0 * c * q[0] * q[1]
				return [][]float64{
					{c * (r2 - 3.0*q[0]*q[0]), off},
					{off, c * (r2 - 3.0*q[1]*q[1])},
				}
			},
		}
	case "harmonic":
		omega := 1.0
		if len(params) >= 1 && params[0] > 0 {
			omega = params[0]
		}
		k := omega * omega
		return VariationalHessians{
			HessT: identityHessT,
			HessV: func(_ []float64) [][]float64 {
				H := make([][]float64, d)
				for i := 0; i < d; i++ {
					H[i] = make([]float64, d)
					H[i][i] = k
				}
				return H
			},
		}
	case "henon_heiles":
		return VariationalHessians{
			HessT: identityHessT,
			HessV: func(q []float64) [][]float64 {
				q1, q2 := q[0], q[1]
				return [][]float64{
					{1.0 + 2.0*q2, 2.0 * q1},
					{2.0 * q1, 1.0 - 2.0*q2},
				}
			},
		}
	case "pendulum":
		omega2 := 1.0
		if len(params) >= 1 && params[0] > 0 {
			omega2 = params[0]
		}
		return VariationalHessians{
			HessT: identityHessT,
			HessV: func(q []float64) [][]float64 {
				return [][]float64{{omega2 * math.Cos(q[0])}}
			},
		}
	default:
		// Symmetrized central finite-difference fallback of GradT / GradV so tangent shears remain exact symplectic
		symFD := func(gradFn func([]float64) []float64) func([]float64) [][]float64 {
			return func(v []float64) [][]float64 {
				const eps = 1e-6
				raw := make([][]float64, d)
				for i := 0; i < d; i++ {
					raw[i] = make([]float64, d)
				}
				vp := append([]float64(nil), v...)
				for j := 0; j < d; j++ {
					orig := vp[j]
					vp[j] = orig + eps
					gp := gradFn(vp)
					vp[j] = orig - eps
					gm := gradFn(vp)
					vp[j] = orig
					inv := 1.0 / (2.0 * eps)
					for i := 0; i < d; i++ {
						raw[i][j] = (gp[i] - gm[i]) * inv
					}
				}
				H := make([][]float64, d)
				for i := 0; i < d; i++ {
					H[i] = make([]float64, d)
					for j := 0; j < d; j++ {
						H[i][j] = 0.5 * (raw[i][j] + raw[j][i])
					}
				}
				return H
			}
		}
		return VariationalHessians{
			HessT: symFD(model.GradT),
			HessV: symFD(model.GradV),
		}
	}
}

// stepVariationalStormerVerlet advances (q, p) and the 2d x k tangent deviation matrix W = [dQ; dP]
// by one kick-drift-kick step of size tau using exact symplectic shear updates.
func stepVariationalStormerVerlet(m HamiltonianModel, hess VariationalHessians, q, p []float64, W [][]float64, tau float64) ([]float64, []float64) {
	d := m.Dimension
	kCols := len(W[0])
	half := 0.5 * tau

	// 1. Half-kick: p <- p - (tau/2) GradV(q),  dP <- dP - (tau/2) HessV(q) * dQ
	gv0 := m.GradV(q)
	hv0 := hess.HessV(q)
	pn := make([]float64, d)
	for i := 0; i < d; i++ {
		pn[i] = p[i] - half*gv0[i]
	}
	for col := 0; col < kCols; col++ {
		for i := 0; i < d; i++ {
			var acc float64
			for j := 0; j < d; j++ {
				acc += hv0[i][j] * W[j][col]
			}
			W[d+i][col] -= half * acc
		}
	}

	// 2. Full-drift: q <- q + tau GradT(p_half),  dQ <- dQ + tau HessT(p_half) * dP
	gt := m.GradT(pn)
	ht := hess.HessT(pn)
	qn := make([]float64, d)
	for i := 0; i < d; i++ {
		qn[i] = q[i] + tau*gt[i]
	}
	for col := 0; col < kCols; col++ {
		for i := 0; i < d; i++ {
			var acc float64
			for j := 0; j < d; j++ {
				acc += ht[i][j] * W[d+j][col]
			}
			W[i][col] += tau * acc
		}
	}

	// 3. Half-kick: p <- p_half - (tau/2) GradV(q_next),  dP <- dP - (tau/2) HessV(q_next) * dQ
	gv1 := m.GradV(qn)
	hv1 := hess.HessV(qn)
	for i := 0; i < d; i++ {
		pn[i] -= half * gv1[i]
	}
	for col := 0; col < kCols; col++ {
		for i := 0; i < d; i++ {
			var acc float64
			for j := 0; j < d; j++ {
				acc += hv1[i][j] * W[j][col]
			}
			W[d+i][col] -= half * acc
		}
	}
	return qn, pn
}

func stepVariationalComposed(m HamiltonianModel, hess VariationalHessians, method string, q, p []float64, W [][]float64, h float64) ([]float64, []float64, error) {
	if !m.Separable {
		return nil, nil, fmt.Errorf("symplectic: variational tangent map requires separable Hamiltonian, got %q", m.Name)
	}
	switch method {
	case "stormer_verlet":
		qn, pn := stepVariationalStormerVerlet(m, hess, q, p, W, h)
		return qn, pn, nil
	case "yoshida4":
		qc, pc := q, p
		for _, w := range yoshida4Weights() {
			qc, pc = stepVariationalStormerVerlet(m, hess, qc, pc, W, w*h)
		}
		return qc, pc, nil
	case "yoshida6":
		qc, pc := q, p
		for _, w := range yoshida6Weights() {
			qc, pc = stepVariationalStormerVerlet(m, hess, qc, pc, W, w*h)
		}
		return qc, pc, nil
	default:
		return nil, nil, fmt.Errorf("symplectic: unsupported variational method %q", method)
	}
}

func symplecticResidualAndDet(Phi [][]float64, d int) (float64, float64, error) {
	n := 2 * d
	var frobSq float64
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			var entry float64
			for k := 0; k < d; k++ {
				entry += Phi[k][r]*Phi[d+k][c] - Phi[d+k][r]*Phi[k][c]
			}
			omegaRC := 0.0
			if r < d && c == r+d {
				omegaRC = 1.0
			} else if r >= d && c == r-d {
				omegaRC = -1.0
			}
			diff := entry - omegaRC
			frobSq += diff * diff
		}
	}
	_, det, err := solveLinearAndDet(Phi, nil)
	if err != nil {
		return 0, 0, err
	}
	return math.Sqrt(frobSq), det, nil
}

// PropagateVariationalTangentMap co-integrates canonical coordinates (q(t), p(t)) and the exact
// 2d x 2d fundamental tangent matrix Phi(t) = dz(t)/dz(0), certifying Poincaré canonical 2-form
// preservation ||Phi^T Omega Phi - Omega||_F and Liouville det(Phi) = 1.
func PropagateVariationalTangentMap(req VariationalRequest) (*VariationalResult, error) {
	if len(req.Q0) == 0 || len(req.Q0) != len(req.P0) {
		return nil, fmt.Errorf("symplectic: q0 and p0 must be non-empty and of equal length")
	}
	if req.StepSize <= 0 || math.IsNaN(req.StepSize) || math.IsInf(req.StepSize, 0) || req.Steps <= 0 {
		return nil, fmt.Errorf("symplectic: step_size and steps must be positive")
	}
	sys := req.System
	if sys == "" {
		sys = "kepler"
	}
	method := req.Method
	if method == "" {
		method = "yoshida4"
	}
	model, err := resolveBuiltinHamiltonian(IntegrateRequest{
		System: sys,
		Q0:     req.Q0,
		P0:     req.P0,
		Params: req.Params,
	})
	if err != nil {
		return nil, err
	}
	d := model.Dimension
	hess := resolveBuiltinHessians(sys, d, req.Params, model)

	n := 2 * d
	Phi := make([][]float64, n)
	for i := 0; i < n; i++ {
		Phi[i] = make([]float64, n)
		Phi[i][i] = 1.0
	}

	q := append([]float64(nil), req.Q0...)
	p := append([]float64(nil), req.P0...)
	e0 := model.Energy(q, p)
	maxDrift := 0.0

	for step := 0; step < req.Steps; step++ {
		q, p, err = stepVariationalComposed(model, hess, method, q, p, Phi, req.StepSize)
		if err != nil {
			return nil, err
		}
		if drift := math.Abs(model.Energy(q, p) - e0); drift > maxDrift {
			maxDrift = drift
		}
	}

	symRes, detPhi, err := symplecticResidualAndDet(Phi, d)
	if err != nil {
		return nil, err
	}
	var phiNormSq float64
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			phiNormSq += Phi[i][j] * Phi[i][j]
		}
	}
	normSymRes := symRes / (1.0 + phiNormSq)
	symTol := math.Max(1e-11, 1e-13*(1.0+phiNormSq))

	return &VariationalResult{
		System:                       sys,
		Method:                       method,
		DegreesOfFreedom:             d,
		Steps:                        req.Steps,
		StepSize:                     req.StepSize,
		FinalQ:                       q,
		FinalP:                       p,
		InitialEnergy:                e0,
		FinalEnergy:                  model.Energy(q, p),
		MaxEnergyDrift:               maxDrift,
		TangentMatrix:                Phi,
		SymplecticResidualFrob:       symRes,
		NormalizedSymplecticResidual: normSymRes,
		TangentDeterminant:           detPhi,
		SymplecticityVerified:        symRes <= symTol,
		LiouvilleVerified:            math.Abs(detPhi-1.0) <= symTol,
	}, nil
}

// qrOrthonormalizeColumns performs two-pass Modified Gram-Schmidt QR re-orthonormalization on
// n x n matrix W in-place and returns the positive diagonal stretching factors R_jj > 0.
func qrOrthonormalizeColumns(W [][]float64) ([]float64, error) {
	n := len(W)
	diagR := make([]float64, n)
	for col := 0; col < n; col++ {
		// Two-pass DGKS re-orthogonalization for IEEE-754 machine-precision orthogonality
		for pass := 0; pass < 2; pass++ {
			for prev := 0; prev < col; prev++ {
				dot := 0.0
				for row := 0; row < n; row++ {
					dot += W[row][prev] * W[row][col]
				}
				for row := 0; row < n; row++ {
					W[row][col] -= dot * W[row][prev]
				}
			}
		}
		normSq := 0.0
		for row := 0; row < n; row++ {
			v := W[row][col]
			normSq += v * v
		}
		norm := math.Sqrt(normSq)
		if norm <= 1e-30 || math.IsNaN(norm) || math.IsInf(norm, 0) {
			return nil, fmt.Errorf("symplectic: degenerate variational tangent basis at col %d", col)
		}
		diagR[col] = norm
		inv := 1.0 / norm
		for row := 0; row < n; row++ {
			W[row][col] *= inv
		}
	}
	return diagR, nil
}

// ComputeLyapunovSpectrum computes the full 2d Lyapunov exponent spectrum via Benettin (1980)
// periodic-QR variational tangent integration, verifying Hamiltonian pairing symmetry
// lambda_i + lambda_{2d-1-i} = 0 and Liouville zero-sum conservation sum_i lambda_i = 0.
func ComputeLyapunovSpectrum(req LyapunovRequest) (*LyapunovSpectrumResult, error) {
	if len(req.Q0) == 0 || len(req.Q0) != len(req.P0) {
		return nil, fmt.Errorf("symplectic: q0 and p0 must be non-empty and of equal length")
	}
	if req.StepSize <= 0 || math.IsNaN(req.StepSize) || math.IsInf(req.StepSize, 0) || req.Steps <= 0 {
		return nil, fmt.Errorf("symplectic: step_size and steps must be positive")
	}
	if req.WarmupSteps < 0 || req.WarmupSteps >= req.Steps {
		return nil, fmt.Errorf("symplectic: warmup_steps must be in [0, steps)")
	}
	sys := req.System
	if sys == "" {
		sys = "henon_heiles"
	}
	method := req.Method
	if method == "" {
		method = "yoshida4"
	}
	reorth := req.ReorthEvery
	if reorth <= 0 {
		reorth = 10
	}
	chaosThresh := req.ChaosThreshold
	if chaosThresh <= 0 {
		chaosThresh = 0.015
	}

	model, err := resolveBuiltinHamiltonian(IntegrateRequest{
		System: sys,
		Q0:     req.Q0,
		P0:     req.P0,
		Params: req.Params,
	})
	if err != nil {
		return nil, err
	}
	d := model.Dimension
	hess := resolveBuiltinHessians(sys, d, req.Params, model)

	n := 2 * d
	W := make([][]float64, n)
	for i := 0; i < n; i++ {
		W[i] = make([]float64, n)
		W[i][i] = 1.0
	}

	q := append([]float64(nil), req.Q0...)
	p := append([]float64(nil), req.P0...)
	e0 := model.Energy(q, p)
	maxDrift := 0.0

	logStretch := make([]float64, n)
	effSteps := 0
	qrCount := 0

	for step := 1; step <= req.Steps; step++ {
		q, p, err = stepVariationalComposed(model, hess, method, q, p, W, req.StepSize)
		if err != nil {
			return nil, err
		}
		if drift := math.Abs(model.Energy(q, p) - e0); drift > maxDrift {
			maxDrift = drift
		}
		if step > req.WarmupSteps {
			effSteps++
		}
		if step == req.WarmupSteps || step%reorth == 0 || step == req.Steps {
			diagR, qErr := qrOrthonormalizeColumns(W)
			if qErr != nil {
				return nil, qErr
			}
			if step > req.WarmupSteps {
				qrCount++
				for j := 0; j < n; j++ {
					logStretch[j] += math.Log(diagR[j])
				}
			}
		}
	}

	effTime := float64(effSteps) * req.StepSize
	exponents := make([]float64, n)
	sumExp := 0.0
	for j := 0; j < n; j++ {
		exponents[j] = logStretch[j] / effTime
		sumExp += exponents[j]
	}
	sort.Slice(exponents, func(i, j int) bool { return exponents[i] > exponents[j] })

	maxPairErr := 0.0
	for i := 0; i < d; i++ {
		pairSum := math.Abs(exponents[i] + exponents[n-1-i])
		if pairSum > maxPairErr {
			maxPairErr = pairSum
		}
	}

	maxLyap := exponents[0]
	isChaotic := maxLyap > chaosThresh
	regime := "regular_integrable"
	if isChaotic {
		regime = "chaotic"
	}

	return &LyapunovSpectrumResult{
		System:                   sys,
		Method:                   method,
		DegreesOfFreedom:         d,
		EffectiveTime:            effTime,
		Reorthonormalizations:    qrCount,
		InitialEnergy:            e0,
		MaxEnergyDrift:           maxDrift,
		Exponents:                exponents,
		MaxLyapunov:              maxLyap,
		ExponentsSum:             sumExp,
		PairingSymmetryResidual:  maxPairErr,
		Regime:                   regime,
		IsChaotic:                isChaotic,
		LiouvilleZeroSumVerified: math.Abs(sumExp) <= 1e-10,
	}, nil
}

// BuildChaoticHenonHeilesBenchmark returns initial conditions (q0, p0) on the classic E = 1/6
// Hénon-Heiles escape-threshold energy shell inside the chaotic sea.
func BuildChaoticHenonHeilesBenchmark() (q0 []float64, p0 []float64) {
	// At q = [0, 0.20]: V(0, 0.20) = 0.5*(0.04) - (0.008)/3 = 0.02 - 0.0026666666666666666
	// Choose p2 = 0.10, solve 0.5*(p1^2 + p2^2) + V = 1/6 for p1 > 0.
	q2 := 0.20
	p2 := 0.10
	v := 0.5*q2*q2 - (q2*q2*q2)/3.0
	targetE := 1.0 / 6.0
	p1 := math.Sqrt(2.0*(targetE-v) - p2*p2)
	return []float64{0.0, q2}, []float64{p1, p2}
}
