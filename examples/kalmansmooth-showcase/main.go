package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
)

func main() {
	obs := []float64{0.2, 2.1, 3.9, 6.2, 7.8, 10.1, 12.2, 13.9}
	rts, err := kalmansmooth.RunRTSSmoother2D(obs, 1.0, 0.05, 0.40)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kalmansmooth error: %v\n", err)
		os.Exit(1)
	}
	ukf := kalmansmooth.UKFScalarNonlinearStep(1.0, 0.25, 0.05, 0.10, 0.2, 0.1, 1.45)

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"rts": rts,
		"ukf": ukf,
	})
}
