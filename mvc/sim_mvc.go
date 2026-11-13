package mvc

import (
	"encoding/json"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/sim"
)

// SimManager integrates the standalone Discrete-Event Queueing Simulator,
// Erlang-C M/M/c Solver & Universal Scalability Law Engine (`primitives/sim`)
// with `primitives/resilience`.
type SimManager struct {
	app *App
}

func (a *App) configureSimIntegration() error {
	mgr := &SimManager{app: a}
	a.Sim = mgr
	mgr.registerRoutes()
	return nil
}

// RecommendBulkhead computes an Erlang-C bulkhead sizing recommendation via `primitives/resilience`.
func (m *SimManager) RecommendBulkhead(arrivalRPS, serviceRPS float64, workers int, targetWaitSec float64) (*resilience.BulkheadCapacityRecommendation, error) {
	return resilience.RecommendBulkheadCapacity(arrivalRPS, serviceRPS, workers, targetWaitSec)
}

func (m *SimManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/sim/mmc", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ArrivalRate  float64 `json:"arrival_rate"`
			ServiceRate  float64 `json:"service_rate"`
			Servers      int     `json:"servers"`
			MaxCustomers int     `json:"max_customers"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		analytical, err := sim.SolveMMc(req.ArrivalRate, req.ServiceRate, req.Servers)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		simRes, err := sim.SimulateMMcQueue(sim.SimulationConfig{
			ArrivalRate:  req.ArrivalRate,
			ServiceRate:  req.ServiceRate,
			Servers:      req.Servers,
			MaxCustomers: req.MaxCustomers,
			Seed:         42,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"analytical": analytical,
			"simulation": simRes,
		})
	})

	m.app.Router.Get("/_rawgo/sim/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-erlangc-usl-discrete-event-sim",
			"ready":  true,
		})
	})
}
