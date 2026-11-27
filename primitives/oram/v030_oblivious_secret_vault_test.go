package oram

import (
	"bytes"
	"testing"
)

func TestObliviousSecretVaultReadRemapAndIndistinguishability(t *testing.T) {
	vault, err := NewObliviousSecretVault(32, []byte("wave18-oram-vault-master-seed"))
	if err != nil {
		t.Fatalf("NewObliviousSecretVault: %v", err)
	}

	secret := []byte("rxf_prod_signing_key_9f8e7d6c5b4a")
	wRec, err := vault.PutObliviousSecret("org_1", "SIGNING_KEY", secret)
	if err != nil {
		t.Fatalf("PutObliviousSecret: %v", err)
	}
	if wRec.BucketsReencryptedOnOp <= 0 || wRec.RecursionDepth < 2 {
		t.Fatalf("expected recursive bucket re-encryption on write, got %+v", wRec)
	}

	for i := 0; i < 5; i++ {
		got, rRec, err := vault.ReadObliviousSecret("org_1", "SIGNING_KEY")
		if err != nil {
			t.Fatalf("ReadObliviousSecret(%d): %v", i, err)
		}
		if !bytes.Equal(got, secret) {
			t.Fatalf("secret mismatch on read %d: got %q", i, string(got))
		}
		if rRec.BucketsReencryptedOnOp <= 0 {
			t.Fatalf("expected read path re-encryption on read %d, got %+v", i, rRec)
		}
	}

	bench, err := RunObliviousIndistinguishabilityBenchmark(32, 640)
	if err != nil {
		t.Fatalf("RunObliviousIndistinguishabilityBenchmark: %v", err)
	}
	if !bench.Indistinguishable || bench.PlaintextLeakMatches != 0 || bench.GCMNonceCollisions != 0 {
		t.Fatalf("expected indistinguishable zero-leakage benchmark, got %+v", bench)
	}
}
