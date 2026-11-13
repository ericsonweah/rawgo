package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/provenance"
)

func runReport() (map[string]any, error) {
	base := []provenance.BaseFact{
		{Predicate: "has_role", Args: []string{"alice", "eng"}, Token: "r_alice_eng"},
		{Predicate: "has_role", Args: []string{"alice", "sre"}, Token: "r_alice_sre"},
		{Predicate: "role_perm", Args: []string{"eng", "deploy"}, Token: "p_eng_deploy"},
		{Predicate: "role_perm", Args: []string{"sre", "deploy"}, Token: "p_sre_deploy"},
		{Predicate: "suspended", Args: []string{"bob"}, Token: "s_bob"},
	}

	rules := []provenance.Rule{
		{
			ID:   "r_can_act",
			Head: provenance.Atom{Predicate: "can_execute", Args: []string{"?U", "?Act"}},
			Body: []provenance.Literal{
				{Predicate: "has_role", Args: []string{"?U", "?R"}, Negated: false},
				{Predicate: "role_perm", Args: []string{"?R", "?Act"}, Negated: false},
				{Predicate: "suspended", Args: []string{"?U"}, Negated: true},
			},
		},
	}

	evalRes, err := provenance.EvaluateStratifiedWithProvenance(base, rules)
	if err != nil {
		return nil, err
	}

	cfRes := provenance.EvaluateCounterfactualDeletion(evalRes, []string{"r_alice_eng"})

	return map[string]any{
		"subsystem":      "provenance",
		"evaluation":     evalRes,
		"counterfactual": cfRes,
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
