package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sdp"
)

func NewHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		c5Req := sdp.BuildPentagonC5MaxCutBenchmark()
		c5Cut, err1 := sdp.SolveMaxCutGoemansWilliamson(c5Req)
		c5Theta, err2 := sdp.ComputeLovaszTheta(5, [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 4}, {4, 0}})
		petCut, err3 := sdp.SolveMaxCutGoemansWilliamson(sdp.BuildPetersenMaxCutBenchmark())
		if err1 != nil || err2 != nil || err3 != nil {
			http.Error(w, "sdp benchmark failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":               "ok",
			"c5_sdp_bound":         c5Cut.SDPRelaxationBound,
			"c5_rounded_cut":       c5Cut.RoundedCutValue,
			"c5_lovasz_theta":      c5Theta.Theta,
			"petersen_rounded_cut": petCut.RoundedCutValue,
			"psd_and_gap_verified": c5Cut.SDPResult.PSDConeVerified && c5Cut.SDPResult.ZeroDualityGapVerified && petCut.GWBoundVerified,
		})
	})
	return mux
}

func main() {
	addr := ":8192"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("sdp-showcase listening on %s\n", addr)
	_ = http.ListenAndServe(addr, NewHandler())
}
