package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/pade"
)

// PadeManager exposes Henri Pade [L/M] rational approximation, Wynn epsilon acceleration,
// and Nicholas Higham's [13/13] scaling-and-squaring matrix exponential & phi_1(tA)b to RawGo MVC.
type PadeManager struct {
	runs           atomic.Uint64
	lastLJDefBits  atomic.Uint64
}

func (a *App) configurePadeIntegration() error {
	m := &PadeManager{}
	a.Pade = m

	a.Router.Post("/api/pade/compute", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req pade.ComputeRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Matrix) == 0 {
			req = pade.BuildStiffDampedOscillatorAndLogPadeBenchmark()
		}
		res, err := pade.Compute(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastLJDefBits.Store(math.Float64bits(res.LiouvilleJacobiRelDefect))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/pade/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := pade.Compute(pade.BuildStiffDampedOscillatorAndLogPadeBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/pade",
			"runs_served":                      m.runs.Load(),
			"last_liouville_jacobi_rel_defect": math.Float64frombits(m.lastLJDefBits.Load()),
			"higham13_identities_verified":     err == nil && bench.InverseIdentityVerified && bench.LiouvilleJacobiVerified && bench.SemigroupIdentityVerified,
			"phi1_and_rational_verified":       err == nil && bench.Phi1LinearODESolvedVerified && bench.Rational != nil && bench.Rational.BeatsTaylorVerified,
		})
	}))
	return nil
}
