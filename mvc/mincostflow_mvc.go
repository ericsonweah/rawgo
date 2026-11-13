package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/sharding"
)

// MinCostFlowManager exposes Successive Shortest Path minimum-cost maximum flow in MVC.
type MinCostFlowManager struct {
	mu          sync.RWMutex
	solvesRun   int
	lastOutcome mincostflow.FlowResult
}

func (a *App) configureMinCostFlowIntegration() error {
	mgr := &MinCostFlowManager{}
	res, err := mincostflow.SolveMinCostMaxFlow(mincostflow.FlowRequest{
		NumNodes: 4,
		Source:   0,
		Sink:     3,
		Arcs: []mincostflow.Arc{
			{From: 0, To: 1, Capacity: 4, Cost: 1},
			{From: 0, To: 2, Capacity: 2, Cost: 2},
			{From: 1, To: 2, Capacity: 2, Cost: 1},
			{From: 1, To: 3, Capacity: 2, Cost: 3},
			{From: 2, To: 3, Capacity: 4, Cost: 1},
		},
	})
	if err != nil {
		return err
	}
	mgr.solvesRun = 1
	mgr.lastOutcome = res
	a.MinCostFlow = mgr

	a.Router.Post("/api/mincostflow/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mincostflow.FlowRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := mincostflow.SolveMinCostMaxFlow(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.solvesRun++
		mgr.lastOutcome = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/mincostflow/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.solvesRun
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		shardRep, _ := sharding.ComputeMinCostShardRebalanceSchedule(
			[]int64{5, 3, 0, 0},
			[]int64{0, 0, 4, 4},
			[][]int64{{0, 0, 3, 3}, {0, 0, 3, 3}, {0, 0, 0, 0}, {0, 0, 0, 0}},
			[][]int64{{0, 0, 2, 5}, {0, 0, 4, 1}, {0, 0, 0, 0}, {0, 0, 0, 0}},
		)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":       "mincostflow",
			"solves_run":      runs,
			"last_solve":      last,
			"sharding_bridge": shardRep,
		})
	}))

	return nil
}
