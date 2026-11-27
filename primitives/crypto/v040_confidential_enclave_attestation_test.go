package crypto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

func TestConfidentialEnclaveQuoteAndPCRBoundSecretSealing(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	now := time.Now().UTC()
	golden := HostMeasurementRegisters{
		EnclaveProfile: "tpm2-quote",
		PCR0Hex:        "1111111111111111111111111111111111111111111111111111111111111111",
		PCR4Hex:        "2222222222222222222222222222222222222222222222222222222222222222",
		PCR7Hex:        "3333333333333333333333333333333333333333333333333333333333333333",
	}
	masterKey := []byte("sovereign-vault-master-key-32byt")
	secret := []byte("DATABASE_URL=postgres://prod:supersecret@10.0.0.5:5432/app")

	sealed, err := SealSecretToPCRs(masterKey, "srv_enclave_01", golden, secret)
	if err != nil {
		t.Fatalf("SealSecretToPCRs: %v", err)
	}

	quoteOK, err := GenerateHostAttestationQuote("srv_enclave_01", "deadbeefcafe0001", golden, priv, now)
	if err != nil {
		t.Fatalf("GenerateHostAttestationQuote: %v", err)
	}
	pol := AttestationBaselinePolicy{
		AllowedPCR0:       []string{golden.PCR0Hex},
		AllowedPCR4:       []string{golden.PCR4Hex},
		AllowedPCR7:       []string{golden.PCR7Hex},
		PinnedQuotePubHex: quoteOK.QuotePublicKeyHex,
	}

	unsealed, err := UnsealSecretWithQuote(masterKey, sealed, quoteOK, "deadbeefcafe0001", pol, now)
	if err != nil || !bytes.Equal(unsealed, secret) {
		t.Fatalf("expected clean PCR-verified secret unwrap, got err=%v pt=%q", err, string(unsealed))
	}

	// Tamper with PCR4 (agent binary hash) -> MUST fail closed with ErrPCRMeasurementMismatch!
	tampered := golden
	tampered.PCR4Hex = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	quoteBad, _ := GenerateHostAttestationQuote("srv_enclave_01", "deadbeefcafe0002", tampered, priv, now)
	if _, err := UnsealSecretWithQuote(masterKey, sealed, quoteBad, "deadbeefcafe0002", AttestationBaselinePolicy{}, now); !errors.Is(err, ErrPCRMeasurementMismatch) {
		t.Fatalf("expected ErrPCRMeasurementMismatch on binary measurement drift, got %v", err)
	}
}
