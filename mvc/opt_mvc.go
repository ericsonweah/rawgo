package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

// OptManager integrates primitives/opt (Hungarian O(N^3) Assignment, Simplex/Box QP, Log-Barrier Interior-Point) and primitives/scheduler into MVC.
type OptManager struct {
	mu          sync.RWMutex
	SolvesTotal int
}

func (app *App) configureOptIntegration() error {
	mgr := &OptManager{}
	app.Opt = mgr

	app.Router.Post("/api/opt/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CostMatrix [][]float64 `json:"cost_matrix"`
			TargetVec  []float64   `json:"target_vec"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		hRes, err := opt.SolveHungarianAssignment(req.CostMatrix)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		schedAssign := scheduler.AssignJobsHungarian(req.CostMatrix)

		n := len(req.TargetVec)
		q := make([][]float64, n)
		c := make([]float64, n)
		for i := 0; i < n; i++ {
			q[i] = make([]float64, n)
			q[i][i] = 1.0
			c[i] = -req.TargetVec[i]
		}
		qpRes, err := opt.SolveSimplexQP(q, c, 250, 1e-9)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mgr.mu.Lock()
		mgr.SolvesTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hungarian":            hRes,
			"scheduler_assignment": schedAssign,
			"simplex_qp":           qpRes,
		})
	}))

	app.Router.Get("/_rawgo/opt/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.SolvesTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":       "rawgo-opt",
			"solves_total": total,
		})
	}))

	return nil
}
