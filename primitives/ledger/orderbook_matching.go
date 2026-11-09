// Origin: primitives/orderbook (RawGo native first-party copy for standalone independence)
package ledger

import (
	"errors"
	"sort"
)

// ClearingOrder represents a resting or incoming order in the double-entry clearing order book.
type ClearingOrder struct {
	ID        string `json:"id"`
	Trader    string `json:"trader"`
	Side      string `json:"side"` // "BUY" or "SELL"
	Price     int64  `json:"price"`
	Quantity  int64  `json:"quantity"`
	Remaining int64  `json:"remaining"`
	Seq       uint64 `json:"seq"`
}

// ClearingSettlementFill represents an atomic matched trade with double-entry cash and asset deltas.
type ClearingSettlementFill struct {
	BuyOrderID  string `json:"buy_order_id"`
	SellOrderID string `json:"sell_order_id"`
	Buyer       string `json:"buyer"`
	Seller      string `json:"seller"`
	Price       int64  `json:"price"`
	Quantity    int64  `json:"quantity"`
	CashNotional int64 `json:"cash_notional"`
}

// LedgerOrderBookSettlementEngine matches orders via Price-Time Priority (FIFO) and records double-entry clearing balances.
type LedgerOrderBookSettlementEngine struct {
	bids         []*ClearingOrder
	asks         []*ClearingOrder
	seq          uint64
	CashBalances map[string]int64
	AssetHoldings map[string]int64
}

// NewLedgerOrderBookSettlementEngine initializes a Price-Time Priority clearing engine.
func NewLedgerOrderBookSettlementEngine() *LedgerOrderBookSettlementEngine {
	return &LedgerOrderBookSettlementEngine{
		CashBalances:  make(map[string]int64),
		AssetHoldings: make(map[string]int64),
	}
}

// SubmitAndSettle matches an incoming order and atomically updates buyer/seller cash and asset ledger balances.
func (e *LedgerOrderBookSettlementEngine) SubmitAndSettle(id, trader, side string, price, qty int64) ([]ClearingSettlementFill, error) {
	if (side != "BUY" && side != "SELL") || price <= 0 || qty <= 0 {
		return nil, errors.New("ledger: invalid clearing order parameters")
	}
	e.seq++
	ord := &ClearingOrder{
		ID: id, Trader: trader, Side: side, Price: price, Quantity: qty, Remaining: qty, Seq: e.seq,
	}
	var fills []ClearingSettlementFill
	if side == "BUY" {
		for len(e.asks) > 0 && ord.Remaining > 0 && e.asks[0].Price <= ord.Price {
			ask := e.asks[0]
			m := ord.Remaining
			if ask.Remaining < m {
				m = ask.Remaining
			}
			notional := ask.Price * m
			fills = append(fills, ClearingSettlementFill{
				BuyOrderID: ord.ID, SellOrderID: ask.ID, Buyer: ord.Trader, Seller: ask.Trader,
				Price: ask.Price, Quantity: m, CashNotional: notional,
			})
			e.CashBalances[ord.Trader] -= notional
			e.CashBalances[ask.Trader] += notional
			e.AssetHoldings[ord.Trader] += m
			e.AssetHoldings[ask.Trader] -= m
			ord.Remaining -= m
			ask.Remaining -= m
			if ask.Remaining == 0 {
				e.asks = e.asks[1:]
			}
		}
		if ord.Remaining > 0 {
			e.bids = append(e.bids, ord)
			sort.SliceStable(e.bids, func(i, j int) bool {
				if e.bids[i].Price != e.bids[j].Price {
					return e.bids[i].Price > e.bids[j].Price
				}
				return e.bids[i].Seq < e.bids[j].Seq
			})
		}
	} else {
		for len(e.bids) > 0 && ord.Remaining > 0 && e.bids[0].Price >= ord.Price {
			bid := e.bids[0]
			m := ord.Remaining
			if bid.Remaining < m {
				m = bid.Remaining
			}
			notional := bid.Price * m
			fills = append(fills, ClearingSettlementFill{
				BuyOrderID: bid.ID, SellOrderID: ord.ID, Buyer: bid.Trader, Seller: ord.Trader,
				Price: bid.Price, Quantity: m, CashNotional: notional,
			})
			e.CashBalances[bid.Trader] -= notional
			e.CashBalances[ord.Trader] += notional
			e.AssetHoldings[bid.Trader] += m
			e.AssetHoldings[ord.Trader] -= m
			ord.Remaining -= m
			bid.Remaining -= m
			if bid.Remaining == 0 {
				e.bids = e.bids[1:]
			}
		}
		if ord.Remaining > 0 {
			e.asks = append(e.asks, ord)
			sort.SliceStable(e.asks, func(i, j int) bool {
				if e.asks[i].Price != e.asks[j].Price {
					return e.asks[i].Price < e.asks[j].Price
				}
				return e.asks[i].Seq < e.asks[j].Seq
			})
		}
	}
	return fills, nil
}
