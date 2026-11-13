package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/angluin"
)

// AngluinManager exposes primitives/angluin through the MVC application layer.
type AngluinManager struct {
	app            *App
	learns         atomic.Uint64
	lastLearnedDFA atomic.Int64
}

func (a *App) configureAngluinIntegration() error {
	mgr := &AngluinManager{app: a}
	a.Angluin = mgr

	if a.Router != nil {
		a.Router.Post("/api/angluin/learn", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req angluin.LearnRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := angluin.LearnDFA(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.learns.Add(1)
			mgr.lastLearnedDFA.Store(int64(res.LearnedNumStates))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/angluin/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":        "github.com/ericsonweah/rawgo/primitives/angluin",
				"status":           "ready",
				"learns":           mgr.learns.Load(),
				"last_learned_dfa": mgr.lastLearnedDFA.Load(),
			})
		}))
	}
	return nil
}
