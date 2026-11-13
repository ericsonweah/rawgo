package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/quantum"
)

// QuantumManager integrates primitives/quantum (Statevector Simulator, QFT, Grover Search & CHSH Bell Verifier) and primitives/pqc into MVC.
type QuantumManager struct {
	mu               sync.RWMutex
	SimulationsTotal int
}

func (app *App) configureQuantumIntegration() error {
	mgr := &QuantumManager{}
	app.Quantum = mgr

	app.Router.Post("/api/quantum/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NumQubits   int `json:"num_qubits"`
			TargetState int `json:"target_state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.NumQubits <= 0 {
			req.NumQubits = 5
		}
		if req.TargetState <= 0 {
			req.TargetState = 23
		}

		grover, err := quantum.RunGroverSearch(req.NumQubits, req.TargetState)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		chsh := quantum.VerifyCHSHInequality()
		pqcAudit := pqc.AuditGroverResistance(req.NumQubits, req.TargetState, 256)

		mgr.mu.Lock()
		mgr.SimulationsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"grover":    grover,
			"chsh":      chsh,
			"pqc_audit": pqcAudit,
		})
	}))

	app.Router.Get("/_rawgo/quantum/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.SimulationsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":            "rawgo-quantum",
			"simulations_total": total,
		})
	}))

	return nil
}
