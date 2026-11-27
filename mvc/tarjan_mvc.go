package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/tarjan"
)

// TarjanManager exposes primitives/tarjan through the MVC application layer.
type TarjanManager struct {
	app          *App
	analyses     atomic.Uint64
	lastSCCCount atomic.Uint64
}

func (a *App) configureTarjanIntegration() error {
	mgr := &TarjanManager{app: a}
	a.Tarjan = mgr

	if a.Router != nil {
		a.Router.Post("/api/tarjan/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req tarjan.AnalyzeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := tarjan.Analyze(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.analyses.Add(1)
			mgr.lastSCCCount.Store(uint64(res.SCCCount))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/tarjan/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":      "github.com/ericsonweah/rawgo/primitives/tarjan",
				"status":         "ready",
				"analyses":       mgr.analyses.Load(),
				"last_scc_count": mgr.lastSCCCount.Load(),
			})
		}))
	}
	return nil
}
