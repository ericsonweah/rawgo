package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/aho"
)

// AhoManager exposes Aho-Corasick multi-pattern scanning and redaction endpoints in MVC.
type AhoManager struct {
	app         *App
	mu          sync.RWMutex
	scans       int
	lastMatches int
}

func (a *App) configureAhoIntegration() error {
	a.Aho = NewAhoManager(a)
	a.Aho.MountAho()
	return nil
}

// NewAhoManager creates a new AhoManager attached to the MVC application.
func NewAhoManager(app *App) *AhoManager {
	return &AhoManager{app: app}
}

// MountAho registers the MVC routes for Aho-Corasick multi-pattern string matching.
func (m *AhoManager) MountAho() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/aho/scan", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req aho.ScanRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := aho.ScanMultiPattern(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.scans++
		m.lastMatches = res.TotalMatches
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/aho/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":    "aho",
			"status":       "ready",
			"scans":        m.scans,
			"last_matches": m.lastMatches,
		})
	}))
}
