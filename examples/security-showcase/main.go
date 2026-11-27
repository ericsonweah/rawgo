package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/security"
)

// SecurityShowcaseBundle wires the standalone rawgo-security v0.2.0 controls
// into an ordinary net/http application without any MVC dependency.
type SecurityShowcaseBundle struct {
	Auditor       *security.SecurityAuditor
	CSRF          *security.CSRFProtector
	CORS          *security.CORSPolicy
	RateLimiter   *security.TokenBucketLimiter
	Bulkhead      *security.ConcurrencyLimiter
	WebhookSigner *security.WebhookSigner
	WebhookVerify *security.WebhookVerifier
	SignedReqAuth *security.SignedRequestAuth
	PolicyEngine  *security.PolicyEngine
	Handler       http.Handler
}

// NewSecurityShowcase constructs a complete standalone HTTP handler protected by rawgo-security.
func NewSecurityShowcase() (*SecurityShowcaseBundle, error) {
	auditor := security.NewSecurityAuditor(128, nil)

	csrf, err := security.NewCSRFProtector(security.CSRFOptions{
		Secret:            []byte("showcase-csrf-secret-key-32bytes!"),
		EnforceSameOrigin: true,
		Auditor:           auditor,
	})
	if err != nil {
		return nil, err
	}

	cors, err := security.NewCORSPolicy(security.CORSOptions{
		AllowedOrigins:   []string{"https://*.rawgo.local", "https://app.rawgo.local"},
		AllowedMethods:   []string{"GET", "POST", "OPTIONS"},
		AllowedHeaders:   []string{"Content-Type", "X-CSRF-Token", "Authorization"},
		AllowCredentials: true,
		MaxAgeSeconds:    600,
		Auditor:          auditor,
	})
	if err != nil {
		return nil, err
	}

	tpe, err := security.NewTrustedProxyExtractor("127.0.0.1", "10.0.0.0/8")
	if err != nil {
		return nil, err
	}

	rateLimiter := security.NewTokenBucketLimiter(security.TokenBucketOptions{
		RatePerSecond: 50,
		Burst:         20,
		TrustedProxy:  tpe,
		Auditor:       auditor,
	})

	bulkhead := security.NewConcurrencyLimiter(security.ConcurrencyLimitOptions{
		MaxInFlight:  64,
		MaxPerKey:    16,
		TrustedProxy: tpe,
		Auditor:      auditor,
	})

	whSecret := []byte("showcase-webhook-signing-secret-v1")
	whSigner, err := security.NewWebhookSigner(whSecret)
	if err != nil {
		return nil, err
	}
	whVerify, err := security.NewWebhookVerifier(security.WebhookVerifierOptions{
		Secrets:    [][]byte{whSecret},
		Tolerance:  5 * time.Minute,
		NonceStore: security.NewNonceStore(4096),
		Auditor:    auditor,
	})
	if err != nil {
		return nil, err
	}

	sreqAuth, err := security.NewSignedRequestAuth(security.SignedRequestOptions{
		Keys: map[string][]byte{
			"ledger-svc-v1": []byte("showcase-internal-service-secret!"),
		},
		Tolerance: 5 * time.Minute,
		Auditor:   auditor,
	})
	if err != nil {
		return nil, err
	}

	policyEngine, err := security.NewPolicyEngine(
		auditor,
		security.PolicyRule{
			ID:           "audit-deprecated-endpoint",
			PathPrefixes: []string{"/api/v0/"},
			Mode:         security.ModeReportOnly,
			Evaluate: func(r *http.Request) error {
				return fmt.Errorf("deprecated v0 endpoint accessed")
			},
		},
	)
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()

	// 1. Browser form endpoint protected by CSP Nonce + BREACH-masked CSRF
	mux.Handle("/security/form", csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := security.CSPNonceFromContext(r.Context())
		maskedCSRF := security.MaskedCSRFTokenFromContext(r.Context())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><head><script nonce="%s">window.__READY=true;</script></head><body><form method="POST" action="/security/transfer"><input type="hidden" name="_csrf" value="%s"></form></body></html>`, nonce, maskedCSRF)
	})))

	// 2. State-changing transfer endpoint with CSRF + SafeRedirect
	mux.Handle("/security/transfer", csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextURL := r.URL.Query().Get("next")
		security.SafeRedirect(w, r, nextURL, "/dashboard", http.StatusSeeOther, "trusted.rawgo.local")
	})))

	// 3. Replay-protected Webhook receiver
	mux.HandleFunc("/webhooks/payment", func(w http.ResponseWriter, r *http.Request) {
		payload, err := whVerify.VerifyRequest(r)
		if err != nil {
			http.Error(w, "invalid webhook: "+err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	})

	// 4. Signed service-to-service endpoint
	mux.Handle("/internal/ledger", sreqAuth.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"settled"}`))
	})))

	// 5. Magic-byte verified upload endpoint
	mux.HandleFunc("/uploads/avatar", func(w http.ResponseWriter, r *http.Request) {
		filename := r.Header.Get("X-Upload-Filename")
		declaredType := r.Header.Get("Content-Type")
		data, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
		if err != nil {
			http.Error(w, "failed to read upload", http.StatusBadRequest)
			return
		}
		detectedMIME, safeName, err := security.VerifyUploadContent(filename, declaredType, data, security.UploadPolicyOptions{
			AllowedExtensions:    []string{".png", ".jpg"},
			AllowedMIMETypes:     []string{"image/png", "image/jpeg"},
			RequireDeclaredMatch: true,
			RejectEmpty:          true,
			MaxBytes:             1 << 20,
		})
		if err != nil {
			http.Error(w, "upload rejected: "+err.Error(), http.StatusUnsupportedMediaType)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"safe_filename": safeName,
			"detected_mime": detectedMIME,
		})
	})

	// 6. Security metrics & audit snapshot
	mux.HandleFunc("/security/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metrics":       auditor.Snapshot(),
			"recent_events": len(auditor.RecentEvents()),
		})
	})

	// Compose global security middleware stack
	secHeaders := security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{
		HSTSMaxAgeSeconds:         31536000,
		HSTSIncludeSubDomains:     true,
		ForceHSTS:                 true,
		CrossOriginOpenerPolicy:   "same-origin",
		CrossOriginResourcePolicy: "same-origin",
		EnableCSPNonce:            true,
	})
	budget := security.RequestBudgetMiddleware(security.RequestBudgetOptions{
		MaxBodyBytes:   2 << 20,
		MaxHeaderBytes: 16384,
		RequestTimeout: 5 * time.Second,
		Auditor:        auditor,
	})
	hostGuard := security.HostValidationMiddleware([]string{"app.rawgo.local", "*.rawgo.local", "example.com"}, auditor)

	fullHandler := hostGuard(
		secHeaders(
			cors.Middleware(
				budget(
					bulkhead.Middleware()(
						rateLimiter.Middleware()(
							policyEngine.Middleware(mux),
						),
					),
				),
			),
		),
	)

	return &SecurityShowcaseBundle{
		Auditor:       auditor,
		CSRF:          csrf,
		CORS:          cors,
		RateLimiter:   rateLimiter,
		Bulkhead:      bulkhead,
		WebhookSigner: whSigner,
		WebhookVerify: whVerify,
		SignedReqAuth: sreqAuth,
		PolicyEngine:  policyEngine,
		Handler:       fullHandler,
	}, nil
}

func runSmoke() error {
	bundle, err := NewSecurityShowcase()
	if err != nil {
		return err
	}

	// 1. GET /security/form -> verify CSP nonce and BREACH-masked CSRF token
	getReq := httptest.NewRequest(http.MethodGet, "https://app.rawgo.local/security/form", nil)
	getReq.Host = "app.rawgo.local"
	getRec := httptest.NewRecorder()
	bundle.Handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		return fmt.Errorf("GET /security/form status=%d", getRec.Code)
	}
	cookies := getRec.Result().Cookies()
	if len(cookies) == 0 {
		return fmt.Errorf("missing CSRF cookie on GET /security/form")
	}
	body := getRec.Body.String()
	const marker = `name="_csrf" value="`
	idx := strings.Index(body, marker)
	if idx < 0 {
		return fmt.Errorf("missing _csrf hidden input in body: %s", body)
	}
	rest := body[idx+len(marker):]
	endIdx := strings.IndexByte(rest, '"')
	maskedToken := rest[:endIdx]

	// 2. POST /security/transfer with BREACH-masked token and open-redirect attempt -> safely redirects to /dashboard
	postReq := httptest.NewRequest(http.MethodPost, "https://app.rawgo.local/security/transfer?next=//evil.attacker.org/phish", nil)
	postReq.Host = "app.rawgo.local"
	postReq.Header.Set("Origin", "https://app.rawgo.local")
	postReq.Header.Set("X-CSRF-Token", maskedToken)
	postReq.AddCookie(cookies[0])
	postRec := httptest.NewRecorder()
	bundle.Handler.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusSeeOther || postRec.Header().Get("Location") != "/dashboard" {
		return fmt.Errorf("expected SafeRedirect fallback to /dashboard, got status=%d loc=%q", postRec.Code, postRec.Header().Get("Location"))
	}

	// 3. POST /webhooks/payment with valid signature -> 200 OK; replay -> 401 Unauthorized
	whBody := []byte(`{"id":"evt_smoke_1","amount":9900}`)
	whSig := bundle.WebhookSigner.SignPayloadWithID("evt_smoke_1", time.Now().UTC(), whBody)
	whReq := httptest.NewRequest(http.MethodPost, "https://app.rawgo.local/webhooks/payment", bytes.NewReader(whBody))
	whReq.Host = "app.rawgo.local"
	whReq.Header.Set("X-Webhook-Signature", whSig)
	whRec := httptest.NewRecorder()
	bundle.Handler.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusOK {
		return fmt.Errorf("webhook verify status=%d: %s", whRec.Code, whRec.Body.String())
	}

	whReplay := httptest.NewRequest(http.MethodPost, "https://app.rawgo.local/webhooks/payment", bytes.NewReader(whBody))
	whReplay.Host = "app.rawgo.local"
	whReplay.Header.Set("X-Webhook-Signature", whSig)
	whReplayRec := httptest.NewRecorder()
	bundle.Handler.ServeHTTP(whReplayRec, whReplay)
	if whReplayRec.Code != http.StatusUnauthorized {
		return fmt.Errorf("webhook replay status=%d, want 401", whReplayRec.Code)
	}

	// 4. POST /internal/ledger with SignedRequestAuth -> 200 OK
	sreq := httptest.NewRequest(http.MethodPost, "https://app.rawgo.local/internal/ledger?account=acct_1", strings.NewReader(`{"credit":500}`))
	sreq.Host = "app.rawgo.local"
	if err := bundle.SignedReqAuth.SignRequest(sreq, "ledger-svc-v1"); err != nil {
		return err
	}
	sreqRec := httptest.NewRecorder()
	bundle.Handler.ServeHTTP(sreqRec, sreq)
	if sreqRec.Code != http.StatusOK {
		return fmt.Errorf("signed request status=%d", sreqRec.Code)
	}

	// 5. POST /uploads/avatar with genuine PNG magic bytes -> 200 OK
	pngData := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{0}, 32)...)
	upReq := httptest.NewRequest(http.MethodPost, "https://app.rawgo.local/uploads/avatar", bytes.NewReader(pngData))
	upReq.Host = "app.rawgo.local"
	upReq.Header.Set("X-Upload-Filename", "../profile photo.png")
	upReq.Header.Set("Content-Type", "image/png")
	upRec := httptest.NewRecorder()
	bundle.Handler.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK || !strings.Contains(upRec.Body.String(), `"profile_photo.png"`) {
		return fmt.Errorf("upload status=%d body=%s", upRec.Code, upRec.Body.String())
	}

	fmt.Println("security-showcase smoke test passed: all browser, webhook, signed-request, and upload controls verified")
	return nil
}

func main() {
	smoke := flag.Bool("smoke", false, "run self-contained security showcase verification and exit")
	addr := flag.String("addr", "127.0.0.1:8096", "HTTP listen address")
	flag.Parse()

	if *smoke {
		if err := runSmoke(); err != nil {
			fmt.Fprintf(os.Stderr, "smoke test failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	bundle, err := NewSecurityShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "startup failed: %v\n", err)
		os.Exit(1)
	}
	srv := &http.Server{
		Addr:              *addr,
		Handler:           bundle.Handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Printf("rawgo-security showcase listening on http://%s\n", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
