package ledger

import "testing"

func TestLedgerOrderBookSettlementEngineInLedger(t *testing.T) {
	eng := NewLedgerOrderBookSettlementEngine()
	_, _ = eng.SubmitAndSettle("ask-1", "alice", "SELL", 100, 10)
	fills, err := eng.SubmitAndSettle("buy-1", "bob", "BUY", 105, 6)
	if err != nil || len(fills) != 1 {
		t.Fatalf("expected 1 clearing fill, got %v err=%v", fills, err)
	}
	// Double-entry invariant: sum of cash balances == 0 and sum of asset holdings == 0
	if eng.CashBalances["alice"]+eng.CashBalances["bob"] != 0 {
		t.Fatalf("cash conservation violated: %v", eng.CashBalances)
	}
	if eng.AssetHoldings["alice"]+eng.AssetHoldings["bob"] != 0 {
		t.Fatalf("asset conservation violated: %v", eng.AssetHoldings)
	}
	if eng.CashBalances["alice"] != 600 || eng.AssetHoldings["bob"] != 6 {
		t.Fatalf("unexpected settlement balances: cash=%v assets=%v", eng.CashBalances, eng.AssetHoldings)
	}
}
