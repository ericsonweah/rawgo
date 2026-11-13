package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/arnoldi"
)

func runSummary() (map[string]any, error) {
	res, err := arnoldi.Solve(arnoldi.BuildConvectionDiffusionGMRESBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                        "github.com/ericsonweah/rawgo/primitives/arnoldi",
		"dimension":                        res.Dimension,
		"total_iterations":                 res.TotalIterations,
		"relative_residual":                res.RelativeResidual,
		"orthonormality_defect_frob":       res.OrthonormalityDefectFrob,
		"arnoldi_relation_defect_frob":     res.ArnoldiRelationDefectFrob,
		"krylov_orthonormality_verified":   res.KrylovOrthonormalityVerified,
		"arnoldi_relation_verified":        res.ArnoldiRelationVerified,
		"givens_residual_identity_verified": res.GivensResidualIdentityVerified,
		"ritz_trace_invariant_verified":    res.RitzTraceInvariantVerified,
		"linear_system_converged_verified": res.LinearSystemConvergedVerified,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "arnoldi-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
