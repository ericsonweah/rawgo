package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/cas"
	"github.com/ericsonweah/rawgo/primitives/formula"
)

// CASManager integrates primitives/cas (Symbolic Differentiation, Taylor Series & Buchberger Reduced Groebner Basis) and primitives/formula into MVC.
type CASManager struct {
	mu               sync.RWMutex
	ReductionsTotal  int
}

func (app *App) configureCASIntegration() error {
	mgr := &CASManager{}
	app.CAS = mgr

	app.Router.Post("/api/cas/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			EvalX float64 `json:"eval_x"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		x := cas.Var("x")
		fx := cas.Add(cas.Pow(x, cas.Const(3)), cas.Sin(cas.Mul(cas.Const(2), x)))
		dfx := cas.Diff(fx, "x")
		derivVal, err := dfx.Eval(map[string]float64{"x": req.EvalX})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		taylor, err := cas.TaylorCoefficients(cas.Exp(x), "x", 0.0, 4)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		f1 := cas.NewMultiPoly(2, []cas.Term{
			{Coeff: 1, Exponents: []int{2, 0}},
			{Coeff: 1, Exponents: []int{0, 2}},
			{Coeff: -5, Exponents: []int{0, 0}},
		})
		f2 := cas.NewMultiPoly(2, []cas.Term{
			{Coeff: 1, Exponents: []int{1, 0}},
			{Coeff: -2, Exponents: []int{0, 1}},
		})
		gb, err := cas.ComputeReducedGroebnerBasis([]cas.MultiPoly{f1, f2})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var formattedGB []string
		for _, g := range gb {
			formattedGB = append(formattedGB, cas.FormatMultiPoly(g, []string{"x", "y"}))
		}

		sensitivity := formula.AnalyzeSymbolicSensitivity([]formula.PolynomialTerm{
			{Coeff: 1, Power: 3},
			{Coeff: -2, Power: 1},
			{Coeff: -5, Power: 0},
		}, 2.0)

		mgr.mu.Lock()
		mgr.ReductionsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"derivative_expr":     dfx.String(),
			"derivative_val":      derivVal,
			"taylor_exp":          taylor,
			"groebner_basis":      formattedGB,
			"basis_count":         len(gb),
			"formula_sensitivity": sensitivity,
		})
	}))

	app.Router.Get("/_rawgo/cas/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.ReductionsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":           "rawgo-cas",
			"reductions_total": total,
		})
	}))

	return nil
}
