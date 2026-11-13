package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/tucker"
)

func runReport() (map[string]any, error) {
	a := []float64{1.0, 2.0, 3.0}
	b := []float64{0.5, 1.5, 2.5}
	c := []float64{2.0, -1.0, 4.0}
	T := make([][][]float64, 3)
	for i := 0; i < 3; i++ {
		T[i] = make([][]float64, 3)
		for j := 0; j < 3; j++ {
			T[i][j] = make([]float64, 3)
			for k := 0; k < 3; k++ {
				T[i][j][k] = a[i] * b[j] * c[k]
			}
		}
	}

	hosvd, err := tucker.DecomposeTuckerHOSVD(T, 1, 1, 1)
	if err != nil {
		return nil, err
	}
	cp, err := tucker.DecomposeCPALS(T, 1, 30)
	if err != nil {
		return nil, err
	}
	comp, err := tucker.CompleteMatrixSoftImpute(
		[][]float64{{1, 2, 3}, {2, 4, 6}, {3, 6, 0}},
		[][]bool{{true, true, true}, {true, true, true}, {true, true, false}},
		0.05, 60,
	)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"subsystem":   "tucker",
		"hosvd":       hosvd,
		"cp_als":      cp,
		"soft_impute": comp,
	}, nil
}

func main() {
	rep, err := runReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
