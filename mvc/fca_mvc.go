package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/fca"
)

// FCAManager exposes Ganter's Next-Closure Formal Concept Analysis lattice and attribute implication
// mining endpoints in MVC.
type FCAManager struct {
	app            *App
	mu             sync.RWMutex
	latticesBuilt  int
	lastConceptCnt int
}

func (a *App) configureFCAIntegration() error {
	a.FCA = NewFCAManager(a)
	a.FCA.MountFCA()
	return nil
}

// NewFCAManager creates a new FCAManager attached to the MVC application.
func NewFCAManager(app *App) *FCAManager {
	return &FCAManager{app: app}
}

// MountFCA registers the MVC routes for Formal Concept Analysis.
func (m *FCAManager) MountFCA() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/fca/lattice", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Context      fca.FormalContext `json:"context"`
			InitialAttrs []string          `json:"initial_attrs,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		lat, err := fca.ComputeConceptLattice(&req.Context)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var closed []string
		if len(req.InitialAttrs) > 0 {
			closed = fca.CloseUnderImplications(req.InitialAttrs, lat.Implications)
		}
		m.mu.Lock()
		m.latticesBuilt++
		m.lastConceptCnt = len(lat.Concepts)
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"lattice":      lat,
			"closed_attrs": closed,
		})
	}))

	m.app.Router.Get("/_rawgo/fca/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":        "fca",
			"status":           "ready",
			"lattices_built":   m.latticesBuilt,
			"last_concept_cnt": m.lastConceptCnt,
		})
	}))
}
