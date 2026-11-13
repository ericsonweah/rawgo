package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/gp"
)

// GPManager exposes Gaussian Process Regression (Kriging) and Bayesian Optimization
// (Expected Improvement / GP-UCB) endpoints in MVC.
type GPManager struct {
	app           *App
	mu            sync.RWMutex
	bayesOptRuns  int
	lastBestEI    float64
}

func (a *App) configureGPIntegration() error {
	a.GP = NewGPManager(a)
	a.GP.MountGP()
	return nil
}

// NewGPManager creates a new GPManager attached to the MVC application.
func NewGPManager(app *App) *GPManager {
	return &GPManager{app: app}
}

// MountGP registers the MVC routes for Gaussian Process regression and Bayesian Optimization.
func (m *GPManager) MountGP() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/gp/bayesopt", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Kernel     gp.KernelSpec `json:"kernel"`
			TrainX     [][]float64   `json:"train_x"`
			TrainY     []float64     `json:"train_y"`
			Candidates [][]float64   `json:"candidates"`
			Xi         float64       `json:"xi"`
			Kappa      float64       `json:"kappa"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rec, err := gp.RecommendNextPointBayesOpt(req.Kernel, req.TrainX, req.TrainY, req.Candidates, req.Xi, req.Kappa)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.bayesOptRuns++
		m.lastBestEI = rec.BestEIScore
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rec)
	}))

	m.app.Router.Get("/_rawgo/gp/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":      "gp",
			"status":         "ready",
			"bayes_opt_runs": m.bayesOptRuns,
			"last_best_ei":   m.lastBestEI,
		})
	}))
}
