package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg"
)

func runReport() (map[string]any, error) {
	spec := karpmillerrosenberg.PresetKarpMillerRosenbergSpec("", "standalone-showcase")
	report, err := karpmillerrosenberg.ScanKarpMillerRosenberg(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "karpmillerrosenberg",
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
