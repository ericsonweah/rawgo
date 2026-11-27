package vault

import (
	"bytes"
	"errors"
	"testing"
)

func TestTrimKeyVersionsRetiresOldEnvelopeEpochs(t *testing.T) {
	v := New()
	if _, err := v.Initialize(2, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := v.CreateKey("org-kek"); err != nil {
		t.Fatal(err)
	}
	aad := []byte("org:acme|secret:APP_SECRET")
	envV1, err := v.EncryptEnvelope("org-kek", []byte("super-secret-v1"), aad)
	if err != nil || envV1.KeyVersion != 1 {
		t.Fatalf("EncryptEnvelope v1: %+v err=%v", envV1, err)
	}
	rotInfo, err := v.RotateKey("org-kek")
	if err != nil || rotInfo.LatestVersion != 2 {
		t.Fatalf("RotateKey: %+v err=%v", rotInfo, err)
	}
	envV2, err := v.RewrapEnvelope(envV1)
	if err != nil || envV2.KeyVersion != 2 {
		t.Fatalf("RewrapEnvelope: %+v err=%v", envV2, err)
	}
	trimmed, err := v.TrimKeyVersions("org-kek", 2)
	if err != nil || trimmed != 1 {
		t.Fatalf("TrimKeyVersions: trimmed=%d err=%v", trimmed, err)
	}

	// Retired v1 envelope must fail closed with ErrKeyNotFound
	if _, err := v.DecryptEnvelope(envV1, aad); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("expected retired v1 envelope to fail with ErrKeyNotFound, got %v", err)
	}
	// Rewrapped v2 envelope decrypts cleanly with exact AAD, and fails closed with tampered AAD
	pt, err := v.DecryptEnvelope(envV2, aad)
	if err != nil || !bytes.Equal(pt, []byte("super-secret-v1")) {
		t.Fatalf("DecryptEnvelope v2: pt=%q err=%v", pt, err)
	}
	if _, err := v.DecryptEnvelope(envV2, []byte("org:evil|secret:APP_SECRET")); err == nil {
		t.Fatal("expected tampered AAD to fail AES-GCM authentication")
	}
}
