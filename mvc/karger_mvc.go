package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/karger"
)

// KargerManager exposes primitives/karger through the MVC application layer.
type KargerManager struct {
	app           *App
	cuts          atomic.Uint64
	lastCutBits   atomic.Uint64
}

func (a *App) configureKargerIntegration() error {
	mgr := &KargerManager{app: a}
	a.Karger = mgr

	if a.Router != nil {
		a.Router.Post("/api/karger/mincut", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req karger.MinCutRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := karger.ComputeGlobalMinCut(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.cuts.Add(1)
			mgr.lastCutBits.Store(math.Float64bits(res.MinCutWeight))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/karger/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":       "github.com/ericsonweah/rawgo/primitives/karger",
				"status":          "ready",
				"cuts":            mgr.cuts.Load(),
				"last_cut_weight": math.Float64frombits(mgr.lastCutBits.Load()),
			})
		}))
	}
	return nil
}
