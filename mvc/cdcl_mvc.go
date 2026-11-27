package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/policy"
)

// CDCLManager exposes Conflict-Driven Clause Learning (CDCL) SAT solving in MVC.
type CDCLManager struct {
	mu          sync.RWMutex
	solvesRun   int
	lastOutcome cdcl.SATResult
}

func (a *App) configureCDCLIntegration() error {
	mgr := &CDCLManager{}
	res, err := cdcl.SolveCNF(cdcl.SATRequest{
		NumVars: 4,
		Clauses: [][]int{
			{1, 2},
			{-1, 3},
			{-1, -3, 4},
			{-2, 3},
			{-3, -4},
			{2, 4},
		},
	})
	if err != nil {
		return err
	}
	mgr.solvesRun = 1
	mgr.lastOutcome = res
	a.CDCL = mgr

	a.Router.Post("/api/cdcl/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req cdcl.SATRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := cdcl.SolveCNF(req)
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

	a.Router.Get("/_rawgo/cdcl/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.solvesRun
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		polRep, _ := policy.VerifyPolicyGuardConsistencyCDCL(4, [][]int{
			{1, 2}, {-1, 3}, {-1, -3, 4}, {-2, 3}, {-3, -4}, {2, 4},
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":     "cdcl",
			"solves_run":    runs,
			"last_solve":    last,
			"policy_bridge": polRep,
		})
	}))

	return nil
}
