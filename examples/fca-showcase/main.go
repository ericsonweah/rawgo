package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/fca"
)

func runReport() (map[string]any, error) {
	ctx := &fca.FormalContext{
		Objects:    []string{"svc-api", "svc-worker", "svc-db", "svc-admin"},
		Attributes: []string{"tls", "jwt", "audit", "root"},
		Incidence: [][]bool{
			{true, true, false, false},
			{true, false, false, false},
			{true, false, true, false},
			{true, true, true, true},
		},
	}
	lat, err := fca.ComputeConceptLattice(ctx)
	if err != nil {
		return nil, err
	}
	closedRoot := fca.CloseUnderImplications([]string{"root"}, lat.Implications)
	return map[string]any{
		"subsystem":   "fca",
		"lattice":     lat,
		"closed_root": closedRoot,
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
