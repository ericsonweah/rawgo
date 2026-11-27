package waveeq

import (
	"fmt"
	"math"
	"strings"
)

// GaussianPulse specifies an initial Gaussian displacement packet u(x,y,0) = A * exp(-((x-x0)^2+(y-y0)^2)/(2*sigma^2)).
type GaussianPulse struct {
	X0        float64 `json:"x0"`
	Y0        float64 `json:"y0"`
	Amplitude float64 `json:"amplitude"`
	Sigma     float64 `json:"sigma"`
}

// StandingMode specifies an exact standing eigenmode u(x,y,0) = A * sin(mx*pi*x/Lx) * sin(my*pi*y/Ly) for Dirichlet boxes.
type StandingMode struct {
	ModeX     int     `json:"mode_x"`
	ModeY     int     `json:"mode_y"`
	Amplitude float64 `json:"amplitude"`
}

// WaveSimulationRequest configures a 1D or 2D hyperbolic wave equation FDTD simulation.
type WaveSimulationRequest struct {
	Nx           int             `json:"nx"`
	Ny           int             `json:"ny"` // <= 1 means 1D wave equation
	Dx           float64         `json:"dx"`
	Dy           float64         `json:"dy"`
	Dt           float64         `json:"dt"`
	WaveSpeed    float64         `json:"wave_speed"`
	Damping      float64         `json:"damping"`
	Steps        int             `json:"steps"`
	Boundary     string          `json:"boundary"` // "dirichlet", "neumann", or "mur" (absorbing)
	Pulses       []GaussianPulse `json:"pulses"`
	StandingMode *StandingMode   `json:"standing_mode,omitempty"`
}

// WaveSimulationResult reports the FDTD wave field evolution, CFL number, mechanical energy trajectory, and modal L2 error.
type WaveSimulationResult struct {
	Dimension          int       `json:"dimension"`
	Nx                 int       `json:"nx"`
	Ny                 int       `json:"ny"`
	Steps              int       `json:"steps"`
	Boundary           string    `json:"boundary"`
	CourantNumber      float64   `json:"courant_number"`
	CFLStable          bool      `json:"cfl_stable"`
	InitialEnergy      float64   `json:"initial_energy"`
	FinalEnergy        float64   `json:"final_energy"`
	RelativeEnergyDrift float64  `json:"relative_energy_drift"`
	MaxDisplacement    float64   `json:"max_displacement"`
	StandingWaveL2Err  float64   `json:"standing_wave_l2_error"`
	CenterlineProfile  []float64 `json:"centerline_profile"`
	EnergyHistory      []float64 `json:"energy_history"`
}

// SimulateHyperbolicWaveFDTD solves the 1D or 2D second-order hyperbolic wave equation
// u_tt = c^2 * Laplacian(u) - gamma * u_t using explicit second-order central Leapfrog FDTD.
func SimulateHyperbolicWaveFDTD(req WaveSimulationRequest) (WaveSimulationResult, error) {
	if req.Nx < 5 || req.Nx > 512 {
		return WaveSimulationResult{}, fmt.Errorf("waveeq: nx must be in [5, 512]")
	}
	ny := req.Ny
	if ny <= 1 {
		ny = 1
	} else if ny < 5 || ny > 512 {
		return WaveSimulationResult{}, fmt.Errorf("waveeq: ny must be 1 (for 1D) or in [5, 512] (for 2D)")
	}
	dx := req.Dx
	if dx <= 0 {
		dx = 1.0 / float64(req.Nx-1)
	}
	dy := req.Dy
	if dy <= 0 {
		if ny > 1 {
			dy = 1.0 / float64(ny-1)
		} else {
			dy = dx
		}
	}
	c := req.WaveSpeed
	if c <= 0 {
		c = 1.0
	}
	dt := req.Dt
	invGridSq := 1.0 / (dx * dx)
	if ny > 1 {
		invGridSq += 1.0 / (dy * dy)
	}
	maxDt := 1.0 / (c * math.Sqrt(invGridSq))
	if dt <= 0 {
		dt = 0.5 * maxDt
	}
	courant := c * dt * math.Sqrt(invGridSq)
	if courant > 1.0+1e-12 {
		return WaveSimulationResult{
			CourantNumber: courant,
			CFLStable:     false,
		}, fmt.Errorf("waveeq: CFL stability condition violated (Courant number %.4f > 1.0)", courant)
	}

	steps := req.Steps
	if steps <= 0 {
		steps = 60
	}
	if steps > 10000 {
		return WaveSimulationResult{}, fmt.Errorf("waveeq: steps exceeds 10000")
	}

	boundary := strings.ToLower(strings.TrimSpace(req.Boundary))
	if boundary == "" {
		boundary = "dirichlet"
	}
	if boundary != "dirichlet" && boundary != "neumann" && boundary != "mur" {
		return WaveSimulationResult{}, fmt.Errorf("waveeq: unsupported boundary condition %q", req.Boundary)
	}

	nx := req.Nx
	size := nx * ny
	uPrev := make([]float64, size)
	uCurr := make([]float64, size)
	uNext := make([]float64, size)

	idx := func(ix, iy int) int {
		return iy*nx + ix
	}

	lx := float64(nx-1) * dx
	ly := float64(ny-1) * dy
	if ly <= 0 {
		ly = 1.0
	}

	// Initialize u(x,y,0)
	if req.StandingMode != nil && req.StandingMode.Amplitude != 0 {
		mx := req.StandingMode.ModeX
		if mx <= 0 {
			mx = 1
		}
		my := req.StandingMode.ModeY
		if my <= 0 {
			my = 1
		}
		amp := req.StandingMode.Amplitude
		for iy := 0; iy < ny; iy++ {
			y := float64(iy) * dy
			sy := 1.0
			if ny > 1 {
				sy = math.Sin(float64(my) * math.Pi * y / ly)
			}
			for ix := 0; ix < nx; ix++ {
				x := float64(ix) * dx
				sx := math.Sin(float64(mx) * math.Pi * x / lx)
				uCurr[idx(ix, iy)] = amp * sx * sy
			}
		}
	} else {
		pulses := req.Pulses
		if len(pulses) == 0 {
			pulses = []GaussianPulse{
				{
					X0:        0.5 * lx,
					Y0:        0.5 * ly,
					Amplitude: 1.0,
					Sigma:     0.1 * lx,
				},
			}
		}
		for iy := 0; iy < ny; iy++ {
			y := float64(iy) * dy
			for ix := 0; ix < nx; ix++ {
				x := float64(ix) * dx
				val := 0.0
				for _, p := range pulses {
					sig := p.Sigma
					if sig <= 0 {
						sig = 0.1 * lx
					}
					r2 := (x - p.X0) * (x - p.X0)
					if ny > 1 {
						r2 += (y - p.Y0) * (y - p.Y0)
					}
					val += p.Amplitude * math.Exp(-r2/(2.0*sig*sig))
				}
				uCurr[idx(ix, iy)] = val
			}
		}
		if boundary == "dirichlet" {
			for iy := 0; iy < ny; iy++ {
				uCurr[idx(0, iy)] = 0
				uCurr[idx(nx-1, iy)] = 0
			}
			if ny > 1 {
				for ix := 0; ix < nx; ix++ {
					uCurr[idx(ix, 0)] = 0
					uCurr[idx(ix, ny-1)] = 0
				}
			}
		}
	}

	rx2 := (c * dt / dx) * (c * dt / dx)
	ry2 := 0.0
	if ny > 1 {
		ry2 = (c * dt / dy) * (c * dt / dy)
	}
	gamma := req.Damping
	if gamma < 0 {
		gamma = 0
	}

	laplacian := func(u []float64, ix, iy int) float64 {
		cVal := u[idx(ix, iy)]
		lap := rx2 * (u[idx(ix+1, iy)] - 2.0*cVal + u[idx(ix-1, iy)])
		if ny > 1 {
			lap += ry2 * (u[idx(ix, iy+1)] - 2.0*cVal + u[idx(ix, iy-1)])
		}
		return lap
	}

	applyBoundary := func(next, curr []float64) {
		switch boundary {
		case "dirichlet":
			for iy := 0; iy < ny; iy++ {
				next[idx(0, iy)] = 0
				next[idx(nx-1, iy)] = 0
			}
			if ny > 1 {
				for ix := 0; ix < nx; ix++ {
					next[idx(ix, 0)] = 0
					next[idx(ix, ny-1)] = 0
				}
			}
		case "neumann":
			for iy := 0; iy < ny; iy++ {
				next[idx(0, iy)] = next[idx(1, iy)]
				next[idx(nx-1, iy)] = next[idx(nx-2, iy)]
			}
			if ny > 1 {
				for ix := 0; ix < nx; ix++ {
					next[idx(ix, 0)] = next[idx(ix, 1)]
					next[idx(ix, ny-1)] = next[idx(ix, ny-2)]
				}
			}
		case "mur":
			// First-order Mur absorbing boundary condition:
			// u^{n+1}_0 = u^n_1 + ((c*dt - dx)/(c*dt + dx)) * (u^{n+1}_1 - u^n_0)
			cx := (c*dt - dx) / (c*dt + dx)
			for iy := 0; iy < ny; iy++ {
				next[idx(0, iy)] = curr[idx(1, iy)] + cx*(next[idx(1, iy)]-curr[idx(0, iy)])
				next[idx(nx-1, iy)] = curr[idx(nx-2, iy)] + cx*(next[idx(nx-2, iy)]-curr[idx(nx-1, iy)])
			}
			if ny > 1 {
				cy := (c*dt - dy) / (c*dt + dy)
				for ix := 0; ix < nx; ix++ {
					next[idx(ix, 0)] = curr[idx(ix, 1)] + cy*(next[idx(ix, 1)]-curr[idx(ix, 0)])
					next[idx(ix, ny-1)] = curr[idx(ix, ny-2)] + cy*(next[idx(ix, ny-2)]-curr[idx(ix, ny-1)])
				}
			}
		}
	}

	// Second-order Taylor start for step 1 from zero initial velocity (u_t(x,y,0) = 0):
	// u^1 = u^0 + 0.5 * dt^2 * c^2 * Laplacian(u^0)
	copy(uPrev, uCurr)
	yStart, yEnd := 0, 1
	if ny > 1 {
		yStart, yEnd = 1, ny-1
	}
	for iy := yStart; iy < yEnd; iy++ {
		for ix := 1; ix < nx-1; ix++ {
			uNext[idx(ix, iy)] = uCurr[idx(ix, iy)] + 0.5*laplacian(uCurr, ix, iy)
		}
	}
	applyBoundary(uNext, uCurr)

	// Discrete mechanical energy E^n = 0.5 * sum [ ((u^{n}-u^{n-1})/dt)^2 + c^2 |grad u|^2 ] dV
	// More specifically, the exact discrete Leapfrog invariant for 1D/2D wave equation is:
	// E^{n+1/2} = 0.5 * sum [ ((u^{n+1}-u^n)/dt)^2 * dV + c^2 * sum_edges ((u^{n+1}_{i+1}-u^{n+1}_i)/dx) * ((u^n_{i+1}-u^n_i)/dx) * dV ]
	computeLeapfrogEnergy := func(uNew, uOld []float64) float64 {
		dV := dx
		if ny > 1 {
			dV = dx * dy
		}
		kin := 0.0
		pot := 0.0
		for i := 0; i < size; i++ {
			vel := (uNew[i] - uOld[i]) / dt
			kin += 0.5 * vel * vel * dV
		}
		for iy := 0; iy < ny; iy++ {
			for ix := 0; ix < nx-1; ix++ {
				gNew := (uNew[idx(ix+1, iy)] - uNew[idx(ix, iy)]) / dx
				gOld := (uOld[idx(ix+1, iy)] - uOld[idx(ix, iy)]) / dx
				pot += 0.5 * c * c * gNew * gOld * dV
			}
		}
		if ny > 1 {
			for iy := 0; iy < ny-1; iy++ {
				for ix := 0; ix < nx; ix++ {
					gNew := (uNew[idx(ix, iy+1)] - uNew[idx(ix, iy)]) / dy
					gOld := (uOld[idx(ix, iy+1)] - uOld[idx(ix, iy)]) / dy
					pot += 0.5 * c * c * gNew * gOld * dV
				}
			}
		}
		return kin + pot
	}

	energyHist := make([]float64, 0, steps)
	initEnergy := computeLeapfrogEnergy(uNext, uCurr)
	energyHist = append(energyHist, initEnergy)

	copy(uPrev, uCurr)
	copy(uCurr, uNext)

	dampFactor := 0.5 * gamma * dt
	denom := 1.0 + dampFactor
	numPrev := 1.0 - dampFactor

	for step := 2; step <= steps; step++ {
		for iy := yStart; iy < yEnd; iy++ {
			for ix := 1; ix < nx-1; ix++ {
				id := idx(ix, iy)
				uNext[id] = (2.0*uCurr[id] - numPrev*uPrev[id] + laplacian(uCurr, ix, iy)) / denom
			}
		}
		applyBoundary(uNext, uCurr)
		e := computeLeapfrogEnergy(uNext, uCurr)
		energyHist = append(energyHist, e)
		copy(uPrev, uCurr)
		copy(uCurr, uNext)
	}

	finalEnergy := energyHist[len(energyHist)-1]
	relDrift := 0.0
	if math.Abs(initEnergy) > 1e-15 {
		relDrift = math.Abs(finalEnergy-initEnergy) / math.Abs(initEnergy)
	}

	maxDisp := 0.0
	for _, v := range uCurr {
		if math.Abs(v) > maxDisp {
			maxDisp = math.Abs(v)
		}
	}

	// If StandingMode was configured with Dirichlet and zero damping, compute analytical L2 error at t = steps * dt
	standingL2 := 0.0
	if req.StandingMode != nil && req.StandingMode.Amplitude != 0 && boundary == "dirichlet" && gamma == 0 {
		mx := req.StandingMode.ModeX
		if mx <= 0 {
			mx = 1
		}
		my := req.StandingMode.ModeY
		if my <= 0 {
			my = 1
		}
		kx := float64(mx) * math.Pi / lx
		ky := 0.0
		if ny > 1 {
			ky = float64(my) * math.Pi / ly
		}
		omega := c * math.Sqrt(kx*kx+ky*ky)
		tFinal := float64(steps) * dt
		cosWt := math.Cos(omega * tFinal)
		sumSq := 0.0
		for iy := 0; iy < ny; iy++ {
			y := float64(iy) * dy
			sy := 1.0
			if ny > 1 {
				sy = math.Sin(ky * y)
			}
			for ix := 0; ix < nx; ix++ {
				x := float64(ix) * dx
				exact := req.StandingMode.Amplitude * math.Sin(kx*x) * sy * cosWt
				diff := uCurr[idx(ix, iy)] - exact
				sumSq += diff * diff
			}
		}
		standingL2 = math.Sqrt(sumSq / float64(size))
	}

	midY := ny / 2
	centerline := make([]float64, nx)
	for ix := 0; ix < nx; ix++ {
		centerline[ix] = uCurr[idx(ix, midY)]
	}

	dim := 1
	if ny > 1 {
		dim = 2
	}

	return WaveSimulationResult{
		Dimension:           dim,
		Nx:                  nx,
		Ny:                  ny,
		Steps:               steps,
		Boundary:            boundary,
		CourantNumber:       courant,
		CFLStable:           true,
		InitialEnergy:       initEnergy,
		FinalEnergy:         finalEnergy,
		RelativeEnergyDrift: relDrift,
		MaxDisplacement:     maxDisp,
		StandingWaveL2Err:   standingL2,
		CenterlineProfile:   centerline,
		EnergyHistory:       energyHist,
	}, nil
}
