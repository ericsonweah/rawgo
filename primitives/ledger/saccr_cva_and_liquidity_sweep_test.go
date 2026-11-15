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

func TestSACCRUnmarginedVsMarginedRCAndMPORMaturityFactor(t *testing.T) {
	// Single 5Y USD Interest Rate Swap ($100,000,000.00 notional, +$2,000,000.00 MtM)
	trades5Y := []SACCRTrade{
		{
			TradeID:               "IRS-USD-5Y-01",
			AssetClass:            SACCRClassIR,
			HedgingSet:            "USD",
			AdjustedNotionalMinor: 100_000_000_00, // $100M
			MtMMinor:              2_000_000_00,   // +$2.0M
			DeltaSignBps:          10_000,         // +1.00 payer swap
			StartYearsScaled:      0,
			EndYearsScaled:        50_000, // 5.0Y
		},
	}

	// 1. Unmargined with C = $1,800,000.00 collateral:
	//    RC = max(V - C, 0) = max($2,000,000 - $1,800,000, 0) = $200,000.00
	//    Unmargined MF for M = 5Y >= 1Y is 1.0000
	unmargined, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		NettingSetID:                      "NS-UNMARGINED-01",
		CounterpartyID:                    "CPTY-CORP-A",
		BaseCurrency:                      "USD",
		Margined:                          false,
		NetHaircutAdjustedCollateralMinor: 1_800_000_00,
		CounterpartyRiskWeightBps:         10_000, // 100% corporate RW
		Trades:                            trades5Y,
	})
	if err != nil {
		t.Fatalf("unmargined ComputeSACCRNettingSet failed: %v", err)
	}
	if unmargined.ReplacementCostMinor != 200_000_00 {
		t.Fatalf("expected unmargined RC=$200,000.00 (20000000), got %d", unmargined.ReplacementCostMinor)
	}
	if unmargined.MultiplierBps != 10_000 || unmargined.PFEMinor != unmargined.AggregateAddOnMinor {
		t.Fatalf("expected MultiplierBps=10000 and PFE==AddOn when V-C > 0, got mult=%d pfe=%d addon=%d",
			unmargined.MultiplierBps, unmargined.PFEMinor, unmargined.AggregateAddOnMinor)
	}
	// SD(0, 5Y) = (1 - exp(-0.25)) / 0.05 ~= 4.423984339Y => dEff ~= $442,398,433.92; AddOn = 0.50% * dEff ~= $2,211,992.17
	if unmargined.IRAddOnMinor < 2_211_990_00 || unmargined.IRAddOnMinor > 2_211_995_00 {
		t.Fatalf("unexpected 5Y unmargined IR AddOn: %d", unmargined.IRAddOnMinor)
	}

	// 2. Margined (CSA TH=$500k, MTA=$100k, SegregatedHeldIM=$400k, SegregatedPostedIM=$250k => NICA=$150k):
	//    V - C = $200,000.00; TH + MTA - NICA = $500k + $100k - $150k = $450,000.00 > $200,000.00!
	//    Per Basel III CRE52.10-20: RC = max(V - C, TH + MTA - NICA, 0) = $450,000.00.
	//    Margined MPOR=10d => MF = 1.5 * sqrt(10 / 250) = 1.5 * 0.20 = 0.30 (exact 30% of unmargined 1Y+ AddOn!).
	margined, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		NettingSetID:                      "NS-MARGINED-01",
		CounterpartyID:                    "CPTY-BANK-A",
		BaseCurrency:                      "USD",
		Margined:                          true,
		MPORDays:                          10,
		ThresholdMinor:                    500_000_00,
		MinimumTransferAmountMinor:        100_000_00,
		NetHaircutAdjustedCollateralMinor: 1_800_000_00,
		SegregatedHeldIMMinor:             400_000_00,
		SegregatedPostedIMMinor:           250_000_00,
		CounterpartyRiskWeightBps:         2_000, // 20% bank RW
		Trades:                            trades5Y,
	})
	if err != nil {
		t.Fatalf("margined ComputeSACCRNettingSet failed: %v", err)
	}
	if margined.NICAMinor != 150_000_00 {
		t.Fatalf("expected NICAMinor=$150,000.00, got %d", margined.NICAMinor)
	}
	if margined.ReplacementCostMinor != 450_000_00 {
		t.Fatalf("expected margined RC=max(200k, 450k, 0)=$450,000.00, got %d", margined.ReplacementCostMinor)
	}
	// Margined 10d MPOR AddOn should be ~30% of unmargined AddOn ($2,211,992.17 * 0.30 ~= $663,597.66)
	if margined.IRAddOnMinor < 663_595_00 || margined.IRAddOnMinor > 663_600_00 {
		t.Fatalf("expected margined 10d MPOR AddOn ~30%% of unmargined (~66359766), got %d", margined.IRAddOnMinor)
	}
	if margined.EADMinor >= unmargined.EADMinor {
		t.Fatalf("expected margined 10d MPOR EAD (%d) < unmargined EAD (%d)", margined.EADMinor, unmargined.EADMinor)
	}

	// 3. Large segregated UMR Held IM ($2,500,000.00 => NICA = $2.5M, C = $2.5M):
	//    V - C = -$500k < 0 and TH + MTA - NICA = $600k - $2.5M = -$1.9M < 0 => RC == 0!
	marginedZeroRC, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		NettingSetID:                      "NS-MARGINED-ZERO-RC",
		CounterpartyID:                    "CPTY-BANK-A",
		BaseCurrency:                      "USD",
		Margined:                          true,
		MPORDays:                          10,
		ThresholdMinor:                    500_000_00,
		MinimumTransferAmountMinor:        100_000_00,
		NetHaircutAdjustedCollateralMinor: 2_500_000_00,
		SegregatedHeldIMMinor:             2_500_000_00,
		CounterpartyRiskWeightBps:         2_000,
		Trades:                            trades5Y,
	})
	if err != nil {
		t.Fatalf("marginedZeroRC ComputeSACCRNettingSet failed: %v", err)
	}
	if marginedZeroRC.ReplacementCostMinor != 0 {
		t.Fatalf("expected RC=0 under large NICA & excess collateral, got %d", marginedZeroRC.ReplacementCostMinor)
	}
	if marginedZeroRC.MultiplierBps >= 10_000 {
		t.Fatalf("expected MultiplierBps < 10000 when V - C < 0, got %d", marginedZeroRC.MultiplierBps)
	}

	// 4. Short-dated unmargined FX forward (3 months = 2_500 basis-years):
	//    Unmargined MF = sqrt(0.25) = 0.50; SF_FX = 4.00% => AddOn = $50,000,000 * 0.50 * 4% = $1,000,000.00!
	shortFX, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		NettingSetID:   "NS-FX-3M",
		CounterpartyID: "CPTY-FX",
		BaseCurrency:   "USD",
		Margined:       false,
		Trades: []SACCRTrade{
			{
				TradeID:               "FX-EURUSD-3M",
				AssetClass:            SACCRClassFX,
				HedgingSet:            "EUR/USD",
				AdjustedNotionalMinor: 50_000_000_00,
				MtMMinor:              0,
				DeltaSignBps:          10_000,
				EndYearsScaled:        2_500, // 0.25Y
			},
		},
	})
	if err != nil {
		t.Fatalf("shortFX ComputeSACCRNettingSet failed: %v", err)
	}
	if shortFX.FXAddOnMinor != 1_000_000_00 {
		t.Fatalf("expected exact 3M FX AddOn=$1,000,000.00 (100000000), got %d", shortFX.FXAddOnMinor)
	}
}

func TestSACCRNegativeMtMAndOverCollateralizationMultiplier(t *testing.T) {
	// 1Y FX forward with $100,000,000.00 notional => MF=1.0, AddOn_agg = 4% * $100M = $4,000,000.00 (400_000_000 cents).
	baseTrade := func(mtmMinor int64) []SACCRTrade {
		return []SACCRTrade{
			{
				TradeID:               "FX-MULT-TEST-1",
				AssetClass:            SACCRClassFX,
				HedgingSet:            "EURUSD",
				AdjustedNotionalMinor: 100_000_000_00,
				MtMMinor:              mtmMinor,
				DeltaSignBps:          10_000,
				EndYearsScaled:        10_000, // 1.0Y
			},
		}
	}

	// Case 0: At-the-money (V - C == 0) -> MultiplierBps == 10_000 (100%), PFE == $4,000,000.00
	atm, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		BaseCurrency: "USD",
		Trades:       baseTrade(0),
	})
	if err != nil {
		t.Fatalf("atm failed: %v", err)
	}
	if atm.AggregateAddOnMinor != 4_000_000_00 || atm.MultiplierBps != 10_000 || atm.PFEMinor != 4_000_000_00 {
		t.Fatalf("expected ATM AddOn=$4M, MultiplierBps=10000, PFE=$4M; got %+v", atm)
	}

	// Case 1: Mild negative MtM (V = -$2,000,000.00, C = 0 => V - C = -0.5 * AddOn)
	// exp(-0.5 / 1.9) = exp(-5/19) ~= 0.7686205 => mult = 0.05 + 0.95 * 0.7686205 ~= 0.780189 => 7802 bps
	mildNeg, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		BaseCurrency: "USD",
		Trades:       baseTrade(-2_000_000_00),
	})
	if err != nil {
		t.Fatalf("mildNeg failed: %v", err)
	}
	if mildNeg.MultiplierBps != 7_802 {
		t.Fatalf("expected mild negative MtM MultiplierBps=7802, got %d", mildNeg.MultiplierBps)
	}
	if mildNeg.ReplacementCostMinor != 0 || mildNeg.PFEMinor >= atm.PFEMinor {
		t.Fatalf("expected RC=0 and reduced PFE (%d < %d)", mildNeg.PFEMinor, atm.PFEMinor)
	}

	// Case 2: Over-collateralization (V = +$1,000,000.00, C = +$9,000,000.00 => V - C = -$8,000,000.00 = -2.0 * AddOn)
	// exp(-2.0 / 1.9) = exp(-20/19) ~= 0.3490123 => mult = 0.05 + 0.95 * 0.3490123 ~= 0.3815617 => 3816 bps
	overCollat, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		BaseCurrency:                      "USD",
		NetHaircutAdjustedCollateralMinor: 9_000_000_00,
		Trades:                            baseTrade(1_000_000_00),
	})
	if err != nil {
		t.Fatalf("overCollat failed: %v", err)
	}
	if overCollat.MultiplierBps != 3_816 || overCollat.MultiplierBps >= mildNeg.MultiplierBps {
		t.Fatalf("expected over-collateralized MultiplierBps=3816 (< %d), got %d",
			mildNeg.MultiplierBps, overCollat.MultiplierBps)
	}

	// Case 3: Deep negative MtM / heavy excess collateral (V - C = -120 * AddOn => x > 60 => exact 500 bps = 5.00% floor!)
	deepExcess, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		BaseCurrency:                      "USD",
		NetHaircutAdjustedCollateralMinor: 480_000_000_00,
		Trades:                            baseTrade(0),
	})
	if err != nil {
		t.Fatalf("deepExcess failed: %v", err)
	}
	if deepExcess.MultiplierBps != SACCRPFEFloorBps {
		t.Fatalf("expected deep over-collateralization to hit exact 500 bps (5%%) floor, got %d", deepExcess.MultiplierBps)
	}
	// 5% of $4,000,000.00 AddOn == $200,000.00 PFE!
	if deepExcess.PFEMinor != 200_000_00 {
		t.Fatalf("expected floored PFEMinor=$200,000.00 (5%% of $4M), got %d", deepExcess.PFEMinor)
	}
}

func TestSACCRMultiAssetClassesIR3BucketFXAndCredit(t *testing.T) {
	trades := []SACCRTrade{
		// IR USD across all 3 maturity buckets (<1Y, 1Y..5Y, >5Y) with mixed payer/receiver signs
		{
			TradeID:               "IR-USD-B1-6M",
			AssetClass:            SACCRClassIR,
			HedgingSet:            "USD",
			AdjustedNotionalMinor: 80_000_000_00,
			MtMMinor:              150_000_00,
			DeltaSignBps:          10_000, // +1.00
			StartYearsScaled:      0,
			EndYearsScaled:        5_000, // 0.5Y -> Bucket 1 (<1Y)
		},
		{
			TradeID:               "IR-USD-B2-3Y",
			AssetClass:            SACCRClassIR,
			HedgingSet:            "USD",
			AdjustedNotionalMinor: 60_000_000_00,
			MtMMinor:              420_000_00,
			DeltaSignBps:          10_000, // +1.00
			StartYearsScaled:      0,
			EndYearsScaled:        30_000, // 3.0Y -> Bucket 2 (1Y..5Y)
		},
		{
			TradeID:               "IR-USD-B3-10Y-SHORT",
			AssetClass:            SACCRClassIR,
			HedgingSet:            "USD",
			AdjustedNotionalMinor: 40_000_000_00,
			MtMMinor:              -310_000_00,
			DeltaSignBps:          -5_500, // -0.55 receiver swaption supervisory delta
			StartYearsScaled:      10_000, // 1Y into 9Y forward-starting swaption (ends 10Y -> Bucket 3)
			EndYearsScaled:        100_000,
			MaturityYearsScaled:   10_000,
			SoldOptionPremiumMinor: 85_000_00,
		},
		// IR EUR second currency hedging set (no offset with USD!)
		{
			TradeID:               "IR-EUR-B2-4Y",
			AssetClass:            SACCRClassIR,
			HedgingSet:            "EUR",
			AdjustedNotionalMinor: 50_000_000_00,
			MtMMinor:              210_000_00,
			DeltaSignBps:          10_000,
			StartYearsScaled:      0,
			EndYearsScaled:        40_000, // 4.0Y
		},
		// FX EURUSD (long $70M + short $30M -> net $40M within EURUSD hedging set) + USDJPY ($25M)
		{
			TradeID:               "FX-EURUSD-LONG",
			AssetClass:            SACCRClassFX,
			HedgingSet:            "EURUSD",
			AdjustedNotionalMinor: 70_000_000_00,
			MtMMinor:              380_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        10_000,
		},
		{
			TradeID:               "FX-EURUSD-SHORT",
			AssetClass:            SACCRClassFX,
			HedgingSet:            "EUR/USD",
			AdjustedNotionalMinor: 30_000_000_00,
			MtMMinor:              -120_000_00,
			DeltaSignBps:          -10_000,
			EndYearsScaled:        10_000,
		},
		{
			TradeID:               "FX-USDJPY-LONG",
			AssetClass:            SACCRClassFX,
			HedgingSet:            "USDJPY",
			AdjustedNotionalMinor: 25_000_000_00,
			MtMMinor:              90_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        10_000,
		},
		// Credit single-name entities across AAA_AA, A, BBB, BB, B_CCC + Credit indices INDEX_IG & INDEX_SG
		{
			TradeID:               "CDS-MSFT-AAA",
			AssetClass:            SACCRClassCredit,
			HedgingSet:            "CREDIT_NA",
			CreditEntity:          "MSFT",
			RatingBucket:          SACCRRatingAAAAA, // 38 bps, rho=0.50
			AdjustedNotionalMinor: 20_000_000_00,
			MtMMinor:              40_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        50_000,
		},
		{
			TradeID:               "CDS-JPM-A",
			AssetClass:            SACCRClassCredit,
			HedgingSet:            "CREDIT_NA",
			CreditEntity:          "JPM",
			RatingBucket:          SACCRRatingA, // 42 bps, rho=0.50
			AdjustedNotionalMinor: 20_000_000_00,
			MtMMinor:              55_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        50_000,
		},
		{
			TradeID:               "CDS-BBB-CORP",
			AssetClass:            SACCRClassCredit,
			HedgingSet:            "CREDIT_NA",
			CreditEntity:          "CORP_BBB",
			RatingBucket:          SACCRRatingBBB, // 54 bps, rho=0.50
			AdjustedNotionalMinor: 25_000_000_00,
			MtMMinor:              80_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        50_000,
		},
		{
			TradeID:               "CDS-BB-CORP",
			AssetClass:            SACCRClassCredit,
			HedgingSet:            "CREDIT_NA",
			CreditEntity:          "CORP_BB",
			RatingBucket:          SACCRRatingBB, // 106 bps, rho=0.50
			AdjustedNotionalMinor: 15_000_000_00,
			MtMMinor:              -60_000_00,
			DeltaSignBps:          -10_000, // sold protection offset on systematic factor!
			EndYearsScaled:        50_000,
		},
		{
			TradeID:               "CDS-BCCC-CORP",
			AssetClass:            SACCRClassCredit,
			HedgingSet:            "CREDIT_NA",
			CreditEntity:          "CORP_DISTRESSED",
			RatingBucket:          SACCRRatingBCCC, // 600 bps, rho=0.50
			AdjustedNotionalMinor: 10_000_000_00,
			MtMMinor:              125_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        30_000,
		},
		{
			TradeID:               "CDS-CDX-IG",
			AssetClass:            SACCRClassCredit,
			HedgingSet:            "CDX_NA_IG",
			CreditEntity:          "CDX_NA_IG_S43",
			RatingBucket:          SACCRRatingIndexIG, // 38 bps, rho=0.80
			AdjustedNotionalMinor: 40_000_000_00,
			MtMMinor:              65_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        50_000,
		},
		{
			TradeID:               "CDS-CDX-HY",
			AssetClass:            SACCRClassCredit,
			HedgingSet:            "CDX_NA_HY",
			CreditEntity:          "CDX_NA_HY_S43",
			RatingBucket:          SACCRRatingIndexSG, // 106 bps, rho=0.80
			AdjustedNotionalMinor: 15_000_000_00,
			MtMMinor:              -45_000_00,
			DeltaSignBps:          -10_000,
			EndYearsScaled:        50_000,
		},
	}

	resBank20, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		NettingSetID:                      "NS-MULTI-ASSET-01",
		CounterpartyID:                    "DEUTDEFFXXX",
		BaseCurrency:                      "USD",
		Margined:                          false,
		NetHaircutAdjustedCollateralMinor: 500_000_00,
		CounterpartyRiskWeightBps:         2_000, // 20% bank RW
		Trades:                            trades,
	})
	if err != nil {
		t.Fatalf("multi-asset ComputeSACCRNettingSet failed: %v", err)
	}

	// Verify IR 3-bucket USD cross-bucket correlation reduces D_hs below |B1| + |B2| + |B3|
	if len(resBank20.IRHedgingSets) != 2 {
		t.Fatalf("expected 2 IR hedging sets (EUR, USD), got %d", len(resBank20.IRHedgingSets))
	}
	usdIR := resBank20.IRHedgingSets[1]
	if usdIR.HedgingSet != "USD" || usdIR.Bucket1EffectiveNotional <= 0 ||
		usdIR.Bucket2EffectiveNotional <= 0 || usdIR.Bucket3EffectiveNotional >= 0 {
		t.Fatalf("unexpected USD IR 3-bucket signs: %+v", usdIR)
	}
	absBucketSum := usdIR.Bucket1EffectiveNotional + usdIR.Bucket2EffectiveNotional - usdIR.Bucket3EffectiveNotional
	if usdIR.CorrelatedEffectiveNotional <= 0 || usdIR.CorrelatedEffectiveNotional >= absBucketSum {
		t.Fatalf("expected USD IR cross-bucket correlation to diversify effective notional (%d not in (0, %d))",
			usdIR.CorrelatedEffectiveNotional, absBucketSum)
	}

	// Verify FX intra-pair netting: EURUSD net = $40M -> 4% = $1,600,000.00; USDJPY = $25M -> 4% = $1,000,000.00; Total FX = $2,600,000.00
	if resBank20.FXAddOnMinor != 2_600_000_00 {
		t.Fatalf("expected exact FXAddOnMinor=$2,600,000.00 (260000000), got %d", resBank20.FXAddOnMinor)
	}

	// Verify Credit systematic/idiosyncratic diversification: CreditAddOnMinor < sum_k |SignedEntityAddOnMinor|
	var absCreditSum int64
	for _, ce := range resBank20.CreditEntities {
		if ce.SignedEntityAddOnMinor < 0 {
			absCreditSum -= ce.SignedEntityAddOnMinor
		} else {
			absCreditSum += ce.SignedEntityAddOnMinor
		}
	}
	if resBank20.CreditAddOnMinor <= 0 || resBank20.CreditAddOnMinor >= absCreditSum {
		t.Fatalf("expected Credit systematic/idiosyncratic diversification: CreditAddOn=%d absSum=%d",
			resBank20.CreditAddOnMinor, absCreditSum)
	}

	// Verify AggregateAddOn == IR + FX + Credit, EAD == ceil(1.4 * (RC + PFE)), RWA (20%), Pillar 1 (8%)
	if resBank20.AggregateAddOnMinor != resBank20.IRAddOnMinor+resBank20.FXAddOnMinor+resBank20.CreditAddOnMinor {
		t.Fatalf("AggregateAddOnMinor != IR+FX+Credit: %+v", resBank20)
	}
	expectedEAD := (SACCRAlphaBps*(resBank20.ReplacementCostMinor+resBank20.PFEMinor) + 9_999) / 10_000
	if resBank20.EADMinor != expectedEAD {
		t.Fatalf("EADMinor=%d != ceil(1.4*(RC+PFE))=%d", resBank20.EADMinor, expectedEAD)
	}
	expectedRWA20 := (resBank20.EADMinor*2_000 + 9_999) / 10_000
	expectedCap20 := (expectedRWA20*800 + 9_999) / 10_000
	if resBank20.CCR_RWAMinor != expectedRWA20 || resBank20.Pillar1CapitalMinor != expectedCap20 {
		t.Fatalf("unexpected 20%% RWA/Pillar1: got (%d, %d), want (%d, %d)",
			resBank20.CCR_RWAMinor, resBank20.Pillar1CapitalMinor, expectedRWA20, expectedCap20)
	}
	if resBank20.TotalSoldOptionPremiumMinor != 85_000_00 {
		t.Fatalf("expected TotalSoldOptionPremiumMinor=8500000, got %d", resBank20.TotalSoldOptionPremiumMinor)
	}

	// Verify 50% RW, 100% corporate RW, and 0% sovereign RW scale RWA proportionally while preserving AuditHash determinism under trade permutation!
	revTrades := make([]SACCRTrade, len(trades))
	for i := range trades {
		revTrades[i] = trades[len(trades)-1-i]
	}
	resRev, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		NettingSetID:                      "NS-MULTI-ASSET-01",
		CounterpartyID:                    "DEUTDEFFXXX",
		BaseCurrency:                      "USD",
		Margined:                          false,
		NetHaircutAdjustedCollateralMinor: 500_000_00,
		CounterpartyRiskWeightBps:         2_000,
		Trades:                            revTrades,
	})
	if err != nil {
		t.Fatalf("reversed ComputeSACCRNettingSet failed: %v", err)
	}
	if resRev.EADMinor != resBank20.EADMinor || resRev.AuditHashHex != resBank20.AuditHashHex || len(resRev.AuditHashHex) != 64 {
		t.Fatalf("SA-CCR not permutation-deterministic: (%d, %s) vs (%d, %s)",
			resBank20.EADMinor, resBank20.AuditHashHex, resRev.EADMinor, resRev.AuditHashHex)
	}

	resSov0, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
		NettingSetID:            "NS-SOV",
		BaseCurrency:            "KWD", // 3-decimal currency check
		ZeroRiskWeightSovereign: true,
		Trades: []SACCRTrade{
			{
				TradeID:               "FX-KWDUSD-1",
				AssetClass:            SACCRClassFX,
				HedgingSet:            "KWDUSD",
				AdjustedNotionalMinor: 10_000_000_000, // 10,000,000.000 KWD
				MtMMinor:              50_000_000,
				DeltaSignBps:          10_000,
				EndYearsScaled:        10_000,
			},
		},
	})
	if err != nil {
		t.Fatalf("KWD sovereign SA-CCR failed: %v", err)
	}
	if resSov0.EADMinor <= 0 || resSov0.CCR_RWAMinor != 0 || resSov0.Pillar1CapitalMinor != 0 {
		t.Fatalf("expected positive EAD with 0 RWA/Capital for 0%% sovereign, got %+v", resSov0)
	}

	// Verify strict error rejections on malformed SA-CCR requests
	badReqs := []SACCRNettingSetRequest{
		{BaseCurrency: "ZZZ", Trades: trades[:1]},
		{BaseCurrency: "USD", Trades: nil},
		{BaseCurrency: "USD", ThresholdMinor: -1, Trades: trades[:1]},
		{BaseCurrency: "USD", Trades: []SACCRTrade{{TradeID: "T1", AssetClass: "EQUITY", HedgingSet: "SPX", AdjustedNotionalMinor: 1000, DeltaSignBps: 10000, EndYearsScaled: 10000}}},
		{BaseCurrency: "USD", Trades: []SACCRTrade{{TradeID: "T1", AssetClass: SACCRClassFX, HedgingSet: "EURUSD", AdjustedNotionalMinor: 1000, DeltaSignBps: 0, EndYearsScaled: 10000}}},
		{BaseCurrency: "USD", Trades: []SACCRTrade{{TradeID: "T1", AssetClass: SACCRClassCredit, CreditEntity: "X", RatingBucket: "NR", AdjustedNotionalMinor: 1000, DeltaSignBps: 10000, EndYearsScaled: 10000}}},
	}
	for i, br := range badReqs {
		if _, err := ComputeSACCRNettingSet(br); !errors.Is(err, ErrInvalidSACCRRequest) {
			t.Fatalf("bad SA-CCR case %d expected ErrInvalidSACCRRequest, got %v", i, err)
		}
	}
}

func TestBACVAReducedAndHedgedPortfolioCapital(t *testing.T) {
	mkNS := func(id, cpty string, notional, mtm int64, rwBps, endYearsScaled int64) *SACCRNettingSetResult {
		res, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
			NettingSetID:              id,
			CounterpartyID:            cpty,
			BaseCurrency:              "USD",
			Margined:                  false,
			CounterpartyRiskWeightBps: rwBps,
			Trades: []SACCRTrade{
				{
					TradeID:               "TR-" + id,
					AssetClass:            SACCRClassIR,
					HedgingSet:            "USD",
					AdjustedNotionalMinor: notional,
					MtMMinor:              mtm,
					DeltaSignBps:          10_000,
					EndYearsScaled:        endYearsScaled,
				},
			},
		})
		if err != nil {
			t.Fatalf("mkNS(%s) failed: %v", id, err)
		}
		return res
	}

	nsBank := mkNS("NS-BANK-1", "CPTY_BANK_IG", 120_000_000_00, 1_500_000_00, 2_000, 50_000)
	nsCorpIG := mkNS("NS-CORP-IG", "CPTY_CORP_IG", 80_000_000_00, 900_000_00, 10_000, 30_000)
	nsCorpHY := mkNS("NS-CORP-HY", "CPTY_CORP_HY", 50_000_000_00, 700_000_00, 10_000, 40_000)

	cptyInputs := []BACVACounterpartyInput{
		{CounterpartyID: "CPTY_BANK_IG", NettingSet: nsBank, Sector: "FINANCIAL", Rating: "IG"},  // 500 bps
		{CounterpartyID: "CPTY_CORP_IG", NettingSet: nsCorpIG, Sector: "CORPORATE", Rating: "IG"}, // 300 bps
		{CounterpartyID: "CPTY_CORP_HY", NettingSet: nsCorpHY, Sector: "CORPORATE", Rating: "HY"}, // 700 bps
	}

	// 1. Reduced BA-CVA (no CVA hedges)
	unhedged, err := ComputeBACVACapital(BACVACapitalRequest{
		PortfolioID:    "PF-BACVA-01",
		BaseCurrency:   "USD",
		Counterparties: cptyInputs,
	})
	if err != nil {
		t.Fatalf("unhedged ComputeBACVACapital failed: %v", err)
	}
	if unhedged.Hedged || unhedged.KReducedMinor <= 0 || unhedged.KFullMinor != unhedged.KReducedMinor {
		t.Fatalf("unexpected unhedged BA-CVA metrics: %+v", unhedged)
	}
	// Systematic/idiosyncratic diversification (rho = 0.50 < 1.00) ensures K_reduced < sum(SCVA_c)
	if unhedged.KReducedMinor >= unhedged.TotalSCVAMinor {
		t.Fatalf("expected BA-CVA portfolio diversification: KReduced=%d >= TotalSCVA=%d",
			unhedged.KReducedMinor, unhedged.TotalSCVAMinor)
	}
	expectedCharge := (BACVADiscountScalarBps*unhedged.KFullMinor + 9_999) / 10_000
	expectedCVARWA := (25*expectedCharge + 1) / 2
	if unhedged.CVACapitalChargeMinor != expectedCharge || unhedged.CVARWAMinor != expectedCVARWA {
		t.Fatalf("unexpected CVA charge/RWA: got (%d, %d), want (%d, %d)",
			unhedged.CVACapitalChargeMinor, unhedged.CVARWAMinor, expectedCharge, expectedCVARWA)
	}
	if unhedged.TotalCCRandCVACapitalMinor != unhedged.TotalCCRPillar1CapitalMinor+unhedged.CVACapitalChargeMinor {
		t.Fatalf("TotalCCRandCVACapitalMinor conservation mismatch: %+v", unhedged)
	}

	// 2. Hedged BA-CVA: add direct single-name CDS on CPTY_CORP_HY (r=100%), affiliate single-name CDS on CPTY_BANK_IG (r=80%),
	//    and an IG index CDS hedge!
	hedged, err := ComputeBACVACapital(BACVACapitalRequest{
		PortfolioID:    "PF-BACVA-01",
		BaseCurrency:   "USD",
		Counterparties: cptyInputs,
		Hedges: []CVAHedge{
			{
				HedgeID:             "CDS-SN-HY-DIRECT",
				HedgeType:           CVAHedgeSingleName,
				CounterpartyID:      "CPTY_CORP_HY",
				NotionalMinor:       1_500_000_00, // matches un-alpha RC+PFE area of CPTY_CORP_HY
				MaturityYearsScaled: 40_000,
				CorrelationBps:      10_000, // 100% direct reference entity
			},
			{
				HedgeID:             "CDS-SN-BANK-AFFIL",
				HedgeType:           CVAHedgeSingleName,
				CounterpartyID:      "CPTY_BANK_IG",
				NotionalMinor:       3_000_000_00,
				MaturityYearsScaled: 50_000,
				CorrelationBps:      8_000, // 80% legally related affiliate (includes HMA basis risk!)
			},
			{
				HedgeID:                  "CDS-IDX-CDX-IG",
				HedgeType:                CVAHedgeIndex,
				NotionalMinor:            2_000_000_00,
				MaturityYearsScaled:      50_000,
				SupervisoryRiskWeightBps: 210, // 0.70 * 300 bps
			},
		},
	})
	if err != nil {
		t.Fatalf("hedged ComputeBACVACapital failed: %v", err)
	}
	if !hedged.Hedged {
		t.Fatalf("expected Hedged=true")
	}
	if hedged.KReducedMinor != unhedged.KReducedMinor {
		t.Fatalf("KReducedMinor must be invariant to hedges: hedged=%d vs unhedged=%d",
			hedged.KReducedMinor, unhedged.KReducedMinor)
	}
	if hedged.KHedgedMinor >= hedged.KReducedMinor || hedged.KFullMinor >= unhedged.KFullMinor {
		t.Fatalf("expected CDS CVA hedges to strictly reduce KHedged (%d) and KFull (%d) below KReduced (%d)",
			hedged.KHedgedMinor, hedged.KFullMinor, hedged.KReducedMinor)
	}
	// Verify MAR50 beta=0.25 regulatory floor: K_full >= ceil(0.25 * K_reduced)
	minBetaFloor := (BACVABetaBps*hedged.KReducedMinor + 9_999) / 10_000
	if hedged.KFullMinor < minBetaFloor {
		t.Fatalf("KFullMinor (%d) fell below 25%% beta floor (%d)", hedged.KFullMinor, minBetaFloor)
	}
	if hedged.CVACapitalChargeMinor >= unhedged.CVACapitalChargeMinor ||
		hedged.TotalCCRandCVACapitalMinor >= unhedged.TotalCCRandCVACapitalMinor {
		t.Fatalf("expected hedged CVA capital (%d) < unhedged CVA capital (%d)",
			hedged.CVACapitalChargeMinor, unhedged.CVACapitalChargeMinor)
	}

	// Reject malformed BA-CVA requests
	if _, err := ComputeBACVACapital(BACVACapitalRequest{BaseCurrency: "USD"}); !errors.Is(err, ErrInvalidBACVARequest) {
		t.Fatalf("expected ErrInvalidBACVARequest on empty counterparties, got %v", err)
	}
	if _, err := ComputeBACVACapital(BACVACapitalRequest{
		BaseCurrency:   "USD",
		Counterparties: cptyInputs[:1],
		Hedges:         []CVAHedge{{HedgeID: "H-BAD", HedgeType: CVAHedgeSingleName, CounterpartyID: "UNKNOWN", NotionalMinor: 1000, MaturityYearsScaled: 10000}},
	}); !errors.Is(err, ErrInvalidBACVARequest) {
		t.Fatalf("expected ErrInvalidBACVARequest on unknown hedge counterparty, got %v", err)
	}
}

func TestSACCRAndBACVALiveDeskEvaluationWithCSAAndUMRSIMM(t *testing.T) {
	t0 := time.Date(2026, 11, 16, 14, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-CAPITAL-080",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Institutional Treasury",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	if err := desk.FundNostro("USD", 50_000_000_00, "CAP-FUND-USD", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundNostro("EUR", 20_000_000_00, "CAP-FUND-EUR", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}
	if err := desk.FundCustody("USD", 20_000_000_00, "CAP-CUSTODY-UST", t0); err != nil {
		t.Fatalf("FundCustody USD failed: %v", err)
	}

	deutTrades := []SACCRTrade{
		{
			TradeID:               "DEUT-IRS-5Y",
			AssetClass:            SACCRClassIR,
			HedgingSet:            "USD",
			AdjustedNotionalMinor: 150_000_000_00,
			MtMMinor:              4_500_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        50_000,
		},
		{
			TradeID:               "DEUT-FX-EURUSD-1Y",
			AssetClass:            SACCRClassFX,
			HedgingSet:            "EURUSD",
			AdjustedNotionalMinor: 60_000_000_00,
			MtMMinor:              1_200_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        10_000,
		},
	}
	bnpaTrades := []SACCRTrade{
		{
			TradeID:               "BNPA-CDS-IG-5Y",
			AssetClass:            SACCRClassCredit,
			HedgingSet:            "CDX_IG",
			CreditEntity:          "CDX_NA_IG",
			RatingBucket:          SACCRRatingIndexIG,
			AdjustedNotionalMinor: 90_000_000_00,
			MtMMinor:              800_000_00,
			DeltaSignBps:          10_000,
			EndYearsScaled:        50_000,
		},
	}

	// 1. Baseline uncollateralized / unmargined desk capital evaluation
	baseReport, err := desk.EvaluateDeskCounterpartyCapital(DeskCapitalEvaluationRequest{
		EvaluationID: "EVAL-UNCOLLATERALIZED",
		BaseCurrency: "USD",
		Counterparties: []DeskCounterpartyCapitalInput{
			{
				CounterpartyID:            "DEUTDEFFXXX",
				CounterpartyRiskWeightBps: 2_000,
				CVASector:                 "FINANCIAL",
				CVARating:                 "IG",
				Trades:                    deutTrades,
			},
			{
				CounterpartyID:            "BNPAFRPPXXX",
				CounterpartyRiskWeightBps: 2_000,
				CVASector:                 "FINANCIAL",
				CVARating:                 "IG",
				Trades:                    bnpaTrades,
			},
		},
	})
	if err != nil {
		t.Fatalf("baseline EvaluateDeskCounterpartyCapital failed: %v", err)
	}

	// 2. Register live ISDA CSA (TH=$250k, MTA=$50k) and Tri-Party UMR SIMM agreements for DEUTDEFFXXX,
	//    then receive live CSA Variation Margin (USD_CASH $3M + UST_10Y $2M @ 2% haircut + EUR_CASH €1M @ 1.0800 & 8% FX haircut)
	//    AND receive $4,000,000.00 segregated UMR SIMM Initial Margin!
	if err := desk.RegisterCSAAgreement(CSAAgreement{
		AgreementID:                "CSA-DEUT-CAP",
		CounterpartyID:             "DEUTDEFFXXX",
		CounterpartyBIC:            "DEUTDEFFXXX",
		BaseCurrency:               "USD",
		ThresholdMinor:             250_000_00,
		MinimumTransferAmountMinor: 50_000_00,
		RoundingMinor:              10_000_00,
		EligibleCollateral: []CollateralHaircutSpec{
			{AssetCode: "USD_CASH", Currency: "USD", ValuationHaircutBps: 0},
			{AssetCode: "UST_10Y", Currency: "USD", ValuationHaircutBps: 200},
			{AssetCode: "EUR_CASH", Currency: "EUR", ValuationHaircutBps: 0, FXHaircutBps: 800},
		},
	}); err != nil {
		t.Fatalf("RegisterCSAAgreement failed: %v", err)
	}

	if err := desk.RegisterUMRCustodianAgreement(UMRCustodianAgreement{
		AgreementID:               "UMR-DEUT-CAP",
		CounterpartyID:            "DEUTDEFFXXX",
		CounterpartyBIC:           "DEUTDEFFXXX",
		CustodianBIC:              "IRVTUS3NXXX",
		CustodianName:             "BNY Mellon Tri-Party",
		CustodianAccountRef:       "BNYM-DEUT-SEG-88",
		BaseCurrency:              "USD",
		EligibleCurrencies:        []string{"USD", "EUR"},
		UMRThresholdMinor:         50_000_000_00,
		MTAMinor:                  500_000_00,
		RoundingMinor:             10_000_00,
		RehypothecationProhibited: true,
	}); err != nil {
		t.Fatalf("RegisterUMRCustodianAgreement failed: %v", err)
	}

	// Counterparty delivers $3,000,000 USD_CASH, $2,000,000 UST_10Y (post-haircut $1,960,000), and €1,000,000 EUR_CASH (@1.08 * 0.92 = $993,600)
	for _, trf := range []CSACollateralTransferRequest{
		{TransferID: "CAP-CSA-HELD-USD", AgreementID: "CSA-DEUT-CAP", Direction: CollateralHeld, AssetCode: "USD_CASH", Currency: "USD", AmountMinor: 3_000_000_00, TransferredAt: t0.Add(time.Minute)},
		{TransferID: "CAP-CSA-HELD-UST", AgreementID: "CSA-DEUT-CAP", Direction: CollateralHeld, AssetCode: "UST_10Y", Currency: "USD", AmountMinor: 2_000_000_00, TransferredAt: t0.Add(2 * time.Minute)},
		{TransferID: "CAP-CSA-HELD-EUR", AgreementID: "CSA-DEUT-CAP", Direction: CollateralHeld, AssetCode: "EUR_CASH", Currency: "EUR", AmountMinor: 1_000_000_00, TransferredAt: t0.Add(3 * time.Minute)},
	} {
		if _, err := desk.PostCSACollateral(trf); err != nil {
			t.Fatalf("PostCSACollateral(%s) failed: %v", trf.TransferID, err)
		}
	}

	// Counterparty delivers $4,000,000.00 segregated UMR SIMM Held IM
	if _, err := desk.PostInitialMarginSIMM(SIMMCollateralTransferRequest{
		TransferID:    "CAP-SIMM-HELD-4M",
		AgreementID:   "UMR-DEUT-CAP",
		Direction:     CollateralHeld,
		Currency:      "USD",
		AmountMinor:   4_000_000_00,
		TransferredAt: t0.Add(4 * time.Minute),
		Reference:     "UMR-TRI-HELD-4M",
	}); err != nil {
		t.Fatalf("PostInitialMarginSIMM HELD failed: %v", err)
	}

	// 3. Re-evaluate live desk counterparty capital pulling CSA + UMR SIMM collateral + single-name CVA hedge!
	liveReport, err := desk.EvaluateDeskCounterpartyCapital(DeskCapitalEvaluationRequest{
		EvaluationID: "EVAL-LIVE-CSA-UMR",
		BaseCurrency: "USD",
		FXRatesToBase: map[string]int64{
			"EUR": 108_000_000, // 1.08000000 USD per EUR
		},
		Counterparties: []DeskCounterpartyCapitalInput{
			{
				AgreementID:               "CSA-DEUT-CAP",
				UMRAgreementID:            "UMR-DEUT-CAP",
				MPORDays:                  10,
				CounterpartyRiskWeightBps: 2_000,
				CVASector:                 "FINANCIAL",
				CVARating:                 "IG",
				Trades:                    deutTrades,
			},
			{
				CounterpartyID:            "BNPAFRPPXXX",
				CounterpartyRiskWeightBps: 2_000,
				CVASector:                 "FINANCIAL",
				CVARating:                 "IG",
				Trades:                    bnpaTrades,
			},
		},
		Hedges: []CVAHedge{
			{
				HedgeID:             "DESK-CVA-CDS-DEUT",
				HedgeType:           CVAHedgeSingleName,
				CounterpartyID:      "DEUTDEFFXXX",
				NotionalMinor:       500_000_00,
				MaturityYearsScaled: 50_000,
			},
		},
	})
	if err != nil {
		t.Fatalf("live EvaluateDeskCounterpartyCapital failed: %v", err)
	}

	deutLive := liveReport.CounterpartyResults[0]
	// Post-haircut CSA Held = $3,000,000 + $1,960,000 + $993,600 = $5,953,600.00!
	if deutLive.PostHaircutCSAHeldMinor != 5_953_600_00 {
		t.Fatalf("expected PostHaircutCSAHeldMinor=$5,953,600.00 (595360000), got %d", deutLive.PostHaircutCSAHeldMinor)
	}
	// Segregated Held IM = $4,000,000.00 -> NICA = $4,000,000.00; Total Net Collateral C = $9,953,600.00!
	if deutLive.SegregatedHeldIMMinor != 4_000_000_00 ||
		deutLive.NICAMinor != 4_000_000_00 ||
		deutLive.NetHaircutAdjustedCollateralMinor != 9_953_600_00 {
		t.Fatalf("unexpected DEUT UMR/collateral pull: %+v", deutLive)
	}
	// Gross MtM = $5,700,000.00 < C ($9,953,600.00) AND TH+MTA-NICA = $300k - $4M < 0 => RC == 0 and MultiplierBps < 10_000!
	if deutLive.SACCR.ReplacementCostMinor != 0 || deutLive.SACCR.MultiplierBps >= 10_000 {
		t.Fatalf("expected DEUT live RC=0 and over-collateralized MultiplierBps < 10000, got RC=%d mult=%d",
			deutLive.SACCR.ReplacementCostMinor, deutLive.SACCR.MultiplierBps)
	}

	if liveReport.TotalEADMinor >= baseReport.TotalEADMinor ||
		liveReport.TotalCCRRWAMinor >= baseReport.TotalCCRRWAMinor ||
		liveReport.CVACapitalChargeMinor >= baseReport.CVACapitalChargeMinor ||
		liveReport.TotalCCRandCVACapitalMinor >= baseReport.TotalCCRandCVACapitalMinor {
		t.Fatalf("expected live CSA+UMR+Hedge capital to strictly beat uncollateralized baseline: live=%+v vs base=%+v",
			liveReport, baseReport)
	}
}

func TestCamt052EncodeParseMultiCurrencyAndTamperValidation(t *testing.T) {
	creDt := time.Date(2026, 11, 16, 13, 30, 0, 0, time.UTC)

	type ccyCase struct {
		ccy        string
		iban       string
		otherID    string
		opbdSigned int64
		bookCrdt   int64
		bookDbit   int64
		pdngDbit   int64
		wantFmt    string
	}
	cases := []ccyCase{
		{
			ccy:        "JPY", // 0 decimals
			otherID:    "BOJ-JPY-NOSTRO-001",
			opbdSigned: 500_000_000,
			bookCrdt:   120_000_000,
			bookDbit:   45_000_000,
			pdngDbit:   10_000_000,
			wantFmt:    "575000000", // OPBD + 120M - 45M = 575,000,000 (no decimal point!)
		},
		{
			ccy:        "USD", // 2 decimals
			otherID:    "FED-ABA-021000021-USD",
			opbdSigned: 25_000_000_50,
			bookCrdt:   4_250_000_25,
			bookDbit:   1_100_000_75,
			pdngDbit:   500_000_00,
			wantFmt:    "28150000.00",
		},
		{
			ccy:        "KWD", // 3 decimals + valid IBAN
			iban:       "DE89370400440532013000",
			opbdSigned: 1_200_000_125, // 1,200,000.125 KWD
			bookCrdt:   300_000_500,
			bookDbit:   150_000_250,
			pdngDbit:   50_000_000,
			wantFmt:    "1350000.375",
		},
	}

	for _, tc := range cases {
		itbdSigned := tc.opbdSigned + tc.bookCrdt - tc.bookDbit
		itavSigned := itbdSigned - tc.pdngDbit
		xpcdSigned := itavSigned

		u1 := DeterministicUETR("camt052-crdt-" + tc.ccy)
		u2 := DeterministicUETR("camt052-dbit-" + tc.ccy)
		u3 := DeterministicUETR("camt052-pdng-" + tc.ccy)

		msg := BankToCustomerAccountReportV08{
			MessageID:              "CAMT052-MSG-" + tc.ccy,
			CreationDateTime:       creDt,
			ReportID:               "RPT-" + tc.ccy + "-01",
			ElectronicSeqNb:        7,
			ReportCreationDateTime: creDt,
			AccountIBAN:            tc.iban,
			AccountOtherID:         tc.otherID,
			Currency:               tc.ccy,
			ServicerBIC:            "DEUTDEFFXXX",
			Balances: []Camt052Balance{
				{TypeCode: Camt052BalOpeningBooked, SignedAmountMinor: tc.opbdSigned, Date: creDt},
				{TypeCode: Camt052BalInterimBooked, SignedAmountMinor: itbdSigned, Date: creDt},
				{TypeCode: Camt052BalInterimAvailable, SignedAmountMinor: itavSigned, Date: creDt},
				{TypeCode: Camt052BalExpected, SignedAmountMinor: xpcdSigned, Date: creDt},
			},
			Entries: []Camt052Entry{
				{
					EntryRef:        "NTRY-1-" + tc.ccy,
					AmountMinor:     tc.bookCrdt,
					CreditDebitInd:  "CRDT",
					Status:          "BOOK",
					BookingDate:     creDt,
					ValueDate:       creDt,
					AcctSvcrRef:     "SVCR-1",
					InstructionID:   "INSTR-1",
					EndToEndID:      "E2E-1",
					TxID:            "TX-1",
					UETR:            u1,
					DebtorAgentBIC:  "BNPAFRPPXXX",
					CreditorAgentBIC: "RAWGUS33XXX",
					RemittanceUstrd: "Intraday liquidity inflow",
				},
				{
					EntryRef:        "NTRY-2-" + tc.ccy,
					AmountMinor:     tc.bookDbit,
					CreditDebitInd:  "DBIT",
					Status:          "BOOK",
					BookingDate:     creDt,
					ValueDate:       creDt,
					EndToEndID:      "E2E-2",
					UETR:            u2,
					DebtorAgentBIC:  "RAWGUS33XXX",
					CreditorAgentBIC: "CHASUS33XXX",
				},
				{
					EntryRef:       "NTRY-3-PDNG-" + tc.ccy,
					AmountMinor:    tc.pdngDbit,
					CreditDebitInd: "DBIT",
					Status:         "PDNG", // pending hold reduces ITAV without shifting booked ITBD!
					BookingDate:    creDt,
					ValueDate:      creDt,
					EndToEndID:     "E2E-3",
					UETR:           u3,
				},
			},
		}

		xmlBytes, err := EncodeISO20022Camt052(msg)
		if err != nil {
			t.Fatalf("%s EncodeISO20022Camt052 failed: %v", tc.ccy, err)
		}
		if !bytes.Contains(xmlBytes, []byte(ISO20022Camt052Namespace)) ||
			!bytes.Contains(xmlBytes, []byte(">"+tc.wantFmt+"<")) {
			t.Fatalf("%s camt.052 XML missing namespace or exact formatted ITBD %q:\n%s",
				tc.ccy, tc.wantFmt, string(xmlBytes))
		}

		parsed, err := ParseISO20022Camt052(xmlBytes)
		if err != nil {
			t.Fatalf("%s ParseISO20022Camt052 failed: %v", tc.ccy, err)
		}
		if parsed.MessageID != msg.MessageID ||
			parsed.ReportID != msg.ReportID ||
			parsed.ElectronicSeqNb != 7 ||
			parsed.Currency != tc.ccy ||
			parsed.ServicerBIC != "DEUTDEFFXXX" ||
			len(parsed.Balances) != 4 ||
			len(parsed.Entries) != 3 {
			t.Fatalf("%s round-trip header/count mismatch: %+v", tc.ccy, parsed)
		}
		if parsed.Balances[1].TypeCode != Camt052BalInterimBooked || parsed.Balances[1].SignedAmountMinor != itbdSigned {
			t.Fatalf("%s ITBD mismatch: got %+v, want %d", tc.ccy, parsed.Balances[1], itbdSigned)
		}
		if parsed.TransactionsSummary == nil ||
			parsed.TransactionsSummary.TotalEntriesCount != 3 ||
			parsed.TransactionsSummary.CreditEntriesCount != 1 ||
			parsed.TransactionsSummary.DebitEntriesCount != 2 ||
			parsed.TransactionsSummary.TotalAbsSumMinor != tc.bookCrdt+tc.bookDbit+tc.pdngDbit {
			t.Fatalf("%s unexpected TransactionsSummary: %+v", tc.ccy, parsed.TransactionsSummary)
		}

		// Tamper checks on encoded XML:
		// (a) Wrong namespace
		badNS := bytes.ReplaceAll(xmlBytes, []byte(ISO20022Camt052Namespace), []byte(ISO20022Camt053Namespace))
		if _, err := ParseISO20022Camt052(badNS); !errors.Is(err, ErrInvalidISO20022) {
			t.Fatalf("%s expected ErrInvalidISO20022 on wrong namespace, got %v", tc.ccy, err)
		}
		// (b) Invalid UETR (non-UUIDv4)
		badUETR := bytes.ReplaceAll(xmlBytes, []byte(u1), []byte("00000000-0000-1000-8000-000000000000"))
		if _, err := ParseISO20022Camt052(badUETR); !errors.Is(err, ErrInvalidISO20022) {
			t.Fatalf("%s expected ErrInvalidISO20022 on invalid UETR, got %v", tc.ccy, err)
		}
		// (c) Tampered TxsSummry NbOfNtries
		badCount := bytes.Replace(xmlBytes, []byte("<NbOfNtries>3</NbOfNtries>"), []byte("<NbOfNtries>9</NbOfNtries>"), 1)
		if _, err := ParseISO20022Camt052(badCount); !errors.Is(err, ErrInvalidISO20022) {
			t.Fatalf("%s expected ErrInvalidISO20022 on tampered TxsSummry count, got %v", tc.ccy, err)
		}
		// (d) Tampered ITBD breaking OPBD + sum(BOOK) == ITBD conservation
		tamperedITBD := msg
		tamperedITBD.Balances = append([]Camt052Balance(nil), msg.Balances...)
		tamperedITBD.Balances[1].SignedAmountMinor = itbdSigned + 1
		if _, err := EncodeISO20022Camt052(tamperedITBD); !errors.Is(err, ErrInvalidISO20022) {
			t.Fatalf("%s expected EncodeISO20022Camt052 to reject unbalanced ITBD, got %v", tc.ccy, err)
		}
	}

	// Verify exact decimal-scale enforcement on ParseISO20022Camt052 (JPY must reject ".00"; KWD must reject 2 decimals)
	jpyMsg := BankToCustomerAccountReportV08{
		MessageID:        "JPY-SCALE-TEST",
		CreationDateTime: creDt,
		ReportID:         "JPY-RPT-1",
		ElectronicSeqNb:  1,
		AccountOtherID:   "BOJ-ACCT",
		Currency:         "JPY",
		Balances:         []Camt052Balance{{TypeCode: Camt052BalInterimBooked, SignedAmountMinor: 1000}},
	}
	jpyXML, err := EncodeISO20022Camt052(jpyMsg)
	if err != nil {
		t.Fatalf("jpyMsg encode failed: %v", err)
	}
	badJPYScale := bytes.Replace(jpyXML, []byte(">1000<"), []byte(">1000.00<"), 1)
	if _, err := ParseISO20022Camt052(badJPYScale); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected JPY .00 scale violation to fail with ErrInvalidISO20022, got %v", err)
	}
	if !strings.Contains(string(jpyXML), ISO20022Camt052Namespace) {
		t.Fatalf("missing camt.052 namespace")
	}
}

func TestLiquiditySweepExcessDeficitRepoIdempotencyAndConservation(t *testing.T) {
	t0 := time.Date(2026, 11, 16, 15, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-SWEEP-080",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY", "KWD"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	// 1. Policy validation rejections
	badPolicies := []LiquiditySweepPolicy{
		{Currency: "ZZZ", LowerFloorMinor: 100, TargetBalanceMinor: 200, UpperBandMinor: 300, MinSweepIncrementMinor: 10, CentralBankBIC: "FRNYUS33XXX"},
		{Currency: "USD", LowerFloorMinor: 500, TargetBalanceMinor: 500, UpperBandMinor: 900, MinSweepIncrementMinor: 10, CentralBankBIC: "FRNYUS33XXX"},
		{Currency: "USD", LowerFloorMinor: 200, TargetBalanceMinor: 900, UpperBandMinor: 900, MinSweepIncrementMinor: 10, CentralBankBIC: "FRNYUS33XXX"},
		{Currency: "USD", LowerFloorMinor: 200, TargetBalanceMinor: 500, UpperBandMinor: 900, MinSweepIncrementMinor: 0, CentralBankBIC: "FRNYUS33XXX"},
		{Currency: "USD", LowerFloorMinor: 200, TargetBalanceMinor: 500, UpperBandMinor: 900, MinSweepIncrementMinor: 10, CentralBankBIC: "BADBIC"},
		{Currency: "USD", LowerFloorMinor: 200, TargetBalanceMinor: 500, UpperBandMinor: 900, MinSweepIncrementMinor: 10, CentralBankBIC: "FRNYUS33XXX", NostroAccountID: "fx:eur:nostro_reserve"},
	}
	for i, bp := range badPolicies {
		if err := desk.ConfigureLiquiditySweepPolicy(bp); !errors.Is(err, ErrInvalidLiquiditySweepPolicy) {
			t.Fatalf("bad policy %d expected ErrInvalidLiquiditySweepPolicy, got %v", i, err)
		}
	}

	// Evaluation before policy configuration must return ErrLiquiditySweepPolicyNotFound
	if _, err := desk.EvaluateIntradayLiquiditySweep("USD"); !errors.Is(err, ErrLiquiditySweepPolicyNotFound) {
		t.Fatalf("expected ErrLiquiditySweepPolicyNotFound before configuration, got %v", err)
	}

	// 2. Configure USD, JPY (0-dec), and KWD (3-dec) target-band liquidity sweep policies
	if err := desk.ConfigureLiquiditySweepPolicy(LiquiditySweepPolicy{
		Currency:               "USD",
		LowerFloorMinor:        2_000_000_00, // $2.0M floor
		TargetBalanceMinor:     5_000_000_00, // $5.0M target
		UpperBandMinor:         8_000_000_00, // $8.0M upper band
		MinSweepIncrementMinor: 250_000_00,   // $250k integral sweep multiple
		DeskBIC:                "RAWGUS33XXX",
		CentralBankBIC:         "FRNYUS33XXX", // Federal Reserve Bank of New York
		NostroAccountID:        "FED-MASTER-RAWG-USD",
		FacilityAccountID:      "FED-RESERVE-FAC-USD",
		AllowIntradayRepoDraw:  true,
		MaxIntradayRepoMinor:   10_000_000_00,
		ClearingSystem:         "FDW",
	}); err != nil {
		t.Fatalf("ConfigureLiquiditySweepPolicy USD failed: %v", err)
	}

	// Fund USD Nostro ($9,620,000.00 > $8.0M UpperBand) and USD Central-Bank Facility ($3,000,000.00, idempotently)
	if err := desk.FundNostro("USD", 9_620_000_00, "SWEEP-FUND-USD-NOSTRO", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundCentralBankFacility("CB-FUND-USD-01", "USD", 3_000_000_00); err != nil {
		t.Fatalf("FundCentralBankFacility USD failed: %v", err)
	}
	// Idempotent replay of FundCentralBankFacility must not double-fund!
	if err := desk.FundCentralBankFacility("CB-FUND-USD-01", "USD", 3_000_000_00); err != nil {
		t.Fatalf("idempotent FundCentralBankFacility USD failed: %v", err)
	}
	if got := desk.SubLedger("USD").Balance(FXCentralBankFacilityAccountID("USD")); got != 3_000_000_00 {
		t.Fatalf("expected $3.0M central bank facility after idempotent replay, got %d", got)
	}

	// 3. EXCESS NOSTRO SWEEP: $9,620,000.00 > $8,000,000.00 -> raw excess $4,620,000.00 rounds DOWN to $4,500,000.00!
	//    Post-sweep Nostro = $5,120,000.00; Post-sweep Central Bank Facility = $7,500,000.00.
	evalExcess, err := desk.EvaluateIntradayLiquiditySweep("USD")
	if err != nil {
		t.Fatalf("EvaluateIntradayLiquiditySweep USD excess failed: %v", err)
	}
	if evalExcess.Action != LiquiditySweepActionExcessToFacility ||
		evalExcess.SweepAmountMinor != 4_500_000_00 ||
		evalExcess.ProjectedNostroMinor != 5_120_000_00 ||
		evalExcess.ProjectedFacilityMinor != 7_500_000_00 {
		t.Fatalf("unexpected USD excess evaluation: %+v", evalExcess)
	}

	execExcess, err := desk.ExecuteIntradayLiquiditySweep(LiquiditySweepExecutionRequest{
		SweepID:             "SWEEP-USD-EXCESS-01",
		Currency:            "USD",
		ExpectedAction:      LiquiditySweepActionExcessToFacility,
		ExpectedAmountMinor: 4_500_000_00,
		ExecutedAt:          t0.Add(time.Minute),
		Reference:           "EOD-PRE-WINDOW-SWEEP",
	})
	if err != nil {
		t.Fatalf("ExecuteIntradayLiquiditySweep excess failed: %v", err)
	}
	if execExcess.IdempotentReplay ||
		!execExcess.TrialBalanceOK ||
		!execExcess.BalanceSheetOK ||
		execExcess.OpeningNostroMinor != 9_620_000_00 ||
		execExcess.ClosingNostroMinor != 5_120_000_00 ||
		execExcess.ClosingFacilityMinor != 7_500_000_00 ||
		execExcess.ElectronicSeqNb != 1 {
		t.Fatalf("unexpected excess sweep result: %+v", execExcess)
	}

	// Parse emitted pacs.009 & camt.052 XML documents
	pacsExcess, err := ParseISO20022Pacs009(execExcess.OutboundPacs009XML)
	if err != nil {
		t.Fatalf("ParseISO20022Pacs009 on excess sweep failed: %v", err)
	}
	if pacsExcess.Transactions[0].AmountMinor != 4_500_000_00 ||
		pacsExcess.Transactions[0].DebtorFIBIC != "RAWGUS33XXX" ||
		pacsExcess.Transactions[0].CreditorFIBIC != "FRNYUS33XXX" {
		t.Fatalf("unexpected excess pacs.009 payload: %+v", pacsExcess.Transactions[0])
	}
	camtExcess, err := ParseISO20022Camt052(execExcess.IntradayCamt052XML)
	if err != nil {
		t.Fatalf("ParseISO20022Camt052 on excess sweep failed: %v", err)
	}
	if camtExcess.Balances[0].SignedAmountMinor != 9_620_000_00 ||
		camtExcess.Balances[1].SignedAmountMinor != 5_120_000_00 ||
		camtExcess.Balances[2].SignedAmountMinor != 5_120_000_00 ||
		len(camtExcess.Entries) != 1 ||
		camtExcess.Entries[0].CreditDebitInd != "DBIT" ||
		camtExcess.Entries[0].AmountMinor != 4_500_000_00 {
		t.Fatalf("unexpected excess camt.052 report: %+v", camtExcess)
	}

	// 4. Idempotent replay & conflict detection on SWEEP-USD-EXCESS-01
	replayExcess, err := desk.ExecuteIntradayLiquiditySweep(LiquiditySweepExecutionRequest{
		SweepID:             "SWEEP-USD-EXCESS-01",
		Currency:            "USD",
		ExpectedAction:      LiquiditySweepActionExcessToFacility,
		ExpectedAmountMinor: 4_500_000_00,
		ExecutedAt:          t0.Add(2 * time.Minute),
		Reference:           "EOD-PRE-WINDOW-SWEEP",
	})
	if err != nil {
		t.Fatalf("idempotent replay of SWEEP-USD-EXCESS-01 failed: %v", err)
	}
	if !replayExcess.IdempotentReplay || replayExcess.ElectronicSeqNb != 1 ||
		desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")) != 5_120_000_00 {
		t.Fatalf("idempotent replay mutated state or missed flag: %+v", replayExcess)
	}
	if _, err := desk.ExecuteIntradayLiquiditySweep(LiquiditySweepExecutionRequest{
		SweepID:             "SWEEP-USD-EXCESS-01",
		Currency:            "USD",
		ExpectedAction:      LiquiditySweepActionExcessToFacility,
		ExpectedAmountMinor: 4_000_000_00, // mutated amount!
		Reference:           "EOD-PRE-WINDOW-SWEEP",
	}); !errors.Is(err, ErrLiquiditySweepConflict) {
		t.Fatalf("expected ErrLiquiditySweepConflict on mutated SweepID replay, got %v", err)
	}

	// 5. WITHIN_TARGET_BAND: Nostro is now $5,120,000.00 inside [$2.0M, $8.0M]
	withinRes, err := desk.ExecuteIntradayLiquiditySweep(LiquiditySweepExecutionRequest{
		SweepID:    "SWEEP-USD-WITHIN-02",
		Currency:   "USD",
		ExecutedAt: t0.Add(3 * time.Minute),
	})
	if err != nil {
		t.Fatalf("WITHIN_TARGET_BAND sweep failed: %v", err)
	}
	if withinRes.Action != LiquiditySweepActionWithinTargetBand ||
		withinRes.SweepAmountMinor != 0 ||
		len(withinRes.OutboundPacs009XML) != 0 ||
		withinRes.ElectronicSeqNb != 2 {
		t.Fatalf("unexpected WITHIN_TARGET_BAND result: %+v", withinRes)
	}
	camtWithin, err := ParseISO20022Camt052(withinRes.IntradayCamt052XML)
	if err != nil || len(camtWithin.Entries) != 0 || camtWithin.Balances[1].SignedAmountMinor != 5_120_000_00 {
		t.Fatalf("unexpected WITHIN_TARGET_BAND camt.052: err=%v rpt=%+v", err, camtWithin)
	}

	// 6. DEFICIT NOSTRO DRAW WITH FACILITY + INTRADAY REPO SHORTFALL (tested on 3-decimal KWD and 0-decimal JPY):
	//    Configure KWD: Floor=1,000,000.000, Target=3,000,000.000, Upper=5,000,000.000, Increment=250,000.000 KWD.
	//    Fund KWD Nostro = 400,000.000 KWD (< 1.0M floor -> raw deficit 2,600,000.000 -> rounds UP to 2,750,000.000? Wait: 2.6M / 0.25M = 10.4 -> rounds UP to 11 * 250,000.000 = 2,750,000.000 KWD!).
	//    Fund KWD Central Bank Facility = 1,200,000.000 KWD -> Shortfall = 1,550,000.000 KWD from intraday_repo_facility!
	if err := desk.FundNostro("KWD", 400_000_000, "SWEEP-FUND-KWD-NOSTRO", t0); err != nil {
		t.Fatalf("FundNostro KWD failed: %v", err)
	}
	if err := desk.FundCentralBankFacility("CB-FUND-KWD-01", "KWD", 1_200_000_000); err != nil {
		t.Fatalf("FundCentralBankFacility KWD failed: %v", err)
	}

	// First configure KWD with AllowIntradayRepoDraw = false -> must reject with ErrInsufficientFacilityLiquidity!
	if err := desk.ConfigureLiquiditySweepPolicy(LiquiditySweepPolicy{
		Currency:               "KWD",
		LowerFloorMinor:        1_000_000_000,
		TargetBalanceMinor:     3_000_000_000,
		UpperBandMinor:         5_000_000_000,
		MinSweepIncrementMinor: 250_000_000,
		CentralBankBIC:         "CBKUWKWKWXXX"[:11], // 11-char BICFI: CBKUWKWKXXX
		NostroAccountID:        "DE89370400440532013000",
		AllowIntradayRepoDraw:  false,
	}); err != nil {
		t.Fatalf("ConfigureLiquiditySweepPolicy KWD (no repo) failed: %v", err)
	}
	if _, err := desk.EvaluateIntradayLiquiditySweep("KWD"); !errors.Is(err, ErrInsufficientFacilityLiquidity) {
		t.Fatalf("expected ErrInsufficientFacilityLiquidity when repo draw disabled, got %v", err)
	}

	// Enable AllowIntradayRepoDraw = true with tight cap 1,000,000.000 KWD (< 1,550,000.000 shortfall) -> still ErrInsufficientFacilityLiquidity!
	if err := desk.ConfigureLiquiditySweepPolicy(LiquiditySweepPolicy{
		Currency:               "KWD",
		LowerFloorMinor:        1_000_000_000,
		TargetBalanceMinor:     3_000_000_000,
		UpperBandMinor:         5_000_000_000,
		MinSweepIncrementMinor: 250_000_000,
		CentralBankBIC:         "CBKUWKWKXXX",
		NostroAccountID:        "DE89370400440532013000",
		FacilityAccountID:      "GB29NWBK60161331926819",
		AllowIntradayRepoDraw:  true,
		MaxIntradayRepoMinor:   1_000_000_000,
	}); err != nil {
		t.Fatalf("ConfigureLiquiditySweepPolicy KWD (tight cap) failed: %v", err)
	}
	if _, err := desk.EvaluateIntradayLiquiditySweep("KWD"); !errors.Is(err, ErrInsufficientFacilityLiquidity) {
		t.Fatalf("expected ErrInsufficientFacilityLiquidity when repo shortfall exceeds MaxIntradayRepoMinor, got %v", err)
	}

	// Raise MaxIntradayRepoMinor to 2,000,000.000 KWD and execute atomic facility + repo deficit topping!
	if err := desk.ConfigureLiquiditySweepPolicy(LiquiditySweepPolicy{
		Currency:               "KWD",
		LowerFloorMinor:        1_000_000_000,
		TargetBalanceMinor:     3_000_000_000,
		UpperBandMinor:         5_000_000_000,
		MinSweepIncrementMinor: 250_000_000,
		CentralBankBIC:         "CBKUWKWKXXX",
		NostroAccountID:        "DE89370400440532013000",
		FacilityAccountID:      "GB29NWBK60161331926819",
		AllowIntradayRepoDraw:  true,
		MaxIntradayRepoMinor:   2_000_000_000,
	}); err != nil {
		t.Fatalf("ConfigureLiquiditySweepPolicy KWD failed: %v", err)
	}

	execDeficit, err := desk.ExecuteIntradayLiquiditySweep(LiquiditySweepExecutionRequest{
		SweepID:             "SWEEP-KWD-DEFICIT-01",
		Currency:            "KWD",
		ExpectedAction:      LiquiditySweepActionDrawDeficitFromFacility,
		ExpectedAmountMinor: 2_750_000_000,
		ExecutedAt:          t0.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ExecuteIntradayLiquiditySweep KWD deficit failed: %v", err)
	}
	if execDeficit.FacilityTransferMinor != 1_200_000_000 ||
		execDeficit.IntradayRepoDrawMinor != 1_550_000_000 ||
		execDeficit.ClosingNostroMinor != 3_150_000_000 ||
		execDeficit.ClosingFacilityMinor != 0 ||
		execDeficit.ClosingRepoLiabilityMinor != 1_550_000_000 ||
		!execDeficit.TrialBalanceOK ||
		!execDeficit.BalanceSheetOK {
		t.Fatalf("unexpected KWD deficit + repo draw result: %+v", execDeficit)
	}

	pacsDeficit, err := ParseISO20022Pacs009(execDeficit.OutboundPacs009XML)
	if err != nil || pacsDeficit.Transactions[0].AmountMinor != 2_750_000_000 ||
		pacsDeficit.Transactions[0].DebtorFIBIC != "CBKUWKWKXXX" ||
		pacsDeficit.Transactions[0].CreditorFIBIC != "RAWGUS33XXX" {
		t.Fatalf("unexpected KWD deficit pacs.009: err=%v msg=%+v", err, pacsDeficit)
	}
	camtDeficit, err := ParseISO20022Camt052(execDeficit.IntradayCamt052XML)
	if err != nil || camtDeficit.AccountIBAN != "DE89370400440532013000" ||
		camtDeficit.Balances[0].SignedAmountMinor != 400_000_000 ||
		camtDeficit.Balances[1].SignedAmountMinor != 3_150_000_000 ||
		camtDeficit.Entries[0].CreditDebitInd != "CRDT" ||
		camtDeficit.Entries[0].AmountMinor != 2_750_000_000 {
		t.Fatalf("unexpected KWD deficit camt.052: err=%v rpt=%+v", err, camtDeficit)
	}

	// 7. Also execute a 0-decimal JPY excess sweep and verify TrialBalance & BalanceSheet across ALL currency subledgers!
	if err := desk.FundNostro("JPY", 950_000_000, "SWEEP-FUND-JPY-NOSTRO", t0); err != nil {
		t.Fatalf("FundNostro JPY failed: %v", err)
	}
	if err := desk.ConfigureLiquiditySweepPolicy(LiquiditySweepPolicy{
		Currency:               "JPY",
		LowerFloorMinor:        200_000_000,
		TargetBalanceMinor:     500_000_000,
		UpperBandMinor:         800_000_000,
		MinSweepIncrementMinor: 100_000_000,
		CentralBankBIC:         "BOJPJPJTXXX",
		NostroAccountID:        "BOJ-RAWG-JPY-01",
	}); err != nil {
		t.Fatalf("ConfigureLiquiditySweepPolicy JPY failed: %v", err)
	}
	jpyRes, err := desk.ExecuteIntradayLiquiditySweep(LiquiditySweepExecutionRequest{
		SweepID:    "SWEEP-JPY-EXCESS-01",
		Currency:   "JPY",
		ExecutedAt: t0.Add(6 * time.Minute),
	})
	if err != nil || jpyRes.SweepAmountMinor != 400_000_000 || jpyRes.ClosingNostroMinor != 550_000_000 {
		t.Fatalf("unexpected JPY sweep result: err=%v res=%+v", err, jpyRes)
	}

	snap := desk.Snapshot()
	if snap.Balances["USD"].CentralBankFacilityMinor != 7_500_000_00 ||
		snap.Balances["KWD"].IntradayRepoLiabilityMinor != 1_550_000_000 ||
		snap.Balances["JPY"].CentralBankFacilityMinor != 400_000_000 {
		t.Fatalf("Snapshot() missing central bank facility / intraday repo balances: %+v", snap.Balances)
	}

	for _, ccy := range []string{"USD", "EUR", "JPY", "KWD"} {
		sub := desk.SubLedger(ccy)
		tb, err := sub.TrialBalance(ccy)
		if err != nil || !tb.Balanced || tb.TotalDebitMinor != tb.TotalCreditMinor {
			t.Fatalf("%s TrialBalance broken: err=%v tb=%+v", ccy, err, tb)
		}
		bs, err := sub.BalanceSheet(ccy, time.Time{})
		if err != nil || !bs.Balanced {
			t.Fatalf("%s BalanceSheet broken: err=%v bs=%+v", ccy, err, bs)
		}
	}
}

func TestLiquiditySweepAndCapitalConcurrentRaceSafety(t *testing.T) {
	t0 := time.Date(2026, 11, 16, 16, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-RACE-080",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}
	if err := desk.FundNostro("USD", 12_000_000_00, "RACE-FUND-USD", t0); err != nil {
		t.Fatalf("FundNostro failed: %v", err)
	}
	if err := desk.FundCentralBankFacility("RACE-CB-USD", "USD", 10_000_000_00); err != nil {
		t.Fatalf("FundCentralBankFacility failed: %v", err)
	}
	if err := desk.ConfigureLiquiditySweepPolicy(LiquiditySweepPolicy{
		Currency:               "USD",
		LowerFloorMinor:        3_000_000_00,
		TargetBalanceMinor:     6_000_000_00,
		UpperBandMinor:         9_000_000_00,
		MinSweepIncrementMinor: 500_000_00,
		CentralBankBIC:         "FRNYUS33XXX",
		AllowIntradayRepoDraw:  true,
	}); err != nil {
		t.Fatalf("ConfigureLiquiditySweepPolicy failed: %v", err)
	}
	if err := desk.RegisterCSAAgreement(CSAAgreement{
		AgreementID:                "CSA-RACE-1",
		CounterpartyID:             "DEUTDEFFXXX",
		CounterpartyBIC:            "DEUTDEFFXXX",
		BaseCurrency:               "USD",
		ThresholdMinor:             100_000_00,
		MinimumTransferAmountMinor: 50_000_00,
		RoundingMinor:              10_000_00,
		EligibleCollateral:         []CollateralHaircutSpec{{AssetCode: "USD_CASH", Currency: "USD", ValuationHaircutBps: 0}},
	}); err != nil {
		t.Fatalf("RegisterCSAAgreement failed: %v", err)
	}

	var wg sync.WaitGroup
	// 8 goroutines concurrently replaying the SAME SweepID + 8 goroutines concurrently evaluating desk capital
	for g := 0; g < 8; g++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			res, err := desk.ExecuteIntradayLiquiditySweep(LiquiditySweepExecutionRequest{
				SweepID:    "RACE-SWEEP-SAME-ID",
				Currency:   "USD",
				ExecutedAt: t0.Add(time.Minute),
			})
			if err != nil {
				t.Errorf("concurrent ExecuteIntradayLiquiditySweep failed: %v", err)
				return
			}
			if res.SweepAmountMinor != 6_000_000_00 || res.ClosingNostroMinor != 6_000_000_00 {
				t.Errorf("unexpected concurrent sweep result: %+v", res)
			}
		}()
		go func(idx int) {
			defer wg.Done()
			rep, err := desk.EvaluateDeskCounterpartyCapital(DeskCapitalEvaluationRequest{
				EvaluationID: fmt.Sprintf("RACE-CAP-%d", idx),
				BaseCurrency: "USD",
				Counterparties: []DeskCounterpartyCapitalInput{
					{
						AgreementID:               "CSA-RACE-1",
						CounterpartyRiskWeightBps: 2_000,
						CVASector:                 "FINANCIAL",
						CVARating:                 "IG",
						Trades: []SACCRTrade{
							{
								TradeID:               "T-RACE-1",
								AssetClass:            SACCRClassIR,
								HedgingSet:            "USD",
								AdjustedNotionalMinor: 50_000_000_00,
								MtMMinor:              500_000_00,
								DeltaSignBps:          10_000,
								EndYearsScaled:        50_000,
							},
						},
					},
				},
			})
			if err != nil || rep.TotalEADMinor <= 0 {
				t.Errorf("concurrent EvaluateDeskCounterpartyCapital failed: err=%v rep=%+v", err, rep)
			}
		}(g)
	}
	wg.Wait()

	// Exactly ONE sweep of $6.0M must have executed on the USD subledger!
	if got := desk.SubLedger("USD").Balance(FXNostroReserveAccountID("USD")); got != 6_000_000_00 {
		t.Fatalf("expected USD Nostro=$6,000,000.00 after concurrent idempotent sweep, got %d", got)
	}
}

func BenchmarkComputeSACCRAndBACVA(b *testing.B) {
	tradesA := []SACCRTrade{
		{TradeID: "A-IR-1", AssetClass: SACCRClassIR, HedgingSet: "USD", AdjustedNotionalMinor: 120_000_000_00, MtMMinor: 1_400_000_00, DeltaSignBps: 10_000, EndYearsScaled: 50_000},
		{TradeID: "A-IR-2", AssetClass: SACCRClassIR, HedgingSet: "USD", AdjustedNotionalMinor: 60_000_000_00, MtMMinor: -500_000_00, DeltaSignBps: -10_000, EndYearsScaled: 100_000},
		{TradeID: "A-FX-1", AssetClass: SACCRClassFX, HedgingSet: "EURUSD", AdjustedNotionalMinor: 80_000_000_00, MtMMinor: 350_000_00, DeltaSignBps: 10_000, EndYearsScaled: 10_000},
		{TradeID: "A-CR-1", AssetClass: SACCRClassCredit, CreditEntity: "CDX_IG", RatingBucket: SACCRRatingIndexIG, AdjustedNotionalMinor: 50_000_000_00, MtMMinor: 120_000_00, DeltaSignBps: 10_000, EndYearsScaled: 50_000},
	}
	tradesB := []SACCRTrade{
		{TradeID: "B-IR-1", AssetClass: SACCRClassIR, HedgingSet: "EUR", AdjustedNotionalMinor: 90_000_000_00, MtMMinor: 900_000_00, DeltaSignBps: 10_000, EndYearsScaled: 30_000},
		{TradeID: "B-CR-1", AssetClass: SACCRClassCredit, CreditEntity: "CORP_BBB", RatingBucket: SACCRRatingBBB, AdjustedNotionalMinor: 35_000_000_00, MtMMinor: 210_000_00, DeltaSignBps: 10_000, EndYearsScaled: 50_000},
	}
	hedges := []CVAHedge{
		{HedgeID: "H-SN-A", HedgeType: CVAHedgeSingleName, CounterpartyID: "DEUTDEFFXXX", NotionalMinor: 1_000_000_00, MaturityYearsScaled: 50_000, CorrelationBps: 10_000},
		{HedgeID: "H-IDX-1", HedgeType: CVAHedgeIndex, NotionalMinor: 1_500_000_00, MaturityYearsScaled: 50_000, SupervisoryRiskWeightBps: 210},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		nsA, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
			NettingSetID:                      "NS-BENCH-A",
			CounterpartyID:                    "DEUTDEFFXXX",
			BaseCurrency:                      "USD",
			Margined:                          true,
			MPORDays:                          10,
			ThresholdMinor:                    250_000_00,
			MinimumTransferAmountMinor:        50_000_00,
			NetHaircutAdjustedCollateralMinor: 2_500_000_00,
			SegregatedHeldIMMinor:             1_500_000_00,
			CounterpartyRiskWeightBps:         2_000,
			Trades:                            tradesA,
		})
		if err != nil {
			b.Fatal(err)
		}
		nsB, err := ComputeSACCRNettingSet(SACCRNettingSetRequest{
			NettingSetID:              "NS-BENCH-B",
			CounterpartyID:            "BNPAFRPPXXX",
			BaseCurrency:              "USD",
			Margined:                  false,
			CounterpartyRiskWeightBps: 5_000,
			Trades:                    tradesB,
		})
		if err != nil {
			b.Fatal(err)
		}
		cva, err := ComputeBACVACapital(BACVACapitalRequest{
			PortfolioID:  "PF-BENCH",
			BaseCurrency: "USD",
			Counterparties: []BACVACounterpartyInput{
				{CounterpartyID: "DEUTDEFFXXX", NettingSet: nsA, Sector: "FINANCIAL", Rating: "IG"},
				{CounterpartyID: "BNPAFRPPXXX", NettingSet: nsB, Sector: "FINANCIAL", Rating: "IG"},
			},
			Hedges: hedges,
		})
		if err != nil || cva.TotalCCRandCVACapitalMinor <= 0 {
			b.Fatalf("benchmark BA-CVA failed: %v", err)
		}
	}
}

func BenchmarkExecuteIntradayLiquiditySweepCamt052(b *testing.B) {
	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-BENCH-SWEEP",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		b.Fatal(err)
	}
	if err := desk.ConfigureLiquiditySweepPolicy(LiquiditySweepPolicy{
		Currency:               "USD",
		LowerFloorMinor:        2_000_000_00,
		TargetBalanceMinor:     5_000_000_00,
		UpperBandMinor:         8_000_000_00,
		MinSweepIncrementMinor: 250_000_00,
		CentralBankBIC:         "FRNYUS33XXX",
		NostroAccountID:        "FED-RAWG-USD-001",
		FacilityAccountID:      "FED-FAC-USD-001",
		AllowIntradayRepoDraw:  true,
	}); err != nil {
		b.Fatal(err)
	}
	// Pre-fund ample Nostro so each iteration funds +$4M above band and sweeps $4M into central bank facility
	if err := desk.FundNostro("USD", 5_000_000_00, "BENCH-INIT-NOSTRO", t0); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fundKey := fmt.Sprintf("BENCH-INFLOW-%d", i)
		if err := desk.FundNostro("USD", 4_000_000_00, fundKey, t0); err != nil {
			b.Fatal(err)
		}
		sweepID := fmt.Sprintf("BENCH-SWEEP-%d", i)
		res, err := desk.ExecuteIntradayLiquiditySweep(LiquiditySweepExecutionRequest{
			SweepID:    sweepID,
			Currency:   "USD",
			ExecutedAt: t0,
		})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ParseISO20022Camt052(res.IntradayCamt052XML); err != nil {
			b.Fatal(err)
		}
	}
}
