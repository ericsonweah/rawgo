package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/pareto"
)

// ParetoManager integrates primitives/pareto (NSGA-II Non-Dominated Sorting, Hypervolume & Simulated Annealing) and primitives/deploy into MVC.
type ParetoManager struct {
	mu                 sync.RWMutex
	OptimizationsTotal int
}

func (app *App) configureParetoIntegration() error {
	mgr := &ParetoManager{}
	app.Pareto = mgr

	app.Router.Post("/api/pareto/optimize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PopSize     int `json:"pop_size"`
			Generations int `json:"generations"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.PopSize <= 4 {
			req.PopSize = 36
		}
		if req.Generations <= 0 {
			req.Generations = 30
		}

		pop, err := pareto.OptimizeNSGA2(
			[]float64{-2.0},
			[]float64{4.0},
			req.PopSize,
			req.Generations,
			42,
			func(x []float64) []float64 {
				v := x[0]
				return []float64{v * v, (v - 2.0) * (v - 2.0)}
			},
		)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var rank0 []pareto.Candidate
		for _, c := range pop {
			if c.Rank == 0 {
				rank0 = append(rank0, c)
			}
		}
		hv := pareto.Hypervolume2D(rank0, [2]float64{4.0, 4.0})

		rollouts, err := deploy.RankRolloutTopologiesNSGA2([]deploy.RolloutTopologyOption{
			{TopologyID: "multi-region-active", LatencyMS: 12.0, HourlyCostUSD: 45.0, FailureRiskBps: 2.0},
			{TopologyID: "single-region-ha", LatencyMS: 28.0, HourlyCostUSD: 18.0, FailureRiskBps: 8.0},
			{TopologyID: "spot-canary", LatencyMS: 40.0, HourlyCostUSD: 6.0, FailureRiskBps: 25.0},
			{TopologyID: "dominated-legacy", LatencyMS: 35.0, HourlyCostUSD: 50.0, FailureRiskBps: 15.0},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mgr.mu.Lock()
		mgr.OptimizationsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"rank0_count":      len(rank0),
			"hypervolume_2d":   hv,
			"ranked_rollouts":  rollouts,
		})
	}))

	app.Router.Get("/_rawgo/pareto/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.OptimizationsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":              "rawgo-pareto",
			"optimizations_total": total,
		})
	}))

	return nil
}
