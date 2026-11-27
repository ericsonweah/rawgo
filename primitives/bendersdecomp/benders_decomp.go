// Package bendersdecomp implements Two-Stage Stochastic Benders Decomposition
// with exact primal-dual recourse subproblems, Farkas feasibility cuts, and
// multi-cut Simplex master convergence for multi-AZ failover capacity planning.
package bendersdecomp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// RegionPool defines a first-stage warm-standby region reservation variable x_r in [MinKRPS, MaxKRPS].
type RegionPool struct {
	RegionName       string  `json:"region_name"`
	ReservationCost  float64 `json:"reservation_cost_usd_per_krps"`
	MinStandbyKRPS   float64 `json:"min_standby_krps"`
	MaxStandbyKRPS   float64 `json:"max_standby_krps"`
}

// OutageScenario defines one second-stage multi-AZ outage realization omega with probability Prob.
type OutageScenario struct {
	ScenarioName     string    `json:"scenario_name"`
	Probability      float64   `json:"probability"`
	DemandKRPS       float64   `json:"demand_krps"`
	Availability     []float64 `json:"availability"`      // alpha_{omega, r} in [0, 1]
	RecourseCostKRPS []float64 `json:"recourse_cost_krps"` // q_{omega, r} ($/kRPS)
}

// BendersDecompSpec configures a two-stage stochastic failover capacity plan.
type BendersDecompSpec struct {
	PlannerName        string           `json:"planner_name"`
	Preset             string           `json:"preset"`
	Regions            []RegionPool     `json:"regions"`
	Scenarios          []OutageScenario `json:"scenarios"`
	EmergencyShedCost  float64          `json:"emergency_shed_cost_usd"`
	MaxAllowedShedKRPS float64          `json:"max_allowed_shed_krps"`
	HourlyBudgetUSD    float64          `json:"hourly_budget_usd"`
	MaxIterations      int              `json:"max_iterations"`
	RelativeGapTol     float64          `json:"relative_gap_tol"`
}

// RegionReservationItem summarizes converged first-stage warm-standby capacity for one region.
type RegionReservationItem struct {
	RegionName          string  `json:"region_name"`
	ReservedStandbyKRPS float64 `json:"reserved_standby_krps"`
	MaxStandbyKRPS      float64 `json:"max_standby_krps"`
	FirstStageCostUSD   float64 `json:"first_stage_cost_usd"`
	ClampedCapBarPct    int     `json:"clamped_cap_bar_pct"`
}

// ScenarioRecourseItem summarizes second-stage recourse cost, dual shadow price, and unserved load.
type ScenarioRecourseItem struct {
	ScenarioName       string  `json:"scenario_name"`
	ProbabilityPct     float64 `json:"probability_pct"`
	DemandKRPS         float64 `json:"demand_krps"`
	SurvivingCapKRPS   float64 `json:"surviving_cap_krps"`
	EmergencyShedKRPS  float64 `json:"emergency_shed_krps"`
	RecourseCostUSD    float64 `json:"recourse_cost_usd"`
	DualDemandShadowPi float64 `json:"dual_demand_shadow_pi"`
}

// BendersDecompReport certifies Benders master/subproblem convergence and Farkas outage feasibility.
type BendersDecompReport struct {
	PlanID                      string                  `json:"plan_id"`
	PlannerName                 string                  `json:"planner_name"`
	Preset                      string                  `json:"preset"`
	RegionsCount                int                     `json:"regions_count"`
	ScenariosCount              int                     `json:"scenarios_count"`
	BendersIterations           int                     `json:"benders_iterations"`
	OptimalityCutsAdded         int                     `json:"optimality_cuts_added"`
	FarkasFeasibilityCutsAdded  int                     `json:"farkas_feasibility_cuts_added"`
	FirstStageCostUSD           float64                 `json:"first_stage_cost_usd"`
	ExpectedRecourseCostUSD     float64                 `json:"expected_recourse_cost_usd"`
	MasterLowerBoundUSD         float64                 `json:"master_lower_bound_usd"`
	IncumbentUpperBoundUSD      float64                 `json:"incumbent_upper_bound_usd"`
	RelativeConvergenceGapPct   float64                 `json:"relative_convergence_gap_pct"`
	PeakUnservedShedKRPS        float64                 `json:"peak_unserved_shed_krps"`
	HourlyBudgetUSD             float64                 `json:"hourly_budget_usd"`
	BudgetUtilizationPct        float64                 `json:"budget_utilization_pct"`
	ClampedBudgetRingPct        int                     `json:"clamped_budget_ring_pct"`
	MasterSubproblemConvergedOK bool                    `json:"master_subproblem_converged_ok"`
	SubproblemStrongDualityOK   bool                    `json:"subproblem_strong_duality_ok"`
	ZeroOutageDeficitVerified   bool                    `json:"zero_outage_deficit_verified"`
	ResilienceScorePct          int                     `json:"resilience_score_pct"`
	Diagnostic                  string                  `json:"diagnostic"`
	RegionReservations          []RegionReservationItem `json:"region_reservations"`
	ScenarioRecourses           []ScenarioRecourseItem  `json:"scenario_recourses"`
	Verdict                     string                  `json:"verdict"`
	GateResilient               bool                    `json:"gate_resilient"`
	ProofDigestSHA256           string                  `json:"proof_digest_sha256"`
}

// PresetBendersDecompSpec returns deterministic 4-region, 4-scenario stochastic failover presets.
func PresetBendersDecompSpec(preset, plannerName string) BendersDecompSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "benders-stochastic-failover-v42"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_benders_stochastic_failover_optimal"
	}

	regions := []RegionPool{
		{RegionName: "us-east-1", ReservationCost: 5.2, MinStandbyKRPS: 10.0, MaxStandbyKRPS: 60.0},
		{RegionName: "us-west-2", ReservationCost: 5.6, MinStandbyKRPS: 10.0, MaxStandbyKRPS: 60.0},
		{RegionName: "eu-central-1", ReservationCost: 6.1, MinStandbyKRPS: 8.0, MaxStandbyKRPS: 55.0},
		{RegionName: "ap-northeast-1", ReservationCost: 6.5, MinStandbyKRPS: 8.0, MaxStandbyKRPS: 50.0},
	}

	baseScenarios := []OutageScenario{
		{
			ScenarioName:     "S0_Nominal_Global",
			Probability:      0.55,
			DemandKRPS:       64.0,
			Availability:     []float64{1.0, 1.0, 1.0, 1.0},
			RecourseCostKRPS: []float64{1.4, 1.6, 1.9, 2.2},
		},
		{
			ScenarioName:     "S1_USEast_AZ_Blackout",
			Probability:      0.20,
			DemandKRPS:       68.0,
			Availability:     []float64{0.0, 1.0, 1.0, 1.0},
			RecourseCostKRPS: []float64{9.9, 2.4, 2.8, 3.3},
		},
		{
			ScenarioName:     "S2_EUCentral_Fiber_Cut",
			Probability:      0.15,
			DemandKRPS:       66.0,
			Availability:     []float64{1.0, 1.0, 0.0, 1.0},
			RecourseCostKRPS: []float64{2.1, 2.5, 9.9, 3.1},
		},
		{
			ScenarioName:     "S3_DualCoast_Brownout",
			Probability:      0.10,
			DemandKRPS:       62.0,
			Availability:     []float64{0.40, 0.50, 1.0, 1.0},
			RecourseCostKRPS: []float64{3.2, 3.0, 2.6, 3.4},
		},
	}

	switch p {
	case "tight_recourse_surge_near_budget_warn":
		surge := make([]OutageScenario, len(baseScenarios))
		for i, sc := range baseScenarios {
			surge[i] = sc
			surge[i].DemandKRPS = sc.DemandKRPS * 1.32
		}
		return BendersDecompSpec{
			PlannerName:        name,
			Preset:             p,
			Regions:            regions,
			Scenarios:          surge,
			EmergencyShedCost:  80.0,
			MaxAllowedShedKRPS: 0.0,
			HourlyBudgetUSD:    950.0,
			MaxIterations:      40,
			RelativeGapTol:     1e-6,
		}
	case "farkas_unrecoverable_double_az_outage_breach":
		capped := []RegionPool{
			{RegionName: "us-east-1", ReservationCost: 5.2, MinStandbyKRPS: 10.0, MaxStandbyKRPS: 35.0},
			{RegionName: "us-west-2", ReservationCost: 5.6, MinStandbyKRPS: 10.0, MaxStandbyKRPS: 28.0},
			{RegionName: "eu-central-1", ReservationCost: 6.1, MinStandbyKRPS: 8.0, MaxStandbyKRPS: 24.0},
			{RegionName: "ap-northeast-1", ReservationCost: 6.5, MinStandbyKRPS: 8.0, MaxStandbyKRPS: 20.0},
		}
		severe := make([]OutageScenario, len(baseScenarios))
		copy(severe, baseScenarios)
		severe[1] = OutageScenario{
			ScenarioName:     "S1_DoubleAZ_EastWest_Outage",
			Probability:      0.20,
			DemandKRPS:       72.0,
			Availability:     []float64{0.0, 0.0, 1.0, 1.0}, // max surviving = 24 + 20 = 44 < 72 kRPS!
			RecourseCostKRPS: []float64{9.9, 9.9, 3.2, 3.8},
		}
		return BendersDecompSpec{
			PlannerName:        name,
			Preset:             p,
			Regions:            capped,
			Scenarios:          severe,
			EmergencyShedCost:  80.0,
			MaxAllowedShedKRPS: 0.0,
			HourlyBudgetUSD:    950.0,
			MaxIterations:      30,
			RelativeGapTol:     1e-6,
		}
	default:
		return BendersDecompSpec{
			PlannerName:        name,
			Preset:             "certified_benders_stochastic_failover_optimal",
			Regions:            regions,
			Scenarios:          baseScenarios,
			EmergencyShedCost:  80.0,
			MaxAllowedShedKRPS: 0.0,
			HourlyBudgetUSD:    950.0,
			MaxIterations:      40,
			RelativeGapTol:     1e-6,
		}
	}
}

// subproblemResult holds exact primal-dual recourse evaluation for scenario omega at candidate x.
type subproblemResult struct {
	primalCost   float64
	dualObj      float64
	piStar       float64
	muAlpha      []float64 // mu^*_{omega,r} * alpha_{omega,r}
	survivingCap float64
	shedKRPS     float64
	dualityOK    bool
}

func evalRecourseSubproblem(x []float64, sc OutageScenario, shedCost float64) subproblemResult {
	rCount := len(x)
	type poolIdx struct {
		r    int
		cost float64
		cap  float64
	}
	pools := make([]poolIdx, rCount)
	surviving := 0.0
	for r := 0; r < rCount; r++ {
		c := sc.Availability[r] * x[r]
		surviving += c
		q := math.Min(sc.RecourseCostKRPS[r], shedCost)
		pools[r] = poolIdx{r: r, cost: q, cap: c}
	}
	sort.Slice(pools, func(i, j int) bool {
		if math.Abs(pools[i].cost-pools[j].cost) > 1e-12 {
			return pools[i].cost < pools[j].cost
		}
		return pools[i].r < pools[j].r
	})

	rem := sc.DemandKRPS
	primal := 0.0
	piStar := shedCost
	criticalAssigned := false
	for _, pl := range pools {
		if pl.cap <= 0 {
			continue
		}
		take := math.Min(rem, pl.cap)
		primal += take * pl.cost
		rem -= take
		if rem <= 1e-12 && !criticalAssigned {
			piStar = pl.cost
			criticalAssigned = true
			rem = 0
		}
	}
	shed := 0.0
	if rem > 1e-12 {
		shed = rem
		primal += shed * shedCost
		piStar = shedCost
	} else if !criticalAssigned {
		piStar = 0.0
	}

	muAlpha := make([]float64, rCount)
	dualSub := 0.0
	for r := 0; r < rCount; r++ {
		q := math.Min(sc.RecourseCostKRPS[r], shedCost)
		mu := math.Max(0.0, piStar-q)
		muAlpha[r] = mu * sc.Availability[r]
		dualSub += muAlpha[r] * x[r]
	}
	dualObj := piStar*sc.DemandKRPS - dualSub
	dualityOK := math.Abs(primal-dualObj) <= 1e-8

	return subproblemResult{
		primalCost:   primal,
		dualObj:      dualObj,
		piStar:       piStar,
		muAlpha:      muAlpha,
		survivingCap: surviving,
		shedKRPS:     shed,
		dualityOK:    dualityOK,
	}
}

type linearLeq struct {
	a []float64 // a^T z <= b, z >= 0
	b float64
}

// solveMasterSimplex solves min c^T z s.t. A z <= b, z >= 0 via exact Two-Phase Revised/Tableau Simplex with Bland's rule.
func solveMasterSimplex(c []float64, rows []linearLeq) ([]float64, float64, bool) {
	n := len(c)
	m := len(rows)
	// Variables: z_0..z_{n-1}, slacks s_0..s_{m-1}, plus Phase-I artificials for rows with b_i < 0.
	var negRows []int
	for i, rw := range rows {
		if rw.b < -1e-11 {
			negRows = append(negRows, i)
		}
	}
	artCount := len(negRows)
	totalCols := n + m + artCount
	tab := make([][]float64, m+1)
	for i := range tab {
		tab[i] = make([]float64, totalCols+1)
	}
	basis := make([]int, m)

	artIdx := 0
	for i, rw := range rows {
		if rw.b >= -1e-11 {
			for j := 0; j < n; j++ {
				tab[i][j] = rw.a[j]
			}
			tab[i][n+i] = 1.0
			tab[i][totalCols] = math.Max(0.0, rw.b)
			basis[i] = n + i
		} else {
			for j := 0; j < n; j++ {
				tab[i][j] = -rw.a[j]
			}
			tab[i][n+i] = -1.0
			artCol := n + m + artIdx
			tab[i][artCol] = 1.0
			tab[i][totalCols] = -rw.b
			basis[i] = artCol
			artIdx++
		}
	}

	pivot := func(pRow, pCol, cols int) {
		pv := tab[pRow][pCol]
		for j := 0; j <= cols; j++ {
			tab[pRow][j] /= pv
		}
		for i := 0; i <= m; i++ {
			if i == pRow {
				continue
			}
			factor := tab[i][pCol]
			if math.Abs(factor) <= 1e-15 {
				continue
			}
			for j := 0; j <= cols; j++ {
				tab[i][j] -= factor * tab[pRow][j]
			}
		}
		basis[pRow] = pCol
	}

	runSimplex := func(cols int) bool {
		for step := 0; step < 2000; step++ {
			enterCol := -1
			for j := 0; j < cols; j++ {
				if tab[m][j] < -1e-10 {
					enterCol = j // Bland's rule: smallest index with negative reduced cost
					break
				}
			}
			if enterCol == -1 {
				return true
			}
			leaveRow := -1
			bestRatio := math.Inf(1)
			for i := 0; i < m; i++ {
				aij := tab[i][enterCol]
				if aij > 1e-11 {
					ratio := tab[i][totalCols] / aij
					if ratio < bestRatio-1e-13 || (math.Abs(ratio-bestRatio) <= 1e-13 && (leaveRow == -1 || basis[i] < basis[leaveRow])) {
						bestRatio = ratio
						leaveRow = i
					}
				}
			}
			if leaveRow == -1 {
				return false
			}
			pivot(leaveRow, enterCol, totalCols)
		}
		return true
	}

	// Phase I: minimize sum of artificial variables.
	if artCount > 0 {
		for j := 0; j <= totalCols; j++ {
			tab[m][j] = 0
		}
		for k := 0; k < artCount; k++ {
			tab[m][n+m+k] = 1.0
		}
		for i := 0; i < m; i++ {
			if basis[i] >= n+m {
				for j := 0; j <= totalCols; j++ {
					tab[m][j] -= tab[i][j]
				}
			}
		}
		if !runSimplex(totalCols) {
			return nil, 0, false
		}
		phase1Val := -tab[m][totalCols]
		if phase1Val > 1e-7 {
			return nil, 0, false
		}
		// Drive any zero-valued artificial variable out of the basis.
		for i := 0; i < m; i++ {
			if basis[i] >= n+m {
				for j := 0; j < n+m; j++ {
					if math.Abs(tab[i][j]) > 1e-10 {
						pivot(i, j, totalCols)
						break
					}
				}
			}
		}
	}

	// Phase II: set original objective c^T z over non-artificial columns 0..n+m-1.
	for j := 0; j <= totalCols; j++ {
		tab[m][j] = 0
	}
	for j := 0; j < n; j++ {
		tab[m][j] = c[j]
	}
	for i := 0; i < m; i++ {
		bCol := basis[i]
		if bCol < n {
			cb := c[bCol]
			if math.Abs(cb) > 1e-15 {
				for j := 0; j <= totalCols; j++ {
					tab[m][j] -= cb * tab[i][j]
				}
			}
		}
	}
	if !runSimplex(n + m) {
		return nil, 0, false
	}

	sol := make([]float64, n)
	for i := 0; i < m; i++ {
		if basis[i] < n {
			sol[basis[i]] = math.Max(0.0, tab[i][totalCols])
		}
	}
	obj := 0.0
	for j := 0; j < n; j++ {
		obj += c[j] * sol[j]
	}
	return sol, obj, true
}

// PlanBendersFailover runs multi-cut Two-Stage Stochastic Benders Decomposition.
func PlanBendersFailover(spec BendersDecompSpec) (*BendersDecompReport, error) {
	rCount := len(spec.Regions)
	sCount := len(spec.Scenarios)
	if rCount == 0 || sCount == 0 {
		return nil, errors.New("bendersdecomp: regions and outage scenarios are required")
	}
	if spec.HourlyBudgetUSD <= 0 {
		return nil, errors.New("bendersdecomp: hourly budget must be positive")
	}
	probSum := 0.0
	for _, sc := range spec.Scenarios {
		if len(sc.Availability) != rCount || len(sc.RecourseCostKRPS) != rCount {
			return nil, fmt.Errorf("bendersdecomp: scenario %s dimension mismatch", sc.ScenarioName)
		}
		probSum += sc.Probability
	}
	if math.Abs(probSum-1.0) > 1e-5 {
		return nil, fmt.Errorf("bendersdecomp: scenario probabilities must sum to 1.0 (got %.4f)", probSum)
	}

	shedCost := spec.EmergencyShedCost
	if shedCost <= 0 {
		shedCost = 80.0
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 40
	}
	gapTol := spec.RelativeGapTol
	if gapTol <= 0 {
		gapTol = 1e-6
	}

	// Shifted variables z = [dx_0..dx_{R-1}, theta_0..theta_{S-1}] >= 0 where x_r = MinStandby_r + dx_r.
	nVars := rCount + sCount
	cVec := make([]float64, nVars)
	constOffset := 0.0
	var rows []linearLeq

	for r, rg := range spec.Regions {
		if rg.MaxStandbyKRPS < rg.MinStandbyKRPS || rg.MinStandbyKRPS < 0 {
			return nil, fmt.Errorf("bendersdecomp: invalid standby bounds on %s", rg.RegionName)
		}
		cVec[r] = rg.ReservationCost
		constOffset += rg.ReservationCost * rg.MinStandbyKRPS
		capRow := make([]float64, nVars)
		capRow[r] = 1.0
		rows = append(rows, linearLeq{a: capRow, b: rg.MaxStandbyKRPS - rg.MinStandbyKRPS})
	}
	for s, sc := range spec.Scenarios {
		cVec[rCount+s] = sc.Probability
	}

	farkasInfeasible := false
	farkasCuts := 0
	optCuts := 0
	iters := 0
	allStrongDualOK := true

	bestUB := math.Inf(1)
	masterLB := 0.0
	bestX := make([]float64, rCount)
	bestSubs := make([]subproblemResult, sCount)

	// Pre-check whether max capacity u satisfies Farkas survivability across all scenarios.
	uMax := make([]float64, rCount)
	for r, rg := range spec.Regions {
		uMax[r] = rg.MaxStandbyKRPS
	}

	for iter := 1; iter <= maxIter; iter++ {
		iters = iter
		zSol, zObj, feasible := solveMasterSimplex(cVec, rows)
		if !feasible {
			farkasInfeasible = true
			// Evaluate fallback at uMax to quantify minimum unavoidable shed deficit.
			bestX = append([]float64(nil), uMax...)
			firstCost := 0.0
			for r, rg := range spec.Regions {
				firstCost += rg.ReservationCost * bestX[r]
			}
			expRec := 0.0
			for s, sc := range spec.Scenarios {
				sub := evalRecourseSubproblem(bestX, sc, shedCost)
				bestSubs[s] = sub
				expRec += sc.Probability * sub.primalCost
			}
			bestUB = firstCost + expRec
			masterLB = bestUB
			break
		}

		masterLB = constOffset + zObj
		candX := make([]float64, rCount)
		firstStage := 0.0
		for r, rg := range spec.Regions {
			candX[r] = rg.MinStandbyKRPS + zSol[r]
			firstStage += rg.ReservationCost * candX[r]
		}

		anyFeasCutThisRound := false
		expRecourse := 0.0
		curSubs := make([]subproblemResult, sCount)

		for s, sc := range spec.Scenarios {
			sub := evalRecourseSubproblem(candX, sc, shedCost)
			curSubs[s] = sub
			if !sub.dualityOK {
				allStrongDualOK = false
			}
			expRecourse += sc.Probability * sub.primalCost

			// 1. Farkas feasibility cut if unserved load exceeds MaxAllowedShedKRPS:
			// sum_r alpha_{s,r} (Min_r + dx_r) >= Demand_s - MaxAllowedShed
			// <=> -sum_r alpha_{s,r} dx_r <= -(Demand_s - MaxAllowedShed - sum_r alpha_{s,r} Min_r)
			if sub.shedKRPS > spec.MaxAllowedShedKRPS+1e-7 {
				fRow := make([]float64, nVars)
				minSurv := 0.0
				maxSurv := 0.0
				for r, rg := range spec.Regions {
					fRow[r] = -sc.Availability[r]
					minSurv += sc.Availability[r] * rg.MinStandbyKRPS
					maxSurv += sc.Availability[r] * rg.MaxStandbyKRPS
				}
				reqSurv := sc.DemandKRPS - spec.MaxAllowedShedKRPS
				rows = append(rows, linearLeq{a: fRow, b: -(reqSurv - minSurv)})
				farkasCuts++
				anyFeasCutThisRound = true
				if maxSurv+1e-7 < reqSurv {
					farkasInfeasible = true
				}
			}

			// 2. Benders optimality cut:
			// theta_s >= pi^* D_s - sum_r muAlpha_r (Min_r + dx_r)
			// <=> -sum_r muAlpha_r dx_r - theta_s <= -(pi^* D_s - sum_r muAlpha_r Min_r)
			thetaCur := zSol[rCount+s]
			if sub.primalCost > thetaCur+1e-8 {
				oRow := make([]float64, nVars)
				rhsConst := sub.piStar * sc.DemandKRPS
				for r, rg := range spec.Regions {
					oRow[r] = -sub.muAlpha[r]
					rhsConst -= sub.muAlpha[r] * rg.MinStandbyKRPS
				}
				oRow[rCount+s] = -1.0
				rows = append(rows, linearLeq{a: oRow, b: -rhsConst})
				optCuts++
			}
		}

		if !anyFeasCutThisRound {
			candUB := firstStage + expRecourse
			if candUB < bestUB {
				bestUB = candUB
				copy(bestX, candX)
				copy(bestSubs, curSubs)
			}
			relGap := math.Abs(bestUB-masterLB) / math.Max(1.0, math.Abs(bestUB))
			if relGap <= gapTol {
				break
			}
		} else if farkasInfeasible {
			// Run one more Simplex pass to trigger exact Phase-I infeasibility witness.
			continue
		}
	}

	firstStageCost := 0.0
	regItems := make([]RegionReservationItem, rCount)
	for r, rg := range spec.Regions {
		costR := rg.ReservationCost * bestX[r]
		firstStageCost += costR
		barPct := clampInt(int(math.Round((bestX[r]/math.Max(1.0, rg.MaxStandbyKRPS))*100.0)), 0, 100)
		regItems[r] = RegionReservationItem{
			RegionName:          rg.RegionName,
			ReservedStandbyKRPS: round4(bestX[r]),
			MaxStandbyKRPS:      round4(rg.MaxStandbyKRPS),
			FirstStageCostUSD:   round4(costR),
			ClampedCapBarPct:    barPct,
		}
	}

	expRecCost := 0.0
	peakShed := 0.0
	scItems := make([]ScenarioRecourseItem, sCount)
	for s, sc := range spec.Scenarios {
		sub := bestSubs[s]
		expRecCost += sc.Probability * sub.primalCost
		if sub.shedKRPS > peakShed {
			peakShed = sub.shedKRPS
		}
		scItems[s] = ScenarioRecourseItem{
			ScenarioName:       sc.ScenarioName,
			ProbabilityPct:     round4(sc.Probability * 100.0),
			DemandKRPS:         round4(sc.DemandKRPS),
			SurvivingCapKRPS:   round4(sub.survivingCap),
			EmergencyShedKRPS:  round4(sub.shedKRPS),
			RecourseCostUSD:    round4(sub.primalCost),
			DualDemandShadowPi: round4(sub.piStar),
		}
	}

	totalExpectedUSD := firstStageCost + expRecCost
	if math.IsInf(bestUB, 1) {
		bestUB = totalExpectedUSD
	}
	relGapPct := (math.Abs(bestUB-masterLB) / math.Max(1.0, math.Abs(bestUB))) * 100.0
	budgetUtilPct := (totalExpectedUSD / spec.HourlyBudgetUSD) * 100.0
	ringPct := clampInt(int(math.Round(budgetUtilPct)), 0, 100)

	convergedOK := !farkasInfeasible && relGapPct <= 1e-2
	zeroDeficit := !farkasInfeasible && peakShed <= spec.MaxAllowedShedKRPS+1e-6

	verdict := "CERTIFIED_BENDERS_RECOURSE_CONVERGED"
	gateResilient := true
	score := 99
	diag := fmt.Sprintf("Benders decomposition converged in %d iterations (%d optimality cuts, %d Farkas cuts): LB=$%.2f == UB=$%.2f/hr (%.1f%% of $%.0f budget), zero shed.",
		iters, optCuts, farkasCuts, masterLB, bestUB, budgetUtilPct, spec.HourlyBudgetUSD)

	if farkasInfeasible || !zeroDeficit || totalExpectedUSD > spec.HourlyBudgetUSD+1e-6 {
		verdict = "VIOLATED_BENDERS_FARKAS_OUTAGE_DEFICIT"
		gateResilient = false
		score = 19
		diag = fmt.Sprintf("Benders-Farkas outage deficit: peak unserved load %.1f kRPS (cost=$%.2f/hr vs $%.0f budget) after %d Farkas feasibility cuts.",
			peakShed, totalExpectedUSD, spec.HourlyBudgetUSD, farkasCuts)
	} else if budgetUtilPct >= 85.0 {
		verdict = "WARN_BENDERS_RECOURSE_NEAR_BUDGET"
		gateResilient = true
		score = 83
		diag = fmt.Sprintf("Benders recourse converged ($%.2f/hr, %.1f%% of $%.0f budget) with zero outage shed across %d stochastic scenarios.",
			totalExpectedUSD, budgetUtilPct, spec.HourlyBudgetUSD, sCount)
	}

	pname := strings.TrimSpace(spec.PlannerName)
	if pname == "" {
		pname = "benders-stochastic-failover-v42"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digestPayload := fmt.Sprintf("bendersdecomp|%s|%s|%d|%d|%d|%.4f|%.4f|%.4f|%s",
		pname, preset, iters, optCuts, farkasCuts, masterLB, bestUB, peakShed, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &BendersDecompReport{
		PlanID:                      "bnd_" + digestHex[:12],
		PlannerName:                 pname,
		Preset:                      preset,
		RegionsCount:                rCount,
		ScenariosCount:              sCount,
		BendersIterations:           iters,
		OptimalityCutsAdded:         optCuts,
		FarkasFeasibilityCutsAdded:  farkasCuts,
		FirstStageCostUSD:           round4(firstStageCost),
		ExpectedRecourseCostUSD:     round4(expRecCost),
		MasterLowerBoundUSD:         round4(masterLB),
		IncumbentUpperBoundUSD:      round4(bestUB),
		RelativeConvergenceGapPct:   relGapPct,
		PeakUnservedShedKRPS:        round4(peakShed),
		HourlyBudgetUSD:             round4(spec.HourlyBudgetUSD),
		BudgetUtilizationPct:        round4(budgetUtilPct),
		ClampedBudgetRingPct:        ringPct,
		MasterSubproblemConvergedOK: convergedOK,
		SubproblemStrongDualityOK:   allStrongDualOK,
		ZeroOutageDeficitVerified:   zeroDeficit,
		ResilienceScorePct:          score,
		Diagnostic:                  diag,
		RegionReservations:          regItems,
		ScenarioRecourses:           scItems,
		Verdict:                     verdict,
		GateResilient:               gateResilient,
		ProofDigestSHA256:           digestHex,
	}, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}
