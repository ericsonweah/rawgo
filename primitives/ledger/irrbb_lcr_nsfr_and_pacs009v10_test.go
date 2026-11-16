package ledger

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestComputeIRRBBStandardized19Buckets6ShocksAndOutlierTest(t *testing.T) {
	if Version != "v0.12.0" {
		t.Fatalf("Version = %q, want v0.12.0", Version)
	}

	if got := len(IRRBBAllTimeBuckets()); got != 19 {
		t.Fatalf("expected 19 SRP31 buckets, got %d", got)
	}
	if got := len(IRRBBAllShockScenarios()); got != 6 {
		t.Fatalf("expected 6 SRP31 shock scenarios, got %d", got)
	}

	// Verify SRP31.90 Table 2 currency calibrations for USD, EUR, GBP, JPY.
	wantCalibs := map[string]IRRBBShockCalibration{
		"USD": {ParallelBps: 200, ShortBps: 300, LongBps: 150},
		"EUR": {ParallelBps: 200, ShortBps: 250, LongBps: 100},
		"GBP": {ParallelBps: 250, ShortBps: 300, LongBps: 150},
		"JPY": {ParallelBps: 100, ShortBps: 100, LongBps: 100},
	}
	for ccy, want := range wantCalibs {
		got, err := SRP31CurrencyShockCalibration(ccy)
		if err != nil || got != want {
			t.Fatalf("SRP31CurrencyShockCalibration(%s) = %+v (err=%v), want %+v", ccy, got, err, want)
		}
	}

	// Construct a classic maturity-transformation banking book in USD:
	//   - Short-term liabilities: $500M Overnight + $300M (1M..3M) = $800M short funding
	//   - Long-term fixed-rate assets: $450M (10Y..15Y) + $450M (>20Y) = $900M long fixed mortgages/bonds
	//   - Medium-term hedges/loans auto-slotted by MaturityDays across intermediate buckets
	cashflows := []IRRBBRepricingCashflow{
		{PositionID: "dep-on", Side: "LIABILITY", Bucket: IRRBBBucketOvernight, AmountMinor: 500_000_000_00},
		{PositionID: "dep-3m", Side: "LIABILITY", Bucket: IRRBBBucket1MTo3M, AmountMinor: 300_000_000_00},
		{PositionID: "loan-6m", Side: "ASSET", MaturityDays: 150, AmountMinor: 100_000_000_00}, // auto-slots to 3M_6M
		{PositionID: "bond-5y", Side: "ASSET", Bucket: IRRBBBucket4YTo5Y, AmountMinor: 50_000_000_00},
		{PositionID: "mtg-12y", Side: "ASSET", Bucket: IRRBBBucket10YTo15Y, AmountMinor: 450_000_000_00},
		{PositionID: "ust-25y", Side: "ASSET", Bucket: IRRBBBucketGT20Y, AmountMinor: 450_000_000_00},
	}

	// Case A: Thin Tier 1 Capital ($800M) -> 15% threshold is $120M -> massive duration mismatch breaches outlier test!
	repBreach, err := ComputeIRRBBStandardized(IRRBBPortfolioInput{
		PortfolioID:       "BANK-BOOK-USD-OUTLIER",
		Currency:          "USD",
		Tier1CapitalMinor: 800_000_000_00,
		BaseYieldCurveBps: 300, // 3.00%
		Cashflows:         cashflows,
	})
	if err != nil {
		t.Fatalf("ComputeIRRBBStandardized failed: %v", err)
	}

	if len(repBreach.Scenarios) != 6 || len(repBreach.ByScenario) != 6 {
		t.Fatalf("expected all 6 BCBS scenarios populated, got %d", len(repBreach.Scenarios))
	}
	// Verify auto-slotted 150d loan landed in bucket index 3 (3M_6M).
	if repBreach.Buckets[3].Bucket != IRRBBBucket3MTo6M || repBreach.Buckets[3].AssetCashflowMinor != 100_000_000_00 {
		t.Fatalf("expected 150d loan slotted into 3M_6M, got %+v", repBreach.Buckets[3])
	}

	// Rising long rates (PARALLEL_UP & STEEPENER) must inflict positive EVE loss on a long-asset/short-liability bank,
	// whereas PARALLEL_DOWN increases asset PV (0 EVE loss).
	parUp := repBreach.ByScenario[IRRBBShockParallelUp]
	parDown := repBreach.ByScenario[IRRBBShockParallelDown]
	steep := repBreach.ByScenario[IRRBBShockSteepener]
	if parUp.EVELossMinor <= 120_000_000_00 || steep.EVELossMinor <= 0 || parDown.EVELossMinor != 0 {
		t.Fatalf("unexpected scenario EVE losses: parUp=%+v steep=%+v parDown=%+v", parUp, steep, parDown)
	}
	if repBreach.MaxEVEShockScenario != IRRBBShockParallelUp || repBreach.MaxEVELossMinor != parUp.EVELossMinor {
		t.Fatalf("expected PARALLEL_UP to bind MaxEVELoss, got scenario=%s loss=%d", repBreach.MaxEVEShockScenario, repBreach.MaxEVELossMinor)
	}
	if !repBreach.OutlierBreached || repBreach.EVEToTier1Bps <= IRRBBOutlierThresholdBps {
		t.Fatalf("expected 15%% Tier-1 outlier breach, got breached=%t bps=%d", repBreach.OutlierBreached, repBreach.EVEToTier1Bps)
	}

	// Verify 12-month DeltaNII: net <=1Y repricing gap is deeply negative (-500M*(1-0.0028) - 300M*(1-0.1667) + 100M*(1-0.375) < 0),
	// so PARALLEL_UP (+200 bps) produces negative DeltaNII and PARALLEL_DOWN (-200 bps) produces exact opposite positive DeltaNII!
	if repBreach.DeltaNIIParallelUpMinor >= 0 || repBreach.DeltaNIIParallelDownMinor != -repBreach.DeltaNIIParallelUpMinor {
		t.Fatalf("expected symmetric negative/positive 12m DeltaNII, got up=%d down=%d",
			repBreach.DeltaNIIParallelUpMinor, repBreach.DeltaNIIParallelDownMinor)
	}
	if len(repBreach.AuditHashHex) != 64 {
		t.Fatalf("expected 64-hex SHA-256 AuditHashHex, got %q", repBreach.AuditHashHex)
	}

	// Case B: Well-capitalized Tier 1 ($2.5B -> 15% threshold = $375M > MaxEVELoss) -> OutlierBreached == false, deterministic hash!
	repCompliant, err := ComputeIRRBBStandardized(IRRBBPortfolioInput{
		PortfolioID:       "BANK-BOOK-USD-STRONG",
		Currency:          "USD",
		Tier1CapitalMinor: 2_500_000_000_00,
		BaseYieldCurveBps: 300,
		Cashflows:         cashflows,
	})
	if err != nil {
		t.Fatalf("ComputeIRRBBStandardized strong capital failed: %v", err)
	}
	if repCompliant.OutlierBreached || repCompliant.EVEToTier1Bps >= IRRBBOutlierThresholdBps {
		t.Fatalf("expected compliant Tier-1 outlier test (<1500 bps), got breached=%t bps=%d",
			repCompliant.OutlierBreached, repCompliant.EVEToTier1Bps)
	}
}

func TestComputeBaselLCRHaircutsLevel2CapsAnd75PctInflowCap(t *testing.T) {
	// Exact BCBS LCR30.36 cap verification:
	//   - Level 1: $60,000,000.00 (0% haircut -> $60,000,000.00)
	//   - Level 2A: $40,000,000.00 (15% haircut -> $34,000,000.00)
	//   - Level 2B RMBS: $16,000,000.00 (25% haircut -> $12,000,000.00)
	//   - Level 2B Corp: $16,000,000.00 (50% haircut -> $8,000,000.00)
	//     Total Level 2B post-haircut = $20,000,000.00; Uncapped HQLA = $114,000,000.00.
	//   - 15% Level 2B cap: max($20M - (15/85)*$94M, $20M - (15/60)*$60M, 0) = max($3.41M, $5.00M, 0) = $5,000,000.00!
	//   - 40% Total Level 2 cap: max(($34M + $20M - $5M) - (2/3)*$60M, 0) = max($49M - $40M, 0) = $9,000,000.00!
	//   - Eligible HQLA = $114M - $5M - $9M = $100,000,000.00 exact!
	//
	// 30-Day Stressed Outflows vs 75%-Capped Inflows:
	//   - Outflows: $400M stable retail @ 3% ($12M) + $270M non-op corp @ 40% ($108M) = $120,000,000.00 gross outflows.
	//   - Inflows: $200M performing wholesale @ 50% = $100,000,000.00 uncapped inflows.
	//   - 75% Inflow Cap = 0.75 * $120M = $90,000,000.00 -> NetCashOutflows = $120M - $90M = $30,000,000.00!
	rep, err := ComputeBaselLCR(BaselLCRInput{
		InstitutionID: "RAW-BANK-NA",
		Currency:      "USD",
		HQLAAssets: []LCRHQLAAsset{
			{AssetID: "cb-reserves", Level: LCRHQLALevel1, MarketValueMinor: 60_000_000_00},
			{AssetID: "agency-l2a", Level: LCRHQLALevel2A, MarketValueMinor: 40_000_000_00},
			{AssetID: "rmbs-l2b", Level: LCRHQLALevel2BRMBS, MarketValueMinor: 16_000_000_00},
			{AssetID: "corp-l2b", Level: LCRHQLALevel2B, MarketValueMinor: 16_000_000_00},
		},
		CashOutflows: []LCRCashOutflow{
			{CategoryID: "retail-stable", AmountMinor: 400_000_000_00, RunOffRateBps: 300},
			{CategoryID: "corp-nonop", AmountMinor: 270_000_000_00, RunOffRateBps: 4000},
		},
		CashInflows: []LCRCashInflow{
			{CategoryID: "performing-loans", AmountMinor: 200_000_000_00, InflowRateBps: 5000},
		},
	})
	if err != nil {
		t.Fatalf("ComputeBaselLCR failed: %v", err)
	}

	if rep.Level1PostHaircutMinor != 60_000_000_00 || rep.Level2APostHaircutMinor != 34_000_000_00 || rep.Level2BPostHaircutMinor != 20_000_000_00 {
		t.Fatalf("unexpected post-haircut HQLA tiers: %+v", rep)
	}
	if !rep.Level2BCapBinding || rep.Level2BCapAdjustmentMinor != 5_000_000_00 {
		t.Fatalf("expected Level2BCapAdjustmentMinor = $5,000,000.00, got %+v", rep)
	}
	if !rep.Level2CapBinding || rep.Level2TotalCapAdjustmentMinor != 9_000_000_00 {
		t.Fatalf("expected Level2TotalCapAdjustmentMinor = $9,000,000.00, got %+v", rep)
	}
	if rep.EligibleHQLAMinor != 100_000_000_00 {
		t.Fatalf("expected EligibleHQLAMinor = $100,000,000.00, got %d", rep.EligibleHQLAMinor)
	}
	if !rep.InflowCapBinding || rep.RecognizedInflowsMinor != 90_000_000_00 || rep.NetCashOutflowsMinor != 30_000_000_00 {
		t.Fatalf("expected 75%% inflow cap ($90M) and NetCashOutflows=$30M, got %+v", rep)
	}
	if !rep.Compliant || rep.LCRBps != 33333 || rep.HQLASurplusDeficitMinor != 70_000_000_00 {
		t.Fatalf("expected LCRBps=33333 Surplus=$70M Compliant=true, got %+v", rep)
	}
}

func TestComputeBaselNSFRASFRSFTiersAndCompliance(t *testing.T) {
	// ASF:
	//   - $150M Tier 1/2 capital @ 100% = $150M
	//   - $400M Stable retail deposits @ 95% = $380M
	//   - $200M Operational corporate deposits @ 50% = $100M
	//   - $150M <6M Interbank wholesale @ 0% = $0
	//   Total ASF = $630,000,000.00
	// RSF:
	//   - $100M Central bank reserves @ 0% = $0
	//   - $100M Unencumbered Level 1 HQLA @ 5% = $5M
	//   - $400M Residential mortgages (<=35% RW) @ 65% = $260M
	//   - $300M Corporate performing loans (>35% RW) @ 85% = $255M
	//   - $100M Undrawn credit commitments @ 5% = $5M
	//   Total RSF = $525,000,000.00
	// NSFR = $630M / $525M = 1.2000 = 12,000 bps (Compliant, Surplus = +$105M)!
	rep, err := ComputeBaselNSFR(BaselNSFRInput{
		InstitutionID: "RAW-BANK-NA",
		Currency:      "USD",
		FundingItems: []NSFRFundingItem{
			{ItemID: "t1-cap", Tier: NSFRASFCapitalAndLongTerm100, CarryingAmountMinor: 150_000_000_00},
			{ItemID: "ret-dep", Tier: NSFRASFStableRetail95, CarryingAmountMinor: 400_000_000_00},
			{ItemID: "op-dep", Tier: NSFRASFWholesaleOperational50, CarryingAmountMinor: 200_000_000_00},
			{ItemID: "st-ib", Tier: NSFRASFShortTermFinancial0, CarryingAmountMinor: 150_000_000_00},
		},
		AssetItems: []NSFRAssetItem{
			{ItemID: "cb-cash", Tier: NSFRRSFCashAndCentralBank0, CarryingAmountMinor: 100_000_000_00},
			{ItemID: "ust-l1", Tier: NSFRRSFUnencumberedLevel1_5, CarryingAmountMinor: 100_000_000_00},
			{ItemID: "res-mtg", Tier: NSFRRSFResidentialMortgage65, CarryingAmountMinor: 400_000_000_00},
			{ItemID: "corp-ln", Tier: NSFRRSFPerformingLoans85, CarryingAmountMinor: 300_000_000_00},
			{ItemID: "obs-loc", Tier: NSFRRSFOffBalanceCommitment5, CarryingAmountMinor: 100_000_000_00},
		},
	})
	if err != nil {
		t.Fatalf("ComputeBaselNSFR failed: %v", err)
	}
	if rep.AvailableStableFundingMinor != 630_000_000_00 || rep.RequiredStableFundingMinor != 525_000_000_00 {
		t.Fatalf("expected ASF=$630M RSF=$525M, got %+v", rep)
	}
	if !rep.Compliant || rep.NSFRBps != 12_000 || rep.StableFundingSurplusDeficitMinor != 105_000_000_00 {
		t.Fatalf("expected NSFRBps=12000 Surplus=$105M Compliant=true, got %+v", rep)
	}
}

func TestPacs009V10CoverPaymentCodecAndNostroVostroSettlement(t *testing.T) {
	now := time.Date(2026, 11, 15, 14, 30, 0, 0, time.UTC)

	// 1. Build a SWIFT CBPR+ pacs.009.001.10 COVE cover payment with UndrlygCstmrCdtTrf.
	covDoc, err := BuildPacs009V10FITransfer(Pacs009V10TransferSpec{
		MessageID:            "PACS009V10-COV-001",
		CreationDateTime:     now,
		SettlementDate:       "2026-11-16",
		SettlementMethod:     "COVE",
		InstructingAgentBIC:  "CHASUS33XXX",
		InstructedAgentBIC:   "CITIUS33XXX",
		IntermediaryAgent1BIC: "IRVTUS3NXXX",
		InstructionID:        "INSTR-COV-001",
		EndToEndID:           "E2E-COV-001",
		TxID:                 "TX-COV-001",
		SettlementPriority:   "HIGH",
		AmountMinor:          25_000_000_00, // $25,000,000.00
		Currency:             "USD",
		DebtorFIBIC:          "DEUTDEFFXXX",
		DebtorFIName:         "Deutsche Bank AG Frankfurt",
		DebtorAccountIBAN:    "DE89370400440532013000",
		CreditorFIBIC:        "BARCGB22XXX",
		CreditorFIName:       "Barclays Bank PLC London",
		CreditorAccountIBAN:  "GB29NWBK60161331926819",
		PurposeCode:          "INTC",
		RemittanceInfo:       "CBPR+ USD Cover Leg",
		UnderlyingCustomerTransfer: &Pacs009V10UnderlyingCustomerCreditTransfer{
			DebtorName:            "Siemens Energy AG",
			DebtorIBAN:            "DE89370400440532013000",
			DebtorAgentBIC:        "DEUTDEFFXXX",
			CreditorAgentBIC:      "BARCGB22XXX",
			CreditorName:          "Rolls-Royce Power Systems PLC",
			CreditorIBAN:          "GB29NWBK60161331926819",
			InstructedAmountMinor: 25_000_000_00,
			InstructedCurrency:    "USD",
			RemittanceInfo:        "Turbine Supply Contract INV-2026-9981",
		},
	})
	if err != nil {
		t.Fatalf("BuildPacs009V10FITransfer failed: %v", err)
	}

	xmlBytes, err := MarshalPacs009V10XML(covDoc)
	if err != nil {
		t.Fatalf("MarshalPacs009V10XML failed: %v", err)
	}
	if !strings.Contains(string(xmlBytes), ISO20022Pacs009V10Namespace) || !strings.Contains(string(xmlBytes), "<UndrlygCstmrCdtTrf>") {
		t.Fatalf("expected pacs.009.001.10 namespace and UndrlygCstmrCdtTrf in XML:\n%s", string(xmlBytes))
	}

	parsed, err := ParsePacs009V10XML(xmlBytes)
	if err != nil {
		t.Fatalf("ParsePacs009V10XML failed: %v", err)
	}
	if parsed.SettlementMethod != "COVE" || len(parsed.Transactions) != 1 || parsed.TotalInterbankSettlementMinor != 25_000_000_00 {
		t.Fatalf("unexpected parsed Pacs009V10Document: %+v", parsed)
	}
	u := parsed.Transactions[0].UnderlyingCustomerTransfer
	if u == nil || u.DebtorName != "Siemens Energy AG" || u.CreditorName != "Rolls-Royce Power Systems PLC" || u.InstructedAmountMinor != 25_000_000_00 {
		t.Fatalf("unexpected parsed UndrlygCstmrCdtTrf: %+v", u)
	}

	// Verify pacs.009.001.08 XML is strictly rejected by ParsePacs009V10XML (distinct schema version guard).
	v08XML := strings.ReplaceAll(string(xmlBytes), ISO20022Pacs009V10Namespace, ISO20022Pacs009Namespace)
	if _, err := ParsePacs009V10XML([]byte(v08XML)); !errors.Is(err, ErrInvalidPacs009V10) {
		t.Fatalf("expected v08 namespace rejection by ParsePacs009V10XML, got err=%v", err)
	}

	// 2. Settle the pacs.009.001.10 FI Cover Transfer across Nostro/Vostro accounts on Ledger Engine.
	eng := NewEngine()
	for _, sp := range []AccountSpec{
		{ID: "nostro:usd:citi", Name: "USD Nostro at Citi NY", Type: AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "vostro:usd:deut", Name: "USD Vostro for Deutsche Bank", Type: AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "equity:usd:capital", Name: "USD Treasury Paid-In Capital", Type: AccountEquity, Currency: "USD"},
	} {
		if err := eng.RegisterAccount(sp); err != nil {
			t.Fatalf("RegisterAccount(%s): %v", sp.ID, err)
		}
	}

	// Prefund Nostro ($40M) against Equity ($15M) + Deutsche Vostro ($25M) so Assets ($40M) == Liabilities ($25M) + Equity ($15M).
	if _, err := eng.CommitTransaction(Transaction{
		TxID:        "init-nostro-vostro-funding",
		Description: "Initial USD Nostro and Vostro prefunding",
		Timestamp:   now,
		Postings: []Posting{
			{AccountID: "nostro:usd:citi", Type: EntryDebit, AmountCents: 40_000_000_00, Currency: "USD"},
			{AccountID: "vostro:usd:deut", Type: EntryCredit, AmountCents: 25_000_000_00, Currency: "USD"},
			{AccountID: "equity:usd:capital", Type: EntryCredit, AmountCents: 15_000_000_00, Currency: "USD"},
		},
	}); err != nil {
		t.Fatalf("initial prefunding failed: %v", err)
	}

	// Settle outbound Nostro cover wire: Dr Vostro ($25M -> $0) / Cr Nostro ($40M -> $15M).
	settleRes, err := SettlePacs009V10FITransfer(eng, Pacs009V10SettlementRequest{
		SettlementID:    "SETTLE-COV-001",
		Direction:       Pacs009V10OutboundNostro,
		NostroAccountID: "nostro:usd:citi",
		VostroAccountID: "vostro:usd:deut",
		RawXML:          xmlBytes,
		SettledAt:       now,
	})
	if err != nil {
		t.Fatalf("SettlePacs009V10FITransfer failed: %v", err)
	}
	if !settleRes.TrialBalanceOK || settleRes.TotalSettledMinor != 25_000_000_00 || len(settleRes.Legs) != 1 || !settleRes.Legs[0].IsCoverPayment {
		t.Fatalf("unexpected settlement result: %+v", settleRes)
	}
	if eng.Balance("nostro:usd:citi") != 15_000_000_00 || eng.Balance("vostro:usd:deut") != 0 {
		t.Fatalf("unexpected post-settlement balances: nostro=%d vostro=%d",
			eng.Balance("nostro:usd:citi"), eng.Balance("vostro:usd:deut"))
	}

	// Exact idempotent replay of the same SettlementID + XML must NOT double-debit Nostro/Vostro!
	replayRes, err := SettlePacs009V10FITransfer(eng, Pacs009V10SettlementRequest{
		SettlementID:    "SETTLE-COV-001",
		Direction:       Pacs009V10OutboundNostro,
		NostroAccountID: "nostro:usd:citi",
		VostroAccountID: "vostro:usd:deut",
		RawXML:          xmlBytes,
		SettledAt:       now,
	})
	if err != nil || !replayRes.TrialBalanceOK || eng.Balance("nostro:usd:citi") != 15_000_000_00 {
		t.Fatalf("idempotent replay mutated balances or failed: res=%+v err=%v bal=%d",
			replayRes, err, eng.Balance("nostro:usd:citi"))
	}

	bs, err := eng.BalanceSheet("USD", now.Add(time.Minute))
	if err != nil || !bs.Balanced {
		t.Fatalf("expected balanced USD BalanceSheet after pacs.009.001.10 settlement, got bs=%+v err=%v", bs, err)
	}
}

func BenchmarkComputeIRRBBStandardized19Buckets6Shocks(b *testing.B) {
	buckets := IRRBBAllTimeBuckets()
	cfs := make([]IRRBBRepricingCashflow, len(buckets))
	for i, bk := range buckets {
		side := "ASSET"
		if i < 6 {
			side = "LIABILITY"
		}
		cfs[i] = IRRBBRepricingCashflow{
			PositionID:  string(bk),
			Side:        side,
			Bucket:      bk,
			AmountMinor: int64(50_000_000_00 + i*10_000_000_00),
		}
	}
	inp := IRRBBPortfolioInput{
		PortfolioID:       "BENCH-IRRBB",
		Currency:          "USD",
		Tier1CapitalMinor: 1_500_000_000_00,
		BaseYieldCurveBps: 350,
		Cashflows:         cfs,
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeIRRBBStandardized(inp); err != nil {
			b.Fatalf("ComputeIRRBBStandardized: %v", err)
		}
	}
}

func BenchmarkComputeBaselLCRAndNSFR(b *testing.B) {
	lcrIn := BaselLCRInput{
		InstitutionID: "BENCH-BANK",
		Currency:      "USD",
		HQLAAssets: []LCRHQLAAsset{
			{Level: LCRHQLALevel1, MarketValueMinor: 60_000_000_00},
			{Level: LCRHQLALevel2A, MarketValueMinor: 40_000_000_00},
			{Level: LCRHQLALevel2B, MarketValueMinor: 30_000_000_00},
		},
		CashOutflows: []LCRCashOutflow{
			{AmountMinor: 400_000_000_00, RunOffRateBps: 300},
			{AmountMinor: 200_000_000_00, RunOffRateBps: 4000},
		},
		CashInflows: []LCRCashInflow{
			{AmountMinor: 120_000_000_00, InflowRateBps: 5000},
		},
	}
	nsfrIn := BaselNSFRInput{
		InstitutionID: "BENCH-BANK",
		Currency:      "USD",
		FundingItems: []NSFRFundingItem{
			{Tier: NSFRASFCapitalAndLongTerm100, CarryingAmountMinor: 150_000_000_00},
			{Tier: NSFRASFStableRetail95, CarryingAmountMinor: 400_000_000_00},
		},
		AssetItems: []NSFRAssetItem{
			{Tier: NSFRRSFResidentialMortgage65, CarryingAmountMinor: 400_000_000_00},
			{Tier: NSFRRSFPerformingLoans85, CarryingAmountMinor: 200_000_000_00},
		},
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeBaselLCR(lcrIn); err != nil {
			b.Fatalf("ComputeBaselLCR: %v", err)
		}
		if _, err := ComputeBaselNSFR(nsfrIn); err != nil {
			b.Fatalf("ComputeBaselNSFR: %v", err)
		}
	}
}

func BenchmarkPacs009V10CodecAndSettlement(b *testing.B) {
	now := time.Date(2026, 11, 15, 15, 0, 0, 0, time.UTC)
	doc, err := BuildPacs009V10FITransfer(Pacs009V10TransferSpec{
		MessageID:           "BENCH-PACS009V10",
		CreationDateTime:    now,
		SettlementDate:      "2026-11-16",
		SettlementMethod:    "COVE",
		InstructingAgentBIC: "CHASUS33XXX",
		InstructedAgentBIC:  "CITIUS33XXX",
		EndToEndID:          "E2E-BENCH",
		AmountMinor:         1_000_000_00,
		Currency:            "USD",
		DebtorFIBIC:         "DEUTDEFFXXX",
		CreditorFIBIC:       "BARCGB22XXX",
		UnderlyingCustomerTransfer: &Pacs009V10UnderlyingCustomerCreditTransfer{
			DebtorName:   "Corp Debtor",
			CreditorName: "Corp Creditor",
		},
	})
	if err != nil {
		b.Fatalf("BuildPacs009V10FITransfer: %v", err)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		raw, err := MarshalPacs009V10XML(doc)
		if err != nil {
			b.Fatalf("MarshalPacs009V10XML: %v", err)
		}
		if _, err := ParsePacs009V10XML(raw); err != nil {
			b.Fatalf("ParsePacs009V10XML: %v", err)
		}
	}
}
