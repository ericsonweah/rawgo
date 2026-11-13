package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/sais"
)

// SAISManager exposes Nong-Zhang-Chan O(N) Suffix Array by Induced Sorting (SA-IS),
// Kasai O(N) LCP, and O(1) RMQ Longest-Common-Extension indexing to RawGo MVC.
type SAISManager struct {
	indexes         atomic.Uint64
	lastDistinctSub atomic.Int64
}

func (a *App) configureSAISIntegration() error {
	m := &SAISManager{}
	a.SAIS = m

	a.Router.Post("/api/sais/index", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sais.IndexRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Text == "" && len(req.Payload) == 0 {
			req = sais.BuildRepetitiveGenomicSAISBenchmark()
		}
		res, err := sais.BuildIndex(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.indexes.Add(1)
		m.lastDistinctSub.Store(res.DistinctSubstrings)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/sais/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := sais.BuildIndex(sais.BuildRepetitiveGenomicSAISBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/sais",
			"indexes_served":             m.indexes.Load(),
			"last_distinct_substrings":   m.lastDistinctSub.Load(),
			"lexicographic_lcp_verified": err == nil && bench.StrictLexicographicAndLCPVerified,
			"rmq_lce_verified":           err == nil && bench.RMQLongestCommonExtensionVerified,
		})
	}))
	return nil
}
