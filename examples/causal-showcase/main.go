package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/causal"
)

type backdoorRequest struct {
	Records []causal.DiscreteRecord `json:"records"`
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/causal/backdoor", func(w http.ResponseWriter, r *http.Request) {
		var req backdoorRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Records) == 0 {
			for i := 0; i < 40; i++ {
				req.Records = append(req.Records, causal.DiscreteRecord{Stratum: "mild", Treatment: 0, Outcome: 0.70})
			}
			for i := 0; i < 10; i++ {
				req.Records = append(req.Records, causal.DiscreteRecord{Stratum: "mild", Treatment: 1, Outcome: 0.90})
			}
			for i := 0; i < 10; i++ {
				req.Records = append(req.Records, causal.DiscreteRecord{Stratum: "severe", Treatment: 0, Outcome: 0.20})
			}
			for i := 0; i < 40; i++ {
				req.Records = append(req.Records, causal.DiscreteRecord{Stratum: "severe", Treatment: 1, Outcome: 0.40})
			}
		}
		res, err := causal.EstimateBackdoorATE(req.Records)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})
	return mux
}

func main() {
	dag := causal.NewCausalDAG()
	dag.AddEdge("Z", "T")
	dag.AddEdge("Z", "Y")
	dag.AddEdge("T", "Y")
	fmt.Fprintf(os.Stdout, "Backdoor {Z} valid: %v\n", dag.VerifyBackdoorCriterion("T", "Y", []string{"Z"}))
}
