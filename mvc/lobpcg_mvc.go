package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/lobpcg"
)

// LOBPCGManager exposes Andrew V. Knyazev's Locally Optimal Block Preconditioned Conjugate Gradient
// symmetric generalized eigenvalue solver (A x = lambda B x) to RawGo MVC.
type LOBPCGManager struct {
	solves    atomic.Uint64
	lastIters atomic.Int64
}

func (a *App) configureLOBPCGIntegration() error {
	m := &LOBPCGManager{}
	a.LOBPCG = m

	a.Router.Post("/api/lobpcg/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req lobpcg.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.MatrixA) == 0 && req.Benchmark == "" {
			req = lobpcg.Build1DFEMVibrationGeneralizedEigenBenchmark()
		}
		res, err := lobpcg.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastIters.Store(int64(res.Iterations))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/lobpcg/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := lobpcg.Solve(lobpcg.Build1DFEMVibrationGeneralizedEigenBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/lobpcg",
			"solves_served":                    m.solves.Load(),
			"last_iterations":                  m.lastIters.Load(),
			"monotone_ritz_trace_verified":     err == nil && bench.MonotoneRitzTraceVerified,
			"b_orthogonality_verified":         err == nil && bench.BOrthogonalityVerified,
			"residual_convergence_verified":    err == nil && bench.ResidualConvergenceVerified,
			"dense_generalized_oracle_verified": err == nil && bench.DenseGeneralizedOracleVerified,
		})
	}))
	return nil
}
