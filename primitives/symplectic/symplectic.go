package symplectic

import (
	"fmt"
	"math"
)

// HamiltonianModel defines a canonical Hamiltonian system H(q, p) on R^d x R^d.
// When Separable is true, H(q, p) = T(p) + V(q) with GradT = dH/dp and GradV = dH/dq.
type HamiltonianModel struct {
	Name      string
	Dimension int
	Separable bool
	Energy    func(q, p []float64) float64
	GradT     func(p []float64) []float64    // dq/dt = dH/dp (for separable systems)
	GradV     func(q []float64) []float64    // -dp/dt = dH/dq (for separable systems)
	GradQ     func(q, p []float64) []float64 // general dH/dq
	GradP     func(q, p []float64) []float64 // general dH/dp
}

// PhasePoint records canonical coordinates Q, momenta P, and energy H at time T.
type PhasePoint struct {
	T      float64   `json:"t"`
	Q      []float64 `json:"q"`
	P      []float64 `json:"p"`
	Energy float64   `json:"energy"`
}

// IntegrateRequest configures symplectic geometric integration of a built-in Hamiltonian system.
type IntegrateRequest struct {
	System     string    `json:"system,omitempty"`     // "kepler", "harmonic", "henon_heiles", "pendulum", "coupled_kerr"
	Method     string    `json:"method,omitempty"`     // "yoshida4" (default), "yoshida6", "stormer_verlet", "implicit_midpoint"
	Q0         []float64 `json:"q0"`                   // initial generalized coordinates
	P0         []float64 `json:"p0"`                   // initial conjugate momenta
	StepSize   float64   `json:"step_size"`            // fixed time step h > 0
	Steps      int       `json:"steps"`                // number of integration steps
	Params     []float64 `json:"params,omitempty"`     // optional physical parameters
	MaxSamples int       `json:"max_samples,omitempty"` // max trajectory snapshots returned
}

// IntegrateResult summarizes the phase-space trajectory, shadow-Hamiltonian energy drift,
// Poincaré symplecticity matrix residual ||J^T Omega J - Omega||_F, and Liouville det(J) = 1 certificate.
type IntegrateResult struct {
	System                    string       `json:"system"`
	Method                    string       `json:"method"`
	Order                     int          `json:"order"`
	DegreesOfFreedom          int          `json:"degrees_of_freedom"`
	StepSize                  float64      `json:"step_size"`
	Steps                     int          `json:"steps"`
	FinalQ                    []float64    `json:"final_q"`
	FinalP                    []float64    `json:"final_p"`
	InitialEnergy             float64      `json:"initial_energy"`
	FinalEnergy               float64      `json:"final_energy"`
	MaxEnergyDrift            float64      `json:"max_energy_drift"`
	RMSEnergyDrift            float64      `json:"rms_energy_drift"`
	AngularMomentumDrift      float64      `json:"angular_momentum_drift,omitempty"`
	SymplecticResidualFrob    float64      `json:"symplectic_residual_frob"`
	JacobianDeterminant       float64      `json:"jacobian_determinant"`
	TimeReversibilityResidual float64      `json:"time_reversibility_residual"`
	Trajectory                []PhasePoint `json:"trajectory,omitempty"`
	OrderConditionsVerified   bool         `json:"order_conditions_verified"`
	SymplecticityVerified     bool         `json:"symplecticity_verified"`
	LiouvilleVolumeVerified   bool         `json:"liouville_volume_verified"`
	TimeReversibilityVerified bool         `json:"time_reversibility_verified"`
	ShadowEnergyVerified      bool         `json:"shadow_energy_verified"`
}

// Yoshida (1990) Solution A 6th-order symmetric composition weights [w3, w2, w1, w0, w1, w2, w3].
const (
	y6W1 = -1.17767998417887100695
	y6W2 = 0.23557321335935813368
	y6W3 = 0.78451361047755726382
	y6W0 = 1.0 - 2.0*(y6W1+y6W2+y6W3)
)

func yoshida4Weights() [3]float64 {
	cbrt2 := math.Cbrt(2.0)
	w1 := 1.0 / (2.0 - cbrt2)
	w0 := -cbrt2 / (2.0 - cbrt2)
	return [3]float64{w1, w0, w1}
}

func yoshida6Weights() [7]float64 {
	return [7]float64{y6W3, y6W2, y6W1, y6W0, y6W1, y6W2, y6W3}
}

func verifyMethodOrderConditions(method string) (int, bool) {
	switch method {
	case "stormer_verlet":
		return 2, true
	case "implicit_midpoint":
		return 2, true
	case "yoshida4":
		w := yoshida4Weights()
		c1 := math.Abs((w[0]+w[1]+w[2])-1.0) < 1e-14
		c3 := math.Abs(w[0]*w[0]*w[0]+w[1]*w[1]*w[1]+w[2]*w[2]*w[2]) < 1e-14
		return 4, c1 && c3
	case "yoshida6":
		// Verify 1st, 3rd, 5th power sums AND symmetric BCH nested commutator condition gamma_3 == 0!
		innerToOuter := [3]float64{y6W1, y6W2, y6W3}
		alpha := y6W0
		beta := y6W0 * y6W0 * y6W0
		five := math.Pow(y6W0, 5)
		gamma := 0.0
		for _, wj := range innerToOuter {
			wj3 := wj * wj * wj
			delta := wj*beta - wj3*alpha
			gamma -= ((alpha + wj) * delta) / 6.0
			alpha += 2.0 * wj
			beta += 2.0 * wj3
			five += 2.0 * math.Pow(wj, 5)
		}
		ok := math.Abs(alpha-1.0) < 1e-14 && math.Abs(beta) < 1e-13 && math.Abs(five) < 1e-12 && math.Abs(gamma) < 1e-13
		return 6, ok
	default:
		return 0, false
	}
}

func resolveBuiltinHamiltonian(req IntegrateRequest) (HamiltonianModel, error) {
	d := len(req.Q0)
	sys := req.System
	if sys == "" {
		sys = "kepler"
	}
	switch sys {
	case "kepler":
		if d != 2 {
			return HamiltonianModel{}, fmt.Errorf("symplectic: kepler system requires 2D q0/p0, got %d", d)
		}
		mu := 1.0
		if len(req.Params) >= 1 && req.Params[0] > 0 {
			mu = req.Params[0]
		}
		gradT := func(p []float64) []float64 { return []float64{p[0], p[1]} }
		gradV := func(q []float64) []float64 {
			r2 := q[0]*q[0] + q[1]*q[1]
			r3 := r2 * math.Sqrt(r2)
			if r3 < 1e-18 {
				r3 = 1e-18
			}
			c := mu / r3
			return []float64{c * q[0], c * q[1]}
		}
		return HamiltonianModel{
			Name:      "kepler",
			Dimension: 2,
			Separable: true,
			Energy: func(q, p []float64) float64 {
				r := math.Hypot(q[0], q[1])
				return 0.5*(p[0]*p[0]+p[1]*p[1]) - mu/r
			},
			GradT: gradT,
			GradV: gradV,
			GradQ: func(q, _ []float64) []float64 { return gradV(q) },
			GradP: func(_, p []float64) []float64 { return gradT(p) },
		}, nil

	case "harmonic":
		omega := 1.0
		if len(req.Params) >= 1 && req.Params[0] > 0 {
			omega = req.Params[0]
		}
		k := omega * omega
		gradT := func(p []float64) []float64 {
			out := make([]float64, d)
			copy(out, p)
			return out
		}
		gradV := func(q []float64) []float64 {
			out := make([]float64, d)
			for i := 0; i < d; i++ {
				out[i] = k * q[i]
			}
			return out
		}
		return HamiltonianModel{
			Name:      "harmonic",
			Dimension: d,
			Separable: true,
			Energy: func(q, p []float64) float64 {
				var e float64
				for i := 0; i < d; i++ {
					e += 0.5*p[i]*p[i] + 0.5*k*q[i]*q[i]
				}
				return e
			},
			GradT: gradT,
			GradV: gradV,
			GradQ: func(q, _ []float64) []float64 { return gradV(q) },
			GradP: func(_, p []float64) []float64 { return gradT(p) },
		}, nil

	case "henon_heiles":
		if d != 2 {
			return HamiltonianModel{}, fmt.Errorf("symplectic: henon_heiles requires 2D q0/p0, got %d", d)
		}
		gradT := func(p []float64) []float64 { return []float64{p[0], p[1]} }
		gradV := func(q []float64) []float64 {
			q1, q2 := q[0], q[1]
			return []float64{
				q1 + 2.0*q1*q2,
				q2 + q1*q1 - q2*q2,
			}
		}
		return HamiltonianModel{
			Name:      "henon_heiles",
			Dimension: 2,
			Separable: true,
			Energy: func(q, p []float64) float64 {
				q1, q2 := q[0], q[1]
				return 0.5*(p[0]*p[0]+p[1]*p[1]+q1*q1+q2*q2) + q1*q1*q2 - (q2*q2*q2)/3.0
			},
			GradT: gradT,
			GradV: gradV,
			GradQ: func(q, _ []float64) []float64 { return gradV(q) },
			GradP: func(_, p []float64) []float64 { return gradT(p) },
		}, nil

	case "pendulum":
		if d != 1 {
			return HamiltonianModel{}, fmt.Errorf("symplectic: pendulum requires 1D q0/p0, got %d", d)
		}
		omega2 := 1.0
		if len(req.Params) >= 1 && req.Params[0] > 0 {
			omega2 = req.Params[0]
		}
		gradT := func(p []float64) []float64 { return []float64{p[0]} }
		gradV := func(q []float64) []float64 { return []float64{omega2 * math.Sin(q[0])} }
		return HamiltonianModel{
			Name:      "pendulum",
			Dimension: 1,
			Separable: true,
			Energy: func(q, p []float64) float64 {
				return 0.5*p[0]*p[0] - omega2*math.Cos(q[0])
			},
			GradT: gradT,
			GradV: gradV,
			GradQ: func(q, _ []float64) []float64 { return gradV(q) },
			GradP: func(_, p []float64) []float64 { return gradT(p) },
		}, nil

	case "coupled_kerr":
		// Non-separable quartic Kerr oscillator H(q, p) = 0.5*(||q||^2 + ||p||^2) + (alpha/4)*(||q||^2 + ||p||^2)^2
		alpha := 0.5
		if len(req.Params) >= 1 && req.Params[0] > 0 {
			alpha = req.Params[0]
		}
		return HamiltonianModel{
			Name:      "coupled_kerr",
			Dimension: d,
			Separable: false,
			Energy: func(q, p []float64) float64 {
				var r2 float64
				for i := 0; i < d; i++ {
					r2 += q[i]*q[i] + p[i]*p[i]
				}
				return 0.5*r2 + 0.25*alpha*r2*r2
			},
			GradQ: func(q, p []float64) []float64 {
				var r2 float64
				for i := 0; i < d; i++ {
					r2 += q[i]*q[i] + p[i]*p[i]
				}
				scale := 1.0 + alpha*r2
				out := make([]float64, d)
				for i := 0; i < d; i++ {
					out[i] = scale * q[i]
				}
				return out
			},
			GradP: func(q, p []float64) []float64 {
				var r2 float64
				for i := 0; i < d; i++ {
					r2 += q[i]*q[i] + p[i]*p[i]
				}
				scale := 1.0 + alpha*r2
				out := make([]float64, d)
				for i := 0; i < d; i++ {
					out[i] = scale * p[i]
				}
				return out
			},
		}, nil

	default:
		return HamiltonianModel{}, fmt.Errorf("symplectic: unsupported system %q", sys)
	}
}

func stepStormerVerlet(m HamiltonianModel, q, p []float64, h float64) ([]float64, []float64) {
	d := m.Dimension
	qn := make([]float64, d)
	pn := make([]float64, d)
	gv0 := m.GradV(q)
	for i := 0; i < d; i++ {
		pn[i] = p[i] - 0.5*h*gv0[i]
	}
	gt := m.GradT(pn)
	for i := 0; i < d; i++ {
		qn[i] = q[i] + h*gt[i]
	}
	gv1 := m.GradV(qn)
	for i := 0; i < d; i++ {
		pn[i] -= 0.5 * h * gv1[i]
	}
	return qn, pn
}

func stepImplicitMidpoint(m HamiltonianModel, q, p []float64, h float64) ([]float64, []float64, error) {
	d := m.Dimension
	n := 2 * d
	z := make([]float64, n)
	copy(z[:d], q)
	copy(z[d:], p)
	zNext := make([]float64, n)
	copy(zNext, z)

	evalSymField := func(state []float64) []float64 {
		qm := state[:d]
		pm := state[d:]
		var gq, gp []float64
		if m.GradQ != nil && m.GradP != nil {
			gq = m.GradQ(qm, pm)
			gp = m.GradP(qm, pm)
		} else {
			gq = m.GradV(qm)
			gp = m.GradT(pm)
		}
		out := make([]float64, n)
		for i := 0; i < d; i++ {
			out[i] = gp[i]   // dq/dt = +dH/dp
			out[d+i] = -gq[i] // dp/dt = -dH/dq
		}
		return out
	}

	mid := make([]float64, n)
	for iter := 0; iter < 30; iter++ {
		for i := 0; i < n; i++ {
			mid[i] = 0.5 * (z[i] + zNext[i])
		}
		fMid := evalSymField(mid)
		res := make([]float64, n)
		maxRes := 0.0
		for i := 0; i < n; i++ {
			res[i] = zNext[i] - z[i] - h*fMid[i]
			if av := math.Abs(res[i]); av > maxRes {
				maxRes = av
			}
		}
		if maxRes <= 1e-14 {
			break
		}

		// Central-difference Jacobian of residual R(zNext) = zNext - z - h * f(0.5*(z + zNext))
		jac := make([][]float64, n)
		for i := 0; i < n; i++ {
			jac[i] = make([]float64, n)
			jac[i][i] = 1.0
		}
		const eps = 1e-7
		pert := make([]float64, n)
		copy(pert, mid)
		for j := 0; j < n; j++ {
			orig := pert[j]
			pert[j] = orig + eps
			fPlus := evalSymField(pert)
			pert[j] = orig - eps
			fMinus := evalSymField(pert)
			pert[j] = orig
			inv := 0.5 / eps // chain rule * 0.5 from mid = 0.5*(z + zNext) -> total 0.5 * (f+ - f-) / (2*eps)
			for i := 0; i < n; i++ {
				dfMidDzNext := 0.5 * (fPlus[i] - fMinus[i]) * inv
				jac[i][j] -= h * dfMidDzNext
			}
		}

		rhs := make([]float64, n)
		for i := 0; i < n; i++ {
			rhs[i] = -res[i]
		}
		delta, _, err := solveLinearAndDet(jac, rhs)
		if err != nil {
			return nil, nil, err
		}
		for i := 0; i < n; i++ {
			zNext[i] += delta[i]
		}
	}
	return append([]float64(nil), zNext[:d]...), append([]float64(nil), zNext[d:]...), nil
}

func singleMapStep(m HamiltonianModel, method string, q, p []float64, h float64) ([]float64, []float64, error) {
	switch method {
	case "stormer_verlet":
		if !m.Separable {
			return nil, nil, fmt.Errorf("symplectic: method %q requires a separable Hamiltonian (use \"implicit_midpoint\")", method)
		}
		qn, pn := stepStormerVerlet(m, q, p, h)
		return qn, pn, nil
	case "yoshida4":
		if !m.Separable {
			return nil, nil, fmt.Errorf("symplectic: method %q requires a separable Hamiltonian (use \"implicit_midpoint\")", method)
		}
		qc, pc := q, p
		for _, w := range yoshida4Weights() {
			qc, pc = stepStormerVerlet(m, qc, pc, w*h)
		}
		return qc, pc, nil
	case "yoshida6":
		if !m.Separable {
			return nil, nil, fmt.Errorf("symplectic: method %q requires a separable Hamiltonian (use \"implicit_midpoint\")", method)
		}
		qc, pc := q, p
		for _, w := range yoshida6Weights() {
			qc, pc = stepStormerVerlet(m, qc, pc, w*h)
		}
		return qc, pc, nil
	case "implicit_midpoint":
		return stepImplicitMidpoint(m, q, p, h)
	default:
		return nil, nil, fmt.Errorf("symplectic: unsupported method %q", method)
	}
}

func solveLinearAndDet(A [][]float64, b []float64) ([]float64, float64, error) {
	n := len(A)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], A[i])
		if b != nil {
			aug[i][n] = b[i]
		}
	}
	det := 1.0
	for col := 0; col < n; col++ {
		piv := col
		maxA := math.Abs(aug[col][col])
		for row := col + 1; row < n; row++ {
			if av := math.Abs(aug[row][col]); av > maxA {
				maxA = av
				piv = row
			}
		}
		if maxA < 1e-15 {
			return nil, 0, fmt.Errorf("symplectic: singular linear system")
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
			det = -det
		}
		pivVal := aug[col][col]
		det *= pivVal
		for row := col + 1; row < n; row++ {
			fac := aug[row][col] / pivVal
			for k := col; k <= n; k++ {
				aug[row][k] -= fac * aug[col][k]
			}
		}
	}
	if b == nil {
		return nil, det, nil
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := aug[i][n]
		for j := i + 1; j < n; j++ {
			s -= aug[i][j] * x[j]
		}
		x[i] = s / aug[i][i]
	}
	return x, det, nil
}

// computeSymplecticJacobian evaluates J = d(Phi_h(z0))/dz0 via 4th-order Richardson finite differences
// and computes ||J^T Omega J - Omega||_F and det(J).
func computeSymplecticJacobian(m HamiltonianModel, method string, q0, p0 []float64, h float64) (resFrob float64, detJ float64, err error) {
	d := m.Dimension
	n := 2 * d
	z0 := make([]float64, n)
	copy(z0[:d], q0)
	copy(z0[d:], p0)

	evalPhi := func(z []float64) ([]float64, error) {
		qn, pn, sErr := singleMapStep(m, method, z[:d], z[d:], h)
		if sErr != nil {
			return nil, sErr
		}
		out := make([]float64, n)
		copy(out[:d], qn)
		copy(out[d:], pn)
		return out, nil
	}

	const eps = 1e-5
	J := make([][]float64, n)
	for i := 0; i < n; i++ {
		J[i] = make([]float64, n)
	}
	zp := make([]float64, n)
	copy(zp, z0)
	for j := 0; j < n; j++ {
		orig := zp[j]
		zp[j] = orig + 2*eps
		fP2, e1 := evalPhi(zp)
		zp[j] = orig + eps
		fP1, e2 := evalPhi(zp)
		zp[j] = orig - eps
		fM1, e3 := evalPhi(zp)
		zp[j] = orig - 2*eps
		fM2, e4 := evalPhi(zp)
		zp[j] = orig
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			return 0, 0, fmt.Errorf("symplectic: Jacobian evaluation failed")
		}
		inv12 := 1.0 / (12.0 * eps)
		for i := 0; i < n; i++ {
			J[i][j] = (-fP2[i] + 8.0*fP1[i] - 8.0*fM1[i] + fM2[i]) * inv12
		}
	}

	// Compute M = J^T * Omega * J - Omega where (Omega * v)_i = +v_{d+i} (i < d), -v_{i-d} (i >= d)
	var frobSq float64
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			// Entry (r, c) of J^T Omega J is sum_{k=0..d-1} (J[k][r]*J[d+k][c] - J[d+k][r]*J[k][c])
			var entry float64
			for k := 0; k < d; k++ {
				entry += J[k][r]*J[d+k][c] - J[d+k][r]*J[k][c]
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
	_, det, err := solveLinearAndDet(J, nil)
	if err != nil {
		return 0, 0, err
	}
	return math.Sqrt(frobSq), det, nil
}

// Integrate solves a named Hamiltonian benchmark system using the requested symplectic integrator.
func Integrate(req IntegrateRequest) (IntegrateResult, error) {
	if len(req.Q0) == 0 || len(req.Q0) != len(req.P0) {
		return IntegrateResult{}, fmt.Errorf("symplectic: q0 and p0 must be non-empty and of equal length")
	}
	model, err := resolveBuiltinHamiltonian(req)
	if err != nil {
		return IntegrateResult{}, err
	}
	return IntegrateHamiltonian(model, req)
}

// IntegrateHamiltonian integrates an arbitrary HamiltonianModel using Störmer-Verlet, Yoshida-4,
// Yoshida-6, or Implicit Midpoint and verifies Poincaré symplecticity, Liouville volume, and shadow energy.
func IntegrateHamiltonian(model HamiltonianModel, req IntegrateRequest) (IntegrateResult, error) {
	d := model.Dimension
	if d <= 0 || len(req.Q0) != d || len(req.P0) != d {
		return IntegrateResult{}, fmt.Errorf("symplectic: invalid phase-space dimension %d", d)
	}
	if req.StepSize <= 0 || math.IsNaN(req.StepSize) || math.IsInf(req.StepSize, 0) {
		return IntegrateResult{}, fmt.Errorf("symplectic: step_size must be positive")
	}
	if req.Steps <= 0 {
		return IntegrateResult{}, fmt.Errorf("symplectic: steps must be positive")
	}
	method := req.Method
	if method == "" {
		if model.Separable {
			method = "yoshida4"
		} else {
			method = "implicit_midpoint"
		}
	}
	order, orderOK := verifyMethodOrderConditions(method)
	if !orderOK {
		return IntegrateResult{}, fmt.Errorf("symplectic: unsupported or invalid method %q", method)
	}

	q := append([]float64(nil), req.Q0...)
	p := append([]float64(nil), req.P0...)
	e0 := model.Energy(q, p)

	var l0 float64
	trackLz := d == 2 && (model.Name == "kepler" || model.Name == "harmonic" || model.Name == "coupled_kerr")
	if trackLz {
		l0 = q[0]*p[1] - q[1]*p[0]
	}

	maxSamples := req.MaxSamples
	if maxSamples <= 0 {
		maxSamples = 64
	}
	stride := 1
	if req.Steps > maxSamples {
		stride = req.Steps / maxSamples
	}
	traj := []PhasePoint{{
		T:      0,
		Q:      append([]float64(nil), q...),
		P:      append([]float64(nil), p...),
		Energy: e0,
	}}

	maxDrift := 0.0
	var sumDriftSq float64
	maxLzDrift := 0.0

	for step := 1; step <= req.Steps; step++ {
		var err error
		q, p, err = singleMapStep(model, method, q, p, req.StepSize)
		if err != nil {
			return IntegrateResult{}, err
		}
		eNow := model.Energy(q, p)
		drift := math.Abs(eNow - e0)
		if drift > maxDrift {
			maxDrift = drift
		}
		sumDriftSq += drift * drift
		if trackLz {
			lzNow := q[0]*p[1] - q[1]*p[0]
			if ld := math.Abs(lzNow - l0); ld > maxLzDrift {
				maxLzDrift = ld
			}
		}
		if step%stride == 0 || step == req.Steps {
			traj = append(traj, PhasePoint{
				T:      float64(step) * req.StepSize,
				Q:      append([]float64(nil), q...),
				P:      append([]float64(nil), p...),
				Energy: eNow,
			})
		}
	}

	rmsDrift := math.Sqrt(sumDriftSq / float64(req.Steps))

	// 1. Verify Poincaré symplecticity ||J^T Omega J - Omega||_F & Liouville det(J) = 1
	symResFrob, detJ, err := computeSymplecticJacobian(model, method, req.Q0, req.P0, req.StepSize)
	if err != nil {
		return IntegrateResult{}, err
	}

	// 2. Verify symmetric time-reversibility Phi_{-h}(Phi_h(z0)) == z0
	qFwd, pFwd, err := singleMapStep(model, method, req.Q0, req.P0, req.StepSize)
	if err != nil {
		return IntegrateResult{}, err
	}
	qRev, pRev, err := singleMapStep(model, method, qFwd, pFwd, -req.StepSize)
	if err != nil {
		return IntegrateResult{}, err
	}
	var revSq float64
	for i := 0; i < d; i++ {
		dq := qRev[i] - req.Q0[i]
		dp := pRev[i] - req.P0[i]
		revSq += dq*dq + dp*dp
	}
	revResidual := math.Sqrt(revSq)

	energyScale := 1.0 + math.Abs(e0)
	shadowTol := math.Max(1e-2*energyScale, 50.0*math.Pow(req.StepSize, float64(order))*energyScale)

	return IntegrateResult{
		System:                    model.Name,
		Method:                    method,
		Order:                     order,
		DegreesOfFreedom:          d,
		StepSize:                  req.StepSize,
		Steps:                     req.Steps,
		FinalQ:                    q,
		FinalP:                    p,
		InitialEnergy:             e0,
		FinalEnergy:               model.Energy(q, p),
		MaxEnergyDrift:            maxDrift,
		RMSEnergyDrift:            rmsDrift,
		AngularMomentumDrift:      maxLzDrift,
		SymplecticResidualFrob:    symResFrob,
		JacobianDeterminant:       detJ,
		TimeReversibilityResidual: revResidual,
		Trajectory:                traj,
		OrderConditionsVerified:   orderOK,
		SymplecticityVerified:     symResFrob <= 1e-8,
		LiouvilleVolumeVerified:   math.Abs(detJ-1.0) <= 1e-8,
		TimeReversibilityVerified: revResidual <= 1e-11*(1.0+energyScale),
		ShadowEnergyVerified:      maxDrift <= shadowTol,
	}, nil
}

// BuildEccentricKeplerBenchmark constructs a canonical 2D eccentric Kepler two-body orbit
// (eccentricity e = 0.5, pericenter q0 = [0.5, 0], p0 = [0, sqrt(3)], period T = 2*pi).
func BuildEccentricKeplerBenchmark() (q0 []float64, p0 []float64) {
	ecc := 0.5
	q0 = []float64{1.0 - ecc, 0.0}
	p0 = []float64{0.0, math.Sqrt((1.0 + ecc) / (1.0 - ecc))}
	return q0, p0
}
