package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/nmf"
	"github.com/ericsonweah/rawgo/primitives/tensor"
)

// NMFManager coordinates Lee-Seung Non-Negative Matrix Factorization (NMF) in MVC applications.
type NMFManager struct {
	mu               sync.RWMutex
	factorizations   int
	lastResult       *nmf.FactorizeResult
	lastTensorReport tensor.TensorNMFFactorizationReport
}

func newNMFManager() *NMFManager {
	return &NMFManager{}
}

// Factorize runs Lee-Seung NMF and records telemetry.
func (m *NMFManager) Factorize(req nmf.FactorizeRequest) (nmf.FactorizeResult, error) {
	res, err := nmf.FactorizeNMF(req)
	if err != nil {
		return nmf.FactorizeResult{}, err
	}
	m.mu.Lock()
	m.factorizations++
	cp := res
	m.lastResult = &cp
	m.mu.Unlock()
	return res, nil
}

// Status returns current NMF manager telemetry.
func (m *NMFManager) Status() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]any{
		"primitive":      "nmf",
		"algorithm":      "lee_seung_multiplicative_nmf_frobenius_kl_kkt",
		"factorizations": m.factorizations,
		"last_result":    m.lastResult,
		"tensor_summary": m.lastTensorReport,
	}
}

func (a *App) configureNMFIntegration() error {
	if a.NMF == nil {
		a.NMF = newNMFManager()
	}
	if tRep, err := tensor.FactorizeNonNegativeMatrixLeeSeung([][]float64{
		{3.04, 1.18, 4.06, 0.82, 2.46},
		{2.35, 1.55, 3.15, 1.35, 2.30},
		{0.81, 3.54, 1.14, 3.84, 2.67},
		{0.59, 4.22, 0.86, 4.64, 2.97},
	}, 2, 350); err == nil {
		a.NMF.lastTensorReport = tRep
	}
	a.Router.Post("/api/nmf/factorize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req nmf.FactorizeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := a.NMF.Factorize(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))
	a.Router.Get("/_rawgo/nmf/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.NMF.Status())
	}))
	return nil
}
