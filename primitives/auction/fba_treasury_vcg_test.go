package auction

import (
	"fmt"
	"math"
	"testing"
)

func TestClearFrequentBatchAuctionStepCurvesMidpointAndProRataConservation(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	t.Run("MidpointPriceIntervalTieBreaking", func(t *testing.T) {
		// Buyer bids 10100 for 100; Seller offers 9900 for 100.
		// Every price in [9900, 10100] clears 100 units with 0 imbalance -> midpoint p* = 10000!
		out, err := ClearFrequentBatchAuction(FrequentBatchConfig{
			BatchID:  "FBA-MIDPOINT-1",
			Symbol:   "AAPL",
			TickSize: 1,
			Orders: []BatchOrder{
				{OrderID: "buy-1", Side: "BUY", LimitPriceTicks: 10100, Quantity: 100},
				{OrderID: "sell-1", Side: "SELL", LimitPriceTicks: 9900, Quantity: 100},
			},
		})
		if err != nil {
			t.Fatalf("ClearFrequentBatchAuction failed: %v", err)
		}
		if !out.Cleared || out.ClearingPriceTicks != 10000 || out.MatchedVolume != 100 || !out.ExactConservationOK {
			t.Fatalf("expected midpoint clearing p*=10000 vol=100, got %+v", out)
		}
		if out.PriceIntervalLowTicks != 9900 || out.PriceIntervalHighTicks != 10100 {
			t.Fatalf("expected optimal price interval [9900, 10100], got [%d, %d]",
				out.PriceIntervalLowTicks, out.PriceIntervalHighTicks)
		}
	})

	t.Run("MarketAndLimitLargestRemainderProRataConservation", func(t *testing.T) {
		// Supply at p <= 5000:
		//   - Market sell: 30
		//   - Limit sell @ 4950: 70
		//   Total supply at 5000 = 100.
		// Demand at p >= 5000:
		//   - Market buy: 20 (100% filled first)
		//   - Infra-marginal limit buy @ 5050: 30 (100% filled second -> 50 remaining for marginal tier!)
		//   - Three marginal tied limit buys @ 5000: quantities [30, 30, 30] (sum=90 > remaining 50):
		//     Exact quota = 30 * 50 / 90 = 16 + 60/90 -> Largest-Remainder awards [17, 17, 16] summing to exact 50!
		out, err := ClearFrequentBatchAuction(FrequentBatchConfig{
			BatchID:  "FBA-PRORATA-1",
			Symbol:   "SPY",
			TickSize: 10,
			Orders: []BatchOrder{
				{OrderID: "mkt-buy", Side: "BUY", IsMarket: true, Quantity: 20},
				{OrderID: "lim-buy-high", Side: "BUY", LimitPriceTicks: 5050, Quantity: 30},
				{OrderID: "lim-buy-tie-1", Side: "BUY", LimitPriceTicks: 5000, Quantity: 30},
				{OrderID: "lim-buy-tie-2", Side: "BUY", LimitPriceTicks: 5000, Quantity: 30},
				{OrderID: "lim-buy-tie-3", Side: "BUY", LimitPriceTicks: 5000, Quantity: 30},
				{OrderID: "lim-buy-ootm", Side: "BUY", LimitPriceTicks: 4900, Quantity: 80},
				{OrderID: "mkt-sell", Side: "SELL", IsMarket: true, Quantity: 30},
				{OrderID: "lim-sell-low", Side: "SELL", LimitPriceTicks: 4950, Quantity: 70},
				{OrderID: "lim-sell-ootm", Side: "SELL", LimitPriceTicks: 5100, Quantity: 60},
			},
		})
		if err != nil {
			t.Fatalf("ClearFrequentBatchAuction failed: %v", err)
		}
		if !out.Cleared || out.ClearingPriceTicks != 5000 || out.MatchedVolume != 100 || !out.ExactConservationOK {
			t.Fatalf("expected p*=5000 V*=100 conserved, got %+v", out)
		}
		if out.TotalBuyFilled != 100 || out.TotalSellFilled != 100 {
			t.Fatalf("conservation violated: buy=%d sell=%d", out.TotalBuyFilled, out.TotalSellFilled)
		}

		byID := make(map[string]BatchFillAllocation, len(out.Allocations))
		for _, a := range out.Allocations {
			byID[a.OrderID] = a
		}
		if byID["mkt-buy"].FilledQty != 20 || byID["lim-buy-high"].FilledQty != 30 {
			t.Fatalf("strictly higher-priority buyers must fill 100%%: mkt=%+v high=%+v", byID["mkt-buy"], byID["lim-buy-high"])
		}
		if byID["lim-buy-tie-1"].FilledQty != 17 || byID["lim-buy-tie-2"].FilledQty != 17 || byID["lim-buy-tie-3"].FilledQty != 16 {
			t.Fatalf("expected largest-remainder pro-rata [17, 17, 16], got [%d, %d, %d]",
				byID["lim-buy-tie-1"].FilledQty, byID["lim-buy-tie-2"].FilledQty, byID["lim-buy-tie-3"].FilledQty)
		}
		if byID["lim-buy-ootm"].FilledQty != 0 || byID["lim-sell-ootm"].FilledQty != 0 {
			t.Fatalf("out-of-the-money orders must receive 0 fills")
		}
	})
}

func TestClearMultiUnitTreasuryAuctionSingleAndMultiplePriceWith35PctCap(t *testing.T) {
	// Offering = $1,000,000,000 ($1,000M in millions = 1000 units).
	// 35% per-bidder cap = 350 units!
	// Non-competitive retail tenders: 100 units (awarded first -> 900 units left for primary dealers).
	// Primary dealers:
	//   - Dealer-A bids 500 @ 410 bps -> capped at 350! (remaining = 550)
	//   - Dealer-B bids 300 @ 415 bps -> awarded 300 in full! (remaining = 250)
	//   - Dealer-C bids 200 @ 420 bps & Dealer-D bids 300 @ 420 bps -> combined 500 > 250 at Stop-Out Rate 420 bps!
	//     Pro-rata 50%: Dealer-C gets 100, Dealer-D gets 150!
	//   - Dealer-E bids 200 @ 425 bps -> out of the money (0 awarded).
	bids := []TreasuryBid{
		{BidID: "nc-1", BidderID: "Retail-TreasuryDirect", NonCompetitive: true, Quantity: 100},
		{BidID: "pd-a", BidderID: "Dealer-A", RateBps: 410, Quantity: 500},
		{BidID: "pd-b", BidderID: "Dealer-B", RateBps: 415, Quantity: 300},
		{BidID: "pd-c", BidderID: "Dealer-C", RateBps: 420, Quantity: 200},
		{BidID: "pd-d", BidderID: "Dealer-D", RateBps: 420, Quantity: 300},
		{BidID: "pd-e", BidderID: "Dealer-E", RateBps: 425, Quantity: 200},
	}

	// 1. Single-Price (Dutch / Uniform Stop-Out Rate)
	singleOut, err := ClearMultiUnitTreasuryAuction(TreasuryAuctionConfig{
		AuctionID:      "UST-10Y-SINGLE",
		SecurityTerm:   "10Y-NOTE",
		Mechanism:      TreasurySinglePrice,
		OfferingAmount: 1000,
		Bids:           bids,
	})
	if err != nil {
		t.Fatalf("Single-Price Treasury auction failed: %v", err)
	}
	if singleOut.TotalAwardedQuantity != 1000 || singleOut.NonCompetitiveAwardedQty != 100 || singleOut.CompetitiveAwardedQty != 900 {
		t.Fatalf("unexpected awarded totals: %+v", singleOut)
	}
	if singleOut.StopOutRateBps != 420 || singleOut.LowAcceptedRateBps != 410 {
		t.Fatalf("expected StopOutRateBps=420 LowAcceptedRateBps=410, got %+v", singleOut)
	}
	if singleOut.BidderAwards["Dealer-A"] != 350 || singleOut.Allocations[1].CapTrimmedQty != 150 {
		t.Fatalf("expected Dealer-A capped at 350 (150 trimmed), got awards=%v alloc=%+v", singleOut.BidderAwards, singleOut.Allocations[1])
	}
	if singleOut.BidderAwards["Dealer-C"] != 100 || singleOut.BidderAwards["Dealer-D"] != 150 || singleOut.StopOutAllotmentBps != 5000 {
		t.Fatalf("expected 50%% pro-rata at stop-out (C=100, D=150), got %+v", singleOut)
	}
	// Total tendered = 100 + 500 + 300 + 200 + 300 + 200 = 1600 -> Bid-to-Cover = 1.60 (16000 bps)
	if math.Abs(singleOut.BidToCoverRatio-1.60) > 1e-9 || singleOut.BidToCoverBps != 16000 {
		t.Fatalf("expected BidToCover=1.60 (16000 bps), got ratio=%f bps=%d", singleOut.BidToCoverRatio, singleOut.BidToCoverBps)
	}
	// WeightedAvgAcceptedRate = (350*410 + 300*415 + 250*420) / 900 = (143500 + 124500 + 105000) / 900 = 373000 / 900 = 414.4444... bps
	// Tail = 420 - 414.4444... = 5.5555... bps
	wantAvg := 373000.0 / 900.0
	if math.Abs(singleOut.WeightedAvgAcceptedRateBps-wantAvg) > 1e-9 || math.Abs(singleOut.StopOutTailBps-(420.0-wantAvg)) > 1e-9 {
		t.Fatalf("unexpected WeightedAvgAcceptedRateBps=%f StopOutTailBps=%f", singleOut.WeightedAvgAcceptedRateBps, singleOut.StopOutTailBps)
	}
	// Under Single-Price, every winning allocation clears at uniform 420 bps!
	for _, a := range singleOut.Allocations {
		if a.AwardedQuantity > 0 && math.Abs(a.AwardedRateBps-420.0) > 1e-9 {
			t.Fatalf("expected uniform 420 bps on winner %+v", a)
		}
	}

	// 2. Multiple-Price (Discriminatory)
	multiOut, err := ClearMultiUnitTreasuryAuction(TreasuryAuctionConfig{
		AuctionID:      "UST-10Y-MULTI",
		SecurityTerm:   "10Y-NOTE",
		Mechanism:      TreasuryMultiplePrice,
		OfferingAmount: 1000,
		Bids:           bids,
	})
	if err != nil {
		t.Fatalf("Multiple-Price Treasury auction failed: %v", err)
	}
	// Non-competitive clears at WeightedAvgAcceptedRateBps; Dealer-A clears at 410; Dealer-B at 415; Dealer-C/D at 420!
	if math.Abs(multiOut.Allocations[0].AwardedRateBps-wantAvg) > 1e-9 {
		t.Fatalf("expected non-comp in Multiple-Price to clear at weighted avg %.4f, got %.4f", wantAvg, multiOut.Allocations[0].AwardedRateBps)
	}
	if multiOut.Allocations[1].AwardedRateBps != 410 || multiOut.Allocations[2].AwardedRateBps != 415 || multiOut.Allocations[3].AwardedRateBps != 420 {
		t.Fatalf("expected discriminatory pay-your-bid rates [410, 415, 420], got %+v", multiOut.Allocations)
	}
}

func TestVerifyVCGPropertiesIRAndDSICTruthfulness(t *testing.T) {
	cfg := Config{
		NumItems: 4,
		Bids: []PackageBid{
			{BidderID: "Telco-A", Items: []int{0, 1}, Value: 140},
			{BidderID: "Telco-A", Items: []int{0, 1, 2}, Value: 175},
			{BidderID: "Telco-B", Items: []int{2, 3}, Value: 150},
			{BidderID: "Telco-C", Items: []int{1, 2}, Value: 165},
			{BidderID: "Telco-D", Items: []int{0, 3}, Value: 110},
			{BidderID: "Telco-E", Items: []int{0, 1, 2, 3}, Value: 270},
		},
		UniformMaxBound: 300,
	}

	rep, err := VerifyVCGProperties(cfg)
	if err != nil {
		t.Fatalf("VerifyVCGProperties failed: %v", err)
	}
	if !rep.IndividuallyRational || !rep.IncentiveCompatible || !rep.NoPositiveTransfers {
		t.Fatalf("expected VCG IR & DSIC certification, got %+v", rep)
	}
	if rep.MinWinnerUtility < 0 || rep.MaxUnilateralRegret > 1e-9 {
		t.Fatalf("expected non-negative winner utility and 0 unilateral regret, got minUtil=%f maxRegret=%f",
			rep.MinWinnerUtility, rep.MaxUnilateralRegret)
	}
	if rep.TestedBidderCount != 5 || rep.TestedDeviations < 50 {
		t.Fatalf("expected thorough deviation sweep across all 5 bidders, got %+v", rep)
	}
}

func BenchmarkClearFrequentBatchAuction(b *testing.B) {
	orders := make([]BatchOrder, 0, 64)
	for i := 0; i < 32; i++ {
		orders = append(orders,
			BatchOrder{
				OrderID:         fmt.Sprintf("buy-%d", i),
				Side:            "BUY",
				LimitPriceTicks: 10000 + int64(i%10)*5,
				Quantity:        int64(10 + (i%7)*5),
			},
			BatchOrder{
				OrderID:         fmt.Sprintf("sell-%d", i),
				Side:            "SELL",
				LimitPriceTicks: 9980 + int64(i%10)*5,
				Quantity:        int64(10 + (i%5)*7),
			},
		)
	}
	cfg := FrequentBatchConfig{BatchID: "BENCH-FBA", Symbol: "RAW", TickSize: 5, Orders: orders}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ClearFrequentBatchAuction(cfg)
	}
}

func BenchmarkClearMultiUnitTreasuryAuctionAndVerifyVCG(b *testing.B) {
	tCfg := TreasuryAuctionConfig{
		AuctionID:      "BENCH-UST",
		Mechanism:      TreasurySinglePrice,
		OfferingAmount: 10_000,
		Bids: []TreasuryBid{
			{BidderID: "NC-1", NonCompetitive: true, Quantity: 500},
			{BidderID: "PD-1", RateBps: 405, Quantity: 4000},
			{BidderID: "PD-2", RateBps: 410, Quantity: 3500},
			{BidderID: "PD-3", RateBps: 412, Quantity: 3000},
			{BidderID: "PD-4", RateBps: 412, Quantity: 2500},
			{BidderID: "PD-5", RateBps: 418, Quantity: 2000},
		},
	}
	vcgCfg := Config{
		NumItems: 3,
		Bids: []PackageBid{
			{BidderID: "A", Items: []int{0, 1}, Value: 90},
			{BidderID: "B", Items: []int{2}, Value: 60},
			{BidderID: "C", Items: []int{0, 1, 2}, Value: 140},
		},
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ClearMultiUnitTreasuryAuction(tCfg)
		_, _ = VerifyVCGProperties(vcgCfg)
	}
}
