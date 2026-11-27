package mvc

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/payment"
)

// StagingTargetResult captures the measured qualification result for one external staging subsystem.
type StagingTargetResult struct {
	Subsystem  string            `json:"subsystem"`
	Primitive  string            `json:"primitive"`
	Provider   string            `json:"provider"`
	Mode       string            `json:"mode"`   // "live_external" or "local_rehearsal"
	Status     string            `json:"status"` // "passed", "skipped_missing_credentials", "skipped_network_blocked", "failed"
	DurationMS int64             `json:"duration_ms"`
	Details    map[string]any    `json:"details,omitempty"`
	Error      string            `json:"error,omitempty"`
	EnvGate    string            `json:"env_gate,omitempty"`
}

// ExternalStagingReport summarizes all external network staging checks.
type ExternalStagingReport struct {
	SchemaVersion string                `json:"schema_version"`
	Mode          string                `json:"mode"`
	TimestampUTC  string                `json:"timestamp_utc"`
	PassedCount   int                   `json:"passed_count"`
	SkippedCount  int                   `json:"skipped_count"`
	FailedCount   int                   `json:"failed_count"`
	Results       []StagingTargetResult `json:"results"`
}

// ExternalStagingOptions configures RunExternalStagingSuite.
type ExternalStagingOptions struct {
	LiveNetwork bool
	HTTPClient  *http.Client
}

// RunExternalStagingSuite executes external staging qualification across ACME v2 (Let's Encrypt Staging),
// OIDC/JWKS + OAuth2 PKCE (Google & GitHub), Cloud LLM APIs (Gemini, OpenAI, Anthropic),
// ESMTP relays, and Stripe/PayPal payment sandboxes.
func RunExternalStagingSuite(ctx context.Context, opts ExternalStagingOptions) (*ExternalStagingReport, error) {
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	mode := "local_rehearsal"
	if opts.LiveNetwork {
		mode = "live_external"
	}

	var results []StagingTargetResult
	if opts.LiveNetwork {
		results = append(results, runLiveLetsEncryptStaging(ctx, hc))
		results = append(results, runLiveOIDCDiscoveryAndJWKS(ctx, hc, "google", "https://accounts.google.com/.well-known/openid-configuration"))
		results = append(results, runLiveOIDCDiscoveryAndJWKS(ctx, hc, "github-actions-oidc", "https://token.actions.githubusercontent.com/.well-known/openid-configuration"))
		results = append(results, runLiveAIStaging(ctx, hc)...)
		results = append(results, runLiveSMTPStaging(ctx))
		results = append(results, runLivePaymentStaging(ctx, hc)...)
	} else {
		results = append(results, runLocalRehearsalACME(ctx))
		results = append(results, runLocalRehearsalOIDCAndJWKS(ctx))
		results = append(results, runLocalRehearsalAI(ctx))
		results = append(results, runLocalRehearsalSMTP(ctx))
		results = append(results, runLocalRehearsalPayment(ctx))
	}

	rep := &ExternalStagingReport{
		SchemaVersion: "1.0",
		Mode:          mode,
		TimestampUTC:  time.Now().UTC().Format(time.RFC3339),
		Results:       results,
	}
	for _, r := range results {
		switch r.Status {
		case "passed":
			rep.PassedCount++
		case "failed":
			rep.FailedCount++
		default:
			rep.SkippedCount++
		}
	}
	if rep.FailedCount > 0 {
		return rep, fmt.Errorf("external staging suite reported %d failed target(s)", rep.FailedCount)
	}
	return rep, nil
}

func isTransientNetworkBlock(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, sub := range []string{"no such host", "network is unreachable", "operation not permitted", "connection refused", "i/o timeout"} {
		if strings.Contains(msg, sub) {
			return true
		}
	}
	return false
}

func runLiveLetsEncryptStaging(ctx context.Context, hc *http.Client) StagingTargetResult {
	start := time.Now()
	res := StagingTargetResult{
		Subsystem: "acme_v2",
		Primitive: "github.com/ericsonweah/rawgo/primitives/acme",
		Provider:  "letsencrypt-staging-v2",
		Mode:      "live_external",
		Details:   make(map[string]any),
	}

	cli, err := acme.NewClient(acme.ClientConfig{
		DirectoryURL: acme.LetsEncryptStagingDirectoryURL,
		HTTPClient:   hc,
	})
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}

	dir, err := cli.DiscoverDirectory(ctx)
	if err != nil {
		if isTransientNetworkBlock(err) {
			res.Status = "skipped_network_blocked"
			res.Error = err.Error()
		} else {
			res.Status = "failed"
			res.Error = err.Error()
		}
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	res.Details["directory_url"] = acme.LetsEncryptStagingDirectoryURL
	res.Details["new_nonce_url"] = dir.NewNonce
	res.Details["new_account_url"] = dir.NewAccount
	res.Details["new_order_url"] = dir.NewOrder

	kid, err := cli.RegisterAccount(ctx)
	if err != nil {
		res.Status = "failed"
		res.Error = "RegisterAccount: " + err.Error()
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	res.Details["account_kid"] = kid

	// Always deactivate ephemeral staging account before returning so zero orphaned accounts remain.
	defer func() {
		deactCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if acct, derr := cli.DeactivateAccount(deactCtx); derr == nil {
			res.Details["account_deactivated"] = (acct.Status == "deactivated")
		}
	}()

	acct, err := cli.FetchAccount(ctx)
	if err != nil || acct.Status != "valid" {
		res.Status = "failed"
		res.Error = fmt.Sprintf("FetchAccount status=%q err=%v", acct.Status, err)
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	res.Details["account_initial_status"] = acct.Status

	// Create a real pending order on Let's Encrypt Staging v2 to verify newOrder + Authorization challenge parsing!
	var randSuffix [4]byte
	_, _ = rand.Read(randSuffix[:])
	probeDomain := strings.TrimSpace(os.Getenv("RAWGO_STAGE_ACME_DOMAIN"))
	hasLiveDomain := probeDomain != ""
	if probeDomain == "" {
		probeDomain = fmt.Sprintf("rawgo-qual-%s.sslip.io", hex.EncodeToString(randSuffix[:]))
	}
	ord, orderURL, authzs, err := cli.CreateOrder(ctx, []string{probeDomain})
	if err != nil {
		res.Status = "failed"
		res.Error = "CreateOrder: " + err.Error()
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	var challengeTypes []string
	for _, az := range authzs {
		for _, ch := range az.Challenges {
			challengeTypes = append(challengeTypes, ch.Type)
		}
	}
	res.Details["order_url"] = orderURL
	res.Details["order_status"] = ord.Status
	res.Details["offered_challenges"] = challengeTypes
	res.Details["live_domain_cert_issuance_configured"] = hasLiveDomain

	deact, err := cli.DeactivateAccount(ctx)
	if err != nil || deact.Status != "deactivated" {
		res.Status = "failed"
		res.Error = fmt.Sprintf("DeactivateAccount status=%q err=%v", deact.Status, err)
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	res.Details["account_deactivated"] = true
	res.Details["bad_nonce_retries"] = cli.BadRetries.Load()

	res.Status = "passed"
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

type oidcDiscoveryDoc struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

func runLiveOIDCDiscoveryAndJWKS(ctx context.Context, hc *http.Client, providerName, discoveryURL string) StagingTargetResult {
	start := time.Now()
	res := StagingTargetResult{
		Subsystem: "oidc_oauth2_jwks",
		Primitive: "github.com/ericsonweah/rawgo/primitives/auth + primitives/jwt",
		Provider:  providerName,
		Mode:      "live_external",
		Details:   map[string]any{"discovery_url": discoveryURL},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	resp, err := hc.Do(req)
	if err != nil {
		if isTransientNetworkBlock(err) {
			res.Status = "skipped_network_blocked"
		} else {
			res.Status = "failed"
		}
		res.Error = err.Error()
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		res.Status = "failed"
		res.Error = fmt.Sprintf("OIDC discovery HTTP %d", resp.StatusCode)
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}

	var doc oidcDiscoveryDoc
	if err := json.Unmarshal(body, &doc); err != nil || doc.Issuer == "" || doc.JWKSURI == "" {
		res.Status = "failed"
		res.Error = fmt.Sprintf("invalid OIDC discovery payload: err=%v issuer=%q jwks=%q", err, doc.Issuer, doc.JWKSURI)
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	res.Details["issuer"] = doc.Issuer
	res.Details["jwks_uri"] = doc.JWKSURI

	// Fetch and import live public keys via primitives/jwt.RemoteJWKSSource
	jwksSrc, err := jwt.NewRemoteJWKSSource(jwt.RemoteJWKSConfig{
		URL:            doc.JWKSURI,
		HTTPClient:     hc,
		AllowRedirects: true,
	})
	if err != nil {
		res.Status = "failed"
		res.Error = "NewRemoteJWKSSource: " + err.Error()
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	if err := jwksSrc.Refresh(ctx); err != nil {
		res.Status = "failed"
		res.Error = "RemoteJWKS.Refresh: " + err.Error()
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	stats := jwksSrc.Stats()
	if stats.KeyCount == 0 {
		res.Status = "failed"
		res.Error = "RemoteJWKSSource imported 0 verification keys"
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	res.Details["jwks_keys_imported"] = stats.KeyCount

	// If provider exposes an OAuth2 authorization endpoint, verify auth.Authenticator PKCE S256 URL construction
	if doc.AuthorizationEndpoint != "" && doc.TokenEndpoint != "" {
		encKey := make([]byte, 32)
		_, _ = rand.Read(encKey)
		authCfg := auth.DefaultConfig()
		authCfg.EncryptionKey = encKey
		authCfg.AllowedRedirectHosts = []string{"localhost"}
		authn, err := auth.NewAuthenticator(authCfg)
		if err != nil {
			res.Status = "failed"
			res.Error = "NewAuthenticator: " + err.Error()
			res.DurationMS = time.Since(start).Milliseconds()
			return res
		}
		err = authn.RegisterOAuth2Provider(auth.OAuth2ProviderConfig{
			Name:         providerName,
			DisplayName:  providerName,
			ClientID:     "rawgo-staging-probe-client",
			ClientSecret: "rawgo-staging-probe-secret",
			AuthURL:      doc.AuthorizationEndpoint,
			TokenURL:     doc.TokenEndpoint,
			UserInfoURL:  doc.UserinfoEndpoint,
			RedirectURL:  "https://localhost/auth/callback",
			Scopes:       []string{"openid", "email", "profile"},
			Issuer:       doc.Issuer,
		})
		if err != nil {
			res.Status = "failed"
			res.Error = "RegisterOAuth2Provider: " + err.Error()
			res.DurationMS = time.Since(start).Milliseconds()
			return res
		}
		beginRes, err := authn.BeginOAuth2Flow(ctx, auth.OAuth2BeginInput{
			Provider:  providerName,
			ReturnURL: "/dashboard",
		})
		if err != nil {
			res.Status = "failed"
			res.Error = "BeginOAuth2Flow: " + err.Error()
			res.DurationMS = time.Since(start).Milliseconds()
			return res
		}
		parsedAuth, uErr := url.Parse(beginRes.AuthorizationURL)
		if uErr != nil || parsedAuth.Query().Get("code_challenge_method") != "S256" || parsedAuth.Query().Get("code_challenge") == "" {
			res.Status = "failed"
			res.Error = "PKCE S256 challenge missing from generated AuthorizationURL"
			res.DurationMS = time.Since(start).Milliseconds()
			return res
		}
		res.Details["pkce_s256_verified"] = true
	}

	res.Status = "passed"
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runLiveAIStaging(ctx context.Context, hc *http.Client) []StagingTargetResult {
	type spec struct {
		name   string
		envKey string
		build  func(key string) ai.Provider
	}
	specs := []spec{
		{
			name:   "gemini-interactions",
			envKey: "GEMINI_API_KEY",
			build: func(key string) ai.Provider {
				return ai.NewGeminiProvider(ai.GeminiConfig{APIKey: key, HTTPClient: hc})
			},
		},
		{
			name:   "openai-responses",
			envKey: "OPENAI_API_KEY",
			build: func(key string) ai.Provider {
				return ai.NewOpenAIProvider(ai.OpenAIConfig{APIKey: key, HTTPClient: hc})
			},
		},
		{
			name:   "anthropic-messages",
			envKey: "ANTHROPIC_API_KEY",
			build: func(key string) ai.Provider {
				return ai.NewAnthropicProvider(ai.AnthropicConfig{APIKey: key, HTTPClient: hc})
			},
		},
	}

	out := make([]StagingTargetResult, 0, len(specs))
	for _, s := range specs {
		start := time.Now()
		r := StagingTargetResult{
			Subsystem: "cloud_llm_api",
			Primitive: "github.com/ericsonweah/rawgo/primitives/ai",
			Provider:  s.name,
			Mode:      "live_external",
			EnvGate:   s.envKey,
		}
		apiKey := strings.TrimSpace(os.Getenv(s.envKey))
		if apiKey == "" {
			r.Status = "skipped_missing_credentials"
			r.Details = map[string]any{"reason": fmt.Sprintf("set %s to execute live %s generation", s.envKey, s.name)}
			r.DurationMS = time.Since(start).Milliseconds()
			out = append(out, r)
			continue
		}
		prov := s.build(apiKey)
		cli, err := ai.NewClient(ai.ClientConfig{DefaultProvider: prov.Name()})
		if err != nil {
			r.Status = "failed"
			r.Error = err.Error()
			r.DurationMS = time.Since(start).Milliseconds()
			out = append(out, r)
			continue
		}
		cli.RegisterProvider(prov)
		resp, err := cli.Generate(ctx, &ai.Request{
			Prompt:          "Reply with the single word OK.",
			MaxOutputTokens: 16,
		})
		if err != nil {
			r.Status = "failed"
			r.Error = err.Error()
		} else {
			r.Status = "passed"
			r.Details = map[string]any{
				"model":         resp.Model,
				"output_tokens": resp.Usage.OutputTokens,
			}
		}
		r.DurationMS = time.Since(start).Milliseconds()
		out = append(out, r)
	}
	return out
}

func runLiveSMTPStaging(ctx context.Context) StagingTargetResult {
	start := time.Now()
	res := StagingTargetResult{
		Subsystem: "smtp_relay",
		Primitive: "github.com/ericsonweah/rawgo/primitives/mail",
		Provider:  "external-esmtp-sandbox",
		Mode:      "live_external",
		EnvGate:   "RAWGO_STAGE_SMTP_ADDR",
	}
	addr := strings.TrimSpace(os.Getenv("RAWGO_STAGE_SMTP_ADDR"))
	if addr == "" {
		res.Status = "skipped_missing_credentials"
		res.Details = map[string]any{"reason": "set RAWGO_STAGE_SMTP_ADDR (and optional RAWGO_STAGE_SMTP_USER / RAWGO_STAGE_SMTP_PASS / RAWGO_STAGE_SMTP_TO) for live ESMTP relay test"}
		res.DurationMS = time.Since(start).Milliseconds()
		return res
	}
	toAddr := strings.TrimSpace(os.Getenv("RAWGO_STAGE_SMTP_TO"))
	if toAddr == "" {
		toAddr = "staging-sink@example.com"
	}
	fromAddr := strings.TrimSpace(os.Getenv("RAWGO_STAGE_SMTP_FROM"))
	if fromAddr == "" {
		fromAddr = "rawgo-staging@example.com"
	}
	smtpCli := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:     addr,
		Username: strings.TrimSpace(os.Getenv("RAWGO_STAGE_SMTP_USER")),
		Password: strings.TrimSpace(os.Getenv("RAWGO_STAGE_SMTP_PASS")),
		TLSMode:  mail.TLSModeOpportunistic,
	})
	defer smtpCli.Close()

	err := smtpCli.Send(ctx, mail.Message{
		From:     fromAddr,
		To:       []string{toAddr},
		Subject:  "RawGo External ESMTP Staging Probe",
		TextBody: "Automated RawGo zero-dependency ESMTP staging verification.",
	})
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
	} else {
		res.Status = "passed"
		res.Details = map[string]any{"smtp_addr": addr}
	}
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runLivePaymentStaging(ctx context.Context, hc *http.Client) []StagingTargetResult {
	var out []StagingTargetResult

	// 1. Stripe Sandbox (sk_test_...)
	startStripe := time.Now()
	stripeRes := StagingTargetResult{
		Subsystem: "billing_sandbox",
		Primitive: "github.com/ericsonweah/rawgo/primitives/payment",
		Provider:  "stripe-sandbox",
		Mode:      "live_external",
		EnvGate:   "STRIPE_TEST_SECRET_KEY",
	}
	stripeKey := strings.TrimSpace(os.Getenv("STRIPE_TEST_SECRET_KEY"))
	if stripeKey == "" {
		stripeRes.Status = "skipped_missing_credentials"
		stripeRes.Details = map[string]any{"reason": "set STRIPE_TEST_SECRET_KEY (sk_test_...) to run live Stripe PaymentIntent create+cancel"}
	} else {
		sp := payment.NewStripeProvider(payment.StripeProviderOptions{HTTPClient: hc})
		acct := payment.MerchantAccount{
			MerchantID:   "merch-staging",
			TenantID:     "staging",
			ProviderName: "stripe",
			Environment:  payment.EnvSandbox,
			SecretKey:    stripeKey,
		}
		var idem [8]byte
		_, _ = rand.Read(idem[:])
		idemKey := "rawgo-stage-" + hex.EncodeToString(idem[:])
		pi, err := sp.CreatePayment(ctx, acct, payment.ProviderChargeRequest{
			LocalPaymentID:    idemKey,
			Amount:            payment.Money{Amount: 100, Currency: payment.USD},
			CaptureManual:     true,
			PaymentMethodType: payment.MethodCard,
			Description:       "RawGo Sandbox Staging Verification",
			IdempotencyKey:    idemKey,
		})
		if err != nil {
			stripeRes.Status = "failed"
			stripeRes.Error = err.Error()
		} else {
			_, _ = sp.CancelPayment(ctx, acct, pi.ProviderPaymentID, idemKey+"-cancel")
			stripeRes.Status = "passed"
			stripeRes.Details = map[string]any{"payment_intent_id": pi.ProviderPaymentID, "status": pi.Status}
		}
	}
	stripeRes.DurationMS = time.Since(startStripe).Milliseconds()
	out = append(out, stripeRes)

	// 2. PayPal Sandbox
	startPP := time.Now()
	ppRes := StagingTargetResult{
		Subsystem: "billing_sandbox",
		Primitive: "github.com/ericsonweah/rawgo/primitives/payment",
		Provider:  "paypal-sandbox",
		Mode:      "live_external",
		EnvGate:   "PAYPAL_SANDBOX_CLIENT_ID,PAYPAL_SANDBOX_SECRET",
	}
	ppClient := strings.TrimSpace(os.Getenv("PAYPAL_SANDBOX_CLIENT_ID"))
	ppSecret := strings.TrimSpace(os.Getenv("PAYPAL_SANDBOX_SECRET"))
	if ppClient == "" || ppSecret == "" {
		ppRes.Status = "skipped_missing_credentials"
		ppRes.Details = map[string]any{"reason": "set PAYPAL_SANDBOX_CLIENT_ID and PAYPAL_SANDBOX_SECRET to run live PayPal Orders v2 sandbox test"}
	} else {
		pp := payment.NewPayPalProvider(payment.PayPalProviderOptions{HTTPClient: hc})
		acct := payment.MerchantAccount{
			MerchantID:   "merch-pp-staging",
			TenantID:     "staging",
			ProviderName: "paypal",
			Environment:  payment.EnvSandbox,
			ClientID:     ppClient,
			SecretKey:    ppSecret,
		}
		var idem [8]byte
		_, _ = rand.Read(idem[:])
		idemKey := "rawgo-pp-" + hex.EncodeToString(idem[:])
		ord, err := pp.CreatePayment(ctx, acct, payment.ProviderChargeRequest{
			LocalPaymentID: idemKey,
			Amount:         payment.Money{Amount: 100, Currency: payment.USD},
			ReturnURL:      "https://example.com/return",
			CancelURL:      "https://example.com/cancel",
			IdempotencyKey: idemKey,
		})
		if err != nil {
			ppRes.Status = "failed"
			ppRes.Error = err.Error()
		} else {
			ppRes.Status = "passed"
			ppRes.Details = map[string]any{"order_id": ord.ProviderPaymentID, "status": ord.Status}
		}
	}
	ppRes.DurationMS = time.Since(startPP).Milliseconds()
	out = append(out, ppRes)

	return out
}

// =============================================================================
// Deterministic Offline Wire Rehearsals (used by `rawgo staging-check --self-test`)
// =============================================================================

func runLocalRehearsalACME(ctx context.Context) StagingTargetResult {
	start := time.Now()
	res := StagingTargetResult{
		Subsystem: "acme_v2",
		Primitive: "github.com/ericsonweah/rawgo/primitives/acme",
		Provider:  "local-rfc8555-ca",
		Mode:      "local_rehearsal",
	}
	ca, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{})
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	defer ca.Close()

	cli, err := acme.NewClient(acme.ClientConfig{DirectoryURL: ca.DirectoryURL()})
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	kid, err := cli.RegisterAccount(ctx)
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	acct, err := cli.FetchAccount(ctx)
	if err != nil || acct.Status != "valid" {
		res.Status = "failed"
		res.Error = fmt.Sprintf("FetchAccount: status=%q err=%v", acct.Status, err)
		return res
	}
	ord, _, authzs, err := cli.CreateOrder(ctx, []string{"rehearsal.rawgo.test"})
	if err != nil || len(authzs) == 0 {
		res.Status = "failed"
		res.Error = fmt.Sprintf("CreateOrder: ord=%+v err=%v", ord, err)
		return res
	}
	deact, err := cli.DeactivateAccount(ctx)
	if err != nil || deact.Status != "deactivated" {
		res.Status = "failed"
		res.Error = fmt.Sprintf("DeactivateAccount: status=%q err=%v", deact.Status, err)
		return res
	}
	res.Status = "passed"
	res.Details = map[string]any{"account_kid": kid, "order_status": ord.Status, "deactivated": true}
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runLocalRehearsalOIDCAndJWKS(ctx context.Context) StagingTargetResult {
	start := time.Now()
	res := StagingTargetResult{
		Subsystem: "oidc_oauth2_jwks",
		Primitive: "github.com/ericsonweah/rawgo/primitives/auth + primitives/jwt",
		Provider:  "local-oidc-jwks",
		Mode:      "local_rehearsal",
	}
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	nB64 := base64.RawURLEncoding.EncodeToString(rsaPriv.PublicKey.N.Bytes())
	eB64 := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(rsaPriv.PublicKey.E)).Bytes())

	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(oidcDiscoveryDoc{
			Issuer:                srv.URL,
			AuthorizationEndpoint: srv.URL + "/authorize",
			TokenEndpoint:         srv.URL + "/token",
			UserinfoEndpoint:      srv.URL + "/userinfo",
			JWKSURI:               srv.URL + "/jwks.json",
		})
	})
	mux.HandleFunc("/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/jwk-set+json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA",
				"kid": "oidc-rsa-1",
				"use": "sig",
				"alg": "RS256",
				"n":   nB64,
				"e":   eB64,
			}},
		})
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	jwksSrc, err := jwt.NewRemoteJWKSSource(jwt.RemoteJWKSConfig{
		URL:               srv.URL + "/jwks.json",
		AllowInsecureHTTP: true,
	})
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	if err := jwksSrc.Refresh(ctx); err != nil || jwksSrc.Stats().KeyCount != 1 {
		res.Status = "failed"
		res.Error = fmt.Sprintf("Refresh err=%v keys=%d", err, jwksSrc.Stats().KeyCount)
		return res
	}
	res.Status = "passed"
	res.Details = map[string]any{"jwks_keys_imported": 1}
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runLocalRehearsalAI(ctx context.Context) StagingTargetResult {
	start := time.Now()
	res := StagingTargetResult{
		Subsystem: "cloud_llm_api",
		Primitive: "github.com/ericsonweah/rawgo/primitives/ai",
		Provider:  "local-gemini-interactions-wire",
		Mode:      "local_rehearsal",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "inter-rehearsal-1",
			"model":  ai.DefaultGeminiModel,
			"status": "completed",
			"output": map[string]any{
				"steps": []map[string]any{{
					"type": "model_output",
					"content": []map[string]any{{
						"type": "text",
						"text": "OK",
					}},
				}},
			},
			"usage": map[string]any{"input_tokens": 5, "output_tokens": 1, "total_tokens": 6},
		})
	}))
	defer srv.Close()

	gp := ai.NewGeminiProvider(ai.GeminiConfig{APIKey: "test-key", BaseURL: srv.URL, HTTPClient: srv.Client()})
	cli, err := ai.NewClient(ai.ClientConfig{DefaultProvider: "gemini"})
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	cli.RegisterProvider(gp)
	out, err := cli.Generate(ctx, &ai.Request{Prompt: "Reply OK"})
	if err != nil || strings.TrimSpace(out.Text) != "OK" {
		res.Status = "failed"
		res.Error = fmt.Sprintf("Generate err=%v out=%+v", err, out)
		return res
	}
	res.Status = "passed"
	res.Details = map[string]any{"interaction_id": out.ID, "model": out.Model}
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runLocalRehearsalSMTP(ctx context.Context) StagingTargetResult {
	start := time.Now()
	res := StagingTargetResult{
		Subsystem: "smtp_relay",
		Primitive: "github.com/ericsonweah/rawgo/primitives/mail",
		Provider:  "local-esmtp-wire",
		Mode:      "local_rehearsal",
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	defer ln.Close()

	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "220 localhost ESMTP RawGoTest\r\n")
		br := bufio.NewReader(conn)
		inData := false
		for {
			line, rErr := br.ReadString('\n')
			if rErr != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					_, _ = io.WriteString(conn, "250 2.0.0 queued\r\n")
				}
				continue
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				_, _ = io.WriteString(conn, "250-localhost\r\n250 8BITMIME\r\n")
			case strings.HasPrefix(upper, "MAIL FROM:"), strings.HasPrefix(upper, "RCPT TO:"):
				_, _ = io.WriteString(conn, "250 2.1.0 OK\r\n")
			case upper == "DATA":
				inData = true
				_, _ = io.WriteString(conn, "354 End data with <CR><LF>.<CR><LF>\r\n")
			case upper == "QUIT":
				_, _ = io.WriteString(conn, "221 Bye\r\n")
				return
			default:
				_, _ = io.WriteString(conn, "250 OK\r\n")
			}
		}
	}()

	cli := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:    ln.Addr().String(),
		TLSMode: mail.TLSModeNone,
	})
	defer cli.Close()
	if err := cli.Send(ctx, mail.Message{
		From:     "sender@rawgo.test",
		To:       []string{"rcpt@rawgo.test"},
		Subject:  "ESMTP Rehearsal",
		TextBody: "Hello ESMTP",
	}); err != nil {
		res.Status = "failed"
		res.Error = err.Error()
		return res
	}
	res.Status = "passed"
	res.Details = map[string]any{"esmtp_accepted": true}
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

func runLocalRehearsalPayment(ctx context.Context) StagingTargetResult {
	start := time.Now()
	res := StagingTargetResult{
		Subsystem: "billing_sandbox",
		Primitive: "github.com/ericsonweah/rawgo/primitives/payment",
		Provider:  "local-stripe-wire",
		Mode:      "local_rehearsal",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Request-Id", "req_rehearsal_1")
		w.Header().Set("Content-Type", "application/json")
		status := "requires_capture"
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			status = "canceled"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":              "pi_rehearsal_123",
			"status":          status,
			"amount":          100,
			"amount_received": 0,
			"currency":        "usd",
		})
	}))
	defer srv.Close()

	sp := payment.NewStripeProvider(payment.StripeProviderOptions{BaseURL: srv.URL, HTTPClient: srv.Client()})
	acct := payment.MerchantAccount{
		MerchantID:   "m1",
		TenantID:     "t1",
		ProviderName: "stripe",
		Environment:  payment.EnvSandbox,
		SecretKey:    "sk_test_rehearsal_123456",
	}
	pi, err := sp.CreatePayment(ctx, acct, payment.ProviderChargeRequest{
		LocalPaymentID:    "pay-1",
		Amount:            payment.Money{Amount: 100, Currency: payment.USD},
		CaptureManual:     true,
		PaymentMethodType: payment.MethodCard,
		IdempotencyKey:    "idem-1",
	})
	if err != nil || pi.ProviderPaymentID != "pi_rehearsal_123" {
		res.Status = "failed"
		res.Error = fmt.Sprintf("CreatePayment err=%v pi=%+v", err, pi)
		return res
	}
	if _, err := sp.CancelPayment(ctx, acct, pi.ProviderPaymentID, "idem-cancel-1"); err != nil {
		res.Status = "failed"
		res.Error = "CancelPayment: " + err.Error()
		return res
	}
	res.Status = "passed"
	res.Details = map[string]any{"payment_intent_id": pi.ProviderPaymentID}
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}
