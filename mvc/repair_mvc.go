package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/repair"
)

// RePairManager exposes Larsson-Moffat Re-Pair Straight-Line Grammar (SLG) compression,
// O(log|S| + depth + l) compressed random-access slicing, and grammar-space pattern counting to RawGo MVC.
type RePairManager struct {
	analyses  atomic.Uint64
	lastRules atomic.Int64
}

func (a *App) configureRePairIntegration() error {
	m := &RePairManager{}
	a.RePair = m

	a.Router.Post("/api/repair/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req repair.AnalyzeRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Text == "" {
			req = repair.BuildFibonacciAndThueMorseGrammarBenchmark()
		}
		res, err := repair.Analyze(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.analyses.Add(1)
		m.lastRules.Store(int64(res.NumRules))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/repair/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := repair.Analyze(repair.BuildFibonacciAndThueMorseGrammarBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                           "github.com/ericsonweah/rawgo/primitives/repair",
			"analyses_served":                     m.analyses.Load(),
			"last_rules_generated":                m.lastRules.Load(),
			"lossless_round_trip_verified":        err == nil && bench.LosslessRoundTripVerified,
			"digram_uniqueness_verified":          err == nil && bench.DigramUniquenessVerified,
			"random_access_slices_exact_verified": err == nil && bench.RandomAccessSlicesExactVerified,
			"grammar_pattern_count_verified":      err == nil && bench.GrammarPatternCountVerified,
		})
	}))
	return nil
}
