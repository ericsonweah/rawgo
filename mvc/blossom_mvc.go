package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/blossom"
)

// BlossomManager exposes primitives/blossom through the MVC application layer.
type BlossomManager struct {
	app            *App
	matchings      atomic.Uint64
	lastWeightBits atomic.Uint64
}

func (a *App) configureBlossomIntegration() error {
	mgr := &BlossomManager{app: a}
	a.Blossom = mgr

	if a.Router != nil {
		a.Router.Post("/api/blossom/match", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req blossom.MatchingRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := blossom.SolveMatching(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.matchings.Add(1)
			mgr.lastWeightBits.Store(math.Float64bits(res.TotalWeight))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/blossom/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":         "github.com/ericsonweah/rawgo/primitives/blossom",
				"status":            "ready",
				"matchings":         mgr.matchings.Load(),
				"last_total_weight": math.Float64frombits(mgr.lastWeightBits.Load()),
			})
		}))
	}
	return nil
}
