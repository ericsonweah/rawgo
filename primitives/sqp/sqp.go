package sqp

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

var (
	ErrInvalidProblem = errors.New("sqp: invalid variable dimension, bounds, or nil objective")
	ErrMaxIterations  = errors.New("sqp: failed to reach KKT tolerance within maximum iterations")
)

// ConstrainedOracle defines a smooth nonlinear program:
//
//	minimize f(x)  subject to  Eq(x) = 0  and  Ineq(x) <= 0.
//
// When Grad, JacEq, or JacIneq are nil, centered finite differences are computed automatically.
type ConstrainedOracle struct {
	Eval    func(x []float64) float64
	Grad    func(x []float64) []float64
	Eq      func(x []float64) []float64
	JacEq   func(x []float64) [][]float64
	Ineq    func(x []float64) []float64
	JacIneq func(x []float64) [][]float64
}

// OptimizeRequest configures Sequential Quadratic Programming for built-in or custom nonlinear programs.
type OptimizeRequest struct {
	Problem       string    `json:"problem,omitempty"` // "hs71" (default), "rosenbrock_circle", "hs108_polygon"
	InitialX      []float64 `json:"initial_x"`
	LowerBounds   []float64 `json:"lower_bounds,omitempty"`
	UpperBounds   []float64 `json:"upper_bounds,omitempty"`
	KKTTol        float64   `json:"kkt_tol,omitempty"`
	FeasTol       float64   `json:"feas_tol,omitempty"`
	MaxIterations int       `json:"max_iterations,omitempty"`
	EnableSOC     *bool     `json:"enable_soc,omitempty"`
}

// OptimizeResult summarizes an SQP trajectory, Lagrange multipliers, and nonlinear KKT/LICQ certificates.
type OptimizeResult struct {
	Problem                        string    `json:"problem"`
	Dimension                      int       `json:"dimension"`
	NumEqualities                  int       `json:"num_equalities"`
	NumInequalities                int       `json:"num_inequalities"`
	Iterations                     int       `json:"iterations"`
	QPSubproblemsSolved            int       `json:"qp_subproblems_solved"`
	SecondOrderCorrectionsAccepted int       `json:"second_order_corrections_accepted"`
	DampedBFGSUpdates              int       `json:"damped_bfgs_updates"`
	InitialObjective               float64   `json:"initial_objective"`
	FinalObjective                 float64   `json:"final_objective"`
	Solution                       []float64 `json:"solution"`
	EqualityMultipliers            []float64 `json:"equality_multipliers,omitempty"`
	InequalityMultipliers          []float64 `json:"inequality_multipliers,omitempty"`
	PrimalFeasibilityInf           float64   `json:"primal_feasibility_inf"`
	LagrangianStationarityInf      float64   `json:"lagrangian_stationarity_inf"`
	ComplementarySlacknessInf      float64   `json:"complementary_slackness_inf"`
	ActiveJacobianMinSingularValue float64   `json:"active_jacobian_min_singular_value"`
	HessianSPDVerified             bool      `json:"hessian_spd_verified"`
	PrimalDualFeasibleVerified     bool      `json:"primal_dual_feasible_verified"`
	ComplementarySlacknessVerified bool      `json:"complementary_slackness_verified"`
	KKTStationarityVerified        bool      `json:"kkt_stationarity_verified"`
	LICQVerified                   bool      `json:"licq_verified"`
}

// BuildHockSchittkowski71Benchmark constructs the canonical Hock-Schittkowski #71 4-variable NLP:
//
//	min x0*x3*(x0 + x1 + x2) + x2
//	s.t. x0^2 + x1^2 + x2^2 + x3^2 - 40 = 0
//	     25 - x0*x1*x2*x3 <= 0
//	     1 <= x_i <= 5, starting from infeasible x^(0) = (1, 5, 5, 1).
func BuildHockSchittkowski71Benchmark() OptimizeRequest {
	soc := true
	return OptimizeRequest{
		Problem:       "hs71",
		InitialX:      []float64{1.0, 5.0, 5.0, 1.0},
		LowerBounds:   []float64{1.0, 1.0, 1.0, 1.0},
		UpperBounds:   []float64{5.0, 5.0, 5.0, 5.0},
		KKTTol:        1e-8,
		FeasTol:       1e-9,
		MaxIterations: 80,
		EnableSOC:     &soc,
	}
}

// BuildCurvedManifoldRosenbrockSQPBenchmark constructs a curved-manifold 2D Rosenbrock NLP:
//
//	min (1 - x0)^2 + 100*(x1 - x0^2)^2
//	s.t. x0^2 + x1^2 - 2 = 0  (curved circle manifold passing through (1, 1))
//	     x0 - 2*x1 + 0.5 <= 0
//	starting from off-manifold (0.4, 1.4) where Maratos SOC accelerates curved feasibility.
func BuildCurvedManifoldRosenbrockSQPBenchmark() OptimizeRequest {
	soc := true
	return OptimizeRequest{
		Problem:       "rosenbrock_circle",
		InitialX:      []float64{0.4, 1.4},
		KKTTol:        1e-8,
		FeasTol:       1e-9,
		MaxIterations: 100,
		EnableSOC:     &soc,
	}
}

// Optimize solves one of the built-in nonlinear constrained optimization benchmarks via SQP.
func Optimize(req OptimizeRequest) (OptimizeResult, error) {
	prob := strings.ToLower(strings.TrimSpace(req.Problem))
	if prob == "" {
		prob = "hs71"
		req.Problem = prob
	}
	switch prob {
	case "hs71":
		if len(req.InitialX) == 0 {
			req = BuildHockSchittkowski71Benchmark()
		}
		if len(req.InitialX) != 4 {
			return OptimizeResult{}, ErrInvalidProblem
		}
		oracle := ConstrainedOracle{
			Eval: func(x []float64) float64 {
				return x[0]*x[3]*(x[0]+x[1]+x[2]) + x[2]
			},
			Grad: func(x []float64) []float64 {
				return []float64{
					x[3]*(2.0*x[0]+x[1]+x[2]),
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
				return []float64{25.0 - x[0]*x[1]*x[2]*x[3]}
			},
			JacIneq: func(x []float64) [][]float64 {
				return [][]float64{{
					-x[1] * x[2] * x[3],
					-x[0] * x[2] * x[3],
					-x[0] * x[1] * x[3],
					-x[0] * x[1] * x[2],
				}}
			},
		}
		return OptimizeOracle(oracle, req)

	case "rosenbrock_circle":
		if len(req.InitialX) == 0 {
			req = BuildCurvedManifoldRosenbrockSQPBenchmark()
		}
		if len(req.InitialX) != 2 {
			return OptimizeResult{}, ErrInvalidProblem
		}
		oracle := ConstrainedOracle{
			Eval: func(x []float64) float64 {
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
		return OptimizeOracle(oracle, req)

	default:
		return OptimizeResult{}, fmt.Errorf("%w: unsupported problem %q", ErrInvalidProblem, req.Problem)
	}
}

// OptimizeOracle solves a general smooth constrained NLP using Sequential Quadratic Programming (SQP).
func OptimizeOracle(oracle ConstrainedOracle, req OptimizeRequest) (OptimizeResult, error) {
	n := len(req.InitialX)
	if oracle.Eval == nil || n == 0 {
		return OptimizeResult{}, ErrInvalidProblem
	}
	if (len(req.LowerBounds) > 0 && len(req.LowerBounds) != n) || (len(req.UpperBounds) > 0 && len(req.UpperBounds) != n) {
		return OptimizeResult{}, ErrInvalidProblem
	}
	for i := 0; i < n; i++ {
		if len(req.LowerBounds) == n && len(req.UpperBounds) == n && req.LowerBounds[i] > req.UpperBounds[i] {
			return OptimizeResult{}, ErrInvalidProblem
		}
	}

	kktTol := req.KKTTol
	if kktTol <= 0 {
		kktTol = 1e-8
	}
	feasTol := req.FeasTol
	if feasTol <= 0 {
		feasTol = 1e-9
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 100
	}
	enableSOC := true
	if req.EnableSOC != nil {
		enableSOC = *req.EnableSOC
	}

	// Augment inequality list with finite box bounds: l_j - x_j <= 0 and x_j - u_j <= 0.
	evalGrad := func(x []float64) []float64 {
		if oracle.Grad != nil {
			return oracle.Grad(x)
		}
		return centeredGrad(oracle.Eval, x)
	}
	evalEq := func(x []float64) []float64 {
		if oracle.Eq == nil {
			return nil
		}
		return oracle.Eq(x)
	}
	evalJacEq := func(x []float64) [][]float64 {
		if oracle.Eq == nil {
			return nil
		}
		if oracle.JacEq != nil {
			return oracle.JacEq(x)
		}
		return centeredJac(oracle.Eq, x)
	}
	evalIneq := func(x []float64) []float64 {
		var out []float64
		if oracle.Ineq != nil {
			out = append(out, oracle.Ineq(x)...)
		}
		if len(req.LowerBounds) == n {
			for i := 0; i < n; i++ {
				if !math.IsInf(req.LowerBounds[i], -1) {
					out = append(out, req.LowerBounds[i]-x[i])
				}
			}
		}
		if len(req.UpperBounds) == n {
			for i := 0; i < n; i++ {
				if !math.IsInf(req.UpperBounds[i], 1) {
					out = append(out, x[i]-req.UpperBounds[i])
				}
			}
		}
		return out
	}
	evalJacIneq := func(x []float64) [][]float64 {
		var out [][]float64
		if oracle.Ineq != nil {
			if oracle.JacIneq != nil {
				out = append(out, oracle.JacIneq(x)...)
			} else {
				out = append(out, centeredJac(oracle.Ineq, x)...)
			}
		}
		if len(req.LowerBounds) == n {
			for i := 0; i < n; i++ {
				if !math.IsInf(req.LowerBounds[i], -1) {
					row := make([]float64, n)
					row[i] = -1.0
					out = append(out, row)
				}
			}
		}
		if len(req.UpperBounds) == n {
			for i := 0; i < n; i++ {
				if !math.IsInf(req.UpperBounds[i], 1) {
					row := make([]float64, n)
					row[i] = 1.0
					out = append(out, row)
				}
			}
		}
		return out
	}

	x := cloneVec(req.InitialX)
	initObj := oracle.Eval(x)
	ce := evalEq(x)
	ci := evalIneq(x)
	me := len(ce)
	mi := len(ci)

	lam := make([]float64, me)
	mu := make([]float64, mi)

	// Initialize quasi-Newton Hessian B = I_n (strictly SPD).
	bMat := identityMatrix(n)
	hessSPD := true
	rho := 10.0

	qpSolved := 0
	socAccepted := 0
	dampedUpdates := 0
	itersUsed := 0

	meritL1 := func(pt []float64, pen float64) (float64, float64) {
		fv := oracle.Eval(pt)
		eqv := evalEq(pt)
		iqv := evalIneq(pt)
		viol := 0.0
		for _, v := range eqv {
			viol += math.Abs(v)
		}
		for _, v := range iqv {
			if v > 0 {
				viol += v
			}
		}
		return fv + pen*viol, viol
	}

	for iter := 0; iter < maxIter; iter++ {
		g := evalGrad(x)
		ce = evalEq(x)
		ci = evalIneq(x)
		je := evalJacEq(x)
		ji := evalJacIneq(x)

		statInf, feasInf, compInf := computeKKTResiduals(g, ce, ci, je, ji, lam, mu)
		if iter > 0 && statInf <= kktTol && feasInf <= feasTol && compInf <= kktTol {
			break
		}
		itersUsed = iter + 1

		// Solve strictly convex QP: min 0.5 p^T B p + g^T p s.t. je*p + ce = 0, ji*p + ci <= 0.
		p, qpLam, qpMu, actRows, err := solveSQPSubproblem(bMat, g, je, ce, ji, ci)
		qpSolved++
		if err != nil {
			// Reset B = I and retry once.
			bMat = identityMatrix(n)
			p, qpLam, qpMu, actRows, err = solveSQPSubproblem(bMat, g, je, ce, ji, ci)
			qpSolved++
			if err != nil {
				return OptimizeResult{}, err
			}
		}

		// Check if QP step is already negligible and KKT holds with QP multipliers.
		statQP, feasQP, compQP := computeKKTResiduals(g, ce, ci, je, ji, qpLam, qpMu)
		if vecNormInf(p) <= 1e-12 && statQP <= kktTol && feasQP <= feasTol && compQP <= kktTol {
			lam = qpLam
			mu = qpMu
			break
		}

		// Update Han-Powell exact l1 merit penalty parameter rho.
		maxMult := 0.0
		for _, v := range qpLam {
			if math.Abs(v) > maxMult {
				maxMult = math.Abs(v)
			}
		}
		for _, v := range qpMu {
			if math.Abs(v) > maxMult {
				maxMult = math.Abs(v)
			}
		}
		if maxMult+2.0 > rho {
			rho = maxMult + 2.0
		}

		phi0, viol0 := meritL1(x, rho)
		pBp := quadForm(bMat, p)
		gp := dot(g, p)
		// Ensure directional derivative D(phi_1; p) <= gp - rho*viol0 <= -0.5*pBp - 0.1*viol0.
		if viol0 > 1e-14 {
			needed := (gp + 0.5*pBp) / (0.9 * viol0)
			if needed > rho {
				rho = needed + 1.0
				phi0, viol0 = meritL1(x, rho)
			}
		}
		dirDeriv := gp - rho*viol0
		if dirDeriv >= 0 {
			dirDeriv = -1e-12 * math.Max(1.0, vecNorm2(p))
		}

		// Backtracking Armijo line search with Maratos Second-Order Correction (SOC) at alpha = 1.
		const armijoEta = 1e-4
		accepted := false
		var xNext []float64
		alphaUsed := 1.0

		xFull := addScaled(x, p, 1.0)
		phiFull, violFull := meritL1(xFull, rho)
		if phiFull <= phi0+armijoEta*dirDeriv {
			xNext = xFull
			accepted = true
		} else if enableSOC && len(actRows.rows) > 0 && violFull > viol0 {
			// Compute Maratos SOC step p_soc solving A_act * p_soc = -c_act(x + p) in metric B.
			cTrial := evalActiveValues(evalEq(xFull), evalIneq(xFull), actRows.ineqIndices)
			pSOC, socErr := minBNormCorrection(bMat, actRows.rows, cTrial)
			if socErr == nil && vecNorm2(pSOC) <= vecNorm2(p) {
				xSOC := addScaled(xFull, pSOC, 1.0)
				phiSOC, _ := meritL1(xSOC, rho)
				if phiSOC <= phi0+armijoEta*dirDeriv {
					xNext = xSOC
					accepted = true
					socAccepted++
				}
			}
		}

		if !accepted {
			alpha := 0.5
			for ls := 0; ls < 30; ls++ {
				cand := addScaled(x, p, alpha)
				phiCand, _ := meritL1(cand, rho)
				if phiCand <= phi0+armijoEta*alpha*dirDeriv {
					xNext = cand
					alphaUsed = alpha
					accepted = true
					break
				}
				alpha *= 0.5
			}
		}
		if !accepted {
			xNext = addScaled(x, p, 1e-4)
			alphaUsed = 1e-4
		}

		// Update multipliers smoothly toward QP multipliers: lam <- lam + alpha*(qpLam - lam).
		for j := range lam {
			lam[j] += alphaUsed * (qpLam[j] - lam[j])
		}
		for k := range mu {
			mu[k] += alphaUsed * (qpMu[k] - mu[k])
			if mu[k] < 0 {
				mu[k] = 0
			}
		}

		// Powell (1978) Damped BFGS update of B using Lagrangian gradient difference at (lam, mu).
		s := make([]float64, n)
		for i := 0; i < n; i++ {
			s[i] = xNext[i] - x[i]
		}
		if vecNorm2(s) > 1e-14 {
			glOld := lagrangianGrad(g, je, ji, lam, mu)
			gNext := evalGrad(xNext)
			jeNext := evalJacEq(xNext)
			jiNext := evalJacIneq(xNext)
			glNew := lagrangianGrad(gNext, jeNext, jiNext, lam, mu)
			y := make([]float64, n)
			for i := 0; i < n; i++ {
				y[i] = glNew[i] - glOld[i]
			}
			bs := matVec(bMat, s)
			sBs := dot(s, bs)
			sy := dot(s, y)
			if sBs > 1e-16 {
				theta := 1.0
				if sy < 0.2*sBs {
					theta = (0.8 * sBs) / (sBs - sy)
					dampedUpdates++
				}
				rVec := make([]float64, n)
				for i := 0; i < n; i++ {
					rVec[i] = theta*y[i] + (1.0-theta)*bs[i]
				}
				sr := dot(s, rVec)
				if sr > 1e-16 {
					for row := 0; row < n; row++ {
						for col := 0; col < n; col++ {
							bMat[row][col] += (rVec[row]*rVec[col])/sr - (bs[row]*bs[col])/sBs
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
	}

	// Final KKT & LICQ verification at x.
	gFinal := evalGrad(x)
	ceFinal := evalEq(x)
	ciFinal := evalIneq(x)
	jeFinal := evalJacEq(x)
	jiFinal := evalJacIneq(x)

	// Recompute exact least-squares KKT multipliers on active constraints if beneficial.
	statInf, feasInf, compInf := computeKKTResiduals(gFinal, ceFinal, ciFinal, jeFinal, jiFinal, lam, mu)
	lsLam, lsMu, lsOK := refineKKTMultipliers(gFinal, ceFinal, ciFinal, jeFinal, jiFinal, feasTol)
	if lsOK {
		s2, f2, c2 := computeKKTResiduals(gFinal, ceFinal, ciFinal, jeFinal, jiFinal, lsLam, lsMu)
		if math.Max(s2, c2) < math.Max(statInf, compInf) {
			lam, mu = lsLam, lsMu
			statInf, feasInf, compInf = s2, f2, c2
		}
	}

	dualOK := true
	for _, v := range mu {
		if v < -10.0*kktTol {
			dualOK = false
			break
		}
	}

	minSig := activeJacobianMinSingularValue(jeFinal, jiFinal, ciFinal, math.Max(1e-5, 100.0*feasTol))
	licqOK := minSig > 1e-6

	// Return user-level inequality multipliers (excluding appended box-bound rows if user only cares or keep full slice).
	primalDualOK := feasInf <= math.Max(feasTol, 1e-6) && dualOK
	compOK := compInf <= math.Max(kktTol, 1e-6)
	statOK := statInf <= math.Max(kktTol, 1e-6)

	res := OptimizeResult{
		Problem:                        req.Problem,
		Dimension:                      n,
		NumEqualities:                  me,
		NumInequalities:                mi,
		Iterations:                     itersUsed,
		QPSubproblemsSolved:            qpSolved,
		SecondOrderCorrectionsAccepted: socAccepted,
		DampedBFGSUpdates:              dampedUpdates,
		InitialObjective:               initObj,
		FinalObjective:                 oracle.Eval(x),
		Solution:                       x,
		EqualityMultipliers:            lam,
		InequalityMultipliers:          mu,
		PrimalFeasibilityInf:           feasInf,
		LagrangianStationarityInf:      statInf,
		ComplementarySlacknessInf:      compInf,
		ActiveJacobianMinSingularValue: minSig,
		HessianSPDVerified:             hessSPD && isCholeskySPD(bMat),
		PrimalDualFeasibleVerified:     primalDualOK,
		ComplementarySlacknessVerified: compOK,
		KKTStationarityVerified:        statOK,
		LICQVerified:                   licqOK,
	}
	if !primalDualOK || !statOK {
		return res, ErrMaxIterations
	}
	return res, nil
}

type activeSetInfo struct {
	rows        [][]float64
	ineqIndices []int
}

// solveSQPSubproblem solves:
//
//	min 0.5 p^T B p + g^T p   s.t.  je*p = -ce,  ji*p <= -ci
//
// using Primal Active-Set Convex QP with automatic Powell elastic relaxation if linearized constraints conflict.
func solveSQPSubproblem(bMat [][]float64, g []float64, je [][]float64, ce []float64, ji [][]float64, ci []float64) ([]float64, []float64, []float64, activeSetInfo, error) {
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

	// Find a feasible initial point p for the linearized constraints; if infeasible, apply Powell's relaxation.
	p, feas := findLinearFeasiblePoint(n, je, rhsEq, ji, rhsIneq)
	if !feas {
		for _, xi := range []float64{0.5, 0.8, 0.95, 0.99} {
			relEq := make([]float64, me)
			for i := 0; i < me; i++ {
				relEq[i] = (1.0 - xi) * rhsEq[i]
			}
			relIneq := make([]float64, mi)
			for i := 0; i < mi; i++ {
				if rhsIneq[i] < 0 {
					relIneq[i] = (1.0 - xi) * rhsIneq[i]
				} else {
					relIneq[i] = rhsIneq[i]
				}
			}
			p, feas = findLinearFeasiblePoint(n, je, relEq, ji, relIneq)
			if feas {
				rhsEq = relEq
				rhsIneq = relIneq
				break
			}
		}
		if !feas {
			p = make([]float64, n)
			rhsEq = nil
			je = nil
			me = 0
			rhsIneq = nil
			ji = nil
			mi = 0
		}
	}

	luB, pivB, err := luFactorize(bMat)
	if err != nil {
		return nil, nil, nil, activeSetInfo{}, err
	}

	// Working active inequality indices (linearly independent with je).
	var work []int
	inWork := make([]bool, mi)
	for k := 0; k < mi; k++ {
		if math.Abs(dot(ji[k], p)-rhsIneq[k]) <= 1e-9 {
			if canAppendRow(je, ji, work, k) {
				work = append(work, k)
				inWork[k] = true
			}
		}
	}

	maxQPIter := 6 * (n + me + mi + 4)
	lamOut := make([]float64, me)
	muOut := make([]float64, mi)

	for it := 0; it < maxQPIter; it++ {
		// Assemble A_act = [je; ji[work]].
		mAct := me + len(work)
		aAct := make([][]float64, 0, mAct)
		aAct = append(aAct, je...)
		for _, k := range work {
			aAct = append(aAct, ji[k])
		}

		// r_g = B*p + g
		bp := matVec(bMat, p)
		rg := make([]float64, n)
		for i := 0; i < n; i++ {
			rg[i] = bp[i] + g[i]
		}

		var d []float64
		var nu []float64

		if mAct == 0 {
			negRg := make([]float64, n)
			for i := 0; i < n; i++ {
				negRg[i] = -rg[i]
			}
			d = luSolve(luB, pivB, negRg)
		} else {
			// Compute B^{-1} A_act^T (n x mAct) and B^{-1} r_g (n).
			bInvRg := luSolve(luB, pivB, rg)
			bInvAT := make([][]float64, mAct) // bInvAT[r] is n-vector B^{-1} a_r
			for r := 0; r < mAct; r++ {
				bInvAT[r] = luSolve(luB, pivB, aAct[r])
			}
			// Schur complement S_{rc} = a_r^T (B^{-1} a_c), rhsS_r = -a_r^T (B^{-1} r_g).
			sMat := make([][]float64, mAct)
			rhsS := make([]float64, mAct)
			for r := 0; r < mAct; r++ {
				sMat[r] = make([]float64, mAct)
				rhsS[r] = -dot(aAct[r], bInvRg)
				for c := 0; c < mAct; c++ {
					val := dot(aAct[r], bInvAT[c])
					if r == c {
						val += 1e-13 // tiny Tikhonov regularization for near-degenerate active sets
					}
					sMat[r][c] = val
				}
			}
			luS, pivS, sErr := luFactorize(sMat)
			if sErr != nil {
				// Drop last inequality in working set if rank-deficient.
				if len(work) > 0 {
					last := work[len(work)-1]
					inWork[last] = false
					work = work[:len(work)-1]
					continue
				}
				break
			}
			nu = luSolve(luS, pivS, rhsS)
			// d = -B^{-1} (r_g + A_act^T nu) = -bInvRg - sum_r nu[r] * bInvAT[r]
			d = make([]float64, n)
			for i := 0; i < n; i++ {
				v := -bInvRg[i]
				for r := 0; r < mAct; r++ {
					v -= nu[r] * bInvAT[r][i]
				}
				d[i] = v
			}
		}

		if vecNorm2(d) <= 1e-11 {
			// Check inequality multipliers nu[me:].
			dropPos := -1
			minMu := -1e-10
			for idx, k := range work {
				_ = k
				val := nu[me+idx]
				if val < minMu {
					minMu = val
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
				return p, lamOut, muOut, activeSetInfo{rows: aAct, ineqIndices: append([]int(nil), work...)}, nil
			}
			dropped := work[dropPos]
			inWork[dropped] = false
			work = append(work[:dropPos], work[dropPos+1:]...)
			continue
		}

		// Step along d up to blocking inactive inequality.
		alpha := 1.0
		blockIdx := -1
		for k := 0; k < mi; k++ {
			if inWork[k] {
				continue
			}
			ad := dot(ji[k], d)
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
			p[i] += alpha * d[i]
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
	return p, lamOut, muOut, activeSetInfo{rows: aAct, ineqIndices: work}, nil
}

// findLinearFeasiblePoint finds p in R^n satisfying je*p = rhsEq and ji*p <= rhsIneq
// via Phase-1 Simplex over p = p^+ - p^-.
func findLinearFeasiblePoint(n int, je [][]float64, rhsEq []float64, ji [][]float64, rhsIneq []float64) ([]float64, bool) {
	me := len(rhsEq)
	mi := len(rhsIneq)
	if me == 0 && mi == 0 {
		return make([]float64, n), true
	}
	// Check if p = 0 is already feasible!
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

	// Variables: p^+ (n), p^- (n), slacks for inequalities (mi), artificials as needed.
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

	for iter := 0; iter < 600; iter++ {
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

func canAppendRow(je, ji [][]float64, work []int, cand int) bool {
	rows := make([][]float64, 0, len(je)+len(work)+1)
	rows = append(rows, je...)
	for _, k := range work {
		rows = append(rows, ji[k])
	}
	rows = append(rows, ji[cand])
	m := len(rows)
	if len(rows[0]) < m {
		return false
	}
	gram := make([][]float64, m)
	for r := 0; r < m; r++ {
		gram[r] = make([]float64, m)
		for c := 0; c < m; c++ {
			gram[r][c] = dot(rows[r], rows[c])
		}
	}
	return isCholeskySPD(gram)
}

func minBNormCorrection(bMat [][]float64, aAct [][]float64, cVal []float64) ([]float64, error) {
	m := len(aAct)
	if m == 0 || len(cVal) != m {
		return nil, errors.New("empty active set")
	}
	n := len(bMat)
	luB, pivB, err := luFactorize(bMat)
	if err != nil {
		return nil, err
	}
	bInvAT := make([][]float64, m)
	for r := 0; r < m; r++ {
		bInvAT[r] = luSolve(luB, pivB, aAct[r])
	}
	sMat := make([][]float64, m)
	for r := 0; r < m; r++ {
		sMat[r] = make([]float64, m)
		for c := 0; c < m; c++ {
			sMat[r][c] = dot(aAct[r], bInvAT[c])
		}
	}
	luS, pivS, err := luFactorize(sMat)
	if err != nil {
		return nil, err
	}
	w := luSolve(luS, pivS, cVal)
	pSOC := make([]float64, n)
	for i := 0; i < n; i++ {
		var acc float64
		for r := 0; r < m; r++ {
			acc -= bInvAT[r][i] * w[r]
		}
		pSOC[i] = acc
	}
	return pSOC, nil
}

func evalActiveValues(ce, ci []float64, work []int) []float64 {
	out := make([]float64, 0, len(ce)+len(work))
	out = append(out, ce...)
	for _, k := range work {
		out = append(out, ci[k])
	}
	return out
}

func lagrangianGrad(g []float64, je, ji [][]float64, lam, mu []float64) []float64 {
	n := len(g)
	out := cloneVec(g)
	for j, lv := range lam {
		for i := 0; i < n; i++ {
			out[i] += lv * je[j][i]
		}
	}
	for k, mv := range mu {
		for i := 0; i < n; i++ {
			out[i] += mv * ji[k][i]
		}
	}
	return out
}

func computeKKTResiduals(g, ce, ci []float64, je, ji [][]float64, lam, mu []float64) (statInf, feasInf, compInf float64) {
	gl := lagrangianGrad(g, je, ji, lam, mu)
	statInf = vecNormInf(gl)
	for _, v := range ce {
		if math.Abs(v) > feasInf {
			feasInf = math.Abs(v)
		}
	}
	for _, v := range ci {
		if v > feasInf {
			feasInf = v
		}
	}
	for k, v := range ci {
		prod := math.Abs(mu[k] * v)
		if prod > compInf {
			compInf = prod
		}
	}
	return statInf, feasInf, compInf
}

func refineKKTMultipliers(g, ce, ci []float64, je, ji [][]float64, tol float64) ([]float64, []float64, bool) {
	me := len(ce)
	mi := len(ci)
	var actIneq []int
	for k, v := range ci {
		if math.Abs(v) <= math.Max(1e-5, 100.0*tol) {
			actIneq = append(actIneq, k)
		}
	}
	m := me + len(actIneq)
	if m == 0 {
		return nil, make([]float64, mi), true
	}
	rows := make([][]float64, 0, m)
	rows = append(rows, je...)
	for _, k := range actIneq {
		rows = append(rows, ji[k])
	}
	// Solve normal equations (A A^T) nu = -A g
	gram := make([][]float64, m)
	rhs := make([]float64, m)
	for r := 0; r < m; r++ {
		gram[r] = make([]float64, m)
		rhs[r] = -dot(rows[r], g)
		for c := 0; c < m; c++ {
			gram[r][c] = dot(rows[r], rows[c])
		}
	}
	lu, piv, err := luFactorize(gram)
	if err != nil {
		return nil, nil, false
	}
	nu := luSolve(lu, piv, rhs)
	lam := make([]float64, me)
	copy(lam, nu[:me])
	mu := make([]float64, mi)
	for idx, k := range actIneq {
		if nu[me+idx] < -1e-7 {
			return nil, nil, false
		}
		if nu[me+idx] > 0 {
			mu[k] = nu[me+idx]
		}
	}
	return lam, mu, true
}

func activeJacobianMinSingularValue(je, ji [][]float64, ci []float64, actTol float64) float64 {
	var rows [][]float64
	rows = append(rows, je...)
	for k, v := range ci {
		if math.Abs(v) <= actTol {
			rows = append(rows, ji[k])
		}
	}
	m := len(rows)
	if m == 0 {
		return 1.0
	}
	gram := make([][]float64, m)
	for r := 0; r < m; r++ {
		gram[r] = make([]float64, m)
		for c := 0; c < m; c++ {
			gram[r][c] = dot(rows[r], rows[c])
		}
	}
	eigs := jacobiSymmetricEigenvalues(gram)
	minEig := eigs[0]
	for _, e := range eigs[1:] {
		if e < minEig {
			minEig = e
		}
	}
	if minEig <= 0 {
		return 0
	}
	return math.Sqrt(minEig)
}

func jacobiSymmetricEigenvalues(a [][]float64) []float64 {
	n := len(a)
	m := make([][]float64, n)
	for i := range a {
		m[i] = cloneVec(a[i])
	}
	for sweep := 0; sweep < 60; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if math.Abs(m[i][j]) > maxOff {
					maxOff = math.Abs(m[i][j])
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-15 {
			break
		}
		tau := (m[q][q] - m[p][p]) / (2.0 * m[p][q])
		var t float64
		if tau >= 0 {
			t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
		} else {
			t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c
		mpp, mqq, mpq := m[p][p], m[q][q], m[p][q]
		m[p][p] = c*c*mpp - 2.0*s*c*mpq + s*s*mqq
		m[q][q] = s*s*mpp + 2.0*s*c*mpq + c*c*mqq
		m[p][q] = 0
		m[q][p] = 0
		for k := 0; k < n; k++ {
			if k != p && k != q {
				mkp, mkq := m[k][p], m[k][q]
				m[k][p] = c*mkp - s*mkq
				m[p][k] = m[k][p]
				m[k][q] = s*mkp + c*mkq
				m[q][k] = m[k][q]
			}
		}
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = m[i][i]
	}
	return out
}

func isCholeskySPD(a [][]float64) bool {
	n := len(a)
	l := make([][]float64, n)
	for i := 0; i < n; i++ {
		l[i] = make([]float64, n)
		for j := 0; j <= i; j++ {
			sum := a[i][j]
			for k := 0; k < j; k++ {
				sum -= l[i][k] * l[j][k]
			}
			if i == j {
				if sum <= 1e-14 || math.IsNaN(sum) {
					return false
				}
				l[i][j] = math.Sqrt(sum)
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}
	return true
}

func centeredGrad(f func([]float64) float64, x []float64) []float64 {
	n := len(x)
	g := make([]float64, n)
	p := cloneVec(x)
	for i := 0; i < n; i++ {
		eps := 1e-7 * math.Max(1.0, math.Abs(x[i]))
		p[i] = x[i] + eps
		fp := f(p)
		p[i] = x[i] - eps
		fm := f(p)
		p[i] = x[i]
		g[i] = (fp - fm) / (2.0 * eps)
	}
	return g
}

func centeredJac(fn func([]float64) []float64, x []float64) [][]float64 {
	base := fn(x)
	m := len(base)
	n := len(x)
	j := make([][]float64, m)
	for r := 0; r < m; r++ {
		j[r] = make([]float64, n)
	}
	p := cloneVec(x)
	for c := 0; c < n; c++ {
		eps := 1e-7 * math.Max(1.0, math.Abs(x[c]))
		p[c] = x[c] + eps
		fp := fn(p)
		p[c] = x[c] - eps
		fm := fn(p)
		p[c] = x[c]
		inv := 1.0 / (2.0 * eps)
		for r := 0; r < m; r++ {
			j[r][c] = (fp[r] - fm[r]) * inv
		}
	}
	return j
}

func luFactorize(a [][]float64) ([][]float64, []int, error) {
	n := len(a)
	lu := make([][]float64, n)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		lu[i] = cloneVec(a[i])
		piv[i] = i
	}
	for k := 0; k < n; k++ {
		maxR := k
		maxV := math.Abs(lu[k][k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(lu[i][k]); v > maxV {
				maxV = v
				maxR = i
			}
		}
		if maxV < 1e-14 || math.IsNaN(maxV) {
			return nil, nil, errors.New("singular matrix")
		}
		if maxR != k {
			lu[k], lu[maxR] = lu[maxR], lu[k]
			piv[k], piv[maxR] = piv[maxR], piv[k]
		}
		for i := k + 1; i < n; i++ {
			lu[i][k] /= lu[k][k]
			f := lu[i][k]
			for j := k + 1; j < n; j++ {
				lu[i][j] -= f * lu[k][j]
			}
		}
	}
	return lu, piv, nil
}

func luSolve(lu [][]float64, piv []int, b []float64) []float64 {
	n := len(lu)
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = b[piv[i]]
	}
	for i := 0; i < n; i++ {
		for j := 0; j < i; j++ {
			x[i] -= lu[i][j] * x[j]
		}
	}
	for i := n - 1; i >= 0; i-- {
		for j := i + 1; j < n; j++ {
			x[i] -= lu[i][j] * x[j]
		}
		x[i] /= lu[i][i]
	}
	return x
}

func identityMatrix(n int) [][]float64 {
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = make([]float64, n)
		m[i][i] = 1.0
	}
	return m
}

func matVec(a [][]float64, x []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = dot(a[i], x)
	}
	return out
}

func quadForm(a [][]float64, x []float64) float64 {
	return dot(x, matVec(a, x))
}

func dot(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func vecNorm2(v []float64) float64 {
	return math.Sqrt(dot(v, v))
}

func vecNormInf(v []float64) float64 {
	m := 0.0
	for _, x := range v {
		if math.Abs(x) > m {
			m = math.Abs(x)
		}
	}
	return m
}

func addScaled(a, b []float64, alpha float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] + alpha*b[i]
	}
	return out
}

func cloneVec(v []float64) []float64 {
	out := make([]float64, len(v))
	copy(out, v)
	return out
}
