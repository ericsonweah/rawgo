package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/grahamscan"
)

func runReport() (map[string]any, error) {
	spec := grahamscan.PresetGrahamScanSpec("", "standalone-showcase")
	report, err := grahamscan.CertifyGrahamScanHull(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "grahamscan",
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
