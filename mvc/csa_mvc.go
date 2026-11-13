package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/csa"
)

// CSAManager integrates the standalone github.com/ericsonweah/rawgo/primitives/csa Compressed Suffix Array,
// Grossi-Vitter Psi function, Kasai O(N) LCP, and Maximal Exact Match (MEM) Aligner into RawGo MVC.
type CSAManager struct {
	app          *App
	queriesCount atomic.Uint64
}

func (a *App) configureCSAIntegration() error {
	a.CSA = newCSAManager(a)
	return nil
}

func newCSAManager(app *App) *CSAManager {
	m := &CSAManager{app: app}
	m.registerRoutes()
	return m
}

// AlignAndQuery builds a CompressedSuffixArray and returns pattern hits, LRS, and MEMs.
func (m *CSAManager) AlignAndQuery(reference, query string, minLen int) ([]int, string, int, []csa.MaximalExactMatch) {
	idx := csa.BuildCSA([]byte(reference), 4)
	hits := idx.SearchPattern([]byte(query))
	lrs, lrsLen := idx.LongestRepeatedSubstring()
	mems := idx.FindMaximalExactMatches([]byte(query), minLen)
	m.queriesCount.Add(1)
	return hits, lrs, lrsLen, mems
}

func (m *CSAManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/csa/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, lrs, lrsLen, mems := m.AlignAndQuery("banana_bandana_bananas", "bandana", 4)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":     "github.com/ericsonweah/rawgo/primitives/csa",
			"status":        "ready",
			"queries_count": m.queriesCount.Load(),
			"sample_lrs":    lrs,
			"lrs_len":       lrsLen,
			"sample_mems":   len(mems),
		})
	}))

	m.app.Router.Post("/api/csa/align", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Reference string `json:"reference"`
			Query     string `json:"query"`
			MinLen    int    `json:"min_len"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.MinLen <= 0 {
			req.MinLen = 4
		}
		hits, lrs, lrsLen, mems := m.AlignAndQuery(req.Reference, req.Query, req.MinLen)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hits":    hits,
			"lrs":     lrs,
			"lrs_len": lrsLen,
			"mems":    mems,
		})
	}))
}
