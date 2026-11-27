package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/sais"
)

func TestSAISShowcase(t *testing.T) {
	res, err := sais.BuildIndex(sais.BuildRepetitiveGenomicSAISBenchmark())
	if err != nil || !res.StrictLexicographicAndLCPVerified || !res.RMQLongestCommonExtensionVerified || res.RecursionDepth < 1 {
		t.Fatalf("sais showcase check failed: err=%v res=%+v", err, res)
	}
}
