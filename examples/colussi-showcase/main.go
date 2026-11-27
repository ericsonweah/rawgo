package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/colussi"
)

func runReport() (map[string]any, error) {
	spec := colussi.PresetColussiSpec("", "standalone-showcase")
	report, err := colussi.CertifyColussi(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "colussi",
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
