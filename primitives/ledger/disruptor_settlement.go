package ledger

import (
	"fmt"
	"strings"
)

// OrderSettlementFill represents a matched trade execution from a deterministic limit-order book.
type OrderSettlementFill struct {
	MatchSequence  uint64 `json:"match_sequence"`
	Symbol         string `json:"symbol"`
	MakerOrderID   string `json:"maker_order_id"`
	MakerAccountID string `json:"maker_account_id"`
	TakerOrderID   string `json:"taker_order_id"`
	TakerAccountID string `json:"taker_account_id"`
	TakerSide      string `json:"taker_side"` // "BUY" or "SELL"
	PriceTicks     int64  `json:"price_ticks"`
	QuantityLots   int64  `json:"quantity_lots"`
	NotionalCents  int64  `json:"notional_cents"`
}

// SettlementFeePolicy configures maker/taker fee basis points and the exchange fee treasury account.
type SettlementFeePolicy struct {
	MakerFeeBps        int64  `json:"maker_fee_bps"`
	TakerFeeBps        int64  `json:"taker_fee_bps"`
	FeeTreasuryAccount string `json:"fee_treasury_account"`
	UseEscrowAccounts  bool   `json:"use_escrow_accounts"`
}

// SettlementReceipt records the atomic double-entry clearing of a matched order-book fill.
type SettlementReceipt struct {
	MatchSequence      uint64      `json:"match_sequence"`
	TxID               string      `json:"tx_id"`
	BuyerAccountID     string      `json:"buyer_account_id"`
	SellerAccountID    string      `json:"seller_account_id"`
	NotionalCents      int64       `json:"notional_cents"`
	MakerFeeCents      int64       `json:"maker_fee_cents"`
	TakerFeeCents      int64       `json:"taker_fee_cents"`
	NetSellerCredit    int64       `json:"net_seller_credit"`
	TotalBuyerDebit    int64       `json:"total_buyer_debit"`
	Transaction        Transaction `json:"transaction"`
	StateRoot          string      `json:"state_root"`
}

// ReserveOrderCollateral moves collateralCents from accountID into "escrow:<accountID>" via a balanced double-entry transaction.
func (e *Engine) ReserveOrderCollateral(txID, accountID, orderID string, collateralCents int64) (Transaction, error) {
	accountID = strings.TrimSpace(accountID)
	escrowAcc := "escrow:" + accountID
	return e.CommitTransaction(Transaction{
		TxID:        txID,
		Description: fmt.Sprintf("escrow reserve order %s", orderID),
		Postings: []Posting{
			{AccountID: accountID, Type: EntryDebit, AmountCents: collateralCents},
			{AccountID: escrowAcc, Type: EntryCredit, AmountCents: collateralCents},
		},
	})
}

// ReleaseOrderCollateral returns unused collateralCents from "escrow:<accountID>" back to accountID.
func (e *Engine) ReleaseOrderCollateral(txID, accountID, orderID string, releaseCents int64) (Transaction, error) {
	accountID = strings.TrimSpace(accountID)
	escrowAcc := "escrow:" + accountID
	return e.CommitTransaction(Transaction{
		TxID:        txID,
		Description: fmt.Sprintf("escrow release order %s", orderID),
		Postings: []Posting{
			{AccountID: escrowAcc, Type: EntryDebit, AmountCents: releaseCents},
			{AccountID: accountID, Type: EntryCredit, AmountCents: releaseCents},
		},
	})
}

// SettleTradeFill atomically clears a matched order-book fill into a balanced double-entry ledger transaction.
func (e *Engine) SettleTradeFill(fill OrderSettlementFill, policy SettlementFeePolicy) (SettlementReceipt, error) {
	notional := fill.NotionalCents
	if notional <= 0 {
		notional = fill.PriceTicks * fill.QuantityLots
	}
	if notional <= 0 {
		return SettlementReceipt{}, ErrUnbalancedPostings
	}
	feeAcc := strings.TrimSpace(policy.FeeTreasuryAccount)
	if feeAcc == "" {
		feeAcc = "exchange_fee_treasury"
	}

	makerFee := (notional * policy.MakerFeeBps) / 10000
	takerFee := (notional * policy.TakerFeeBps) / 10000
	if makerFee < 0 {
		makerFee = 0
	}
	if takerFee < 0 {
		takerFee = 0
	}

	var buyerAcc, sellerAcc string
	var buyerFee, sellerFee int64
	if strings.EqualFold(strings.TrimSpace(fill.TakerSide), "BUY") {
		buyerAcc = strings.TrimSpace(fill.TakerAccountID)
		sellerAcc = strings.TrimSpace(fill.MakerAccountID)
		buyerFee = takerFee
		sellerFee = makerFee
	} else {
		buyerAcc = strings.TrimSpace(fill.MakerAccountID)
		sellerAcc = strings.TrimSpace(fill.TakerAccountID)
		buyerFee = makerFee
		sellerFee = takerFee
	}

	buyerSource := buyerAcc
	if policy.UseEscrowAccounts {
		buyerSource = "escrow:" + buyerAcc
	}

	totalBuyerDebit := notional + buyerFee
	netSellerCredit := notional - sellerFee
	totalFeeCredit := buyerFee + sellerFee

	postings := []Posting{
		{AccountID: buyerSource, Type: EntryDebit, AmountCents: totalBuyerDebit},
		{AccountID: sellerAcc, Type: EntryCredit, AmountCents: netSellerCredit},
	}
	if totalFeeCredit > 0 {
		postings = append(postings, Posting{
			AccountID:   feeAcc,
			Type:        EntryCredit,
			AmountCents: totalFeeCredit,
		})
	}

	txID := fmt.Sprintf("settle-%s-%d", fill.Symbol, fill.MatchSequence)
	tx, err := e.CommitTransaction(Transaction{
		TxID:        txID,
		Description: fmt.Sprintf("LOB fill %s seq=%d (%s -> %s)", fill.Symbol, fill.MatchSequence, buyerAcc, sellerAcc),
		Postings:    postings,
	})
	if err != nil {
		return SettlementReceipt{}, err
	}

	return SettlementReceipt{
		MatchSequence:   fill.MatchSequence,
		TxID:            txID,
		BuyerAccountID:  buyerAcc,
		SellerAccountID: sellerAcc,
		NotionalCents:   notional,
		MakerFeeCents:   makerFee,
		TakerFeeCents:   takerFee,
		NetSellerCredit: netSellerCredit,
		TotalBuyerDebit: totalBuyerDebit,
		Transaction:     tx,
		StateRoot:       tx.StateRoot,
	}, nil
}
