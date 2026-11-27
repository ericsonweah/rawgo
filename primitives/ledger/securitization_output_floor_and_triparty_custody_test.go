package ledger

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func makeValidISIN(t testing.TB, prefix11 string) string {
	t.Helper()
	chk, err := ComputeISINCheckDigit(prefix11)
	if err != nil {
		t.Fatalf("ComputeISINCheckDigit(%q) failed: %v", prefix11, err)
	}
	return prefix11 + string(chk)
}

func TestBaselSecuritizationCRE40To44IRBAAndSAMonotonicityAndSTC(t *testing.T) {
	if Version != "v0.14.0" {
		t.Fatalf("Version = %q, want v0.14.0", Version)
	}

	// 1. SEC-IRBA (CRE44) three-tranche CLO deal (K_IRB = 0.06 = 6%, N = 50 granular wholesale, LGD = 0.45, M_T = 3.5):
	//   - Equity First-Loss [0.00, 0.05]: D <= K_IRB => 1250% RW (125,000 bps)
	//   - Mezzanine [0.05, 0.14]: straddles K_IRB = 0.06 (A < K_IRB < D) => blended 1250% + SSFA
	//   - Senior [0.14, 1.00]: A > K_IRB => hits 15% non-STC floor (1,500 bps) and 10% STC floor (1,000 bps)
	nonSTCPortfolio := SecuritizationPortfolioInput{
		PortfolioID:       "CLO-2026-NONSTC",
		ReportingCurrency: "USD",
		Tranches: []SecuritizationTrancheInput{
			{
				TrancheID:               "CLO-EQUITY",
				PoolID:                  "POOL-CORP-1",
				ExposureEADMinor:        10_000_000_00,
				Approach:                SecApproachIRBA,
				PoolType:                SecPoolWholesale,
				AttachmentPoint:         0.00,
				DetachmentPoint:         0.05,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    0.06,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
			{
				TrancheID:               "CLO-MEZZ",
				PoolID:                  "POOL-CORP-1",
				ExposureEADMinor:        18_000_000_00,
				Approach:                SecApproachIRBA,
				PoolType:                SecPoolWholesale,
				AttachmentPoint:         0.05,
				DetachmentPoint:         0.14,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    0.06,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
			{
				TrancheID:               "CLO-SENIOR",
				PoolID:                  "POOL-CORP-1",
				ExposureEADMinor:        172_000_000_00,
				Approach:                SecApproachIRBA,
				PoolType:                SecPoolWholesale,
				AttachmentPoint:         0.14,
				DetachmentPoint:         1.00,
				EffectiveMaturityYears:  3.5,
				IsSTC:                   false,
				KIRB:                    0.06,
				EffectivePoolExposuresN: 50,
				PoolExposureWeightedLGD: 0.45,
			},
		},
	}

	nonSTCRpt, err := ComputeBaselSecuritizationRWA(nonSTCPortfolio)
	if err != nil {
		t.Fatalf("ComputeBaselSecuritizationRWA(non-STC) failed: %v", err)
	}
	eq := nonSTCRpt.Tranches[0]
	mezz := nonSTCRpt.Tranches[1]
	sen := nonSTCRpt.Tranches[2]

	// First-loss equity tranche below K_IRB must be exactly 1250% (125,000 bps).
	if eq.RiskWeightBps != 125_000 || math.Abs(eq.RiskWeightPct-1250.0) > 1e-9 || eq.DeductionPortion != 1.0 {
		t.Fatalf("expected Equity RW = 1250%% (125,000 bps), got %+v", eq)
	}
	// Strict monotone subordination: Senior RW < Mezzanine RW < Equity RW (1250%).
	if !(sen.RiskWeight < mezz.RiskWeight && mezz.RiskWeight < eq.RiskWeight) {
		t.Fatalf("expected Senior RW (%.4f) < Mezzanine RW (%.4f) < Equity RW (%.4f)",
			sen.RiskWeight, mezz.RiskWeight, eq.RiskWeight)
	}
	// Non-STC senior floor = 15% (1,500 bps).
	if sen.RiskWeightBps != 1_500 {
		t.Fatalf("expected non-STC Senior tranche to bind at 15%% floor (1500 bps), got %d bps", sen.RiskWeightBps)
	}

	// Verify exact CRE44.14 p-parameter on Senior Wholesale Granular (N=50 >= 25):
	// p = max(0.3, 0.00 + 3.56/50 - 1.85*0.06 + 0.55*0.45 + 0.07*3.5)
	//   = max(0.3, 0.0712 - 0.1110 + 0.2475 + 0.2450) = 0.4527
	wantPSen := 3.56/50.0 - 1.85*0.06 + 0.55*0.45 + 0.07*3.5
	if math.Abs(sen.SupervisoryP-wantPSen) > 1e-12 {
		t.Fatalf("Senior SupervisoryP = %.8f, want %.8f", sen.SupervisoryP, wantPSen)
	}

	// 2. Compare STC-compliant counterpart: STC RW <= non-STC RW for EVERY tranche, and Senior STC hits 10% floor (1,000 bps)!
	stcPortfolio := nonSTCPortfolio
	stcPortfolio.PortfolioID = "CLO-2026-STC"
	stcPortfolio.Tranches = append([]SecuritizationTrancheInput(nil), nonSTCPortfolio.Tranches...)
	for i := range stcPortfolio.Tranches {
		stcPortfolio.Tranches[i].IsSTC = true
	}
	stcRpt, err := ComputeBaselSecuritizationRWA(stcPortfolio)
	if err != nil {
		t.Fatalf("ComputeBaselSecuritizationRWA(STC) failed: %v", err)
	}
	for i := range stcRpt.Tranches {
		if stcRpt.Tranches[i].RiskWeight > nonSTCRpt.Tranches[i].RiskWeight+1e-12 {
			t.Fatalf("tranche %d STC RW (%.6f) > non-STC RW (%.6f)",
				i, stcRpt.Tranches[i].RiskWeight, nonSTCRpt.Tranches[i].RiskWeight)
		}
	}
	if stcRpt.Tranches[2].RiskWeightBps != 1_000 {
		t.Fatalf("expected STC Senior tranche to hit 10%% floor (1000 bps), got %d bps", stcRpt.Tranches[2].RiskWeightBps)
	}
	if !(stcRpt.Tranches[1].RiskWeight < nonSTCRpt.Tranches[1].RiskWeight) {
		t.Fatalf("expected STC Mezzanine RW (%.4f) < non-STC Mezzanine RW (%.4f)",
			stcRpt.Tranches[1].RiskWeight, nonSTCRpt.Tranches[1].RiskWeight)
	}

	// 3. Retail SEC-IRBA + Maturity clamping [1.0, 5.0] + Non-granular wholesale (N=10 < 25).
	retailRes, err := ComputeSecuritizationTrancheRWA(SecuritizationTrancheInput{
		TrancheID:              "RMBS-MEZZ",
		ExposureEADMinor:       5_000_000_00,
		Approach:               SecApproachIRBA,
		PoolType:               SecPoolRetail,
		AttachmentPoint:        0.04,
		DetachmentPoint:        0.10,
		EffectiveMaturityYears: 7.5, // clamps to 5.0
		IsSTC:                  false,
		KIRB:                   0.03,
	})
	if err != nil {
		t.Fatalf("Retail SEC-IRBA failed: %v", err)
	}
	if retailRes.EffectiveMaturityYears != 5.0 {
		t.Fatalf("expected EffectiveMaturityYears clamped to 5.0, got %v", retailRes.EffectiveMaturityYears)
	}

	// 4. SEC-SA (CRE41) with K_SA = 0.05, Delinquency W = 0.04 => K_A = 0.96*0.05 + 0.04*0.5 = 0.068.
	saPortfolio := SecuritizationPortfolioInput{
		PortfolioID:       "ABS-SECSA-2026",
		ReportingCurrency: "USD",
		Tranches: []SecuritizationTrancheInput{
			{
				TrancheID:         "SA-FIRST-LOSS",
				ExposureEADMinor:  5_000_000_00,
				Approach:          SecApproachSA,
				AttachmentPoint:   0.00,
				DetachmentPoint:   0.06, // <= K_A (0.068) -> 1250%
				KSA:               0.05,
				DelinquencyRatioW: 0.04,
			},
			{
				TrancheID:         "SA-MEZZ",
				ExposureEADMinor:  10_000_000_00,
				Approach:          SecApproachSA,
				AttachmentPoint:   0.06,
				DetachmentPoint:   0.18,
				KSA:               0.05,
				DelinquencyRatioW: 0.04,
			},
			{
				TrancheID:         "SA-SENIOR-NONSTC",
				ExposureEADMinor:  85_000_000_00,
				Approach:          SecApproachSA,
				AttachmentPoint:   0.18,
				DetachmentPoint:   1.00,
				KSA:               0.05,
				DelinquencyRatioW: 0.04,
				IsSTC:             false,
			},
			{
				TrancheID:         "SA-SENIOR-STC",
				ExposureEADMinor:  85_000_000_00,
				Approach:          SecApproachSA,
				AttachmentPoint:   0.18,
				DetachmentPoint:   1.00,
				KSA:               0.05,
				DelinquencyRatioW: 0.04,
				IsSTC:             true,
			},
		},
	}
	saRpt, err := ComputeBaselSecuritizationRWA(saPortfolio)
	if err != nil {
		t.Fatalf("ComputeBaselSecuritizationRWA(SEC-SA) failed: %v", err)
	}
	if math.Abs(saRpt.Tranches[0].CapitalThresholdK-0.068) > 1e-12 || saRpt.Tranches[0].RiskWeightBps != 125_000 {
		t.Fatalf("unexpected SEC-SA first-loss result: %+v", saRpt.Tranches[0])
	}
	if !(saRpt.Tranches[3].RiskWeight <= saRpt.Tranches[2].RiskWeight &&
		saRpt.Tranches[2].RiskWeight < saRpt.Tranches[1].RiskWeight &&
		saRpt.Tranches[1].RiskWeight < saRpt.Tranches[0].RiskWeight) {
		t.Fatalf("SEC-SA subordination/STC ordering violated: %+v", saRpt.Tranches)
	}
}

func TestBaselRBC25OutputFloor725AndMDACapitalStack(t *testing.T) {
	// G-SIB Bank with aggressive IRB/IMA models where Standardized RWA = $200B and Unfloored RWA = $120B:
	// Under final 72.5% Output Floor:
	//   FloorBenchmark = 0.725 * $200B = $145B > $120B => Binding!
	//   FlooredRWA = $145B, OutputFloorAddOn = $25B.
	baseInput := BaselOutputFloorCapitalInput{
		EntityID:          "GSIB-US-HOLDCO",
		ReportingCurrency: "USD",
		ModelledRWA: BaselModelledRWAComponents{
			CreditIRB:          75_000_000_000_00,
			MarketIMA_FRTB:     15_000_000_000_00,
			CVA:                6_000_000_000_00,
			SecuritizationIRBA: 4_000_000_000_00,
			OpRiskSMA:          20_000_000_000_00, // Unfloored sum = $120B
		},
		StandardizedRWA: BaselStandardizedRWAComponents{
			CreditSA:         135_000_000_000_00,
			MarketSA:         25_000_000_000_00,
			CVASA:            10_000_000_000_00,
			SecuritizationSA: 10_000_000_000_00,
			OpRiskSMA:        20_000_000_000_00, // Standardized sum = $200B
		},
		FloorRate:                 0, // defaults to 0.725 (72.5%)
		CET1Minor:                 15_950_000_000_00, // 11.00% of $145B
		AT1Minor:                  2_175_000_000_00,  // 1.50% of $145B
		Tier2Minor:                2_900_000_000_00,  // 2.00% of $145B => Total Capital = 14.50%
		CapitalConservationBuffer: 0.025,             // 2.50%
		CountercyclicalBuffer:     0.005,             // 0.50%
		GSIBBuffer:                0.015,             // 1.50% => Combined Buffer = 4.50%, MDA Trigger = 4.50% + 4.50% = 9.00%
	}

	rpt, err := ComputeBaselOutputFloorCapitalStack(baseInput)
	if err != nil {
		t.Fatalf("ComputeBaselOutputFloorCapitalStack failed: %v", err)
	}
	if !rpt.IsFloorBinding || rpt.UnflooredRWA != 120_000_000_000_00 ||
		rpt.StandardizedRWA != 200_000_000_000_00 || rpt.FlooredRWA != 145_000_000_000_00 ||
		rpt.OutputFloorAddOn != 25_000_000_000_00 {
		t.Fatalf("unexpected 72.5%% floor RWA metrics: %+v", rpt)
	}
	if rpt.CET1RatioBps != 1100 || rpt.Tier1RatioBps != 1250 || rpt.TotalCapitalRatioBps != 1450 {
		t.Fatalf("unexpected capital ratios: CET1=%d bps, T1=%d bps, Total=%d bps",
			rpt.CET1RatioBps, rpt.Tier1RatioBps, rpt.TotalCapitalRatioBps)
	}
	// MDA trigger = 9.00% of $145B = $13.05B; CET1 = $15.95B => positive headroom = +$2.90B (+200 bps), unrestricted (100%).
	if rpt.MDATriggerHeadroomMinor != 2_900_000_000_00 || rpt.MDATriggerHeadroomBps != 200 ||
		rpt.MDARestrictionTriggered || rpt.MDADistributableFactorPct != 100 {
		t.Fatalf("unexpected MDA headroom metrics: %+v", rpt)
	}

	// Transitional 50% floor: 0.50 * $200B = $100B < $120B => NOT binding!
	transInput := baseInput
	transInput.FloorRate = 0.50
	transRpt, err := ComputeBaselOutputFloorCapitalStack(transInput)
	if err != nil {
		t.Fatalf("transitional 50%% floor failed: %v", err)
	}
	if transRpt.IsFloorBinding || transRpt.FlooredRWA != 120_000_000_000_00 || transRpt.OutputFloorAddOn != 0 {
		t.Fatalf("expected non-binding 50%% transitional floor, got %+v", transRpt)
	}

	// Verify MDA restriction breach + AT1 shortfall absorption:
	// Set AT1 = 0 (1.5% shortfall absorbed by CET1, raising min CET1 before buffers from 4.5% to 6.0% => MDA trigger = 10.5%!)
	// and set CET1 = 9.0% of $145B ($13.05B) => CET1AvailableForBuffers = 3.0% vs CBR = 4.5% (66.7% of CBR -> 3rd quartile -> 40% MDA!).
	breachInput := baseInput
	breachInput.AT1Minor = 0
	breachInput.CET1Minor = 13_050_000_000_00 // 9.00% of $145B
	breachRpt, err := ComputeBaselOutputFloorCapitalStack(breachInput)
	if err != nil {
		t.Fatalf("MDA breach stack failed: %v", err)
	}
	if !breachRpt.MDARestrictionTriggered || breachRpt.MDATriggerHeadroomBps != -150 || breachRpt.MDADistributableFactorPct != 40 {
		t.Fatalf("expected -150 bps MDA deficit in 3rd quartile (40%% factor), got %+v", breachRpt)
	}

	// Reject out-of-range FloorRate.
	badFloor := baseInput
	badFloor.FloorRate = 0.80
	if _, err := ComputeBaselOutputFloorCapitalStack(badFloor); !errors.Is(err, ErrInvalidBaselOutputFloor) {
		t.Fatalf("expected ErrInvalidBaselOutputFloor for FloorRate=0.80, got %v", err)
	}
}

func TestISO20022Colr016TripartyValuationAndSemt002CustodyReconciliation(t *testing.T) {
	isinUST := makeValidISIN(t, "US912828ZT0")
	isinBund := makeValidISIN(t, "DE000110239")
	isinAAPL := "US0378331005"
	isinMSFT := "US5949181045"
	isinBAE := "GB0002634946"
	isinOrphan := makeValidISIN(t, "FR000012027")

	// 1. ISO 20022 colr.016.001.05 Triparty Collateral Valuation (USD + EUR + 0-decimal JPY).
	//   - Lot 1: $50,000,000.00 US Treasury (2% = 200 bps haircut) => Post-haircut = $49,000,000.00
	//   - Lot 2: €20,000,000.00 German Bund at EUR/USD = 1.08000000 ($21,600,000.00 gross, 4% = 400 bps haircut) => $20,736,000.00
	//   - Lot 3: ¥1,500,000,000 JPY Cash at JPY/USD = 0.00650000 (650,000 scaled => $9,750,000.00 gross, 8% FX haircut) => $8,970,000.00
	//   Total Post-Haircut = $78,706,000.00 vs Required Margin = $75,000,000.00 => Surplus = +$3,706,000.00 ("SURPLUS")
	colrIn := CollateralAndExposureReportV05{
		ReportID:            "COLR016-20261116-001",
		ReportDateTime:      time.Date(2026, 11, 16, 16, 30, 0, 0, time.UTC),
		ValuationDate:       "2026-11-16",
		Frequency:           "DAIL",
		AgreementID:         "GMRA-TRIPARTY-01",
		CollateralAccountID: "TRIPARTY-SEG-9901",
		ValuationCurrency:   "USD",
		CollateralGiverBIC:  "CHASUS33XXX",
		CollateralGiverName: "JPMorgan Chase N.A.",
		CollateralTakerBIC:  "BARCGB22XXX",
		CollateralTakerName: "Barclays Bank PLC",
		TripartyAgentBIC:    "IRVTUS3NXXX",
		TripartyAgentName:   "BNY Mellon Triparty",
		RequiredMarginMinor: 75_000_000_00,
		CollateralLots: []Colr016CollateralLot{
			{
				CollateralID:          "LOT-02-BUND",
				AssetType:             "SECU",
				ISIN:                  isinBund,
				Description:           "DBR 2.50% Bund",
				SafekeepingAccountID:  "SFK-EUR-01",
				QuantityUnits:         200_000,
				LotCurrency:           "EUR",
				GrossMarketValueMinor: 20_000_000_00,
				FXRateScaled:          108_000_000, // 1.08 USD per EUR
				HaircutBps:            400,
			},
			{
				CollateralID:          "LOT-01-UST",
				AssetType:             "SECU",
				ISIN:                  isinUST,
				Description:           "US Treasury 4.125%",
				SafekeepingAccountID:  "SFK-USD-01",
				QuantityUnits:         500_000,
				LotCurrency:           "USD",
				GrossMarketValueMinor: 50_000_000_00,
				HaircutBps:            200,
			},
			{
				CollateralID:          "LOT-03-JPYCASH",
				AssetType:             "CASH",
				Description:           "JPY Triparty Cash",
				LotCurrency:           "JPY",
				GrossMarketValueMinor: 1_500_000_000, // 0-decimal JPY
				FXRateScaled:          650_000,       // 0.0065 USD per JPY
				HaircutBps:            800,
			},
		},
	}

	xmlBytes1, err := MarshalISO20022Colr016XML(&colrIn)
	if err != nil {
		t.Fatalf("MarshalISO20022Colr016XML failed: %v", err)
	}
	xmlBytes2, err := MarshalISO20022Colr016XML(&colrIn)
	if err != nil || !bytes.Equal(xmlBytes1, xmlBytes2) {
		t.Fatalf("MarshalISO20022Colr016XML must be deterministic")
	}

	parsedColr, err := ParseISO20022Colr016XML(xmlBytes1)
	if err != nil {
		t.Fatalf("ParseISO20022Colr016XML failed: %v", err)
	}
	if parsedColr.TotalGrossCollateralMinor != 81_350_000_00 ||
		parsedColr.TotalPostHaircutCollateralMinor != 78_706_000_00 ||
		parsedColr.MarginSurplusDeficitMinor != 3_706_000_00 ||
		parsedColr.CollateralStatus != "SURPLUS" {
		t.Fatalf("unexpected colr.016 valuation totals: %+v", parsedColr)
	}

	// Also verify DEFICIT (DBIT) round-trip when RequiredMarginMinor = $85,000,000.00 => -$6,294,000.00 deficit.
	deficitIn := colrIn
	deficitIn.RequiredMarginMinor = 85_000_000_00
	defXML, err := MarshalISO20022Colr016XML(&deficitIn)
	if err != nil {
		t.Fatalf("MarshalISO20022Colr016XML(deficit) failed: %v", err)
	}
	defParsed, err := ParseISO20022Colr016XML(defXML)
	if err != nil {
		t.Fatalf("ParseISO20022Colr016XML(deficit) failed: %v", err)
	}
	if defParsed.MarginSurplusDeficitMinor != -6_294_000_00 || defParsed.CollateralStatus != "DEFICIT" {
		t.Fatalf("expected -$6,294,000.00 DEFICIT, got %+v", defParsed)
	}

	// Tamper with post-haircut summary in XML and confirm rejection.
	tamperedColr := strings.Replace(string(xmlBytes1), "78706000.00", "78706001.00", 1)
	if _, err := ParseISO20022Colr016XML([]byte(tamperedColr)); !errors.Is(err, ErrInvalidColr016) {
		t.Fatalf("expected ErrInvalidColr016 on tampered summary, got %v", err)
	}

	// 2. ISO 20022 semt.002.001.11 CustodyStatementOfHoldingsV11 & ReconcileCustodyHoldings.
	semtStmt := &CustodyStatementOfHoldingsV11{
		StatementID:          "SEMT002-20261116-EOD",
		CreationDateTime:     time.Date(2026, 11, 16, 18, 0, 0, 0, time.UTC),
		StatementDate:        "2026-11-16",
		AccountOwnerBIC:      "CHASUS33XXX",
		AccountOwnerName:     "JPMorgan Treasury",
		CustodianBIC:         "MGTCBEBEXXX",
		CustodianName:        "Euroclear Bank SA/NV",
		SafekeepingAccountID: "EC-SAFE-77441",
		ReportingCurrency:    "USD",
		AuditedStatement:     true,
		Holdings: []Semt002SecurityHolding{
			{
				// 1. Exact MATCHED position
				ISIN:              isinUST,
				Description:       "UST 4.125%",
				SettledUnits:      100_000,
				AvailableUnits:    60_000,
				PledgedUnits:      40_000,
				UnitPriceMinor:    100_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 10_000_000_00,
			},
			{
				// 2. SETTLEMENT_TIMING_DIFF: Custodian has 50,000 settled + 10,000 pending receive (=60,000 economic);
				//    Ledger already booked 60,000 settled + 0 pending (=60,000 economic).
				ISIN:                isinAAPL,
				Description:         "Apple Inc.",
				SettledUnits:        50_000,
				AvailableUnits:      50_000,
				PledgedUnits:        0,
				PendingReceiveUnits: 10_000,
				UnitPriceMinor:      220_00,
				PriceCurrency:       "USD",
				HoldingValueMinor:   11_000_000_00,
			},
			{
				// 3. PLEDGE_ENCUMBRANCE_BREAK: Settled matches (80,000), but custodian shows 30,000 pledged vs ledger 20,000 pledged.
				ISIN:              isinMSFT,
				Description:       "Microsoft Corp.",
				SettledUnits:      80_000,
				AvailableUnits:    50_000,
				PledgedUnits:      30_000,
				UnitPriceMinor:    400_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 32_000_000_00,
			},
			{
				// 4. QUANTITY_BREAK: Custodian has 24,500 settled vs Ledger 25,000 settled (500-unit unexplained break).
				ISIN:              isinBAE,
				Description:       "BAE Systems",
				SettledUnits:      24_500,
				AvailableUnits:    24_500,
				PledgedUnits:      0,
				UnitPriceMinor:    16_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 392_000_00,
			},
			{
				// 5. MISSING_IN_LEDGER: Present at custodian, absent from internal ledger.
				ISIN:              isinBund,
				Description:       "DBR Bund",
				SettledUnits:      15_000,
				AvailableUnits:    15_000,
				PledgedUnits:      0,
				UnitPriceMinor:    108_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 1_620_000_00,
			},
		},
	}

	semtXML1, err := MarshalISO20022Semt002XML(semtStmt)
	if err != nil {
		t.Fatalf("MarshalISO20022Semt002XML failed: %v", err)
	}
	semtXML2, err := MarshalISO20022Semt002XML(semtStmt)
	if err != nil || !bytes.Equal(semtXML1, semtXML2) {
		t.Fatalf("MarshalISO20022Semt002XML must be deterministic")
	}
	parsedSemt, err := ParseISO20022Semt002XML(semtXML1)
	if err != nil {
		t.Fatalf("ParseISO20022Semt002XML failed: %v", err)
	}
	if parsedSemt.TotalHoldingsValueMinor != 55_012_000_00 {
		t.Fatalf("TotalHoldingsValueMinor = %d, want 5501200000", parsedSemt.TotalHoldingsValueMinor)
	}

	ledgerBooks := []LedgerCustodyPosition{
		{ISIN: isinUST, SettledUnits: 100_000, AvailableUnits: 60_000, PledgedUnits: 40_000, BookValueMinor: 10_000_000_00},
		{ISIN: isinAAPL, SettledUnits: 60_000, AvailableUnits: 60_000, PledgedUnits: 0, BookValueMinor: 13_200_000_00},
		{ISIN: isinMSFT, SettledUnits: 80_000, AvailableUnits: 60_000, PledgedUnits: 20_000, BookValueMinor: 32_000_000_00},
		{ISIN: isinBAE, SettledUnits: 25_000, AvailableUnits: 25_000, PledgedUnits: 0, BookValueMinor: 400_000_00},
		// 6. MISSING_AT_CUSTODIAN: Present in internal ledger, absent from custodian statement.
		{ISIN: isinOrphan, SettledUnits: 5_000, AvailableUnits: 5_000, PledgedUnits: 0, BookValueMinor: 300_000_00},
	}

	recon, err := ReconcileCustodyHoldings(parsedSemt, ledgerBooks)
	if err != nil {
		t.Fatalf("ReconcileCustodyHoldings failed: %v", err)
	}
	if recon.MatchedISINCount != 1 || recon.TimingDiffISINCount != 1 || recon.BreakISINCount != 4 || recon.IsFullyReconciled {
		t.Fatalf("unexpected custody reconciliation summary: %+v", recon)
	}

	statusByISIN := make(map[string]CustodyBreakStatus, len(recon.Items))
	for _, it := range recon.Items {
		statusByISIN[it.ISIN] = it.Status
	}
	wantStatuses := map[string]CustodyBreakStatus{
		isinUST:    CustodyReconMatched,
		isinAAPL:   CustodyReconSettlementTimingDiff,
		isinMSFT:   CustodyReconPledgeEncumbranceBreak,
		isinBAE:    CustodyReconQuantityBreak,
		isinBund:   CustodyReconMissingInLedger,
		isinOrphan: CustodyReconMissingAtCustodian,
	}
	for isin, want := range wantStatuses {
		if statusByISIN[isin] != want {
			t.Fatalf("ISIN %s status = %q, want %q", isin, statusByISIN[isin], want)
		}
	}

	// Clean matched statement verifies IsFullyReconciled == true.
	cleanStmt := &CustodyStatementOfHoldingsV11{
		StatementID:          "SEMT002-CLEAN",
		AccountOwnerBIC:      "CHASUS33XXX",
		CustodianBIC:         "MGTCBEBEXXX",
		SafekeepingAccountID: "EC-SAFE-77441",
		ReportingCurrency:    "USD",
		Holdings:             []Semt002SecurityHolding{semtStmt.Holdings[0]},
	}
	cleanRecon, err := ReconcileCustodyHoldings(cleanStmt, ledgerBooks[:1])
	if err != nil || !cleanRecon.IsFullyReconciled || !cleanRecon.IsEconomicallyReconciled {
		t.Fatalf("expected clean custody statement to be fully reconciled: %+v (err=%v)", cleanRecon, err)
	}
}

func BenchmarkComputeBaselSecuritizationRWA(b *testing.B) {
	in := SecuritizationPortfolioInput{
		PortfolioID:       "BENCH-SEC",
		ReportingCurrency: "USD",
		Tranches: []SecuritizationTrancheInput{
			{TrancheID: "T1", ExposureEADMinor: 10_000_000_00, Approach: SecApproachIRBA, AttachmentPoint: 0.0, DetachmentPoint: 0.05, EffectiveMaturityYears: 3.0, KIRB: 0.06, EffectivePoolExposuresN: 50, PoolExposureWeightedLGD: 0.45},
			{TrancheID: "T2", ExposureEADMinor: 20_000_000_00, Approach: SecApproachIRBA, AttachmentPoint: 0.05, DetachmentPoint: 0.15, EffectiveMaturityYears: 3.0, KIRB: 0.06, EffectivePoolExposuresN: 50, PoolExposureWeightedLGD: 0.45},
			{TrancheID: "T3", ExposureEADMinor: 170_000_000_00, Approach: SecApproachIRBA, AttachmentPoint: 0.15, DetachmentPoint: 1.00, EffectiveMaturityYears: 3.0, KIRB: 0.06, EffectivePoolExposuresN: 50, PoolExposureWeightedLGD: 0.45, IsSTC: true},
			{TrancheID: "T4", ExposureEADMinor: 50_000_000_00, Approach: SecApproachSA, AttachmentPoint: 0.10, DetachmentPoint: 1.00, KSA: 0.05, DelinquencyRatioW: 0.02},
		},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeBaselSecuritizationRWA(in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComputeBaselOutputFloorCapitalStack(b *testing.B) {
	in := BaselOutputFloorCapitalInput{
		EntityID:          "BENCH-GSIB",
		ReportingCurrency: "USD",
		ModelledRWA:       BaselModelledRWAComponents{CreditIRB: 75e11, MarketIMA_FRTB: 15e11, CVA: 6e11, SecuritizationIRBA: 4e11, OpRiskSMA: 20e11},
		StandardizedRWA:   BaselStandardizedRWAComponents{CreditSA: 135e11, MarketSA: 25e11, CVASA: 10e11, SecuritizationSA: 10e11, OpRiskSMA: 20e11},
		CET1Minor:         16e11,
		AT1Minor:          2e11,
		Tier2Minor:        3e11,
		GSIBBuffer:        0.015,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeBaselOutputFloorCapitalStack(in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkColr016AndSemt002RoundTripAndReconcile(b *testing.B) {
	colr := &CollateralAndExposureReportV05{
		ReportID:            "RPT-1",
		ReportDateTime:      time.Date(2026, 11, 16, 16, 0, 0, 0, time.UTC),
		ValuationDate:       "2026-11-16",
		AgreementID:         "AG-1",
		CollateralAccountID: "ACCT-1",
		ValuationCurrency:   "USD",
		CollateralGiverBIC:  "CHASUS33XXX",
		CollateralTakerBIC:  "BARCGB22XXX",
		TripartyAgentBIC:    "IRVTUS3NXXX",
		RequiredMarginMinor: 40_000_000_00,
		CollateralLots: []Colr016CollateralLot{
			{CollateralID: "L1", AssetType: "SECU", ISIN: "US0378331005", QuantityUnits: 100_000, LotCurrency: "USD", GrossMarketValueMinor: 25_000_000_00, HaircutBps: 200},
			{CollateralID: "L2", AssetType: "SECU", ISIN: "US5949181045", QuantityUnits: 50_000, LotCurrency: "USD", GrossMarketValueMinor: 20_000_000_00, HaircutBps: 400},
		},
	}
	semt := &CustodyStatementOfHoldingsV11{
		StatementID:          "STMT-1",
		CreationDateTime:     time.Date(2026, 11, 16, 18, 0, 0, 0, time.UTC),
		StatementDate:        "2026-11-16",
		AccountOwnerBIC:      "CHASUS33XXX",
		CustodianBIC:         "MGTCBEBEXXX",
		SafekeepingAccountID: "SFK-1",
		ReportingCurrency:    "USD",
		Holdings: []Semt002SecurityHolding{
			{ISIN: "US0378331005", SettledUnits: 100_000, AvailableUnits: 80_000, PledgedUnits: 20_000, UnitPriceMinor: 250_00, PriceCurrency: "USD", HoldingValueMinor: 25_000_000_00},
			{ISIN: "US5949181045", SettledUnits: 50_000, AvailableUnits: 50_000, PledgedUnits: 0, UnitPriceMinor: 400_00, PriceCurrency: "USD", HoldingValueMinor: 20_000_000_00},
		},
	}
	books := []LedgerCustodyPosition{
		{ISIN: "US0378331005", SettledUnits: 100_000, AvailableUnits: 80_000, PledgedUnits: 20_000, BookValueMinor: 25_000_000_00},
		{ISIN: "US5949181045", SettledUnits: 50_000, AvailableUnits: 50_000, PledgedUnits: 0, BookValueMinor: 20_000_000_00},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cx, err := MarshalISO20022Colr016XML(colr)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ParseISO20022Colr016XML(cx); err != nil {
			b.Fatal(err)
		}
		sx, err := MarshalISO20022Semt002XML(semt)
		if err != nil {
			b.Fatal(err)
		}
		ps, err := ParseISO20022Semt002XML(sx)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ReconcileCustodyHoldings(ps, books); err != nil {
			b.Fatal(err)
		}
	}
}
