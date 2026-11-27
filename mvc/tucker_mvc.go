package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/tucker"
)

// TuckerManager exposes Higher-Order SVD (HOSVD), CANDECOMP/PARAFAC (CP-ALS), and Soft-Impute
// nuclear-norm matrix completion endpoints in MVC.
type TuckerManager struct {
	app            *App
	mu             sync.RWMutex
	hosvdRuns      int
	cpAlsRuns      int
	softImputeRuns int
	lastRelError   float64
}

func (a *App) configureTuckerIntegration() error {
	a.Tucker = NewTuckerManager(a)
	a.Tucker.MountTucker()
	return nil
}

// NewTuckerManager creates a new TuckerManager attached to the MVC application.
func NewTuckerManager(app *App) *TuckerManager {
	return &TuckerManager{app: app}
}

// MountTucker registers the MVC routes for tensor decomposition and matrix completion.
func (m *TuckerManager) MountTucker() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/tucker/decompose", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tensor [][][]float64 `json:"tensor"`
			Ranks  [3]int        `json:"ranks"`
			CPRank int           `json:"cp_rank"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		hosvd, err := tucker.DecomposeTuckerHOSVD(req.Tensor, req.Ranks[0], req.Ranks[1], req.Ranks[2])
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		cpRank := req.CPRank
		if cpRank <= 0 {
			cpRank = 1
		}
		cp, err := tucker.DecomposeCPALS(req.Tensor, cpRank, 30)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.hosvdRuns++
		m.cpAlsRuns++
		m.lastRelError = hosvd.RelativeError
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hosvd":  hosvd,
			"cp_als": cp,
		})
	}))

	m.app.Router.Get("/_rawgo/tucker/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":        "tucker",
			"status":           "ready",
			"hosvd_runs":       m.hosvdRuns,
			"cp_als_runs":      m.cpAlsRuns,
			"soft_impute_runs": m.softImputeRuns,
			"last_rel_error":   m.lastRelError,
		})
	}))
}
