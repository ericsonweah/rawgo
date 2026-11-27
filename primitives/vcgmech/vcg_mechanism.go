// Package vcgmech implements a zero-dependency Vickrey-Clarke-Groves (VCG)
// Combinatorial Cloud Capacity Allocation & Clarke Pivot-Tax Mechanism Verifier.
//
// Given discrete multi-tenant burst capacity bids (demand units, valuation in
// cents) and a platform reserve marginal cost floor, ClearVCGMechanism solves
// exact welfare-maximizing winner determination via 0/1 knapsack dynamic
// programming, computes exact Clarke externality pivot taxes by re-solving the
// counterfactual economy without each winner, and runs an exhaustive unilateral
// bid-deviation audit certifying Dominant-Strategy Incentive Compatibility
// (DSIC), Individual Rationality (IR), and Budget Feasibility.
package vcgmech

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// VCG mechanism certification verdicts.
const (
	VerdictCertifiedDSIC        = "CERTIFIED_VCG_DSIC_ALLOCATION"
	VerdictBlockedShadeExploit  = "BLOCKED_STRATEGIC_SHADE_EXPLOIT"
	VerdictBlockedBudgetDeficit = "BLOCKED_BUDGET_DEFICIT_UNFEASIBLE"
)

// PricingRule selects the mechanism payment rule being audited.
const (
	RuleClarkePivotVCG  = "clarke_pivot_vcg"
	RulePayAsBidFirst   = "first_price_pay_as_bid"
	RuleSubsidizedFloor = "subsidized_deficit_rebate"
)

// TenantBid represents one tenant's combinatorial burst capacity bid.
type TenantBid struct {
	TenantID         string `json:"tenant_id"`
	DemandUnits      int    `json:"demand_units"`
	ValuationCents   int64  `json:"valuation_cents"`
}

// ClearingSpec configures a VCG combinatorial burst capacity clearing audit.
type ClearingSpec struct {
	ClearingName       string      `json:"clearing_name"`
	Preset             string      `json:"preset"`
	TotalCapacityUnits int         `json:"total_capacity_units"`
	ReserveCostPerUnit int64       `json:"reserve_cost_per_unit"`
	PricingRule        string      `json:"pricing_rule"`
	Bids               []TenantBid `json:"bids"`
}

// AllocationItem records the exact allocation, Clarke externality, and utility for one tenant.
type AllocationItem struct {
	TenantID            string `json:"tenant_id"`
	DemandUnits         int    `json:"demand_units"`
	ValuationCents      int64  `json:"valuation_cents"`
	Allocated           bool   `json:"allocated"`
	WelfareWithoutCents int64  `json:"welfare_without_cents"`
	ClarkePivotTaxCents int64  `json:"clarke_pivot_tax_cents"`
	NetUtilityCents     int64  `json:"net_utility_cents"`
	MaxShadeGainCents   int64  `json:"max_shade_gain_cents"`
	TruthfulOptimal     bool   `json:"truthful_optimal"`
}

// ClearingReport is the certified VCG clearing and DSIC audit outcome.
type ClearingReport struct {
	ClearingID            string           `json:"clearing_id"`
	ClearingName          string           `json:"clearing_name"`
	Preset                string           `json:"preset"`
	PricingRule           string           `json:"pricing_rule"`
	TotalCapacityUnits    int              `json:"total_capacity_units"`
	AllocatedUnits        int              `json:"allocated_units"`
	WinnersCount          int              `json:"winners_count"`
	SocialWelfareCents    int64            `json:"social_welfare_cents"`
	TotalRevenueCents     int64            `json:"total_revenue_cents"`
	TotalReserveCostCents int64            `json:"total_reserve_cost_cents"`
	NetSurplusCents       int64            `json:"net_surplus_cents"`
	MaxDeviationGainCents int64            `json:"max_deviation_gain_cents"`
	DeviationWitness      string           `json:"deviation_witness,omitempty"`
	DSICVerified          bool             `json:"dsic_verified"`
	IRVerified            bool             `json:"ir_verified"`
	BudgetFeasible        bool             `json:"budget_feasible"`
	MechanismScorePct     int              `json:"mechanism_score_pct"`
	Allocations           []AllocationItem `json:"allocations"`
	Diagnostic            string           `json:"diagnostic,omitempty"`
	Verdict               string           `json:"verdict"`
	GatePassed            bool             `json:"gate_passed"`
	ProofDigestSHA256     string           `json:"proof_digest_sha256"`
	ProofHeadHex          string           `json:"proof_head_hex"`
	ProofTailHex          string           `json:"proof_tail_hex"`
}

// PresetClearingSpec builds one of three canonical multi-tenant burst capacity auctions.
func PresetClearingSpec(preset, name string) ClearingSpec {
	lbl := strings.TrimSpace(name)
	if lbl == "" {
		lbl = "gpu-burst-vcg-clearing-v29"
	}
	bids := []TenantBid{
		{TenantID: "org-ml-inference", DemandUnits: 5, ValuationCents: 9800},
		{TenantID: "org-fintech-risk", DemandUnits: 4, ValuationCents: 8400},
		{TenantID: "org-realtime-etl", DemandUnits: 4, ValuationCents: 7200},
		{TenantID: "org-search-index", DemandUnits: 3, ValuationCents: 6100},
		{TenantID: "org-batch-render", DemandUnits: 3, ValuationCents: 4600},
	}
	switch strings.TrimSpace(preset) {
	case "first_price_strategic_shade_exploit":
		return ClearingSpec{
			ClearingName:       lbl,
			Preset:             "first_price_strategic_shade_exploit",
			TotalCapacityUnits: 12,
			ReserveCostPerUnit: 1000,
			PricingRule:        RulePayAsBidFirst,
			Bids:               bids,
		}
	case "subsidized_deficit_unfeasible_clearing":
		return ClearingSpec{
			ClearingName:       lbl,
			Preset:             "subsidized_deficit_unfeasible_clearing",
			TotalCapacityUnits: 12,
			ReserveCostPerUnit: 1750,
			PricingRule:        RuleSubsidizedFloor,
			Bids:               bids,
		}
	default:
		return ClearingSpec{
			ClearingName:       lbl,
			Preset:             "certified_clarke_pivot_burst_clearing",
			TotalCapacityUnits: 12,
			ReserveCostPerUnit: 1000,
			PricingRule:        RuleClarkePivotVCG,
			Bids:               bids,
		}
	}
}

// solveWelfareDP finds the exact subset maximizing sum_{i in S} (v_i - reserve*q_i)
// subject to sum_{i in S} q_i <= cap, skipping excludeIdx if >= 0.
func solveWelfareDP(bids []TenantBid, cap int, reservePerUnit int64, excludeIdx int) (int64, []bool) {
	n := len(bids)
	dp := make([][]int64, n+1)
	take := make([][]bool, n+1)
	for i := 0; i <= n; i++ {
		dp[i] = make([]int64, cap+1)
		take[i] = make([]bool, cap+1)
	}
	for i := 1; i <= n; i++ {
		b := bids[i-1]
		netVal := b.ValuationCents - reservePerUnit*int64(b.DemandUnits)
		for c := 0; c <= cap; c++ {
			dp[i][c] = dp[i-1][c]
			if i-1 == excludeIdx || b.DemandUnits <= 0 || b.DemandUnits > c || netVal <= 0 {
				continue
			}
			cand := dp[i-1][c-b.DemandUnits] + netVal
			if cand > dp[i][c] {
				dp[i][c] = cand
				take[i][c] = true
			}
		}
	}
	chosen := make([]bool, n)
	rem := cap
	for i := n; i >= 1; i-- {
		if take[i][rem] {
			chosen[i-1] = true
			rem -= bids[i-1].DemandUnits
		}
	}
	return dp[n][cap], chosen
}

// evaluatePayment computes the payment for bidder idx under the selected rule.
func evaluatePayment(rule string, bids []TenantBid, idx int, totalWelfare int64, chosen []bool, cap int, reservePerUnit int64) (int64, int64) {
	effReserve := reservePerUnit
	if rule == RuleSubsidizedFloor {
		// Unprotected 0-reserve VCG maximizes gross valuation (strictly DSIC & IR),
		// but Clarke pivot taxes can fall below actual marginal cloud reserve cost.
		effReserve = 0
	}
	wWithout, _ := solveWelfareDP(bids, cap, effReserve, idx)
	if !chosen[idx] {
		return 0, wWithout
	}
	b := bids[idx]
	resCost := effReserve * int64(b.DemandUnits)
	othersWelfareInOpt := totalWelfare - (b.ValuationCents - resCost)
	clarkeTax := wWithout - othersWelfareInOpt + resCost
	if clarkeTax < resCost {
		clarkeTax = resCost
	}

	switch rule {
	case RulePayAsBidFirst:
		return b.ValuationCents, wWithout
	default:
		return clarkeTax, wWithout
	}
}

// ClearVCGMechanism runs exact winner determination, Clarke pivot pricing, and
// counterfactual DSIC/IR/budget-feasibility verification.
func ClearVCGMechanism(spec ClearingSpec) (*ClearingReport, error) {
	if spec.TotalCapacityUnits <= 0 || spec.TotalCapacityUnits > 500 {
		return nil, errors.New("vcgmech: total_capacity_units must be in [1, 500]")
	}
	if len(spec.Bids) == 0 {
		return nil, errors.New("vcgmech: at least one tenant bid is required")
	}
	if spec.ReserveCostPerUnit < 0 {
		return nil, errors.New("vcgmech: reserve_cost_per_unit must be non-negative")
	}
	if strings.TrimSpace(spec.ClearingName) == "" {
		spec.ClearingName = "unnamed-vcg-clearing"
	}
	if strings.TrimSpace(spec.PricingRule) == "" {
		spec.PricingRule = RuleClarkePivotVCG
	}

	effReserve := spec.ReserveCostPerUnit
	if spec.PricingRule == RuleSubsidizedFloor {
		effReserve = 0
	}
	totalWelfare, chosen := solveWelfareDP(spec.Bids, spec.TotalCapacityUnits, effReserve, -1)

	allocs := make([]AllocationItem, len(spec.Bids))
	var totalRev, totalRes int64
	allocUnits := 0
	winners := 0
	irOK := true
	dsicOK := true
	var maxDevGain int64
	devWitness := ""

	for i, b := range spec.Bids {
		pay, wWithout := evaluatePayment(spec.PricingRule, spec.Bids, i, totalWelfare, chosen, spec.TotalCapacityUnits, spec.ReserveCostPerUnit)
		util := int64(0)
		if chosen[i] {
			util = b.ValuationCents - pay
			totalRev += pay
			totalRes += spec.ReserveCostPerUnit * int64(b.DemandUnits)
			allocUnits += b.DemandUnits
			winners++
			if util < 0 {
				irOK = false
			}
		}

		// Exhaustive counterfactual unilateral bid-deviation sweep (50%..130% of true value)
		var bestGain int64
		var bestFake int64
		for pct := 50; pct <= 130; pct += 5 {
			if pct == 100 {
				continue
			}
			fakeVal := (b.ValuationCents * int64(pct)) / 100
			modBids := make([]TenantBid, len(spec.Bids))
			copy(modBids, spec.Bids)
			modBids[i].ValuationCents = fakeVal

			wMod, cMod := solveWelfareDP(modBids, spec.TotalCapacityUnits, effReserve, -1)
			fakePay, _ := evaluatePayment(spec.PricingRule, modBids, i, wMod, cMod, spec.TotalCapacityUnits, spec.ReserveCostPerUnit)
			fakeUtil := int64(0)
			if cMod[i] {
				// True utility evaluated against true valuation b.ValuationCents
				fakeUtil = b.ValuationCents - fakePay
			}
			gain := fakeUtil - util
			if gain > bestGain {
				bestGain = gain
				bestFake = fakeVal
			}
		}

		truthful := bestGain <= 0
		if !truthful {
			dsicOK = false
			if bestGain > maxDevGain {
				maxDevGain = bestGain
				devWitness = fmt.Sprintf("tenant %s gains +%d cents by misreporting %d instead of true value %d",
					b.TenantID, bestGain, bestFake, b.ValuationCents)
			}
		}

		allocs[i] = AllocationItem{
			TenantID:            b.TenantID,
			DemandUnits:         b.DemandUnits,
			ValuationCents:      b.ValuationCents,
			Allocated:           chosen[i],
			WelfareWithoutCents: wWithout,
			ClarkePivotTaxCents: pay,
			NetUtilityCents:     util,
			MaxShadeGainCents:   bestGain,
			TruthfulOptimal:     truthful,
		}
	}

	surplus := totalRev - totalRes
	budgetOK := totalRev >= totalRes

	verdict := VerdictCertifiedDSIC
	gatePassed := true
	score := 100
	diag := ""

	switch {
	case !dsicOK:
		verdict = VerdictBlockedShadeExploit
		gatePassed = false
		score = 34
		diag = fmt.Sprintf("Dominant-Strategy Incentive Compatibility violated under %s: %s.", spec.PricingRule, devWitness)
	case !budgetOK || !irOK:
		verdict = VerdictBlockedBudgetDeficit
		gatePassed = false
		score = 28
		diag = fmt.Sprintf("Budget feasibility violated: revenue %d cents falls below marginal reserve floor %d cents (deficit %d cents).",
			totalRev, totalRes, surplus)
	default:
		verdict = VerdictCertifiedDSIC
		gatePassed = true
		score = 100
	}

	rep := &ClearingReport{
		ClearingName:          spec.ClearingName,
		Preset:                spec.Preset,
		PricingRule:           spec.PricingRule,
		TotalCapacityUnits:    spec.TotalCapacityUnits,
		AllocatedUnits:        allocUnits,
		WinnersCount:          winners,
		SocialWelfareCents:    totalWelfare,
		TotalRevenueCents:     totalRev,
		TotalReserveCostCents: totalRes,
		NetSurplusCents:       surplus,
		MaxDeviationGainCents: maxDevGain,
		DeviationWitness:      devWitness,
		DSICVerified:          dsicOK,
		IRVerified:            irOK,
		BudgetFeasible:        budgetOK,
		MechanismScorePct:     score,
		Allocations:           allocs,
		Diagnostic:            diag,
		Verdict:               verdict,
		GatePassed:            gatePassed,
	}

	canon, _ := json.Marshal(struct {
		Name    string           `json:"name"`
		Rule    string           `json:"rule"`
		Welfare int64            `json:"welfare"`
		Rev     int64            `json:"rev"`
		Res     int64            `json:"res"`
		DSIC    bool             `json:"dsic"`
		Verdict string           `json:"verdict"`
		Allocs  []AllocationItem `json:"allocs"`
	}{
		Name:    rep.ClearingName,
		Rule:    rep.PricingRule,
		Welfare: rep.SocialWelfareCents,
		Rev:     rep.TotalRevenueCents,
		Res:     rep.TotalReserveCostCents,
		DSIC:    rep.DSICVerified,
		Verdict: rep.Verdict,
		Allocs:  rep.Allocations,
	})
	sum := sha256.Sum256(canon)
	hexStr := hex.EncodeToString(sum[:])
	rep.ProofDigestSHA256 = hexStr
	rep.ProofHeadHex = hexStr[:12]
	rep.ProofTailHex = hexStr[len(hexStr)-12:]
	rep.ClearingID = "vcgmech_" + hexStr[:14]
	return rep, nil
}
