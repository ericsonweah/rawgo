package crypto

import "testing"

func TestFHETallyAggregatorInCrypto(t *testing.T) {
	key, err := GeneratePaillierTallyKey(512)
	if err != nil {
		t.Fatalf("GeneratePaillierTallyKey failed: %v", err)
	}
	c1, err := key.EncryptValue(450)
	if err != nil {
		t.Fatalf("EncryptValue(450) failed: %v", err)
	}
	c2, err := key.EncryptValue(-125)
	if err != nil {
		t.Fatalf("EncryptValue(-125) failed: %v", err)
	}
	c3, err := key.EncryptValue(675)
	if err != nil {
		t.Fatalf("EncryptValue(675) failed: %v", err)
	}

	agg := key.AggregateCiphertexts(c1, c2, c3)
	if got := key.DecryptValue(agg); got != 1000 {
		t.Fatalf("expected decrypted aggregate 1000, got %d", got)
	}
}
