package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/fista"
)

// FISTAManager exposes Beck-Teboulle FISTA O(1/k^2) Nesterov composite proximal-gradient
// optimization with O'Donoghue-Candes adaptive restart to RawGo MVC.
type FISTAManager struct {
	solves      atomic.Uint64
	lastObjBits atomic.Uint64
}

func (a *App) configureFISTAIntegration() error {
	m := &FISTAManager{}
	a.FISTA = m

	a.Router.Post("/api/fista/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req fista.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Matrix) == 0 {
			req = fista.BuildCorrelatedLassoFISTABenchmark()
		}
		res, err := fista.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastObjBits.Store(math.Float64bits(res.FinalObjective))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/fista/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := fista.Solve(fista.BuildCorrelatedLassoFISTABenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/fista",
			"solves_served":              m.solves.Load(),
			"last_final_objective":       math.Float64frombits(m.lastObjBits.Load()),
			"kkt_verified":               err == nil && bench.SubdifferentialKKTVerified,
			"ista_acceleration_verified": err == nil && bench.AccelerationOverISTAVerified,
		})
	}))
	return nil
}
