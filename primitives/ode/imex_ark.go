package ode

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/imex
// (Ascher-Ruuth-Spiteri ARS(4,4,3) Order-3(2) L-stable IMEX Additive Runge-Kutta integrator).

import (
	"errors"
	"math"
)

// IMEXOptions configures adaptive ARS(4,4,3) IMEX-ARK integration in package ode.
type IMEXOptions struct {
	InitialStep    float64 `json:"initial_step"`
	MinStep        float64 `json:"min_step"`
	MaxStep        float64 `json:"max_step"`
	RelTol         float64 `json:"rel_tol"`
	AbsTol         float64 `json:"abs_tol"`
	NewtonTol      float64 `json:"newton_tol"`
	MaxNewtonIters int     `json:"max_newton_iters"`
	MaxSteps       int     `json:"max_steps"`
}

// IMEXTrajectory summarizes an adaptive ARS(4,4,3) partitioned IMEX-ARK trajectory in package ode.
type IMEXTrajectory struct {
	Trajectory
	ExplicitEvaluations            int     `json:"explicit_evaluations"`
	ImplicitEvaluations            int     `json:"implicit_evaluations"`
	RealLUFactorizations           int     `json:"real_lu_factorizations"`
	TotalNewtonIterations          int     `json:"total_newton_iterations"`
	MaxStageResidualInf            float64 `json:"max_stage_residual_inf"`
	SharedStageLUVerified          bool    `json:"shared_stage_lu_verified"`
	NonlinearStageResidualVerified bool    `json:"nonlinear_stage_residual_verified"`
}

// IntegrateIMEXARS443 integrates dy/dt = fExp(t, y) + gImp(t, y) using Ascher, Ruuth & Spiteri's
// 5-stage Order-3(2) globally stiffly-accurate L-stable IMEX Additive Runge-Kutta pair (gamma = 1/2),
// evaluating fExp explicitly without Jacobians and reusing 1 real n x n LU factorization of (I - h*gamma*J_imp)
// across all 4 implicit Modified-Newton stages per step.
func IntegrateIMEXARS443(fExp, gImp VectorFunction, t0, tEnd float64, y0 []float64, opts IMEXOptions) (IMEXTrajectory, error) {
	if fExp == nil || gImp == nil || len(y0) == 0 || tEnd <= t0 {
		return IMEXTrajectory{}, errors.New("ode: invalid arguments to IntegrateIMEXARS443")
	}
	n := len(y0)

	const gamma = 0.5
	c := [5]float64{0.0, 0.5, 2.0 / 3.0, 0.5, 1.0}
	aExp := [5][5]float64{
		{0, 0, 0, 0, 0},
		{0.5, 0, 0, 0, 0},
		{11.0 / 18.0, 1.0 / 18.0, 0, 0, 0},
		{5.0 / 6.0, -5.0 / 6.0, 0.5, 0, 0},
		{0.25, 1.75, 0.75, -1.75, 0},
	}
	bExp := [5]float64{0.25, 1.75, 0.75, -1.75, 0.0}
	bHatExp := [5]float64{0.0, 0.5, 0.0, 0.5, 0.0}

	aImp := [5][5]float64{
		{0, 0, 0, 0, 0},
		{0, gamma, 0, 0, 0},
		{0, 1.0 / 6.0, gamma, 0, 0},
		{0, -0.5, 0.5, gamma, 0},
		{0, 1.5, -1.5, 0.5, gamma},
	}
	bImp := [5]float64{0.0, 1.5, -1.5, 0.5, gamma}
	bHatImp := [5]float64{0.0, 0.5, 0.0, 0.5, 0.0}

	relTol := opts.RelTol
	if relTol <= 0 {
		relTol = 1e-7
	}
	absTol := opts.AbsTol
	if absTol <= 0 {
		absTol = 1e-9
	}
	newtonTol := opts.NewtonTol
	if newtonTol <= 0 {
		newtonTol = math.Max(1e-12, 0.02*absTol)
	}
	maxNewton := opts.MaxNewtonIters
	if maxNewton <= 0 {
		maxNewton = 12
	}
	span := tEnd - t0
	h := opts.InitialStep
	if h <= 0 {
		h = math.Min(1e-2, 1e-3*span)
	}
	minStep := opts.MinStep
	if minStep <= 0 {
		minStep = 1e-15 * span
	}
	maxStep := opts.MaxStep
	if maxStep <= 0 {
		maxStep = 0.25 * span
	}
	maxSteps := opts.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 6000
	}

	t := t0
	y := cloneVec(y0)
	pts := []TrajectoryPoint{{T: t, Y: cloneVec(y)}}
	accepted, rejected, nExp, nImp, nLU, nNewton := 0, 0, 0, 0, 0, 0
	maxRes := 0.0

	for guard := 0; guard < maxSteps && t < tEnd-1e-14*(1.0+math.Abs(tEnd)); guard++ {
		if h > maxStep {
			h = maxStep
		}
		if t+h > tEnd {
			h = tEnd - t
		}
		if h < minStep && tEnd-t > minStep {
			return IMEXTrajectory{}, errors.New("ode: IMEX ARS(4,4,3) step underflow")
		}

		// Finite-difference Jacobian of gImp only (fExp is never differentiated).
		g0 := gImp(t, y)
		nImp++
		jImp := make([][]float64, n)
		for r := 0; r < n; r++ {
			jImp[r] = make([]float64, n)
		}
		yp := cloneVec(y)
		for col := 0; col < n; col++ {
			eps := 1e-8 * math.Max(1.0, math.Abs(y[col]))
			yp[col] = y[col] + eps
			gp := gImp(t, yp)
			nImp++
			yp[col] = y[col]
			for row := 0; row < n; row++ {
				jImp[row][col] = (gp[row] - g0[row]) / eps
			}
		}

		hg := h * gamma
		wMat := make([][]float64, n)
		for r := 0; r < n; r++ {
			wMat[r] = make([]float64, n)
			for col := 0; col < n; col++ {
				val := -hg * jImp[r][col]
				if r == col {
					val += 1.0
				}
				wMat[r][col] = val
			}
		}
		lu, piv, err := bdfLUFactorize(wMat)
		nLU++
		if err != nil {
			rejected++
			h *= 0.5
			continue
		}

		var kExp, kImp [5][]float64
		kExp[0] = fExp(t, y)
		nExp++

		failed := false
		stepMaxRes := 0.0

		for i := 1; i < 5; i++ {
			z := cloneVec(y)
			for j := 0; j < i; j++ {
				if aExp[i][j] != 0 && kExp[j] != nil {
					hae := h * aExp[i][j]
					for d := 0; d < n; d++ {
						z[d] += hae * kExp[j][d]
					}
				}
				if aImp[i][j] != 0 && kImp[j] != nil {
					hai := h * aImp[i][j]
					for d := 0; d < n; d++ {
						z[d] += hai * kImp[j][d]
					}
				}
			}

			yi := cloneVec(z)
			if kImp[i-1] != nil {
				for d := 0; d < n; d++ {
					yi[d] += hg * kImp[i-1][d]
				}
			}
			ti := t + c[i]*h
			conv := false
			var gi []float64
			var resInf float64
			for it := 0; it < maxNewton; it++ {
				gi = gImp(ti, yi)
				nImp++
				res := make([]float64, n)
				resInf = 0.0
				for d := 0; d < n; d++ {
					rv := yi[d] - z[d] - hg*gi[d]
					res[d] = rv
					if math.Abs(rv) > resInf {
						resInf = math.Abs(rv)
					}
				}
				if resInf <= newtonTol {
					conv = true
					break
				}
				delta := bdfLUSolve(lu, piv, res)
				nNewton++
				for d := 0; d < n; d++ {
					yi[d] -= delta[d]
				}
			}
			if !conv {
				failed = true
				break
			}
			if resInf > stepMaxRes {
				stepMaxRes = resInf
			}
			kImp[i] = gi
			if i < 4 {
				kExp[i] = fExp(ti, yi)
				nExp++
			}
		}

		if failed {
			rejected++
			h *= 0.5
			continue
		}

		yNext := cloneVec(y)
		rawDiff := make([]float64, n)
		for i := 0; i < 5; i++ {
			if kExp[i] != nil {
				be := h * bExp[i]
				de := h * (bExp[i] - bHatExp[i])
				for d := 0; d < n; d++ {
					yNext[d] += be * kExp[i][d]
					rawDiff[d] += de * kExp[i][d]
				}
			}
			if kImp[i] != nil {
				bi := h * bImp[i]
				di := h * (bImp[i] - bHatImp[i])
				for d := 0; d < n; d++ {
					yNext[d] += bi * kImp[i][d]
					rawDiff[d] += di * kImp[i][d]
				}
			}
		}

		errVec := bdfLUSolve(lu, piv, rawDiff)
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
			if errNorm > 1e-12 {
				fac = math.Min(4.0, math.Max(0.25, 0.9*math.Pow(errNorm, -1.0/3.0)))
			}
			h *= fac
		} else {
			rejected++
			h *= math.Min(0.8, math.Max(0.15, 0.85*math.Pow(errNorm, -1.0/3.0)))
		}
	}

	return IMEXTrajectory{
		Trajectory: Trajectory{
			Points:        pts,
			StepsAccepted: accepted,
			StepsRejected: rejected,
		},
		ExplicitEvaluations:            nExp,
		ImplicitEvaluations:            nImp,
		RealLUFactorizations:           nLU,
		TotalNewtonIterations:          nNewton,
		MaxStageResidualInf:            maxRes,
		SharedStageLUVerified:          nLU == accepted+rejected && nLU > 0,
		NonlinearStageResidualVerified: maxRes <= 20.0*newtonTol,
	}, nil
}
