package sqp

import (
	"fmt"
	"math"
)

// NonlinearProgram defines a general smooth nonlinear constrained optimization problem:
//
//	minimize    f(x)
//	subject to  c_eq(x) = 0,  c_ineq(x) <= 0,  LowerBounds <= x <= UpperBounds.
//
// When Grad, JacEq, or JacIneq are nil, centered finite differences are computed automatically.
type NonlinearProgram struct {
	Name        string
	Objective   func(x []float64) float64
	Grad        func(x []float64) []float64
	Eq          func(x []float64) []float64
	JacEq       func(x []float64) [][]float64
	Ineq        func(x []float64) []float64
	JacIneq     func(x []float64) [][]float64
	LowerBounds []float64
	UpperBounds []float64
}

// NonlinearSQPConfig configures Powell-Damped BFGS Sequential Quadratic Programming
// with Fletcher-Leyffer / Waechter-Biegler Filter Line Search, Second-Order Correction (SOC),
// and l1-elastic feasibility restoration.
type NonlinearSQPConfig struct {
	InitialX         []float64 `json:"initial_x"`
	MaxIterations    int       `json:"max_iterations,omitempty"`     // Default 150
	StationarityTol  float64   `json:"stationarity_tol,omitempty"`   // ||grad_x L||_inf tolerance (default 1e-8)
	FeasibilityTol   float64   `json:"feasibility_tol,omitempty"`    // Primal feasibility inf-norm tolerance (default 1e-9)
	ComplementTol    float64   `json:"complement_tol,omitempty"`     // Complementary slackness |mu_i * c_i| tolerance (default 1e-9)
	EnableSOC        *bool     `json:"enable_soc,omitempty"`         // Enable Maratos Second-Order Correction (default true)
	MaxSOCSteps      int       `json:"max_soc_steps,omitempty"`      // Recursive SOC refinements per trial step (default 3)
	ElasticPenalty   float64   `json:"elastic_penalty,omitempty"`    // l1-elastic restoration weight (default 1000.0)
	FilterGammaTheta float64   `json:"filter_gamma_theta,omitempty"` // Filter constraint envelope margin (default 1e-5)
	FilterGammaF     float64   `json:"filter_gamma_f,omitempty"`     // Filter objective envelope margin (default 1e-5)
}

// NonlinearSQPResult reports the optimal primal/dual variables, KKT certificates, and Filter-SQP telemetry.
type NonlinearSQPResult struct {
	Name                           string    `json:"name,omitempty"`
	Dimension                      int       `json:"dimension"`
	NumEqualities                  int       `json:"num_equalities"`
	NumInequalities                int       `json:"num_inequalities"`
	Iterations                     int       `json:"iterations"`
	QPSubproblemsSolved            int       `json:"qp_subproblems_solved"`
	FilterEntriesAdded             int       `json:"filter_entries_added"`
	SecondOrderCorrectionsAccepted int       `json:"second_order_corrections_accepted"`
	FeasibilityRestorations        int       `json:"feasibility_restorations"`
	PowellDampedBFGSUpdates        int       `json:"powell_damped_bfgs_updates"`
	MinPowellCurvatureRatio        float64   `json:"min_powell_curvature_ratio"`
	InitialObjective               float64   `json:"initial_objective"`
	Objective                      float64   `json:"objective"`
	X                              []float64 `json:"x"`
	EqMultipliers                  []float64 `json:"eq_multipliers,omitempty"`
	IneqMultipliers                []float64 `json:"ineq_multipliers,omitempty"`
	LowerBoundMultipliers          []float64 `json:"lower_bound_multipliers,omitempty"`
	UpperBoundMultipliers          []float64 `json:"upper_bound_multipliers,omitempty"`
	StationarityInf                float64   `json:"stationarity_inf"`
	PrimalFeasibilityInf           float64   `json:"primal_feasibility_inf"`
	PrimalFeasibilityL1            float64   `json:"primal_feasibility_l1"`
	MinDualMultiplier              float64   `json:"min_dual_multiplier"`
	ComplementarySlacknessInf      float64   `json:"complementary_slackness_inf"`
	ActiveJacobianMinSingularValue float64   `json:"active_jacobian_min_singular_value"`
	HessianSPDVerified             bool      `json:"hessian_spd_verified"`
	KKTCertified                   bool      `json:"kkt_certified"`
}

type filterPair struct {
	theta float64
	f     float64
}

type boundMapEntry struct {
	varIdx  int
	isUpper bool
}

// SolveNonlinearSQP solves a general smooth nonlinear program via Powell-Damped BFGS SQP
// with Fletcher-Leyffer Filter Line Search, Second-Order Correction (SOC), and l1-elastic restoration.
func SolveNonlinearSQP(nlp NonlinearProgram, cfg NonlinearSQPConfig) (NonlinearSQPResult, error) {
	n := len(cfg.InitialX)
	if nlp.Objective == nil || n == 0 {
		return NonlinearSQPResult{}, ErrInvalidProblem
	}
	if (len(nlp.LowerBounds) > 0 && len(nlp.LowerBounds) != n) || (len(nlp.UpperBounds) > 0 && len(nlp.UpperBounds) != n) {
		return NonlinearSQPResult{}, ErrInvalidProblem
	}
	for i := 0; i < n; i++ {
		if len(nlp.LowerBounds) == n && len(nlp.UpperBounds) == n && nlp.LowerBounds[i] > nlp.UpperBounds[i] {
			return NonlinearSQPResult{}, ErrInvalidProblem
		}
	}

	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = 150
	}
	statTol := cfg.StationarityTol
	if statTol <= 0 {
		statTol = 1e-8
	}
	feasTol := cfg.FeasibilityTol
	if feasTol <= 0 {
		feasTol = 1e-9
	}
	compTol := cfg.ComplementTol
	if compTol <= 0 {
		compTol = 1e-9
	}
	enableSOC := true
	if cfg.EnableSOC != nil {
		enableSOC = *cfg.EnableSOC
	}
	maxSOCSteps := cfg.MaxSOCSteps
	if maxSOCSteps <= 0 {
		maxSOCSteps = 3
	}
	elasticPen := cfg.ElasticPenalty
	if elasticPen <= 0 {
		elasticPen = 1000.0
	}
	gammaTheta := cfg.FilterGammaTheta
	if gammaTheta <= 0 || gammaTheta >= 1.0 {
		gammaTheta = 1e-5
	}
	gammaF := cfg.FilterGammaF
	if gammaF <= 0 {
		gammaF = 1e-5
	}

	var boundEntries []boundMapEntry
	if len(nlp.LowerBounds) == n {
		for i := 0; i < n; i++ {
			if !math.IsInf(nlp.LowerBounds[i], -1) {
				boundEntries = append(boundEntries, boundMapEntry{varIdx: i, isUpper: false})
			}
		}
	}
	if len(nlp.UpperBounds) == n {
		for i := 0; i < n; i++ {
			if !math.IsInf(nlp.UpperBounds[i], 1) {
				boundEntries = append(boundEntries, boundMapEntry{varIdx: i, isUpper: true})
			}
		}
	}

	evalGrad := func(x []float64) []float64 {
		if nlp.Grad != nil {
			return nlp.Grad(x)
		}
		return centeredGrad(nlp.Objective, x)
	}
	evalEq := func(x []float64) []float64 {
		if nlp.Eq == nil {
			return nil
		}
		return nlp.Eq(x)
	}
	evalJacEq := func(x []float64) [][]float64 {
		if nlp.Eq == nil {
			return nil
		}
		if nlp.JacEq != nil {
			return nlp.JacEq(x)
		}
		return centeredJac(nlp.Eq, x)
	}
	numUserIneq := 0
	if nlp.Ineq != nil {
		numUserIneq = len(nlp.Ineq(cfg.InitialX))
	}
	evalIneqAll := func(x []float64) []float64 {
		out := make([]float64, 0, numUserIneq+len(boundEntries))
		if nlp.Ineq != nil {
			out = append(out, nlp.Ineq(x)...)
		}
		for _, b := range boundEntries {
			if b.isUpper {
				out = append(out, x[b.varIdx]-nlp.UpperBounds[b.varIdx])
			} else {
				out = append(out, nlp.LowerBounds[b.varIdx]-x[b.varIdx])
			}
		}
		return out
	}
	evalJacIneqAll := func(x []float64) [][]float64 {
		out := make([][]float64, 0, numUserIneq+len(boundEntries))
		if nlp.Ineq != nil {
			if nlp.JacIneq != nil {
				out = append(out, nlp.JacIneq(x)...)
			} else {
				out = append(out, centeredJac(nlp.Ineq, x)...)
			}
		}
		for _, b := range boundEntries {
			row := make([]float64, n)
			if b.isUpper {
				row[b.varIdx] = 1.0
			} else {
				row[b.varIdx] = -1.0
			}
			out = append(out, row)
		}
		return out
	}

	evalThetaAndObj := func(pt []float64) (thetaL1, feasInf, fVal float64, ce, ci []float64) {
		fVal = nlp.Objective(pt)
		ce = evalEq(pt)
		ci = evalIneqAll(pt)
		for _, v := range ce {
			av := math.Abs(v)
			thetaL1 += av
			if av > feasInf {
				feasInf = av
			}
		}
		for _, v := range ci {
			if v > 0 {
				thetaL1 += v
				if v > feasInf {
					feasInf = v
				}
			}
		}
		return thetaL1, feasInf, fVal, ce, ci
	}

	x := cloneVec(cfg.InitialX)
	thetaK, feasInfK, fK, ceK, ciK := evalThetaAndObj(x)
	initObj := fK
	me := len(ceK)
	mi := len(ciK)

	lam := make([]float64, me)
	mu := make([]float64, mi)

	bMat := identityMatrix(n)
	hessSPD := true
	minPowellRatio := 1.0

	// Fletcher-Leyffer / Waechter-Biegler Filter initialization
	thetaMax := math.Max(1e4, 100.0*math.Max(1.0, thetaK))
	thetaMin := 1e-4 * math.Max(1.0, thetaK)
	const (
		etaF    = 1e-4
		deltaSW = 1.0
		sTheta  = 1.1
		sF      = 2.3
	)
	var filter []filterPair

	isAcceptableToFilter := func(th, fv float64) bool {
		if math.IsNaN(th) || math.IsNaN(fv) || math.IsInf(th, 0) || math.IsInf(fv, 0) {
			return false
		}
		if th > thetaMax {
			return false
		}
		for _, fp := range filter {
			if th > fp.theta && fv > fp.f {
				return false
			}
		}
		return true
	}

	augmentFilter := func(th, fv float64) {
		thEnv := (1.0 - gammaTheta) * th
		fEnv := fv - gammaF*th
		// Prune entries dominated by (thEnv, fEnv)
		kept := filter[:0]
		for _, fp := range filter {
			if fp.theta < thEnv || fp.f < fEnv {
				kept = append(kept, fp)
			}
		}
		filter = append(kept, filterPair{theta: thEnv, f: fEnv})
	}

	isTrialAcceptable := func(thTrial, fTrial, alpha, gd float64) (accepted bool, fType bool) {
		if !isAcceptableToFilter(thTrial, fTrial) {
			return false, false
		}
		mLin := -alpha * gd
		switching := gd < 0 && mLin > 0 && thetaK <= thetaMin &&
			math.Pow(mLin, sF)*math.Pow(alpha, 1.0-sF) > deltaSW*math.Pow(math.Max(thetaK, 1e-30), sTheta)

		if switching {
			if fTrial <= fK+etaF*alpha*gd+1e-15*math.Max(1.0, math.Abs(fK)) {
				return true, true
			}
			return false, true
		}
		// h-type sufficient reduction relative to current iterate (thetaK, fK)
		if thTrial <= (1.0-gammaTheta)*thetaK || fTrial <= fK-gammaF*thetaK {
			return true, false
		}
		return false, false
	}

	qpSolved := 0
	filterAdds := 0
	socAccepted := 0
	restorations := 0
	dampedUpdates := 0
	itersUsed := 0

	for iter := 0; iter < maxIter; iter++ {
		gK := evalGrad(x)
		jeK := evalJacEq(x)
		jiK := evalJacIneqAll(x)

		statInf, feasInf, compInf := computeKKTResiduals(gK, ceK, ciK, jeK, jiK, lam, mu)
		if iter > 0 && statInf <= statTol && feasInf <= feasTol && compInf <= compTol {
			break
		}
		itersUsed = iter + 1

		// 1. Solve strictly convex active-set QP subproblem; if locally inconsistent, enter l1-elastic restoration!
		d, qpLam, qpMu, actSet, qpInconsistent, qpErr := solveFilterQPSubproblem(bMat, gK, jeK, ceK, jiK, ciK)
		qpSolved++
		if qpErr != nil && !qpInconsistent {
			bMat = identityMatrix(n)
			d, qpLam, qpMu, actSet, qpInconsistent, qpErr = solveFilterQPSubproblem(bMat, gK, jeK, ceK, jiK, ciK)
			qpSolved++
		}

		inRestoration := false
		if qpInconsistent || qpErr != nil {
			inRestoration = true
			restorations++
			d, qpLam, qpMu = solveL1ElasticRestorationStep(x, bMat, gK, jeK, ceK, jiK, ciK, elasticPen, evalThetaAndObj)
			qpSolved++
		} else {
			// Check immediate KKT satisfaction with exact QP multipliers if step d is negligible.
			sQP, fQP, cQP := computeKKTResiduals(gK, ceK, ciK, jeK, jiK, qpLam, qpMu)
			if vecNormInf(d) <= 1e-11 && sQP <= statTol && fQP <= feasTol && cQP <= compTol {
				lam = qpLam
				mu = qpMu
				break
			}
		}

		// 2. Fletcher-Leyffer Filter Line Search + Recursive Second-Order Correction (SOC)
		gd := dot(gK, d)
		var xNext, ceNext, ciNext []float64
		var thetaNext, feasInfNext, fNext float64
		alphaUsed := 1.0
		stepAccepted := false
		usedFType := false

		if inRestoration {
			// In elastic restoration, line search directly reduces constraint violation theta(x)
			// (or moves off singular constraint Jacobian critical points).
			augmentFilter(thetaK, fK)
			filterAdds++
			alpha := 1.0
			for ls := 0; ls < 25; ls++ {
				cand := addScaled(x, d, alpha)
				thC, fiC, fC, ceC, ciC := evalThetaAndObj(cand)
				if thC < (1.0-1e-4*alpha)*thetaK || (ls == 24 && !math.IsNaN(thC)) {
					xNext, thetaNext, feasInfNext, fNext, ceNext, ciNext = cand, thC, fiC, fC, ceC, ciC
					alphaUsed = alpha
					stepAccepted = true
					break
				}
				alpha *= 0.5
			}
		} else {
			// Try full step alpha = 1.0
			candFull := addScaled(x, d, 1.0)
			thFull, fiFull, fFull, ceFull, ciFull := evalThetaAndObj(candFull)
			okFull, fTypeFull := isTrialAcceptable(thFull, fFull, 1.0, gd)
			if okFull {
				xNext, thetaNext, feasInfNext, fNext, ceNext, ciNext = candFull, thFull, fiFull, fFull, ceFull, ciFull
				alphaUsed = 1.0
				stepAccepted = true
				usedFType = fTypeFull
			} else if enableSOC && len(actSet.rows) > 0 && (thFull > thetaK || !okFull) {
				// Waechter-Biegler / Fletcher-Leyffer Second-Order Correction (SOC) for the Maratos effect:
				// Solve min 0.5 ||d_soc||_B^2 s.t. A_act * d_soc = -c_act(x_soc) recursively up to maxSOCSteps.
				xSOC := candFull
				ceSOC, ciSOC := ceFull, ciFull
				thPrevSOC := math.Max(thFull, thetaK)
				dTotalNorm := vecNorm2(d)

				for socStep := 0; socStep < maxSOCSteps; socStep++ {
					cAct := evalActiveValues(ceSOC, ciSOC, actSet.ineqIndices)
					if vecNormInf(cAct) <= 1e-14 {
						break
					}
					dSOC, socErr := minBNormCorrection(bMat, actSet.rows, cAct)
					if socErr != nil || vecNorm2(dSOC) > 2.0*math.Max(1e-6, dTotalNorm) {
						break
					}
					candSOC := addScaled(xSOC, dSOC, 1.0)
					thSOC, fiSOC, fSOC, ceCand, ciCand := evalThetaAndObj(candSOC)
					okSOC, fTypeSOC := isTrialAcceptable(thSOC, fSOC, 1.0, gd)
					if okSOC {
						xNext, thetaNext, feasInfNext, fNext, ceNext, ciNext = candSOC, thSOC, fiSOC, fSOC, ceCand, ciCand
						alphaUsed = 1.0
						stepAccepted = true
						usedFType = fTypeSOC
						socAccepted++
						break
					}
					if socStep > 0 && thSOC > 0.99*thPrevSOC {
						break
					}
					xSOC = candSOC
					ceSOC, ciSOC = ceCand, ciCand
					thPrevSOC = thSOC
				}
			}

			// Backtracking Filter Line Search if alpha = 1 (+ SOC) was not accepted.
			if !stepAccepted {
				alpha := 0.5
				for ls := 0; ls < 32; ls++ {
					cand := addScaled(x, d, alpha)
					thC, fiC, fC, ceC, ciC := evalThetaAndObj(cand)
					okC, fTypeC := isTrialAcceptable(thC, fC, alpha, gd)
					if okC {
						xNext, thetaNext, feasInfNext, fNext, ceNext, ciNext = cand, thC, fiC, fC, ceC, ciC
						alphaUsed = alpha
						stepAccepted = true
						usedFType = fTypeC
						break
					}
					alpha *= 0.5
				}
			}

			// If backtracking stalled due to nonlinear curvature mismatch, invoke l1-elastic restoration!
			if !stepAccepted && thetaK > feasTol {
				restorations++
				augmentFilter(thetaK, fK)
				filterAdds++
				dRest, rLam, rMu := solveL1ElasticRestorationStep(x, bMat, gK, jeK, ceK, jiK, ciK, elasticPen, evalThetaAndObj)
				qpSolved++
				qpLam, qpMu = rLam, rMu
				alpha := 1.0
				for ls := 0; ls < 25; ls++ {
					cand := addScaled(x, dRest, alpha)
					thC, fiC, fC, ceC, ciC := evalThetaAndObj(cand)
					if thC < thetaK || ls == 24 {
						xNext, thetaNext, feasInfNext, fNext, ceNext, ciNext = cand, thC, fiC, fC, ceC, ciC
						alphaUsed = alpha
						stepAccepted = true
						usedFType = true // filter already augmented
						break
					}
					alpha *= 0.5
				}
			} else if !stepAccepted {
				// Tiny feasible step fallback
				cand := addScaled(x, d, 1e-6)
				thC, fiC, fC, ceC, ciC := evalThetaAndObj(cand)
				xNext, thetaNext, feasInfNext, fNext, ceNext, ciNext = cand, thC, fiC, fC, ceC, ciC
				alphaUsed = 1e-6
				usedFType = true
			}

			// Augment filter on h-type steps (when switching/Armijo did not apply).
			if stepAccepted && !usedFType && thetaK > 0 {
				augmentFilter(thetaK, fK)
				filterAdds++
			}
		}

		// 3. Smooth primal-dual multiplier update (preserving mu >= 0)
		for j := range lam {
			lam[j] += alphaUsed * (qpLam[j] - lam[j])
		}
		for k := range mu {
			mu[k] += alphaUsed * (qpMu[k] - mu[k])
			if mu[k] < 0 {
				mu[k] = 0
			}
		}

		// 4. Powell's Damped BFGS update of B_k guaranteeing s^T B_{k+1} s >= 0.2 s^T B_k s > 0!
		s := make([]float64, n)
		for i := 0; i < n; i++ {
			s[i] = xNext[i] - x[i]
		}
		if vecNorm2(s) > 1e-14 {
			glOld := lagrangianGrad(gK, jeK, jiK, lam, mu)
			gNext := evalGrad(xNext)
			jeNext := evalJacEq(xNext)
			jiNext := evalJacIneqAll(xNext)
			glNew := lagrangianGrad(gNext, jeNext, jiNext, lam, mu)

			y := make([]float64, n)
			for i := 0; i < n; i++ {
				y[i] = glNew[i] - glOld[i]
			}
			bs := matVec(bMat, s)
			sBs := dot(s, bs)
			sy := dot(s, y)
			if sBs > 1e-16 {
				thetaPowell := 1.0
				if sy < 0.2*sBs {
					thetaPowell = (0.8 * sBs) / (sBs - sy)
					dampedUpdates++
				}
				rVec := make([]float64, n)
				for i := 0; i < n; i++ {
					rVec[i] = thetaPowell*y[i] + (1.0-thetaPowell)*bs[i]
				}
				sr := dot(s, rVec)
				ratio := sr / sBs
				if ratio < minPowellRatio {
					minPowellRatio = ratio
				}
				if sr > 1e-16 {
					for r := 0; r < n; r++ {
						for c := r; c < n; c++ {
							val := bMat[r][c] + (rVec[r]*rVec[c])/sr - (bs[r]*bs[c])/sBs
							bMat[r][c] = val
							bMat[c][r] = val
						}
					}
					if !isCholeskySPD(bMat) {
						hessSPD = false
						bMat = identityMatrix(n)
					}
				}
			}
		}

		x = xNext
		thetaK, feasInfK, fK, ceK, ciK = thetaNext, feasInfNext, fNext, ceNext, ciNext
		_ = feasInfK
	}

	// Final multiplier polish & KKT certification at x*.
	gFinal := evalGrad(x)
	thetaFinal, feasInfFinal, fFinal, ceFinal, ciFinal := evalThetaAndObj(x)
	jeFinal := evalJacEq(x)
	jiFinal := evalJacIneqAll(x)

	statInf, _, compInf := computeKKTResiduals(gFinal, ceFinal, ciFinal, jeFinal, jiFinal, lam, mu)
	if lsLam, lsMu, ok := refineKKTMultipliers(gFinal, ceFinal, ciFinal, jeFinal, jiFinal, feasTol); ok {
		s2, _, c2 := computeKKTResiduals(gFinal, ceFinal, ciFinal, jeFinal, jiFinal, lsLam, lsMu)
		if math.Max(s2, c2) < math.Max(statInf, compInf) {
			lam, mu = lsLam, lsMu
			statInf, compInf = s2, c2
		}
	}

	minMu := 0.0
	for i, v := range mu {
		if i == 0 || v < minMu {
			minMu = v
		}
	}

	var userIneqMult, lbMult, ubMult []float64
	if numUserIneq > 0 {
		userIneqMult = cloneVec(mu[:numUserIneq])
	}
	if len(boundEntries) > 0 {
		if len(nlp.LowerBounds) == n {
			lbMult = make([]float64, n)
		}
		if len(nlp.UpperBounds) == n {
			ubMult = make([]float64, n)
		}
		for idx, b := range boundEntries {
			mVal := mu[numUserIneq+idx]
			if b.isUpper {
				ubMult[b.varIdx] = mVal
			} else {
				lbMult[b.varIdx] = mVal
			}
		}
	}

	minSig := activeJacobianMinSingularValue(jeFinal, jiFinal, ciFinal, math.Max(1e-5, 100.0*feasTol))
	spdOK := hessSPD && isCholeskySPD(bMat) && minPowellRatio >= 0.2-1e-12
	kktOK := statInf <= statTol && feasInfFinal <= feasTol && minMu >= -1e-10 && compInf <= compTol

	res := NonlinearSQPResult{
		Name:                           nlp.Name,
		Dimension:                      n,
		NumEqualities:                  me,
		NumInequalities:                mi,
		Iterations:                     itersUsed,
		QPSubproblemsSolved:            qpSolved,
		FilterEntriesAdded:             filterAdds,
		SecondOrderCorrectionsAccepted: socAccepted,
		FeasibilityRestorations:        restorations,
		PowellDampedBFGSUpdates:        dampedUpdates,
		MinPowellCurvatureRatio:        minPowellRatio,
		InitialObjective:               initObj,
		Objective:                      fFinal,
		X:                              x,
		EqMultipliers:                  lam,
		IneqMultipliers:                userIneqMult,
		LowerBoundMultipliers:          lbMult,
		UpperBoundMultipliers:          ubMult,
		StationarityInf:                statInf,
		PrimalFeasibilityInf:           feasInfFinal,
		PrimalFeasibilityL1:            thetaFinal,
		MinDualMultiplier:              minMu,
		ComplementarySlacknessInf:      compInf,
		ActiveJacobianMinSingularValue: minSig,
		HessianSPDVerified:             spdOK,
		KKTCertified:                   kktOK,
	}
	if !kktOK {
		return res, ErrMaxIterations
	}
	return res, nil
}

// solveFilterQPSubproblem solves min 0.5 d^T B d + g^T d s.t. je*d + ce = 0, ji*d + ci <= 0.
// If the linearized constraints have no feasible solution, inconsistent=true is returned so
// the caller enters the exact l1-elastic feasibility restoration phase.
func solveFilterQPSubproblem(
	bMat [][]float64,
	g []float64,
	je [][]float64, ce []float64,
	ji [][]float64, ci []float64,
) (d []float64, lam []float64, mu []float64, act activeSetInfo, inconsistent bool, err error) {
	n := len(g)
	me := len(ce)
	mi := len(ci)

	rhsEq := make([]float64, me)
	for i := 0; i < me; i++ {
		rhsEq[i] = -ce[i]
	}
	rhsIneq := make([]float64, mi)
	for i := 0; i < mi; i++ {
		rhsIneq[i] = -ci[i]
	}

	p, feas := findLinearFeasiblePointLarge(n, je, rhsEq, ji, rhsIneq)
	if !feas {
		return nil, nil, nil, activeSetInfo{}, true, fmt.Errorf("sqp: inconsistent linearized QP")
	}

	luB, pivB, fErr := luFactorize(bMat)
	if fErr != nil {
		return nil, nil, nil, activeSetInfo{}, false, fErr
	}

	var work []int
	inWork := make([]bool, mi)
	for k := 0; k < mi; k++ {
		if math.Abs(dot(ji[k], p)-rhsIneq[k]) <= 1e-9 && canAppendRow(je, ji, work, k) {
			work = append(work, k)
			inWork[k] = true
		}
	}

	maxQPIter := 10 * (n + me + mi + 6)
	lamOut := make([]float64, me)
	muOut := make([]float64, mi)

	for it := 0; it < maxQPIter; it++ {
		mAct := me + len(work)
		aAct := make([][]float64, 0, mAct)
		aAct = append(aAct, je...)
		for _, k := range work {
			aAct = append(aAct, ji[k])
		}

		bp := matVec(bMat, p)
		rg := make([]float64, n)
		for i := 0; i < n; i++ {
			rg[i] = bp[i] + g[i]
		}

		var step []float64
		var nu []float64

		if mAct == 0 {
			negRg := make([]float64, n)
			for i := 0; i < n; i++ {
				negRg[i] = -rg[i]
			}
			step = luSolve(luB, pivB, negRg)
		} else {
			bInvRg := luSolve(luB, pivB, rg)
			bInvAT := make([][]float64, mAct)
			for r := 0; r < mAct; r++ {
				bInvAT[r] = luSolve(luB, pivB, aAct[r])
			}
			sMat := make([][]float64, mAct)
			rhsS := make([]float64, mAct)
			for r := 0; r < mAct; r++ {
				sMat[r] = make([]float64, mAct)
				rhsS[r] = -dot(aAct[r], bInvRg)
				for c := 0; c < mAct; c++ {
					val := dot(aAct[r], bInvAT[c])
					if r == c {
						val += 1e-13
					}
					sMat[r][c] = val
				}
			}
			luS, pivS, sErr := luFactorize(sMat)
			if sErr != nil {
				if len(work) > 0 {
					last := work[len(work)-1]
					inWork[last] = false
					work = work[:len(work)-1]
					continue
				}
				return nil, nil, nil, activeSetInfo{}, true, sErr
			}
			nu = luSolve(luS, pivS, rhsS)
			step = make([]float64, n)
			for i := 0; i < n; i++ {
				v := -bInvRg[i]
				for r := 0; r < mAct; r++ {
					v -= nu[r] * bInvAT[r][i]
				}
				step[i] = v
			}
		}

		if vecNorm2(step) <= 1e-11 {
			dropPos := -1
			minVal := -1e-10
			for idx := range work {
				val := nu[me+idx]
				if val < minVal {
					minVal = val
					dropPos = idx
				}
			}
			if dropPos == -1 {
				for j := 0; j < me; j++ {
					lamOut[j] = nu[j]
				}
				for idx, k := range work {
					if nu[me+idx] > 0 {
						muOut[k] = nu[me+idx]
					}
				}
				return p, lamOut, muOut, activeSetInfo{rows: aAct, ineqIndices: append([]int(nil), work...)}, false, nil
			}
			dropped := work[dropPos]
			inWork[dropped] = false
			work = append(work[:dropPos], work[dropPos+1:]...)
			continue
		}

		alpha := 1.0
		blockIdx := -1
		for k := 0; k < mi; k++ {
			if inWork[k] {
				continue
			}
			ad := dot(ji[k], step)
			if ad > 1e-12 {
				slack := rhsIneq[k] - dot(ji[k], p)
				if slack < 0 {
					slack = 0
				}
				cand := slack / ad
				if cand < alpha {
					alpha = cand
					blockIdx = k
				}
			}
		}
		for i := 0; i < n; i++ {
			p[i] += alpha * step[i]
		}
		if blockIdx != -1 && canAppendRow(je, ji, work, blockIdx) {
			work = append(work, blockIdx)
			inWork[blockIdx] = true
		}
	}

	mAct := me + len(work)
	aAct := make([][]float64, 0, mAct)
	aAct = append(aAct, je...)
	for _, k := range work {
		aAct = append(aAct, ji[k])
	}
	return p, lamOut, muOut, activeSetInfo{rows: aAct, ineqIndices: work}, false, nil
}

// solveL1ElasticRestorationStep solves the always-feasible l1-elastic restoration convex QP:
//
//	min_{d, r+, r-, s >= 0}  0.5 d^T B d + (1/pen) g^T d + 0.5*eps*(||r+||^2 + ||r-||^2 + ||s||^2) + 1^T(r+ + r- + s)
//	s.t.                     J_eq d - r+ + r- = -c_eq,   J_ineq d - s <= -c_ineq,   r+, r-, s >= 0.
func solveL1ElasticRestorationStep(
	x []float64,
	bMat [][]float64,
	g []float64,
	je [][]float64, ce []float64,
	ji [][]float64, ci []float64,
	pen float64,
	evalTheta func([]float64) (float64, float64, float64, []float64, []float64),
) ([]float64, []float64, []float64) {
	n := len(x)
	me := len(ce)
	mi := len(ci)
	totalVars := n + 2*me + mi

	// Build augmented SPD Hessian H_aug and linear gradient g_aug.
	hAug := make([][]float64, totalVars)
	for i := 0; i < totalVars; i++ {
		hAug[i] = make([]float64, totalVars)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			hAug[i][j] = bMat[i][j]
		}
	}
	const epsSlack = 1e-4
	for i := n; i < totalVars; i++ {
		hAug[i][i] = epsSlack
	}

	gAug := make([]float64, totalVars)
	for i := 0; i < n; i++ {
		gAug[i] = g[i] / pen
	}
	for i := n; i < totalVars; i++ {
		gAug[i] = 1.0
	}

	// Equalities: J_eq * d - r^+ + r^- + c_eq = 0
	jeAug := make([][]float64, me)
	for r := 0; r < me; r++ {
		row := make([]float64, totalVars)
		copy(row[:n], je[r])
		row[n+r] = -1.0
		row[n+me+r] = 1.0
		jeAug[r] = row
	}

	// Inequalities:
	//   1) J_ineq * d - s + c_ineq <= 0   (mi rows)
	//   2) -r^+ <= 0, -r^- <= 0, -s <= 0  (2*me + mi rows)
	numSlacks := 2*me + mi
	jiAug := make([][]float64, mi+numSlacks)
	ciAug := make([]float64, mi+numSlacks)
	for k := 0; k < mi; k++ {
		row := make([]float64, totalVars)
		copy(row[:n], ji[k])
		row[n+2*me+k] = -1.0
		jiAug[k] = row
		ciAug[k] = ci[k]
	}
	for sIdx := 0; sIdx < numSlacks; sIdx++ {
		row := make([]float64, totalVars)
		row[n+sIdx] = -1.0
		jiAug[mi+sIdx] = row
		ciAug[mi+sIdx] = 0.0
	}

	// Explicit feasible initial point w0 = (0, r0^+, r0^-, s0) -> solve directly via active-set!
	w0 := make([]float64, totalVars)
	for r := 0; r < me; r++ {
		if ce[r] >= 0 {
			w0[n+r] = ce[r]
		} else {
			w0[n+me+r] = -ce[r]
		}
	}
	for k := 0; k < mi; k++ {
		if ci[k] > 0 {
			w0[n+2*me+k] = ci[k]
		}
	}

	wSol, eqMult, ineqMult := solveFeasibleActiveSetQP(hAug, gAug, jeAug, ce, jiAug, ciAug, w0)
	d := cloneVec(wSol[:n])

	lam := make([]float64, me)
	for r := 0; r < me; r++ {
		lam[r] = pen * eqMult[r]
	}
	mu := make([]float64, mi)
	for k := 0; k < mi; k++ {
		if ineqMult[k] > 0 {
			mu[k] = pen * ineqMult[k]
		}
	}

	// If x sits at a stationary/singular point of constraint Jacobian (e.g. x=0 on x^2+y^2=1),
	// probe coordinate perturbations so restoration escapes degenerate critical manifolds.
	if vecNorm2(d) < 1e-10 {
		th0, _, _, _, _ := evalTheta(x)
		bestTh := th0
		for j := 0; j < n; j++ {
			for _, step := range []float64{0.1, -0.1, 0.25, -0.25} {
				probe := cloneVec(x)
				probe[j] += step
				thP, _, _, _, _ := evalTheta(probe)
				if thP < bestTh {
					bestTh = thP
					d = make([]float64, n)
					d[j] = step
				}
			}
		}
		if vecNorm2(d) < 1e-10 {
			for j := 0; j < n; j++ {
				d[j] = 0.05 * float64(j+1)
			}
		}
	}
	return d, lam, mu
}

func solveFeasibleActiveSetQP(
	hMat [][]float64,
	g []float64,
	je [][]float64, ce []float64,
	ji [][]float64, ci []float64,
	pInit []float64,
) ([]float64, []float64, []float64) {
	n := len(g)
	me := len(ce)
	mi := len(ci)
	p := cloneVec(pInit)
	rhsIneq := make([]float64, mi)
	for k := 0; k < mi; k++ {
		rhsIneq[k] = -ci[k]
	}

	luH, pivH, err := luFactorize(hMat)
	if err != nil {
		return p, make([]float64, me), make([]float64, mi)
	}

	var work []int
	inWork := make([]bool, mi)
	for k := 0; k < mi; k++ {
		if math.Abs(dot(ji[k], p)-rhsIneq[k]) <= 1e-10 && canAppendRow(je, ji, work, k) {
			work = append(work, k)
			inWork[k] = true
		}
	}

	lamOut := make([]float64, me)
	muOut := make([]float64, mi)
	maxIt := 8 * (n + me + mi + 4)

	for it := 0; it < maxIt; it++ {
		mAct := me + len(work)
		aAct := make([][]float64, 0, mAct)
		aAct = append(aAct, je...)
		for _, k := range work {
			aAct = append(aAct, ji[k])
		}

		hp := matVec(hMat, p)
		rg := make([]float64, n)
		for i := 0; i < n; i++ {
			rg[i] = hp[i] + g[i]
		}

		var step []float64
		var nu []float64
		if mAct == 0 {
			negRg := make([]float64, n)
			for i := 0; i < n; i++ {
				negRg[i] = -rg[i]
			}
			step = luSolve(luH, pivH, negRg)
		} else {
			hInvRg := luSolve(luH, pivH, rg)
			hInvAT := make([][]float64, mAct)
			for r := 0; r < mAct; r++ {
				hInvAT[r] = luSolve(luH, pivH, aAct[r])
			}
			sMat := make([][]float64, mAct)
			rhsS := make([]float64, mAct)
			for r := 0; r < mAct; r++ {
				sMat[r] = make([]float64, mAct)
				rhsS[r] = -dot(aAct[r], hInvRg)
				for c := 0; c < mAct; c++ {
					val := dot(aAct[r], hInvAT[c])
					if r == c {
						val += 1e-12
					}
					sMat[r][c] = val
				}
			}
			luS, pivS, sErr := luFactorize(sMat)
			if sErr != nil {
				if len(work) > 0 {
					last := work[len(work)-1]
					inWork[last] = false
					work = work[:len(work)-1]
					continue
				}
				break
			}
			nu = luSolve(luS, pivS, rhsS)
			step = make([]float64, n)
			for i := 0; i < n; i++ {
				v := -hInvRg[i]
				for r := 0; r < mAct; r++ {
					v -= nu[r] * hInvAT[r][i]
				}
				step[i] = v
			}
		}

		if vecNorm2(step) <= 1e-10 {
			dropPos := -1
			minVal := -1e-9
			for idx := range work {
				if nu[me+idx] < minVal {
					minVal = nu[me+idx]
					dropPos = idx
				}
			}
			if dropPos == -1 {
				copy(lamOut, nu[:me])
				for idx, k := range work {
					if nu[me+idx] > 0 {
						muOut[k] = nu[me+idx]
					}
				}
				return p, lamOut, muOut
			}
			dropped := work[dropPos]
			inWork[dropped] = false
			work = append(work[:dropPos], work[dropPos+1:]...)
			continue
		}

		alpha := 1.0
		blockIdx := -1
		for k := 0; k < mi; k++ {
			if inWork[k] {
				continue
			}
			ad := dot(ji[k], step)
			if ad > 1e-12 {
				slack := rhsIneq[k] - dot(ji[k], p)
				if slack < 0 {
					slack = 0
				}
				cand := slack / ad
				if cand < alpha {
					alpha = cand
					blockIdx = k
				}
			}
		}
		for i := 0; i < n; i++ {
			p[i] += alpha * step[i]
		}
		if blockIdx != -1 && canAppendRow(je, ji, work, blockIdx) {
			work = append(work, blockIdx)
			inWork[blockIdx] = true
		}
	}
	return p, lamOut, muOut
}

// findLinearFeasiblePointLarge runs Phase-1 Simplex with scaling pivot budget for general NLPs.
func findLinearFeasiblePointLarge(n int, je [][]float64, rhsEq []float64, ji [][]float64, rhsIneq []float64) ([]float64, bool) {
	me := len(rhsEq)
	mi := len(rhsIneq)
	if me == 0 && mi == 0 {
		return make([]float64, n), true
	}
	zeroOK := true
	for _, v := range rhsEq {
		if math.Abs(v) > 1e-11 {
			zeroOK = false
			break
		}
	}
	if zeroOK {
		for _, v := range rhsIneq {
			if v < -1e-11 {
				zeroOK = false
				break
			}
		}
	}
	if zeroOK {
		return make([]float64, n), true
	}

	m := me + mi
	structCols := 2*n + mi
	type rowSpec struct {
		cf    []float64
		rhs   float64
		artif bool
		sCol  int
	}
	specs := make([]rowSpec, 0, m)
	numArt := 0

	for r := 0; r < me; r++ {
		cf := make([]float64, structCols)
		for j := 0; j < n; j++ {
			cf[j] = je[r][j]
			cf[n+j] = -je[r][j]
		}
		rhs := rhsEq[r]
		if rhs < 0 {
			rhs = -rhs
			for j := range cf {
				cf[j] = -cf[j]
			}
		}
		specs = append(specs, rowSpec{cf: cf, rhs: rhs, artif: true, sCol: -1})
		numArt++
	}
	for k := 0; k < mi; k++ {
		cf := make([]float64, structCols)
		for j := 0; j < n; j++ {
			cf[j] = ji[k][j]
			cf[n+j] = -ji[k][j]
		}
		sCol := 2*n + k
		cf[sCol] = 1.0
		rhs := rhsIneq[k]
		needArt := false
		if rhs < 0 {
			rhs = -rhs
			for j := range cf {
				cf[j] = -cf[j]
			}
			needArt = true
			numArt++
		}
		specs = append(specs, rowSpec{cf: cf, rhs: rhs, artif: needArt, sCol: sCol})
	}

	totalCols := structCols + numArt
	tab := make([][]float64, m+1)
	for r := range tab {
		tab[r] = make([]float64, totalCols+1)
	}
	basis := make([]int, m)
	aCol := structCols
	for r, sp := range specs {
		copy(tab[r][:structCols], sp.cf)
		tab[r][totalCols] = sp.rhs
		if sp.artif {
			tab[r][aCol] = 1.0
			basis[r] = aCol
			tab[m][aCol] = 1.0
			aCol++
		} else {
			basis[r] = sp.sCol
		}
	}
	for r := 0; r < m; r++ {
		if basis[r] >= structCols {
			for c := 0; c <= totalCols; c++ {
				tab[m][c] -= tab[r][c]
			}
		}
	}

	maxPivots := max(1200, 25*(totalCols+m))
	for iter := 0; iter < maxPivots; iter++ {
		enter := -1
		minRC := -1e-9
		for c := 0; c < totalCols; c++ {
			if tab[m][c] < minRC {
				minRC = tab[m][c]
				enter = c
			}
		}
		if enter == -1 {
			break
		}
		leave := -1
		minR := math.Inf(1)
		for r := 0; r < m; r++ {
			a := tab[r][enter]
			if a > 1e-9 {
				ratio := math.Max(0, tab[r][totalCols]) / a
				if ratio < minR-1e-12 || (math.Abs(ratio-minR) <= 1e-12 && (leave == -1 || basis[r] < basis[leave])) {
					minR = ratio
					leave = r
				}
			}
		}
		if leave == -1 {
			return nil, false
		}
		piv := tab[leave][enter]
		for c := 0; c <= totalCols; c++ {
			tab[leave][c] /= piv
		}
		for r := 0; r <= m; r++ {
			if r == leave {
				continue
			}
			f := tab[r][enter]
			if f != 0 {
				for c := 0; c <= totalCols; c++ {
					tab[r][c] -= f * tab[leave][c]
				}
			}
		}
		basis[leave] = enter
	}

	if -tab[m][totalCols] > 1e-6 {
		return nil, false
	}
	vals := make([]float64, structCols)
	for r := 0; r < m; r++ {
		if basis[r] < structCols {
			vals[basis[r]] = math.Max(0, tab[r][totalCols])
		}
	}
	p := make([]float64, n)
	for j := 0; j < n; j++ {
		p[j] = vals[j] - vals[n+j]
	}
	return p, true
}

// ============================================================================
// Canonical Nonlinear Constrained Benchmark Builders (v0.2.0)
// ============================================================================

// BuildHS71NonlinearProgram builds Hock-Schittkowski #71 with explicit equality and 9 inequalities
// (25 - x0*x1*x2*x3 <= 0, 1 - x_i <= 0, x_i - 5 <= 0) and standard starting point (1, 5, 5, 1).
func BuildHS71NonlinearProgram() (NonlinearProgram, []float64) {
	nlp := NonlinearProgram{
		Name: "hs71",
		Objective: func(x []float64) float64 {
			return x[0]*x[3]*(x[0]+x[1]+x[2]) + x[2]
		},
		Grad: func(x []float64) []float64 {
			return []float64{
				x[3] * (2.0*x[0] + x[1] + x[2]),
				x[0] * x[3],
				x[0]*x[3] + 1.0,
				x[0] * (x[0] + x[1] + x[2]),
			}
		},
		Eq: func(x []float64) []float64 {
			return []float64{x[0]*x[0] + x[1]*x[1] + x[2]*x[2] + x[3]*x[3] - 40.0}
		},
		JacEq: func(x []float64) [][]float64 {
			return [][]float64{{2.0 * x[0], 2.0 * x[1], 2.0 * x[2], 2.0 * x[3]}}
		},
		Ineq: func(x []float64) []float64 {
			return []float64{
				25.0 - x[0]*x[1]*x[2]*x[3],
				1.0 - x[0], 1.0 - x[1], 1.0 - x[2], 1.0 - x[3],
				x[0] - 5.0, x[1] - 5.0, x[2] - 5.0, x[3] - 5.0,
			}
		},
		JacIneq: func(x []float64) [][]float64 {
			return [][]float64{
				{-x[1] * x[2] * x[3], -x[0] * x[2] * x[3], -x[0] * x[1] * x[3], -x[0] * x[1] * x[2]},
				{-1, 0, 0, 0},
				{0, -1, 0, 0},
				{0, 0, -1, 0},
				{0, 0, 0, -1},
				{1, 0, 0, 0},
				{0, 1, 0, 0},
				{0, 0, 1, 0},
				{0, 0, 0, 1},
			}
		},
	}
	return nlp, []float64{1.0, 5.0, 5.0, 1.0}
}

// BuildHS77NonlinearProgram builds Hock-Schittkowski #77 (5 variables, 2 nonconvex trigonometric/quartic equalities).
func BuildHS77NonlinearProgram() (NonlinearProgram, []float64) {
	nlp := NonlinearProgram{
		Name: "hs77",
		Objective: func(x []float64) float64 {
			d0 := x[0] - 1.0
			d1 := x[0] - x[1]
			d2 := x[2] - 1.0
			d3 := x[3] - 1.0
			d4 := x[4] - 1.0
			d3Sq := d3 * d3
			d4Sq := d4 * d4
			return d0*d0 + d1*d1 + d2*d2 + d3Sq*d3Sq + d4Sq*d4Sq*d4Sq
		},
		Grad: func(x []float64) []float64 {
			d3 := x[3] - 1.0
			d4 := x[4] - 1.0
			return []float64{
				2.0*(x[0]-1.0) + 2.0*(x[0]-x[1]),
				-2.0 * (x[0] - x[1]),
				2.0 * (x[2] - 1.0),
				4.0 * d3 * d3 * d3,
				6.0 * d4 * d4 * d4 * d4 * d4,
			}
		},
		Eq: func(x []float64) []float64 {
			return []float64{
				x[0]*x[0]*x[3] + math.Sin(x[3]-x[4]) - 2.0*math.Sqrt2,
				x[1] + math.Pow(x[2], 4)*x[3]*x[3] - 8.0 - math.Sqrt2,
			}
		},
		JacEq: func(x []float64) [][]float64 {
			cs := math.Cos(x[3] - x[4])
			x23 := x[2] * x[2] * x[2]
			x24 := x23 * x[2]
			return [][]float64{
				{2.0 * x[0] * x[3], 0, 0, x[0]*x[0] + cs, -cs},
				{0, 1.0, 4.0 * x23 * x[3] * x[3], 2.0 * x24 * x[3], 0},
			}
		},
	}
	return nlp, []float64{2.0, 2.0, 2.0, 2.0, 2.0}
}

// BuildHS100NonlinearProgram builds Hock-Schittkowski #100 (7 variables, 4 nonlinear polynomial inequalities).
func BuildHS100NonlinearProgram() (NonlinearProgram, []float64) {
	nlp := NonlinearProgram{
		Name: "hs100",
		Objective: func(x []float64) float64 {
			d0 := x[0] - 10.0
			d1 := x[1] - 12.0
			x2Sq := x[2] * x[2]
			d3 := x[3] - 11.0
			x4Sq := x[4] * x[4]
			x6Sq := x[6] * x[6]
			return d0*d0 + 5.0*d1*d1 + x2Sq*x2Sq + 3.0*d3*d3 +
				10.0*x4Sq*x4Sq*x4Sq + 7.0*x[5]*x[5] + x6Sq*x6Sq -
				4.0*x[5]*x[6] - 10.0*x[5] - 8.0*x[6]
		},
		Grad: func(x []float64) []float64 {
			return []float64{
				2.0 * (x[0] - 10.0),
				10.0 * (x[1] - 12.0),
				4.0 * x[2] * x[2] * x[2],
				6.0 * (x[3] - 11.0),
				60.0 * math.Pow(x[4], 5),
				14.0*x[5] - 4.0*x[6] - 10.0,
				4.0*x[6]*x[6]*x[6] - 4.0*x[5] - 8.0,
			}
		},
		Ineq: func(x []float64) []float64 {
			x1Sq := x[1] * x[1]
			return []float64{
				2.0*x[0]*x[0] + 3.0*x1Sq*x1Sq + x[2] + 4.0*x[3]*x[3] + 5.0*x[4] - 127.0,
				7.0*x[0] + 3.0*x[1] + 10.0*x[2]*x[2] + x[3] - x[4] - 282.0,
				23.0*x[0] + x[1]*x[1] + 6.0*x[5]*x[5] - 8.0*x[6] - 196.0,
				4.0*x[0]*x[0] + x[1]*x[1] - 3.0*x[0]*x[1] + 2.0*x[2]*x[2] + 5.0*x[5] - 11.0*x[6],
			}
		},
		JacIneq: func(x []float64) [][]float64 {
			return [][]float64{
				{4.0 * x[0], 12.0 * x[1] * x[1] * x[1], 1.0, 8.0 * x[3], 5.0, 0, 0},
				{7.0, 3.0, 20.0 * x[2], 1.0, -1.0, 0, 0},
				{23.0, 2.0 * x[1], 0, 0, 0, 12.0 * x[5], -8.0},
				{8.0*x[0] - 3.0*x[1], 2.0*x[1] - 3.0*x[0], 4.0 * x[2], 0, 0, 5.0, -11.0},
			}
		},
	}
	return nlp, []float64{1.0, 2.0, 0.0, 4.0, 0.0, 1.0, 1.0}
}

// BuildCurvedRosenbrockNonlinearProgram builds Rosenbrock on the curved manifold x0^2 + x1^2 = 2
// with inequality x0 - 2*x1 + 0.5 <= 0, starting directly on the circle far from (1, 1) where Maratos occurs.
func BuildCurvedRosenbrockNonlinearProgram() (NonlinearProgram, []float64) {
	nlp := NonlinearProgram{
		Name: "rosenbrock_circle_maratos",
		Objective: func(x []float64) float64 {
			t1 := 1.0 - x[0]
			t2 := x[1] - x[0]*x[0]
			return t1*t1 + 100.0*t2*t2
		},
		Grad: func(x []float64) []float64 {
			return []float64{
				-2.0*(1.0-x[0]) - 400.0*x[0]*(x[1]-x[0]*x[0]),
				200.0 * (x[1] - x[0]*x[0]),
			}
		},
		Eq: func(x []float64) []float64 {
			return []float64{x[0]*x[0] + x[1]*x[1] - 2.0}
		},
		JacEq: func(x []float64) [][]float64 {
			return [][]float64{{2.0 * x[0], 2.0 * x[1]}}
		},
		Ineq: func(x []float64) []float64 {
			return []float64{x[0] - 2.0*x[1] + 0.5}
		},
		JacIneq: func(_ []float64) [][]float64 {
			return [][]float64{{1.0, -2.0}}
		},
	}
	theta0 := 1.15 // Point on the curved circle (0.578, 1.292) showcasing Maratos manifold tracking to (1, 1)
	return nlp, []float64{math.Sqrt2 * math.Cos(theta0), math.Sqrt2 * math.Sin(theta0)}
}

// BuildHangingChainCatenaryNonlinearProgram builds a variational discrete catenary NLP
// of numLinks uniform rigid rods of total length totalLength suspended between (0, 0) and (spanX, spanY)
// above an optional horizontal floor y >= floorY.
func BuildHangingChainCatenaryNonlinearProgram(numLinks int, spanX, spanY, totalLength, floorY float64) (NonlinearProgram, []float64) {
	if numLinks < 2 {
		numLinks = 4
	}
	mJoints := numLinks - 1 // interior joints (x_1, y_1, ..., x_M, y_M), dimension = 2*M
	segLenSq := (totalLength / float64(numLinks)) * (totalLength / float64(numLinks))

	nlp := NonlinearProgram{
		Name: "hanging_chain_catenary",
		Objective: func(v []float64) float64 {
			// Potential energy proportional to sum_{k=1}^{numLinks} 0.5*(y_{k-1} + y_k)
			pot := 0.5 * (0.0 + v[1])
			for k := 1; k < mJoints; k++ {
				pot += 0.5 * (v[2*(k-1)+1] + v[2*k+1])
			}
			pot += 0.5 * (v[2*(mJoints-1)+1] + spanY)
			return pot
		},
		Grad: func(v []float64) []float64 {
			g := make([]float64, 2*mJoints)
			for k := 0; k < mJoints; k++ {
				g[2*k+1] = 1.0
			}
			return g
		},
		Eq: func(v []float64) []float64 {
			eq := make([]float64, numLinks)
			for k := 0; k < numLinks; k++ {
				var x0, y0, x1, y1 float64
				if k == 0 {
					x0, y0 = 0.0, 0.0
				} else {
					x0, y0 = v[2*(k-1)], v[2*(k-1)+1]
				}
				if k == numLinks-1 {
					x1, y1 = spanX, spanY
				} else {
					x1, y1 = v[2*k], v[2*k+1]
				}
				dx, dy := x1-x0, y1-y0
				eq[k] = dx*dx + dy*dy - segLenSq
			}
			return eq
		},
		JacEq: func(v []float64) [][]float64 {
			jac := make([][]float64, numLinks)
			for k := 0; k < numLinks; k++ {
				row := make([]float64, 2*mJoints)
				var x0, y0, x1, y1 float64
				if k > 0 {
					x0, y0 = v[2*(k-1)], v[2*(k-1)+1]
				}
				if k == numLinks-1 {
					x1, y1 = spanX, spanY
				} else {
					x1, y1 = v[2*k], v[2*k+1]
				}
				dx, dy := x1-x0, y1-y0
				if k > 0 {
					row[2*(k-1)] = -2.0 * dx
					row[2*(k-1)+1] = -2.0 * dy
				}
				if k < mJoints {
					row[2*k] = 2.0 * dx
					row[2*k+1] = 2.0 * dy
				}
				jac[k] = row
			}
			return jac
		},
		Ineq: func(v []float64) []float64 {
			if math.IsInf(floorY, -1) {
				return nil
			}
			out := make([]float64, mJoints)
			for k := 0; k < mJoints; k++ {
				out[k] = floorY - v[2*k+1]
			}
			return out
		},
		JacIneq: func(_ []float64) [][]float64 {
			if math.IsInf(floorY, -1) {
				return nil
			}
			jac := make([][]float64, mJoints)
			for k := 0; k < mJoints; k++ {
				row := make([]float64, 2*mJoints)
				row[2*k+1] = -1.0
				jac[k] = row
			}
			return jac
		},
	}

	// V-shaped initial guess sagged downward so links start off-length and non-degenerate.
	initV := make([]float64, 2*mJoints)
	for k := 0; k < mJoints; k++ {
		t := float64(k+1) / float64(numLinks)
		initV[2*k] = t * spanX
		initV[2*k+1] = t*spanY - 0.5*totalLength*t*(1.0-t)
	}
	return nlp, initV
}
