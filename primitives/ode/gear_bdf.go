package ode

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/bdf
// (C. William Gear variable-step / variable-order BDF1..BDF5 implicit stiff ODE integrator).

import (
	"errors"
	"math"
)

// GearBDFOptions configures adaptive variable-step, variable-order (BDF1..BDF5) stiff ODE integration.
type GearBDFOptions struct {
	InitialStep float64 `json:"initial_step"`
	MinStep     float64 `json:"min_step"`
	MaxStep     float64 `json:"max_step"`
	RelTol      float64 `json:"rel_tol"`
	AbsTol      float64 `json:"abs_tol"`
	MaxOrder    int     `json:"max_order"`
	MaxSteps    int     `json:"max_steps"`
}

// GearBDFTrajectory summarizes an adaptive stiff Gear BDF integration path in package ode.
type GearBDFTrajectory struct {
	Trajectory
	MaxOrderUsed     int     `json:"max_order_used"`
	MinStepUsed      float64 `json:"min_step_used"`
	MaxStepUsed      float64 `json:"max_step_used"`
	StepDynamicRange float64 `json:"step_dynamic_range"`
	NewtonIterations int     `json:"newton_iterations"`
	LUFactorizations int     `json:"lu_factorizations"`
}

// IntegrateGearBDF integrates a stiff ODE system dy/dt = f(t, y) using variable-step,
// variable-order (BDF1..BDF5) Lagrange-differentiated Backward Differentiation Formulas
// with Modified Newton-LU solving and scaled finite-difference Jacobians.
func IntegrateGearBDF(f VectorFunction, t0, tEnd float64, y0 []float64, opts GearBDFOptions) (GearBDFTrajectory, error) {
	if f == nil {
		return GearBDFTrajectory{}, errors.New("ode: nil VectorFunction in IntegrateGearBDF")
	}
	n := len(y0)
	if n == 0 {
		return GearBDFTrajectory{}, errors.New("ode: empty state vector in IntegrateGearBDF")
	}
	if tEnd <= t0 {
		return GearBDFTrajectory{}, errors.New("ode: tEnd must exceed t0 in IntegrateGearBDF")
	}

	maxOrder := opts.MaxOrder
	if maxOrder <= 0 || maxOrder > 5 {
		maxOrder = 5
	}
	relTol := opts.RelTol
	if relTol <= 0 {
		relTol = 1e-6
	}
	absTol := opts.AbsTol
	if absTol <= 0 {
		absTol = 1e-9
	}
	span := tEnd - t0
	minStep := opts.MinStep
	if minStep <= 0 {
		minStep = 1e-13
	}
	maxStep := opts.MaxStep
	if maxStep <= 0 {
		maxStep = 0.25 * span
	}
	h := opts.InitialStep
	if h <= 0 {
		h = math.Max(minStep*100.0, 1e-5*span)
	}
	if h > maxStep {
		h = maxStep
	}
	maxSteps := opts.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 20000
	}

	const maxHist = 7
	histT := []float64{t0}
	histY := [][]float64{cloneVec(y0)}
	tCurr := t0
	yCurr := cloneVec(y0)
	f0 := f(tCurr, yCurr)

	pts := []TrajectoryPoint{{T: tCurr, Y: cloneVec(yCurr)}}
	order := 1
	stepsAtOrder := 0
	accepted := 0
	rejected := 0
	maxOrderUsed := 1
	minStepUsed := math.Inf(1)
	maxStepUsed := 0.0
	nlu := 0
	nnewton := 0
	justRejected := false

	for tCurr < tEnd-1e-13*math.Max(1.0, math.Abs(tEnd)) {
		if accepted+rejected > maxSteps {
			return GearBDFTrajectory{}, errors.New("ode: IntegrateGearBDF exceeded MaxSteps")
		}
		if tCurr+h > tEnd {
			h = tEnd - tCurr
		}
		if h < minStep && tEnd-tCurr > minStep {
			return GearBDFTrajectory{}, errors.New("ode: IntegrateGearBDF step size underflow")
		}

		effOrder := order
		if len(histT) == 1 {
			effOrder = 1
		} else if effOrder > len(histT)-1 {
			effOrder = len(histT) - 1
		}
		if effOrder < 1 {
			effOrder = 1
		}

		tNext := tCurr + h
		alpha, beta0, l0Deriv := bdfVarWeights(tNext, histT[:effOrder])

		var yPred []float64
		var cErr float64
		if len(histT) == 1 {
			yPred = make([]float64, n)
			for i := 0; i < n; i++ {
				yPred[i] = yCurr[i] + h*f0[i]
			}
			cErr = 0.5
		} else {
			predPts := effOrder + 1
			if predPts > len(histT) {
				predPts = len(histT)
			}
			yPred = bdfLagrangeExtrapolate(tNext, histT[:predPts], histY[:predPts], n)
			cErr = 1.0 / (l0Deriv * (tNext - histT[predPts-1]))
		}

		rhsHist := make([]float64, n)
		for m := 1; m <= effOrder; m++ {
			am := alpha[m]
			ym := histY[m-1]
			for i := 0; i < n; i++ {
				rhsHist[i] -= am * ym[i]
			}
		}

		yIter := cloneVec(yPred)
		var luMat [][]float64
		var luPiv []int
		haveLU := false
		converged := false
		prevNorm := 0.0

		for iter := 0; iter < 12; iter++ {
			fVal := f(tNext, yIter)
			resVec := make([]float64, n)
			maxAbsRes := 0.0
			for i := 0; i < n; i++ {
				g := yIter[i] - rhsHist[i] - h*beta0*fVal[i]
				resVec[i] = -g
				if math.Abs(g) > maxAbsRes {
					maxAbsRes = math.Abs(g)
				}
			}
			if maxAbsRes < 1e-13*math.Max(1.0, bdfInfNorm(yIter)) && iter > 0 {
				converged = true
				break
			}
			if !haveLU || iter == 3 || iter == 6 {
				jf := bdfFiniteDiffJac(f, tNext, yIter, fVal)
				hb := h * beta0
				sysMat := make([][]float64, n)
				for i := 0; i < n; i++ {
					row := make([]float64, n)
					for j := 0; j < n; j++ {
						row[j] = -hb * jf[i][j]
					}
					row[i] += 1.0
					sysMat[i] = row
				}
				var luErr error
				luMat, luPiv, luErr = bdfLUFactorize(sysMat)
				nlu++
				if luErr != nil {
					converged = false
					break
				}
				haveLU = true
			}

			delta := bdfLUSolve(luMat, luPiv, resVec)
			nnewton++
			wrmsDelta := bdfWRMSNorm(delta, yIter, relTol, absTol)
			for i := 0; i < n; i++ {
				yIter[i] += delta[i]
			}
			if iter > 0 && prevNorm > 0 && wrmsDelta/prevNorm > 0.25 {
				haveLU = false
			}
			prevNorm = wrmsDelta

			if wrmsDelta < 1e-3 {
				fCheck := f(tNext, yIter)
				maxG := 0.0
				for i := 0; i < n; i++ {
					g := math.Abs(yIter[i] - rhsHist[i] - h*beta0*fCheck[i])
					if g > maxG {
						maxG = g
					}
				}
				if maxG <= 1e-11*math.Max(1.0, bdfInfNorm(yIter))+0.01*absTol {
					converged = true
					break
				}
			}
		}

		if !converged {
			rejected++
			justRejected = true
			h *= 0.25
			if order > 1 && stepsAtOrder >= 2 {
				order--
				stepsAtOrder = 0
			}
			continue
		}

		lteVec := make([]float64, n)
		for i := 0; i < n; i++ {
			lteVec[i] = cErr * (yIter[i] - yPred[i])
		}
		errNorm := bdfWRMSNorm(lteVec, yIter, relTol, absTol)
		if errNorm > 1.0 {
			rejected++
			justRejected = true
			factor := 0.9 * math.Pow(errNorm, -1.0/float64(effOrder+1))
			if factor < 0.2 {
				factor = 0.2
			}
			if factor > 0.5 {
				factor = 0.5
			}
			h *= factor
			if rejected >= 2 && order > 1 {
				order--
				stepsAtOrder = 0
			}
			continue
		}

		accepted++
		stepsAtOrder++
		if effOrder > maxOrderUsed {
			maxOrderUsed = effOrder
		}
		if h < minStepUsed {
			minStepUsed = h
		}
		if h > maxStepUsed {
			maxStepUsed = h
		}

		tCurr = tNext
		yCurr = yIter
		if len(histT) < maxHist {
			histT = append([]float64{tCurr}, histT...)
			histY = append([][]float64{cloneVec(yCurr)}, histY...)
		} else {
			copy(histT[1:], histT[:maxHist-1])
			histT[0] = tCurr
			copy(histY[1:], histY[:maxHist-1])
			histY[0] = cloneVec(yCurr)
		}
		pts = append(pts, TrajectoryPoint{T: tCurr, Y: cloneVec(yCurr)})

		bestOrder := effOrder
		factorCurr := 2.0
		if errNorm > 1e-14 {
			factorCurr = 0.9 * math.Pow(errNorm, -1.0/float64(effOrder+1))
		}
		if !justRejected && stepsAtOrder >= effOrder+1 {
			if effOrder == 1 && len(histT) >= 3 && maxOrder >= 2 {
				bestOrder = 2
				stepsAtOrder = 0
			} else if effOrder < maxOrder && len(histT) >= effOrder+3 {
				predUp := bdfLagrangeExtrapolate(histT[0], histT[1:effOrder+3], histY[1:effOrder+3], n)
				_, _, l0Up := bdfVarWeights(histT[0], histT[1:effOrder+2])
				cUp := 1.0 / (l0Up * (histT[0] - histT[effOrder+2]))
				lteUp := make([]float64, n)
				for i := 0; i < n; i++ {
					lteUp[i] = cUp * (yCurr[i] - predUp[i])
				}
				eUp := bdfWRMSNorm(lteUp, yCurr, relTol, absTol)
				factorUp := 2.2
				if eUp > 1e-14 {
					factorUp = 0.9 * math.Pow(eUp, -1.0/float64(effOrder+2))
				}
				if factorUp > 1.15*factorCurr {
					factorCurr = factorUp
					bestOrder = effOrder + 1
					stepsAtOrder = 0
				}
			}
		}
		order = bestOrder

		if justRejected {
			if factorCurr > 1.0 {
				factorCurr = 1.0
			}
			justRejected = false
		} else {
			if factorCurr > 2.0 {
				factorCurr = 2.0
			}
			if factorCurr < 0.5 {
				factorCurr = 0.5
			}
		}
		h *= factorCurr
		if h > maxStep {
			h = maxStep
		}
		if h < minStep {
			h = minStep
		}
	}

	dynRange := 1.0
	if minStepUsed > 0 && !math.IsInf(minStepUsed, 1) {
		dynRange = maxStepUsed / minStepUsed
	}
	return GearBDFTrajectory{
		Trajectory: Trajectory{
			Points:        pts,
			StepsAccepted: accepted,
			StepsRejected: rejected,
		},
		MaxOrderUsed:     maxOrderUsed,
		MinStepUsed:      minStepUsed,
		MaxStepUsed:      maxStepUsed,
		StepDynamicRange: dynRange,
		NewtonIterations: nnewton,
		LUFactorizations: nlu,
	}, nil
}

func bdfVarWeights(tau0 float64, pastT []float64) (alpha []float64, beta0 float64, l0Deriv float64) {
	k := len(pastT)
	alpha = make([]float64, k+1)
	alpha[0] = 1.0
	l0 := 0.0
	for j := 0; j < k; j++ {
		l0 += 1.0 / (tau0 - pastT[j])
	}
	for m := 1; m <= k; m++ {
		tm := pastT[m-1]
		prod := 1.0
		for j := 1; j <= k; j++ {
			if j != m {
				prod *= (tau0 - pastT[j-1]) / (tm - pastT[j-1])
			}
		}
		alpha[m] = (-prod / (tau0 - tm)) / l0
	}
	return alpha, 1.0 / ((tau0 - pastT[0]) * l0), l0
}

func bdfLagrangeExtrapolate(tTarget float64, nodesT []float64, nodesY [][]float64, dim int) []float64 {
	m := len(nodesT)
	out := make([]float64, dim)
	for i := 0; i < m; i++ {
		li := 1.0
		ti := nodesT[i]
		for j := 0; j < m; j++ {
			if i != j {
				li *= (tTarget - nodesT[j]) / (ti - nodesT[j])
			}
		}
		yi := nodesY[i]
		for d := 0; d < dim; d++ {
			out[d] += li * yi[d]
		}
	}
	return out
}

func bdfFiniteDiffJac(f VectorFunction, t float64, y, fBase []float64) [][]float64 {
	n := len(y)
	jac := make([][]float64, n)
	for i := 0; i < n; i++ {
		jac[i] = make([]float64, n)
	}
	yPert := cloneVec(y)
	const sqrtEps = 1.4901161193847656e-8
	for j := 0; j < n; j++ {
		orig := yPert[j]
		step := sqrtEps * math.Max(1.0, math.Abs(orig))
		yPert[j] = orig + step
		actualStep := yPert[j] - orig
		fPert := f(t, yPert)
		yPert[j] = orig
		for i := 0; i < n; i++ {
			jac[i][j] = (fPert[i] - fBase[i]) / actualStep
		}
	}
	return jac
}

func bdfLUFactorize(a [][]float64) ([][]float64, []int, error) {
	n := len(a)
	lu := make([][]float64, n)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		lu[i] = cloneVec(a[i])
		piv[i] = i
	}
	for k := 0; k < n; k++ {
		p := k
		maxVal := math.Abs(lu[k][k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(lu[i][k]); v > maxVal {
				maxVal = v
				p = i
			}
		}
		if maxVal < 1e-15 {
			return nil, nil, errors.New("ode: singular Jacobian in IntegrateGearBDF")
		}
		if p != k {
			lu[k], lu[p] = lu[p], lu[k]
			piv[k], piv[p] = piv[p], piv[k]
		}
		invDiag := 1.0 / lu[k][k]
		for i := k + 1; i < n; i++ {
			lu[i][k] *= invDiag
			mult := lu[i][k]
			for j := k + 1; j < n; j++ {
				lu[i][j] -= mult * lu[k][j]
			}
		}
	}
	return lu, piv, nil
}

func bdfLUSolve(lu [][]float64, piv []int, b []float64) []float64 {
	n := len(b)
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = b[piv[i]]
	}
	for i := 1; i < n; i++ {
		s := x[i]
		for j := 0; j < i; j++ {
			s -= lu[i][j] * x[j]
		}
		x[i] = s
	}
	for i := n - 1; i >= 0; i-- {
		s := x[i]
		for j := i + 1; j < n; j++ {
			s -= lu[i][j] * x[j]
		}
		x[i] = s / lu[i][i]
	}
	return x
}

func bdfWRMSNorm(errVec, refVec []float64, relTol, absTol float64) float64 {
	n := len(errVec)
	sumSq := 0.0
	for i := 0; i < n; i++ {
		r := errVec[i] / (absTol + relTol*math.Abs(refVec[i]))
		sumSq += r * r
	}
	return math.Sqrt(sumSq / float64(n))
}

func bdfInfNorm(v []float64) float64 {
	m := 0.0
	for _, x := range v {
		if a := math.Abs(x); a > m {
			m = a
		}
	}
	return m
}
