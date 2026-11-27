package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/merkle"
)

func runReport() (map[string]any, error) {
	eng, err := merkle.NewTransparencyGossipEngine("rawgo.transparency/v1")
	if err != nil { return nil, err }
	if _, _, _, err := eng.AppendRecord("release.stage", "rel_1", []byte("manifest-v1")); err != nil { return nil, err }
	views, err := eng.BuildRegionalGossipViews(false, nil)
	if err != nil { return nil, err }
	report, err := eng.AuditWitnessGossip(views, 2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "merkle",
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
