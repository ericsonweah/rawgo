package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/orderbook"
)

func runShowcase() error {
	lob := orderbook.NewLimitOrderBook("RAW-USD")
	_, _ = lob.SubmitOrder("ask-1", "SELL", "LIMIT", 10100, 50)
	_, _ = lob.SubmitOrder("ask-2", "SELL", "LIMIT", 10100, 40)
	_, _ = lob.SubmitOrder("bid-1", "BUY", "LIMIT", 9900, 100)

	fills, err := lob.SubmitOrder("buy-1", "BUY", "LIMIT", 10150, 70)
	if err != nil || len(fills) != 2 {
		return fmt.Errorf("expected 2 fills, got %d err=%v", len(fills), err)
	}
	sched, err := orderbook.SolveAlmgrenChrissTrajectory(10000, 1.0, 10, 0.30, 0.01, 0.001, 0.5)
	if err != nil {
		return err
	}
	m := lob.SnapshotMetrics()
	fmt.Printf("OrderBook fills=%d vwap=%.1f kappa=%.4f firstTrade=%.2f\n",
		len(fills), m.VWAP, sched.Kappa, sched.TradeSizes[0])
	return nil
}

func main() {
	if err := runShowcase(); err != nil {
		panic(err)
	}
}
