package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/egraph"
)

// EGraphManager integrates the standalone github.com/ericsonweah/rawgo/primitives/egraph congruence-closure
// equality saturation and cost-optimal AST extraction engine into the RawGo MVC container.
type EGraphManager struct {
	app            *App
	saturationRuns atomic.Uint64
}

func (a *App) configureEGraphIntegration() error {
	a.EGraph = newEGraphManager(a)
	return nil
}

func newEGraphManager(app *App) *EGraphManager {
	m := &EGraphManager{app: app}
	m.registerRoutes()
	return m
}

// OptimizeSExpr parses an S-expression, runs Equality Saturation under StandardAlgebraicRules,
// and extracts the minimum-cost equivalent expression.
func (m *EGraphManager) OptimizeSExpr(sexpr string) (string, float64, egraph.SaturationReport, error) {
	expr, err := egraph.ParseExpr(sexpr)
	if err != nil {
		return "", 0, egraph.SaturationReport{}, err
	}
	g := egraph.NewEGraph()
	root := g.AddExpr(expr)
	rep := g.Saturate(egraph.StandardAlgebraicRules(), 15, 2000)
	opt, cost := g.ExtractOptimal(root, egraph.DefaultAlgebraicCost)
	m.saturationRuns.Add(1)
	return opt.String(), cost, rep, nil
}

func (m *EGraphManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/egraph/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opt, cost, rep, _ := m.OptimizeSExpr("(/ (* a 2) 2)")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":       "github.com/ericsonweah/rawgo/primitives/egraph",
			"status":          "ready",
			"saturation_runs": m.saturationRuns.Load(),
			"sample_input":    "(/ (* a 2) 2)",
			"sample_optimal":  opt,
			"sample_cost":     cost,
			"eclasses":        rep.Classes,
			"enodes":          rep.Nodes,
		})
	}))

	m.app.Router.Post("/api/egraph/optimize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Expr string `json:"expr"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		opt, cost, rep, err := m.OptimizeSExpr(req.Expr)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"input":   req.Expr,
			"optimal": opt,
			"cost":    cost,
			"report":  rep,
		})
	}))
}
