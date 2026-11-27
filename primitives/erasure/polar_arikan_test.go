package erasure

import "testing"

func TestEncodeAndDecodePolarSuccessiveCancellationList(t *testing.T) {
	payload := []uint8{1, 0, 1, 1, 0, 1, 0, 0, 1, 1}
	cw, err := EncodePolarCRC8(64, 10, 0.32, payload)
	if err != nil {
		t.Fatalf("EncodePolarCRC8 failed: %v", err)
	}
	llrs := make([]float64, 64)
	for i, b := range cw {
		if b == 0 {
			llrs[i] = 2.8
		} else {
			llrs[i] = -2.8
		}
	}
	// Flip 3 channel LLRs to test CA-SCL error recovery.
	llrs[5] = -llrs[5]
	llrs[19] = -llrs[19]
	llrs[41] = -llrs[41]

	rep, err := DecodePolarSuccessiveCancellationList(64, 10, 8, 0.32, llrs)
	if err != nil {
		t.Fatalf("DecodePolarSuccessiveCancellationList failed: %v", err)
	}
	if !rep.CRCPassed || !rep.PolarizationConservationVerified || !rep.GeneratorInvolutionVerified || !rep.PathMetricExactLikelihoodVerified {
		t.Fatalf("unexpected PolarSCLReport: %+v", rep)
	}
	for i := range payload {
		if rep.DecodedPayload[i] != payload[i] {
			t.Fatalf("decoded payload mismatch at %d: got %v, want %v", i, rep.DecodedPayload, payload)
		}
	}
}
