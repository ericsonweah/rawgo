package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/wynnrho"
)

func runReport() (map[string]any, error) {
	spec := wynnrho.PresetWynnRhoSpec("", "standalone-showcase")
	report, err := wynnrho.SolveWynnRho(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "wynnrho",
		"report":    report,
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
