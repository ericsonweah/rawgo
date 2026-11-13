package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/orderbook"
)

// OrderBookManager exposes Price-Time Priority Limit Order Book matching, Kyle's Lambda, and Almgren-Chriss execution in MVC.
type OrderBookManager struct {
	app            *App
	mu             sync.RWMutex
	lastMetrics    orderbook.OrderBookMetrics
	lastSchedule   *orderbook.AlmgrenChrissSchedule
	lastKyleLambda float64
	simulationsRun int
}

func (a *App) configureOrderBookIntegration() error {
	a.OrderBook = newOrderBookManager(a)
	return nil
}

func newOrderBookManager(app *App) *OrderBookManager {
	lob := orderbook.NewLimitOrderBook("RAW-USD")
	_, _ = lob.SubmitOrder("ask-1", "SELL", "LIMIT", 10100, 50)
	_, _ = lob.SubmitOrder("ask-2", "SELL", "LIMIT", 10100, 40)
	_, _ = lob.SubmitOrder("bid-1", "BUY", "LIMIT", 9900, 100)
	_, _ = lob.SubmitOrder("buy-1", "BUY", "LIMIT", 10150, 70)
	sched, _ := orderbook.SolveAlmgrenChrissTrajectory(10000, 1.0, 10, 0.30, 0.01, 0.001, 0.5)
	kyle, _, _ := orderbook.EstimateKyleLambda([]float64{-200, -100, 0, 100, 200}, []float64{-5.0, -2.5, 0.0, 2.5, 5.0})
	m := &OrderBookManager{
		app:            app,
		lastMetrics:    lob.SnapshotMetrics(),
		lastSchedule:   sched,
		lastKyleLambda: kyle,
		simulationsRun: 1,
	}
	m.registerRoutes()
	return m
}

func (m *OrderBookManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/orderbook/match", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Symbol        string  `json:"symbol"`
			InitialShares float64 `json:"initial_shares"`
			RiskAversion  float64 `json:"risk_aversion"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Symbol == "" {
			req.Symbol = "RAW-USD"
		}
		if req.InitialShares <= 0 {
			req.InitialShares = 10000
		}
		if req.RiskAversion <= 0 {
			req.RiskAversion = 0.5
		}

		lob := orderbook.NewLimitOrderBook(req.Symbol)
		_, _ = lob.SubmitOrder("ask-1", "SELL", "LIMIT", 10100, 50)
		_, _ = lob.SubmitOrder("ask-2", "SELL", "LIMIT", 10100, 40)
		_, _ = lob.SubmitOrder("bid-1", "BUY", "LIMIT", 9900, 100)
		fills, err := lob.SubmitOrder("buy-1", "BUY", "LIMIT", 10150, 70)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sched, err := orderbook.SolveAlmgrenChrissTrajectory(req.InitialShares, 1.0, 10, 0.30, 0.01, 0.001, req.RiskAversion)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		kyle, r2, _ := orderbook.EstimateKyleLambda([]float64{-200, -100, 0, 100, 200}, []float64{-5.0, -2.5, 0.0, 2.5, 5.0})
		metrics := lob.SnapshotMetrics()

		m.mu.Lock()
		m.lastMetrics = metrics
		m.lastSchedule = sched
		m.lastKyleLambda = kyle
		m.simulationsRun++
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ok",
			"fills":           fills,
			"metrics":         metrics,
			"kyle_lambda":     kyle,
			"kyle_r_squared":  r2,
			"almgren_chriss":  sched,
		})
	}))

	m.app.Router.Get("/_rawgo/orderbook/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":           "orderbook.PriceTimePriorityLOB+KyleLambda+AlmgrenChriss",
			"simulations_run":  m.simulationsRun,
			"last_metrics":     m.lastMetrics,
			"last_kyle_lambda": m.lastKyleLambda,
			"last_schedule":    m.lastSchedule,
		})
	}))
}
