package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/shapley"
)

// ShapleyManager exposes exact Shapley Value attribution, Core coalitional stability, and
// Banzhaf / Shapley-Shubik voting power endpoints in MVC.
type ShapleyManager struct {
	app            *App
	mu             sync.RWMutex
	attributions   int
	votingAnalyses int
	lastInCore     bool
}

func (a *App) configureShapleyIntegration() error {
	a.Shapley = NewShapleyManager(a)
	a.Shapley.MountShapley()
	return nil
}

// NewShapleyManager creates a new ShapleyManager attached to the MVC application.
func NewShapleyManager(app *App) *ShapleyManager {
	return &ShapleyManager{app: app}
}

// MountShapley registers the MVC routes for Shapley Value attribution and Banzhaf power indices.
func (m *ShapleyManager) MountShapley() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/shapley/attribute", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Players         []string  `json:"players"`
			CoalitionValues []float64 `json:"coalition_values"`
			Weights         []float64 `json:"weights,omitempty"`
			Quota           float64   `json:"quota,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		shapRes, err := shapley.ComputeShapleyValues(req.Players, req.CoalitionValues)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var vpRes *shapley.VotingPowerResult
		if len(req.Weights) == len(req.Players) && req.Quota > 0 {
			vpRes, _ = shapley.ComputeWeightedVotingPower(req.Players, req.Weights, req.Quota)
		}

		m.mu.Lock()
		m.attributions++
		if vpRes != nil {
			m.votingAnalyses++
		}
		m.lastInCore = shapRes.ShapleyInCore
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"attribution":  shapRes,
			"voting_power": vpRes,
		})
	}))

	m.app.Router.Get("/_rawgo/shapley/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":       "shapley",
			"status":          "ready",
			"attributions":    m.attributions,
			"voting_analyses": m.votingAnalyses,
			"last_in_core":    m.lastInCore,
		})
	}))
}
