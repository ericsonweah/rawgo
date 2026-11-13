package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/copula"
)

func main() {
	latencies := []float64{11, 13, 15, 16, 19, 22, 26, 30, 39, 48, 95, 180}
	errorRates := []float64{0.1, 0.12, 0.15, 0.14, 0.18, 0.22, 0.27, 0.33, 0.45, 0.60, 1.8, 4.5}

	rep, err := copula.FitArchimedeanAndGaussianCopulas(latencies, errorRates, 0.95)
	if err != nil {
		fmt.Fprintf(os.Stderr, "copula error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
