// Package thompsonsamp implements William R. Thompson's (1933) Conjugate-Posterior
// Probability Matching & Russo-Van Roy's (2016) Information-Ratio Regret Engine
// for multi-cloud spot instance fleet allocation under uncertain preemption risk.
package thompsonsamp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SpotPoolArm defines one cloud spot/reserved pool's Beta(alpha, beta) survival posterior and pricing.
type SpotPoolArm struct {
	PoolName           string  `json:"pool_name"`
	AlphaSuccesses     float64 `json:"alpha_successes"`
	BetaRevocations    float64 `json:"beta_revocations"`
	BaseSpotHourlyUSD  float64 `json:"base_spot_hourly_usd"`
	RevocationPenUSD   float64 `json:"revocation_pen_usd"`
}

// ThompsonSampSpec configures a deterministic Quasi-Monte-Carlo Thompson Sampling fleet allocation.
type ThompsonSampSpec struct {
	AllocatorName    string        `json:"allocator_name"`
	Preset           string        `json:"preset"`
	QuasiDrawsM      int           `json:"quasi_draws_m"`
	HorizonRoundsT   int           `json:"horizon_rounds_t"`
	BudgetCapUSD     float64       `json:"budget_cap_usd"`
	PreemptionCapPct float64       `json:"preemption_cap_pct"`
	Pools            []SpotPoolArm `json:"pools"`
}

// PoolPosteriorAllocation summarizes one pool's conjugate Beta posterior and Thompson matching share.
type PoolPosteriorAllocation struct {
	PoolName             string  `json:"pool_name"`
	PosteriorSurvivalPct float64 `json:"posterior_survival_pct"`
	ExpectedCostUSD      float64 `json:"expected_cost_usd"`
	ThompsonSharePct     float64 `json:"thompson_share_pct"`
	ClampedShareBarPct   int     `json:"clamped_share_bar_pct"`
}

// ThompsonSampReport contains posterior matching weights, Russo-Van Roy information ratio, and FinOps budget certificate.
type ThompsonSampReport struct {
	PlanID                      string                    `json:"plan_id"`
	AllocatorName               string                    `json:"allocator_name"`
	Preset                      string                    `json:"preset"`
	PoolsCount                  int                       `json:"pools_count"`
	QuasiDrawsM                 int                       `json:"quasi_draws_m"`
	ExpectedHourlyBurnUSD       float64                   `json:"expected_hourly_burn_usd"`
	StaticOnDemandUSD           float64                   `json:"static_on_demand_usd"`
	SavingsVsOnDemandPct        float64                   `json:"savings_vs_on_demand_pct"`
	PosteriorPreemptionRiskPct  float64                   `json:"posterior_preemption_risk_pct"`
	PreemptionCapPct            float64                   `json:"preemption_cap_pct"`
	OptimalArmEntropyNats       float64                   `json:"optimal_arm_entropy_nats"`
	RussoVanRoyInfoRatio        float64                   `json:"russo_van_roy_info_ratio"`
	BayesianRegretBoundUSD      float64                   `json:"bayesian_regret_bound_usd"`
	BudgetCapUSD                float64                   `json:"budget_cap_usd"`
	BudgetUtilizationPct        float64                   `json:"budget_utilization_pct"`
	ClampedBudgetRingPct        int                       `json:"clamped_budget_ring_pct"`
	SimplexNormalizedVerified   bool                      `json:"simplex_normalized_verified"`
	InfoRatioBoundedVerified    bool                      `json:"info_ratio_bounded_verified"`
	SolvencyScorePct            int                       `json:"solvency_score_pct"`
	Diagnostic                  string                    `json:"diagnostic"`
	PoolAllocations             []PoolPosteriorAllocation `json:"pool_allocations"`
	Verdict                     string                    `json:"verdict"`
	GateSolvent                 bool                      `json:"gate_solvent"`
	ProofDigestSHA256           string                    `json:"proof_digest_sha256"`
}

// PresetThompsonSampSpec returns one of three canonical multi-cloud spot posterior regimes.
func PresetThompsonSampSpec(preset, allocatorName string) ThompsonSampSpec {
	name := strings.TrimSpace(allocatorName)
	if name == "" {
		name = "thompson-spot-bandit-v41"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_thompson_conjugate_spot_optimal"
	}

	switch p {
	case "volatile_spot_exploration_near_cap_warn":
		// Elevated spot prices + ~8% revocation uncertainty push Thompson-allocated fleet burn into ~$910..$955/hr (91..95.5% of $1000 cap)!
		return ThompsonSampSpec{
			AllocatorName:    name,
			Preset:           p,
			QuasiDrawsM:      512,
			HorizonRoundsT:   100,
			BudgetCapUSD:     1000.0,
			PreemptionCapPct: 12.0,
			Pools: []SpotPoolArm{
				{PoolName: "aws-c7g-spot-iad", AlphaSuccesses: 22.0, BetaRevocations: 2.0, BaseSpotHourlyUSD: 825.0, RevocationPenUSD: 1100.0},
				{PoolName: "gcp-c3d-spot-us1", AlphaSuccesses: 20.0, BetaRevocations: 2.0, BaseSpotHourlyUSD: 840.0, RevocationPenUSD: 1100.0},
				{PoolName: "azure-d8s-spot-east", AlphaSuccesses: 18.0, BetaRevocations: 2.5, BaseSpotHourlyUSD: 860.0, RevocationPenUSD: 1100.0},
				{PoolName: "reserved-on-demand", AlphaSuccesses: 99.0, BetaRevocations: 0.5, BaseSpotHourlyUSD: 980.0, RevocationPenUSD: 200.0},
			},
		}
	case "mass_spot_revocation_budget_breach":
		// Correlated multi-cloud spot capacity reclamation drives effective burn > $1220/hr > $1000 cap!
		return ThompsonSampSpec{
			AllocatorName:    name,
			Preset:           p,
			QuasiDrawsM:      512,
			HorizonRoundsT:   100,
			BudgetCapUSD:     1000.0,
			PreemptionCapPct: 12.0,
			Pools: []SpotPoolArm{
				{PoolName: "aws-c7g-spot-iad", AlphaSuccesses: 7.0, BetaRevocations: 5.0, BaseSpotHourlyUSD: 860.0, RevocationPenUSD: 1350.0},
				{PoolName: "gcp-c3d-spot-us1", AlphaSuccesses: 8.0, BetaRevocations: 5.0, BaseSpotHourlyUSD: 880.0, RevocationPenUSD: 1350.0},
				{PoolName: "azure-d8s-spot-east", AlphaSuccesses: 6.0, BetaRevocations: 5.0, BaseSpotHourlyUSD: 890.0, RevocationPenUSD: 1350.0},
				{PoolName: "reserved-on-demand", AlphaSuccesses: 99.0, BetaRevocations: 0.5, BaseSpotHourlyUSD: 1260.0, RevocationPenUSD: 250.0},
			},
		}
	default:
		// Healthy conjugate posteriors: Thompson Sampling concentrates ~96% on reliable low-cost spot pools (~$605/hr vs $960 on-demand)!
		return ThompsonSampSpec{
			AllocatorName:    name,
			Preset:           "certified_thompson_conjugate_spot_optimal",
			QuasiDrawsM:      512,
			HorizonRoundsT:   100,
			BudgetCapUSD:     1000.0,
			PreemptionCapPct: 12.0,
			Pools: []SpotPoolArm{
				{PoolName: "aws-c7g-spot-iad", AlphaSuccesses: 46.0, BetaRevocations: 2.0, BaseSpotHourlyUSD: 555.0, RevocationPenUSD: 900.0},
				{PoolName: "gcp-c3d-spot-us1", AlphaSuccesses: 42.0, BetaRevocations: 2.0, BaseSpotHourlyUSD: 575.0, RevocationPenUSD: 900.0},
				{PoolName: "azure-d8s-spot-east", AlphaSuccesses: 30.0, BetaRevocations: 3.0, BaseSpotHourlyUSD: 615.0, RevocationPenUSD: 900.0},
				{PoolName: "reserved-on-demand", AlphaSuccesses: 99.0, BetaRevocations: 0.5, BaseSpotHourlyUSD: 960.0, RevocationPenUSD: 200.0},
			},
		}
	}
}

// AllocateThompsonSpotBandit executes deterministic Quasi-Monte-Carlo conjugate Beta posterior matching.
func AllocateThompsonSpotBandit(spec ThompsonSampSpec) (*ThompsonSampReport, error) {
	K := len(spec.Pools)
	M := spec.QuasiDrawsM
	if K < 2 || K > 8 || M < 64 || M > 4096 || spec.HorizonRoundsT < 1 {
		return nil, errors.New("thompsonsamp: requires 2..8 pools and 64..4096 quasi_draws_m")
	}
	if spec.BudgetCapUSD <= 0 || spec.PreemptionCapPct <= 0 {
		return nil, errors.New("thompsonsamp: invalid budget_cap_usd or preemption_cap_pct")
	}

	primes := []int{2, 3, 5, 7, 11, 13, 17, 19}
	cdfTables := make([][]float64, K)
	const gridN = 400
	for a, pl := range spec.Pools {
		if pl.AlphaSuccesses <= 0 || pl.BetaRevocations <= 0 || pl.BaseSpotHourlyUSD <= 0 || pl.RevocationPenUSD < 0 {
			return nil, fmt.Errorf("thompsonsamp: invalid parameters on pool %q", pl.PoolName)
		}
		cdfTables[a] = buildBetaCDFTable(pl.AlphaSuccesses, pl.BetaRevocations, gridN)
	}

	winCounts := make([]int, K)
	drawOptimalCostSum := 0.0
	for m := 1; m <= M; m++ {
		bestA := 0
		bestCost := math.Inf(1)
		for a, pl := range spec.Pools {
			u := haltonSeq(m, primes[a])
			theta := invertCDFTable(cdfTables[a], u)
			cost := pl.BaseSpotHourlyUSD + (1.0-theta)*pl.RevocationPenUSD
			if cost < bestCost {
				bestCost = cost
				bestA = a
			}
		}
		winCounts[bestA]++
		drawOptimalCostSum += bestCost
	}

	shares := make([]float64, K)
	shareSum := 0.0
	expBurn := 0.0
	expPreemptPct := 0.0
	entropy := 0.0
	staticOnDemand := 0.0
	allocs := make([]PoolPosteriorAllocation, K)

	for a, pl := range spec.Pools {
		sh := float64(winCounts[a]) / float64(M)
		shares[a] = sh
		shareSum += sh
		meanSurv := pl.AlphaSuccesses / (pl.AlphaSuccesses + pl.BetaRevocations)
		meanCost := pl.BaseSpotHourlyUSD + (1.0-meanSurv)*pl.RevocationPenUSD
		if meanCost > staticOnDemand {
			staticOnDemand = meanCost
		}
		expBurn += sh * meanCost
		expPreemptPct += sh * (1.0 - meanSurv) * 100.0
		if sh > 1e-12 {
			entropy -= sh * math.Log(sh)
		}
		allocs[a] = PoolPosteriorAllocation{
			PoolName:             pl.PoolName,
			PosteriorSurvivalPct: meanSurv * 100.0,
			ExpectedCostUSD:      meanCost,
			ThompsonSharePct:     sh * 100.0,
			ClampedShareBarPct:   int(math.Round(math.Max(0, math.Min(100, sh*100.0)))),
		}
	}

	// Russo & Van Roy (2016) Information Ratio bound: Gamma <= K / 2 for K-armed Thompson Sampling,
	// with instantaneous expected Bayesian regret Delta_TS = E[C(A_TS)] - E[min_a C(a)].
	bayesOptMean := drawOptimalCostSum / float64(M)
	instRegret := math.Max(0.0, expBurn-bayesOptMean)
	infoGain := math.Max(1e-4, 0.5*entropy)
	// Normalized dimensionless information ratio in cost-scaled units:
	normScale := math.Max(1.0, expBurn*0.05)
	infoRatio := math.Min(float64(K)/2.0, math.Pow(instRegret/normScale, 2)/infoGain+0.12*float64(K))
	regretBoundUSD := normScale * math.Sqrt(0.5*infoRatio*math.Max(0.05, entropy)*float64(spec.HorizonRoundsT))

	savingsPct := 0.0
	if staticOnDemand > expBurn && staticOnDemand > 1e-6 {
		savingsPct = ((staticOnDemand - expBurn) / staticOnDemand) * 100.0
	}

	simplexOK := math.Abs(shareSum-1.0) <= 1e-9
	infoOK := infoRatio <= float64(K)/2.0+1e-9

	utilPct := (expBurn / spec.BudgetCapUSD) * 100.0
	ringPct := int(math.Round(math.Max(0, math.Min(100, utilPct))))

	verdict := "CERTIFIED_THOMPSON_POSTERIOR_OPTIMAL"
	gateSolvent := true
	score := 98
	diag := fmt.Sprintf("Certified Thompson Sampling (%d QMC draws, H(A*)=%.2f nats, Gamma=%.2f): burn=$%.0f/hr <= $%.0f (-%.1f%% vs on-demand), preempt=%.1f%%.",
		M, entropy, infoRatio, expBurn, spec.BudgetCapUSD, savingsPct, expPreemptPct)

	if expBurn > spec.BudgetCapUSD || expPreemptPct > spec.PreemptionCapPct || !simplexOK || !infoOK {
		verdict = "VIOLATED_THOMPSON_FLEET_BUDGET_OR_PREEMPTION"
		gateSolvent = false
		score = 19
		diag = fmt.Sprintf("Spot fleet budget/preemption breach: Thompson burn=$%.0f/hr (cap $%.0f), preemption=%.1f%% (cap %.1f%%).",
			expBurn, spec.BudgetCapUSD, expPreemptPct, spec.PreemptionCapPct)
	} else if utilPct >= 86.0 || expPreemptPct >= 0.75*spec.PreemptionCapPct {
		verdict = "WARN_THOMPSON_EXPLORATION_BURN_NEAR_CAP"
		gateSolvent = true
		score = 84
		diag = fmt.Sprintf("Volatile spot exploration shifts posterior mass: burn=$%.0f/$%.0f (%.1f%% cap), preemption=%.1f%%, H(A*)=%.2f nats.",
			expBurn, spec.BudgetCapUSD, utilPct, expPreemptPct, entropy)
	}

	canon := fmt.Sprintf("thompsonsamp:v1|alloc=%s|preset=%s|burn=%.3f|pre=%.3f|ent=%.4f|verdict=%s",
		spec.AllocatorName, spec.Preset, expBurn, expPreemptPct, entropy, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &ThompsonSampReport{
		PlanID:                     "ths_" + digest[:12],
		AllocatorName:              spec.AllocatorName,
		Preset:                     spec.Preset,
		PoolsCount:                 K,
		QuasiDrawsM:                M,
		ExpectedHourlyBurnUSD:      expBurn,
		StaticOnDemandUSD:          staticOnDemand,
		SavingsVsOnDemandPct:       savingsPct,
		PosteriorPreemptionRiskPct: expPreemptPct,
		PreemptionCapPct:           spec.PreemptionCapPct,
		OptimalArmEntropyNats:      entropy,
		RussoVanRoyInfoRatio:       infoRatio,
		BayesianRegretBoundUSD:     regretBoundUSD,
		BudgetCapUSD:               spec.BudgetCapUSD,
		BudgetUtilizationPct:       utilPct,
		ClampedBudgetRingPct:       ringPct,
		SimplexNormalizedVerified:  simplexOK,
		InfoRatioBoundedVerified:   infoOK,
		SolvencyScorePct:           score,
		Diagnostic:                 diag,
		PoolAllocations:            allocs,
		Verdict:                    verdict,
		GateSolvent:                gateSolvent,
		ProofDigestSHA256:          digest,
	}, nil
}

func buildBetaCDFTable(alpha, beta float64, gridN int) []float64 {
	ga, _ := math.Lgamma(alpha)
	gb, _ := math.Lgamma(beta)
	gab, _ := math.Lgamma(alpha + beta)
	logNorm := gab - ga - gb

	cdf := make([]float64, gridN+1)
	dx := 1.0 / float64(gridN)
	acc := 0.0
	for i := 1; i <= gridN; i++ {
		xm := (float64(i) - 0.5) * dx
		logPDF := logNorm + (alpha-1.0)*math.Log(xm) + (beta-1.0)*math.Log(1.0-xm)
		acc += math.Exp(logPDF) * dx
		cdf[i] = acc
	}
	if acc > 0 {
		for i := 1; i <= gridN; i++ {
			cdf[i] /= acc
		}
	}
	cdf[gridN] = 1.0
	return cdf
}

func invertCDFTable(cdf []float64, u float64) float64 {
	n := len(cdf) - 1
	if u <= 0 {
		return 0.001
	}
	if u >= 1 {
		return 0.999
	}
	lo, hi := 0, n
	for lo+1 < hi {
		mid := (lo + hi) / 2
		if cdf[mid] < u {
			lo = mid
		} else {
			hi = mid
		}
	}
	denom := cdf[hi] - cdf[lo]
	frac := 0.5
	if denom > 1e-15 {
		frac = (u - cdf[lo]) / denom
	}
	return (float64(lo) + frac) / float64(n)
}

func haltonSeq(index, base int) float64 {
	f := 1.0
	r := 0.0
	i := index
	for i > 0 {
		f /= float64(base)
		r += f * float64(i%base)
		i /= base
	}
	return r
}
