package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/mcts"
)

// MCTSManager exposes Kocsis-Szepesvari UCT, AlphaZero PUCT, and Gelly-Silver MC-RAVE (AMAF)
// Monte Carlo Tree Search with Alpha-Beta Minimax retrograde verification to RawGo MVC.
type MCTSManager struct {
	runs        atomic.Uint64
	lastValBits atomic.Uint64
}

func (a *App) configureMCTSIntegration() error {
	m := &MCTSManager{}
	a.MCTS = m

	a.Router.Post("/api/mcts/search", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mcts.SearchRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Game == "" && len(req.Board) == 0 && len(req.NimHeaps) == 0 {
			req = mcts.BuildTacticalForkMCTSBenchmark()
		}
		res, err := mcts.Search(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastValBits.Store(math.Float64bits(res.RootMeanValuePlusOne))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/mcts/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := mcts.Search(mcts.BuildTacticalForkMCTSBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                     "github.com/ericsonweah/rawgo/primitives/mcts",
			"runs_served":                   m.runs.Load(),
			"last_root_mean_value_plus_one": math.Float64frombits(m.lastValBits.Load()),
			"visit_conservation_verified":   err == nil && bench.VisitConservationVerified,
			"minimax_optimal_move_verified": err == nil && bench.MinimaxOptimalMoveVerified,
		})
	}))
	return nil
}
