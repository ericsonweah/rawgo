package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/polar"
)

// PolarManager exposes Erdal Arikan's channel-polarizing codes and Tal-Vardy
// CRC-Aided Successive-Cancellation List (CA-SCL) decoding to RawGo MVC.
type PolarManager struct {
	runs        atomic.Uint64
	lastPMBits  atomic.Uint64
}

func (a *App) configurePolarIntegration() error {
	m := &PolarManager{}
	a.Polar = m

	a.Router.Post("/api/polar/decode", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req polar.CodeSpec
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.N == 0 {
			req = polar.Build5GControlChannelCASCLBenchmark()
		}
		res, err := polar.Run(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastPMBits.Store(math.Float64bits(res.CASCLPathMetric))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/polar/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := polar.Run(polar.Build5GControlChannelCASCLBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/polar",
			"runs_served":                      m.runs.Load(),
			"last_cascl_path_metric":           math.Float64frombits(m.lastPMBits.Load()),
			"polarization_and_ml_verified":     err == nil && bench.PolarizationConservationVerified && bench.MatchesMaximumLikelihoodVerified,
			"cascl_beats_greedy_sc_verified":   err == nil && !bench.SCDecodedOK && bench.CASCLDecodedOK,
		})
	}))
	return nil
}
