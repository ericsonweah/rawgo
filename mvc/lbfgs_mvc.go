package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/lbfgs"
)

// LBFGSManager exposes primitives/lbfgs through the MVC application layer.
type LBFGSManager struct {
	app            *App
	solves         atomic.Uint64
	lastObjBits    atomic.Uint64
}

func (a *App) configureLBFGSIntegration() error {
	mgr := &LBFGSManager{app: a}
	a.LBFGS = mgr

	if a.Router != nil {
		a.Router.Post("/api/lbfgs/minimize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req lbfgs.MinimizeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := lbfgs.Minimize(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.solves.Add(1)
			mgr.lastObjBits.Store(math.Float64bits(res.FinalObjective))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/lbfgs/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":            "github.com/ericsonweah/rawgo/primitives/lbfgs",
				"status":               "ready",
				"solves":               mgr.solves.Load(),
				"last_final_objective": math.Float64frombits(mgr.lastObjBits.Load()),
			})
		}))
	}
	return nil
}
