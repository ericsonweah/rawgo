package commerce

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/orderbook"
	"github.com/ericsonweah/rawgo/primitives/privacy"
)

// OrderBookFBAIRRBBLCRReport summarizes the Wave 7 institutional market microstructure,
// sovereign/combinatorial auction clearing, Basel III ALM/liquidity, ISO 20022 pacs.009.001.10,
// and Rényi differential-privacy blotter accounting suite.
type OrderBookFBAIRRBBLCRReport struct {
	OrderBookVersion           string                              `json:"orderbook_version"`
	IcebergReplenished         bool                                `json:"iceberg_replenished"`
	STPPreventedSelfTrade      bool                                `json:"stp_prevented_self_trade"`
	STPCanceledMakerQty        int64                               `json:"stp_canceled_maker_qty"`
	Microstructure             orderbook.L3MicrostructureAnalytics `json:"microstructure"`
	FBAOutcome                 auction.FrequentBatchOutcome        `json:"fba_outcome"`
	TreasuryOutcome            auction.TreasuryAuctionOutcome      `json:"treasury_outcome"`
	VCGVerification            auction.VCGVerificationReport       `json:"vcg_verification"`
	IRRBB                      *ledger.IRRBBStandardizedReport     `json:"irrbb"`
	LCR                        *ledger.BaselLCRReport              `json:"lcr"`
	NSFR                       *ledger.BaselNSFRReport             `json:"nsfr"`
	Pacs009V10SettledMinor     int64                               `json:"pacs009_v10_settled_minor"`
	Pacs009V10TrialBalanceOK   bool                                `json:"pacs009_v10_trial_balance_ok"`
	Pacs009V10CoverVerified    bool                                `json:"pacs009_v10_cover_verified"`
	DPBlotterNoisyNotionalSum  int64                               `json:"dp_blotter_noisy_notional_sum"`
	DPBlotterEpsilon           float64                             `json:"dp_blotter_epsilon"`
	DPBlotterOptimalAlpha      float64                             `json:"dp_blotter_optimal_alpha"`
	DPBlotterDelta             float64                             `json:"dp_blotter_delta"`
	AllCertified               bool                                `json:"all_certified"`
}

// DefaultWave7IRRBB19BucketPortfolio builds a banking-book repricing profile spanning all 19 BCBS SRP31 time buckets.
func DefaultWave7IRRBB19BucketPortfolio() ledger.IRRBBPortfolioInput {
	buckets := ledger.IRRBBAllTimeBuckets()
	cfs := make([]ledger.IRRBBRepricingCashflow, 0, len(buckets))
	for i, bk := range buckets {
		side := "ASSET"
		amt := int64(35_000_000_00 + int64(i)*4_000_000_00)
		if i < 7 {
			// Short-dated deposit/funding repricing liabilities + long-dated fixed-rate loan assets
			side = "LIABILITY"
			amt = int64(60_000_000_00 + int64(i)*3_000_000_00)
		}
		cfs = append(cfs, ledger.IRRBBRepricingCashflow{
			PositionID:  fmt.Sprintf("SRP31-SLOT-%02d", i+1),
			Side:        side,
			Bucket:      bk,
			AmountMinor: amt,
		})
	}
	return ledger.IRRBBPortfolioInput{
		PortfolioID:       "WAVE7-ALM-BANKING-BOOK",
		Currency:          "USD",
		Tier1CapitalMinor: 2_500_000_000_00, // $2.5B Tier 1 capital
		BaseYieldCurveBps: 350,              // 3.50% baseline
		Cashflows:         cfs,
	}
}

// EvaluateOrderBookFBAIRRBBAndLCRSuite executes the Wave 7 Commerce & Quant domain certification suite.
func EvaluateOrderBookFBAIRRBBAndLCRSuite(ctx context.Context) (*OrderBookFBAIRRBBLCRReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. OrderBook v0.2.0: L3 Price-Time Priority, Iceberg peak replenishment, STP, & Microstructure.
	book := orderbook.NewL3OrderBook("BTC-USD")
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:               "ask-iceberg-1",
		ParticipantID:    "MM-ALPHA",
		Side:             "SELL",
		Price:            65010,
		TimeInForce:      orderbook.GTC,
		PeakDisplayQty:   10,
		DisplayQty:       10,
		HiddenReserveQty: 20,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(ask-iceberg-1): %w", err)
	}
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "ask-lit-2",
		ParticipantID: "MM-BETA",
		Side:          "SELL",
		Price:         65010,
		TimeInForce:   orderbook.GTC,
		DisplayQty:    8,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(ask-lit-2): %w", err)
	}
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "bid-lit-1",
		ParticipantID: "MM-GAMMA",
		Side:          "BUY",
		Price:         65000,
		TimeInForce:   orderbook.GTC,
		DisplayQty:    15,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(bid-lit-1): %w", err)
	}

	// Sweep 12 units against 65010: consumes ask-iceberg-1's visible 10 (triggering FIFO replenishment of 10 to back of queue) + 2 of ask-lit-2.
	sweepRep, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "buy-taker-sweep",
		ParticipantID: "TAKER-FUND-1",
		Side:          "BUY",
		Price:         65010,
		TimeInForce:   orderbook.IOC,
		DisplayQty:    12,
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(buy-taker-sweep): %w", err)
	}
	icebergReplenished := false
	for _, f := range sweepRep.Fills {
		if f.MakerOrderID == "ask-iceberg-1" && f.MakerReplenished {
			icebergReplenished = true
		}
	}
	if !icebergReplenished || sweepRep.FilledQty != 12 {
		return nil, fmt.Errorf("commerce/wave7: expected iceberg replenishment on 12-lot sweep, got %+v", sweepRep)
	}

	// Drain remaining 6 units of MM-BETA so MM-ALPHA's replenished iceberg is at the front of 65010, then test STP!
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "buy-taker-drain-beta",
		ParticipantID: "TAKER-FUND-2",
		Side:          "BUY",
		Price:         65010,
		TimeInForce:   orderbook.IOC,
		DisplayQty:    6,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(buy-taker-drain-beta): %w", err)
	}

	// MM-ALPHA submits a crossing BUY with STPCancelOldest: cancels MM-ALPHA's resting ask-iceberg-1 without wash trade!
	stpRep, err := book.SubmitOrder(orderbook.L3Order{
		ID:            "buy-self-alpha",
		ParticipantID: "MM-ALPHA",
		Side:          "BUY",
		Price:         65010,
		TimeInForce:   orderbook.GTC,
		STPMode:       orderbook.STPCancelOldest,
		DisplayQty:    14,
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(buy-self-alpha): %w", err)
	}
	stpOK := len(stpRep.STPEvents) == 1 && stpRep.FilledQty == 0 && stpRep.STPEvents[0].MakerCanceledQty > 0
	if !stpOK {
		return nil, fmt.Errorf("commerce/wave7: expected STPCancelOldest to prevent wash fill, got %+v", stpRep)
	}

	// Post a fresh ask at 65020 so two-sided L3 microstructure analytics has both bid & ask quotes.
	if _, err := book.SubmitOrder(orderbook.L3Order{
		ID:               "ask-top-refresh",
		ParticipantID:    "MM-DELTA",
		Side:             "SELL",
		Price:            65020,
		TimeInForce:      orderbook.GTC,
		PeakDisplayQty:   12,
		DisplayQty:       12,
		HiddenReserveQty: 12,
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: SubmitOrder(ask-top-refresh): %w", err)
	}
	micro := orderbook.ComputeL3Microstructure(book, 5)
	if micro.BestBidTicks != 65010 || micro.BestAskTicks != 65020 || micro.SpreadTicks != 10 {
		return nil, fmt.Errorf("commerce/wave7: unexpected L3 microstructure: %+v", micro)
	}

	// 2. Auction v0.2.0: Frequent Batch Auction + Sovereign Multi-Unit Treasury + Combinatorial VCG DSIC.
	fbaOut, err := auction.ClearFrequentBatchAuction(auction.FrequentBatchConfig{
		BatchID:  "FBA-WAVE7-001",
		Symbol:   "ETH-USD",
		TickSize: 1,
		Orders: []auction.BatchOrder{
			{OrderID: "b1", ParticipantID: "BUYER-1", Side: "BUY", LimitPriceTicks: 3420, Quantity: 50},
			{OrderID: "b2", ParticipantID: "BUYER-2", Side: "BUY", LimitPriceTicks: 3410, Quantity: 40},
			{OrderID: "s1", ParticipantID: "SELLER-1", Side: "SELL", LimitPriceTicks: 3400, Quantity: 45},
			{OrderID: "s2", ParticipantID: "SELLER-2", Side: "SELL", LimitPriceTicks: 3410, Quantity: 35},
		},
	})
	if err != nil || !fbaOut.Cleared || !fbaOut.ExactConservationOK || fbaOut.MatchedVolume != 80 {
		return nil, fmt.Errorf("commerce/wave7: ClearFrequentBatchAuction failed: out=%+v err=%v", fbaOut, err)
	}

	wiRate := int64(418)
	tsyOut, err := auction.ClearMultiUnitTreasuryAuction(auction.TreasuryAuctionConfig{
		AuctionID:         "UST-10Y-WAVE7",
		SecurityTerm:      "10Y-UST",
		Mechanism:         auction.TreasurySinglePrice,
		OfferingAmount:    100_000_000,
		MaxBidderShareBps: auction.DefaultTreasuryBidderCapBps, // 35% cap
		WhenIssuedRateBps: &wiRate,
		Bids: []auction.TreasuryBid{
			{BidID: "nc-1", BidderID: "RETAIL-TREASURYDIRECT", NonCompetitive: true, Quantity: 10_000_000},
			{BidID: "pd-1", BidderID: "DEALER-ALPHA", RateBps: 415, Quantity: 50_000_000}, // shaved to 35,000,000 cap!
			{BidID: "pd-2", BidderID: "DEALER-BETA", RateBps: 418, Quantity: 35_000_000},
			{BidID: "pd-3", BidderID: "DEALER-GAMMA", RateBps: 420, Quantity: 35_000_000},
		},
	})
	if err != nil || tsyOut.TotalAwardedQuantity != 100_000_000 || tsyOut.BidderAwards["DEALER-ALPHA"] != 35_000_000 {
		return nil, fmt.Errorf("commerce/wave7: ClearMultiUnitTreasuryAuction failed: out=%+v err=%v", tsyOut, err)
	}

	vcgRep, err := auction.VerifyVCGProperties(auction.Config{
		NumItems: 3,
		Bids: []auction.PackageBid{
			{BidderID: "B1", Items: []int{0, 1}, Value: 90},
			{BidderID: "B2", Items: []int{1, 2}, Value: 85},
			{BidderID: "B3", Items: []int{0}, Value: 45},
			{BidderID: "B4", Items: []int{2}, Value: 55},
		},
		UniformMaxBound: 120,
	})
	if err != nil || !vcgRep.IndividuallyRational || !vcgRep.IncentiveCompatible || !vcgRep.NoPositiveTransfers {
		return nil, fmt.Errorf("commerce/wave7: VerifyVCGProperties failed: rep=%+v err=%v", vcgRep, err)
	}

	// 3. Ledger v0.11.0: IRRBB (19 buckets & 6 BCBS shocks) + LCR + NSFR + ISO 20022 pacs.009.001.10 FI Cover Settlement.
	irrbbRep, err := ledger.ComputeIRRBBStandardized(DefaultWave7IRRBB19BucketPortfolio())
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: ComputeIRRBBStandardized: %w", err)
	}
	if len(irrbbRep.Scenarios) != 6 || len(irrbbRep.Buckets) != 19 || irrbbRep.MaxEVELossMinor <= 0 {
		return nil, fmt.Errorf("commerce/wave7: unexpected IRRBB report: %+v", irrbbRep)
	}

	lcrRep, err := ledger.ComputeBaselLCR(ledger.BaselLCRInput{
		InstitutionID: "WAVE7-TREASURY-BANK",
		Currency:      "USD",
		HQLAAssets: []ledger.LCRHQLAAsset{
			{AssetID: "FED-RESERVES", Level: ledger.LCRHQLALevel1, MarketValueMinor: 95_000_000_00},
			{AssetID: "AGENCY-MBS-2A", Level: ledger.LCRHQLALevel2A, MarketValueMinor: 30_000_000_00},
			{AssetID: "IG-CORP-2B", Level: ledger.LCRHQLALevel2B, MarketValueMinor: 10_000_000_00},
		},
		CashOutflows: []ledger.LCRCashOutflow{
			{CategoryID: "RETAIL-STABLE", AmountMinor: 500_000_000_00, RunOffRateBps: 300},
			{CategoryID: "CORP-OPERATIONAL", AmountMinor: 240_000_000_00, RunOffRateBps: 2500},
			{CategoryID: "FI-UNSECURED", AmountMinor: 20_000_000_00, RunOffRateBps: 10_000},
		},
		CashInflows: []ledger.LCRCashInflow{
			{CategoryID: "PERFORMING-LOANS-30D", AmountMinor: 40_000_000_00, InflowRateBps: 5000},
		},
	})
	if err != nil || !lcrRep.Compliant || lcrRep.LCRBps < ledger.LCRMinimumComplianceBps {
		return nil, fmt.Errorf("commerce/wave7: ComputeBaselLCR failed: rep=%+v err=%v", lcrRep, err)
	}

	nsfrRep, err := ledger.ComputeBaselNSFR(ledger.BaselNSFRInput{
		InstitutionID: "WAVE7-TREASURY-BANK",
		Currency:      "USD",
		FundingItems: []ledger.NSFRFundingItem{
			{ItemID: "CET1-CAPITAL", Tier: ledger.NSFRASFCapitalAndLongTerm100, CarryingAmountMinor: 180_000_000_00},
			{ItemID: "RETAIL-DEPOSITS", Tier: ledger.NSFRASFStableRetail95, CarryingAmountMinor: 500_000_000_00},
			{ItemID: "CORP-OPERATIONAL", Tier: ledger.NSFRASFWholesaleOperational50, CarryingAmountMinor: 200_000_000_00},
		},
		AssetItems: []ledger.NSFRAssetItem{
			{ItemID: "CB-RESERVES", Tier: ledger.NSFRRSFCashAndCentralBank0, CarryingAmountMinor: 120_000_000_00},
			{ItemID: "UST-L1", Tier: ledger.NSFRRSFUnencumberedLevel1_5, CarryingAmountMinor: 160_000_000_00},
			{ItemID: "RESI-MORTGAGES", Tier: ledger.NSFRRSFResidentialMortgage65, CarryingAmountMinor: 400_000_000_00},
			{ItemID: "CORP-LOANS", Tier: ledger.NSFRRSFPerformingLoans85, CarryingAmountMinor: 200_000_000_00},
		},
	})
	if err != nil || !nsfrRep.Compliant || nsfrRep.NSFRBps < ledger.NSFRMinimumComplianceBps {
		return nil, fmt.Errorf("commerce/wave7: ComputeBaselNSFR failed: rep=%+v err=%v", nsfrRep, err)
	}

	now := time.Date(2026, 11, 15, 16, 0, 0, 0, time.UTC)
	pacsDoc, err := ledger.BuildPacs009V10FITransfer(ledger.Pacs009V10TransferSpec{
		MessageID:            "PACS009V10-WAVE7-001",
		CreationDateTime:     now,
		SettlementDate:       "2026-11-16",
		SettlementMethod:     "COVE",
		InstructingAgentBIC:  "CHASUS33XXX",
		InstructedAgentBIC:   "CITIUS33XXX",
		IntermediaryAgent1BIC: "IRVTUS3NXXX",
		InstructionID:        "INSTR-WAVE7-001",
		EndToEndID:           "E2E-WAVE7-001",
		TxID:                 "TX-WAVE7-001",
		SettlementPriority:   "HIGH",
		AmountMinor:          15_000_000_00,
		Currency:             "USD",
		DebtorFIBIC:          "DEUTDEFFXXX",
		DebtorFIName:         "Deutsche Bank AG",
		DebtorAccountIBAN:    "DE89370400440532013000",
		CreditorFIBIC:        "BARCGB22XXX",
		CreditorFIName:       "Barclays Bank PLC",
		CreditorAccountIBAN:  "GB29NWBK60161331926819",
		PurposeCode:          "INTC",
		RemittanceInfo:       "Wave 7 CBPR+ USD Cover Transfer",
		UnderlyingCustomerTransfer: &ledger.Pacs009V10UnderlyingCustomerCreditTransfer{
			DebtorName:            "EuroGrid GmbH",
			DebtorIBAN:            "DE89370400440532013000",
			DebtorAgentBIC:        "DEUTDEFFXXX",
			CreditorAgentBIC:      "BARCGB22XXX",
			CreditorName:          "Thames Turbines PLC",
			CreditorIBAN:          "GB29NWBK60161331926819",
			InstructedAmountMinor: 15_000_000_00,
			InstructedCurrency:    "USD",
			RemittanceInfo:        "HVDC Transformer Settlement",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: BuildPacs009V10FITransfer: %w", err)
	}
	eng := ledger.NewEngine()
	for _, sp := range []ledger.AccountSpec{
		{ID: "nostro:usd:citi", Name: "USD Nostro at Citi", Type: ledger.AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "vostro:usd:deut", Name: "USD Vostro Deutsche Bank", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "equity:usd:tier1", Name: "USD Tier 1 Capital", Type: ledger.AccountEquity, Currency: "USD"},
	} {
		if err := eng.RegisterAccount(sp); err != nil {
			return nil, fmt.Errorf("commerce/wave7: RegisterAccount(%s): %w", sp.ID, err)
		}
	}
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "wave7-prefund-nostro",
		Description: "Prefund USD Nostro and Vostro",
		Timestamp:   now,
		Postings: []ledger.Posting{
			{AccountID: "nostro:usd:citi", Type: ledger.EntryDebit, AmountCents: 25_000_000_00, Currency: "USD"},
			{AccountID: "vostro:usd:deut", Type: ledger.EntryCredit, AmountCents: 15_000_000_00, Currency: "USD"},
			{AccountID: "equity:usd:tier1", Type: ledger.EntryCredit, AmountCents: 10_000_000_00, Currency: "USD"},
		},
	}); err != nil {
		return nil, fmt.Errorf("commerce/wave7: prefund Nostro/Vostro: %w", err)
	}
	pacsRes, err := ledger.SettlePacs009V10FITransfer(eng, ledger.Pacs009V10SettlementRequest{
		SettlementID:    "SETTLE-WAVE7-COV-01",
		Direction:       ledger.Pacs009V10OutboundNostro,
		NostroAccountID: "nostro:usd:citi",
		VostroAccountID: "vostro:usd:deut",
		Document:        pacsDoc,
		SettledAt:       now,
	})
	if err != nil || !pacsRes.TrialBalanceOK || len(pacsRes.Legs) != 1 || !pacsRes.Legs[0].IsCoverPayment {
		return nil, fmt.Errorf("commerce/wave7: SettlePacs009V10FITransfer failed: res=%+v err=%v", pacsRes, err)
	}

	// 4. Privacy v0.2.0: Rényi DP Accountant + Discrete Gaussian Blotter Notional Release.
	rdp := privacy.NewRDPAccountant()
	blotterNotionals := []int64{4100, 4250, 3980, 4600, 4120, 4390}
	noisySum, err := privacy.ReleaseDPInt64Sum(blotterNotionals, 0, 5000, 15000, 1, rdp)
	if err != nil {
		return nil, fmt.Errorf("commerce/wave7: ReleaseDPInt64Sum: %w", err)
	}
	if err := rdp.RecordSubsampledGaussian(0.02, 4.0, 10); err != nil {
		return nil, fmt.Errorf("commerce/wave7: RecordSubsampledGaussian: %w", err)
	}
	const delta = 1e-6
	eps, optAlpha := rdp.ConvertToApproxDP(delta)
	if eps <= 0 || optAlpha <= 1.0 {
		return nil, errors.New("commerce/wave7: invalid (epsilon, delta)-DP conversion from RDPAccountant")
	}

	allCertified := icebergReplenished &&
		stpOK &&
		fbaOut.Cleared &&
		fbaOut.ExactConservationOK &&
		tsyOut.TotalAwardedQuantity == 100_000_000 &&
		vcgRep.IndividuallyRational &&
		vcgRep.IncentiveCompatible &&
		len(irrbbRep.Scenarios) == 6 &&
		lcrRep.Compliant &&
		nsfrRep.Compliant &&
		pacsRes.TrialBalanceOK &&
		pacsRes.Legs[0].IsCoverPayment &&
		eps > 0

	return &OrderBookFBAIRRBBLCRReport{
		OrderBookVersion:          orderbook.Version,
		IcebergReplenished:        icebergReplenished,
		STPPreventedSelfTrade:     stpOK,
		STPCanceledMakerQty:       stpRep.STPEvents[0].MakerCanceledQty,
		Microstructure:            micro,
		FBAOutcome:                fbaOut,
		TreasuryOutcome:           tsyOut,
		VCGVerification:           vcgRep,
		IRRBB:                     irrbbRep,
		LCR:                       lcrRep,
		NSFR:                      nsfrRep,
		Pacs009V10SettledMinor:    pacsRes.TotalSettledMinor,
		Pacs009V10TrialBalanceOK:  pacsRes.TrialBalanceOK,
		Pacs009V10CoverVerified:   pacsRes.Legs[0].IsCoverPayment,
		DPBlotterNoisyNotionalSum: noisySum,
		DPBlotterEpsilon:          eps,
		DPBlotterOptimalAlpha:     optAlpha,
		DPBlotterDelta:            delta,
		AllCertified:              allCertified,
	}, nil
}
