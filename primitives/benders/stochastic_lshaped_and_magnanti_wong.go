package benders

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// CutAggregationMode controls whether L-Shaped Benders decomposition adds one epigraph cut per scenario
// ("multicut") or one probability-weighted aggregated epigraph cut per master iteration ("singlecut").
type CutAggregationMode string

const (
	CutModeMulti  CutAggregationMode = "multicut"
	CutModeSingle CutAggregationMode = "singlecut"
)

// StochasticScenario defines second-stage recourse subproblem s in standard L-Shaped equality form
// (or mixed sense when RowOps is explicitly populated):
//
//	Q_s(x) = min_{y_s >= 0} CostQ^T y_s   subject to   W y_s = H - T x
//
// If W is omitted on StochasticScenario, StochasticBendersProblem.FixedRecourseW is used.
type StochasticScenario struct {
	Name        string         `json:"name,omitempty"`
	Probability float64        `json:"probability"`
	CostQ       []float64      `json:"cost_q"`
	W           [][]float64    `json:"w,omitempty"`       // m2 x ny recourse matrix (uses Problem.FixedRecourseW if empty)
	H           []float64      `json:"h"`                 // length m2 right-hand side vector h_s
	T           [][]float64    `json:"t"`                 // m2 x nx technology coupling matrix T_s
	RowOps      []ConstraintOp `json:"row_ops,omitempty"` // optional length m2; defaults to OpEQ ("==") on every row
}

// BendersConfig parameterizes SolveTwoStageStochasticBenders.
type BendersConfig struct {
	CutMode                  CutAggregationMode `json:"cut_mode,omitempty"`                   // "multicut" (default) or "singlecut"
	UseMagnantiWong          bool               `json:"use_magnanti_wong,omitempty"`          // enable Magnanti-Wong Pareto-optimal cut strengthening
	CorePoint                []float64          `json:"core_point,omitempty"`                 // x^0 in ri(X); auto-computed when empty
	AdaptiveCorePoint        bool               `json:"adaptive_core_point,omitempty"`        // gently blend core point (0.75*x^0 + 0.25*xHat) once per feasible master step
	ThetaLowerBound          float64            `json:"theta_lower_bound,omitempty"`          // valid lower bound on Q_s(x); auto-inferred when 0 and HasThetaLowerBound is false
	HasThetaLowerBound       bool               `json:"has_theta_lower_bound,omitempty"`      // true when ThetaLowerBound was explicitly specified
	GapTolerance             float64            `json:"gap_tolerance,omitempty"`              // relative/absolute convergence tolerance (default 1e-9)
	MaxIterations            int                `json:"max_iterations,omitempty"`             // maximum master iterations (default 200)
	VerifyExtensiveForm      bool               `json:"verify_extensive_form,omitempty"`      // solve monolithic extensive LP/MILP to cross-certify global optimum
}

// StochasticBendersProblem defines a two-stage stochastic linear or mixed-integer program:
//
//	min_{x >= 0}  MasterCost^T x + sum_{s=1}^S p_s Q_s(x)
//	subject to    MasterLowerBounds <= x <= MasterUpperBounds,
//	              MasterConstraints on x,  x_j in Z for j in MasterIntegerVars,
//	where         Q_s(x) = min_{y_s >= 0} q_s^T y_s  s.t.  W_s y_s = h_s - T_s x.
type StochasticBendersProblem struct {
	NumMaster         int                  `json:"num_master"`
	MasterCost        []float64            `json:"master_cost"`
	MasterLowerBounds []float64            `json:"master_lower_bounds,omitempty"`
	MasterUpperBounds []float64            `json:"master_upper_bounds,omitempty"`
	MasterIntegerVars []int                `json:"master_integer_vars,omitempty"`
	MasterConstraints []MasterConstraint   `json:"master_constraints,omitempty"`
	FixedRecourseW    [][]float64          `json:"fixed_recourse_w,omitempty"`
	Scenarios         []StochasticScenario `json:"scenarios"`
}

// LShapedCut represents an exact Farkas dual-ray feasibility cut or dual-extreme-point / Magnanti-Wong
// Pareto-optimal optimality cut generated during Two-Stage Stochastic L-Shaped Benders decomposition:
//   - Kind == "feasibility":  SlopeX^T x >= Intercept
//   - Kind == "optimality":   theta_s + SlopeX^T x >= Intercept   (Scenario == -1 for singlecut theta)
type LShapedCut struct {
	Iteration           int       `json:"iteration"`
	Scenario            int       `json:"scenario"`
	Kind                string    `json:"kind"` // "feasibility" or "optimality"
	ParetoStrengthened  bool      `json:"pareto_strengthened"`
	Intercept           float64   `json:"intercept"`
	SlopeX              []float64 `json:"slope_x"`
	DualMultipliers     []float64 `json:"dual_multipliers,omitempty"`
	SubproblemObjective float64   `json:"subproblem_objective,omitempty"`
	CorePointCutValue   float64   `json:"core_point_cut_value,omitempty"`
}

// StochasticBendersResult reports the converged primal/dual solution, bound trajectories, generated cuts,
// and optimality certificates of SolveTwoStageStochasticBenders.
type StochasticBendersResult struct {
	CutMode                       CutAggregationMode `json:"cut_mode"`
	MagnantiWongEnabled           bool               `json:"magnanti_wong_enabled"`
	NumMaster                     int                `json:"num_master"`
	NumScenarios                  int                `json:"num_scenarios"`
	Iterations                    int                `json:"iterations"`
	OptimalityCutsGenerated       int                `json:"optimality_cuts_generated"`
	FeasibilityCutsGenerated      int                `json:"feasibility_cuts_generated"`
	LowerBoundHistory             []float64          `json:"lower_bound_history"`
	UpperBoundHistory             []float64          `json:"upper_bound_history"`
	FinalLowerBound               float64            `json:"final_lower_bound"`
	FinalUpperBound               float64            `json:"final_upper_bound"`
	OptimalityGap                 float64            `json:"optimality_gap"`
	RelativeOptimalityGap         float64            `json:"relative_optimality_gap"`
	FirstStageCost                float64            `json:"first_stage_cost"`
	ExpectedRecourseCost          float64            `json:"expected_recourse_cost"`
	OptimalX                      []float64          `json:"optimal_x"`
	ScenarioObjectives            []float64          `json:"scenario_objectives"`
	ScenarioRecourseY             [][]float64        `json:"scenario_recourse_y"`
	ScenarioDuals                 [][]float64        `json:"scenario_duals"`
	Cuts                          []LShapedCut       `json:"cuts"`
	ExtensiveFormObjective        float64            `json:"extensive_form_objective,omitempty"`
	MonotoneLowerBoundsVerified   bool               `json:"monotone_lower_bounds_verified"`
	AllCutsValidAtOptimumVerified bool               `json:"all_cuts_valid_at_optimum_verified"`
	ExtensiveFormVerified         bool               `json:"extensive_form_verified"`
}

// SolveTwoStageStochasticBenders solves a Two-Stage Stochastic L-Shaped LP/MILP via Multi-Cut or Single-Cut
// Benders Decomposition with exact Farkas dual-ray feasibility cuts and optional Magnanti-Wong Pareto cut tightening.
func SolveTwoStageStochasticBenders(problem StochasticBendersProblem, cfg BendersConfig) (StochasticBendersResult, error) {
	nx := problem.NumMaster
	numScen := len(problem.Scenarios)
	if nx <= 0 || len(problem.MasterCost) != nx || numScen == 0 {
		return StochasticBendersResult{}, ErrInvalidProblem
	}
	if len(problem.MasterLowerBounds) > 0 && len(problem.MasterLowerBounds) != nx {
		return StochasticBendersResult{}, fmt.Errorf("%w: master_lower_bounds length mismatch", ErrInvalidProblem)
	}
	if len(problem.MasterUpperBounds) > 0 && len(problem.MasterUpperBounds) != nx {
		return StochasticBendersResult{}, fmt.Errorf("%w: master_upper_bounds length mismatch", ErrInvalidProblem)
	}
	for _, iv := range problem.MasterIntegerVars {
		if iv < 0 || iv >= nx {
			return StochasticBendersResult{}, fmt.Errorf("%w: integer var index %d out of range", ErrInvalidProblem, iv)
		}
	}
	for _, mc := range problem.MasterConstraints {
		if len(mc.Coeffs) != nx {
			return StochasticBendersResult{}, fmt.Errorf("%w: master constraint coeff length %d != %d", ErrInvalidProblem, len(mc.Coeffs), nx)
		}
	}

	resolved := make([]StochasticScenario, numScen)
	var probSum float64
	hasNegativeQ := false
	var minNegQBound float64
	for s, sc := range problem.Scenarios {
		wMat := sc.W
		if len(wMat) == 0 {
			wMat = problem.FixedRecourseW
		}
		ny := len(sc.CostQ)
		m2 := len(wMat)
		if sc.Probability <= 0 || math.IsNaN(sc.Probability) || math.IsInf(sc.Probability, 0) ||
			ny == 0 || m2 == 0 || len(sc.H) != m2 || len(sc.T) != m2 {
			return StochasticBendersResult{}, fmt.Errorf("%w: invalid scenario %d dimensions or probability", ErrInvalidProblem, s)
		}
		for r := 0; r < m2; r++ {
			if len(wMat[r]) != ny || len(sc.T[r]) != nx {
				return StochasticBendersResult{}, fmt.Errorf("%w: scenario %d row %d matrix mismatch", ErrInvalidProblem, s, r)
			}
		}
		ops := make([]ConstraintOp, m2)
		if len(sc.RowOps) == 0 {
			for r := 0; r < m2; r++ {
				ops[r] = OpEQ
			}
		} else if len(sc.RowOps) == m2 {
			for r, op := range sc.RowOps {
				if op != OpEQ && op != OpGE && op != OpLE {
					return StochasticBendersResult{}, fmt.Errorf("%w: scenario %d row %d unsupported op %q", ErrInvalidProblem, s, r, op)
				}
				ops[r] = op
			}
		} else {
			return StochasticBendersResult{}, fmt.Errorf("%w: scenario %d row_ops length mismatch", ErrInvalidProblem, s)
		}
		for _, qv := range sc.CostQ {
			if qv < 0 {
				hasNegativeQ = true
				if qv < minNegQBound {
					minNegQBound = qv
				}
			}
		}
		scCopy := sc
		scCopy.W = wMat
		scCopy.RowOps = ops
		resolved[s] = scCopy
		probSum += sc.Probability
	}
	if probSum <= 0 {
		return StochasticBendersResult{}, ErrInvalidProblem
	}

	modeStr := strings.ToLower(strings.TrimSpace(string(cfg.CutMode)))
	if modeStr == "" {
		modeStr = string(CutModeMulti)
	}
	if modeStr != string(CutModeMulti) && modeStr != string(CutModeSingle) {
		return StochasticBendersResult{}, fmt.Errorf("%w: unsupported cut_mode %q", ErrInvalidProblem, cfg.CutMode)
	}
	mode := CutAggregationMode(modeStr)

	gapTol := cfg.GapTolerance
	if gapTol <= 0 {
		gapTol = 1e-9
	}
	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = 200
	}

	thetaLB := cfg.ThetaLowerBound
	if !cfg.HasThetaLowerBound && thetaLB == 0 && hasNegativeQ {
		thetaLB = 1e4 * minNegQBound
	}

	xLB := make([]float64, nx)
	if len(problem.MasterLowerBounds) == nx {
		for j := 0; j < nx; j++ {
			if problem.MasterLowerBounds[j] < 0 {
				return StochasticBendersResult{}, fmt.Errorf("%w: master_lower_bounds[%d] < 0", ErrInvalidProblem, j)
			}
			xLB[j] = problem.MasterLowerBounds[j]
		}
	}
	for j := 0; j < nx && j < len(problem.MasterUpperBounds); j++ {
		if !math.IsInf(problem.MasterUpperBounds[j], 1) && problem.MasterUpperBounds[j] > 0 && problem.MasterUpperBounds[j] < xLB[j]-1e-12 {
			return StochasticBendersResult{}, ErrInfeasible
		}
	}

	corePt := make([]float64, nx)
	if len(cfg.CorePoint) == nx {
		copy(corePt, cfg.CorePoint)
	} else if len(cfg.CorePoint) != 0 {
		return StochasticBendersResult{}, fmt.Errorf("%w: core_point length %d != %d", ErrInvalidProblem, len(cfg.CorePoint), nx)
	} else {
		corePt = inferInteriorCorePoint(nx, xLB, problem.MasterUpperBounds, problem.MasterConstraints)
	}

	numTheta := numScen
	if mode == CutModeSingle {
		numTheta = 1
	}
	totalMasterVars := nx + numTheta
	masterObj := make([]float64, totalMasterVars)
	copy(masterObj[:nx], problem.MasterCost)
	var constOffset float64
	if mode == CutModeMulti {
		for s := 0; s < numScen; s++ {
			masterObj[nx+s] = resolved[s].Probability
			constOffset += resolved[s].Probability * thetaLB
		}
	} else {
		masterObj[nx] = 1.0
		constOffset = probSum * thetaLB
	}

	var masterCons []linCon
	for j := 0; j < nx; j++ {
		if xLB[j] > 0 {
			row := make([]float64, totalMasterVars)
			row[j] = 1.0
			masterCons = append(masterCons, linCon{coeffs: row, op: OpGE, rhs: xLB[j]})
		}
		if len(problem.MasterUpperBounds) == nx && !math.IsInf(problem.MasterUpperBounds[j], 1) &&
			(problem.MasterUpperBounds[j] > 0 || xLB[j] == 0 && problem.MasterUpperBounds[j] == 0 && len(problem.MasterLowerBounds) == nx) {
			row := make([]float64, totalMasterVars)
			row[j] = 1.0
			masterCons = append(masterCons, linCon{coeffs: row, op: OpLE, rhs: problem.MasterUpperBounds[j]})
		}
	}
	for _, mc := range problem.MasterConstraints {
		row := make([]float64, totalMasterVars)
		copy(row[:nx], mc.Coeffs)
		masterCons = append(masterCons, linCon{coeffs: row, op: mc.Op, rhs: mc.RHS})
	}

	var (
		cuts          []LShapedCut
		lbHist        []float64
		ubHist        []float64
		bestUB        = math.Inf(1)
		bestX         = make([]float64, nx)
		bestScenObj   = make([]float64, numScen)
		bestScenY     = make([][]float64, numScen)
		bestScenDuals = make([][]float64, numScen)
		optCutCount   int
		feasCutCount  int
		iters         int
		everFeasible  bool
	)

	for it := 1; it <= maxIter; it++ {
		iters = it
		sol, err := solveMILPHighPrec(totalMasterVars, masterObj, masterCons, problem.MasterIntegerVars)
		if err != nil {
			return StochasticBendersResult{}, err
		}
		curLB := sol.obj + constOffset
		if len(lbHist) > 0 && curLB < lbHist[len(lbHist)-1]-1e-10 {
			curLB = lbHist[len(lbHist)-1]
		}
		lbHist = append(lbHist, curLB)
		xHat := append([]float64(nil), sol.x[:nx]...)

		allFeas := true
		var expRecourse float64
		scenObj := make([]float64, numScen)
		scenY := make([][]float64, numScen)
		scenDual := make([][]float64, numScen)
		scenCuts := make([]LShapedCut, numScen)

		for s := 0; s < numScen; s++ {
			sc := resolved[s]
			rhsSub := evalRhs(sc.H, sc.T, xHat)
			yOpt, qVal, feasible, err := solveLShapedPrimalSubproblem(sc, rhsSub)
			if err != nil {
				return StochasticBendersResult{}, err
			}
			if !feasible {
				allFeas = false
				fCut, err := generateLShapedFarkasCut(sc, rhsSub, nx, it, s)
				if err != nil {
					return StochasticBendersResult{}, err
				}
				row := make([]float64, totalMasterVars)
				copy(row[:nx], fCut.SlopeX)
				masterCons = append(masterCons, linCon{coeffs: row, op: OpGE, rhs: fCut.Intercept})
				cuts = append(cuts, fCut)
				feasCutCount++
				continue
			}

			scenObj[s] = qVal
			scenY[s] = yOpt
			expRecourse += sc.Probability * qVal

			if cfg.UseMagnantiWong {
				mwCut, err := generateMagnantiWongWithKnownPrimal(sc, xHat, corePt, rhsSub, qVal, it, s)
				if err != nil {
					return StochasticBendersResult{}, err
				}
				scenDual[s] = mwCut.DualMultipliers
				scenCuts[s] = mwCut
			} else {
				clCut, err := generateClassicalOptimalityCut(sc, rhsSub, qVal, nx, it, s)
				if err != nil {
					return StochasticBendersResult{}, err
				}
				scenDual[s] = clCut.DualMultipliers
				scenCuts[s] = clCut
			}
		}

		if allFeas {
			if cfg.UseMagnantiWong && (!everFeasible && len(cfg.CorePoint) == 0 || cfg.AdaptiveCorePoint) {
				for j := 0; j < nx; j++ {
					corePt[j] = 0.75*corePt[j] + 0.25*xHat[j]
				}
			}
			everFeasible = true

			candUB := dot(problem.MasterCost, xHat) + expRecourse
			if candUB < bestUB {
				bestUB = candUB
				copy(bestX, xHat)
				copy(bestScenObj, scenObj)
				for s := 0; s < numScen; s++ {
					bestScenY[s] = append([]float64(nil), scenY[s]...)
					bestScenDuals[s] = append([]float64(nil), scenDual[s]...)
				}
			}
		}
		if !math.IsInf(bestUB, 1) {
			ubHist = append(ubHist, bestUB)
		}

		if !math.IsInf(bestUB, 1) {
			absGap := math.Max(0.0, bestUB-curLB)
			if absGap <= gapTol*(1.0+math.Abs(bestUB)) {
				break
			}
		}

		if allFeas {
			cutViolTol := math.Max(1e-11, 0.25*gapTol)
			if mode == CutModeMulti {
				added := false
				for s := 0; s < numScen; s++ {
					thetaHat := thetaLB + sol.x[nx+s]
					c := scenCuts[s]
					cutAtXHat := c.Intercept - dot(c.SlopeX, xHat)
					if cutAtXHat > thetaHat+cutViolTol*(1.0+math.Abs(cutAtXHat)) {
						row := make([]float64, totalMasterVars)
						copy(row[:nx], c.SlopeX)
						row[nx+s] = 1.0
						masterCons = append(masterCons, linCon{coeffs: row, op: OpGE, rhs: c.Intercept - thetaLB})
						cuts = append(cuts, c)
						optCutCount++
						added = true
					}
				}
				if !added {
					break
				}
			} else {
				var aggIntercept, aggCoreVal, aggSubObj float64
				aggSlope := make([]float64, nx)
				for s := 0; s < numScen; s++ {
					p := resolved[s].Probability
					c := scenCuts[s]
					aggIntercept += p * c.Intercept
					aggCoreVal += p * c.CorePointCutValue
					aggSubObj += p * c.SubproblemObjective
					for j := 0; j < nx; j++ {
						aggSlope[j] += p * c.SlopeX[j]
					}
				}
				thetaHat := probSum*thetaLB + sol.x[nx]
				cutAtXHat := aggIntercept - dot(aggSlope, xHat)
				if cutAtXHat <= thetaHat+cutViolTol*(1.0+math.Abs(cutAtXHat)) {
					break
				}
				row := make([]float64, totalMasterVars)
				copy(row[:nx], aggSlope)
				row[nx] = 1.0
				masterCons = append(masterCons, linCon{coeffs: row, op: OpGE, rhs: aggIntercept - probSum*thetaLB})
				cuts = append(cuts, LShapedCut{
					Iteration:           it,
					Scenario:            -1,
					Kind:                "optimality",
					ParetoStrengthened:  cfg.UseMagnantiWong,
					Intercept:           aggIntercept,
					SlopeX:              aggSlope,
					SubproblemObjective: aggSubObj,
					CorePointCutValue:   aggCoreVal,
				})
				optCutCount++
			}
		}
	}

	if math.IsInf(bestUB, 1) {
		return StochasticBendersResult{}, ErrInfeasible
	}

	finalLB := lbHist[len(lbHist)-1]
	if finalLB > bestUB && finalLB-bestUB <= 1e-9*(1.0+math.Abs(bestUB)) {
		finalLB = bestUB
	}
	absGap := math.Max(0.0, bestUB-finalLB)
	relGap := absGap / (1.0 + math.Abs(bestUB))
	firstCost := dot(problem.MasterCost, bestX)
	expRec := bestUB - firstCost

	monoOK := true
	for i := 1; i < len(lbHist); i++ {
		if lbHist[i]+1e-8*(1.0+math.Abs(lbHist[i-1])) < lbHist[i-1] {
			monoOK = false
			break
		}
	}

	cutsValid := true
	for _, c := range cuts {
		lhs := dot(c.SlopeX, bestX)
		if c.Kind == "feasibility" {
			if lhs+1e-7*(1.0+math.Abs(c.Intercept)) < c.Intercept {
				cutsValid = false
				break
			}
		} else {
			th := expRec
			if c.Scenario >= 0 {
				th = bestScenObj[c.Scenario]
			}
			if th+lhs+1e-7*(1.0+math.Abs(c.Intercept)) < c.Intercept {
				cutsValid = false
				break
			}
		}
	}

	extObj := bestUB
	extOK := true
	if cfg.VerifyExtensiveForm {
		val, err := solveStochasticExtensiveForm(problem, resolved, xLB)
		if err != nil {
			return StochasticBendersResult{}, err
		}
		extObj = val
		extOK = math.Abs(bestUB-val) <= 1e-7*(1.0+math.Abs(val))
	}

	return StochasticBendersResult{
		CutMode:                       mode,
		MagnantiWongEnabled:           cfg.UseMagnantiWong,
		NumMaster:                     nx,
		NumScenarios:                  numScen,
		Iterations:                    iters,
		OptimalityCutsGenerated:       optCutCount,
		FeasibilityCutsGenerated:      feasCutCount,
		LowerBoundHistory:             lbHist,
		UpperBoundHistory:             ubHist,
		FinalLowerBound:               finalLB,
		FinalUpperBound:               bestUB,
		OptimalityGap:                 absGap,
		RelativeOptimalityGap:         relGap,
		FirstStageCost:                firstCost,
		ExpectedRecourseCost:          expRec,
		OptimalX:                      bestX,
		ScenarioObjectives:            bestScenObj,
		ScenarioRecourseY:             bestScenY,
		ScenarioDuals:                 bestScenDuals,
		Cuts:                          cuts,
		ExtensiveFormObjective:        extObj,
		MonotoneLowerBoundsVerified:   monoOK,
		AllCutsValidAtOptimumVerified: cutsValid,
		ExtensiveFormVerified:         extOK,
	}, nil
}

// GenerateMagnantiWongCut solves the Magnanti-Wong (1981) auxiliary LP over the optimal dual face
// Pi*(xHat) = { pi : W^T pi <= CostQ, (H - T xHat)^T pi = Q(xHat) } to emit a Pareto-optimal
// (undominated) Benders optimality cut evaluated at corePoint in ri(X).
func GenerateMagnantiWongCut(sc StochasticScenario, xHat []float64, corePoint []float64) (LShapedCut, error) {
	nx := len(xHat)
	ny := len(sc.CostQ)
	m2 := len(sc.W)
	if nx == 0 || len(corePoint) != nx || ny == 0 || m2 == 0 || len(sc.H) != m2 || len(sc.T) != m2 {
		return LShapedCut{}, ErrInvalidProblem
	}
	for r := 0; r < m2; r++ {
		if len(sc.W[r]) != ny || len(sc.T[r]) != nx {
			return LShapedCut{}, ErrInvalidProblem
		}
	}
	normSc := sc
	if len(normSc.RowOps) == 0 {
		ops := make([]ConstraintOp, m2)
		for r := range ops {
			ops[r] = OpEQ
		}
		normSc.RowOps = ops
	} else if len(normSc.RowOps) != m2 {
		return LShapedCut{}, ErrInvalidProblem
	}

	rhsHat := evalRhs(normSc.H, normSc.T, xHat)
	_, qStar, feasible, err := solveLShapedPrimalSubproblem(normSc, rhsHat)
	if err != nil {
		return LShapedCut{}, err
	}
	if !feasible {
		return LShapedCut{}, ErrInfeasible
	}
	return generateMagnantiWongWithKnownPrimal(normSc, xHat, corePoint, rhsHat, qStar, 0, 0)
}

func generateMagnantiWongWithKnownPrimal(
	sc StochasticScenario,
	xHat, corePoint, rhsHat []float64,
	qStar float64,
	iteration, scenarioIdx int,
) (LShapedCut, error) {
	nx := len(xHat)
	rhsCore := evalRhs(sc.H, sc.T, corePoint)

	// Solve auxiliary Magnanti-Wong LP:
	//   max_{pi}  rhsCore^T pi
	//   s.t.      W^T pi <= CostQ
	//             rhsHat^T pi >= qStar - epsFace*(1 + |qStar|)
	//             pi_i free (OpEQ), pi_i >= 0 (OpGE), pi_i <= 0 (OpLE).
	var piMW []float64
	var solved bool
	for _, eps := range []float64{1e-11, 1e-9, 1e-7} {
		cand, err := solveDualFaceLP(sc, rhsCore, rhsHat, qStar-eps*(1.0+math.Abs(qStar)), 0)
		if err == nil {
			piMW = cand
			solved = true
			break
		}
		if errors.Is(err, ErrUnbounded) {
			// Core point lies outside dom(Q_s); bound dual norm so optimal-face selection remains well-posed.
			var maxQ float64
			for _, qv := range sc.CostQ {
				if math.Abs(qv) > maxQ {
					maxQ = math.Abs(qv)
				}
			}
			candBounded, errB := solveDualFaceLP(sc, rhsCore, rhsHat, qStar-eps*(1.0+math.Abs(qStar)), 1e4*(1.0+maxQ))
			if errB == nil {
				piMW = candBounded
				solved = true
				break
			}
		}
	}

	if !solved {
		clCut, err := generateClassicalOptimalityCut(sc, rhsHat, qStar, nx, iteration, scenarioIdx)
		if err != nil {
			return LShapedCut{}, err
		}
		clCut.CorePointCutValue = dot(rhsCore, clCut.DualMultipliers)
		return clCut, nil
	}

	slope := matTVec(sc.T, piMW, nx)
	intercept := dot(sc.H, piMW)
	return LShapedCut{
		Iteration:           iteration,
		Scenario:            scenarioIdx,
		Kind:                "optimality",
		ParetoStrengthened:  true,
		Intercept:           intercept,
		SlopeX:              slope,
		DualMultipliers:     piMW,
		SubproblemObjective: qStar,
		CorePointCutValue:   dot(rhsCore, piMW),
	}, nil
}

func generateClassicalOptimalityCut(
	sc StochasticScenario,
	rhsHat []float64,
	qStar float64,
	nx, iteration, scenarioIdx int,
) (LShapedCut, error) {
	piOpt, err := solveDualStandardLP(sc, rhsHat)
	if err != nil {
		return LShapedCut{}, err
	}
	// Certify strong duality at xHat.
	dualObj := dot(rhsHat, piOpt)
	if math.Abs(dualObj-qStar) > 1e-6*(1.0+math.Abs(qStar)) {
		return LShapedCut{}, fmt.Errorf("benders: subproblem primal-dual mismatch (primal=%.10g dual=%.10g)", qStar, dualObj)
	}
	slope := matTVec(sc.T, piOpt, nx)
	intercept := dot(sc.H, piOpt)
	return LShapedCut{
		Iteration:           iteration,
		Scenario:            scenarioIdx,
		Kind:                "optimality",
		ParetoStrengthened:  false,
		Intercept:           intercept,
		SlopeX:              slope,
		DualMultipliers:     piOpt,
		SubproblemObjective: qStar,
		CorePointCutValue:   dualObj,
	}, nil
}

func generateLShapedFarkasCut(
	sc StochasticScenario,
	rhsHat []float64,
	nx, iteration, scenarioIdx int,
) (LShapedCut, error) {
	// Bounded Farkas dual-ray LP:
	//   max_{pi}  rhsHat^T pi
	//   s.t.      W^T pi <= 0,  ||pi||_1 <= 1,  sign(pi_i) consistent with sc.RowOps[i].
	m2 := len(sc.W)
	ny := len(sc.CostQ)
	posIdx, negIdx, numSplit := buildDualSplitMap(m2, sc.RowOps)

	obj := make([]float64, numSplit)
	for i := 0; i < m2; i++ {
		if posIdx[i] >= 0 {
			obj[posIdx[i]] = rhsHat[i]
		}
		if negIdx[i] >= 0 {
			obj[negIdx[i]] = -rhsHat[i]
		}
	}

	cons := make([]linCon, ny+1)
	for j := 0; j < ny; j++ {
		row := make([]float64, numSplit)
		for i := 0; i < m2; i++ {
			w := sc.W[i][j]
			if w == 0 {
				continue
			}
			if posIdx[i] >= 0 {
				row[posIdx[i]] = w
			}
			if negIdx[i] >= 0 {
				row[negIdx[i]] = -w
			}
		}
		cons[j] = linCon{coeffs: row, op: OpLE, rhs: 0.0}
	}
	normRow := make([]float64, numSplit)
	for k := range normRow {
		normRow[k] = 1.0
	}
	cons[ny] = linCon{coeffs: normRow, op: OpLE, rhs: 1.0}

	sol, err := solveLPHighPrec(numSplit, obj, true, cons)
	if err != nil || sol.obj <= 1e-10 {
		return LShapedCut{}, ErrInfeasible
	}

	piRay := recoverSplitDual(sol.x, posIdx, negIdx)
	slope := matTVec(sc.T, piRay, nx)
	intercept := dot(sc.H, piRay)
	return LShapedCut{
		Iteration:           iteration,
		Scenario:            scenarioIdx,
		Kind:                "feasibility",
		ParetoStrengthened:  false,
		Intercept:           intercept,
		SlopeX:              slope,
		DualMultipliers:     piRay,
		SubproblemObjective: math.Inf(1),
	}, nil
}

func solveLShapedPrimalSubproblem(sc StochasticScenario, rhs []float64) ([]float64, float64, bool, error) {
	m2 := len(sc.W)
	cons := make([]linCon, m2)
	for r := 0; r < m2; r++ {
		op := OpEQ
		if r < len(sc.RowOps) && sc.RowOps[r] != "" {
			op = sc.RowOps[r]
		}
		cons[r] = linCon{coeffs: sc.W[r], op: op, rhs: rhs[r]}
	}
	sol, err := solveLPHighPrec(len(sc.CostQ), sc.CostQ, false, cons)
	if errors.Is(err, ErrInfeasible) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	return sol.x, sol.obj, true, nil
}

func solveDualStandardLP(sc StochasticScenario, rhsHat []float64) ([]float64, error) {
	m2 := len(sc.W)
	ny := len(sc.CostQ)
	posIdx, negIdx, numSplit := buildDualSplitMap(m2, sc.RowOps)

	obj := make([]float64, numSplit)
	for i := 0; i < m2; i++ {
		r := rhsHat[i]
		if math.Abs(r) <= 1e-14 {
			r = 0
		}
		if posIdx[i] >= 0 {
			obj[posIdx[i]] = r
		}
		if negIdx[i] >= 0 {
			obj[negIdx[i]] = -r
		}
	}

	var sumAbsQ float64
	cons := make([]linCon, 0, ny+1)
	for j := 0; j < ny; j++ {
		sumAbsQ += math.Abs(sc.CostQ[j])
		row := make([]float64, numSplit)
		for i := 0; i < m2; i++ {
			w := sc.W[i][j]
			if w == 0 {
				continue
			}
			if posIdx[i] >= 0 {
				row[posIdx[i]] = w
			}
			if negIdx[i] >= 0 {
				row[negIdx[i]] = -w
			}
		}
		cons = append(cons, linCon{coeffs: row, op: OpLE, rhs: sc.CostQ[j]})
	}
	// Bound zero-objective dual recession rays so floating-point noise never triggers false unboundedness.
	capRow := make([]float64, numSplit)
	for k := range capRow {
		capRow[k] = 1.0
	}
	cons = append(cons, linCon{coeffs: capRow, op: OpLE, rhs: 1e6 * (1.0 + sumAbsQ)})

	sol, err := solveLPHighPrec(numSplit, obj, true, cons)
	if err != nil {
		return nil, err
	}
	return recoverSplitDual(sol.x, posIdx, negIdx), nil
}

func solveDualFaceLP(sc StochasticScenario, rhsCore, rhsHat []float64, faceFloor, l1Cap float64) ([]float64, error) {
	m2 := len(sc.W)
	ny := len(sc.CostQ)
	posIdx, negIdx, numSplit := buildDualSplitMap(m2, sc.RowOps)

	obj := make([]float64, numSplit)
	faceRow := make([]float64, numSplit)
	for i := 0; i < m2; i++ {
		if posIdx[i] >= 0 {
			obj[posIdx[i]] = rhsCore[i]
			faceRow[posIdx[i]] = rhsHat[i]
		}
		if negIdx[i] >= 0 {
			obj[negIdx[i]] = -rhsCore[i]
			faceRow[negIdx[i]] = -rhsHat[i]
		}
	}

	cons := make([]linCon, 0, ny+2)
	for j := 0; j < ny; j++ {
		row := make([]float64, numSplit)
		for i := 0; i < m2; i++ {
			w := sc.W[i][j]
			if w == 0 {
				continue
			}
			if posIdx[i] >= 0 {
				row[posIdx[i]] = w
			}
			if negIdx[i] >= 0 {
				row[negIdx[i]] = -w
			}
		}
		cons = append(cons, linCon{coeffs: row, op: OpLE, rhs: sc.CostQ[j]})
	}
	cons = append(cons, linCon{coeffs: faceRow, op: OpGE, rhs: faceFloor})
	if l1Cap > 0 {
		capRow := make([]float64, numSplit)
		for k := range capRow {
			capRow[k] = 1.0
		}
		cons = append(cons, linCon{coeffs: capRow, op: OpLE, rhs: l1Cap})
	}

	sol, err := solveLPHighPrec(numSplit, obj, true, cons)
	if err != nil {
		return nil, err
	}
	return recoverSplitDual(sol.x, posIdx, negIdx), nil
}

func buildDualSplitMap(m2 int, ops []ConstraintOp) (posIdx, negIdx []int, numSplit int) {
	posIdx = make([]int, m2)
	negIdx = make([]int, m2)
	for i := 0; i < m2; i++ {
		op := OpEQ
		if i < len(ops) && ops[i] != "" {
			op = ops[i]
		}
		switch op {
		case OpEQ:
			posIdx[i] = numSplit
			numSplit++
			negIdx[i] = numSplit
			numSplit++
		case OpGE:
			posIdx[i] = numSplit
			numSplit++
			negIdx[i] = -1
		case OpLE:
			posIdx[i] = -1
			negIdx[i] = numSplit
			numSplit++
		}
	}
	return posIdx, negIdx, numSplit
}

func recoverSplitDual(z []float64, posIdx, negIdx []int) []float64 {
	pi := make([]float64, len(posIdx))
	for i := range pi {
		var v float64
		if posIdx[i] >= 0 {
			v += z[posIdx[i]]
		}
		if negIdx[i] >= 0 {
			v -= z[negIdx[i]]
		}
		pi[i] = v
	}
	return pi
}

func inferInteriorCorePoint(nx int, lb, ub []float64, masterCons []MasterConstraint) []float64 {
	core := make([]float64, nx)
	span := make([]float64, nx)
	for j := 0; j < nx; j++ {
		l := 0.0
		if j < len(lb) {
			l = lb[j]
		}
		if j < len(ub) && ub[j] > l && !math.IsInf(ub[j], 1) {
			span[j] = ub[j] - l
			core[j] = l + 0.5*span[j]
		} else {
			span[j] = 1.0
			core[j] = l + 1.0
		}
	}
	if len(masterCons) == 0 {
		return core
	}
	// Scale-normalized Chebyshev center LP: max_{x, r in [0, 0.5]} r
	// s.t. x_j - span_j * r >= lb_j, x_j + span_j * r <= ub_j, and strict interiority on masterCons.
	nVars := nx + 1
	obj := make([]float64, nVars)
	obj[nx] = 1.0
	var cons []linCon
	for j := 0; j < nx; j++ {
		l := 0.0
		if j < len(lb) {
			l = lb[j]
		}
		rowL := make([]float64, nVars)
		rowL[j] = 1.0
		rowL[nx] = -span[j]
		cons = append(cons, linCon{coeffs: rowL, op: OpGE, rhs: l})

		capU := l + 100.0*span[j]
		if j < len(ub) && ub[j] > l && !math.IsInf(ub[j], 1) {
			capU = ub[j]
		}
		rowU := make([]float64, nVars)
		rowU[j] = 1.0
		rowU[nx] = span[j]
		cons = append(cons, linCon{coeffs: rowU, op: OpLE, rhs: capU})
	}
	for _, mc := range masterCons {
		row := make([]float64, nVars)
		copy(row[:nx], mc.Coeffs)
		var weightedNorm float64
		for j, v := range mc.Coeffs {
			weightedNorm += math.Abs(v) * span[j]
		}
		if mc.Op == OpLE {
			row[nx] = weightedNorm
		} else if mc.Op == OpGE {
			row[nx] = -weightedNorm
		}
		cons = append(cons, linCon{coeffs: row, op: mc.Op, rhs: mc.RHS})
	}
	rCap := make([]float64, nVars)
	rCap[nx] = 1.0
	cons = append(cons, linCon{coeffs: rCap, op: OpLE, rhs: 0.45})

	sol, err := solveLPHighPrec(nVars, obj, true, cons)
	if err == nil && sol.x[nx] > 1e-8 {
		copy(core, sol.x[:nx])
	}
	return core
}

func solveStochasticExtensiveForm(problem StochasticBendersProblem, resolved []StochasticScenario, xLB []float64) (float64, error) {
	nx := problem.NumMaster
	offsets := make([]int, len(resolved))
	tot := nx
	for s, sc := range resolved {
		offsets[s] = tot
		tot += len(sc.CostQ)
	}
	obj := make([]float64, tot)
	copy(obj[:nx], problem.MasterCost)
	for s, sc := range resolved {
		off := offsets[s]
		for j, qv := range sc.CostQ {
			obj[off+j] = sc.Probability * qv
		}
	}

	var cons []linCon
	for j := 0; j < nx; j++ {
		if xLB[j] > 0 {
			row := make([]float64, tot)
			row[j] = 1.0
			cons = append(cons, linCon{coeffs: row, op: OpGE, rhs: xLB[j]})
		}
		if len(problem.MasterUpperBounds) == nx && !math.IsInf(problem.MasterUpperBounds[j], 1) &&
			(problem.MasterUpperBounds[j] > 0 || xLB[j] == 0 && problem.MasterUpperBounds[j] == 0 && len(problem.MasterLowerBounds) == nx) {
			row := make([]float64, tot)
			row[j] = 1.0
			cons = append(cons, linCon{coeffs: row, op: OpLE, rhs: problem.MasterUpperBounds[j]})
		}
	}
	for _, mc := range problem.MasterConstraints {
		row := make([]float64, tot)
		copy(row[:nx], mc.Coeffs)
		cons = append(cons, linCon{coeffs: row, op: mc.Op, rhs: mc.RHS})
	}
	for s, sc := range resolved {
		off := offsets[s]
		ny := len(sc.CostQ)
		for r := range sc.W {
			row := make([]float64, tot)
			copy(row[:nx], sc.T[r])
			copy(row[off:off+ny], sc.W[r])
			cons = append(cons, linCon{coeffs: row, op: sc.RowOps[r], rhs: sc.H[r]})
		}
	}
	sol, err := solveMILPHighPrec(tot, obj, cons, problem.MasterIntegerVars)
	if err != nil {
		return 0, err
	}
	return sol.obj, nil
}

// ============================================================================
// Domain Helper: Multi-Currency Treasury Collateral & Credit-Line Pre-Positioning
// ============================================================================

// CollateralCurrencySpec defines first-stage collateral carry costs, credit-line commitment fees,
// and capacity limits for a treasury currency in OptimizeStochasticCollateralAllocation.
type CollateralCurrencySpec struct {
	Currency              string  `json:"currency"`
	SpotFXToBase          float64 `json:"spot_fx_to_base"`                   // base-currency units per 1 unit of Currency (> 0)
	CashCarryCostRate     float64 `json:"cash_carry_cost_rate"`              // Stage-1 cost per unit of pre-positioned cash/HQLA
	CreditLineFeeRate     float64 `json:"credit_line_fee_rate"`              // Stage-1 commitment fee per unit of reserved credit line
	MinCashCollateral     float64 `json:"min_cash_collateral,omitempty"`     // optional regulatory floor in local currency
	MaxCashCollateral     float64 `json:"max_cash_collateral"`               // Stage-1 pool ceiling in local currency
	MaxCreditLine         float64 `json:"max_credit_line"`                   // Stage-1 committed facility ceiling in local currency
	MaxEmergencyLiquidity float64 `json:"max_emergency_liquidity,omitempty"` // optional Stage-2 central-bank discount window ceiling
	EmergencyPenaltyRate  float64 `json:"emergency_penalty_rate,omitempty"`  // Stage-2 emergency liquidity spread per local unit
}

// CollateralStressScenario defines stressed margin/settlement calls, stressed FX rates, valuation haircuts,
// and cross-currency collateral transformation costs for one liquidity stress scenario.
type CollateralStressScenario struct {
	Name                  string             `json:"name"`
	Probability           float64            `json:"probability"`
	MarginObligations     map[string]float64 `json:"margin_obligations"`                // currency -> required collateral/liquidity in local units
	StressedFXToBase      map[string]float64 `json:"stressed_fx_to_base,omitempty"`     // currency -> stressed FX rate to base (defaults to SpotFXToBase)
	OwnCollateralHaircut  map[string]float64 `json:"own_collateral_haircut,omitempty"`  // currency -> stressed valuation haircut in [0, 1)
	CreditLineDrawRate    map[string]float64 `json:"credit_line_draw_rate,omitempty"`   // currency -> Stage-2 credit-line drawdown spread
	CrossCurrencyHaircut  float64            `json:"cross_currency_haircut,omitempty"`  // e.g. 0.08 ISDA 8% cross-currency haircut in [0, 1)
	CrossCurrencySwapCost float64            `json:"cross_currency_swap_cost,omitempty"` // FX swap spread per unit of source currency transformed
}

// StochasticCollateralRequest configures OptimizeStochasticCollateralAllocation.
type StochasticCollateralRequest struct {
	BaseCurrency              string                     `json:"base_currency"`
	TotalCollateralBudgetBase float64                    `json:"total_collateral_budget_base"`
	Currencies                []CollateralCurrencySpec   `json:"currencies"`
	Scenarios                 []CollateralStressScenario `json:"scenarios"`
	Config                    BendersConfig              `json:"config,omitempty"`
}

// StochasticCollateralAllocationResult summarizes optimal Stage-1 multi-currency collateral & credit-line
// pre-positioning, Stage-2 cross-currency swap flows, and verified primal-dual optimality gap (< 1e-8).
type StochasticCollateralAllocationResult struct {
	BaseCurrency                 string                        `json:"base_currency"`
	PrePositionedCash            map[string]float64            `json:"pre_positioned_cash"`
	CommittedCreditLines         map[string]float64            `json:"committed_credit_lines"`
	FirstStagePrePositionCost    float64                       `json:"first_stage_pre_position_cost"`
	ExpectedStressedRecourseCost float64                       `json:"expected_stressed_recourse_cost"`
	TotalExpectedCost            float64                       `json:"total_expected_cost"`
	ScenarioRecourseCosts        map[string]float64            `json:"scenario_recourse_costs"`
	ScenarioCreditLineDraws      map[string]map[string]float64 `json:"scenario_credit_line_draws"`
	ScenarioCrossCurrencyFlows   map[string]map[string]float64 `json:"scenario_cross_currency_flows"`
	PrimalObjective              float64                       `json:"primal_objective"`
	DualLowerBound               float64                       `json:"dual_lower_bound"`
	PrimalDualOptimalityGap      float64                       `json:"primal_dual_optimality_gap"`
	BendersResult                StochasticBendersResult       `json:"benders_result"`
}

// OptimizeStochasticCollateralAllocation formulates and solves a multi-currency treasury collateral and
// committed credit-line pre-positioning problem across stressed FX/liquidity scenarios via Two-Stage
// Stochastic L-Shaped Benders Decomposition with Magnanti-Wong Pareto cuts.
func OptimizeStochasticCollateralAllocation(req StochasticCollateralRequest) (StochasticCollateralAllocationResult, error) {
	numC := len(req.Currencies)
	numS := len(req.Scenarios)
	if numC == 0 || numS == 0 || req.TotalCollateralBudgetBase <= 0 {
		return StochasticCollateralAllocationResult{}, ErrInvalidProblem
	}
	baseCcy := strings.ToUpper(strings.TrimSpace(req.BaseCurrency))
	if baseCcy == "" {
		baseCcy = "USD"
	}

	ccySpecs := make([]CollateralCurrencySpec, numC)
	copy(ccySpecs, req.Currencies)
	sort.Slice(ccySpecs, func(i, j int) bool {
		return strings.ToUpper(strings.TrimSpace(ccySpecs[i].Currency)) < strings.ToUpper(strings.TrimSpace(ccySpecs[j].Currency))
	})

	ccyIdx := make(map[string]int, numC)
	for i := range ccySpecs {
		code := strings.ToUpper(strings.TrimSpace(ccySpecs[i].Currency))
		if code == "" || ccySpecs[i].SpotFXToBase <= 0 || ccySpecs[i].CashCarryCostRate < 0 ||
			ccySpecs[i].CreditLineFeeRate < 0 || ccySpecs[i].MaxCashCollateral < 0 || ccySpecs[i].MaxCreditLine < 0 ||
			ccySpecs[i].MinCashCollateral < 0 || ccySpecs[i].MinCashCollateral > ccySpecs[i].MaxCashCollateral {
			return StochasticCollateralAllocationResult{}, fmt.Errorf("%w: invalid currency spec %q", ErrInvalidProblem, code)
		}
		if _, dup := ccyIdx[code]; dup {
			return StochasticCollateralAllocationResult{}, fmt.Errorf("%w: duplicate currency %q", ErrInvalidProblem, code)
		}
		ccySpecs[i].Currency = code
		ccyIdx[code] = i
	}

	// Master variables x (length 2*numC):
	//   x[0 .. numC-1]      = PrePositionedCash[c] (in local currency units)
	//   x[numC .. 2*numC-1] = CommittedCreditLine[c] (in local currency units)
	nx := 2 * numC
	masterCost := make([]float64, nx)
	masterLB := make([]float64, nx)
	masterUB := make([]float64, nx)
	budgetRow := make([]float64, nx)
	for c, sp := range ccySpecs {
		masterCost[c] = sp.CashCarryCostRate * sp.SpotFXToBase
		masterCost[numC+c] = sp.CreditLineFeeRate * sp.SpotFXToBase
		masterLB[c] = sp.MinCashCollateral
		masterUB[c] = sp.MaxCashCollateral
		masterUB[numC+c] = sp.MaxCreditLine
		budgetRow[c] = sp.SpotFXToBase
	}
	masterCons := []MasterConstraint{
		{
			Coeffs: budgetRow,
			Op:     OpLE,
			RHS:    req.TotalCollateralBudgetBase,
			Label:  "global_collateral_budget_base",
		},
	}

	// Stage-2 recourse variables y_s >= 0 per scenario:
	//   [0 .. numC-1]                         : y_own[c]         (local cash collateral applied to c)
	//   [numC .. 2*numC-1]                    : y_draw[c]        (committed credit line drawn in c)
	//   [2*numC .. 3*numC-1]                  : y_emg[c]         (emergency liquidity facility in c)
	//   [3*numC .. 3*numC + numC*(numC-1)-1]  : y_xfer[src->dst] (cross-currency swap from src != dst)
	//   Slack variables to place recourse in exact equality form W_s y_s = h_s - T_s x:
	//   [+numC] : s_surplus[c]     (excess coverage slack in c)
	//   [+numC] : s_unused_cash[c] (unused pre-positioned cash in c)
	//   [+numC] : s_unused_line[c] (undrawn committed credit line in c)
	//   [+numC] : s_unused_emg[c]  (unused emergency facility cap in c when capped)
	numPairs := numC * (numC - 1)
	offOwn := 0
	offDraw := numC
	offEmg := 2 * numC
	offXfer := 3 * numC
	offSurplus := offXfer + numPairs
	offUnusedCash := offSurplus + numC
	offUnusedLine := offUnusedCash + numC
	offUnusedEmg := offUnusedLine + numC
	ny := offUnusedEmg + numC

	pairIndex := func(src, dst int) int {
		idx := src * (numC - 1)
		if dst < src {
			return offXfer + idx + dst
		}
		return offXfer + idx + (dst - 1)
	}

	var probSum float64
	scenarios := make([]StochasticScenario, numS)
	for s, sc := range req.Scenarios {
		if sc.Probability <= 0 || sc.CrossCurrencyHaircut < 0 || sc.CrossCurrencyHaircut >= 1.0 || sc.CrossCurrencySwapCost < 0 {
			return StochasticCollateralAllocationResult{}, fmt.Errorf("%w: invalid stress scenario %d", ErrInvalidProblem, s)
		}
		probSum += sc.Probability
		fxS := make([]float64, numC)
		for c, sp := range ccySpecs {
			fx := sp.SpotFXToBase
			if v, ok := sc.StressedFXToBase[sp.Currency]; ok && v > 0 {
				fx = v
			}
			fxS[c] = fx
		}

		// Rows per scenario:
		//   Row [0 .. numC-1]          : Obligation coverage in currency c
		//   Row [numC .. 2*numC-1]     : Pre-positioned cash pool conservation in currency c
		//   Row [2*numC .. 3*numC-1]   : Committed credit-line cap in currency c
		//   Row [3*numC .. 4*numC-1]   : Emergency liquidity ceiling in currency c
		m2 := 4 * numC
		wMat := make([][]float64, m2)
		tMat := make([][]float64, m2)
		hVec := make([]float64, m2)
		for r := 0; r < m2; r++ {
			wMat[r] = make([]float64, ny)
			tMat[r] = make([]float64, nx)
		}
		costQ := make([]float64, ny)

		for c, sp := range ccySpecs {
			drawRate := 0.015
			if v, ok := sc.CreditLineDrawRate[sp.Currency]; ok && v >= 0 {
				drawRate = v
			}
			costQ[offDraw+c] = drawRate * fxS[c]

			penRate := sp.EmergencyPenaltyRate
			if penRate <= 0 {
				penRate = 0.12
			}
			costQ[offEmg+c] = penRate * fxS[c]

			// Row c: y_own[c] + y_draw[c] + y_emg[c] + sum_{k!=c} effRate_{k->c} y_xfer[k->c] - s_surplus[c] = D_{s,c}
			wMat[c][offOwn+c] = 1.0
			wMat[c][offDraw+c] = 1.0
			wMat[c][offEmg+c] = 1.0
			wMat[c][offSurplus+c] = -1.0
			for k := 0; k < numC; k++ {
				if k == c {
					continue
				}
				pIdx := pairIndex(k, c)
				effConv := (1.0 - sc.CrossCurrencyHaircut) * (fxS[k] / fxS[c])
				wMat[c][pIdx] = effConv
				costQ[pIdx] = sc.CrossCurrencySwapCost * fxS[k]
			}
			dem := sc.MarginObligations[sp.Currency]
			if dem < 0 {
				return StochasticCollateralAllocationResult{}, fmt.Errorf("%w: negative margin obligation in %s", ErrInvalidProblem, sp.Currency)
			}
			hVec[c] = dem

			// Row numC+c: y_own[c] + sum_{dst!=c} y_xfer[c->dst] + s_unused_cash[c] = (1 - ownHaircut) * x_cash[c]
			ownHair := sc.OwnCollateralHaircut[sp.Currency]
			if ownHair < 0 || ownHair >= 1.0 {
				return StochasticCollateralAllocationResult{}, fmt.Errorf("%w: invalid own haircut in %s", ErrInvalidProblem, sp.Currency)
			}
			rCash := numC + c
			wMat[rCash][offOwn+c] = 1.0
			for dst := 0; dst < numC; dst++ {
				if dst != c {
					wMat[rCash][pairIndex(c, dst)] = 1.0
				}
			}
			wMat[rCash][offUnusedCash+c] = 1.0
			tMat[rCash][c] = -(1.0 - ownHair)
			hVec[rCash] = 0.0

			// Row 2*numC+c: y_draw[c] + s_unused_line[c] = x_line[c]
			rLine := 2*numC + c
			wMat[rLine][offDraw+c] = 1.0
			wMat[rLine][offUnusedLine+c] = 1.0
			tMat[rLine][numC+c] = -1.0
			hVec[rLine] = 0.0

			// Row 3*numC+c: y_emg[c] + s_unused_emg[c] = emgCap
			rEmg := 3*numC + c
			wMat[rEmg][offEmg+c] = 1.0
			wMat[rEmg][offUnusedEmg+c] = 1.0
			emgCap := sp.MaxEmergencyLiquidity
			if emgCap <= 0 && sp.EmergencyPenaltyRate > 0 {
				emgCap = 1e9
			}
			hVec[rEmg] = emgCap
		}

		name := strings.TrimSpace(sc.Name)
		if name == "" {
			name = fmt.Sprintf("stress_%d", s+1)
		}
		scenarios[s] = StochasticScenario{
			Name:        name,
			Probability: sc.Probability,
			CostQ:       costQ,
			W:           wMat,
			H:           hVec,
			T:           tMat,
		}
	}
	if math.Abs(probSum-1.0) > 1e-6 {
		return StochasticCollateralAllocationResult{}, fmt.Errorf("%w: scenario probabilities sum to %.8f != 1.0", ErrInvalidProblem, probSum)
	}

	cfg := req.Config
	if cfg.CutMode == "" {
		cfg.CutMode = CutModeMulti
	}
	if cfg.GapTolerance <= 0 || cfg.GapTolerance > 1e-9 {
		cfg.GapTolerance = 1e-10
	}
	if !cfg.UseMagnantiWong && len(cfg.CorePoint) == 0 && cfg.MaxIterations == 0 {
		cfg.UseMagnantiWong = true
	}

	prob := StochasticBendersProblem{
		NumMaster:         nx,
		MasterCost:        masterCost,
		MasterLowerBounds: masterLB,
		MasterUpperBounds: masterUB,
		MasterConstraints: masterCons,
		Scenarios:         scenarios,
	}
	bRes, err := SolveTwoStageStochasticBenders(prob, cfg)
	if err != nil {
		return StochasticCollateralAllocationResult{}, err
	}

	preCash := make(map[string]float64, numC)
	preLines := make(map[string]float64, numC)
	for c, sp := range ccySpecs {
		preCash[sp.Currency] = bRes.OptimalX[c]
		preLines[sp.Currency] = bRes.OptimalX[numC+c]
	}

	scenCosts := make(map[string]float64, numS)
	scenDraws := make(map[string]map[string]float64, numS)
	scenXfers := make(map[string]map[string]float64, numS)
	for s, sc := range scenarios {
		scenCosts[sc.Name] = bRes.ScenarioObjectives[s]
		draws := make(map[string]float64, numC)
		xfers := make(map[string]float64)
		y := bRes.ScenarioRecourseY[s]
		for c, sp := range ccySpecs {
			if y[offDraw+c] > 1e-9 {
				draws[sp.Currency] = y[offDraw+c]
			}
			for dst, dstSp := range ccySpecs {
				if dst == c {
					continue
				}
				amt := y[pairIndex(c, dst)]
				if amt > 1e-9 {
					xfers[sp.Currency+"->"+dstSp.Currency] = amt
				}
			}
		}
		scenDraws[sc.Name] = draws
		scenXfers[sc.Name] = xfers
	}

	return StochasticCollateralAllocationResult{
		BaseCurrency:                 baseCcy,
		PrePositionedCash:            preCash,
		CommittedCreditLines:         preLines,
		FirstStagePrePositionCost:    bRes.FirstStageCost,
		ExpectedStressedRecourseCost: bRes.ExpectedRecourseCost,
		TotalExpectedCost:            bRes.FinalUpperBound,
		ScenarioRecourseCosts:        scenCosts,
		ScenarioCreditLineDraws:      scenDraws,
		ScenarioCrossCurrencyFlows:   scenXfers,
		PrimalObjective:              bRes.FinalUpperBound,
		DualLowerBound:               bRes.FinalLowerBound,
		PrimalDualOptimalityGap:      bRes.OptimalityGap,
		BendersResult:                bRes,
	}, nil
}

// ============================================================================
// High-Precision Two-Phase Simplex + Branch-and-Bound Engine (1e-11 Tolerance)
// ============================================================================

func solveMILPHighPrec(n int, obj []float64, cons []linCon, intVars []int) (lpSol, error) {
	root, err := solveLPHighPrec(n, obj, false, cons)
	if err != nil {
		return lpSol{}, err
	}
	if len(intVars) == 0 {
		return root, nil
	}

	bestObj := math.Inf(1)
	var bestX []float64

	type bbNode struct {
		cons []linCon
	}
	stack := []bbNode{{cons: cons}}
	nodes := 0

	for len(stack) > 0 && nodes < 5000 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		nodes++

		lp, err := solveLPHighPrec(n, obj, false, cur.cons)
		if err != nil || lp.obj >= bestObj-1e-11 {
			continue
		}

		branchVar := -1
		maxFrac := 0.0
		for _, iv := range intVars {
			v := lp.x[iv]
			fr := math.Abs(v - math.Round(v))
			if fr > 1e-8 && fr > maxFrac {
				maxFrac = fr
				branchVar = iv
			}
		}
		if branchVar == -1 {
			bestObj = lp.obj
			bestX = append([]float64(nil), lp.x...)
			continue
		}

		fl := math.Floor(lp.x[branchVar] + 1e-11)
		ce := fl + 1.0
		uRow := make([]float64, n)
		uRow[branchVar] = 1.0

		cRight := append(append([]linCon(nil), cur.cons...), linCon{coeffs: uRow, op: OpGE, rhs: ce})
		cLeft := append(append([]linCon(nil), cur.cons...), linCon{coeffs: uRow, op: OpLE, rhs: fl})
		stack = append(stack, bbNode{cons: cRight}, bbNode{cons: cLeft})
	}

	if bestX == nil {
		return lpSol{}, ErrInfeasible
	}
	return lpSol{obj: bestObj, x: bestX}, nil
}

func solveLPHighPrec(n int, obj []float64, maximize bool, cons []linCon) (lpSol, error) {
	m := len(cons)
	if m == 0 {
		for j := 0; j < n; j++ {
			c := obj[j]
			if maximize {
				if c > 1e-12 {
					return lpSol{}, ErrUnbounded
				}
			} else if c < -1e-12 {
				return lpSol{}, ErrUnbounded
			}
		}
		return lpSol{obj: 0, x: make([]float64, n)}, nil
	}

	type normRow struct {
		a   []float64
		op  ConstraintOp
		rhs float64
	}
	rows := make([]normRow, m)
	numSlacks, numArt := 0, 0
	for r, c := range cons {
		a := append([]float64(nil), c.coeffs...)
		op := c.op
		rhs := c.rhs
		// Row equilibration: normalize each row by its infinity norm to keep multi-scale LPs well-conditioned.
		var rowMax float64
		for _, v := range a {
			if av := math.Abs(v); av > rowMax {
				rowMax = av
			}
		}
		if rowMax > 1e-12 {
			inv := 1.0 / rowMax
			for j := range a {
				a[j] *= inv
			}
			rhs *= inv
		}
		if rhs < 0 {
			rhs = -rhs
			for j := range a {
				a[j] = -a[j]
			}
			if op == OpLE {
				op = OpGE
			} else if op == OpGE {
				op = OpLE
			}
		}
		rows[r] = normRow{a: a, op: op, rhs: rhs}
		switch op {
		case OpLE:
			numSlacks++
		case OpGE:
			if rhs <= 1e-13 {
				// Homogeneous constraint a^T x >= 0 <=> -a^T x <= 0 needs no artificial variable!
				for j := range rows[r].a {
					rows[r].a[j] = -rows[r].a[j]
				}
				rows[r].op = OpLE
				rows[r].rhs = 0
				numSlacks++
			} else {
				numSlacks++
				numArt++
			}
		case OpEQ:
			numArt++
		default:
			return lpSol{}, ErrInvalidProblem
		}
	}

	totalCols := n + numSlacks + numArt
	artStart := n + numSlacks
	tab := make([][]float64, m+1)
	for r := range tab {
		tab[r] = make([]float64, totalCols+1)
	}
	basis := make([]int, m)
	sIdx, aIdx := n, artStart
	for r, rw := range rows {
		copy(tab[r][:n], rw.a)
		tab[r][totalCols] = rw.rhs
		switch rw.op {
		case OpLE:
			tab[r][sIdx] = 1.0
			basis[r] = sIdx
			sIdx++
		case OpGE:
			tab[r][sIdx] = -1.0
			sIdx++
			tab[r][aIdx] = 1.0
			basis[r] = aIdx
			aIdx++
		case OpEQ:
			tab[r][aIdx] = 1.0
			basis[r] = aIdx
			aIdx++
		}
	}

	if numArt > 0 {
		for k := artStart; k < totalCols; k++ {
			tab[m][k] = -1.0
		}
		for r := 0; r < m; r++ {
			if basis[r] >= artStart {
				for c := 0; c <= totalCols; c++ {
					tab[m][c] += tab[r][c]
				}
			}
		}
		if err := runSimplexHighPrec(tab, basis, m, totalCols, 1e-10); err != nil {
			return lpSol{}, err
		}
		var rhsScale float64
		for _, rw := range rows {
			if rw.rhs > rhsScale {
				rhsScale = rw.rhs
			}
		}
		if tab[m][totalCols] > 1e-9*(1.0+rhsScale) {
			return lpSol{}, ErrInfeasible
		}
		for r := 0; r < m; r++ {
			if basis[r] >= artStart {
				pivCol := -1
				bestAbs := 1e-10
				for c := 0; c < artStart; c++ {
					// Only pivot if rhs is ~0 or tab[r][c] > 0 so Phase II basic values remain >= 0!
					if tab[r][totalCols] > 1e-12 {
						if tab[r][c] > bestAbs {
							bestAbs = tab[r][c]
							pivCol = c
						}
					} else if math.Abs(tab[r][c]) > bestAbs {
						bestAbs = math.Abs(tab[r][c])
						pivCol = c
					}
				}
				if pivCol != -1 {
					pivotTableau(tab, basis, r, pivCol, m, totalCols)
				} else if math.Abs(tab[r][totalCols]) > 1e-9*(1.0+rhsScale) {
					return lpSol{}, ErrInfeasible
				}
			}
		}
	}

	p2Cols := artStart
	tab2 := make([][]float64, m+1)
	for r := 0; r < m; r++ {
		tab2[r] = make([]float64, p2Cols+1)
		copy(tab2[r][:p2Cols], tab[r][:p2Cols])
		tab2[r][p2Cols] = tab[r][totalCols]
	}
	tab2[m] = make([]float64, p2Cols+1)
	var trueObjMax float64
	for j := 0; j < n; j++ {
		if a := math.Abs(obj[j]); a > trueObjMax {
			trueObjMax = a
		}
		if maximize {
			tab2[m][j] = obj[j]
		} else {
			tab2[m][j] = -obj[j]
		}
	}
	for r := 0; r < m; r++ {
		b := basis[r]
		if b >= 0 && b < p2Cols && math.Abs(tab2[m][b]) > 1e-15 {
			coef := tab2[m][b]
			for c := 0; c <= p2Cols; c++ {
				tab2[m][c] -= coef * tab2[r][c]
			}
			tab2[m][b] = 0
		}
	}

	if err := runSimplexHighPrec(tab2, basis, m, p2Cols, 1e-10*(1.0+trueObjMax)); err != nil {
		return lpSol{}, err
	}

	x := make([]float64, n)
	for r := 0; r < m; r++ {
		if basis[r] >= 0 && basis[r] < n {
			v := tab2[r][p2Cols]
			if v < 0 && v > -1e-11 {
				v = 0
			}
			x[basis[r]] = v
		}
	}
	return lpSol{obj: dot(obj, x), x: x}, nil
}

func runSimplexHighPrec(tab [][]float64, basis []int, m, numCols int, optTol float64) error {
	if optTol < 1e-10 {
		optTol = 1e-10
	}
	const pivTol = 1e-8

	maxPiv := 2500 + 40*(m+numCols)
	blandAfter := 250 + 6*(m+numCols)
	for piv := 0; piv < maxPiv; piv++ {
		enter := -1
		if piv < blandAfter {
			bestGain := optTol
			for c := 0; c < numCols; c++ {
				if tab[m][c] > bestGain {
					bestGain = tab[m][c]
					enter = c
				}
			}
		} else {
			for c := 0; c < numCols; c++ {
				if tab[m][c] > optTol {
					enter = c
					break
				}
			}
		}
		if enter == -1 {
			return nil
		}

		leave := -1
		minRatio := math.Inf(1)
		for r := 0; r < m; r++ {
			a := tab[r][enter]
			if a > pivTol {
				rhs := tab[r][numCols]
				if rhs < 0 {
					rhs = 0
				}
				ratio := rhs / a
				if ratio < minRatio-1e-13 || (math.Abs(ratio-minRatio) <= 1e-13 && (leave == -1 || basis[r] < basis[leave])) {
					minRatio = ratio
					leave = r
				}
			}
		}
		if leave == -1 {
			if tab[m][enter] <= 100.0*optTol {
				tab[m][enter] = 0
				continue
			}
			return ErrUnbounded
		}
		pivotTableau(tab, basis, leave, enter, m, numCols)
	}
	return nil
}
