package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func initSecuritySubsystem(app *App, secretBytes []byte, prevSecretBytes [][]byte, rateLimitPerMin int) error {
	auditor := security.NewSecurityAuditor(256, func(ev security.SecurityEvent) {
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_security_events_total").Inc()
			if ev.Outcome == security.OutcomeDeny || ev.Outcome == security.OutcomeError {
				app.Metrics.Counter("rawgo_security_denied_total").Inc()
			}
		}
		if app.Events != nil {
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "security.event",
				Source: "security",
				Payload: map[string]any{
					"control":   ev.Control,
					"policy_id": ev.PolicyID,
					"outcome":   string(ev.Outcome),
					"reason":    ev.Reason,
					"method":    ev.Method,
					"path":      ev.Path,
				},
			})
		}
	})
	app.SecurityAuditor = auditor

	tpe, err := security.NewTrustedProxyExtractor("127.0.0.1", "::1")
	if err != nil {
		return err
	}

	rps := float64(rateLimitPerMin) / 60.0
	if rps < 1 {
		rps = 5
	}
	burst := rateLimitPerMin / 2
	if burst < 10 {
		burst = 20
	}
	app.TokenBucketLimiter = security.NewTokenBucketLimiter(security.TokenBucketOptions{
		RatePerSecond: rps,
		Burst:         burst,
		TrustedProxy:  tpe,
		Auditor:       auditor,
	})

	app.ConcurrencyLimiter = security.NewConcurrencyLimiter(security.ConcurrencyLimitOptions{
		MaxInFlight:  512,
		MaxPerKey:    64,
		TrustedProxy: tpe,
		Auditor:      auditor,
	})

	pe, err := security.NewPolicyEngine(auditor)
	if err != nil {
		return err
	}
	app.SecurityPolicyEngine = pe

	nonceStore := security.NewNonceStore(16384)
	app.SecurityNonceStore = nonceStore

	whKey, err := security.DeriveKey(secretBytes, "rawgo-mvc-security-webhook", 32)
	if err != nil {
		return err
	}
	whSecrets := [][]byte{whKey}
	for _, prev := range prevSecretBytes {
		if len(prev) >= 16 {
			if pk, err := security.DeriveKey(prev, "rawgo-mvc-security-webhook", 32); err == nil {
				whSecrets = append(whSecrets, pk)
			}
		}
	}

	whSigner, err := security.NewWebhookSigner(whKey)
	if err != nil {
		return err
	}
	app.SecurityWebhookSigner = whSigner

	whVerifier, err := security.NewWebhookVerifier(security.WebhookVerifierOptions{
		Secrets:    whSecrets,
		Tolerance:  5 * time.Minute,
		NonceStore: nonceStore,
		Auditor:    auditor,
	})
	if err != nil {
		return err
	}
	app.SecurityWebhookVerifier = whVerifier

	sreqKey, err := security.DeriveKey(secretBytes, "rawgo-mvc-signed-request", 32)
	if err != nil {
		return err
	}
	sreqKeys := map[string][]byte{
		"mvc-default": sreqKey,
	}
	if len(prevSecretBytes) > 0 && len(prevSecretBytes[0]) >= 16 {
		if pk, err := security.DeriveKey(prevSecretBytes[0], "rawgo-mvc-signed-request", 32); err == nil {
			sreqKeys["mvc-previous"] = pk
		}
	}
	sreqAuth, err := security.NewSignedRequestAuth(security.SignedRequestOptions{
		Keys:       sreqKeys,
		Tolerance:  5 * time.Minute,
		NonceStore: nonceStore,
		Auditor:    auditor,
	})
	if err != nil {
		return err
	}
	app.SignedRequestAuth = sreqAuth

	ssrfClient, err := security.NewSSRFSafeHTTPClient(security.SSRFSafeOptions{
		Timeout: 15 * time.Second,
		Auditor: auditor,
	})
	if err != nil {
		return err
	}
	app.SSRFSafeClient = ssrfClient

	if app.Router != nil {
		app.Router.Get("/api/security/audit", func(w http.ResponseWriter, r *http.Request) {
			if !app.requireSystemAdminIfConfigured(w, r, "security.audit.read") {
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metrics":       auditor.Snapshot(),
				"recent_events": auditor.RecentEvents(),
			})
		})
	}

	return nil
}

// VerifySecurityWebhook validates an incoming signed HTTP webhook request using the MVC app's
// active and rotated secrets plus single-use replay protection via rawgo-security.
func (a *App) VerifySecurityWebhook(r *http.Request) ([]byte, error) {
	return a.SecurityWebhookVerifier.VerifyRequest(r)
}

// SignOutboundServiceRequest signs an outbound service-to-service HTTP request using the active "mvc-default" key.
func (a *App) SignOutboundServiceRequest(r *http.Request) error {
	return a.SignedRequestAuth.SignRequest(r, "mvc-default")
}

// VerifyInboundServiceRequest verifies an inbound signed service-to-service HTTP request.
func (a *App) VerifyInboundServiceRequest(r *http.Request) (string, error) {
	return a.SignedRequestAuth.VerifyRequest(r)
}

// SafeRedirect validates targetURL against open-redirect attacks and redirects (or falls back to fallbackPath).
func (a *App) SafeRedirect(w http.ResponseWriter, r *http.Request, targetURL, fallbackPath string, status int, allowedExternalHosts ...string) {
	security.SafeRedirect(w, r, targetURL, fallbackPath, status, allowedExternalHosts...)
}

// VerifyUpload validates an uploaded file's name, extension, size, declared Content-Type,
// and magic-byte sniffed MIME type via rawgo-security.
func (a *App) VerifyUpload(filename, declaredContentType string, payload []byte, opts security.UploadPolicyOptions) (string, string, error) {
	return security.VerifyUploadContent(filename, declaredContentType, payload, opts)
}

// SecuritySnapshot returns the point-in-time SecurityMetricsSnapshot from the MVC app's SecurityAuditor.
func (a *App) SecuritySnapshot() security.SecurityMetricsSnapshot {
	if a.SecurityAuditor == nil {
		return security.SecurityMetricsSnapshot{}
	}
	return a.SecurityAuditor.Snapshot()
}
