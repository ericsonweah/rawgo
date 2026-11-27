package orderbook

import (
	"fmt"
	"math"
	"sync"
	"testing"
)

func TestL3OrderBookTimeInForceAndPostOnly(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	book := NewL3OrderBook("BTC-USD")

	// Passive GTC resting quotes: Bid 10000 (qty 50), Ask 10100 (qty 60), Ask 10200 (qty 40)
	if rep, err := book.SubmitOrder(L3Order{ID: "bid-1", Side: "BUY", Price: 10000, DisplayQty: 50, TimeInForce: GTC}); err != nil || rep.Status != L3StatusResting {
		t.Fatalf("unexpected resting bid-1: rep=%+v err=%v", rep, err)
	}
	if rep, err := book.SubmitOrder(L3Order{ID: "ask-1", Side: "SELL", Price: 10100, DisplayQty: 60, TimeInForce: GTC}); err != nil || rep.Status != L3StatusResting {
		t.Fatalf("unexpected resting ask-1: rep=%+v err=%v", rep, err)
	}
	if rep, err := book.SubmitOrder(L3Order{ID: "ask-2", Side: "SELL", Price: 10200, DisplayQty: 40, TimeInForce: GTC}); err != nil || rep.Status != L3StatusResting {
		t.Fatalf("unexpected resting ask-2: rep=%+v err=%v", rep, err)
	}

	// PostOnly BUY at 10100 locks bestAsk=10100 -> must reject with zero fills and leave ask-1 intact.
	poCross, err := book.SubmitOrder(L3Order{ID: "po-cross-buy", Side: "BUY", Price: 10100, DisplayQty: 25, TimeInForce: PostOnly})
	if err != nil {
		t.Fatalf("PostOnly crossing returned unexpected error: %v", err)
	}
	if !poCross.Rejected || poCross.Status != L3StatusRejectedPostOnly || len(poCross.Fills) != 0 {
		t.Fatalf("expected PostOnly crossing rejection, got %+v", poCross)
	}
	if ord, ok := book.GetOrder("ask-1"); !ok || ord.DisplayQty != 60 {
		t.Fatalf("ask-1 should remain untouched at 60, got %+v (ok=%v)", ord, ok)
	}

	// PostOnly BUY at 10050 does NOT cross bestAsk=10100 -> must rest cleanly as maker.
	poMaker, err := book.SubmitOrder(L3Order{ID: "po-maker-buy", Side: "BUY", Price: 10050, DisplayQty: 30, TimeInForce: PostOnly})
	if err != nil || poMaker.Rejected || poMaker.Status != L3StatusResting {
		t.Fatalf("expected passive PostOnly order to rest, got rep=%+v err=%v", poMaker, err)
	}

	// FOK BUY for 120 @ 10200 exceeds available 60+40=100 -> must reject atomically with zero book mutation.
	fokReject, err := book.SubmitOrder(L3Order{ID: "fok-oversized", Side: "BUY", Price: 10200, DisplayQty: 120, TimeInForce: FOK})
	if err != nil || !fokReject.Rejected || fokReject.Status != L3StatusRejectedFOK || len(fokReject.Fills) != 0 {
		t.Fatalf("expected oversized FOK rejection, got rep=%+v err=%v", fokReject, err)
	}

	// IOC BUY for 80 @ 10100 fills 60 against ask-1 and cancels remaining 20 without resting.
	iocRep, err := book.SubmitOrder(L3Order{ID: "ioc-partial", Side: "BUY", Price: 10100, DisplayQty: 80, TimeInForce: IOC})
	if err != nil {
		t.Fatalf("IOC order failed: %v", err)
	}
	if iocRep.Status != L3StatusCanceledIOC || iocRep.FilledQty != 60 || iocRep.CanceledQty != 20 {
		t.Fatalf("unexpected IOC report: %+v", iocRep)
	}
	if _, stillResting := book.GetOrder("ioc-partial"); stillResting {
		t.Fatalf("IOC remainder must never rest on book")
	}

	// FOK BUY for 40 @ 10200 exactly matches remaining ask-2.
	fokFill, err := book.SubmitOrder(L3Order{ID: "fok-exact", Side: "BUY", Price: 10200, DisplayQty: 40, TimeInForce: FOK})
	if err != nil || fokFill.Rejected || fokFill.Status != L3StatusFilled || fokFill.FilledQty != 40 {
		t.Fatalf("expected exact FOK fill of 40, got rep=%+v err=%v", fokFill, err)
	}
}

func TestL3IcebergFIFOReplenishmentQueuePriority(t *testing.T) {
	book := NewL3OrderBook("ETH-USD")

	// Iceberg Ask-A arrives first at 20000: DisplayQty=100, HiddenReserveQty=200 (total 300).
	if _, err := book.SubmitOrder(L3Order{
		ID:               "iceberg-A",
		ParticipantID:    "MM-1",
		Side:             "SELL",
		Price:            20000,
		DisplayQty:       100,
		HiddenReserveQty: 200,
		TimeInForce:      GTC,
	}); err != nil {
		t.Fatalf("submit iceberg-A: %v", err)
	}

	// Lit Ask-B arrives second at 20000: DisplayQty=100, HiddenReserveQty=0.
	if _, err := book.SubmitOrder(L3Order{
		ID:            "lit-B",
		ParticipantID: "MM-2",
		Side:          "SELL",
		Price:         20000,
		DisplayQty:    100,
		TimeInForce:   GTC,
	}); err != nil {
		t.Fatalf("submit lit-B: %v", err)
	}

	// Before matching, visible depth at 20000 must be 100 + 100 = 200 (hidden=200 concealed).
	ms := ComputeL3Microstructure(book, 5)
	if ms.BestAskQty != 200 || ms.HiddenAskVolume != 200 {
		t.Fatalf("expected BestAskQty=200 HiddenAskVolume=200, got %+v", ms)
	}

	// Aggressive BUY for 250 @ 20000:
	//   1) Exhausts iceberg-A's initial 100 slice -> iceberg-A replenishes 100 at BACK of 20000 queue behind lit-B!
	//   2) Matches 100 against lit-B (exhausting lit-B)!
	//   3) Matches remaining 50 against iceberg-A's replenished slice!
	rep, err := book.SubmitOrder(L3Order{
		ID:            "taker-buy-250",
		ParticipantID: "TAKER-1",
		Side:          "BUY",
		Price:         20000,
		DisplayQty:    250,
		TimeInForce:   IOC,
	})
	if err != nil {
		t.Fatalf("taker-buy-250 failed: %v", err)
	}
	if rep.Status != L3StatusFilled || rep.FilledQty != 250 || len(rep.Fills) != 3 {
		t.Fatalf("expected 3 FIFO fills totaling 250, got %+v", rep)
	}
	if rep.Fills[0].MakerOrderID != "iceberg-A" || rep.Fills[0].Quantity != 100 || !rep.Fills[0].MakerReplenished {
		t.Fatalf("fill[0] expected iceberg-A 100 replenished=true, got %+v", rep.Fills[0])
	}
	if rep.Fills[1].MakerOrderID != "lit-B" || rep.Fills[1].Quantity != 100 {
		t.Fatalf("fill[1] expected lit-B 100 (ahead of replenished iceberg slice!), got %+v", rep.Fills[1])
	}
	if rep.Fills[2].MakerOrderID != "iceberg-A" || rep.Fills[2].Quantity != 50 {
		t.Fatalf("fill[2] expected iceberg-A 50, got %+v", rep.Fills[2])
	}

	iceAfter, ok := book.GetOrder("iceberg-A")
	if !ok || iceAfter.DisplayQty != 50 || iceAfter.HiddenReserveQty != 100 || iceAfter.ReplenishCount != 1 {
		t.Fatalf("expected iceberg-A resting with disp=50 hid=100 repl=1, got %+v", iceAfter)
	}
}

func TestL3ModifyOrderQueuePriorityPreservationVsReset(t *testing.T) {
	book := NewL3OrderBook("SOL-USD")

	_, _ = book.SubmitOrder(L3Order{ID: "bid-first", Side: "BUY", Price: 15000, DisplayQty: 100, TimeInForce: GTC})
	_, _ = book.SubmitOrder(L3Order{ID: "bid-second", Side: "BUY", Price: 15000, DisplayQty: 100, TimeInForce: GTC})

	// 1. In-place size reduction (100 -> 60 at same price 15000) MUST preserve FIFO queue priority ahead of bid-second!
	modDown, err := book.ModifyOrder(L3ModifyRequest{
		OrderID:       "bid-first",
		NewPrice:      15000,
		NewDisplayQty: 60,
	})
	if err != nil || !modDown.PriorityPreserved || modDown.PriorityReset {
		t.Fatalf("expected size reduction to preserve priority, got %+v (err=%v)", modDown, err)
	}
	q1 := book.QueueOrderIDsAtPrice("BUY", 15000)
	if len(q1) != 2 || q1[0] != "bid-first" || q1[1] != "bid-second" {
		t.Fatalf("expected [bid-first, bid-second] after size reduction, got %v", q1)
	}

	// 2. Size increase (60 -> 90 at same price 15000) MUST reset queue priority behind bid-second!
	modUp, err := book.ModifyOrder(L3ModifyRequest{
		OrderID:       "bid-first",
		NewPrice:      15000,
		NewDisplayQty: 90,
	})
	if err != nil || modUp.PriorityPreserved || !modUp.PriorityReset {
		t.Fatalf("expected size increase to reset priority, got %+v (err=%v)", modUp, err)
	}
	q2 := book.QueueOrderIDsAtPrice("BUY", 15000)
	if len(q2) != 2 || q2[0] != "bid-second" || q2[1] != "bid-first" {
		t.Fatalf("expected [bid-second, bid-first] after size increase, got %v", q2)
	}

	// 3. Price amendment to a new best bid (15010) moves bid-first to top of book.
	modPrice, err := book.ModifyOrder(L3ModifyRequest{
		OrderID:       "bid-first",
		NewPrice:      15010,
		NewDisplayQty: 90,
	})
	if err != nil || !modPrice.PriorityReset {
		t.Fatalf("expected price change to reset priority, got %+v (err=%v)", modPrice, err)
	}
	ms := ComputeL3Microstructure(book, 2)
	if ms.BestBidTicks != 15010 || ms.BestBidQty != 90 {
		t.Fatalf("expected BestBid=15010 qty=90, got %+v", ms)
	}
}

func TestL3SelfTradePreventionAllFourModes(t *testing.T) {
	t.Run("STPCancelNewest", func(t *testing.T) {
		book := NewL3OrderBook("RAW-USD")
		_, _ = book.SubmitOrder(L3Order{ID: "maker-self", ParticipantID: "FIRM-A", Side: "SELL", Price: 1000, DisplayQty: 50, TimeInForce: GTC})
		_, _ = book.SubmitOrder(L3Order{ID: "maker-other", ParticipantID: "FIRM-B", Side: "SELL", Price: 1000, DisplayQty: 50, TimeInForce: GTC})

		rep, err := book.SubmitOrder(L3Order{
			ID:            "taker-self",
			ParticipantID: "FIRM-A",
			Side:          "BUY",
			Price:         1000,
			DisplayQty:    80,
			TimeInForce:   GTC,
			STPMode:       STPCancelNewest,
		})
		if err != nil {
			t.Fatalf("STPCancelNewest failed: %v", err)
		}
		if rep.Status != L3StatusCanceledSTP || rep.FilledQty != 0 || rep.CanceledQty != 80 || len(rep.STPEvents) != 1 {
			t.Fatalf("expected incoming canceled with 0 fills, got %+v", rep)
		}
		if m, ok := book.GetOrder("maker-self"); !ok || m.DisplayQty != 50 {
			t.Fatalf("expected resting maker-self preserved at 50, got %+v", m)
		}
	})

	t.Run("STPCancelOldest", func(t *testing.T) {
		book := NewL3OrderBook("RAW-USD")
		_, _ = book.SubmitOrder(L3Order{ID: "maker-self", ParticipantID: "FIRM-A", Side: "SELL", Price: 1000, DisplayQty: 50, TimeInForce: GTC})
		_, _ = book.SubmitOrder(L3Order{ID: "maker-other", ParticipantID: "FIRM-B", Side: "SELL", Price: 1000, DisplayQty: 50, TimeInForce: GTC})

		rep, err := book.SubmitOrder(L3Order{
			ID:            "taker-self",
			ParticipantID: "FIRM-A",
			Side:          "BUY",
			Price:         1000,
			DisplayQty:    80,
			TimeInForce:   GTC,
			STPMode:       STPCancelOldest,
		})
		if err != nil {
			t.Fatalf("STPCancelOldest failed: %v", err)
		}
		// maker-self canceled (0 wash fill), 50 filled against maker-other, remaining 30 rests as BUY @ 1000!
		if rep.FilledQty != 50 || rep.RemainingDisplayQty != 30 || len(rep.STPEvents) != 1 || rep.STPEvents[0].MakerCanceledQty != 50 {
			t.Fatalf("unexpected STPCancelOldest report: %+v", rep)
		}
		if _, exists := book.GetOrder("maker-self"); exists {
			t.Fatalf("maker-self should have been canceled by STPCancelOldest")
		}
	})

	t.Run("STPCancelBoth", func(t *testing.T) {
		book := NewL3OrderBook("RAW-USD")
		_, _ = book.SubmitOrder(L3Order{ID: "maker-self", ParticipantID: "FIRM-A", Side: "SELL", Price: 1000, DisplayQty: 50, HiddenReserveQty: 25, TimeInForce: GTC})
		_, _ = book.SubmitOrder(L3Order{ID: "maker-other", ParticipantID: "FIRM-B", Side: "SELL", Price: 1000, DisplayQty: 50, TimeInForce: GTC})

		rep, err := book.SubmitOrder(L3Order{
			ID:            "taker-self",
			ParticipantID: "FIRM-A",
			Side:          "BUY",
			Price:         1000,
			DisplayQty:    60,
			TimeInForce:   GTC,
			STPMode:       STPCancelBoth,
		})
		if err != nil {
			t.Fatalf("STPCancelBoth failed: %v", err)
		}
		if rep.Status != L3StatusCanceledSTP || rep.FilledQty != 0 || rep.CanceledQty != 60 {
			t.Fatalf("unexpected STPCancelBoth report: %+v", rep)
		}
		if len(rep.STPEvents) != 1 || rep.STPEvents[0].MakerCanceledQty != 75 || rep.STPEvents[0].TakerCanceledQty != 60 {
			t.Fatalf("expected both maker(75) and taker(60) canceled, got %+v", rep.STPEvents)
		}
		if _, exists := book.GetOrder("maker-self"); exists {
			t.Fatalf("maker-self must be removed under STPCancelBoth")
		}
	})

	t.Run("STPDecrementAndCancel", func(t *testing.T) {
		book := NewL3OrderBook("RAW-USD")
		// Resting maker-self has 40; maker-other has 50 at 1000.
		_, _ = book.SubmitOrder(L3Order{ID: "maker-self", ParticipantID: "FIRM-A", Side: "SELL", Price: 1000, DisplayQty: 40, TimeInForce: GTC})
		_, _ = book.SubmitOrder(L3Order{ID: "maker-other", ParticipantID: "FIRM-B", Side: "SELL", Price: 1000, DisplayQty: 50, TimeInForce: GTC})

		// Taker-self arrives for 70: decrements 40 against maker-self (0 wash fill), leaving 30 which fills against maker-other!
		rep, err := book.SubmitOrder(L3Order{
			ID:            "taker-self",
			ParticipantID: "FIRM-A",
			Side:          "BUY",
			Price:         1000,
			DisplayQty:    70,
			TimeInForce:   IOC,
			STPMode:       STPDecrementAndCancel,
		})
		if err != nil {
			t.Fatalf("STPDecrementAndCancel failed: %v", err)
		}
		if rep.FilledQty != 30 || rep.CanceledQty != 40 || len(rep.Fills) != 1 || rep.Fills[0].MakerOrderID != "maker-other" {
			t.Fatalf("expected 40 decremented + 30 filled against maker-other, got %+v", rep)
		}
	})
}

func TestL3MicrostructureMicropriceMultiLevelOFIAndVWAPSweep(t *testing.T) {
	book := NewL3OrderBook("ES-FUT")

	// Build 3-level bid & ask book:
	// Bids: 300 @ 10000, 200 @ 9990, 100 @ 9980 (total visible bid = 600)
	// Asks: 100 @ 10100, 150 @ 10200, 250 @ 10300 (total visible ask = 500)
	_, _ = book.SubmitOrder(L3Order{ID: "b1", Side: "BUY", Price: 10000, DisplayQty: 300, TimeInForce: GTC})
	_, _ = book.SubmitOrder(L3Order{ID: "b2", Side: "BUY", Price: 9990, DisplayQty: 200, TimeInForce: GTC})
	_, _ = book.SubmitOrder(L3Order{ID: "b3", Side: "BUY", Price: 9980, DisplayQty: 100, TimeInForce: GTC})

	_, _ = book.SubmitOrder(L3Order{ID: "a1", Side: "SELL", Price: 10100, DisplayQty: 100, TimeInForce: GTC})
	_, _ = book.SubmitOrder(L3Order{ID: "a2", Side: "SELL", Price: 10200, DisplayQty: 150, TimeInForce: GTC})
	_, _ = book.SubmitOrder(L3Order{ID: "a3", Side: "SELL", Price: 10300, DisplayQty: 250, TimeInForce: GTC})

	ms := ComputeL3Microstructure(book, 3)

	// Stoikov Microprice = (10000*100 + 10100*300) / (300 + 100) = 4,030,000 / 400 = 10075.0 ticks
	if math.Abs(ms.MicropriceTicks-10075.0) > 1e-9 {
		t.Fatalf("expected MicropriceTicks=10075.0, got %.6f", ms.MicropriceTicks)
	}
	// L1 Imbalance = (300 - 100) / 400 = +5000 bps; 3-level BookImbalance = (600 - 500) / 1100 = +909 bps
	if ms.L1ImbalanceBps != 5000 || ms.BookImbalanceBps != 909 {
		t.Fatalf("expected L1ImbalanceBps=5000 BookImbalanceBps=909, got L1=%d Book=%d", ms.L1ImbalanceBps, ms.BookImbalanceBps)
	}
	// Multi-level OFI from empty baseline:
	// Level 0: +300 - 100 = +200
	// Level 1: +200 - 150 = +50
	// Level 2: +100 - 250 = -150
	// Sum = +100
	if ms.LevelOFI[0] != 200 || ms.LevelOFI[1] != 50 || ms.LevelOFI[2] != -150 || ms.OrderFlowImbalance != 100 {
		t.Fatalf("unexpected Cont-Kukanov-Stoikov multi-level OFI: %+v", ms)
	}

	// Reset OFI accumulator and submit a passive bid size addition (+50 at level 2: 9990) and lift 40 of L1 ask (10100):
	book.ResetOFIAccumulator()
	_, _ = book.SubmitOrder(L3Order{ID: "b2-add", Side: "BUY", Price: 9990, DisplayQty: 50, TimeInForce: GTC})
	_, _ = book.SubmitOrder(L3Order{ID: "lift-a1", Side: "BUY", Price: 10100, DisplayQty: 40, TimeInForce: IOC})

	msAfter := ComputeL3Microstructure(book, 3)
	// Level 0 ask dropped by 40 -> e^a_0 = -40 -> OFI_0 = +40; Level 1 bid increased by 50 -> e^b_1 = +50 -> OFI_1 = +50; Total = +90!
	if msAfter.LevelOFI[0] != 40 || msAfter.LevelOFI[1] != 50 || msAfter.OrderFlowImbalance != 90 {
		t.Fatalf("expected incremental OFI [40, 50, 0] sum=90, got %+v", msAfter)
	}

	// Non-mutating VWAPExecutionSweep BUY for 200 across remaining asks (60 @ 10100 + 140 @ 10200):
	// Notional = 60*10100 + 140*10200 = 606,000 + 1,428,000 = 2,034,000 -> VWAP = 10170.0 ticks!
	sweep, err := book.VWAPExecutionSweep("BUY", 200)
	if err != nil {
		t.Fatalf("VWAPExecutionSweep failed: %v", err)
	}
	if !sweep.FullyFillable || sweep.FilledQty != 200 || sweep.LevelsConsumed != 2 || math.Abs(sweep.VWAPTicks-10170.0) > 1e-9 {
		t.Fatalf("unexpected VWAPExecutionSweep result: %+v", sweep)
	}
}

func TestL3OrderBookConcurrentSafety(t *testing.T) {
	book := NewL3OrderBook("CONC-USD")
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				id := fmt.Sprintf("ord-%d-%d", worker, i)
				side := "BUY"
				price := int64(9900 + (i % 15) * 10)
				if i%2 == 1 {
					side = "SELL"
					price = int64(10000 + (i % 15) * 10)
				}
				_, _ = book.SubmitOrder(L3Order{
					ID:               id,
					ParticipantID:    fmt.Sprintf("P-%d", worker%3),
					Side:             side,
					Price:            price,
					DisplayQty:       10,
					HiddenReserveQty: 10,
					TimeInForce:      GTC,
					STPMode:          STPDecrementAndCancel,
				})
				if i%4 == 0 {
					_ = ComputeL3Microstructure(book, 5)
					_, _ = book.VWAPExecutionSweep("BUY", 25)
				}
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkL3OrderBookMatchingIcebergSTP(b *testing.B) {
	book := NewL3OrderBook("BENCH-USD")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("o-%d", i)
		if i%2 == 0 {
			_, _ = book.SubmitOrder(L3Order{
				ID:               id,
				ParticipantID:    fmt.Sprintf("MM-%d", i%5),
				Side:             "SELL",
				Price:            10000 + int64(i%8)*10,
				DisplayQty:       25,
				HiddenReserveQty: 50,
				TimeInForce:      GTC,
				STPMode:          STPDecrementAndCancel,
			})
		} else {
			_, _ = book.SubmitOrder(L3Order{
				ID:            id,
				ParticipantID: fmt.Sprintf("MM-%d", i%7),
				Side:          "BUY",
				Price:         10030,
				DisplayQty:    40,
				TimeInForce:   IOC,
				STPMode:       STPCancelOldest,
			})
		}
	}
}

func BenchmarkComputeL3MicrostructureAndVWAPSweep(b *testing.B) {
	book := NewL3OrderBook("BENCH-DEPTH")
	for lvl := 0; lvl < 10; lvl++ {
		_, _ = book.SubmitOrder(L3Order{
			ID:               fmt.Sprintf("bid-%d", lvl),
			Side:             "BUY",
			Price:            10000 - int64(lvl)*10,
			DisplayQty:       100 + int64(lvl)*25,
			HiddenReserveQty: 200,
			TimeInForce:      GTC,
		})
		_, _ = book.SubmitOrder(L3Order{
			ID:               fmt.Sprintf("ask-%d", lvl),
			Side:             "SELL",
			Price:            10010 + int64(lvl)*10,
			DisplayQty:       100 + int64(lvl)*25,
			HiddenReserveQty: 200,
			TimeInForce:      GTC,
		})
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = ComputeL3Microstructure(book, 5)
		_, _ = book.VWAPExecutionSweep("BUY", 450)
	}
}
