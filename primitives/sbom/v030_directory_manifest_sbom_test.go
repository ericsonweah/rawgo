package sbom

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildReleaseAttestationBundleAndAdmissionGate(t *testing.T) {
	dir := t.TempDir()
	goMod := "module github.com/ericsonweah/rawgo/apps/demo\n\ngo 1.27\n\nrequire github.com/ericsonweah/rawgo/primitives/http v0.4.0\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	pkgJSON := `{"name":"demo-ui","version":"1.2.0","license":"Apache-2.0"}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkgJSON), 0o600); err != nil {
		t.Fatalf("write package.json: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519 keygen: %v", err)
	}

	artifacts := map[string]string{
		"demo-release.tar.gz": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	bundle, err := BuildReleaseAttestationBundle(
		dir, "demo-service", "v1.2.0", "github.com/ericsonweah/rawgo/",
		artifacts,
		"https://rawgo.dev/build/v1", "rawxforge-control-plane", "inv_001", "63e8781", "key-1",
		priv,
	)
	if err != nil {
		t.Fatalf("BuildReleaseAttestationBundle: %v", err)
	}
	if !bundle.ZeroThirdPartyOK || len(bundle.Inventory.Components) != 3 {
		t.Fatalf("expected 3 zero-third-party components, got zeroOK=%v len=%d", bundle.ZeroThirdPartyOK, len(bundle.Inventory.Components))
	}

	verdict, err := VerifyReleaseAdmission(AdmissionPolicy{
		TrustedPublicKey:          pub,
		AllowedBuilders:           []string{"rawxforge-control-plane"},
		RequireZeroThirdPartyDeps: true,
	}, bundle.DSSEEnvelope, bundle.Inventory, artifacts)
	if err != nil || !verdict.Admitted {
		t.Fatalf("VerifyReleaseAdmission expected pass, got verdict=%+v err=%v", verdict, err)
	}

	// Tampered artifact SHA-256 must fail admission
	_, err = VerifyReleaseAdmission(AdmissionPolicy{
		TrustedPublicKey:          pub,
		AllowedBuilders:           []string{"rawxforge-control-plane"},
		RequireZeroThirdPartyDeps: true,
	}, bundle.DSSEEnvelope, bundle.Inventory, map[string]string{
		"demo-release.tar.gz": "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
	})
	if !errors.Is(err, ErrArtifactDigestMismatch) {
		t.Fatalf("expected ErrArtifactDigestMismatch on tampered digest, got %v", err)
	}
}
