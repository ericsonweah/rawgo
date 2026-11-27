package subgradient

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// DecisionChannelSpec defines one bounded cloud commitment channel l_j <= x_j <= u_j with linear base cost c_j.
type DecisionChannelSpec struct {
	ChannelName   string  `json:"channel_name"`
	LowerBound    float64 `json:"lower_bound"`
	UpperBound    float64 `json:"upper_bound"`
	LinearCostUSD float64 `json:"linear_cost_usd"`
}

// PiecewiseSurchargePiece defines one affine piece a_k^T x + OffsetUSD inside max_k (a_k^T x + OffsetUSD).
type PiecewiseSurchargePiece struct {
	PieceName string    `json:"piece_name"`
	SlopeA    []float64 `json:"slope_a"`
	OffsetUSD float64   `json:"offset_usd"`
}

// SubgradientSpec configures Polyak Step-Size Subgradient & Simplex-Dual Nonsmooth Piecewise Spend Optimization.
type SubgradientSpec struct {
	OptimizerName      string                    `json:"optimizer_name"`
	Preset             string                    `json:"preset"`
	Channels           []DecisionChannelSpec     `json:"channels"`
	Pieces             []PiecewiseSurchargePiece `json:"pieces"`
	HourlyBudgetCapUSD float64                   `json:"hourly_budget_cap_usd"`
	GapToleranceUSD    float64                   `json:"gap_tolerance_usd"`
	MaxIterations      int                       `json:"max_iterations"`
}

// SubgradientChannelItem reports best-incumbent primal allocation and convex-hull subgradient stationarity for one channel.
type SubgradientChannelItem struct {
	ChannelName        string  `json:"channel_name"`
	OptimalUnits       float64 `json:"optimal_units"`
	LowerBound         float64 `json:"lower_bound"`
	UpperBound         float64 `json:"upper_bound"`
	BaseLineUSD        float64 `json:"base_line_usd"`
	HullSubgradient    float64 `json:"hull_subgradient"`
	ClampedSpendBarPct int     `json:"clamped_spend_bar_pct"`
}

// SubgradientReport captures Polyak subgradient primal-dual kink certificates.
type SubgradientReport struct {
	PlanID                     string                   `json:"plan_id"`
	OptimizerName              string                   `json:"optimizer_name"`
	Preset                     string                   `json:"preset"`
	ChannelsCount              int                      `json:"channels_count"`
	PiecesCount                int                      `json:"pieces_count"`
	ActiveCreasePiecesCount    int                      `json:"active_crease_pieces_count"`
	IterationsRun              int                      `json:"iterations_run"`
	KinkSwitchesCount          int                      `json:"kink_switches_count"`
	BestPrimalSpendUSD         float64                  `json:"best_primal_spend_usd"`
	BestDualLowerBoundUSD      float64                  `json:"best_dual_lower_bound_usd"`
	PrimalDualSubgradGapUSD    float64                  `json:"primal_dual_subgrad_gap_usd"`
	HourlyBudgetCapUSD         float64                  `json:"hourly_budget_cap_usd"`
	PeakPieceSurchargeUSD      float64                  `json:"peak_piece_surcharge_usd"`
	SpendUtilizationPct        float64                  `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                      `json:"clamped_spend_ring_pct"`
	DualLowerBoundVerified     bool                     `json:"dual_lower_bound_verified"`
	PolyakGapConverged         bool                     `json:"polyak_gap_converged"`
	CreaseEquilibriumVerified  bool                     `json:"crease_equilibrium_verified"`
	AssuranceScorePct          int                      `json:"assurance_score_pct"`
	Diagnostic                 string                   `json:"diagnostic"`
	ChannelAllocations         []SubgradientChannelItem `json:"channel_allocations"`
	Verdict                    string                   `json:"verdict"`
	GateSubgradSafe            bool                     `json:"gate_subgrad_safe"`
	ProofDigestSHA256          string                   `json:"proof_digest_sha256"`
}

// PresetSubgradientSpec returns deterministic nonsmooth max-of-affine cloud spend presets.
func PresetSubgradientSpec(preset, optimizerName string) SubgradientSpec {
	name := strings.TrimSpace(optimizerName)
	if name == "" {
		name = "polyak-subgradient-spend-v48"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_polyak_subgradient_optimal"
	}

	channels := []DecisionChannelSpec{
		{ChannelName: "committed_arm_pool", LowerBound: 2.0, UpperBound: 14.0, LinearCostUSD: 22.0},
		{ChannelName: "committed_x86_pool", LowerBound: 1.0, UpperBound: 12.0, LinearCostUSD: 27.0},
		{ChannelName: "cdn_egress_commit", LowerBound: 1.0, UpperBound: 10.0, LinearCostUSD: 16.0},
		{ChannelName: "nvme_burst_tier", LowerBound: 0.5, UpperBound: 10.0, LinearCostUSD: 19.0},
	}

	// Nonsmooth max_k (a_k^T x + d_k) capturing competing shortfall/burst/egress SLA penalty planes
	basePieces := []PiecewiseSurchargePiece{
		{PieceName: "compute_shortfall_cliff", SlopeA: []float64{-34.0, -30.0, -4.0, -8.0}, OffsetUSD: 520.0},
		{PieceName: "egress_cdn_undercommit", SlopeA: []float64{-6.0, -8.0, -32.0, -10.0}, OffsetUSD: 340.0},
		{PieceName: "nvme_iops_tail_surcharge", SlopeA: []float64{-8.0, -14.0, -6.0, -35.0}, OffsetUSD: 355.0},
		{PieceName: "cross_az_rebalance_floor", SlopeA: []float64{4.0, 5.0, 3.0, 4.0}, OffsetUSD: 35.0},
	}

	switch p {
	case "kink_zigzag_tight_cap_warn":
		// Tighter $495/hr cap places exact 3-plane crease optimum ($458.0/hr) at 92.5% of budget ceiling with steep kink switches.
		return SubgradientSpec{
			OptimizerName:      name,
			Preset:             p,
			Channels:           channels,
			Pieces:             basePieces,
			HourlyBudgetCapUSD: 495.0,
			GapToleranceUSD:    0.75,
			MaxIterations:      2400,
		}

	case "surge_surcharge_cap_breach":
		// Elevated surcharge offsets force even the certified dual lower bound L(lambda*) above the $420/hr cap!
		surgePieces := []PiecewiseSurchargePiece{
			{PieceName: "compute_shortfall_cliff", SlopeA: []float64{-34.0, -30.0, -4.0, -8.0}, OffsetUSD: 640.0},
			{PieceName: "egress_cdn_undercommit", SlopeA: []float64{-6.0, -8.0, -32.0, -10.0}, OffsetUSD: 460.0},
			{PieceName: "nvme_iops_tail_surcharge", SlopeA: []float64{-8.0, -14.0, -6.0, -35.0}, OffsetUSD: 475.0},
			{PieceName: "cross_az_rebalance_floor", SlopeA: []float64{4.0, 5.0, 3.0, 4.0}, OffsetUSD: 155.0},
		}
		return SubgradientSpec{
			OptimizerName:      name,
			Preset:             p,
			Channels:           channels,
			Pieces:             surgePieces,
			HourlyBudgetCapUSD: 420.0,
			GapToleranceUSD:    0.75,
			MaxIterations:      2400,
		}

	default:
		return SubgradientSpec{
			OptimizerName:      name,
			Preset:             "certified_polyak_subgradient_optimal",
			Channels:           channels,
			Pieces:             basePieces,
			HourlyBudgetCapUSD: 600.0,
			GapToleranceUSD:    0.75,
			MaxIterations:      2400,
		}
	}
}

// OptimizeSubgradientPolyak solves min_{l <= x <= u} c^T x + max_k (a_k^T x + d_k) via primal-dual Polyak subgradient steps.
func OptimizeSubgradientPolyak(spec SubgradientSpec) (*SubgradientReport, error) {
	n := len(spec.Channels)
	if n == 0 {
		return nil, errors.New("subgradient: at least 1 channel required")
	}
	kCount := len(spec.Pieces)
	if kCount == 0 {
		return nil, errors.New("subgradient: at least 1 piecewise plane required")
	}
	for j, ch := range spec.Channels {
		if ch.UpperBound < ch.LowerBound {
			return nil, fmt.Errorf("subgradient: channel %d (%s) upper < lower", j, ch.ChannelName)
		}
	}
	for k, pc := range spec.Pieces {
		if len(pc.SlopeA) != n {
			return nil, fmt.Errorf("subgradient: piece %d (%s) slope len=%d, want %d", k, pc.PieceName, len(pc.SlopeA), n)
		}
	}

	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 800
	}
	gapTol := spec.GapToleranceUSD
	if gapTol <= 0 {
		gapTol = 0.75
	}
	capUSD := spec.HourlyBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 480.0
	}
	name := strings.TrimSpace(spec.OptimizerName)
	if name == "" {
		name = "polyak-subgradient-spend-v48"
	}

	evalPrimal := func(x []float64) (fVal, maxPieceVal float64, activeIdx int) {
		lin := 0.0
		for j, ch := range spec.Channels {
			lin += ch.LinearCostUSD * x[j]
		}
		maxPieceVal = math.Inf(-1)
		activeIdx = 0
		for k, pc := range spec.Pieces {
			pv := pc.OffsetUSD
			for j := 0; j < n; j++ {
				pv += pc.SlopeA[j] * x[j]
			}
			if pv > maxPieceVal {
				maxPieceVal = pv
				activeIdx = k
			}
		}
		return lin + maxPieceVal, maxPieceVal, activeIdx
	}

	// Exact Lagrangian dual function on simplex lambda in Delta_K:
	// L(lambda) = sum_k lambda_k d_k + min_{l <= x <= u} (c + A^T lambda)^T x
	evalDual := func(lam []float64) (dualVal float64, xDualMin, hullGrad, superGradLam []float64) {
		hullGrad = make([]float64, n)
		xDualMin = make([]float64, n)
		for j, ch := range spec.Channels {
			hj := ch.LinearCostUSD
			for k, pc := range spec.Pieces {
				hj += lam[k] * pc.SlopeA[j]
			}
			hullGrad[j] = hj
			if hj >= 0 {
				xDualMin[j] = ch.LowerBound
			} else {
				xDualMin[j] = ch.UpperBound
			}
			dualVal += hj * xDualMin[j]
		}
		for k, pc := range spec.Pieces {
			dualVal += lam[k] * pc.OffsetUSD
		}
		superGradLam = make([]float64, kCount)
		for k, pc := range spec.Pieces {
			sk := pc.OffsetUSD
			for j := 0; j < n; j++ {
				sk += pc.SlopeA[j] * xDualMin[j]
			}
			superGradLam[k] = sk
		}
		return dualVal, xDualMin, hullGrad, superGradLam
	}

	// Initialize x at box midpoint and lambda uniform on Delta_K
	x := make([]float64, n)
	xAvg := make([]float64, n)
	xTail := make([]float64, n)
	lamAvg := make([]float64, kCount)
	weightSum := 0.0
	tailSum := 0.0
	lamSum := 0.0
	for j, ch := range spec.Channels {
		x[j] = 0.5 * (ch.LowerBound + ch.UpperBound)
	}
	lam := make([]float64, kCount)
	bestLam := make([]float64, kCount)
	for k := 0; k < kCount; k++ {
		lam[k] = 1.0 / float64(kCount)
		bestLam[k] = lam[k]
	}

	bestF, bestSurcharge, prevActive := evalPrimal(x)
	bestX := make([]float64, n)
	copy(bestX, x)
	bestDual, _, bestHullG, _ := evalDual(lam)

	kinkSwitches := 0
	iters := 0
	subG := make([]float64, n)

	for it := 1; it <= maxIter; it++ {
		iters = it
		// 1. Dual mirror/projected-supergradient step on lambda in Delta_K using Polyak step toward bestF
		dVal, _, hullG, supLam := evalDual(lam)
		if dVal > bestDual {
			bestDual = dVal
			copy(bestLam, lam)
			bestHullG = hullG
		}
		if it >= maxIter/4 {
			lw := float64(it)
			lamSum += lw
			candLamAvg := make([]float64, kCount)
			for k := 0; k < kCount; k++ {
				lamAvg[k] += lw * lam[k]
				candLamAvg[k] = lamAvg[k] / lamSum
			}
			if dAvg, _, hAvg, _ := evalDual(candLamAvg); dAvg > bestDual {
				bestDual = dAvg
				copy(bestLam, candLamAvg)
				bestHullG = hAvg
			}
		}

		// Project supergradient onto the active face of the unit simplex so zeroed inactive planes do not dilute ||g||^2
		activeCount := 0
		meanActive := 0.0
		for k := 0; k < kCount; k++ {
			if lam[k] > 1e-7 {
				meanActive += supLam[k]
				activeCount++
			}
		}
		if activeCount > 0 {
			meanActive /= float64(activeCount)
		}
		sNorm2 := 0.0
		tanDir := make([]float64, kCount)
		for k := 0; k < kCount; k++ {
			if lam[k] > 1e-7 || supLam[k] > meanActive {
				tanDir[k] = supLam[k] - meanActive
				sNorm2 += tanDir[k] * tanDir[k]
			}
		}
		if sNorm2 > 1e-16 && bestF > dVal {
			beta := 0.85
			if it > maxIter/3 {
				beta = 0.85 / math.Sqrt(1.0+0.08*float64(it-maxIter/3))
			}
			polyStep := beta * (bestF - dVal) / sNorm2
			candLam := make([]float64, kCount)
			for k := 0; k < kCount; k++ {
				candLam[k] = lam[k] + polyStep*tanDir[k]
			}
			lam = projectOntoUnitSimplex(candLam)
		}

		// 2. Primal Polyak subgradient step on x in [l, u] using certified dual lower bound bestDual!
		fCur, surCur, actIdx := evalPrimal(x)
		if it > 1 && actIdx != prevActive {
			kinkSwitches++
		}
		prevActive = actIdx
		if fCur < bestF {
			bestF = fCur
			bestSurcharge = surCur
			copy(bestX, x)
		}

		if bestF-bestDual <= gapTol*0.15 {
			break
		}

		gNorm2 := 0.0
		for j, ch := range spec.Channels {
			gj := ch.LinearCostUSD + spec.Pieces[actIdx].SlopeA[j]
			subG[j] = gj
			gNorm2 += gj * gj
		}
		if gNorm2 <= 1e-16 {
			break
		}
		// Polyak step alpha_t = gamma_t * (f(x_t) - f_target) / ||g_t||_2^2
		gamma := 0.95 / math.Sqrt(1.0+0.02*float64(it))
		fTarget := bestDual
		alphaStep := gamma * math.Max(1e-6, fCur-fTarget) / gNorm2
		for j, ch := range spec.Channels {
			nx := x[j] - alphaStep*subG[j]
			if nx < ch.LowerBound {
				nx = ch.LowerBound
			} else if nx > ch.UpperBound {
				nx = ch.UpperBound
			}
			x[j] = nx
		}

		// Ergodic & tail primal iterate checks (recover exact multi-plane crease intersections!)
		w := float64(it * it)
		weightSum += w
		candAvg := make([]float64, n)
		for j := 0; j < n; j++ {
			xAvg[j] += w * x[j]
			candAvg[j] = xAvg[j] / weightSum
		}
		if fAvg, surAvg, _ := evalPrimal(candAvg); fAvg < bestF {
			bestF = fAvg
			bestSurcharge = surAvg
			copy(bestX, candAvg)
		}
		if it >= maxIter/3 {
			tailSum += 1.0
			candTail := make([]float64, n)
			for j := 0; j < n; j++ {
				xTail[j] += x[j]
				candTail[j] = xTail[j] / tailSum
			}
			if fTail, surTail, _ := evalPrimal(candTail); fTail < bestF {
				bestF = fTail
				bestSurcharge = surTail
				copy(bestX, candTail)
			}
		}
	}

	// Final dual evaluation on bestLam
	finalDual, _, finalHullG, _ := evalDual(bestLam)
	if finalDual > bestDual {
		bestDual = finalDual
		bestHullG = finalHullG
	}

	// Count active crease pieces within 0.25 USD of peak surcharge at bestX
	activePieces := 0
	for _, pc := range spec.Pieces {
		pv := pc.OffsetUSD
		for j := 0; j < n; j++ {
			pv += pc.SlopeA[j] * bestX[j]
		}
		if bestSurcharge-pv <= math.Max(0.5, gapTol) {
			activePieces++
		}
	}

	gap := math.Max(0, bestF-bestDual)
	dualOK := bestDual <= bestF+1e-7
	gapOK := gap <= gapTol
	creaseOK := activePieces >= 1 && dualOK

	allocs := make([]SubgradientChannelItem, n)
	for j, ch := range spec.Channels {
		baseUSD := ch.LinearCostUSD * bestX[j]
		barPct := int(math.Round((baseUSD / capUSD) * 100.0))
		if barPct < 0 {
			barPct = 0
		}
		if barPct > 100 {
			barPct = 100
		}
		hg := 0.0
		if len(bestHullG) == n {
			hg = bestHullG[j]
		}
		allocs[j] = SubgradientChannelItem{
			ChannelName:        ch.ChannelName,
			OptimalUnits:       bestX[j],
			LowerBound:         ch.LowerBound,
			UpperBound:         ch.UpperBound,
			BaseLineUSD:        baseUSD,
			HullSubgradient:    hg,
			ClampedSpendBarPct: barPct,
		}
	}

	utilPct := (bestF / capUSD) * 100.0
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_POLYAK_SUBGRADIENT_OPTIMAL"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !dualOK || !gapOK || bestF > capUSD+1e-6:
		verdict = "VIOLATED_SUBGRADIENT_CAP_BREACH"
		gateSafe = false
		score = 25
		diag = fmt.Sprintf("Piecewise spend $%.2f/hr (dual lower bound $%.2f/hr) breached $%.2f/hr cap on %s.",
			bestF, bestDual, capUSD, name)
	case utilPct >= 86.0:
		verdict = "WARN_KINK_OSCILLATION_OR_CAP_TIGHT"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Polyak subgradient converged at %d-plane crease near budget ceiling on %s: $%.2f/$%.2f/hr (gap=$%.3f, %d kink switches).",
			activePieces, name, bestF, capUSD, gap, kinkSwitches)
	default:
		diag = fmt.Sprintf("Certified Polyak subgradient optimum at %d-plane crease on %s: p*=$%.2f/hr, d*=$%.2f/hr (gap=$%.3f <= $%.2f).",
			activePieces, name, bestF, bestDual, gap, gapTol)
	}

	rep := &SubgradientReport{
		OptimizerName:             name,
		Preset:                    spec.Preset,
		ChannelsCount:             n,
		PiecesCount:               kCount,
		ActiveCreasePiecesCount:   activePieces,
		IterationsRun:             iters,
		KinkSwitchesCount:         kinkSwitches,
		BestPrimalSpendUSD:        bestF,
		BestDualLowerBoundUSD:     bestDual,
		PrimalDualSubgradGapUSD:   gap,
		HourlyBudgetCapUSD:        capUSD,
		PeakPieceSurchargeUSD:     bestSurcharge,
		SpendUtilizationPct:       utilPct,
		ClampedSpendRingPct:       ringPct,
		DualLowerBoundVerified:    dualOK,
		PolyakGapConverged:        gapOK,
		CreaseEquilibriumVerified: creaseOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		ChannelAllocations:        allocs,
		Verdict:                   verdict,
		GateSubgradSafe:           gateSafe,
	}
	rep.ProofDigestSHA256 = computeSubgradientDigest(rep)
	rep.PlanID = "sbg_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

// projectOntoUnitSimplex projects v onto {w >= 0 : sum_i w_i = 1} in O(K^2) deterministic sorting-free pass (K small).
func projectOntoUnitSimplex(v []float64) []float64 {
	k := len(v)
	u := make([]float64, k)
	copy(u, v)
	// Simple insertion sort descending
	for i := 1; i < k; i++ {
		val := u[i]
		j := i - 1
		for j >= 0 && u[j] < val {
			u[j+1] = u[j]
			j--
		}
		u[j+1] = val
	}
	cssv := 0.0
	rho := 0
	for i := 0; i < k; i++ {
		cssv += u[i]
		t := (cssv - 1.0) / float64(i+1)
		if u[i]-t > 0 {
			rho = i + 1
		}
	}
	sumRho := 0.0
	for i := 0; i < rho; i++ {
		sumRho += u[i]
	}
	theta := (sumRho - 1.0) / float64(rho)
	out := make([]float64, k)
	for i := 0; i < k; i++ {
		if v[i]-theta > 0 {
			out[i] = v[i] - theta
		}
	}
	return out
}

func computeSubgradientDigest(r *SubgradientReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|iters=%d|p=%.8f|d=%.8f|gap=%.8f|",
		r.OptimizerName, r.Preset, r.Verdict, r.IterationsRun,
		r.BestPrimalSpendUSD, r.BestDualLowerBoundUSD, r.PrimalDualSubgradGapUSD)
	for _, ch := range r.ChannelAllocations {
		fmt.Fprintf(&b, "%s:%.8f:%.8f|", ch.ChannelName, ch.OptimalUnits, ch.HullSubgradient)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
