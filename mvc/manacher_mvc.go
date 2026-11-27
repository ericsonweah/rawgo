package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/manacher"
)

// ManacherManager exposes Glenn K. Manacher's O(N) center radii, the Rubinchik-Shur Eertree
// palindromic automaton, and O(N log N) series-link minimum palindrome partitioning to RawGo MVC.
type ManacherManager struct {
	analyses           atomic.Uint64
	lastDistinctCount  atomic.Int64
}

func (a *App) configureManacherIntegration() error {
	m := &ManacherManager{}
	a.Manacher = m

	a.Router.Post("/api/manacher/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req manacher.AnalyzeRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Text == "" && len(req.Queries) == 0 {
			req = manacher.BuildCRISPRInvertedRepeatPalindromeBenchmark()
		}
		res, err := manacher.Analyze(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.analyses.Add(1)
		m.lastDistinctCount.Store(int64(res.NumDistinctPalindromes))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/manacher/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := manacher.Analyze(manacher.BuildCRISPRInvertedRepeatPalindromeBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/manacher",
			"analyses_served":                  m.analyses.Load(),
			"last_distinct_palindromes":        m.lastDistinctCount.Load(),
			"eertree_multiplicity_verified":    err == nil && bench.EertreeMultiplicitySumVerified,
			"min_partition_exact_verified":     err == nil && bench.MinPartitionExactVerified,
		})
	}))
	return nil
}
