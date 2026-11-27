package mvc

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/sim"
)

// SimManager integrates the standalone Discrete-Event Queueing Simulator,
// Erlang-C M/M/c Solver & Universal Scalability Law Engine (`primitives/sim`),
// and Dormand-Prince DOPRI5(4) FSAL ODE Integrator (`primitives/ode`) with
// bounded CPU execution (`app.ExecuteCPUBounded`) and `primitives/resilience`.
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
		if req.MaxCustomers > 250000 {
			req.MaxCustomers = 250000
		}
		var analytical *sim.MMcAnalyticalMetrics
		var simRes *sim.SimulationResult
		err := m.app.ExecuteCPUBounded(r.Context(), func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var sErr error
			analytical, sErr = sim.SolveMMc(req.ArrivalRate, req.ServiceRate, req.Servers)
			if sErr != nil {
				return sErr
			}
			simRes, sErr = sim.SimulateMMcQueue(sim.SimulationConfig{
				ArrivalRate:  req.ArrivalRate,
				ServiceRate:  req.ServiceRate,
				Servers:      req.Servers,
				MaxCustomers: req.MaxCustomers,
				Seed:         42,
			})
			return sErr
		})
		if err != nil {
			writeCPUExecutionError(w, err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"analytical": analytical,
			"simulation": simRes,
		})
	})

	// Applied mathematics & dynamical modeling endpoint running Dormand-Prince DOPRI5(4) FSAL + dense output
	// inside the bounded CPUExecutionBudget with optional parameter sweep.
	m.app.Router.Post("/api/sim/ode", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model        string    `json:"model"` // "lotka_volterra" | "damped_oscillator" | "sir"
			T0           float64   `json:"t0"`
			TEnd         float64   `json:"t_end"`
			InitialState []float64 `json:"initial_state"`
			Params       []float64 `json:"params"`
			DenseSamples int       `json:"dense_samples"`
		}
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		modelName := strings.ToLower(strings.TrimSpace(req.Model))
		if modelName == "" {
			modelName = "lotka_volterra"
		}
		if req.TEnd <= req.T0 {
			req.T0 = 0
			req.TEnd = 10.0
		}
		if req.DenseSamples <= 0 {
			req.DenseSamples = 25
		} else if req.DenseSamples > 500 {
			req.DenseSamples = 500
		}

		var vf ode.VectorFunction
		var y0 []float64
		switch modelName {
		case "damped_oscillator":
			zeta, omega := 0.15, 2.0*math.Pi
			if len(req.Params) >= 2 {
				zeta, omega = req.Params[0], req.Params[1]
			}
			y0 = req.InitialState
			if len(y0) != 2 {
				y0 = []float64{1.0, 0.0}
			}
			vf = func(_ float64, y []float64) []float64 {
				return []float64{y[1], -2*zeta*omega*y[1] - omega*omega*y[0]}
			}
		case "sir":
			beta, gamma := 0.35, 0.10
			if len(req.Params) >= 2 {
				beta, gamma = req.Params[0], req.Params[1]
			}
			y0 = req.InitialState
			if len(y0) != 3 {
				y0 = []float64{0.99, 0.01, 0.0}
			}
			vf = func(_ float64, y []float64) []float64 {
				inf := beta * y[0] * y[1]
				rec := gamma * y[1]
				return []float64{-inf, inf - rec, rec}
			}
		default:
			alpha, beta, delta, gamma := 1.1, 0.4, 0.1, 0.4
			if len(req.Params) >= 4 {
				alpha, beta, delta, gamma = req.Params[0], req.Params[1], req.Params[2], req.Params[3]
			}
			y0 = req.InitialState
			if len(y0) != 2 {
				y0 = []float64{10.0, 5.0}
			}
			vf = func(_ float64, y []float64) []float64 {
				return []float64{
					alpha*y[0] - beta*y[0]*y[1],
					delta*y[0]*y[1] - gamma*y[1],
				}
			}
		}

		var report ode.ODEDOPRI5DenseReport
		err := m.app.ExecuteCPUBounded(r.Context(), func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var iErr error
			report, iErr = ode.IntegrateDOPRI5FSALDense(vf, req.T0, req.TEnd, y0, ode.RK45Options{
				AbsTol: 1e-9,
				RelTol: 1e-8,
			}, req.DenseSamples)
			return iErr
		})
		if err != nil {
			writeCPUExecutionError(w, err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"model":  modelName,
			"report": report,
		})
	}).Name("sim.ode")

	m.app.Router.Get("/_rawgo/sim/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-erlangc-usl-discrete-event-sim",
			"ready":  true,
		})
	})
}
