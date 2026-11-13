package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/kolmogorov"
)

func TestKolmogorovShowcase(t *testing.T) {
	a := []byte("rawgo_zero_dependency_engine_rawgo_zero_dependency_engine")
	lz, err := kolmogorov.ComputeLZ76Complexity(a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if lz.PhraseCount <= 0 || lz.NormalizedComplexity <= 0 {
		t.Fatalf("unexpected LZ76 complexity: %+v", lz)
	}
}
