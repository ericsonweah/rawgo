package mvc

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/concurrency"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/stm"
)

// STMManager integrates the standalone Software Transactional Memory (STM) & MVCC
// Snapshot Isolation Engine (`primitives/stm`) with `app.Concurrency` (`primitives/concurrency`).
type STMManager struct {
	app      *App
	mu       sync.RWMutex
	vars     map[string]*stm.TVar[int64]
	stateMap *concurrency.OptimisticStateMap
}

func (a *App) configureSTMIntegration() error {
	mgr := &STMManager{
		app:      a,
		vars:     make(map[string]*stm.TVar[int64]),
		stateMap: concurrency.NewOptimisticStateMap(),
	}
	a.STM = mgr
	mgr.registerRoutes()
	return nil
}

// Var returns or creates a named int64 transactional variable.
func (m *STMManager) Var(name string, initial int64) *stm.TVar[int64] {
	name = strings.TrimSpace(name)
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.vars[name]; ok {
		return v
	}
	v := stm.NewTVar(initial)
	m.vars[name] = v
	return v
}

// StateMap returns the companion concurrency OptimisticStateMap.
func (m *STMManager) StateMap() *concurrency.OptimisticStateMap {
	return m.stateMap
}

func (m *STMManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/stm/transfer", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			From        string `json:"from"`
			To          string `json:"to"`
			InitialFrom int64  `json:"initial_from"`
			InitialTo   int64  `json:"initial_to"`
			Amount      int64  `json:"amount"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		vFrom := m.Var(req.From, req.InitialFrom)
		vTo := m.Var(req.To, req.InitialTo)
		var outFrom, outTo int64
		attempts, err := stm.Atomically(func(tx *stm.Tx) error {
			f := vFrom.Read(tx)
			t := vTo.Read(tx)
			outFrom = f - req.Amount
			outTo = t + req.Amount
			vFrom.Write(tx, outFrom)
			vTo.Write(tx, outTo)
			return nil
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"attempts": attempts,
			"from_bal": outFrom,
			"to_bal":   outTo,
		})
	})

	m.app.Router.Get("/_rawgo/stm/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		count := len(m.vars)
		m.mu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-stm-mvcc",
			"tvars":  count,
		})
	})
}
