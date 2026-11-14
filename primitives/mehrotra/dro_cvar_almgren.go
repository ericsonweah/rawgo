package mehrotra

import (
	"fmt"
	"math"
)

// MarkowitzQPRequest specifies a correlated Markowitz portfolio optimization problem
// over the long-only simplex (with optional per-asset upper bounds and minimum return):
//
//	minimize   0.5 * RiskAversion * w^T Covariance w - ExpectedReturns^T w
//	subject to sum_j w_j = 1, w_j >= 0, w_j <= MaxWeight[j], ExpectedReturns^T w >= MinExpectedReturn
type MarkowitzQPRequest struct {
	ExpectedReturns   []float64
	Covariance        [][]float64
	RiskAversion      float64
	MaxWeights        []float64
	HasMinReturn      bool
	MinExpectedReturn float64
	Tolerance         float64
}

// MarkowitzQPResult reports the optimal correlated Markowitz portfolio and KKT certificate.
type MarkowitzQPResult struct {
	Weights            []float64
	ExpectedReturn     float64
	PortfolioVariance  float64
	PortfolioVol       float64
	UtilityObjective   float64
	SolverCertificate  SolveResult
}

// SolveCorrelatedMarkowitzQP solves a correlated convex Markowitz portfolio QP using
// Mehrotra's dense-Hessian predictor-corrector interior-point solver.
func SolveCorrelatedMarkowitzQP(req MarkowitzQPRequest) (MarkowitzQPResult, error) {
	d := len(req.ExpectedReturns)
	if d == 0 || len(req.Covariance) != d || req.RiskAversion <= 0 || math.IsNaN(req.RiskAversion) {
		return MarkowitzQPResult{}, ErrInvalidProgram
	}
	qDense := make([][]float64, d)
	c := make([]float64, d)
	ones := make([]float64, d)
	for i := 0; i < d; i++ {
		if len(req.Covariance[i]) != d {
			return MarkowitzQPResult{}, ErrInvalidProgram
		}
		qDense[i] = make([]float64, d)
		for j := 0; j < d; j++ {
			qDense[i][j] = req.RiskAversion * req.Covariance[i][j]
		}
		c[i] = -req.ExpectedReturns[i]
		ones[i] = 1.0
	}

	var aIneq [][]float64
	var bIneq []float64
	if len(req.MaxWeights) > 0 {
		if len(req.MaxWeights) != d {
			return MarkowitzQPResult{}, ErrInvalidProgram
		}
		for j := 0; j < d; j++ {
			if req.MaxWeights[j] <= 0 || math.IsNaN(req.MaxWeights[j]) {
				return MarkowitzQPResult{}, ErrInvalidProgram
			}
			row := make([]float64, d)
			row[j] = 1.0
			aIneq = append(aIneq, row)
			bIneq = append(bIneq, req.MaxWeights[j])
		}
	}
	if req.HasMinReturn {
		negMu := make([]float64, d)
		for j := 0; j < d; j++ {
			negMu[j] = -req.ExpectedReturns[j]
		}
		aIneq = append(aIneq, negMu)
		bIneq = append(bIneq, -req.MinExpectedReturn)
	}

	sol, err := Solve(SolveRequest{
		C:         c,
		QDense:    qDense,
		AEq:       [][]float64{ones},
		BEq:       []float64{1.0},
		AIneq:     aIneq,
		BIneq:     bIneq,
		Tolerance: req.Tolerance,
	})
	if err != nil {
		return MarkowitzQPResult{}, err
	}

	var expRet, variance float64
	for i := 0; i < d; i++ {
		expRet += req.ExpectedReturns[i] * sol.PrimalX[i]
		for j := 0; j < d; j++ {
			variance += sol.PrimalX[i] * req.Covariance[i][j] * sol.PrimalX[j]
		}
	}
	if variance < 0 && variance > -1e-15 {
		variance = 0
	}

	return MarkowitzQPResult{
		Weights:           sol.PrimalX,
		ExpectedReturn:    expRet,
		PortfolioVariance: variance,
		PortfolioVol:      math.Sqrt(math.Max(variance, 0)),
		UtilityObjective:  sol.PrimalObjective,
		SolverCertificate: sol,
	}, nil
}

// BuildCorrelatedMarkowitzBenchmark constructs a 3-asset correlated Markowitz QP
// where Assets 1 and 2 are strongly positively correlated while Asset 3 is a negatively
// correlated hedge asset.
func BuildCorrelatedMarkowitzBenchmark() MarkowitzQPRequest {
	return MarkowitzQPRequest{
		ExpectedReturns: []float64{0.12, 0.11, 0.06},
		Covariance: [][]float64{
			{0.0400, 0.0280, -0.0080},
			{0.0280, 0.0324, -0.0060},
			{-0.0080, -0.0060, 0.0144},
		},
		RiskAversion: 3.0,
		MaxWeights:   []float64{0.70, 0.70, 0.70},
		Tolerance:    1e-11,
	}
}

// WassersteinDROCVaRRequest specifies a Rockafellar-Uryasev (2000) + Esfahani-Kuhn (2018)
// Distributionally Robust CVaR_alpha portfolio optimization problem over a Type-1 Wasserstein
// ambiguity ball of radius Epsilon around N empirical asset-return scenarios.
//
// GroundNorm selects the scenario-space transport norm:
//   - "l1" (default): scenario norm ||xi - xi_hat||_1, inducing dual norm ||w||_inf on portfolio weights
//     (actively penalizes concentration and converges to 1/d equal-weighting as Epsilon -> inf).
//   - "linf": scenario norm ||xi - xi_hat||_inf, inducing dual norm ||w||_1 on portfolio weights.
type WassersteinDROCVaRRequest struct {
	ScenarioReturns  [][]float64 // S x d matrix of empirical asset returns
	Alpha            float64     // Tail confidence level in (0, 1), e.g. 0.95
	WassersteinEps   float64     // Type-1 Wasserstein radius >= 0
	ReturnTradeoff   float64     // Weight >= 0 on empirical mean return (-ReturnTradeoff * mu_hat^T w)
	GroundNorm       string      // "l1" (default, dual l_inf) or "linf" (dual l_1)
	MaxWeight        float64     // Optional per-asset upper weight bound in (0, 1]
	Tolerance        float64
}

// WassersteinDROCVaRResult reports the worst-case Wasserstein DRO-CVaR portfolio,
// empirical VaR/CVaR decomposition, ambiguity penalty, and KKT certificate.
type WassersteinDROCVaRResult struct {
	Weights                []float64
	VaRThreshold           float64
	EmpiricalCVaR          float64
	WassersteinPenalty     float64
	WorstCaseDROCVaR       float64
	ExpectedEmpiricalRet   float64
	DualNormValue          float64
	MaxWeightConcentration float64
	SolverCertificate      SolveResult
}

// OptimizeWassersteinDROCVaR solves the exact tractable LP reformulation of
// distributionally robust Conditional Value-at-Risk:
//
//	minimize   -ReturnTradeoff * mu_hat^T w + tau + (Eps / (1 - Alpha)) * t + (1 / ((1 - Alpha) * S)) * sum_s z_s
//	subject to sum_j w_j = 1, w >= 0
//	           z_s >= -xi_s^T w - tau, z_s >= 0        for s = 1..S
//	           t >= ||w||_*                            (dual norm induced by GroundNorm)
func OptimizeWassersteinDROCVaR(req WassersteinDROCVaRRequest) (WassersteinDROCVaRResult, error) {
	numScenarios := len(req.ScenarioReturns)
	if numScenarios == 0 {
		return WassersteinDROCVaRResult{}, ErrInvalidProgram
	}
	d := len(req.ScenarioReturns[0])
	if d == 0 {
		return WassersteinDROCVaRResult{}, ErrInvalidProgram
	}
	if req.Alpha <= 0 || req.Alpha >= 1 || math.IsNaN(req.Alpha) {
		return WassersteinDROCVaRResult{}, fmt.Errorf("%w: Alpha must lie in (0, 1)", ErrInvalidProgram)
	}
	if req.WassersteinEps < 0 || math.IsNaN(req.WassersteinEps) || math.IsInf(req.WassersteinEps, 0) {
		return WassersteinDROCVaRResult{}, fmt.Errorf("%w: WassersteinEps must be >= 0", ErrInvalidProgram)
	}
	if req.ReturnTradeoff < 0 || math.IsNaN(req.ReturnTradeoff) {
		return WassersteinDROCVaRResult{}, ErrInvalidProgram
	}
	normType := req.GroundNorm
	if normType == "" {
		normType = "l1"
	}
	if normType != "l1" && normType != "linf" {
		return WassersteinDROCVaRResult{}, fmt.Errorf("%w: GroundNorm must be 'l1' or 'linf'", ErrInvalidProgram)
	}
	if req.MaxWeight > 0 && req.MaxWeight*float64(d) < 1.0-1e-12 {
		return WassersteinDROCVaRResult{}, fmt.Errorf("%w: MaxWeight * d < 1 makes simplex infeasible", ErrInvalidProgram)
	}

	empMean := make([]float64, d)
	maxReturn := math.Inf(-1)
	for s := 0; s < numScenarios; s++ {
		if len(req.ScenarioReturns[s]) != d {
			return WassersteinDROCVaRResult{}, ErrInvalidProgram
		}
		for j := 0; j < d; j++ {
			v := req.ScenarioReturns[s][j]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return WassersteinDROCVaRResult{}, ErrInvalidProgram
			}
			if v > maxReturn {
				maxReturn = v
			}
			empMean[j] += v / float64(numScenarios)
		}
	}

	// Minimum possible portfolio loss on the simplex is L_min = -max_{s,j} xi_{s,j}.
	// For any alpha in (0, 1), optimal VaR threshold tau* >= L_min, so shifting
	// tau = tauShift + tauTilde with tauShift = L_min - 1.0 guarantees tauTilde* >= 1.0 > 0
	// without introducing collinear free-variable split columns!
	tauShift := -maxReturn - 1.0

	// Decision vector x >= 0 of length nVars = d + 2 + S:
	//   x[0 : d]         = w_j >= 0 (portfolio weights)
	//   x[d]             = tauTilde >= 0 (where VaR threshold tau = tauShift + tauTilde)
	//   x[d+1]           = t >= 0        (dual norm epigraph bound ||w||_*)
	//   x[d+2 : d+2+S]   = z_s >= 0      (tail loss exceedances max(-w^T xi_s - tau, 0))
	idxTauTilde := d
	idxDualNorm := d + 1
	idxZStart := d + 2
	nVars := d + 2 + numScenarios

	tailDenom := 1.0 - req.Alpha
	c := make([]float64, nVars)
	for j := 0; j < d; j++ {
		c[j] = -req.ReturnTradeoff * empMean[j]
	}
	c[idxTauTilde] = 1.0
	c[idxDualNorm] = req.WassersteinEps / tailDenom
	invTailS := 1.0 / (tailDenom * float64(numScenarios))
	for s := 0; s < numScenarios; s++ {
		c[idxZStart+s] = invTailS
	}

	// Equality: sum_{j=0}^{d-1} w_j = 1
	eqSimplex := make([]float64, nVars)
	for j := 0; j < d; j++ {
		eqSimplex[j] = 1.0
	}

	var aIneq [][]float64
	var bIneq []float64

	// Scenario epigraph constraints: -w^T xi_s - (tauShift + tauTilde) - z_s <= 0
	// <=> -w^T xi_s - tauTilde - z_s <= tauShift
	for s := 0; s < numScenarios; s++ {
		row := make([]float64, nVars)
		for j := 0; j < d; j++ {
			row[j] = -req.ScenarioReturns[s][j]
		}
		row[idxTauTilde] = -1.0
		row[idxZStart+s] = -1.0
		aIneq = append(aIneq, row)
		bIneq = append(bIneq, tauShift)
	}

	// Dual norm epigraph constraints:
	if normType == "l1" {
		// Dual of l1 is l_inf: w_j - t <= 0 for all j
		for j := 0; j < d; j++ {
			row := make([]float64, nVars)
			row[j] = 1.0
			row[idxDualNorm] = -1.0
			aIneq = append(aIneq, row)
			bIneq = append(bIneq, 0.0)
		}
	} else {
		// Dual of l_inf is l1: sum_j w_j - t <= 0
		row := make([]float64, nVars)
		for j := 0; j < d; j++ {
			row[j] = 1.0
		}
		row[idxDualNorm] = -1.0
		aIneq = append(aIneq, row)
		bIneq = append(bIneq, 0.0)
	}

	if req.MaxWeight > 0 && req.MaxWeight < 1.0 {
		for j := 0; j < d; j++ {
			row := make([]float64, nVars)
			row[j] = 1.0
			aIneq = append(aIneq, row)
			bIneq = append(bIneq, req.MaxWeight)
		}
	}

	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}

	sol, err := Solve(SolveRequest{
		C:             c,
		AEq:           [][]float64{eqSimplex},
		BEq:           []float64{1.0},
		AIneq:         aIneq,
		BIneq:         bIneq,
		MaxIterations: 100,
		Tolerance:     tol,
	})
	if err != nil {
		return WassersteinDROCVaRResult{}, err
	}

	weights := make([]float64, d)
	copy(weights, sol.PrimalX[:d])
	tau := tauShift + sol.PrimalX[idxTauTilde]

	var maxW, l1W, expRet float64
	for j := 0; j < d; j++ {
		if weights[j] > maxW {
			maxW = weights[j]
		}
		l1W += math.Abs(weights[j])
		expRet += empMean[j] * weights[j]
	}

	var dualNorm float64
	if normType == "l1" {
		dualNorm = maxW
	} else {
		dualNorm = l1W
	}

	var zSum float64
	for s := 0; s < numScenarios; s++ {
		var portRet float64
		for j := 0; j < d; j++ {
			portRet += weights[j] * req.ScenarioReturns[s][j]
		}
		loss := -portRet
		if loss-tau > 0 {
			zSum += loss - tau
		}
	}
	empCVaR := tau + zSum/(tailDenom*float64(numScenarios))
	wassPenalty := (req.WassersteinEps / tailDenom) * dualNorm
	worstCVaR := empCVaR + wassPenalty

	return WassersteinDROCVaRResult{
		Weights:                weights,
		VaRThreshold:           tau,
		EmpiricalCVaR:          empCVaR,
		WassersteinPenalty:     wassPenalty,
		WorstCaseDROCVaR:       worstCVaR,
		ExpectedEmpiricalRet:   expRet,
		DualNormValue:          dualNorm,
		MaxWeightConcentration: maxW,
		SolverCertificate:      sol,
	}, nil
}

// AlmgrenChrissRequest specifies an Almgren-Chriss (2000) optimal market-impact liquidation
// problem over N discrete intervals of length Horizon / NumIntervals.
type AlmgrenChrissRequest struct {
	ParentShares      float64   // Total shares/units X_0 > 0 to liquidate
	Horizon           float64   // Total execution horizon T > 0 (e.g., in days or hours)
	NumIntervals      int       // Number of discrete execution slices N >= 2
	Volatility        float64   // Arithmetic price volatility sigma > 0 per sqrt(time)
	TemporaryImpact   float64   // Linear temporary impact coefficient eta > 0
	PermanentImpact   float64   // Linear permanent impact coefficient gamma >= 0
	FixedSpreadCost   float64   // Half-spread cost epsilon >= 0 per share
	RiskAversion      float64   // Mean-variance risk aversion lambda >= 0
	MaxSliceShares    []float64 // Optional per-interval participation cap n_k <= MaxSliceShares[k]
	Tolerance         float64
}

// AlmgrenChrissResult reports the optimal trade schedule, remaining inventory trajectory,
// closed-form hyperbolic reference (when unconstrained), implementation shortfall moments,
// and TWAP comparison.
type AlmgrenChrissResult struct {
	TradeSchedule            []float64 // Optimal shares traded n_k in interval k = 1..N
	InventoryTrajectory      []float64 // Remaining shares x_0, x_1, ..., x_N (x_0 = X_0, x_N = 0)
	ClosedFormInventory      []float64 // Exact Almgren-Chriss hyperbolic x_k reference (unconstrained)
	MaxClosedFormDeviation   float64   // max_k |x_k - x_k^{closed}|
	ExpectedShortfall        float64   // E[IS] = 0.5*gamma*X_0^2 + eps*X_0 + sum_k (eta_tilde/dt) n_k^2
	ShortfallVariance        float64   // Var[IS] = sigma^2 * dt * sum_{k=1}^{N-1} x_k^2
	ShortfallStdDev          float64   // sqrt(Var[IS])
	MeanVarianceUtilityCost  float64   // E[IS] + lambda * Var[IS]
	TWAPExpectedShortfall    float64   // E[IS] under uniform TWAP n_k = X_0 / N
	TWAPShortfallVariance    float64   // Var[IS] under uniform TWAP
	TWAPUtilityCost          float64   // E[IS]_TWAP + lambda * Var[IS]_TWAP
	SolverCertificate        SolveResult
}

// SolveAlmgrenChrissExecution computes the KKT-certified Almgren-Chriss optimal execution
// schedule via dense convex Quadratic Programming and compares it against both the closed-form
// hyperbolic solution and uniform TWAP.
func SolveAlmgrenChrissExecution(req AlmgrenChrissRequest) (AlmgrenChrissResult, error) {
	nSlices := req.NumIntervals
	if req.ParentShares <= 0 || math.IsNaN(req.ParentShares) ||
		req.Horizon <= 0 || math.IsNaN(req.Horizon) ||
		nSlices < 2 ||
		req.Volatility <= 0 || math.IsNaN(req.Volatility) ||
		req.TemporaryImpact <= 0 || math.IsNaN(req.TemporaryImpact) ||
		req.PermanentImpact < 0 || math.IsNaN(req.PermanentImpact) ||
		req.FixedSpreadCost < 0 || math.IsNaN(req.FixedSpreadCost) ||
		req.RiskAversion < 0 || math.IsNaN(req.RiskAversion) {
		return AlmgrenChrissResult{}, ErrInvalidProgram
	}

	dt := req.Horizon / float64(nSlices)
	etaTilde := req.TemporaryImpact - 0.5*req.PermanentImpact*dt
	if etaTilde <= 1e-14 {
		return AlmgrenChrissResult{}, fmt.Errorf("%w: effective temporary impact eta - 0.5*gamma*dt must be > 0", ErrInvalidProgram)
	}

	// Express Var[IS] = sigma^2 * dt * sum_{k=1}^{N-1} x_k^2 in trade-slice coordinates n_1..n_N:
	// Since x_k = sum_{j=k+1}^N n_j, sum_{k=1}^{N-1} x_k^2 = sum_{i,j=1}^N min(i-1, j-1) n_i n_j.
	// Minimizing E[IS] + lambda * Var[IS] omits the constant 0.5*gamma*X_0^2 + eps*X_0 in the QP
	// and minimizes 0.5 * n^T Q_AC n with:
	//   (Q_AC)_{i,j} = 2*(eta_tilde/dt)*delta_{i,j} + 2*lambda*sigma^2*dt*min(i-1, j-1).
	qDense := make([][]float64, nSlices)
	c := make([]float64, nSlices)
	ones := make([]float64, nSlices)
	varCoeff := 2.0 * req.RiskAversion * req.Volatility * req.Volatility * dt
	tempCoeff := 2.0 * etaTilde / dt

	var maxDiag float64
	for i := 0; i < nSlices; i++ {
		qDense[i] = make([]float64, nSlices)
		for j := 0; j < nSlices; j++ {
			minIdx := i
			if j < minIdx {
				minIdx = j
			}
			qDense[i][j] = varCoeff * float64(minIdx)
			if i == j {
				qDense[i][j] += tempCoeff
				if qDense[i][j] > maxDiag {
					maxDiag = qDense[i][j]
				}
			}
		}
		ones[i] = 1.0
	}
	if maxDiag > 0 {
		for i := 0; i < nSlices; i++ {
			for j := 0; j < nSlices; j++ {
				qDense[i][j] /= maxDiag
			}
		}
	}

	var aIneq [][]float64
	var bIneq []float64
	if len(req.MaxSliceShares) > 0 {
		if len(req.MaxSliceShares) != nSlices {
			return AlmgrenChrissResult{}, ErrInvalidProgram
		}
		var capSum float64
		for k := 0; k < nSlices; k++ {
			if req.MaxSliceShares[k] <= 0 || math.IsNaN(req.MaxSliceShares[k]) {
				return AlmgrenChrissResult{}, ErrInvalidProgram
			}
			capSum += req.MaxSliceShares[k]
			row := make([]float64, nSlices)
			row[k] = 1.0
			aIneq = append(aIneq, row)
			bIneq = append(bIneq, req.MaxSliceShares[k])
		}
		if capSum < req.ParentShares*(1.0-1e-12) {
			return AlmgrenChrissResult{}, fmt.Errorf("%w: sum of MaxSliceShares < ParentShares", ErrInvalidProgram)
		}
	}

	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-11
	}
	// Scale parent shares to unit simplex [0, 1] internally for optimal numerical conditioning
	// when ParentShares is large (e.g. 1_000_000 shares), then rescale back exactly.
	scale := req.ParentShares
	var bIneqScaled []float64
	if len(bIneq) > 0 {
		bIneqScaled = make([]float64, len(bIneq))
		for i := range bIneq {
			bIneqScaled[i] = bIneq[i] / scale
		}
	}

	sol, err := Solve(SolveRequest{
		C:             c,
		QDense:        qDense,
		AEq:           [][]float64{ones},
		BEq:           []float64{1.0},
		AIneq:         aIneq,
		BIneq:         bIneqScaled,
		MaxIterations: 80,
		Tolerance:     tol,
	})
	if err != nil {
		return AlmgrenChrissResult{}, err
	}

	trades := make([]float64, nSlices)
	inv := make([]float64, nSlices+1)
	inv[0] = req.ParentShares
	var accum float64
	for k := 0; k < nSlices; k++ {
		trades[k] = sol.PrimalX[k] * scale
		accum += trades[k]
		rem := req.ParentShares - accum
		if math.Abs(rem) < 1e-12*scale {
			rem = 0
		}
		inv[k+1] = rem
	}
	inv[nSlices] = 0

	permAndSpread := 0.5*req.PermanentImpact*req.ParentShares*req.ParentShares + req.FixedSpreadCost*req.ParentShares
	expIS := permAndSpread
	for k := 0; k < nSlices; k++ {
		expIS += (etaTilde / dt) * trades[k] * trades[k]
	}
	var varIS float64
	for k := 1; k < nSlices; k++ {
		varIS += req.Volatility * req.Volatility * dt * inv[k] * inv[k]
	}

	// Closed-form Almgren-Chriss hyperbolic inventory reference:
	//   cosh(kappa * dt) = 1 + (lambda * sigma^2 * dt^2) / (2 * eta_tilde)
	//   x_k = X_0 * sinh(kappa * (T - k*dt)) / sinh(kappa * T)
	closedInv := make([]float64, nSlices+1)
	closedInv[0] = req.ParentShares
	closedInv[nSlices] = 0
	kappaArg := 1.0 + (req.RiskAversion*req.Volatility*req.Volatility*dt*dt)/(2.0*etaTilde)
	var kappa float64
	if kappaArg > 1.0+1e-15 {
		kappa = math.Acosh(kappaArg) / dt
	}
	var maxDev float64
	for k := 1; k < nSlices; k++ {
		if kappa > 1e-12 {
			closedInv[k] = req.ParentShares * math.Sinh(kappa*(req.Horizon-float64(k)*dt)) / math.Sinh(kappa*req.Horizon)
		} else {
			closedInv[k] = req.ParentShares * float64(nSlices-k) / float64(nSlices)
		}
		dev := math.Abs(inv[k] - closedInv[k])
		if dev > maxDev {
			maxDev = dev
		}
	}

	// Uniform TWAP baseline: n_k = X_0 / N
	twapSlice := req.ParentShares / float64(nSlices)
	twapExpIS := permAndSpread + float64(nSlices)*(etaTilde/dt)*twapSlice*twapSlice
	var twapVarIS float64
	for k := 1; k < nSlices; k++ {
		xTWAP := req.ParentShares * float64(nSlices-k) / float64(nSlices)
		twapVarIS += req.Volatility * req.Volatility * dt * xTWAP * xTWAP
	}

	return AlmgrenChrissResult{
		TradeSchedule:           trades,
		InventoryTrajectory:     inv,
		ClosedFormInventory:     closedInv,
		MaxClosedFormDeviation:  maxDev,
		ExpectedShortfall:       expIS,
		ShortfallVariance:       varIS,
		ShortfallStdDev:         math.Sqrt(math.Max(varIS, 0)),
		MeanVarianceUtilityCost: expIS + req.RiskAversion*varIS,
		TWAPExpectedShortfall:   twapExpIS,
		TWAPShortfallVariance:   twapVarIS,
		TWAPUtilityCost:         twapExpIS + req.RiskAversion*twapVarIS,
		SolverCertificate:       sol,
	}, nil
}
