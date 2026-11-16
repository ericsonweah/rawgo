package ledger

import (
	"bytes"
	"errors"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestVersionIsV0120(t *testing.T) {
	if Version != "v0.12.0" {
		t.Fatalf("expected Version == v0.12.0, got %q", Version)
	}
}

func TestBaselSACVAHandComputedAndAllSixRiskClasses(t *testing.T) {
	t.Run("ExactHandComputedTwoBucketCreditIGAndMultiplierOverride", func(t *testing.T) {
		// Bucket FIN: RW = 500 bps (5%), s = +100,000,000 ($1,000,000.00) -> WS_1 = 5,000,000
		// Bucket TECH: RW = 200 bps (2%), s = +250,000,000 ($2,500,000.00) -> WS_2 = 5,000,000
		// Cross-bucket gamma_bc = 5000 bps (0.50):
		// K^2 = 5,000,000^2 + 5,000,000^2 + 2 * 0.50 * 5,000,000 * 5,000,000 = 3 * 5,000,000^2
		// K = 5,000,000 * sqrt(3) = 8,660,254.037844... -> 8,660,254
		// MultipliedK = 1.25 * K = 10,825,317.547305... -> 10,825,318
		// TotalSACVACapital = 0.65 * 1.25 * K = 7,036,456.405748... -> 7,036,456
		// RWA = 12.5 * 7,036,456 = 87,955,700
		in := SACVAInput{
			PortfolioID:       "PORT-SACVA-HAND",
			ReportingCurrency: "USD",
			Buckets: []SACVACounterpartyBucket{
				{
					BucketID:  "FIN",
					RiskClass: SACVARiskClassCreditIG,
					Sector:    "FINANCIALS",
					Sensitivities: []SACVASensitivity{
						{
							SensitivityID:    "S-FIN-1",
							CounterpartyID:   "CPTY-ALPHA",
							RiskFactor:       "CPTY-ALPHA|5Y",
							Tenor:            "5Y",
							MarginType:       SACVAMarginDelta,
							SensitivityMinor: 100_000_000,
						},
					},
				},
				{
					BucketID:  "TECH",
					RiskClass: SACVARiskClassCreditIG,
					Sector:    "TECHNOLOGY",
					Sensitivities: []SACVASensitivity{
						{
							SensitivityID:    "S-TECH-1",
							CounterpartyID:   "CPTY-BETA",
							RiskFactor:       "CPTY-BETA|5Y",
							Tenor:            "5Y",
							MarginType:       SACVAMarginDelta,
							SensitivityMinor: 250_000_000,
						},
					},
				},
			},
		}

		rep, err := ComputeBaselSACVA(in)
		if err != nil {
			t.Fatalf("ComputeBaselSACVA failed: %v", err)
		}
		if rep.MultiplierMCVABps != 12_500 || rep.DiscountScalarBps != 6_500 {
			t.Fatalf("unexpected defaults m_CVA=%d ds=%d", rep.MultiplierMCVABps, rep.DiscountScalarBps)
		}
		if rep.UnscaledRawKMinor != 8_660_254 {
			t.Fatalf("UnscaledRawKMinor: got %d, want 8660254", rep.UnscaledRawKMinor)
		}
		if rep.MultipliedKMinor != 10_825_318 {
			t.Fatalf("MultipliedKMinor: got %d, want 10825318", rep.MultipliedKMinor)
		}
		if rep.TotalSACVACapitalMinor != 7_036_456 || rep.DeltaSACVACapitalMinor != 7_036_456 || rep.VegaSACVACapitalMinor != 0 {
			t.Fatalf("capital mismatch: total=%d delta=%d vega=%d", rep.TotalSACVACapitalMinor, rep.DeltaSACVACapitalMinor, rep.VegaSACVACapitalMinor)
		}
		if rep.SACVARWAMinor != 87_955_700 {
			t.Fatalf("SACVARWAMinor: got %d, want 87955700", rep.SACVARWAMinor)
		}

		// Override m_CVA = 1.50 (15,000 bps): 1.50 * 0.65 * K = 0.975 * 5,000,000 * sqrt(3) = 8,443,747.686898 -> 8,443,748
		in.MultiplierMCVABps = 15_000
		rep150, err := ComputeBaselSACVA(in)
		if err != nil {
			t.Fatalf("ComputeBaselSACVA (1.50x) failed: %v", err)
		}
		if rep150.TotalSACVACapitalMinor != 8_443_748 {
			t.Fatalf("TotalSACVACapitalMinor (1.50x): got %d, want 8443748", rep150.TotalSACVACapitalMinor)
		}
	})

	t.Run("SingleNameAndIndexCVAHedgeRecognitionAndMisalignment", func(t *testing.T) {
		// Base unhedged: RW = 500 bps (5%), Sensitivity = 200,000,000 -> WS_CVA = 10,000,000
		baseSens := SACVASensitivity{
			SensitivityID:    "S-CPTY-1",
			CounterpartyID:   "CPTY-GAMMA",
			RiskClass:        SACVARiskClassCreditIG,
			BucketID:         "FIN",
			RiskFactor:       "CPTY-GAMMA|5Y",
			Tenor:            "5Y",
			SensitivityMinor: 200_000_000,
			RiskWeightBps:    500,
		}
		unhedged, err := ComputeBaselSACVA(SACVAInput{
			ReportingCurrency: "USD",
			Sensitivities:     []SACVASensitivity{baseSens},
		})
		if err != nil {
			t.Fatalf("unhedged failed: %v", err)
		}
		if unhedged.UnscaledRawKMinor != 10_000_000 {
			t.Fatalf("unhedged K: got %d, want 10000000", unhedged.UnscaledRawKMinor)
		}

		// 1. Direct single-name CDS hedge (r_hc = 1.00): exact offset -> K_b = 0.
		directHedged, err := ComputeBaselSACVA(SACVAInput{
			ReportingCurrency: "USD",
			Sensitivities:     []SACVASensitivity{baseSens},
			Hedges: []SACVAHedgeInstrument{
				{
					HedgeID:          "H-DIRECT-1",
					HedgeType:        "SINGLE_NAME",
					ProxyRelation:    "DIRECT",
					CounterpartyID:   "CPTY-GAMMA",
					RiskClass:        SACVARiskClassCreditIG,
					BucketID:         "FIN",
					RiskFactor:       "CPTY-GAMMA|5Y",
					Tenor:            "5Y",
					SensitivityMinor: 200_000_000,
					RiskWeightBps:    500,
				},
			},
		})
		if err != nil {
			t.Fatalf("directHedged failed: %v", err)
		}
		if directHedged.TotalSACVACapitalMinor != 0 || directHedged.UnscaledRawKMinor != 0 {
			t.Fatalf("expected full direct hedge offset to 0, got raw=%d cap=%d",
				directHedged.UnscaledRawKMinor, directHedged.TotalSACVACapitalMinor)
		}

		// 2. Affiliate single-name proxy hedge (r_hc = 0.80):
		// Net W_k = 10,000,000 - 0.80 * 10,000,000 = 2,000,000
		// Misalignment = (1 - 0.64) * 10,000,000^2 = 36,000,000,000,000
		// K_b = sqrt(4e12 + 36e12) = sqrt(40e12) = 6,324,555.32... -> 6,324,555
		affiliateHedged, err := ComputeBaselSACVA(SACVAInput{
			ReportingCurrency: "USD",
			Sensitivities:     []SACVASensitivity{baseSens},
			Hedges: []SACVAHedgeInstrument{
				{
					HedgeID:          "H-AFFIL-1",
					HedgeType:        "SINGLE_NAME",
					ProxyRelation:    "AFFILIATE",
					CounterpartyID:   "CPTY-GAMMA",
					RiskClass:        SACVARiskClassCreditIG,
					BucketID:         "FIN",
					RiskFactor:       "CPTY-GAMMA|5Y",
					Tenor:            "5Y",
					SensitivityMinor: 200_000_000,
					RiskWeightBps:    500,
				},
			},
		})
		if err != nil {
			t.Fatalf("affiliateHedged failed: %v", err)
		}
		if affiliateHedged.UnscaledRawKMinor != 6_324_555 {
			t.Fatalf("affiliateHedged UnscaledRawKMinor: got %d, want 6324555", affiliateHedged.UnscaledRawKMinor)
		}

		// 3. Bucket-wide INDEX CDS hedge (r_hc = 0.80) offsetting two counterparties in FIN bucket.
		sens2 := baseSens
		sens2.SensitivityID = "S-CPTY-2"
		sens2.CounterpartyID = "CPTY-DELTA"
		sens2.RiskFactor = "CPTY-DELTA|5Y"

		twoUnhedged, err := ComputeBaselSACVA(SACVAInput{
			ReportingCurrency: "USD",
			Sensitivities:     []SACVASensitivity{baseSens, sens2},
		})
		if err != nil {
			t.Fatalf("twoUnhedged failed: %v", err)
		}
		indexHedged, err := ComputeBaselSACVA(SACVAInput{
			ReportingCurrency: "USD",
			Sensitivities:     []SACVASensitivity{baseSens, sens2},
			Hedges: []SACVAHedgeInstrument{
				{
					HedgeID:          "H-CDX-IG-1",
					HedgeType:        "INDEX",
					RiskClass:        SACVARiskClassCreditIG,
					BucketID:         "FIN",
					SensitivityMinor: 600_000_000, // RW_index = 150 bps -> S_hedge = 9,000,000
				},
			},
		})
		if err != nil {
			t.Fatalf("indexHedged failed: %v", err)
		}
		if indexHedged.TotalSACVACapitalMinor >= twoUnhedged.TotalSACVACapitalMinor || indexHedged.TotalSACVACapitalMinor <= 0 {
			t.Fatalf("expected index hedge to materially reduce but not zero CVA charge: unhedged=%d hedged=%d",
				twoUnhedged.TotalSACVACapitalMinor, indexHedged.TotalSACVACapitalMinor)
		}
	})

	t.Run("AllSixRiskClassesDeltaVegaAndPermutationDeterminism", func(t *testing.T) {
		sens := []SACVASensitivity{
			{SensitivityID: "IR-D1", RiskClass: SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD|5Y", Tenor: "5Y", MarginType: "DELTA", SensitivityMinor: 120_000_000},
			{SensitivityID: "IR-D2", RiskClass: SACVARiskClassIR, BucketID: "EUR", RiskFactor: "EUR|10Y", Tenor: "10Y", MarginType: "DELTA", SensitivityMinor: 85_000_000},
			{SensitivityID: "IR-V1", RiskClass: SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD_VOL|5Y", Tenor: "5Y", MarginType: "VEGA", SensitivityMinor: 4_500_000},
			{SensitivityID: "FX-D1", RiskClass: SACVARiskClassFX, BucketID: "EURUSD", RiskFactor: "EURUSD_SPOT", MarginType: "DELTA", SensitivityMinor: 40_000_000},
			{SensitivityID: "FX-V1", RiskClass: SACVARiskClassFX, BucketID: "EURUSD", RiskFactor: "EURUSD_VOL", MarginType: "VEGA", SensitivityMinor: 2_200_000},
			{SensitivityID: "CIG-D1", RiskClass: SACVARiskClassCreditIG, BucketID: "CORP", RiskFactor: "ACME_IG|5Y", CounterpartyID: "ACME", Tenor: "5Y", MarginType: "DELTA", SensitivityMinor: 95_000_000},
			{SensitivityID: "CHY-D1", RiskClass: SACVARiskClassCreditHY, BucketID: "HY_CONS", RiskFactor: "BETA_HY|5Y", CounterpartyID: "BETA", Tenor: "5Y", MarginType: "DELTA", SensitivityMinor: 35_000_000},
			{SensitivityID: "EQ-D1", RiskClass: SACVARiskClassEquity, BucketID: "LARGE_CAP", RiskFactor: "SPX_SPOT", MarginType: "DELTA", SensitivityMinor: 12_000_000},
			{SensitivityID: "EQ-V1", RiskClass: SACVARiskClassEquity, BucketID: "LARGE_CAP", RiskFactor: "SPX_VOL", MarginType: "VEGA", SensitivityMinor: 1_800_000},
			{SensitivityID: "CMD-D1", RiskClass: SACVARiskClassCommodity, BucketID: "OIL", RiskFactor: "BRENT", MarginType: "DELTA", SensitivityMinor: 18_000_000},
		}

		repA, err := ComputeBaselSACVA(SACVAInput{
			PortfolioID:       "MULTI-RC-PORT",
			ReportingCurrency: "USD",
			Sensitivities:     sens,
		})
		if err != nil {
			t.Fatalf("repA failed: %v", err)
		}
		if len(repA.ByRiskClass) != 6 {
			t.Fatalf("expected 6 populated risk classes, got %d", len(repA.ByRiskClass))
		}
		if repA.DeltaSACVACapitalMinor <= 0 || repA.VegaSACVACapitalMinor <= 0 {
			t.Fatalf("expected positive delta (%d) and vega (%d) charges", repA.DeltaSACVACapitalMinor, repA.VegaSACVACapitalMinor)
		}

		// Reverse input order and verify exact bit-for-bit determinism.
		rev := make([]SACVASensitivity, len(sens))
		for i := range sens {
			rev[i] = sens[len(sens)-1-i]
		}
		repB, err := ComputeBaselSACVA(SACVAInput{
			PortfolioID:       "MULTI-RC-PORT",
			ReportingCurrency: "USD",
			Sensitivities:     rev,
		})
		if err != nil {
			t.Fatalf("repB failed: %v", err)
		}
		if repA.TotalSACVACapitalMinor != repB.TotalSACVACapitalMinor ||
			repA.SACVARWAMinor != repB.SACVARWAMinor ||
			repA.AuditHashHex != repB.AuditHashHex {
			t.Fatalf("non-deterministic SA-CVA output: A=(%d,%s) B=(%d,%s)",
				repA.TotalSACVACapitalMinor, repA.AuditHashHex, repB.TotalSACVACapitalMinor, repB.AuditHashHex)
		}
	})

	t.Run("ValidationErrors", func(t *testing.T) {
		if _, err := ComputeBaselSACVA(SACVAInput{ReportingCurrency: "USD"}); !errors.Is(err, ErrInvalidSACVAInput) {
			t.Fatalf("expected ErrInvalidSACVAInput on empty sensitivities, got %v", err)
		}
		if _, err := ComputeBaselSACVA(SACVAInput{
			ReportingCurrency: "USD",
			MultiplierMCVABps: 9_000,
			Sensitivities:     []SACVASensitivity{{RiskClass: SACVARiskClassFX, BucketID: "EURUSD", RiskFactor: "EUR", SensitivityMinor: 1000}},
		}); !errors.Is(err, ErrInvalidSACVAInput) {
			t.Fatalf("expected ErrInvalidSACVAInput on m_CVA < 1.0, got %v", err)
		}
		if _, err := ComputeBaselSACVA(SACVAInput{
			ReportingCurrency: "USD",
			Hedges: []SACVAHedgeInstrument{
				{HedgeID: "DUP", RiskClass: SACVARiskClassFX, BucketID: "EUR", RiskFactor: "EUR", SensitivityMinor: 100},
				{HedgeID: "DUP", RiskClass: SACVARiskClassFX, BucketID: "EUR", RiskFactor: "EUR", SensitivityMinor: 100},
			},
		}); !errors.Is(err, ErrInvalidSACVAInput) {
			t.Fatalf("expected ErrInvalidSACVAInput on duplicate hedge_id, got %v", err)
		}
	})
}

func TestBaselSMAOpRiskTiersAndExactILM(t *testing.T) {
	const centsPerDollar = int64(100)
	const oneBillionUSDMinor = 1_000_000_000 * centsPerDollar

	t.Run("ILDCCapBindingAndBucket1DefaultVsLossEnabled", func(t *testing.T) {
		// II = $500M, IE = $100M -> |II - IE| = $400M
		// IEA = $10B -> 2.25% * IEA = $225M (cap binds!)
		// DI = $25M -> ILDC = $225M + $25M = $250M
		// SC = max($80M, $120M) + max($200M, $90M) = $120M + $200M = $320M
		// FC = |-$150M| + |$80M| = $230M
		// BI = $250M + $320M + $230M = $800M (Bucket 1 <= $1B)
		// BIC = 12% * $800M = $96M
		in := SMAOpRiskInput{
			EntityID:                     "BANK-BUCKET-1",
			ReportingCurrency:            "USD",
			InterestIncomeMinor:          500_000_000 * centsPerDollar,
			InterestExpenseMinor:         100_000_000 * centsPerDollar,
			InterestEarningAssetsMinor:   10_000_000_000 * centsPerDollar,
			DividendIncomeMinor:          25_000_000 * centsPerDollar,
			OtherOperatingIncomeMinor:    80_000_000 * centsPerDollar,
			OtherOperatingExpenseMinor:   120_000_000 * centsPerDollar,
			FeeIncomeMinor:               200_000_000 * centsPerDollar,
			FeeExpenseMinor:              90_000_000 * centsPerDollar,
			NetPnLTradingBookMinor:       -150_000_000 * centsPerDollar,
			NetPnLBankingBookMinor:       80_000_000 * centsPerDollar,
			AvgAnnualHistoricalLossMinor: 10_000_000 * centsPerDollar, // LC = 15 * $10M = $150M > BIC ($96M)
		}

		repDefault, err := ComputeBaselSMAOpRisk(in)
		if err != nil {
			t.Fatalf("ComputeBaselSMAOpRisk Bucket 1 failed: %v", err)
		}
		if repDefault.BusinessIndicatorBucket != 1 {
			t.Fatalf("expected bucket 1, got %d", repDefault.BusinessIndicatorBucket)
		}
		if repDefault.ILDCMinor != 250_000_000*centsPerDollar ||
			repDefault.SCMinor != 320_000_000*centsPerDollar ||
			repDefault.FCMinor != 230_000_000*centsPerDollar ||
			repDefault.BIMinor != 800_000_000*centsPerDollar ||
			repDefault.BICMinor != 96_000_000*centsPerDollar {
			t.Fatalf("unexpected BI/BIC decomposition: %+v", repDefault)
		}
		if !repDefault.Bucket1ILMOneApplied || repDefault.EffectiveILMDecimal != "1.000000" {
			t.Fatalf("expected Bucket 1 ILM=1.000000, got applied=%v eff=%s",
				repDefault.Bucket1ILMOneApplied, repDefault.EffectiveILMDecimal)
		}
		if repDefault.ORCMinor != 96_000_000*centsPerDollar || repDefault.OpRiskRWAMinor != 1_200_000_000*centsPerDollar {
			t.Fatalf("unexpected Bucket 1 ORC/RWA: orc=%d rwa=%d", repDefault.ORCMinor, repDefault.OpRiskRWAMinor)
		}

		// Enable loss multiplier in Bucket 1: since LC ($150M) > BIC ($96M), ILM > 1 and ORC > BIC.
		in.UseLossDataInBucket1 = true
		repWithILM, err := ComputeBaselSMAOpRisk(in)
		if err != nil {
			t.Fatalf("ComputeBaselSMAOpRisk Bucket 1 with ILM failed: %v", err)
		}
		if repWithILM.Bucket1ILMOneApplied || repWithILM.ORCMinor <= repDefault.BICMinor {
			t.Fatalf("expected ORC (%d) > BIC (%d) when LC > BIC and UseLossDataInBucket1=true",
				repWithILM.ORCMinor, repDefault.BICMinor)
		}
	})

	t.Run("Bucket2Bucket3MarginalCoefficientsAndILMFormulaParity", func(t *testing.T) {
		// Bucket 2: BI = $10B -> BIC = 12%*$1B + 15%*$9B = $120M + $1,350M = $1,470M
		// Set AvgAnnualHistoricalLoss = $98M -> LC = 15 * $98M = $1,470M == BIC -> exact ILM = 1.000000!
		b2, err := ComputeBaselSMAOpRisk(SMAOpRiskInput{
			EntityID:                     "BANK-BUCKET-2",
			ReportingCurrency:            "USD",
			InterestIncomeMinor:          5_000_000_000 * centsPerDollar,
			InterestExpenseMinor:         1_000_000_000 * centsPerDollar, // |II-IE| = $4B
			InterestEarningAssetsMinor:   300_000_000_000 * centsPerDollar, // 2.25% * $300B = $6.75B (|II-IE|=$4B binds!)
			FeeIncomeMinor:               4_000_000_000 * centsPerDollar, // SC = $4B
			NetPnLTradingBookMinor:       2_000_000_000 * centsPerDollar, // FC = $2B -> BI = $10B
			AvgAnnualHistoricalLossMinor: 98_000_000 * centsPerDollar,    // LC = $1,470M == BIC
		})
		if err != nil {
			t.Fatalf("Bucket 2 failed: %v", err)
		}
		if b2.BusinessIndicatorBucket != 2 || b2.BIMinor != 10*oneBillionUSDMinor {
			t.Fatalf("expected Bucket 2 BI=$10B, got bucket=%d BI=%d", b2.BusinessIndicatorBucket, b2.BIMinor)
		}
		wantB2BIC := int64(1_470_000_000) * centsPerDollar
		if b2.BICMinor != wantB2BIC || b2.LossComponentMinor != wantB2BIC {
			t.Fatalf("Bucket 2 BIC/LC mismatch: BIC=%d LC=%d want=%d", b2.BICMinor, b2.LossComponentMinor, wantB2BIC)
		}
		if b2.FormulaILMDecimal != "1.000000" || b2.ORCMinor != wantB2BIC {
			t.Fatalf("expected exact ILM=1.000000 and ORC=BIC when LC==BIC, got ILM=%s ORC=%d", b2.FormulaILMDecimal, b2.ORCMinor)
		}

		// Bucket 3: BI = $40B -> BIC = $120M + 15%*$29B ($4,350M) + 18%*$10B ($1,800M) = $6,270M
		// Test across multiple loss ratios against math.Log(math.E - 1 + math.Pow(lc/bic, 0.8)).
		lossCasesMinor := []int64{
			0,                                // LC = 0 -> ILM = ln(e - 1) ≈ 0.541325
			150_000_000 * centsPerDollar,     // LC = $2.25B < BIC
			418_000_000 * centsPerDollar,     // LC = $6.27B == BIC -> ILM = 1.000000
			1_000_000_000 * centsPerDollar,   // LC = $15.0B > BIC
			2_500_000_000 * centsPerDollar,   // LC = $37.5B >> BIC (exercises halving + 8x sqrt reduction)
		}
		wantB3BIC := int64(6_270_000_000) * centsPerDollar

		for _, avgLoss := range lossCasesMinor {
			rep, err := ComputeBaselSMAOpRisk(SMAOpRiskInput{
				EntityID:          "BANK-BUCKET-3",
				ReportingCurrency: "USD",
				ThreeYearFinancials: []SMAAnnualBIFinancials{
					{Year: 2023, InterestIncomeMinor: 20 * oneBillionUSDMinor, InterestEarningAssetsMinor: 1000 * oneBillionUSDMinor, FeeIncomeMinor: 14 * oneBillionUSDMinor, NetPnLTradingBookMinor: 5 * oneBillionUSDMinor},
					{Year: 2024, InterestIncomeMinor: 21 * oneBillionUSDMinor, InterestEarningAssetsMinor: 1000 * oneBillionUSDMinor, FeeIncomeMinor: 15 * oneBillionUSDMinor, NetPnLTradingBookMinor: 4 * oneBillionUSDMinor},
					{Year: 2025, InterestIncomeMinor: 22 * oneBillionUSDMinor, InterestEarningAssetsMinor: 1000 * oneBillionUSDMinor, FeeIncomeMinor: 16 * oneBillionUSDMinor, NetPnLTradingBookMinor: 3 * oneBillionUSDMinor},
				},
				AvgAnnualHistoricalLossMinor: avgLoss,
			})
			if err != nil {
				t.Fatalf("Bucket 3 loss=%d failed: %v", avgLoss, err)
			}
			if rep.BusinessIndicatorBucket != 3 || rep.BIMinor != 40*oneBillionUSDMinor || rep.BICMinor != wantB3BIC {
				t.Fatalf("Bucket 3 BI/BIC mismatch: bucket=%d BI=%d BIC=%d", rep.BusinessIndicatorBucket, rep.BIMinor, rep.BICMinor)
			}

			gotILM, err := strconv.ParseFloat(rep.FormulaILMDecimal, 64)
			if err != nil {
				t.Fatalf("parse FormulaILMDecimal %q: %v", rep.FormulaILMDecimal, err)
			}
			lcFloat := float64(15 * avgLoss)
			bicFloat := float64(wantB3BIC)
			var wantILM float64
			if lcFloat == 0 {
				wantILM = math.Log(math.E - 1.0)
			} else {
				wantILM = math.Log(math.E - 1.0 + math.Pow(lcFloat/bicFloat, 0.8))
			}
			if math.Abs(gotILM-wantILM) > 1.5e-6 {
				t.Fatalf("ILM mismatch for avgLoss=%d: got %.6f, want %.6f", avgLoss, gotILM, wantILM)
			}
		}
	})

	t.Run("ZeroDecimalJPYAndValidationErrors", func(t *testing.T) {
		jpyRep, err := ComputeBaselSMAOpRisk(SMAOpRiskInput{
			ReportingCurrency:           "JPY",
			FeeIncomeMinor:              2_000_000_000, // 2B JPY
			Tier1ThresholdMinorOverride: 1_000_000_000,
			Tier2ThresholdMinorOverride: 30_000_000_000,
			AnnualHistoricalLossesMinor: []int64{10_000_000, 20_000_000, 30_000_000}, // avg = 20M, LC = 300M
		})
		if err != nil {
			t.Fatalf("JPY SMAOpRisk failed: %v", err)
		}
		if jpyRep.BusinessIndicatorBucket != 2 || jpyRep.LossComponentMinor != 300_000_000 {
			t.Fatalf("unexpected JPY report: %+v", jpyRep)
		}

		if _, err := ComputeBaselSMAOpRisk(SMAOpRiskInput{
			ReportingCurrency:   "USD",
			InterestIncomeMinor: -1,
		}); !errors.Is(err, ErrInvalidSMAOpRiskInput) {
			t.Fatalf("expected ErrInvalidSMAOpRiskInput on negative II, got %v", err)
		}
	})
}

func TestCamt053V10CodecAndThreeWayReconciliation(t *testing.T) {
	baseTime := time.Date(2026, 11, 15, 17, 0, 0, 0, time.UTC)
	fromTime := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	toTime := time.Date(2026, 11, 15, 23, 59, 59, 0, time.UTC)

	t.Run("XMLRoundTripConservationAndMultiCurrencyScales", func(t *testing.T) {
		uetr1 := DeterministicUETR("camt053v10-test-1")
		uetr2 := DeterministicUETR("camt053v10-test-2")
		itav := int64(145_000_00)

		stmt, err := BuildCamt053V10Statement(Camt053V10StatementSpec{
			MessageID:                   "MSG-CAMT053V10-001",
			CreationDateTime:            baseTime,
			StatementID:                 "STMT-20261115-USD",
			ElectronicSeqNumber:         42,
			AccountIBAN:                 "DE89370400440532013000",
			AccountName:                 "RawGo USD Nostro Clearing",
			Currency:                    "USD",
			ServicerBIC:                 "CHASUS33XXX",
			FromDateTime:                fromTime,
			ToDateTime:                  toTime,
			StatementDate:               baseTime,
			OpeningBalanceSignedMinor:   100_000_00,
			InterimAvailableSignedMinor: &itav,
			Entries: []Camt053V10Entry{
				{
					EntryRef:         "NTRY-CR-01",
					AmountMinor:      75_000_00,
					CreditDebitInd:   "CRDT",
					Status:           "BOOK",
					BookingDate:      baseTime.Add(-4 * time.Hour),
					ValueDate:        baseTime.Add(-4 * time.Hour),
					BankTxCode:       "PMNT-RCDT-ESCT",
					EndToEndID:       "E2E-INBOUND-001",
					UETR:             uetr1,
					DebtorName:       "Global Corp",
					DebtorAgentBIC:   "DEUTDEFFXXX",
					CreditorAgentBIC: "CHASUS33XXX",
					RemittanceInfo:   "Settlement Tranche A",
				},
				{
					EntryRef:       "NTRY-DB-02",
					AmountMinor:    25_000_00,
					CreditDebitInd: "DBIT",
					Status:         "BOOK",
					BookingDate:    baseTime.Add(-2 * time.Hour),
					ValueDate:      baseTime.Add(-2 * time.Hour),
					BankTxCode:     "PMNT-ICDT-ESCT",
					EndToEndID:     "E2E-OUTBOUND-002",
					UETR:           uetr2,
				},
				{
					EntryRef:       "NTRY-PDNG-03",
					AmountMinor:    9_999_00,
					CreditDebitInd: "DBIT",
					Status:         "PDNG", // excluded from OPBD -> CLBD booked conservation
					BookingDate:    baseTime.Add(-1 * time.Hour),
					ValueDate:      baseTime.Add(-1 * time.Hour),
					BankTxCode:     "PMNT-ICDT-ESCT",
					EndToEndID:     "E2E-PENDING-003",
				},
			},
		})
		if err != nil {
			t.Fatalf("BuildCamt053V10Statement failed: %v", err)
		}
		if !stmt.ConservationVerified || stmt.ClosingBalance.SignedAmountMinor != 150_000_00 {
			t.Fatalf("unexpected closing balance: %+v", stmt.ClosingBalance)
		}
		if stmt.InterimAvailableBalance == nil || stmt.InterimAvailableBalance.SignedAmountMinor != itav {
			t.Fatalf("expected ITAV=%d, got %+v", itav, stmt.InterimAvailableBalance)
		}

		rawXML, err := MarshalCamt053V10XML(stmt)
		if err != nil {
			t.Fatalf("MarshalCamt053V10XML failed: %v", err)
		}
		if !bytes.Contains(rawXML, []byte(ISO20022Camt053V10Namespace)) {
			t.Fatalf("expected camt.053.001.10 namespace in XML")
		}

		// Tamper CLBD by 1 cent and confirm strict conservation rejection.
		tampered := bytes.Replace(rawXML, []byte("150000.00"), []byte("150000.01"), 1)
		if _, err := ParseCamt053V10XML(tampered); !errors.Is(err, ErrInvalidCamt053V10) {
			t.Fatalf("expected ErrInvalidCamt053V10 on 1-cent CLBD tamper, got %v", err)
		}

		// Wrong namespace (v08) must be rejected by ParseCamt053V10XML.
		wrongNS := bytes.Replace(rawXML, []byte(ISO20022Camt053V10Namespace), []byte("urn:iso:std:iso:20022:tech:xsd:camt.053.001.08"), 1)
		if _, err := ParseCamt053V10XML(wrongNS); !errors.Is(err, ErrInvalidCamt053V10) {
			t.Fatalf("expected ErrInvalidCamt053V10 on v08 namespace, got %v", err)
		}

		// Overdraft DBIT balances in KWD (3 decimals) and JPY (0 decimals).
		kwdStmt, err := BuildCamt053V10Statement(Camt053V10StatementSpec{
			MessageID:                 "MSG-KWD-01",
			CreationDateTime:          baseTime,
			StatementID:               "STMT-KWD-01",
			AccountOtherID:            "NOSTRO-KWD-001",
			Currency:                  "KWD",
			OpeningBalanceSignedMinor: -10_500, // -10.500 KWD DBIT overdraft
			Entries: []Camt053V10Entry{
				{EntryRef: "KWD-1", AmountMinor: 25_250, CreditDebitInd: "CRDT", BankTxCode: "PMNT-RCDT-ESCT"},
			},
		})
		if err != nil {
			t.Fatalf("KWD BuildCamt053V10Statement failed: %v", err)
		}
		if kwdStmt.OpeningBalance.CreditDebitInd != "DBIT" || kwdStmt.ClosingBalance.SignedAmountMinor != 14_750 {
			t.Fatalf("unexpected KWD balances: op=%+v cl=%+v", kwdStmt.OpeningBalance, kwdStmt.ClosingBalance)
		}
	})

	t.Run("CleanThreeWayReconciliationWithDurableFileJournalAndReplay", func(t *testing.T) {
		jrnlPath := filepath.Join(t.TempDir(), "camt053v10_threeway.jrnl")
		jrnl, err := OpenFileJournal(jrnlPath)
		if err != nil {
			t.Fatalf("OpenFileJournal: %v", err)
		}
		defer func() { _ = jrnl.Close() }()

		eng := NewEngine()
		eng.AttachJournal(jrnl)
		if err := eng.RegisterAccount(AccountSpec{ID: "cash:bank:usd", Name: "USD Operating Bank", Type: AccountAsset, Currency: "USD"}); err != nil {
			t.Fatalf("RegisterAccount cash: %v", err)
		}
		if err := eng.RegisterAccount(AccountSpec{ID: "equity:capital:usd", Name: "Treasury Capital", Type: AccountEquity, Currency: "USD"}); err != nil {
			t.Fatalf("RegisterAccount equity: %v", err)
		}
		if err := eng.RegisterAccount(AccountSpec{ID: "ap:clearing:usd", Name: "Clearing Payable", Type: AccountLiability, Currency: "USD"}); err != nil {
			t.Fatalf("RegisterAccount ap: %v", err)
		}

		// Prior-day opening seed ($500,000.00 before fromTime).
		if _, err := eng.CommitTransaction(Transaction{
			TxID:        "TX-OPEN-SEED",
			Description: "Prior EOD balance",
			Timestamp:   fromTime.Add(-2 * time.Hour),
			Postings: []Posting{
				{AccountID: "cash:bank:usd", Type: EntryDebit, AmountCents: 500_000_00, Currency: "USD"},
				{AccountID: "equity:capital:usd", Type: EntryCredit, AmountCents: 500_000_00, Currency: "USD"},
			},
		}); err != nil {
			t.Fatalf("CommitTransaction seed: %v", err)
		}

		uetrIn := DeterministicUETR("3way-clean-in-1")
		uetrOut := DeterministicUETR("3way-clean-out-2")

		// Intraday inbound wire (+$125,000.00) matched via UETR.
		if _, err := eng.CommitTransaction(Transaction{
			TxID:        "TX-IN-1",
			ExternalRef: uetrIn,
			Description: "Inbound wire",
			Timestamp:   fromTime.Add(9 * time.Hour),
			Postings: []Posting{
				{AccountID: "cash:bank:usd", Type: EntryDebit, AmountCents: 125_000_00, Currency: "USD"},
				{AccountID: "ap:clearing:usd", Type: EntryCredit, AmountCents: 125_000_00, Currency: "USD"},
			},
		}); err != nil {
			t.Fatalf("CommitTransaction TX-IN-1: %v", err)
		}

		// Intraday outbound wire (-$40,000.00) matched via EndToEndID.
		if _, err := eng.CommitTransaction(Transaction{
			TxID:        "TX-OUT-2",
			ExternalRef: "E2E-WIRE-OUT-2",
			Description: "Outbound supplier settlement",
			Timestamp:   fromTime.Add(14 * time.Hour),
			Postings: []Posting{
				{AccountID: "ap:clearing:usd", Type: EntryDebit, AmountCents: 40_000_00, Currency: "USD"},
				{AccountID: "cash:bank:usd", Type: EntryCredit, AmountCents: 40_000_00, Currency: "USD"},
			},
		}); err != nil {
			t.Fatalf("CommitTransaction TX-OUT-2: %v", err)
		}

		stmt, err := BuildCamt053V10Statement(Camt053V10StatementSpec{
			MessageID:                 "MSG-3WAY-CLEAN",
			CreationDateTime:          baseTime,
			StatementID:               "STMT-3WAY-CLEAN",
			AccountIBAN:               "DE89370400440532013000",
			Currency:                  "USD",
			ServicerBIC:               "CHASUS33XXX",
			FromDateTime:              fromTime,
			ToDateTime:                toTime,
			OpeningBalanceSignedMinor: 500_000_00,
			Entries: []Camt053V10Entry{
				{
					EntryRef:       "EXT-1",
					AmountMinor:    125_000_00,
					CreditDebitInd: "CRDT",
					Status:         "BOOK",
					BookingDate:    fromTime.Add(9 * time.Hour),
					ValueDate:      fromTime.Add(9 * time.Hour),
					UETR:           uetrIn,
					EndToEndID:     "E2E-WIRE-IN-1",
				},
				{
					EntryRef:       "EXT-2",
					AmountMinor:    40_000_00,
					CreditDebitInd: "DBIT",
					Status:         "BOOK",
					BookingDate:    fromTime.Add(14 * time.Hour),
					ValueDate:      fromTime.Add(14 * time.Hour),
					UETR:           uetrOut,
					EndToEndID:     "E2E-WIRE-OUT-2",
				},
				{
					EntryRef:       "EXT-PDNG-3",
					AmountMinor:    5_000_00,
					CreditDebitInd: "DBIT",
					Status:         "PDNG",
					BookingDate:    fromTime.Add(16 * time.Hour),
					ValueDate:      fromTime.Add(16 * time.Hour),
				},
			},
		})
		if err != nil {
			t.Fatalf("BuildCamt053V10Statement: %v", err)
		}
		rawXML, err := MarshalCamt053V10XML(stmt)
		if err != nil {
			t.Fatalf("MarshalCamt053V10XML: %v", err)
		}

		rep, err := ReconcileCamt053V10Statement(Camt053V10ReconcileRequest{
			Engine:    eng,
			AccountID: "cash:bank:usd",
			RawXML:    rawXML,
		})
		if err != nil {
			t.Fatalf("ReconcileCamt053V10Statement: %v", err)
		}
		if !rep.ThreeWayReconciled || !rep.JournalAttached || !rep.JournalVerified || !rep.ClosingBalanceParityOK || !rep.ReconciliationBridgeZeroOK {
			t.Fatalf("expected clean 3-way reconciliation, got %+v", rep)
		}
		if len(rep.Matched) != 2 || len(rep.UnmatchedExternal) != 0 || len(rep.UnmatchedInternal) != 0 || len(rep.AmountMismatch) != 0 || rep.IgnoredPendingCount != 1 {
			t.Fatalf("unexpected item counts: matched=%d ue=%d ui=%d mm=%d pdng=%d",
				len(rep.Matched), len(rep.UnmatchedExternal), len(rep.UnmatchedInternal), len(rep.AmountMismatch), rep.IgnoredPendingCount)
		}

		// Also verify Journal-only reconciliation (Engine == nil) directly from durable frames!
		repJournalOnly, err := ReconcileCamt053V10Statement(Camt053V10ReconcileRequest{
			Journal:   jrnl,
			AccountID: "cash:bank:usd",
			RawXML:    rawXML,
		})
		if err != nil {
			t.Fatalf("Journal-only ReconcileCamt053V10Statement: %v", err)
		}
		if !repJournalOnly.ThreeWayReconciled || repJournalOnly.AuditHashHex != rep.AuditHashHex {
			t.Fatalf("journal-only parity mismatch: %+v vs %+v", repJournalOnly, rep)
		}
	})

	t.Run("MixedBreakClassificationMatchedUnmatchedExternalInternalAndAmountMismatch", func(t *testing.T) {
		eng := NewEngine()
		_ = eng.RegisterAccount(AccountSpec{ID: "cash:bank:usd", Name: "USD Bank", Type: AccountAsset, Currency: "USD"})
		_ = eng.RegisterAccount(AccountSpec{ID: "ap:clearing:usd", Name: "Clearing", Type: AccountLiability, Currency: "USD"})

		uetrMatch := DeterministicUETR("break-matched-1")
		uetrMismatch := DeterministicUETR("break-mismatch-2")

		// 1. Exact match (+$50,000.00)
		_, _ = eng.CommitTransaction(Transaction{
			TxID: "TX-M1", ExternalRef: uetrMatch, Timestamp: fromTime.Add(10 * time.Hour),
			Postings: []Posting{
				{AccountID: "cash:bank:usd", Type: EntryDebit, AmountCents: 50_000_00, Currency: "USD"},
				{AccountID: "ap:clearing:usd", Type: EntryCredit, AmountCents: 50_000_00, Currency: "USD"},
			},
		})
		// 2. Amount mismatch: internal +$30,000.00 vs external +$29,975.00 ($25 correspondent fee deducted)
		_, _ = eng.CommitTransaction(Transaction{
			TxID: "TX-MM2", ExternalRef: uetrMismatch, Timestamp: fromTime.Add(11 * time.Hour),
			Postings: []Posting{
				{AccountID: "cash:bank:usd", Type: EntryDebit, AmountCents: 30_000_00, Currency: "USD"},
				{AccountID: "ap:clearing:usd", Type: EntryCredit, AmountCents: 30_000_00, Currency: "USD"},
			},
		})
		// 3. UnmatchedInternal: outbound wire in transit (-$12,000.00) not yet on bank statement
		_, _ = eng.CommitTransaction(Transaction{
			TxID: "TX-UI3", ExternalRef: "E2E-IN-TRANSIT-3", Timestamp: fromTime.Add(15 * time.Hour),
			Postings: []Posting{
				{AccountID: "ap:clearing:usd", Type: EntryDebit, AmountCents: 12_000_00, Currency: "USD"},
				{AccountID: "cash:bank:usd", Type: EntryCredit, AmountCents: 12_000_00, Currency: "USD"},
			},
		})

		stmt, err := BuildCamt053V10Statement(Camt053V10StatementSpec{
			MessageID:                 "MSG-BREAKS",
			CreationDateTime:          baseTime,
			StatementID:               "STMT-BREAKS",
			AccountOtherID:            "NOSTRO-USD-MAIN",
			Currency:                  "USD",
			FromDateTime:              fromTime,
			ToDateTime:                toTime,
			OpeningBalanceSignedMinor: 0,
			Entries: []Camt053V10Entry{
				{EntryRef: "EXT-M1", AmountMinor: 50_000_00, CreditDebitInd: "CRDT", BookingDate: fromTime.Add(10 * time.Hour), UETR: uetrMatch},
				{EntryRef: "EXT-MM2", AmountMinor: 29_975_00, CreditDebitInd: "CRDT", BookingDate: fromTime.Add(11 * time.Hour), UETR: uetrMismatch},
				// 4. UnmatchedExternal: bank service fee (-$150.00) not yet booked internally
				{EntryRef: "EXT-UE4", AmountMinor: 150_00, CreditDebitInd: "DBIT", BookingDate: fromTime.Add(16 * time.Hour), BankTxCode: "CHRG-SERV-MNTH", EndToEndID: "BANK-FEE-NOV"},
			},
		})
		if err != nil {
			t.Fatalf("BuildCamt053V10Statement breaks: %v", err)
		}

		rep, err := ReconcileCamt053V10Statement(Camt053V10ReconcileRequest{
			Engine:    eng,
			AccountID: "cash:bank:usd",
			Statement: stmt,
		})
		if err != nil {
			t.Fatalf("ReconcileCamt053V10Statement breaks: %v", err)
		}
		if rep.ThreeWayReconciled {
			t.Fatalf("expected ThreeWayReconciled=false on breaks")
		}
		if !rep.ReconciliationBridgeZeroOK || !rep.ClosingBalanceParityOK {
			t.Fatalf("expected exact accounting bridge identity even with breaks: bridge=%v parity=%v",
				rep.ReconciliationBridgeZeroOK, rep.ClosingBalanceParityOK)
		}
		if len(rep.Matched) != 1 || len(rep.UnmatchedExternal) != 1 || len(rep.UnmatchedInternal) != 1 || len(rep.AmountMismatch) != 1 {
			t.Fatalf("expected 1 of each category, got matched=%d ue=%d ui=%d mm=%d",
				len(rep.Matched), len(rep.UnmatchedExternal), len(rep.UnmatchedInternal), len(rep.AmountMismatch))
		}
		if rep.AmountMismatch[0].DifferenceMinor != 25_00 || !strings.EqualFold(rep.AmountMismatch[0].Status, Camt053V10StatusAmountMismatch) {
			t.Fatalf("unexpected AmountMismatch detail: %+v", rep.AmountMismatch[0])
		}
	})
}

func BenchmarkComputeBaselSACVA(b *testing.B) {
	in := SACVAInput{
		PortfolioID:       "BENCH-SACVA",
		ReportingCurrency: "USD",
		Sensitivities: []SACVASensitivity{
			{SensitivityID: "S1", RiskClass: SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD|2Y", Tenor: "2Y", MarginType: "DELTA", SensitivityMinor: 90_000_000},
			{SensitivityID: "S2", RiskClass: SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD|5Y", Tenor: "5Y", MarginType: "DELTA", SensitivityMinor: 140_000_000},
			{SensitivityID: "S3", RiskClass: SACVARiskClassIR, BucketID: "EUR", RiskFactor: "EUR|10Y", Tenor: "10Y", MarginType: "DELTA", SensitivityMinor: 110_000_000},
			{SensitivityID: "S4", RiskClass: SACVARiskClassFX, BucketID: "EURUSD", RiskFactor: "EURUSD", MarginType: "DELTA", SensitivityMinor: 55_000_000},
			{SensitivityID: "S5", RiskClass: SACVARiskClassCreditIG, BucketID: "FIN", CounterpartyID: "BANK_A", RiskFactor: "BANK_A|5Y", Tenor: "5Y", MarginType: "DELTA", SensitivityMinor: 180_000_000},
			{SensitivityID: "S6", RiskClass: SACVARiskClassCreditIG, BucketID: "FIN", CounterpartyID: "BANK_B", RiskFactor: "BANK_B|5Y", Tenor: "5Y", MarginType: "DELTA", SensitivityMinor: 130_000_000},
			{SensitivityID: "S7", RiskClass: SACVARiskClassCreditHY, BucketID: "CORP", CounterpartyID: "HY_C", RiskFactor: "HY_C|5Y", Tenor: "5Y", MarginType: "DELTA", SensitivityMinor: 45_000_000},
			{SensitivityID: "S8", RiskClass: SACVARiskClassEquity, BucketID: "LARGE_CAP", RiskFactor: "SPX", MarginType: "VEGA", SensitivityMinor: 6_000_000},
			{SensitivityID: "S9", RiskClass: SACVARiskClassCommodity, BucketID: "OIL", RiskFactor: "BRENT", MarginType: "DELTA", SensitivityMinor: 22_000_000},
		},
		Hedges: []SACVAHedgeInstrument{
			{HedgeID: "H1", HedgeType: "SINGLE_NAME", ProxyRelation: "AFFILIATE", RiskClass: SACVARiskClassCreditIG, BucketID: "FIN", CounterpartyID: "BANK_A", RiskFactor: "BANK_A|5Y", Tenor: "5Y", SensitivityMinor: 120_000_000},
			{HedgeID: "H2", HedgeType: "INDEX", RiskClass: SACVARiskClassCreditIG, BucketID: "FIN", SensitivityMinor: 350_000_000},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := ComputeBaselSACVA(in)
		if err != nil || rep.TotalSACVACapitalMinor <= 0 {
			b.Fatalf("ComputeBaselSACVA bench failed: %v", err)
		}
	}
}

func BenchmarkComputeBaselSMAOpRisk(b *testing.B) {
	const c = int64(100)
	in := SMAOpRiskInput{
		EntityID:                     "BENCH-SMA-GSIB",
		ReportingCurrency:            "USD",
		InterestIncomeMinor:          28_000_000_000 * c,
		InterestExpenseMinor:         14_000_000_000 * c,
		InterestEarningAssetsMinor:   520_000_000_000 * c,
		DividendIncomeMinor:          650_000_000 * c,
		OtherOperatingIncomeMinor:    2_400_000_000 * c,
		OtherOperatingExpenseMinor:   3_100_000_000 * c,
		FeeIncomeMinor:               12_800_000_000 * c,
		FeeExpenseMinor:              4_200_000_000 * c,
		NetPnLTradingBookMinor:       4_900_000_000 * c,
		NetPnLBankingBookMinor:       -1_350_000_000 * c,
		AvgAnnualHistoricalLossMinor: 540_000_000 * c,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := ComputeBaselSMAOpRisk(in)
		if err != nil || rep.ORCMinor <= 0 {
			b.Fatalf("ComputeBaselSMAOpRisk bench failed: %v", err)
		}
	}
}
