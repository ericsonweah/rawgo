// Package frankwolfelp implements Away-Step Frank-Wolfe (Conditional Gradient)
// projection-free optimization over box-constrained simplex/polytope cloud spend
// and multi-region bandwidth portfolios, certifying exact Hearn-Frank-Wolfe convex
// duality gaps g_FW(x) = <grad f(x), x - s_LMO> >= f(x) - f* at every iterate.
package frankwolfelp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

// FrankWolfeChannelSpec defines one cloud commitment or regional bandwidth channel in the polytope.
type FrankWolfeChannelSpec struct {
	ChannelName     string  `json:"channel_name"`
	LinearRateUSD   float64 `json:"linear_rate_usd"`
	QuadCurvature   float64 `json:"quad_curvature"`
	SweetSpotUnits  float64 `json:"sweet_spot_units"`
	CouplingWeight  float64 `json:"coupling_weight"`
	LowerBoundUnits float64 `json:"lower_bound_units"`
	UpperBoundUnits float64 `json:"upper_bound_units"`
}

// FrankWolfeLPSpec defines a projection-free convex portfolio optimization over a capped simplex polytope.
type FrankWolfeLPSpec struct {
	SolverName         string                  `json:"solver_name"`
	Preset             string                  `json:"preset,omitempty"`
	Channels           []FrankWolfeChannelSpec `json:"channels"`
	TotalDemandUnits   float64                 `json:"total_demand_units"`
	CouplingPenaltyMu  float64                 `json:"coupling_penalty_mu"`
	CouplingTargetRef  float64                 `json:"coupling_target_ref"`
	DualityGapTolUSD   float64                 `json:"duality_gap_tol_usd"`
	MaxIterations      int                     `json:"max_iterations"`
	HourlyBudgetCapUSD float64                 `json:"hourly_budget_cap_usd"`
}

// FrankWolfeChannelResult captures one channel's optimal allocation, LMO atom, and marginal gradient.
type FrankWolfeChannelResult struct {
	ChannelName        string  `json:"channel_name"`
	OptimalUnits       float64 `json:"optimal_units"`
	LastLMOVertexUnits float64 `json:"last_lmo_vertex_units"`
	MarginalGradUSD    float64 `json:"marginal_grad_usd"`
	ChannelSpendUSD    float64 `json:"channel_spend_usd"`
	FacetStatus        string  `json:"facet_status"`
	ClampedSpendBarPct int     `json:"clamped_spend_bar_pct"`
}

// FrankWolfeLPReport contains the machine-checkable Frank-Wolfe conditional-gradient certificate.
type FrankWolfeLPReport struct {
	PlanID                     string                    `json:"plan_id"`
	SolverName                 string                    `json:"solver_name"`
	Preset                     string                    `json:"preset"`
	ChannelsCount              int                       `json:"channels_count"`
	IterationsRun              int                       `json:"iterations_run"`
	LMOCallsCount              int                       `json:"lmo_calls_count"`
	ForwardFWStepsCount        int                       `json:"forward_fw_steps_count"`
	AwayStepsCount             int                       `json:"away_steps_count"`
	DropStepsCount             int                       `json:"drop_steps_count"`
	ActiveAtomsCount           int                       `json:"active_atoms_count"`
	ActiveBoundFacetsCount     int                       `json:"active_bound_facets_count"`
	OptimalPrimalSpendUSD      float64                   `json:"optimal_primal_spend_usd"`
	BestCertifiedLowerBoundUSD float64                   `json:"best_certified_lower_bound_usd"`
	FrankWolfeDualityGapUSD    float64                   `json:"frank_wolfe_duality_gap_usd"`
	HourlyBudgetCapUSD         float64                   `json:"hourly_budget_cap_usd"`
	SpendUtilizationPct        float64                   `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                       `json:"clamped_spend_ring_pct"`
	PolytopeFeasibleVerified   bool                      `json:"polytope_feasible_verified"`
	ProjectionFreeInDomainOK   bool                      `json:"projection_free_in_domain_ok"`
	DualityGapConvergedOK      bool                      `json:"duality_gap_converged_ok"`
	AssuranceScorePct          int                       `json:"assurance_score_pct"`
	Diagnostic                 string                    `json:"diagnostic"`
	ChannelResults             []FrankWolfeChannelResult `json:"channel_results"`
	Verdict                    string                    `json:"verdict"`
	GateFrankWolfeSafe         bool                      `json:"gate_frank_wolfe_safe"`
	ProofDigestSHA256          string                    `json:"proof_digest_sha256"`
}

// PresetFrankWolfeLPSpec returns deterministic capped-simplex cloud commitment & bandwidth portfolios.
func PresetFrankWolfeLPSpec(preset, solverName string) FrankWolfeLPSpec {
	name := solverName
	if name == "" {
		name = "frank-wolfe-portfolio-v50"
	}

	switch preset {
	case "tight_facet_away_steps_budget_warn":
		// Cheap channel 0 hits its upper facet u_0 = 30.0 (Away-Step active),
		// optimal spend ~$533.4/hr vs $580.0/hr cap (~92.0% >= 86.0% warn threshold).
		return FrankWolfeLPSpec{
			SolverName: name,
			Preset:     preset,
			Channels: []FrankWolfeChannelSpec{
				{ChannelName: "iad_reserved_c7g", LinearRateUSD: 3.2, QuadCurvature: 0.22, SweetSpotUnits: 45.0, CouplingWeight: 1.0, LowerBoundUnits: 12.0, UpperBoundUnits: 30.0},
				{ChannelName: "ord_commit_m7i", LinearRateUSD: 5.4, QuadCurvature: 0.20, SweetSpotUnits: 22.0, CouplingWeight: 1.0, LowerBoundUnits: 15.0, UpperBoundUnits: 45.0},
				{ChannelName: "fra_peering_bw", LinearRateUSD: 5.8, QuadCurvature: 0.22, SweetSpotUnits: 18.0, CouplingWeight: 1.0, LowerBoundUnits: 15.0, UpperBoundUnits: 45.0},
				{ChannelName: "nrt_transit_bw", LinearRateUSD: 6.2, QuadCurvature: 0.24, SweetSpotUnits: 15.0, CouplingWeight: 1.0, LowerBoundUnits: 15.0, UpperBoundUnits: 45.0},
			},
			TotalDemandUnits:   100.0,
			CouplingPenaltyMu:  0.10,
			CouplingTargetRef:  100.0,
			DualityGapTolUSD:   1e-6,
			MaxIterations:      120,
			HourlyBudgetCapUSD: 580.0,
		}
	case "surge_tariff_or_infeasible_polytope_breach":
		// Surge rates force certified Hearn-Frank-Wolfe lower bound > $500/hr cap.
		return FrankWolfeLPSpec{
			SolverName: name,
			Preset:     preset,
			Channels: []FrankWolfeChannelSpec{
				{ChannelName: "iad_surge_gpu", LinearRateUSD: 6.8, QuadCurvature: 0.20, SweetSpotUnits: 28.0, CouplingWeight: 1.0, LowerBoundUnits: 10.0, UpperBoundUnits: 45.0},
				{ChannelName: "ord_surge_nvme", LinearRateUSD: 7.2, QuadCurvature: 0.22, SweetSpotUnits: 26.0, CouplingWeight: 1.0, LowerBoundUnits: 10.0, UpperBoundUnits: 45.0},
				{ChannelName: "fra_surge_egress", LinearRateUSD: 7.6, QuadCurvature: 0.24, SweetSpotUnits: 24.0, CouplingWeight: 1.0, LowerBoundUnits: 10.0, UpperBoundUnits: 45.0},
				{ChannelName: "nrt_surge_egress", LinearRateUSD: 8.0, QuadCurvature: 0.26, SweetSpotUnits: 22.0, CouplingWeight: 1.0, LowerBoundUnits: 10.0, UpperBoundUnits: 45.0},
			},
			TotalDemandUnits:   100.0,
			CouplingPenaltyMu:  0.10,
			CouplingTargetRef:  100.0,
			DualityGapTolUSD:   1e-6,
			MaxIterations:      120,
			HourlyBudgetCapUSD: 500.0,
		}
	default:
		if preset == "" {
			preset = "certified_frank_wolfe_polytope_optimal"
		}
		return FrankWolfeLPSpec{
			SolverName: name,
			Preset:     preset,
			Channels: []FrankWolfeChannelSpec{
				{ChannelName: "iad_reserved_c7g", LinearRateUSD: 4.2, QuadCurvature: 0.18, SweetSpotUnits: 28.0, CouplingWeight: 1.0, LowerBoundUnits: 10.0, UpperBoundUnits: 45.0},
				{ChannelName: "ord_commit_m7i", LinearRateUSD: 4.6, QuadCurvature: 0.20, SweetSpotUnits: 26.0, CouplingWeight: 1.1, LowerBoundUnits: 10.0, UpperBoundUnits: 45.0},
				{ChannelName: "fra_peering_bw", LinearRateUSD: 5.0, QuadCurvature: 0.22, SweetSpotUnits: 24.0, CouplingWeight: 0.9, LowerBoundUnits: 10.0, UpperBoundUnits: 45.0},
				{ChannelName: "nrt_transit_bw", LinearRateUSD: 5.4, QuadCurvature: 0.24, SweetSpotUnits: 22.0, CouplingWeight: 1.0, LowerBoundUnits: 10.0, UpperBoundUnits: 45.0},
			},
			TotalDemandUnits:   100.0,
			CouplingPenaltyMu:  0.08,
			CouplingTargetRef:  100.0,
			DualityGapTolUSD:   1e-6,
			MaxIterations:      120,
			HourlyBudgetCapUSD: 640.0,
		}
	}
}

type fwAtom struct {
	vertex []float64
	weight float64
}

func sameVertex(a, b []float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-11 {
			return false
		}
	}
	return true
}

// solveCappedSimplexLMO solves argmin_{x in D} <grad, x> in O(n log n) with zero projections.
func solveCappedSimplexLMO(grad []float64, ch []FrankWolfeChannelSpec, totalDemand float64) []float64 {
	n := len(ch)
	s := make([]float64, n)
	rem := totalDemand
	order := make([]int, n)
	for i := 0; i < n; i++ {
		s[i] = ch[i].LowerBoundUnits
		rem -= ch[i].LowerBoundUnits
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		if math.Abs(grad[order[a]]-grad[order[b]]) > 1e-14 {
			return grad[order[a]] < grad[order[b]]
		}
		return order[a] < order[b]
	})
	for _, idx := range order {
		if rem <= 1e-14 {
			break
		}
		room := ch[idx].UpperBoundUnits - s[idx]
		add := math.Min(rem, room)
		if add > 0 {
			s[idx] += add
			rem -= add
		}
	}
	return s
}

func evalObjAndGrad(spec FrankWolfeLPSpec, x []float64) (float64, []float64) {
	n := len(x)
	wSum := 0.0
	for i := 0; i < n; i++ {
		wSum += spec.Channels[i].CouplingWeight * x[i]
	}
	diffW := wSum - spec.CouplingTargetRef
	obj := 0.5 * spec.CouplingPenaltyMu * diffW * diffW
	grad := make([]float64, n)
	for i := 0; i < n; i++ {
		c := spec.Channels[i]
		dx := x[i] - c.SweetSpotUnits
		obj += c.LinearRateUSD*x[i] + 0.5*c.QuadCurvature*dx*dx
		grad[i] = c.LinearRateUSD + c.QuadCurvature*dx + spec.CouplingPenaltyMu*diffW*c.CouplingWeight
	}
	return obj, grad
}

func directionalCurvature(spec FrankWolfeLPSpec, d []float64) float64 {
	curv := 0.0
	wd := 0.0
	for i, di := range d {
		curv += spec.Channels[i].QuadCurvature * di * di
		wd += spec.Channels[i].CouplingWeight * di
	}
	curv += spec.CouplingPenaltyMu * wd * wd
	return curv
}

// SolveFrankWolfePortfolio executes Away-Step Frank-Wolfe conditional gradient optimization
// and certifies the Hearn-Frank-Wolfe convex duality gap.
func SolveFrankWolfePortfolio(spec FrankWolfeLPSpec) (*FrankWolfeLPReport, error) {
	n := len(spec.Channels)
	if n == 0 {
		return nil, errors.New("frankwolfelp: channels must be non-empty")
	}
	if spec.HourlyBudgetCapUSD <= 0 {
		return nil, errors.New("frankwolfelp: hourly_budget_cap_usd must be positive")
	}
	sumLo, sumHi := 0.0, 0.0
	boundsValid := true
	for _, c := range spec.Channels {
		if c.LowerBoundUnits > c.UpperBoundUnits || c.QuadCurvature < 0 {
			boundsValid = false
		}
		sumLo += c.LowerBoundUnits
		sumHi += c.UpperBoundUnits
	}
	tol := spec.DualityGapTolUSD
	if tol <= 0 {
		tol = 1e-6
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 120
	}

	name := spec.SolverName
	if name == "" {
		name = "frank-wolfe-portfolio"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	feasible := boundsValid && sumLo <= spec.TotalDemandUnits+1e-9 && spec.TotalDemandUnits <= sumHi+1e-9
	if !feasible {
		canon := fmt.Sprintf("frankwolfelp|%s|%s|infeasible|%.4f|%.4f|%.4f", name, preset, sumLo, spec.TotalDemandUnits, sumHi)
		sum := sha256.Sum256([]byte(canon))
		digest := hex.EncodeToString(sum[:])
		return &FrankWolfeLPReport{
			PlanID:                   "fwl_" + digest[:12],
			SolverName:               name,
			Preset:                   preset,
			ChannelsCount:            n,
			HourlyBudgetCapUSD:       spec.HourlyBudgetCapUSD,
			ClampedSpendRingPct:      100,
			PolytopeFeasibleVerified: false,
			AssuranceScorePct:        15,
			Diagnostic:               fmt.Sprintf("Frank-Wolfe polytope infeasible: sum(lower)=%.2f, demand=%.2f, sum(upper)=%.2f.", sumLo, spec.TotalDemandUnits, sumHi),
			Verdict:                  "VIOLATED_POLYTOPE_INFEASIBLE_OR_BUDGET_BREACH",
			GateFrankWolfeSafe:       false,
			ProofDigestSHA256:        digest,
		}, nil
	}

	zeroGrad := make([]float64, n)
	for i := range zeroGrad {
		zeroGrad[i] = spec.Channels[i].LinearRateUSD
	}
	x0 := solveCappedSimplexLMO(zeroGrad, spec.Channels, spec.TotalDemandUnits)
	x := make([]float64, n)
	copy(x, x0)
	atoms := []fwAtom{{vertex: x0, weight: 1.0}}

	lmoCalls := 1
	fwSteps := 0
	awaySteps := 0
	dropSteps := 0
	itersRun := 0
	bestDualLB := math.Inf(-1)
	lastGap := math.Inf(1)
	lastS := x0
	_, lastGrad := evalObjAndGrad(spec, x)

	for k := 0; k < maxIter; k++ {
		fVal, grad := evalObjAndGrad(spec, x)
		lastGrad = grad
		s := solveCappedSimplexLMO(grad, spec.Channels, spec.TotalDemandUnits)
		lmoCalls++
		lastS = s

		fwGap := 0.0
		for i := 0; i < n; i++ {
			fwGap += grad[i] * (x[i] - s[i])
		}
		if fwGap < 0 && fwGap > -1e-12 {
			fwGap = 0
		}
		lastGap = fwGap
		candLB := fVal - fwGap
		if candLB > bestDualLB {
			bestDualLB = candLB
		}
		if fwGap <= tol {
			break
		}

		// Find worst active atom for Away-Step Frank-Wolfe
		awayIdx := 0
		maxAtomDot := math.Inf(-1)
		for idx, at := range atoms {
			if at.weight <= 1e-14 {
				continue
			}
			d := 0.0
			for i := 0; i < n; i++ {
				d += grad[i] * at.vertex[i]
			}
			if d > maxAtomDot {
				maxAtomDot = d
				awayIdx = idx
			}
		}
		awayGap := 0.0
		for i := 0; i < n; i++ {
			awayGap += grad[i] * (atoms[awayIdx].vertex[i] - x[i])
		}

		dir := make([]float64, n)
		gammaMax := 1.0
		isAway := len(atoms) > 1 && awayGap > fwGap
		if !isAway {
			for i := 0; i < n; i++ {
				dir[i] = s[i] - x[i]
			}
			gammaMax = 1.0
		} else {
			wA := atoms[awayIdx].weight
			for i := 0; i < n; i++ {
				dir[i] = x[i] - atoms[awayIdx].vertex[i]
			}
			if wA >= 1.0-1e-14 {
				gammaMax = 0.0
			} else {
				gammaMax = wA / (1.0 - wA)
			}
		}

		slope := 0.0
		for i := 0; i < n; i++ {
			slope += grad[i] * dir[i]
		}
		curv := directionalCurvature(spec, dir)
		gamma := gammaMax
		if curv > 1e-15 {
			gamma = -slope / curv
		}
		gamma = math.Max(0.0, math.Min(gammaMax, gamma))

		for i := 0; i < n; i++ {
			x[i] += gamma * dir[i]
		}
		itersRun++

		if !isAway {
			fwSteps++
			if gamma >= 1.0-1e-13 {
				sCopy := make([]float64, n)
				copy(sCopy, s)
				atoms = []fwAtom{{vertex: sCopy, weight: 1.0}}
			} else {
				found := -1
				for idx := range atoms {
					atoms[idx].weight *= (1.0 - gamma)
					if sameVertex(atoms[idx].vertex, s) {
						found = idx
					}
				}
				if found >= 0 {
					atoms[found].weight += gamma
				} else {
					sCopy := make([]float64, n)
					copy(sCopy, s)
					atoms = append(atoms, fwAtom{vertex: sCopy, weight: gamma})
				}
			}
		} else {
			awaySteps++
			for idx := range atoms {
				if idx == awayIdx {
					atoms[idx].weight = (1.0+gamma)*atoms[idx].weight - gamma
				} else {
					atoms[idx].weight *= (1.0 + gamma)
				}
			}
			if atoms[awayIdx].weight <= 1e-13 {
				dropSteps++
				atoms = append(atoms[:awayIdx], atoms[awayIdx+1:]...)
			}
		}
	}

	optVal, finalGrad := evalObjAndGrad(spec, x)
	lastGrad = finalGrad
	lastS = solveCappedSimplexLMO(finalGrad, spec.Channels, spec.TotalDemandUnits)
	lmoCalls++
	finalGap := 0.0
	for i := 0; i < n; i++ {
		finalGap += finalGrad[i] * (x[i] - lastS[i])
	}
	if finalGap < 0 && finalGap > -1e-12 {
		finalGap = 0
	}
	lastGap = finalGap
	if optVal-finalGap > bestDualLB {
		bestDualLB = optVal - finalGap
	}

	sumX := 0.0
	inDomainOK := true
	activeFacets := 0
	for i, c := range spec.Channels {
		sumX += x[i]
		if x[i] < c.LowerBoundUnits-1e-6 || x[i] > c.UpperBoundUnits+1e-6 {
			inDomainOK = false
		}
		if math.Abs(x[i]-c.LowerBoundUnits) <= 1e-4 || math.Abs(x[i]-c.UpperBoundUnits) <= 1e-4 {
			activeFacets++
		}
	}
	if math.Abs(sumX-spec.TotalDemandUnits) > 1e-5 {
		inDomainOK = false
	}

	gapConverged := lastGap <= math.Max(tol, 1e-4)
	results := make([]FrankWolfeChannelResult, n)
	for i, c := range spec.Channels {
		dx := x[i] - c.SweetSpotUnits
		chSpend := c.LinearRateUSD*x[i] + 0.5*c.QuadCurvature*dx*dx
		facet := "INTERIOR_FREE"
		if math.Abs(x[i]-c.LowerBoundUnits) <= 1e-4 {
			facet = "LOWER_FACET_PINNED"
		} else if math.Abs(x[i]-c.UpperBoundUnits) <= 1e-4 {
			facet = "UPPER_FACET_PINNED"
		}
		barPct := max(4, min(100, int(math.Round((chSpend/math.Max(1.0, optVal))*100.0))))
		results[i] = FrankWolfeChannelResult{
			ChannelName:        c.ChannelName,
			OptimalUnits:       x[i],
			LastLMOVertexUnits: lastS[i],
			MarginalGradUSD:    lastGrad[i],
			ChannelSpendUSD:    chSpend,
			FacetStatus:        facet,
			ClampedSpendBarPct: barPct,
		}
	}

	utilPct := (optVal / spec.HourlyBudgetCapUSD) * 100.0
	ringPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_FRANK_WOLFE_DUALITY_GAP_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Frank-Wolfe portfolio optimal: spend=$%.2f/$%.1f/hr (%.1f%%), Hearn-FW duality gap=$%.2e, dual LB=$%.2f/hr, LMO calls=%d (FW=%d, Away=%d).",
		optVal, spec.HourlyBudgetCapUSD, utilPct, lastGap, bestDualLB, lmoCalls, fwSteps, awaySteps)

	if !inDomainOK || !gapConverged || optVal > spec.HourlyBudgetCapUSD {
		verdict = "VIOLATED_POLYTOPE_INFEASIBLE_OR_BUDGET_BREACH"
		gateSafe = false
		score = 21
		ringPct = 100
		diag = fmt.Sprintf("Frank-Wolfe budget/convergence breach: spend=$%.2f/hr vs cap $%.1f/hr (%.1f%%), dual LB=$%.2f/hr, FW gap=$%.2e.",
			optVal, spec.HourlyBudgetCapUSD, utilPct, bestDualLB, lastGap)
	} else if utilPct >= 86.0 || activeFacets >= 1 {
		verdict = "WARN_BOUNDARY_ZIGZAG_OR_BUDGET_TIGHT"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Frank-Wolfe converged near budget/facet boundary: spend=$%.2f/$%.1f/hr (%.1f%%), active_facets=%d, Away steps=%d, FW gap=$%.2e.",
			optVal, spec.HourlyBudgetCapUSD, utilPct, activeFacets, awaySteps, lastGap)
	}

	canon := fmt.Sprintf("frankwolfelp|%s|%s|%d|%d|%d|%d|%.4f|%.4f|%.3e|%s",
		name, preset, n, itersRun, fwSteps, awaySteps, optVal, bestDualLB, lastGap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &FrankWolfeLPReport{
		PlanID:                     "fwl_" + digest[:12],
		SolverName:                 name,
		Preset:                     preset,
		ChannelsCount:              n,
		IterationsRun:              itersRun,
		LMOCallsCount:              lmoCalls,
		ForwardFWStepsCount:        fwSteps,
		AwayStepsCount:             awaySteps,
		DropStepsCount:             dropSteps,
		ActiveAtomsCount:           len(atoms),
		ActiveBoundFacetsCount:     activeFacets,
		OptimalPrimalSpendUSD:      optVal,
		BestCertifiedLowerBoundUSD: bestDualLB,
		FrankWolfeDualityGapUSD:    lastGap,
		HourlyBudgetCapUSD:         spec.HourlyBudgetCapUSD,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        ringPct,
		PolytopeFeasibleVerified:   true,
		ProjectionFreeInDomainOK:   inDomainOK,
		DualityGapConvergedOK:      gapConverged,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		ChannelResults:             results,
		Verdict:                    verdict,
		GateFrankWolfeSafe:         gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
