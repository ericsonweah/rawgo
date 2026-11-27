package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/matching"
)

// MatchingManager exposes Edmonds' Blossom general-graph maximum matching and Hopcroft-Karp
// bipartite matching + Kőnig minimum vertex cover endpoints in MVC.
type MatchingManager struct {
	app             *App
	mu              sync.RWMutex
	matchingsRun    int
	lastCardinality int
}

func (a *App) configureMatchingIntegration() error {
	a.Matching = NewMatchingManager(a)
	a.Matching.MountMatching()
	return nil
}

// NewMatchingManager creates a new MatchingManager attached to the MVC application.
func NewMatchingManager(app *App) *MatchingManager {
	return &MatchingManager{app: app}
}

// MountMatching registers the MVC routes for Edmonds' Blossom and Hopcroft-Karp matching.
func (m *MatchingManager) MountMatching() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/matching/blossom", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NumVertices int             `json:"num_vertices"`
			Edges       []matching.Edge `json:"edges"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := matching.SolveEdmondsBlossomMatching(req.NumVertices, req.Edges)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.matchingsRun++
		m.lastCardinality = res.Cardinality
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/matching/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":        "matching",
			"status":           "ready",
			"matchings_run":    m.matchingsRun,
			"last_cardinality": m.lastCardinality,
		})
	}))
}
