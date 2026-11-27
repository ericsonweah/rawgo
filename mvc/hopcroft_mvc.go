package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/hopcroft"
)

// HopcroftManager exposes primitives/hopcroft through the MVC application layer.
type HopcroftManager struct {
	app            *App
	minimizations  atomic.Uint64
	lastReducedTo  atomic.Int64
}

func (a *App) configureHopcroftIntegration() error {
	mgr := &HopcroftManager{app: a}
	a.Hopcroft = mgr

	if a.Router != nil {
		a.Router.Post("/api/hopcroft/minimize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req hopcroft.MinimizeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := hopcroft.MinimizeDFA(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.minimizations.Add(1)
			mgr.lastReducedTo.Store(int64(res.MinimizedNumStates))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/hopcroft/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":       "github.com/ericsonweah/rawgo/primitives/hopcroft",
				"status":          "ready",
				"minimizations":   mgr.minimizations.Load(),
				"last_reduced_to": mgr.lastReducedTo.Load(),
			})
		}))
	}
	return nil
}
