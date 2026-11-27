package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/romberg"
)

func runReport() (map[string]any, error) {
	spec := romberg.PresetRombergSpec("", "standalone-showcase")
	report, err := romberg.SolveRombergTariff(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "romberg",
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
