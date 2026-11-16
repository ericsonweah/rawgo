package lbm

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	// D2Q9SpeedOfSoundSq is the exact D2Q9 lattice speed of sound squared c_s^2 = 1/3.
	D2Q9SpeedOfSoundSq = 1.0 / 3.0

	// CollisionBGK selects single-relaxation-time Bhatnagar-Gross-Krook collision.
	CollisionBGK = "bgk"
	// CollisionMRT selects Lallemand-Luo 9x9 Gram-Schmidt Multi-Relaxation-Time collision.
	CollisionMRT = "mrt"
)

// Lallemand & Luo (2000) orthogonal 9x9 Gram-Schmidt moment matrix M:
// Moments m = M * f = [rho, e, eps, jx, qx, jy, qy, pxx, pxy]^T
// Velocity ordering matches cx, cy:
// 0:(0,0), 1:(1,0), 2:(0,1), 3:(-1,0), 4:(0,-1), 5:(1,1), 6:(-1,1), 7:(-1,-1), 8:(1,-1).
var (
	mrtM = [9][9]float64{
		{1, 1, 1, 1, 1, 1, 1, 1, 1},       // 0: rho (density)
		{-4, -1, -1, -1, -1, 2, 2, 2, 2},  // 1: e   (kinetic energy)
		{4, -2, -2, -2, -2, 1, 1, 1, 1},   // 2: eps (energy squared)
		{0, 1, 0, -1, 0, 1, -1, -1, 1},    // 3: j_x (x-momentum)
		{0, -2, 0, 2, 0, 1, -1, -1, 1},    // 4: q_x (x-energy flux)
		{0, 0, 1, 0, -1, 1, 1, -1, -1},    // 5: j_y (y-momentum)
		{0, 0, -2, 0, 2, 1, 1, -1, -1},    // 6: q_y (y-energy flux)
		{0, 1, -1, 1, -1, 0, 0, 0, 0},     // 7: p_xx (diagonal viscous stress)
		{0, 0, 0, 0, 0, 1, -1, 1, -1},     // 8: p_xy (off-diagonal shear stress)
	}
	mrtRowNormSq = [9]float64{9, 36, 36, 6, 12, 6, 12, 4, 4}
	mrtMInv      = computeMRTMInv()
)

func computeMRTMInv() [9][9]float64 {
	var inv [9][9]float64
	for i := 0; i < 9; i++ {
		for r := 0; r < 9; r++ {
			inv[i][r] = mrtM[r][i] / mrtRowNormSq[r]
		}
	}
	return inv
}

// D2Q9Weights returns the exact D2Q9 quadrature weights: w_0 = 4/9, w_{1..4} = 1/9, w_{5..8} = 1/36.
func D2Q9Weights() [9]float64 {
	return wt
}

// D2Q9Velocities returns the discrete lattice velocity components (e_x, e_y) for D2Q9.
func D2Q9Velocities() ([9]int, [9]int) {
	return cx, cy
}

// D2Q9KinematicViscosity returns nu = c_s^2 * (tau - 1/2) = (tau - 0.5) / 3.
func D2Q9KinematicViscosity(tau float64) float64 {
	return D2Q9SpeedOfSoundSq * (tau - 0.5)
}

// D2Q9Equilibrium evaluates all 9 second-order Maxwell-Boltzmann lattice equilibria f_i^eq(rho, u).
func D2Q9Equilibrium(rho, ux, uy float64) [9]float64 {
	var out [9]float64
	for i := 0; i < 9; i++ {
		out[i] = feq(i, rho, ux, uy)
	}
	return out
}

// D2Q9MRTMatrix returns the 9x9 Lallemand-Luo Gram-Schmidt moment transformation matrix M.
func D2Q9MRTMatrix() [9][9]float64 {
	return mrtM
}

// D2Q9MRTInverseMatrix returns the exact analytical inverse M^{-1} = M^T diag(9,36,36,6,12,6,12,4,4)^{-1}.
func D2Q9MRTInverseMatrix() [9][9]float64 {
	return mrtMInv
}

// MRTRelaxationRates specifies non-conserved moment relaxation rates for D2Q9 MRT collision.
// Conserved moments (rho, j_x, j_y) have rate 0; viscous stress moments (p_xx, p_xy) relax at s_nu = 1/tau.
type MRTRelaxationRates struct {
	SE   float64 `json:"s_e,omitempty"`   // Bulk energy mode s_1 in (0, 2) (default 1.19)
	SEps float64 `json:"s_eps,omitempty"` // Energy-squared checkerboard mode s_2 in (0, 2) (default 1.40)
	SQ   float64 `json:"s_q,omitempty"`   // Energy-flux mode s_4 = s_6 in (0, 2) (default 1.20)
}

func resolveMRTRates(r MRTRelaxationRates) (se, seps, sq float64) {
	se = r.SE
	if se <= 0 || se >= 2.0 {
		se = 1.19
	}
	seps = r.SEps
	if seps <= 0 || seps >= 2.0 {
		seps = 1.40
	}
	sq = r.SQ
	if sq <= 0 || sq >= 2.0 {
		sq = 1.20
	}
	return se, seps, sq
}

// CollideD2Q9BGK performs single-relaxation-time BGK collision with second-order Guo body forcing.
func CollideD2Q9BGK(f [9]float64, tau, fx, fy float64) [9]float64 {
	omega := 1.0 / tau
	return CollideD2Q9MRT(f, tau, omega, omega, omega, fx, fy)
}

// CollideD2Q9MRT performs Lallemand-Luo 9x9 moment-space MRT collision with second-order Guo forcing:
//   m* = m - S (m - m^eq(rho, u)) + (I - 0.5 S) M F_Guo.
func CollideD2Q9MRT(f [9]float64, tau, se, seps, sq, fx, fy float64) [9]float64 {
	sNu := 1.0 / tau

	// 1. Forward moment transform m = M * f (unrolled integer arithmetic)
	f0, f1, f2, f3, f4 := f[0], f[1], f[2], f[3], f[4]
	f5, f6, f7, f8 := f[5], f[6], f[7], f[8]

	sumCard := f1 + f2 + f3 + f4
	sumDiag := f5 + f6 + f7 + f8

	rho := f0 + sumCard + sumDiag
	m1 := -4.0*f0 - sumCard + 2.0*sumDiag
	m2 := 4.0*f0 - 2.0*sumCard + sumDiag
	jxRaw := (f1 - f3) + (f5 - f6 - f7 + f8)
	m4 := -2.0*(f1-f3) + (f5 - f6 - f7 + f8)
	jyRaw := (f2 - f4) + (f5 + f6 - f7 - f8)
	m6 := -2.0*(f2-f4) + (f5 + f6 - f7 - f8)
	m7 := (f1 + f3) - (f2 + f4)
	m8 := (f5 + f7) - (f6 + f8)

	invRho := 1.0 / rho
	ux := (jxRaw + 0.5*fx) * invRho
	uy := (jyRaw + 0.5*fy) * invRho
	uSq := ux*ux + uy*uy

	// 2. Moment equilibria m^eq(rho, u)
	m1Eq := rho * (-2.0 + 3.0*uSq)
	m2Eq := rho * (1.0 - 3.0*uSq)
	jxEq := rho * ux
	m4Eq := -jxEq
	jyEq := rho * uy
	m6Eq := -jyEq
	m7Eq := rho * (ux*ux - uy*uy)
	m8Eq := rho * ux * uy

	// 3. Relax in moment space + exact Guo forcing source Phi = M * F_Guo
	ufDot := ux*fx + uy*fy
	ms0 := rho
	ms1 := m1 - se*(m1-m1Eq) + (1.0-0.5*se)*(6.0*ufDot)
	ms2 := m2 - seps*(m2-m2Eq) + (1.0-0.5*seps)*(-6.0*ufDot)
	ms3 := jxRaw + fx
	ms4 := m4 - sq*(m4-m4Eq) + (1.0-0.5*sq)*(-fx)
	ms5 := jyRaw + fy
	ms6 := m6 - sq*(m6-m6Eq) + (1.0-0.5*sq)*(-fy)
	ms7 := m7 - sNu*(m7-m7Eq) + (1.0-0.5*sNu)*(2.0*(ux*fx-uy*fy))
	ms8 := m8 - sNu*(m8-m8Eq) + (1.0-0.5*sNu)*(ux*fy+uy*fx)

	// 4. Inverse moment transform f* = M^{-1} * m*
	r0 := ms0 / 9.0
	r1 := ms1 / 36.0
	r2 := ms2 / 36.0
	r3 := ms3 / 6.0
	r4 := ms4 / 12.0
	r5 := ms5 / 6.0
	r6 := ms6 / 12.0
	r7 := ms7 / 4.0
	r8 := ms8 / 4.0

	var out [9]float64
	out[0] = r0 - 4.0*r1 + 4.0*r2
	baseCard := r0 - r1 - 2.0*r2
	out[1] = baseCard + r3 - 2.0*r4 + r7
	out[2] = baseCard + r5 - 2.0*r6 - r7
	out[3] = baseCard - r3 + 2.0*r4 + r7
	out[4] = baseCard - r5 + 2.0*r6 - r7

	baseDiag := r0 + 2.0*r1 + r2
	px := r3 + r4
	py := r5 + r6
	out[5] = baseDiag + px + py + r8
	out[6] = baseDiag - px + py - r8
	out[7] = baseDiag - px - py + r8
	out[8] = baseDiag + px - py - r8
	return out
}

// ============================================================================
// Zou-He (1997) Exact Non-Equilibrium Velocity & Pressure Boundary Conditions
// ============================================================================

// ZouHeWestVelocityBC enforces velocity (ux, uy) on a West boundary node (x = 0)
// given post-streaming known populations f_0, f_2, f_4, f_3, f_6, f_7.
func ZouHeWestVelocityBC(f [9]float64, ux, uy float64) [9]float64 {
	rho := (f[0] + f[2] + f[4] + 2.0*(f[3]+f[6]+f[7])) / (1.0 - ux)
	f[1] = f[3] + (2.0/3.0)*rho*ux
	f[5] = f[7] - 0.5*(f[2]-f[4]) + (1.0/6.0)*rho*ux + 0.5*rho*uy
	f[8] = f[6] + 0.5*(f[2]-f[4]) + (1.0/6.0)*rho*ux - 0.5*rho*uy
	return f
}

// ZouHeEastPressureBC enforces pressure/density rhoOut and transverse velocity uy on an East outlet node (x = W-1)
// given post-streaming known populations f_0, f_2, f_4, f_1, f_5, f_8.
func ZouHeEastPressureBC(f [9]float64, rhoOut, uy float64) [9]float64 {
	ux := -1.0 + (f[0]+f[2]+f[4]+2.0*(f[1]+f[5]+f[8]))/rhoOut
	f[3] = f[1] - (2.0/3.0)*rhoOut*ux
	f[7] = f[5] + 0.5*(f[2]-f[4]) - (1.0/6.0)*rhoOut*ux - 0.5*rhoOut*uy
	f[6] = f[8] - 0.5*(f[2]-f[4]) - (1.0/6.0)*rhoOut*ux + 0.5*rhoOut*uy
	return f
}

// ZouHeNorthVelocityBC enforces velocity (ux, uy) on a North boundary node (y = H-1)
// given post-streaming known populations f_0, f_1, f_3, f_2, f_5, f_6.
func ZouHeNorthVelocityBC(f [9]float64, ux, uy float64) [9]float64 {
	rho := (f[0] + f[1] + f[3] + 2.0*(f[2]+f[5]+f[6])) / (1.0 + uy)
	f[4] = f[2] - (2.0/3.0)*rho*uy
	f[7] = f[5] + 0.5*(f[1]-f[3]) - 0.5*rho*ux - (1.0/6.0)*rho*uy
	f[8] = f[6] - 0.5*(f[1]-f[3]) + 0.5*rho*ux - (1.0/6.0)*rho*uy
	return f
}

// ZouHeSouthVelocityBC enforces velocity (ux, uy) on a South boundary node (y = 0)
// given post-streaming known populations f_0, f_1, f_3, f_4, f_7, f_8.
func ZouHeSouthVelocityBC(f [9]float64, ux, uy float64) [9]float64 {
	rho := (f[0] + f[1] + f[3] + 2.0*(f[4]+f[7]+f[8])) / (1.0 - uy)
	f[2] = f[4] + (2.0/3.0)*rho*uy
	f[5] = f[7] - 0.5*(f[1]-f[3]) + 0.5*rho*ux + (1.0/6.0)*rho*uy
	f[6] = f[8] + 0.5*(f[1]-f[3]) - 0.5*rho*ux + (1.0/6.0)*rho*uy
	return f
}

// ============================================================================
// 1. Plane Poiseuille Channel Flow (Zou-He Inlet/Outlet + Half-Way Bounce-Back)
// ============================================================================

// PoiseuilleChannelConfig configures 2D plane Poiseuille laminar channel flow.
// Rows y = 0 and y = Height-1 are half-way bounce-back no-slip solid walls (physical channel height H = Height - 2).
// By default (PeriodicBodyForce == false), x = 0 uses a Zou-He parabolic velocity inlet and x = Width-1 uses a Zou-He pressure outlet.
type PoiseuilleChannelConfig struct {
	Width             int                `json:"width"`               // Grid width >= 6 (default 40)
	Height            int                `json:"height"`              // Grid height >= 6 including 2 solid wall rows (default 22 => H=20)
	Tau               float64            `json:"tau"`                 // Relaxation time > 0.5 (default 0.8)
	MaxVelocity       float64            `json:"max_velocity"`        // Peak centerline axial velocity U_max (default 0.005)
	RhoOut            float64            `json:"rho_out,omitempty"`   // Outlet reference density (default 1.0)
	Steps             int                `json:"steps,omitempty"`     // Time steps to evolve (default 5000)
	CollisionModel    string             `json:"collision_model"`     // "mrt" (default) or "bgk"
	MRTRates          MRTRelaxationRates `json:"mrt_rates,omitempty"` // Optional custom MRT rates
	PeriodicBodyForce bool               `json:"periodic_body_force"` // Use periodic body-force driving instead of Zou-He inlet/outlet
}

// PoiseuilleChannelResult reports the simulated mid-channel velocity profile vs analytical Navier-Stokes parabola.
type PoiseuilleChannelResult struct {
	CollisionModel       string    `json:"collision_model"`
	Width                int       `json:"width"`
	Height               int       `json:"height"`
	ChannelHeight        float64   `json:"channel_height"`
	KinematicViscosity   float64   `json:"kinematic_viscosity"`
	Steps                int       `json:"steps"`
	YPositions           []float64 `json:"y_positions"`
	MidChannelUx         []float64 `json:"mid_channel_ux"`
	AnalyticalUx         []float64 `json:"analytical_ux"`
	RelativeL2Error      float64   `json:"relative_l2_error"`
	MaxAbsError          float64   `json:"max_abs_error"`
	ParabolicProfileOK   bool      `json:"parabolic_profile_ok"`
}

// SimulateD2Q9PoiseuilleChannel simulates 2D plane Poiseuille flow and compares u_x(W/2, y)
// against the exact Navier-Stokes parabolic solution u_x(y) = (4 U_max / H^2) y (H - y).
func SimulateD2Q9PoiseuilleChannel(cfg PoiseuilleChannelConfig) (PoiseuilleChannelResult, error) {
	W := cfg.Width
	if W == 0 {
		W = 40
	}
	H := cfg.Height
	if H == 0 {
		H = 22
	}
	if W < 6 || H < 6 {
		return PoiseuilleChannelResult{}, errors.New("lbm: Poiseuille width and height must be >= 6")
	}
	tau := cfg.Tau
	if tau == 0 {
		tau = 0.8
	}
	if tau <= 0.5 || math.IsNaN(tau) || math.IsInf(tau, 0) {
		return PoiseuilleChannelResult{}, errors.New("lbm: tau must be > 0.5")
	}
	uMax := cfg.MaxVelocity
	if uMax == 0 {
		uMax = 0.005
	}
	if uMax <= 0 || uMax >= 0.25 {
		return PoiseuilleChannelResult{}, errors.New("lbm: max_velocity must be in (0, 0.25)")
	}
	rho0 := cfg.RhoOut
	if rho0 <= 0 {
		rho0 = 1.0
	}
	steps := cfg.Steps
	if steps <= 0 {
		steps = 5000
	}
	model := strings.ToLower(strings.TrimSpace(cfg.CollisionModel))
	if model == "" {
		model = CollisionMRT
	}
	if model != CollisionMRT && model != CollisionBGK {
		return PoiseuilleChannelResult{}, fmt.Errorf("lbm: unsupported collision_model %q", cfg.CollisionModel)
	}

	sNu := 1.0 / tau
	se, seps, sq := resolveMRTRates(cfg.MRTRates)
	// Use Pan-Luo-Miller (2006) / Ginzburg magic relation Lambda = 3/16 for exact half-way bounce-back wall location when sq not overridden.
	if cfg.MRTRates.SQ <= 0 {
		magicSQ := 8.0 * (2.0 - sNu) / (8.0 - sNu)
		if magicSQ > 0.05 && magicSQ < 1.95 {
			sq = magicSQ
		}
	}

	nu := D2Q9KinematicViscosity(tau)
	physH := float64(H - 2)
	fx := 0.0
	if cfg.PeriodicBodyForce {
		fx = 8.0 * nu * rho0 * uMax / (physH * physH)
	}

	yPhys := make([]float64, H-2)
	uExact := make([]float64, H-2)
	for j := 1; j <= H-2; j++ {
		yp := float64(j) - 0.5
		yPhys[j-1] = yp
		uExact[j-1] = (4.0 * uMax / (physH * physH)) * yp * (physH - yp)
	}

	f := make([][9]float64, W*H)
	fNext := make([][9]float64, W*H)

	// Initialize fluid rows y = 1..H-2 at rest equilibrium (proving genuine transient spin-up & BC enforcement).
	for y := 1; y <= H-2; y++ {
		for x := 0; x < W; x++ {
			f[y*W+x] = D2Q9Equilibrium(rho0, 0, 0)
		}
	}

	for step := 0; step < steps; step++ {
		// 1. Collision on fluid rows y = 1..H-2
		for y := 1; y <= H-2; y++ {
			rowOff := y * W
			for x := 0; x < W; x++ {
				idx := rowOff + x
				if model == CollisionMRT {
					f[idx] = CollideD2Q9MRT(f[idx], tau, se, seps, sq, fx, 0)
				} else {
					f[idx] = CollideD2Q9BGK(f[idx], tau, fx, 0)
				}
			}
		}

		// 2. Streaming with half-way bounce-back at solid walls y = 0 and y = H-1
		for y := 1; y <= H-2; y++ {
			rowOff := y * W
			for x := 0; x < W; x++ {
				idx := rowOff + x
				for i := 0; i < 9; i++ {
					ny := y + cy[i]
					if ny == 0 || ny == H-1 {
						// Half-way bounce-back off horizontal no-slip wall
						fNext[idx][opp[i]] = f[idx][i]
						continue
					}
					nx := x + cx[i]
					if cfg.PeriodicBodyForce {
						nx = (nx + W) % W
						fNext[ny*W+nx][i] = f[idx][i]
					} else {
						if nx >= 0 && nx < W {
							fNext[ny*W+nx][i] = f[idx][i]
						}
					}
				}
			}
		}

		// 3. Zou-He velocity inlet (x = 0) & constant-pressure outlet (x = W-1)
		if !cfg.PeriodicBodyForce {
			for y := 1; y <= H-2; y++ {
				inletIdx := y * W
				fNext[inletIdx] = ZouHeWestVelocityBC(fNext[inletIdx], uExact[y-1], 0.0)

				outletIdx := y*W + (W - 1)
				fNext[outletIdx] = ZouHeEastPressureBC(fNext[outletIdx], rho0, 0.0)
			}
		}

		f, fNext = fNext, f
	}

	midX := W / 2
	uSim := make([]float64, H-2)
	var errSq, refSq, maxErr float64
	for y := 1; y <= H-2; y++ {
		cell := f[y*W+midX]
		var rho, jx float64
		for i := 0; i < 9; i++ {
			rho += cell[i]
			jx += cell[i] * float64(cx[i])
		}
		ux := (jx + 0.5*fx) / rho
		uSim[y-1] = ux
		diff := math.Abs(ux - uExact[y-1])
		if diff > maxErr {
			maxErr = diff
		}
		errSq += diff * diff
		refSq += uExact[y-1] * uExact[y-1]
	}
	relL2 := math.Sqrt(errSq / refSq)

	return PoiseuilleChannelResult{
		CollisionModel:     model,
		Width:              W,
		Height:             H,
		ChannelHeight:      physH,
		KinematicViscosity: nu,
		Steps:              steps,
		YPositions:         yPhys,
		MidChannelUx:       uSim,
		AnalyticalUx:       uExact,
		RelativeL2Error:    relL2,
		MaxAbsError:        maxErr,
		ParabolicProfileOK: relL2 < 1e-3,
	}, nil
}

// ============================================================================
// 2. 2D Lid-Driven Cavity (Ghia, Ghia & Shin 1982 Benchmark)
// ============================================================================

// LidDrivenCavityConfig configures a 2D square lid-driven cavity Navier-Stokes simulation.
type LidDrivenCavityConfig struct {
	Size           int                `json:"size"`               // Square lattice resolution N x N (default 64)
	Reynolds       float64            `json:"reynolds"`           // Reynolds number Re = U_lid * N / nu (default 100)
	LidVelocity    float64            `json:"lid_velocity"`       // Top lid horizontal speed U_lid (default 0.10)
	InitialRho     float64            `json:"initial_rho"`        // Reference density rho_0 (default 1.0)
	Steps          int                `json:"steps,omitempty"`    // Time steps to evolve (default 10000)
	CollisionModel string             `json:"collision_model"`    // "mrt" (default) or "bgk"
	MRTRates       MRTRelaxationRates `json:"mrt_rates,omitempty"`
}

// LidDrivenCavityResult reports mass conservation, primary vortex core location, and Ghia-Ghia-Shin centerline profiles.
type LidDrivenCavityResult struct {
	CollisionModel             string      `json:"collision_model"`
	Size                       int         `json:"size"`
	Reynolds                   float64     `json:"reynolds"`
	Tau                        float64     `json:"tau"`
	KinematicViscosity         float64     `json:"kinematic_viscosity"`
	Steps                      int         `json:"steps"`
	InitialMass                float64     `json:"initial_mass"`
	FinalMass                  float64     `json:"final_mass"`
	RelativeMassError          float64     `json:"relative_mass_error"`
	PrimaryVortexX             float64     `json:"primary_vortex_x"`
	PrimaryVortexY             float64     `json:"primary_vortex_y"`
	PrimaryStreamfunctionMin   float64     `json:"primary_streamfunction_min"`
	NormalizedCoords           []float64   `json:"normalized_coords"`
	VerticalCenterlineUxNorm   []float64   `json:"vertical_centerline_ux_norm"`   // u_x(0.5, y) / U_lid
	HorizontalCenterlineUyNorm []float64   `json:"horizontal_centerline_uy_norm"` // u_y(x, 0.5) / U_lid
	MinVerticalCenterlineUx    float64     `json:"min_vertical_centerline_ux"`
	MaxHorizontalCenterlineUy  float64     `json:"max_horizontal_centerline_uy"`
	MinHorizontalCenterlineUy  float64     `json:"min_horizontal_centerline_uy"`
	UxField                    [][]float64 `json:"ux_field"`
	UyField                    [][]float64 `json:"uy_field"`
	MassConserved              bool        `json:"mass_conserved"`
}

// SimulateD2Q9LidDrivenCavity simulates the classic 2D lid-driven cavity flow (e.g. Re = 100)
// with exact mass-conserving moving-lid bounce-back and Lallemand-Luo MRT collision.
func SimulateD2Q9LidDrivenCavity(cfg LidDrivenCavityConfig) (LidDrivenCavityResult, error) {
	N := cfg.Size
	if N == 0 {
		N = 64
	}
	if N < 8 {
		return LidDrivenCavityResult{}, errors.New("lbm: cavity size must be >= 8")
	}
	re := cfg.Reynolds
	if re == 0 {
		re = 100.0
	}
	if re <= 0 || math.IsNaN(re) || math.IsInf(re, 0) {
		return LidDrivenCavityResult{}, errors.New("lbm: Reynolds number must be > 0")
	}
	uLid := cfg.LidVelocity
	if uLid == 0 {
		uLid = 0.10
	}
	if uLid <= 0 || uLid >= 0.35 {
		return LidDrivenCavityResult{}, errors.New("lbm: lid_velocity must be in (0, 0.35)")
	}
	rho0 := cfg.InitialRho
	if rho0 <= 0 {
		rho0 = 1.0
	}
	steps := cfg.Steps
	if steps <= 0 {
		steps = 10000
	}
	model := strings.ToLower(strings.TrimSpace(cfg.CollisionModel))
	if model == "" {
		model = CollisionMRT
	}
	if model != CollisionMRT && model != CollisionBGK {
		return LidDrivenCavityResult{}, fmt.Errorf("lbm: unsupported collision_model %q", cfg.CollisionModel)
	}

	nu := uLid * float64(N) / re
	tau := 3.0*nu + 0.5
	if tau <= 0.5001 {
		return LidDrivenCavityResult{}, fmt.Errorf("lbm: implied tau=%.6f too close to 0.5; increase Size or decrease Reynolds/LidVelocity", tau)
	}
	se, seps, sq := resolveMRTRates(cfg.MRTRates)

	f := make([][9]float64, N*N)
	fNext := make([][9]float64, N*N)
	eq0 := D2Q9Equilibrium(rho0, 0, 0)

	initialMass := 0.0
	for idx := 0; idx < N*N; idx++ {
		f[idx] = eq0
		for i := 0; i < 9; i++ {
			initialMass += eq0[i]
		}
	}

	// Precompute Ladd moving-lid momentum transfer -6 * w_i * rho_0 * e_{ix} * U_lid for upward links (ny == N):
	// i=2: e_x=0 => 0; i=5: e_x=+1, w_5=1/36 => -rho0*uLid/6; i=6: e_x=-1, w_6=1/36 => +rho0*uLid/6.
	// Sum across i in {2,5,6} is identically 0 at every top-row node x = 0..N-1!
	var lidDelta [9]float64
	for i := 0; i < 9; i++ {
		lidDelta[i] = -6.0 * wt[i] * rho0 * float64(cx[i]) * uLid
	}

	for step := 0; step < steps; step++ {
		// 1. Collision
		if model == CollisionMRT {
			for idx := 0; idx < N*N; idx++ {
				f[idx] = CollideD2Q9MRT(f[idx], tau, se, seps, sq, 0, 0)
			}
		} else {
			for idx := 0; idx < N*N; idx++ {
				f[idx] = CollideD2Q9BGK(f[idx], tau, 0, 0)
			}
		}

		// 2. Streaming + stationary bounce-back (West/East/South) + moving-lid bounce-back (North)
		for y := 0; y < N; y++ {
			rowOff := y * N
			for x := 0; x < N; x++ {
				idx := rowOff + x
				cell := f[idx]
				for i := 0; i < 9; i++ {
					nx := x + cx[i]
					ny := y + cy[i]
					if ny == N {
						// North moving lid at y = N - 0.5 (applies uniformly across x = 0..N-1)
						fNext[idx][opp[i]] = cell[i] + lidDelta[i]
					} else if nx < 0 || nx >= N || ny < 0 {
						// Stationary West, East, or South wall
						fNext[idx][opp[i]] = cell[i]
					} else {
						fNext[ny*N+nx][i] = cell[i]
					}
				}
			}
		}
		f, fNext = fNext, f
	}

	uxField := make([][]float64, N)
	uyField := make([][]float64, N)
	finalMass := 0.0
	for y := 0; y < N; y++ {
		uxField[y] = make([]float64, N)
		uyField[y] = make([]float64, N)
		for x := 0; x < N; x++ {
			cell := f[y*N+x]
			var rho, jx, jy float64
			for i := 0; i < 9; i++ {
				fi := cell[i]
				rho += fi
				jx += fi * float64(cx[i])
				jy += fi * float64(cy[i])
			}
			finalMass += rho
			uxField[y][x] = jx / rho
			uyField[y][x] = jy / rho
		}
	}

	relMassErr := math.Abs(finalMass-initialMass) / initialMass

	// Normalized coordinates (j + 0.5) / N and midpoint centerline profiles matching Ghia, Ghia & Shin (1982).
	coords := make([]float64, N)
	vertUx := make([]float64, N)
	horizUy := make([]float64, N)
	cLo := (N - 1) / 2
	cHi := N / 2

	minUx := math.Inf(1)
	maxUy := math.Inf(-1)
	minUy := math.Inf(1)

	for k := 0; k < N; k++ {
		coords[k] = (float64(k) + 0.5) / float64(N)
		uxMid := 0.5 * (uxField[k][cLo] + uxField[k][cHi]) / uLid
		uyMid := 0.5 * (uyField[cLo][k] + uyField[cHi][k]) / uLid
		vertUx[k] = uxMid
		horizUy[k] = uyMid
		if uxMid < minUx {
			minUx = uxMid
		}
		if uyMid > maxUy {
			maxUy = uyMid
		}
		if uyMid < minUy {
			minUy = uyMid
		}
	}

	// Compute normalized streamfunction psi(x, y) = (1 / (U_lid * N)) int_0^y u_x(x, s) ds
	// to locate the primary vortex center (global minimum of psi for clockwise circulation).
	psi := make([][]float64, N)
	for y := 0; y < N; y++ {
		psi[y] = make([]float64, N)
	}
	invScale := 1.0 / (uLid * float64(N))
	bestPsi := math.Inf(1)
	bestX, bestY := cHi, cHi

	for x := 0; x < N; x++ {
		acc := 0.0
		for y := 0; y < N; y++ {
			val := (acc + 0.5*uxField[y][x]) * invScale
			psi[y][x] = val
			acc += uxField[y][x]
			if val < bestPsi {
				bestPsi = val
				bestX = x
				bestY = y
			}
		}
	}

	vortexX := (float64(bestX) + 0.5) / float64(N)
	vortexY := (float64(bestY) + 0.5) / float64(N)
	// Sub-cell quadratic interpolation of vortex center when interior.
	if bestX > 0 && bestX < N-1 && bestY > 0 && bestY < N-1 {
		denomX := psi[bestY][bestX-1] - 2.0*psi[bestY][bestX] + psi[bestY][bestX+1]
		if math.Abs(denomX) > 1e-14 {
			dx := 0.5 * (psi[bestY][bestX-1] - psi[bestY][bestX+1]) / denomX
			if math.Abs(dx) <= 0.5 {
				vortexX = (float64(bestX) + 0.5 + dx) / float64(N)
			}
		}
		denomY := psi[bestY-1][bestX] - 2.0*psi[bestY][bestX] + psi[bestY+1][bestX]
		if math.Abs(denomY) > 1e-14 {
			dy := 0.5 * (psi[bestY-1][bestX] - psi[bestY+1][bestX]) / denomY
			if math.Abs(dy) <= 0.5 {
				vortexY = (float64(bestY) + 0.5 + dy) / float64(N)
			}
		}
	}

	return LidDrivenCavityResult{
		CollisionModel:             model,
		Size:                       N,
		Reynolds:                   re,
		Tau:                        tau,
		KinematicViscosity:         nu,
		Steps:                      steps,
		InitialMass:                initialMass,
		FinalMass:                  finalMass,
		RelativeMassError:          relMassErr,
		PrimaryVortexX:             vortexX,
		PrimaryVortexY:             vortexY,
		PrimaryStreamfunctionMin:   bestPsi,
		NormalizedCoords:           coords,
		VerticalCenterlineUxNorm:   vertUx,
		HorizontalCenterlineUyNorm: horizUy,
		MinVerticalCenterlineUx:    minUx,
		MaxHorizontalCenterlineUy:  maxUy,
		MinHorizontalCenterlineUy:  minUy,
		UxField:                    uxField,
		UyField:                    uyField,
		MassConserved:              relMassErr < 1e-12,
	}, nil
}

// ============================================================================
// 3. Flow Past Circular Cylinder (Momentum-Exchange Hydrodynamic Drag & Lift)
// ============================================================================

// CylinderObstacleConfig configures 2D channel flow past a circular cylinder obstacle.
type CylinderObstacleConfig struct {
	Width          int                `json:"width"`               // Channel length >= 20 (default 120)
	Height         int                `json:"height"`              // Channel height >= 12 including top/bottom walls (default 42)
	CenterX        float64            `json:"center_x"`            // Cylinder center x (default Width/4)
	CenterY        float64            `json:"center_y"`            // Cylinder center y (default Height/2)
	Radius         float64            `json:"radius"`              // Cylinder radius > 1 (default 4.0)
	Tau            float64            `json:"tau"`                 // Relaxation time > 0.5 (e.g. 0.6 or high-Re 0.51)
	InletVelocity  float64            `json:"inlet_velocity"`      // Peak parabolic inlet velocity U_max (default 0.08)
	RhoOut         float64            `json:"rho_out,omitempty"`   // Outlet reference density (default 1.0)
	Steps          int                `json:"steps,omitempty"`     // Time steps to evolve (default 1200)
	CollisionModel string             `json:"collision_model"`     // "mrt" (default) or "bgk"
	MRTRates       MRTRelaxationRates `json:"mrt_rates,omitempty"`
}

// CylinderObstacleResult summarizes hydrodynamic forces (Momentum-Exchange), Reynolds number, and stability metrics.
type CylinderObstacleResult struct {
	CollisionModel           string      `json:"collision_model"`
	Width                    int         `json:"width"`
	Height                   int         `json:"height"`
	CylinderDiameter         float64     `json:"cylinder_diameter"`
	Tau                      float64     `json:"tau"`
	KinematicViscosity       float64     `json:"kinematic_viscosity"`
	Reynolds                 float64     `json:"reynolds"`
	Steps                    int         `json:"steps"`
	ObstacleNodeCount        int         `json:"obstacle_node_count"`
	DragForce                float64     `json:"drag_force"`
	LiftForce                float64     `json:"lift_force"`
	DragCoefficient          float64     `json:"drag_coefficient"`
	LiftCoefficient          float64     `json:"lift_coefficient"`
	MaxObstacleInteriorSpeed float64     `json:"max_obstacle_interior_speed"`
	MaxFluidSpeed            float64     `json:"max_fluid_speed"`
	CheckerboardOscillation  float64     `json:"checkerboard_oscillation"`
	Diverged                 bool        `json:"diverged"`
	UxField                  [][]float64 `json:"ux_field"`
	UyField                  [][]float64 `json:"uy_field"`
}

// SimulateD2Q9CylinderObstacle simulates 2D incompressible flow past a circular cylinder using
// Zou-He inlet/outlet BCs, half-way bounce-back on the cylinder, and Momentum-Exchange drag/lift integration.
func SimulateD2Q9CylinderObstacle(cfg CylinderObstacleConfig) (CylinderObstacleResult, error) {
	W := cfg.Width
	if W == 0 {
		W = 120
	}
	H := cfg.Height
	if H == 0 {
		H = 42
	}
	if W < 20 || H < 12 {
		return CylinderObstacleResult{}, errors.New("lbm: cylinder channel requires width >= 20 and height >= 12")
	}
	tau := cfg.Tau
	if tau == 0 {
		tau = 0.6
	}
	if tau <= 0.5 || math.IsNaN(tau) || math.IsInf(tau, 0) {
		return CylinderObstacleResult{}, errors.New("lbm: tau must be > 0.5")
	}
	uIn := cfg.InletVelocity
	if uIn == 0 {
		uIn = 0.08
	}
	if uIn <= 0 || uIn >= 0.35 {
		return CylinderObstacleResult{}, errors.New("lbm: inlet_velocity must be in (0, 0.35)")
	}
	rho0 := cfg.RhoOut
	if rho0 <= 0 {
		rho0 = 1.0
	}
	rad := cfg.Radius
	if rad <= 1.0 {
		rad = 4.0
	}
	cxCyl := cfg.CenterX
	if cxCyl <= 0 {
		cxCyl = float64(W) / 4.0
	}
	cyCyl := cfg.CenterY
	if cyCyl <= 0 {
		cyCyl = 0.5 * float64(H-1)
	}
	steps := cfg.Steps
	if steps <= 0 {
		steps = 1200
	}
	model := strings.ToLower(strings.TrimSpace(cfg.CollisionModel))
	if model == "" {
		model = CollisionMRT
	}
	if model != CollisionMRT && model != CollisionBGK {
		return CylinderObstacleResult{}, fmt.Errorf("lbm: unsupported collision_model %q", cfg.CollisionModel)
	}

	se, seps, sq := resolveMRTRates(cfg.MRTRates)
	nu := D2Q9KinematicViscosity(tau)
	diam := 2.0 * rad
	// Mean velocity of parabolic channel profile is (2/3) * U_max.
	uMean := (2.0 / 3.0) * uIn
	re := uMean * diam / nu

	// Build masks: wallSolid (y=0, y=H-1) and cylMask (interior circular cylinder).
	cylMask := make([]bool, W*H)
	wallMask := make([]bool, W*H)
	obsCount := 0
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			idx := y*W + x
			if y == 0 || y == H-1 {
				wallMask[idx] = true
				continue
			}
			dx := float64(x) - cxCyl
			dy := float64(y) - cyCyl
			if x > 1 && x < W-2 && dx*dx+dy*dy <= rad*rad {
				cylMask[idx] = true
				obsCount++
			}
		}
	}
	if obsCount == 0 {
		return CylinderObstacleResult{}, errors.New("lbm: cylinder mask contains 0 solid nodes")
	}

	physH := float64(H - 2)
	uInletProfile := make([]float64, H)
	for y := 1; y <= H-2; y++ {
		yp := float64(y) - 0.5
		uInletProfile[y] = (4.0 * uIn / (physH * physH)) * yp * (physH - yp)
	}

	f := make([][9]float64, W*H)
	fNext := make([][9]float64, W*H)
	eqRest := D2Q9Equilibrium(rho0, 0, 0)
	for y := 1; y <= H-2; y++ {
		for x := 0; x < W; x++ {
			idx := y*W + x
			if cylMask[idx] {
				continue
			}
			f[idx] = eqRest
		}
	}

	rampSteps := min(150, max(1, steps/5))
	var dragForce, liftForce float64
	diverged := false

	for step := 0; step < steps; step++ {
		ramp := 1.0
		if step < rampSteps {
			ramp = 0.5 * (1.0 - math.Cos(math.Pi*float64(step+1)/float64(rampSteps)))
		}

		// 1. Collision on fluid cells
		for y := 1; y <= H-2; y++ {
			rowOff := y * W
			for x := 0; x < W; x++ {
				idx := rowOff + x
				if cylMask[idx] {
					continue
				}
				if model == CollisionMRT {
					f[idx] = CollideD2Q9MRT(f[idx], tau, se, seps, sq, 0, 0)
				} else {
					f[idx] = CollideD2Q9BGK(f[idx], tau, 0, 0)
				}
			}
		}

		// 2. Streaming + Bounce-Back + Momentum-Exchange Force Evaluation on Cylinder Links
		var stepFx, stepFy float64
		for y := 1; y <= H-2; y++ {
			rowOff := y * W
			for x := 0; x < W; x++ {
				idx := rowOff + x
				if cylMask[idx] {
					continue
				}
				cell := f[idx]
				for i := 0; i < 9; i++ {
					nx := x + cx[i]
					ny := y + cy[i]
					if ny == 0 || ny == H-1 {
						fNext[idx][opp[i]] = cell[i]
						continue
					}
					if nx < 0 || nx >= W {
						continue
					}
					nIdx := ny*W + nx
					if cylMask[nIdx] {
						// Half-way bounce-back on cylinder boundary link + Momentum Exchange:
						// Delta P = (e_i - e_{opp(i)}) * f*_i = 2 * f*_i * e_i.
						fNext[idx][opp[i]] = cell[i]
						twoF := 2.0 * cell[i]
						stepFx += twoF * float64(cx[i])
						stepFy += twoF * float64(cy[i])
					} else {
						fNext[nIdx][i] = cell[i]
					}
				}
			}
		}

		// 3. Zou-He Inlet (smoothly ramped) & Constant-Pressure Outlet
		for y := 1; y <= H-2; y++ {
			inIdx := y * W
			fNext[inIdx] = ZouHeWestVelocityBC(fNext[inIdx], ramp*uInletProfile[y], 0)
			outIdx := y*W + (W - 1)
			fNext[outIdx] = ZouHeEastPressureBC(fNext[outIdx], rho0, 0)
		}

		f, fNext = fNext, f
		dragForce = stepFx
		liftForce = stepFy

		if math.IsNaN(dragForce) || math.IsInf(dragForce, 0) || math.Abs(dragForce) > 1e6 {
			diverged = true
			break
		}
	}

	uxField := make([][]float64, H)
	uyField := make([][]float64, H)
	rhoField := make([][]float64, H)
	for y := 0; y < H; y++ {
		uxField[y] = make([]float64, W)
		uyField[y] = make([]float64, W)
		rhoField[y] = make([]float64, W)
	}

	maxObsSpeed := 0.0
	maxFluidSpeed := 0.0
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			idx := y*W + x
			if wallMask[idx] || cylMask[idx] {
				if cylMask[idx] {
					sp := math.Hypot(uxField[y][x], uyField[y][x])
					if sp > maxObsSpeed {
						maxObsSpeed = sp
					}
				}
				continue
			}
			cell := f[idx]
			var rho, jx, jy float64
			for i := 0; i < 9; i++ {
				rho += cell[i]
				jx += cell[i] * float64(cx[i])
				jy += cell[i] * float64(cy[i])
			}
			if rho <= 0 || math.IsNaN(rho) || math.IsInf(rho, 0) {
				diverged = true
				continue
			}
			ux := jx / rho
			uy := jy / rho
			if math.IsNaN(ux) || math.IsNaN(uy) || math.Hypot(ux, uy) > 2.0 {
				diverged = true
			}
			rhoField[y][x] = rho
			uxField[y][x] = ux
			uyField[y][x] = uy
			if sp := math.Hypot(ux, uy); sp > maxFluidSpeed {
				maxFluidSpeed = sp
			}
		}
	}

	// Compute high-wavenumber (-1)^{x+y} checkerboard oscillation RMS across interior fluid cells away from boundaries.
	cbSq := 0.0
	cbCount := 0
	if !diverged {
		for y := 2; y <= H-3; y++ {
			for x := 2; x <= W-3; x++ {
				idx := y*W + x
				if cylMask[idx] || cylMask[idx-1] || cylMask[idx+1] || cylMask[idx-W] || cylMask[idx+W] {
					continue
				}
				// 5-point discrete Laplacian residual isolates grid-scale checkerboard oscillations:
				lapRho := rhoField[y][x] - 0.25*(rhoField[y][x-1]+rhoField[y][x+1]+rhoField[y-1][x]+rhoField[y+1][x])
				lapUx := uxField[y][x] - 0.25*(uxField[y][x-1]+uxField[y][x+1]+uxField[y-1][x]+uxField[y+1][x])
				cbSq += lapRho*lapRho + lapUx*lapUx
				cbCount++
			}
		}
	}
	cbRMS := math.Inf(1)
	if !diverged && cbCount > 0 {
		cbRMS = math.Sqrt(cbSq / float64(cbCount))
	}

	dynPressArea := 0.5 * rho0 * uMean * uMean * diam
	cd := dragForce / dynPressArea
	cl := liftForce / dynPressArea

	return CylinderObstacleResult{
		CollisionModel:           model,
		Width:                    W,
		Height:                   H,
		CylinderDiameter:         diam,
		Tau:                      tau,
		KinematicViscosity:       nu,
		Reynolds:                 re,
		Steps:                    steps,
		ObstacleNodeCount:        obsCount,
		DragForce:                dragForce,
		LiftForce:                liftForce,
		DragCoefficient:          cd,
		LiftCoefficient:          cl,
		MaxObstacleInteriorSpeed: maxObsSpeed,
		MaxFluidSpeed:            maxFluidSpeed,
		CheckerboardOscillation:  cbRMS,
		Diverged:                 diverged,
		UxField:                  uxField,
		UyField:                  uyField,
	}, nil
}
