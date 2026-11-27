package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/admm"
)

// ADMMManager exposes primitives/admm through the MVC application layer.
type ADMMManager struct {
	app        *App
	solves     atomic.Uint64
	lastNonZero atomic.Int64
}

func (a *App) configureADMMIntegration() error {
	mgr := &ADMMManager{app: a}
	a.ADMM = mgr

	if a.Router != nil {
		a.Router.Post("/api/admm/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req admm.ADMMRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := admm.SolveADMM(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.solves.Add(1)
			mgr.lastNonZero.Store(int64(res.NonZeroSupportCount))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/admm/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":     "github.com/ericsonweah/rawgo/primitives/admm",
				"status":        "ready",
				"solves":        mgr.solves.Load(),
				"last_non_zero": mgr.lastNonZero.Load(),
			})
		}))
	}
	return nil
}
