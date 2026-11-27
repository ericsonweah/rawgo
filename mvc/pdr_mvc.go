package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/pdr"
)

// PDRManager exposes Aaron Bradley's IC3 / Property-Directed Reachability (PDR)
// SAT-based symbolic transition-system safety prover to RawGo MVC.
type PDRManager struct {
	runs        atomic.Uint64
	lastSATCnt  atomic.Int64
}

func (a *App) configurePDRIntegration() error {
	m := &PDRManager{}
	a.PDR = m

	a.Router.Post("/api/pdr/prove", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req pdr.SystemSpec
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.StateVars) == 0 {
			req = pdr.BuildPipelinedArbiterSafeBenchmark()
		}
		res, err := pdr.Prove(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastSATCnt.Store(int64(res.SATCalls))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/pdr/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := pdr.Prove(pdr.BuildPipelinedArbiterSafeBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                     "github.com/ericsonweah/rawgo/primitives/pdr",
			"runs_served":                   m.runs.Load(),
			"last_sat_calls":                m.lastSATCnt.Load(),
			"inductive_invariant_verified":  err == nil && bench.Safe && bench.InitiationVerified && bench.ConsecutionVerified && bench.SafetyEntailmentVerified,
			"strengthened_beyond_1step":     err == nil && !bench.PropertyAloneInductive,
		})
	}))
	return nil
}
