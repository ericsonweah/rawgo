package mvc_test

import (
	"bytes"
	"errors"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestMVCSecuritySubsystemIntegration(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "SecurityMVCTest")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("APP_PREVIOUS_SECRET", "fedcba9876543210fedcba9876543210")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.GrantOperatorAdmin(app.SetPrincipalResolver)
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)

	// 1. Verify all security v0.2.0 subsystems are initialized on app
	if app.SecurityAuditor == nil || app.TokenBucketLimiter == nil || app.ConcurrencyLimiter == nil || app.SSRFSafeClient == nil {
		t.Fatal("expected SecurityAuditor, TokenBucketLimiter, ConcurrencyLimiter, and SSRFSafeClient to be wired on mvc.App")
	}

	// 2. Verify Webhook signing, verification, and replay defense through MVC
	payload := []byte(`{"event":"subscription.updated","plan":"enterprise"}`)
	sig := app.SecurityWebhookSigner.SignPayloadWithID("evt_mvc_1", time.Now().UTC(), payload)
	whReq := httptest.NewRequest(http.MethodPost, "/webhooks", bytes.NewReader(payload))
	whReq.Header.Set("X-Webhook-Signature", sig)
	body, err := app.VerifySecurityWebhook(whReq)
	if err != nil || !bytes.Equal(body, payload) {
		t.Fatalf("app.VerifySecurityWebhook failed: %v", err)
	}
	// Replay fails with ErrNonceReplayed
	whReplay := httptest.NewRequest(http.MethodPost, "/webhooks", bytes.NewReader(payload))
	whReplay.Header.Set("X-Webhook-Signature", sig)
	if _, err := app.VerifySecurityWebhook(whReplay); !errors.Is(err, security.ErrNonceReplayed) {
		t.Fatalf("expected replayed webhook to fail with ErrNonceReplayed, got %v", err)
	}

	// 3. Verify outbound/inbound SignedRequestAuth through MVC
	sreq := httptest.NewRequest(http.MethodPost, "https://internal.rawgo.local/v1/sync?org=acme", strings.NewReader(`{"sync":true}`))
	if err := app.SignOutboundServiceRequest(sreq); err != nil {
		t.Fatalf("SignOutboundServiceRequest: %v", err)
	}
	keyID, err := app.VerifyInboundServiceRequest(sreq)
	if err != nil || keyID != "mvc-default" {
		t.Fatalf("VerifyInboundServiceRequest = %q, err=%v", keyID, err)
	}

	// 4. Verify SafeRedirect open-redirect defense through MVC
	redirRec := httptest.NewRecorder()
	redirReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	app.SafeRedirect(redirRec, redirReq, "https://evil.attacker.org/phish", "/home", http.StatusSeeOther)
	if redirRec.Code != http.StatusSeeOther || redirRec.Header().Get("Location") != "/home" {
		t.Fatalf("SafeRedirect status=%d Location=%q, want 303 /home", redirRec.Code, redirRec.Header().Get("Location"))
	}

	// 5. Verify Upload magic-byte check through MVC
	pngBytes := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{0}, 32)...)
	mimeType, safeName, err := app.VerifyUpload("../logo.png", "image/png", pngBytes, security.UploadPolicyOptions{
		AllowedExtensions:    []string{".png"},
		AllowedMIMETypes:     []string{"image/png"},
		RequireDeclaredMatch: true,
	})
	if err != nil || mimeType != "image/png" || safeName != "logo.png" {
		t.Fatalf("VerifyUpload = (%q, %q, %v)", mimeType, safeName, err)
	}

	// 6. Verify SSRFSafeClient blocks loopback/metadata targets by default
	if _, err := app.SSRFSafeClient.Get("http://169.254.169.254/latest/meta-data/"); !errors.Is(err, security.ErrSSRFBlocked) {
		t.Fatalf("expected SSRFSafeClient to block 169.254.169.254 with ErrSSRFBlocked, got %v", err)
	}

	// 7. Verify GET /api/security/audit route and telemetry counters
	auditRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, auditRec, httptest.NewRequest(http.MethodGet, "/api/security/audit", nil))
	if auditRec.Code != http.StatusOK || !strings.Contains(auditRec.Body.String(), `"ssrf_blocked"`) {
		t.Fatalf("GET /api/security/audit status=%d body=%s", auditRec.Code, auditRec.Body.String())
	}
	if app.SecuritySnapshot().SSRFBlocked == 0 {
		t.Fatal("expected SecuritySnapshot().SSRFBlocked > 0")
	}
}
