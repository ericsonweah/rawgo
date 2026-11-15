package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/multigrid"
	"github.com/ericsonweah/rawgo/primitives/tensor"
)

// MultigridManager exposes 2D Geometric Multigrid elliptic PDE solving in MVC.
type MultigridManager struct {
	mu          sync.RWMutex
	solvesRun   int
	lastOutcome multigrid.MultigridResult
}

var cachedInitialMultigridOutcome = sync.OnceValues(func() (multigrid.MultigridResult, error) {
	return multigrid.SolveEllipticMultigrid2D(multigrid.MultigridRequest{
		Levels:     5,
		CycleType:  "V",
		MaxCycles:  10,
		PreSmooth:  2,
		PostSmooth: 2,
		ModeX:      1,
		ModeY:      1,
	})
})

func (a *App) configureMultigridIntegration() error {
	mgr := &MultigridManager{}
	res, err := cachedInitialMultigridOutcome()
	if err != nil {
		return err
	}
	mgr.solvesRun = 1
	mgr.lastOutcome = res
	a.Multigrid = mgr

	a.Router.Post("/api/multigrid/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req multigrid.MultigridRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := multigrid.SolveEllipticMultigrid2D(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.solvesRun++
		mgr.lastOutcome = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/multigrid/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.solvesRun
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		tenRep, _ := tensor.SolveTensorPoissonMultigridVCycle(5, 8)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":     "multigrid",
			"solves_run":    runs,
			"last_solve":    last,
			"tensor_bridge": tenRep,
		})
	}))

	return nil
}
