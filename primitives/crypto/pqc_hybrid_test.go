package crypto

import "testing"

func TestCombineHybridSharedSecret(t *testing.T) {
	k1, err := CombineHybridSharedSecret([]byte("classical-x25519-secret"), []byte("pqc-mlkem-secret"), "mesh-tunnel")
	if err != nil {
		t.Fatalf("CombineHybridSharedSecret failed: %v", err)
	}
	k2, _ := CombineHybridSharedSecret([]byte("classical-x25519-secret"), []byte("pqc-mlkem-secret-diff"), "mesh-tunnel")
	if k1 == k2 {
		t.Fatalf("expected distinct hybrid keys when PQC secret changes")
	}
}
