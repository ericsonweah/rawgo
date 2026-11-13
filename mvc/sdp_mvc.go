package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/sdp"
)

// SDPManager exposes HKM Primal-Dual Semidefinite Programming (SDP), Goemans-Williamson 0.87856
// MAX-CUT Hyperplane Rounding, and László Lovász's Theta Function to RawGo MVC.
type SDPManager struct {
	solves    atomic.Uint64
	lastIters atomic.Int64
}

func (a *App) configureSDPIntegration() error {
	m := &SDPManager{}
	a.SDP = m

	a.Router.Post("/api/sdp/maxcut", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sdp.MaxCutRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVertices == 0 {
			req = sdp.BuildPentagonC5MaxCutBenchmark()
		}
		res, err := sdp.SolveMaxCutGoemansWilliamson(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastIters.Store(int64(res.SDPResult.Iterations))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/sdp/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := sdp.SolveMaxCutGoemansWilliamson(sdp.BuildPentagonC5MaxCutBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/sdp",
			"solves_served":              m.solves.Load(),
			"last_iterations":            m.lastIters.Load(),
			"psd_cone_verified":          err == nil && bench.SDPResult.PSDConeVerified,
			"zero_duality_gap_verified":  err == nil && bench.SDPResult.ZeroDualityGapVerified,
			"gw_bound_verified":          err == nil && bench.GWBoundVerified,
		})
	}))
	return nil
}
