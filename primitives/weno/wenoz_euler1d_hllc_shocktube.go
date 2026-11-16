package weno

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Version identifies the release version of the weno primitive.
const Version = "v0.2.0"

// ReconstructWENOZ5 computes the 5th-order Borges-Carmona-Costa-Don (2008) WENO-Z
// upwind-biased interface value at x_{i+1/2}^- from stencil (v_{i-2}, v_{i-1}, v_i, v_{i+1}, v_{i+2})
// using global smoothness indicator tau_5 = |beta_0 - beta_2| and nonlinear weights
// alpha_k = d_k * (1 + (tau_5 / (beta_k + eps))^2).
func ReconstructWENOZ5(vmm, vm, v0, vp, vpp, eps float64) float64 {
	val, _, _, _ := ReconstructWENOZ5Detail(vmm, vm, v0, vp, vpp, eps)
	return val
}

// ReconstructWENOZ5Detail computes the 5th-order WENO-Z reconstruction together with
// normalized nonlinear weights w_k, Jiang-Shu smoothness indicators beta_k, and tau_5 = |beta_0 - beta_2|.
func ReconstructWENOZ5Detail(vmm, vm, v0, vp, vpp, eps float64) (val float64, weights [3]float64, betas [3]float64, tau5 float64) {
	if eps <= 0 {
		eps = 1e-14
	}
	q0 := (2.0*vmm - 7.0*vm + 11.0*v0) / 6.0
	q1 := (-vm + 5.0*v0 + 2.0*vp) / 6.0
	q2 := (2.0*v0 + 5.0*vp - vpp) / 6.0

	d0a := vmm - 2.0*vm + v0
	d0b := vmm - 4.0*vm + 3.0*v0
	b0 := (13.0/12.0)*d0a*d0a + 0.25*d0b*d0b

	d1a := vm - 2.0*v0 + vp
	d1b := vm - vp
	b1 := (13.0/12.0)*d1a*d1a + 0.25*d1b*d1b

	d2a := v0 - 2.0*vp + vpp
	d2b := 3.0*v0 - 4.0*vp + vpp
	b2 := (13.0/12.0)*d2a*d2a + 0.25*d2b*d2b

	tau5 = math.Abs(b0 - b2)
	r0 := tau5 / (b0 + eps)
	r1 := tau5 / (b1 + eps)
	r2 := tau5 / (b2 + eps)

	a0 := 0.1 * (1.0 + r0*r0)
	a1 := 0.6 * (1.0 + r1*r1)
	a2 := 0.3 * (1.0 + r2*r2)
	invSum := 1.0 / (a0 + a1 + a2)

	w0 := a0 * invSum
	w1 := a1 * invSum
	w2 := a2 * invSum

	return w0*q0 + w1*q1 + w2*q2, [3]float64{w0, w1, w2}, [3]float64{b0, b1, b2}, tau5
}

// ReconstructWENOJS5 computes the classic 5th-order Jiang-Shu (1996) WENO-JS interface value
// with alpha_k = d_k / (beta_k + eps)^2 for direct dissipation comparison against ReconstructWENOZ5.
func ReconstructWENOJS5(vmm, vm, v0, vp, vpp, eps float64) float64 {
	if eps <= 0 {
		eps = 1e-6
	}
	q0 := (2.0*vmm - 7.0*vm + 11.0*v0) / 6.0
	q1 := (-vm + 5.0*v0 + 2.0*vp) / 6.0
	q2 := (2.0*v0 + 5.0*vp - vpp) / 6.0

	d0a := vmm - 2.0*vm + v0
	d0b := vmm - 4.0*vm + 3.0*v0
	b0 := (13.0/12.0)*d0a*d0a + 0.25*d0b*d0b

	d1a := vm - 2.0*v0 + vp
	d1b := vm - vp
	b1 := (13.0/12.0)*d1a*d1a + 0.25*d1b*d1b

	d2a := v0 - 2.0*vp + vpp
	d2b := 3.0*v0 - 4.0*vp + vpp
	b2 := (13.0/12.0)*d2a*d2a + 0.25*d2b*d2b

	s0 := b0 + eps
	s1 := b1 + eps
	s2 := b2 + eps
	a0 := 0.1 / (s0 * s0)
	a1 := 0.6 / (s1 * s1)
	a2 := 0.3 / (s2 * s2)
	invSum := 1.0 / (a0 + a1 + a2)

	return (a0*q0 + a1*q1 + a2*q2) * invSum
}

// EulerState represents the 1D compressible Euler conserved state vector U = [rho, rho*u, E]^T.
type EulerState struct {
	Rho  float64 `json:"rho"`   // Mass density rho > 0
	RhoU float64 `json:"rho_u"` // Momentum density rho * u
	E    float64 `json:"e"`     // Total energy density E = p/(gamma-1) + 0.5*rho*u^2
}

// NewEulerState constructs a conserved EulerState from primitive variables (rho, u, p) and adiabatic index gamma.
func NewEulerState(rho, u, p, gamma float64) EulerState {
	return EulerState{
		Rho:  rho,
		RhoU: rho * u,
		E:    p/(gamma-1.0) + 0.5*rho*u*u,
	}
}

// Velocity returns fluid velocity u = (rho*u) / rho.
func (s EulerState) Velocity() float64 {
	if math.Abs(s.Rho) < 1e-30 {
		return 0
	}
	return s.RhoU / s.Rho
}

// Pressure returns thermodynamic pressure p = (gamma - 1) * (E - 0.5 * rho * u^2).
func (s EulerState) Pressure(gamma float64) float64 {
	if s.Rho <= 0 {
		return 0
	}
	ke := 0.5 * (s.RhoU * s.RhoU) / s.Rho
	return (gamma - 1.0) * (s.E - ke)
}

// SoundSpeed returns acoustic wave speed c = sqrt(gamma * p / rho).
func (s EulerState) SoundSpeed(gamma float64) float64 {
	p := s.Pressure(gamma)
	if s.Rho <= 0 || p <= 0 {
		return 0
	}
	return math.Sqrt(gamma * p / s.Rho)
}

// TotalEnthalpy returns specific total enthalpy H = (E + p) / rho.
func (s EulerState) TotalEnthalpy(gamma float64) float64 {
	if s.Rho <= 0 {
		return 0
	}
	return (s.E + s.Pressure(gamma)) / s.Rho
}

// Flux evaluates the physical 1D Euler flux vector F(U) = [rho*u, rho*u^2 + p, u*(E + p)]^T.
func (s EulerState) Flux(gamma float64) [3]float64 {
	u := s.Velocity()
	p := s.Pressure(gamma)
	return [3]float64{
		s.RhoU,
		s.RhoU*u + p,
		u * (s.E + p),
	}
}

// HLLCEulerFlux evaluates Toro's three-wave (S_L, S_*, S_R) contact-preserving approximate
// Riemann flux across left/right reconstructed states uL and uR, returning F^{HLLC} and max(|S_L|, |S_R|).
func HLLCEulerFlux(uL, uR EulerState, gamma float64) ([3]float64, float64) {
	rhoL := uL.Rho
	vL := uL.Velocity()
	pL := uL.Pressure(gamma)
	cL := math.Sqrt(math.Max(1e-30, gamma*pL/rhoL))
	hL := (uL.E + pL) / rhoL

	rhoR := uR.Rho
	vR := uR.Velocity()
	pR := uR.Pressure(gamma)
	cR := math.Sqrt(math.Max(1e-30, gamma*pR/rhoR))
	hR := (uR.E + pR) / rhoR

	// Roe-averaged acoustic bounds (Einfeldt 1988)
	sRhoL := math.Sqrt(rhoL)
	sRhoR := math.Sqrt(rhoR)
	invSRho := 1.0 / (sRhoL + sRhoR)
	uTilde := (sRhoL*vL + sRhoR*vR) * invSRho
	hTilde := (sRhoL*hL + sRhoR*hR) * invSRho
	cTildeSq := (gamma - 1.0) * (hTilde - 0.5*uTilde*uTilde)
	var cTilde float64
	if cTildeSq > 1e-30 {
		cTilde = math.Sqrt(cTildeSq)
	} else {
		cTilde = 0.5 * (cL + cR)
	}

	sL := math.Min(vL-cL, uTilde-cTilde)
	sR := math.Max(vR+cR, uTilde+cTilde)
	maxSpd := math.Max(math.Abs(sL), math.Abs(sR))

	fL := uL.Flux(gamma)
	if sL >= 0 {
		return fL, maxSpd
	}
	fR := uR.Flux(gamma)
	if sR <= 0 {
		return fR, maxSpd
	}

	// Middle contact wave speed S_* (Toro eq. 10.70)
	denom := rhoL*(sL-vL) - rhoR*(sR-vR)
	sStar := 0.0
	if math.Abs(denom) > 1e-30 {
		sStar = (pR - pL + rhoL*vL*(sL-vL) - rhoR*vR*(sR-vR)) / denom
	}

	if sStar >= 0 {
		factor := rhoL * (sL - vL) / (sL - sStar)
		uStar0 := factor
		uStar1 := factor * sStar
		uStar2 := factor * (uL.E/rhoL + (sStar-vL)*(sStar+pL/(rhoL*(sL-vL))))
		return [3]float64{
			fL[0] + sL*(uStar0-uL.Rho),
			fL[1] + sL*(uStar1-uL.RhoU),
			fL[2] + sL*(uStar2-uL.E),
		}, maxSpd
	}

	factor := rhoR * (sR - vR) / (sR - sStar)
	uStar0 := factor
	uStar1 := factor * sStar
	uStar2 := factor * (uR.E/rhoR + (sStar-vR)*(sStar+pR/(rhoR*(sR-vR))))
	return [3]float64{
		fR[0] + sR*(uStar0-uR.Rho),
		fR[1] + sR*(uStar1-uR.RhoU),
		fR[2] + sR*(uStar2-uR.E),
	}, maxSpd
}

// Euler1DConfig parameterizes a 1D compressible Euler WENO5-Z + HLLC + SSP-RK3 simulation.
type Euler1DConfig struct {
	NumCells       int          `json:"num_cells"`       // Uniform finite-volume cells (default 400, min 12)
	DomainMin      float64      `json:"domain_min"`      // Left domain coordinate (default 0.0)
	DomainMax      float64      `json:"domain_max"`      // Right domain coordinate (default 1.0)
	DiaphragmX     float64      `json:"diaphragm_x"`     // Sod jump location when InitialStates is nil (default 0.5)
	Gamma          float64      `json:"gamma"`           // Ideal-gas adiabatic index > 1 (default 1.4)
	CFL            float64      `json:"cfl"`             // Courant number in (0, 1) (default 0.45)
	FinalTime      float64      `json:"final_time"`      // Target physical simulation time >= 0 (default 0.2)
	MaxSteps       int          `json:"max_steps"`       // Safety cap on adaptive CFL steps (default 200000)
	Boundary       string       `json:"boundary"`        // "outflow" (default) or "periodic"
	Reconstruction string       `json:"reconstruction"`  // "characteristic" (default, Roe eigenvectors) or "component"
	Epsilon        float64      `json:"epsilon"`         // WENO-Z desingularization parameter (default 1e-14)
	InitialStates  []EulerState `json:"initial_states"`  // Optional custom initial cell averages (len == NumCells)
}

// Euler1DResult reports final physical profiles, positivity bounds, and conservation diagnostics.
type Euler1DResult struct {
	NumCells                      int          `json:"num_cells"`
	DX                            float64      `json:"dx"`
	FinalTime                     float64      `json:"final_time"`
	Steps                         int          `json:"steps"`
	Gamma                         float64      `json:"gamma"`
	CellCenters                   []float64    `json:"cell_centers"`
	States                        []EulerState `json:"states"`
	Density                       []float64    `json:"density"`
	Velocity                      []float64    `json:"velocity"`
	Pressure                      []float64    `json:"pressure"`
	MinDensity                    float64      `json:"min_density"`
	MinPressure                   float64      `json:"min_pressure"`
	PositivityPreserved           bool         `json:"positivity_preserved"`
	InitialConserved              [3]float64   `json:"initial_conserved"`
	FinalConserved                [3]float64   `json:"final_conserved"`
	NetBoundaryFluxIntegral       [3]float64   `json:"net_boundary_flux_integral"`
	InteriorConservationDefect    [3]float64   `json:"interior_conservation_defect"`
	MaxInteriorConservationDefect float64      `json:"max_interior_conservation_defect"`
}

func enforceEulerPositivity(cand, cellAvg EulerState, gamma float64) EulerState {
	const minFloor = 1e-12
	if cand.Rho > minFloor && cand.Pressure(gamma) > minFloor {
		return cand
	}
	// Binary/convex pullback toward strictly positive cell average (p is concave in conserved U)
	lo, hi := 0.0, 1.0
	for iter := 0; iter < 24; iter++ {
		mid := 0.5 * (lo + hi)
		blend := EulerState{
			Rho:  (1.0-mid)*cellAvg.Rho + mid*cand.Rho,
			RhoU: (1.0-mid)*cellAvg.RhoU + mid*cand.RhoU,
			E:    (1.0-mid)*cellAvg.E + mid*cand.E,
		}
		if blend.Rho > minFloor && blend.Pressure(gamma) > minFloor {
			lo = mid
		} else {
			hi = mid
		}
	}
	return EulerState{
		Rho:  (1.0-lo)*cellAvg.Rho + lo*cand.Rho,
		RhoU: (1.0-lo)*cellAvg.RhoU + lo*cand.RhoU,
		E:    (1.0-lo)*cellAvg.E + lo*cand.E,
	}
}

// reconstructInterfaceEuler5Z reconstructs (uMinus, uPlus) at x_{i+1/2} from 6-cell stencil s[0..5] = U_{i-2..i+3}.
func reconstructInterfaceEuler5Z(s [6]EulerState, gamma, eps float64, charWise bool) (EulerState, EulerState) {
	if !charWise {
		uMinus := EulerState{
			Rho:  ReconstructWENOZ5(s[0].Rho, s[1].Rho, s[2].Rho, s[3].Rho, s[4].Rho, eps),
			RhoU: ReconstructWENOZ5(s[0].RhoU, s[1].RhoU, s[2].RhoU, s[3].RhoU, s[4].RhoU, eps),
			E:    ReconstructWENOZ5(s[0].E, s[1].E, s[2].E, s[3].E, s[4].E, eps),
		}
		uPlus := EulerState{
			Rho:  ReconstructWENOZ5(s[5].Rho, s[4].Rho, s[3].Rho, s[2].Rho, s[1].Rho, eps),
			RhoU: ReconstructWENOZ5(s[5].RhoU, s[4].RhoU, s[3].RhoU, s[2].RhoU, s[1].RhoU, eps),
			E:    ReconstructWENOZ5(s[5].E, s[4].E, s[3].E, s[2].E, s[1].E, eps),
		}
		return enforceEulerPositivity(uMinus, s[2], gamma), enforceEulerPositivity(uPlus, s[3], gamma)
	}

	// Roe-averaged local eigensystem between s[2] (cell i) and s[3] (cell i+1)
	uL, uR := s[2], s[3]
	sRhoL := math.Sqrt(math.Max(1e-30, uL.Rho))
	sRhoR := math.Sqrt(math.Max(1e-30, uR.Rho))
	invS := 1.0 / (sRhoL + sRhoR)

	vL, pL := uL.Velocity(), uL.Pressure(gamma)
	vR, pR := uR.Velocity(), uR.Pressure(gamma)
	hL := (uL.E + pL) / uL.Rho
	hR := (uR.E + pR) / uR.Rho

	uT := (sRhoL*vL + sRhoR*vR) * invS
	hT := (sRhoL*hL + sRhoR*hR) * invS
	gm1 := gamma - 1.0
	cSq := gm1 * (hT - 0.5*uT*uT)
	if cSq <= 1e-24 {
		return reconstructInterfaceEuler5Z(s, gamma, eps, false)
	}
	cT := math.Sqrt(cSq)
	invC := 1.0 / cT
	b1 := gm1 / cSq
	b2 := 0.5 * b1 * uT * uT

	// Left eigenvectors L[3][3]
	l00 := 0.5 * (b2 + uT*invC)
	l01 := -0.5 * (b1*uT + invC)
	l02 := 0.5 * b1

	l10 := 1.0 - b2
	l11 := b1 * uT
	l12 := -b1

	l20 := 0.5 * (b2 - uT*invC)
	l21 := -0.5 * (b1*uT - invC)
	l22 := 0.5 * b1

	var w0, w1, w2 [6]float64
	for m := 0; m < 6; m++ {
		st := s[m]
		w0[m] = l00*st.Rho + l01*st.RhoU + l02*st.E
		w1[m] = l10*st.Rho + l11*st.RhoU + l12*st.E
		w2[m] = l20*st.Rho + l21*st.RhoU + l22*st.E
	}

	wm0 := ReconstructWENOZ5(w0[0], w0[1], w0[2], w0[3], w0[4], eps)
	wm1 := ReconstructWENOZ5(w1[0], w1[1], w1[2], w1[3], w1[4], eps)
	wm2 := ReconstructWENOZ5(w2[0], w2[1], w2[2], w2[3], w2[4], eps)

	wp0 := ReconstructWENOZ5(w0[5], w0[4], w0[3], w0[2], w0[1], eps)
	wp1 := ReconstructWENOZ5(w1[5], w1[4], w1[3], w1[2], w1[1], eps)
	wp2 := ReconstructWENOZ5(w2[5], w2[4], w2[3], w2[2], w2[1], eps)

	// Right eigenvectors R * w:
	// Col 0: [1, uT - cT, hT - uT*cT]^T
	// Col 1: [1, uT,      0.5*uT^2   ]^T
	// Col 2: [1, uT + cT, hT + uT*cT]^T
	keT := 0.5 * uT * uT
	ucT := uT * cT

	uMinus := EulerState{
		Rho:  wm0 + wm1 + wm2,
		RhoU: (uT-cT)*wm0 + uT*wm1 + (uT+cT)*wm2,
		E:    (hT-ucT)*wm0 + keT*wm1 + (hT+ucT)*wm2,
	}
	uPlus := EulerState{
		Rho:  wp0 + wp1 + wp2,
		RhoU: (uT-cT)*wp0 + uT*wp1 + (uT+cT)*wp2,
		E:    (hT-ucT)*wp0 + keT*wp1 + (hT+ucT)*wp2,
	}
	return enforceEulerPositivity(uMinus, uL, gamma), enforceEulerPositivity(uPlus, uR, gamma)
}

// SolveEuler1DWENOZ solves the 1D compressible Euler conservation laws dU/dt + dF(U)/dx = 0
// using 5th-order WENO-Z reconstruction, Toro's contact-preserving HLLC Riemann solver, and
// CFL-adaptive 3rd-order TVD Shu-Osher SSP-RK3 time integration.
func SolveEuler1DWENOZ(cfg Euler1DConfig) (Euler1DResult, error) {
	if len(cfg.InitialStates) > 0 && cfg.NumCells == 0 {
		cfg.NumCells = len(cfg.InitialStates)
	}
	if cfg.NumCells == 0 {
		cfg.NumCells = 400
	}
	if cfg.NumCells < 12 {
		return Euler1DResult{}, fmt.Errorf("weno: Euler1D requires at least 12 cells, got %d", cfg.NumCells)
	}
	if cfg.DomainMin == 0 && cfg.DomainMax == 0 {
		cfg.DomainMin = 0.0
		cfg.DomainMax = 1.0
	}
	if cfg.DomainMax <= cfg.DomainMin {
		return Euler1DResult{}, fmt.Errorf("weno: invalid domain [%v, %v]", cfg.DomainMin, cfg.DomainMax)
	}
	if cfg.Gamma == 0 {
		cfg.Gamma = 1.4
	}
	if cfg.Gamma <= 1.0 {
		return Euler1DResult{}, fmt.Errorf("weno: gamma must exceed 1.0, got %v", cfg.Gamma)
	}
	if cfg.CFL == 0 {
		cfg.CFL = 0.45
	}
	if cfg.CFL <= 0 || cfg.CFL >= 1.0 {
		return Euler1DResult{}, fmt.Errorf("weno: CFL must be in (0, 1), got %v", cfg.CFL)
	}
	if cfg.FinalTime < 0 {
		return Euler1DResult{}, fmt.Errorf("weno: final_time must be non-negative, got %v", cfg.FinalTime)
	}
	if cfg.FinalTime == 0 && len(cfg.InitialStates) == 0 {
		cfg.FinalTime = 0.2
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 200000
	}
	boundary := strings.ToLower(strings.TrimSpace(cfg.Boundary))
	if boundary == "" {
		boundary = "outflow"
	}
	if boundary != "outflow" && boundary != "periodic" {
		return Euler1DResult{}, fmt.Errorf("weno: unsupported Euler boundary %q (use outflow or periodic)", cfg.Boundary)
	}
	periodic := boundary == "periodic"

	recon := strings.ToLower(strings.TrimSpace(cfg.Reconstruction))
	if recon == "" {
		recon = "characteristic"
	}
	if recon != "characteristic" && recon != "component" {
		return Euler1DResult{}, fmt.Errorf("weno: unsupported Euler reconstruction %q (use characteristic or component)", cfg.Reconstruction)
	}
	charWise := recon == "characteristic"

	eps := cfg.Epsilon
	if eps <= 0 {
		eps = 1e-14
	}

	n := cfg.NumCells
	dx := (cfg.DomainMax - cfg.DomainMin) / float64(n)
	invDX := 1.0 / dx
	xs := make([]float64, n)
	for i := 0; i < n; i++ {
		xs[i] = cfg.DomainMin + (float64(i)+0.5)*dx
	}

	u := make([]EulerState, n)
	if len(cfg.InitialStates) > 0 {
		if len(cfg.InitialStates) != n {
			return Euler1DResult{}, fmt.Errorf("weno: initial_states length %d does not match num_cells %d", len(cfg.InitialStates), n)
		}
		copy(u, cfg.InitialStates)
	} else {
		x0 := cfg.DiaphragmX
		if x0 <= cfg.DomainMin || x0 >= cfg.DomainMax {
			x0 = 0.5 * (cfg.DomainMin + cfg.DomainMax)
		}
		leftSod := NewEulerState(1.0, 0.0, 1.0, cfg.Gamma)
		rightSod := NewEulerState(0.125, 0.0, 0.1, cfg.Gamma)
		for i := 0; i < n; i++ {
			if xs[i] < x0 {
				u[i] = leftSod
			} else {
				u[i] = rightSod
			}
		}
	}

	for i, st := range u {
		if st.Rho <= 0 || st.Pressure(cfg.Gamma) <= 0 || math.IsNaN(st.E) || math.IsInf(st.E, 0) {
			return Euler1DResult{}, fmt.Errorf("weno: non-physical initial Euler state at cell %d: %+v", i, st)
		}
	}

	var initCons [3]float64
	for i := 0; i < n; i++ {
		initCons[0] += u[i].Rho * dx
		initCons[1] += u[i].RhoU * dx
		initCons[2] += u[i].E * dx
	}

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

	fluxes := make([][3]float64, n+1)
	rhs0 := make([][3]float64, n)
	rhs1 := make([][3]float64, n)
	rhs2 := make([][3]float64, n)
	u1 := make([]EulerState, n)
	u2 := make([]EulerState, n)

	evalStageRHS := func(state []EulerState, rhsOut [][3]float64) (maxWave float64, fLeft, fRight [3]float64) {
		endFace := n + 1
		if periodic {
			endFace = n
		}
		for f := 0; f < endFace; f++ {
			i := f - 1 // interface f sits between cell i and cell i+1
			var sten [6]EulerState
			for m := 0; m < 6; m++ {
				sten[m] = state[idxAt(i-2+m)]
			}
			uM, uP := reconstructInterfaceEuler5Z(sten, cfg.Gamma, eps, charWise)
			flx, spd := HLLCEulerFlux(uM, uP, cfg.Gamma)
			fluxes[f] = flx
			if spd > maxWave {
				maxWave = spd
			}
		}
		if periodic {
			fluxes[n] = fluxes[0]
		}
		for i := 0; i < n; i++ {
			rhsOut[i][0] = -(fluxes[i+1][0] - fluxes[i][0]) * invDX
			rhsOut[i][1] = -(fluxes[i+1][1] - fluxes[i][1]) * invDX
			rhsOut[i][2] = -(fluxes[i+1][2] - fluxes[i][2]) * invDX
		}
		return maxWave, fluxes[0], fluxes[n]
	}

	var netBdyFlux [3]float64
	tCur := 0.0
	steps := 0

	for tCur < cfg.FinalTime-1e-15 && steps < cfg.MaxSteps {
		maxSpd, fL0, fR0 := evalStageRHS(u, rhs0)
		if maxSpd < 1e-12 {
			maxSpd = 1.0
		}
		dt := cfg.CFL * dx / maxSpd
		if tCur+dt > cfg.FinalTime {
			dt = cfg.FinalTime - tCur
		}

		// Stage 1: u^(1) = u^n + dt * L(u^n)
		for i := 0; i < n; i++ {
			cand := EulerState{
				Rho:  u[i].Rho + dt*rhs0[i][0],
				RhoU: u[i].RhoU + dt*rhs0[i][1],
				E:    u[i].E + dt*rhs0[i][2],
			}
			u1[i] = enforceEulerPositivity(cand, u[i], cfg.Gamma)
		}

		// Stage 2: u^(2) = 3/4 u^n + 1/4 u^(1) + 1/4 dt * L(u^(1))
		_, fL1, fR1 := evalStageRHS(u1, rhs1)
		for i := 0; i < n; i++ {
			cand := EulerState{
				Rho:  0.75*u[i].Rho + 0.25*(u1[i].Rho+dt*rhs1[i][0]),
				RhoU: 0.75*u[i].RhoU + 0.25*(u1[i].RhoU+dt*rhs1[i][1]),
				E:    0.75*u[i].E + 0.25*(u1[i].E+dt*rhs1[i][2]),
			}
			u2[i] = enforceEulerPositivity(cand, u[i], cfg.Gamma)
		}

		// Stage 3: u^{n+1} = 1/3 u^n + 2/3 u^(2) + 2/3 dt * L(u^(2))
		_, fL2, fR2 := evalStageRHS(u2, rhs2)
		const wThird = 1.0 / 3.0
		const wTwoThird = 2.0 / 3.0
		for i := 0; i < n; i++ {
			cand := EulerState{
				Rho:  wThird*u[i].Rho + wTwoThird*(u2[i].Rho+dt*rhs2[i][0]),
				RhoU: wThird*u[i].RhoU + wTwoThird*(u2[i].RhoU+dt*rhs2[i][1]),
				E:    wThird*u[i].E + wTwoThird*(u2[i].E+dt*rhs2[i][2]),
			}
			u[i] = enforceEulerPositivity(cand, u2[i], cfg.Gamma)
		}

		// Exact SSP-RK3 quadrature weights (1/6, 1/6, 2/3) for telescoping boundary net influx F_left - F_right
		for m := 0; m < 3; m++ {
			dF := (1.0/6.0)*(fL0[m]-fR0[m]) + (1.0/6.0)*(fL1[m]-fR1[m]) + (2.0/3.0)*(fL2[m]-fR2[m])
			netBdyFlux[m] += dt * dF
		}

		tCur += dt
		steps++
	}

	rhoOut := make([]float64, n)
	velOut := make([]float64, n)
	presOut := make([]float64, n)
	minRho := math.Inf(1)
	minPres := math.Inf(1)
	var finalCons [3]float64

	for i := 0; i < n; i++ {
		r := u[i].Rho
		v := u[i].Velocity()
		p := u[i].Pressure(cfg.Gamma)
		rhoOut[i] = r
		velOut[i] = v
		presOut[i] = p
		if r < minRho {
			minRho = r
		}
		if p < minPres {
			minPres = p
		}
		finalCons[0] += r * dx
		finalCons[1] += u[i].RhoU * dx
		finalCons[2] += u[i].E * dx
	}

	var defect [3]float64
	maxDef := 0.0
	for m := 0; m < 3; m++ {
		defect[m] = math.Abs((finalCons[m] - initCons[m]) - netBdyFlux[m])
		if defect[m] > maxDef {
			maxDef = defect[m]
		}
	}

	return Euler1DResult{
		NumCells:                      n,
		DX:                            dx,
		FinalTime:                     tCur,
		Steps:                         steps,
		Gamma:                         cfg.Gamma,
		CellCenters:                   xs,
		States:                        u,
		Density:                       rhoOut,
		Velocity:                      velOut,
		Pressure:                      presOut,
		MinDensity:                    minRho,
		MinPressure:                   minPres,
		PositivityPreserved:           minRho > 0 && minPres > 0 && !math.IsNaN(minRho) && !math.IsNaN(minPres),
		InitialConserved:              initCons,
		FinalConserved:                finalCons,
		NetBoundaryFluxIntegral:       netBdyFlux,
		InteriorConservationDefect:    defect,
		MaxInteriorConservationDefect: maxDef,
	}, nil
}

// ExactEulerRiemann1D computes the analytical 1D Euler Riemann solution at coordinate x and time t >= 0
// with diaphragm x0 and adiabatic index gamma > 1 using Toro's Newton-Raphson star-region solver.
func ExactEulerRiemann1D(x, x0, t, gamma float64, left, right EulerState) (EulerState, error) {
	if gamma <= 1.0 {
		return EulerState{}, fmt.Errorf("weno: gamma must exceed 1.0, got %v", gamma)
	}
	rhoL, uL, pL := left.Rho, left.Velocity(), left.Pressure(gamma)
	rhoR, uR, pR := right.Rho, right.Velocity(), right.Pressure(gamma)
	if rhoL <= 0 || pL <= 0 || rhoR <= 0 || pR <= 0 {
		return EulerState{}, errors.New("weno: ExactEulerRiemann1D requires positive density and pressure")
	}
	if t <= 0 {
		if x < x0 {
			return left, nil
		}
		return right, nil
	}

	cL := math.Sqrt(gamma * pL / rhoL)
	cR := math.Sqrt(gamma * pR / rhoR)
	gm1 := gamma - 1.0
	gp1 := gamma + 1.0

	// Check non-vacuum condition (Toro eq. 4.40)
	if 2.0*(cL+cR)/gm1 <= (uR - uL) {
		return EulerState{}, errors.New("weno: vacuum generated in Riemann problem")
	}

	waveFn := func(p, rhoK, pK, cK float64) (f, df float64) {
		if p > pK {
			aK := 2.0 / (gp1 * rhoK)
			bK := (gm1 / gp1) * pK
			qrt := math.Sqrt(aK / (p + bK))
			f = (p - pK) * qrt
			df = qrt * (1.0 - 0.5*(p-pK)/(p+bK))
			return f, df
		}
		pr := p / pK
		f = (2.0 * cK / gm1) * (math.Pow(pr, gm1/(2.0*gamma)) - 1.0)
		df = (1.0 / (rhoK * cK)) * math.Pow(pr, -gp1/(2.0*gamma))
		return f, df
	}

	// PVRS / Two-Rarefaction initial guess for star pressure p*
	pPV := 0.5*(pL+pR) - 0.125*(uR-uL)*(rhoL+rhoR)*(cL+cR)
	pStar := math.Max(1e-8, pPV)
	if pStar < math.Min(pL, pR) {
		z := gm1 / (2.0 * gamma)
		num := cL + cR - 0.5*gm1*(uR-uL)
		den := cL/math.Pow(pL, z) + cR/math.Pow(pR, z)
		if num > 0 && den > 0 {
			pStar = math.Max(1e-8, math.Pow(num/den, 1.0/z))
		}
	}

	for iter := 0; iter < 60; iter++ {
		fL, dfL := waveFn(pStar, rhoL, pL, cL)
		fR, dfR := waveFn(pStar, rhoR, pR, cR)
		f := fL + fR + (uR - uL)
		df := dfL + dfR
		pNext := pStar - f/df
		if pNext < 1e-12 {
			pNext = 0.5 * pStar
		}
		cha := math.Abs(pNext-pStar) / (0.5 * (pNext + pStar))
		pStar = pNext
		if cha < 1e-14 {
			break
		}
	}

	fL, _ := waveFn(pStar, rhoL, pL, cL)
	fR, _ := waveFn(pStar, rhoR, pR, cR)
	uStar := 0.5*(uL+uR) + 0.5*(fR-fL)

	s := (x - x0) / t
	gRatio := gm1 / gp1

	var rho, u, p float64
	if s <= uStar {
		// Left of contact discontinuity
		prL := pStar / pL
		if pStar > pL {
			// Left shock
			sL := uL - cL*math.Sqrt((gp1/(2.0*gamma))*prL+gm1/(2.0*gamma))
			if s <= sL {
				rho, u, p = rhoL, uL, pL
			} else {
				rho = rhoL * ((prL + gRatio) / (gRatio*prL + 1.0))
				u = uStar
				p = pStar
			}
		} else {
			// Left rarefaction fan
			sHL := uL - cL
			if s <= sHL {
				rho, u, p = rhoL, uL, pL
			} else {
				cStarL := cL * math.Pow(prL, gm1/(2.0*gamma))
				sTL := uStar - cStarL
				if s >= sTL {
					rho = rhoL * math.Pow(prL, 1.0/gamma)
					u = uStar
					p = pStar
				} else {
					u = (2.0 / gp1) * (cL + 0.5*gm1*uL + s)
					c := (2.0 / gp1) * (cL + 0.5*gm1*(uL-s))
					rho = rhoL * math.Pow(c/cL, 2.0/gm1)
					p = pL * math.Pow(c/cL, 2.0*gamma/gm1)
				}
			}
		}
	} else {
		// Right of contact discontinuity
		prR := pStar / pR
		if pStar > pR {
			// Right shock
			sR := uR + cR*math.Sqrt((gp1/(2.0*gamma))*prR+gm1/(2.0*gamma))
			if s >= sR {
				rho, u, p = rhoR, uR, pR
			} else {
				rho = rhoR * ((prR + gRatio) / (gRatio*prR + 1.0))
				u = uStar
				p = pStar
			}
		} else {
			// Right rarefaction fan
			sHR := uR + cR
			if s >= sHR {
				rho, u, p = rhoR, uR, pR
			} else {
				cStarR := cR * math.Pow(prR, gm1/(2.0*gamma))
				sTR := uStar + cStarR
				if s <= sTR {
					rho = rhoR * math.Pow(prR, 1.0/gamma)
					u = uStar
					p = pStar
				} else {
					u = (2.0 / gp1) * (-cR + 0.5*gm1*uR + s)
					c := (2.0 / gp1) * (cR - 0.5*gm1*(uR-s))
					rho = rhoR * math.Pow(c/cR, 2.0/gm1)
					p = pR * math.Pow(c/cR, 2.0*gamma/gm1)
				}
			}
		}
	}

	return NewEulerState(rho, u, p, gamma), nil
}

// ExactSodRiemannSolution evaluates the exact Newton-Raphson Sod shock-tube Riemann profile
// for (rho_L, u_L, p_L) = (1, 0, 1), (rho_R, u_R, p_R) = (0.125, 0, 0.1), gamma = 1.4, and
// diaphragm x_0 = 0.5 across all query positions xs at physical time t >= 0.
func ExactSodRiemannSolution(xs []float64, t float64) ([]EulerState, error) {
	if t < 0 {
		return nil, fmt.Errorf("weno: ExactSodRiemannSolution requires t >= 0, got %v", t)
	}
	const gamma = 1.4
	left := NewEulerState(1.0, 0.0, 1.0, gamma)
	right := NewEulerState(0.125, 0.0, 0.1, gamma)
	out := make([]EulerState, len(xs))
	for i, x := range xs {
		st, err := ExactEulerRiemann1D(x, 0.5, t, gamma, left, right)
		if err != nil {
			return nil, err
		}
		out[i] = st
	}
	return out, nil
}
