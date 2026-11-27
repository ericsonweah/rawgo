package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/vass"
)

// VASSManager exposes Petri-Net / Vector Addition System Karp-Miller coverability and Farkas place invariants in MVC.
type VASSManager struct {
	app            *App
	mu             sync.RWMutex
	lastReport     *vass.KarpMillerReport
	verifications  int
}

func (a *App) configureVASSIntegration() error {
	a.VASS = newVASSManager(a)
	return nil
}

func newVASSManager(app *App) *VASSManager {
	net := &vass.VASSNet{
		Places:      []string{"Idle", "CriticalSection", "Mutex"},
		Transitions: []string{"Acquire", "Release"},
		Pre:         [][]int{{1, 0, 1}, {0, 1, 0}},
		Post:        [][]int{{0, 1, 0}, {1, 0, 1}},
		Initial:     []int{2, 0, 1},
	}
	rep, _ := vass.BuildKarpMillerTree(net, 500)
	m := &VASSManager{
		app:           app,
		lastReport:    rep,
		verifications: 1,
	}
	m.registerRoutes()
	return m
}

func (m *VASSManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/vass/verify", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req vass.VASSNet
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Places) == 0 {
			req = vass.VASSNet{
				Places:      []string{"Idle", "CriticalSection", "Mutex"},
				Transitions: []string{"Acquire", "Release"},
				Pre:         [][]int{{1, 0, 1}, {0, 1, 0}},
				Post:        [][]int{{0, 1, 0}, {1, 0, 1}},
				Initial:     []int{2, 0, 1},
			}
		}
		rep, err := vass.BuildKarpMillerTree(&req, 500)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		m.mu.Lock()
		m.lastReport = rep
		m.verifications++
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":           "ok",
			"tree_nodes":       rep.TreeNodes,
			"bounded":          rep.Bounded,
			"deadlock_free":    rep.DeadlockFree,
			"place_bounds":     rep.PlaceBounds,
			"place_invariants": rep.PlaceInvariants,
		})
	}))

	m.app.Router.Get("/_rawgo/vass/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":        "vass.KarpMillerCoverability+FarkasInvariants",
			"verifications": m.verifications,
			"last_report":   m.lastReport,
		})
	}))
}
