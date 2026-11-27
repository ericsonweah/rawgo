package orderbook

import (
	"math"
	"testing"
)

func TestPriceTimePriorityLOBKyleLambdaAndAlmgrenChrissExecution(t *testing.T) {
	lob := NewLimitOrderBook("RAW-USD")

	// 1. Add resting asks at 10100 (FIFO: ask-1 then ask-2) and 10200 (ask-3), and resting bid at 9900
	_, _ = lob.SubmitOrder("ask-1", "SELL", "LIMIT", 10100, 50)
	_, _ = lob.SubmitOrder("ask-2", "SELL", "LIMIT", 10100, 40)
	_, _ = lob.SubmitOrder("ask-3", "SELL", "LIMIT", 10200, 60)
	_, _ = lob.SubmitOrder("bid-1", "BUY", "LIMIT", 9900, 100)

	// 2. FOK order for 200 @ 10200 exceeds available 150 -> must reject with 0 fills and leave book untouched!
	fokFills, err := lob.SubmitOrder("buy-fok-too-large", "BUY", "FOK", 10200, 200)
	if err != nil || len(fokFills) != 0 {
		t.Fatalf("expected oversized FOK to reject cleanly, got fills=%v err=%v", fokFills, err)
	}

	// 3. Aggressive BUY LIMIT for 70 @ 10150 must match 50 from ask-1 first, then 20 from ask-2 at maker price 10100
	fills, err := lob.SubmitOrder("buy-1", "BUY", "LIMIT", 10150, 70)
	if err != nil || len(fills) != 2 {
		t.Fatalf("expected 2 FIFO fills, got %v (err=%v)", fills, err)
	}
	if fills[0].SellOrderID != "ask-1" || fills[0].Quantity != 50 || fills[0].Price != 10100 {
		t.Fatalf("expected first fill against ask-1 for 50 @ 10100, got %+v", fills[0])
	}
	if fills[1].SellOrderID != "ask-2" || fills[1].Quantity != 20 || fills[1].Price != 10100 {
		t.Fatalf("expected second fill against ask-2 for 20 @ 10100, got %+v", fills[1])
	}

	metrics := lob.SnapshotMetrics()
	if metrics.BestBid != 9900 || metrics.BestAsk != 10100 || metrics.TotalTradedVolume != 70 {
		t.Fatalf("unexpected LOB metrics: %+v", metrics)
	}

	// 4. Verify Kyle's Lambda estimator on synthetic linear impact DeltaP = 0.025 * OFI
	ofi := []float64{-200, -100, 0, 100, 200}
	dp := []float64{-5.0, -2.5, 0.0, 2.5, 5.0}
	lambda, r2, err := EstimateKyleLambda(ofi, dp)
	if err != nil || math.Abs(lambda-0.025) > 1e-9 || math.Abs(r2-1.0) > 1e-9 {
		t.Fatalf("expected Kyle lambda=0.025 R^2=1.0, got lambda=%f r2=%f err=%v", lambda, r2, err)
	}

	// 5. Verify Almgren-Chriss optimal execution trajectory is front-loaded (trades[0] > trades[last]) for positive risk aversion
	sched, err := SolveAlmgrenChrissTrajectory(10000, 1.0, 10, 0.30, 0.01, 0.001, 0.5)
	if err != nil {
		t.Fatalf("SolveAlmgrenChrissTrajectory failed: %v", err)
	}
	if sched.TradeSizes[0] <= sched.TradeSizes[len(sched.TradeSizes)-1] {
		t.Fatalf("expected risk-averse Almgren-Chriss schedule to front-load execution: first=%f last=%f",
			sched.TradeSizes[0], sched.TradeSizes[len(sched.TradeSizes)-1])
	}
}
