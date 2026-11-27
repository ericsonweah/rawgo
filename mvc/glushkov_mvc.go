package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/glushkov"
)

// GlushkovManager exposes primitives/glushkov through the MVC application layer.
type GlushkovManager struct {
	app           *App
	compilations  atomic.Uint64
	lastNFAStates atomic.Int64
}

func (a *App) configureGlushkovIntegration() error {
	mgr := &GlushkovManager{app: a}
	a.Glushkov = mgr

	if a.Router != nil {
		a.Router.Post("/api/glushkov/compile", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req glushkov.CompileRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := glushkov.BuildPositionAutomaton(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.compilations.Add(1)
			mgr.lastNFAStates.Store(int64(res.NumNFAStates))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/glushkov/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":       "github.com/ericsonweah/rawgo/primitives/glushkov",
				"status":          "ready",
				"compilations":    mgr.compilations.Load(),
				"last_nfa_states": mgr.lastNFAStates.Load(),
			})
		}))
	}
	return nil
}
