package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/chordal"
)

// ChordalManager exposes Rose-Tarjan-Lueker LexBFS Perfect Elimination Ordering, chordal graph
// recognition, maximal clique trees, and exact linear-time minimum coloring endpoints in MVC.
type ChordalManager struct {
	app          *App
	mu           sync.RWMutex
	analysesRun  int
	lastIsChordal bool
}

func (a *App) configureChordalIntegration() error {
	a.Chordal = NewChordalManager(a)
	a.Chordal.MountChordal()
	return nil
}

// NewChordalManager creates a new ChordalManager attached to the MVC application.
func NewChordalManager(app *App) *ChordalManager {
	return &ChordalManager{app: app}
}

// MountChordal registers the MVC routes for LexBFS chordality recognition and clique-tree decomposition.
func (m *ChordalManager) MountChordal() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/chordal/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NumVertices int            `json:"num_vertices"`
			Edges       []chordal.Edge `json:"edges"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rep, err := chordal.AnalyzeChordalGraph(req.NumVertices, req.Edges)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.analysesRun++
		m.lastIsChordal = rep.IsChordal
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	m.app.Router.Get("/_rawgo/chordal/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":       "chordal",
			"status":          "ready",
			"analyses_run":    m.analysesRun,
			"last_is_chordal": m.lastIsChordal,
		})
	}))
}
