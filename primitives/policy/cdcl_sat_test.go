package policy

import "testing"

func TestVerifyPolicyGuardConsistencyCDCL(t *testing.T) {
	rep, err := VerifyPolicyGuardConsistencyCDCL(4, [][]int{
		{1, 2},
		{-1, 3},
		{-1, -3, 4},
		{-2, 3},
		{-3, -4},
		{2, 4},
	})
	if err != nil {
		t.Fatalf("VerifyPolicyGuardConsistencyCDCL failed: %v", err)
	}
	if !rep.Consistent || !rep.CertificateVerified {
		t.Fatalf("expected consistent policy guard CNF, got %+v", rep)
	}
}
