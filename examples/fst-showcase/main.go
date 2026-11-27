package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/fst"
)

func NewHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		mfst, err1 := fst.BuildLexiconMAFSTBenchmark()
		tropComp, tropPath, err2 := fst.BuildSpellCorrectionWFSTBenchmark(fst.TropicalSemiring)
		logComp, _, err3 := fst.BuildSpellCorrectionWFSTBenchmark(fst.LogSemiring)
		if err1 != nil || err2 != nil || err3 != nil {
			http.Error(w, "fst benchmark failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":                    "ok",
			"mafst_states":              len(mfst.States),
			"mafst_compression_ratio":   mfst.StateCompressionRatio,
			"mafst_minimal_verified":    mfst.MyhillNerodeMinimalVerified && mfst.ExactBijectionVerified,
			"wfst_tropical_best_weight": tropPath.BestPathWeight,
			"wfst_composition_verified": tropComp.CompositionExactVerified && logComp.CompositionExactVerified,
		})
	})
	return mux
}

func main() {
	addr := ":8193"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("fst-showcase listening on %s\n", addr)
	_ = http.ListenAndServe(addr, NewHandler())
}
