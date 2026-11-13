package mvc

import (
	"encoding/json"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/twopc"
)

// TwoPCManager integrates the standalone Two-Phase Commit Coordinator & Wait-For Graph
// Deadlock Detector (`primitives/twopc`) with `app.Reconcile` (`primitives/reconcile`).
type TwoPCManager struct {
	app         *App
	coordinator *twopc.Coordinator
	locks       *twopc.LockManager
	barriers    *reconcile.TwoPCBarrierRegistry
}

func (a *App) configureTwoPCIntegration() error {
	mgr := &TwoPCManager{
		app:         a,
		coordinator: twopc.NewCoordinator(),
		locks:       twopc.NewLockManager(),
		barriers:    reconcile.NewTwoPCBarrierRegistry(),
	}
	a.TwoPC = mgr
	mgr.registerRoutes()
	return nil
}

// Coordinator returns the 2PC Coordinator.
func (m *TwoPCManager) Coordinator() *twopc.Coordinator {
	return m.coordinator
}

// Locks returns the deadlock-detecting Wait-For Graph LockManager.
func (m *TwoPCManager) Locks() *twopc.LockManager {
	return m.locks
}

// Barriers returns the companion reconcile 2PC barrier registry.
func (m *TwoPCManager) Barriers() *reconcile.TwoPCBarrierRegistry {
	return m.barriers
}

func (m *TwoPCManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/twopc/execute", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TxID  string          `json:"tx_id"`
			Votes map[string]bool `json:"votes"`
			Order []string        `json:"order"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var cohorts []twopc.Participant
		for _, id := range req.Order {
			pid := id
			vote := req.Votes[pid]
			cohorts = append(cohorts, twopc.Participant{
				ID: pid,
				Prepare: func(string) (bool, error) {
					return vote, nil
				},
			})
		}
		rec, err := m.coordinator.Execute(req.TxID, cohorts)
		m.barriers.RecordBarrier(req.TxID, req.Order, err == nil && rec.State == twopc.StateCommitted)
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	m.app.Router.Get("/_rawgo/twopc/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":      "rawgo-twopc-saga-deadlock",
			"wal_entries": len(m.coordinator.WAL()),
		})
	})
}
