package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/dmd"
)

// DMDManager exposes primitives/dmd through the MVC application layer.
type DMDManager struct {
	app          *App
	analyses     atomic.Uint64
	lastModesLen atomic.Int64
}

func (a *App) configureDMDIntegration() error {
	mgr := &DMDManager{app: a}
	a.DMD = mgr

	if a.Router != nil {
		a.Router.Post("/api/dmd/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req dmd.DMDRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := dmd.ComputeDMD(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.analyses.Add(1)
			mgr.lastModesLen.Store(int64(len(res.Modes)))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/dmd/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":      "github.com/ericsonweah/rawgo/primitives/dmd",
				"status":         "ready",
				"analyses":       mgr.analyses.Load(),
				"last_modes_len": mgr.lastModesLen.Load(),
			})
		}))
	}
	return nil
}
