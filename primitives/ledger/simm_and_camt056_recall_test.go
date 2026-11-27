package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSIMMMultiBucketFXGIRRDeltaVegaCurvatureNettingAndDiversification(t *testing.T) {
	// 1. Same-factor netting & within-bucket correlation netting in FX_LIQUID:
	// Two EURUSD sensitivities (+10,000,000.00 and -4,000,000.00 USD) net to +6,000,000.00 USD,
	// paired with opposite-sign GBPUSD (-5,000,000.00 USD) at rho=0.50.
	singleEURUSD, err := ComputeSIMMInitialMargin(SIMMCalculationRequest{
		PortfolioID:  "PF-FX-SINGLE",
		BaseCurrency: "USD",
		Sensitivities: []SIMMSensitivity{
			{
				SensitivityID:   "S-EUR-1",
				RiskClass:       SIMMRiskClassFX,
				Bucket:          "FX_LIQUID",
				RiskFactor:      "EURUSD",
				Currency:        "EUR",
				AmountBaseMinor: 6_000_000_00,
				Kind:            SIMMSensitivityDelta,
			},
		},
	})
	if err != nil {
		t.Fatalf("single EURUSD SIMM failed: %v", err)
	}
	// 6,000,000.00 * 7.80% (780 bps) = $468,000.00 = 46_800_000 cents exact
	if singleEURUSD.GrossIMMinor != 46_800_000 {
		t.Fatalf("expected single EURUSD GrossIMMinor=46800000, got %d", singleEURUSD.GrossIMMinor)
	}

	singleGBPUSD, err := ComputeSIMMInitialMargin(SIMMCalculationRequest{
		PortfolioID:  "PF-FX-GBP",
		BaseCurrency: "USD",
		Sensitivities: []SIMMSensitivity{
			{
				SensitivityID:   "S-GBP-1",
				RiskClass:       SIMMRiskClassFX,
				Bucket:          "FX_LIQUID",
				RiskFactor:      "GBPUSD",
				Currency:        "GBP",
				AmountBaseMinor: -5_000_000_00,
				Kind:            SIMMSensitivityDelta,
			},
		},
	})
	if err != nil {
		t.Fatalf("single GBPUSD SIMM failed: %v", err)
	}
	// 5,000,000.00 * 7.80% = $390,000.00 = 39_000_000 cents exact
	if singleGBPUSD.GrossIMMinor != 39_000_000 {
		t.Fatalf("expected single GBPUSD GrossIMMinor=39000000, got %d", singleGBPUSD.GrossIMMinor)
	}

	nettedBucket, err := ComputeSIMMInitialMargin(SIMMCalculationRequest{
		PortfolioID:  "PF-FX-NETTED",
		BaseCurrency: "USD",
		Sensitivities: []SIMMSensitivity{
			{
				SensitivityID:   "S-EUR-LONG",
				RiskClass:       SIMMRiskClassFX,
				Bucket:          "FX_LIQUID",
				RiskFactor:      "EURUSD",
				Currency:        "EUR",
				AmountBaseMinor: 10_000_000_00,
				Kind:            SIMMSensitivityDelta,
			},
			{
				SensitivityID:   "S-EUR-SHORT",
				RiskClass:       SIMMRiskClassFX,
				Bucket:          "FX_LIQUID",
				RiskFactor:      "EURUSD",
				Currency:        "EUR",
				AmountBaseMinor: -4_000_000_00,
				Kind:            SIMMSensitivityDelta,
			},
			{
				SensitivityID:   "S-GBP-HEDGE",
				RiskClass:       SIMMRiskClassFX,
				Bucket:          "FX_LIQUID",
				RiskFactor:      "GBPUSD",
				Currency:        "GBP",
				AmountBaseMinor: -5_000_000_00,
				Kind:            SIMMSensitivityDelta,
			},
		},
	})
	if err != nil {
		t.Fatalf("netted FX_LIQUID SIMM failed: %v", err)
	}
	if len(nettedBucket.BucketResults) != 1 || nettedBucket.BucketResults[0].FactorCount != 2 {
		t.Fatalf("expected 2 distinct netted factors in FX_LIQUID, got %+v", nettedBucket.BucketResults)
	}
	// Because rho=+0.50 and WS_EUR > 0 while WS_GBP < 0, K_b < sqrt(WS_EUR^2 + WS_GBP^2) < |WS_EUR| + |WS_GBP|
	sumStandalone := singleEURUSD.GrossIMMinor + singleGBPUSD.GrossIMMinor
	if nettedBucket.GrossIMMinor >= sumStandalone || nettedBucket.GrossIMMinor >= singleEURUSD.GrossIMMinor {
		t.Fatalf("expected within-bucket hedge relief: netted=%d vs standaloneEUR=%d sum=%d",
			nettedBucket.GrossIMMinor, singleEURUSD.GrossIMMinor, sumStandalone)
	}

	// 2. Multi-bucket FX + GIRR + CREDIT_Q across DELTA, VEGA, CURVATURE:
	// Verify cross-bucket diversification (DeltaMarginMinor < UndiversifiedBucketIM) and
	// cross-risk-class diversification (GrossIMMinor < sum_r IM_r) + permutation invariance of AuditHashHex!
	multiSens := []SIMMSensitivity{
		// FX Delta across FX_LIQUID and FX_ILLIQUID
		{SensitivityID: "M-FX-D1", RiskClass: SIMMRiskClassFX, Bucket: "FX_LIQUID", RiskFactor: "EURUSD", Currency: "EUR", AmountBaseMinor: 120_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-FX-D2", RiskClass: SIMMRiskClassFX, Bucket: "FX_LIQUID", RiskFactor: "USDJPY", Currency: "JPY", AmountBaseMinor: 85_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-FX-D3", RiskClass: SIMMRiskClassFX, Bucket: "FX_ILLIQUID", RiskFactor: "USDBRL", Currency: "USD", AmountBaseMinor: 40_000_000_00, Kind: SIMMSensitivityDelta},
		// FX Vega + Curvature
		{SensitivityID: "M-FX-V1", RiskClass: SIMMRiskClassFX, Bucket: "FX_LIQUID", RiskFactor: "EURUSD", Tenor: "1Y", Currency: "EUR", AmountBaseMinor: 18_000_000_00, Kind: SIMMSensitivityVega},
		{SensitivityID: "M-FX-C1", RiskClass: SIMMRiskClassFX, Bucket: "FX_LIQUID", RiskFactor: "EURUSD", Tenor: "1Y", Currency: "EUR", AmountBaseMinor: 9_500_000_00, Kind: SIMMSensitivityCurvature},
		// GIRR Delta across USD, EUR, JPY curves & tenors + GIRR Vega + Curvature
		{SensitivityID: "M-IR-USD-2Y", RiskClass: SIMMRiskClassGIRR, Bucket: "USD", RiskFactor: "USD_SOFR", Tenor: "2Y", Currency: "USD", AmountBaseMinor: 250_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-IR-USD-5Y", RiskClass: SIMMRiskClassGIRR, Bucket: "USD", RiskFactor: "USD_SOFR", Tenor: "5Y", Currency: "USD", AmountBaseMinor: 310_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-IR-USD-10Y", RiskClass: SIMMRiskClassGIRR, Bucket: "USD", RiskFactor: "USD_SOFR", Tenor: "10Y", Currency: "USD", AmountBaseMinor: -190_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-IR-EUR-5Y", RiskClass: SIMMRiskClassGIRR, Bucket: "EUR", RiskFactor: "EUR_ESTR", Tenor: "5Y", Currency: "EUR", AmountBaseMinor: 220_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-IR-EUR-10Y", RiskClass: SIMMRiskClassGIRR, Bucket: "EUR", RiskFactor: "EUR_ESTR", Tenor: "10Y", Currency: "EUR", AmountBaseMinor: 140_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-IR-JPY-10Y", RiskClass: SIMMRiskClassGIRR, Bucket: "JPY", RiskFactor: "JPY_TONA", Tenor: "10Y", Currency: "JPY", AmountBaseMinor: -160_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-IR-V1", RiskClass: SIMMRiskClassGIRR, Bucket: "USD", RiskFactor: "USD_SOFR", Tenor: "5Y", Currency: "USD", AmountBaseMinor: 35_000_000_00, Kind: SIMMSensitivityVega},
		{SensitivityID: "M-IR-C1", RiskClass: SIMMRiskClassGIRR, Bucket: "EUR", RiskFactor: "EUR_ESTR", Tenor: "10Y", Currency: "EUR", AmountBaseMinor: 14_000_000_00, Kind: SIMMSensitivityCurvature},
		// Credit Qualifying Delta
		{SensitivityID: "M-CR-IG1", RiskClass: SIMMRiskClassCreditQualifying, Bucket: "IG_CORP", RiskFactor: "CDX_NA_IG", Tenor: "5Y", Currency: "USD", AmountBaseMinor: 180_000_000_00, Kind: SIMMSensitivityDelta},
		{SensitivityID: "M-CR-HY1", RiskClass: SIMMRiskClassCreditQualifying, Bucket: "HY", RiskFactor: "CDX_NA_HY", Tenor: "5Y", Currency: "USD", AmountBaseMinor: 65_000_000_00, Kind: SIMMSensitivityDelta},
	}

	multiRes, err := ComputeSIMMInitialMargin(SIMMCalculationRequest{
		PortfolioID:   "PF-GLOBAL-DERIV-01",
		BaseCurrency:  "USD",
		Sensitivities: multiSens,
	})
	if err != nil {
		t.Fatalf("multi-risk-class SIMM failed: %v", err)
	}

	fxRC := multiRes.RiskClassMargins[SIMMRiskClassFX]
	girrRC := multiRes.RiskClassMargins[SIMMRiskClassGIRR]
	crRC := multiRes.RiskClassMargins[SIMMRiskClassCreditQualifying]
	if fxRC.DeltaMarginMinor <= 0 || fxRC.VegaMarginMinor <= 0 || fxRC.CurvatureMarginMinor <= 0 {
		t.Fatalf("expected positive FX Delta/Vega/Curvature margins, got %+v", fxRC)
	}
	if fxRC.TotalRiskClassIMMinor != fxRC.DeltaMarginMinor+fxRC.VegaMarginMinor+fxRC.CurvatureMarginMinor {
		t.Fatalf("FX TotalRiskClassIMMinor != Delta+Vega+Curvature: %+v", fxRC)
	}
	if girrRC.TotalRiskClassIMMinor != girrRC.DeltaMarginMinor+girrRC.VegaMarginMinor+girrRC.CurvatureMarginMinor {
		t.Fatalf("GIRR TotalRiskClassIMMinor != Delta+Vega+Curvature: %+v", girrRC)
	}
	// Cross-bucket diversification within GIRR Delta: DeltaMarginMinor < sum of USD+EUR+JPY Delta bucket margins
	var girrDeltaBucketSum int64
	for _, b := range multiRes.BucketResults {
		if b.RiskClass == SIMMRiskClassGIRR && b.Kind == SIMMSensitivityDelta {
			girrDeltaBucketSum += b.BucketMarginMinor
		}
	}
	if girrRC.DeltaMarginMinor >= girrDeltaBucketSum {
		t.Fatalf("expected GIRR cross-bucket diversification: DeltaMargin=%d >= bucketSum=%d",
			girrRC.DeltaMarginMinor, girrDeltaBucketSum)
	}

	// Cross-risk-class diversification: IM_total < IM_FX + IM_GIRR + IM_CREDIT_Q
	sumRC := fxRC.TotalRiskClassIMMinor + girrRC.TotalRiskClassIMMinor + crRC.TotalRiskClassIMMinor
	if multiRes.UndiversifiedIMSumMinor != sumRC {
		t.Fatalf("UndiversifiedIMSumMinor=%d != sumRC=%d", multiRes.UndiversifiedIMSumMinor, sumRC)
	}
	if multiRes.GrossIMMinor >= sumRC || multiRes.DiversificationBenefitMinor <= 0 {
		t.Fatalf("expected cross-risk-class diversification (GrossIM < sumRC): gross=%d sumRC=%d benefit=%d",
			multiRes.GrossIMMinor, sumRC, multiRes.DiversificationBenefitMinor)
	}

	// Reversed sensitivity order must produce the exact same GrossIMMinor and AuditHashHex!
	revSens := make([]SIMMSensitivity, len(multiSens))
	for i := range multiSens {
		revSens[i] = multiSens[len(multiSens)-1-i]
	}
	revRes, err := ComputeSIMMInitialMargin(SIMMCalculationRequest{
		PortfolioID:   "PF-GLOBAL-DERIV-01",
		BaseCurrency:  "USD",
		Sensitivities: revSens,
	})
	if err != nil {
		t.Fatalf("reversed SIMM failed: %v", err)
	}
	if revRes.GrossIMMinor != multiRes.GrossIMMinor || revRes.AuditHashHex != multiRes.AuditHashHex || revRes.AuditHashHex == "" {
		t.Fatalf("SIMM not permutation-deterministic: forward=(%d, %s) reverse=(%d, %s)",
			multiRes.GrossIMMinor, multiRes.AuditHashHex, revRes.GrossIMMinor, revRes.AuditHashHex)
	}

	// 3. Concentration threshold T_b amplification:
	// In FX_ILLIQUID (RW = 11%, T_b = $50,000,000.00):
	// Sensitivity = $2,000,000,000.00 -> unconcentrated |WS| = $220,000,000.00 > $50,000,000.00!
	// CR = sqrt(220M / 50M) = sqrt(4.4) ~= 2.097617x (> 20_976 bps), amplifying K_b > 2 * 220M = $440M!
	concRes, err := ComputeSIMMInitialMargin(SIMMCalculationRequest{
		PortfolioID:  "PF-CONCENTRATED",
		BaseCurrency: "USD",
		Sensitivities: []SIMMSensitivity{
			{
				SensitivityID:   "CONC-BRL-1",
				RiskClass:       SIMMRiskClassFX,
				Bucket:          "FX_ILLIQUID",
				RiskFactor:      "USDBRL",
				Currency:        "USD",
				AmountBaseMinor: 2_000_000_000_00, // $2.0B FX_ILLIQUID delta
				Kind:            SIMMSensitivityDelta,
			},
		},
	})
	if err != nil {
		t.Fatalf("concentrated SIMM failed: %v", err)
	}
	bConc := concRes.BucketResults[0]
	if bConc.ConcentrationFactorBps <= 20_000 || bConc.BucketMarginMinor <= 440_000_000_00 {
		t.Fatalf("expected >2.0x concentration amplification on FX_ILLIQUID, got %+v", bConc)
	}

	// 4. Conservative ceiling rounding proof:
	// 1 minor unit (1 cent) sensitivity with RW = 780 bps -> WS = 0.078 cents -> ceiling IM must be 1 cent (never 0!).
	ceilRes, err := ComputeSIMMInitialMargin(SIMMCalculationRequest{
		PortfolioID:  "PF-CEIL-1CENT",
		BaseCurrency: "USD",
		Sensitivities: []SIMMSensitivity{
			{
				SensitivityID:   "TINY-1",
				RiskClass:       SIMMRiskClassFX,
				Bucket:          "FX_LIQUID",
				RiskFactor:      "EURUSD",
				AmountBaseMinor: 1,
				Kind:            SIMMSensitivityDelta,
			},
		},
	})
	if err != nil {
		t.Fatalf("ceiling rounding SIMM failed: %v", err)
	}
	if ceilRes.GrossIMMinor != 1 {
		t.Fatalf("expected conservative regulatory ceiling GrossIMMinor=1 for 0.078 cent WS, got %d", ceilRes.GrossIMMinor)
	}

	// 5. Validation rejection checks (ErrInvalidSIMMRequest)
	invalidReqs := []SIMMCalculationRequest{
		{BaseCurrency: "USD"}, // empty sensitivities
		{BaseCurrency: "XYZ", Sensitivities: []SIMMSensitivity{{SensitivityID: "1", RiskClass: "FX", Bucket: "FX_LIQUID", RiskFactor: "EURUSD", AmountBaseMinor: 100, Kind: "DELTA"}}},
		{BaseCurrency: "USD", Sensitivities: []SIMMSensitivity{{SensitivityID: "", RiskClass: "FX", Bucket: "FX_LIQUID", RiskFactor: "EURUSD", AmountBaseMinor: 100, Kind: "DELTA"}}},
		{BaseCurrency: "USD", Sensitivities: []SIMMSensitivity{
			{SensitivityID: "DUP", RiskClass: "FX", Bucket: "FX_LIQUID", RiskFactor: "EURUSD", AmountBaseMinor: 100, Kind: "DELTA"},
			{SensitivityID: "DUP", RiskClass: "FX", Bucket: "FX_LIQUID", RiskFactor: "GBPUSD", AmountBaseMinor: 100, Kind: "DELTA"},
		}},
		{BaseCurrency: "USD", Sensitivities: []SIMMSensitivity{{SensitivityID: "1", RiskClass: "EQUITY_UNKNOWN", Bucket: "B1", RiskFactor: "SPX", AmountBaseMinor: 100, Kind: "DELTA"}}},
		{BaseCurrency: "USD", Sensitivities: []SIMMSensitivity{{SensitivityID: "1", RiskClass: "FX", Bucket: "FX_LIQUID", RiskFactor: "EURUSD", AmountBaseMinor: 100, Kind: "GAMMA_UNKNOWN"}}},
	}
	for idx, bad := range invalidReqs {
		if _, err := ComputeSIMMInitialMargin(bad); !errors.Is(err, ErrInvalidSIMMRequest) {
			t.Fatalf("invalidReqs[%d]: expected ErrInvalidSIMMRequest, got %v", idx, err)
		}
	}
}

func TestUMRThresholdZeroVMOffsetSegregationAndCustodianAccounting(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 16, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-UMR-SIMM-01",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY", "KWD"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Institutional Treasury NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	if err := desk.FundNostro("USD", 150_000_000_00, "FUND-USD-UMR", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundNostro("EUR", 60_000_000_00, "FUND-EUR-UMR", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}
	if err := desk.FundNostro("JPY", 5_000_000_000, "FUND-JPY-UMR", t0); err != nil {
		t.Fatalf("FundNostro JPY failed: %v", err)
	}
	if err := desk.FundNostro("KWD", 4_000_000_000, "FUND-KWD-UMR", t0); err != nil {
		t.Fatalf("FundNostro KWD failed: %v", err)
	}

	// 1. UMR Agreement strictly rejects rehypothecation!
	badRehyp := UMRCustodianAgreement{
		AgreementID:               "UMR-DEUT-BAD",
		CounterpartyID:            "DEUTDEFFXXX",
		CustodianBIC:              "IRVTUS3NXXX", // BNY Mellon Tri-Party Custodian
		CustodianAccountRef:       "BNY-SEG-99001",
		BaseCurrency:              "USD",
		UMRThresholdMinor:         DefaultUMRThresholdUSDMinor,
		MTAMinor:                  DefaultUMRMTAUSDMinor,
		RoundingMinor:             10_000_00,
		RehypothecationProhibited: false,
	}
	if err := desk.RegisterUMRCustodianAgreement(badRehyp); !errors.Is(err, ErrUMRRehypothecationForbidden) {
		t.Fatalf("expected ErrUMRRehypothecationForbidden when RehypothecationProhibited=false, got %v", err)
	}
	badRehyp.RehypothecationProhibited = true
	badRehyp.RehypothecationAllowed = true
	if err := desk.RegisterUMRCustodianAgreement(badRehyp); !errors.Is(err, ErrUMRRehypothecationForbidden) {
		t.Fatalf("expected ErrUMRRehypothecationForbidden when RehypothecationAllowed=true, got %v", err)
	}

	// Register valid bankruptcy-remote tri-party UMR custodian agreement ($50M threshold, $500k MTA, $10k rounding)
	umrSpec := UMRCustodianAgreement{
		AgreementID:               "UMR-DEUT-2026",
		CounterpartyID:            "DEUTDEFFXXX",
		CounterpartyBIC:           "DEUTDEFFXXX",
		CustodianBIC:              "IRVTUS3NXXX",
		CustodianName:             "The Bank of New York Mellon",
		CustodianAccountRef:       "BNYM-UMR-SEG-DEUT-001",
		BaseCurrency:              "USD",
		EligibleCurrencies:        []string{"USD", "EUR", "JPY"},
		UMRThresholdMinor:         DefaultUMRThresholdUSDMinor, // $50,000,000.00
		MTAMinor:                  DefaultUMRMTAUSDMinor,       // $500,000.00
		RoundingMinor:             10_000_00,                   // $10,000.00 integral rounding
		RehypothecationProhibited: true,
	}
	if err := desk.RegisterUMRCustodianAgreement(umrSpec); err != nil {
		t.Fatalf("RegisterUMRCustodianAgreement failed: %v", err)
	}
	// Idempotent re-registration succeeds; mutated threshold fails with ErrDuplicateUMRAgreement
	if err := desk.RegisterUMRCustodianAgreement(umrSpec); err != nil {
		t.Fatalf("idempotent RegisterUMRCustodianAgreement failed: %v", err)
	}
	mutatedUMR := umrSpec
	mutatedUMR.UMRThresholdMinor = 25_000_000_00
	if err := desk.RegisterUMRCustodianAgreement(mutatedUMR); !errors.Is(err, ErrDuplicateUMRAgreement) {
		t.Fatalf("expected ErrDuplicateUMRAgreement on conflicting UMR spec, got %v", err)
	}

	// 2. Portfolio below $50M UMR threshold -> RequiredSegregatedIMMinor == 0
	belowSens := []SIMMSensitivity{
		{
			SensitivityID:   "LOW-FX-1",
			RiskClass:       SIMMRiskClassFX,
			Bucket:          "FX_LIQUID",
			RiskFactor:      "EURUSD",
			Currency:        "EUR",
			AmountBaseMinor: 400_000_000_00, // 400M * 7.8% = $31.2M Gross IM < $50M UMR threshold
			Kind:            SIMMSensitivityDelta,
		},
	}
	belowEval, err := desk.EvaluateUMRInitialMargin(UMRMarginEvaluationRequest{
		AgreementID:   "UMR-DEUT-2026",
		PortfolioID:   "PF-BELOW-UMR",
		Sensitivities: belowSens,
		Direction:     CollateralPosted,
	})
	if err != nil {
		t.Fatalf("EvaluateUMRInitialMargin below threshold failed: %v", err)
	}
	if belowEval.GrossIMMinor != 31_200_000_00 || belowEval.RequiredSegregatedIMMinor != 0 ||
		belowEval.Action != SIMMActionWithinMTANoAction || belowEval.RequiredTransferMinor != 0 {
		t.Fatalf("expected $31.2M gross -> $0 required IM below $50M threshold, got %+v", belowEval)
	}

	// 3. Institutional portfolio above $50M UMR threshold + STRICT ZERO-OFFSET ISOLATION FROM CSA VARIATION MARGIN!
	aboveSens := []SIMMSensitivity{
		{
			SensitivityID:   "HI-FX-EUR",
			RiskClass:       SIMMRiskClassFX,
			Bucket:          "FX_LIQUID",
			RiskFactor:      "EURUSD",
			Currency:        "EUR",
			AmountBaseMinor: 650_000_000_00, // $650M FX delta
			Kind:            SIMMSensitivityDelta,
		},
		{
			SensitivityID:   "HI-FX-VEGA",
			RiskClass:       SIMMRiskClassFX,
			Bucket:          "FX_LIQUID",
			RiskFactor:      "EURUSD",
			Tenor:           "1Y",
			Currency:        "EUR",
			AmountBaseMinor: 55_000_000_00, // $55M FX vega
			Kind:            SIMMSensitivityVega,
		},
		{
			SensitivityID:   "HI-GIRR-USD-10Y",
			RiskClass:       SIMMRiskClassGIRR,
			Bucket:          "USD",
			RiskFactor:      "USD_SOFR",
			Tenor:           "10Y",
			Currency:        "USD",
			AmountBaseMinor: 2_800_000_000_00, // $2.8B 10Y SOFR DV01-equivalent sensitivity
			Kind:            SIMMSensitivityDelta,
		},
	}

	evalBeforeVM, err := desk.EvaluateUMRInitialMargin(UMRMarginEvaluationRequest{
		AgreementID:   "UMR-DEUT-2026",
		PortfolioID:   "PF-ABOVE-UMR",
		Sensitivities: aboveSens,
		Direction:     CollateralPosted,
	})
	if err != nil {
		t.Fatalf("EvaluateUMRInitialMargin before CSA VM failed: %v", err)
	}
	if evalBeforeVM.GrossIMMinor <= DefaultUMRThresholdUSDMinor || evalBeforeVM.RequiredSegregatedIMMinor <= 0 {
		t.Fatalf("expected GrossIM > $50M and positive RequiredSegregatedIM, got %+v", evalBeforeVM)
	}
	if evalBeforeVM.RequiredSegregatedIMMinor != evalBeforeVM.GrossIMMinor-DefaultUMRThresholdUSDMinor {
		t.Fatalf("expected RequiredSegregatedIM = GrossIM - $50M, got gross=%d req=%d",
			evalBeforeVM.GrossIMMinor, evalBeforeVM.RequiredSegregatedIMMinor)
	}

	// Now register an ISDA CSA Variation Margin agreement with the SAME counterparty (DEUTDEFFXXX)
	// and post $10,000,000.00 (1,000,000,000 cents) of CSA Variation Margin!
	if err := desk.RegisterCSAAgreement(CSAAgreement{
		AgreementID:                "CSA-VM-DEUT-2026",
		CounterpartyID:             "DEUTDEFFXXX",
		CounterpartyBIC:            "DEUTDEFFXXX",
		BaseCurrency:               "USD",
		ThresholdMinor:             0,
		MinimumTransferAmountMinor: 100_000_00,
		RoundingMinor:              10_000_00,
		EligibleCollateral: []CollateralHaircutSpec{
			{AssetCode: "USD_CASH", Currency: "USD", ValuationHaircutBps: 0},
		},
	}); err != nil {
		t.Fatalf("RegisterCSAAgreement failed: %v", err)
	}
	if _, err := desk.PostCSACollateral(CSACollateralTransferRequest{
		TransferID:    "CSA-VM-POST-10M",
		AgreementID:   "CSA-VM-DEUT-2026",
		Direction:     CollateralPosted,
		AssetCode:     "USD_CASH",
		Currency:      "USD",
		AmountMinor:   10_000_000_00, // $10,000,000.00 CSA Variation Margin posted!
		TransferredAt: t0.Add(time.Minute),
	}); err != nil {
		t.Fatalf("PostCSACollateral $10M failed: %v", err)
	}

	// Re-evaluate UMR Initial Margin: posting $10M CSA VM MUST NOT reduce RequiredSegregatedIMMinor
	// or AdditionalPostIMMinor / RequiredTransferMinor by even a SINGLE CENT!
	evalAfterVM, err := desk.EvaluateUMRInitialMargin(UMRMarginEvaluationRequest{
		AgreementID:   "UMR-DEUT-2026",
		PortfolioID:   "PF-ABOVE-UMR",
		Sensitivities: aboveSens,
		Direction:     CollateralPosted,
	})
	if err != nil {
		t.Fatalf("EvaluateUMRInitialMargin after $10M CSA VM failed: %v", err)
	}
	if evalAfterVM.GrossIMMinor != evalBeforeVM.GrossIMMinor ||
		evalAfterVM.RequiredSegregatedIMMinor != evalBeforeVM.RequiredSegregatedIMMinor ||
		evalAfterVM.AdditionalPostIMMinor != evalBeforeVM.AdditionalPostIMMinor ||
		evalAfterVM.RequiredTransferMinor != evalBeforeVM.RequiredTransferMinor {
		t.Fatalf("BCBS-IOSCO UMR VIOLATION: $10M CSA VM altered SIMM IM! before=%+v after=%+v", evalBeforeVM, evalAfterVM)
	}
	if evalAfterVM.VMOffsetAppliedMinor != 0 ||
		!evalAfterVM.UMRSegregatedFromVM ||
		evalAfterVM.RehypothecationAllowed ||
		evalAfterVM.IgnoredCSAVariationMarginMinor != 10_000_000_00 {
		t.Fatalf("expected strict UMR VM-isolation flags (IgnoredVM=$10M, VMOffset=0, Rehyp=false), got %+v", evalAfterVM)
	}

	// 4. Post segregated SIMM IM (both via earmarked pledged reserve and direct Nostro) & verify accounting
	// Earmark $15,000,000.00 into fx:usd:asset:simm_im_pledged_reserve first
	if err := desk.FundSIMMPledgedReserve("USD", 15_000_000_00, "PLEDGE-USD-01", t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("FundSIMMPledgedReserve failed: %v", err)
	}
	postTrf1, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:    "SIMM-POST-USD-01",
		AgreementID:   "UMR-DEUT-2026",
		Direction:     CollateralPosted,
		Currency:      "USD",
		AmountMinor:   15_000_000_00,
		TransferredAt: t0.Add(3 * time.Minute),
		Reference:     "BNYM-TRI-POST-01",
	})
	if err != nil {
		t.Fatalf("PostInitialMarginSIMM #1 failed: %v", err)
	}
	if postTrf1.SettlementAccountID != FXSIMMPledgedNostroReserveAccountID("USD") ||
		postTrf1.SegregatedAccountID != FXSIMMCustodianPostedAccountID("USD") ||
		postTrf1.PostedIMMinor != 15_000_000_00 ||
		!postTrf1.TrialBalanceOK ||
		postTrf1.RehypothecationAllowed {
		t.Fatalf("unexpected SIMM post #1 position: %+v", postTrf1)
	}

	// Post remaining required IM directly from USD Nostro Reserve
	remPost := evalAfterVM.RequiredTransferMinor - 15_000_000_00
	postTrf2, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:    "SIMM-POST-USD-02",
		AgreementID:   "UMR-DEUT-2026",
		Direction:     CollateralPosted,
		Currency:      "USD",
		AmountMinor:   remPost,
		TransferredAt: t0.Add(4 * time.Minute),
		Reference:     "BNYM-TRI-POST-02",
	})
	if err != nil {
		t.Fatalf("PostInitialMarginSIMM #2 failed: %v", err)
	}
	if postTrf2.PostedIMMinor != evalAfterVM.RequiredTransferMinor {
		t.Fatalf("expected PostedIMMinor=%d, got %d", evalAfterVM.RequiredTransferMinor, postTrf2.PostedIMMinor)
	}

	// Idempotent replay of SIMM-POST-USD-02 returns exact snapshot with IdempotentReplay=true
	replayPost2, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:    "SIMM-POST-USD-02",
		AgreementID:   "UMR-DEUT-2026",
		Direction:     CollateralPosted,
		Currency:      "USD",
		AmountMinor:   remPost,
		TransferredAt: t0.Add(9 * time.Minute),
		Reference:     "BNYM-TRI-POST-02",
	})
	if err != nil || !replayPost2.IdempotentReplay || replayPost2.PostedIMMinor != postTrf2.PostedIMMinor {
		t.Fatalf("expected idempotent replay on SIMM-POST-USD-02, got pos=%+v err=%v", replayPost2, err)
	}

	// Conflicting TransferID reuse (different amount or RELEASE reusing POST TransferID) returns ErrSIMMTransferConflict
	if _, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:  "SIMM-POST-USD-02",
		AgreementID: "UMR-DEUT-2026",
		Direction:   CollateralPosted,
		Currency:    "USD",
		AmountMinor: remPost + 100,
	}); !errors.Is(err, ErrSIMMTransferConflict) {
		t.Fatalf("expected ErrSIMMTransferConflict on mutated amount, got %v", err)
	}
	if _, err := desk.ReleaseInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:  "SIMM-POST-USD-02",
		AgreementID: "UMR-DEUT-2026",
		Direction:   CollateralPosted,
		Currency:    "USD",
		AmountMinor: remPost,
	}); !errors.Is(err, ErrSIMMTransferConflict) {
		t.Fatalf("expected ErrSIMMTransferConflict when reusing POST TransferID for RELEASE, got %v", err)
	}

	// Rehypothecation flag on transfer must be rejected with ErrUMRRehypothecationForbidden
	if _, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:           "SIMM-BAD-REHYP",
		AgreementID:          "UMR-DEUT-2026",
		Direction:            CollateralPosted,
		Currency:             "USD",
		AmountMinor:          100_000_00,
		AllowRehypothecation: true,
	}); !errors.Is(err, ErrUMRRehypothecationForbidden) {
		t.Fatalf("expected ErrUMRRehypothecationForbidden on transfer, got %v", err)
	}

	// Ineligible currency (KWD not in UMR-DEUT-2026 EligibleCurrencies) rejected with ErrIneligibleCollateral
	if _, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:  "SIMM-INELIG-KWD",
		AgreementID: "UMR-DEUT-2026",
		Direction:   CollateralPosted,
		Currency:    "KWD",
		AmountMinor: 50_000_000,
	}); !errors.Is(err, ErrIneligibleCollateral) {
		t.Fatalf("expected ErrIneligibleCollateral for KWD, got %v", err)
	}

	// Re-evaluating now that segregated IM covers RequiredSegregatedIMMinor -> WITHIN_MTA_NO_ACTION!
	evalCovered, err := desk.EvaluateUMRInitialMargin(UMRMarginEvaluationRequest{
		AgreementID:   "UMR-DEUT-2026",
		PortfolioID:   "PF-ABOVE-UMR",
		Sensitivities: aboveSens,
		Direction:     CollateralPosted,
	})
	if err != nil {
		t.Fatalf("EvaluateUMRInitialMargin after full SIMM post failed: %v", err)
	}
	if evalCovered.Action != SIMMActionWithinMTANoAction || evalCovered.RequiredTransferMinor != 0 {
		t.Fatalf("expected WITHIN_MTA_NO_ACTION after posting full SIMM IM, got %+v", evalCovered)
	}

	// 5. Counterparty-pledged HELD SIMM IM in EUR at third-party custodian:
	// Must record fx:eur:asset:simm_im_thirdparty_custody <-> fx:eur:liability:simm_im_segregated_obligation
	// with ZERO movement on house EUR Nostro Reserve!
	eurNostroBefore := desk.SubLedger("EUR").Balance(FXNostroReserveAccountID("EUR"))
	heldEUR, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:    "SIMM-HELD-EUR-01",
		AgreementID:   "UMR-DEUT-2026",
		Direction:     CollateralHeld,
		Currency:      "EUR",
		AmountMinor:   20_000_000_00, // €20,000,000.00 counterparty-pledged segregated IM
		TransferredAt: t0.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("PostInitialMarginSIMM HELD EUR failed: %v", err)
	}
	eurNostroAfter := desk.SubLedger("EUR").Balance(FXNostroReserveAccountID("EUR"))
	if eurNostroAfter != eurNostroBefore {
		t.Fatalf("HELD SIMM IM commingled with house EUR Nostro! before=%d after=%d", eurNostroBefore, eurNostroAfter)
	}
	if heldEUR.HeldIMMinor != 20_000_000_00 ||
		desk.SubLedger("EUR").Balance(FXSIMMThirdPartyCustodyAccountID("EUR")) != 20_000_000_00 ||
		desk.SubLedger("EUR").Balance(FXSIMMSegregatedObligationAccountID("EUR")) != 20_000_000_00 {
		t.Fatalf("unexpected EUR segregated third-party custody balances: %+v", heldEUR)
	}

	// Multi-currency EvaluateUMRInitialMargin for HELD direction (converting €20M at 1.08500000 = $21.7M)
	evalHeld, err := desk.EvaluateUMRInitialMargin(UMRMarginEvaluationRequest{
		AgreementID:   "UMR-DEUT-2026",
		PortfolioID:   "PF-ABOVE-UMR",
		Sensitivities: aboveSens,
		Direction:     CollateralHeld,
		FXRatesToBase: map[string]int64{"EUR": 108_500_000},
	})
	if err != nil {
		t.Fatalf("EvaluateUMRInitialMargin HELD multi-currency failed: %v", err)
	}
	if evalHeld.CurrentHeldIMMinor != 21_700_000_00 {
		t.Fatalf("expected CurrentHeldIMMinor=$21,700,000.00 (2170000000), got %d", evalHeld.CurrentHeldIMMinor)
	}

	// 6. Over-release guard (ErrInsufficientSIMMCollateral) & partial valid release
	if _, err := desk.ReleaseInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:  "SIMM-OVERREL-EUR",
		AgreementID: "UMR-DEUT-2026",
		Direction:   CollateralHeld,
		Currency:    "EUR",
		AmountMinor: 20_000_000_01, // 1 cent over held balance!
	}); !errors.Is(err, ErrInsufficientSIMMCollateral) {
		t.Fatalf("expected ErrInsufficientSIMMCollateral on over-release, got %v", err)
	}

	relUSD, err := desk.ReleaseInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:    "SIMM-REL-USD-01",
		AgreementID:   "UMR-DEUT-2026",
		Direction:     CollateralPosted,
		Currency:      "USD",
		AmountMinor:   5_000_000_00,
		TransferredAt: t0.Add(6 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ReleaseInitialMarginSIMM USD failed: %v", err)
	}
	if relUSD.PostedIMMinor != evalAfterVM.RequiredTransferMinor-5_000_000_00 {
		t.Fatalf("unexpected PostedIMMinor after $5M release: %+v", relUSD)
	}

	posUSD, ok := desk.GetSIMMCollateralPosition("UMR-DEUT-2026", "USD")
	if !ok || posUSD.PostedIMMinor != relUSD.PostedIMMinor || posUSD.RehypothecationAllowed || !posUSD.RehypothecationProhibited {
		t.Fatalf("unexpected GetSIMMCollateralPosition USD: ok=%v pos=%+v", ok, posUSD)
	}

	snap := assertFXDeskInvariants(t, desk, "umr-simm-complete", t0.Add(time.Hour))
	if snap.Balances["USD"].SIMMCustodianPostedMinor != relUSD.PostedIMMinor ||
		snap.Balances["EUR"].SIMMThirdPartyCustodyMinor != 20_000_000_00 ||
		snap.Balances["EUR"].SIMMSegregatedObligationMinor != 20_000_000_00 {
		t.Fatalf("Snapshot SIMM balances mismatch: USD=%+v EUR=%+v", snap.Balances["USD"], snap.Balances["EUR"])
	}
}

func TestCamt056AndCamt029CodecsRoundtripAndValidation(t *testing.T) {
	creAt := time.Date(2026, 11, 14, 17, 30, 45, 0, time.UTC)

	// 1. Roundtrip camt.056 across 0-decimal (JPY), 2-decimal (USD), and 3-decimal (KWD) currencies + all reason codes
	reasons := []string{
		RecallReasonDuplicate,
		RecallReasonFraud,
		RecallReasonTech,
		RecallReasonWrongAmount,
		RecallReasonRequestedByCustomer,
	}
	currencies := []struct {
		ccy    string
		minor  int64
		expect string
	}{
		{"JPY", 250_000_000, ">250000000<"},
		{"USD", 1_250_000_75, ">1250000.75<"},
		{"KWD", 450_125, ">450.125<"},
	}

	for idx, rsn := range reasons {
		cSpec := currencies[idx%len(currencies)]
		uetr := DeterministicUETR(fmt.Sprintf("camt056-codec-%d", idx))
		msg := FIToFIPaymentCancellationRequestV08{
			AssignmentID:     fmt.Sprintf("ASSGN-056-%d", idx),
			AssignerBIC:      "RAWGUS33XXX",
			AssignerName:     "RawGo Treasury NA",
			AssigneeBIC:      "DEUTDEFFXXX",
			AssigneeName:     "Deutsche Bank AG",
			CreationDateTime: creAt,
			CaseID:           fmt.Sprintf("CASE-056-%d", idx),
			CaseCreatorBIC:   "RAWGUS33XXX",
			Transactions: []Camt056CancellationTx{{
				CancellationID:                fmt.Sprintf("CXL-056-%d", idx),
				CaseID:                        fmt.Sprintf("CASE-056-%d", idx),
				OriginalMsgID:                 fmt.Sprintf("PACS009-MSG-%d", idx),
				OriginalMsgNameID:             "pacs.009.001.08",
				OriginalCreationDateTime:      creAt.Add(-5 * time.Minute),
				OriginalInstructionID:         fmt.Sprintf("INSTR-%d", idx),
				OriginalEndToEndID:            fmt.Sprintf("E2E-%d", idx),
				OriginalTxID:                  fmt.Sprintf("TX-%d", idx),
				OriginalUETR:                  uetr,
				Currency:                      cSpec.ccy,
				OriginalSettlementAmountMinor: cSpec.minor,
				OriginalSettlementDate:        "2026-11-14",
				CancellationReasonCode:        rsn,
				OriginatorName:                "RawGo Treasury Ops",
				AdditionalInfo:                "institutional recall " + rsn,
			}},
		}
		xmlBytes, err := EncodeISO20022Camt056(msg)
		if err != nil {
			t.Fatalf("EncodeISO20022Camt056(%s/%s) failed: %v", rsn, cSpec.ccy, err)
		}
		if !bytes.Contains(xmlBytes, []byte(ISO20022Camt056Namespace)) || !bytes.Contains(xmlBytes, []byte(cSpec.expect)) {
			t.Fatalf("camt.056 XML missing expected namespace or formatted amount %s:\n%s", cSpec.expect, string(xmlBytes))
		}

		parsed, err := ParseISO20022Camt056(xmlBytes)
		if err != nil {
			t.Fatalf("ParseISO20022Camt056(%s/%s) failed: %v", rsn, cSpec.ccy, err)
		}
		if parsed.AssignmentID != msg.AssignmentID ||
			parsed.AssignerBIC != msg.AssignerBIC ||
			parsed.AssigneeBIC != msg.AssigneeBIC ||
			len(parsed.Transactions) != 1 ||
			parsed.Transactions[0].OriginalUETR != uetr ||
			parsed.Transactions[0].OriginalSettlementAmountMinor != cSpec.minor ||
			parsed.Transactions[0].CancellationReasonCode != rsn {
			t.Fatalf("camt.056 roundtrip mismatch: got %+v", parsed)
		}

		// Corrupt namespace, UETR, BIC, and decimal scale on camt.056 XML
		if idx == 1 { // USD
			wrongNS := bytes.Replace(xmlBytes, []byte(ISO20022Camt056Namespace), []byte(ISO20022Camt029Namespace), 1)
			if _, err := ParseISO20022Camt056(wrongNS); !errors.Is(err, ErrInvalidISO20022) {
				t.Fatalf("expected ErrInvalidISO20022 on wrong camt.056 namespace, got %v", err)
			}
			badUETR := bytes.Replace(xmlBytes, []byte(uetr), []byte("not-a-valid-v4-uetr"), 1)
			if _, err := ParseISO20022Camt056(badUETR); !errors.Is(err, ErrInvalidISO20022) {
				t.Fatalf("expected ErrInvalidISO20022 on malformed OrgnlUETR, got %v", err)
			}
			badBIC := bytes.Replace(xmlBytes, []byte("DEUTDEFFXXX"), []byte("BAD!BIC"), 1)
			if _, err := ParseISO20022Camt056(badBIC); !errors.Is(err, ErrInvalidISO20022) {
				t.Fatalf("expected ErrInvalidISO20022 on malformed BICFI, got %v", err)
			}
			badScale := bytes.ReplaceAll(xmlBytes, []byte("1250000.75"), []byte("1250000.7"))
			if _, err := ParseISO20022Camt056(badScale); !errors.Is(err, ErrInvalidISO20022) {
				t.Fatalf("expected ErrInvalidISO20022 on wrong USD decimal scale, got %v", err)
			}
		}
	}

	// 2. Roundtrip camt.029 across CNCL, PDCR (with fee), RJCR (LEGL), and PDNG + validation guards
	uetr029 := DeterministicUETR("camt029-codec-pdcr")
	pdcrMsg := ResolutionOfInvestigationV09{
		AssignmentID:       "ASSGN-029-PDCR-01",
		AssignerBIC:        "DEUTDEFFXXX",
		AssigneeBIC:        "RAWGUS33XXX",
		CreationDateTime:   creAt,
		ResolvedCaseID:     "CASE-PDCR-01",
		CaseCreatorBIC:     "RAWGUS33XXX",
		ConfirmationStatus: Camt029StatusPartialReturn,
		CancellationDetails: []Camt029TxStatus{{
			CancellationStatusID:          "CXLSTS-01",
			ResolvedCaseID:                "CASE-PDCR-01",
			OriginalMsgID:                 "PACS009-99",
			OriginalMsgNameID:             "pacs.009.001.08",
			OriginalEndToEndID:            "E2E-99",
			OriginalUETR:                  uetr029,
			TxCancellationStatus:          Camt029StatusPartialReturn,
			StatusReasonCode:              Camt029ReasonAlreadyReturned,
			Currency:                      "EUR",
			OriginalSettlementAmountMinor: 500_000_00,
			OriginalSettlementDate:        "2026-11-14",
			ReturnedSettlementAmountMinor: 485_000_00,
			ReturnedSettlementDate:        "2026-11-15",
			ReturnFeeMinor:                1_500_00,
			ChargeAgentBIC:                "DEUTDEFFXXX",
			AdditionalInfo:                "partial recovery net of correspondent fee",
		}},
	}
	pdcrXML, err := EncodeISO20022Camt029(pdcrMsg)
	if err != nil {
		t.Fatalf("EncodeISO20022Camt029 PDCR failed: %v", err)
	}
	if !bytes.Contains(pdcrXML, []byte(ISO20022Camt029Namespace)) {
		t.Fatalf("camt.029 XML missing namespace:\n%s", string(pdcrXML))
	}
	parsed029, err := ParseISO20022Camt029(pdcrXML)
	if err != nil {
		t.Fatalf("ParseISO20022Camt029 PDCR failed: %v", err)
	}
	det := parsed029.CancellationDetails[0]
	if parsed029.ConfirmationStatus != Camt029StatusPartialReturn ||
		det.ReturnedSettlementAmountMinor != 485_000_00 ||
		det.ReturnFeeMinor != 1_500_00 ||
		det.OriginalUETR != uetr029 {
		t.Fatalf("camt.029 PDCR roundtrip mismatch: %+v", parsed029)
	}

	// RJCR without reason code or with non-zero returned amount must fail with ErrInvalidISO20022
	if _, err := EncodeISO20022Camt029(ResolutionOfInvestigationV09{
		AssignmentID:       "BAD-RJCR-1",
		AssignerBIC:        "DEUTDEFFXXX",
		AssigneeBIC:        "RAWGUS33XXX",
		ResolvedCaseID:     "CASE-1",
		ConfirmationStatus: Camt029StatusRejected,
		CancellationDetails: []Camt029TxStatus{{
			OriginalUETR: uetr029, // missing StatusReasonCode!
		}},
	}); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on RJCR missing reason code, got %v", err)
	}

	if _, err := EncodeISO20022Camt029(ResolutionOfInvestigationV09{
		AssignmentID:       "BAD-RJCR-2",
		AssignerBIC:        "DEUTDEFFXXX",
		AssigneeBIC:        "RAWGUS33XXX",
		ResolvedCaseID:     "CASE-1",
		ConfirmationStatus: Camt029StatusRejected,
		CancellationDetails: []Camt029TxStatus{{
			OriginalUETR:                  uetr029,
			StatusReasonCode:              Camt029ReasonLegalDecision,
			Currency:                      "USD",
			ReturnedSettlementAmountMinor: 100_00, // forbidden on RJCR!
		}},
	}); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on RJCR with returned amount, got %v", err)
	}
}

func TestCamt056AndCamt029PaymentRecallLifecycleAndConservation(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-RECALL-01",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	if err := desk.FundNostro("USD", 10_000_000_00, "FUND-USD-REC", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundNostro("EUR", 8_000_000_00, "FUND-EUR-REC", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}
	if err := desk.FundNostro("JPY", 1_000_000_000, "FUND-JPY-REC", t0); err != nil {
		t.Fatalf("FundNostro JPY failed: %v", err)
	}

	// =========================================================================
	// Scenario A: Outbound USD pacs.009 ($2,500,000.00) -> camt.056 (FRAD)
	// -> camt.029 (PDNG) -> camt.029 (CNCL full return via raw inbound XML)
	// =========================================================================
	wireUSD, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
		SettlementID:    "WIRE-USD-FRAD-01",
		Currency:        "USD",
		AmountMinor:     2_500_000_00,
		CounterpartyBIC: "CHASUS33XXX",
		CounterpartyName: "JPMorgan Chase NA",
		RemittanceInfo:  "Outbound institutional settlement",
		SettledAt:       t0.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("SettleCorrespondentPacs009 USD failed: %v", err)
	}
	// Idempotent replay of SettleCorrespondentPacs009
	wireUSDReplay, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
		SettlementID:    "WIRE-USD-FRAD-01",
		Currency:        "USD",
		AmountMinor:     2_500_000_00,
		CounterpartyBIC: "CHASUS33XXX",
		CounterpartyName: "JPMorgan Chase NA",
		RemittanceInfo:  "Outbound institutional settlement",
	})
	if err != nil || !wireUSDReplay.IdempotentReplay {
		t.Fatalf("expected idempotent replay on SettleCorrespondentPacs009, got res=%+v err=%v", wireUSDReplay, err)
	}
	if desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")) != 7_500_000_00 {
		t.Fatalf("expected USD Nostro = $7.5M after $2.5M wire, got %d",
			desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")))
	}
	assertFXDeskInvariants(t, desk, "after-wire-usd", t0.Add(2*time.Minute))

	// Initiate camt.056 FRAD recall
	recUSD, camt056USD, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:             "RECALL-USD-01",
		OriginalSettlementID: "WIRE-USD-FRAD-01",
		ReasonCode:           RecallReasonFraud,
		AdditionalInfo:       "Compliance fraud alert on beneficiary account",
		RequestedAt:          t0.Add(3 * time.Minute),
	})
	if err != nil {
		t.Fatalf("InitiatePaymentRecallCamt056 USD failed: %v", err)
	}
	if recUSD.Status != RecallStatusOpen || recUSD.OriginalUETR != wireUSD.UETR {
		t.Fatalf("unexpected open USD recall record: %+v", recUSD)
	}
	if _, err := ParseISO20022Camt056(camt056USD); err != nil {
		t.Fatalf("emitted USD camt.056 failed strict parse: %v", err)
	}
	// Nostro MUST remain $7.5M while recall is OPEN, and recall_claim_pending MUST equal $2.5M!
	if desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")) != 7_500_000_00 ||
		desk.SubLedger("USD").Balance(FXRecallClaimPendingAccountID("USD")) != 2_500_000_00 {
		t.Fatalf("unexpected USD balances during OPEN recall: nostro=%d suspense=%d",
			desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")),
			desk.SubLedger("USD").Balance(FXRecallClaimPendingAccountID("USD")))
	}
	assertFXDeskInvariants(t, desk, "open-recall-usd", t0.Add(4*time.Minute))

	// Idempotent replay of InitiatePaymentRecallCamt056
	recUSDReplay, _, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:             "RECALL-USD-01",
		OriginalSettlementID: "WIRE-USD-FRAD-01",
		ReasonCode:           RecallReasonFraud,
		AdditionalInfo:       "Compliance fraud alert on beneficiary account",
	})
	if err != nil || !recUSDReplay.IdempotentReplay {
		t.Fatalf("expected idempotent replay on RECALL-USD-01, got rec=%+v err=%v", recUSDReplay, err)
	}
	// Mutated parameter on same RecallID -> ErrRecallConflict
	if _, _, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:             "RECALL-USD-01",
		OriginalSettlementID: "WIRE-USD-FRAD-01",
		ReasonCode:           RecallReasonDuplicate, // mutated reason!
	}); !errors.Is(err, ErrRecallConflict) {
		t.Fatalf("expected ErrRecallConflict on mutated RecallID, got %v", err)
	}
	// Second concurrent recall on same open UETR -> ErrDuplicateActiveRecall
	if _, _, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:     "RECALL-USD-DUP-OPEN",
		OriginalUETR: wireUSD.UETR,
		ReasonCode:   RecallReasonDuplicate,
	}); !errors.Is(err, ErrDuplicateActiveRecall) {
		t.Fatalf("expected ErrDuplicateActiveRecall on open UETR, got %v", err)
	}

	// Interim PDNG camt.029 keeps recall OPEN and Nostro unchanged
	pdngRec, pdngXML, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		RecallID:           "RECALL-USD-01",
		ConfirmationStatus: Camt029StatusPending,
		AdditionalInfo:     "Correspondent awaiting beneficiary debit authorization",
		ResolvedAt:         t0.Add(5 * time.Minute),
	})
	if err != nil || pdngRec.Status != RecallStatusOpen || pdngRec.LastConfirmationStatus != Camt029StatusPending {
		t.Fatalf("unexpected PDNG resolution: rec=%+v err=%v", pdngRec, err)
	}
	if _, err := ParseISO20022Camt029(pdngXML); err != nil {
		t.Fatalf("emitted PDNG camt.029 failed strict parse: %v", err)
	}
	pdngReplay, _, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		RecallID:           "RECALL-USD-01",
		ConfirmationStatus: Camt029StatusPending,
		AdditionalInfo:     "Correspondent awaiting beneficiary debit authorization",
	})
	if err != nil || !pdngReplay.IdempotentReplay {
		t.Fatalf("expected idempotent replay on identical PDNG, got rec=%+v err=%v", pdngReplay, err)
	}

	// Construct inbound CNCL camt.029 XML from CHASUS33XXX and resolve by XML alone (auto-matching CaseID/UETR)
	inboundCNCLXML, err := EncodeISO20022Camt029(ResolutionOfInvestigationV09{
		AssignmentID:       "CHAS-CAMT029-CNCL-01",
		AssignerBIC:        "CHASUS33XXX",
		AssigneeBIC:        "RAWGUS33XXX",
		CreationDateTime:   t0.Add(10 * time.Minute),
		ResolvedCaseID:     recUSD.CaseID,
		CaseCreatorBIC:     "RAWGUS33XXX",
		ConfirmationStatus: Camt029StatusCancelled,
		CancellationDetails: []Camt029TxStatus{{
			CancellationStatusID:          "CHAS-STS-01",
			ResolvedCaseID:                recUSD.CaseID,
			OriginalMsgID:                 wireUSD.MsgID,
			OriginalMsgNameID:             "pacs.009.001.08",
			OriginalEndToEndID:            wireUSD.EndToEndID,
			OriginalUETR:                  wireUSD.UETR,
			TxCancellationStatus:          Camt029StatusCancelled,
			StatusReasonCode:              Camt029ReasonAlreadyReturned,
			Currency:                      "USD",
			OriginalSettlementAmountMinor: 2_500_000_00,
			OriginalSettlementDate:        wireUSD.SettlementDate,
			ReturnedSettlementAmountMinor: 2_500_000_00,
			ReturnedSettlementDate:        wireUSD.SettlementDate,
		}},
	})
	if err != nil {
		t.Fatalf("EncodeISO20022Camt029 inbound CNCL failed: %v", err)
	}

	resolvedUSD, out029USD, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		Camt029XML: inboundCNCLXML,
	})
	if err != nil {
		t.Fatalf("ResolvePaymentRecallCamt029 CNCL failed: %v", err)
	}
	if resolvedUSD.Status != RecallStatusResolvedReturned ||
		resolvedUSD.ReturnedAmountMinor != 2_500_000_00 ||
		resolvedUSD.ReturnFeeMinor != 0 ||
		resolvedUSD.UnreturnedAmountMinor != 0 ||
		!bytes.Equal(out029USD, inboundCNCLXML) {
		t.Fatalf("unexpected CNCL resolved record: %+v", resolvedUSD)
	}
	// USD Nostro restored back to exact $10,000,000.00 and pending recall suspense cleared to 0!
	if desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")) != 10_000_000_00 ||
		desk.SubLedger("USD").Balance(FXRecallClaimPendingAccountID("USD")) != 0 {
		t.Fatalf("USD Nostro or suspense mismatch after CNCL: nostro=%d suspense=%d",
			desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")),
			desk.SubLedger("USD").Balance(FXRecallClaimPendingAccountID("USD")))
	}
	assertFXDeskInvariants(t, desk, "resolved-cncl-usd", t0.Add(11*time.Minute))

	// Idempotent CNCL replay succeeds; conflicting RJCR transition fails with ErrRecallStateConflict;
	// initiating a new recall on an already-returned wire also fails with ErrRecallStateConflict!
	cnclReplay, _, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		Camt029XML: inboundCNCLXML,
	})
	if err != nil || !cnclReplay.IdempotentReplay {
		t.Fatalf("expected idempotent replay on CNCL, got rec=%+v err=%v", cnclReplay, err)
	}
	if _, _, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		RecallID:           "RECALL-USD-01",
		ConfirmationStatus: Camt029StatusRejected,
		StatusReasonCode:   Camt029ReasonCustomerRefusal,
	}); !errors.Is(err, ErrRecallStateConflict) {
		t.Fatalf("expected ErrRecallStateConflict on CNCL->RJCR transition, got %v", err)
	}
	if _, _, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:     "RECALL-USD-AFTER-RETURN",
		OriginalUETR: wireUSD.UETR,
		ReasonCode:   RecallReasonTech,
	}); !errors.Is(err, ErrRecallStateConflict) {
		t.Fatalf("expected ErrRecallStateConflict when recalling already-returned UETR, got %v", err)
	}

	// =========================================================================
	// Scenario B: Outbound EUR pacs.009 (€1,800,000.00) -> camt.056 (DUPL)
	// -> camt.029 (PDCR partial return €1,750,000.00 + €2,500.00 fee)
	// =========================================================================
	wireEUR, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
		SettlementID:    "WIRE-EUR-DUPL-02",
		Currency:        "EUR",
		AmountMinor:     1_800_000_00,
		CounterpartyBIC: "DEUTDEFFXXX",
		CounterpartyName: "Deutsche Bank AG",
		SettledAt:       t0.Add(15 * time.Minute),
	})
	if err != nil {
		t.Fatalf("SettleCorrespondentPacs009 EUR failed: %v", err)
	}
	_, _, err = desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:     "RECALL-EUR-02",
		OriginalUETR: wireEUR.UETR,
		ReasonCode:   RecallReasonDuplicate,
		RequestedAt:  t0.Add(16 * time.Minute),
	})
	if err != nil {
		t.Fatalf("InitiatePaymentRecallCamt056 EUR failed: %v", err)
	}

	resolvedEUR, camt029EUR, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		RecallID:            "RECALL-EUR-02",
		ConfirmationStatus:  Camt029StatusPartialReturn,
		StatusReasonCode:    Camt029ReasonAlreadyReturned,
		ReturnedAmountMinor: 1_750_000_00, // €1,750,000.00 cash returned
		ReturnFeeMinor:      2_500_00,     // €2,500.00 correspondent return fee
		AdditionalInfo:      "Partial return net of EUR correspondent investigation charge",
		ResolvedAt:          t0.Add(20 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ResolvePaymentRecallCamt029 PDCR EUR failed: %v", err)
	}
	if _, err := ParseISO20022Camt029(camt029EUR); err != nil {
		t.Fatalf("emitted EUR PDCR camt.029 failed strict parse: %v", err)
	}
	if resolvedEUR.Status != RecallStatusResolvedReturned ||
		resolvedEUR.ReturnedAmountMinor != 1_750_000_00 ||
		resolvedEUR.ReturnFeeMinor != 2_500_00 ||
		resolvedEUR.UnreturnedAmountMinor != 47_500_00 {
		t.Fatalf("unexpected EUR PDCR record: %+v", resolvedEUR)
	}
	// Initial EUR Nostro €8,000,000 - €1,800,000 wire + €1,750,000 returned = €7,950,000.00 exact!
	// Expense fx:eur:expense:recall_return_fee = €2,500.00; Suspense = 0!
	if desk.SubLedger("EUR").Balance(FXNostroReserveAccountID("EUR")) != 7_950_000_00 ||
		desk.SubLedger("EUR").Balance(FXRecallReturnFeeAccountID("EUR")) != 2_500_00 ||
		desk.SubLedger("EUR").Balance(FXRecallClaimPendingAccountID("EUR")) != 0 {
		t.Fatalf("EUR PDCR balances mismatch: nostro=%d fee=%d suspense=%d",
			desk.SubLedger("EUR").Balance(FXNostroReserveAccountID("EUR")),
			desk.SubLedger("EUR").Balance(FXRecallReturnFeeAccountID("EUR")),
			desk.SubLedger("EUR").Balance(FXRecallClaimPendingAccountID("EUR")))
	}
	assertFXDeskInvariants(t, desk, "resolved-pdcr-eur", t0.Add(21*time.Minute))

	// =========================================================================
	// Scenario C: Outbound JPY pacs.009 (¥350,000,000) -> camt.056 (CUST)
	// -> camt.029 (RJCR refusal LEGL) -> zero Nostro distortion!
	// =========================================================================
	wireJPY, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
		SettlementID:    "WIRE-JPY-CUST-03",
		Currency:        "JPY",
		AmountMinor:     350_000_000,
		CounterpartyBIC: "BOTKJPJTXXX",
		CounterpartyName: "MUFG Bank Tokyo",
		SettledAt:       t0.Add(25 * time.Minute),
	})
	if err != nil {
		t.Fatalf("SettleCorrespondentPacs009 JPY failed: %v", err)
	}
	jpyNostroAfterWire := desk.SubLedger("JPY").Balance(FXNostroReserveAccountID("JPY"))
	if jpyNostroAfterWire != 650_000_000 {
		t.Fatalf("expected JPY Nostro = 650000000 after wire, got %d", jpyNostroAfterWire)
	}

	_, _, err = desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:             "RECALL-JPY-03",
		OriginalSettlementID: wireJPY.SettlementID,
		ReasonCode:           RecallReasonRequestedByCustomer,
		RequestedAt:          t0.Add(26 * time.Minute),
	})
	if err != nil {
		t.Fatalf("InitiatePaymentRecallCamt056 JPY failed: %v", err)
	}

	resolvedJPY, camt029JPY, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		RecallID:           "RECALL-JPY-03",
		ConfirmationStatus: Camt029StatusRejected,
		StatusReasonCode:   Camt029ReasonLegalDecision,
		AdditionalInfo:     "Beneficiary refused debit under commercial contract",
		ResolvedAt:         t0.Add(30 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ResolvePaymentRecallCamt029 RJCR JPY failed: %v", err)
	}
	if _, err := ParseISO20022Camt029(camt029JPY); err != nil {
		t.Fatalf("emitted JPY RJCR camt.029 failed strict parse: %v", err)
	}
	if resolvedJPY.Status != RecallStatusResolvedRejected ||
		resolvedJPY.ResolutionReasonCode != Camt029ReasonLegalDecision ||
		desk.SubLedger("JPY").Balance(FXNostroReserveAccountID("JPY")) != jpyNostroAfterWire ||
		desk.SubLedger("JPY").Balance(FXRecallClaimPendingAccountID("JPY")) != 0 {
		t.Fatalf("RJCR distorted JPY Nostro or suspense: rec=%+v nostro=%d suspense=%d",
			resolvedJPY,
			desk.SubLedger("JPY").Balance(FXNostroReserveAccountID("JPY")),
			desk.SubLedger("JPY").Balance(FXRecallClaimPendingAccountID("JPY")))
	}
	assertFXDeskInvariants(t, desk, "resolved-rjcr-jpy", t0.Add(31*time.Minute))

	// =========================================================================
	// Scenario D: ExecuteCLSPvPSettlement sell-leg recall + Get/ListPaymentRecalls
	// =========================================================================
	if _, err := desk.CreateQuote(FXQuote{
		QuoteID:       "Q-PVP-REC-01",
		BaseCurrency:  "USD",
		QuoteCurrency: "EUR",
		BidScaled:     92_000_000,
		AskScaled:     92_020_000,
		IssuedAt:      t0.Add(32 * time.Minute),
		ExpiresAt:     t0.Add(40 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateQuote failed: %v", err)
	}
	pvpRes, err := desk.ExecuteCLSPvPSettlement(PvPSettlementRequest{
		SettlementID:        "CLS-PVP-REC-01",
		UETR:                DeterministicUETR("cls-pvp-rec-01"),
		QuoteID:             "Q-PVP-REC-01",
		SellCurrency:        "USD",
		SellAmountMinor:     1_000_000_00,
		BuyCurrency:         "EUR",
		ExpectedBuyMinMinor: 919_000_00,
		CounterpartyBIC:     "DEUTDEFFXXX",
		CounterpartyName:    "Deutsche Bank AG",
		SettledAt:           t0.Add(33 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ExecuteCLSPvPSettlement failed: %v", err)
	}

	recPvP, _, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:             "RECALL-PVP-04",
		OriginalSettlementID: pvpRes.SettlementID,
		ReasonCode:           RecallReasonWrongAmount,
		RequestedAt:          t0.Add(34 * time.Minute),
	})
	if err != nil || recPvP.Currency != "USD" || recPvP.OriginalAmountMinor != 1_000_000_00 {
		t.Fatalf("InitiatePaymentRecallCamt056 on CLS PvP failed: rec=%+v err=%v", recPvP, err)
	}
	if _, _, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		RecallID:           "RECALL-PVP-04",
		ConfirmationStatus: Camt029StatusRejected,
		StatusReasonCode:   Camt029ReasonCustomerRefusal,
		ResolvedAt:         t0.Add(35 * time.Minute),
	}); err != nil {
		t.Fatalf("ResolvePaymentRecallCamt029 on CLS PvP failed: %v", err)
	}

	gotRec, ok := desk.GetPaymentRecall("RECALL-EUR-02")
	if !ok || gotRec.ReturnedAmountMinor != 1_750_000_00 {
		t.Fatalf("GetPaymentRecall(RECALL-EUR-02) mismatch: ok=%v rec=%+v", ok, gotRec)
	}
	allRecalls := desk.ListPaymentRecalls()
	if len(allRecalls) != 4 ||
		allRecalls[0].RecallID != "RECALL-USD-01" ||
		allRecalls[1].RecallID != "RECALL-EUR-02" ||
		allRecalls[2].RecallID != "RECALL-JPY-03" ||
		allRecalls[3].RecallID != "RECALL-PVP-04" {
		t.Fatalf("unexpected ListPaymentRecalls order/count: %+v", allRecalls)
	}

	assertFXDeskInvariants(t, desk, "all-recalls-complete", t0.Add(time.Hour))
}

func TestSIMMAndCamt056ConcurrentRaceSafety(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 19, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-RACE-V070",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}
	if err := desk.FundNostro("USD", 500_000_000_00, "RACE-FUND-USD", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundNostro("EUR", 500_000_000_00, "RACE-FUND-EUR", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}

	if err := desk.RegisterUMRCustodianAgreement(UMRCustodianAgreement{
		AgreementID:               "UMR-RACE-01",
		CounterpartyID:            "DEUTDEFFXXX",
		CustodianBIC:              "IRVTUS3NXXX",
		CustodianAccountRef:       "BNYM-RACE-01",
		BaseCurrency:              "USD",
		EligibleCurrencies:        []string{"USD", "EUR"},
		UMRThresholdMinor:         DefaultUMRThresholdUSDMinor,
		MTAMinor:                  DefaultUMRMTAUSDMinor,
		RoundingMinor:             1_00,
		RehypothecationProhibited: true,
	}); err != nil {
		t.Fatalf("RegisterUMRCustodianAgreement failed: %v", err)
	}

	const workers = 12
	var wg sync.WaitGroup
	errCh := make(chan error, workers*4)

	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()

			// 1. Concurrent SIMM IM post + release + evaluation
			postID := fmt.Sprintf("RACE-SIMM-POST-%02d", w)
			if _, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
				TransferID:    postID,
				AgreementID:   "UMR-RACE-01",
				Direction:     CollateralPosted,
				Currency:      "USD",
				AmountMinor:   1_000_000_00,
				TransferredAt: t0,
			}); err != nil {
				errCh <- fmt.Errorf("worker %d SIMM post: %w", w, err)
				return
			}
			if _, err := desk.EvaluateUMRInitialMargin(UMRMarginEvaluationRequest{
				AgreementID: "UMR-RACE-01",
				PortfolioID: fmt.Sprintf("PF-RACE-%02d", w),
				Sensitivities: []SIMMSensitivity{{
					SensitivityID:   fmt.Sprintf("S-%02d", w),
					RiskClass:       SIMMRiskClassFX,
					Bucket:          "FX_LIQUID",
					RiskFactor:      "EURUSD",
					AmountBaseMinor: 800_000_000_00,
					Kind:            SIMMSensitivityDelta,
				}},
			}); err != nil {
				errCh <- fmt.Errorf("worker %d UMR eval: %w", w, err)
				return
			}
			if _, err := desk.ReleaseInitialMarginSIMM(SIMMCollateralTransferRequest{
				TransferID:    fmt.Sprintf("RACE-SIMM-REL-%02d", w),
				AgreementID:   "UMR-RACE-01",
				Direction:     CollateralPosted,
				Currency:      "USD",
				AmountMinor:   400_000_00,
				TransferredAt: t0,
			}); err != nil {
				errCh <- fmt.Errorf("worker %d SIMM release: %w", w, err)
				return
			}

			// 2. Concurrent pacs.009 wire -> camt.056 recall -> camt.029 resolution
			wireID := fmt.Sprintf("RACE-WIRE-%02d", w)
			if _, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
				SettlementID:    wireID,
				Currency:        "EUR",
				AmountMinor:     500_000_00,
				CounterpartyBIC: "DEUTDEFFXXX",
				SettledAt:       t0,
			}); err != nil {
				errCh <- fmt.Errorf("worker %d wire: %w", w, err)
				return
			}
			recID := fmt.Sprintf("RACE-RECALL-%02d", w)
			if _, _, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
				RecallID:             recID,
				OriginalSettlementID: wireID,
				ReasonCode:           RecallReasonDuplicate,
				RequestedAt:          t0,
			}); err != nil {
				errCh <- fmt.Errorf("worker %d camt.056: %w", w, err)
				return
			}
			conf := Camt029StatusCancelled
			rsn := Camt029ReasonAlreadyReturned
			if w%2 == 1 {
				conf = Camt029StatusRejected
				rsn = Camt029ReasonCustomerRefusal
			}
			if _, _, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
				RecallID:           recID,
				ConfirmationStatus: conf,
				StatusReasonCode:   rsn,
				ResolvedAt:         t0,
			}); err != nil {
				errCh <- fmt.Errorf("worker %d camt.029: %w", w, err)
				return
			}

			_ = desk.Snapshot()
			_ = desk.ListPaymentRecalls()
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent race worker error: %v", err)
	}

	assertFXDeskInvariants(t, desk, "concurrent-race-v070", t0.Add(time.Hour))
}

func build50BenchmarkSIMMSensitivities() []SIMMSensitivity {
	sens := make([]SIMMSensitivity, 0, 50)
	fxPairs := []struct {
		bucket string
		pair   string
		ccy    string
	}{
		{"FX_LIQUID", "EURUSD", "EUR"},
		{"FX_LIQUID", "USDJPY", "JPY"},
		{"FX_LIQUID", "GBPUSD", "GBP"},
		{"FX_LIQUID", "USDCHF", "CHF"},
		{"FX_LIQUID", "AUDUSD", "AUD"},
		{"FX_LIQUID", "USDCAD", "CAD"},
		{"FX_ILLIQUID", "USDBRL", "USD"},
		{"FX_ILLIQUID", "USDMXN", "USD"},
		{"FX_ILLIQUID", "USDZAR", "USD"},
		{"FX_ILLIQUID", "USDTRY", "USD"},
	}
	// 20 FX sensitivities (10 Delta, 6 Vega, 4 Curvature)
	for i := 0; i < 20; i++ {
		fp := fxPairs[i%len(fxPairs)]
		kind := SIMMSensitivityDelta
		tenor := ""
		if i >= 10 && i < 16 {
			kind = SIMMSensitivityVega
			tenor = "1Y"
		} else if i >= 16 {
			kind = SIMMSensitivityCurvature
			tenor = "2Y"
		}
		sign := int64(1)
		if i%3 == 1 {
			sign = -1
		}
		sens = append(sens, SIMMSensitivity{
			SensitivityID:   fmt.Sprintf("BM-FX-%02d", i),
			RiskClass:       SIMMRiskClassFX,
			Bucket:          fp.bucket,
			RiskFactor:      fp.pair,
			Tenor:           tenor,
			Currency:        fp.ccy,
			AmountBaseMinor: sign * int64(15_000_000_00+(i*2_500_000_00)),
			Kind:            kind,
		})
	}

	// 30 GIRR sensitivities across USD, EUR, JPY curves & 10 tenors (Delta + Vega + Curvature)
	girrBuckets := []struct {
		bucket string
		curve  string
	}{
		{"USD", "USD_SOFR"},
		{"EUR", "EUR_ESTR"},
		{"JPY", "JPY_TONA"},
	}
	tenors := []string{"3M", "6M", "1Y", "2Y", "3Y", "5Y", "10Y", "15Y", "20Y", "30Y"}
	for i := 0; i < 30; i++ {
		gb := girrBuckets[i%len(girrBuckets)]
		tn := tenors[i%len(tenors)]
		kind := SIMMSensitivityDelta
		if i >= 24 && i < 27 {
			kind = SIMMSensitivityVega
		} else if i >= 27 {
			kind = SIMMSensitivityCurvature
		}
		sign := int64(1)
		if i%2 == 1 {
			sign = -1
		}
		sens = append(sens, SIMMSensitivity{
			SensitivityID:   fmt.Sprintf("BM-GIRR-%02d", i),
			RiskClass:       SIMMRiskClassGIRR,
			Bucket:          gb.bucket,
			RiskFactor:      gb.curve,
			Tenor:           tn,
			Currency:        gb.bucket,
			AmountBaseMinor: sign * int64(40_000_000_00+(i*5_000_000_00)),
			Kind:            kind,
		})
	}
	return sens
}

func BenchmarkComputeSIMMInitialMargin(b *testing.B) {
	sens := build50BenchmarkSIMMSensitivities()
	params := DefaultSIMMParameters()
	req := SIMMCalculationRequest{
		PortfolioID:          "BM-PORTFOLIO-50",
		BaseCurrency:         "USD",
		Sensitivities:        sens,
		Parameters:           &params,
		CurrentPostedIMMinor: 25_000_000_00,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ComputeSIMMInitialMargin(req)
		if err != nil || res.GrossIMMinor <= 0 {
			b.Fatalf("ComputeSIMMInitialMargin failed: res=%+v err=%v", res, err)
		}
	}
}

func BenchmarkCamt056And029Lifecycle(b *testing.B) {
	t0 := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "BM-DESK-CAMT",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		b.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}
	// Fund ample Nostro so b.N iterations never exhaust liquidity even before CNCL returns it
	if err := desk.FundNostro("USD", 1_000_000_000_00, "BM-FUND-USD", t0); err != nil {
		b.Fatalf("FundNostro failed: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sID := fmt.Sprintf("BM-WIRE-%d", i)
		rID := fmt.Sprintf("BM-REC-%d", i)
		if _, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
			SettlementID:    sID,
			Currency:        "USD",
			AmountMinor:     100_000_00,
			CounterpartyBIC: "DEUTDEFFXXX",
			SettledAt:       t0,
		}); err != nil {
			b.Fatalf("SettleCorrespondentPacs009 failed: %v", err)
		}
		_, camt056Bytes, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
			RecallID:             rID,
			OriginalSettlementID: sID,
			ReasonCode:           RecallReasonFraud,
			RequestedAt:          t0,
		})
		if err != nil || len(camt056Bytes) == 0 {
			b.Fatalf("InitiatePaymentRecallCamt056 failed: %v", err)
		}
		if _, err := ParseISO20022Camt056(camt056Bytes); err != nil {
			b.Fatalf("ParseISO20022Camt056 failed: %v", err)
		}
		_, camt029Bytes, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
			RecallID:            rID,
			ConfirmationStatus:  Camt029StatusPartialReturn,
			StatusReasonCode:    Camt029ReasonAlreadyReturned,
			ReturnedAmountMinor: 99_500_00,
			ReturnFeeMinor:      500_00,
			ResolvedAt:          t0,
		})
		if err != nil || !strings.Contains(string(camt029Bytes), ISO20022Camt029Namespace) {
			b.Fatalf("ResolvePaymentRecallCamt029 failed: %v", err)
		}
	}
}
