package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/treewidth"
)

// TreewidthManager exposes Robertson-Seymour Tree Decomposition, Minimum-Fill-In elimination
// ordering, and exact FPT Maximum Weight Independent Set (MWIS) endpoints in MVC.
type TreewidthManager struct {
	app               *App
	mu                sync.RWMutex
	decompositionsRun int
	lastWidth         int
}

func (a *App) configureTreewidthIntegration() error {
	a.Treewidth = NewTreewidthManager(a)
	a.Treewidth.MountTreewidth()
	return nil
}

// NewTreewidthManager creates a new TreewidthManager attached to the MVC application.
func NewTreewidthManager(app *App) *TreewidthManager {
	return &TreewidthManager{app: app}
}

// MountTreewidth registers the MVC routes for tree decomposition and exact FPT MWIS solving.
func (m *TreewidthManager) MountTreewidth() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/treewidth/decompose", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NumVertices int              `json:"num_vertices"`
			Edges       []treewidth.Edge `json:"edges"`
			Weights     []float64        `json:"weights,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		td, err := treewidth.BuildTreeDecomposition(req.NumVertices, req.Edges)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var mwis *treewidth.MWISResult
		if len(req.Weights) == req.NumVertices {
			res, err := treewidth.SolveExactMWISOnTreeDecomposition(td, req.Edges, req.Weights)
			if err == nil {
				mwis = &res
			}
		}

		m.mu.Lock()
		m.decompositionsRun++
		m.lastWidth = td.Width
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"decomposition": td,
			"mwis":          mwis,
		})
	}))

	m.app.Router.Get("/_rawgo/treewidth/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":          "treewidth",
			"status":             "ready",
			"decompositions_run": m.decompositionsRun,
			"last_width":         m.lastWidth,
		})
	}))
}
