package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/disruptor"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
)

// DisruptorManager integrates the standalone LMAX Disruptor-style lock-free RingBuffer
// and deterministic price-time priority Limit-Order Book (`github.com/ericsonweah/rawgo/primitives/disruptor`)
// with `app.Ledger` (`github.com/ericsonweah/rawgo/primitives/ledger`) for instant double-entry settlement.
type DisruptorManager struct {
	mu         sync.Mutex
	app        *App
	Engine     *disruptor.DisruptorMatchingEngine
	FeePolicy  ledger.SettlementFeePolicy
	Receipts   []ledger.SettlementReceipt
	AutoSettle bool
}

func (a *App) configureDisruptorIntegration() error {
	eng, err := disruptor.NewDisruptorMatchingEngine("BTC-USD", 1024, disruptor.ProducerSingle)
	if err != nil {
		return err
	}
	mgr := &DisruptorManager{
		app:    a,
		Engine: eng,
		FeePolicy: ledger.SettlementFeePolicy{
			MakerFeeBps:        10,
			TakerFeeBps:        20,
			FeeTreasuryAccount: "exchange_fee_treasury",
			UseEscrowAccounts:  false,
		},
		AutoSettle: true,
	}
	eng.OnFill = func(f disruptor.TradeFill) {
		if !mgr.AutoSettle || a.Ledger == nil || a.Ledger.Engine == nil {
			return
		}
		receipt, err := a.Ledger.Engine.SettleTradeFill(ledger.OrderSettlementFill{
			MatchSequence:  f.MatchSequence,
			Symbol:         f.Symbol,
			MakerOrderID:   f.MakerOrderID,
			MakerAccountID: f.MakerAccountID,
			TakerOrderID:   f.TakerOrderID,
			TakerAccountID: f.TakerAccountID,
			TakerSide:      string(f.TakerSide),
			PriceTicks:     f.PriceTicks,
			QuantityLots:   f.QuantityLots,
			NotionalCents:  f.NotionalCents,
		}, mgr.FeePolicy)
		if err == nil {
			mgr.Receipts = append(mgr.Receipts, receipt)
		}
	}

	a.Disruptor = mgr
	mgr.registerRoutes()
	mgr.registerOperations()
	return nil
}

// SubmitAndDrain publishes an OrderCommand to the lock-free ring buffer and drains available matches.
func (m *DisruptorManager) SubmitAndDrain(cmd disruptor.OrderCommand) (int64, []disruptor.MatchResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cmd.Command == 0 {
		cmd.Command = disruptor.CmdPlaceOrder
	}
	seq := m.Engine.PublishCommand(cmd)
	res, err := m.Engine.DrainAvailable()
	return seq, res, err
}

func (m *DisruptorManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/disruptor/order", func(w http.ResponseWriter, r *http.Request) {
		var cmd disruptor.OrderCommand
		if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		seq, results, err := m.SubmitAndDrain(cmd)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		m.mu.Lock()
		receipts := append([]ledger.SettlementReceipt(nil), m.Receipts...)
		m.mu.Unlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                  true,
			"sequence":            seq,
			"results":             results,
			"settlement_receipts": receipts,
		})
	})

	m.app.Router.Get("/api/disruptor/book", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		snap := m.Engine.Book.SnapshotL2(10)
		vwapBuy, filledBuy := m.Engine.Book.ComputeVWAP(disruptor.SideBuy, 5)
		receipts := len(m.Receipts)
		m.mu.Unlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                   true,
			"snapshot":             snap,
			"vwap_buy_5_lots":      vwapBuy,
			"vwap_filled_buy_lots": filledBuy,
			"settled_trades":       receipts,
		})
	})

	m.app.Router.Get("/_rawgo/disruptor/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		snap := m.Engine.Book.SnapshotL2(5)
		receipts := len(m.Receipts)
		m.mu.Unlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"primitive":      "github.com/ericsonweah/rawgo/primitives/disruptor",
			"symbol":         snap.Symbol,
			"ring_capacity":  m.Engine.Ring.Capacity(),
			"cursor":         m.Engine.Ring.Cursor(),
			"match_sequence": snap.MatchSequence,
			"settled_trades": receipts,
		})
	})
}

func (m *DisruptorManager) registerOperations() {
	if m.app == nil {
		return
	}
	m.app.RegisterOperation("disruptor.submit_order", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		orderID := fmt.Sprint(input["order_id"])
		accountID := fmt.Sprint(input["account_id"])
		side := disruptor.Side(fmt.Sprint(input["side"]))
		otype := disruptor.OrderType(fmt.Sprint(input["type"]))
		var priceTicks, qtyLots int64
		switch v := input["price_ticks"].(type) {
		case int64:
			priceTicks = v
		case int:
			priceTicks = int64(v)
		case float64:
			priceTicks = int64(v)
		}
		switch v := input["quantity_lots"].(type) {
		case int64:
			qtyLots = v
		case int:
			qtyLots = int64(v)
		case float64:
			qtyLots = int64(v)
		}
		seq, results, err := m.SubmitAndDrain(disruptor.OrderCommand{
			Command:      disruptor.CmdPlaceOrder,
			OrderID:      orderID,
			AccountID:    accountID,
			Symbol:       m.Engine.Book.Symbol(),
			Side:         side,
			Type:         otype,
			PriceTicks:   priceTicks,
			QuantityLots: qtyLots,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"sequence": seq,
			"results":  results,
		}, nil
	})
}
