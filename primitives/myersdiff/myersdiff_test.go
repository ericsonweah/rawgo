package myersdiff

import (
	"math/rand"
	"testing"
)

func TestMyersLinearSpacePatienceAndUnifiedPatchRoundtrip(t *testing.T) {
	req := BuildSourceRefactoringDiffBenchmark()
	res, err := Diff(req)
	if err != nil {
		t.Fatalf("Diff(myers_linear) failed: %v", err)
	}
	if !res.SESIdentity2LPlusDEqualsNMVerified || !res.MinimalEditDistanceVerified ||
		!res.LosslessBidirectionalPatchVerified || !res.UnifiedDiffRoundtripVerified {
		t.Fatalf("expected all 4 Myers diff certificates true, got %+v", res)
	}

	req.Algorithm = "patience"
	patRes, err := Diff(req)
	if err != nil {
		t.Fatalf("Diff(patience) failed: %v", err)
	}
	if patRes.PatienceAnchorsUsed == 0 || !patRes.LosslessBidirectionalPatchVerified || !patRes.UnifiedDiffRoundtripVerified {
		t.Fatalf("expected Patience anchors and lossless patch roundtrip, got %+v", patRes)
	}
}

func TestMyersLinearSpaceMatchesExactSESAcrossRandomInputs(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	vocab := []string{"alpha", "beta", "gamma", "delta", "{", "}"}
	for trial := 0; trial < 120; trial++ {
		n := rng.Intn(18)
		m := rng.Intn(18)
		a := make([]string, n)
		b := make([]string, m)
		for i := range a {
			a[i] = vocab[rng.Intn(len(vocab))]
		}
		for j := range b {
			b[j] = vocab[rng.Intn(len(vocab))]
		}
		res, err := Diff(DiffRequest{OldLines: a, NewLines: b, Algorithm: "myers_linear"})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !res.SESIdentity2LPlusDEqualsNMVerified || !res.MinimalEditDistanceVerified ||
			!res.LosslessBidirectionalPatchVerified || !res.UnifiedDiffRoundtripVerified {
			t.Fatalf("trial %d invariant failure: %+v (a=%v, b=%v)", trial, res, a, b)
		}
	}
}
