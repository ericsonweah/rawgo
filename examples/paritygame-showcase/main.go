package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/paritygame"
)

func runReport() (map[string]any, error) {
	spec := paritygame.PresetParityGameSpec("", "standalone-showcase")
	report, err := paritygame.SynthesizeParityController(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "paritygame",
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
