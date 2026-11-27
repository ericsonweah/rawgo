package pqc

import "testing"

func TestModuleLWEKEMAndLatticeSignatures(t *testing.T) {
	pub, sec, err := GenerateKeyPair([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("GenerateKeyPair failed: %v", err)
	}

	// 1. Key Encapsulation & Decapsulation round-trip
	ct, sharedAlice, err := Encapsulate(pub, []byte("fedcba9876543210fedcba9876543210"))
	if err != nil {
		t.Fatalf("Encapsulate failed: %v", err)
	}
	sharedBob := Decapsulate(sec, ct)
	if sharedAlice != sharedBob {
		t.Fatalf("KEM shared secret mismatch:\nAlice=%x\nBob  =%x", sharedAlice, sharedBob)
	}

	// 2. Fujisaki-Okamoto CCA implicit rejection on tampered ciphertext
	tampered := ct
	tampered.V[0][0] = (tampered.V[0][0] + 17) % Q
	rejectedSecret := Decapsulate(sec, tampered)
	if rejectedSecret == sharedAlice {
		t.Fatalf("expected implicit rejection on tampered ciphertext to yield distinct secret")
	}

	// 3. Post-Quantum Lattice Sign & Verify
	msg := []byte("authorize-quantum-safe-state-transition-42")
	sig := Sign(sec, msg)
	if err := Verify(pub, msg, sig); err != nil {
		t.Fatalf("Verify valid signature failed: %v", err)
	}
	if err := Verify(pub, []byte("tampered-message"), sig); err != ErrInvalidSignature {
		t.Fatalf("expected ErrInvalidSignature on tampered message, got %v", err)
	}
}
