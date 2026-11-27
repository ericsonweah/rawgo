package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/ldpc"
)

// LDPCManager exposes Robert Gallager Low-Density Parity-Check (LDPC) GF(2) systematic generator
// synthesis, Tanner girth auditing, and iterative LLR Sum-Product / Min-Sum decoding to RawGo MVC.
type LDPCManager struct {
	runs      atomic.Uint64
	lastIters atomic.Uint64
}

func (a *App) configureLDPCIntegration() error {
	m := &LDPCManager{}
	a.LDPC = m

	a.Router.Post("/api/ldpc/decode", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ldpc.DecodeRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.ParityMatrixH) == 0 {
			req = ldpc.BuildGirth6GallagerLDPCBenchmark()
		}
		res, err := ldpc.Decode(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastIters.Store(uint64(res.IterationsExecuted))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/ldpc/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := ldpc.Decode(ldpc.BuildGirth6GallagerLDPCBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/ldpc",
			"runs_served":                      m.runs.Load(),
			"last_iterations_executed":         m.lastIters.Load(),
			"generator_orthogonality_verified": err == nil && bench.GeneratorOrthogonalityVerified,
			"zero_syndrome_verified":           err == nil && bench.ZeroSyndromeVerified,
			"ml_coset_agreement_verified":      err == nil && bench.MLCosetAgreementVerified,
		})
	}))
	return nil
}
