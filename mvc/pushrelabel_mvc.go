package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/pushrelabel"
)

// PushRelabelManager exposes Goldberg-Tarjan Push-Relabel max-flow/min-cut in MVC.
type PushRelabelManager struct {
	mu          sync.RWMutex
	solvesRun   int
	lastOutcome pushrelabel.MaxFlowResult
}

func (a *App) configurePushRelabelIntegration() error {
	mgr := &PushRelabelManager{}
	res, err := pushrelabel.SolvePushRelabelMaxFlow(pushrelabel.MaxFlowRequest{
		NumNodes: 6,
		Source:   0,
		Sink:     5,
		Edges: []pushrelabel.Edge{
			{From: 0, To: 1, Capacity: 16},
			{From: 0, To: 2, Capacity: 13},
			{From: 1, To: 2, Capacity: 10},
			{From: 2, To: 1, Capacity: 4},
			{From: 1, To: 3, Capacity: 12},
			{From: 3, To: 2, Capacity: 9},
			{From: 2, To: 4, Capacity: 14},
			{From: 4, To: 3, Capacity: 7},
			{From: 3, To: 5, Capacity: 20},
			{From: 4, To: 5, Capacity: 4},
		},
	})
	if err != nil {
		return err
	}
	mgr.solvesRun = 1
	mgr.lastOutcome = res
	a.PushRelabel = mgr

	a.Router.Post("/api/pushrelabel/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req pushrelabel.MaxFlowRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := pushrelabel.SolvePushRelabelMaxFlow(req)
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

	a.Router.Get("/_rawgo/pushrelabel/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.solvesRun
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		grRep, _ := graph.ComputeGraphMaxFlowMinCutPushRelabel([][]int64{
			{0, 16, 13, 0, 0, 0},
			{0, 0, 10, 12, 0, 0},
			{0, 4, 0, 0, 14, 0},
			{0, 0, 9, 0, 0, 20},
			{0, 0, 0, 7, 0, 4},
			{0, 0, 0, 0, 0, 0},
		}, 0, 5)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":    "pushrelabel",
			"solves_run":   runs,
			"last_solve":   last,
			"graph_bridge": grRep,
		})
	}))

	return nil
}
