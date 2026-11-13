package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/bch"
)

// BCHManager exposes Bose-Chaudhuri-Hocquenghem (BCH) Cyclic Algebraic Block Codes over GF(2^m)
// with Berlekamp-Massey Syndrome Decoding and Chien Root Search to RawGo MVC.
type BCHManager struct {
	solves         atomic.Uint64
	lastCorrectedT atomic.Int64
}

func (a *App) configureBCHIntegration() error {
	m := &BCHManager{}
	a.BCH = m

	a.Router.Post("/api/bch/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req bch.SolveRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.M == 0 || req.T == 0 {
			req = bch.BuildBCH15_7_2DoubleErrorBenchmark()
		}
		res, err := bch.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastCorrectedT.Store(int64(len(res.Decode.ChienErrorPositions)))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/bch/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := bch.Solve(bch.BuildBCH15_7_2DoubleErrorBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                             "github.com/ericsonweah/rawgo/primitives/bch",
			"solves_served":                         m.solves.Load(),
			"last_corrected_errors":                 m.lastCorrectedT.Load(),
			"generator_roots_zero_verified":         err == nil && bench.GeneratorRootsZeroVerified,
			"systematic_codeword_divisible":         err == nil && bench.SystematicCodewordDivisibleVerified,
			"berlekamp_massey_degree_verified":      err == nil && bench.BerlekampMasseyDegreeBoundVerified,
			"chien_root_count_matches_locator":      err == nil && bench.ChienRootCountMatchesLocatorVerified,
			"all_up_to_t_errors_corrected_verified": err == nil && bench.AllUpToTErrorsCorrectedVerified,
		})
	}))
	return nil
}
