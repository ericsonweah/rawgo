package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/stoerwagner"
)

// StoerWagnerManager coordinates Stoer-Wagner O(V^3) global minimum cut analysis in MVC applications.
type StoerWagnerManager struct {
	mu         sync.RWMutex
	solvesRun  int
	lastResult *stoerwagner.GlobalMinCutResult
	lastGraph  graph.GraphStoerWagnerCutReport
}

func newStoerWagnerManager() *StoerWagnerManager {
	return &StoerWagnerManager{}
}

// Solve runs Stoer-Wagner Maximum Adjacency Search global minimum cut and records telemetry.
func (m *StoerWagnerManager) Solve(req stoerwagner.GlobalMinCutRequest) (stoerwagner.GlobalMinCutResult, error) {
	res, err := stoerwagner.ComputeStoerWagnerMinCut(req)
	if err != nil {
		return stoerwagner.GlobalMinCutResult{}, err
	}
	m.mu.Lock()
	m.solvesRun++
	cp := res
	m.lastResult = &cp
	m.mu.Unlock()
	return res, nil
}

// Status returns current Stoer-Wagner manager telemetry.
func (m *StoerWagnerManager) Status() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]any{
		"primitive":     "stoerwagner",
		"algorithm":     "stoer_wagner_nagamochi_ibaraki_maximum_adjacency_global_min_cut",
		"solves_run":    m.solvesRun,
		"last_result":   m.lastResult,
		"graph_summary": m.lastGraph,
	}
}

func (a *App) configureStoerWagnerIntegration() error {
	if a.StoerWagner == nil {
		a.StoerWagner = newStoerWagnerManager()
	}
	if gRep, err := graph.ComputeGraphGlobalMinCutStoerWagner([][]int64{
		{0, 5, 5, 0, 0, 0},
		{5, 0, 5, 2, 0, 0},
		{5, 5, 0, 0, 1, 0},
		{0, 2, 0, 0, 5, 5},
		{0, 0, 1, 5, 0, 5},
		{0, 0, 0, 5, 5, 0},
	}); err == nil {
		a.StoerWagner.lastGraph = gRep
	}
	a.Router.Post("/api/stoerwagner/cut", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req stoerwagner.GlobalMinCutRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := a.StoerWagner.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))
	a.Router.Get("/_rawgo/stoerwagner/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.StoerWagner.Status())
	}))
	return nil
}
