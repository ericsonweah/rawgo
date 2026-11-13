package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/sylvester"
)

// SylvesterManager exposes Bartels-Stewart Real-Schur Francis Double-Shift QR Continuous (AX+XB=C)
// and Discrete (AXB+X=C) Sylvester Matrix Equation Solvers to RawGo MVC.
type SylvesterManager struct {
	solves   atomic.Uint64
	lastRows atomic.Int64
}

func (a *App) configureSylvesterIntegration() error {
	m := &SylvesterManager{}
	a.Sylvester = m

	a.Router.Post("/api/sylvester/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sylvester.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.A) == 0 || len(req.B) == 0 {
			req = sylvester.BuildComplexConjugateObserverSylvesterBenchmark()
		}
		res, err := sylvester.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastRows.Store(int64(res.RowsM))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/sylvester/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := sylvester.Solve(sylvester.BuildComplexConjugateObserverSylvesterBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/sylvester",
			"solves_served":                    m.solves.Load(),
			"last_rows_m":                      m.lastRows.Load(),
			"schur_orthogonality_verified":     err == nil && bench.SchurOrthogonalityVerified,
			"schur_quasi_triangular_verified":  err == nil && bench.SchurQuasiTriangularVerified,
			"sylvester_residual_verified":      err == nil && bench.SylvesterResidualVerified,
			"kronecker_cross_check_verified":   err == nil && bench.KroneckerCrossCheckVerified,
			"positive_separation_verified":     err == nil && bench.PositiveSeparationVerified,
		})
	}))
	return nil
}
