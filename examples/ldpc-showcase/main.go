package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/ldpc"
)

func buildSummary() (map[string]any, error) {
	res, err := ldpc.Decode(ldpc.BuildGirth6GallagerLDPCBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                        "github.com/ericsonweah/rawgo/primitives/ldpc",
		"code_length_n":                    res.CodeLengthN,
		"dimension_k":                      res.DimensionK,
		"tanner_girth":                     res.TannerGirth,
		"initial_bit_errors":               res.InitialBitErrors,
		"final_bit_errors":                 res.FinalBitErrors,
		"iterations_executed":              res.IterationsExecuted,
		"generator_orthogonality_verified": res.GeneratorOrthogonalityVerified,
		"zero_syndrome_verified":           res.ZeroSyndromeVerified,
		"ml_coset_agreement_verified":      res.MLCosetAgreementVerified,
	}, nil
}

func main() {
	out, err := buildSummary()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
