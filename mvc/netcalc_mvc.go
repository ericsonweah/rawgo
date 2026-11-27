package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/netcalc"
	"github.com/ericsonweah/rawgo/primitives/quic"
)

// NetCalcManager integrates `github.com/ericsonweah/rawgo/primitives/netcalc` and `quic.ComputeQUICPacingAndDelayBound` into MVC.
type NetCalcManager struct {
	app *App
}

func (a *App) configureNetCalcIntegration() error {
	m := &NetCalcManager{app: a}
	a.NetCalc = m
	m.registerRoutes()
	return nil
}

// ComparePBOO computes Pay-Bursts-Only-Once vs. Hop-by-Hop latency bounds.
func (m *NetCalcManager) ComparePBOO(arrival netcalc.ArrivalCurve, hops []netcalc.ServiceCurve) (netcalc.PBOOComparison, error) {
	return netcalc.ComparePayBurstsOnlyOnce(arrival, hops)
}

// ComputeQUICBounds evaluates the companion QUIC token-bucket pacing and buffer bound.
func (m *NetCalcManager) ComputeQUICBounds(spec quic.QUICNetworkCalculusSpec) (quic.QUICDelayBacklogBound, error) {
	return quic.ComputeQUICPacingAndDelayBound(spec)
}

func (m *NetCalcManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	m.app.Router.Get("/_rawgo/netcalc/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive": "github.com/ericsonweah/rawgo/primitives/netcalc",
			"status":    "ready",
		})
	}))
	m.app.Router.Post("/api/netcalc/bounds", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Arrival  netcalc.ArrivalCurve         `json:"arrival"`
			Hops     []netcalc.ServiceCurve       `json:"hops"`
			QUICSpec quic.QUICNetworkCalculusSpec `json:"quic_spec"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		pboo, err := m.ComparePBOO(req.Arrival, req.Hops)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		qBound, err := m.ComputeQUICBounds(req.QUICSpec)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"pboo_comparison": pboo,
			"quic_bounds":     qBound,
		})
	}))
}
