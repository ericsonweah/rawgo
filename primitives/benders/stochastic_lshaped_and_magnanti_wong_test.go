package benders

import (
	"errors"
	"fmt"
	"math"
	"testing"
)

// buildEqualityFormStochasticCapacityProblem constructs a canonical 5-hub, 4-region, 4-scenario
// Two-Stage Stochastic L-Shaped problem in strict equality form W y_s = h_s - T_s x where
// insufficient first-stage hub capacity triggers exact Farkas dual-ray feasibility cuts.
func buildEqualityFormStochasticCapacityProblem() StochasticBendersProblem {
	numHubs := 5
	numRegions := 4
	hubCaps := []float64{10, 12, 14, 15, 16}
	fixedBuildCost := []float64{16, 19, 21, 22, 24}
	routeCosts := [][]float64{
		{1.8, 4.2, 5.5, 6.0},
		{4.5, 1.7, 3.8, 5.1},
		{5.2, 3.4, 1.6, 3.9},
		{4.8, 4.0, 2.9, 1.9},
		{3.6, 3.5, 3.2, 2.2},
	}
	demands := [][]float64{
		{5, 6, 5, 4},  // total 20
		{7, 8, 6, 6},  // total 27
		{9, 8, 8, 7},  // total 32
		{10, 9, 9, 9}, // total 37 (requires >= 3 hubs; triggers Farkas feasibility cuts!)
	}
	probs := []float64{0.20, 0.35, 0.30, 0.15}

	// Recourse variables y = [ship_{i,j} (5*4=20), slack_cap_i (5)] -> ny = 25
	// Equality constraints W y = h_s - T x:
	//   Row j in 0..3       : sum_i ship_{i,j} = demand_{s,j}
	//   Row 4+i in 4..8     : sum_j ship_{i,j} + slack_cap_i = hubCap_i * x_i  <=>  W y = 0 - (-hubCap_i) x_i
	ny := numHubs*numRegions + numHubs
	m2 := numRegions + numHubs
	wFixed := make([][]float64, m2)
	tMat := make([][]float64, m2)
	for r := 0; r < m2; r++ {
		wFixed[r] = make([]float64, ny)
		tMat[r] = make([]float64, numHubs)
	}
	costQ := make([]float64, ny)
	for i := 0; i < numHubs; i++ {
		for j := 0; j < numRegions; j++ {
			col := i*numRegions + j
			costQ[col] = routeCosts[i][j]
			wFixed[j][col] = 1.0
			wFixed[numRegions+i][col] = 1.0
		}
		wFixed[numRegions+i][numHubs*numRegions+i] = 1.0 // capacity slack >= 0
		tMat[numRegions+i][i] = -hubCaps[i]
	}

	scenarios := make([]StochasticScenario, len(demands))
	for s := range demands {
		h := make([]float64, m2)
		copy(h[:numRegions], demands[s])
		tCopy := make([][]float64, m2)
		for r := 0; r < m2; r++ {
			tCopy[r] = append([]float64(nil), tMat[r]...)
		}
		scenarios[s] = StochasticScenario{
			Name:        fmt.Sprintf("demand_regime_%d", s+1),
			Probability: probs[s],
			CostQ:       append([]float64(nil), costQ...),
			H:           h,
			T:           tCopy,
		}
	}

	return StochasticBendersProblem{
		NumMaster:         numHubs,
		MasterCost:        fixedBuildCost,
		MasterUpperBounds: []float64{1, 1, 1, 1, 1},
		MasterIntegerVars: []int{0, 1, 2, 3, 4},
		FixedRecourseW:    wFixed,
		Scenarios:         scenarios,
	}
}

// buildDegenerateMultiCorridorMagnantiWongProblem constructs the canonical Magnanti-Wong (1981)
// Two-Stage Stochastic Uncapacitated Facility Location Problem (1 generalist hub + 8 regional
// specialist hubs across 8 demand zones and 3 demand scenarios). Disaggregated variable upper bounds
// y_{i,j} + s_{i,j} = d_{s,j} x_i are maximally degenerate at every binary master point xHat, causing
// classical extreme-point cuts to visit specialist subsets one by one while Magnanti-Wong Pareto cuts
// capture cross-zone specialist substitution in a fraction of the master iterations.
func buildDegenerateMultiCorridorMagnantiWongProblem() (StochasticBendersProblem, []float64) {
	numFac := 9   // fac 0 = generalist; fac 1..8 = zone specialists
	numZones := 8
	penaltyCost := 80.0

	masterCost := []float64{18.0, 62.0, 68.0, 74.0, 79.0, 64.0, 71.0, 77.0, 82.0}
	demands := [][]float64{
		{4, 5, 4, 5, 4, 5, 4, 5},
		{6, 4, 6, 4, 6, 4, 6, 4},
		{5, 6, 5, 6, 5, 6, 5, 6},
	}
	probs := []float64{0.30, 0.40, 0.30}

	// Recourse variables per scenario:
	//   ship_{i,j} (9*8 = 72), z_penalty_j (8), s_{i,j} (9*8 = 72) -> ny = 152
	// Equality constraints (m2 = 8 + 72 = 80):
	//   Row j in 0..7            : sum_{i=0..8} ship_{i,j} + z_j = d_{s,j}
	//   Row 8 + (i*8 + j)        : ship_{i,j} + s_{i,j} = d_{s,j} * x_i
	ny := numFac*numZones + numZones + numFac*numZones
	m2 := numZones + numFac*numZones
	wFixed := make([][]float64, m2)
	for r := 0; r < m2; r++ {
		wFixed[r] = make([]float64, ny)
	}
	costQ := make([]float64, ny)
	for i := 0; i < numFac; i++ {
		for j := 0; j < numZones; j++ {
			colShip := i*numZones + j
			colSlack := numFac*numZones + numZones + i*numZones + j
			if i == 0 {
				costQ[colShip] = 20.0 // generalist shipping rate
			} else if i-1 == j {
				costQ[colShip] = 2.0 // home-zone specialist rate
			} else {
				costQ[colShip] = 35.0 // out-of-zone specialist rate
			}
			wFixed[j][colShip] = 1.0
			rowCap := numZones + i*numZones + j
			wFixed[rowCap][colShip] = 1.0
			wFixed[rowCap][colSlack] = 1.0
		}
	}
	for j := 0; j < numZones; j++ {
		colZ := numFac*numZones + j
		costQ[colZ] = penaltyCost
		wFixed[j][colZ] = 1.0
	}

	scenarios := make([]StochasticScenario, len(demands))
	for s, dem := range demands {
		h := make([]float64, m2)
		copy(h[:numZones], dem)
		tMat := make([][]float64, m2)
		for r := 0; r < m2; r++ {
			tMat[r] = make([]float64, numFac)
		}
		for i := 0; i < numFac; i++ {
			for j := 0; j < numZones; j++ {
				tMat[numZones+i*numZones+j][i] = -dem[j]
			}
		}
		scenarios[s] = StochasticScenario{
			Name:        fmt.Sprintf("uflp_scenario_%d", s+1),
			Probability: probs[s],
			CostQ:       append([]float64(nil), costQ...),
			W:           wFixed,
			H:           h,
			T:           tMat,
		}
	}

	ub := make([]float64, numFac)
	core := make([]float64, numFac)
	intVars := make([]int, numFac)
	for i := 0; i < numFac; i++ {
		ub[i] = 1.0
		core[i] = 0.22 // strictly inside ri([0,1]^9)
		intVars[i] = i
	}

	prob := StochasticBendersProblem{
		NumMaster:         numFac,
		MasterCost:        masterCost,
		MasterUpperBounds: ub,
		MasterIntegerVars: intVars,
		FixedRecourseW:    wFixed,
		Scenarios:         scenarios,
	}
	return prob, core
}

func TestTwoStageStochasticLShapedEqualityFarkasAndSingleVsMultiCut(t *testing.T) {
	prob := buildEqualityFormStochasticCapacityProblem()

	resMulti, err := SolveTwoStageStochasticBenders(prob, BendersConfig{
		CutMode:             CutModeMulti,
		UseMagnantiWong:     true,
		CorePoint:           []float64{0.8, 0.8, 0.8, 0.8, 0.8},
		GapTolerance:        1e-9,
		VerifyExtensiveForm: true,
	})
	if err != nil {
		t.Fatalf("SolveTwoStageStochasticBenders(multicut) failed: %v", err)
	}
	if resMulti.FeasibilityCutsGenerated == 0 || resMulti.OptimalityCutsGenerated == 0 {
		t.Fatalf("expected both Farkas feasibility and optimality cuts, got feas=%d opt=%d",
			resMulti.FeasibilityCutsGenerated, resMulti.OptimalityCutsGenerated)
	}
	if !resMulti.MonotoneLowerBoundsVerified || !resMulti.AllCutsValidAtOptimumVerified || !resMulti.ExtensiveFormVerified {
		t.Fatalf("failed L-Shaped multicut certificates: %+v", resMulti)
	}
	if resMulti.OptimalityGap > 1e-8 {
		t.Fatalf("expected optimality gap < 1e-8, got %.3e", resMulti.OptimalityGap)
	}

	resSingle, err := SolveTwoStageStochasticBenders(prob, BendersConfig{
		CutMode:             CutModeSingle,
		UseMagnantiWong:     true,
		CorePoint:           []float64{0.8, 0.8, 0.8, 0.8, 0.8},
		GapTolerance:        1e-9,
		VerifyExtensiveForm: true,
	})
	if err != nil {
		t.Fatalf("SolveTwoStageStochasticBenders(singlecut) failed: %v", err)
	}
	if math.Abs(resSingle.FinalUpperBound-resMulti.FinalUpperBound) > 1e-7 {
		t.Fatalf("singlecut objective %.8f != multicut objective %.8f", resSingle.FinalUpperBound, resMulti.FinalUpperBound)
	}
	if !resSingle.ExtensiveFormVerified || !resSingle.AllCutsValidAtOptimumVerified {
		t.Fatalf("failed L-Shaped singlecut certificates: %+v", resSingle)
	}
}

func TestMagnantiWongParetoCutDominanceAndFewerIterations(t *testing.T) {
	prob, core := buildDegenerateMultiCorridorMagnantiWongProblem()

	// 1. Direct Pareto-dominance check at degenerate generalist vertex xHat = [1, 0, ..., 0]
	xHat := []float64{1, 0, 0, 0, 0, 0, 0, 0, 0}
	sc0 := prob.Scenarios[0]
	mwCut, err := GenerateMagnantiWongCut(sc0, xHat, core)
	if err != nil {
		t.Fatalf("GenerateMagnantiWongCut failed: %v", err)
	}
	if !mwCut.ParetoStrengthened || mwCut.Kind != "optimality" {
		t.Fatalf("expected Pareto-strengthened optimality cut, got %+v", mwCut)
	}

	rhsHat := evalRhs(sc0.H, sc0.T, xHat)
	rhsCore := evalRhs(sc0.H, sc0.T, core)
	clCut, err := generateClassicalOptimalityCut(sc0, rhsHat, mwCut.SubproblemObjective, prob.NumMaster, 1, 0)
	if err != nil {
		t.Fatalf("generateClassicalOptimalityCut failed: %v", err)
	}

	// Both cuts must match Q_0(xHat) at xHat.
	mwAtXHat := mwCut.Intercept - dot(mwCut.SlopeX, xHat)
	clAtXHat := clCut.Intercept - dot(clCut.SlopeX, xHat)
	if math.Abs(mwAtXHat-mwCut.SubproblemObjective) > 1e-7 || math.Abs(clAtXHat-mwCut.SubproblemObjective) > 1e-7 {
		t.Fatalf("cut tightness mismatch at xHat: mw=%.8f cl=%.8f qStar=%.8f",
			mwAtXHat, clAtXHat, mwCut.SubproblemObjective)
	}

	// At core point x^0, Magnanti-Wong must strictly dominate the degenerate classical dual cut!
	clAtCore := dot(rhsCore, clCut.DualMultipliers)
	if mwCut.CorePointCutValue <= clAtCore+1.0 {
		t.Fatalf("expected Magnanti-Wong cut at core point (%.6f) to strictly dominate classical cut (%.6f)",
			mwCut.CorePointCutValue, clAtCore)
	}

	// Global cut validity check: mwCut must never overestimate true Q_0(x) at any feasible point.
	testPoints := [][]float64{
		{0, 1, 0, 0, 0, 0, 0, 0, 0},
		{0, 1, 1, 1, 1, 0, 0, 0, 0},
		core,
		{0, 1, 1, 1, 1, 1, 1, 1, 1},
	}
	for _, pt := range testPoints {
		_, qTrue, feas, err := solveLShapedPrimalSubproblem(sc0, evalRhs(sc0.H, sc0.T, pt))
		if err != nil || !feas {
			t.Fatalf("unexpected subproblem failure at test point: %v", err)
		}
		cutPred := mwCut.Intercept - dot(mwCut.SlopeX, pt)
		if cutPred > qTrue+1e-7 {
			t.Fatalf("Magnanti-Wong cut violated global underestimator property: cut=%.8f > trueQ=%.8f", cutPred, qTrue)
		}
	}

	// 2. Full Benders run: Magnanti-Wong must converge in measurably fewer master iterations than classical cuts!
	resClassical, err := SolveTwoStageStochasticBenders(prob, BendersConfig{
		CutMode:             CutModeMulti,
		UseMagnantiWong:     false,
		GapTolerance:        1e-10,
		VerifyExtensiveForm: true,
	})
	if err != nil {
		t.Fatalf("classical Benders failed: %v", err)
	}

	resMW, err := SolveTwoStageStochasticBenders(prob, BendersConfig{
		CutMode:             CutModeMulti,
		UseMagnantiWong:     true,
		CorePoint:           core,
		GapTolerance:        1e-10,
		VerifyExtensiveForm: true,
	})
	if err != nil {
		t.Fatalf("Magnanti-Wong Benders failed: %v", err)
	}

	if math.Abs(resMW.FinalUpperBound-resClassical.FinalUpperBound) > 1e-7 {
		t.Fatalf("MW optimum %.9f != classical optimum %.9f", resMW.FinalUpperBound, resClassical.FinalUpperBound)
	}
	if resMW.OptimalityGap >= 1e-8 || resClassical.OptimalityGap >= 1e-8 {
		t.Fatalf("expected gaps < 1e-8, got MW=%.3e classical=%.3e", resMW.OptimalityGap, resClassical.OptimalityGap)
	}
	if resMW.Iterations >= resClassical.Iterations {
		t.Fatalf("expected Magnanti-Wong iterations (%d) < classical iterations (%d)",
			resMW.Iterations, resClassical.Iterations)
	}
	t.Logf("Magnanti-Wong converged in %d iterations (%d cuts) vs Classical %d iterations (%d cuts); objective=%.6f gap=%.2e",
		resMW.Iterations, resMW.OptimalityCutsGenerated,
		resClassical.Iterations, resClassical.OptimalityCutsGenerated,
		resMW.FinalUpperBound, resMW.OptimalityGap)
}

func buildTreasuryCollateralRequest() StochasticCollateralRequest {
	return StochasticCollateralRequest{
		BaseCurrency:              "USD",
		TotalCollateralBudgetBase: 195.0, // $195M HQLA pre-positioning cap across all 5 currencies
		Currencies: []CollateralCurrencySpec{
			{
				Currency:              "USD",
				SpotFXToBase:          1.00,
				CashCarryCostRate:     0.0035,
				CreditLineFeeRate:     0.0020,
				MinCashCollateral:     15.0,
				MaxCashCollateral:     110.0,
				MaxCreditLine:         80.0,
				MaxEmergencyLiquidity: 20.0, // capped discount window -> triggers Farkas cuts when x=0!
				EmergencyPenaltyRate:  0.095,
			},
			{
				Currency:              "EUR",
				SpotFXToBase:          1.08,
				CashCarryCostRate:     0.0030,
				CreditLineFeeRate:     0.0018,
				MinCashCollateral:     10.0,
				MaxCashCollateral:     90.0,
				MaxCreditLine:         65.0,
				MaxEmergencyLiquidity: 15.0,
				EmergencyPenaltyRate:  0.090,
			},
			{
				Currency:              "GBP",
				SpotFXToBase:          1.27,
				CashCarryCostRate:     0.0040,
				CreditLineFeeRate:     0.0022,
				MaxCashCollateral:     60.0,
				MaxCreditLine:         45.0,
				MaxEmergencyLiquidity: 12.0,
				EmergencyPenaltyRate:  0.100,
			},
			{
				Currency:              "JPY",
				SpotFXToBase:          0.0067, // per 1 JPY-million unit
				CashCarryCostRate:     0.0012,
				CreditLineFeeRate:     0.0010,
				MaxCashCollateral:     6000.0,
				MaxCreditLine:         4500.0,
				MaxEmergencyLiquidity: 1200.0,
				EmergencyPenaltyRate:  0.080,
			},
			{
				Currency:              "CHF",
				SpotFXToBase:          1.13,
				CashCarryCostRate:     0.0025,
				CreditLineFeeRate:     0.0016,
				MaxCashCollateral:     45.0,
				MaxCreditLine:         35.0,
				MaxEmergencyLiquidity: 10.0,
				EmergencyPenaltyRate:  0.085,
			},
		},
		Scenarios: []CollateralStressScenario{
			{
				Name:        "baseline_clearing",
				Probability: 0.40,
				MarginObligations: map[string]float64{
					"USD": 55.0, "EUR": 38.0, "GBP": 22.0, "JPY": 2800.0, "CHF": 16.0,
				},
				StressedFXToBase: map[string]float64{
					"USD": 1.00, "EUR": 1.08, "GBP": 1.27, "JPY": 0.0067, "CHF": 1.13,
				},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.00, "EUR": 0.01, "GBP": 0.01, "JPY": 0.01, "CHF": 0.01},
				CreditLineDrawRate:    map[string]float64{"USD": 0.012, "EUR": 0.011, "GBP": 0.014, "JPY": 0.006, "CHF": 0.009},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.0035,
			},
			{
				Name:        "usd_funding_squeeze",
				Probability: 0.25,
				MarginObligations: map[string]float64{
					"USD": 115.0, "EUR": 44.0, "GBP": 26.0, "JPY": 3100.0, "CHF": 18.0,
				},
				StressedFXToBase: map[string]float64{
					"USD": 1.00, "EUR": 1.02, "GBP": 1.19, "JPY": 0.0061, "CHF": 1.10,
				},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.00, "EUR": 0.02, "GBP": 0.02, "JPY": 0.02, "CHF": 0.015},
				CreditLineDrawRate:    map[string]float64{"USD": 0.028, "EUR": 0.015, "GBP": 0.018, "JPY": 0.008, "CHF": 0.012},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.0060,
			},
			{
				Name:        "european_sovereign_widening",
				Probability: 0.20,
				MarginObligations: map[string]float64{
					"USD": 70.0, "EUR": 88.0, "GBP": 48.0, "JPY": 3200.0, "CHF": 28.0,
				},
				StressedFXToBase: map[string]float64{
					"USD": 1.00, "EUR": 0.99, "GBP": 1.15, "JPY": 0.0069, "CHF": 1.19,
				},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.00, "EUR": 0.04, "GBP": 0.035, "JPY": 0.015, "CHF": 0.01},
				CreditLineDrawRate:    map[string]float64{"USD": 0.016, "EUR": 0.031, "GBP": 0.029, "JPY": 0.008, "CHF": 0.013},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.0055,
			},
			{
				Name:        "global_haven_flight_jpy_chf",
				Probability: 0.15,
				MarginObligations: map[string]float64{
					"USD": 95.0, "EUR": 62.0, "GBP": 38.0, "JPY": 6200.0, "CHF": 42.0,
				},
				StressedFXToBase: map[string]float64{
					"USD": 1.00, "EUR": 1.04, "GBP": 1.20, "JPY": 0.0076, "CHF": 1.24,
				},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.01, "EUR": 0.025, "GBP": 0.03, "JPY": 0.01, "CHF": 0.005},
				CreditLineDrawRate:    map[string]float64{"USD": 0.024, "EUR": 0.022, "GBP": 0.025, "JPY": 0.019, "CHF": 0.021},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.0075,
			},
		},
		Config: BendersConfig{
			CutMode:             CutModeMulti,
			UseMagnantiWong:     true,
			GapTolerance:        1e-10,
			VerifyExtensiveForm: true,
		},
	}
}

func TestOptimizeStochasticCollateralAllocation(t *testing.T) {
	req := buildTreasuryCollateralRequest()
	res, err := OptimizeStochasticCollateralAllocation(req)
	if err != nil {
		t.Fatalf("OptimizeStochasticCollateralAllocation failed: %v", err)
	}

	if res.PrimalDualOptimalityGap >= 1e-8 {
		t.Fatalf("expected primal-dual optimality gap < 1e-8, got %.3e", res.PrimalDualOptimalityGap)
	}
	if !res.BendersResult.ExtensiveFormVerified || !res.BendersResult.MonotoneLowerBoundsVerified ||
		!res.BendersResult.AllCutsValidAtOptimumVerified {
		t.Fatalf("unexpected Benders certificates on collateral allocation: %+v", res.BendersResult)
	}
	if res.BendersResult.FeasibilityCutsGenerated == 0 {
		t.Fatalf("expected Farkas feasibility cuts when capped emergency windows cannot cover stressed margin calls alone")
	}

	// Verify Stage-1 global USD collateral budget is respected.
	var usedBudget float64
	for _, sp := range req.Currencies {
		usedBudget += sp.SpotFXToBase * res.PrePositionedCash[sp.Currency]
	}
	if usedBudget > req.TotalCollateralBudgetBase+1e-7 {
		t.Fatalf("collateral budget exceeded: %.8f > %.8f", usedBudget, req.TotalCollateralBudgetBase)
	}
	t.Logf("Collateral allocation optimal cost=%.6f USD-M (stage1=%.6f, E[recourse]=%.6f), budgetUsed=%.2f/%.2f, gap=%.2e, feasCuts=%d, optCuts=%d",
		res.TotalExpectedCost, res.FirstStagePrePositionCost, res.ExpectedStressedRecourseCost,
		usedBudget, req.TotalCollateralBudgetBase, res.PrimalDualOptimalityGap,
		res.BendersResult.FeasibilityCutsGenerated, res.BendersResult.OptimalityCutsGenerated)
}

func TestLShapedValidationErrors(t *testing.T) {
	if _, err := SolveTwoStageStochasticBenders(StochasticBendersProblem{}, BendersConfig{}); !errors.Is(err, ErrInvalidProblem) {
		t.Fatalf("expected ErrInvalidProblem, got %v", err)
	}
	if _, err := GenerateMagnantiWongCut(StochasticScenario{}, nil, nil); !errors.Is(err, ErrInvalidProblem) {
		t.Fatalf("expected ErrInvalidProblem on empty GenerateMagnantiWongCut, got %v", err)
	}
	if _, err := OptimizeStochasticCollateralAllocation(StochasticCollateralRequest{}); !errors.Is(err, ErrInvalidProblem) {
		t.Fatalf("expected ErrInvalidProblem on empty OptimizeStochasticCollateralAllocation, got %v", err)
	}
}

func BenchmarkSolveTwoStageStochasticBendersMultiCut(b *testing.B) {
	prob, core := buildDegenerateMultiCorridorMagnantiWongProblem()
	cfg := BendersConfig{
		CutMode:         CutModeMulti,
		UseMagnantiWong: true,
		CorePoint:       core,
		GapTolerance:    1e-9,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SolveTwoStageStochasticBenders(prob, cfg)
		if err != nil || res.OptimalityGap >= 1e-8 {
			b.Fatalf("benchmark solve failed: err=%v gap=%v", err, res.OptimalityGap)
		}
	}
}

func BenchmarkGenerateMagnantiWongCut(b *testing.B) {
	prob, core := buildDegenerateMultiCorridorMagnantiWongProblem()
	xHat := []float64{1, 0, 0, 0, 0, 0, 0, 0, 0}
	sc0 := prob.Scenarios[0]
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cut, err := GenerateMagnantiWongCut(sc0, xHat, core)
		if err != nil || !cut.ParetoStrengthened {
			b.Fatalf("GenerateMagnantiWongCut failed: %v", err)
		}
	}
}

func BenchmarkOptimizeStochasticCollateralAllocation(b *testing.B) {
	req := buildTreasuryCollateralRequest()
	req.Config.VerifyExtensiveForm = false
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := OptimizeStochasticCollateralAllocation(req)
		if err != nil || res.PrimalDualOptimalityGap >= 1e-8 {
			b.Fatalf("OptimizeStochasticCollateralAllocation failed: err=%v gap=%v", err, res.PrimalDualOptimalityGap)
		}
	}
}
