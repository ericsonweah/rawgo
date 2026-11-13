package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/ukkonen"
)

// UkkonenManager exposes Ukkonen O(N) online Suffix Tree queries, Generalized Suffix Tree
// multi-document LCS, and Rubinchik-Shur Palindromic Tree (Eertree) endpoints in MVC.
type UkkonenManager struct {
	app            *App
	mu             sync.RWMutex
	queriesRun     int
	lastDistinct   int
}

func (a *App) configureUkkonenIntegration() error {
	a.Ukkonen = NewUkkonenManager(a)
	a.Ukkonen.MountUkkonen()
	return nil
}

// NewUkkonenManager creates a new UkkonenManager attached to the MVC application.
func NewUkkonenManager(app *App) *UkkonenManager {
	return &UkkonenManager{app: app}
}

// MountUkkonen registers the MVC routes for Ukkonen Suffix Tree and Eertree analysis.
func (m *UkkonenManager) MountUkkonen() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/ukkonen/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text      string   `json:"text"`
			Pattern   string   `json:"pattern"`
			Documents []string `json:"documents,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		st, err := ukkonen.BuildUkkonenSuffixTree(req.Text)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		eer, err := ukkonen.BuildEertree(req.Text)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var lcs string
		if len(req.Documents) > 0 {
			lcs, _ = ukkonen.GeneralizedLongestCommonSubstring(req.Documents)
		}
		distinct := st.CountDistinctSubstrings()

		m.mu.Lock()
		m.queriesRun++
		m.lastDistinct = distinct
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"pattern_occs":        st.SearchPattern(req.Pattern),
			"longest_repeated":    st.LongestRepeatedSubstring(),
			"distinct_substrings": distinct,
			"generalized_lcs":     lcs,
			"eertree":             eer,
		})
	}))

	m.app.Router.Get("/_rawgo/ukkonen/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":     "ukkonen",
			"status":        "ready",
			"queries_run":   m.queriesRun,
			"last_distinct": m.lastDistinct,
		})
	}))
}
