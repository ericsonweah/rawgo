package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/buchi"
)

// BuchiManager exposes Gerth-Peled-Vardi-Wolper LTL-to-Buchi compilation and Courcoubetis-Vardi-
// Wolper-Yannakakis Nested-DFS omega-lasso model checking to RawGo MVC.
type BuchiManager struct {
	runs atomic.Uint64
}

func (a *App) configureBuchiIntegration() error {
	m := &BuchiManager{}
	a.Buchi = m

	a.Router.Post("/api/buchi/check", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req buchi.CheckRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.States) == 0 {
			req = buchi.BuildPetersonMutualExclusionBenchmark()
		}
		res, err := buchi.Check(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/buchi/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := buchi.Check(buchi.BuildPetersonMutualExclusionBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                      "github.com/ericsonweah/rawgo/primitives/buchi",
			"runs_served":                    m.runs.Load(),
			"peterson_specs_hold":            err == nil && bench.AllSpecsHold,
			"counterexamples_lasso_verified": err == nil && bench.AllCounterexamplesLassoChecked,
		})
	}))
	return nil
}
