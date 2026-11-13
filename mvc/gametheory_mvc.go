package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/gametheory"
)

// GameTheoryManager integrates the standalone github.com/ericsonweah/rawgo/primitives/gametheory Regret Matching,
// Support-Enumeration Bimatrix Nash Equilibrium, and Replicator Dynamics engine into RawGo MVC.
type GameTheoryManager struct {
	app       *App
	gamesRun  atomic.Uint64
}

func (a *App) configureGameTheoryIntegration() error {
	a.GameTheory = newGameTheoryManager(a)
	return nil
}

func newGameTheoryManager(app *App) *GameTheoryManager {
	m := &GameTheoryManager{app: app}
	m.registerRoutes()
	return m
}

// SolveZeroSum computes the minimax equilibrium via Regret Matching.
func (m *GameTheoryManager) SolveZeroSum(payoffA [][]float64, iterations int) (gametheory.EquilibriumProfile, error) {
	eq, err := gametheory.SolveZeroSumRegretMatching(payoffA, iterations)
	if err == nil {
		m.gamesRun.Add(1)
	}
	return eq, err
}

func (m *GameTheoryManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/gametheory/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		eq, _ := m.SolveZeroSum([][]float64{{0, -1, 1}, {1, 0, -1}, {-1, 1, 0}}, 3000)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":      "github.com/ericsonweah/rawgo/primitives/gametheory",
			"status":         "ready",
			"games_run":      m.gamesRun.Load(),
			"exploitability": eq.Exploitability,
		})
	}))

	m.app.Router.Post("/api/gametheory/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PayoffA    [][]float64 `json:"payoff_a"`
			PayoffB    [][]float64 `json:"payoff_b"`
			Iterations int         `json:"iterations"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.PayoffB) > 0 {
			eqs, err := gametheory.SolveBimatrixNashEquilibria(req.PayoffA, req.PayoffB)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			m.gamesRun.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"equilibria": eqs})
			return
		}
		eq, err := m.SolveZeroSum(req.PayoffA, req.Iterations)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(eq)
	}))
}
