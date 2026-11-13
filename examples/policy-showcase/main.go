package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/policy"
)

func runPolicyShowcase() (policy.DecisionResult, error) {
	eng := policy.NewEngine()
	bundle := policy.SignBundle(policy.Bundle{
		ID:      "showcase-policy",
		Version: "1.0.0",
		Source: `
			role("user:ada", "admin").
			allow(Subj, Action, Res) :- request(Subj, Action, Res), role(Subj, "admin"), not quarantined(Subj).
		`,
	}, []byte("showcase-secret"))
	if err := eng.VerifyAndLoadBundle(bundle, []byte("showcase-secret")); err != nil {
		return policy.DecisionResult{}, err
	}
	return eng.Evaluate(policy.DecisionRequest{
		Subject:  "user:ada",
		Action:   "write",
		Resource: "ledger:main",
	})
}

func main() {
	res, err := runPolicyShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Policy showcase ok: allowed=%v explanations=%d\n", res.Allowed, len(res.Explanations))
}
