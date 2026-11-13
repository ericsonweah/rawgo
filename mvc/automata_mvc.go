package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// AutomataManager integrates primitives/automata (Aho-Corasick & Blumer SAM) and primitives/waf threat matching into MVC.
type AutomataManager struct {
	mu         sync.RWMutex
	WAFScanner *waf.AhoCorasickThreatScanner
	ScansTotal int
}

func (app *App) configureAutomataIntegration() error {
	mgr := &AutomataManager{
		WAFScanner: waf.NewAhoCorasickThreatScanner(nil),
	}
	app.Automata = mgr

	app.Router.Post("/api/automata/scan", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Patterns []string `json:"patterns"`
			Text     string   `json:"text"`
			Other    string   `json:"other"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ac := automata.BuildAhoCorasick(req.Patterns)
		acMatches := ac.Scan(req.Text)

		sam := automata.BuildSuffixAutomaton(req.Text)
		distinct := sam.CountDistinctSubstrings()
		lcs, lcsLen := sam.LongestCommonSubstring(req.Other)

		wafHits := mgr.WAFScanner.ScanPayload(req.Text)

		mgr.mu.Lock()
		mgr.ScansTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ac_matches":          acMatches,
			"distinct_substrings": distinct,
			"lcs":                 lcs,
			"lcs_length":          lcsLen,
			"waf_threat_hits":     wafHits,
		})
	}))

	app.Router.Get("/_rawgo/automata/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.ScansTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":      "rawgo-automata",
			"scans_total": total,
		})
	}))

	return nil
}
