package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/quantum"
)

type groverRequest struct {
	NumQubits   int `json:"num_qubits"`
	TargetState int `json:"target_state"`
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/quantum/grover", func(w http.ResponseWriter, r *http.Request) {
		var req groverRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.NumQubits <= 0 {
			req.NumQubits = 5
		}
		grover, err := quantum.RunGroverSearch(req.NumQubits, req.TargetState)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		chsh := quantum.VerifyCHSHInequality()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"grover": grover,
			"chsh":   chsh,
		})
	})
	return mux
}

func main() {
	res, _ := quantum.RunGroverSearch(5, 23)
	chsh := quantum.VerifyCHSHInequality()
	fmt.Fprintf(os.Stdout, "Grover P(|23>)=%.4f CHSH S=%.4f\n", res.TargetProbability, chsh.CorrelatorS)
}
