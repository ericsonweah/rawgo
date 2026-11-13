package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/dlx"
)

// DLXManager exposes Donald Knuth's Dancing Links (Algorithm X Exact Cover & Algorithm C
// Color-Constrained Secondary Items) through RawGo MVC using primitives/dlx's public API.
type DLXManager struct {
	runs           atomic.Uint64
	lastSolutions  atomic.Int64
}

func (m *DLXManager) Solve(req dlx.Request) (dlx.Result, error) {
	res, err := dlx.Solve(req)
	if err == nil {
		m.runs.Add(1)
		m.lastSolutions.Store(int64(res.SolutionCount))
	}
	return res, err
}

func (a *App) configureDLXIntegration() error {
	m := &DLXManager{}
	a.DLX = m

	a.Router.Post("/api/dlx/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req dlx.Request
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumPrimary == 0 {
			req = dlx.BuildKnuthExactCover6x7Benchmark()
		}
		res, err := m.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/dlx/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		kRes, kErr := dlx.Solve(dlx.BuildKnuthExactCover6x7Benchmark())
		qRes, qErr := dlx.Solve(dlx.BuildNQueens8AlgorithmCBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/dlx",
			"runs_served":                m.runs.Load(),
			"last_solution_count":        m.lastSolutions.Load(),
			"knuth_6x7_unique_verified":  kErr == nil && kRes.UniqueSolution && kRes.CertificateVerified,
			"nqueens_8_92_sols_verified": qErr == nil && qRes.SolutionCount == 92 && qRes.CertificateVerified,
		})
	}))
	return nil
}
