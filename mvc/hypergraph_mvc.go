package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/hypergraph"
)

// HypergraphManager exposes Berge minimal transversal, hitting set, and Property B 2-coloring endpoints in MVC.
type HypergraphManager struct {
	app            *App
	mu             sync.RWMutex
	analyses       int
	lastMinHitting int
}

func (a *App) configureHypergraphIntegration() error {
	a.Hypergraph = NewHypergraphManager(a)
	a.Hypergraph.MountHypergraph()
	return nil
}

// NewHypergraphManager creates a new HypergraphManager attached to the MVC application.
func NewHypergraphManager(app *App) *HypergraphManager {
	return &HypergraphManager{app: app}
}

// MountHypergraph registers the MVC routes for hypergraph transversal and Property B analysis.
func (m *HypergraphManager) MountHypergraph() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/hypergraph/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg hypergraph.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := hypergraph.AnalyzeHypergraph(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.analyses++
		m.lastMinHitting = res.MinHittingSetSize
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/hypergraph/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":        "hypergraph",
			"status":           "ready",
			"analyses":         m.analyses,
			"last_min_hitting": m.lastMinHitting,
		})
	}))
}
