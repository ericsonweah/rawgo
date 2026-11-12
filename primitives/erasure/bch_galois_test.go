package erasure

import "testing"

func TestEncodeDecodeBCHCyclic(t *testing.T) {
	msg := []uint8{1, 0, 1, 1, 0, 1, 1}
	rep, err := EncodeDecodeBCHCyclic(4, 2, msg, []int{2, 11})
	if err != nil {
		t.Fatalf("EncodeDecodeBCHCyclic BCH(15,7,2) failed: %v", err)
	}
	if rep.N != 15 || rep.K != 7 || !rep.GeneratorRootsZeroVerified ||
		!rep.SystematicCodewordDivisibleVerified || !rep.BerlekampMasseyDegreeBoundVerified ||
		!rep.ChienRootCountMatchesLocatorVerified {
		t.Fatalf("unexpected BCH(15,7,2) companion report: %+v", rep)
	}
	for i := range msg {
		if rep.DecodedMessage[i] != msg[i] {
			t.Fatalf("decoded message mismatch: got %v want %v", rep.DecodedMessage, msg)
		}
	}

	rep63, err := EncodeDecodeBCHCyclic(6, 3, nil, []int{4, 27, 58})
	if err != nil || rep63.N != 63 || rep63.K != 45 || !rep63.ChienRootCountMatchesLocatorVerified {
		t.Fatalf("EncodeDecodeBCHCyclic BCH(63,45,3) failed: err=%v rep=%+v", err, rep63)
	}
}
