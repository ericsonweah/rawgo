package ledger

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMAR22DefaultRiskChargeWeightsSeniorityNettingAndBuckets(t *testing.T) {
	if Version != "v0.13.0" {
		t.Fatalf("Version = %q, want v0.13.0", Version)
	}

	t.Run("Table2RiskWeightsSeniorityLGDsAndMaturityClamping", func(t *testing.T) {
		// Verify all MAR22.24 credit ratings and seniority LGDs + <1Y maturity clamping [0.25, 1.0].
		cases := []struct {
			rating   FRTBDRCCreditRating
			sen      FRTBDRCSeniority
			notional int64
			mv       int64
			matYrs   float64
			wantDRC  int64
		}{
			// AAA (0.5%) COVERED_BOND (LGD=25%), $4,000,000 par, M=3.0 -> clamped 1.0 => JTD=$1,000,000 => DRC=$5,000
			{FRTBRatingAAA, FRTBDRCSeniorityCoveredBond, 4_000_000_00, 0, 3.0, 5_000_00},
			// AA (2.0%) SENIOR (LGD=75%), $2,000,000 par, M=0.5 => JTD=0.5*$1,500,000=$750,000 => DRC=$15,000
			{FRTBRatingAA, FRTBDRCSenioritySenior, 2_000_000_00, 0, 0.5, 15_000_00},
			// A (3.0%) SUBORDINATED (LGD=75%), $2,000,000 par, M=1.0 => JTD=$1,500,000 => DRC=$45,000
			{FRTBRatingA, FRTBDRCSenioritySubordinated, 2_000_000_00, 0, 1.0, 45_000_00},
			// BBB (6.0%) NON_SENIOR (LGD=75%), $2,000,000 par, M=1.0 => JTD=$1,500,000 => DRC=$90,000
			{FRTBRatingBBB, FRTBDRCSeniorityNonSenior, 2_000_000_00, 0, 0, 90_000_00},
			// BB (15.0%) EQUITY (LGD=100%), MV=$1,000,000, M=0.10 -> clamped to 0.25 => JTD=$250,000 => DRC=$37,500
			{FRTBRatingBB, FRTBDRCSeniorityEquity, 1_000_000_00, 1_000_000_00, 0.10, 37_500_00},
			// B (30.0%) SENIOR (LGD=75%), $1,000,000 par, M=1.0 => JTD=$750,000 => DRC=$225,000
			{FRTBRatingB, FRTBDRCSenioritySenior, 1_000_000_00, 0, 1.0, 225_000_00},
			// CCC (50.0%) SENIOR (LGD=75%), $1,000,000 par, M=1.0 => JTD=$750,000 => DRC=$375,000
			{FRTBRatingCCC, FRTBDRCSenioritySenior, 1_000_000_00, 0, 1.0, 375_000_00},
			// UNRATED (15.0%) SENIOR (LGD=75%), $1,000,000 par, M=1.0 => JTD=$750,000 => DRC=$112,500
			{FRTBRatingUnrated, FRTBDRCSenioritySenior, 1_000_000_00, 0, 1.0, 112_500_00},
			// DEFAULTED (100.0%) EQUITY (LGD=100%), MV=$500,000, M=1.0 => JTD=$500,000 => DRC=$500,000
			{FRTBRatingDefaulted, FRTBDRCSeniorityEquity, 500_000_00, 500_000_00, 1.0, 500_000_00},
		}

		for _, tc := range cases {
			res, err := ComputeFRTBDefaultRiskCharge(FRTBDRCPortfolio{
				PortfolioID:       "PORT-SINGLE-" + string(tc.rating),
				ReportingCurrency: "USD",
				Positions: []FRTBDRCPosition{{
					PositionID:       "POS-1",
					ObligorID:        "OBLIGOR_" + string(tc.rating),
					Bucket:           FRTBDRCBucketCorporate,
					CreditRating:     tc.rating,
					Seniority:        tc.sen,
					Direction:        FRTBDRCLong,
					NotionalMinor:    tc.notional,
					MarketValueMinor: tc.mv,
					MaturityYears:    tc.matYrs,
				}},
			})
			if err != nil {
				t.Fatalf("ComputeFRTBDefaultRiskCharge(%s/%s) failed: %v", tc.rating, tc.sen, err)
			}
			if res.TotalDRCMinor != tc.wantDRC {
				t.Fatalf("rating=%s seniority=%s TotalDRCMinor=%d, want %d", tc.rating, tc.sen, res.TotalDRCMinor, tc.wantDRC)
			}
		}
	})

	t.Run("SeniorityHierarchyIntraObligorNetting", func(t *testing.T) {
		// Case 1: Senior short CANNOT offset Equity long on the same obligor!
		// ACME_CORP (BBB = 6%):
		//   - Long EQUITY $1,000,000 -> GrossLongJTD = +$1,000,000
		//   - Short SENIOR $2,000,000 par -> GrossShortJTD = -75% * $2,000,000 = -$1,500,000
		// Because rank(SENIOR)=2 > rank(EQUITY)=0, zero intra-obligor offset occurs:
		//   NetLongJTD = $1,000,000, NetShortJTD = -$1,500,000.
		//   WtS = 1.0M / (1.0M + 1.5M) = 0.400000
		//   DRC = 6% * $1,000,000 - 0.40 * (6% * $1,500,000) = $60,000 - $36,000 = $24,000.00.
		noOffsetRes, err := ComputeFRTBDefaultRiskCharge(FRTBDRCPortfolio{
			PortfolioID:       "DRC-SENIOR-SHORT-VS-EQUITY-LONG",
			ReportingCurrency: "USD",
			Positions: []FRTBDRCPosition{
				{
					PositionID:       "ACME-EQ-LONG",
					ObligorID:        "ACME_CORP",
					Bucket:           FRTBDRCBucketCorporate,
					CreditRating:     FRTBRatingBBB,
					Seniority:        FRTBDRCSeniorityEquity,
					Direction:        FRTBDRCLong,
					NotionalMinor:    1_000_000_00,
					MarketValueMinor: 1_000_000_00,
					MaturityYears:    1.0,
				},
				{
					PositionID:    "ACME-SEN-SHORT",
					ObligorID:     "ACME_CORP",
					Bucket:        FRTBDRCBucketCorporate,
					CreditRating:  FRTBRatingBBB,
					Seniority:     FRTBDRCSenioritySenior,
					Direction:     FRTBDRCShort,
					NotionalMinor: 2_000_000_00,
					MaturityYears: 1.0,
				},
			},
		})
		if err != nil {
			t.Fatalf("ComputeFRTBDefaultRiskCharge(noOffset) failed: %v", err)
		}
		corpBkt := noOffsetRes.ByBucket[FRTBDRCBucketCorporate]
		if len(corpBkt.Obligors) != 1 {
			t.Fatalf("expected 1 obligor breakdown, got %d", len(corpBkt.Obligors))
		}
		ob := corpBkt.Obligors[0]
		if ob.NetLongJTDMinor != 1_000_000_00 || ob.NetShortJTDMinor != -1_500_000_00 {
			t.Fatalf("unexpected intra-obligor netting: NetLong=%d NetShort=%d, want +100000000 and -150000000",
				ob.NetLongJTDMinor, ob.NetShortJTDMinor)
		}
		if corpBkt.HedgeBenefitRatioDecimal != "0.400000" {
			t.Fatalf("WtS = %q, want 0.400000", corpBkt.HedgeBenefitRatioDecimal)
		}
		if noOffsetRes.TotalDRCMinor != 24_000_00 {
			t.Fatalf("TotalDRCMinor = %d, want 2400000 ($24,000.00)", noOffsetRes.TotalDRCMinor)
		}

		// Case 2: Equity short + Subordinated short DO offset Senior & Covered-Bond longs on the same obligor!
		// BETA_CORP (BBB = 6%):
		//   - Long SENIOR $2,000,000 par -> GrossLongJTD = +$1,500,000
		//   - Short EQUITY $600,000 -> GrossShortJTD = -$600,000
		//   - Short SUBORDINATED $1,200,000 par -> GrossShortJTD = -$900,000
		// Total junior short (-$1,500,000) completely offsets senior long (+$1,500,000) -> NetLong=0, NetShort=0, DRC=0!
		fullOffsetRes, err := ComputeFRTBDefaultRiskCharge(FRTBDRCPortfolio{
			PortfolioID:       "DRC-JUNIOR-SHORT-OFFSETS-SENIOR-LONG",
			ReportingCurrency: "USD",
			Positions: []FRTBDRCPosition{
				{
					PositionID:    "BETA-SEN-LONG",
					ObligorID:     "BETA_CORP",
					Bucket:        FRTBDRCBucketCorporate,
					CreditRating:  FRTBRatingBBB,
					Seniority:     FRTBDRCSenioritySenior,
					Direction:     FRTBDRCLong,
					NotionalMinor: 2_000_000_00,
					MaturityYears: 1.0,
				},
				{
					PositionID:       "BETA-EQ-SHORT",
					ObligorID:        "BETA_CORP",
					Bucket:           FRTBDRCBucketCorporate,
					CreditRating:     FRTBRatingBBB,
					Seniority:        FRTBDRCSeniorityEquity,
					Direction:        FRTBDRCShort,
					NotionalMinor:    600_000_00,
					MarketValueMinor: 600_000_00,
					MaturityYears:    1.0,
				},
				{
					PositionID:    "BETA-SUB-SHORT",
					ObligorID:     "BETA_CORP",
					Bucket:        FRTBDRCBucketCorporate,
					CreditRating:  FRTBRatingBBB,
					Seniority:     FRTBDRCSenioritySubordinated,
					Direction:     FRTBDRCShort,
					NotionalMinor: 1_200_000_00,
					MaturityYears: 1.0,
				},
			},
		})
		if err != nil {
			t.Fatalf("ComputeFRTBDefaultRiskCharge(fullOffset) failed: %v", err)
		}
		if fullOffsetRes.TotalDRCMinor != 0 {
			t.Fatalf("TotalDRCMinor = %d, want 0 after full junior-short vs senior-long offset", fullOffsetRes.TotalDRCMinor)
		}
	})

	t.Run("MultiBucketFloorZeroAndOrderInvariance", func(t *testing.T) {
		positions := []FRTBDRCPosition{
			// CORPORATE bucket:
			//   - CORP_IG (A = 3%): Equity Long $10M -> WeightedLong = $300k
			//   - CORP_HY (CCC = 50%): Equity Short $10M -> WeightedShort = $5,000k
			//   WtS = 0.5 => Raw = $300k - 0.5 * $5,000k = -$2,200k => floored at $0!
			{
				PositionID:       "CORP-IG-LONG",
				ObligorID:        "CORP_IG",
				Bucket:           FRTBDRCBucketCorporate,
				CreditRating:     FRTBRatingA,
				Seniority:        FRTBDRCSeniorityEquity,
				Direction:        FRTBDRCLong,
				NotionalMinor:    10_000_000_00,
				MarketValueMinor: 10_000_000_00,
			},
			{
				PositionID:       "CORP-HY-SHORT",
				ObligorID:        "CORP_HY",
				Bucket:           FRTBDRCBucketCorporate,
				CreditRating:     FRTBRatingCCC,
				Seniority:        FRTBDRCSeniorityEquity,
				Direction:        FRTBDRCShort,
				NotionalMinor:    10_000_000_00,
				MarketValueMinor: 10_000_000_00,
			},
			// SOVEREIGN bucket:
			//   - US_TREASURY (ZeroRiskWeightDomesticSovereign=true): Senior Long $4M par -> NetLong = $3M, RW = 0 -> WLong = $0
			//   - SOV_ALPHA (BBB = 6%): Senior Long $8M par -> NetLong = $6M, WLong = $360k
			//   - SOV_BETA (AA = 2%): Senior Short $4M par -> NetShort = -$3M, WShort = $60k
			//   SumNetLong = $9M, SumAbsNetShort = $3M => WtS = 9 / 12 = 0.750000
			//   Sovereign DRC = $360,000 - 0.75 * $60,000 = $315,000.00!
			{
				PositionID:                      "UST-DOMESTIC",
				ObligorID:                       "US_TREASURY",
				Bucket:                          FRTBDRCBucketSovereign,
				CreditRating:                    FRTBRatingAAA,
				Seniority:                       FRTBDRCSenioritySenior,
				Direction:                       FRTBDRCLong,
				NotionalMinor:                   4_000_000_00,
				ZeroRiskWeightDomesticSovereign: true,
			},
			{
				PositionID:    "SOV-ALPHA-LONG",
				ObligorID:     "SOV_ALPHA",
				Bucket:        FRTBDRCBucketSovereign,
				CreditRating:  FRTBRatingBBB,
				Seniority:     FRTBDRCSenioritySenior,
				Direction:     FRTBDRCLong,
				NotionalMinor: 8_000_000_00,
			},
			{
				PositionID:    "SOV-BETA-SHORT",
				ObligorID:     "SOV_BETA",
				Bucket:        FRTBDRCBucketSovereign,
				CreditRating:  FRTBRatingAA,
				Seniority:     FRTBDRCSenioritySenior,
				Direction:     FRTBDRCShort,
				NotionalMinor: 4_000_000_00,
			},
			// LOCAL_GOV bucket:
			//   - NYC_MUNI (A = 3%): Senior Long $4M par -> NetLong = $3M => DRC = $90,000.00!
			{
				PositionID:    "NYC-MUNI-LONG",
				ObligorID:     "NYC_MUNI",
				Bucket:        FRTBDRCBucketLocalGov,
				CreditRating:  FRTBRatingA,
				Seniority:     FRTBDRCSenioritySenior,
				Direction:     FRTBDRCLong,
				NotionalMinor: 4_000_000_00,
			},
		}

		res1, err := ComputeFRTBDefaultRiskCharge(FRTBDRCPortfolio{
			PortfolioID:       "PORT-MULTI-BUCKET",
			ReportingCurrency: "USD",
			Positions:         positions,
		})
		if err != nil {
			t.Fatalf("ComputeFRTBDefaultRiskCharge(res1) failed: %v", err)
		}
		if res1.CorporateDRCMinor != 0 {
			t.Fatalf("CorporateDRCMinor = %d, want 0 (floored)", res1.CorporateDRCMinor)
		}
		if res1.SovereignDRCMinor != 315_000_00 {
			t.Fatalf("SovereignDRCMinor = %d, want 31500000 ($315,000.00)", res1.SovereignDRCMinor)
		}
		if res1.LocalGovDRCMinor != 90_000_00 {
			t.Fatalf("LocalGovDRCMinor = %d, want 9000000 ($90,000.00)", res1.LocalGovDRCMinor)
		}
		if res1.TotalDRCMinor != 405_000_00 {
			t.Fatalf("TotalDRCMinor = %d, want 40500000 ($405,000.00)", res1.TotalDRCMinor)
		}
		if res1.TotalRWAMinor != 5_062_500_00 {
			t.Fatalf("TotalRWAMinor = %d, want 506250000 ($5,062,500.00)", res1.TotalRWAMinor)
		}

		// Reverse input slice order and verify bit-exact determinism & AuditHashHex parity.
		rev := make([]FRTBDRCPosition, len(positions))
		for i := range positions {
			rev[i] = positions[len(positions)-1-i]
		}
		res2, err := ComputeFRTBDefaultRiskCharge(FRTBDRCPortfolio{
			PortfolioID:       "PORT-MULTI-BUCKET",
			ReportingCurrency: "USD",
			Positions:         rev,
		})
		if err != nil {
			t.Fatalf("ComputeFRTBDefaultRiskCharge(res2) failed: %v", err)
		}
		if res1.AuditHashHex != res2.AuditHashHex || res1.TotalDRCMinor != res2.TotalDRCMinor {
			t.Fatalf("order-invariance violated: hash1=%s hash2=%s", res1.AuditHashHex, res2.AuditHashHex)
		}
	})
}

func TestMAR23ResidualRiskAddOnAndValidation(t *testing.T) {
	rrao, err := ComputeFRTBResidualRiskAddOn(FRTBRRAOPortfolio{
		PortfolioID:       "PORT-RRAO-01",
		ReportingCurrency: "USD",
		Positions: []FRTBRRAOPosition{
			{
				PositionID:    "WX-SWAP-01",
				Category:      FRTBRRAOExoticUnderlying, // 1.0% (100 bps)
				Description:   "HDD/CDD Weather Derivative",
				NotionalMinor: 25_000_000_00, // -> $250,000.00
			},
			{
				PositionID:    "FX-DKO-01",
				Category:      FRTBRRAOOtherResidual, // 0.1% (10 bps)
				Description:   "EURUSD Double Knock-Out Barrier Option",
				NotionalMinor: 80_000_000_00, // -> $80,000.00
			},
			{
				PositionID:            "FX-DKO-HEDGE-B2B",
				Category:              FRTBRRAOOtherResidual,
				Description:           "Exact Back-to-Back Client Hedge",
				NotionalMinor:         50_000_000_00,
				ExemptBackToBackHedge: true, // -> $0.00
			},
		},
	})
	if err != nil {
		t.Fatalf("ComputeFRTBResidualRiskAddOn failed: %v", err)
	}
	if rrao.ExoticChargeMinor != 250_000_00 {
		t.Fatalf("ExoticChargeMinor = %d, want 25000000", rrao.ExoticChargeMinor)
	}
	if rrao.OtherResidualChargeMinor != 80_000_00 {
		t.Fatalf("OtherResidualChargeMinor = %d, want 8000000", rrao.OtherResidualChargeMinor)
	}
	if rrao.TotalRRAOMinor != 330_000_00 {
		t.Fatalf("TotalRRAOMinor = %d, want 33000000 ($330,000.00)", rrao.TotalRRAOMinor)
	}
	if rrao.TotalRWAMinor != 4_125_000_00 {
		t.Fatalf("TotalRWAMinor = %d, want 412500000 ($4,125,000.00)", rrao.TotalRWAMinor)
	}
	if rrao.ExemptPositionCount != 1 {
		t.Fatalf("ExemptPositionCount = %d, want 1", rrao.ExemptPositionCount)
	}

	// Negative input checks
	if _, err := ComputeFRTBDefaultRiskCharge(FRTBDRCPortfolio{
		ReportingCurrency: "USD",
		Positions: []FRTBDRCPosition{{
			ObligorID:     "BAD_BUCKET_OB",
			Bucket:        "UNKNOWN_BUCKET",
			CreditRating:  FRTBRatingA,
			Seniority:     FRTBDRCSenioritySenior,
			Direction:     FRTBDRCLong,
			NotionalMinor: 100_00,
		}},
	}); !errors.Is(err, ErrInvalidFRTBDRC) {
		t.Fatalf("expected ErrInvalidFRTBDRC for invalid bucket, got %v", err)
	}

	if _, err := ComputeFRTBResidualRiskAddOn(FRTBRRAOPortfolio{
		ReportingCurrency: "USD",
		Positions: []FRTBRRAOPosition{{
			PositionID:    "BAD-CAT",
			Category:      "INVALID_CATEGORY",
			NotionalMinor: 100_00,
		}},
	}); !errors.Is(err, ErrInvalidFRTBRRAO) {
		t.Fatalf("expected ErrInvalidFRTBRRAO for invalid category, got %v", err)
	}
}

func TestUnifiedFRTBPillar1CapitalAndLiveFXTreasuryDesk(t *testing.T) {
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-PILLAR1-01",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "GBP"},
		InstitutionBIC:      "CHASUS33XXX",
		InstitutionName:     "RawGo Global Markets Desk",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	now := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	if err := desk.FundNostro("USD", 25_000_000_00, "seed-usd-p1", now); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}

	// Sell $5,400,000 USD to buy €5,000,000 EUR via atomic PvP at 1.08000000.
	quote, err := desk.CreateQuote(FXQuote{
		QuoteID:       "Q-EURUSD-P1",
		BaseCurrency:  "EUR",
		QuoteCurrency: "USD",
		MidScaled:     1_08000000,
		SpreadBps:     0,
		IssuedAt:      now,
		ExpiresAt:     now.Add(10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateQuote failed: %v", err)
	}
	if _, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "PVP-P1-EUR-01",
		UETR:            DeterministicUETR("pvp-p1-eur-01"),
		QuoteID:         quote.QuoteID,
		SellCurrency:    "USD",
		BuyCurrency:     "EUR",
		SellAmountMinor: 5_400_000_00,
		CounterpartyBIC: "DEUTDEFFXXX",
		SettledAt:       now.Add(15 * time.Second),
	}); err != nil {
		t.Fatalf("ExecutePvPSettlement failed: %v", err)
	}

	// Evaluate Unified Pillar-1 Market Risk directly on the live FXTreasuryDesk:
	//   1. Live EUR FX Delta = €5,000,000 * 1.10 = $5,500,000 -> 15% RW = $825,000.00
	//   2. Additional EUR 5Y GIRR Delta = $3,000/bp * 110 bps = $330,000.00 -> SBM = $1,155,000.00
	//   3. EUR-denominated Corporate Bond DRC = €4,000,000 * 1.10 = $4,400,000 par SENIOR (LGD 75% -> JTD $3,300,000)
	//      rated BBB (6% RW) -> DRC = $198,000.00
	//   4. EUR-denominated Barrier Option RRAO = €10,000,000 * 1.10 = $11,000,000 OTHER_RESIDUAL (0.1%) -> RRAO = $11,000.00
	//   => Exact Unified Pillar-1 Capital = $1,155,000 + $198,000 + $11,000 = $1,364,000.00 (136_400_000 cents)!
	//   => Exact Pillar-1 RWA = 12.5 * $1,364,000.00 = $17,050,000.00 (1_705_000_000 cents)!
	deskRes, err := desk.EvaluateDeskFRTBPillar1Capital(DeskFRTBPillar1Request{
		PortfolioID: "DESK-UNIFIED-PILLAR1",
		RatesToReporting: map[string]int64{
			"EUR": 1_10000000,
			"GBP": 1_25000000,
		},
		AdditionalSensitivities: []FRTBSensitivity{
			{
				InstrumentID:          "IRS-EUR-5Y",
				RiskClass:             FRTBRiskClassGIRR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "EUR",
				Curve:                 "OIS",
				Tenor:                 "5Y",
				PerBpSensitivityMinor: 3_000_00,
			},
		},
		DRCPositions: []FRTBDRCPosition{
			{
				PositionID:    "BOND-EUR-CORP-01",
				ObligorID:     "SIEMENS_AG",
				Bucket:        FRTBDRCBucketCorporate,
				CreditRating:  FRTBRatingBBB,
				Seniority:     FRTBDRCSenioritySenior,
				Direction:     FRTBDRCLong,
				Currency:      "EUR",
				NotionalMinor: 4_000_000_00,
				MaturityYears: 5.0,
			},
		},
		RRAOPositions: []FRTBRRAOPosition{
			{
				PositionID:    "OPT-EUR-BARRIER-01",
				Category:      FRTBRRAOOtherResidual,
				Currency:      "EUR",
				NotionalMinor: 10_000_000_00,
			},
		},
	})
	if err != nil {
		t.Fatalf("EvaluateDeskFRTBPillar1Capital failed: %v", err)
	}

	p1 := deskRes.Pillar1
	if p1.SBMCapitalMinor != 1_155_000_00 {
		t.Fatalf("SBMCapitalMinor = %d, want 115500000", p1.SBMCapitalMinor)
	}
	if p1.DRCCapitalMinor != 198_000_00 {
		t.Fatalf("DRCCapitalMinor = %d, want 19800000", p1.DRCCapitalMinor)
	}
	if p1.RRAOCapitalMinor != 11_000_00 {
		t.Fatalf("RRAOCapitalMinor = %d, want 1100000", p1.RRAOCapitalMinor)
	}
	if p1.TotalPillar1CapitalMinor != 1_364_000_00 {
		t.Fatalf("TotalPillar1CapitalMinor = %d, want 136400000 ($1,364,000.00)", p1.TotalPillar1CapitalMinor)
	}
	if p1.TotalPillar1RWAMinor != 17_050_000_00 {
		t.Fatalf("TotalPillar1RWAMinor = %d, want 1705000000 ($17,050,000.00)", p1.TotalPillar1RWAMinor)
	}
	if p1.PrecisionDigits != 30 {
		t.Fatalf("PrecisionDigits = %d, want 30", p1.PrecisionDigits)
	}

	// Verify standalone ComputeFRTBPillar1Capital produces identical totals and audit hash when given pre-converted USD inputs.
	standalone, err := ComputeFRTBPillar1Capital(FRTBPillar1Portfolio{
		PortfolioID:       "DESK-UNIFIED-PILLAR1",
		ReportingCurrency: "USD",
		Sensitivities: []FRTBSensitivity{
			{
				InstrumentID:     "FX-SPOT:EUR",
				RiskClass:        FRTBRiskClassFX,
				RiskMeasure:      FRTBMeasureDelta,
				Bucket:           "EUR",
				RiskFactor:       "EURUSD",
				SensitivityMinor: 5_500_000_00,
			},
			{
				InstrumentID:          "IRS-EUR-5Y",
				RiskClass:             FRTBRiskClassGIRR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "EUR",
				Curve:                 "OIS",
				Tenor:                 "5Y",
				PerBpSensitivityMinor: 3_000_00,
			},
		},
		DRCPositions: []FRTBDRCPosition{
			{
				PositionID:    "BOND-EUR-CORP-01",
				ObligorID:     "SIEMENS_AG",
				Bucket:        FRTBDRCBucketCorporate,
				CreditRating:  FRTBRatingBBB,
				Seniority:     FRTBDRCSenioritySenior,
				Direction:     FRTBDRCLong,
				Currency:      "USD",
				NotionalMinor: 4_400_000_00,
				MaturityYears: 5.0,
			},
		},
		RRAOPositions: []FRTBRRAOPosition{
			{
				PositionID:    "OPT-EUR-BARRIER-01",
				Category:      FRTBRRAOOtherResidual,
				Currency:      "USD",
				NotionalMinor: 11_000_000_00,
			},
		},
	})
	if err != nil {
		t.Fatalf("ComputeFRTBPillar1Capital failed: %v", err)
	}
	if standalone.TotalPillar1CapitalMinor != p1.TotalPillar1CapitalMinor || standalone.TotalPillar1RWAMinor != p1.TotalPillar1RWAMinor {
		t.Fatalf("standalone mismatch: got cap=%d rwa=%d, want cap=%d rwa=%d",
			standalone.TotalPillar1CapitalMinor, standalone.TotalPillar1RWAMinor,
			p1.TotalPillar1CapitalMinor, p1.TotalPillar1RWAMinor)
	}

	// Subledger TrialBalance conservation must remain completely intact.
	for _, ccy := range []string{"USD", "EUR"} {
		tb, err := desk.SubLedger(ccy).TrialBalance(ccy)
		if err != nil || !tb.Balanced {
			t.Fatalf("%s subledger TrialBalance unbalanced after EvaluateDeskFRTBPillar1Capital: err=%v tb=%+v", ccy, err, tb)
		}
	}
}

func TestCamt054V08XMLRoundTripAndBCBS248IntradayLadder(t *testing.T) {
	baseDay := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	at := func(h, m int) time.Time {
		return baseDay.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
	}

	doc := &BankToCustomerDebitCreditNotificationV08{
		MessageID:        "CAMT054-V08-MSG-20261116-01",
		CreationDateTime: at(18, 0),
		Notifications: []Camt054V08NotificationBlock{
			{
				NotificationID:   "NTF-MORNING-USD",
				CreationDateTime: at(12, 5),
				AccountOtherID:   "FEDWIRE-ABA-021000021",
				Currency:         "USD",
				ServicerBIC:      "FRNYUS33XXX",
				Entries: []Camt054IntradayEntry{
					{
						EntryRef:               "NTRY-0830-CLS",
						Currency:               "USD",
						AmountMinor:            20_000_000_00,
						CreditDebitInd:         "DBIT",
						Status:                 "BOOK",
						BookingDate:            at(8, 30),
						ValueDate:              at(8, 30),
						EndToEndID:             "E2E-CLS-0830",
						UETR:                   DeterministicUETR("camt054-0830-cls"),
						DebtorAgentBIC:         "CHASUS33XXX",
						CreditorAgentBIC:       "CLSBUS33XXX",
						TimeSpecificObligation: true,
						RemittanceInfo:         "CLS Morning Pay-In Window",
					},
					{
						EntryRef:               "NTRY-0915-RTGS",
						Currency:               "USD",
						AmountMinor:            25_000_000_00,
						CreditDebitInd:         "DBIT",
						Status:                 "BOOK",
						BookingDate:            at(9, 15),
						ValueDate:              at(9, 15),
						EndToEndID:             "E2E-FED-0915",
						UETR:                   DeterministicUETR("camt054-0915-rtgs"),
						TimeSpecificObligation: true,
						RemittanceInfo:         "DTCC Fixed Income Settlement",
					},
					{
						EntryRef:       "NTRY-1040-INFLOW",
						Currency:       "USD",
						AmountMinor:    30_000_000_00,
						CreditDebitInd: "CRDT",
						Status:         "BOOK",
						BookingDate:    at(10, 40),
						ValueDate:      at(10, 40),
						EndToEndID:     "E2E-IN-1040",
						UETR:           DeterministicUETR("camt054-1040-in"),
						RemittanceInfo: "Correspondent Nostro Funding",
					},
					{
						EntryRef:       "NTRY-1150-OUT",
						Currency:       "USD",
						AmountMinor:    15_000_000_00,
						CreditDebitInd: "DBIT",
						Status:         "BOOK",
						BookingDate:    at(11, 50),
						ValueDate:      at(11, 50),
						EndToEndID:     "E2E-OUT-1150",
						UETR:           DeterministicUETR("camt054-1150-out"),
					},
				},
			},
			{
				NotificationID:   "NTF-AFTERNOON-USD",
				CreationDateTime: at(17, 45),
				AccountOtherID:   "FEDWIRE-ABA-021000021",
				Currency:         "USD",
				ServicerBIC:      "FRNYUS33XXX",
				Entries: []Camt054IntradayEntry{
					{
						EntryRef:       "NTRY-1320-INFLOW",
						Currency:       "USD",
						AmountMinor:    50_000_000_00,
						CreditDebitInd: "CRDT",
						Status:         "BOOK",
						BookingDate:    at(13, 20),
						ValueDate:      at(13, 20),
						EndToEndID:     "E2E-IN-1320",
						UETR:           DeterministicUETR("camt054-1320-in"),
					},
					{
						EntryRef:       "NTRY-1400-PDNG",
						Currency:       "USD",
						AmountMinor:    99_000_000_00,
						CreditDebitInd: "DBIT",
						Status:         "PDNG",
						BookingDate:    at(14, 0),
						ValueDate:      at(14, 0),
						EndToEndID:     "E2E-PDNG-1400",
						UETR:           DeterministicUETR("camt054-1400-pdng"),
					},
					{
						EntryRef:       "NTRY-1545-OUT",
						Currency:       "USD",
						AmountMinor:    30_000_000_00,
						CreditDebitInd: "DBIT",
						Status:         "BOOK",
						BookingDate:    at(15, 45),
						ValueDate:      at(15, 45),
						EndToEndID:     "E2E-OUT-1545",
						UETR:           DeterministicUETR("camt054-1545-out"),
					},
					{
						EntryRef:       "NTRY-1730-LATE-OUT",
						Currency:       "USD",
						AmountMinor:    10_000_000_00,
						CreditDebitInd: "DBIT",
						Status:         "BOOK",
						BookingDate:    at(17, 30),
						ValueDate:      at(17, 30),
						EndToEndID:     "E2E-OUT-1730",
						UETR:           DeterministicUETR("camt054-1730-out"),
					},
				},
			},
		},
	}

	xmlBytes, err := MarshalCamt054V08XML(doc)
	if err != nil {
		t.Fatalf("MarshalCamt054V08XML failed: %v", err)
	}
	if !bytes.Contains(xmlBytes, []byte(`xmlns="urn:iso:std:iso:20022:tech:xsd:camt.054.001.08"`)) {
		t.Fatalf("missing canonical camt.054.001.08 namespace in XML:\n%s", xmlBytes)
	}
	for _, tag := range []string{"<GrpHdr>", "<Ntfctn>", "<Ntry>", "<CdtDbtInd>", "<BookgDt>", "<ValDt>", "<EndToEndId>", "<UETR>"} {
		if !bytes.Contains(xmlBytes, []byte(tag)) {
			t.Fatalf("missing expected ISO 20022 tag %s in XML", tag)
		}
	}

	parsed, err := ParseCamt054V08XML(xmlBytes)
	if err != nil {
		t.Fatalf("ParseCamt054V08XML failed: %v", err)
	}
	if parsed.MessageID != doc.MessageID || len(parsed.Notifications) != 2 {
		t.Fatalf("unexpected parsed camt.054 header/notifications: %+v", parsed)
	}
	flat := parsed.FlattenIntradayEntries()
	if len(flat) != 8 {
		t.Fatalf("len(FlattenIntradayEntries) = %d, want 8", len(flat))
	}

	// Verify 0-decimal (JPY) and 3-decimal (KWD) camt.054.001.08 round-trip as well.
	multiCcyDoc := &BankToCustomerDebitCreditNotificationV08{
		MessageID:        "CAMT054-JPY-KWD",
		CreationDateTime: at(9, 0),
		Notifications: []Camt054V08NotificationBlock{
			{
				NotificationID: "NTF-JPY",
				AccountOtherID: "BOJ-NOSTRO-01",
				Currency:       "JPY",
				Entries: []Camt054IntradayEntry{{
					EntryRef:       "JPY-1",
					Currency:       "JPY",
					AmountMinor:    150_000_000,
					CreditDebitInd: "CRDT",
					BookingDate:    at(9, 5),
					ValueDate:      at(9, 5),
					EndToEndID:     "E2E-JPY-1",
				}},
			},
			{
				NotificationID: "NTF-KWD",
				AccountIBAN:    "DE89370400440532013000",
				Currency:       "KWD",
				Entries: []Camt054IntradayEntry{{
					EntryRef:       "KWD-1",
					Currency:       "KWD",
					AmountMinor:    25_125, // 25.125 KWD
					CreditDebitInd: "DBIT",
					BookingDate:    at(9, 10),
					ValueDate:      at(9, 10),
					EndToEndID:     "E2E-KWD-1",
				}},
			},
		},
	}
	multiXML, err := MarshalCamt054V08XML(multiCcyDoc)
	if err != nil {
		t.Fatalf("MarshalCamt054V08XML(JPY/KWD) failed: %v", err)
	}
	if !strings.Contains(string(multiXML), `Ccy="JPY">150000000</Amt>`) || !strings.Contains(string(multiXML), `Ccy="KWD">25.125</Amt>`) {
		t.Fatalf("unexpected JPY/KWD decimal formatting:\n%s", multiXML)
	}
	if _, err := ParseCamt054V08XML(multiXML); err != nil {
		t.Fatalf("ParseCamt054V08XML(JPY/KWD) failed: %v", err)
	}

	// Evaluate BCBS 248 Time-Bucketed Intraday Liquidity Ladder (08:00..17:00) on USD schedule:
	//   Opening Available Liquidity = $50,000,000.00
	//   08:30 DBIT $20M (time-specific) -> CumNet = -$20M
	//   09:15 DBIT $25M (time-specific) -> CumNet = -$45M => Peak MaxIntradayLiquidityUsageMinor = $45,000,000.00!
	//   10:40 CRDT $30M                 -> CumNet = -$15M
	//   11:50 DBIT $15M                 -> CumNet = -$30M (Settled outflows by 12:00 = $60M / $100M = 60.00%)
	//   13:20 CRDT $50M                 -> CumNet = +$20M (MaxPositiveNetCumulativeMinor = $20,000,000.00)
	//   14:00 PDNG $99M                 -> ignored (IgnoredPendingCount = 1)
	//   15:45 DBIT $30M                 -> CumNet = -$10M (Settled outflows by 17:00 = $90M / $100M = 90.00%)
	//   17:30 DBIT $10M                 -> CumNet = -$20M (ClosingAvailable = $50M - $20M = $30,000,000.00)
	ladder, err := ComputeBCBS248IntradayLadder(50_000_000_00, flat)
	if err != nil {
		t.Fatalf("ComputeBCBS248IntradayLadder failed: %v", err)
	}
	if len(ladder.HourlyWindows) != 10 {
		t.Fatalf("len(HourlyWindows) = %d, want 10 (08:00..17:00)", len(ladder.HourlyWindows))
	}
	if ladder.HourlyWindows[0].WindowLabel != "08:00" || ladder.HourlyWindows[9].WindowLabel != "17:00" {
		t.Fatalf("unexpected window labels: %s .. %s", ladder.HourlyWindows[0].WindowLabel, ladder.HourlyWindows[9].WindowLabel)
	}
	if ladder.MaxIntradayLiquidityUsageMinor != 45_000_000_00 {
		t.Fatalf("MaxIntradayLiquidityUsageMinor = %d, want 4500000000 ($45,000,000.00)", ladder.MaxIntradayLiquidityUsageMinor)
	}
	if !ladder.PeakUsageTimestamp.Equal(at(9, 15)) {
		t.Fatalf("PeakUsageTimestamp = %v, want %v", ladder.PeakUsageTimestamp, at(9, 15))
	}
	if ladder.MinAvailableLiquidityMinor != 5_000_000_00 {
		t.Fatalf("MinAvailableLiquidityMinor = %d, want 500000000 ($5,000,000.00)", ladder.MinAvailableLiquidityMinor)
	}
	if ladder.MaxPositiveNetCumulativeMinor != 20_000_000_00 {
		t.Fatalf("MaxPositiveNetCumulativeMinor = %d, want 2000000000 ($20,000,000.00)", ladder.MaxPositiveNetCumulativeMinor)
	}
	if ladder.TimeSpecificObligationsMinor != 45_000_000_00 || ladder.TimeSpecificObligationCount != 2 {
		t.Fatalf("TimeSpecificObligationsMinor=%d count=%d, want 4500000000 and 2",
			ladder.TimeSpecificObligationsMinor, ladder.TimeSpecificObligationCount)
	}
	if ladder.TotalGrossInflowsMinor != 80_000_000_00 || ladder.TotalGrossOutflowsMinor != 100_000_000_00 {
		t.Fatalf("gross inflows=%d outflows=%d, want 8000000000 and 10000000000",
			ladder.TotalGrossInflowsMinor, ladder.TotalGrossOutflowsMinor)
	}
	if ladder.ThroughputBy1200Bps != 6000 || ladder.ThroughputBy1200Decimal != "60.00" {
		t.Fatalf("ThroughputBy1200 = %d bps (%s%%), want 6000 bps (60.00%%)",
			ladder.ThroughputBy1200Bps, ladder.ThroughputBy1200Decimal)
	}
	if ladder.ThroughputBy1700Bps != 9000 || ladder.ThroughputBy1700Decimal != "90.00" {
		t.Fatalf("ThroughputBy1700 = %d bps (%s%%), want 9000 bps (90.00%%)",
			ladder.ThroughputBy1700Bps, ladder.ThroughputBy1700Decimal)
	}
	if ladder.ClosingAvailableMinor != 30_000_000_00 {
		t.Fatalf("ClosingAvailableMinor = %d, want 3000000000 ($30,000,000.00)", ladder.ClosingAvailableMinor)
	}
	if ladder.IgnoredPendingCount != 1 {
		t.Fatalf("IgnoredPendingCount = %d, want 1", ladder.IgnoredPendingCount)
	}
}

func BenchmarkComputeFRTBDRCAndRRAO(b *testing.B) {
	drcPort := FRTBDRCPortfolio{
		PortfolioID:       "BENCH-DRC",
		ReportingCurrency: "USD",
		Positions: []FRTBDRCPosition{
			{ObligorID: "OB1", Bucket: FRTBDRCBucketCorporate, CreditRating: FRTBRatingBBB, Seniority: FRTBDRCSenioritySenior, Direction: FRTBDRCLong, NotionalMinor: 10_000_000_00, MaturityYears: 5.0},
			{ObligorID: "OB1", Bucket: FRTBDRCBucketCorporate, CreditRating: FRTBRatingBBB, Seniority: FRTBDRCSeniorityEquity, Direction: FRTBDRCShort, NotionalMinor: 2_500_000_00, MarketValueMinor: 2_500_000_00, MaturityYears: 0.5},
			{ObligorID: "OB2", Bucket: FRTBDRCBucketCorporate, CreditRating: FRTBRatingBB, Seniority: FRTBDRCSenioritySubordinated, Direction: FRTBDRCLong, NotionalMinor: 6_000_000_00, MaturityYears: 3.0},
			{ObligorID: "OB3", Bucket: FRTBDRCBucketCorporate, CreditRating: FRTBRatingA, Seniority: FRTBDRCSeniorityCoveredBond, Direction: FRTBDRCShort, NotionalMinor: 8_000_000_00, MaturityYears: 2.0},
			{ObligorID: "SOV1", Bucket: FRTBDRCBucketSovereign, CreditRating: FRTBRatingAA, Seniority: FRTBDRCSenioritySenior, Direction: FRTBDRCLong, NotionalMinor: 20_000_000_00, MaturityYears: 10.0},
			{ObligorID: "MUNI1", Bucket: FRTBDRCBucketLocalGov, CreditRating: FRTBRatingA, Seniority: FRTBDRCSenioritySenior, Direction: FRTBDRCLong, NotionalMinor: 5_000_000_00, MaturityYears: 4.0},
		},
	}
	rraoPort := FRTBRRAOPortfolio{
		PortfolioID:       "BENCH-RRAO",
		ReportingCurrency: "USD",
		Positions: []FRTBRRAOPosition{
			{PositionID: "EX-1", Category: FRTBRRAOExoticUnderlying, NotionalMinor: 15_000_000_00},
			{PositionID: "OR-1", Category: FRTBRRAOOtherResidual, NotionalMinor: 40_000_000_00},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeFRTBDefaultRiskCharge(drcPort); err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeFRTBResidualRiskAddOn(rraoPort); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComputeFRTBPillar1Capital(b *testing.B) {
	port := FRTBPillar1Portfolio{
		PortfolioID:       "BENCH-PILLAR1",
		ReportingCurrency: "USD",
		Sensitivities: []FRTBSensitivity{
			{RiskClass: FRTBRiskClassFX, RiskMeasure: FRTBMeasureDelta, Bucket: "EUR", RiskFactor: "EURUSD", SensitivityMinor: 8_000_000_00},
			{RiskClass: FRTBRiskClassGIRR, RiskMeasure: FRTBMeasureDelta, Bucket: "USD", Curve: "OIS", Tenor: "5Y", PerBpSensitivityMinor: 4_000_00},
			{RiskClass: FRTBRiskClassCSR, RiskMeasure: FRTBMeasureDelta, Bucket: "IG_FIN", RiskFactor: "JPM", Curve: "CDS", Tenor: "5Y", PerBpSensitivityMinor: 1_500_00},
		},
		DRCPositions: []FRTBDRCPosition{
			{ObligorID: "JPM", Bucket: FRTBDRCBucketCorporate, CreditRating: FRTBRatingA, Seniority: FRTBDRCSenioritySenior, Direction: FRTBDRCLong, NotionalMinor: 10_000_000_00, MaturityYears: 5.0},
			{ObligorID: "DEUT", Bucket: FRTBDRCBucketCorporate, CreditRating: FRTBRatingBBB, Seniority: FRTBDRCSenioritySubordinated, Direction: FRTBDRCShort, NotionalMinor: 4_000_000_00, MaturityYears: 3.0},
		},
		RRAOPositions: []FRTBRRAOPosition{
			{PositionID: "BARRIER-1", Category: FRTBRRAOOtherResidual, NotionalMinor: 25_000_000_00},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeFRTBPillar1Capital(port); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCamt054V08AndBCBS248IntradayLadder(b *testing.B) {
	t0 := time.Date(2026, 11, 16, 8, 15, 0, 0, time.UTC)
	doc := &BankToCustomerDebitCreditNotificationV08{
		MessageID:        "BENCH-CAMT054-V08",
		CreationDateTime: t0.Add(9 * time.Hour),
		Notifications: []Camt054V08NotificationBlock{{
			NotificationID: "NTF-BENCH-01",
			AccountOtherID: "FEDWIRE-021000021",
			Currency:       "USD",
			ServicerBIC:    "FRNYUS33XXX",
			Entries: []Camt054IntradayEntry{
				{EntryRef: "E1", Currency: "USD", AmountMinor: 15_000_000_00, CreditDebitInd: "DBIT", BookingDate: t0, ValueDate: t0, EndToEndID: "E2E-1", UETR: DeterministicUETR("b1"), TimeSpecificObligation: true},
				{EntryRef: "E2", Currency: "USD", AmountMinor: 20_000_000_00, CreditDebitInd: "DBIT", BookingDate: t0.Add(90 * time.Minute), ValueDate: t0.Add(90 * time.Minute), EndToEndID: "E2E-2", UETR: DeterministicUETR("b2")},
				{EntryRef: "E3", Currency: "USD", AmountMinor: 40_000_000_00, CreditDebitInd: "CRDT", BookingDate: t0.Add(3 * time.Hour), ValueDate: t0.Add(3 * time.Hour), EndToEndID: "E2E-3", UETR: DeterministicUETR("b3")},
				{EntryRef: "E4", Currency: "USD", AmountMinor: 25_000_000_00, CreditDebitInd: "DBIT", BookingDate: t0.Add(6 * time.Hour), ValueDate: t0.Add(6 * time.Hour), EndToEndID: "E2E-4", UETR: DeterministicUETR("b4")},
			},
		}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := MarshalCamt054V08XML(doc)
		if err != nil {
			b.Fatal(err)
		}
		parsed, err := ParseCamt054V08XML(raw)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeBCBS248IntradayLadder(50_000_000_00, parsed.FlattenIntradayEntries()); err != nil {
			b.Fatal(err)
		}
	}
}
