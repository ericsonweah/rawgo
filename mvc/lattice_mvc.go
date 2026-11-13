package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/lattice"
)

// LatticeManager exposes LLL basis reduction, Babai Nearest-Plane CVP, and SIS collision endpoints in MVC.
type LatticeManager struct {
	app            *App
	mu             sync.RWMutex
	reductionsRun  int
	cvpQueriesRun  int
	sisSearchesRun int
	lastShortest   float64
}

func (a *App) configureLatticeIntegration() error {
	a.Lattice = NewLatticeManager(a)
	a.Lattice.MountLattice()
	return nil
}

// NewLatticeManager creates a new LatticeManager attached to the MVC application.
func NewLatticeManager(app *App) *LatticeManager {
	return &LatticeManager{app: app}
}

// MountLattice registers the MVC routes for LLL lattice reduction, Babai CVP, and SIS collision finding.
func (m *LatticeManager) MountLattice() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/lattice/lll", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Basis [][]int64 `json:"basis"`
			Delta float64   `json:"delta"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := lattice.LLLReduce(req.Basis, req.Delta)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.reductionsRun++
		m.lastShortest = res.ShortestNorm
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Post("/api/lattice/cvp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Basis  [][]int64 `json:"basis"`
			Target []float64 `json:"target"`
			Delta  float64   `json:"delta"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := lattice.BabaiNearestPlane(req.Basis, req.Target, req.Delta)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.cvpQueriesRun++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Post("/api/lattice/sis", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			A       [][]int64 `json:"a"`
			Modulus int64     `json:"modulus"`
			Delta   float64   `json:"delta"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := lattice.FindSISShortVector(req.A, req.Modulus, req.Delta)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.sisSearchesRun++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/lattice/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":        "lattice",
			"status":           "ready",
			"reductions_run":   m.reductionsRun,
			"cvp_queries_run":  m.cvpQueriesRun,
			"sis_searches_run": m.sisSearchesRun,
			"last_shortest":    m.lastShortest,
		})
	}))
}
