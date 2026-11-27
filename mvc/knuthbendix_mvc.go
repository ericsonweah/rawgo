package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/knuthbendix"
)

// KnuthBendixManager exposes Donald Knuth & Peter Bendix equational completion (LPO/KBO),
// critical-pair Newman's Lemma confluence verification, and canonical word-problem solving to RawGo MVC.
type KnuthBendixManager struct {
	completions atomic.Int64
	lastRules   atomic.Int64
}

func (a *App) configureKnuthBendixIntegration() error {
	m := &KnuthBendixManager{}
	a.KnuthBendix = m

	a.Router.Post("/api/knuthbendix/complete", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req knuthbendix.CompleteRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Equations) == 0 {
			req = knuthbendix.BuildGroupTheoryCompletionBenchmark()
		}
		res, err := knuthbendix.Complete(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.completions.Add(1)
		m.lastRules.Store(int64(res.CompletedRuleCount))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/knuthbendix/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := knuthbendix.Complete(knuthbendix.BuildGroupTheoryCompletionBenchmark())
		status := map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/knuthbendix",
			"completions_served":         m.completions.Load(),
			"last_completed_rule_count":  m.lastRules.Load(),
			"group_benchmark_rule_count": bench.CompletedRuleCount,
			"newman_confluence_verified": err == nil && bench.LocalConfluenceNewmanVerified && bench.TerminationOrderingVerified,
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(status)
	}))
	return nil
}
