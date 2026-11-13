package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/cyk"
	rawhtml "github.com/ericsonweah/rawgo/primitives/html"
)

// CYKManager coordinates Chomsky Normal Form (CNF) Cocke-Younger-Kasami (CYK) PCFG parsing in MVC applications.
type CYKManager struct {
	mu          sync.RWMutex
	parsesRun   int
	lastResult  *cyk.ParseResult
	lastHTML    rawhtml.CYKTemplateParseReport
}

func newCYKManager() *CYKManager {
	return &CYKManager{}
}

// Parse runs CYK Viterbi MAP & Inside-Outside dynamic programming on a PCFG and records telemetry.
func (m *CYKManager) Parse(req cyk.ParseRequest) (cyk.ParseResult, error) {
	res, err := cyk.ParsePCFG(req)
	if err != nil {
		return cyk.ParseResult{}, err
	}
	m.mu.Lock()
	m.parsesRun++
	cp := res
	m.lastResult = &cp
	m.mu.Unlock()
	return res, nil
}

// Status returns current CYK manager telemetry.
func (m *CYKManager) Status() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]any{
		"primitive":    "cyk",
		"algorithm":    "cocke_younger_kasami_cnf_viterbi_inside_outside_pcfg",
		"parses_run":   m.parsesRun,
		"last_result":  m.lastResult,
		"html_summary": m.lastHTML,
	}
}

func (a *App) configureCYKIntegration() error {
	if a.CYK == nil {
		a.CYK = newCYKManager()
	}
	if hRep, err := rawhtml.ParseWeightedTemplateGrammarCYK(
		"Node",
		[]rawhtml.CYKTemplateRule{
			{LHS: "Node", RHS: []string{"Open", "Body", "Close"}, Probability: 0.8},
			{LHS: "Node", RHS: []string{"Node", "Attr"}, Probability: 0.2},
			{LHS: "Body", RHS: []string{"Node"}, Probability: 0.5},
			{LHS: "Body", RHS: []string{"text"}, Probability: 0.5},
			{LHS: "Open", RHS: []string{"<div>"}, Probability: 1.0},
			{LHS: "Close", RHS: []string{"</div>"}, Probability: 1.0},
			{LHS: "Attr", RHS: []string{"class=card"}, Probability: 1.0},
		},
		[]string{"<div>", "text", "</div>", "class=card"},
	); err == nil {
		a.CYK.lastHTML = hRep
	}
	a.Router.Post("/api/cyk/parse", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req cyk.ParseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := a.CYK.Parse(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))
	a.Router.Get("/_rawgo/cyk/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.CYK.Status())
	}))
	return nil
}
