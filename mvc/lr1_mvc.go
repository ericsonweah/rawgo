package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/lr1"
)

// LR1Manager coordinates Donald Knuth Canonical LR(1) & DeRemer LALR(1) shift-reduce parsing in MVC applications.
type LR1Manager struct {
	mu           sync.RWMutex
	parsesRun    int
	lastResult   *lr1.ParseResult
	lastAnalyzer analyzer.AnalyzerLR1GrammarReport
}

func newLR1Manager() *LR1Manager {
	return &LR1Manager{}
}

// Parse runs LR(1) / LALR(1) shift-reduce parsing and records telemetry.
func (m *LR1Manager) Parse(req lr1.ParseRequest) (lr1.ParseResult, error) {
	res, err := lr1.ParseLR1(req)
	if err != nil {
		return lr1.ParseResult{}, err
	}
	m.mu.Lock()
	m.parsesRun++
	cp := res
	m.lastResult = &cp
	m.mu.Unlock()
	return res, nil
}

// Status returns current LR(1) manager telemetry.
func (m *LR1Manager) Status() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]any{
		"primitive":        "lr1",
		"algorithm":        "knuth_canonical_lr1_deremer_lalr1_shift_reduce",
		"parses_run":       m.parsesRun,
		"last_result":      m.lastResult,
		"analyzer_summary": m.lastAnalyzer,
	}
}

func (a *App) configureLR1Integration() error {
	if a.LR1 == nil {
		a.LR1 = newLR1Manager()
	}
	if aRep, err := analyzer.VerifyGrammarLR1Determinism(
		"S",
		[]analyzer.LR1GrammarProduction{
			{LHS: "S", RHS: []string{"C", "C"}},
			{LHS: "C", RHS: []string{"c", "C"}},
			{LHS: "C", RHS: []string{"d"}},
		},
		[]string{"c", "d", "c", "c", "d"},
	); err == nil {
		a.LR1.lastAnalyzer = aRep
	}
	a.Router.Post("/api/lr1/parse", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req lr1.ParseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := a.LR1.Parse(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))
	a.Router.Get("/_rawgo/lr1/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.LR1.Status())
	}))
	return nil
}
