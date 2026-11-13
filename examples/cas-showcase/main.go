package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/cas"
)

type groebnerRequest struct {
	EvalX float64 `json:"eval_x"`
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/cas/groebner", func(w http.ResponseWriter, r *http.Request) {
		var req groebnerRequest
		_ = json.NewDecoder(r.Body).Decode(&req)

		x := cas.Var("x")
		fx := cas.Add(cas.Pow(x, cas.Const(3)), cas.Sin(cas.Mul(cas.Const(2), x)))
		dfx := cas.Diff(fx, "x")
		derivVal, _ := dfx.Eval(map[string]float64{"x": req.EvalX})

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
		var formatted []string
		for _, g := range gb {
			formatted = append(formatted, cas.FormatMultiPoly(g, []string{"x", "y"}))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"derivative_expr": dfx.String(),
			"derivative_val":  derivVal,
			"groebner_basis":  formatted,
			"basis_count":     len(gb),
		})
	})
	return mux
}

func main() {
	x := cas.Var("x")
	df := cas.Diff(cas.Pow(x, cas.Const(4)), "x")
	fmt.Fprintf(os.Stdout, "d/dx(x^4) = %s\n", df.String())
}
