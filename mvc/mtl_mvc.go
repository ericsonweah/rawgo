package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/mtl"
)

// MTLManager exposes Allen's 13 Interval Algebra path-consistency solver and Metric Temporal Logic quantitative robustness monitor in MVC.
type MTLManager struct {
	app               *App
	mu                sync.RWMutex
	lastConsistent    bool
	lastAllenRelation string
	lastRobustness    float64
	evaluationsRun    int
}

func (a *App) configureMTLIntegration() error {
	a.MTL = newMTLManager(a)
	return nil
}

func newMTLManager(app *App) *MTLManager {
	net := mtl.NewAllenNetwork(3)
	net.AddConstraint(0, 1, mtl.AllenBefore)
	net.AddConstraint(1, 2, mtl.AllenMeets)
	consistent, _ := net.PropagatePathConsistency()

	trace := []mtl.SignalSample{
		{Time: 0.0, Values: map[string]float64{"request_rate": 80, "cpu_headroom": 35}},
		{Time: 1.0, Values: map[string]float64{"request_rate": 140, "cpu_headroom": 15}},
		{Time: 2.0, Values: map[string]float64{"request_rate": 130, "cpu_headroom": 28}},
		{Time: 3.0, Values: map[string]float64{"request_rate": 90, "cpu_headroom": 32}},
	}
	formula := &mtl.MTLFormula{
		Op: "always", Start: 0.0, End: 3.0,
		Left: &mtl.MTLFormula{
			Op:   "or",
			Left: &mtl.MTLFormula{Op: "leq", Signal: "request_rate", Threshold: 100.0},
			Right: &mtl.MTLFormula{
				Op: "eventually", Start: 0.0, End: 1.0,
				Left: &mtl.MTLFormula{Op: "geq", Signal: "cpu_headroom", Threshold: 20.0},
			},
		},
	}
	rho := mtl.EvaluateMTLRobustness(trace, formula, 0)
	m := &MTLManager{
		app:               app,
		lastConsistent:    consistent,
		lastAllenRelation: net.Matrix[0][2].String(),
		lastRobustness:    rho,
		evaluationsRun:    1,
	}
	m.registerRoutes()
	return m
}

func (m *MTLManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/mtl/evaluate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Trace   []mtl.SignalSample `json:"trace"`
			Formula *mtl.MTLFormula    `json:"formula"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Trace) == 0 {
			req.Trace = []mtl.SignalSample{
				{Time: 0.0, Values: map[string]float64{"request_rate": 80, "cpu_headroom": 35}},
				{Time: 1.0, Values: map[string]float64{"request_rate": 140, "cpu_headroom": 15}},
				{Time: 2.0, Values: map[string]float64{"request_rate": 130, "cpu_headroom": 28}},
				{Time: 3.0, Values: map[string]float64{"request_rate": 90, "cpu_headroom": 32}},
			}
		}
		if req.Formula == nil {
			req.Formula = &mtl.MTLFormula{
				Op: "always", Start: 0.0, End: 3.0,
				Left: &mtl.MTLFormula{
					Op:   "or",
					Left: &mtl.MTLFormula{Op: "leq", Signal: "request_rate", Threshold: 100.0},
					Right: &mtl.MTLFormula{
						Op: "eventually", Start: 0.0, End: 1.0,
						Left: &mtl.MTLFormula{Op: "geq", Signal: "cpu_headroom", Threshold: 20.0},
					},
				},
			}
		}

		net := mtl.NewAllenNetwork(3)
		net.AddConstraint(0, 1, mtl.AllenBefore)
		net.AddConstraint(1, 2, mtl.AllenMeets)
		consistent, iters := net.PropagatePathConsistency()
		rho := mtl.EvaluateMTLRobustness(req.Trace, req.Formula, 0)

		m.mu.Lock()
		m.lastConsistent = consistent
		m.lastAllenRelation = net.Matrix[0][2].String()
		m.lastRobustness = rho
		m.evaluationsRun++
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":             "ok",
			"allen_consistent":   consistent,
			"allen_iterations":   iters,
			"allen_0_2_relation": net.Matrix[0][2].String(),
			"mtl_robustness":     rho,
			"satisfied":          rho > 0,
		})
	}))

	m.app.Router.Get("/_rawgo/mtl/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":              "mtl.AllenIntervalAlgebra+MTLQuantitativeRobustness",
			"evaluations_run":     m.evaluationsRun,
			"last_consistent":     m.lastConsistent,
			"last_allen_relation": m.lastAllenRelation,
			"last_robustness":     m.lastRobustness,
		})
	}))
}
