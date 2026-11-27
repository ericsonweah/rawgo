package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/dlx"
)

type ShowcaseSummary struct {
	KnuthUniqueCover []string `json:"knuth_unique_cover"`
	Queens8Solutions int      `json:"queens_8_solutions"`
	ShidokuUnique    bool     `json:"shidoku_unique"`
	CertificatesOK   bool     `json:"certificates_ok"`
}

func BuildSummary() (ShowcaseSummary, error) {
	kRes, err := dlx.Solve(dlx.BuildKnuthExactCover6x7Benchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	qRes, err := dlx.Solve(dlx.BuildNQueens8AlgorithmCBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	sRes, err := dlx.Solve(dlx.BuildSudoku4x4ShidokuExactCoverBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	var cover []string
	if len(kRes.Solutions) > 0 {
		cover = kRes.Solutions[0].OptionIDs
	}
	return ShowcaseSummary{
		KnuthUniqueCover: cover,
		Queens8Solutions: qRes.SolutionCount,
		ShidokuUnique:    sRes.UniqueSolution,
		CertificatesOK:   kRes.CertificateVerified && qRes.CertificateVerified && sRes.CertificateVerified,
	}, nil
}

func main() {
	sum, err := BuildSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dlx-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sum)
}
