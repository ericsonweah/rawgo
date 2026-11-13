package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/pareto"
)

type sortRequest struct {
	Candidates []pareto.Candidate `json:"candidates"`
	RefPoint   [2]float64         `json:"ref_point"`
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/pareto/sort", func(w http.ResponseWriter, r *http.Request) {
		var req sortRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fronts, err := pareto.FastNonDominatedSort(req.Candidates)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var rank0 []pareto.Candidate
		for _, idx := range fronts[0] {
			rank0 = append(rank0, req.Candidates[idx])
		}
		hv := pareto.Hypervolume2D(rank0, req.RefPoint)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"num_fronts":    len(fronts),
			"rank0_count":   len(rank0),
			"hypervolume2d": hv,
			"candidates":    req.Candidates,
		})
	})
	return mux
}

func main() {
	pop := []pareto.Candidate{
		{ID: "A", Objectives: []float64{1.0, 4.0}},
		{ID: "B", Objectives: []float64{2.0, 2.0}},
		{ID: "C", Objectives: []float64{4.0, 1.0}},
		{ID: "D", Objectives: []float64{3.0, 3.0}},
	}
	fronts, _ := pareto.FastNonDominatedSort(pop)
	fmt.Fprintf(os.Stdout, "Fronts=%d Rank0=%d\n", len(fronts), len(fronts[0]))
}
