package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/tda"
)

type analyzeRequest struct {
	Points    [][]float64 `json:"points"`
	MaxRadius float64     `json:"max_radius"`
	Scale     float64     `json:"scale"`
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/tda/homology", func(w http.ResponseWriter, r *http.Request) {
		var req analyzeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.MaxRadius <= 0 {
			req.MaxRadius = 1.8
		}
		if req.Scale <= 0 {
			req.Scale = 0.75
		}
		summary, err := tda.ComputePersistentHomology(req.Points, 1, req.MaxRadius)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		betti := tda.BettiNumbersAtScale(summary.Intervals, req.Scale, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"num_simplices":   summary.NumSimplices,
			"max_h1_lifetime": summary.MaxH1Lifetime,
			"entropy_h0":      summary.EntropyH0,
			"entropy_h1":      summary.EntropyH1,
			"betti":           betti,
		})
	})
	return mux
}

func main() {
	circle := make([][]float64, 12)
	for i := 0; i < 12; i++ {
		theta := 2.0 * math.Pi * float64(i) / 12.0
		circle[i] = []float64{math.Cos(theta), math.Sin(theta)}
	}
	summary, _ := tda.ComputePersistentHomology(circle, 1, 1.8)
	fmt.Fprintf(os.Stdout, "TDA H1 MaxLifetime=%.4f Simplices=%d\n", summary.MaxH1Lifetime, summary.NumSimplices)
}
