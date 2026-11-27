package pqc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"
)

func TestHybridPQCSigningAndTamperDetection(t *testing.T) {
	now := time.Date(2026, 11, 19, 18, 30, 0, 0, time.UTC)
	key, err := GenerateHybridPQCSigningKey("pqc-org-1", MLDSA65, now)
	if err != nil {
		t.Fatalf("GenerateHybridPQCSigningKey: %v", err)
	}

	sum := sha256.Sum256([]byte("release-bundle-v10-payload"))
	artSHA := hex.EncodeToString(sum[:])

	att, err := SignHybridPQCArtifact(key, "release:rel-v10", artSHA, now)
	if err != nil {
		t.Fatalf("SignHybridPQCArtifact: %v", err)
	}

	if err := VerifyHybridPQCArtifact(att, key.Ed25519PubHex, key.MLDSAPubBase64); err != nil {
		t.Fatalf("VerifyHybridPQCArtifact valid signature failed: %v", err)
	}

	// 1. Tampering with classical Ed25519 signature must fail even when ML-DSA signature is valid!
	badEd := att
	badEd.Ed25519SigHex = "00" + badEd.Ed25519SigHex[2:]
	if err := VerifyHybridPQCArtifact(badEd, key.Ed25519PubHex, key.MLDSAPubBase64); !errors.Is(err, ErrHybridAttestationInvalid) {
		t.Fatalf("expected ErrHybridAttestationInvalid on tampered Ed25519 signature, got %v", err)
	}

	// 2. Tampering with post-quantum FIPS 204 ML-DSA signature must fail even when Ed25519 signature is valid!
	badML := att
	if badML.MLDSASigBase64[0] == 'A' {
		badML.MLDSASigBase64 = "B" + badML.MLDSASigBase64[1:]
	} else {
		badML.MLDSASigBase64 = "A" + badML.MLDSASigBase64[1:]
	}
	if err := VerifyHybridPQCArtifact(badML, key.Ed25519PubHex, key.MLDSAPubBase64); !errors.Is(err, ErrHybridAttestationInvalid) {
		t.Fatalf("expected ErrHybridAttestationInvalid on tampered ML-DSA signature, got %v", err)
	}
}
