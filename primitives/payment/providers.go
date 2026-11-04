package payment

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProviderCapabilities advertises the exact operations, methods, and currencies supported by a Provider.
type ProviderCapabilities struct {
	ProviderName          string              `json:"provider_name"`
	SupportsManualCapture bool                `json:"supports_manual_capture"`
	SupportsPartialCapture bool               `json:"supports_partial_capture"`
	SupportsPartialRefund bool                `json:"supports_partial_refund"`
	SupportsReusableMethods bool              `json:"supports_reusable_methods"`
	SupportsSubscriptions bool                `json:"supports_subscriptions"`
	SupportsAsyncMethods  bool                `json:"supports_async_methods"`
	SupportsDisputes      bool                `json:"supports_disputes"`
	SupportedMethods      []PaymentMethodType `json:"supported_methods"`
	SupportedCurrencies   []Currency          `json:"supported_currencies"`
}

// SupportsMethod reports whether the provider supports method.
func (c ProviderCapabilities) SupportsMethod(method PaymentMethodType) bool {
	return slices.Contains(c.SupportedMethods, method)
}

// SupportsCurrency reports whether the provider supports cur.
func (c ProviderCapabilities) SupportsCurrency(cur Currency) bool {
	norm := Currency(strings.ToUpper(strings.TrimSpace(string(cur))))
	return slices.Contains(c.SupportedCurrencies, norm)
}

// MerchantAccount holds isolated credentials and environment settings for a single merchant/tenant.
// SecretKey and WebhookSecrets are never serialized to JSON or String() output.
type MerchantAccount struct {
	MerchantID     string            `json:"merchant_id"`
	TenantID       string            `json:"tenant_id"`
	ProviderName   string            `json:"provider_name"`
	Environment    Environment       `json:"environment"`
	ClientID       string            `json:"client_id,omitempty"`
	SecretKey      string            `json:"-"`
	WebhookSecrets [][]byte          `json:"-"`
	FeeRateBPS     int64             `json:"fee_rate_bps"`
	FixedFeeMinor  int64             `json:"fixed_fee_minor"`
	ExtraConfig    map[string]string `json:"extra_config,omitempty"`
}

// String returns a redacted representation of MerchantAccount safe for logging.
func (m MerchantAccount) String() string {
	return fmt.Sprintf("MerchantAccount{merchant=%s, tenant=%s, provider=%s, env=%s, secret=[REDACTED]}",
		m.MerchantID, m.TenantID, m.ProviderName, m.Environment)
}

// Validate checks credential presence and enforces sandbox vs live key isolation.
func (m MerchantAccount) Validate() error {
	if strings.TrimSpace(m.MerchantID) == "" {
		return errors.New("payment: MerchantAccount.MerchantID is required")
	}
	if strings.TrimSpace(m.ProviderName) == "" {
		return errors.New("payment: MerchantAccount.ProviderName is required")
	}
	if m.Environment != EnvSandbox && m.Environment != EnvLive {
		return fmt.Errorf("%w: Environment must be %q or %q", ErrEnvironmentMismatch, EnvSandbox, EnvLive)
	}
	if strings.TrimSpace(m.SecretKey) == "" {
		return errors.New("payment: MerchantAccount.SecretKey is required")
	}
	if strings.EqualFold(m.ProviderName, "stripe") {
		if m.Environment == EnvSandbox && (strings.HasPrefix(m.SecretKey, "sk_live_") || strings.HasPrefix(m.SecretKey, "rk_live_")) {
			return fmt.Errorf("%w: live Stripe key cannot be used in sandbox environment", ErrEnvironmentMismatch)
		}
		if m.Environment == EnvLive && (strings.HasPrefix(m.SecretKey, "sk_test_") || strings.HasPrefix(m.SecretKey, "rk_test_")) {
			return fmt.Errorf("%w: test Stripe key cannot be used in live environment", ErrEnvironmentMismatch)
		}
	}
	return nil
}

// ProviderChargeRequest contains normalized parameters for creating a payment with a Provider.
type ProviderChargeRequest struct {
	LocalPaymentID     string
	Amount             Money
	CaptureManual      bool
	ConfirmImmediately bool
	PaymentMethodType  PaymentMethodType
	PaymentMethodRef   string
	CustomerRef        string
	Description        string
	ReturnURL          string
	CancelURL          string
	IdempotencyKey     string
	CorrelationID      string
	Metadata           map[string]string
}

// ProviderPaymentResponse contains the authoritative state returned by a Provider for a payment.
type ProviderPaymentResponse struct {
	ProviderPaymentID string
	ProviderRequestID string
	Status            PaymentStatus
	AuthorizedAmount  Money
	CapturedAmount    Money
	RefundedAmount    Money
	FeeAmount         Money
	CheckoutURL       string
	ClientNextAction  string
	RawMetadata       map[string]string
}

// ProviderCaptureResponse contains the result of a full or partial capture call.
type ProviderCaptureResponse struct {
	ProviderCaptureID string
	ProviderRequestID string
	Status            PaymentStatus
	CapturedAmount    Money
	FeeAmount         Money
}

// ProviderRefundResponse contains the result of a full or partial refund call.
type ProviderRefundResponse struct {
	ProviderRefundID  string
	ProviderRequestID string
	RefundStatus      RefundStatus
	RefundedAmount    Money
}

// ProviderWebhookEvent represents a verified, normalized webhook notification from a Provider.
type ProviderWebhookEvent struct {
	EventID           string
	EventType         string // e.g., "payment.authorized", "payment.captured", "payment.failed", "payment.refunded", "payment.disputed"
	ProviderPaymentID string
	LocalPaymentID    string
	NewStatus         PaymentStatus
	Amount            Money
	FeeAmount         Money
	Reason            string
	OccurredAt        time.Time
}

// Provider is the extension contract for integrating payment gateways into rawgo-payment.
type Provider interface {
	Name() string
	Capabilities() ProviderCapabilities
	CreatePayment(ctx context.Context, acct MerchantAccount, req ProviderChargeRequest) (*ProviderPaymentResponse, error)
	ConfirmPayment(ctx context.Context, acct MerchantAccount, providerPaymentID, methodRef, idempotencyKey string) (*ProviderPaymentResponse, error)
	CapturePayment(ctx context.Context, acct MerchantAccount, providerPaymentID string, amount Money, idempotencyKey string) (*ProviderCaptureResponse, error)
	CancelPayment(ctx context.Context, acct MerchantAccount, providerPaymentID, idempotencyKey string) (*ProviderPaymentResponse, error)
	RefundPayment(ctx context.Context, acct MerchantAccount, providerPaymentID string, amount Money, reason, idempotencyKey string) (*ProviderRefundResponse, error)
	FetchPayment(ctx context.Context, acct MerchantAccount, providerPaymentID string) (*ProviderPaymentResponse, error)
	VerifyAndParseWebhook(acct MerchantAccount, rawBody []byte, headers http.Header, now time.Time) (*ProviderWebhookEvent, error)
}

func newDefaultHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   5 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          64,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
	}
}

func classifyTransportError(providerName string, err error, isMutation bool) error {
	if err == nil {
		return nil
	}
	if isMutation {
		return &PaymentError{
			Category:     CategoryUncertainOutcome,
			Code:         "mutation_transport_uncertain",
			Message:      fmt.Sprintf("transport failure or timeout during %s mutation; outcome is uncertain: %v", providerName, err),
			ProviderName: providerName,
			Retryable:    false,
			Uncertain:    true,
			Cause:        ErrUncertainOutcome,
		}
	}
	return &PaymentError{
		Category:     CategoryTransport,
		Code:         "read_transport_failed",
		Message:      err.Error(),
		ProviderName: providerName,
		Retryable:    true,
		Uncertain:    false,
		Cause:        err,
	}
}

// VerifyHMACWebhookHeader verifies a "t=<unix>,v1=<hex>" (or Stripe-Signature) header against rawBody
// across active and rotated secrets with clock-skew checking.
func VerifyHMACWebhookHeader(sigHeader string, rawBody []byte, secrets [][]byte, tolerance time.Duration, now time.Time) error {
	sigHeader = strings.TrimSpace(sigHeader)
	if sigHeader == "" || len(secrets) == 0 {
		return ErrWebhookVerificationFailed
	}
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}

	var tsStr string
	var v1Sigs [][]byte
	for _, part := range strings.Split(sigHeader, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "t":
			tsStr = v
		case "v1":
			if dec, err := hex.DecodeString(v); err == nil && len(dec) == sha256.Size {
				v1Sigs = append(v1Sigs, dec)
			}
		}
	}
	if tsStr == "" || len(v1Sigs) == 0 {
		return ErrWebhookVerificationFailed
	}
	unixSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ErrWebhookVerificationFailed
	}
	skew := now.Sub(time.Unix(unixSec, 0))
	if skew < 0 {
		skew = -skew
	}
	if skew > tolerance {
		return fmt.Errorf("%w: webhook timestamp skew %s exceeds %s", ErrWebhookVerificationFailed, skew, tolerance)
	}

	for _, sec := range secrets {
		mac := hmac.New(sha256.New, sec)
		mac.Write([]byte(tsStr))
		mac.Write([]byte("."))
		mac.Write(rawBody)
		expected := mac.Sum(nil)
		for _, cand := range v1Sigs {
			if subtle.ConstantTimeCompare(expected, cand) == 1 {
				return nil
			}
		}
	}
	return ErrWebhookVerificationFailed
}

// ComputeHMACWebhookHeader generates a "t=<unix>,v1=<hex>" signature over "<unix>.<rawBody>".
func ComputeHMACWebhookHeader(secret []byte, ts time.Time, rawBody []byte) string {
	tsStr := strconv.FormatInt(ts.Unix(), 10)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(tsStr))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	return fmt.Sprintf("t=%s,v1=%s", tsStr, hex.EncodeToString(mac.Sum(nil)))
}

// ============================================================================
// 1. Direct Official Stripe HTTP API Provider (API Version 2024-06-20)
// ============================================================================

// StripeProviderOptions configures the direct Stripe HTTP API adapter.
type StripeProviderOptions struct {
	BaseURL          string
	APIVersion       string
	HTTPClient       *http.Client
	WebhookTolerance time.Duration
}

// StripeProvider implements Provider against the official Stripe REST API (/v1/payment_intents, /v1/refunds)
// using only Go's standard library net/http.
type StripeProvider struct {
	baseURL          string
	apiVersion       string
	client           *http.Client
	webhookTolerance time.Duration
}

// NewStripeProvider constructs a dependency-free Stripe API provider.
func NewStripeProvider(opts StripeProviderOptions) *StripeProvider {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = "https://api.stripe.com"
	}
	ver := strings.TrimSpace(opts.APIVersion)
	if ver == "" {
		ver = "2024-06-20"
	}
	cli := opts.HTTPClient
	if cli == nil {
		cli = newDefaultHTTPClient(15 * time.Second)
	}
	tol := opts.WebhookTolerance
	if tol <= 0 {
		tol = 5 * time.Minute
	}
	return &StripeProvider{
		baseURL:          base,
		apiVersion:       ver,
		client:           cli,
		webhookTolerance: tol,
	}
}

func (s *StripeProvider) Name() string { return "stripe" }

func (s *StripeProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		ProviderName:           "stripe",
		SupportsManualCapture:  true,
		SupportsPartialCapture: true,
		SupportsPartialRefund:  true,
		SupportsReusableMethods: true,
		SupportsSubscriptions:  true,
		SupportsAsyncMethods:   true,
		SupportsDisputes:       true,
		SupportedMethods: []PaymentMethodType{
			MethodCard, MethodBankTransfer, MethodWallet,
		},
		SupportedCurrencies: []Currency{
			USD, EUR, GBP, CAD, AUD, CHF, SGD, CNY, INR, BRL, MXN, ZAR, NGN, KES, GHS,
			JPY, KRW, VND, CLP, XOF, XAF, RWF, UGX,
		},
	}
}

type stripePaymentIntentWire struct {
	ID                 string            `json:"id"`
	Status             string            `json:"status"`
	Amount             int64             `json:"amount"`
	AmountCapturable   int64             `json:"amount_capturable"`
	AmountReceived     int64             `json:"amount_received"`
	Currency           string            `json:"currency"`
	Metadata           map[string]string `json:"metadata"`
	NextAction         *struct {
		Type          string `json:"type"`
		RedirectToURL *struct {
			URL string `json:"url"`
		} `json:"redirect_to_url"`
	} `json:"next_action"`
	Error *struct {
		Type        string `json:"type"`
		Code        string `json:"code"`
		DeclineCode string `json:"decline_code"`
		Message     string `json:"message"`
	} `json:"error"`
}

func (s *StripeProvider) doFormRequest(ctx context.Context, acct MerchantAccount, method, path, idempotencyKey string, form url.Values, isMutation bool) ([]byte, string, int, error) {
	if err := acct.Validate(); err != nil {
		return nil, "", 0, err
	}
	var bodyReader io.Reader
	if form != nil {
		bodyReader = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, bodyReader)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("Authorization", "Bearer "+acct.SecretKey)
	req.Header.Set("Stripe-Version", s.apiVersion)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if idempotencyKey != "" && method == http.MethodPost {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", 0, classifyTransportError("stripe", err, isMutation)
	}
	defer resp.Body.Close()

	reqID := resp.Header.Get("Request-Id")
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if readErr != nil {
		return nil, reqID, resp.StatusCode, classifyTransportError("stripe", readErr, isMutation)
	}
	return raw, reqID, resp.StatusCode, nil
}

func mapStripeStatus(stripeStatus string, amountReceived int64, amount int64) PaymentStatus {
	switch stripeStatus {
	case "requires_payment_method", "requires_confirmation":
		return StatusCreated
	case "requires_action":
		return StatusRequiresAction
	case "processing":
		return StatusPending
	case "requires_capture":
		return StatusAuthorized
	case "succeeded":
		if amountReceived > 0 && amountReceived < amount {
			return StatusPartiallyCaptured
		}
		return StatusCaptured
	case "canceled":
		return StatusCanceled
	default:
		return StatusFailed
	}
}

func parseStripeError(raw []byte, statusCode int, reqID string) error {
	var env stripePaymentIntentWire
	_ = json.Unmarshal(raw, &env)
	code := "stripe_http_" + strconv.Itoa(statusCode)
	msg := "Stripe API request failed"
	decline := ""
	cat := CategoryValidation
	retryable := false

	if env.Error != nil {
		if env.Error.Code != "" {
			code = env.Error.Code
		}
		if env.Error.Message != "" {
			msg = env.Error.Message
		}
		decline = env.Error.DeclineCode
		switch env.Error.Type {
		case "card_error":
			cat = CategoryDeclined
		case "idempotency_error":
			cat = CategoryIdempotency
		case "rate_limit_error":
			cat = CategoryRateLimit
			retryable = true
		case "authentication_error":
			cat = CategoryAuthentication
		}
	}
	if statusCode == http.StatusPaymentRequired {
		cat = CategoryDeclined
	} else if statusCode == http.StatusTooManyRequests {
		cat = CategoryRateLimit
		retryable = true
	} else if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		cat = CategoryAuthentication
	} else if statusCode >= 500 {
		cat = CategoryTransport
		retryable = true
	}

	var cause error
	if cat == CategoryDeclined {
		cause = ErrPaymentDeclined
	} else if cat == CategoryIdempotency {
		cause = ErrIdempotencyConflict
	}
	return &PaymentError{
		Category:          cat,
		Code:              code,
		Message:           msg,
		ProviderName:      "stripe",
		ProviderRequestID: reqID,
		ProviderErrorCode: code,
		DeclineCode:       decline,
		Retryable:         retryable,
		Cause:             cause,
	}
}

func (s *StripeProvider) CreatePayment(ctx context.Context, acct MerchantAccount, req ProviderChargeRequest) (*ProviderPaymentResponse, error) {
	form := url.Values{}
	form.Set("amount", strconv.FormatInt(req.Amount.Amount, 10))
	form.Set("currency", strings.ToLower(string(req.Amount.Currency)))
	if req.CaptureManual {
		form.Set("capture_method", "manual")
	} else {
		form.Set("capture_method", "automatic")
	}
	if req.ConfirmImmediately {
		form.Set("confirm", "true")
	}
	if req.PaymentMethodRef != "" {
		form.Set("payment_method", req.PaymentMethodRef)
	}
	if req.CustomerRef != "" {
		form.Set("customer", req.CustomerRef)
	}
	if req.Description != "" {
		form.Set("description", req.Description)
	}
	if req.ReturnURL != "" {
		form.Set("return_url", req.ReturnURL)
	}
	form.Set("metadata[local_payment_id]", req.LocalPaymentID)
	for k, v := range req.Metadata {
		form.Set("metadata["+k+"]", v)
	}

	raw, reqID, code, err := s.doFormRequest(ctx, acct, http.MethodPost, "/v1/payment_intents", req.IdempotencyKey, form, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, parseStripeError(raw, code, reqID)
	}

	var pi stripePaymentIntentWire
	if err := json.Unmarshal(raw, &pi); err != nil {
		return nil, classifyTransportError("stripe", err, true)
	}
	return s.wireToPaymentResponse(pi, req.Amount.Currency, reqID), nil
}

func (s *StripeProvider) ConfirmPayment(ctx context.Context, acct MerchantAccount, providerPaymentID, methodRef, idempotencyKey string) (*ProviderPaymentResponse, error) {
	form := url.Values{}
	if methodRef != "" {
		form.Set("payment_method", methodRef)
	}
	raw, reqID, code, err := s.doFormRequest(ctx, acct, http.MethodPost, "/v1/payment_intents/"+url.PathEscape(providerPaymentID)+"/confirm", idempotencyKey, form, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, parseStripeError(raw, code, reqID)
	}
	var pi stripePaymentIntentWire
	if err := json.Unmarshal(raw, &pi); err != nil {
		return nil, classifyTransportError("stripe", err, true)
	}
	return s.wireToPaymentResponse(pi, Currency(strings.ToUpper(pi.Currency)), reqID), nil
}

func (s *StripeProvider) CapturePayment(ctx context.Context, acct MerchantAccount, providerPaymentID string, amount Money, idempotencyKey string) (*ProviderCaptureResponse, error) {
	form := url.Values{}
	if amount.Amount > 0 {
		form.Set("amount_to_capture", strconv.FormatInt(amount.Amount, 10))
	}
	raw, reqID, code, err := s.doFormRequest(ctx, acct, http.MethodPost, "/v1/payment_intents/"+url.PathEscape(providerPaymentID)+"/capture", idempotencyKey, form, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, parseStripeError(raw, code, reqID)
	}
	var pi stripePaymentIntentWire
	if err := json.Unmarshal(raw, &pi); err != nil {
		return nil, classifyTransportError("stripe", err, true)
	}
	cur := amount.Currency
	if cur == "" {
		cur = Currency(strings.ToUpper(pi.Currency))
	}
	return &ProviderCaptureResponse{
		ProviderCaptureID: pi.ID + "_cap_" + strconv.FormatInt(pi.AmountReceived, 10),
		ProviderRequestID: reqID,
		Status:            mapStripeStatus(pi.Status, pi.AmountReceived, pi.Amount),
		CapturedAmount:    Money{Amount: amount.Amount, Currency: cur},
	}, nil
}

func (s *StripeProvider) CancelPayment(ctx context.Context, acct MerchantAccount, providerPaymentID, idempotencyKey string) (*ProviderPaymentResponse, error) {
	raw, reqID, code, err := s.doFormRequest(ctx, acct, http.MethodPost, "/v1/payment_intents/"+url.PathEscape(providerPaymentID)+"/cancel", idempotencyKey, url.Values{}, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, parseStripeError(raw, code, reqID)
	}
	var pi stripePaymentIntentWire
	if err := json.Unmarshal(raw, &pi); err != nil {
		return nil, classifyTransportError("stripe", err, true)
	}
	return s.wireToPaymentResponse(pi, Currency(strings.ToUpper(pi.Currency)), reqID), nil
}

func (s *StripeProvider) RefundPayment(ctx context.Context, acct MerchantAccount, providerPaymentID string, amount Money, reason, idempotencyKey string) (*ProviderRefundResponse, error) {
	form := url.Values{}
	form.Set("payment_intent", providerPaymentID)
	form.Set("amount", strconv.FormatInt(amount.Amount, 10))
	if reason != "" {
		form.Set("reason", reason)
	}
	raw, reqID, code, err := s.doFormRequest(ctx, acct, http.MethodPost, "/v1/refunds", idempotencyKey, form, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, parseStripeError(raw, code, reqID)
	}
	var ref struct {
		ID     string `json:"id"`
		Amount int64  `json:"amount"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		return nil, classifyTransportError("stripe", err, true)
	}
	st := RefundSucceeded
	if ref.Status == "pending" {
		st = RefundPending
	} else if ref.Status == "failed" {
		st = RefundFailed
	}
	return &ProviderRefundResponse{
		ProviderRefundID:  ref.ID,
		ProviderRequestID: reqID,
		RefundStatus:      st,
		RefundedAmount:    Money{Amount: ref.Amount, Currency: amount.Currency},
	}, nil
}

func (s *StripeProvider) FetchPayment(ctx context.Context, acct MerchantAccount, providerPaymentID string) (*ProviderPaymentResponse, error) {
	raw, reqID, code, err := s.doFormRequest(ctx, acct, http.MethodGet, "/v1/payment_intents/"+url.PathEscape(providerPaymentID), "", nil, false)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, parseStripeError(raw, code, reqID)
	}
	var pi stripePaymentIntentWire
	if err := json.Unmarshal(raw, &pi); err != nil {
		return nil, classifyTransportError("stripe", err, false)
	}
	return s.wireToPaymentResponse(pi, Currency(strings.ToUpper(pi.Currency)), reqID), nil
}

func (s *StripeProvider) wireToPaymentResponse(pi stripePaymentIntentWire, fallbackCur Currency, reqID string) *ProviderPaymentResponse {
	cur := Currency(strings.ToUpper(pi.Currency))
	if cur == "" {
		cur = fallbackCur
	}
	st := mapStripeStatus(pi.Status, pi.AmountReceived, pi.Amount)
	var authAmt int64
	if st == StatusAuthorized || st == StatusPartiallyCaptured || st == StatusCaptured {
		authAmt = pi.Amount
	}
	var checkoutURL, nextAction string
	if pi.NextAction != nil {
		nextAction = pi.NextAction.Type
		if pi.NextAction.RedirectToURL != nil {
			checkoutURL = pi.NextAction.RedirectToURL.URL
		}
	}
	return &ProviderPaymentResponse{
		ProviderPaymentID: pi.ID,
		ProviderRequestID: reqID,
		Status:            st,
		AuthorizedAmount:  Money{Amount: authAmt, Currency: cur},
		CapturedAmount:    Money{Amount: pi.AmountReceived, Currency: cur},
		CheckoutURL:       checkoutURL,
		ClientNextAction:  nextAction,
		RawMetadata:       pi.Metadata,
	}
}

func (s *StripeProvider) VerifyAndParseWebhook(acct MerchantAccount, rawBody []byte, headers http.Header, now time.Time) (*ProviderWebhookEvent, error) {
	sigHdr := headers.Get("Stripe-Signature")
	if err := VerifyHMACWebhookHeader(sigHdr, rawBody, acct.WebhookSecrets, s.webhookTolerance, now); err != nil {
		return nil, err
	}
	var payload struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Created int64  `json:"created"`
		Data    struct {
			Object struct {
				ID             string            `json:"id"`
				PaymentIntent  string            `json:"payment_intent"`
				Amount         int64             `json:"amount"`
				AmountReceived int64             `json:"amount_received"`
				Currency       string            `json:"currency"`
				Status         string            `json:"status"`
				Reason         string            `json:"reason"`
				Metadata       map[string]string `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil || payload.ID == "" {
		return nil, fmt.Errorf("%w: malformed Stripe webhook JSON", ErrWebhookVerificationFailed)
	}

	obj := payload.Data.Object
	cur := Currency(strings.ToUpper(obj.Currency))
	if cur == "" {
		cur = USD
	}
	piID := obj.ID
	if obj.PaymentIntent != "" {
		piID = obj.PaymentIntent
	}
	localID := obj.Metadata["local_payment_id"]

	ev := &ProviderWebhookEvent{
		EventID:           payload.ID,
		EventType:         payload.Type,
		ProviderPaymentID: piID,
		LocalPaymentID:    localID,
		Amount:            Money{Amount: obj.Amount, Currency: cur},
		Reason:            obj.Reason,
		OccurredAt:        time.Unix(payload.Created, 0).UTC(),
	}
	switch payload.Type {
	case "payment_intent.amount_capturable_updated":
		ev.NewStatus = StatusAuthorized
	case "payment_intent.succeeded":
		amt := obj.AmountReceived
		if amt <= 0 {
			amt = obj.Amount
		}
		ev.Amount = Money{Amount: amt, Currency: cur}
		ev.NewStatus = StatusCaptured
	case "payment_intent.payment_failed":
		ev.NewStatus = StatusFailed
	case "payment_intent.canceled":
		ev.NewStatus = StatusCanceled
	case "charge.dispute.created":
		ev.NewStatus = StatusDisputed
	case "charge.refunded":
		ev.NewStatus = StatusRefunded
	default:
		ev.NewStatus = mapStripeStatus(obj.Status, obj.AmountReceived, obj.Amount)
	}
	return ev, nil
}

// ============================================================================
// 2. Direct Official PayPal Orders v2 & Captures REST API Provider
// ============================================================================

// PayPalProviderOptions configures the direct PayPal v2 REST provider.
type PayPalProviderOptions struct {
	BaseURL          string
	HTTPClient       *http.Client
	WebhookTolerance time.Duration
}

// PayPalProvider implements Provider against PayPal Orders v2 (/v2/checkout/orders, /v2/payments/captures).
type PayPalProvider struct {
	baseURL          string
	client           *http.Client
	webhookTolerance time.Duration
}

// NewPayPalProvider constructs a dependency-free PayPal Orders v2 provider.
func NewPayPalProvider(opts PayPalProviderOptions) *PayPalProvider {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = "https://api-m.sandbox.paypal.com"
	}
	cli := opts.HTTPClient
	if cli == nil {
		cli = newDefaultHTTPClient(15 * time.Second)
	}
	tol := opts.WebhookTolerance
	if tol <= 0 {
		tol = 5 * time.Minute
	}
	return &PayPalProvider{
		baseURL:          base,
		client:           cli,
		webhookTolerance: tol,
	}
}

func (p *PayPalProvider) Name() string { return "paypal" }

func (p *PayPalProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		ProviderName:           "paypal",
		SupportsManualCapture:  true,
		SupportsPartialCapture: true,
		SupportsPartialRefund:  true,
		SupportsReusableMethods: true,
		SupportsSubscriptions:  true,
		SupportsAsyncMethods:   true,
		SupportsDisputes:       true,
		SupportedMethods: []PaymentMethodType{
			MethodWallet, MethodCard, MethodBankTransfer,
		},
		SupportedCurrencies: []Currency{
			USD, EUR, GBP, CAD, AUD, CHF, SGD, BRL, MXN, JPY,
		},
	}
}

func (p *PayPalProvider) doJSONRequest(ctx context.Context, acct MerchantAccount, method, path, idempotencyKey string, reqBody any, isMutation bool) ([]byte, string, int, error) {
	if err := acct.Validate(); err != nil {
		return nil, "", 0, err
	}
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return nil, "", 0, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, bodyReader)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("Authorization", "Bearer "+acct.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		req.Header.Set("PayPal-Request-Id", idempotencyKey)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, "", 0, classifyTransportError("paypal", err, isMutation)
	}
	defer resp.Body.Close()

	debugID := resp.Header.Get("Paypal-Debug-Id")
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if readErr != nil {
		return nil, debugID, resp.StatusCode, classifyTransportError("paypal", readErr, isMutation)
	}
	return raw, debugID, resp.StatusCode, nil
}

type paypalOrderWire struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Links  []struct {
		Href string `json:"href"`
		Rel  string `json:"rel"`
	} `json:"links"`
}

func mapPayPalStatus(status string, manualCapture bool) PaymentStatus {
	switch strings.ToUpper(status) {
	case "CREATED", "PAYER_ACTION_REQUIRED":
		return StatusRequiresAction
	case "APPROVED":
		if manualCapture {
			return StatusAuthorized
		}
		return StatusPending
	case "COMPLETED":
		return StatusCaptured
	case "VOIDED":
		return StatusCanceled
	default:
		return StatusFailed
	}
}

func (p *PayPalProvider) CreatePayment(ctx context.Context, acct MerchantAccount, req ProviderChargeRequest) (*ProviderPaymentResponse, error) {
	intent := "CAPTURE"
	if req.CaptureManual {
		intent = "AUTHORIZE"
	}
	payload := map[string]any{
		"intent": intent,
		"purchase_units": []map[string]any{
			{
				"custom_id":   req.LocalPaymentID,
				"description": req.Description,
				"amount": map[string]string{
					"currency_code": string(req.Amount.Currency),
					"value":         req.Amount.FormatDecimal(),
				},
			},
		},
	}
	raw, debugID, code, err := p.doJSONRequest(ctx, acct, http.MethodPost, "/v2/checkout/orders", req.IdempotencyKey, payload, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, &PaymentError{
			Category:          CategoryDeclined,
			Code:              "paypal_http_" + strconv.Itoa(code),
			Message:           string(raw),
			ProviderName:      "paypal",
			ProviderRequestID: debugID,
			Cause:             ErrPaymentDeclined,
		}
	}
	var ord paypalOrderWire
	if err := json.Unmarshal(raw, &ord); err != nil {
		return nil, classifyTransportError("paypal", err, true)
	}
	var approveURL string
	for _, l := range ord.Links {
		if l.Rel == "approve" || l.Rel == "payer-action" {
			approveURL = l.Href
			break
		}
	}
	st := mapPayPalStatus(ord.Status, req.CaptureManual)
	var authAmt, capAmt int64
	if st == StatusAuthorized {
		authAmt = req.Amount.Amount
	} else if st == StatusCaptured {
		authAmt = req.Amount.Amount
		capAmt = req.Amount.Amount
	}
	return &ProviderPaymentResponse{
		ProviderPaymentID: ord.ID,
		ProviderRequestID: debugID,
		Status:            st,
		AuthorizedAmount:  Money{Amount: authAmt, Currency: req.Amount.Currency},
		CapturedAmount:    Money{Amount: capAmt, Currency: req.Amount.Currency},
		CheckoutURL:       approveURL,
	}, nil
}

func (p *PayPalProvider) ConfirmPayment(ctx context.Context, acct MerchantAccount, providerPaymentID, _, idempotencyKey string) (*ProviderPaymentResponse, error) {
	raw, debugID, code, err := p.doJSONRequest(ctx, acct, http.MethodPost, "/v2/checkout/orders/"+url.PathEscape(providerPaymentID)+"/capture", idempotencyKey, map[string]any{}, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, &PaymentError{
			Category:          CategoryDeclined,
			Code:              "paypal_confirm_failed",
			Message:           string(raw),
			ProviderName:      "paypal",
			ProviderRequestID: debugID,
			Cause:             ErrPaymentDeclined,
		}
	}
	var ord paypalOrderWire
	if err := json.Unmarshal(raw, &ord); err != nil {
		return nil, classifyTransportError("paypal", err, true)
	}
	return &ProviderPaymentResponse{
		ProviderPaymentID: ord.ID,
		ProviderRequestID: debugID,
		Status:            mapPayPalStatus(ord.Status, false),
	}, nil
}

func (p *PayPalProvider) CapturePayment(ctx context.Context, acct MerchantAccount, providerPaymentID string, amount Money, idempotencyKey string) (*ProviderCaptureResponse, error) {
	payload := map[string]any{
		"amount": map[string]string{
			"currency_code": string(amount.Currency),
			"value":         amount.FormatDecimal(),
		},
	}
	raw, debugID, code, err := p.doJSONRequest(ctx, acct, http.MethodPost, "/v2/payments/authorizations/"+url.PathEscape(providerPaymentID)+"/capture", idempotencyKey, payload, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, &PaymentError{
			Category:          CategoryDeclined,
			Code:              "paypal_capture_failed",
			Message:           string(raw),
			ProviderName:      "paypal",
			ProviderRequestID: debugID,
			Cause:             ErrPaymentDeclined,
		}
	}
	var capResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &capResp)
	return &ProviderCaptureResponse{
		ProviderCaptureID: capResp.ID,
		ProviderRequestID: debugID,
		Status:            StatusCaptured,
		CapturedAmount:    amount,
	}, nil
}

func (p *PayPalProvider) CancelPayment(ctx context.Context, acct MerchantAccount, providerPaymentID, idempotencyKey string) (*ProviderPaymentResponse, error) {
	_, debugID, code, err := p.doJSONRequest(ctx, acct, http.MethodPost, "/v2/payments/authorizations/"+url.PathEscape(providerPaymentID)+"/void", idempotencyKey, nil, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, &PaymentError{
			Category:          CategoryStateConflict,
			Code:              "paypal_void_failed",
			Message:           "failed to void PayPal authorization",
			ProviderName:      "paypal",
			ProviderRequestID: debugID,
		}
	}
	return &ProviderPaymentResponse{
		ProviderPaymentID: providerPaymentID,
		ProviderRequestID: debugID,
		Status:            StatusCanceled,
	}, nil
}

func (p *PayPalProvider) RefundPayment(ctx context.Context, acct MerchantAccount, providerPaymentID string, amount Money, reason, idempotencyKey string) (*ProviderRefundResponse, error) {
	payload := map[string]any{
		"amount": map[string]string{
			"currency_code": string(amount.Currency),
			"value":         amount.FormatDecimal(),
		},
		"note_to_payer": reason,
	}
	raw, debugID, code, err := p.doJSONRequest(ctx, acct, http.MethodPost, "/v2/payments/captures/"+url.PathEscape(providerPaymentID)+"/refund", idempotencyKey, payload, true)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, &PaymentError{
			Category:          CategoryValidation,
			Code:              "paypal_refund_failed",
			Message:           string(raw),
			ProviderName:      "paypal",
			ProviderRequestID: debugID,
		}
	}
	var refResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &refResp)
	return &ProviderRefundResponse{
		ProviderRefundID:  refResp.ID,
		ProviderRequestID: debugID,
		RefundStatus:      RefundSucceeded,
		RefundedAmount:    amount,
	}, nil
}

func (p *PayPalProvider) FetchPayment(ctx context.Context, acct MerchantAccount, providerPaymentID string) (*ProviderPaymentResponse, error) {
	raw, debugID, code, err := p.doJSONRequest(ctx, acct, http.MethodGet, "/v2/checkout/orders/"+url.PathEscape(providerPaymentID), "", nil, false)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, &PaymentError{
			Category:          CategoryValidation,
			Code:              "paypal_fetch_failed",
			Message:           string(raw),
			ProviderName:      "paypal",
			ProviderRequestID: debugID,
		}
	}
	var ord paypalOrderWire
	if err := json.Unmarshal(raw, &ord); err != nil {
		return nil, classifyTransportError("paypal", err, false)
	}
	return &ProviderPaymentResponse{
		ProviderPaymentID: ord.ID,
		ProviderRequestID: debugID,
		Status:            mapPayPalStatus(ord.Status, false),
	}, nil
}

func (p *PayPalProvider) VerifyAndParseWebhook(acct MerchantAccount, rawBody []byte, headers http.Header, now time.Time) (*ProviderWebhookEvent, error) {
	sigHdr := headers.Get("X-PayPal-Signature")
	if sigHdr == "" {
		sigHdr = headers.Get("PayPal-Transmission-Sig")
	}
	if err := VerifyHMACWebhookHeader(sigHdr, rawBody, acct.WebhookSecrets, p.webhookTolerance, now); err != nil {
		return nil, err
	}
	var payload struct {
		ID        string `json:"id"`
		EventType string `json:"event_type"`
		Resource  struct {
			ID       string `json:"id"`
			CustomID string `json:"custom_id"`
			Amount   struct {
				CurrencyCode string `json:"currency_code"`
				Value        string `json:"value"`
			} `json:"amount"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil || payload.ID == "" {
		return nil, fmt.Errorf("%w: malformed PayPal webhook JSON", ErrWebhookVerificationFailed)
	}
	cur := Currency(strings.ToUpper(payload.Resource.Amount.CurrencyCode))
	if cur == "" {
		cur = USD
	}
	amt, _ := ParseDecimalMoney(payload.Resource.Amount.Value, cur)
	ev := &ProviderWebhookEvent{
		EventID:           payload.ID,
		EventType:         payload.EventType,
		ProviderPaymentID: payload.Resource.ID,
		LocalPaymentID:    payload.Resource.CustomID,
		Amount:            amt,
		OccurredAt:        now.UTC(),
	}
	switch payload.EventType {
	case "PAYMENT.CAPTURE.COMPLETED", "CHECKOUT.ORDER.APPROVED":
		ev.NewStatus = StatusCaptured
	case "PAYMENT.CAPTURE.DENIED":
		ev.NewStatus = StatusFailed
	case "PAYMENT.CAPTURE.REFUNDED":
		ev.NewStatus = StatusRefunded
	default:
		ev.NewStatus = StatusPending
	}
	return ev, nil
}

// ============================================================================
// 3. Deterministic Local & Fault-Injection Provider
// ============================================================================

// DeterministicProvider is a thread-safe, in-memory gateway simulator supporting
// cards, bank transfers, wallets, mobile money, 3DS, manual/partial capture,
// partial refunds, and fault injection (network drops AFTER remote acceptance)
// to test uncertain outcomes and reconciliation deterministically.
type DeterministicProvider struct {
	mu                       sync.Mutex
	name                     string
	records                  map[string]*ProviderPaymentResponse
	idempotencyToProviderID  map[string]string
	failNextWithTimeoutAfter bool
}

// NewDeterministicProvider creates a DeterministicProvider with the given provider name (default "deterministic").
func NewDeterministicProvider(name string) *DeterministicProvider {
	if strings.TrimSpace(name) == "" {
		name = "deterministic"
	}
	return &DeterministicProvider{
		name:                    name,
		records:                 make(map[string]*ProviderPaymentResponse),
		idempotencyToProviderID: make(map[string]string),
	}
}

func (d *DeterministicProvider) Name() string { return d.name }

func (d *DeterministicProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		ProviderName:            d.name,
		SupportsManualCapture:   true,
		SupportsPartialCapture:  true,
		SupportsPartialRefund:   true,
		SupportsReusableMethods: true,
		SupportsSubscriptions:   true,
		SupportsAsyncMethods:    true,
		SupportsDisputes:        true,
		SupportedMethods: []PaymentMethodType{
			MethodCard, MethodBankTransfer, MethodWallet, MethodMobileMoney,
		},
		SupportedCurrencies: []Currency{
			USD, EUR, GBP, CAD, AUD, CHF, SGD, CNY, INR, BRL, MXN, ZAR, NGN, KES, GHS,
			JPY, KRW, VND, CLP, XOF, XAF, RWF, UGX, BHD, KWD, OMR, JOD, TND,
		},
	}
}

// InjectUncertainDropOnNextMutation causes the next mutation call to succeed inside the provider
// (committing the remote charge/capture) and then return a CategoryUncertainOutcome transport error
// before the caller receives the response. This tests crash/timeout reconciliation!
func (d *DeterministicProvider) InjectUncertainDropOnNextMutation() {
	d.mu.Lock()
	d.failNextWithTimeoutAfter = true
	d.mu.Unlock()
}

func (d *DeterministicProvider) CreatePayment(_ context.Context, acct MerchantAccount, req ProviderChargeRequest) (*ProviderPaymentResponse, error) {
	if err := acct.Validate(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if req.IdempotencyKey != "" {
		if existingID, ok := d.idempotencyToProviderID[acct.MerchantID+":"+req.IdempotencyKey]; ok {
			if rec, exists := d.records[existingID]; exists {
				return cloneViaJSON(rec), nil
			}
		}
	}

	if strings.Contains(req.PaymentMethodRef, "declined") || strings.Contains(req.PaymentMethodRef, "insufficient") {
		return nil, &PaymentError{
			Category:          CategoryDeclined,
			Code:              "card_declined",
			DeclineCode:       "insufficient_funds",
			Message:           "provider declined payment instrument",
			ProviderName:      d.name,
			ProviderRequestID: GenerateID("req"),
			Cause:             ErrPaymentDeclined,
		}
	}

	provID := GenerateID("pi")
	reqID := GenerateID("req")

	status := StatusCaptured
	var authAmt, capAmt Money
	authAmt = Money{Amount: 0, Currency: req.Amount.Currency}
	capAmt = Money{Amount: 0, Currency: req.Amount.Currency}
	var checkoutURL, nextAction string

	switch {
	case strings.Contains(req.PaymentMethodRef, "3ds") || (!req.ConfirmImmediately && req.PaymentMethodRef == ""):
		status = StatusRequiresAction
		checkoutURL = "https://checkout.rawgo.local/pay/" + provID
		nextAction = "redirect_to_url"
	case req.PaymentMethodType == MethodBankTransfer || req.PaymentMethodType == MethodMobileMoney || strings.Contains(req.PaymentMethodRef, "async"):
		status = StatusPending
		nextAction = "await_async_settlement"
	case req.CaptureManual:
		status = StatusAuthorized
		authAmt = req.Amount
	default:
		status = StatusCaptured
		authAmt = req.Amount
		capAmt = req.Amount
	}

	fee, _ := req.Amount.MultiplyBasisPoints(acct.FeeRateBPS, RoundHalfEven)
	if acct.FixedFeeMinor > 0 {
		fee.Amount += acct.FixedFeeMinor
	}

	resp := &ProviderPaymentResponse{
		ProviderPaymentID: provID,
		ProviderRequestID: reqID,
		Status:            status,
		AuthorizedAmount:  authAmt,
		CapturedAmount:    capAmt,
		RefundedAmount:    Money{Amount: 0, Currency: req.Amount.Currency},
		FeeAmount:         fee,
		CheckoutURL:       checkoutURL,
		ClientNextAction:  nextAction,
		RawMetadata: map[string]string{
			"local_payment_id": req.LocalPaymentID,
		},
	}
	d.records[provID] = cloneViaJSON(resp)
	if req.IdempotencyKey != "" {
		d.idempotencyToProviderID[acct.MerchantID+":"+req.IdempotencyKey] = provID
	}

	if d.failNextWithTimeoutAfter {
		d.failNextWithTimeoutAfter = false
		return nil, classifyTransportError(d.name, errors.New("simulated network connection reset after provider accepted charge"), true)
	}
	return cloneViaJSON(resp), nil
}

func (d *DeterministicProvider) ConfirmPayment(_ context.Context, _ MerchantAccount, providerPaymentID, methodRef, _ string) (*ProviderPaymentResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.records[providerPaymentID]
	if !ok {
		return nil, ErrNotFound
	}
	if strings.Contains(methodRef, "declined") {
		rec.Status = StatusFailed
		return nil, &PaymentError{
			Category:     CategoryDeclined,
			Code:         "card_declined",
			Message:      "payment confirmation declined",
			ProviderName: d.name,
			Cause:        ErrPaymentDeclined,
		}
	}
	rec.Status = StatusCaptured
	if rec.AuthorizedAmount.Amount > 0 {
		rec.CapturedAmount = rec.AuthorizedAmount
	}
	return cloneViaJSON(rec), nil
}

func (d *DeterministicProvider) CapturePayment(_ context.Context, _ MerchantAccount, providerPaymentID string, amount Money, _ string) (*ProviderCaptureResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.records[providerPaymentID]
	if !ok {
		return nil, ErrNotFound
	}
	rec.CapturedAmount.Amount += amount.Amount
	if rec.CapturedAmount.Amount < rec.AuthorizedAmount.Amount {
		rec.Status = StatusPartiallyCaptured
	} else {
		rec.Status = StatusCaptured
	}
	return &ProviderCaptureResponse{
		ProviderCaptureID: GenerateID("cap"),
		ProviderRequestID: GenerateID("req"),
		Status:            rec.Status,
		CapturedAmount:    amount,
		FeeAmount:         rec.FeeAmount,
	}, nil
}

func (d *DeterministicProvider) CancelPayment(_ context.Context, _ MerchantAccount, providerPaymentID, _ string) (*ProviderPaymentResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.records[providerPaymentID]
	if !ok {
		return nil, ErrNotFound
	}
	rec.Status = StatusCanceled
	return cloneViaJSON(rec), nil
}

func (d *DeterministicProvider) RefundPayment(_ context.Context, _ MerchantAccount, providerPaymentID string, amount Money, _, _ string) (*ProviderRefundResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.records[providerPaymentID]
	if !ok {
		return nil, ErrNotFound
	}
	rec.RefundedAmount.Amount += amount.Amount
	if rec.RefundedAmount.Amount < rec.CapturedAmount.Amount {
		rec.Status = StatusPartiallyRefunded
	} else {
		rec.Status = StatusRefunded
	}
	return &ProviderRefundResponse{
		ProviderRefundID:  GenerateID("re"),
		ProviderRequestID: GenerateID("req"),
		RefundStatus:      RefundSucceeded,
		RefundedAmount:    amount,
	}, nil
}

func (d *DeterministicProvider) FetchPayment(_ context.Context, acct MerchantAccount, providerPaymentID string) (*ProviderPaymentResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if rec, ok := d.records[providerPaymentID]; ok {
		return cloneViaJSON(rec), nil
	}
	// Allow lookup by idempotency key when providerPaymentID was never received locally due to network drop!
	if mappedID, ok := d.idempotencyToProviderID[acct.MerchantID+":"+providerPaymentID]; ok {
		if rec, exists := d.records[mappedID]; exists {
			return cloneViaJSON(rec), nil
		}
	}
	return nil, ErrNotFound
}

func (d *DeterministicProvider) VerifyAndParseWebhook(acct MerchantAccount, rawBody []byte, headers http.Header, now time.Time) (*ProviderWebhookEvent, error) {
	sigHdr := headers.Get("X-Payment-Signature")
	if sigHdr == "" {
		sigHdr = headers.Get("Stripe-Signature")
	}
	if err := VerifyHMACWebhookHeader(sigHdr, rawBody, acct.WebhookSecrets, 5*time.Minute, now); err != nil {
		return nil, err
	}
	var ev ProviderWebhookEvent
	if err := json.Unmarshal(rawBody, &ev); err != nil || ev.EventID == "" {
		return nil, fmt.Errorf("%w: invalid webhook payload", ErrWebhookVerificationFailed)
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = now.UTC()
	}
	return &ev, nil
}
