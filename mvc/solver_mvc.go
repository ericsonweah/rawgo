package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/solver"
)

// SolverManager integrates the standalone Simplex/Branch-and-Bound MILP Solver, AC-3 Constraint
// Satisfaction Solver, and SLA-Aware Bin-Packing Placement Optimizer (`primitives/solver`) with
// `app.Scheduler` (`primitives/scheduler`) and `app.Deploy`.
type SolverManager struct {
	app           *App
	mu            sync.RWMutex
	lastPlacement solver.PlacementResult
}

func (a *App) configureSolverIntegration() error {
	mgr := &SolverManager{
		app: a,
	}
	a.Solver = mgr
	mgr.registerRoutes()
	return nil
}

// SolveLP solves a continuous Linear Programming model using the Two-Phase Simplex algorithm.
func (m *SolverManager) SolveLP(model solver.LPModel) (solver.LPSolution, error) {
	return solver.SolveLP(model)
}

// SolveMILP solves a Mixed-Integer Linear Programming model via Branch-and-Bound over Two-Phase Simplex.
func (m *SolverManager) SolveMILP(model solver.LPModel) (solver.LPSolution, error) {
	return solver.SolveMILP(model)
}

// SolveCSP solves a finite-domain Constraint Satisfaction Problem using AC-3 arc consistency and MRV backtracking.
func (m *SolverManager) SolveCSP(problem solver.CSPProblem) (map[string]string, error) {
	return solver.SolveCSP(problem)
}

// RebalanceCluster computes optimal workload-to-node placement for both `app.Deploy` pods (`solver.SolvePlacement`)
// and `app.Scheduler` jobs (`scheduler.ComputeSchedulePlacement`).
func (m *SolverManager) RebalanceCluster(nodes []solver.NodeCapacity, workloads []solver.WorkloadSpec) (solver.PlacementResult, map[string]string, error) {
	pl, err := solver.SolvePlacement(nodes, workloads)
	if err != nil {
		return solver.PlacementResult{}, nil, err
	}

	workers := make([]scheduler.WorkerNodeProfile, len(nodes))
	for i, n := range nodes {
		workers[i] = scheduler.WorkerNodeProfile{
			NodeID:    n.NodeID,
			CPUMillis: n.CPUMillis,
			MemoryMB:  n.MemoryMB,
			Zone:      n.Zone,
			Labels:    n.Labels,
		}
	}
	demands := make([]scheduler.ScheduleResourceDemand, len(workloads))
	for i, w := range workloads {
		demands[i] = scheduler.ScheduleResourceDemand{
			ScheduleID:        w.WorkloadID,
			CPUMillis:         w.CPUMillis,
			MemoryMB:          w.MemoryMB,
			RequiredLabels:    w.RequiredLabels,
			AntiAffinityGroup: w.AntiAffinityGroup,
		}
	}
	schedAssign, err := scheduler.ComputeSchedulePlacement(workers, demands)
	if err != nil {
		return solver.PlacementResult{}, nil, err
	}

	m.mu.Lock()
	m.lastPlacement = pl
	m.mu.Unlock()
	return pl, schedAssign, nil
}

func (m *SolverManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/solver/milp", func(w http.ResponseWriter, r *http.Request) {
		var model solver.LPModel
		if err := json.NewDecoder(r.Body).Decode(&model); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		sol, err := m.SolveMILP(model)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"solution": sol,
		})
	})

	m.app.Router.Post("/api/solver/placement", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Nodes     []solver.NodeCapacity `json:"nodes"`
			Workloads []solver.WorkloadSpec `json:"workloads"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		pl, schedAssign, err := m.RebalanceCluster(req.Nodes, req.Workloads)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                    true,
			"placement":             pl,
			"scheduler_assignments": schedAssign,
		})
	})

	m.app.Router.Get("/_rawgo/solver/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		last := m.lastPlacement
		m.mu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"engine":         "rawgo-simplex-milp-ac3-placement",
			"last_placement": last,
		})
	})
}
