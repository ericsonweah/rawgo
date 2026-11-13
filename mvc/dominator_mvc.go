package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/dominator"
)

// DominatorManager exposes primitives/dominator through the MVC application layer.
type DominatorManager struct {
	app           *App
	analyses      atomic.Uint64
	lastReachable atomic.Int64
}

func (a *App) configureDominatorIntegration() error {
	mgr := &DominatorManager{app: a}
	a.Dominator = mgr

	if a.Router != nil {
		a.Router.Post("/api/dominator/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req dominator.AnalyzeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := dominator.AnalyzeDominatorsAndSSA(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.analyses.Add(1)
			mgr.lastReachable.Store(int64(res.ReachableVertices))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/dominator/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":      "github.com/ericsonweah/rawgo/primitives/dominator",
				"status":         "ready",
				"analyses":       mgr.analyses.Load(),
				"last_reachable": mgr.lastReachable.Load(),
			})
		}))
	}
	return nil
}
