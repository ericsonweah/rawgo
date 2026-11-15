package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFRTBSBMMultiScenarioDeltaVegaCurvatureAndDeterminism(t *testing.T) {
	// 1. Directional (long-only) multi-asset portfolio:
	//    Positive correlations amplify variance, so HIGH scenario > MEDIUM > LOW, binding HIGH.
	directional := FRTBSBMPortfolio{
		PortfolioID:       "PORT-DIRECTIONAL-01",
		ReportingCurrency: "USD",
		Sensitivities: []FRTBSensitivity{
			// FX Delta: Long $10M EURUSD & Long $8M GBPUSD (15% RW -> WS = $1.5M, $1.2M; gamma = 0.60)
			{
				InstrumentID:     "FX-FWD-EUR",
				RiskClass:        FRTBRiskClassFX,
				RiskMeasure:      FRTBMeasureDelta,
				Bucket:           "EUR",
				RiskFactor:       "EURUSD",
				SensitivityMinor: 10_000_000_00,
			},
			{
				InstrumentID:     "FX-FWD-GBP",
				RiskClass:        FRTBRiskClassFX,
				RiskMeasure:      FRTBMeasureDelta,
				Bucket:           "GBP",
				RiskFactor:       "GBPUSD",
				SensitivityMinor: 8_000_000_00,
			},
			// GIRR Delta: USD OIS 2Y (+$5,000/bp DV01) and 10Y (+$8,000/bp DV01), plus EUR OIS 5Y (+$4,000/bp DV01)
			{
				InstrumentID:          "IRS-USD-2Y",
				RiskClass:             FRTBRiskClassGIRR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "USD",
				Curve:                 "OIS",
				Tenor:                 "2Y",
				PerBpSensitivityMinor: 5_000_00,
			},
			{
				InstrumentID:          "IRS-USD-10Y",
				RiskClass:             FRTBRiskClassGIRR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "USD",
				Curve:                 "OIS",
				Tenor:                 "10Y",
				PerBpSensitivityMinor: 8_000_00,
			},
			{
				InstrumentID:          "IRS-EUR-5Y",
				RiskClass:             FRTBRiskClassGIRR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "EUR",
				Curve:                 "OIS",
				Tenor:                 "5Y",
				PerBpSensitivityMinor: 4_000_00,
			},
			// CSR Delta: IG Financial ("3" / "IG_FIN") & IG Industrial ("4" / "IG_IND")
			{
				InstrumentID:          "CDS-BANK-A-5Y",
				RiskClass:             FRTBRiskClassCSR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "IG_FIN",
				RiskFactor:            "BANK_ALPHA",
				Curve:                 "CDS",
				Tenor:                 "5Y",
				PerBpSensitivityMinor: 2_000_00,
			},
			{
				InstrumentID:          "CDS-BANK-B-10Y",
				RiskClass:             FRTBRiskClassCSR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "IG_FIN",
				RiskFactor:            "BANK_BETA",
				Curve:                 "BOND",
				Tenor:                 "10Y",
				PerBpSensitivityMinor: 1_500_00,
			},
			{
				InstrumentID:          "CDS-IND-C-5Y",
				RiskClass:             FRTBRiskClassCSR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "IG_IND",
				RiskFactor:            "IND_GAMMA",
				Curve:                 "CDS",
				Tenor:                 "5Y",
				PerBpSensitivityMinor: 1_800_00,
			},
			// FX Vega: Short/Long vol across 0.5Y & 5Y option maturities (100% RW)
			{
				InstrumentID:     "FX-OPT-EUR-6M",
				RiskClass:        FRTBRiskClassFX,
				RiskMeasure:      FRTBMeasureVega,
				Bucket:           "EUR",
				RiskFactor:       "EURUSD",
				OptionMaturity:   "0.5Y",
				SensitivityMinor: 250_000_00,
			},
			{
				InstrumentID:     "FX-OPT-EUR-5Y",
				RiskClass:        FRTBRiskClassFX,
				RiskMeasure:      FRTBMeasureVega,
				Bucket:           "EUR",
				RiskFactor:       "EURUSD",
				OptionMaturity:   "5Y",
				SensitivityMinor: 200_000_00,
			},
			// FX Curvature: Short-gamma EURUSD barrier/straddle book:
			// s_k = -$2,000,000, RW = 15% => RW * s_k = -$300,000.
			// Upward +15% shock PnL = -$480,000 => CVR^+ = -480k - (-300k) = -$180,000.
			// Downward -15% shock PnL = +$90,000 => CVR^- = +90k + (-300k) = -$210,000.
			// CVR_k = -min(-180k, -210k) = +$210,000!
			{
				InstrumentID:          "FX-SHORT-STRADDLE-EUR",
				RiskClass:             FRTBRiskClassFX,
				RiskMeasure:           FRTBMeasureCurvature,
				Bucket:                "EUR",
				RiskFactor:            "EURUSD",
				SensitivityMinor:      -2_000_000_00,
				UpwardShockPnLMinor:   -480_000_00,
				DownwardShockPnLMinor: 90_000_00,
			},
			// Purely linear swap passed to Curvature: Up = +RW*s_k, Down = -RW*s_k => CVR_k == 0!
			{
				InstrumentID:          "FX-LINEAR-FORWARD-JPY",
				RiskClass:             FRTBRiskClassFX,
				RiskMeasure:           FRTBMeasureCurvature,
				Bucket:                "JPY",
				RiskFactor:            "JPYUSD",
				SensitivityMinor:      1_000_000_00,
				UpwardShockPnLMinor:   150_000_00,
				DownwardShockPnLMinor: -150_000_00,
			},
		},
	}

	resDir, err := ComputeFRTBSBMCapital(directional)
	if err != nil {
		t.Fatalf("ComputeFRTBSBMCapital(directional) failed: %v", err)
	}
	if resDir.PrecisionDigits != 30 {
		t.Fatalf("PrecisionDigits = %d, want 30", resDir.PrecisionDigits)
	}
	if !(resDir.HighScenarioMinor > resDir.MediumScenarioMinor && resDir.MediumScenarioMinor > resDir.LowScenarioMinor) {
		t.Fatalf("directional portfolio expected HIGH (%d) > MEDIUM (%d) > LOW (%d)",
			resDir.HighScenarioMinor, resDir.MediumScenarioMinor, resDir.LowScenarioMinor)
	}
	if resDir.BindingScenario != FRTBScenarioHigh || resDir.TotalCapitalMinor != resDir.HighScenarioMinor {
		t.Fatalf("expected BindingScenario=HIGH (%d), got %s (%d)",
			resDir.HighScenarioMinor, resDir.BindingScenario, resDir.TotalCapitalMinor)
	}

	// Verify exact standalone FX Curvature charge = $210,000.00 (21_000_000 cents), and linear JPY curvature = 0!
	medFX := resDir.Scenarios[FRTBScenarioMedium].ByRiskClass[FRTBRiskClassFX]
	if medFX.CurvatureMinor != 210_000_00 {
		t.Fatalf("FX CurvatureMinor = %d, want 21000000 ($210,000.00)", medFX.CurvatureMinor)
	}
	if len(medFX.CurvBuckets) != 1 || medFX.CurvBuckets[0].Bucket != "EUR" {
		t.Fatalf("expected only nonlinear EUR curvature bucket (linear JPY must net to 0), got %+v", medFX.CurvBuckets)
	}

	// Verify permutation invariance (reversed sensitivity slice yields identical AuditHashHex & minor amounts).
	reversed := directional
	reversed.Sensitivities = make([]FRTBSensitivity, len(directional.Sensitivities))
	for i := range directional.Sensitivities {
		reversed.Sensitivities[i] = directional.Sensitivities[len(directional.Sensitivities)-1-i]
	}
	resRev, err := ComputeFRTBSBMCapital(reversed)
	if err != nil {
		t.Fatalf("ComputeFRTBSBMCapital(reversed) failed: %v", err)
	}
	if resRev.AuditHashHex != resDir.AuditHashHex || resRev.TotalCapitalMinor != resDir.TotalCapitalMinor {
		t.Fatalf("FRTB-SBM permutation drift: %s (%d) != %s (%d)",
			resRev.AuditHashHex, resRev.TotalCapitalMinor, resDir.AuditHashHex, resDir.TotalCapitalMinor)
	}

	// 2. Relative-value hedged portfolio (long EUR vs short GBP FX; 2s10s steepener GIRR):
	//    Lower correlation weakens the cross-factor/cross-bucket hedge offset, so LOW scenario > MEDIUM > HIGH!
	hedged := FRTBSBMPortfolio{
		PortfolioID:       "PORT-HEDGED-RV-02",
		ReportingCurrency: "USD",
		Sensitivities: []FRTBSensitivity{
			{
				RiskClass:        FRTBRiskClassFX,
				RiskMeasure:      FRTBMeasureDelta,
				Bucket:           "EUR",
				RiskFactor:       "EURUSD",
				SensitivityMinor: 10_000_000_00,
			},
			{
				RiskClass:        FRTBRiskClassFX,
				RiskMeasure:      FRTBMeasureDelta,
				Bucket:           "GBP",
				RiskFactor:       "GBPUSD",
				SensitivityMinor: -10_000_000_00,
			},
			{
				RiskClass:             FRTBRiskClassGIRR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "USD",
				Curve:                 "OIS",
				Tenor:                 "2Y",
				PerBpSensitivityMinor: 10_000_00,
			},
			{
				RiskClass:             FRTBRiskClassGIRR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "USD",
				Curve:                 "OIS",
				Tenor:                 "10Y",
				PerBpSensitivityMinor: -11_818_00,
			},
		},
	}
	resHedged, err := ComputeFRTBSBMCapital(hedged)
	if err != nil {
		t.Fatalf("ComputeFRTBSBMCapital(hedged) failed: %v", err)
	}
	if !(resHedged.LowScenarioMinor > resHedged.MediumScenarioMinor && resHedged.MediumScenarioMinor > resHedged.HighScenarioMinor) {
		t.Fatalf("hedged RV portfolio expected LOW (%d) > MEDIUM (%d) > HIGH (%d)",
			resHedged.LowScenarioMinor, resHedged.MediumScenarioMinor, resHedged.HighScenarioMinor)
	}
	if resHedged.BindingScenario != FRTBScenarioLow || resHedged.TotalCapitalMinor != resHedged.LowScenarioMinor {
		t.Fatalf("expected BindingScenario=LOW (%d), got %s (%d)",
			resHedged.LowScenarioMinor, resHedged.BindingScenario, resHedged.TotalCapitalMinor)
	}
}

func TestFXTreasuryDeskEvaluateDeskFRTBCapitalLiveBridge(t *testing.T) {
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-FRTB-01",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "GBP", "JPY"},
		InstitutionBIC:      "CHASUS33XXX",
		InstitutionName:     "JPM Treasury Desk",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	if err := desk.FundNostro("USD", 20_000_000_00, "seed-usd", now); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}

	// Execute a CLS PvP trade selling $5,400,000 USD to buy €5,000,000 EUR at 1.08000000.
	quote, err := desk.CreateQuote(FXQuote{
		QuoteID:       "Q-EURUSD-FRTB",
		BaseCurrency:  "EUR",
		QuoteCurrency: "USD",
		MidScaled:     1_08000000,
		SpreadBps:     0,
		IssuedAt:      now,
		ExpiresAt:     now.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("IssueQuote failed: %v", err)
	}
	if _, err := desk.ExecutePvPSettlement(PvPSettlementRequest{
		SettlementID:    "PVP-FRTB-EUR-01",
		UETR:            DeterministicUETR("pvp-frtb-eur-01"),
		QuoteID:         quote.QuoteID,
		SellCurrency:    "USD",
		BuyCurrency:     "EUR",
		SellAmountMinor: 5_400_000_00,
		CounterpartyBIC: "DEUTDEFFXXX",
		SettledAt:       now.Add(10 * time.Second),
	}); err != nil {
		t.Fatalf("ExecutePvPSettlement failed: %v", err)
	}

	eval, err := desk.EvaluateDeskFRTBCapital(DeskFRTBEvaluationRequest{
		PortfolioID: "DESK-LIVE-BOOK",
		RatesToReporting: map[string]int64{
			"EUR": 1_10000000, // revalue €5,000,000 at 1.10 -> $5,500,000 FX Delta exposure!
			"GBP": 1_25000000,
			"JPY": 670000,
		},
		AdditionalSensitivities: []FRTBSensitivity{
			{
				InstrumentID:          "DESK-EUR-IRS-5Y",
				RiskClass:             FRTBRiskClassGIRR,
				RiskMeasure:           FRTBMeasureDelta,
				Bucket:                "EUR",
				Curve:                 "OIS",
				Tenor:                 "5Y",
				PerBpSensitivityMinor: 3_000_00, // $3,000/bp * 110 bps = $330,000 GIRR Delta
			},
		},
	})
	if err != nil {
		t.Fatalf("EvaluateDeskFRTBCapital failed: %v", err)
	}
	if eval.LiveFXExposureNativeMinor["EUR"] != 5_000_000_00 {
		t.Fatalf("LiveFXExposureNativeMinor[EUR] = %d, want 500000000", eval.LiveFXExposureNativeMinor["EUR"])
	}
	if eval.LiveFXSensitivityReportingMinor["EUR"] != 5_500_000_00 {
		t.Fatalf("LiveFXSensitivityReportingMinor[EUR] = %d, want 550000000", eval.LiveFXSensitivityReportingMinor["EUR"])
	}
	// Single-factor FX Delta ($5.5M * 15% = $825,000) + Single-factor GIRR Delta ($3k/bp * 110bp = $330,000) = $1,155,000!
	if eval.Capital.TotalCapitalMinor != 1_155_000_00 {
		t.Fatalf("TotalCapitalMinor = %d, want 115500000 ($1,155,000.00)", eval.Capital.TotalCapitalMinor)
	}
}

func TestISO20022Pacs004V09CorrespondentReturnAndRecallLifecycle(t *testing.T) {
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-PACS004-01",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "GBP"},
		InstitutionBIC:      "CHASUS33XXX",
		InstitutionName:     "Chase Correspondent NY",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	t0 := time.Date(2026, 11, 15, 9, 30, 0, 0, time.UTC)
	if err := desk.FundNostro("EUR", 5_000_000_00, "seed-eur", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}
	if err := desk.FundNostro("USD", 5_000_000_00, "seed-usd", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}

	// 1. Settle an outbound correspondent pacs.009 EUR wire (€1,000,000.00) and return it via pacs.004 (AC04 + €25.00 ChrgsInf).
	uetrAC04 := DeterministicUETR("wire-eur-ac04")
	wire1, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
		SettlementID:    "WIRE-EUR-AC04",
		UETR:            uetrAC04,
		Direction:       "OUTBOUND",
		Currency:        "EUR",
		AmountMinor:     1_000_000_00,
		CounterpartyBIC: "DEUTDEFFXXX",
		ClearingSystem:  "TGT",
		SettlementMethod: "CLRG",
		SettledAt:       t0.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("SettleCorrespondentPacs009(WIRE-EUR-AC04) failed: %v", err)
	}

	eurSub := desk.SubLedger("EUR")
	if got := eurSub.Balance(FXNostroReserveAccountID("EUR")); got != 4_000_000_00 {
		t.Fatalf("EUR Nostro after outbound wire = %d, want 400000000", got)
	}

	ret1, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:             "RTR-EUR-AC04-01",
		OriginalSettlementID: wire1.SettlementID,
		ReturnedAmountMinor:  999_975_00,
		ReturnChargeMinor:    25_00,
		ChargeBearer:         "SLEV",
		ReturnReasonCode:     ReasonClosedAccount, // "AC04"
		AdditionalInfo:       "Beneficiary correspondent account closed",
		SettlementMethod:     "CLRG",
		ClearingSystem:       "TGT",
		ReturnedAt:           t0.Add(15 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ExecutePaymentReturnPacs004(AC04) failed: %v", err)
	}
	if !ret1.TrialBalanceOK || ret1.RemainingReturnableMinor != 0 {
		t.Fatalf("unexpected ret1 state: %+v", ret1)
	}
	if got := eurSub.Balance(FXNostroReserveAccountID("EUR")); got != 4_999_975_00 {
		t.Fatalf("EUR Nostro after AC04 return = %d, want 499997500", got)
	}
	if got := eurSub.Balance(FXRecallReturnFeeAccountID("EUR")); got != 25_00 {
		t.Fatalf("EUR return fee expense = %d, want 2500", got)
	}

	// Verify canonical ISO 20022 pacs.004.001.09 XML elements & round-trip ParseISO20022Pacs004!
	xmlStr := string(ret1.Pacs004XML)
	for _, needle := range []string{
		`xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.004.001.09"`,
		`<OrgnlGrpInf>`,
		`<OrgnlEndToEndId>`,
		`<OrgnlUETR>` + uetrAC04 + `</OrgnlUETR>`,
		`<RtrdIntrBkSttlmAmt Ccy="EUR">999975.00</RtrdIntrBkSttlmAmt>`,
		`<ChrgsInf>`,
		`<Cd>AC04</Cd>`,
	} {
		if !strings.Contains(xmlStr, needle) {
			t.Fatalf("pacs.004 XML missing %q:\n%s", needle, xmlStr)
		}
	}
	parsed004, err := ParseISO20022Pacs004(ret1.Pacs004XML)
	if err != nil {
		t.Fatalf("ParseISO20022Pacs004 failed: %v", err)
	}
	if parsed004.OriginalGroupInfo == nil ||
		len(parsed004.Transactions) != 1 ||
		len(parsed004.Transactions[0].ChargesInfo) != 1 ||
		parsed004.Transactions[0].ChargesInfo[0].AmountMinor != 25_00 {
		t.Fatalf("unexpected parsed pacs.004 structure: %+v", parsed004)
	}

	// Idempotent replay with identical parameters returns IdempotentReplay == true without double-posting!
	replay1, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:             "RTR-EUR-AC04-01",
		OriginalSettlementID: wire1.SettlementID,
		ReturnedAmountMinor:  999_975_00,
		ReturnChargeMinor:    25_00,
		ChargeBearer:         "SLEV",
		ReturnReasonCode:     ReasonClosedAccount,
		SettlementMethod:     "CLRG",
		ClearingSystem:       "TGT",
	})
	if err != nil || !replay1.IdempotentReplay {
		t.Fatalf("expected idempotent replay on RTR-EUR-AC04-01, got res=%+v err=%v", replay1, err)
	}
	if got := eurSub.Balance(FXNostroReserveAccountID("EUR")); got != 4_999_975_00 {
		t.Fatalf("EUR Nostro mutated on idempotent replay: %d", got)
	}

	// Mutated parameter on same ReturnID must fail with ErrPaymentReturnConflict!
	if _, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:             "RTR-EUR-AC04-01",
		OriginalSettlementID: wire1.SettlementID,
		ReturnedAmountMinor:  500_000_00,
		ReturnReasonCode:     ReasonClosedAccount,
	}); !errors.Is(err, ErrPaymentReturnConflict) {
		t.Fatalf("expected ErrPaymentReturnConflict, got %v", err)
	}

	// Double-returning under a new ReturnID must fail with ErrPaymentReturnExceedsPrincipal!
	if _, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:             "RTR-EUR-AC04-DOUBLE",
		OriginalSettlementID: wire1.SettlementID,
		ReturnedAmountMinor:  1_00,
		ReturnReasonCode:     ReasonClosedAccount,
	}); !errors.Is(err, ErrPaymentReturnExceedsPrincipal) {
		t.Fatalf("expected ErrPaymentReturnExceedsPrincipal on double return, got %v", err)
	}

	// 2. Recall-linked return (`camt.056` -> `ExecutePaymentReturnPacs004` with `FOCR`):
	uetrFOCR := DeterministicUETR("wire-usd-focr")
	wire2, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
		SettlementID:    "WIRE-USD-FOCR",
		UETR:            uetrFOCR,
		Direction:       "OUTBOUND",
		Currency:        "USD",
		AmountMinor:     500_000_00,
		CounterpartyBIC: "BARCGB22XXX",
		SettledAt:       t0.Add(20 * time.Minute),
	})
	if err != nil {
		t.Fatalf("SettleCorrespondentPacs009(WIRE-USD-FOCR) failed: %v", err)
	}
	recallRec, _, err := desk.InitiatePaymentRecallCamt056(PaymentRecallRequest{
		RecallID:             "RCL-USD-FOCR-01",
		OriginalSettlementID: wire2.SettlementID,
		ReasonCode:           RecallReasonDuplicate,
		RequestedAt:          t0.Add(25 * time.Minute),
	})
	if err != nil {
		t.Fatalf("InitiatePaymentRecallCamt056 failed: %v", err)
	}
	usdSub := desk.SubLedger("USD")
	if got := usdSub.Balance(FXRecallClaimPendingAccountID("USD")); got != 500_000_00 {
		t.Fatalf("expected $500k recall claim pending suspense, got %d", got)
	}

	retFOCR, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:          "RTR-USD-FOCR-01",
		RecallID:          recallRec.RecallID,
		ReturnChargeMinor: 50_00, // $50 correspondent recall fee deducted -> $499,950.00 returned
		ReturnReasonCode:  ReasonFollowingCancellationRequest,
		ReturnedAt:        t0.Add(35 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ExecutePaymentReturnPacs004(FOCR) failed: %v", err)
	}
	if retFOCR.ReturnedInterbankAmtMinor != 499_950_00 || retFOCR.ReturnReasonCode != "FOCR" {
		t.Fatalf("unexpected retFOCR: %+v", retFOCR)
	}
	if got := usdSub.Balance(FXRecallClaimPendingAccountID("USD")); got != 0 {
		t.Fatalf("recall claim suspense must clear to 0 after FOCR pacs.004, got %d", got)
	}
	updatedRecall, ok := desk.GetPaymentRecall(recallRec.RecallID)
	if !ok || updatedRecall.Status != RecallStatusResolvedReturned {
		t.Fatalf("expected recall status RESOLVED_RETURNED, got %+v", updatedRecall)
	}
	// Attempting to resolve the already-settled recall via camt.029 must fail with ErrRecallStateConflict!
	if _, _, err := desk.ResolvePaymentRecallCamt029(PaymentRecallResolutionRequest{
		RecallID:           recallRec.RecallID,
		ConfirmationStatus: Camt029StatusCancelled,
	}); !errors.Is(err, ErrRecallStateConflict) {
		t.Fatalf("expected ErrRecallStateConflict when resolving pacs.004-settled recall, got %v", err)
	}

	// 3. Partial returns & over-principal guard on inbound correspondent wire (`OUTBOUND_RETURN` with RR04 / AM04):
	uetrIn := DeterministicUETR("wire-inbound-rr04")
	wireIn, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
		SettlementID:    "WIRE-IN-RR04",
		UETR:            uetrIn,
		Direction:       "INBOUND",
		Currency:        "GBP",
		AmountMinor:     200_000_00,
		CounterpartyBIC: "BARCGB22XXX",
		SettledAt:       t0.Add(40 * time.Minute),
	})
	if err != nil {
		t.Fatalf("SettleCorrespondentPacs009(INBOUND GBP) failed: %v", err)
	}
	// Returning > principal must fail
	if _, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:             "RTR-GBP-OVER",
		OriginalSettlementID: wireIn.SettlementID,
		ReturnedAmountMinor:  200_000_01,
		ReturnReasonCode:     ReasonRegulatoryBlocked, // "RR04"
	}); !errors.Is(err, ErrPaymentReturnExceedsPrincipal) {
		t.Fatalf("expected ErrPaymentReturnExceedsPrincipal, got %v", err)
	}
	// Partial return 1 (£120,000) + Partial return 2 (£79,980 + £20 charge = £80,000) succeeds; 3rd return fails!
	if _, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:             "RTR-GBP-PART1",
		OriginalSettlementID: wireIn.SettlementID,
		ReturnedAmountMinor:  120_000_00,
		ReturnReasonCode:     ReasonRegulatoryBlocked,
		ReturnedAt:           t0.Add(45 * time.Minute),
	}); err != nil {
		t.Fatalf("partial return 1 failed: %v", err)
	}
	part2, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:             "RTR-GBP-PART2",
		OriginalSettlementID: wireIn.SettlementID,
		ReturnedAmountMinor:  79_980_00,
		ReturnChargeMinor:    20_00,
		ReturnReasonCode:     ReasonInsufficientPrefundedLiquidity, // "AM04"
		ReturnedAt:           t0.Add(50 * time.Minute),
	})
	if err != nil {
		t.Fatalf("partial return 2 failed: %v", err)
	}
	if part2.RemainingReturnableMinor != 0 || !part2.TrialBalanceOK {
		t.Fatalf("expected 0 remaining after part2, got %+v", part2)
	}
	if !bytes.Contains(part2.Pacs004XML, []byte("<Cd>AM04</Cd>")) {
		t.Fatalf("expected AM04 in part2 XML")
	}

	// Unknown UETR must fail with ErrPaymentReturnTargetNotFound
	if _, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
		ReturnID:            "RTR-UNKNOWN",
		OriginalUETR:        DeterministicUETR("nonexistent-wire"),
		ReturnedAmountMinor: 100_00,
		ReturnReasonCode:    ReasonClosedAccount,
	}); !errors.Is(err, ErrPaymentReturnTargetNotFound) {
		t.Fatalf("expected ErrPaymentReturnTargetNotFound, got %v", err)
	}
}

func BenchmarkComputeFRTBSBMCapital(b *testing.B) {
	portfolio := FRTBSBMPortfolio{
		PortfolioID:       "BENCH-FRTB-SBM",
		ReportingCurrency: "USD",
		Sensitivities: []FRTBSensitivity{
			{RiskClass: FRTBRiskClassFX, RiskMeasure: FRTBMeasureDelta, Bucket: "EUR", RiskFactor: "EURUSD", SensitivityMinor: 10_000_000_00},
			{RiskClass: FRTBRiskClassFX, RiskMeasure: FRTBMeasureDelta, Bucket: "GBP", RiskFactor: "GBPUSD", SensitivityMinor: -6_000_000_00},
			{RiskClass: FRTBRiskClassFX, RiskMeasure: FRTBMeasureDelta, Bucket: "JPY", RiskFactor: "JPYUSD", SensitivityMinor: 4_500_000_00},
			{RiskClass: FRTBRiskClassGIRR, RiskMeasure: FRTBMeasureDelta, Bucket: "USD", Curve: "OIS", Tenor: "1Y", PerBpSensitivityMinor: 3_500_00},
			{RiskClass: FRTBRiskClassGIRR, RiskMeasure: FRTBMeasureDelta, Bucket: "USD", Curve: "OIS", Tenor: "5Y", PerBpSensitivityMinor: 7_200_00},
			{RiskClass: FRTBRiskClassGIRR, RiskMeasure: FRTBMeasureDelta, Bucket: "USD", Curve: "SOFR3M", Tenor: "10Y", PerBpSensitivityMinor: -8_100_00},
			{RiskClass: FRTBRiskClassGIRR, RiskMeasure: FRTBMeasureDelta, Bucket: "EUR", Curve: "OIS", Tenor: "5Y", PerBpSensitivityMinor: 4_000_00},
			{RiskClass: FRTBRiskClassCSR, RiskMeasure: FRTBMeasureDelta, Bucket: "IG_FIN", RiskFactor: "JPM", Curve: "CDS", Tenor: "5Y", PerBpSensitivityMinor: 2_200_00},
			{RiskClass: FRTBRiskClassCSR, RiskMeasure: FRTBMeasureDelta, Bucket: "IG_CORP", RiskFactor: "AAPL", Curve: "BOND", Tenor: "10Y", PerBpSensitivityMinor: 1_900_00},
			{RiskClass: FRTBRiskClassFX, RiskMeasure: FRTBMeasureVega, Bucket: "EUR", RiskFactor: "EURUSD", OptionMaturity: "1Y", SensitivityMinor: 300_000_00},
			{RiskClass: FRTBRiskClassFX, RiskMeasure: FRTBMeasureCurvature, Bucket: "EUR", RiskFactor: "EURUSD", SensitivityMinor: -2_000_000_00, UpwardShockPnLMinor: -480_000_00, DownwardShockPnLMinor: 90_000_00},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ComputeFRTBSBMCapital(portfolio)
		if err != nil || res.TotalCapitalMinor <= 0 {
			b.Fatalf("ComputeFRTBSBMCapital failed: %v", err)
		}
	}
}

func BenchmarkExecutePaymentReturnPacs004(b *testing.B) {
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "BENCH-PACS004",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "CHASUS33XXX",
		InstitutionName:     "Chase NY",
	})
	if err != nil {
		b.Fatalf("NewFXTreasuryDesk: %v", err)
	}
	now := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	if err := desk.FundNostro("EUR", 9_000_000_000_000_00, "bench-seed", now); err != nil {
		b.Fatalf("FundNostro: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sid := fmt.Sprintf("W-%d", i)
		uetr := DeterministicUETR(sid)
		if _, err := desk.SettleCorrespondentPacs009(CorrespondentWireRequest{
			SettlementID:    sid,
			UETR:            uetr,
			Direction:       "OUTBOUND",
			Currency:        "EUR",
			AmountMinor:     10_000_00,
			CounterpartyBIC: "DEUTDEFFXXX",
			SettledAt:       now,
		}); err != nil {
			b.Fatalf("SettleCorrespondentPacs009: %v", err)
		}
		if _, err := desk.ExecutePaymentReturnPacs004(CorrespondentPaymentReturnRequest{
			ReturnID:             fmt.Sprintf("R-%d", i),
			OriginalSettlementID: sid,
			ReturnedAmountMinor:  9_975_00,
			ReturnChargeMinor:    25_00,
			ReturnReasonCode:     ReasonClosedAccount,
			ReturnedAt:           now,
		}); err != nil {
			b.Fatalf("ExecutePaymentReturnPacs004: %v", err)
		}
	}
}
