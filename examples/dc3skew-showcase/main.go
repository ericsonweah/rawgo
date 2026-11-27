package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dc3skew"
)

func runReport() (map[string]any, error) {
	spec := dc3skew.PresetDC3SkewSpec("", "standalone-showcase")
	report, err := dc3skew.ScanDC3Skew(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "dc3skew",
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
