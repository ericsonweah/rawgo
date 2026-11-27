package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/rpca"
)

// RPCAManager exposes primitives/rpca through the MVC application layer.
type RPCAManager struct {
	app               *App
	decompositions    atomic.Uint64
	lastRecoveredRank atomic.Int64
}

func (a *App) configureRPCAIntegration() error {
	mgr := &RPCAManager{app: a}
	a.RPCA = mgr

	if a.Router != nil {
		a.Router.Post("/api/rpca/pcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req rpca.PCPRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := rpca.SolvePCP(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.decompositions.Add(1)
			mgr.lastRecoveredRank.Store(int64(res.RecoveredRank))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/rpca/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":           "github.com/ericsonweah/rawgo/primitives/rpca",
				"status":              "ready",
				"decompositions":      mgr.decompositions.Load(),
				"last_recovered_rank": mgr.lastRecoveredRank.Load(),
			})
		}))
	}
	return nil
}
