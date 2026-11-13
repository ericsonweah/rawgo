package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/ntt"
)

type ShowcaseSummary struct {
	CRTTransformLen   int    `json:"crt_transform_len"`
	ParsevalVerified  bool   `json:"parseval_verified"`
	DilithiumMode     string `json:"dilithium_mode"`
	DilithiumPsiRoot  int64  `json:"dilithium_psi_root"`
	CertificatesValid bool   `json:"certificates_valid"`
}

func BuildSummary() (ShowcaseSummary, error) {
	crtRes, err := ntt.ConvolveExactCRT(ntt.BuildExactLargeIntegerPolynomialCRTBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	dilRes, err := ntt.MultiplyNegacyclic(ntt.BuildDilithiumNegacyclic256Benchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	return ShowcaseSummary{
		CRTTransformLen:   crtRes.TransformLength,
		ParsevalVerified:  crtRes.ParsevalIdentityModP1,
		DilithiumMode:     dilRes.Mode,
		DilithiumPsiRoot:  dilRes.PsiRoot,
		CertificatesValid: crtRes.CertificateVerified && dilRes.CertificateVerified,
	}, nil
}

func main() {
	sum, err := BuildSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ntt-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sum)
}
