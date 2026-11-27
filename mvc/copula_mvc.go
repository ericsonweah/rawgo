package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/copula"
)

// CopulaManager exposes Sklar rank-correlation, Gaussian/Clayton/Gumbel/Frank copula calibration,
// and upper/lower tail-dependence joint risk endpoints in MVC.
type CopulaManager struct {
	app          *App
	mu           sync.RWMutex
	fitsRun      int
	lastTau      float64
	lastLambdaU  float64
}

func (a *App) configureCopulaIntegration() error {
	a.Copula = NewCopulaManager(a)
	a.Copula.MountCopula()
	return nil
}

// NewCopulaManager creates a new CopulaManager attached to the MVC application.
func NewCopulaManager(app *App) *CopulaManager {
	return &CopulaManager{app: app}
}

// MountCopula registers the MVC routes for copula calibration and joint tail-dependence analysis.
func (m *CopulaManager) MountCopula() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/copula/fit", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SeriesX  []float64 `json:"series_x"`
			SeriesY  []float64 `json:"series_y"`
			Quantile float64   `json:"quantile"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rep, err := copula.FitArchimedeanAndGaussianCopulas(req.SeriesX, req.SeriesY, req.Quantile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.fitsRun++
		m.lastTau = rep.Summary.KendallsTau
		m.lastLambdaU = rep.Gumbel.UpperTailDependence
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	m.app.Router.Get("/_rawgo/copula/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":     "copula",
			"status":        "ready",
			"fits_run":      m.fitsRun,
			"last_tau":      m.lastTau,
			"last_lambda_u": m.lastLambdaU,
		})
	}))
}
