// Package lbm implements a zero-dependency 2D Lattice Boltzmann Method (D2Q9)
// fluid dynamics solver with Bhatnagar-Gross-Krook (BGK) collision, bounce-back
// obstacle boundaries, vorticity curl recovery, and Darcy permeability estimation.
package lbm

import (
	"errors"
	"math"
)

// D2Q9 discrete lattice velocities:
// 0: (0,0), 1: (1,0), 2: (0,1), 3: (-1,0), 4: (0,-1),
// 5: (1,1), 6: (-1,1), 7: (-1,-1), 8: (1,-1)
var (
	cx = [9]int{0, 1, 0, -1, 0, 1, -1, -1, 1}
	cy = [9]int{0, 0, 1, 0, -1, 1, 1, -1, -1}
	wt = [9]float64{
		4.0 / 9.0,
		1.0 / 9.0, 1.0 / 9.0, 1.0 / 9.0, 1.0 / 9.0,
		1.0 / 36.0, 1.0 / 36.0, 1.0 / 36.0, 1.0 / 36.0,
	}
	opp = [9]int{0, 3, 4, 1, 2, 7, 8, 5, 6}
)

// Config parameterizes a D2Q9 Lattice Boltzmann simulation.
type Config struct {
	Width      int      `json:"width"`
	Height     int      `json:"height"`
	Tau        float64  `json:"tau"`        // relaxation time (> 0.5)
	ForceX     float64  `json:"forceX"`     // body force along +x
	ForceY     float64  `json:"forceY"`     // body force along +y
	Steps      int      `json:"steps"`      // time steps to evolve
	Obstacles  [][]bool `json:"obstacles"`  // [y][x] solid mask (optional)
	InitialRho float64  `json:"initialRho"` // default 1.0
}

// FieldSummary summarizes the macroscopic state of a D2Q9 simulation.
type FieldSummary struct {
	Width              int         `json:"width"`
	Height             int         `json:"height"`
	Steps              int         `json:"steps"`
	KinematicViscosity float64     `json:"kinematicViscosity"`
	TotalMassInitial   float64     `json:"totalMassInitial"`
	TotalMassFinal     float64     `json:"totalMassFinal"`
	MassDrift          float64     `json:"massDrift"`
	MeanUx             float64     `json:"meanUx"`
	MeanUy             float64     `json:"meanUy"`
	MaxSpeed           float64     `json:"maxSpeed"`
	MaxAbsVorticity    float64     `json:"maxAbsVorticity"`
	MeanKineticEnergy  float64     `json:"meanKineticEnergy"`
	DarcyPermeability  float64     `json:"darcyPermeability"`
	Porosity           float64     `json:"porosity"`
	UxField            [][]float64 `json:"uxField"`
	UyField            [][]float64 `json:"uyField"`
	VorticityField     [][]float64 `json:"vorticityField"`
}

func feq(i int, rho, ux, uy float64) float64 {
	eu := float64(cx[i])*ux + float64(cy[i])*uy
	u2 := ux*ux + uy*uy
	return wt[i] * rho * (1.0 + 3.0*eu + 4.5*eu*eu - 1.5*u2)
}

// SimulateD2Q9 runs a D2Q9 BGK Lattice Boltzmann fluid simulation.
func SimulateD2Q9(cfg Config) (FieldSummary, error) {
	if cfg.Width < 3 || cfg.Height < 3 {
		return FieldSummary{}, errors.New("lbm: width and height must be >= 3")
	}
	if cfg.Tau <= 0.5 || math.IsNaN(cfg.Tau) || math.IsInf(cfg.Tau, 0) {
		return FieldSummary{}, errors.New("lbm: relaxation time tau must be > 0.5")
	}
	if cfg.Steps <= 0 {
		cfg.Steps = 50
	}
	rho0 := cfg.InitialRho
	if rho0 <= 0 {
		rho0 = 1.0
	}

	W, H := cfg.Width, cfg.Height
	solid := make([][]bool, H)
	fluidNodes := 0
	for y := 0; y < H; y++ {
		solid[y] = make([]bool, W)
		for x := 0; x < W; x++ {
			if y < len(cfg.Obstacles) && x < len(cfg.Obstacles[y]) && cfg.Obstacles[y][x] {
				solid[y][x] = true
			} else {
				fluidNodes++
			}
		}
	}
	if fluidNodes == 0 {
		return FieldSummary{}, errors.New("lbm: domain contains zero fluid nodes")
	}

	// f[y*W + x][9]
	f := make([][9]float64, W*H)
	fNext := make([][9]float64, W*H)

	initialMass := 0.0
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			idx := y*W + x
			if solid[y][x] {
				continue
			}
			for i := 0; i < 9; i++ {
				f[idx][i] = feq(i, rho0, 0, 0)
				initialMass += f[idx][i]
			}
		}
	}

	omega := 1.0 / cfg.Tau
	nu := (cfg.Tau - 0.5) / 3.0

	for step := 0; step < cfg.Steps; step++ {
		// 1. Collision + body force on fluid nodes; bounce-back on solid nodes
		for y := 0; y < H; y++ {
			for x := 0; x < W; x++ {
				idx := y*W + x
				if solid[y][x] {
					continue
				}
				var rho, jx, jy float64
				for i := 0; i < 9; i++ {
					fi := f[idx][i]
					rho += fi
					jx += fi * float64(cx[i])
					jy += fi * float64(cy[i])
				}
				ux := (jx + 0.5*cfg.ForceX) / rho
				uy := (jy + 0.5*cfg.ForceY) / rho
				for i := 0; i < 9; i++ {
					eq := feq(i, rho, ux, uy)
					forceTerm := 3.0 * wt[i] * (float64(cx[i])*cfg.ForceX + float64(cy[i])*cfg.ForceY)
					f[idx][i] = f[idx][i] - omega*(f[idx][i]-eq) + (1.0-0.5*omega)*forceTerm
				}
			}
		}

		// 2. Streaming with midway bounce-back off solid obstacles
		for y := 0; y < H; y++ {
			for x := 0; x < W; x++ {
				idx := y*W + x
				if solid[y][x] {
					continue
				}
				for i := 0; i < 9; i++ {
					nx := (x + cx[i] + W) % W
					ny := (y + cy[i] + H) % H
					if solid[ny][nx] {
						// Bounce back into opposite direction at same node
						fNext[idx][opp[i]] = f[idx][i]
					} else {
						nIdx := ny*W + nx
						fNext[nIdx][i] = f[idx][i]
					}
				}
			}
		}
		f, fNext = fNext, f
	}

	// Recover macroscopic fields
	uxField := make([][]float64, H)
	uyField := make([][]float64, H)
	vortField := make([][]float64, H)
	for y := 0; y < H; y++ {
		uxField[y] = make([]float64, W)
		uyField[y] = make([]float64, W)
		vortField[y] = make([]float64, W)
	}

	finalMass := 0.0
	var sumUx, sumUy, maxSpeed, sumKE float64
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			if solid[y][x] {
				continue
			}
			idx := y*W + x
			var rho, jx, jy float64
			for i := 0; i < 9; i++ {
				fi := f[idx][i]
				rho += fi
				jx += fi * float64(cx[i])
				jy += fi * float64(cy[i])
			}
			finalMass += rho
			ux := (jx + 0.5*cfg.ForceX) / rho
			uy := (jy + 0.5*cfg.ForceY) / rho
			uxField[y][x] = ux
			uyField[y][x] = uy
			sumUx += ux
			sumUy += uy
			sp := math.Hypot(ux, uy)
			if sp > maxSpeed {
				maxSpeed = sp
			}
			sumKE += 0.5 * rho * (ux*ux + uy*uy)
		}
	}

	// Central-difference vorticity curl omega_z = d(uy)/dx - d(ux)/dy
	maxVort := 0.0
	for y := 0; y < H; y++ {
		yp := (y + 1) % H
		ym := (y - 1 + H) % H
		for x := 0; x < W; x++ {
			if solid[y][x] {
				continue
			}
			xp := (x + 1) % W
			xm := (x - 1 + W) % W
			duydx := 0.5 * (uyField[y][xp] - uyField[y][xm])
			duxdy := 0.5 * (uxField[yp][x] - uxField[ym][x])
			w := duydx - duxdy
			vortField[y][x] = w
			if math.Abs(w) > maxVort {
				maxVort = math.Abs(w)
			}
		}
	}

	totalCells := float64(W * H)
	porosity := float64(fluidNodes) / totalCells
	superficialUx := sumUx / totalCells
	darcyK := 0.0
	if math.Abs(cfg.ForceX) > 1e-15 {
		darcyK = superficialUx * nu / cfg.ForceX
	}

	return FieldSummary{
		Width:              W,
		Height:             H,
		Steps:              cfg.Steps,
		KinematicViscosity: nu,
		TotalMassInitial:   initialMass,
		TotalMassFinal:     finalMass,
		MassDrift:          math.Abs(finalMass - initialMass),
		MeanUx:             sumUx / float64(fluidNodes),
		MeanUy:             sumUy / float64(fluidNodes),
		MaxSpeed:           maxSpeed,
		MaxAbsVorticity:    maxVort,
		MeanKineticEnergy:  sumKE / float64(fluidNodes),
		DarcyPermeability:  darcyK,
		Porosity:           porosity,
		UxField:            uxField,
		UyField:            uyField,
		VorticityField:     vortField,
	}, nil
}
