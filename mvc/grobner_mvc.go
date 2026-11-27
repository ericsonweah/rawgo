package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/grobner"
)

// GrobnerManager exposes Buchberger reduced Grobner basis and ideal membership endpoints in MVC.
type GrobnerManager struct {
	app           *App
	mu            sync.RWMutex
	solves        int
	lastBasisSize int
}

func (a *App) configureGrobnerIntegration() error {
	a.Grobner = NewGrobnerManager(a)
	a.Grobner.MountGrobner()
	return nil
}

// NewGrobnerManager creates a new GrobnerManager attached to the MVC application.
func NewGrobnerManager(app *App) *GrobnerManager {
	return &GrobnerManager{app: app}
}

// MountGrobner registers the MVC routes for Buchberger reduced Grobner basis computation.
func (m *GrobnerManager) MountGrobner() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/grobner/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg grobner.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := grobner.ComputeReducedGrobnerBasis(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.solves++
		m.lastBasisSize = len(res.ReducedBasis)
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/grobner/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":       "grobner",
			"status":          "ready",
			"solves":          m.solves,
			"last_basis_size": m.lastBasisSize,
		})
	}))
}
