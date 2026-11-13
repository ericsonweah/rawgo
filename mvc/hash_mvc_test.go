package mvc

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/hash"
)

func TestMVCHashIntegrationAndUpgrade(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "HashMVCTest")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "primary-mvc-secret-key-0123456789")
	cfg.Set("APP_PREVIOUS_SECRET", "previous-mvc-secret-key-9876543210")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify IntegratedPrimitives contains "hash"
	foundHash := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "hash" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/hash" {
			foundHash = true
			break
		}
	}
	if !foundHash {
		t.Fatal("expected github.com/ericsonweah/rawgo/primitives/hash in IntegratedPrimitives()")
	}

	// 2. Hash password with Argon2id and transparently upgrade from security.PasswordHasher
	argonHash, err := app.HashPassword("mvc-super-secret-password")
	if err != nil {
		t.Fatalf("app.HashPassword failed: %v", err)
	}
	if !strings.HasPrefix(argonHash, "$argon2id$v=19$") {
		t.Fatalf("expected Argon2id hash, got %q", argonHash)
	}
	if ok, err := app.VerifyPassword(argonHash, "mvc-super-secret-password"); err != nil || !ok {
		t.Fatalf("app.VerifyPassword failed: ok=%v, err=%v", ok, err)
	}

	legacySecurityHash, err := app.Hasher.Hash("legacy-mvc-password")
	if err != nil {
		t.Fatalf("app.Hasher.Hash failed: %v", err)
	}
	matched, upgraded, err := app.VerifyAndUpgradePassword(legacySecurityHash, "legacy-mvc-password")
	if err != nil || !matched || !strings.HasPrefix(upgraded, "$argon2id$v=19$") {
		t.Fatalf("app.VerifyAndUpgradePassword failed: matched=%v, upgraded=%q, err=%v", matched, upgraded, err)
	}

	// 3. Domain-separated subkey derivation via app.DeriveSubkey
	sub1, err := app.DeriveSubkey("audit-log-hmac", 32)
	if err != nil {
		t.Fatalf("DeriveSubkey(audit-log-hmac) failed: %v", err)
	}
	defer sub1.Zero()
	sub2, err := app.DeriveSubkey("api-token-hmac", 32)
	if err != nil {
		t.Fatalf("DeriveSubkey(api-token-hmac) failed: %v", err)
	}
	defer sub2.Zero()
	if sub1.Equal(sub2) {
		t.Fatal("distinct subkeys should not be equal")
	}
	if sub1.String() != "[REDACTED]" {
		t.Fatalf("expected SecretKey redaction, got %q", sub1.String())
	}

	// 4. Webhook signing, key rotation, and middleware verification
	app.Router.Post("/api/webhooks/stripe", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
	}, app.WebhookMiddleware(DefaultWebhookHeader))

	payload := []byte(`{"id":"evt_mvc_1","type":"charge.succeeded"}`)
	sigHeader, err := app.SignWebhook(payload, time.Now().UTC())
	if err != nil {
		t.Fatalf("app.SignWebhook failed: %v", err)
	}

	reqValid := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", bytes.NewReader(payload))
	reqValid.Header.Set(DefaultWebhookHeader, sigHeader)
	recValid := httptest.NewRecorder()
	app.ServeHTTP(recValid, reqValid)
	if recValid.Code != http.StatusOK || recValid.Body.String() != string(payload) {
		t.Fatalf("valid webhook request failed: status=%d, body=%q", recValid.Code, recValid.Body.String())
	}

	// Also verify a webhook signed with APP_PREVIOUS_SECRET (key rotation)
	prevSigner, err := hash.NewWebhookSigner(hash.SHA256, 5*time.Minute, []byte("previous-mvc-secret-key-9876543210"))
	if err != nil {
		t.Fatalf("NewWebhookSigner(prev) failed: %v", err)
	}
	prevSig, err := prevSigner.Sign(payload, time.Now().UTC())
	if err != nil {
		t.Fatalf("prevSigner.Sign failed: %v", err)
	}
	reqRotated := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", bytes.NewReader(payload))
	reqRotated.Header.Set(DefaultWebhookHeader, prevSig)
	recRotated := httptest.NewRecorder()
	app.ServeHTTP(recRotated, reqRotated)
	if recRotated.Code != http.StatusOK {
		t.Fatalf("rotated-key webhook request failed: status=%d", recRotated.Code)
	}

	// Tampered webhook must return 401
	reqTampered := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", bytes.NewReader([]byte(`{"tampered":1}`)))
	reqTampered.Header.Set(DefaultWebhookHeader, sigHeader)
	recTampered := httptest.NewRecorder()
	app.ServeHTTP(recTampered, reqTampered)
	if recTampered.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on tampered webhook, got %d", recTampered.Code)
	}

	// 5. GenerateManifest via MVC
	assetDir := filepath.Join(tmpDir, "public")
	_ = os.MkdirAll(assetDir, 0755)
	_ = os.WriteFile(filepath.Join(assetDir, "bundle.css"), []byte("body { margin: 0; }"), 0644)
	manifest, err := app.GenerateManifest(ctx, assetDir, hash.WalkOptions{Algorithm: hash.SHA256})
	if err != nil {
		t.Fatalf("app.GenerateManifest failed: %v", err)
	}
	rep, err := manifest.VerifyDir(ctx, assetDir, true)
	if err != nil || !rep.Clean() {
		t.Fatalf("manifest.VerifyDir failed: %v", err)
	}
}
