package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/tropical"
)

// TropicalManager exposes Min-Plus / Max-Plus idempotent semiring algebra, Kleene star closure,
// and Karp's minimum/maximum mean cycle weight endpoints in MVC.
type TropicalManager struct {
	app            *App
	mu             sync.RWMutex
	analysesRun    int
	lastThroughput float64
}

func (a *App) configureTropicalIntegration() error {
	a.Tropical = NewTropicalManager(a)
	a.Tropical.MountTropical()
	return nil
}

// NewTropicalManager creates a new TropicalManager attached to the MVC application.
func NewTropicalManager(app *App) *TropicalManager {
	return &TropicalManager{app: app}
}

// MountTropical registers the MVC routes for Tropical Semiring and Karp Mean-Cycle analysis.
func (m *TropicalManager) MountTropical() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/tropical/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			MinPlusAdj [][]float64 `json:"min_plus_adj"`
			MaxPlusAdj [][]float64 `json:"max_plus_adj"`
			PolyCoeffs []float64   `json:"poly_coeffs,omitempty"`
			EvalX      float64     `json:"eval_x,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rep, err := tropical.AnalyzeTropicalSystem(req.MinPlusAdj, req.MaxPlusAdj)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var polyVal float64
		var roots []float64
		if len(req.PolyCoeffs) > 0 {
			polyVal, roots = tropical.EvalTropicalPolynomial(req.PolyCoeffs, req.EvalX)
		}

		m.mu.Lock()
		m.analysesRun++
		m.lastThroughput = rep.MaxPlusThroughput
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"cycle_report":   rep,
			"poly_value":     polyVal,
			"tropical_roots": roots,
		})
	}))

	m.app.Router.Get("/_rawgo/tropical/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":       "tropical",
			"status":          "ready",
			"analyses_run":    m.analysesRun,
			"last_throughput": m.lastThroughput,
		})
	}))
}
