package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
)

// SinkhornManager exposes primitives/sinkhorn through the MVC application layer.
type SinkhornManager struct {
	app           *App
	transports    atomic.Uint64
	lastIterations atomic.Int64
}

func (a *App) configureSinkhornIntegration() error {
	mgr := &SinkhornManager{app: a}
	a.Sinkhorn = mgr

	if a.Router != nil {
		a.Router.Post("/api/sinkhorn/transport", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req sinkhorn.TransportRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := sinkhorn.ComputeSinkhornTransport(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.transports.Add(1)
			mgr.lastIterations.Store(int64(res.Iterations))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/sinkhorn/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":       "github.com/ericsonweah/rawgo/primitives/sinkhorn",
				"status":          "ready",
				"transports":      mgr.transports.Load(),
				"last_iterations": mgr.lastIterations.Load(),
			})
		}))
	}
	return nil
}
