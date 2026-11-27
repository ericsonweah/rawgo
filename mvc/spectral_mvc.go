package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/spectral"
)

// SpectralManager exposes Spectral Graph Theory (Fiedler Vector, Algebraic Connectivity, and Cheeger Conductance) in MVC.
type SpectralManager struct {
	app         *App
	mu          sync.RWMutex
	lastResult  *spectral.SpectralBisectionResult
	analysesRun int
}

func (a *App) configureSpectralIntegration() error {
	a.Spectral = newSpectralManager(a)
	return nil
}

func newSpectralManager(app *App) *SpectralManager {
	g, _ := spectral.NewWeightedGraph(6)
	_ = g.AddUndirectedEdge(0, 1, 2.0)
	_ = g.AddUndirectedEdge(1, 2, 2.0)
	_ = g.AddUndirectedEdge(0, 2, 2.0)
	_ = g.AddUndirectedEdge(3, 4, 2.0)
	_ = g.AddUndirectedEdge(4, 5, 2.0)
	_ = g.AddUndirectedEdge(3, 5, 2.0)
	_ = g.AddUndirectedEdge(2, 3, 0.2)
	res, _ := spectral.ComputeFiedlerBisection(g)
	m := &SpectralManager{
		app:         app,
		lastResult:  res,
		analysesRun: 1,
	}
	m.registerRoutes()
	return m
}

func (m *SpectralManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/spectral/bisect", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NumNodes int `json:"num_nodes"`
			Edges    []struct {
				U      int     `json:"u"`
				V      int     `json:"v"`
				Weight float64 `json:"weight"`
			} `json:"edges"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.NumNodes < 2 {
			req.NumNodes = 6
		}
		g, err := spectral.NewWeightedGraph(req.NumNodes)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Edges) == 0 {
			_ = g.AddUndirectedEdge(0, 1, 2.0)
			_ = g.AddUndirectedEdge(1, 2, 2.0)
			_ = g.AddUndirectedEdge(0, 2, 2.0)
			_ = g.AddUndirectedEdge(3, 4, 2.0)
			_ = g.AddUndirectedEdge(4, 5, 2.0)
			_ = g.AddUndirectedEdge(3, 5, 2.0)
			_ = g.AddUndirectedEdge(2, 3, 0.2)
		} else {
			for _, e := range req.Edges {
				if err := g.AddUndirectedEdge(e.U, e.V, e.Weight); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
		}

		res, err := spectral.ComputeFiedlerBisection(g)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		m.mu.Lock()
		m.lastResult = res
		m.analysesRun++
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":                 "ok",
			"algebraic_connectivity": res.AlgebraicConnectivity,
			"conductance":            res.Conductance,
			"cheeger_satisfied":      res.CheegerSatisfied,
			"partition_a":            res.PartitionA,
			"partition_b":            res.PartitionB,
		})
	}))

	m.app.Router.Get("/_rawgo/spectral/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":       "spectral.FiedlerLaplacian+CheegerConductance",
			"analyses_run": m.analysesRun,
			"last_result":  m.lastResult,
		})
	}))
}
