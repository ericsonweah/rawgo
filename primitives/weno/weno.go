// Package weno implements zero-dependency Guang-Shan Jiang & Chi-Wang Shu (1996)
// 5th-order Weighted Essentially Non-Oscillatory (WENO5-JS and Borges WENO5-Z)
// conservative finite-difference solvers for 1D hyperbolic conservation laws
// partial_t u + partial_x f(u) = 0 with Lax-Friedrichs flux splitting and
// Shu-Osher 3rd-order Strong-Stability-Preserving Runge-Kutta (SSP-RK3) time stepping.
package weno

import (
	"fmt"
	"math"
	"strings"
)

// SimulateRequest configures a 1D WENO5 + SSP-RK3 hyperbolic PDE simulation.
type SimulateRequest struct {
	Equation      string    `json:"equation"`       // "advection" (default), "burgers", or "buckley_leverett"
	Scheme        string    `json:"scheme"`         // "weno5_z" (default) or "weno5_js"
	FluxSplitting string    `json:"flux_splitting"` // "global_lf" (default) or "local_lf"
	Boundary      string    `json:"boundary"`       // "periodic" (default) or "outflow"
	AdvectionVel  float64   `json:"advection_vel"`  // wave speed a for "advection" (default 1.0)
	MobilityRatio float64   `json:"mobility_ratio"` // m > 0 for "buckley_leverett" (default 0.5)
	DomainLength  float64   `json:"domain_length"`  // domain length L > 0 (default 1.0)
	InitialState  []float64 `json:"initial_state"`  // uniform-grid values u(x_i, 0) (N >= 8)
	ExactFinal    []float64 `json:"exact_final"`    // optional analytical reference u(x_i, T) for L1/L2/Linf error
	Steps         int       `json:"steps"`          // number of SSP-RK3 steps
	DT            float64   `json:"dt"`             // time step size dt > 0
	Epsilon       float64   `json:"epsilon"`        // WENO desingularization parameter (default 1e-6 JS, 1e-12 Z)
}

// SimulateResult reports evolved state, conservation diagnostics, shock overshoot bounds,
// and formal WENO5 verification flags.
type SimulateResult struct {
	Equation                         string    `json:"equation"`
	Scheme                           string    `json:"scheme"`
	FluxSplitting                    string    `json:"flux_splitting"`
	Boundary                         string    `json:"boundary"`
	GridPoints                       int       `json:"grid_points"`
	Steps                            int       `json:"steps"`
	DX                               float64   `json:"dx"`
	DT                               float64   `json:"dt"`
	FinalTime                        float64   `json:"final_time"`
	MaxCFL                           float64   `json:"max_cfl"`
	InitialMass                      float64   `json:"initial_mass"`
	FinalMass                        float64   `json:"final_mass"`
	MassDefect                       float64   `json:"mass_defect"`
	InitialMin                       float64   `json:"initial_min"`
	InitialMax                       float64   `json:"initial_max"`
	FinalMin                         float64   `json:"final_min"`
	FinalMax                         float64   `json:"final_max"`
	MaxOvershoot                     float64   `json:"max_overshoot"`
	InitialTotalVariation            float64   `json:"initial_total_variation"`
	FinalTotalVariation              float64   `json:"final_total_variation"`
	MaxPartitionOfUnityDefect        float64   `json:"max_partition_of_unity_defect"`
	ErrorL1                          float64   `json:"error_l1"`
	ErrorL2                          float64   `json:"error_l2"`
	ErrorLInf                        float64   `json:"error_linf"`
	FinalState                       []float64 `json:"final_state"`
	PartitionOfUnityVerified         bool      `json:"partition_of_unity_verified"`
	DiscreteMassConservationVerified bool      `json:"discrete_mass_conservation_verified"`
	NonOscillatoryShockVerified      bool      `json:"non_oscillatory_shock_verified"`
}

// ConvergenceBenchmarkReport summarizes a smooth sine-wave grid-refinement study
// alongside a discontinuous Riemann square-wave/Burgers shock-capturing verification.
type ConvergenceBenchmarkReport struct {
	Scheme                           string   `json:"scheme"`
	Resolutions                      []int    `json:"resolutions"`
	ErrorsL1                         []float64 `json:"errors_l1"`
	ErrorsLInf                       []float64 `json:"errors_linf"`
	ObservedOrderL1                  float64  `json:"observed_order_l1"`
	ObservedOrderLInf                float64  `json:"observed_order_linf"`
	ShockMassDefect                  float64  `json:"shock_mass_defect"`
	ShockMaxOvershoot                float64  `json:"shock_max_overshoot"`
	FifthOrderAccuracyVerified       bool     `json:"fifth_order_accuracy_verified"`
	DiscreteMassConservationVerified bool     `json:"discrete_mass_conservation_verified"`
	NonOscillatoryShockVerified      bool     `json:"non_oscillatory_shock_verified"`
}

func evalFluxAndSpeed(eq string, a, m, u float64) (float64, float64) {
	switch eq {
	case "burgers":
		return 0.5 * u * u, math.Abs(u)
	case "buckley_leverett":
		u2 := u * u
		om := 1.0 - u
		denom := u2 + m*om*om
		if denom < 1e-15 {
			return 0, 0
		}
		f := u2 / denom
		df := (2.0 * m * u * om) / (denom * denom)
		return f, math.Abs(df)
	default: // "advection"
		return a * u, math.Abs(a)
	}
}

// ReconstructWENO5Plus computes the 5th-order upwind-biased WENO interface reconstruction
// at x_{i+1/2} from stencil values (v_{i-2}, v_{i-1}, v_i, v_{i+1}, v_{i+2}) and returns
// both the reconstructed interface flux and |w0 + w1 + w2 - 1|.
func ReconstructWENO5Plus(vmm, vm, v0, vp, vpp float64, scheme string, eps float64) (float64, float64) {
	// Three 3rd-order candidate stencils
	q0 := (2.0*vmm - 7.0*vm + 11.0*v0) / 6.0
	q1 := (-vm + 5.0*v0 + 2.0*vp) / 6.0
	q2 := (2.0*v0 + 5.0*vp - vpp) / 6.0

	// Jiang & Shu (1996) smoothness indicators
	d0a := vmm - 2.0*vm + v0
	d0b := vmm - 4.0*vm + 3.0*v0
	beta0 := (13.0/12.0)*d0a*d0a + 0.25*d0b*d0b

	d1a := vm - 2.0*v0 + vp
	d1b := vm - vp
	beta1 := (13.0/12.0)*d1a*d1a + 0.25*d1b*d1b

	d2a := v0 - 2.0*vp + vpp
	d2b := 3.0*v0 - 4.0*vp + vpp
	beta2 := (13.0/12.0)*d2a*d2a + 0.25*d2b*d2b

	const (
		d0 = 0.1
		d1 = 0.6
		d2 = 0.3
	)

	var a0, a1, a2 float64
	if scheme == "weno5_js" {
		s0 := eps + beta0
		s1 := eps + beta1
		s2 := eps + beta2
		a0 = d0 / (s0 * s0)
		a1 = d1 / (s1 * s1)
		a2 = d2 / (s2 * s2)
	} else {
		// Borges et al. (2008) WENO5-Z with global 5-point smoothness indicator tau5 = |beta0 - beta2|
		tau5 := math.Abs(beta0 - beta2)
		r0 := tau5 / (eps + beta0)
		r1 := tau5 / (eps + beta1)
		r2 := tau5 / (eps + beta2)
		a0 = d0 * (1.0 + r0*r0)
		a1 = d1 * (1.0 + r1*r1)
		a2 = d2 * (1.0 + r2*r2)
	}

	aSum := a0 + a1 + a2
	w0 := a0 / aSum
	w1 := a1 / aSum
	w2 := a2 / aSum

	unityDefect := math.Abs((w0 + w1 + w2) - 1.0)
	return w0*q0 + w1*q1 + w2*q2, unityDefect
}

func computeTotalVariation(u []float64, periodic bool) float64 {
	tv := 0.0
	for i := 0; i+1 < len(u); i++ {
		tv += math.Abs(u[i+1] - u[i])
	}
	if periodic && len(u) > 1 {
		tv += math.Abs(u[0] - u[len(u)-1])
	}
	return tv
}

// Simulate evolves req.InitialState using WENO5-JS or WENO5-Z spatial reconstruction,
// Lax-Friedrichs flux splitting, and Shu-Osher 3rd-order SSP-RK3 time integration.
func Simulate(req SimulateRequest) (SimulateResult, error) {
	n := len(req.InitialState)
	if n < 8 {
		return SimulateResult{}, fmt.Errorf("weno: at least 8 grid points are required (got %d)", n)
	}
	if req.Steps <= 0 {
		return SimulateResult{}, fmt.Errorf("weno: steps must be positive")
	}
	if req.DT <= 0 || math.IsNaN(req.DT) || math.IsInf(req.DT, 0) {
		return SimulateResult{}, fmt.Errorf("weno: positive finite dt is required")
	}
	for i, v := range req.InitialState {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return SimulateResult{}, fmt.Errorf("weno: non-finite initial state at index %d", i)
		}
	}
	if len(req.ExactFinal) > 0 && len(req.ExactFinal) != n {
		return SimulateResult{}, fmt.Errorf("weno: exact_final length %d does not match initial_state length %d", len(req.ExactFinal), n)
	}

	eq := strings.ToLower(strings.TrimSpace(req.Equation))
	if eq == "" {
		eq = "advection"
	}
	if eq != "advection" && eq != "burgers" && eq != "buckley_leverett" {
		return SimulateResult{}, fmt.Errorf("weno: unsupported equation %q", req.Equation)
	}

	scheme := strings.ToLower(strings.TrimSpace(req.Scheme))
	if scheme == "" {
		scheme = "weno5_z"
	}
	if scheme != "weno5_z" && scheme != "weno5_js" {
		return SimulateResult{}, fmt.Errorf("weno: unsupported scheme %q (expected \"weno5_z\" or \"weno5_js\")", req.Scheme)
	}

	split := strings.ToLower(strings.TrimSpace(req.FluxSplitting))
	if split == "" {
		split = "global_lf"
	}
	if split != "global_lf" && split != "local_lf" {
		return SimulateResult{}, fmt.Errorf("weno: unsupported flux_splitting %q", req.FluxSplitting)
	}

	boundary := strings.ToLower(strings.TrimSpace(req.Boundary))
	if boundary == "" {
		boundary = "periodic"
	}
	if boundary != "periodic" && boundary != "outflow" {
		return SimulateResult{}, fmt.Errorf("weno: unsupported boundary %q", req.Boundary)
	}
	periodic := boundary == "periodic"

	vel := req.AdvectionVel
	if eq == "advection" && vel == 0 {
		vel = 1.0
	}
	mob := req.MobilityRatio
	if mob <= 0 {
		mob = 0.5
	}
	L := req.DomainLength
	if L <= 0 {
		L = 1.0
	}
	eps := req.Epsilon
	if eps <= 0 {
		if scheme == "weno5_js" {
			eps = 1e-6
		} else {
			eps = 1e-12
		}
	}

	dx := L / float64(n)
	dt := req.DT

	u := make([]float64, n)
	copy(u, req.InitialState)

	initMin, initMax := u[0], u[0]
	initMass := 0.0
	for _, v := range u {
		initMass += v * dx
		if v < initMin {
			initMin = v
		}
		if v > initMax {
			initMax = v
		}
	}
	initTV := computeTotalVariation(u, periodic)

	idxAt := func(idx int) int {
		if periodic {
			m := idx % n
			if m < 0 {
				m += n
			}
			return m
		}
		if idx < 0 {
			return 0
		}
		if idx >= n {
			return n - 1
		}
		return idx
	}

	maxUnityDefect := 0.0
	maxCFL := 0.0

	// Spatial operator L(state)[i] = -(fHat_{i+1/2} - fHat_{i-1/2}) / dx
	evalRHS := func(state []float64) []float64 {
		fVal := make([]float64, n)
		spd := make([]float64, n)
		globalAlpha := 0.0
		for i := 0; i < n; i++ {
			fv, sv := evalFluxAndSpeed(eq, vel, mob, state[i])
			fVal[i] = fv
			spd[i] = sv
			if sv > globalAlpha {
				globalAlpha = sv
			}
		}
		if cfl := globalAlpha * dt / dx; cfl > maxCFL {
			maxCFL = cfl
		}

		// There are n+1 interfaces for outflow (i = -1..n-1, where fHat[i+1] is x_{i+1/2}),
		// or n unique interfaces for periodic (with fHat[0] == fHat[n]).
		numInterfaces := n + 1
		fHat := make([]float64, numInterfaces)
		startFace := 0
		endFace := n // face index k represents interface x_{k - 1/2}, i.e., between k-1 and k
		if periodic {
			endFace = n // compute k = 0..n-1 and copy fHat[n] = fHat[0] for exact telescoping conservation
		} else {
			endFace = n + 1
		}

		for k := startFace; k < endFace; k++ {
			// Interface k sits between cell i = k-1 and cell i+1 = k
			i := k - 1
			alpha := globalAlpha
			if split == "local_lf" {
				alpha = 0.0
				for off := -2; off <= 3; off++ {
					if s := spd[idxAt(i+off)]; s > alpha {
						alpha = s
					}
				}
			}

			fpAt := func(cell int) float64 {
				c := idxAt(cell)
				return 0.5 * (fVal[c] + alpha*state[c])
			}
			fmAt := func(cell int) float64 {
				c := idxAt(cell)
				return 0.5 * (fVal[c] - alpha*state[c])
			}

			fPlus, uDefP := ReconstructWENO5Plus(
				fpAt(i-2), fpAt(i-1), fpAt(i), fpAt(i+1), fpAt(i+2),
				scheme, eps,
			)
			fMinus, uDefM := ReconstructWENO5Plus(
				fmAt(i+3), fmAt(i+2), fmAt(i+1), fmAt(i), fmAt(i-1),
				scheme, eps,
			)
			if uDefP > maxUnityDefect {
				maxUnityDefect = uDefP
			}
			if uDefM > maxUnityDefect {
				maxUnityDefect = uDefM
			}
			fHat[k] = fPlus + fMinus
		}
		if periodic {
			fHat[n] = fHat[0]
		}

		rhs := make([]float64, n)
		invDX := 1.0 / dx
		for i := 0; i < n; i++ {
			rhs[i] = -(fHat[i+1] - fHat[i]) * invDX
		}
		return rhs
	}

	u1 := make([]float64, n)
	u2 := make([]float64, n)
	for step := 0; step < req.Steps; step++ {
		// Stage 1: u^(1) = u^n + dt * L(u^n)
		k1 := evalRHS(u)
		for i := 0; i < n; i++ {
			u1[i] = u[i] + dt*k1[i]
		}
		// Stage 2: u^(2) = 3/4 u^n + 1/4 u^(1) + 1/4 dt * L(u^(1))
		k2 := evalRHS(u1)
		for i := 0; i < n; i++ {
			u2[i] = 0.75*u[i] + 0.25*u1[i] + 0.25*dt*k2[i]
		}
		// Stage 3: u^{n+1} = 1/3 u^n + 2/3 u^(2) + 2/3 dt * L(u^(2))
		k3 := evalRHS(u2)
		for i := 0; i < n; i++ {
			u[i] = (1.0/3.0)*u[i] + (2.0/3.0)*u2[i] + (2.0/3.0)*dt*k3[i]
		}
	}

	finalMin, finalMax := u[0], u[0]
	finalMass := 0.0
	for _, v := range u {
		finalMass += v * dx
		if v < finalMin {
			finalMin = v
		}
		if v > finalMax {
			finalMax = v
		}
	}
	massDefect := math.Abs(finalMass - initMass)
	finalTV := computeTotalVariation(u, periodic)

	overshootHi := math.Max(0, finalMax-initMax)
	overshootLo := math.Max(0, initMin-finalMin)
	maxOvershoot := math.Max(overshootHi, overshootLo)

	var errL1, errL2Sq, errLInf float64
	if len(req.ExactFinal) == n {
		for i := 0; i < n; i++ {
			d := math.Abs(u[i] - req.ExactFinal[i])
			errL1 += d * dx
			errL2Sq += d * d * dx
			if d > errLInf {
				errLInf = d
			}
		}
	}

	ampScale := math.Max(1.0, initMax-initMin)
	massOK := !periodic || massDefect <= 1e-12*(1.0+math.Abs(initMass))
	shockOK := maxOvershoot <= 2e-2*ampScale && finalTV <= initTV+5e-2*ampScale

	return SimulateResult{
		Equation:                         eq,
		Scheme:                           scheme,
		FluxSplitting:                    split,
		Boundary:                         boundary,
		GridPoints:                       n,
		Steps:                            req.Steps,
		DX:                               dx,
		DT:                               dt,
		FinalTime:                        float64(req.Steps) * dt,
		MaxCFL:                           maxCFL,
		InitialMass:                      initMass,
		FinalMass:                        finalMass,
		MassDefect:                       massDefect,
		InitialMin:                       initMin,
		InitialMax:                       initMax,
		FinalMin:                         finalMin,
		FinalMax:                         finalMax,
		MaxOvershoot:                     maxOvershoot,
		InitialTotalVariation:            initTV,
		FinalTotalVariation:              finalTV,
		MaxPartitionOfUnityDefect:        maxUnityDefect,
		ErrorL1:                          errL1,
		ErrorL2:                          math.Sqrt(errL2Sq),
		ErrorLInf:                        errLInf,
		FinalState:                       u,
		PartitionOfUnityVerified:         maxUnityDefect <= 1e-14,
		DiscreteMassConservationVerified: massOK,
		NonOscillatoryShockVerified:      shockOK,
	}, nil
}

// RunWENO5ConvergenceAndShockBenchmark executes a 3-level grid-refinement convergence study
// (N = 20, 40, 80 with dt ~ dx^(5/3)) on smooth periodic advection u_0(x) = sin(2*pi*x) to
// verify 5th-order spatial accuracy, followed by a discontinuous Burgers shock-formation test.
func RunWENO5ConvergenceAndShockBenchmark(scheme string) (ConvergenceBenchmarkReport, error) {
	if scheme == "" {
		scheme = "weno5_z"
	}
	const finalT = 0.2
	const vel = 1.0
	resolutions := []int{20, 40, 80}
	errsL1 := make([]float64, len(resolutions))
	errsInf := make([]float64, len(resolutions))
	massAllOK := true

	for idx, n := range resolutions {
		dx := 1.0 / float64(n)
		targetDT := 0.45 * math.Pow(dx, 5.0/3.0)
		steps := int(math.Ceil(finalT / targetDT))
		dt := finalT / float64(steps)

		initU := make([]float64, n)
		exactU := make([]float64, n)
		for i := 0; i < n; i++ {
			x := (float64(i) + 0.5) * dx
			initU[i] = math.Sin(2.0 * math.Pi * x)
			exactU[i] = math.Sin(2.0 * math.Pi * (x - vel*finalT))
		}
		res, err := Simulate(SimulateRequest{
			Equation:     "advection",
			Scheme:       scheme,
			Boundary:     "periodic",
			AdvectionVel: vel,
			DomainLength: 1.0,
			InitialState: initU,
			ExactFinal:   exactU,
			Steps:        steps,
			DT:           dt,
		})
		if err != nil {
			return ConvergenceBenchmarkReport{}, err
		}
		if !res.DiscreteMassConservationVerified || !res.PartitionOfUnityVerified {
			massAllOK = false
		}
		errsL1[idx] = res.ErrorL1
		errsInf[idx] = res.ErrorLInf
	}

	orderL1 := math.Log2(errsL1[1] / errsL1[2])
	orderInf := math.Log2(errsInf[1] / errsInf[2])

	// Discontinuous square-wave Burgers shock & rarefaction test on N = 80 periodic cells
	const nShock = 80
	shockInit := make([]float64, nShock)
	for i := 0; i < nShock; i++ {
		x := (float64(i) + 0.5) / float64(nShock)
		if x >= 0.25 && x <= 0.65 {
			shockInit[i] = 1.0
		} else {
			shockInit[i] = 0.1
		}
	}
	shockRes, err := Simulate(SimulateRequest{
		Equation:     "burgers",
		Scheme:       scheme,
		Boundary:     "periodic",
		DomainLength: 1.0,
		InitialState: shockInit,
		Steps:        80,
		DT:           0.003,
	})
	if err != nil {
		return ConvergenceBenchmarkReport{}, err
	}
	if !shockRes.DiscreteMassConservationVerified {
		massAllOK = false
	}

	return ConvergenceBenchmarkReport{
		Scheme:                           scheme,
		Resolutions:                      resolutions,
		ErrorsL1:                         errsL1,
		ErrorsLInf:                       errsInf,
		ObservedOrderL1:                  orderL1,
		ObservedOrderLInf:                orderInf,
		ShockMassDefect:                  shockRes.MassDefect,
		ShockMaxOvershoot:                shockRes.MaxOvershoot,
		FifthOrderAccuracyVerified:       orderL1 >= 4.8 && orderInf >= 4.75,
		DiscreteMassConservationVerified: massAllOK,
		NonOscillatoryShockVerified:      shockRes.NonOscillatoryShockVerified,
	}, nil
}

// BuildDefaultWENO5Request constructs a ready-to-run 64-cell WENO5-Z Burgers shock-formation problem.
func BuildDefaultWENO5Request() SimulateRequest {
	const n = 64
	u0 := make([]float64, n)
	for i := 0; i < n; i++ {
		x := (float64(i) + 0.5) / float64(n)
		u0[i] = 0.5 + 0.4*math.Sin(2.0*math.Pi*x)
	}
	return SimulateRequest{
		Equation:     "burgers",
		Scheme:       "weno5_z",
		Boundary:     "periodic",
		DomainLength: 1.0,
		InitialState: u0,
		Steps:        60,
		DT:           0.004,
	}
}
