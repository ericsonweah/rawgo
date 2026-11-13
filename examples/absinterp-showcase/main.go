package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
)

func newAbsInterpShowcaseMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"primitive": "github.com/ericsonweah/rawgo/primitives/absinterp",
		})
	})
	mux.HandleFunc("/verify", func(w http.ResponseWriter, r *http.Request) {
		report := absinterp.AnalyzeLoopFixpoint(absinterp.LoopAnalysisSpec{
			IndexVar:       "i",
			InitLow:        0,
			InitHigh:       0,
			GuardUpperExcl: 64,
			StepLow:        1,
			StepHigh:       1,
			AuxVars: map[string]absinterp.AffineTransfer{
				"offset_idx": {InitLow: 8, InitHigh: 8, Scale: 1, Offset: 8},
			},
			ArrayLengths:  map[string]int64{"packet_buf": 72},
			AccessOffsets: map[string]int64{"packet_buf": 8},
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	})
	return mux
}

func main() {
	report := absinterp.AnalyzeLoopFixpoint(absinterp.LoopAnalysisSpec{
		IndexVar:       "i",
		InitLow:        0,
		InitHigh:       0,
		GuardUpperExcl: 64,
		StepLow:        1,
		StepHigh:       1,
		ArrayLengths:   map[string]int64{"packet_buf": 72},
		AccessOffsets:  map[string]int64{"packet_buf": 8},
	})
	fmt.Printf("absinterp-showcase: safe=%v body_i=%s\n", report.ArrayBoundsSafe, report.LoopBodyInvariant["i"].String())
}
