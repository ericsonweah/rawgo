package fountain

import "testing"

func TestDecodeLDPCGallagerSumProductInFountain(t *testing.T) {
	h := [][]int{
		{1, 1, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0},
		{0, 0, 0, 1, 1, 1, 1, 0, 0, 0, 0, 0},
		{1, 0, 0, 1, 0, 0, 0, 1, 1, 0, 0, 1},
		{0, 1, 0, 0, 1, 0, 0, 1, 0, 1, 0, 0},
		{0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 1, 0},
		{0, 0, 0, 0, 0, 0, 1, 0, 0, 1, 1, 1},
	}
	// All-zero message => all-zero codeword => BPSK +1.15 everywhere, except corrupt indices 2 & 9!
	msg := []int{0, 0, 0, 0, 0, 0}
	y := []float64{1.15, 1.15, -0.40, 1.15, 1.15, 1.15, 1.15, 1.15, 1.15, -0.35, 1.15, 1.15}
	rep, err := DecodeLDPCGallagerSumProduct(h, msg, y, 0.65, 40)
	if err != nil {
		t.Fatalf("DecodeLDPCGallagerSumProduct failed: %v", err)
	}
	if rep.InitialBitErrors != 2 || !rep.GeneratorOrthogonalityVerified || !rep.ZeroSyndromeVerified || !rep.CodewordRecoveredVerified {
		t.Fatalf("unexpected LDPC Gallager report: %+v", rep)
	}
}
