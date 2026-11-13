package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/sde"
)

// SDEManager integrates the standalone github.com/ericsonweah/rawgo/primitives/sde Itô Stochastic Differential
// Equation (Euler-Maruyama & Milstein), Ornstein-Uhlenbeck, and Black-Scholes Greeks engine into MVC.
type SDEManager struct {
	app         *App
	pricingsRun atomic.Uint64
}

func (a *App) configureSDEIntegration() error {
	a.SDE = newSDEManager(a)
	return nil
}

func newSDEManager(app *App) *SDEManager {
	m := &SDEManager{app: app}
	m.registerRoutes()
	return m
}

// PriceOption computes both analytical Black-Scholes Greeks and Antithetic Monte-Carlo estimates.
func (m *SDEManager) PriceOption(spot, strike, rate, sigma, maturity float64, pairs int) (sde.BlackScholesGreeks, sde.MonteCarloResult, error) {
	bs, err := sde.BlackScholesAnalytical(spot, strike, rate, sigma, maturity)
	if err != nil {
		return sde.BlackScholesGreeks{}, sde.MonteCarloResult{}, err
	}
	mc, err := sde.BlackScholesMonteCarloAntithetic(spot, strike, rate, sigma, maturity, pairs, 2026)
	if err != nil {
		return sde.BlackScholesGreeks{}, sde.MonteCarloResult{}, err
	}
	m.pricingsRun.Add(1)
	return bs, mc, nil
}

func (m *SDEManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/sde/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bs, mc, _ := m.PriceOption(100, 100, 0.05, 0.20, 1.0, 2000)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":    "github.com/ericsonweah/rawgo/primitives/sde",
			"status":       "ready",
			"pricings_run": m.pricingsRun.Load(),
			"bs_call":      bs.CallPrice,
			"mc_call":      mc.CallPrice,
			"delta":        bs.CallDelta,
			"gamma":        bs.Gamma,
		})
	}))

	m.app.Router.Post("/api/sde/black-scholes", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Spot     float64 `json:"spot"`
			Strike   float64 `json:"strike"`
			Rate     float64 `json:"rate"`
			Sigma    float64 `json:"sigma"`
			Maturity float64 `json:"maturity"`
			Pairs    int     `json:"pairs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Pairs <= 0 {
			req.Pairs = 5000
		}
		bs, mc, err := m.PriceOption(req.Spot, req.Strike, req.Rate, req.Sigma, req.Maturity, req.Pairs)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"analytical": bs,
			"monte_carlo": mc,
		})
	}))
}
