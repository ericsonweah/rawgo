package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/matroid"
)

// MatroidManager exposes Edmonds-Lawler Matroid Intersection, Rado-Edmonds Greedy Matroid
// optimization, and Nemhauser-Wolsey-Fisher Submodular Coverage endpoints in MVC.
type MatroidManager struct {
	app              *App
	mu               sync.RWMutex
	intersectionsRun int
	lastRank         int
}

func (a *App) configureMatroidIntegration() error {
	a.Matroid = NewMatroidManager(a)
	a.Matroid.MountMatroid()
	return nil
}

// NewMatroidManager creates a new MatroidManager attached to the MVC application.
func NewMatroidManager(app *App) *MatroidManager {
	return &MatroidManager{app: app}
}

// MountMatroid registers the MVC routes for matroid intersection and submodular maximization.
func (m *MatroidManager) MountMatroid() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/matroid/intersect", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NumVertices int                   `json:"num_vertices"`
			Edges       []matroid.ColoredEdge `json:"edges"`
			ColorCaps   map[int]int           `json:"color_caps"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		inter, err := matroid.IntersectGraphicAndPartitionMatroids(req.NumVertices, req.Edges, req.ColorCaps)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		greedy, err := matroid.SolveRadoEdmondsGreedy(req.NumVertices, req.Edges)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.intersectionsRun++
		m.lastRank = inter.Rank
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"intersection": inter,
			"greedy":       greedy,
		})
	}))

	m.app.Router.Get("/_rawgo/matroid/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":         "matroid",
			"status":            "ready",
			"intersections_run": m.intersectionsRun,
			"last_rank":         m.lastRank,
		})
	}))
}
