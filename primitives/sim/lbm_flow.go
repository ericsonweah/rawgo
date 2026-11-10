package sim

import (
	"errors"
	"math"
)

// DatacenterAirflowLBMReport summarizes 2D D2Q9 Lattice Boltzmann cooling airflow
// across server rack obstacles inside a simulation domain.
type DatacenterAirflowLBMReport struct {
	Width             int     `json:"width"`
	Height            int     `json:"height"`
	Steps             int     `json:"steps"`
	MeanAirflowUx     float64 `json:"meanAirflowUx"`
	MaxWakeVorticity  float64 `json:"maxWakeVorticity"`
	DarcyPermeability float64 `json:"darcyPermeability"`
	MassDrift         float64 `json:"massDrift"`
}

// SimulateDatacenterAirflowLBM2D runs a native D2Q9 BGK airflow simulation across rack obstacles.
func SimulateDatacenterAirflowLBM2D(width, height, steps int, tau, fanForceX float64, rackObstacles [][]bool) (DatacenterAirflowLBMReport, error) {
	if width < 3 || height < 3 {
		return DatacenterAirflowLBMReport{}, errors.New("sim: width and height must be >= 3")
	}
	if tau <= 0.5 {
		return DatacenterAirflowLBMReport{}, errors.New("sim: tau must be > 0.5")
	}
	if steps <= 0 {
		steps = 40
	}
	cx := [9]int{0, 1, 0, -1, 0, 1, -1, -1, 1}
	cy := [9]int{0, 0, 1, 0, -1, 1, 1, -1, -1}
	wt := [9]float64{4.0 / 9.0, 1.0 / 9.0, 1.0 / 9.0, 1.0 / 9.0, 1.0 / 9.0, 1.0 / 36.0, 1.0 / 36.0, 1.0 / 36.0, 1.0 / 36.0}
	opp := [9]int{0, 3, 4, 1, 2, 7, 8, 5, 6}

	solid := make([][]bool, height)
	fluidNodes := 0
	for y := 0; y < height; y++ {
		solid[y] = make([]bool, width)
		for x := 0; x < width; x++ {
			if y < len(rackObstacles) && x < len(rackObstacles[y]) && rackObstacles[y][x] {
				solid[y][x] = true
			} else {
				fluidNodes++
			}
		}
	}
	if fluidNodes == 0 {
		return DatacenterAirflowLBMReport{}, errors.New("sim: zero fluid nodes")
	}

	feq := func(i int, rho, ux, uy float64) float64 {
		eu := float64(cx[i])*ux + float64(cy[i])*uy
		u2 := ux*ux + uy*uy
		return wt[i] * rho * (1.0 + 3.0*eu + 4.5*eu*eu - 1.5*u2)
	}

	f := make([][9]float64, width*height)
	fNext := make([][9]float64, width*height)
	initMass := 0.0
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if solid[y][x] {
				continue
			}
			idx := y*width + x
			for i := 0; i < 9; i++ {
				f[idx][i] = feq(i, 1.0, 0, 0)
				initMass += f[idx][i]
			}
		}
	}

	omega := 1.0 / tau
	nu := (tau - 0.5) / 3.0
	for s := 0; s < steps; s++ {
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				if solid[y][x] {
					continue
				}
				idx := y*width + x
				var rho, jx, jy float64
				for i := 0; i < 9; i++ {
					fi := f[idx][i]
					rho += fi
					jx += fi * float64(cx[i])
					jy += fi * float64(cy[i])
				}
				ux := (jx + 0.5*fanForceX) / rho
				uy := jy / rho
				for i := 0; i < 9; i++ {
					eq := feq(i, rho, ux, uy)
					forceTerm := 3.0 * wt[i] * float64(cx[i]) * fanForceX
					f[idx][i] = f[idx][i] - omega*(f[idx][i]-eq) + (1.0-0.5*omega)*forceTerm
				}
			}
		}
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				if solid[y][x] {
					continue
				}
				idx := y*width + x
				for i := 0; i < 9; i++ {
					nx := (x + cx[i] + width) % width
					ny := (y + cy[i] + height) % height
					if solid[ny][nx] {
						fNext[idx][opp[i]] = f[idx][i]
					} else {
						fNext[ny*width+nx][i] = f[idx][i]
					}
				}
			}
		}
		f, fNext = fNext, f
	}

	uxF := make([][]float64, height)
	uyF := make([][]float64, height)
	finalMass, sumUx := 0.0, 0.0
	for y := 0; y < height; y++ {
		uxF[y] = make([]float64, width)
		uyF[y] = make([]float64, width)
		for x := 0; x < width; x++ {
			if solid[y][x] {
				continue
			}
			idx := y*width + x
			var rho, jx, jy float64
			for i := 0; i < 9; i++ {
				fi := f[idx][i]
				rho += fi
				jx += fi * float64(cx[i])
				jy += fi * float64(cy[i])
			}
			finalMass += rho
			ux := (jx + 0.5*fanForceX) / rho
			uy := jy / rho
			uxF[y][x] = ux
			uyF[y][x] = uy
			sumUx += ux
		}
	}
	maxVort := 0.0
	for y := 0; y < height; y++ {
		yp, ym := (y+1)%height, (y-1+height)%height
		for x := 0; x < width; x++ {
			if solid[y][x] {
				continue
			}
			xp, xm := (x+1)%width, (x-1+width)%width
			w := 0.5*(uyF[y][xp]-uyF[y][xm]) - 0.5*(uxF[yp][x]-uxF[ym][x])
			if math.Abs(w) > maxVort {
				maxVort = math.Abs(w)
			}
		}
	}
	darcyK := 0.0
	if math.Abs(fanForceX) > 1e-15 {
		darcyK = (sumUx / float64(width*height)) * nu / fanForceX
	}
	return DatacenterAirflowLBMReport{
		Width:             width,
		Height:            height,
		Steps:             steps,
		MeanAirflowUx:     sumUx / float64(fluidNodes),
		MaxWakeVorticity:  maxVort,
		DarcyPermeability: darcyK,
		MassDrift:         math.Abs(finalMass - initMass),
	}, nil
}
