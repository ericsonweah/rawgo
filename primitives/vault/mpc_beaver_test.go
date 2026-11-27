package vault

import "testing"

func TestMPCBeaverDealerInVault(t *testing.T) {
	triple, err := DealCustodialBeaverTriple(5)
	if err != nil {
		t.Fatalf("DealCustodialBeaverTriple failed: %v", err)
	}
	if !VerifyCustodialBeaverTriple(triple) {
		t.Fatalf("expected valid correlated Beaver triple across 5 parties")
	}
}
