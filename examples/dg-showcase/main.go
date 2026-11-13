package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dg"
)

func NewHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		conv, err1 := dg.BuildSmoothAdvectionHighOrderDGBenchmark()
		shock, err2 := dg.BuildBurgersShockTVBDGBenchmark()
		if err1 != nil || err2 != nil {
			http.Error(w, "dg benchmark failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":               "ok",
			"empirical_order_l2":   conv.EmpiricalOrderL2,
			"fine_l2_error":        conv.FineResult.L2Error,
			"burgers_mass_drift":   shock.MassDriftAbs,
			"high_order_verified":  conv.HighOrderVerified && conv.OperatorsExactVerified,
			"shock_tvb_verified":   shock.ConservationVerified && shock.MaximumPrincipleVerified,
		})
	})
	return mux
}

func main() {
	addr := ":8194"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("dg-showcase listening on %s\n", addr)
	_ = http.ListenAndServe(addr, NewHandler())
}
