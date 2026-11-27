package ipa

import (
	"math/big"
	"testing"
)

func TestPedersenVectorCommitmentBulletproofsIPAAndRangeProof(t *testing.T) {
	params, err := DefaultIPAParams(8)
	if err != nil {
		t.Fatalf("DefaultIPAParams failed: %v", err)
	}

	a := []int64{3, 1, 4, 1, 5, 9, 2, 6}
	b := []int64{2, 7, 1, 8, 2, 8, 1, 8}
	// Expected inner product: 3*2 + 1*7 + 4*1 + 1*8 + 5*2 + 9*8 + 2*1 + 6*8 = 6 + 7 + 4 + 8 + 10 + 72 + 2 + 48 = 157
	proof, err := ProveInnerProduct(params, a, b)
	if err != nil {
		t.Fatalf("ProveInnerProduct failed: %v", err)
	}
	if proof.InnerProduct != 157 {
		t.Fatalf("expected inner product 157, got %d", proof.InnerProduct)
	}
	if proof.Rounds != 3 {
		t.Fatalf("expected log2(8)=3 rounds, got %d", proof.Rounds)
	}
	if !VerifyInnerProduct(params, proof) {
		t.Fatalf("expected valid IPA proof to verify")
	}

	// Tampering with FinalA must fail verification
	tampered := *proof
	fa, _ := new(big.Int).SetString(proof.FinalA, 10)
	fa.Add(fa, big.NewInt(1))
	tampered.FinalA = fa.String()
	if VerifyInnerProduct(params, &tampered) {
		t.Fatalf("expected tampered IPA proof to fail verification")
	}

	// Bit-decomposition Range Proof for value 173 in [0, 256)
	rp, err := ProveRangeBitDecomposition(params, 173, 42)
	if err != nil {
		t.Fatalf("ProveRangeBitDecomposition failed: %v", err)
	}
	if !VerifyRangeBitDecomposition(params, rp) {
		t.Fatalf("expected valid range proof for 173 in [0, 256) to verify")
	}

	// Out-of-range value 300 >= 256 must be rejected
	if _, err := ProveRangeBitDecomposition(params, 300, 42); err == nil {
		t.Fatalf("expected out-of-range value 300 to return an error")
	}
}
