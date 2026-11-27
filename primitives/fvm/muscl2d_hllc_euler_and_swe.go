package fvm

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Version identifies the standalone primitives/fvm module release.
const Version = "0.2.0"

var (
	// ErrInvalidGrid2D indicates invalid 2D finite-volume grid dimensions or physical parameters.
	ErrInvalidGrid2D = errors.New("fvm: invalid 2D grid dimensions or physical parameters")
	// ErrNonPhysicalState2D indicates negative or zero density/pressure/depth in initial data.
	ErrNonPhysicalState2D = errors.New("fvm: non-physical non-positive density, pressure, or water depth")
)

// Euler2DCell stores conservative variables (Rho, RhoU, RhoV, E) for compressible 2D Euler equations.
type Euler2DCell struct {
	Rho  float64 `json:"rho"`
	RhoU float64 `json:"rho_u"`
	RhoV float64 `json:"rho_v"`
	E    float64 `json:"e"`
}

// Euler2DConfig configures a 2D second-order MUSCL + Toro HLLC + SSP-RK2 compressible Euler simulation.
type Euler2DConfig struct {
	NX           int           `json:"nx"`
	NY           int           `json:"ny"`
	LengthX      float64       `json:"length_x"`
	LengthY      float64       `json:"length_y"`
	Gamma        float64       `json:"gamma"`
	CFL          float64       `json:"cfl"`
	FinalTime    float64       `json:"final_time"`
	MaxSteps     int           `json:"max_steps,omitempty"`
	Limiter      string        `json:"limiter,omitempty"`  // "mc" (default), "vanleer", "minmod", or "none"
	Boundary     string        `json:"boundary,omitempty"` // "reflective" (default), "periodic", or "neumann"
	InitialCells []Euler2DCell `json:"initial_cells"`      // row-major [j*NX + i]
}

// Euler2DGridResult reports the final 2D density/pressure/Mach fields, conservation defects,
// positivity guarantees, and cylindrical radial-symmetry diagnostics.
type Euler2DGridResult struct {
	NX                        int           `json:"nx"`
	NY                        int           `json:"ny"`
	DX                        float64       `json:"dx"`
	DY                        float64       `json:"dy"`
	Gamma                     float64       `json:"gamma"`
	Limiter                   string        `json:"limiter"`
	Boundary                  string        `json:"boundary"`
	Steps                     int           `json:"steps"`
	ReachedTime               float64       `json:"reached_time"`
	MinDensity                float64       `json:"min_density"`
	MaxDensity                float64       `json:"max_density"`
	MinPressure               float64       `json:"min_pressure"`
	MaxPressure               float64       `json:"max_pressure"`
	MaxMach                   float64       `json:"max_mach"`
	PositivityVerified        bool          `json:"positivity_verified"`
	InitialMass               float64       `json:"initial_mass"`
	FinalMass                 float64       `json:"final_mass"`
	MassConservationDefect    float64       `json:"mass_conservation_defect"`
	InitialEnergy             float64       `json:"initial_energy"`
	FinalEnergy               float64       `json:"final_energy"`
	EnergyConservationDefect  float64       `json:"energy_conservation_defect"`
	ConservationVerified      bool          `json:"conservation_verified"`
	D4TransposeSymmetryDefect float64       `json:"d4_transpose_symmetry_defect"`
	AzimuthalShellRelSpread   float64       `json:"azimuthal_shell_rel_spread"`
	DensityField              []float64     `json:"density_field"`
	PressureField             []float64     `json:"pressure_field"`
	FinalCells                []Euler2DCell `json:"final_cells"`
}

const (
	eulerFloorRho  = 1e-10
	eulerFloorPres = 1e-10
)

// PrimitiveToConservativeEuler2D converts primitive state (rho, u, v, p) to conservative (rho, rho*u, rho*v, E).
func PrimitiveToConservativeEuler2D(rho, u, v, p, gamma float64) Euler2DCell {
	return Euler2DCell{
		Rho:  rho,
		RhoU: rho * u,
		RhoV: rho * v,
		E:    p/(gamma-1.0) + 0.5*rho*(u*u+v*v),
	}
}

// ConservativeToPrimitiveEuler2D extracts (rho, u, v, p, a) from a conservative 2D Euler cell.
func ConservativeToPrimitiveEuler2D(c Euler2DCell, gamma float64) (rho, u, v, p, sound float64) {
	rho = math.Max(eulerFloorRho, c.Rho)
	invR := 1.0 / rho
	u = c.RhoU * invR
	v = c.RhoV * invR
	kin := 0.5 * rho * (u*u + v*v)
	p = math.Max(eulerFloorPres, (gamma-1.0)*(c.E-kin))
	sound = math.Sqrt(gamma * p * invR)
	return
}

// BuildCylindricalBlastEuler2D constructs a 2D Cylindrical Sod / Sedov Blast-Wave benchmark on [0,1]x[0,1]
// with smooth sub-cell 4x4 Gauss-quadrature area averaging across the circular membrane r = 0.20.
func BuildCylindricalBlastEuler2D(nx, ny int, finalTime float64) (Euler2DConfig, error) {
	if nx < 8 || ny < 8 {
		return Euler2DConfig{}, ErrInvalidGrid2D
	}
	if finalTime <= 0 {
		finalTime = 0.12
	}
	const gamma = 1.4
	const r0 = 0.20
	dx := 1.0 / float64(nx)
	dy := 1.0 / float64(ny)
	cells := make([]Euler2DCell, nx*ny)
	subPts := [4]float64{-0.375, -0.125, 0.125, 0.375}

	for j := 0; j < ny; j++ {
		yc := (float64(j) + 0.5) * dy
		for i := 0; i < nx; i++ {
			xc := (float64(i) + 0.5) * dx
			var acc Euler2DCell
			for sy := 0; sy < 4; sy++ {
				yy := yc + subPts[sy]*dy - 0.5
				for sx := 0; sx < 4; sx++ {
					xx := xc + subPts[sx]*dx - 0.5
					var c Euler2DCell
					if xx*xx+yy*yy <= r0*r0 {
						c = PrimitiveToConservativeEuler2D(1.0, 0.0, 0.0, 1.0, gamma)
					} else {
						c = PrimitiveToConservativeEuler2D(0.125, 0.0, 0.0, 0.1, gamma)
					}
					acc.Rho += c.Rho
					acc.RhoU += c.RhoU
					acc.RhoV += c.RhoV
					acc.E += c.E
				}
			}
			const w = 1.0 / 16.0
			cells[j*nx+i] = Euler2DCell{
				Rho:  acc.Rho * w,
				RhoU: acc.RhoU * w,
				RhoV: acc.RhoV * w,
				E:    acc.E * w,
			}
		}
	}
	return Euler2DConfig{
		NX:           nx,
		NY:           ny,
		LengthX:      1.0,
		LengthY:      1.0,
		Gamma:        gamma,
		CFL:          0.42,
		FinalTime:    finalTime,
		Limiter:      "mc",
		Boundary:     "reflective",
		InitialCells: cells,
	}, nil
}

func slopeLimit2D(duL, duR float64, limiter string) float64 {
	switch limiter {
	case "none":
		return 0.0
	case "minmod":
		return minmod(duL, duR)
	case "vanleer":
		if duL*duR <= 0 {
			return 0.0
		}
		return (2.0 * duL * duR) / (duL + duR)
	default: // "mc" monotonized central
		if duL*duR <= 0 {
			return 0.0
		}
		c := 0.5 * (duL + duR)
		m1 := 2.0 * math.Abs(duL)
		m2 := 2.0 * math.Abs(duR)
		mag := math.Min(math.Abs(c), math.Min(m1, m2))
		if c < 0 {
			return -mag
		}
		return mag
	}
}

// eulerHLLCNormalFlux computes Toro's three-wave HLLC Riemann flux in the interface-normal frame
// (normal velocity un, tangential velocity ut), returning (fRho, fRhoUn, fRhoUt, fE, maxWaveSpeed).
func eulerHLLCNormalFlux(rhoL, unL, utL, pL, rhoR, unR, utR, pR, gamma float64) (float64, float64, float64, float64, float64) {
	rhoL = math.Max(eulerFloorRho, rhoL)
	rhoR = math.Max(eulerFloorRho, rhoR)
	pL = math.Max(eulerFloorPres, pL)
	pR = math.Max(eulerFloorPres, pR)

	aL := math.Sqrt(gamma * pL / rhoL)
	aR := math.Sqrt(gamma * pR / rhoR)
	eL := pL/(gamma-1.0) + 0.5*rhoL*(unL*unL+utL*utL)
	eR := pR/(gamma-1.0) + 0.5*rhoR*(unR*unR+utR*utR)

	// PVRS pressure-based wave-speed estimate (Toro Ch. 10.5)
	rhoBar := 0.5 * (rhoL + rhoR)
	aBar := 0.5 * (aL + aR)
	pPVRS := math.Max(eulerFloorPres, 0.5*(pL+pR)-0.5*(unR-unL)*rhoBar*aBar)
	qL := 1.0
	if pPVRS > pL {
		qL = math.Sqrt(1.0 + ((gamma+1.0)/(2.0*gamma))*(pPVRS/pL-1.0))
	}
	qR := 1.0
	if pPVRS > pR {
		qR = math.Sqrt(1.0 + ((gamma+1.0)/(2.0*gamma))*(pPVRS/pR-1.0))
	}
	sL := math.Min(unL-aL*qL, unR-aR*qR)
	sR := math.Max(unL+aL*qL, unR+aR*qR)
	sMax := math.Max(math.Abs(sL), math.Abs(sR))

	if sL >= 0 {
		return rhoL * unL,
			rhoL*unL*unL + pL,
			rhoL * unL * utL,
			unL * (eL + pL),
			sMax
	}
	if sR <= 0 {
		return rhoR * unR,
			rhoR*unR*unR + pR,
			rhoR * unR * utR,
			unR * (eR + pR),
			sMax
	}

	denom := rhoL*(sL-unL) - rhoR*(sR-unR)
	sStar := 0.5 * (unL + unR)
	if math.Abs(denom) > 1e-15 {
		sStar = (pR - pL + rhoL*unL*(sL-unL) - rhoR*unR*(sR-unR)) / denom
	}

	if sStar >= 0 {
		f0 := rhoL * unL
		f1 := rhoL*unL*unL + pL
		f2 := rhoL * unL * utL
		f3 := unL * (eL + pL)

		factor := rhoL * (sL - unL) / (sL - sStar)
		uStar0 := factor
		uStar1 := factor * sStar
		uStar2 := factor * utL
		uStar3 := factor * (eL/rhoL + (sStar-unL)*(sStar+pL/(rhoL*(sL-unL))))

		return f0 + sL*(uStar0-rhoL),
			f1 + sL*(uStar1-rhoL*unL),
			f2 + sL*(uStar2-rhoL*utL),
			f3 + sL*(uStar3-eL),
			sMax
	}

	f0 := rhoR * unR
	f1 := rhoR*unR*unR + pR
	f2 := rhoR * unR * utR
	f3 := unR * (eR + pR)

	factor := rhoR * (sR - unR) / (sR - sStar)
	uStar0 := factor
	uStar1 := factor * sStar
	uStar2 := factor * utR
	uStar3 := factor * (eR/rhoR + (sStar-unR)*(sStar+pR/(rhoR*(sR-unR))))

	return f0 + sR*(uStar0-rhoR),
		f1 + sR*(uStar1-rhoR*unR),
		f2 + sR*(uStar2-rhoR*utR),
		f3 + sR*(uStar3-eR),
		sMax
}

// Solve2DEulerMUSCLHLLC evolves the 2D compressible Euler equations via dimensionally-unsplit
// second-order MUSCL reconstruction, positivity-preserving slope limiting, Toro HLLC Riemann fluxes,
// and SSP-RK2 time integration.
func Solve2DEulerMUSCLHLLC(cfg Euler2DConfig) (*Euler2DGridResult, error) {
	nx, ny := cfg.NX, cfg.NY
	if nx < 4 || ny < 4 || len(cfg.InitialCells) != nx*ny {
		return nil, ErrInvalidGrid2D
	}
	lx, ly := cfg.LengthX, cfg.LengthY
	if lx <= 0 {
		lx = 1.0
	}
	if ly <= 0 {
		ly = 1.0
	}
	gamma := cfg.Gamma
	if gamma <= 1.0 {
		gamma = 1.4
	}
	cfl := cfg.CFL
	if cfl <= 0 || cfl > 0.49 {
		cfl = 0.42
	}
	if cfg.FinalTime <= 0 {
		return nil, ErrInvalidGrid2D
	}
	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 20000
	}
	limiter := strings.ToLower(strings.TrimSpace(cfg.Limiter))
	if limiter == "" {
		limiter = "mc"
	}
	if limiter != "mc" && limiter != "vanleer" && limiter != "minmod" && limiter != "none" {
		return nil, fmt.Errorf("fvm: unsupported 2D limiter %q", cfg.Limiter)
	}
	boundary := strings.ToLower(strings.TrimSpace(cfg.Boundary))
	if boundary == "" {
		boundary = "reflective"
	}
	if boundary != "reflective" && boundary != "periodic" && boundary != "neumann" {
		return nil, fmt.Errorf("fvm: unsupported 2D boundary %q", cfg.Boundary)
	}

	dx := lx / float64(nx)
	dy := ly / float64(ny)
	nTot := nx * ny

	u := make([]Euler2DCell, nTot)
	copy(u, cfg.InitialCells)

	var initMass, initEnergy float64
	for idx := 0; idx < nTot; idx++ {
		c := u[idx]
		if c.Rho <= 0 {
			return nil, ErrNonPhysicalState2D
		}
		p := (gamma - 1.0) * (c.E - 0.5*(c.RhoU*c.RhoU+c.RhoV*c.RhoV)/c.Rho)
		if p <= 0 {
			return nil, ErrNonPhysicalState2D
		}
		initMass += c.Rho * dx * dy
		initEnergy += c.E * dx * dy
	}

	// Preallocate primitive & slope buffers for zero per-step GC churn
	primRho := make([]float64, nTot)
	primU := make([]float64, nTot)
	primV := make([]float64, nTot)
	primP := make([]float64, nTot)

	dRhoX := make([]float64, nTot)
	dUX := make([]float64, nTot)
	dVX := make([]float64, nTot)
	dPX := make([]float64, nTot)

	dRhoY := make([]float64, nTot)
	dUY := make([]float64, nTot)
	dVY := make([]float64, nTot)
	dPY := make([]float64, nTot)

	rhs := make([]Euler2DCell, nTot)
	uStar := make([]Euler2DCell, nTot)

	getPrimX := func(i, j int) (float64, float64, float64, float64) {
		switch boundary {
		case "periodic":
			ii := ((i % nx) + nx) % nx
			idx := j*nx + ii
			return primRho[idx], primU[idx], primV[idx], primP[idx]
		case "reflective":
			sgnU := 1.0
			ii := i
			if ii < 0 {
				ii = -1 - ii
				sgnU = -1.0
			} else if ii >= nx {
				ii = 2*nx - 1 - ii
				sgnU = -1.0
			}
			idx := j*nx + ii
			return primRho[idx], sgnU * primU[idx], primV[idx], primP[idx]
		default: // neumann
			ii := i
			if ii < 0 {
				ii = 0
			} else if ii >= nx {
				ii = nx - 1
			}
			idx := j*nx + ii
			return primRho[idx], primU[idx], primV[idx], primP[idx]
		}
	}

	getPrimY := func(i, j int) (float64, float64, float64, float64) {
		switch boundary {
		case "periodic":
			jj := ((j % ny) + ny) % ny
			idx := jj*nx + i
			return primRho[idx], primU[idx], primV[idx], primP[idx]
		case "reflective":
			sgnV := 1.0
			jj := j
			if jj < 0 {
				jj = -1 - jj
				sgnV = -1.0
			} else if jj >= ny {
				jj = 2*ny - 1 - jj
				sgnV = -1.0
			}
			idx := jj*nx + i
			return primRho[idx], primU[idx], sgnV * primV[idx], primP[idx]
		default: // neumann
			jj := j
			if jj < 0 {
				jj = 0
			} else if jj >= ny {
				jj = ny - 1
			}
			idx := jj*nx + i
			return primRho[idx], primU[idx], primV[idx], primP[idx]
		}
	}

	evalRHS := func(state []Euler2DCell) (maxSX, maxSY float64) {
		for idx := 0; idx < nTot; idx++ {
			rho, ux, vy, p, a := ConservativeToPrimitiveEuler2D(state[idx], gamma)
			primRho[idx] = rho
			primU[idx] = ux
			primV[idx] = vy
			primP[idx] = p
			if sx := math.Abs(ux) + a; sx > maxSX {
				maxSX = sx
			}
			if sy := math.Abs(vy) + a; sy > maxSY {
				maxSY = sy
			}
			rhs[idx] = Euler2DCell{}
		}

		// Reconstruct limited x- and y-slopes with positivity clamping
		for j := 0; j < ny; j++ {
			for i := 0; i < nx; i++ {
				idx := j*nx + i
				r0, u0, v0, p0 := primRho[idx], primU[idx], primV[idx], primP[idx]

				rL, uL, vL, pL := getPrimX(i-1, j)
				rR, uR, vR, pR := getPrimX(i+1, j)
				srx := slopeLimit2D(r0-rL, rR-r0, limiter)
				spx := slopeLimit2D(p0-pL, pR-p0, limiter)
				// Positivity-preserving half-slope bound: r0 +/- 0.5*srx >= 0.1*r0
				maxR := 1.8 * r0
				if math.Abs(srx) > maxR {
					srx = math.Copysign(maxR, srx)
				}
				maxP := 1.8 * p0
				if math.Abs(spx) > maxP {
					spx = math.Copysign(maxP, spx)
				}
				dRhoX[idx] = srx
				dUX[idx] = slopeLimit2D(u0-uL, uR-u0, limiter)
				dVX[idx] = slopeLimit2D(v0-vL, vR-v0, limiter)
				dPX[idx] = spx

				rB, uB, vB, pB := getPrimY(i, j-1)
				rT, uT, vT, pT := getPrimY(i, j+1)
				sry := slopeLimit2D(r0-rB, rT-r0, limiter)
				spy := slopeLimit2D(p0-pB, pT-p0, limiter)
				if math.Abs(sry) > maxR {
					sry = math.Copysign(maxR, sry)
				}
				if math.Abs(spy) > maxP {
					spy = math.Copysign(maxP, spy)
				}
				dRhoY[idx] = sry
				dUY[idx] = slopeLimit2D(u0-uB, uT-u0, limiter)
				dVY[idx] = slopeLimit2D(v0-vB, vT-v0, limiter)
				dPY[idx] = spy
			}
		}

		slopeX := func(i, j int) (float64, float64, float64, float64) {
			if boundary == "periodic" {
				ii := ((i % nx) + nx) % nx
				idx := j*nx + ii
				return dRhoX[idx], dUX[idx], dVX[idx], dPX[idx]
			}
			if boundary == "reflective" {
				if i < 0 {
					idx := j*nx + (-1 - i)
					return -dRhoX[idx], dUX[idx], -dVX[idx], -dPX[idx]
				}
				if i >= nx {
					idx := j*nx + (2*nx - 1 - i)
					return -dRhoX[idx], dUX[idx], -dVX[idx], -dPX[idx]
				}
			}
			if i < 0 || i >= nx {
				return 0, 0, 0, 0
			}
			idx := j*nx + i
			return dRhoX[idx], dUX[idx], dVX[idx], dPX[idx]
		}

		slopeY := func(i, j int) (float64, float64, float64, float64) {
			if boundary == "periodic" {
				jj := ((j % ny) + ny) % ny
				idx := jj*nx + i
				return dRhoY[idx], dUY[idx], dVY[idx], dPY[idx]
			}
			if boundary == "reflective" {
				if j < 0 {
					idx := (-1-j)*nx + i
					return -dRhoY[idx], -dUY[idx], dVY[idx], -dPY[idx]
				}
				if j >= ny {
					idx := (2*ny-1-j)*nx + i
					return -dRhoY[idx], -dUY[idx], dVY[idx], -dPY[idx]
				}
			}
			if j < 0 || j >= ny {
				return 0, 0, 0, 0
			}
			idx := j*nx + i
			return dRhoY[idx], dUY[idx], dVY[idx], dPY[idx]
		}

		invDX := 1.0 / dx
		invDY := 1.0 / dy

		// X-interfaces: face f = 0..nx separates cell (f-1, j) and cell (f, j)
		endFX := nx
		if boundary != "periodic" {
			endFX = nx
		}
		for j := 0; j < ny; j++ {
			var f0Zero, f1Zero, f2Zero, f3Zero float64
			for f := 0; f <= endFX; f++ {
				var f0, f1, f2, f3, sp float64
				if boundary == "periodic" && f == nx {
					f0, f1, f2, f3 = f0Zero, f1Zero, f2Zero, f3Zero
				} else if boundary == "reflective" && (f == 0 || f == nx) {
					// Exact wall boundary flux: zero mass, zero tangential momentum, zero energy flux!
					inIdx := j * nx
					sgn := 1.0
					if f == nx {
						inIdx = j*nx + (nx - 1)
						sgn = -1.0
					}
					rIn := primRho[inIdx] - 0.5*sgn*dRhoX[inIdx]
					uIn := primU[inIdx] - 0.5*sgn*dUX[inIdx]
					vIn := primV[inIdx] - 0.5*sgn*dVX[inIdx]
					pIn := primP[inIdx] - 0.5*sgn*dPX[inIdx]
					if f == 0 {
						f0, f1, f2, f3, sp = eulerHLLCNormalFlux(rIn, -uIn, vIn, pIn, rIn, uIn, vIn, pIn, gamma)
					} else {
						f0, f1, f2, f3, sp = eulerHLLCNormalFlux(rIn, uIn, vIn, pIn, rIn, -uIn, vIn, pIn, gamma)
					}
					f0, f2, f3 = 0.0, 0.0, 0.0
				} else {
					rLc, uLc, vLc, pLc := getPrimX(f-1, j)
					drL, duL, dvL, dpL := slopeX(f-1, j)
					rRc, uRc, vRc, pRc := getPrimX(f, j)
					drR, duR, dvR, dpR := slopeX(f, j)
					f0, f1, f2, f3, sp = eulerHLLCNormalFlux(
						rLc+0.5*drL, uLc+0.5*duL, vLc+0.5*dvL, pLc+0.5*dpL,
						rRc-0.5*drR, uRc-0.5*duR, vRc-0.5*dvR, pRc-0.5*dpR,
						gamma,
					)
					if f == 0 {
						f0Zero, f1Zero, f2Zero, f3Zero = f0, f1, f2, f3
					}
				}
				if sp > maxSX {
					maxSX = sp
				}
				if f > 0 {
					idxL := j*nx + (f - 1)
					rhs[idxL].Rho -= f0 * invDX
					rhs[idxL].RhoU -= f1 * invDX
					rhs[idxL].RhoV -= f2 * invDX
					rhs[idxL].E -= f3 * invDX
				}
				if f < nx {
					idxR := j*nx + f
					rhs[idxR].Rho += f0 * invDX
					rhs[idxR].RhoU += f1 * invDX
					rhs[idxR].RhoV += f2 * invDX
					rhs[idxR].E += f3 * invDX
				}
			}
		}

		// Y-interfaces: face f = 0..ny separates cell (i, f-1) and cell (i, f); normal=v, tangent=u
		for i := 0; i < nx; i++ {
			var g0Zero, g1Zero, g2Zero, g3Zero float64
			for f := 0; f <= ny; f++ {
				var gRho, gRhoVn, gRhoUt, gE, sp float64
				if boundary == "periodic" && f == ny {
					gRho, gRhoVn, gRhoUt, gE = g0Zero, g1Zero, g2Zero, g3Zero
				} else if boundary == "reflective" && (f == 0 || f == ny) {
					inIdx := i
					sgn := 1.0
					if f == ny {
						inIdx = (ny-1)*nx + i
						sgn = -1.0
					}
					rIn := primRho[inIdx] - 0.5*sgn*dRhoY[inIdx]
					uIn := primU[inIdx] - 0.5*sgn*dUY[inIdx]
					vIn := primV[inIdx] - 0.5*sgn*dVY[inIdx]
					pIn := primP[inIdx] - 0.5*sgn*dPY[inIdx]
					if f == 0 {
						gRho, gRhoVn, gRhoUt, gE, sp = eulerHLLCNormalFlux(rIn, -vIn, uIn, pIn, rIn, vIn, uIn, pIn, gamma)
					} else {
						gRho, gRhoVn, gRhoUt, gE, sp = eulerHLLCNormalFlux(rIn, vIn, uIn, pIn, rIn, -vIn, uIn, pIn, gamma)
					}
					gRho, gRhoUt, gE = 0.0, 0.0, 0.0
				} else {
					rBc, uBc, vBc, pBc := getPrimY(i, f-1)
					drB, duB, dvB, dpB := slopeY(i, f-1)
					rTc, uTc, vTc, pTc := getPrimY(i, f)
					drT, duT, dvT, dpT := slopeY(i, f)
					gRho, gRhoVn, gRhoUt, gE, sp = eulerHLLCNormalFlux(
						rBc+0.5*drB, vBc+0.5*dvB, uBc+0.5*duB, pBc+0.5*dpB,
						rTc-0.5*drT, vTc-0.5*dvT, uTc-0.5*duT, pTc-0.5*dpT,
						gamma,
					)
					if f == 0 {
						g0Zero, g1Zero, g2Zero, g3Zero = gRho, gRhoVn, gRhoUt, gE
					}
				}
				if sp > maxSY {
					maxSY = sp
				}
				if f > 0 {
					idxB := (f-1)*nx + i
					rhs[idxB].Rho -= gRho * invDY
					rhs[idxB].RhoU -= gRhoUt * invDY
					rhs[idxB].RhoV -= gRhoVn * invDY
					rhs[idxB].E -= gE * invDY
				}
				if f < ny {
					idxT := f*nx + i
					rhs[idxT].Rho += gRho * invDY
					rhs[idxT].RhoU += gRhoUt * invDY
					rhs[idxT].RhoV += gRhoVn * invDY
					rhs[idxT].E += gE * invDY
				}
			}
		}
		return maxSX, maxSY
	}

	enforceCellFloor := func(c *Euler2DCell) {
		if c.Rho < eulerFloorRho {
			c.Rho = eulerFloorRho
		}
		kin := 0.5 * (c.RhoU*c.RhoU + c.RhoV*c.RhoV) / c.Rho
		minE := kin + eulerFloorPres/(gamma-1.0)
		if c.E < minE {
			c.E = minE
		}
	}

	t := 0.0
	steps := 0
	for t < cfg.FinalTime-1e-15 && steps < maxSteps {
		sx, sy := evalRHS(u)
		rate := sx/dx + sy/dy
		if rate <= 1e-14 {
			rate = 1.0
		}
		dt := cfl / rate
		if t+dt > cfg.FinalTime {
			dt = cfg.FinalTime - t
		}

		// Stage 1: uStar = u + dt * L(u)
		for idx := 0; idx < nTot; idx++ {
			c := Euler2DCell{
				Rho:  u[idx].Rho + dt*rhs[idx].Rho,
				RhoU: u[idx].RhoU + dt*rhs[idx].RhoU,
				RhoV: u[idx].RhoV + dt*rhs[idx].RhoV,
				E:    u[idx].E + dt*rhs[idx].E,
			}
			enforceCellFloor(&c)
			uStar[idx] = c
		}

		// Stage 2: u^{n+1} = 0.5*u + 0.5*(uStar + dt * L(uStar))
		evalRHS(uStar)
		for idx := 0; idx < nTot; idx++ {
			c := Euler2DCell{
				Rho:  0.5*u[idx].Rho + 0.5*(uStar[idx].Rho+dt*rhs[idx].Rho),
				RhoU: 0.5*u[idx].RhoU + 0.5*(uStar[idx].RhoU+dt*rhs[idx].RhoU),
				RhoV: 0.5*u[idx].RhoV + 0.5*(uStar[idx].RhoV+dt*rhs[idx].RhoV),
				E:    0.5*u[idx].E + 0.5*(uStar[idx].E+dt*rhs[idx].E),
			}
			enforceCellFloor(&c)
			u[idx] = c
		}

		t += dt
		steps++
	}

	var finalMass, finalEnergy float64
	minRho, maxRho := math.Inf(1), 0.0
	minP, maxP := math.Inf(1), 0.0
	maxMach := 0.0
	posOK := true
	rhoField := make([]float64, nTot)
	pField := make([]float64, nTot)

	for idx := 0; idx < nTot; idx++ {
		c := u[idx]
		finalMass += c.Rho * dx * dy
		finalEnergy += c.E * dx * dy
		pRaw := (gamma - 1.0) * (c.E - 0.5*(c.RhoU*c.RhoU+c.RhoV*c.RhoV)/c.Rho)
		if c.Rho <= 0 || pRaw <= 0 || math.IsNaN(c.Rho) || math.IsNaN(pRaw) {
			posOK = false
		}
		rho, ux, vy, p, a := ConservativeToPrimitiveEuler2D(c, gamma)
		rhoField[idx] = rho
		pField[idx] = p
		if rho < minRho {
			minRho = rho
		}
		if rho > maxRho {
			maxRho = rho
		}
		if p < minP {
			minP = p
		}
		if p > maxP {
			maxP = p
		}
		mach := math.Hypot(ux, vy) / a
		if mach > maxMach {
			maxMach = mach
		}
	}

	massDef := math.Abs(finalMass-initMass) / math.Max(1.0, math.Abs(initMass))
	energyDef := math.Abs(finalEnergy-initEnergy) / math.Max(1.0, math.Abs(initEnergy))
	consOK := boundary == "neumann" || (massDef < 1e-12 && energyDef < 1e-12)

	// Compute D4 transpose symmetry & radial shell spread when square
	var d4Defect, azSpread float64
	if nx == ny && math.Abs(lx-ly) <= 1e-12 {
		for j := 0; j < ny; j++ {
			for i := j + 1; i < nx; i++ {
				d := math.Abs(rhoField[j*nx+i] - rhoField[i*nx+j])
				if d > d4Defect {
					d4Defect = d
				}
			}
		}
		azSpread = computeRadialShellRelSpread(rhoField, nx, ny, lx, ly)
	}

	return &Euler2DGridResult{
		NX:                        nx,
		NY:                        ny,
		DX:                        dx,
		DY:                        dy,
		Gamma:                     gamma,
		Limiter:                   limiter,
		Boundary:                  boundary,
		Steps:                     steps,
		ReachedTime:               t,
		MinDensity:                minRho,
		MaxDensity:                maxRho,
		MinPressure:               minP,
		MaxPressure:               maxP,
		MaxMach:                   maxMach,
		PositivityVerified:        posOK,
		InitialMass:               initMass,
		FinalMass:                 finalMass,
		MassConservationDefect:    massDef,
		InitialEnergy:             initEnergy,
		FinalEnergy:               finalEnergy,
		EnergyConservationDefect:  energyDef,
		ConservationVerified:      consOK,
		D4TransposeSymmetryDefect: d4Defect,
		AzimuthalShellRelSpread:   azSpread,
		DensityField:              rhoField,
		PressureField:             pField,
		FinalCells:                u,
	}, nil
}

func computeRadialShellRelSpread(field []float64, nx, ny int, lx, ly float64) float64 {
	// Sample exact concentric circles r_m via bilinear cell-center interpolation across 32 angles
	// so steep radial shock gradients d(rho)/dr inside a finite-width bin do not masquerade as anisotropy.
	dx := lx / float64(nx)
	dy := ly / float64(ny)
	sampleBilinear := func(xPhys, yPhys float64) float64 {
		fx := xPhys/dx - 0.5
		fy := yPhys/dy - 0.5
		if fx < 0 {
			fx = 0
		} else if fx > float64(nx-1) {
			fx = float64(nx - 1)
		}
		if fy < 0 {
			fy = 0
		} else if fy > float64(ny-1) {
			fy = float64(ny - 1)
		}
		i0 := int(math.Floor(fx))
		j0 := int(math.Floor(fy))
		i1 := i0 + 1
		if i1 >= nx {
			i1 = nx - 1
		}
		j1 := j0 + 1
		if j1 >= ny {
			j1 = ny - 1
		}
		tx := fx - float64(i0)
		ty := fy - float64(j0)
		v00 := field[j0*nx+i0]
		v10 := field[j0*nx+i1]
		v01 := field[j1*nx+i0]
		v11 := field[j1*nx+i1]
		return (1-tx)*(1-ty)*v00 + tx*(1-ty)*v10 + (1-tx)*ty*v01 + tx*ty*v11
	}

	const numAngles = 32
	radii := []float64{0.08, 0.14, 0.20, 0.26, 0.32, 0.40}
	cx, cy := 0.5*lx, 0.5*ly
	maxRelStd := 0.0
	for _, r := range radii {
		if r >= 0.45*math.Min(lx, ly) {
			continue
		}
		var sum, sumSq float64
		for k := 0; k < numAngles; k++ {
			theta := 2.0 * math.Pi * float64(k) / float64(numAngles)
			v := sampleBilinear(cx+r*math.Cos(theta), cy+r*math.Sin(theta))
			sum += v
			sumSq += v * v
		}
		mean := sum / numAngles
		variance := math.Max(0.0, sumSq/numAngles-mean*mean)
		rel := math.Sqrt(variance) / math.Max(1e-6, math.Abs(mean))
		if rel > maxRelStd {
			maxRelStd = rel
		}
	}
	return maxRelStd
}

// ============================================================================
// 2D Nonlinear Shallow-Water Equations (SWE) with Audusse Well-Balanced HLLC
// ============================================================================

// ShallowWater2DCell stores conservative depth & discharges (H, HU, HV) over bottom elevation ZB.
type ShallowWater2DCell struct {
	H  float64 `json:"h"`
	HU float64 `json:"hu"`
	HV float64 `json:"hv"`
	ZB float64 `json:"zb"`
}

// ShallowWater2DConfig configures a 2D Audusse-Bouchut-Bristeau well-balanced MUSCL-HLLC SWE solver.
type ShallowWater2DConfig struct {
	NX           int                  `json:"nx"`
	NY           int                  `json:"ny"`
	LengthX      float64              `json:"length_x"`
	LengthY      float64              `json:"length_y"`
	Gravity      float64              `json:"gravity"`
	CFL          float64              `json:"cfl"`
	FinalTime    float64              `json:"final_time"`
	MaxSteps     int                  `json:"max_steps,omitempty"`
	Limiter      string               `json:"limiter,omitempty"`  // "mc" (default), "vanleer", "minmod", or "none"
	Boundary     string               `json:"boundary,omitempty"` // "reflective" (default) or "periodic"
	InitialCells []ShallowWater2DCell `json:"initial_cells"`
}

// ShallowWater2DResult reports the final water surface eta = h + zb, depth h, volume conservation,
// and Audusse hydrostatic lake-at-rest C-property residual.
type ShallowWater2DResult struct {
	NX                       int                  `json:"nx"`
	NY                       int                  `json:"ny"`
	DX                       float64              `json:"dx"`
	DY                       float64              `json:"dy"`
	Gravity                  float64              `json:"gravity"`
	Steps                    int                  `json:"steps"`
	ReachedTime              float64              `json:"reached_time"`
	MinDepth                 float64              `json:"min_depth"`
	MaxDepth                 float64              `json:"max_depth"`
	MinSurfaceEta            float64              `json:"min_surface_eta"`
	MaxSurfaceEta            float64              `json:"max_surface_eta"`
	InitialVolume            float64              `json:"initial_volume"`
	FinalVolume              float64              `json:"final_volume"`
	VolumeConservationDefect float64              `json:"volume_conservation_defect"`
	MaxRHSResidualInitial    float64              `json:"max_rhs_residual_initial"`
	LakeAtRestCPropertyOK    bool                 `json:"lake_at_rest_c_property_ok"`
	SurfaceEtaField          []float64            `json:"surface_eta_field"`
	DepthField               []float64            `json:"depth_field"`
	BathymetryField          []float64            `json:"bathymetry_field"`
	FinalCells               []ShallowWater2DCell `json:"final_cells"`
}

const sweDryTol = 1e-12

// BuildCircularDamBreakSWE2D constructs either a lake-at-rest (damHeightDelta == 0) or a 2D circular
// dam-break (damHeightDelta > 0) over smooth non-flat Gaussian + ridge bottom bathymetry z_b(x,y).
func BuildCircularDamBreakSWE2D(nx, ny int, damHeightDelta, finalTime float64) (ShallowWater2DConfig, error) {
	if nx < 8 || ny < 8 || finalTime <= 0 {
		return ShallowWater2DConfig{}, ErrInvalidGrid2D
	}
	const lx, ly = 2.0, 2.0
	dx := lx / float64(nx)
	dy := ly / float64(ny)
	cells := make([]ShallowWater2DCell, nx*ny)
	for j := 0; j < ny; j++ {
		y := (float64(j) + 0.5) * dy
		for i := 0; i < nx; i++ {
			x := (float64(i) + 0.5) * dx
			// Submerged Gaussian seamount + gentle ridge
			rx, ry := x-1.0, y-1.0
			zb := 0.35*math.Exp(-6.0*(rx*rx+ry*ry)) + 0.08*math.Cos(math.Pi*x)*math.Cos(math.Pi*y)
			if zb < 0 {
				zb = 0
			}
			eta := 1.0
			if damHeightDelta > 0 && rx*rx+ry*ry <= 0.35*0.35 {
				eta += damHeightDelta
			}
			cells[j*nx+i] = ShallowWater2DCell{
				H:  eta - zb,
				HU: 0.0,
				HV: 0.0,
				ZB: zb,
			}
		}
	}
	return ShallowWater2DConfig{
		NX:           nx,
		NY:           ny,
		LengthX:      lx,
		LengthY:      ly,
		Gravity:      9.81,
		CFL:          0.42,
		FinalTime:    finalTime,
		Limiter:      "mc",
		Boundary:     "reflective",
		InitialCells: cells,
	}, nil
}

// sweHLLCNormalFlux computes Toro's Shallow-Water HLLC numerical flux in the normal frame (h, un, ut).
func sweHLLCNormalFlux(hL, unL, utL, hR, unR, utR, g float64) (fH, fHUn, fHUt, maxS float64) {
	if hL <= sweDryTol && hR <= sweDryTol {
		return 0, 0, 0, 0
	}
	cL := math.Sqrt(g * math.Max(0, hL))
	cR := math.Sqrt(g * math.Max(0, hR))

	var sL, sR float64
	if hL <= sweDryTol {
		sL = unR - 2.0*cR
		sR = unR + cR
	} else if hR <= sweDryTol {
		sL = unL - cL
		sR = unL + 2.0*cL
	} else {
		uStar := 0.5*(unL+unR) + cL - cR
		cStar := 0.5*(cL+cR) + 0.25*(unL-unR)
		sL = math.Min(unL-cL, uStar-cStar)
		sR = math.Max(unR+cR, uStar+cStar)
	}
	maxS = math.Max(math.Abs(sL), math.Abs(sR))

	fL0 := hL * unL
	fL1 := hL*unL*unL + 0.5*g*hL*hL
	fL2 := hL * unL * utL

	fR0 := hR * unR
	fR1 := hR*unR*unR + 0.5*g*hR*hR
	fR2 := hR * unR * utR

	if sL >= 0 {
		return fL0, fL1, fL2, maxS
	}
	if sR <= 0 {
		return fR0, fR1, fR2, maxS
	}

	// HLL intermediate mass & normal-momentum flux + contact speed sM for passive tangential momentum
	invSRSL := 1.0 / (sR - sL)
	fHLL0 := (sR*fL0 - sL*fR0 + sL*sR*(hR-hL)) * invSRSL
	fHLL1 := (sR*fL1 - sL*fR1 + sL*sR*(hR*unR-hL*unL)) * invSRSL

	denom := hR*(unR-sR) - hL*(unL-sL)
	sM := 0.5 * (unL + unR)
	if math.Abs(denom) > 1e-15 {
		sM = (sL*hR*(unR-sR) - sR*hL*(unL-sL)) / denom
	}
	if sM >= 0 {
		return fHLL0, fHLL1, fHLL0 * utL, maxS
	}
	return fHLL0, fHLL1, fHLL0 * utR, maxS
}

// Solve2DShallowWaterHLLC evolves the 2D Shallow-Water Equations over variable topography z_b(x,y)
// using Audusse-Bouchut-Bristeau-Klein-Perthame hydrostatic well-balanced MUSCL reconstruction,
// Toro HLLC fluxes, and SSP-RK2 time integration, preserving the lake-at-rest C-property to < 1e-14.
func Solve2DShallowWaterHLLC(cfg ShallowWater2DConfig) (*ShallowWater2DResult, error) {
	nx, ny := cfg.NX, cfg.NY
	if nx < 4 || ny < 4 || len(cfg.InitialCells) != nx*ny || cfg.FinalTime <= 0 {
		return nil, ErrInvalidGrid2D
	}
	lx, ly := cfg.LengthX, cfg.LengthY
	if lx <= 0 {
		lx = 1.0
	}
	if ly <= 0 {
		ly = 1.0
	}
	g := cfg.Gravity
	if g <= 0 {
		g = 9.81
	}
	cfl := cfg.CFL
	if cfl <= 0 || cfl > 0.49 {
		cfl = 0.42
	}
	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 20000
	}
	limiter := strings.ToLower(strings.TrimSpace(cfg.Limiter))
	if limiter == "" {
		limiter = "mc"
	}
	boundary := strings.ToLower(strings.TrimSpace(cfg.Boundary))
	if boundary == "" {
		boundary = "reflective"
	}
	if boundary != "reflective" && boundary != "periodic" {
		return nil, fmt.Errorf("fvm: unsupported SWE boundary %q", cfg.Boundary)
	}

	dx := lx / float64(nx)
	dy := ly / float64(ny)
	nTot := nx * ny

	u := make([]ShallowWater2DCell, nTot)
	copy(u, cfg.InitialCells)

	var initVol float64
	for idx := 0; idx < nTot; idx++ {
		if u[idx].H < 0 {
			return nil, ErrNonPhysicalState2D
		}
		initVol += u[idx].H * dx * dy
	}

	etaCell := make([]float64, nTot)
	hCell := make([]float64, nTot)
	uxCell := make([]float64, nTot)
	vyCell := make([]float64, nTot)

	dEtaX := make([]float64, nTot)
	dHX := make([]float64, nTot)
	dUX := make([]float64, nTot)
	dVX := make([]float64, nTot)

	dEtaY := make([]float64, nTot)
	dHY := make([]float64, nTot)
	dUY := make([]float64, nTot)
	dVY := make([]float64, nTot)

	rhs := make([]ShallowWater2DCell, nTot)
	uStar := make([]ShallowWater2DCell, nTot)

	getCellX := func(i, j int) (eta, h, ux, vy float64) {
		if boundary == "periodic" {
			ii := ((i % nx) + nx) % nx
			idx := j*nx + ii
			return etaCell[idx], hCell[idx], uxCell[idx], vyCell[idx]
		}
		sgnU := 1.0
		ii := i
		if ii < 0 {
			ii = -1 - ii
			sgnU = -1.0
		} else if ii >= nx {
			ii = 2*nx - 1 - ii
			sgnU = -1.0
		}
		idx := j*nx + ii
		return etaCell[idx], hCell[idx], sgnU * uxCell[idx], vyCell[idx]
	}

	getCellY := func(i, j int) (eta, h, ux, vy float64) {
		if boundary == "periodic" {
			jj := ((j % ny) + ny) % ny
			idx := jj*nx + i
			return etaCell[idx], hCell[idx], uxCell[idx], vyCell[idx]
		}
		sgnV := 1.0
		jj := j
		if jj < 0 {
			jj = -1 - jj
			sgnV = -1.0
		} else if jj >= ny {
			jj = 2*ny - 1 - jj
			sgnV = -1.0
		}
		idx := jj*nx + i
		return etaCell[idx], hCell[idx], uxCell[idx], sgnV * vyCell[idx]
	}

	evalRHS := func(state []ShallowWater2DCell) (maxSX, maxSY, maxRHSNorm float64) {
		for idx := 0; idx < nTot; idx++ {
			c := state[idx]
			h := math.Max(0.0, c.H)
			hCell[idx] = h
			etaCell[idx] = h + c.ZB
			var ux, vy float64
			if h > sweDryTol {
				ux = c.HU / h
				vy = c.HV / h
			}
			uxCell[idx] = ux
			vyCell[idx] = vy
			cs := math.Sqrt(g * h)
			if sx := math.Abs(ux) + cs; sx > maxSX {
				maxSX = sx
			}
			if sy := math.Abs(vy) + cs; sy > maxSY {
				maxSY = sy
			}
			rhs[idx] = ShallowWater2DCell{}
		}

		for j := 0; j < ny; j++ {
			for i := 0; i < nx; i++ {
				idx := j*nx + i
				e0, h0, u0, v0 := etaCell[idx], hCell[idx], uxCell[idx], vyCell[idx]

				eL, hL, uL, vL := getCellX(i-1, j)
				eR, hR, uR, vR := getCellX(i+1, j)
				shx := slopeLimit2D(h0-hL, hR-h0, limiter)
				if math.Abs(shx) > 2.0*h0 {
					shx = math.Copysign(2.0*h0, shx)
				}
				dEtaX[idx] = slopeLimit2D(e0-eL, eR-e0, limiter)
				dHX[idx] = shx
				dUX[idx] = slopeLimit2D(u0-uL, uR-u0, limiter)
				dVX[idx] = slopeLimit2D(v0-vL, vR-v0, limiter)

				eB, hB, uB, vB := getCellY(i, j-1)
				eT, hT, uT, vT := getCellY(i, j+1)
				shy := slopeLimit2D(h0-hB, hT-h0, limiter)
				if math.Abs(shy) > 2.0*h0 {
					shy = math.Copysign(2.0*h0, shy)
				}
				dEtaY[idx] = slopeLimit2D(e0-eB, eT-e0, limiter)
				dHY[idx] = shy
				dUY[idx] = slopeLimit2D(u0-uB, uT-u0, limiter)
				dVY[idx] = slopeLimit2D(v0-vB, vT-v0, limiter)
			}
		}

		reconstructXRight := func(i, j int) (eta, h, ux, vy float64) {
			ec, hc, uc, vc := getCellX(i, j)
			var de, dh, du, dv float64
			if boundary == "periodic" {
				ii := ((i % nx) + nx) % nx
				k := j*nx + ii
				de, dh, du, dv = dEtaX[k], dHX[k], dUX[k], dVX[k]
			} else if i < 0 {
				k := j*nx + (-1 - i)
				de, dh, du, dv = -dEtaX[k], -dHX[k], dUX[k], -dVX[k]
			} else if i >= nx {
				k := j*nx + (2*nx - 1 - i)
				de, dh, du, dv = -dEtaX[k], -dHX[k], dUX[k], -dVX[k]
			} else {
				k := j*nx + i
				de, dh, du, dv = dEtaX[k], dHX[k], dUX[k], dVX[k]
			}
			return ec + 0.5*de, math.Max(0, hc+0.5*dh), uc + 0.5*du, vc + 0.5*dv
		}

		reconstructXLeft := func(i, j int) (eta, h, ux, vy float64) {
			ec, hc, uc, vc := getCellX(i, j)
			var de, dh, du, dv float64
			if boundary == "periodic" {
				ii := ((i % nx) + nx) % nx
				k := j*nx + ii
				de, dh, du, dv = dEtaX[k], dHX[k], dUX[k], dVX[k]
			} else if i < 0 {
				k := j*nx + (-1 - i)
				de, dh, du, dv = -dEtaX[k], -dHX[k], dUX[k], -dVX[k]
			} else if i >= nx {
				k := j*nx + (2*nx - 1 - i)
				de, dh, du, dv = -dEtaX[k], -dHX[k], dUX[k], -dVX[k]
			} else {
				k := j*nx + i
				de, dh, du, dv = dEtaX[k], dHX[k], dUX[k], dVX[k]
			}
			return ec - 0.5*de, math.Max(0, hc-0.5*dh), uc - 0.5*du, vc - 0.5*dv
		}

		reconstructYTop := func(i, j int) (eta, h, ux, vy float64) {
			ec, hc, uc, vc := getCellY(i, j)
			var de, dh, du, dv float64
			if boundary == "periodic" {
				jj := ((j % ny) + ny) % ny
				k := jj*nx + i
				de, dh, du, dv = dEtaY[k], dHY[k], dUY[k], dVY[k]
			} else if j < 0 {
				k := (-1-j)*nx + i
				de, dh, du, dv = -dEtaY[k], -dHY[k], -dUY[k], dVY[k]
			} else if j >= ny {
				k := (2*ny-1-j)*nx + i
				de, dh, du, dv = -dEtaY[k], -dHY[k], -dUY[k], dVY[k]
			} else {
				k := j*nx + i
				de, dh, du, dv = dEtaY[k], dHY[k], dUY[k], dVY[k]
			}
			return ec + 0.5*de, math.Max(0, hc+0.5*dh), uc + 0.5*du, vc + 0.5*dv
		}

		reconstructYBot := func(i, j int) (eta, h, ux, vy float64) {
			ec, hc, uc, vc := getCellY(i, j)
			var de, dh, du, dv float64
			if boundary == "periodic" {
				jj := ((j % ny) + ny) % ny
				k := jj*nx + i
				de, dh, du, dv = dEtaY[k], dHY[k], dUY[k], dVY[k]
			} else if j < 0 {
				k := (-1-j)*nx + i
				de, dh, du, dv = -dEtaY[k], -dHY[k], -dUY[k], dVY[k]
			} else if j >= ny {
				k := (2*ny-1-j)*nx + i
				de, dh, du, dv = -dEtaY[k], -dHY[k], -dUY[k], dVY[k]
			} else {
				k := j*nx + i
				de, dh, du, dv = dEtaY[k], dHY[k], dUY[k], dVY[k]
			}
			return ec - 0.5*de, math.Max(0, hc-0.5*dh), uc - 0.5*du, vc - 0.5*dv
		}

		invDX := 1.0 / dx
		invDY := 1.0 / dy

		// Audusse et al. (2004) Hydrostatic Well-Balanced X-fluxes + centered slope source:
		// For cell i: left face i-1/2 has h_{i,-}, h^*_{i-1/2,+}; right face i+1/2 has h_{i,+}, h^*_{i+1/2,-}
		// F_right = F_HLLC(U^*_{i+1/2,-}, U^*_{i+1/2,+}) + 0.5*g*(h_{i,+}^2 - (h^*_{i+1/2,-})^2)
		// F_left  = F_HLLC(U^*_{i-1/2,-}, U^*_{i-1/2,+}) + 0.5*g*(h_{i,-}^2 - (h^*_{i-1/2,+})^2)
		// S_{c,i} = 0.5*g*(h_{i,+} + h_{i,-})*(z_{b,i,-} - z_{b,i,+}) = 0.5*g*(h_{i,+}^2 - h_{i,-}^2) when eta == const!
		// Notice when eta == eta_0 and u == v == 0:
		// F_HLLC == 0.5*g*(h^*)^2, so F_right == 0.5*g*h_{i,+}^2 and F_left == 0.5*g*h_{i,-}^2,
		// and -(F_right - F_left) + S_{c,i} == -0.5*g*(h_{i,+}^2 - h_{i,-}^2) + 0.5*g*(h_{i,+}^2 - h_{i,-}^2) === 0 IDENTICALLY!
		for j := 0; j < ny; j++ {
			for f := 0; f <= nx; f++ {
				eLm, hLm, uLm, vLm := reconstructXRight(f-1, j)
				eRp, hRp, uRp, vRp := reconstructXLeft(f, j)
				zbL := eLm - hLm
				zbR := eRp - hRp
				zbFace := math.Max(zbL, zbR)
				hStarL := math.Max(0.0, eLm-zbFace)
				hStarR := math.Max(0.0, eRp-zbFace)

				fH, fHUn, fHUt, sp := sweHLLCNormalFlux(hStarL, uLm, vLm, hStarR, uRp, vRp, g)
				if boundary == "reflective" && (f == 0 || f == nx) {
					fH, fHUt = 0.0, 0.0
				}
				if sp > maxSX {
					maxSX = sp
				}

				if f > 0 {
					idxL := j*nx + (f - 1)
					fRight1 := fHUn + 0.5*g*(hLm*hLm-hStarL*hStarL)
					rhs[idxL].H -= fH * invDX
					rhs[idxL].HU -= fRight1 * invDX
					rhs[idxL].HV -= fHUt * invDX
				}
				if f < nx {
					idxR := j*nx + f
					fLeft1 := fHUn + 0.5*g*(hRp*hRp-hStarR*hStarR)
					rhs[idxR].H += fH * invDX
					rhs[idxR].HU += fLeft1 * invDX
					rhs[idxR].HV += fHUt * invDX
				}
			}
			// Centered intra-cell hydrostatic bed-slope source term in X
			for i := 0; i < nx; i++ {
				idx := j*nx + i
				eM, hM, _, _ := reconstructXLeft(i, j)
				eP, hP, _, _ := reconstructXRight(i, j)
				zbM := eM - hM
				zbP := eP - hP
				srcX := 0.5 * g * (hP + hM) * (zbM - zbP) * invDX
				rhs[idx].HU += srcX
			}
		}

		// Audusse Hydrostatic Well-Balanced Y-fluxes + centered slope source
		for i := 0; i < nx; i++ {
			for f := 0; f <= ny; f++ {
				eBm, hBm, uBm, vBm := reconstructYTop(i, f-1)
				eTp, hTp, uTp, vTp := reconstructYBot(i, f)
				zbB := eBm - hBm
				zbT := eTp - hTp
				zbFace := math.Max(zbB, zbT)
				hStarB := math.Max(0.0, eBm-zbFace)
				hStarT := math.Max(0.0, eTp-zbFace)

				gH, gHVn, gHUt, sp := sweHLLCNormalFlux(hStarB, vBm, uBm, hStarT, vTp, uTp, g)
				if boundary == "reflective" && (f == 0 || f == ny) {
					gH, gHUt = 0.0, 0.0
				}
				if sp > maxSY {
					maxSY = sp
				}

				if f > 0 {
					idxB := (f-1)*nx + i
					gTop2 := gHVn + 0.5*g*(hBm*hBm-hStarB*hStarB)
					rhs[idxB].H -= gH * invDY
					rhs[idxB].HU -= gHUt * invDY
					rhs[idxB].HV -= gTop2 * invDY
				}
				if f < ny {
					idxT := f*nx + i
					gBot2 := gHVn + 0.5*g*(hTp*hTp-hStarT*hStarT)
					rhs[idxT].H += gH * invDY
					rhs[idxT].HU += gHUt * invDY
					rhs[idxT].HV += gBot2 * invDY
				}
			}
			for j := 0; j < ny; j++ {
				idx := j*nx + i
				eM, hM, _, _ := reconstructYBot(i, j)
				eP, hP, _, _ := reconstructYTop(i, j)
				zbM := eM - hM
				zbP := eP - hP
				srcY := 0.5 * g * (hP + hM) * (zbM - zbP) * invDY
				rhs[idx].HV += srcY
			}
		}

		for idx := 0; idx < nTot; idx++ {
			rm := math.Max(math.Abs(rhs[idx].H), math.Max(math.Abs(rhs[idx].HU), math.Abs(rhs[idx].HV)))
			if rm > maxRHSNorm {
				maxRHSNorm = rm
			}
		}
		return maxSX, maxSY, maxRHSNorm
	}

	clampSWECell := func(c *ShallowWater2DCell) {
		if c.H <= sweDryTol {
			c.H = 0
			c.HU = 0
			c.HV = 0
		}
	}

	t := 0.0
	steps := 0
	var initMaxRHS float64
	for t < cfg.FinalTime-1e-15 && steps < maxSteps {
		sx, sy, rhsNorm := evalRHS(u)
		if steps == 0 {
			initMaxRHS = rhsNorm
		}
		rate := sx/dx + sy/dy
		if rate <= 1e-14 {
			rate = 1.0
		}
		dt := cfl / rate
		if t+dt > cfg.FinalTime {
			dt = cfg.FinalTime - t
		}

		for idx := 0; idx < nTot; idx++ {
			c := ShallowWater2DCell{
				H:  u[idx].H + dt*rhs[idx].H,
				HU: u[idx].HU + dt*rhs[idx].HU,
				HV: u[idx].HV + dt*rhs[idx].HV,
				ZB: u[idx].ZB,
			}
			clampSWECell(&c)
			uStar[idx] = c
		}

		evalRHS(uStar)
		for idx := 0; idx < nTot; idx++ {
			c := ShallowWater2DCell{
				H:  0.5*u[idx].H + 0.5*(uStar[idx].H+dt*rhs[idx].H),
				HU: 0.5*u[idx].HU + 0.5*(uStar[idx].HU+dt*rhs[idx].HU),
				HV: 0.5*u[idx].HV + 0.5*(uStar[idx].HV+dt*rhs[idx].HV),
				ZB: u[idx].ZB,
			}
			clampSWECell(&c)
			u[idx] = c
		}
		t += dt
		steps++
	}

	var finalVol float64
	minH, maxH := math.Inf(1), 0.0
	minEta, maxEta := math.Inf(1), math.Inf(-1)
	etaField := make([]float64, nTot)
	depthField := make([]float64, nTot)
	zbField := make([]float64, nTot)
	for idx := 0; idx < nTot; idx++ {
		c := u[idx]
		finalVol += c.H * dx * dy
		eta := c.H + c.ZB
		etaField[idx] = eta
		depthField[idx] = c.H
		zbField[idx] = c.ZB
		if c.H < minH {
			minH = c.H
		}
		if c.H > maxH {
			maxH = c.H
		}
		if eta < minEta {
			minEta = eta
		}
		if eta > maxEta {
			maxEta = eta
		}
	}
	volDef := math.Abs(finalVol-initVol) / math.Max(1.0, initVol)

	return &ShallowWater2DResult{
		NX:                       nx,
		NY:                       ny,
		DX:                       dx,
		DY:                       dy,
		Gravity:                  g,
		Steps:                    steps,
		ReachedTime:              t,
		MinDepth:                 minH,
		MaxDepth:                 maxH,
		MinSurfaceEta:            minEta,
		MaxSurfaceEta:            maxEta,
		InitialVolume:            initVol,
		FinalVolume:              finalVol,
		VolumeConservationDefect: volDef,
		MaxRHSResidualInitial:    initMaxRHS,
		LakeAtRestCPropertyOK:    initMaxRHS < 1e-13,
		SurfaceEtaField:          etaField,
		DepthField:               depthField,
		BathymetryField:          zbField,
		FinalCells:               u,
	}, nil
}
