package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/datalog"
)

func runDemo() (map[string]any, error) {
	eng := datalog.NewEngine()
	err := eng.LoadProgram(`
		edge("svc-gateway", "svc-auth").
		edge("svc-auth", "svc-ledger").
		edge("svc-ledger", "db-primary").
		isolated("svc-legacy").

		depends_on(A, B) :- edge(A, B).
		depends_on(A, C) :- edge(A, B), depends_on(B, C).
		reachable_healthy(A, B) :- depends_on(A, B), not isolated(B).
	`)
	if err != nil {
		return nil, err
	}
	bindings, err := eng.Query(`reachable_healthy("svc-gateway", Target)`)
	if err != nil {
		return nil, err
	}
	deriv, _ := eng.Explain(`depends_on("svc-gateway", "db-primary")`)
	return map[string]any{
		"reachable_targets": bindings,
		"target_count":      len(bindings),
		"provenance":        deriv,
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "datalog-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
