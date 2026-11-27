package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/chebyshev"
)

// ChebyshevManager exposes primitives/chebyshev through the MVC application layer.
type ChebyshevManager struct {
	app         *App
	solves      atomic.Uint64
	lastErrBits atomic.Uint64
}

func (a *App) configureChebyshevIntegration() error {
	mgr := &ChebyshevManager{app: a}
	a.Chebyshev = mgr

	if a.Router != nil {
		a.Router.Post("/api/chebyshev/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req chebyshev.SolveRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := chebyshev.Solve(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.solves.Add(1)
			mgr.lastErrBits.Store(math.Float64bits(res.FineDegreeErrorLInf))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/chebyshev/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":       "github.com/ericsonweah/rawgo/primitives/chebyshev",
				"status":          "ready",
				"solves":          mgr.solves.Load(),
				"last_error_linf": math.Float64frombits(mgr.lastErrBits.Load()),
			})
		}))
	}
	return nil
}
