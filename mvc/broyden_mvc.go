package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/broyden"
)

// BroydenManager exposes Broyden Rank-1 Quasi-Newton ("good" Sherman-Morrison & "bad")
// and Walker-Ni Anderson Acceleration AA(m) through RawGo MVC.
type BroydenManager struct {
	runs      atomic.Uint64
	lastIters atomic.Int64
}

type broydenHTTPRequest struct {
	Dimension int            `json:"dimension,omitempty"`
	Method    broyden.Method `json:"method,omitempty"`
	AlbedoC   float64        `json:"albedo_c,omitempty"`
}

type broydenHTTPResponse struct {
	System   broyden.SystemResult   `json:"system"`
	Anderson broyden.AndersonResult `json:"anderson"`
}

func (m *BroydenManager) SolveSystem(req broyden.SystemRequest) (broyden.SystemResult, error) {
	res, err := broyden.SolveNonlinearSystem(req)
	if err == nil {
		m.runs.Add(1)
		m.lastIters.Store(int64(res.Iterations))
	}
	return res, err
}

func (m *BroydenManager) SolveAnderson(req broyden.AndersonRequest) (broyden.AndersonResult, error) {
	res, err := broyden.SolveAndersonFixedPoint(req)
	if err == nil {
		m.runs.Add(1)
		m.lastIters.Store(int64(res.Iterations))
	}
	return res, err
}

func (a *App) configureBroydenIntegration() error {
	m := &BroydenManager{}
	a.Broyden = m

	a.Router.Post("/api/broyden/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in broydenHTTPRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		sysReq := broyden.BuildBroydenTridiagonalNonlinearBenchmark(in.Dimension)
		if in.Method != "" {
			sysReq.Method = in.Method
		}
		sysRes, err := m.SolveSystem(sysReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		aaRes, err := m.SolveAnderson(broyden.BuildChandrasekharRadiativeHFunctionAndersonBenchmark(in.Dimension, in.AlbedoC))
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(broydenHTTPResponse{System: sysRes, Anderson: aaRes})
	}))

	a.Router.Get("/_rawgo/broyden/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sysRes, sErr := broyden.SolveNonlinearSystem(broyden.BuildBroydenTridiagonalNonlinearBenchmark(10))
		aaRes, aErr := broyden.SolveAndersonFixedPoint(broyden.BuildChandrasekharRadiativeHFunctionAndersonBenchmark(12, 0.9))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                    "github.com/ericsonweah/rawgo/primitives/broyden",
			"runs_served":                  m.runs.Load(),
			"last_iterations":              m.lastIters.Load(),
			"sherman_morrison_secant_ok":   sErr == nil && sysRes.InverseSecantVerified && sysRes.CertificateVerified,
			"anderson_aa_fixed_point_ok":   aErr == nil && aaRes.Converged && aaRes.CertificateVerified,
		})
	}))
	return nil
}
