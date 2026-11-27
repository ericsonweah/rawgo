package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
)

func runReport() (map[string]any, error) {
	spec := edmondsbranching.PresetEdmondsBranchingSpec("", "standalone-showcase")
	report, err := edmondsbranching.CertifyEdmondsBranching(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "edmondsbranching",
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
