package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/tutte"
)

// TutteManager exposes bivariate Tutte polynomial deletion-contraction and network reliability endpoints in MVC.
type TutteManager struct {
	app               *App
	mu                sync.RWMutex
	analyses          int
	lastSpanningTrees int64
}

func (a *App) configureTutteIntegration() error {
	a.Tutte = NewTutteManager(a)
	a.Tutte.MountTutte()
	return nil
}

// NewTutteManager creates a new TutteManager attached to the MVC application.
func NewTutteManager(app *App) *TutteManager {
	return &TutteManager{app: app}
}

// MountTutte registers the MVC routes for Tutte polynomial and network reliability analysis.
func (m *TutteManager) MountTutte() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/tutte/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg tutte.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := tutte.AnalyzeTutte(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.analyses++
		m.lastSpanningTrees = res.SpanningTrees
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/tutte/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":           "tutte",
			"status":              "ready",
			"analyses":            m.analyses,
			"last_spanning_trees": m.lastSpanningTrees,
		})
	}))
}
