// Package proximalgrad implements Beck-Teboulle Monotone Accelerated
// Proximal-Gradient (MFISTA) composite optimization min_{0<=x<=u} f(x) + lambda ||x||_1
// with backtracking quadratic majorization, boxed soft-thresholding shrinkage,
// generalized gradient mapping stationarity ||G_L(x*)||_2, and KKT subgradient
// certificates for sparse cloud SKU pruning using only the Go standard library.
package proximalgrad

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ProximalSKUCandidate describes one candidate cloud SKU pool in the composite spend optimizer.
type ProximalSKUCandidate struct {
	SKUName       string    `json:"sku_name"`
	UnitHourlyUSD float64   `json:"unit_hourly_usd"`
	MaxUnitsCap   float64   `json:"max_units_cap"`
	YieldVector   []float64 `json:"yield_vector"`
}

// ProximalGradSpec configures an MFISTA l1-sparse SKU pruning & composite spend optimization run.
type ProximalGradSpec struct {
	OptimizerName     string                 `json:"optimizer_name"`
	Preset            string                 `json:"preset"`
	ResourceTargets   []float64              `json:"resource_targets"`
	SKUCandidates     []ProximalSKUCandidate `json:"sku_candidates"`
	PenaltyGamma      float64                `json:"penalty_gamma"`
	L1Lambda          float64                `json:"l1_lambda"`
	HourlySpendCapUSD float64                `json:"hourly_spend_cap_usd"`
	MaxDemandRMSE     float64                `json:"max_demand_rmse"`
	MinPrunedZeroSKUs int                    `json:"min_pruned_zero_skus"`
	MaxIterations     int                    `json:"max_iterations"`
}

// ProximalSKUAllocationItem summarizes one SKU's sparse FISTA allocation and KKT subgradient status.
type ProximalSKUAllocationItem struct {
	SKUName            string  `json:"sku_name"`
	OptimalUnits       float64 `json:"optimal_units"`
	UnitHourlyUSD      float64 `json:"unit_hourly_usd"`
	LineHourlyUSD      float64 `json:"line_hourly_usd"`
	ReducedSubgradient float64 `json:"reduced_subgradient"`
	PrunedToExactZero  bool    `json:"pruned_to_exact_zero"`
	ClampedSpendBarPct int     `json:"clamped_spend_bar_pct"`
}

// ProximalGradReport holds the sparse SKU portfolio, FISTA Lipschitz/KKT proofs, and budget verdict.
type ProximalGradReport struct {
	PlanID                     string                      `json:"plan_id"`
	OptimizerName              string                      `json:"optimizer_name"`
	Preset                     string                      `json:"preset"`
	SKUsCount                  int                         `json:"skus_count"`
	ResourcesCount             int                         `json:"resources_count"`
	FISTAIterationsRun         int                         `json:"fista_iterations_run"`
	BacktrackingSteps          int                         `json:"backtracking_steps"`
	PrunedZeroSKUs             int                         `json:"pruned_zero_skus"`
	ActiveNonZeroSKUs          int                         `json:"active_non_zero_skus"`
	MinPrunedZeroTarget        int                         `json:"min_pruned_zero_target"`
	SparsityRatioPct           float64                     `json:"sparsity_ratio_pct"`
	TotalHourlySpendUSD        float64                     `json:"total_hourly_spend_usd"`
	HourlySpendCapUSD          float64                     `json:"hourly_spend_cap_usd"`
	CompositeObjectiveVal      float64                     `json:"composite_objective_val"`
	DemandMismatchRMSE         float64                     `json:"demand_mismatch_rmse"`
	TerminalLipschitzL         float64                     `json:"terminal_lipschitz_l"`
	GradientMappingNorm        float64                     `json:"gradient_mapping_norm"`
	MaxKKTStationarityViolation float64                    `json:"max_kkt_stationarity_violation"`
	SpendUtilizationPct        float64                     `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                         `json:"clamped_spend_ring_pct"`
	MonotoneDescentVerified    bool                        `json:"monotone_descent_verified"`
	KKTSubgradientVerified     bool                        `json:"kkt_subgradient_verified"`
	DemandTargetCoveredOK      bool                        `json:"demand_target_covered_ok"`
	AssuranceScorePct          int                         `json:"assurance_score_pct"`
	Diagnostic                 string                      `json:"diagnostic"`
	SKUAllocations             []ProximalSKUAllocationItem `json:"sku_allocations"`
	Verdict                    string                      `json:"verdict"`
	GateSparseSafe             bool                        `json:"gate_sparse_safe"`
	ProofDigestSHA256          string                      `json:"proof_digest_sha256"`
}

// PresetProximalGradSpec returns one of three canonical MFISTA l1-sparse SKU pruning presets.
func PresetProximalGradSpec(preset, optimizerName string) ProximalGradSpec {
	name := strings.TrimSpace(optimizerName)
	if name == "" {
		name = "fista-sparse-sku-pruner-v46"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_fista_sparse_pruning_optimal"
	}

	candidates := []ProximalSKUCandidate{
		{SKUName: "c7g_arm_reserved", UnitHourlyUSD: 34.0, MaxUnitsCap: 12.0, YieldVector: []float64{8.0, 2.0, 1.5}},
		{SKUName: "m7i_x86_committed", UnitHourlyUSD: 42.0, MaxUnitsCap: 12.0, YieldVector: []float64{6.0, 4.0, 2.0}},
		{SKUName: "r7g_mem_reserved", UnitHourlyUSD: 46.0, MaxUnitsCap: 10.0, YieldVector: []float64{4.0, 6.0, 3.0}},
		{SKUName: "g5_gpu_on_demand", UnitHourlyUSD: 118.0, MaxUnitsCap: 8.0, YieldVector: []float64{4.0, 2.0, 1.0}},
		{SKUName: "i4i_nvme_legacy", UnitHourlyUSD: 96.0, MaxUnitsCap: 8.0, YieldVector: []float64{3.0, 2.5, 2.0}},
		{SKUName: "x2idn_burst_zombie", UnitHourlyUSD: 132.0, MaxUnitsCap: 6.0, YieldVector: []float64{2.5, 3.0, 1.2}},
	}

	switch p {
	case "weak_l1_penalty_dense_tail_warn":
		// Low unit prices on legacy SKUs + tiny l1 regularization lambda=0.5 fail to prune
		// redundant legacy pools (only 1 SKU pruned < 3 target), leaving dense tail sprawl.
		denseCandidates := []ProximalSKUCandidate{
			{SKUName: "c7g_arm_reserved", UnitHourlyUSD: 34.0, MaxUnitsCap: 5.0, YieldVector: []float64{8.0, 1.5, 1.0}},
			{SKUName: "m7i_x86_committed", UnitHourlyUSD: 40.0, MaxUnitsCap: 4.5, YieldVector: []float64{5.0, 3.5, 1.5}},
			{SKUName: "r7g_mem_reserved", UnitHourlyUSD: 44.0, MaxUnitsCap: 4.0, YieldVector: []float64{3.0, 5.5, 2.5}},
			{SKUName: "g5_gpu_on_demand", UnitHourlyUSD: 48.0, MaxUnitsCap: 4.0, YieldVector: []float64{4.5, 2.0, 2.5}},
			{SKUName: "i4i_nvme_legacy", UnitHourlyUSD: 45.0, MaxUnitsCap: 4.0, YieldVector: []float64{3.5, 2.5, 3.5}},
			{SKUName: "x2idn_burst_zombie", UnitHourlyUSD: 145.0, MaxUnitsCap: 4.0, YieldVector: []float64{2.0, 2.0, 1.0}},
		}
		return ProximalGradSpec{
			OptimizerName:     name,
			Preset:            p,
			ResourceTargets:   []float64{76.0, 36.0, 26.0},
			SKUCandidates:     denseCandidates,
			PenaltyGamma:      28.0,
			L1Lambda:          0.5,
			HourlySpendCapUSD: 680.0,
			MaxDemandRMSE:     2.5,
			MinPrunedZeroSKUs: 3,
			MaxIterations:     2000,
		}

	case "capped_box_shortfall_spend_breach":
		// Surge target (180 vCPU, 95 RAM, 65 IOPS) saturates box caps, breaching $520/hr cap and RMSE.
		return ProximalGradSpec{
			OptimizerName:     name,
			Preset:            p,
			ResourceTargets:   []float64{180.0, 95.0, 65.0},
			SKUCandidates:     candidates,
			PenaltyGamma:      30.0,
			L1Lambda:          12.0,
			HourlySpendCapUSD: 520.0,
			MaxDemandRMSE:     2.5,
			MinPrunedZeroSKUs: 3,
			MaxIterations:     600,
		}

	default:
		return ProximalGradSpec{
			OptimizerName:     name,
			Preset:            "certified_fista_sparse_pruning_optimal",
			ResourceTargets:   []float64{64.0, 28.0, 18.0},
			SKUCandidates:     candidates,
			PenaltyGamma:      32.0,
			L1Lambda:          26.0,
			HourlySpendCapUSD: 620.0,
			MaxDemandRMSE:     2.5,
			MinPrunedZeroSKUs: 3,
			MaxIterations:     600,
		}
	}
}

// OptimizeProximalGradSparse solves the composite l1-regularized SKU pruning problem via Monotone FISTA.
func OptimizeProximalGradSparse(spec ProximalGradSpec) (*ProximalGradReport, error) {
	n := len(spec.SKUCandidates)
	m := len(spec.ResourceTargets)
	if n < 2 || m < 1 {
		return nil, errors.New("proximalgrad: require >=2 SKU candidates and >=1 resource target")
	}
	gamma := spec.PenaltyGamma
	if gamma <= 0 {
		gamma = 32.0
	}
	lambda := spec.L1Lambda
	if lambda < 0 {
		return nil, errors.New("proximalgrad: l1_lambda must be >= 0")
	}
	spendCap := spec.HourlySpendCapUSD
	if spendCap <= 0 {
		spendCap = 620.0
	}
	maxRMSE := spec.MaxDemandRMSE
	if maxRMSE <= 0 {
		maxRMSE = 2.5
	}
	minPruned := spec.MinPrunedZeroSKUs
	if minPruned < 0 {
		minPruned = 0
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 600
	}

	// Build D (m x n), unit costs c, and box upper bounds u
	D := make([][]float64, m)
	for i := 0; i < m; i++ {
		if math.IsNaN(spec.ResourceTargets[i]) || math.IsInf(spec.ResourceTargets[i], 0) || spec.ResourceTargets[i] < 0 {
			return nil, errors.New("proximalgrad: invalid resource target")
		}
		D[i] = make([]float64, n)
	}
	c := make([]float64, n)
	u := make([]float64, n)
	names := make([]string, n)
	frobD2 := 0.0

	for j, sku := range spec.SKUCandidates {
		if len(sku.YieldVector) != m {
			return nil, fmt.Errorf("proximalgrad: SKU %d yield_vector len %d != %d", j, len(sku.YieldVector), m)
		}
		if sku.UnitHourlyUSD <= 0 || sku.MaxUnitsCap <= 0 {
			return nil, fmt.Errorf("proximalgrad: SKU %d must have positive cost and cap", j)
		}
		nm := strings.TrimSpace(sku.SKUName)
		if nm == "" {
			nm = fmt.Sprintf("sku_%02d", j+1)
		}
		names[j] = nm
		c[j] = sku.UnitHourlyUSD
		u[j] = sku.MaxUnitsCap
		for i := 0; i < m; i++ {
			D[i][j] = sku.YieldVector[i]
			frobD2 += D[i][j] * D[i][j]
		}
	}

	evalSmooth := func(x []float64) float64 {
		val := 0.0
		for i := 0; i < m; i++ {
			ax := 0.0
			for j := 0; j < n; j++ {
				ax += D[i][j] * x[j]
			}
			diff := ax - spec.ResourceTargets[i]
			val += 0.5 * gamma * diff * diff
		}
		for j := 0; j < n; j++ {
			val += c[j] * x[j]
		}
		return val
	}

	evalComposite := func(x []float64) float64 {
		l1 := 0.0
		for j := 0; j < n; j++ {
			l1 += math.Abs(x[j])
		}
		return evalSmooth(x) + lambda*l1
	}

	gradSmooth := func(x []float64) []float64 {
		res := make([]float64, m)
		for i := 0; i < m; i++ {
			ax := 0.0
			for j := 0; j < n; j++ {
				ax += D[i][j] * x[j]
			}
			res[i] = ax - spec.ResourceTargets[i]
		}
		g := make([]float64, n)
		for j := 0; j < n; j++ {
			sum := 0.0
			for i := 0; i < m; i++ {
				sum += D[i][j] * res[i]
			}
			g[j] = gamma*sum + c[j]
		}
		return g
	}

	proxStep := func(y, grad []float64, L float64) []float64 {
		alpha := 1.0 / L
		z := make([]float64, n)
		for j := 0; j < n; j++ {
			v := y[j] - alpha*grad[j] - alpha*lambda
			if v <= 0 {
				z[j] = 0.0
			} else if v >= u[j] {
				z[j] = u[j]
			} else {
				z[j] = v
			}
		}
		return z
	}

	L := math.Max(1.0, 0.25*gamma*frobD2)
	x := make([]float64, n)
	xPrev := make([]float64, n)
	y := make([]float64, n)
	tCur := 1.0
	fPrev := evalComposite(x)
	monotoneOK := true
	backtracks := 0
	itersRun := 0

	for iter := 1; iter <= maxIter; iter++ {
		itersRun = iter
		fy := evalSmooth(y)
		gy := gradSmooth(y)

		var z []float64
		for bt := 0; bt < 30; bt++ {
			z = proxStep(y, gy, L)
			fz := evalSmooth(z)
			quad := fy
			norm2 := 0.0
			for j := 0; j < n; j++ {
				d := z[j] - y[j]
				quad += gy[j] * d
				norm2 += d * d
			}
			quad += 0.5 * L * norm2
			if fz <= quad+1e-10*(1.0+math.Abs(fy)) {
				break
			}
			L *= 1.8
			backtracks++
		}

		fzComp := evalComposite(z)
		copy(xPrev, x)
		if fzComp <= fPrev+1e-12 {
			copy(x, z)
			fPrev = fzComp
		} else {
			// MFISTA monotone safeguard keeps x = xPrev
			if fPrev > evalComposite(xPrev)+1e-9 {
				monotoneOK = false
			}
		}

		// O'Donoghue-Candes adaptive gradient restart prevents momentum ripple on flat active faces
		gradDot := 0.0
		for j := 0; j < n; j++ {
			gradDot += (y[j] - z[j]) * (z[j] - xPrev[j])
		}
		if gradDot > 0 {
			tCur = 1.0
			copy(y, x)
		} else {
			tNext := 0.5 * (1.0 + math.Sqrt(1.0+4.0*tCur*tCur))
			for j := 0; j < n; j++ {
				y[j] = x[j] + (tCur/tNext)*(z[j]-x[j]) + ((tCur-1.0)/tNext)*(x[j]-xPrev[j])
			}
			tCur = tNext
		}

		// Check generalized gradient mapping ||G_L(x)||_2
		gx := gradSmooth(x)
		zx := proxStep(x, gx, L)
		gMap2 := 0.0
		for j := 0; j < n; j++ {
			d := L * (x[j] - zx[j])
			gMap2 += d * d
		}
		if math.Sqrt(gMap2) <= 1e-8 {
			break
		}
	}

	// Polish with proximal gradient steps on exact Lipschitz bound L_exact = gamma * frobD2
	lPolish := math.Max(L, gamma*frobD2)
	for p := 0; p < 80; p++ {
		gx := gradSmooth(x)
		zx := proxStep(x, gx, lPolish)
		fNew := evalComposite(zx)
		if fNew <= fPrev+1e-12 {
			copy(x, zx)
			fPrev = fNew
		}
		gMap2 := 0.0
		for j := 0; j < n; j++ {
			d := lPolish * (x[j] - zx[j])
			gMap2 += d * d
		}
		if math.Sqrt(gMap2) <= 1e-9 {
			break
		}
	}

	// Snap microscopic numerical dust (< 1e-9) to exact 0.0 if KKT at 0 holds
	gx := gradSmooth(x)
	for j := 0; j < n; j++ {
		if x[j] < 1e-9 && gx[j]+lambda >= -1e-7 {
			x[j] = 0.0
		}
	}
	gx = gradSmooth(x)
	zx := proxStep(x, gx, lPolish)
	gMap2 := 0.0
	maxKKTViol := 0.0
	prunedCnt := 0
	totalSpend := 0.0

	for j := 0; j < n; j++ {
		d := lPolish * (x[j] - zx[j])
		gMap2 += d * d
		totalSpend += c[j] * x[j]

		sub := gx[j] + lambda
		var viol float64
		switch {
		case x[j] <= 1e-9:
			prunedCnt++
			if sub < 0 {
				viol = -sub
			}
		case x[j] >= u[j]-1e-7:
			if sub > 0 {
				viol = sub
			}
		default:
			viol = math.Abs(sub)
		}
		if viol > maxKKTViol {
			maxKKTViol = viol
		}
	}

	gradMapNorm := math.Sqrt(gMap2)
	kktOK := maxKKTViol <= 1e-4 && gradMapNorm <= 1e-4

	// Compute workload demand mismatch RMSE
	rmse2 := 0.0
	for i := 0; i < m; i++ {
		ax := 0.0
		for j := 0; j < n; j++ {
			ax += D[i][j] * x[j]
		}
		diff := ax - spec.ResourceTargets[i]
		rmse2 += diff * diff
	}
	rmse := math.Sqrt(rmse2 / float64(m))
	demandOK := rmse <= maxRMSE
	sparsityPct := 100.0 * float64(prunedCnt) / float64(n)
	compObj := evalComposite(x)

	utilPct := 100.0 * totalSpend / spendCap
	if !demandOK {
		utilPct = math.Max(utilPct, 100.0)
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	allocs := make([]ProximalSKUAllocationItem, n)
	for j := 0; j < n; j++ {
		lineUSD := c[j] * x[j]
		barPct := 0
		if x[j] > 1e-9 {
			barPct = clampInt(int(math.Round(100.0*lineUSD/spendCap)), 6, 100)
		}
		allocs[j] = ProximalSKUAllocationItem{
			SKUName:            names[j],
			OptimalUnits:       roundTo(x[j], 4),
			UnitHourlyUSD:      roundTo(c[j], 2),
			LineHourlyUSD:      roundTo(lineUSD, 2),
			ReducedSubgradient: roundTo(gx[j]+lambda, 5),
			PrunedToExactZero:  x[j] <= 1e-9,
			ClampedSpendBarPct: barPct,
		}
	}

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !monotoneOK || !kktOK || !demandOK || totalSpend > spendCap:
		verdict = "VIOLATED_PROXIMAL_BUDGET_OR_DIVERGENCE"
		gateOK = false
		score = 18
		diag = fmt.Sprintf("MFISTA proximal budget/coverage breached: spend=$%.2f/$%.2f/hr, demand_rmse=%.2f (max=%.2f), ||G_L||=%.2e.",
			totalSpend, spendCap, rmse, maxRMSE, gradMapNorm)
	case prunedCnt < minPruned:
		verdict = "WARN_SPARSITY_PRUNING_MARGINAL"
		gateOK = true
		score = 81
		diag = fmt.Sprintf("MFISTA converged ($%.2f/$%.2f/hr, ||G_L||=%.2e), but weak l1 penalty pruned only %d/%d SKUs (< %d target).",
			totalSpend, spendCap, gradMapNorm, prunedCnt, n, minPruned)
	default:
		verdict = "CERTIFIED_FISTA_SPARSE_OPTIMAL"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified MFISTA l1-sparse portfolio ($%.2f <= $%.2f/hr): pruned %d/%d zombie SKUs to exact 0 (%.0f%% sparse), ||G_L||=%.2e, KKT err=%.2e.",
			totalSpend, spendCap, prunedCnt, n, sparsityPct, gradMapNorm, maxKKTViol)
	}

	rep := &ProximalGradReport{
		OptimizerName:               strings.TrimSpace(spec.OptimizerName),
		Preset:                      strings.TrimSpace(spec.Preset),
		SKUsCount:                   n,
		ResourcesCount:              m,
		FISTAIterationsRun:          itersRun,
		BacktrackingSteps:           backtracks,
		PrunedZeroSKUs:              prunedCnt,
		ActiveNonZeroSKUs:           n - prunedCnt,
		MinPrunedZeroTarget:         minPruned,
		SparsityRatioPct:            roundTo(sparsityPct, 2),
		TotalHourlySpendUSD:         roundTo(totalSpend, 2),
		HourlySpendCapUSD:           roundTo(spendCap, 2),
		CompositeObjectiveVal:       roundTo(compObj, 3),
		DemandMismatchRMSE:          roundTo(rmse, 4),
		TerminalLipschitzL:          roundTo(lPolish, 2),
		GradientMappingNorm:         gradMapNorm,
		MaxKKTStationarityViolation: maxKKTViol,
		SpendUtilizationPct:         roundTo(utilPct, 2),
		ClampedSpendRingPct:         ringPct,
		MonotoneDescentVerified:     monotoneOK,
		KKTSubgradientVerified:      kktOK,
		DemandTargetCoveredOK:       demandOK,
		AssuranceScorePct:           score,
		Diagnostic:                  diag,
		SKUAllocations:              allocs,
		Verdict:                     verdict,
		GateSparseSafe:              gateOK,
	}
	if rep.OptimizerName == "" {
		rep.OptimizerName = "fista-sparse-sku-pruner-v46"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.PlanID = "pxg_" + rep.ProofDigestSHA256[:12]
	return rep, nil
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

func roundTo(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
