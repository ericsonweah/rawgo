package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/ntt"
)

// NTTManager exposes Number-Theoretic Transforms, Garner 2-prime CRT exact convolution,
// and psi-twisted / CRT negacyclic ring multiplication through RawGo MVC.
type NTTManager struct {
	runs       atomic.Uint64
	lastDegree atomic.Int64
}

func (m *NTTManager) MultiplyNegacyclic(req ntt.NegacyclicRequest) (ntt.NegacyclicResult, error) {
	res, err := ntt.MultiplyNegacyclic(req)
	if err == nil {
		m.runs.Add(1)
		m.lastDegree.Store(int64(res.N))
	}
	return res, err
}

func (a *App) configureNTTIntegration() error {
	m := &NTTManager{}
	a.NTT = m

	a.Router.Post("/api/ntt/negacyclic", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ntt.NegacyclicRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.N == 0 {
			req = ntt.BuildDilithiumNegacyclic256Benchmark()
		}
		res, err := m.MultiplyNegacyclic(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/ntt/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		crtRes, cErr := ntt.ConvolveExactCRT(ntt.BuildExactLargeIntegerPolynomialCRTBenchmark())
		dilRes, dErr := ntt.MultiplyNegacyclic(ntt.BuildDilithiumNegacyclic256Benchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/ntt",
			"runs_served":                m.runs.Load(),
			"last_ring_degree":           m.lastDegree.Load(),
			"garner_2prime_crt_verified": cErr == nil && crtRes.CertificateVerified,
			"dilithium_twisted_ntt_ok":   dErr == nil && dilRes.Mode == "twisted-ntt" && dilRes.CertificateVerified,
		})
	}))
	return nil
}
