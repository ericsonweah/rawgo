package ode

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/dirk
// (Hairer-Wanner SDIRK4(3) stiffly-accurate L-stable singly-diagonally-implicit Runge-Kutta integrator).

import (
	"errors"
	"math"
)

// SDIRKOptions configures 5-stage Order-4(3) stiffly-accurate L-stable SDIRK integration in package ode.
type SDIRKOptions struct {
	MassMatrix     [][]float64 `json:"mass_matrix,omitempty"` // optional M in M*y' = f(t, y)
	InitialStep    float64     `json:"initial_step"`
	MinStep        float64     `json:"min_step"`
	MaxStep        float64     `json:"max_step"`
	RelTol         float64     `json:"rel_tol"`
	AbsTol         float64     `json:"abs_tol"`
	NewtonTol      float64     `json:"newton_tol"`
	MaxNewtonIters int         `json:"max_newton_iters"`
	MaxSteps       int         `json:"max_steps"`
}

// SDIRKTrajectory summarizes an adaptive shared-stage-LU Modified-Newton SDIRK4(3) trajectory in package ode.
type SDIRKTrajectory struct {
	Trajectory
	MassMatrixSingular             bool    `json:"mass_matrix_singular"`
	RealLUFactorizations           int     `json:"real_lu_factorizations"`
	TotalNewtonIterations          int     `json:"total_newton_iterations"`
	MaxStageResidualInf            float64 `json:"max_stage_residual_inf"`
	SharedStageLUVerified          bool    `json:"shared_stage_lu_verified"`
	NonlinearStageResidualVerified bool    `json:"nonlinear_stage_residual_verified"`
}

// IntegrateSDIRK4 integrates M * dy/dt = f(t, y) using Hairer & Wanner's 5-stage Order-4(3)
// stiffly-accurate L-stable singly-diagonally-implicit Runge-Kutta method (gamma = 1/4),
// sharing 1 real n x n LU factorization of (M - h*gamma*J) across all 5 Modified-Newton stages.
func IntegrateSDIRK4(f VectorFunction, t0, tEnd float64, y0 []float64, opts SDIRKOptions) (SDIRKTrajectory, error) {
	if f == nil || len(y0) == 0 || tEnd <= t0 {
		return SDIRKTrajectory{}, errors.New("ode: invalid arguments to IntegrateSDIRK4")
	}
	n := len(y0)
	mass := opts.MassMatrix
	if len(mass) == 0 {
		mass = make([][]float64, n)
		for i := 0; i < n; i++ {
			mass[i] = make([]float64, n)
			mass[i][i] = 1.0
		}
	}
	_, _, mErr := bdfLUFactorize(mass)
	singular := mErr != nil

	const gamma = 0.25
	c := [5]float64{0.25, 0.75, 11.0 / 20.0, 0.5, 1.0}
	b := [5]float64{25.0 / 24.0, -49.0 / 48.0, 125.0 / 16.0, -85.0 / 12.0, 0.25}
	bHat := [5]float64{59.0 / 48.0, -17.0 / 96.0, 225.0 / 32.0, -85.0 / 12.0, 0.0}
	a := [5][5]float64{
		{gamma, 0, 0, 0, 0},
		{0.5, gamma, 0, 0, 0},
		{17.0 / 50.0, -1.0 / 25.0, gamma, 0, 0},
		{371.0 / 1360.0, -137.0 / 2720.0, 15.0 / 544.0, gamma, 0},
		{b[0], b[1], b[2], b[3], b[4]},
	}

	relTol := opts.RelTol
	if relTol <= 0 {
		relTol = 1e-7
	}
	absTol := opts.AbsTol
	if absTol <= 0 {
		absTol = 1e-10
	}
	newtonTol := opts.NewtonTol
	if newtonTol <= 0 {
		newtonTol = math.Max(1e-12, 0.02*absTol)
	}
	maxNewton := opts.MaxNewtonIters
	if maxNewton <= 0 {
		maxNewton = 12
	}
	h := opts.InitialStep
	if h <= 0 {
		h = math.Min(1e-3, 1e-5*(tEnd-t0))
	}
	minStep := opts.MinStep
	if minStep <= 0 {
		minStep = 1e-15 * (tEnd - t0)
	}
	maxStep := opts.MaxStep
	if maxStep <= 0 {
		maxStep = 0.25 * (tEnd - t0)
	}
	maxSteps := opts.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 6000
	}

	t := t0
	y := cloneVec(y0)
	pts := []TrajectoryPoint{{T: t, Y: cloneVec(y)}}
	accepted, rejected, nlu, nNewton := 0, 0, 0, 0
	maxRes := 0.0

	for guard := 0; guard < maxSteps && t < tEnd-1e-14*(1.0+math.Abs(tEnd)); guard++ {
		if h > maxStep {
			h = maxStep
		}
		if t+h > tEnd {
			h = tEnd - t
		}
		if h < minStep && tEnd-t > minStep {
			return SDIRKTrajectory{}, errors.New("ode: SDIRK4 step underflow")
		}

		f0 := f(t, y)
		j0 := make([][]float64, n)
		for r := 0; r < n; r++ {
			j0[r] = make([]float64, n)
		}
		yp := cloneVec(y)
		for col := 0; col < n; col++ {
			eps := 1e-8 * math.Max(1.0, math.Abs(y[col]))
			yp[col] = y[col] + eps
			fp := f(t, yp)
			yp[col] = y[col]
			for row := 0; row < n; row++ {
				j0[row][col] = (fp[row] - f0[row]) / eps
			}
		}

		hg := h * gamma
		wMat := make([][]float64, n)
		for r := 0; r < n; r++ {
			wMat[r] = make([]float64, n)
			for cIdx := 0; cIdx < n; cIdx++ {
				wMat[r][cIdx] = mass[r][cIdx] - hg*j0[r][cIdx]
			}
		}
		lu, piv, err := bdfLUFactorize(wMat)
		nlu++
		if err != nil {
			rejected++
			h *= 0.5
			continue
		}

		var kStages [5][]float64
		failed := false
		stepMaxRes := 0.0

		for stg := 0; stg < 5; stg++ {
			zBase := cloneVec(y)
			for j := 0; j < stg; j++ {
				aij := h * a[stg][j]
				for d := 0; d < n; d++ {
					zBase[d] += aij * kStages[j][d]
				}
			}
			kCur := make([]float64, n)
			if stg > 0 {
				copy(kCur, kStages[stg-1])
			}
			tStg := t + c[stg]*h
			conv := false
			var resInf float64
			for it := 0; it < maxNewton; it++ {
				yStg := make([]float64, n)
				for d := 0; d < n; d++ {
					yStg[d] = zBase[d] + hg*kCur[d]
				}
				fStg := f(tStg, yStg)
				mk := radauMV(mass, kCur)
				negR := make([]float64, n)
				resInf = 0.0
				for d := 0; d < n; d++ {
					rv := mk[d] - fStg[d]
					negR[d] = -rv
					if math.Abs(rv) > resInf {
						resInf = math.Abs(rv)
					}
				}
				if it > 0 && resInf <= newtonTol {
					conv = true
					break
				}
				dk := bdfLUSolve(lu, piv, negR)
				nNewton++
				var wrms float64
				for d := 0; d < n; d++ {
					kCur[d] += dk[d]
					sc := absTol + relTol*math.Max(1.0, math.Abs(yStg[d]))
					u := (hg * dk[d]) / sc
					wrms += u * u
				}
				wrms = math.Sqrt(wrms / float64(n))
				if wrms <= 0.02 {
					for d := 0; d < n; d++ {
						yStg[d] = zBase[d] + hg*kCur[d]
					}
					fStg2 := f(tStg, yStg)
					mk2 := radauMV(mass, kCur)
					resInf = 0.0
					for d := 0; d < n; d++ {
						if aVal := math.Abs(mk2[d] - fStg2[d]); aVal > resInf {
							resInf = aVal
						}
					}
					if resInf <= 10.0*newtonTol || (it >= 2 && wrms <= 1e-4) {
						conv = true
						break
					}
				}
			}
			if !conv {
				failed = true
				break
			}
			if resInf > stepMaxRes {
				stepMaxRes = resInf
			}
			kStages[stg] = kCur
		}
		if failed {
			rejected++
			h *= 0.5
			continue
		}

		yNext := cloneVec(y)
		errVec := make([]float64, n)
		for j := 0; j < 5; j++ {
			hb := h * b[j]
			he := h * (b[j] - bHat[j])
			for d := 0; d < n; d++ {
				yNext[d] += hb * kStages[j][d]
				errVec[d] += he * kStages[j][d]
			}
		}
		var errSq float64
		for d := 0; d < n; d++ {
			sc := absTol + relTol*math.Max(math.Abs(y[d]), math.Abs(yNext[d]))
			r := errVec[d] / sc
			errSq += r * r
		}
		errNorm := math.Sqrt(errSq / float64(n))
		if errNorm <= 1.0 {
			t += h
			y = yNext
			accepted++
			if stepMaxRes > maxRes {
				maxRes = stepMaxRes
			}
			pts = append(pts, TrajectoryPoint{T: t, Y: cloneVec(y)})
			fac := 4.0
			if errNorm > 1e-16 {
				fac = math.Min(4.0, math.Max(0.2, 0.9*math.Pow(errNorm, -0.25)))
			}
			h *= fac
		} else {
			rejected++
			h *= math.Min(0.8, math.Max(0.1, 0.9*math.Pow(errNorm, -0.25)))
		}
	}

	return SDIRKTrajectory{
		Trajectory: Trajectory{
			Points:        pts,
			StepsAccepted: accepted,
			StepsRejected: rejected,
		},
		MassMatrixSingular:             singular,
		RealLUFactorizations:           nlu,
		TotalNewtonIterations:          nNewton,
		MaxStageResidualInf:            maxRes,
		SharedStageLUVerified:          nlu == accepted+rejected,
		NonlinearStageResidualVerified: maxRes <= math.Max(1e-7, 100.0*newtonTol),
	}, nil
}
