package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/lyndon"
)

// LyndonManager exposes Jean-Pierre Duval's O(N) Chen-Fox-Lyndon factorization,
// Kellogg Booth's O(N) minimal cyclic rotation, and Gusfield's Z-algorithm to RawGo MVC.
type LyndonManager struct {
	analyses          atomic.Uint64
	lastFactorCount   atomic.Int64
}

func (a *App) configureLyndonIntegration() error {
	m := &LyndonManager{}
	a.Lyndon = m

	a.Router.Post("/api/lyndon/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req lyndon.AnalyzeRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Text == "" && len(req.Patterns) == 0 {
			req = lyndon.BuildDeBruijnAndPlasmidLyndonBenchmark()
		}
		res, err := lyndon.Analyze(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.analyses.Add(1)
		m.lastFactorCount.Store(int64(len(res.Factors)))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/lyndon/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := lyndon.Analyze(lyndon.BuildDeBruijnAndPlasmidLyndonBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/lyndon",
			"analyses_served":                  m.analyses.Load(),
			"last_factor_count":                m.lastFactorCount.Load(),
			"chen_fox_lyndon_unique_verified":  err == nil && bench.ChenFoxLyndonUniqueVerified,
			"booth_duval_rotation_verified":    err == nil && bench.BoothDuvalRotationVerified,
			"z_array_exact_lcp_verified":       err == nil && bench.ZArrayExactLCPVerified,
		})
	}))
	return nil
}
