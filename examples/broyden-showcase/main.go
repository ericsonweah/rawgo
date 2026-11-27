package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/broyden"
)

type ShowcaseSummary struct {
	GoodBroydenResidual  float64 `json:"good_broyden_residual"`
	GoodBroydenIters     int     `json:"good_broyden_iters"`
	AndersonResidual     float64 `json:"anderson_residual"`
	AndersonIters        int     `json:"anderson_iters"`
	SecantAndCertsPassed bool    `json:"secant_and_certs_passed"`
}

func BuildSummary() (ShowcaseSummary, error) {
	bRes, err := broyden.SolveNonlinearSystem(broyden.BuildBroydenTridiagonalNonlinearBenchmark(12))
	if err != nil {
		return ShowcaseSummary{}, err
	}
	aRes, err := broyden.SolveAndersonFixedPoint(broyden.BuildChandrasekharRadiativeHFunctionAndersonBenchmark(16, 0.9))
	if err != nil {
		return ShowcaseSummary{}, err
	}
	return ShowcaseSummary{
		GoodBroydenResidual:  bRes.FinalResidualNorm,
		GoodBroydenIters:     bRes.Iterations,
		AndersonResidual:     aRes.FinalResidualNorm,
		AndersonIters:        aRes.Iterations,
		SecantAndCertsPassed: bRes.InverseSecantVerified && bRes.CertificateVerified && aRes.CertificateVerified,
	}, nil
}

func main() {
	sum, err := BuildSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "broyden-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sum)
}
