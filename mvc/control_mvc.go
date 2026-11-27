package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/control"
)

// ControlManager integrates the standalone github.com/ericsonweah/rawgo/primitives/control Kalman Filter,
// Discrete Algebraic Riccati Equation (LQR), and Anti-Windup PID engine into RawGo MVC.
type ControlManager struct {
	app        *App
	solvesCount atomic.Uint64
}

func (a *App) configureControlIntegration() error {
	a.Control = newControlManager(a)
	return nil
}

func newControlManager(app *App) *ControlManager {
	m := &ControlManager{app: app}
	m.registerRoutes()
	return m
}

// SolveLQR solves the infinite-horizon discrete-time LQR problem.
func (m *ControlManager) SolveLQR(a, b, q, r [][]float64) (control.LQRResult, error) {
	res, err := control.SolveDiscreteLQR(a, b, q, r, 500, 1e-10)
	if err == nil {
		m.solvesCount.Add(1)
	}
	return res, err
}

func (m *ControlManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/control/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, _ := m.SolveLQR(
			[][]float64{{1, 0.1}, {0, 1}},
			[][]float64{{0.005}, {0.1}},
			[][]float64{{1, 0}, {0, 1}},
			[][]float64{{0.1}},
		)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":    "github.com/ericsonweah/rawgo/primitives/control",
			"status":       "ready",
			"solves_count": m.solvesCount.Load(),
			"lqr_gain":     res.GainK,
			"lqr_residual": res.Residual,
		})
	}))

	m.app.Router.Post("/api/control/lqr", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			A [][]float64 `json:"a"`
			B [][]float64 `json:"b"`
			Q [][]float64 `json:"q"`
			R [][]float64 `json:"r"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := m.SolveLQR(req.A, req.B, req.Q, req.R)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))
}
