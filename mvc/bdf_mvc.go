package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/bdf"
)

// BDFManager exposes C. William Gear's variable-step / variable-order Stiff Backward Differentiation
// Formulas (BDF1..BDF5) and Dahlquist A(alpha)-stability wedge verification to RawGo MVC.
type BDFManager struct {
	runs          atomic.Uint64
	lastDriftBits atomic.Uint64
}

func (a *App) configureBDFIntegration() error {
	m := &BDFManager{}
	a.BDF = m

	a.Router.Post("/api/bdf/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req bdf.IntegrateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Preset == "" && req.TEnd <= req.T0 {
			req = bdf.BuildRobertsonStiffKineticsBenchmark()
		}
		res, err := bdf.Integrate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastDriftBits.Store(math.Float64bits(res.MaxLinearInvariantDrift))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/bdf/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := bdf.Integrate(bdf.BuildRobertsonStiffKineticsBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                    "github.com/ericsonweah/rawgo/primitives/bdf",
			"runs_served":                  m.runs.Load(),
			"last_linear_invariant_drift":  math.Float64frombits(m.lastDriftBits.Load()),
			"dahlquist_wedge_verified":     err == nil && bench.DahlquistWedgeVerified,
			"conservation_or_exact_audit":  err == nil && bench.MassOrAnalyticalInvariantVerified,
		})
	}))
	return nil
}
