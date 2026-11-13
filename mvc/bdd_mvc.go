package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/bdd"
	"github.com/ericsonweah/rawgo/primitives/solver"
)

// BDDManager integrates primitives/bdd and primitives/solver ROBDD equivalence checking into MVC.
type BDDManager struct {
	mu          sync.RWMutex
	Manager     *bdd.Manager
	ProofsTotal int
}

func (app *App) configureBDDIntegration() error {
	mgr := &BDDManager{
		Manager: bdd.NewManager(),
	}
	app.BDD = mgr

	app.Router.Post("/api/bdd/prove", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			FormulaA string `json:"formula_a"`
			FormulaB string `json:"formula_b"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		vars := make(map[string]int)
		u, vars, err := mgr.Manager.CompileFormula(req.FormulaA, vars)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		v, vars, err := mgr.Manager.CompileFormula(req.FormulaB, vars)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		solverRep, err := solver.ProveBooleanEquivalenceROBDD(req.FormulaA, req.FormulaB)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mgr.mu.Lock()
		mgr.ProofsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"equivalent":    mgr.Manager.AreEquivalent(u, v),
			"sat_count_a":   mgr.Manager.SatCount(u, len(vars)),
			"sat_count_b":   mgr.Manager.SatCount(v, len(vars)),
			"node_count":    mgr.Manager.NodeCount(),
			"solver_report": solverRep,
		})
	}))

	app.Router.Get("/_rawgo/bdd/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		proofs := mgr.ProofsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":       "rawgo-bdd",
			"node_count":   mgr.Manager.NodeCount(),
			"proofs_total": proofs,
		})
	}))

	return nil
}
