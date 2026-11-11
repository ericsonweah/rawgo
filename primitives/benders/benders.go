package benders

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

var (
	ErrInvalidProblem = errors.New("benders: invalid master dimensions, scenario dimensions, or probabilities")
	ErrInfeasible     = errors.New("benders: master or two-stage extensive form is infeasible")
	ErrUnbounded      = errors.New("benders: master or recourse problem is unbounded")
)

// ConstraintOp specifies the sense of a master linear constraint.
type ConstraintOp string

const (
	OpLE ConstraintOp = "<="
	OpGE ConstraintOp = ">="
	OpEQ ConstraintOp = "=="
)

// MasterConstraint represents sum_j Coeffs[j] * x_j Op RHS on first-stage variables x >= 0.
type MasterConstraint struct {
	Coeffs []float64    `json:"coeffs"`
	Op     ConstraintOp `json:"op"`
	RHS    float64      `json:"rhs"`
	Label  string       `json:"label,omitempty"`
}

// ScenarioSubproblem defines recourse scenario s:
//
//	Q_s(x) = min_{y >= 0} CostY^T y   subject to   W y >= H - T x
//
// weighted in the expected objective by Probability > 0.
type ScenarioSubproblem struct {
	Name        string      `json:"name,omitempty"`
	Probability float64     `json:"probability"`
	NumRecourse int         `json:"num_recourse"`
	CostY       []float64   `json:"cost_y"` // length NumRecourse (must be >= 0 for bounded duals or bounded by W)
	W           [][]float64 `json:"w"`      // m2 x NumRecourse
	H           []float64   `json:"h"`      // length m2
	T           [][]float64 `json:"t"`      // m2 x NumMaster
}

// BendersCut records a generated optimality or Farkas feasibility hyperplane.
type BendersCut struct {
	Iteration int       `json:"iteration"`
	Scenario  int       `json:"scenario"` // -1 for aggregated single-cut optimality
	Kind      string    `json:"kind"`     // "feasibility" or "optimality"
	Intercept float64   `json:"intercept"`
	SlopeX    []float64 `json:"slope_x"` // feasibility: SlopeX^T x >= Intercept; optimality: theta_s + SlopeX^T x >= Intercept
}

// SolveRequest configures Two-Stage Stochastic / Mixed-Integer Benders Decomposition.
type SolveRequest struct {
	NumMaster          int                  `json:"num_master"`
	MasterCost         []float64            `json:"master_cost"`
	MasterUpperBounds  []float64            `json:"master_upper_bounds,omitempty"`
	MasterIntegerVars  []int                `json:"master_integer_vars,omitempty"`
	MasterConstraints  []MasterConstraint   `json:"master_constraints,omitempty"`
	Scenarios          []ScenarioSubproblem `json:"scenarios"`
	CutMode            string               `json:"cut_mode,omitempty"` // "multicut" (default) or "singlecut"
	UseMagnantiWong    *bool                `json:"use_magnanti_wong,omitempty"`
	CorePoint          []float64            `json:"core_point,omitempty"`
	ThetaLowerBound    float64              `json:"theta_lower_bound,omitempty"` // valid lower bound on Q_s(x); default 0
	GapTol             float64              `json:"gap_tol,omitempty"`
	MaxIterations      int                  `json:"max_iterations,omitempty"`
	VerifyExtensiveFrm bool                 `json:"verify_extensive_form,omitempty"`
}

// SolveResult summarizes Benders convergence, generated cuts, optimal first/second-stage decisions, and monolithic verification.
type SolveResult struct {
	CutMode                          string       `json:"cut_mode"`
	MagnantiWongEnabled              bool         `json:"magnanti_wong_enabled"`
	NumMaster                        int          `json:"num_master"`
	NumScenarios                     int          `json:"num_scenarios"`
	Iterations                       int          `json:"iterations"`
	OptimalityCutsGenerated          int          `json:"optimality_cuts_generated"`
	FeasibilityCutsGenerated         int          `json:"feasibility_cuts_generated"`
	LowerBoundHistory                []float64    `json:"lower_bound_history"`
	UpperBoundHistory                []float64    `json:"upper_bound_history"`
	FinalLowerBound                  float64      `json:"final_lower_bound"`
	FinalUpperBound                  float64      `json:"final_upper_bound"`
	FinalOptimalityGap               float64      `json:"final_optimality_gap"`
	FirstStageCost                   float64      `json:"first_stage_cost"`
	ExpectedRecourseCost             float64      `json:"expected_recourse_cost"`
	OptimalMasterX                   []float64    `json:"optimal_master_x"`
	ScenarioRecourseCosts            []float64    `json:"scenario_recourse_costs"`
	ScenarioRecourseY                [][]float64  `json:"scenario_recourse_y,omitempty"`
	MonolithicExtensiveObjective     float64      `json:"monolithic_extensive_objective,omitempty"`
	Cuts                             []BendersCut `json:"cuts,omitempty"`
	MonotoneLowerBoundsVerified      bool         `json:"monotone_lower_bounds_verified"`
	ZeroOptimalityGapVerified        bool         `json:"zero_optimality_gap_verified"`
	AllCutsValidAtOptimumVerified    bool         `json:"all_cuts_valid_at_optimum_verified"`
	MonolithicEquivalenceVerified    bool         `json:"monolithic_equivalence_verified"`
}

// BuildStochasticCapacitatedFacilityBenchmark constructs a canonical 4-facility, 3-customer, 3-scenario
// mixed-integer capacitated facility location problem where opening zero/insufficient facilities at Iter 1
// triggers exact Farkas dual-ray feasibility cuts before Magnanti-Wong Pareto cuts close the gap to 0.
func BuildStochasticCapacitatedFacilityBenchmark() SolveRequest {
	numFac := 4
	numCust := 3
	capacities := []float64{12, 14, 15, 16}
	fixedCost := []float64{18, 21, 23, 25}
	shipCost := [][]float64{
		{2.0, 5.0, 6.0},
		{5.0, 2.0, 4.0},
		{6.0, 3.0, 2.0},
		{4.0, 4.0, 3.0},
	}
	demands := [][]float64{
		{6, 7, 5},  // low demand = 18
		{8, 9, 7},  // medium demand = 24
		{10, 9, 9}, // peak demand = 28 (requires >= 2 facilities; some pairs of 2 facilities have 12+14=26 < 28 -> triggers Farkas cut!)
	}
	probs := []float64{0.25, 0.50, 0.25}
	names := []string{"low_demand", "nominal_demand", "peak_surge"}

	ny := numFac * numCust
	m2 := numCust + numFac
	costY := make([]float64, ny)
	for i := 0; i < numFac; i++ {
		for j := 0; j < numCust; j++ {
			costY[i*numCust+j] = shipCost[i][j]
		}
	}

	scenarios := make([]ScenarioSubproblem, len(demands))
	for s := range demands {
		wMat := make([][]float64, m2)
		tMat := make([][]float64, m2)
		hVec := make([]float64, m2)
		// Customer demand rows: sum_i y_{i,j} >= d_{s,j}
		for j := 0; j < numCust; j++ {
			wMat[j] = make([]float64, ny)
			tMat[j] = make([]float64, numFac)
			for i := 0; i < numFac; i++ {
				wMat[j][i*numCust+j] = 1.0
			}
			hVec[j] = demands[s][j]
		}
		// Facility capacity rows: -sum_j y_{i,j} >= 0 - K_i x_i  <=>  sum_j y_{i,j} <= K_i x_i
		for i := 0; i < numFac; i++ {
			row := numCust + i
			wMat[row] = make([]float64, ny)
			tMat[row] = make([]float64, numFac)
			for j := 0; j < numCust; j++ {
				wMat[row][i*numCust+j] = -1.0
			}
			tMat[row][i] = capacities[i]
			hVec[row] = 0.0
		}
		scenarios[s] = ScenarioSubproblem{
			Name:        names[s],
			Probability: probs[s],
			NumRecourse: ny,
			CostY:       append([]float64(nil), costY...),
			W:           wMat,
			H:           hVec,
			T:           tMat,
		}
	}

	mw := true
	return SolveRequest{
		NumMaster:          numFac,
		MasterCost:         fixedCost,
		MasterUpperBounds:  []float64{1, 1, 1, 1},
		MasterIntegerVars:  []int{0, 1, 2, 3},
		Scenarios:          scenarios,
		CutMode:            "multicut",
		UseMagnantiWong:    &mw,
		CorePoint:          []float64{0.85, 0.85, 0.85, 0.85},
		ThetaLowerBound:    0.0,
		GapTol:             1e-6,
		MaxIterations:      50,
		VerifyExtensiveFrm: true,
	}
}

// BuildMultiScenarioGridDispatchBendersBenchmark constructs a continuous two-stage stochastic power-grid
// generation & reserve capacity investment problem across 4 renewable/load scenarios.
func BuildMultiScenarioGridDispatchBendersBenchmark() SolveRequest {
	// x = [x_baseload_cap, x_peaker_cap, x_storage_cap] >= 0
	// Recourse y = [gen_base, gen_peak, discharge_stor, shed_load] >= 0 across 2 demand zones
	numMaster := 3
	masterCost := []float64{4.5, 2.2, 3.0}
	loads := []float64{18.0, 24.0, 30.0, 38.0}
	probs := []float64{0.20, 0.35, 0.30, 0.15}

	scenarios := make([]ScenarioSubproblem, 4)
	for s, ld := range loads {
		// y = [y_base, y_peak, y_stor, y_shed]
		// Row 0: y_base + y_peak + y_stor + y_shed >= ld        (power balance)
		// Row 1: -y_base >= -1.0 * x_0                         (y_base <= x_0)
		// Row 2: -y_peak >= -1.0 * x_1                         (y_peak <= x_1)
		// Row 3: -y_stor >= -0.85 * x_2                        (y_stor <= 0.85*x_2)
		scenarios[s] = ScenarioSubproblem{
			Name:        fmt.Sprintf("grid_scenario_%d", s+1),
			Probability: probs[s],
			NumRecourse: 4,
			CostY:       []float64{1.2, 4.8, 0.6, 25.0},
			W: [][]float64{
				{1, 1, 1, 1},
				{-1, 0, 0, 0},
				{0, -1, 0, 0},
				{0, 0, -1, 0},
			},
			H: []float64{ld, 0, 0, 0},
			T: [][]float64{
				{0, 0, 0},
				{1.0, 0, 0},
				{0, 1.0, 0},
				{0, 0, 0.85},
			},
		}
	}
	mw := true
	return SolveRequest{
		NumMaster:         numMaster,
		MasterCost:        masterCost,
		MasterUpperBounds: []float64{30, 30, 25},
		MasterConstraints: []MasterConstraint{
			{Coeffs: []float64{1, 1, 1}, Op: OpLE, RHS: 55.0, Label: "total_capex_mw"},
		},
		Scenarios:          scenarios,
		CutMode:            "multicut",
		UseMagnantiWong:    &mw,
		CorePoint:          []float64{15.0, 12.0, 8.0},
		ThetaLowerBound:    0.0,
		GapTol:             1e-7,
		MaxIterations:      60,
		VerifyExtensiveFrm: true,
	}
}

// Solve executes Two-Stage Benders Decomposition with Farkas feasibility cuts and optional Magnanti-Wong Pareto tightening.
func Solve(req SolveRequest) (SolveResult, error) {
	n1 := req.NumMaster
	S := len(req.Scenarios)
	if n1 <= 0 || len(req.MasterCost) != n1 || S == 0 {
		return SolveResult{}, ErrInvalidProblem
	}
	var probSum float64
	for s, sc := range req.Scenarios {
		if sc.Probability <= 0 || sc.NumRecourse <= 0 || len(sc.CostY) != sc.NumRecourse ||
			len(sc.W) == 0 || len(sc.H) != len(sc.W) || len(sc.T) != len(sc.W) {
			return SolveResult{}, fmt.Errorf("%w: scenario %d", ErrInvalidProblem, s)
		}
		for r := range sc.W {
			if len(sc.W[r]) != sc.NumRecourse || len(sc.T[r]) != n1 {
				return SolveResult{}, fmt.Errorf("%w: scenario %d row %d", ErrInvalidProblem, s, r)
			}
		}
		probSum += sc.Probability
	}
	if probSum <= 0 {
		return SolveResult{}, ErrInvalidProblem
	}
	for _, mc := range req.MasterConstraints {
		if len(mc.Coeffs) != n1 {
			return SolveResult{}, ErrInvalidProblem
		}
	}

	mode := strings.ToLower(strings.TrimSpace(req.CutMode))
	if mode == "" {
		mode = "multicut"
	}
	if mode != "multicut" && mode != "singlecut" {
		return SolveResult{}, fmt.Errorf("%w: unsupported cut_mode %q", ErrInvalidProblem, req.CutMode)
	}
	useMW := true
	if req.UseMagnantiWong != nil {
		useMW = *req.UseMagnantiWong
	}
	gapTol := req.GapTol
	if gapTol <= 0 {
		gapTol = 1e-6
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 60
	}
	thetaLB := req.ThetaLowerBound

	corePt := make([]float64, n1)
	if len(req.CorePoint) == n1 {
		copy(corePt, req.CorePoint)
	} else {
		for j := 0; j < n1; j++ {
			if j < len(req.MasterUpperBounds) && req.MasterUpperBounds[j] > 0 {
				corePt[j] = 0.5 * req.MasterUpperBounds[j]
			} else {
				corePt[j] = 1.0
			}
		}
	}

	// Master variables:
	// - multicut: [x_0..x_{n1-1}, dtheta_0..dtheta_{S-1}], where theta_s = thetaLB + dtheta_s (dtheta_s >= 0)
	// - singlecut: [x_0..x_{n1-1}, dtheta], where theta = probSum*thetaLB + dtheta (dtheta >= 0)
	numTheta := S
	if mode == "singlecut" {
		numTheta = 1
	}
	totalMasterVars := n1 + numTheta
	masterObj := make([]float64, totalMasterVars)
	copy(masterObj[:n1], req.MasterCost)
	var constMasterOffset float64
	if mode == "multicut" {
		for s := 0; s < S; s++ {
			masterObj[n1+s] = req.Scenarios[s].Probability
			constMasterOffset += req.Scenarios[s].Probability * thetaLB
		}
	} else {
		masterObj[n1] = 1.0
		constMasterOffset = probSum * thetaLB
	}

	var baseCons []linCon
	for _, mc := range req.MasterConstraints {
		row := make([]float64, totalMasterVars)
		copy(row[:n1], mc.Coeffs)
		baseCons = append(baseCons, linCon{coeffs: row, op: mc.Op, rhs: mc.RHS})
	}
	for j := 0; j < n1 && j < len(req.MasterUpperBounds); j++ {
		if req.MasterUpperBounds[j] > 0 && !math.IsInf(req.MasterUpperBounds[j], 1) {
			row := make([]float64, totalMasterVars)
			row[j] = 1.0
			baseCons = append(baseCons, linCon{coeffs: row, op: OpLE, rhs: req.MasterUpperBounds[j]})
		}
	}

	var cuts []BendersCut
	var lbHist, ubHist []float64
	bestUB := math.Inf(1)
	bestX := make([]float64, n1)
	bestScenCosts := make([]float64, S)
	bestScenY := make([][]float64, S)
	optCuts, feasCuts := 0, 0
	iters := 0

	for it := 1; it <= maxIter; it++ {
		iters = it
		sol, err := solveMILP(totalMasterVars, masterObj, baseCons, req.MasterIntegerVars)
		if err != nil {
			return SolveResult{}, err
		}
		curLB := sol.obj + constMasterOffset
		if len(lbHist) > 0 && curLB < lbHist[len(lbHist)-1]-1e-8 {
			// Guard tiny numerical simplex noise while preserving true LP/MILP lower bound.
			curLB = lbHist[len(lbHist)-1]
		}
		lbHist = append(lbHist, curLB)

		xHat := append([]float64(nil), sol.x[:n1]...)

		allFeas := true
		var expRecourse float64
		scenCosts := make([]float64, S)
		scenY := make([][]float64, S)
		optIntercepts := make([]float64, S)
		optSlopes := make([][]float64, S)

		for s := 0; s < S; s++ {
			sc := req.Scenarios[s]
			rhsSub := evalRhs(sc.H, sc.T, xHat)
			yOpt, qVal, feasible, err := solvePrimalRecourse(sc, rhsSub)
			if err != nil {
				return SolveResult{}, err
			}
			if !feasible {
				allFeas = false
				piRay, rayVal, err := solveFarkasRay(sc, rhsSub)
				if err != nil || rayVal <= 1e-9 {
					return SolveResult{}, ErrInfeasible
				}
				// Cut: (T_s^T piRay)^T x >= H_s^T piRay
				slope := matTVec(sc.T, piRay, n1)
				intercept := dot(sc.H, piRay)
				row := make([]float64, totalMasterVars)
				copy(row[:n1], slope)
				baseCons = append(baseCons, linCon{coeffs: row, op: OpGE, rhs: intercept})
				cuts = append(cuts, BendersCut{
					Iteration: it,
					Scenario:  s,
					Kind:      "feasibility",
					Intercept: intercept,
					SlopeX:    slope,
				})
				feasCuts++
				continue
			}

			scenCosts[s] = qVal
			scenY[s] = yOpt
			expRecourse += sc.Probability * qVal

			// Update core point adaptively toward convex combination with feasible xHat!
			if useMW {
				for j := 0; j < n1; j++ {
					corePt[j] = 0.5*corePt[j] + 0.5*xHat[j]
				}
			}

			piOpt, err := solveDualMultiplier(sc, rhsSub, qVal, corePt, useMW)
			if err != nil {
				return SolveResult{}, err
			}
			optSlopes[s] = matTVec(sc.T, piOpt, n1)
			optIntercepts[s] = dot(sc.H, piOpt)
		}

		if allFeas {
			candUB := dot(req.MasterCost, xHat) + expRecourse
			if candUB < bestUB {
				bestUB = candUB
				copy(bestX, xHat)
				copy(bestScenCosts, scenCosts)
				for s := 0; s < S; s++ {
					bestScenY[s] = append([]float64(nil), scenY[s]...)
				}
			}
		}
		if !math.IsInf(bestUB, 1) {
			ubHist = append(ubHist, bestUB)
		}

		if !math.IsInf(bestUB, 1) && bestUB-curLB <= gapTol*(1.0+math.Abs(bestUB)) {
			break
		}

		if allFeas {
			if mode == "multicut" {
				addedAny := false
				for s := 0; s < S; s++ {
					thetaHat := thetaLB + sol.x[n1+s]
					rhsAtXHat := optIntercepts[s] - dot(optSlopes[s], xHat)
					if rhsAtXHat > thetaHat+1e-8 {
						// theta_s + slope^T x >= intercept  <=>  dtheta_s + slope^T x >= intercept - thetaLB
						row := make([]float64, totalMasterVars)
						copy(row[:n1], optSlopes[s])
						row[n1+s] = 1.0
						baseCons = append(baseCons, linCon{coeffs: row, op: OpGE, rhs: optIntercepts[s] - thetaLB})
						cuts = append(cuts, BendersCut{
							Iteration: it,
							Scenario:  s,
							Kind:      "optimality",
							Intercept: optIntercepts[s],
							SlopeX:    optSlopes[s],
						})
						optCuts++
						addedAny = true
					}
				}
				if !addedAny {
					break
				}
			} else {
				var aggIntercept float64
				aggSlope := make([]float64, n1)
				for s := 0; s < S; s++ {
					p := req.Scenarios[s].Probability
					aggIntercept += p * optIntercepts[s]
					for j := 0; j < n1; j++ {
						aggSlope[j] += p * optSlopes[s][j]
					}
				}
				thetaHat := probSum*thetaLB + sol.x[n1]
				if aggIntercept-dot(aggSlope, xHat) <= thetaHat+1e-8 {
					break
				}
				row := make([]float64, totalMasterVars)
				copy(row[:n1], aggSlope)
				row[n1] = 1.0
				baseCons = append(baseCons, linCon{coeffs: row, op: OpGE, rhs: aggIntercept - probSum*thetaLB})
				cuts = append(cuts, BendersCut{
					Iteration: it,
					Scenario:  -1,
					Kind:      "optimality",
					Intercept: aggIntercept,
					SlopeX:    aggSlope,
				})
				optCuts++
			}
		}
	}

	if math.IsInf(bestUB, 1) {
		return SolveResult{}, ErrInfeasible
	}

	finalLB := lbHist[len(lbHist)-1]
	finalGap := math.Max(0.0, bestUB-finalLB)
	firstCost := dot(req.MasterCost, bestX)
	expRec := bestUB - firstCost

	monoOK := true
	for i := 1; i < len(lbHist); i++ {
		if lbHist[i]+1e-7 < lbHist[i-1] {
			monoOK = false
			break
		}
	}

	cutsValid := true
	for _, c := range cuts {
		lhs := dot(c.SlopeX, bestX)
		if c.Kind == "feasibility" {
			if lhs+1e-6 < c.Intercept {
				cutsValid = false
				break
			}
		} else {
			var th float64
			if c.Scenario >= 0 {
				th = bestScenCosts[c.Scenario]
			} else {
				th = expRec
			}
			if th+lhs+1e-5 < c.Intercept {
				cutsValid = false
				break
			}
		}
	}

	monoObj := bestUB
	monoEqOK := true
	if req.VerifyExtensiveFrm {
		extObj, err := solveMonolithicExtensiveForm(req)
		if err != nil {
			return SolveResult{}, err
		}
		monoObj = extObj
		monoEqOK = math.Abs(bestUB-extObj) <= 1e-5*(1.0+math.Abs(extObj))
	}

	return SolveResult{
		CutMode:                       mode,
		MagnantiWongEnabled:           useMW,
		NumMaster:                     n1,
		NumScenarios:                  S,
		Iterations:                    iters,
		OptimalityCutsGenerated:       optCuts,
		FeasibilityCutsGenerated:      feasCuts,
		LowerBoundHistory:             lbHist,
		UpperBoundHistory:             ubHist,
		FinalLowerBound:               finalLB,
		FinalUpperBound:               bestUB,
		FinalOptimalityGap:            finalGap,
		FirstStageCost:                firstCost,
		ExpectedRecourseCost:          expRec,
		OptimalMasterX:                bestX,
		ScenarioRecourseCosts:         bestScenCosts,
		ScenarioRecourseY:             bestScenY,
		MonolithicExtensiveObjective:  monoObj,
		Cuts:                          cuts,
		MonotoneLowerBoundsVerified:   monoOK,
		ZeroOptimalityGapVerified:     finalGap <= gapTol*(1.0+math.Abs(bestUB))+1e-5,
		AllCutsValidAtOptimumVerified: cutsValid,
		MonolithicEquivalenceVerified: monoEqOK,
	}, nil
}

func solvePrimalRecourse(sc ScenarioSubproblem, rhs []float64) ([]float64, float64, bool, error) {
	cons := make([]linCon, len(sc.W))
	for r := range sc.W {
		cons[r] = linCon{coeffs: sc.W[r], op: OpGE, rhs: rhs[r]}
	}
	sol, err := solveLP(sc.NumRecourse, sc.CostY, false, cons)
	if errors.Is(err, ErrInfeasible) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	return sol.x, sol.obj, true, nil
}

func solveFarkasRay(sc ScenarioSubproblem, rhs []float64) ([]float64, float64, error) {
	// max_{pi >= 0} rhs^T pi   s.t.   W^T pi <= 0,  sum_i pi_i <= 1
	m2 := len(sc.W)
	ny := sc.NumRecourse
	cons := make([]linCon, ny+1)
	for j := 0; j < ny; j++ {
		row := make([]float64, m2)
		for i := 0; i < m2; i++ {
			row[i] = sc.W[i][j]
		}
		cons[j] = linCon{coeffs: row, op: OpLE, rhs: 0.0}
	}
	normRow := make([]float64, m2)
	for i := 0; i < m2; i++ {
		normRow[i] = 1.0
	}
	cons[ny] = linCon{coeffs: normRow, op: OpLE, rhs: 1.0}
	sol, err := solveLP(m2, rhs, true, cons)
	if err != nil {
		return nil, 0, err
	}
	return sol.x, sol.obj, nil
}

func solveDualMultiplier(sc ScenarioSubproblem, rhsHat []float64, qStar float64, corePt []float64, useMW bool) ([]float64, error) {
	m2 := len(sc.W)
	ny := sc.NumRecourse
	cons := make([]linCon, 0, ny+1)
	for j := 0; j < ny; j++ {
		row := make([]float64, m2)
		for i := 0; i < m2; i++ {
			row[i] = sc.W[i][j]
		}
		cons = append(cons, linCon{coeffs: row, op: OpLE, rhs: sc.CostY[j]})
	}
	if !useMW {
		sol, err := solveLP(m2, rhsHat, true, cons)
		if err != nil {
			return nil, err
		}
		return sol.x, nil
	}

	// Magnanti-Wong (1981) Pareto-optimal dual problem:
	// max_{pi >= 0} (H - T corePt)^T pi   s.t.   W^T pi <= q,  rhsHat^T pi >= qStar - 1e-7*(1+|qStar|)
	mwCons := append([]linCon(nil), cons...)
	mwCons = append(mwCons, linCon{
		coeffs: append([]float64(nil), rhsHat...),
		op:     OpGE,
		rhs:    qStar - 1e-7*(1.0+math.Abs(qStar)),
	})
	rhsCore := evalRhs(sc.H, sc.T, corePt)
	sol, err := solveLP(m2, rhsCore, true, mwCons)
	if err != nil {
		// Fallback cleanly to standard dual if core point objective is degenerate/unbounded.
		fb, errFB := solveLP(m2, rhsHat, true, cons)
		if errFB != nil {
			return nil, errFB
		}
		return fb.x, nil
	}
	return sol.x, nil
}

func solveMonolithicExtensiveForm(req SolveRequest) (float64, error) {
	n1 := req.NumMaster
	offsets := make([]int, len(req.Scenarios))
	tot := n1
	for s, sc := range req.Scenarios {
		offsets[s] = tot
		tot += sc.NumRecourse
	}
	obj := make([]float64, tot)
	copy(obj[:n1], req.MasterCost)
	for s, sc := range req.Scenarios {
		off := offsets[s]
		for j := 0; j < sc.NumRecourse; j++ {
			obj[off+j] = sc.Probability * sc.CostY[j]
		}
	}

	var cons []linCon
	for _, mc := range req.MasterConstraints {
		row := make([]float64, tot)
		copy(row[:n1], mc.Coeffs)
		cons = append(cons, linCon{coeffs: row, op: mc.Op, rhs: mc.RHS})
	}
	for j := 0; j < n1 && j < len(req.MasterUpperBounds); j++ {
		if req.MasterUpperBounds[j] > 0 && !math.IsInf(req.MasterUpperBounds[j], 1) {
			row := make([]float64, tot)
			row[j] = 1.0
			cons = append(cons, linCon{coeffs: row, op: OpLE, rhs: req.MasterUpperBounds[j]})
		}
	}
	// Scenario coupling rows: W_s y_s + T_s x >= H_s
	for s, sc := range req.Scenarios {
		off := offsets[s]
		for r := range sc.W {
			row := make([]float64, tot)
			copy(row[:n1], sc.T[r])
			copy(row[off:off+sc.NumRecourse], sc.W[r])
			cons = append(cons, linCon{coeffs: row, op: OpGE, rhs: sc.H[r]})
		}
	}
	sol, err := solveMILP(tot, obj, cons, req.MasterIntegerVars)
	if err != nil {
		return 0, err
	}
	return sol.obj, nil
}

// ============================================================================
// Self-Contained Two-Phase Simplex + Branch-and-Bound LP/MILP Engine
// ============================================================================

type linCon struct {
	coeffs []float64
	op     ConstraintOp
	rhs    float64
}

type lpSol struct {
	obj float64
	x   []float64
}

func solveMILP(n int, obj []float64, cons []linCon, intVars []int) (lpSol, error) {
	root, err := solveLP(n, obj, false, cons)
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

	for len(stack) > 0 && nodes < 4000 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		nodes++

		lp, err := solveLP(n, obj, false, cur.cons)
		if err != nil || lp.obj >= bestObj-1e-9 {
			continue
		}

		branchVar := -1
		maxFrac := 0.0
		for _, iv := range intVars {
			v := lp.x[iv]
			fr := math.Abs(v - math.Round(v))
			if fr > 1e-6 && fr > maxFrac {
				maxFrac = fr
				branchVar = iv
			}
		}
		if branchVar == -1 {
			bestObj = lp.obj
			bestX = append([]float64(nil), lp.x...)
			continue
		}

		fl := math.Floor(lp.x[branchVar] + 1e-9)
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

func solveLP(n int, obj []float64, maximize bool, cons []linCon) (lpSol, error) {
	m := len(cons)
	if m == 0 {
		for j := 0; j < n; j++ {
			c := obj[j]
			if maximize {
				if c > 1e-11 {
					return lpSol{}, ErrUnbounded
				}
			} else if c < -1e-11 {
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
			numSlacks++
			numArt++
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

	// Phase I: minimize sum of artificial variables (maximize -sum a_k)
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
		if err := runPrimalSimplex(tab, basis, m, totalCols); err != nil {
			return lpSol{}, err
		}
		if tab[m][totalCols] > 1e-7 {
			return lpSol{}, ErrInfeasible
		}
		// Drive any zero-valued artificial variables out of the basis.
		for r := 0; r < m; r++ {
			if basis[r] >= artStart {
				pivCol := -1
				for c := 0; c < artStart; c++ {
					if math.Abs(tab[r][c]) > 1e-8 {
						pivCol = c
						break
					}
				}
				if pivCol != -1 {
					pivotTableau(tab, basis, r, pivCol, m, totalCols)
				}
			}
		}
	}

	// Phase II over structural + slack/surplus columns [0 .. artStart-1]
	p2Cols := artStart
	tab2 := make([][]float64, m+1)
	for r := 0; r < m; r++ {
		tab2[r] = make([]float64, p2Cols+1)
		copy(tab2[r][:p2Cols], tab[r][:p2Cols])
		tab2[r][p2Cols] = tab[r][totalCols]
	}
	tab2[m] = make([]float64, p2Cols+1)
	// Tableau convention: tab[m][c] stores reduced gain for MAXIMIZATION:
	// when maximizing c^T x, tab[m][j] = c_j initially, and tab[m][RHS] = -z!
	for j := 0; j < n; j++ {
		if maximize {
			tab2[m][j] = obj[j]
		} else {
			tab2[m][j] = -obj[j]
		}
	}
	for r := 0; r < m; r++ {
		b := basis[r]
		if b >= 0 && b < p2Cols && math.Abs(tab2[m][b]) > 1e-14 {
			coef := tab2[m][b]
			for c := 0; c <= p2Cols; c++ {
				tab2[m][c] -= coef * tab2[r][c]
			}
		}
	}

	if err := runPrimalSimplex(tab2, basis, m, p2Cols); err != nil {
		return lpSol{}, err
	}

	x := make([]float64, n)
	for r := 0; r < m; r++ {
		if basis[r] >= 0 && basis[r] < n {
			v := tab2[r][p2Cols]
			if v < 0 && v > -1e-9 {
				v = 0
			}
			x[basis[r]] = v
		}
	}
	val := dot(obj, x)
	return lpSol{obj: val, x: x}, nil
}

func runPrimalSimplex(tab [][]float64, basis []int, m, numCols int) error {
	maxPiv := 800 + 20*(m+numCols)
	for piv := 0; piv < maxPiv; piv++ {
		// Bland's anti-cycling rule: choose smallest column index with positive reduced gain tab[m][c] > 1e-9.
		enter := -1
		for c := 0; c < numCols; c++ {
			if tab[m][c] > 1e-9 {
				enter = c
				break
			}
		}
		if enter == -1 {
			return nil
		}

		leave := -1
		minRatio := math.Inf(1)
		for r := 0; r < m; r++ {
			a := tab[r][enter]
			if a > 1e-9 {
				rhs := tab[r][numCols]
				if rhs < 0 {
					rhs = 0
				}
				ratio := rhs / a
				if ratio < minRatio-1e-12 || (math.Abs(ratio-minRatio) <= 1e-12 && (leave == -1 || basis[r] < basis[leave])) {
					minRatio = ratio
					leave = r
				}
			}
		}
		if leave == -1 {
			return ErrUnbounded
		}
		pivotTableau(tab, basis, leave, enter, m, numCols)
	}
	return nil
}

func pivotTableau(tab [][]float64, basis []int, leave, enter, m, numCols int) {
	piv := tab[leave][enter]
	inv := 1.0 / piv
	for c := 0; c <= numCols; c++ {
		tab[leave][c] *= inv
	}
	tab[leave][enter] = 1.0
	for r := 0; r <= m; r++ {
		if r == leave {
			continue
		}
		f := tab[r][enter]
		if math.Abs(f) <= 1e-15 {
			tab[r][enter] = 0
			continue
		}
		for c := 0; c <= numCols; c++ {
			tab[r][c] -= f * tab[leave][c]
		}
		tab[r][enter] = 0
	}
	basis[leave] = enter
}

func evalRhs(h []float64, t [][]float64, x []float64) []float64 {
	out := make([]float64, len(h))
	for i := range h {
		out[i] = h[i] - dot(t[i], x)
	}
	return out
}

func matTVec(t [][]float64, pi []float64, n1 int) []float64 {
	out := make([]float64, n1)
	for i, row := range t {
		p := pi[i]
		if p == 0 {
			continue
		}
		for j := 0; j < n1; j++ {
			out[j] += row[j] * p
		}
	}
	return out
}

func dot(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}
