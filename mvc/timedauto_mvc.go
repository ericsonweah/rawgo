package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

// TimedAutoManager exposes Alur-Dill Timed Automata DBM clock-zone reachability and
// real-time deadline safety verification endpoints in MVC.
type TimedAutoManager struct {
	app            *App
	mu             sync.RWMutex
	checksRun      int
	lastExplored   int
}

func (a *App) configureTimedAutoIntegration() error {
	a.TimedAuto = NewTimedAutoManager(a)
	a.TimedAuto.MountTimedAuto()
	return nil
}

// NewTimedAutoManager creates a new TimedAutoManager attached to the MVC application.
func NewTimedAutoManager(app *App) *TimedAutoManager {
	return &TimedAutoManager{app: app}
}

// MountTimedAuto registers the MVC routes for Timed Automata DBM verification.
func (m *TimedAutoManager) MountTimedAuto() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/timedauto/verify", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Automaton      timedauto.TimedAutomaton `json:"automaton"`
			TargetLocation string                   `json:"target_location"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := timedauto.VerifyTimedReachability(&req.Automaton, req.TargetLocation)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.checksRun++
		m.lastExplored = res.ExploredZones
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/timedauto/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":     "timedauto",
			"status":        "ready",
			"checks_run":    m.checksRun,
			"last_explored": m.lastExplored,
		})
	}))
}
