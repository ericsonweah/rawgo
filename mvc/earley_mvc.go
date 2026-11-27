package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/earley"
)

// EarleyManager coordinates Jay Earley O(N^3) Context-Free Grammar chart parsing and ambiguity diagnostics in MVC.
type EarleyManager struct {
	mu          sync.RWMutex
	parses      int
	lastResult  earley.ParseResult
	lastSummary analyzer.EarleyAmbiguityReport
}

func (a *App) configureEarleyIntegration() error {
	mgr := &EarleyManager{}
	defaultReq := earley.ParseRequest{
		StartSymbol: "E",
		Rules: []earley.Rule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"a"}},
		},
		Tokens:   []string{"a", "+", "a", "*", "a"},
		MaxTrees: 16,
	}
	res, err := earley.ParseCFG(defaultReq)
	if err != nil {
		return err
	}
	mgr.lastResult = res
	mgr.parses = 1
	if rep, err := analyzer.AnalyzeGrammarAmbiguityEarley(
		"E",
		[]analyzer.EarleyRule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"a"}},
		},
		[]string{"a", "+", "a", "*", "a"},
		16,
	); err == nil {
		mgr.lastSummary = rep
	}
	a.Earley = mgr

	a.Router.Post("/api/earley/parse", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req earley.ParseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := earley.ParseCFG(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.parses++
		mgr.lastResult = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/earley/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":        "earley",
			"parses":           mgr.parses,
			"last_result":      mgr.lastResult,
			"analyzer_summary": mgr.lastSummary,
		})
	}))

	return nil
}
