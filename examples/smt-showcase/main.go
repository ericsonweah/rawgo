package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/smt"
)

type ShowcaseSummary struct {
	NelsonOppenUnsat  bool             `json:"nelson_oppen_unsat"`
	EUFLemmasLearned  int              `json:"euf_lemmas_learned"`
	JobShopSatisfied  bool             `json:"job_shop_satisfied"`
	JobShopSchedule   map[string]int64 `json:"job_shop_schedule"`
	CertificatesValid bool             `json:"certificates_valid"`
}

func BuildSummary() (ShowcaseSummary, error) {
	eufRes, err := smt.Solve(smt.BuildNelsonOppenF3F5EUFUnsatBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	idlRes, err := smt.Solve(smt.BuildJobShopDisjunctiveIDLSatBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	return ShowcaseSummary{
		NelsonOppenUnsat:  !eufRes.Satisfiable,
		EUFLemmasLearned:  eufRes.TheoryLemmasLearned,
		JobShopSatisfied:  idlRes.Satisfiable,
		JobShopSchedule:   idlRes.IntModel,
		CertificatesValid: eufRes.CertificateVerified && idlRes.CertificateVerified,
	}, nil
}

func main() {
	sum, err := BuildSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "smt-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sum)
}
