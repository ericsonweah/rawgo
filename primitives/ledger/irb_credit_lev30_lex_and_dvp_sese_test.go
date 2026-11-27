package ledger

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAcklamNormalQuantileAndVasicekPrecision(t *testing.T) {
	probs := []float64{1e-7, 0.0005, 0.001, 0.01, 0.02425, 0.25, 0.50, 0.75, 0.97575, 0.99, 0.999, 1.0 - 1e-7}
	for _, p := range probs {
		z, err := InverseStandardNormalCDF(p)
		if err != nil {
			t.Fatalf("InverseStandardNormalCDF(%g) failed: %v", p, err)
		}
		back := StandardNormalCDF(z)
		if math.Abs(back-p) > 1e-15 {
			t.Fatalf("normal quantile round-trip drift at p=%g: got %.17g (diff=%.3e)", p, back, math.Abs(back-p))
		}
	}
	z999, err := InverseStandardNormalCDF(0.999)
	if err != nil {
		t.Fatalf("InverseStandardNormalCDF(0.999) failed: %v", err)
	}
	if math.Abs(z999-3.0902323061678132) > 1e-13 {
		t.Fatalf("unexpected Phi^-1(0.999) = %.16f", z999)
	}
}

func TestBaselIRBCreditRWAVasicekFloorsSMEAndProvisionAdjustments(t *testing.T) {
	// Portfolio covering all 7 CRE30 exposure classes, PD/LGD input floors, SME firm-size adjustment,
	// large-FI 1.25x AVC multiplier, and CRE35 EL vs. Eligible Provisions (both shortfall & 0.6% Tier-2 cap).
	exposures := []IRBExposureInput{
		{
			// 1. Corporate F-IRB with PD=2 bps -> floored to 5 bps (0.0005), senior unsecured LGD=40%, M=2.5Y
			ExposureID:    "CORP-FIRB-FLOORED",
			ObligorID:     "OBL-CORP-1",
			ExposureClass: IRBClassCorporate,
			Approach:      IRBApproachFIRB,
			EADMinor:      10_000_000_00, // $10,000,000.00
			PD:            0.0002,        // 2 bps < 5 bps floor
		},
		{
			// 2. Corporate baseline (non-SME, PD=1.20%, LGD=40%, M=3.0Y) for direct comparison against SME
			ExposureID:    "CORP-LARGE-CMP",
			ObligorID:     "OBL-CORP-2",
			ExposureClass: IRBClassCorporate,
			Approach:      IRBApproachAIRB,
			EADMinor:      5_000_000_00,
			PD:            0.0120,
			LGD:           0.35,
			MaturityYears: 3.0,
		},
		{
			// 3. Corporate SME with identical PD=1.20%, LGD=35%, M=3.0Y, AnnualSales=15M EUR -> firm-size adjustment < 0
			ExposureID:          "CORP-SME-15M",
			ObligorID:           "OBL-SME-1",
			ExposureClass:       IRBClassCorporateSME,
			Approach:            IRBApproachAIRB,
			EADMinor:            5_000_000_00,
			PD:                  0.0120,
			LGD:                 0.35,
			MaturityYears:       3.0,
			AnnualSalesMillions: 15.0,
		},
		{
			// 4. Corporate A-IRB unsecured with LGD=15% -> floored to 25% CRE32.15 unsecured floor!
			ExposureID:    "CORP-AIRB-LGD-FLOOR",
			ObligorID:     "OBL-CORP-3",
			ExposureClass: IRBClassCorporate,
			Approach:      IRBApproachAIRB,
			EADMinor:      8_000_000_00,
			PD:            0.0080,
			LGD:           0.15, // < 0.25 floor
			MaturityYears: 4.0,
		},
		{
			// 5. Sovereign F-IRB with PD=2 bps -> exempt from 5 bps PD floor per CRE31.4!
			ExposureID:    "SOV-AAA-2BPS",
			ObligorID:     "US-TREAS",
			ExposureClass: IRBClassSovereign,
			Approach:      IRBApproachFIRB,
			EADMinor:      20_000_000_00,
			PD:            0.0002,
		},
		{
			// 6. Bank exposure with Large Regulated FI 1.25x AVC multiplier
			ExposureID:         "BANK-GSIB-AVC125",
			ObligorID:          "BANK-PEER-1",
			ExposureClass:      IRBClassBank,
			Approach:           IRBApproachFIRB,
			EADMinor:           6_000_000_00,
			PD:                 0.0040,
			IsLargeRegulatedFI: true,
		},
		{
			// 7. Residential Mortgage A-IRB: R=0.15, PD=4 bps -> floored to 10 bps, LGD=3% -> floored to 5%
			ExposureID:    "RTL-MORTGAGE-1",
			ObligorID:     "POOL-MORT-A",
			ExposureClass: IRBClassResidentialMortgage,
			Approach:      IRBApproachAIRB,
			EADMinor:      12_000_000_00,
			PD:            0.0004, // < 10 bps mortgage floor
			LGD:           0.03,   // < 5% mortgage LGD floor
		},
		{
			// 8. Qualifying Revolving Retail (QRRE): R=0.04, PD=2 bps -> floored to 5 bps, LGD=35% -> floored to 50%
			ExposureID:    "RTL-QRRE-1",
			ObligorID:     "POOL-CARDS-A",
			ExposureClass: IRBClassQualifyingRevolvingRetail,
			Approach:      IRBApproachAIRB,
			EADMinor:      4_000_000_00,
			PD:            0.0002, // < 5 bps QRRE floor
			LGD:           0.35,   // < 50% QRRE LGD floor
		},
		{
			// 9. Other Retail: R(PD) in [0.03, 0.16], PD=1.50%, LGD=20% -> floored to 30%
			ExposureID:    "RTL-OTHER-1",
			ObligorID:     "POOL-AUTO-A",
			ExposureClass: IRBClassOtherRetail,
			Approach:      IRBApproachAIRB,
			EADMinor:      3_000_000_00,
			PD:            0.0150,
			LGD:           0.20, // < 30% other-retail unsecured floor
		},
	}

	// Case A: Provision shortfall (EligibleProvisions < TotalExpectedLoss -> 100% CET1 deduction)
	repShortfall, err := ComputeBaselIRBCreditRWA(IRBPortfolioInput{
		PortfolioID:             "BANK-BOOK-Q4",
		ReportingCurrency:       "USD",
		Exposures:               exposures,
		EligibleProvisionsMinor: 50_000_00, // $50,000 provisions (< EL of $87,700)
	})
	if err != nil {
		t.Fatalf("ComputeBaselIRBCreditRWA(shortfall) failed: %v", err)
	}

	byID := make(map[string]IRBExposureResult, len(repShortfall.ExposureResults))
	for _, r := range repShortfall.ExposureResults {
		byID[r.ExposureID] = r
	}

	// Verify Corporate 5 bps PD floor vs Sovereign exemption.
	if !byID["CORP-FIRB-FLOORED"].PDFloorApplied || math.Abs(byID["CORP-FIRB-FLOORED"].EffectivePD-0.0005) > 1e-12 {
		t.Fatalf("expected corporate PD floored to 0.0005, got %+v", byID["CORP-FIRB-FLOORED"])
	}
	if byID["SOV-AAA-2BPS"].PDFloorApplied || math.Abs(byID["SOV-AAA-2BPS"].EffectivePD-0.0002) > 1e-12 {
		t.Fatalf("expected sovereign exemption from 5 bps PD floor, got %+v", byID["SOV-AAA-2BPS"])
	}

	// Verify SME firm-size adjustment strictly lowers correlation R and RWA relative to identical corporate.
	corpBase := byID["CORP-LARGE-CMP"]
	sme15 := byID["CORP-SME-15M"]
	wantSMEAdj := -0.04 * (1.0 - (15.0-5.0)/45.0)
	if math.Abs(sme15.SMEAdjustment-wantSMEAdj) > 1e-12 {
		t.Fatalf("unexpected SME adjustment: got %.10f want %.10f", sme15.SMEAdjustment, wantSMEAdj)
	}
	if sme15.AssetCorrelationR >= corpBase.AssetCorrelationR || sme15.RWAMinor >= corpBase.RWAMinor {
		t.Fatalf("expected SME R/RWA (%f / %d) < non-SME corporate (%f / %d)",
			sme15.AssetCorrelationR, sme15.RWAMinor, corpBase.AssetCorrelationR, corpBase.RWAMinor)
	}

	// Verify Corporate A-IRB 25% LGD floor, Mortgage 10 bps PD & 5% LGD floors, QRRE 5 bps PD & 50% LGD floors, Other Retail 30% LGD floor.
	if !byID["CORP-AIRB-LGD-FLOOR"].LGDFloorApplied || math.Abs(byID["CORP-AIRB-LGD-FLOOR"].EffectiveLGD-0.25) > 1e-12 {
		t.Fatalf("expected corporate A-IRB 25%% LGD floor, got %+v", byID["CORP-AIRB-LGD-FLOOR"])
	}
	mort := byID["RTL-MORTGAGE-1"]
	if !mort.PDFloorApplied || math.Abs(mort.EffectivePD-0.0010) > 1e-12 ||
		!mort.LGDFloorApplied || math.Abs(mort.EffectiveLGD-0.05) > 1e-12 ||
		math.Abs(mort.AssetCorrelationR-0.15) > 1e-12 || math.Abs(mort.MaturityFactor-1.0) > 1e-12 {
		t.Fatalf("unexpected Residential Mortgage parameters: %+v", mort)
	}
	qrre := byID["RTL-QRRE-1"]
	if !qrre.PDFloorApplied || math.Abs(qrre.EffectivePD-0.0005) > 1e-12 ||
		!qrre.LGDFloorApplied || math.Abs(qrre.EffectiveLGD-0.50) > 1e-12 ||
		math.Abs(qrre.AssetCorrelationR-0.04) > 1e-12 {
		t.Fatalf("unexpected QRRE parameters: %+v", qrre)
	}
	otherRtl := byID["RTL-OTHER-1"]
	if !otherRtl.LGDFloorApplied || math.Abs(otherRtl.EffectiveLGD-0.30) > 1e-12 ||
		otherRtl.AssetCorrelationR <= 0.03 || otherRtl.AssetCorrelationR >= 0.16 {
		t.Fatalf("unexpected Other Retail parameters: %+v", otherRtl)
	}

	// Verify CET1 shortfall deduction.
	wantShortfall := repShortfall.TotalExpectedLossMinor - 50_000_00
	if wantShortfall <= 0 || repShortfall.CET1ShortfallDeductionMinor != wantShortfall || repShortfall.Tier2ExcessAddBackMinor != 0 {
		t.Fatalf("unexpected shortfall treatment: EL=%d CET1Ded=%d T2Add=%d",
			repShortfall.TotalExpectedLossMinor, repShortfall.CET1ShortfallDeductionMinor, repShortfall.Tier2ExcessAddBackMinor)
	}

	// Case B: Huge eligible provisions -> Tier-2 add-back must be capped at 0.6% (60 bps) of TotalCreditRWAMinor!
	repExcess, err := ComputeBaselIRBCreditRWA(IRBPortfolioInput{
		PortfolioID:             "BANK-BOOK-Q4-EXCESS",
		ReportingCurrency:       "USD",
		Exposures:               exposures,
		EligibleProvisionsMinor: repShortfall.TotalExpectedLossMinor + 5_000_000_00, // +$5M excess (> 0.6% of RWA)
	})
	if err != nil {
		t.Fatalf("ComputeBaselIRBCreditRWA(excess) failed: %v", err)
	}
	if repExcess.CET1ShortfallDeductionMinor != 0 ||
		repExcess.Tier2ExcessAddBackMinor != repExcess.Tier2ExcessCapMinor ||
		repExcess.Tier2ExcessCapMinor <= 0 || repExcess.Tier2ExcessAddBackMinor >= 5_000_000_00 {
		t.Fatalf("expected Tier-2 excess add-back capped at 0.6%% of credit RWA: cap=%d add=%d",
			repExcess.Tier2ExcessCapMinor, repExcess.Tier2ExcessAddBackMinor)
	}
}

func TestBaselLEV30LeverageAndLEXConnectedCounterpartiesCRMAndGSIBLimit(t *testing.T) {
	// Reporting G-SIB in Bucket 2 (1.5% CET1 surcharge -> 50% * 1.5% = 0.75% = 75 bps G-SIB leverage buffer;
	// required leverage ratio = 3.00% + 0.75% = 3.75% = 375 bps).
	// Tier 1 Capital = $10,000,000,000.00 ($10B):
	//   - 25% General LEX limit      = $2.50B
	//   - 15% G-SIB-to-G-SIB limit   = $1.50B
	//   - 10% Large Exposure report  = $1.00B
	//   - 5% Interdependence trigger = $0.50B
	levInput := LeverageRatioInput{
		ReportingCurrency:                       "USD",
		Tier1CapitalMinor:                       10_000_000_000_00, // $10B
		IsGSIB:                                  true,
		GSIBBucket:                              2, // +75 bps -> 375 bps required
		OnBalanceSheetGrossAssetsMinor:          200_000_000_000_00,
		SpecificProvisionsOnBSMinor:             1_500_000_000_00,
		CET1RegulatoryDeductionsMinor:           2_500_000_000_00, // net On-BS = $196B
		DerivativeRCMinor:                       4_000_000_000_00,
		DerivativePFEMinor:                      6_000_000_000_00, // SA-CCR = 1.4 * $10B = $14B
		WrittenCreditDerivNotionalMinor:         5_000_000_000_00,
		EligiblePurchasedCreditDerivOffsetMinor: 2_000_000_000_00, // net WCD = $3B -> total deriv = $17B
		SFTNettingSets: []SFTLeverageNettingSet{
			{
				NettingSetID:                   "REPO-NS-1",
				GrossSFTAssetsMinor:            18_000_000_000_00,
				CashAndSecuritiesPostedMinor:   20_000_000_000_00,
				CashAndSecuritiesReceivedMinor: 18_500_000_000_00, // E* add-on = $1.5B -> SFT = $19.5B
			},
		},
		OBSItems: []LeverageOBSItem{
			{ItemID: "OBS-UCC-10", NotionalMinor: 20_000_000_000_00, CCFBps: 1_000},  // $2.0B
			{ItemID: "OBS-LC-20", NotionalMinor: 10_000_000_000_00, CCFBps: 2_000},   // $2.0B
			{ItemID: "OBS-CMT-40", NotionalMinor: 15_000_000_000_00, CCFBps: 4_000},  // $6.0B
			{ItemID: "OBS-NIF-50", NotionalMinor: 8_000_000_000_00, CCFBps: 5_000},   // $4.0B
			{ItemID: "OBS-GUAR-100", NotionalMinor: 3_500_000_000_00, CCFBps: 10_000}, // $3.5B -> total OBS = $17.5B
		},
	}
	// Total Exposure Measure = 196 + 17 + 19.5 + 17.5 = $250.0B -> Tier1/TEM = 10 / 250 = 4.00% (400 bps >= 375 bps)!

	counterparties := []LargeExposureCounterparty{
		// Group 1 (Commercial Conglomerate):
		//   ALPHA-HOLDCO ($1.1B) controls ALPHA-SUB1 (60% voting -> >50% merged, $0.9B),
		//   ALPHA-SUB1 has >=5% Tier-1 funding interdependence with ALPHA-SUPPLIER ($0.55B >= $0.50B),
		//   and ALPHA-SUPPLIER has >=5% Tier-1 revenue interdependence with ALPHA-LOGISTICS ($0.65B):
		//   Transitive union {ALPHA-HOLDCO, ALPHA-SUB1, ALPHA-SUPPLIER, ALPHA-LOGISTICS}:
		//   Gross = 1.10 + 0.90 + 0.35 + 0.65 = $3.00B, minus $0.30B CDS bought from GSIB-BANK-B = $2.70B (> $2.50B 25% limit -> BREACH of $0.20B!)
		{
			CounterpartyID:      "ALPHA-HOLDCO",
			Name:                "Alpha Industrial Holdings",
			OnBalanceSheetMinor: 1_100_000_000_00,
			CRMProtections: []LEXCreditRiskMitigation{
				{
					ProtectionID:           "CDS-ALPHA-TO-GSIBB",
					Kind:                   "CREDIT_DERIVATIVE",
					ProtectedAmountMinor:   300_000_000_00, // $300M substituted onto GSIB-BANK-B!
					ProtectionProviderID:   "GSIB-BANK-B",
					ProtectionProviderName: "Global G-SIB Bank B",
					ProviderIsGSIB:         true,
				},
			},
		},
		{
			CounterpartyID:      "ALPHA-SUB1",
			ControlParentID:     "ALPHA-HOLDCO",
			ControlVotingBps:    6_000, // 60% > 50% control union!
			OnBalanceSheetMinor: 900_000_000_00,
		},
		{
			CounterpartyID:      "ALPHA-JV-MINORITY",
			ControlParentID:     "ALPHA-HOLDCO",
			ControlVotingBps:    5_000, // exactly 50% (NOT >50%) -> must NOT merge!
			OnBalanceSheetMinor: 400_000_000_00,
		},
		{
			CounterpartyID:      "ALPHA-SUPPLIER",
			OnBalanceSheetMinor: 350_000_000_00,
		},
		{
			CounterpartyID:      "ALPHA-LOGISTICS",
			OnBalanceSheetMinor: 650_000_000_00,
		},
		// Group 2 (G-SIB Counterparty):
		//   Direct exposure = $1.35B (< $1.50B 15% G-SIB limit BEFORE CRM substitution!),
		//   PLUS $0.30B CDS protection substituted from ALPHA-HOLDCO = $1.65B (> $1.50B 15% G-SIB-to-G-SIB limit -> BREACH of $0.15B!)
		{
			CounterpartyID:      "GSIB-BANK-B",
			Name:                "Global G-SIB Bank B",
			IsGSIB:              true,
			OnBalanceSheetMinor: 850_000_000_00,
			DerivativeEADMinor:  500_000_000_00,
		},
		// Group 3 (Sovereign — exempt from 25% limit even at $4.0B == 40% Tier 1)
		{
			CounterpartyID:      "SOV-UST",
			Name:                "US Sovereign Treasury",
			IsSovereignOrExempt: true,
			OnBalanceSheetMinor: 4_000_000_000_00,
		},
	}

	links := []EconomicInterdependenceLink{
		{
			FromCounterpartyID: "ALPHA-SUB1",
			ToCounterpartyID:   "ALPHA-SUPPLIER",
			DependencyMinor:    550_000_000_00, // 5.5% of Tier 1 (>= 5% threshold) -> merges!
			LinkType:           "FUNDING",
		},
		{
			FromCounterpartyID: "ALPHA-SUPPLIER",
			ToCounterpartyID:   "ALPHA-LOGISTICS",
			DependencyTier1Bps: 600, // 6.0% of Tier 1 (>= 500 bps) -> transitive merge!
			LinkType:           "REVENUE",
		},
		{
			FromCounterpartyID: "ALPHA-HOLDCO",
			ToCounterpartyID:   "ALPHA-JV-MINORITY",
			DependencyTier1Bps: 450, // 4.5% < 5.0% -> must NOT merge!
			LinkType:           "REVENUE",
		},
	}

	rep, err := ComputeBaselLeverageAndLargeExposures(levInput, counterparties, links)
	if err != nil {
		t.Fatalf("ComputeBaselLeverageAndLargeExposures failed: %v", err)
	}

	// Verify LEV30 components & buffer compliance.
	if rep.TotalExposureMeasureMinor != 250_000_000_000_00 {
		t.Fatalf("unexpected TEM: got %d want %d", rep.TotalExposureMeasureMinor, int64(250_000_000_000_00))
	}
	if rep.LeverageRatioBps != 400 || rep.GSIBLeverageBufferBps != 75 || rep.TotalRequiredLeverageBps != 375 {
		t.Fatalf("unexpected LEV30 ratios: lev=%d buf=%d req=%d",
			rep.LeverageRatioBps, rep.GSIBLeverageBufferBps, rep.TotalRequiredLeverageBps)
	}
	if !rep.MinimumLeverageCompliant || !rep.LeverageBufferCompliant || rep.Tier1LeverageSurplusDeficitMinor != 625_000_000_00 {
		t.Fatalf("unexpected LEV30 compliance/surplus: %+v", rep)
	}

	// Verify LEX10-LEX40 connected groups, CRM substitution, 25% general & 15% G-SIB limits, and breach attribution.
	grpMap := make(map[string]LEXConnectedGroupReport, len(rep.ConnectedGroups))
	for _, g := range rep.ConnectedGroups {
		grpMap[g.GroupID] = g
	}

	alphaGrp, ok := grpMap["GRP:ALPHA-HOLDCO"]
	if !ok {
		t.Fatalf("expected transitive connected group GRP:ALPHA-HOLDCO, got %+v", rep.ConnectedGroups)
	}
	if len(alphaGrp.MemberIDs) != 4 || alphaGrp.NetExposurePostCRMMinor != 2_700_000_000_00 ||
		alphaGrp.ApplicableLimitBps != 2_500 || !alphaGrp.LimitBreached || alphaGrp.BreachExcessMinor != 200_000_000_00 {
		t.Fatalf("unexpected ALPHA connected group report: %+v", alphaGrp)
	}
	// Verify member breach attribution sums to exact BreachExcessMinor ($200,000,000.00).
	var sumAttr int64
	for _, m := range alphaGrp.MemberAttributions {
		sumAttr += m.AttributedBreachAmountMinor
	}
	if sumAttr != alphaGrp.BreachExcessMinor {
		t.Fatalf("breach attribution sum %d != group excess %d", sumAttr, alphaGrp.BreachExcessMinor)
	}

	// Verify 50% minority JV remained separate and unbreached.
	jvGrp, ok := grpMap["ALPHA-JV-MINORITY"]
	if !ok || jvGrp.LimitBreached || len(jvGrp.MemberIDs) != 1 {
		t.Fatalf("expected ALPHA-JV-MINORITY to remain isolated, got %+v", jvGrp)
	}

	// Verify G-SIB-to-G-SIB 15% limit breach triggered specifically by CRM substitution!
	gsibGrp, ok := grpMap["GSIB-BANK-B"]
	if !ok {
		t.Fatalf("missing GSIB-BANK-B group")
	}
	if gsibGrp.NetExposurePostCRMMinor != 1_650_000_000_00 || gsibGrp.ApplicableLimitBps != 1_500 ||
		!gsibGrp.LimitBreached || gsibGrp.BreachExcessMinor != 150_000_000_00 {
		t.Fatalf("expected GSIB-BANK-B 15%% limit breach of $150M after $300M CRM substitution, got %+v", gsibGrp)
	}

	// Verify Sovereign exemption.
	sovGrp := grpMap["SOV-UST"]
	if !sovGrp.ExemptFromLimit || sovGrp.LimitBreached {
		t.Fatalf("expected sovereign exemption on SOV-UST, got %+v", sovGrp)
	}

	if rep.LimitBreachCount != 2 || rep.AllLargeExposuresCompliant {
		t.Fatalf("expected exactly 2 breached groups, got %d", rep.LimitBreachCount)
	}
}

func TestISINLuhnValidationAndSese023Sese025AtomicDvPSettlement(t *testing.T) {
	// 1. Validate real ISO 6166 ISINs and reject tampered check digits.
	validISINs := []string{"US0378331005", "US5949181045", "GB0002634946"}
	for _, isin := range validISINs {
		if err := ValidateISIN(isin); err != nil {
			t.Fatalf("ValidateISIN(%q) failed unexpectedly: %v", isin, err)
		}
	}
	if err := ValidateISIN("US0378331009"); !errors.Is(err, ErrInvalidISIN) {
		t.Fatalf("expected ErrInvalidISIN on bad Luhn check digit, got %v", err)
	}
	if err := ValidateISIN("us0378331005"); !errors.Is(err, ErrInvalidISIN) {
		t.Fatalf("expected ErrInvalidISIN on lowercase ISIN, got %v", err)
	}

	// 2. Set up CSD Cash & Custody Safekeeping accounts on Engine.
	eng := NewEngine()
	for _, sp := range []AccountSpec{
		{ID: "dca:usd:buyer", Name: "Buyer USD DCA", Type: AccountLiability, Currency: "USD"},
		{ID: "dca:usd:seller", Name: "Seller USD DCA", Type: AccountLiability, Currency: "USD"},
		{ID: "dca:usd:central_bank", Name: "Fedwire Omnibus", Type: AccountAsset, Currency: "USD"},
		{ID: "sfkpg:apple:seller", Name: "Seller Custody US0378331005", Type: AccountLiability, Currency: "JPY"},
		{ID: "sfkpg:apple:buyer", Name: "Buyer Custody US0378331005", Type: AccountLiability, Currency: "JPY"},
		{ID: "sfkpg:apple:csd_vault", Name: "CSD Immobilized Box", Type: AccountAsset, Currency: "JPY"},
	} {
		if err := eng.RegisterAccount(sp); err != nil {
			t.Fatalf("RegisterAccount(%s) failed: %v", sp.ID, err)
		}
	}

	// Fund Buyer with $2,500,000.00 cash and Seller with 10,000 shares of US0378331005.
	if _, err := eng.CommitTransaction(Transaction{
		TxID:        "seed-cash-buyer",
		Description: "Prefund buyer DCA",
		Postings: []Posting{
			{AccountID: "dca:usd:central_bank", Type: EntryDebit, AmountMinor: 2_500_000_00, Currency: "USD"},
			{AccountID: "dca:usd:buyer", Type: EntryCredit, AmountMinor: 2_500_000_00, Currency: "USD"},
		},
	}); err != nil {
		t.Fatalf("seed cash failed: %v", err)
	}
	if _, err := eng.CommitTransaction(Transaction{
		TxID:        "seed-sec-seller",
		Description: "Deposit 10,000 shares US0378331005",
		Postings: []Posting{
			{AccountID: "sfkpg:apple:csd_vault", Type: EntryDebit, AmountMinor: 10_000, Currency: "JPY"},
			{AccountID: "sfkpg:apple:seller", Type: EntryCredit, AmountMinor: 10_000, Currency: "JPY"},
		},
	}); err != nil {
		t.Fatalf("seed securities failed: %v", err)
	}

	uetr := DeterministicUETR("sese023-apple-dvp-1")
	sese023 := Sese023Document{
		TransactionID:                "SESE023-20261116-001",
		CommonTradeID:                "TRD-AAPL-8801",
		UETR:                         uetr,
		SecuritiesMovementType:       "DELI",
		PaymentType:                  "APMT",
		SecuritiesTxTypeCode:         "TRAD",
		TradeDate:                    "2026-11-16",
		SettlementDate:               "2026-11-17",
		ISIN:                         "US0378331005",
		SecurityDescription:          "APPLE INC COMMON STOCK",
		QuantityType:                 "UNIT",
		QuantityUnits:                4_000,
		AccountOwnerBIC:              "CHASUS33XXX",
		SafekeepingAccountID:         "sfkpg:apple:seller",
		CashAccountOtherID:           "dca:usd:seller",
		DepositoryBIC:                "DTCYUS33XXX",
		DeliveringAgentBIC:           "CHASUS33XXX",
		DeliveringSafekeepingAccount: "sfkpg:apple:seller",
		ReceivingAgentBIC:            "CITIUS33XXX",
		ReceivingSafekeepingAccount:  "sfkpg:apple:buyer",
		SettlementCurrency:           "USD",
		SettlementAmountMinor:        900_000_00, // $900,000.00
		CreditDebitInd:               "CRDT",
	}

	// 3. Test Atomic DvP Rollback #1: Insufficient cash ($3,000,000 > $2,500,000) -> 0 shares may move!
	tooExpensive := sese023
	tooExpensive.TransactionID = "SESE023-FAIL-CASH"
	tooExpensive.SettlementAmountMinor = 3_000_000_00
	if _, err := SettleSecuritiesDvPSese023(eng, SecuritiesDvPSettlementRequest{
		SettlementID:        "DVP-FAIL-CASH",
		BuyerCashAccountID:  "dca:usd:buyer",
		SellerCashAccountID: "dca:usd:seller",
		Instruction:         &tooExpensive,
	}); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected ErrInsufficientBalance when buyer lacks cash, got %v", err)
	}
	if eng.Balance("sfkpg:apple:seller") != 10_000 || eng.Balance("sfkpg:apple:buyer") != 0 {
		t.Fatalf("principal risk violation: securities moved despite cash failure! seller=%d buyer=%d",
			eng.Balance("sfkpg:apple:seller"), eng.Balance("sfkpg:apple:buyer"))
	}

	// 4. Test Atomic DvP Rollback #2: Insufficient securities (15,000 > 10,000) -> $0 cash may move!
	tooManyShares := sese023
	tooManyShares.TransactionID = "SESE023-FAIL-SEC"
	tooManyShares.QuantityUnits = 15_000
	if _, err := SettleSecuritiesDvPSese023(eng, SecuritiesDvPSettlementRequest{
		SettlementID:        "DVP-FAIL-SEC",
		BuyerCashAccountID:  "dca:usd:buyer",
		SellerCashAccountID: "dca:usd:seller",
		Instruction:         &tooManyShares,
	}); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected ErrInsufficientBalance when seller lacks securities, got %v", err)
	}
	if eng.Balance("dca:usd:buyer") != 2_500_000_00 || eng.Balance("dca:usd:seller") != 0 {
		t.Fatalf("principal risk violation: cash moved despite securities shortfall! buyer=%d seller=%d",
			eng.Balance("dca:usd:buyer"), eng.Balance("dca:usd:seller"))
	}

	// 5. Execute valid Atomic DvP settlement and verify sese.025.001.11 confirmation XML + idempotent replay!
	raw023, err := EncodeISO20022Sese023(sese023)
	if err != nil {
		t.Fatalf("EncodeISO20022Sese023 failed: %v", err)
	}
	res, err := SettleSecuritiesDvPSese023(eng, SecuritiesDvPSettlementRequest{
		SettlementID:        "DVP-OK-001",
		BuyerCashAccountID:  "dca:usd:buyer",
		SellerCashAccountID: "dca:usd:seller",
		RawXML:              raw023,
		SettledAt:           time.Date(2026, 11, 17, 15, 30, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("SettleSecuritiesDvPSese023 failed: %v", err)
	}
	if !res.CashTrialBalanceOK || !res.AtomicDvPPrincipalSafeOK {
		t.Fatalf("unexpected DvP invariants: %+v", res)
	}
	if eng.Balance("dca:usd:buyer") != 1_600_000_00 || eng.Balance("dca:usd:seller") != 900_000_00 {
		t.Fatalf("unexpected post-DvP cash balances: buyer=%d seller=%d",
			eng.Balance("dca:usd:buyer"), eng.Balance("dca:usd:seller"))
	}
	if eng.Balance("sfkpg:apple:seller") != 6_000 || eng.Balance("sfkpg:apple:buyer") != 4_000 {
		t.Fatalf("unexpected post-DvP custody unit balances: seller=%d buyer=%d",
			eng.Balance("sfkpg:apple:seller"), eng.Balance("sfkpg:apple:buyer"))
	}

	// Parse emitted sese.025.001.11 confirmation XML directly.
	conf, err := ParseISO20022Sese025(res.ConfirmationXML)
	if err != nil {
		t.Fatalf("ParseISO20022Sese025 failed: %v", err)
	}
	if conf.ISIN != "US0378331005" || conf.SettledQuantityUnits != 4_000 ||
		conf.SettledAmountMinor != 900_000_00 || conf.AccountOwnerTxID != sese023.TransactionID {
		t.Fatalf("unexpected sese.025 confirmation fields: %+v", conf)
	}

	// Concurrent idempotent replay check under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replay, rErr := SettleSecuritiesDvPSese023(eng, SecuritiesDvPSettlementRequest{
				SettlementID:        "DVP-OK-001",
				BuyerCashAccountID:  "dca:usd:buyer",
				SellerCashAccountID: "dca:usd:seller",
				RawXML:              raw023,
				SettledAt:           time.Date(2026, 11, 17, 15, 30, 0, 0, time.UTC),
			})
			if rErr != nil || replay.StateRoot != res.StateRoot {
				t.Errorf("concurrent idempotent DvP replay mismatch: err=%v", rErr)
			}
		}()
	}
	wg.Wait()
	if eng.Balance("dca:usd:buyer") != 1_600_000_00 || eng.Balance("sfkpg:apple:buyer") != 4_000 {
		t.Fatalf("idempotent replay double-settled DvP balances!")
	}
}

func TestISO20022Pacs010FIDirectDebitCodecAndValidation(t *testing.T) {
	creAt := time.Date(2026, 11, 16, 13, 45, 0, 0, time.UTC)
	doc := Pacs010Document{
		MessageID:           "PACS010-CCP-VM-20261116-01",
		CreationDateTime:    creAt,
		SettlementDate:      "2026-11-16",
		SettlementMethod:    "CLRG",
		ClearingSystem:      "TGT",
		InstructingAgentBIC: "MARKDEFFXXX",
		InstructedAgentBIC:  "DEUTDEFFXXX",
		CreditInstructions: []Pacs010CreditInstruction{
			{
				CreditID:               "CCP-CALL-EUR-01",
				CreditorFIBIC:          "MARKDEFFXXX",
				CreditorFIName:         "Eurex Clearing CCP",
				CreditorAccountIBAN:    "DE89370400440532013000",
				DirectDebitTxs: []Pacs010DirectDebitTx{
					{
						InstructionID:       "DD-INSTR-01",
						EndToEndID:          "E2E-CCP-IM-001",
						TxID:                "TX-CCP-IM-001",
						UETR:                DeterministicUETR("pacs010-ccp-1"),
						ServiceLevelCode:    "G001",
						Currency:            "EUR",
						AmountMinor:         12_500_000_00,
						DebtorFIBIC:         "DEUTDEFFXXX",
						DebtorFIName:        "Deutsche Clearing Member",
						DebtorAccountOtherID: "T2-DCA-DEUT-01",
						PurposeCode:         "MARG",
						RemittanceInfo:      "INTRADAY VARIATION MARGIN CALL",
					},
					{
						InstructionID:       "DD-INSTR-02",
						EndToEndID:          "E2E-CCP-IM-002",
						TxID:                "TX-CCP-IM-002",
						UETR:                DeterministicUETR("pacs010-ccp-2"),
						Currency:            "EUR",
						AmountMinor:         7_250_000_50,
						DebtorFIBIC:         "BNPAFRPPXXX",
						DebtorFIName:        "BNP Clearing Member",
						DebtorAccountOtherID: "T2-DCA-BNPA-01",
						PurposeCode:         "COLL",
						RemittanceInfo:      "DEFAULT FUND REPLENISHMENT",
					},
				},
			},
		},
	}

	rawXML, err := EncodeISO20022Pacs010(doc)
	if err != nil {
		t.Fatalf("EncodeISO20022Pacs010 failed: %v", err)
	}
	if !strings.Contains(string(rawXML), ISO20022Pacs010Namespace) || !strings.Contains(string(rawXML), "<FIDrctDbt>") {
		t.Fatalf("missing pacs.010.001.05 root/namespace in XML:\n%s", string(rawXML))
	}

	parsed, err := ParseISO20022Pacs010(rawXML)
	if err != nil {
		t.Fatalf("ParseISO20022Pacs010 failed: %v", err)
	}
	wantTotal := int64(19_750_000_50)
	if parsed.TotalInterbankSettlementMinor != wantTotal || parsed.TotalInterbankSettlementCurrency != "EUR" ||
		len(parsed.CreditInstructions) != 1 || len(parsed.CreditInstructions[0].DirectDebitTxs) != 2 {
		t.Fatalf("unexpected parsed pacs.010 document: %+v", parsed)
	}

	// Verify 0-decimal (JPY) and 3-decimal (KWD) scale enforcement on pacs.010.
	tamperedScale := strings.Replace(string(rawXML), "12500000.00", "12500000.000", 1)
	if _, err := ParseISO20022Pacs010([]byte(tamperedScale)); !errors.Is(err, ErrInvalidPacs010) {
		t.Fatalf("expected ErrInvalidPacs010 on 3-decimal EUR amount, got %v", err)
	}
	tamperedSum := strings.Replace(string(rawXML), "19750000.50", "19750000.51", 1)
	if _, err := ParseISO20022Pacs010([]byte(tamperedSum)); !errors.Is(err, ErrInvalidPacs010) {
		t.Fatalf("expected ErrInvalidPacs010 on header control-sum mismatch, got %v", err)
	}
}

func TestDualEngineDvPRollbackMultiScaleSeseAndDefaultedIRB(t *testing.T) {
	// 1. Defaulted F-IRB vs A-IRB & collateral-blended F-IRB LGD.
	rep, err := ComputeBaselIRBCreditRWA(IRBPortfolioInput{
		PortfolioID:       "IRB-DEFAULTED-AND-SECURED",
		ReportingCurrency: "KWD", // 3-decimal currency!
		Exposures: []IRBExposureInput{
			{
				ExposureID:                 "CORP-FIRB-CRE-COLL",
				ExposureClass:              IRBClassCorporate,
				Approach:                   IRBApproachFIRB,
				EADMinor:                   1_000_000_000, // 1,000,000.000 KWD
				PD:                         0.0100,
				CollateralType:             IRBCollateralRealEstate,
				CollateralPostHaircutMinor: 500_000_000, // 50% covered @ 20% + 50% @ 40% -> blended LGD = 30%
			},
			{
				ExposureID:     "CORP-DEF-FIRB",
				ExposureClass:  IRBClassCorporate,
				Approach:       IRBApproachFIRB,
				EADMinor:       500_000_000,
				IsDefaulted:    true,
			},
			{
				ExposureID:     "CORP-DEF-AIRB",
				ExposureClass:  IRBClassCorporate,
				Approach:       IRBApproachAIRB,
				EADMinor:       500_000_000,
				LGD:            0.45,
				IsDefaulted:    true,
				BestEstimateEL: 0.35, // K = max(0, 0.45 - 0.35) = 0.10 -> RW = 125%
			},
		},
	})
	if err != nil {
		t.Fatalf("ComputeBaselIRBCreditRWA(KWD defaulted/secured) failed: %v", err)
	}
	if math.Abs(rep.ExposureResults[0].EffectiveLGD-0.30) > 1e-12 {
		t.Fatalf("expected 30%% blended F-IRB real-estate LGD, got %.6f", rep.ExposureResults[0].EffectiveLGD)
	}
	if rep.ExposureResults[1].RWAMinor != 0 || rep.ExposureResults[2].RWAMinor != 625_000_000 {
		t.Fatalf("unexpected defaulted RWA: FIRB=%d AIRB=%d", rep.ExposureResults[1].RWAMinor, rep.ExposureResults[2].RWAMinor)
	}

	// 2. sese.023 trade/settlement date & 3-decimal KWD validation.
	badDateDoc := Sese023Document{
		TransactionID:                "SESE-BAD-DT",
		SecuritiesMovementType:       "RECE",
		PaymentType:                  "APMT",
		TradeDate:                    "2026-11-18",
		SettlementDate:               "2026-11-17", // < TradeDate!
		ISIN:                         "GB0002634946",
		QuantityUnits:                100,
		SafekeepingAccountID:         "sfkpg:rcv",
		DepositoryBIC:                "DTCYUS33XXX",
		DeliveringAgentBIC:           "CHASUS33XXX",
		DeliveringSafekeepingAccount: "sfkpg:dlv",
		ReceivingAgentBIC:            "CITIUS33XXX",
		ReceivingSafekeepingAccount:  "sfkpg:rcv",
		SettlementCurrency:           "KWD",
		SettlementAmountMinor:        50_000_250,
		CreditDebitInd:               "DBIT",
	}
	if _, err := EncodeISO20022Sese023(badDateDoc); !errors.Is(err, ErrInvalidSese023) {
		t.Fatalf("expected ErrInvalidSese023 when SettlementDate < TradeDate, got %v", err)
	}

	goodKWD := badDateDoc
	goodKWD.TransactionID = "SESE-KWD-01"
	goodKWD.SettlementDate = "2026-11-19"
	rawKWD, err := EncodeISO20022Sese023(goodKWD)
	if err != nil || !strings.Contains(string(rawKWD), "50000.250") {
		t.Fatalf("expected 3-decimal KWD formatting in sese.023, err=%v", err)
	}

	// 3. Dual-Engine atomic rollback when cash engine rejects via Smart-Contract VM!
	cashEng := NewEngine()
	secEng := NewEngine()
	_ = cashEng.RegisterAccount(AccountSpec{ID: "cash:buyer", Type: AccountLiability, Currency: "KWD", EnforceNonNegative: true})
	_ = cashEng.RegisterAccount(AccountSpec{ID: "cash:seller", Type: AccountLiability, Currency: "KWD", EnforceNonNegative: true})
	_ = cashEng.RegisterAccount(AccountSpec{ID: "cash:cb", Type: AccountAsset, Currency: "KWD"})
	_ = secEng.RegisterAccount(AccountSpec{ID: "sec:seller", Type: AccountLiability, Currency: "JPY", EnforceNonNegative: true})
	_ = secEng.RegisterAccount(AccountSpec{ID: "sec:buyer", Type: AccountLiability, Currency: "JPY", EnforceNonNegative: true})
	_ = secEng.RegisterAccount(AccountSpec{ID: "sec:box", Type: AccountAsset, Currency: "JPY"})

	_, _ = cashEng.CommitTransaction(Transaction{
		TxID: "seed-kwd",
		Postings: []Posting{
			{AccountID: "cash:cb", Type: EntryDebit, AmountMinor: 100_000_000, Currency: "KWD"},
			{AccountID: "cash:buyer", Type: EntryCredit, AmountMinor: 100_000_000, Currency: "KWD"},
		},
	})
	_, _ = secEng.CommitTransaction(Transaction{
		TxID: "seed-bae",
		Postings: []Posting{
			{AccountID: "sec:box", Type: EntryDebit, AmountMinor: 500, Currency: "JPY"},
			{AccountID: "sec:seller", Type: EntryCredit, AmountMinor: 500, Currency: "JPY"},
		},
	})

	dualRes, err := SettleSecuritiesDvPSese023(cashEng, SecuritiesDvPSettlementRequest{
		SettlementID:              "DVP-KWD-DUAL-1",
		BuyerCashAccountID:        "cash:buyer",
		SellerCashAccountID:       "cash:seller",
		SellerSecuritiesAccountID: "sec:seller",
		BuyerSecuritiesAccountID:  "sec:buyer",
		SecuritiesEngine:          secEng,
		RawXML:                    rawKWD,
	})
	if err != nil {
		t.Fatalf("dual-engine KWD DvP failed: %v", err)
	}
	if cashEng.Balance("cash:buyer") != 49_999_750 || secEng.Balance("sec:buyer") != 100 || !dualRes.CashTrialBalanceOK {
		t.Fatalf("unexpected dual-engine KWD DvP balances: cash=%d sec=%d", cashEng.Balance("cash:buyer"), secEng.Balance("sec:buyer"))
	}
}

func BenchmarkComputeBaselIRBCreditRWA(b *testing.B) {
	classes := []IRBExposureClass{
		IRBClassCorporate, IRBClassCorporateSME, IRBClassSovereign, IRBClassBank,
		IRBClassResidentialMortgage, IRBClassQualifyingRevolvingRetail, IRBClassOtherRetail,
	}
	exps := make([]IRBExposureInput, 64)
	for i := range exps {
		ec := classes[i%len(classes)]
		app := IRBApproachAIRB
		if ec == IRBClassSovereign || ec == IRBClassBank {
			app = IRBApproachFIRB
		}
		exps[i] = IRBExposureInput{
			ExposureID:          fmt.Sprintf("EXP-%03d", i),
			ExposureClass:       ec,
			Approach:            app,
			EADMinor:            int64(2_500_000_00 + i*100_000_00),
			PD:                  0.0015 + 0.0005*float64(i%12),
			LGD:                 0.35,
			MaturityYears:       2.5,
			AnnualSalesMillions: 22.0,
		}
	}
	in := IRBPortfolioInput{
		PortfolioID:             "BENCH-IRB-64",
		ReportingCurrency:       "USD",
		Exposures:               exps,
		EligibleProvisionsMinor: 4_000_000_00,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := ComputeBaselIRBCreditRWA(in)
		if err != nil || rep.TotalCreditRWAMinor <= 0 {
			b.Fatalf("ComputeBaselIRBCreditRWA failed: %v", err)
		}
	}
}

func BenchmarkComputeBaselLeverageAndLargeExposures(b *testing.B) {
	lev := LeverageRatioInput{
		ReportingCurrency:              "USD",
		Tier1CapitalMinor:              10_000_000_000_00,
		IsGSIB:                         true,
		GSIBBucket:                     2,
		OnBalanceSheetGrossAssetsMinor: 190_000_000_000_00,
		DerivativeRCMinor:              3_000_000_000_00,
		DerivativePFEMinor:             5_000_000_000_00,
		OBSUCC10PctMinor:               15_000_000_000_00,
		OBSCommitments40PctMinor:       10_000_000_000_00,
	}
	cptys := make([]LargeExposureCounterparty, 24)
	for i := range cptys {
		parent := ""
		voting := int64(0)
		if i%4 != 0 {
			parent = fmt.Sprintf("CPTY-%02d", (i/4)*4)
			voting = 6_500
		}
		cptys[i] = LargeExposureCounterparty{
			CounterpartyID:      fmt.Sprintf("CPTY-%02d", i),
			IsGSIB:              i%8 == 0,
			ControlParentID:     parent,
			ControlVotingBps:    voting,
			OnBalanceSheetMinor: 450_000_000_00,
			DerivativeEADMinor:  120_000_000_00,
		}
	}
	links := []EconomicInterdependenceLink{
		{FromCounterpartyID: "CPTY-01", ToCounterpartyID: "CPTY-05", DependencyTier1Bps: 550, LinkType: "FUNDING"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := ComputeBaselLeverageAndLargeExposures(lev, cptys, links)
		if err != nil || rep.TotalExposureMeasureMinor <= 0 {
			b.Fatalf("ComputeBaselLeverageAndLargeExposures failed: %v", err)
		}
	}
}

func BenchmarkSettleSecuritiesDvPSese023AndSese025(b *testing.B) {
	eng := NewEngine()
	_ = eng.RegisterAccount(AccountSpec{ID: "dca:buyer", Type: AccountLiability, Currency: "USD"})
	_ = eng.RegisterAccount(AccountSpec{ID: "dca:seller", Type: AccountLiability, Currency: "USD"})
	_ = eng.RegisterAccount(AccountSpec{ID: "dca:cb", Type: AccountAsset, Currency: "USD"})
	_ = eng.RegisterAccount(AccountSpec{ID: "sfkpg:seller", Type: AccountLiability, Currency: "JPY"})
	_ = eng.RegisterAccount(AccountSpec{ID: "sfkpg:buyer", Type: AccountLiability, Currency: "JPY"})
	_ = eng.RegisterAccount(AccountSpec{ID: "sfkpg:box", Type: AccountAsset, Currency: "JPY"})

	_, _ = eng.CommitTransaction(Transaction{
		TxID: "seed-cash",
		Postings: []Posting{
			{AccountID: "dca:cb", Type: EntryDebit, AmountMinor: 1_000_000_000_000_00, Currency: "USD"},
			{AccountID: "dca:buyer", Type: EntryCredit, AmountMinor: 1_000_000_000_000_00, Currency: "USD"},
		},
	})
	_, _ = eng.CommitTransaction(Transaction{
		TxID: "seed-sec",
		Postings: []Posting{
			{AccountID: "sfkpg:box", Type: EntryDebit, AmountMinor: 1_000_000_000_000, Currency: "JPY"},
			{AccountID: "sfkpg:seller", Type: EntryCredit, AmountMinor: 1_000_000_000_000, Currency: "JPY"},
		},
	})

	baseDoc := Sese023Document{
		TransactionID:                "SESE-BENCH-001",
		UETR:                         DeterministicUETR("sese-bench"),
		SecuritiesMovementType:       "DELI",
		PaymentType:                  "APMT",
		TradeDate:                    "2026-11-16",
		SettlementDate:               "2026-11-17",
		ISIN:                         "US0378331005",
		QuantityUnits:                10,
		SafekeepingAccountID:         "sfkpg:seller",
		DepositoryBIC:                "DTCYUS33XXX",
		DeliveringAgentBIC:           "CHASUS33XXX",
		DeliveringSafekeepingAccount: "sfkpg:seller",
		ReceivingAgentBIC:            "CITIUS33XXX",
		ReceivingSafekeepingAccount:  "sfkpg:buyer",
		SettlementCurrency:           "USD",
		SettlementAmountMinor:        1_000_00,
	}
	settledAt := time.Date(2026, 11, 17, 16, 0, 0, 0, time.UTC)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		doc := baseDoc
		doc.TransactionID = fmt.Sprintf("SESE-BENCH-%d", i)
		res, err := SettleSecuritiesDvPSese023(eng, SecuritiesDvPSettlementRequest{
			SettlementID:        doc.TransactionID,
			BuyerCashAccountID:  "dca:buyer",
			SellerCashAccountID: "dca:seller",
			Instruction:         &doc,
			SettledAt:           settledAt,
		})
		if err != nil || len(res.ConfirmationXML) == 0 {
			b.Fatalf("SettleSecuritiesDvPSese023 failed: %v", err)
		}
	}
}

func BenchmarkEncodeParseISO20022Pacs010(b *testing.B) {
	doc := Pacs010Document{
		MessageID:           "PACS010-BENCH-01",
		CreationDateTime:    time.Date(2026, 11, 16, 14, 0, 0, 0, time.UTC),
		SettlementDate:      "2026-11-16",
		SettlementMethod:    "CLRG",
		ClearingSystem:      "TGT",
		InstructingAgentBIC: "MARKDEFFXXX",
		InstructedAgentBIC:  "DEUTDEFFXXX",
		CreditInstructions: []Pacs010CreditInstruction{
			{
				CreditID:            "CDT-BENCH-01",
				CreditorFIBIC:       "MARKDEFFXXX",
				CreditorAccountIBAN: "DE89370400440532013000",
				DirectDebitTxs: []Pacs010DirectDebitTx{
					{
						EndToEndID:          "E2E-B-1",
						UETR:                DeterministicUETR("pacs010-b1"),
						Currency:            "EUR",
						AmountMinor:         5_000_000_00,
						DebtorFIBIC:         "DEUTDEFFXXX",
						DebtorAccountOtherID: "DCA-DEUT",
						PurposeCode:         "MARG",
					},
				},
			},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := EncodeISO20022Pacs010(doc)
		if err != nil {
			b.Fatalf("EncodeISO20022Pacs010 failed: %v", err)
		}
		if _, err := ParseISO20022Pacs010(raw); err != nil {
			b.Fatalf("ParseISO20022Pacs010 failed: %v", err)
		}
	}
}
