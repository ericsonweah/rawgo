package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/smt"
)

// SMTManager exposes DPLL(T) Satisfiability Modulo Theories (QF_EUF + QF_IDL) through RawGo MVC.
type SMTManager struct {
	runs       atomic.Uint64
	lastLemmas atomic.Int64
}

func (m *SMTManager) Solve(req smt.FormulaRequest) (smt.Result, error) {
	res, err := smt.Solve(req)
	if err == nil {
		m.runs.Add(1)
		m.lastLemmas.Store(int64(res.TheoryLemmasLearned))
	}
	return res, err
}

func (a *App) configureSMTIntegration() error {
	m := &SMTManager{}
	a.SMT = m

	a.Router.Post("/api/smt/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req smt.FormulaRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVars == 0 {
			req = smt.BuildJobShopDisjunctiveIDLSatBenchmark()
		}
		res, err := m.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/smt/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		eufRes, eErr := smt.Solve(smt.BuildNelsonOppenF3F5EUFUnsatBenchmark())
		idlRes, iErr := smt.Solve(smt.BuildJobShopDisjunctiveIDLSatBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                   "github.com/ericsonweah/rawgo/primitives/smt",
			"runs_served":                 m.runs.Load(),
			"last_theory_lemmas":          m.lastLemmas.Load(),
			"nelson_oppen_euf_unsat_ok":   eErr == nil && !eufRes.Satisfiable && eufRes.CertificateVerified,
			"jobshop_idl_schedule_sat_ok": iErr == nil && idlRes.Satisfiable && idlRes.CertificateVerified,
		})
	}))
	return nil
}
