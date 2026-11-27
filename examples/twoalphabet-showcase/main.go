package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
)

func runReport() (map[string]any, error) {
	spec := twoalphabet.PresetTwoAlphabetSpec("", "standalone-showcase")
	report, err := twoalphabet.CertifyTwoAlphabet(spec)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "twoalphabet",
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
