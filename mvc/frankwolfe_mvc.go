package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/frankwolfe"
)

// FrankWolfeManager exposes primitives/frankwolfe through the MVC application layer.
type FrankWolfeManager struct {
	app         *App
	solves      atomic.Uint64
	lastGapBits atomic.Uint64
}

func (a *App) configureFrankWolfeIntegration() error {
	mgr := &FrankWolfeManager{app: a}
	a.FrankWolfe = mgr

	if a.Router != nil {
		a.Router.Post("/api/frankwolfe/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req frankwolfe.OptimizeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := frankwolfe.Solve(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.solves.Add(1)
			mgr.lastGapBits.Store(math.Float64bits(res.FrankWolfeGap))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/frankwolfe/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":           "github.com/ericsonweah/rawgo/primitives/frankwolfe",
				"status":              "ready",
				"solves":              mgr.solves.Load(),
				"last_frankwolfe_gap": math.Float64frombits(mgr.lastGapBits.Load()),
			})
		}))
	}
	return nil
}
