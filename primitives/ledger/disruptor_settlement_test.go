package ledger

import (
	"testing"
)

func TestOrderBookDoubleEntrySettlementWithEscrowAndMakerTakerFees(t *testing.T) {
	eng := NewEngine()

	// Fund buyer ("trader-inst") with $1,000,000.00 (100,000,000 cents) and seller ("mm-alpha") with $100,000.00
	if _, err := eng.Mint("mint-buyer", "trader-inst", 100_000_000); err != nil {
		t.Fatalf("Mint buyer: %v", err)
	}
	if _, err := eng.Mint("mint-seller", "mm-alpha", 10_000_000); err != nil {
		t.Fatalf("Mint seller: %v", err)
	}

	// Reserve $300,000.00 (30,000,000 cents) in buyer's escrow for an order
	if _, err := eng.ReserveOrderCollateral("escrow-ord-1", "trader-inst", "ord-buy-1", 30_000_000); err != nil {
		t.Fatalf("ReserveOrderCollateral: %v", err)
	}
	if got := eng.Balance("escrow:trader-inst"); got != 30_000_000 {
		t.Fatalf("expected escrow balance 30,000,000, got %d", got)
	}

	// Settle a matched fill of 5 BTC @ $50,000.00 (5,000,000 cents per lot => 25,000,000 cents notional)
	// Maker fee = 10 bps (25,000 cents), Taker fee = 20 bps (50,000 cents)
	receipt, err := eng.SettleTradeFill(OrderSettlementFill{
		MatchSequence:  1,
		Symbol:         "BTC-USD",
		MakerOrderID:   "ask-1",
		MakerAccountID: "mm-alpha",
		TakerOrderID:   "ord-buy-1",
		TakerAccountID: "trader-inst",
		TakerSide:      "BUY",
		PriceTicks:     5_000_000,
		QuantityLots:   5,
		NotionalCents:  25_000_000,
	}, SettlementFeePolicy{
		MakerFeeBps:        10,
		TakerFeeBps:        20,
		FeeTreasuryAccount: "exchange_fee_treasury",
		UseEscrowAccounts:  true,
	})
	if err != nil {
		t.Fatalf("SettleTradeFill failed: %v", err)
	}

	// Verify conservation of funds across buyer escrow, seller, and fee treasury
	// Buyer escrow debited 25,000,000 + 50,000 = 25,050,000 -> remaining escrow = 4,950,000
	if got := eng.Balance("escrow:trader-inst"); got != 4_950_000 {
		t.Fatalf("expected remaining escrow 4,950,000, got %d", got)
	}
	// Seller credited 25,000,000 - 25,000 = 24,975,000 -> new balance = 34,975,000
	if got := eng.Balance("mm-alpha"); got != 34_975_000 {
		t.Fatalf("expected seller balance 34,975,000, got %d", got)
	}
	// Exchange fee treasury credited 50,000 + 25,000 = 75,000
	if got := eng.Balance("exchange_fee_treasury"); got != 75_000 {
		t.Fatalf("expected fee treasury balance 75,000, got %d", got)
	}

	// Verify Merkle-Patricia inclusion proof for seller's settled balance
	proof := eng.ProveAccount("mm-alpha")
	if !VerifyProof(proof, receipt.StateRoot) {
		t.Fatalf("expected valid Merkle-Patricia proof for settled seller account against StateRoot %s", receipt.StateRoot)
	}
}
