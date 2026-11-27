package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/dinic"
)

// DinicManager exposes primitives/dinic through the MVC application layer.
type DinicManager struct {
	app          *App
	solves       atomic.Uint64
	lastFlowBits atomic.Uint64
}

func (a *App) configureDinicIntegration() error {
	mgr := &DinicManager{app: a}
	a.Dinic = mgr

	if a.Router != nil {
		a.Router.Post("/api/dinic/maxflow", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req dinic.MaxFlowRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := dinic.SolveMaxFlow(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.solves.Add(1)
			mgr.lastFlowBits.Store(math.Float64bits(res.MaxFlowValue))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/dinic/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":     "github.com/ericsonweah/rawgo/primitives/dinic",
				"status":        "ready",
				"solves":        mgr.solves.Load(),
				"last_max_flow": math.Float64frombits(mgr.lastFlowBits.Load()),
			})
		}))
	}
	return nil
}
