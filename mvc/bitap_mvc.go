package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/bitap"
)

// BitapManager exposes Wu-Manber Shift-And k-Edit and Gene Myers Bit-Vector Levenshtein
// approximate string matching engines to RawGo MVC.
type BitapManager struct {
	searches atomic.Uint64
	lastHits atomic.Int64
}

func (a *App) configureBitapIntegration() error {
	m := &BitapManager{}
	a.Bitap = m

	a.Router.Post("/api/bitap/search", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req bitap.SearchRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Pattern == "" && req.Text == "" {
			req = bitap.BuildCRISPROffTargetGuideBitapBenchmark()
		}
		res, err := bitap.Search(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.searches.Add(1)
		m.lastHits.Store(int64(len(res.Hits)))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/bitap/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := bitap.Search(bitap.BuildCRISPROffTargetGuideBitapBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                    "github.com/ericsonweah/rawgo/primitives/bitap",
			"searches_served":              m.searches.Load(),
			"last_hits_found":              m.lastHits.Load(),
			"bitap_matches_myers_verified": err == nil && bench.BitapMatchesMyersVerified,
			"wagner_fischer_verified":      err == nil && bench.WagnerFischerExactVerified,
		})
	}))
	return nil
}
