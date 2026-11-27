package payment

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SubscriptionLifecycleState normalizes SaaS subscription entitlement states across gateways.
type SubscriptionLifecycleState string

const (
	SubStateActive   SubscriptionLifecycleState = "active"
	SubStateTrialing SubscriptionLifecycleState = "trialing"
	SubStatePastDue  SubscriptionLifecycleState = "past_due"
	SubStateCanceled SubscriptionLifecycleState = "canceled"
	SubStateExpired  SubscriptionLifecycleState = "expired"
)

// NormalizedSubscriptionWebhook represents a signature-verified, mode-gated SaaS subscription webhook event.
type NormalizedSubscriptionWebhook struct {
	ProviderName           string                     `json:"provider_name"`
	EventID                string                     `json:"event_id"`
	EventType              string                     `json:"event_type"`
	LiveMode               bool                       `json:"live_mode"`
	ExternalSubscriptionID string                     `json:"external_subscription_id,omitempty"`
	ExternalCustomerID     string                     `json:"external_customer_id,omitempty"`
	TenantID               string                     `json:"tenant_id,omitempty"`
	PlanCode               string                     `json:"plan_code,omitempty"`
	State                  SubscriptionLifecycleState `json:"state"`
	Amount                 Money                      `json:"amount"`
	CurrentPeriodEnd       time.Time                  `json:"current_period_end,omitempty"`
	CancelAtPeriodEnd      bool                       `json:"cancel_at_period_end,omitempty"`
	OccurredAt             time.Time                  `json:"occurred_at"`
}

// ComputeHexHMACSignature computes a lowercase hex-encoded HMAC-SHA256 digest over rawBody
// (used by LemonSqueezy X-Signature and raw-body webhook gateways).
func ComputeHexHMACSignature(secret []byte, rawBody []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(rawBody)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyHexHMACSignature verifies a hex HMAC-SHA256 signature (with optional "sha256=" prefix)
// against rawBody across active and rotated secrets in constant time.
func VerifyHexHMACSignature(sigHeader string, rawBody []byte, secrets [][]byte) error {
	clean := strings.TrimSpace(sigHeader)
	clean = strings.TrimPrefix(strings.ToLower(clean), "sha256=")
	if clean == "" || len(secrets) == 0 {
		return ErrWebhookVerificationFailed
	}
	cand, err := hex.DecodeString(clean)
	if err != nil || len(cand) != sha256.Size {
		return ErrWebhookVerificationFailed
	}
	for _, sec := range secrets {
		if len(sec) == 0 {
			continue
		}
		mac := hmac.New(sha256.New, sec)
		mac.Write(rawBody)
		if subtle.ConstantTimeCompare(mac.Sum(nil), cand) == 1 {
			return nil
		}
	}
	return ErrWebhookVerificationFailed
}

// VerifyAndParseSubscriptionWebhook verifies provider-specific HMAC signatures ("stripe", "lemonsqueezy",
// or "deterministic"), enforces strict sandbox vs live mode isolation against env, and normalizes
// SaaS subscription lifecycle transitions.
func VerifyAndParseSubscriptionWebhook(
	provider string,
	env Environment,
	rawBody []byte,
	headers http.Header,
	secrets [][]byte,
	tolerance time.Duration,
	now time.Time,
) (*NormalizedSubscriptionWebhook, error) {
	if env != EnvSandbox && env != EnvLive {
		return nil, fmt.Errorf("%w: environment must be %q or %q", ErrEnvironmentMismatch, EnvSandbox, EnvLive)
	}
	prov := strings.ToLower(strings.TrimSpace(provider))
	if prov == "" {
		if headers.Get("X-Signature") != "" && headers.Get("Stripe-Signature") == "" {
			prov = "lemonsqueezy"
		} else if headers.Get("Stripe-Signature") != "" {
			prov = "stripe"
		} else {
			prov = "deterministic"
		}
	}

	switch prov {
	case "stripe":
		return verifyAndParseStripeSubscriptionWebhook(env, rawBody, headers, secrets, tolerance, now)
	case "lemonsqueezy":
		return verifyAndParseLemonSqueezySubscriptionWebhook(env, rawBody, headers, secrets, now)
	case "deterministic":
		return verifyAndParseDeterministicSubscriptionWebhook(env, rawBody, headers, secrets, tolerance, now)
	default:
		return nil, fmt.Errorf("%w: unsupported subscription webhook provider %q", ErrWebhookVerificationFailed, provider)
	}
}

func verifyAndParseStripeSubscriptionWebhook(
	env Environment,
	rawBody []byte,
	headers http.Header,
	secrets [][]byte,
	tolerance time.Duration,
	now time.Time,
) (*NormalizedSubscriptionWebhook, error) {
	sig := headers.Get("Stripe-Signature")
	if err := VerifyHMACWebhookHeader(sig, rawBody, secrets, tolerance, now); err != nil {
		return nil, err
	}

	var wire struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Livemode bool   `json:"livemode"`
		Created  int64  `json:"created"`
		Data     struct {
			Object struct {
				ID                string            `json:"id"`
				Subscription      string            `json:"subscription"`
				Customer          string            `json:"customer"`
				Status            string            `json:"status"`
				AmountPaid        int64             `json:"amount_paid"`
				AmountDue         int64             `json:"amount_due"`
				AmountTotal       int64             `json:"amount_total"`
				Amount            int64             `json:"amount"`
				Currency          string            `json:"currency"`
				CurrentPeriodEnd  int64             `json:"current_period_end"`
				CancelAtPeriodEnd bool              `json:"cancel_at_period_end"`
				Metadata          map[string]string `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &wire); err != nil || strings.TrimSpace(wire.ID) == "" || strings.TrimSpace(wire.Type) == "" {
		return nil, fmt.Errorf("%w: malformed Stripe subscription webhook JSON", ErrWebhookVerificationFailed)
	}

	if env == EnvSandbox && wire.Livemode {
		return nil, fmt.Errorf("%w: live Stripe webhook rejected while gateway is in sandbox mode", ErrEnvironmentMismatch)
	}
	if env == EnvLive && !wire.Livemode {
		return nil, fmt.Errorf("%w: test Stripe webhook rejected while gateway is in live mode", ErrEnvironmentMismatch)
	}

	obj := wire.Data.Object
	cur := Currency(strings.ToUpper(strings.TrimSpace(obj.Currency)))
	if cur == "" {
		cur = USD
	}
	amtMinor := obj.AmountPaid
	if amtMinor <= 0 {
		amtMinor = obj.AmountTotal
	}
	if amtMinor <= 0 {
		amtMinor = obj.Amount
	}
	if amtMinor <= 0 {
		amtMinor = obj.AmountDue
	}

	subID := obj.Subscription
	if subID == "" && strings.HasPrefix(obj.ID, "sub_") {
		subID = obj.ID
	}
	tenantID := firstNonEmptyMapVal(obj.Metadata, "org_id", "tenant_id")
	planCode := firstNonEmptyMapVal(obj.Metadata, "plan_code", "plan")

	var state SubscriptionLifecycleState
	switch wire.Type {
	case "customer.subscription.created", "customer.subscription.updated":
		switch strings.ToLower(obj.Status) {
		case "active":
			state = SubStateActive
		case "trialing":
			state = SubStateTrialing
		case "past_due", "unpaid":
			state = SubStatePastDue
		case "canceled":
			state = SubStateCanceled
		default:
			state = SubStateExpired
		}
	case "invoice.paid", "checkout.session.completed", "payment_intent.succeeded":
		state = SubStateActive
	case "invoice.payment_failed", "payment_intent.payment_failed":
		state = SubStatePastDue
	case "customer.subscription.deleted":
		state = SubStateExpired
	default:
		state = SubStateActive
	}

	occ := now.UTC()
	if wire.Created > 0 {
		occ = time.Unix(wire.Created, 0).UTC()
	}
	var periodEnd time.Time
	if obj.CurrentPeriodEnd > 0 {
		periodEnd = time.Unix(obj.CurrentPeriodEnd, 0).UTC()
	}

	return &NormalizedSubscriptionWebhook{
		ProviderName:           "stripe",
		EventID:                wire.ID,
		EventType:              wire.Type,
		LiveMode:               wire.Livemode,
		ExternalSubscriptionID: subID,
		ExternalCustomerID:     obj.Customer,
		TenantID:               tenantID,
		PlanCode:               planCode,
		State:                  state,
		Amount:                 Money{Amount: amtMinor, Currency: cur},
		CurrentPeriodEnd:       periodEnd,
		CancelAtPeriodEnd:      obj.CancelAtPeriodEnd,
		OccurredAt:             occ,
	}, nil
}

func verifyAndParseLemonSqueezySubscriptionWebhook(
	env Environment,
	rawBody []byte,
	headers http.Header,
	secrets [][]byte,
	now time.Time,
) (*NormalizedSubscriptionWebhook, error) {
	sig := headers.Get("X-Signature")
	if err := VerifyHexHMACSignature(sig, rawBody, secrets); err != nil {
		return nil, err
	}

	var wire struct {
		Meta struct {
			EventName  string            `json:"event_name"`
			WebhookID  string            `json:"webhook_id"`
			TestMode   bool              `json:"test_mode"`
			CustomData map[string]string `json:"custom_data"`
		} `json:"meta"`
		Data struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes struct {
				Status     string `json:"status"`
				CustomerID int64  `json:"customer_id"`
				VariantID  int64  `json:"variant_id"`
				Subtotal   int64  `json:"subtotal"`
				Total      int64  `json:"total"`
				Currency   string `json:"currency"`
				Cancelled  bool   `json:"cancelled"`
				RenewsAt   string `json:"renews_at"`
				EndsAt     string `json:"ends_at"`
				UpdatedAt  string `json:"updated_at"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &wire); err != nil {
		return nil, fmt.Errorf("%w: malformed LemonSqueezy webhook JSON", ErrWebhookVerificationFailed)
	}

	evName := strings.TrimSpace(wire.Meta.EventName)
	if evName == "" {
		evName = strings.TrimSpace(headers.Get("X-Event-Name"))
	}
	if evName == "" || strings.TrimSpace(wire.Data.ID) == "" {
		return nil, fmt.Errorf("%w: missing LemonSqueezy event_name or data.id", ErrWebhookVerificationFailed)
	}

	liveMode := !wire.Meta.TestMode
	if env == EnvSandbox && liveMode {
		return nil, fmt.Errorf("%w: live LemonSqueezy webhook rejected while gateway is in sandbox mode", ErrEnvironmentMismatch)
	}
	if env == EnvLive && !liveMode {
		return nil, fmt.Errorf("%w: test_mode LemonSqueezy webhook rejected while gateway is in live mode", ErrEnvironmentMismatch)
	}

	evID := strings.TrimSpace(wire.Meta.WebhookID)
	if evID == "" {
		sum := sha256.Sum256(rawBody)
		evID = "ls_" + hex.EncodeToString(sum[:12])
	}

	cur := Currency(strings.ToUpper(strings.TrimSpace(wire.Data.Attributes.Currency)))
	if cur == "" {
		cur = USD
	}
	amtMinor := wire.Data.Attributes.Total
	if amtMinor <= 0 {
		amtMinor = wire.Data.Attributes.Subtotal
	}

	var state SubscriptionLifecycleState
	switch evName {
	case "subscription_created", "subscription_resumed", "subscription_unpaused", "subscription_payment_success", "subscription_payment_recovered":
		state = SubStateActive
	case "subscription_payment_failed":
		state = SubStatePastDue
	case "subscription_cancelled":
		state = SubStateCanceled
	case "subscription_expired":
		state = SubStateExpired
	default:
		switch strings.ToLower(wire.Data.Attributes.Status) {
		case "active":
			state = SubStateActive
		case "on_trial":
			state = SubStateTrialing
		case "past_due", "unpaid":
			state = SubStatePastDue
		case "cancelled":
			state = SubStateCanceled
		default:
			state = SubStateExpired
		}
	}

	var periodEnd time.Time
	for _, tsStr := range []string{wire.Data.Attributes.RenewsAt, wire.Data.Attributes.EndsAt} {
		if t, perr := time.Parse(time.RFC3339, strings.TrimSpace(tsStr)); perr == nil {
			periodEnd = t.UTC()
			break
		}
	}
	custID := ""
	if wire.Data.Attributes.CustomerID > 0 {
		custID = strconv.FormatInt(wire.Data.Attributes.CustomerID, 10)
	}

	return &NormalizedSubscriptionWebhook{
		ProviderName:           "lemonsqueezy",
		EventID:                evID,
		EventType:              evName,
		LiveMode:               liveMode,
		ExternalSubscriptionID: "lssub_" + wire.Data.ID,
		ExternalCustomerID:     custID,
		TenantID:               firstNonEmptyMapVal(wire.Meta.CustomData, "org_id", "tenant_id"),
		PlanCode:               firstNonEmptyMapVal(wire.Meta.CustomData, "plan_code", "plan"),
		State:                  state,
		Amount:                 Money{Amount: amtMinor, Currency: cur},
		CurrentPeriodEnd:       periodEnd,
		CancelAtPeriodEnd:      wire.Data.Attributes.Cancelled,
		OccurredAt:             now.UTC(),
	}, nil
}

func verifyAndParseDeterministicSubscriptionWebhook(
	env Environment,
	rawBody []byte,
	headers http.Header,
	secrets [][]byte,
	tolerance time.Duration,
	now time.Time,
) (*NormalizedSubscriptionWebhook, error) {
	sig := headers.Get("X-Payment-Signature")
	if sig == "" {
		sig = headers.Get("Stripe-Signature")
	}
	if err := VerifyHMACWebhookHeader(sig, rawBody, secrets, tolerance, now); err != nil {
		return nil, err
	}

	var payload struct {
		EventID     string `json:"event_id"`
		EventType   string `json:"event_type"`
		OrgID       string `json:"org_id"`
		TenantID    string `json:"tenant_id"`
		PlanCode    string `json:"plan_code"`
		AmountMinor int64  `json:"amount_minor"`
		Currency    string `json:"currency"`
		LiveMode    bool   `json:"live_mode"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil || strings.TrimSpace(payload.EventID) == "" {
		return nil, fmt.Errorf("%w: malformed deterministic subscription webhook JSON", ErrWebhookVerificationFailed)
	}
	if env == EnvSandbox && payload.LiveMode {
		return nil, fmt.Errorf("%w: live deterministic webhook rejected in sandbox mode", ErrEnvironmentMismatch)
	}
	if env == EnvLive && !payload.LiveMode {
		return nil, fmt.Errorf("%w: sandbox deterministic webhook rejected in live mode", ErrEnvironmentMismatch)
	}

	cur := Currency(strings.ToUpper(strings.TrimSpace(payload.Currency)))
	if cur == "" {
		cur = USD
	}
	tenant := strings.TrimSpace(payload.OrgID)
	if tenant == "" {
		tenant = strings.TrimSpace(payload.TenantID)
	}
	var state SubscriptionLifecycleState
	switch payload.EventType {
	case "subscription.renewed", "payment.captured", "subscription.created":
		state = SubStateActive
	case "subscription.past_due", "payment.failed":
		state = SubStatePastDue
	case "subscription.canceled":
		state = SubStateCanceled
	case "subscription.expired":
		state = SubStateExpired
	default:
		state = SubStateActive
	}
	return &NormalizedSubscriptionWebhook{
		ProviderName: "deterministic",
		EventID:      payload.EventID,
		EventType:    payload.EventType,
		LiveMode:     payload.LiveMode,
		TenantID:     tenant,
		PlanCode:     payload.PlanCode,
		State:        state,
		Amount:       Money{Amount: payload.AmountMinor, Currency: cur},
		OccurredAt:   now.UTC(),
	}, nil
}

func firstNonEmptyMapVal(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}
	return ""
}
