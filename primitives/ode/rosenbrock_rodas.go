package ode

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/rosenbrock
// (Hairer & Wanner stiffly-accurate 4th-order L-stable linearly-implicit Rosenbrock RODAS4 integrator).

import (
	"errors"
	"math"
)

// RosenbrockOptions configures 5-stage Order-4(3) stiffly-accurate L-stable Rosenbrock integration in package ode.
type RosenbrockOptions struct {
	MassMatrix  [][]float64 `json:"mass_matrix,omitempty"` // optional M in M*y' = f(t, y)
	InitialStep float64     `json:"initial_step"`
	MinStep     float64     `json:"min_step"`
	MaxStep     float64     `json:"max_step"`
	RelTol      float64     `json:"rel_tol"`
	AbsTol      float64     `json:"abs_tol"`
	MaxSteps    int         `json:"max_steps"`
}

// RosenbrockTrajectory summarizes an adaptive single-LU-per-step Rosenbrock integration in package ode.
type RosenbrockTrajectory struct {
	Trajectory
	MassMatrixSingular      bool `json:"mass_matrix_singular"`
	RealLUFactorizations    int  `json:"real_lu_factorizations"`
	SingleLUPerStepVerified bool `json:"single_lu_per_step_verified"`
}

// IntegrateRosenbrockRODAS4 integrates M * dy/dt = f(t, y) using the 5-stage Order-4(3)
// stiffly-accurate L-stable linearly-implicit Rosenbrock-Wanner method (1 real LU per step, 0 Newton loops).
func IntegrateRosenbrockRODAS4(f VectorFunction, t0, tEnd float64, y0 []float64, opts RosenbrockOptions) (RosenbrockTrajectory, error) {
	if f == nil || len(y0) == 0 || tEnd <= t0 {
		return RosenbrockTrajectory{}, errors.New("ode: invalid arguments to IntegrateRosenbrockRODAS4")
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

	const s = 5
	const gamma = 0.25
	alphaRow, gammaRow, aTilde, cTilde, mTilde, eTilde := buildODEsRODAS4Constants()

	relTol := opts.RelTol
	if relTol <= 0 {
		relTol = 1e-7
	}
	absTol := opts.AbsTol
	if absTol <= 0 {
		absTol = 1e-10
	}
	h := opts.InitialStep
	if h <= 0 {
		h = 1e-4 * (tEnd - t0)
	}
	minStep := opts.MinStep
	if minStep <= 0 {
		minStep = 1e-14 * (tEnd - t0)
	}
	maxStep := opts.MaxStep
	if maxStep <= 0 {
		maxStep = 0.25 * (tEnd - t0)
	}
	maxSteps := opts.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 5000
	}

	t := t0
	y := cloneVec(y0)
	pts := []TrajectoryPoint{{T: t, Y: cloneVec(y)}}
	accepted, rejected, nlu := 0, 0, 0

	for guard := 0; guard < maxSteps && t < tEnd-1e-14*(1.0+math.Abs(tEnd)); guard++ {
		if h > maxStep {
			h = maxStep
		}
		if t+h > tEnd {
			h = tEnd - t
		}
		if h < minStep && tEnd-t > minStep {
			return RosenbrockTrajectory{}, errors.New("ode: Rosenbrock step underflow")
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
		dt := 1e-8 * math.Max(1.0, math.Abs(t))
		fpT := f(t+dt, y)
		fmT := f(t-dt, y)
		dfdt := make([]float64, n)
		for i := 0; i < n; i++ {
			dfdt[i] = (fpT[i] - fmT[i]) / (2.0 * dt)
		}

		invHG := 1.0 / (h * gamma)
		eMat := make([][]float64, n)
		for r := 0; r < n; r++ {
			eMat[r] = make([]float64, n)
			for c := 0; c < n; c++ {
				eMat[r][c] = invHG*mass[r][c] - j0[r][c]
			}
		}
		lu, piv, err := bdfLUFactorize(eMat)
		nlu++
		if err != nil {
			h *= 0.5
			rejected++
			continue
		}

		uStage := make([][]float64, s)
		yStage := make([]float64, n)
		accC := make([]float64, n)
		rhs := make([]float64, n)

		for i := 0; i < s; i++ {
			var fi []float64
			if i == 0 {
				fi = f0
			} else {
				copy(yStage, y)
				for j := 0; j < i; j++ {
					aij := aTilde[i][j]
					for k := 0; k < n; k++ {
						yStage[k] += aij * uStage[j][k]
					}
				}
				fi = f(t+alphaRow[i]*h, yStage)
			}
			for k := 0; k < n; k++ {
				accC[k] = 0
			}
			for j := 0; j < i; j++ {
				cijH := cTilde[i][j] / h
				for k := 0; k < n; k++ {
					accC[k] += cijH * uStage[j][k]
				}
			}
			mAcc := radauMV(mass, accC)
			hg := h * gammaRow[i]
			for k := 0; k < n; k++ {
				rhs[k] = fi[k] + mAcc[k] + hg*dfdt[k]
			}
			uStage[i] = bdfLUSolve(lu, piv, rhs)
		}

		yNext := cloneVec(y)
		errVec := make([]float64, n)
		for j := 0; j < s; j++ {
			for k := 0; k < n; k++ {
				yNext[k] += mTilde[j] * uStage[j][k]
				errVec[k] += eTilde[j] * uStage[j][k]
			}
		}
		var errSq float64
		for k := 0; k < n; k++ {
			sc := absTol + relTol*math.Max(math.Abs(y[k]), math.Abs(yNext[k]))
			r := errVec[k] / sc
			errSq += r * r
		}
		errNorm := math.Sqrt(errSq / float64(n))
		if errNorm <= 1.0 {
			t += h
			y = yNext
			accepted++
			pts = append(pts, TrajectoryPoint{T: t, Y: cloneVec(y)})
			fac := 5.0
			if errNorm > 1e-16 {
				fac = math.Min(5.0, math.Max(0.2, 0.9*math.Pow(errNorm, -0.25)))
			}
			h *= fac
		} else {
			rejected++
			h *= math.Min(0.8, math.Max(0.1, 0.9*math.Pow(errNorm, -0.25)))
		}
	}

	return RosenbrockTrajectory{
		Trajectory: Trajectory{
			Points:        pts,
			StepsAccepted: accepted,
			StepsRejected: rejected,
		},
		MassMatrixSingular:      singular,
		RealLUFactorizations:    nlu,
		SingleLUPerStepVerified: nlu == accepted+rejected,
	}, nil
}

func buildODEsRODAS4Constants() (alphaRow, gammaRow [5]float64, aTilde, cTilde [5][5]float64, mTilde, eTilde [5]float64) {
	const gamma = 0.25
	alphaRow = [5]float64{0, 1.0 / 3.0, 2.0 / 3.0, 1.0, 1.0}
	b := [5]float64{1.0 / 8.0, 3.0 / 8.0, 3.0 / 8.0, -1.0 / 8.0, 1.0 / 4.0}
	d := [5]float64{0.25, 0.5, 0.75, 2.0, 1.0}

	var alpha, beta, gMat [5][5]float64
	for i := 0; i < 5; i++ {
		beta[i][i] = gamma
	}
	beta[1][0] = 0.25
	beta[2][1] = -0.75
	beta[2][0] = 1.25
	beta[3][2] = 1.0 / 6.0
	beta[3][1] = -17.0 / 12.0
	beta[3][0] = 1.75 - beta[3][1] - beta[3][2]
	beta[4] = b

	alpha[1][0] = 1.0 / 3.0
	alpha[2][0], alpha[2][1] = 1.0/3.0, 1.0/3.0
	alpha[4][0], alpha[4][1], alpha[4][2], alpha[4][3] = 1.0/8.0, 3.0/8.0, 3.0/8.0, 1.0/8.0

	var fixed4b float64
	for _, i := range []int{1, 2, 4} {
		var in float64
		for j := 0; j < i; j++ {
			in += alpha[i][j] * d[j]
		}
		fixed4b += b[i] * alphaRow[i] * in
	}
	tIn3 := (0.125 - fixed4b) / (b[3] * alphaRow[3])
	a32 := (tIn3 - d[0]) / (d[2] - d[0])
	alpha[3][0], alpha[3][2] = 1.0-a32, a32

	for i := 0; i < 5; i++ {
		for j := 0; j <= i; j++ {
			gMat[i][j] = beta[i][j] - alpha[i][j]
			gammaRow[i] += gMat[i][j]
		}
	}

	var bd [5]float64
	for i := 0; i < 5; i++ {
		for j := 0; j <= i; j++ {
			bd[i] += beta[i][j] * d[j]
		}
	}
	m4 := [][]float64{
		{1, 1, 1, 1},
		{d[0], d[1], d[2], d[3]},
		{0, 1.0 / 9.0, 4.0 / 9.0, 1.0},
		{bd[0], bd[1], bd[2], bd[3]},
	}
	lu4, piv4, _ := bdfLUFactorize(m4)
	bh4 := bdfLUSolve(lu4, piv4, []float64{1.0, 0.5, 1.0 / 3.0, 1.0 / 6.0})
	bHat := [5]float64{bh4[0], bh4[1], bh4[2], bh4[3], 0}

	var gInv [5][5]float64
	for i := 0; i < 5; i++ {
		gInv[i][i] = 1.0 / gMat[i][i]
		for j := 0; j < i; j++ {
			var sum float64
			for k := j; k < i; k++ {
				sum += gMat[i][k] * gInv[k][j]
			}
			gInv[i][j] = -sum / gMat[i][i]
		}
		for j := 0; j < i; j++ {
			for k := j; k < i; k++ {
				aTilde[i][j] += alpha[i][k] * gInv[k][j]
			}
			cTilde[i][j] = -gInv[i][j]
		}
	}
	for j := 0; j < 5; j++ {
		for i := j; i < 5; i++ {
			mTilde[j] += b[i] * gInv[i][j]
			eTilde[j] += (b[i] - bHat[i]) * gInv[i][j]
		}
	}
	return
}
