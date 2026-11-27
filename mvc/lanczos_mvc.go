package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/lanczos"
)

// LanczosManager exposes primitives/lanczos through the MVC application layer.
type LanczosManager struct {
	app           *App
	solves        atomic.Uint64
	lastDefectBit atomic.Uint64
}

func (a *App) configureLanczosIntegration() error {
	mgr := &LanczosManager{app: a}
	a.Lanczos = mgr

	if a.Router != nil {
		a.Router.Post("/api/lanczos/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req lanczos.SolveRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := lanczos.Solve(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.solves.Add(1)
			mgr.lastDefectBit.Store(math.Float64bits(res.OrthonormalityDefectFrob))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/lanczos/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":                  "github.com/ericsonweah/rawgo/primitives/lanczos",
				"status":                     "ready",
				"solves":                     mgr.solves.Load(),
				"last_orthonormality_defect": math.Float64frombits(mgr.lastDefectBit.Load()),
			})
		}))
	}
	return nil
}
