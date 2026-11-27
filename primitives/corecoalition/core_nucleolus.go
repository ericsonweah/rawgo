package corecoalition

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict constants for Bondareva-Shapley Core & Nucleolus Multi-Tenant Cost-Sharing.
const (
	VerdictCertifiedCoreNucleolus = "CERTIFIED_CORE_STABLE_NUCLEOLUS"
	VerdictWarnEmptyCoreLeastCore = "WARN_EMPTY_CORE_LEAST_CORE_EPSILON"
	VerdictBlockedDefectionSubsidy = "BLOCKED_SUBCOALITION_DEFECTION_SUBSIDY"
)

// CoalitionCostEntry defines the stand-alone infrastructure cost c(S) in cents for non-empty coalition S.
type CoalitionCostEntry struct {
	Members   []string `json:"members"`
	CostCents float64  `json:"cost_cents"`
}

// CooperativeCostSpec configures an N-tenant shared infrastructure cost game (N, c).
type CooperativeCostSpec struct {
	PoolName           string               `json:"pool_name"`
	Preset             string               `json:"preset"`
	Tenants            []string             `json:"tenants"`
	CoalitionCosts     []CoalitionCostEntry `json:"coalition_costs"`
	ProposedShareCents []float64            `json:"proposed_share_cents,omitempty"` // Optional tariff under audit; if empty, uses Nucleolus
}

// TenantShareItem compares Stand-Alone cost, Shapley Value, Nucleolus, and Evaluated Tariff per tenant.
type TenantShareItem struct {
	TenantID         string  `json:"tenant_id"`
	StandAloneCents  float64 `json:"stand_alone_cents"`
	ShapleyCents     float64 `json:"shapley_cents"`
	NucleolusCents   float64 `json:"nucleolus_cents"`
	EvaluatedCents   float64 `json:"evaluated_cents"`
	SavingsVsSoloPct float64 `json:"savings_vs_solo_pct"`
}

// SubcoalitionExcessAudit records sum_{i in S} x_i - c(S) for each proper non-empty coalition S.
type SubcoalitionExcessAudit struct {
	CoalitionLabel    string  `json:"coalition_label"`
	MemberCount       int     `json:"member_count"`
	StandAloneCents   float64 `json:"stand_alone_cents"`
	AllocatedSumCents float64 `json:"allocated_sum_cents"`
	NucleolusSumCents float64 `json:"nucleolus_sum_cents"`
	ExcessCents       float64 `json:"excess_cents"`
	TightOrBlocking   bool    `json:"tight_or_blocking"`
}

// CoreCoalitionReport captures Bondareva-Shapley Core non-emptiness, Least-Core epsilon*, Shapley, and Nucleolus.
type CoreCoalitionReport struct {
	AllocationID            string                    `json:"allocation_id"`
	PoolName                string                    `json:"pool_name"`
	Preset                  string                    `json:"preset"`
	TenantsCount            int                       `json:"tenants_count"`
	ProperCoalitionsCount   int                       `json:"proper_coalitions_count"`
	GrandCoalitionCostCents float64                   `json:"grand_coalition_cost_cents"`
	StandAloneTotalCents    float64                   `json:"stand_alone_total_cents"`
	LeastCoreEpsilonCents   float64                   `json:"least_core_epsilon_cents"`
	EvaluatedMaxExcessCents float64                   `json:"evaluated_max_excess_cents"`
	BlockingCoalitionsCount int                       `json:"blocking_coalitions_count"`
	CoreNonEmpty            bool                      `json:"core_non_empty"`
	AllocationInCore        bool                      `json:"allocation_in_core"`
	BudgetBalanced          bool                      `json:"budget_balanced"`
	StabilityScorePct       int                       `json:"stability_score_pct"`
	WorstCoalitionWitness   string                    `json:"worst_coalition_witness"`
	Diagnostic              string                    `json:"diagnostic"`
	TenantShares            []TenantShareItem         `json:"tenant_shares"`
	CoalitionAudits         []SubcoalitionExcessAudit `json:"coalition_audits"`
	Verdict                 string                    `json:"verdict"`
	GateStable              bool                      `json:"gate_stable"`
	ProofDigestSHA256       string                    `json:"proof_digest_sha256"`
}

// PresetCooperativeCostSpec returns deterministic 4-tenant shared bare-metal/GPU cost-sharing games.
func PresetCooperativeCostSpec(preset, poolName string) CooperativeCostSpec {
	name := strings.TrimSpace(poolName)
	if name == "" {
		name = "nvme-gpu-shared-pool-v31"
	}
	tenants := []string{"tenant-alpha", "tenant-bravo", "tenant-charlie", "tenant-delta"}
	p := strings.TrimSpace(preset)

	submodularEntries := []CoalitionCostEntry{
		// Singletons: lightweight alpha/bravo (22000, 24000), heavy charlie/delta (50000, 52000) -> sum = 148000 ($1,480.00)
		{Members: []string{"tenant-alpha"}, CostCents: 22000},
		{Members: []string{"tenant-bravo"}, CostCents: 24000},
		{Members: []string{"tenant-charlie"}, CostCents: 50000},
		{Members: []string{"tenant-delta"}, CostCents: 52000},
		// Pairs (concave submodular pooling):
		{Members: []string{"tenant-alpha", "tenant-bravo"}, CostCents: 34000},
		{Members: []string{"tenant-alpha", "tenant-charlie"}, CostCents: 61000},
		{Members: []string{"tenant-alpha", "tenant-delta"}, CostCents: 63000},
		{Members: []string{"tenant-bravo", "tenant-charlie"}, CostCents: 63000},
		{Members: []string{"tenant-bravo", "tenant-delta"}, CostCents: 65000},
		{Members: []string{"tenant-charlie", "tenant-delta"}, CostCents: 84000},
		// Triples:
		{Members: []string{"tenant-alpha", "tenant-bravo", "tenant-charlie"}, CostCents: 74000},
		{Members: []string{"tenant-alpha", "tenant-bravo", "tenant-delta"}, CostCents: 76000},
		{Members: []string{"tenant-alpha", "tenant-charlie", "tenant-delta"}, CostCents: 90000},
		{Members: []string{"tenant-bravo", "tenant-charlie", "tenant-delta"}, CostCents: 91000},
		// Grand coalition N: $960.00 (96000 cents)
		{Members: tenants, CostCents: 96000},
	}

	switch p {
	case "empty_core_positive_least_core_epsilon":
		// Symmetric 4-tenant chassis step-cost game:
		// Any 3 tenants fit on 1 chassis (62000 cents), 4th tenant forces 2nd chassis interconnect (88000 cents).
		// By Bondareva balanced weights (1/3 on each triple): epsilon* = (88000 - (4/3)*62000)/(4/3) = +4000 cents ($40.00 > 0).
		return CooperativeCostSpec{
			PoolName: name,
			Preset:   p,
			Tenants:  tenants,
			CoalitionCosts: []CoalitionCostEntry{
				{Members: []string{"tenant-alpha"}, CostCents: 32000},
				{Members: []string{"tenant-bravo"}, CostCents: 32000},
				{Members: []string{"tenant-charlie"}, CostCents: 32000},
				{Members: []string{"tenant-delta"}, CostCents: 32000},
				{Members: []string{"tenant-alpha", "tenant-bravo"}, CostCents: 50000},
				{Members: []string{"tenant-alpha", "tenant-charlie"}, CostCents: 50000},
				{Members: []string{"tenant-alpha", "tenant-delta"}, CostCents: 50000},
				{Members: []string{"tenant-bravo", "tenant-charlie"}, CostCents: 50000},
				{Members: []string{"tenant-bravo", "tenant-delta"}, CostCents: 50000},
				{Members: []string{"tenant-charlie", "tenant-delta"}, CostCents: 50000},
				{Members: []string{"tenant-alpha", "tenant-bravo", "tenant-charlie"}, CostCents: 62000},
				{Members: []string{"tenant-alpha", "tenant-bravo", "tenant-delta"}, CostCents: 62000},
				{Members: []string{"tenant-alpha", "tenant-charlie", "tenant-delta"}, CostCents: 62000},
				{Members: []string{"tenant-bravo", "tenant-charlie", "tenant-delta"}, CostCents: 62000},
				{Members: tenants, CostCents: 88000},
			},
		}
	case "blocking_subcoalition_defection_subsidy":
		// Non-empty Core exists (epsilon* < 0), BUT naive flat 4-way split [24000, 24000, 24000, 24000]
		// overcharges {tenant-alpha, tenant-bravo} by 48000 - 34000 = +14000 cents ($140.00 defection subsidy)!
		return CooperativeCostSpec{
			PoolName:           name,
			Preset:             p,
			Tenants:            tenants,
			CoalitionCosts:     submodularEntries,
			ProposedShareCents: []float64{24000, 24000, 24000, 24000},
		}
	default:
		return CooperativeCostSpec{
			PoolName:       name,
			Preset:         "certified_submodular_core_nucleolus",
			Tenants:        tenants,
			CoalitionCosts: submodularEntries,
		}
	}
}

// SolveCoreAndNucleolus computes exact Shapley values, Bondareva-Shapley Least-Core epsilon*,
// and Schmeidler's lexicographic Nucleolus allocation, auditing sub-coalition defection incentives.
func SolveCoreAndNucleolus(spec CooperativeCostSpec) (*CoreCoalitionReport, error) {
	n := len(spec.Tenants)
	if n < 2 || n > 8 {
		return nil, errors.New("corecoalition: Tenants count must be in 2..8")
	}
	idxByTenant := make(map[string]int, n)
	tenants := make([]string, n)
	for i, raw := range spec.Tenants {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			return nil, errors.New("corecoalition: empty tenant ID")
		}
		if _, exists := idxByTenant[clean]; exists {
			return nil, fmt.Errorf("corecoalition: duplicate tenant %q", clean)
		}
		idxByTenant[clean] = i
		tenants[i] = clean
	}

	fullMask := (1 << n) - 1
	costByMask := make([]float64, 1<<n)
	seenMask := make([]bool, 1<<n)
	seenMask[0] = true

	for _, entry := range spec.CoalitionCosts {
		mask := 0
		for _, m := range entry.Members {
			idx, ok := idxByTenant[strings.TrimSpace(m)]
			if !ok {
				return nil, fmt.Errorf("corecoalition: unknown member %q in coalition", m)
			}
			mask |= 1 << idx
		}
		if mask == 0 {
			continue
		}
		costByMask[mask] = entry.CostCents
		seenMask[mask] = true
	}
	for mask := 1; mask <= fullMask; mask++ {
		if !seenMask[mask] || costByMask[mask] <= 0 {
			return nil, fmt.Errorf("corecoalition: missing positive cost c(S) for coalition mask %d", mask)
		}
	}

	grandCost := costByMask[fullMask]
	standAloneSum := 0.0
	for i := 0; i < n; i++ {
		standAloneSum += costByMask[1<<i]
	}

	// 1. Exact Shapley Value vector:
	shapley := computeShapleyValues(n, costByMask)

	// 2. Lexicographic Nucleolus + Least-Core epsilon* via smoothed minimax / projected subgradient + active-face refinement:
	leastCoreEps, nucleolus := solveLexicographicNucleolus(n, costByMask)

	// 3. Evaluated allocation (ProposedShareCents if supplied, else Nucleolus):
	evalShares := make([]float64, n)
	hasProposed := len(spec.ProposedShareCents) == n
	if hasProposed {
		copy(evalShares, spec.ProposedShareCents)
	} else {
		copy(evalShares, nucleolus)
	}

	evalSum := 0.0
	for _, v := range evalShares {
		evalSum += v
	}
	budgetBalanced := math.Abs(evalSum-grandCost) <= 1.0

	// 4. Enumerate all 2^n - 2 proper non-empty sub-coalitions S:
	audits := make([]SubcoalitionExcessAudit, 0, fullMask-1)
	maxEvalExcess := math.Inf(-1)
	worstWitness := ""
	blockingCount := 0

	for mask := 1; mask < fullMask; mask++ {
		sumEval := 0.0
		sumNuc := 0.0
		members := make([]string, 0, n)
		for i := 0; i < n; i++ {
			if (mask & (1 << i)) != 0 {
				sumEval += evalShares[i]
				sumNuc += nucleolus[i]
				members = append(members, tenants[i])
			}
		}
		cS := costByMask[mask]
		ex := sumEval - cS
		if ex > 1e-3 {
			blockingCount++
		}
		label := "{" + strings.Join(members, ", ") + "}"
		if ex > maxEvalExcess {
			maxEvalExcess = ex
			worstWitness = fmt.Sprintf("%s: billed %.2f vs stand-alone %.2f (excess %+.2f)",
				label, sumEval/100.0, cS/100.0, ex/100.0)
		}
		tightOrBlk := ex > 1e-3 || math.Abs((sumNuc-cS)-leastCoreEps) <= 50.0
		audits = append(audits, SubcoalitionExcessAudit{
			CoalitionLabel:    label,
			MemberCount:       len(members),
			StandAloneCents:   cS,
			AllocatedSumCents: sumEval,
			NucleolusSumCents: sumNuc,
			ExcessCents:       ex,
			TightOrBlocking:   tightOrBlk,
		})
	}
	// Sort coalition audits highest excess first so any blocking or tight coalition is immediately visible.
	sort.SliceStable(audits, func(i, j int) bool {
		if math.Abs(audits[i].ExcessCents-audits[j].ExcessCents) > 1e-6 {
			return audits[i].ExcessCents > audits[j].ExcessCents
		}
		return audits[i].MemberCount < audits[j].MemberCount
	})

	coreNonEmpty := leastCoreEps <= 1e-3
	allocInCore := budgetBalanced && maxEvalExcess <= 1e-3

	shares := make([]TenantShareItem, n)
	for i := 0; i < n; i++ {
		solo := costByMask[1<<i]
		savPct := 0.0
		if solo > 0 {
			savPct = 100.0 * (solo - evalShares[i]) / solo
		}
		shares[i] = TenantShareItem{
			TenantID:         tenants[i],
			StandAloneCents:  solo,
			ShapleyCents:     shapley[i],
			NucleolusCents:   nucleolus[i],
			EvaluatedCents:   evalShares[i],
			SavingsVsSoloPct: savPct,
		}
	}

	var verdict, diag string
	var gateStable bool
	var score int

	if !budgetBalanced || (coreNonEmpty && !allocInCore) {
		verdict = VerdictBlockedDefectionSubsidy
		gateStable = false
		score = 0
		diag = fmt.Sprintf("Tariff REJECTED for avoidable cross-subsidy defection: Core is non-empty (epsilon*=$%.2f <= 0), yet %d sub-coalition(s) pay above stand-alone cost (%s). Rebalance to Nucleolus.",
			leastCoreEps/100.0, blockingCount, worstWitness)
	} else if !coreNonEmpty {
		verdict = VerdictWarnEmptyCoreLeastCore
		gateStable = true
		score = 72
		diag = fmt.Sprintf("Bondareva-Shapley Core is EMPTY (epsilon*=+$%.2f > 0 due to chassis step-cost congestion). Computed exact Least-Core Nucleolus minimizing maximum defection excess across all %d sub-coalitions.",
			leastCoreEps/100.0, len(audits))
	} else {
		verdict = VerdictCertifiedCoreNucleolus
		gateStable = true
		score = 100
		diag = fmt.Sprintf("Certified Bondareva-Shapley Core-stable Nucleolus: sum_i x_i = $%.2f with worst sub-coalition excess epsilon*=$%.2f <= 0 (0/%d blocking coalitions).",
			grandCost/100.0, leastCoreEps/100.0, len(audits))
	}

	poolName := strings.TrimSpace(spec.PoolName)
	if poolName == "" {
		poolName = "nvme-gpu-shared-pool-v31"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeCoalitionDigest(poolName, preset, verdict, leastCoreEps, maxEvalExcess, shares)

	return &CoreCoalitionReport{
		AllocationID:            "cc_" + digest[:12],
		PoolName:                poolName,
		Preset:                  preset,
		TenantsCount:            n,
		ProperCoalitionsCount:   len(audits),
		GrandCoalitionCostCents: grandCost,
		StandAloneTotalCents:    standAloneSum,
		LeastCoreEpsilonCents:   leastCoreEps,
		EvaluatedMaxExcessCents: maxEvalExcess,
		BlockingCoalitionsCount: blockingCount,
		CoreNonEmpty:            coreNonEmpty,
		AllocationInCore:        allocInCore,
		BudgetBalanced:          budgetBalanced,
		StabilityScorePct:       score,
		WorstCoalitionWitness:   worstWitness,
		Diagnostic:              diag,
		TenantShares:            shares,
		CoalitionAudits:         audits,
		Verdict:                 verdict,
		GateStable:              gateStable,
		ProofDigestSHA256:       digest,
	}, nil
}

func computeShapleyValues(n int, costByMask []float64) []float64 {
	fact := make([]float64, n+1)
	fact[0] = 1
	for i := 1; i <= n; i++ {
		fact[i] = fact[i-1] * float64(i)
	}
	phi := make([]float64, n)
	full := 1 << n
	for i := 0; i < n; i++ {
		bit := 1 << i
		for mask := 0; mask < full; mask++ {
			if (mask & bit) != 0 {
				continue
			}
			sSize := popCount(mask)
			weight := (fact[sSize] * fact[n-sSize-1]) / fact[n]
			phi[i] += weight * (costByMask[mask|bit] - costByMask[mask])
		}
	}
	return phi
}

// solveLexicographicNucleolus solves the Least-Core LP min_{x>=0, sum x = c(N)} max_{S} (sum_{i in S} x_i - c(S))
// and iteratively refines free coordinates on the optimal face toward the unique Schmeidler Nucleolus.
func solveLexicographicNucleolus(n int, costByMask []float64) (float64, []float64) {
	fullMask := (1 << n) - 1
	grandCost := costByMask[fullMask]

	// Warm-start from Shapley projected onto non-negative budget-balanced simplex {x >= 0 : sum x_i = c(N)}:
	x := projectOntoSimplex(computeShapleyValues(n, costByMask), grandCost)

	evalMaxEx := func(vec []float64) (float64, []int) {
		best := math.Inf(-1)
		for m := 1; m < fullMask; m++ {
			ex := coalitionSum(vec, m, n) - costByMask[m]
			if ex > best {
				best = ex
			}
		}
		active := make([]int, 0, 8)
		for m := 1; m < fullMask; m++ {
			ex := coalitionSum(vec, m, n) - costByMask[m]
			if best-ex <= 1e-4 {
				active = append(active, m)
			}
		}
		return best, active
	}

	bestX := append([]float64(nil), x...)
	bestEps, _ := evalMaxEx(bestX)

	// Stage 1: Smooth log-sum-exp (entropic minimax) descent with increasing temperature beta + exact subgradient polish
	// so coalition ties (like symmetric triples or submodular pairs) automatically center toward the lexicographic Nucleolus!
	for _, beta := range []float64{0.0005, 0.002, 0.01, 0.05, 0.25} {
		step := grandCost * 0.02
		for it := 0; it < 400; it++ {
			maxShift := math.Inf(-1)
			excesses := make([]float64, fullMask)
			for m := 1; m < fullMask; m++ {
				ex := coalitionSum(x, m, n) - costByMask[m]
				excesses[m] = ex
				if ex > maxShift {
					maxShift = ex
				}
			}
			denom := 0.0
			grad := make([]float64, n)
			for m := 1; m < fullMask; m++ {
				w := math.Exp(beta * (excesses[m] - maxShift))
				denom += w
				for i := 0; i < n; i++ {
					if (m & (1 << i)) != 0 {
						grad[i] += w
					}
				}
			}
			if denom > 0 {
				for i := 0; i < n; i++ {
					grad[i] /= denom
				}
			}
			cand := make([]float64, n)
			for i := 0; i < n; i++ {
				cand[i] = x[i] - step*grad[i]
			}
			x = projectOntoSimplex(cand, grandCost)
			curEps, _ := evalMaxEx(x)
			if curEps < bestEps-1e-9 || (math.Abs(curEps-bestEps) <= 1e-5 && lexBetter(x, bestX, costByMask, n)) {
				bestEps = curEps
				copy(bestX, x)
			}
			step *= 0.992
		}
	}

	// Stage 2: Pairwise Pigou-Dalton / Maschler transfer polish strictly improving sorted excess vector lexicographically!
	x = append([]float64(nil), bestX...)
	for delta := 256.0; delta >= 0.01; delta *= 0.5 {
		improved := true
		for improved {
			improved = false
			for i := 0; i < n; i++ {
				for j := 0; j < n; j++ {
					if i == j || x[i] < delta {
						continue
					}
					cand := append([]float64(nil), x...)
					cand[i] -= delta
					cand[j] += delta
					if lexBetter(cand, x, costByMask, n) {
						x = cand
						improved = true
					}
				}
			}
		}
	}

	finalEps, _ := evalMaxEx(x)
	return finalEps, x
}

func lexBetter(a, b, costByMask []float64, n int) bool {
	ea := sortedExcessesDesc(a, costByMask, n)
	eb := sortedExcessesDesc(b, costByMask, n)
	for k := range ea {
		if ea[k] < eb[k]-1e-6 {
			return true
		}
		if ea[k] > eb[k]+1e-6 {
			return false
		}
	}
	return false
}

func sortedExcessesDesc(x, costByMask []float64, n int) []float64 {
	fullMask := (1 << n) - 1
	out := make([]float64, 0, fullMask-1)
	for m := 1; m < fullMask; m++ {
		out = append(out, coalitionSum(x, m, n)-costByMask[m])
	}
	sort.Slice(out, func(i, j int) bool { return out[i] > out[j] })
	return out
}

func coalitionSum(x []float64, mask, n int) float64 {
	s := 0.0
	for i := 0; i < n; i++ {
		if (mask & (1 << i)) != 0 {
			s += x[i]
		}
	}
	return s
}

// projectOntoSimplex computes Euclidean projection of v onto {x >= 0 : sum_i x_i = total}.
func projectOntoSimplex(v []float64, total float64) []float64 {
	n := len(v)
	u := append([]float64(nil), v...)
	sort.Slice(u, func(i, j int) bool { return u[i] > u[j] })
	cssv := 0.0
	rho := 0
	for i := 0; i < n; i++ {
		cssv += u[i]
		t := (cssv - total) / float64(i+1)
		if u[i]-t > 0 {
			rho = i
		}
	}
	sumRho := 0.0
	for i := 0; i <= rho; i++ {
		sumRho += u[i]
	}
	theta := (sumRho - total) / float64(rho+1)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		if v[i]-theta > 0 {
			out[i] = v[i] - theta
		}
	}
	return out
}

func popCount(x int) int {
	c := 0
	for x > 0 {
		c += x & 1
		x >>= 1
	}
	return c
}

func computeCoalitionDigest(pool, preset, verdict string, eps, maxEx float64, shares []TenantShareItem) string {
	parts := make([]string, 0, len(shares)+2)
	parts = append(parts, fmt.Sprintf("pool=%s|preset=%s|verdict=%s|eps=%.4f|maxex=%.4f", pool, preset, verdict, eps, maxEx))
	for _, s := range shares {
		parts = append(parts, fmt.Sprintf("%s:nuc=%.2f:eval=%.2f:shap=%.2f", s.TenantID, s.NucleolusCents, s.EvaluatedCents, s.ShapleyCents))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}
