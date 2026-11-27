package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/rk45"
)

// RK45Manager exposes primitives/rk45 through the MVC application layer.
type RK45Manager struct {
	app               *App
	integrations      atomic.Uint64
	lastAcceptedSteps atomic.Int64
}

func (a *App) configureRK45Integration() error {
	mgr := &RK45Manager{app: a}
	a.RK45 = mgr

	if a.Router != nil {
		a.Router.Post("/api/rk45/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req rk45.IntegrateRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := rk45.Integrate(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.integrations.Add(1)
			mgr.lastAcceptedSteps.Store(int64(res.StepsAccepted))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/rk45/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":           "github.com/ericsonweah/rawgo/primitives/rk45",
				"status":              "ready",
				"integrations":        mgr.integrations.Load(),
				"last_accepted_steps": mgr.lastAcceptedSteps.Load(),
			})
		}))
	}
	return nil
}
