package vault

import "testing"

func TestVerifyQAPAttestation(t *testing.T) {
	// For 1 constraint (r=1), Z(tau) = tau - 1.
	// Let tau = 11 => Z(11) = 10.
	// Let A(11) = 7, B(11) = 5, C(11) = 15 => A*B - C = 20 = 2 * 10 => H(11) = 2.
	att := QAPAttestation{
		Tau:            11,
		NumConstraints: 1,
		ATau:           7,
		BTau:           5,
		CTau:           15,
		HTau:           2,
	}
	if err := VerifyQAPAttestation(att); err != nil {
		t.Fatalf("VerifyQAPAttestation failed: %v", err)
	}
	att.CTau = 16
	if err := VerifyQAPAttestation(att); err != ErrZKPAttestationFailed {
		t.Fatalf("expected ErrZKPAttestationFailed on invalid attestation, got %v", err)
	}
}
