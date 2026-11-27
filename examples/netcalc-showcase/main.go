package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/netcalc"
)

func newNetCalcShowcaseMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"primitive": "github.com/ericsonweah/rawgo/primitives/netcalc",
		})
	})
	mux.HandleFunc("/pboo", func(w http.ResponseWriter, r *http.Request) {
		cmp, _ := netcalc.ComparePayBurstsOnlyOnce(
			netcalc.ArrivalCurve{BurstSigma: 64_000, RateRho: 1_000_000},
			[]netcalc.ServiceCurve{
				{RateR: 10_000_000, LatencyT: 0.001},
				{RateR: 10_000_000, LatencyT: 0.001},
				{RateR: 10_000_000, LatencyT: 0.001},
			},
		)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cmp)
	})
	return mux
}

func main() {
	cmp, _ := netcalc.ComparePayBurstsOnlyOnce(
		netcalc.ArrivalCurve{BurstSigma: 64_000, RateRho: 1_000_000},
		[]netcalc.ServiceCurve{
			{RateR: 10_000_000, LatencyT: 0.001},
			{RateR: 10_000_000, LatencyT: 0.001},
			{RateR: 10_000_000, LatencyT: 0.001},
		},
	)
	fmt.Printf("netcalc-showcase: PBOO=%.4fs HopByHop=%.4fs reduction=%.1f%%\n",
		cmp.PBOOEndToEndDelay, cmp.HopByHopDelaySec, cmp.DelayReductionPct)
}
