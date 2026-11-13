package vault_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/vault"
)

func TestDurableEncryptedVaultTenantIsolationAndScopedTokenRotation(t *testing.T) {
	dir := t.TempDir()

	v1, err := vault.Open(dir)
	if err != nil {
		t.Fatalf("Open v1: %v", err)
	}
	shares, err := v1.Initialize(2, 3)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if _, err := v1.CreateKey("tenant-kek"); err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	envCT, err := v1.EncryptEnvelope("tenant-kek", []byte("db-password-999"), []byte("tenant-alpha"))
	if err != nil {
		t.Fatalf("EncryptEnvelope: %v", err)
	}

	if err := v1.PutTenantSecret("tenant-alpha", "tenant-alpha", "prod/db", map[string]string{
		"DB_PASSWORD": "ultra-secret-alpha-pw",
	}); err != nil {
		t.Fatalf("PutTenantSecret alpha: %v", err)
	}
	// Cross-tenant write & read must fail with ErrAccessDenied
	if err := v1.PutTenantSecret("tenant-beta", "tenant-alpha", "prod/db", map[string]string{"X": "1"}); !errors.Is(err, vault.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied on cross-tenant PutTenantSecret, got %v", err)
	}
	if _, err := v1.GetTenantSecret("tenant-beta", "tenant-alpha", "prod/db"); !errors.Is(err, vault.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied on cross-tenant GetTenantSecret, got %v", err)
	}

	// Issue scoped credential token, rotate it, and verify old token is immediately rejected
	issued1, err := v1.IssueScopedToken("tenant-alpha", "deploy-bot", []string{"deploy:write", "logs:read"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueScopedToken: %v", err)
	}
	if _, err := v1.AuthenticateScopedToken(issued1.RawToken, "tenant-alpha", "deploy:write"); err != nil {
		t.Fatalf("AuthenticateScopedToken valid: %v", err)
	}
	if _, err := v1.AuthenticateScopedToken(issued1.RawToken, "tenant-beta", "deploy:write"); !errors.Is(err, vault.ErrAccessDenied) {
		t.Fatalf("expected cross-tenant token auth ErrAccessDenied, got %v", err)
	}
	if _, err := v1.AuthenticateScopedToken(issued1.RawToken, "tenant-alpha", "billing:admin"); !errors.Is(err, vault.ErrAccessDenied) {
		t.Fatalf("expected out-of-scope token auth ErrAccessDenied, got %v", err)
	}

	issued2, err := v1.RotateScopedToken(issued1.Record.TokenID, time.Hour)
	if err != nil {
		t.Fatalf("RotateScopedToken: %v", err)
	}
	if _, err := v1.AuthenticateScopedToken(issued1.RawToken, "tenant-alpha", "deploy:write"); !errors.Is(err, vault.ErrTokenInvalid) {
		t.Fatalf("expected old rotated token rejected with ErrTokenInvalid, got %v", err)
	}

	// Verify plaintext secret NEVER appears in vault_state.json on disk!
	diskRaw, err := os.ReadFile(filepath.Join(dir, "vault_state.json"))
	if err != nil {
		t.Fatalf("ReadFile vault_state.json: %v", err)
	}
	if bytes.Contains(diskRaw, []byte("ultra-secret-alpha-pw")) {
		t.Fatalf("SECURITY FAILURE: plaintext secret leaked to vault_state.json on disk")
	}

	// Reopen Vault from disk (simulating daemon restart): starts Sealed, unseal with 2 Shamir shares, verify state!
	v2, err := vault.Open(dir)
	if err != nil {
		t.Fatalf("Reopen v2: %v", err)
	}
	if !v2.IsSealed() {
		t.Fatalf("expected reopened Vault to start sealed")
	}
	if _, _, err := v2.SubmitUnsealShare(shares[0]); err != nil {
		t.Fatalf("SubmitUnsealShare 0: %v", err)
	}
	unsealed, _, err := v2.SubmitUnsealShare(shares[2])
	if err != nil || !unsealed {
		t.Fatalf("SubmitUnsealShare 2: unsealed=%v err=%v", unsealed, err)
	}

	sec, err := v2.GetTenantSecret("tenant-alpha", "tenant-alpha", "prod/db")
	if err != nil || sec["DB_PASSWORD"] != "ultra-secret-alpha-pw" {
		t.Fatalf("recovered tenant secret mismatch: sec=%+v err=%v", sec, err)
	}
	decPT, err := v2.DecryptEnvelope(envCT, []byte("tenant-alpha"))
	if err != nil || string(decPT) != "db-password-999" {
		t.Fatalf("recovered KEK DecryptEnvelope mismatch: pt=%q err=%v", string(decPT), err)
	}
	if _, err := v2.AuthenticateScopedToken(issued2.RawToken, "tenant-alpha", "deploy:write"); err != nil {
		t.Fatalf("expected rotated token valid across restart: %v", err)
	}
	if !v2.VerifyAuditChain() {
		t.Fatalf("VerifyAuditChain failed after restart")
	}

	// Verify log value scrubber
	scrubbed := vault.ScrubSecretValues("connecting with pw=ultra-secret-alpha-pw and tok="+issued2.RawToken, "ultra-secret-alpha-pw", issued2.RawToken)
	if strings.Contains(scrubbed, "ultra-secret-alpha-pw") || strings.Contains(scrubbed, issued2.RawToken) {
		t.Fatalf("ScrubSecretValues leaked secret: %q", scrubbed)
	}
}
