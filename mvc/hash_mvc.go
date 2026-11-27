package mvc

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/hash"
	"github.com/ericsonweah/rawgo/primitives/router"
)

// DefaultWebhookHeader is the default HTTP header name inspected for webhook signatures.
const DefaultWebhookHeader = "X-RawGo-Signature"

// HashPassword hashes a plaintext password using the MVC application's configured
// rawgo-hash PasswordManager (Argon2id by default).
func (app *App) HashPassword(password string) (string, error) {
	return app.Passwords.Hash(password)
}

// VerifyPassword verifies a plaintext password against an encoded PHC or legacy password hash.
func (app *App) VerifyPassword(encodedHash, password string) (bool, error) {
	return app.Passwords.Verify(encodedHash, password)
}

// VerifyAndUpgradePassword verifies password against encodedHash and, if valid and older
// than the MVC application's current PasswordManager policy (e.g., migrating from
// security.PasswordHasher's PBKDF2-SHA256 format to Argon2id), returns a freshly upgraded hash.
func (app *App) VerifyAndUpgradePassword(encodedHash, password string) (matched bool, upgradedHash string, err error) {
	return app.Passwords.VerifyAndUpgrade(encodedHash, password)
}

// DeriveSubkey derives a domain-separated hash.SecretKey of keyLen bytes from the MVC
// application's root KeyHierarchy.
func (app *App) DeriveSubkey(purpose string, keyLen int) (hash.SecretKey, error) {
	return app.KeyHierarchy.Derive(purpose, keyLen)
}

// SignWebhook signs payload at timestamp ts using the MVC application's WebhookSigner
// ("t=<unix>,v1=<hex>" format).
func (app *App) SignWebhook(payload []byte, ts time.Time) (string, error) {
	return app.WebhookSigner.Sign(payload, ts)
}

// VerifyWebhookRequest reads the request body (up to MAX_UPLOAD_BYTES), verifies the signature
// in headerName (defaulting to DefaultWebhookHeader) against app.WebhookSigner, restores r.Body
// for downstream handlers, and records telemetry counters.
func (app *App) VerifyWebhookRequest(r *http.Request, headerName string, now time.Time) ([]byte, error) {
	if strings.TrimSpace(headerName) == "" {
		headerName = DefaultWebhookHeader
	}
	sigHeader := strings.TrimSpace(r.Header.Get(headerName))
	if sigHeader == "" {
		app.Metrics.Counter("rawgo_hash_webhook_failed_total").Inc()
		return nil, hash.ErrWebhookSignatureInvalid
	}
	maxBytes, _ := app.Config.Int("MAX_UPLOAD_BYTES", 5<<20)
	if maxBytes <= 0 {
		maxBytes = 5 << 20
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBytes)+1))
	if err != nil {
		app.Metrics.Counter("rawgo_hash_webhook_failed_total").Inc()
		return nil, err
	}
	if len(body) > maxBytes {
		app.Metrics.Counter("rawgo_hash_webhook_failed_total").Inc()
		return nil, hash.ErrLimitExceeded
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	if err := app.WebhookSigner.Verify(body, sigHeader, now); err != nil {
		app.Metrics.Counter("rawgo_hash_webhook_failed_total").Inc()
		return nil, err
	}
	app.Metrics.Counter("rawgo_hash_webhook_verified_total").Inc()
	return body, nil
}

// WebhookMiddleware returns a router.Middleware that authenticates incoming webhook requests
// using app.WebhookSigner and rejects invalid or expired signatures with HTTP 401 Unauthorized.
func (app *App) WebhookMiddleware(headerName string) router.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := app.VerifyWebhookRequest(r, headerName, time.Now().UTC()); err != nil {
				http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// GenerateManifest generates a deterministic file integrity manifest for rootDir using rawgo-hash.
func (app *App) GenerateManifest(ctx context.Context, rootDir string, opts ...hash.WalkOptions) (*hash.Manifest, error) {
	return hash.GenerateManifest(ctx, rootDir, opts...)
}
