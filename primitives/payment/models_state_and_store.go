package payment

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Sentinel errors for rawgo-payment.
var (
	ErrInvalidAmount             = errors.New("payment: invalid monetary amount")
	ErrCurrencyMismatch          = errors.New("payment: currency mismatch")
	ErrMoneyOverflow             = errors.New("payment: monetary integer overflow")
	ErrUnsupportedCurrency       = errors.New("payment: unsupported or unregistered ISO 4217 currency")
	ErrInvalidStateTransition    = errors.New("payment: invalid payment state transition")
	ErrIdempotencyConflict       = errors.New("payment: idempotency key reused with incompatible request payload")
	ErrIdempotencyInProgress     = errors.New("payment: operation with this idempotency key is currently in flight or uncertain")
	ErrCaptureExceedsAuthorized  = errors.New("payment: capture amount exceeds remaining authorized amount")
	ErrRefundExceedsCaptured     = errors.New("payment: refund amount exceeds remaining captured amount")
	ErrPaymentDeclined           = errors.New("payment: provider declined payment")
	ErrUnsupportedOperation      = errors.New("payment: operation or payment method not supported by provider")
	ErrUncertainOutcome          = errors.New("payment: uncertain outcome after outbound provider call; reconcile before retrying")
	ErrTenantMismatch            = errors.New("payment: cross-merchant or cross-tenant access denied")
	ErrEnvironmentMismatch       = errors.New("payment: provider credential environment does not match merchant environment")
	ErrWebhookVerificationFailed = errors.New("payment: webhook signature or timestamp verification failed")
	ErrWebhookReplay             = errors.New("payment: webhook event replay detected")
	ErrNotFound                  = errors.New("payment: requested record not found")
	ErrVersionConflict           = errors.New("payment: concurrent update version conflict")
	ErrPanOrCvvForbidden         = errors.New("payment: raw card PAN or CVV/CVC data is forbidden; use provider token references")
)

// ErrorCategory classifies structured PaymentErrors for programmatic handling.
type ErrorCategory string

const (
	CategoryValidation       ErrorCategory = "validation_error"
	CategoryDeclined         ErrorCategory = "card_or_payment_declined"
	CategoryUnsupported      ErrorCategory = "unsupported_operation"
	CategoryIdempotency      ErrorCategory = "idempotency_error"
	CategoryStateConflict    ErrorCategory = "state_conflict"
	CategoryAuthentication   ErrorCategory = "provider_authentication_error"
	CategoryRateLimit        ErrorCategory = "provider_rate_limit"
	CategoryTransport        ErrorCategory = "transport_error"
	CategoryUncertainOutcome ErrorCategory = "uncertain_outcome"
	CategoryTenantViolation  ErrorCategory = "tenant_or_merchant_violation"
	CategoryWebhook          ErrorCategory = "webhook_verification_error"
)

// PaymentError is a structured error returned by rawgo-payment operations and provider adapters.
type PaymentError struct {
	Category          ErrorCategory `json:"category"`
	Code              string        `json:"code"`
	Message           string        `json:"message"`
	ProviderName      string        `json:"provider_name,omitempty"`
	ProviderRequestID string        `json:"provider_request_id,omitempty"`
	ProviderErrorCode string        `json:"provider_error_code,omitempty"`
	DeclineCode       string        `json:"decline_code,omitempty"`
	Retryable         bool          `json:"retryable"`
	Uncertain         bool          `json:"uncertain"`
	Cause             error         `json:"-"`
}

func (e *PaymentError) Error() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("payment [")
	b.WriteString(string(e.Category))
	if e.Code != "" {
		b.WriteString(":")
		b.WriteString(e.Code)
	}
	b.WriteString("]: ")
	b.WriteString(e.Message)
	if e.ProviderName != "" {
		b.WriteString(" (provider=")
		b.WriteString(e.ProviderName)
		if e.ProviderRequestID != "" {
			b.WriteString(", request_id=")
			b.WriteString(e.ProviderRequestID)
		}
		b.WriteString(")")
	}
	return b.String()
}

func (e *PaymentError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsUncertainOutcome reports whether err represents an operation whose remote side effect is unknown
// (such as a timeout or connection reset after sending a charge/capture/refund request).
// Callers MUST reconcile rather than blindly retrying with a new idempotency key.
func IsUncertainOutcome(err error) bool {
	if errors.Is(err, ErrUncertainOutcome) {
		return true
	}
	var pe *PaymentError
	if errors.As(err, &pe) {
		return pe.Uncertain || pe.Category == CategoryUncertainOutcome
	}
	return false
}

// IsRetryable reports whether err is safe to retry using the SAME idempotency key.
func IsRetryable(err error) bool {
	var pe *PaymentError
	if errors.As(err, &pe) {
		return pe.Retryable && !pe.Uncertain
	}
	return false
}

// Environment distinguishes sandbox/test credentials from live production credentials.
type Environment string

const (
	EnvSandbox Environment = "sandbox"
	EnvLive    Environment = "live"
)

// PaymentMethodType classifies supported payment instruments.
type PaymentMethodType string

const (
	MethodCard         PaymentMethodType = "card"
	MethodBankTransfer PaymentMethodType = "bank_transfer"
	MethodWallet       PaymentMethodType = "wallet"
	MethodMobileMoney  PaymentMethodType = "mobile_money"
)

// PaymentStatus represents the lifecycle state of a PaymentRecord.
type PaymentStatus string

const (
	StatusCreated           PaymentStatus = "created"
	StatusRequiresAction    PaymentStatus = "requires_action"
	StatusPending           PaymentStatus = "pending"
	StatusAuthorized        PaymentStatus = "authorized"
	StatusPartiallyCaptured PaymentStatus = "partially_captured"
	StatusCaptured          PaymentStatus = "captured"
	StatusPartiallyRefunded PaymentStatus = "partially_refunded"
	StatusRefunded          PaymentStatus = "refunded"
	StatusCanceled          PaymentStatus = "canceled"
	StatusFailed            PaymentStatus = "failed"
	StatusExpired           PaymentStatus = "expired"
	StatusDisputed          PaymentStatus = "disputed"
	StatusUncertain         PaymentStatus = "uncertain"
)

// CanTransitionPayment defines the legal state transitions for a PaymentRecord.
func CanTransitionPayment(from, to PaymentStatus) bool {
	if from == to {
		return true
	}
	// Any non-terminal state can enter StatusUncertain if a mutation call times out mid-flight,
	// and StatusUncertain can resolve to any authoritative provider state during reconciliation.
	if to == StatusUncertain {
		return from != StatusRefunded && from != StatusCanceled && from != StatusExpired
	}
	if from == StatusUncertain {
		return true
	}

	switch from {
	case StatusCreated:
		switch to {
		case StatusRequiresAction, StatusPending, StatusAuthorized, StatusCaptured, StatusCanceled, StatusFailed, StatusExpired:
			return true
		}
	case StatusRequiresAction:
		switch to {
		case StatusPending, StatusAuthorized, StatusCaptured, StatusCanceled, StatusFailed, StatusExpired:
			return true
		}
	case StatusPending:
		switch to {
		case StatusAuthorized, StatusCaptured, StatusCanceled, StatusFailed, StatusExpired:
			return true
		}
	case StatusAuthorized:
		switch to {
		case StatusPartiallyCaptured, StatusCaptured, StatusCanceled, StatusExpired, StatusFailed:
			return true
		}
	case StatusPartiallyCaptured:
		switch to {
		case StatusPartiallyCaptured, StatusCaptured, StatusPartiallyRefunded, StatusRefunded, StatusDisputed:
			return true
		}
	case StatusCaptured:
		switch to {
		case StatusPartiallyRefunded, StatusRefunded, StatusDisputed:
			return true
		}
	case StatusPartiallyRefunded:
		switch to {
		case StatusPartiallyRefunded, StatusRefunded, StatusDisputed:
			return true
		}
	case StatusDisputed:
		switch to {
		case StatusCaptured, StatusPartiallyRefunded, StatusRefunded, StatusFailed:
			return true
		}
	}
	return false
}

// StatusProgressionRank assigns a monotonic progression order so out-of-order webhooks
// (e.g., an older "payment.authorized" arriving after "payment.captured") never regress state.
func StatusProgressionRank(s PaymentStatus) int {
	switch s {
	case StatusCreated:
		return 10
	case StatusRequiresAction:
		return 20
	case StatusPending:
		return 30
	case StatusAuthorized:
		return 40
	case StatusPartiallyCaptured:
		return 50
	case StatusCaptured:
		return 60
	case StatusPartiallyRefunded:
		return 70
	case StatusRefunded, StatusCanceled, StatusExpired, StatusFailed:
		return 80
	case StatusDisputed:
		return 90
	default:
		return 0
	}
}

// Customer represents a merchant's payer profile.
type Customer struct {
	ID                     string            `json:"id"`
	MerchantID             string            `json:"merchant_id"`
	TenantID               string            `json:"tenant_id"`
	ExternalID             string            `json:"external_id,omitempty"`
	ProviderCustomerID     string            `json:"provider_customer_id,omitempty"`
	Email                  string            `json:"email"`
	Name                   string            `json:"name"`
	Phone                  string            `json:"phone,omitempty"`
	DefaultPaymentMethodID string            `json:"default_payment_method_id,omitempty"`
	Metadata               map[string]string `json:"metadata,omitempty"`
	CreatedAt              time.Time         `json:"created_at"`
	UpdatedAt              time.Time         `json:"updated_at"`
}

// PaymentMethodRecord stores a provider-tokenized payment method reference.
// Raw PANs, CVVs, and PINs are strictly rejected and never stored.
type PaymentMethodRecord struct {
	ID                string            `json:"id"`
	MerchantID        string            `json:"merchant_id"`
	TenantID          string            `json:"tenant_id"`
	CustomerID        string            `json:"customer_id"`
	ProviderName      string            `json:"provider_name"`
	ProviderMethodRef string            `json:"provider_method_ref"`
	Type              PaymentMethodType `json:"type"`
	Brand             string            `json:"brand,omitempty"`
	Last4             string            `json:"last4,omitempty"`
	ExpMonth          int               `json:"exp_month,omitempty"`
	ExpYear           int               `json:"exp_year,omitempty"`
	Reusable          bool              `json:"reusable"`
	Metadata          map[string]string `json:"metadata,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
}

// CaptureRecord tracks an individual full or partial capture event on a payment.
type CaptureRecord struct {
	ID                string    `json:"id"`
	ProviderCaptureID string    `json:"provider_capture_id"`
	Amount            Money     `json:"amount"`
	IdempotencyKey    string    `json:"idempotency_key"`
	CapturedAt        time.Time `json:"captured_at"`
}

// RefundStatus represents the state of a refund.
type RefundStatus string

const (
	RefundPending   RefundStatus = "pending"
	RefundSucceeded RefundStatus = "succeeded"
	RefundFailed    RefundStatus = "failed"
)

// RefundRecord tracks an individual full or partial refund on a payment.
type RefundRecord struct {
	ID               string       `json:"id"`
	ProviderRefundID string       `json:"provider_refund_id"`
	Amount           Money        `json:"amount"`
	Reason           string       `json:"reason,omitempty"`
	Status           RefundStatus `json:"status"`
	IdempotencyKey   string       `json:"idempotency_key"`
	CreatedAt        time.Time    `json:"created_at"`
}

// DisputeStatus represents the lifecycle of a chargeback/dispute.
type DisputeStatus string

const (
	DisputeNeedsResponse DisputeStatus = "needs_response"
	DisputeUnderReview   DisputeStatus = "under_review"
	DisputeWon           DisputeStatus = "won"
	DisputeLost          DisputeStatus = "lost"
)

// DisputeRecord tracks a chargeback or inquiry against a payment.
type DisputeRecord struct {
	ID                string        `json:"id"`
	ProviderDisputeID string        `json:"provider_dispute_id"`
	Amount            Money         `json:"amount"`
	FeeAmount         Money         `json:"fee_amount"`
	Reason            string        `json:"reason"`
	Status            DisputeStatus `json:"status"`
	EvidenceNotes     string        `json:"evidence_notes,omitempty"`
	OpenedAt          time.Time     `json:"opened_at"`
	ResolvedAt        time.Time     `json:"resolved_at,omitempty"`
}

// PaymentRecord is the authoritative local transaction record for a payment.
type PaymentRecord struct {
	ID                  string            `json:"id"`
	MerchantID          string            `json:"merchant_id"`
	TenantID            string            `json:"tenant_id"`
	ProviderName        string            `json:"provider_name"`
	Environment         Environment       `json:"environment"`
	ProviderPaymentID   string            `json:"provider_payment_id,omitempty"`
	ProviderRequestID   string            `json:"provider_request_id,omitempty"`
	CustomerID          string            `json:"customer_id,omitempty"`
	PaymentMethodID     string            `json:"payment_method_id,omitempty"`
	PaymentMethodType   PaymentMethodType `json:"payment_method_type"`
	Status              PaymentStatus     `json:"status"`
	CaptureManual       bool              `json:"capture_manual"`
	Amount              Money             `json:"amount"`
	AuthorizedAmount    Money             `json:"authorized_amount"`
	CapturedAmount      Money             `json:"captured_amount"`
	RefundedAmount      Money             `json:"refunded_amount"`
	FeeAmount           Money             `json:"fee_amount"`
	NetSettlementAmount Money             `json:"net_settlement_amount"`
	Conversion          *ConversionTrace  `json:"conversion,omitempty"`
	LineItems           []LineItem        `json:"line_items,omitempty"`
	OrderBreakdown      *OrderBreakdown   `json:"order_breakdown,omitempty"`
	Description         string            `json:"description,omitempty"`
	ReturnURL           string            `json:"return_url,omitempty"`
	CancelURL           string            `json:"cancel_url,omitempty"`
	CheckoutURL         string            `json:"checkout_url,omitempty"`
	ClientNextAction    string            `json:"client_next_action,omitempty"`
	IdempotencyKey      string            `json:"idempotency_key"`
	CorrelationID       string            `json:"correlation_id,omitempty"`
	Metadata            map[string]string `json:"metadata,omitempty"`
	Captures            []CaptureRecord   `json:"captures,omitempty"`
	Refunds             []RefundRecord    `json:"refunds,omitempty"`
	Disputes            []DisputeRecord   `json:"disputes,omitempty"`
	UncertainReason     string            `json:"uncertain_reason,omitempty"`
	LastFailureCode     string            `json:"last_failure_code,omitempty"`
	LastFailureMessage  string            `json:"last_failure_message,omitempty"`
	Version             uint64            `json:"version"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`
	ExpiresAt           time.Time         `json:"expires_at,omitempty"`
}

// BillingInterval defines recurring subscription cadence.
type BillingInterval string

const (
	IntervalWeek  BillingInterval = "week"
	IntervalMonth BillingInterval = "month"
	IntervalYear  BillingInterval = "year"
)

// Plan defines a recurring billing plan.
type Plan struct {
	ID         string          `json:"id"`
	MerchantID string          `json:"merchant_id"`
	Name       string          `json:"name"`
	Amount     Money           `json:"amount"`
	Interval   BillingInterval `json:"interval"`
	TrialDays  int             `json:"trial_days"`
	CreatedAt  time.Time       `json:"created_at"`
}

// SubscriptionStatus represents the state of a recurring subscription.
type SubscriptionStatus string

const (
	SubTrialing SubscriptionStatus = "trialing"
	SubActive   SubscriptionStatus = "active"
	SubPastDue  SubscriptionStatus = "past_due"
	SubCanceled SubscriptionStatus = "canceled"
)

// Subscription tracks a customer's recurring billing enrollment.
type Subscription struct {
	ID                 string             `json:"id"`
	MerchantID         string             `json:"merchant_id"`
	TenantID           string             `json:"tenant_id"`
	CustomerID         string             `json:"customer_id"`
	PlanID             string             `json:"plan_id"`
	PaymentMethodID    string             `json:"payment_method_id"`
	Status             SubscriptionStatus `json:"status"`
	CurrentPeriodStart time.Time          `json:"current_period_start"`
	CurrentPeriodEnd   time.Time          `json:"current_period_end"`
	TrialEnd           time.Time          `json:"trial_end,omitempty"`
	CancelAtPeriodEnd  bool               `json:"cancel_at_period_end"`
	FailedAttemptCount int                `json:"failed_attempt_count"`
	NextRetryAt        time.Time          `json:"next_retry_at,omitempty"`
	CreatedAt          time.Time          `json:"created_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
}

// InvoiceStatus represents the state of a subscription or standalone invoice.
type InvoiceStatus string

const (
	InvoiceDraft         InvoiceStatus = "draft"
	InvoiceOpen          InvoiceStatus = "open"
	InvoicePaid          InvoiceStatus = "paid"
	InvoiceUncollectible InvoiceStatus = "uncollectible"
	InvoiceVoid          InvoiceStatus = "void"
)

// Invoice represents a billing statement generated for a subscription period or plan change.
type Invoice struct {
	ID             string        `json:"id"`
	MerchantID     string        `json:"merchant_id"`
	TenantID       string        `json:"tenant_id"`
	CustomerID     string        `json:"customer_id"`
	SubscriptionID string        `json:"subscription_id,omitempty"`
	PaymentID      string        `json:"payment_id,omitempty"`
	AmountDue      Money         `json:"amount_due"`
	AmountPaid     Money         `json:"amount_paid"`
	ProrationDelta Money         `json:"proration_delta"`
	Status         InvoiceStatus `json:"status"`
	AttemptCount   int           `json:"attempt_count"`
	Description    string        `json:"description,omitempty"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

// IdempotencyState tracks the lifecycle of a money-moving idempotency key.
type IdempotencyState string

const (
	IdemInProgress IdempotencyState = "in_progress"
	IdemCompleted  IdempotencyState = "completed"
	IdemUncertain  IdempotencyState = "uncertain"
)

// IdempotencyRecord persists the fingerprint and outcome of an idempotent operation.
type IdempotencyRecord struct {
	ScopedKey    string           `json:"scoped_key"`
	MerchantID   string           `json:"merchant_id"`
	TenantID     string           `json:"tenant_id"`
	Operation    string           `json:"operation"`
	Key          string           `json:"key"`
	RequestHash  string           `json:"request_hash"`
	State        IdempotencyState `json:"state"`
	ResourceID   string           `json:"resource_id,omitempty"`
	ResponseJSON []byte           `json:"response_json,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
	ExpiresAt    time.Time        `json:"expires_at"`
}

// WebhookDeliveryStatus tracks webhook processing state for deduplication and failure recovery.
type WebhookDeliveryStatus string

const (
	WebhookProcessing WebhookDeliveryStatus = "processing"
	WebhookProcessed  WebhookDeliveryStatus = "processed"
	WebhookFailed     WebhookDeliveryStatus = "failed"
)

// WebhookEventRecord persists a verified provider webhook event.
type WebhookEventRecord struct {
	ID            string                `json:"id"`
	MerchantID    string                `json:"merchant_id"`
	ProviderName  string                `json:"provider_name"`
	EventID       string                `json:"event_id"`
	EventType     string                `json:"event_type"`
	PaymentID     string                `json:"payment_id,omitempty"`
	Status        WebhookDeliveryStatus `json:"status"`
	LastError     string                `json:"last_error,omitempty"`
	RawPayload    []byte                `json:"raw_payload"`
	SignatureHdr  string                `json:"signature_hdr"`
	AttemptCount  int                   `json:"attempt_count"`
	ReceivedAt    time.Time             `json:"received_at"`
	ProcessedAt   time.Time             `json:"processed_at,omitempty"`
}

// PaymentFilter specifies criteria for searching transaction history.
type PaymentFilter struct {
	MerchantID        string
	TenantID          string
	CustomerID        string
	ProviderName      string
	Status            PaymentStatus
	Currency          Currency
	MinAmount         int64
	MaxAmount         int64
	CorrelationID     string
	MetadataKey       string
	MetadataValue     string
	CreatedAfter      time.Time
	CreatedBefore     time.Time
	Limit             int
	Offset            int
}

// Store defines the persistence contract required for payment records, idempotency guarantees,
// customer/method tokens, subscriptions, invoices, and webhook deduplication.
type Store interface {
	SavePayment(ctx context.Context, p *PaymentRecord, expectedVersion uint64) error
	GetPayment(ctx context.Context, merchantID, tenantID, paymentID string) (*PaymentRecord, error)
	GetPaymentByProviderID(ctx context.Context, merchantID, providerName, providerPaymentID string) (*PaymentRecord, error)
	SearchPayments(ctx context.Context, filter PaymentFilter) ([]*PaymentRecord, error)

	ReserveIdempotency(ctx context.Context, rec IdempotencyRecord) (*IdempotencyRecord, bool, error)
	CompleteIdempotency(ctx context.Context, scopedKey string, state IdempotencyState, resourceID string, responseJSON []byte) error
	DeleteIdempotency(ctx context.Context, scopedKey string) error

	SaveCustomer(ctx context.Context, c *Customer) error
	GetCustomer(ctx context.Context, merchantID, tenantID, customerID string) (*Customer, error)

	SavePaymentMethod(ctx context.Context, pm *PaymentMethodRecord) error
	GetPaymentMethod(ctx context.Context, merchantID, tenantID, methodID string) (*PaymentMethodRecord, error)

	SavePlan(ctx context.Context, plan Plan) error
	GetPlan(ctx context.Context, merchantID, planID string) (Plan, error)

	SaveSubscription(ctx context.Context, sub *Subscription) error
	GetSubscription(ctx context.Context, merchantID, tenantID, subID string) (*Subscription, error)

	SaveInvoice(ctx context.Context, inv *Invoice) error
	GetInvoice(ctx context.Context, merchantID, tenantID, invID string) (*Invoice, error)
	ListSubscriptionInvoices(ctx context.Context, merchantID, tenantID, subID string) ([]*Invoice, error)

	SaveWebhookEvent(ctx context.Context, ev *WebhookEventRecord) error
	GetWebhookEvent(ctx context.Context, merchantID, providerName, eventID string) (*WebhookEventRecord, error)
	ListFailedWebhookEvents(ctx context.Context, merchantID string) ([]*WebhookEventRecord, error)
}

// GenerateID produces a prefixed cryptographically random identifier (e.g. "pay_...", "cus_...").
func GenerateID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// RedactMetadata returns a copy of meta with any sensitive keys redacted and rejects raw card numbers.
func RedactMetadata(meta map[string]string) map[string]string {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		kl := strings.ToLower(strings.TrimSpace(k))
		if strings.Contains(kl, "secret") || strings.Contains(kl, "password") || strings.Contains(kl, "token") ||
			strings.Contains(kl, "cvv") || strings.Contains(kl, "cvc") || strings.Contains(kl, "pan") ||
			strings.Contains(kl, "card_number") || strings.Contains(kl, "pin") {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

// ValidateNoRawCardData rejects strings or metadata containing raw 13..19 digit Luhn-valid card numbers
// or prohibited PCI keys ("card_number", "pan", "cvv", "cvc", "pin").
func ValidateNoRawCardData(s string, meta map[string]string) error {
	if looksLikeLuhnCardNumber(s) {
		return ErrPanOrCvvForbidden
	}
	for k, v := range meta {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "pan" || kl == "card_number" || kl == "cvv" || kl == "cvc" || kl == "security_code" || kl == "pin" {
			return fmt.Errorf("%w: prohibited metadata key %q", ErrPanOrCvvForbidden, k)
		}
		if looksLikeLuhnCardNumber(v) {
			return fmt.Errorf("%w: metadata key %q contains a raw card number pattern", ErrPanOrCvvForbidden, k)
		}
	}
	return nil
}

func looksLikeLuhnCardNumber(s string) bool {
	s = strings.TrimSpace(s)
	// Token references like "pm_...", "tok_...", "src_..." are provider tokens, not raw PANs.
	if strings.HasPrefix(s, "pm_") || strings.HasPrefix(s, "tok_") || strings.HasPrefix(s, "src_") || strings.HasPrefix(s, "ba_") || strings.HasPrefix(s, "momo_") {
		return false
	}
	var digits []int
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= '0' && ch <= '9' {
			digits = append(digits, int(ch-'0'))
		} else if ch == ' ' || ch == '-' {
			continue
		} else {
			return false
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		n := digits[i]
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

func cloneViaJSON[T any](v *T) *T {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	var out T
	_ = json.Unmarshal(b, &out)
	return &out
}

// MemoryStore is a concurrency-safe in-memory implementation of Store with optimistic locking.
// Note: MemoryStore state is lost on process exit; use FileJournalStore or an application SQL/Mongo store
// for crash-recovery durability across process restarts.
type MemoryStore struct {
	mu            sync.RWMutex
	payments      map[string]*PaymentRecord
	idempotency   map[string]*IdempotencyRecord
	customers     map[string]*Customer
	methods       map[string]*PaymentMethodRecord
	plans         map[string]Plan
	subscriptions map[string]*Subscription
	invoices      map[string]*Invoice
	webhooks      map[string]*WebhookEventRecord
	onMutate      func() error
}

// NewMemoryStore creates an initialized MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		payments:      make(map[string]*PaymentRecord),
		idempotency:   make(map[string]*IdempotencyRecord),
		customers:     make(map[string]*Customer),
		methods:       make(map[string]*PaymentMethodRecord),
		plans:         make(map[string]Plan),
		subscriptions: make(map[string]*Subscription),
		invoices:      make(map[string]*Invoice),
		webhooks:      make(map[string]*WebhookEventRecord),
	}
}

func (s *MemoryStore) SavePayment(_ context.Context, p *PaymentRecord, expectedVersion uint64) error {
	if p == nil || p.ID == "" {
		return errors.New("payment: cannot save nil or empty-ID PaymentRecord")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, exists := s.payments[p.ID]
	if exists {
		if existing.MerchantID != p.MerchantID || existing.TenantID != p.TenantID {
			return ErrTenantMismatch
		}
		if expectedVersion > 0 && existing.Version != expectedVersion {
			return ErrVersionConflict
		}
		p.Version = existing.Version + 1
	} else {
		if expectedVersion > 0 {
			return ErrVersionConflict
		}
		p.Version = 1
	}
	p.UpdatedAt = time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = p.UpdatedAt
	}
	s.payments[p.ID] = cloneViaJSON(p)
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) GetPayment(_ context.Context, merchantID, tenantID, paymentID string) (*PaymentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.payments[paymentID]
	if !ok {
		return nil, ErrNotFound
	}
	if p.MerchantID != merchantID || (tenantID != "" && p.TenantID != tenantID) {
		return nil, ErrTenantMismatch
	}
	return cloneViaJSON(p), nil
}

func (s *MemoryStore) GetPaymentByProviderID(_ context.Context, merchantID, providerName, providerPaymentID string) (*PaymentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.payments {
		if p.MerchantID == merchantID && p.ProviderName == providerName && p.ProviderPaymentID == providerPaymentID && providerPaymentID != "" {
			return cloneViaJSON(p), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) SearchPayments(_ context.Context, f PaymentFilter) ([]*PaymentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var matches []*PaymentRecord
	for _, p := range s.payments {
		if f.MerchantID != "" && p.MerchantID != f.MerchantID {
			continue
		}
		if f.TenantID != "" && p.TenantID != f.TenantID {
			continue
		}
		if f.CustomerID != "" && p.CustomerID != f.CustomerID {
			continue
		}
		if f.ProviderName != "" && p.ProviderName != f.ProviderName {
			continue
		}
		if f.Status != "" && p.Status != f.Status {
			continue
		}
		if f.Currency != "" && p.Amount.Currency != f.Currency {
			continue
		}
		if f.MinAmount > 0 && p.Amount.Amount < f.MinAmount {
			continue
		}
		if f.MaxAmount > 0 && p.Amount.Amount > f.MaxAmount {
			continue
		}
		if f.CorrelationID != "" && p.CorrelationID != f.CorrelationID {
			continue
		}
		if f.MetadataKey != "" {
			val, ok := p.Metadata[f.MetadataKey]
			if !ok || (f.MetadataValue != "" && val != f.MetadataValue) {
				continue
			}
		}
		if !f.CreatedAfter.IsZero() && p.CreatedAt.Before(f.CreatedAfter) {
			continue
		}
		if !f.CreatedBefore.IsZero() && p.CreatedAt.After(f.CreatedBefore) {
			continue
		}
		matches = append(matches, cloneViaJSON(p))
	}

	slices.SortFunc(matches, func(a, b *PaymentRecord) int {
		if a.CreatedAt.Equal(b.CreatedAt) {
			return strings.Compare(a.ID, b.ID)
		}
		if a.CreatedAt.After(b.CreatedAt) {
			return -1
		}
		return 1
	})

	if f.Offset > 0 {
		if f.Offset >= len(matches) {
			return nil, nil
		}
		matches = matches[f.Offset:]
	}
	if f.Limit > 0 && len(matches) > f.Limit {
		matches = matches[:f.Limit]
	}
	return matches, nil
}

func (s *MemoryStore) ReserveIdempotency(_ context.Context, rec IdempotencyRecord) (*IdempotencyRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	if existing, ok := s.idempotency[rec.ScopedKey]; ok {
		if existing.ExpiresAt.IsZero() || now.Before(existing.ExpiresAt) {
			if existing.RequestHash != rec.RequestHash {
				return nil, false, ErrIdempotencyConflict
			}
			return cloneViaJSON(existing), true, nil
		}
		delete(s.idempotency, rec.ScopedKey)
	}

	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.ExpiresAt.IsZero() {
		rec.ExpiresAt = now.Add(24 * time.Hour)
	}
	rec.State = IdemInProgress
	s.idempotency[rec.ScopedKey] = cloneViaJSON(&rec)
	if s.onMutate != nil {
		if err := s.onMutate(); err != nil {
			return nil, false, err
		}
	}
	return cloneViaJSON(&rec), false, nil
}

func (s *MemoryStore) CompleteIdempotency(_ context.Context, scopedKey string, state IdempotencyState, resourceID string, responseJSON []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.idempotency[scopedKey]
	if !ok {
		return ErrNotFound
	}
	existing.State = state
	existing.ResourceID = resourceID
	if len(responseJSON) > 0 {
		cp := make([]byte, len(responseJSON))
		copy(cp, responseJSON)
		existing.ResponseJSON = cp
	}
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) DeleteIdempotency(_ context.Context, scopedKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.idempotency, scopedKey)
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) SaveCustomer(_ context.Context, c *Customer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	s.customers[c.ID] = cloneViaJSON(c)
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) GetCustomer(_ context.Context, merchantID, tenantID, customerID string) (*Customer, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.customers[customerID]
	if !ok {
		return nil, ErrNotFound
	}
	if c.MerchantID != merchantID || (tenantID != "" && c.TenantID != tenantID) {
		return nil, ErrTenantMismatch
	}
	return cloneViaJSON(c), nil
}

func (s *MemoryStore) SavePaymentMethod(_ context.Context, pm *PaymentMethodRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pm.CreatedAt.IsZero() {
		pm.CreatedAt = time.Now().UTC()
	}
	s.methods[pm.ID] = cloneViaJSON(pm)
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) GetPaymentMethod(_ context.Context, merchantID, tenantID, methodID string) (*PaymentMethodRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pm, ok := s.methods[methodID]
	if !ok {
		return nil, ErrNotFound
	}
	if pm.MerchantID != merchantID || (tenantID != "" && pm.TenantID != tenantID) {
		return nil, ErrTenantMismatch
	}
	return cloneViaJSON(pm), nil
}

func (s *MemoryStore) SavePlan(_ context.Context, plan Plan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if plan.CreatedAt.IsZero() {
		plan.CreatedAt = time.Now().UTC()
	}
	s.plans[plan.MerchantID+":"+plan.ID] = plan
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) GetPlan(_ context.Context, merchantID, planID string) (Plan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pl, ok := s.plans[merchantID+":"+planID]
	if !ok {
		return Plan{}, ErrNotFound
	}
	return pl, nil
}

func (s *MemoryStore) SaveSubscription(_ context.Context, sub *Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = now
	}
	sub.UpdatedAt = now
	s.subscriptions[sub.ID] = cloneViaJSON(sub)
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) GetSubscription(_ context.Context, merchantID, tenantID, subID string) (*Subscription, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sub, ok := s.subscriptions[subID]
	if !ok {
		return nil, ErrNotFound
	}
	if sub.MerchantID != merchantID || (tenantID != "" && sub.TenantID != tenantID) {
		return nil, ErrTenantMismatch
	}
	return cloneViaJSON(sub), nil
}

func (s *MemoryStore) SaveInvoice(_ context.Context, inv *Invoice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = now
	}
	inv.UpdatedAt = now
	s.invoices[inv.ID] = cloneViaJSON(inv)
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) GetInvoice(_ context.Context, merchantID, tenantID, invID string) (*Invoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	inv, ok := s.invoices[invID]
	if !ok {
		return nil, ErrNotFound
	}
	if inv.MerchantID != merchantID || (tenantID != "" && inv.TenantID != tenantID) {
		return nil, ErrTenantMismatch
	}
	return cloneViaJSON(inv), nil
}

func (s *MemoryStore) ListSubscriptionInvoices(_ context.Context, merchantID, tenantID, subID string) ([]*Invoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Invoice
	for _, inv := range s.invoices {
		if inv.MerchantID == merchantID && (tenantID == "" || inv.TenantID == tenantID) && inv.SubscriptionID == subID {
			out = append(out, cloneViaJSON(inv))
		}
	}
	slices.SortFunc(out, func(a, b *Invoice) int {
		return a.CreatedAt.Compare(b.CreatedAt)
	})
	return out, nil
}

func (s *MemoryStore) SaveWebhookEvent(_ context.Context, ev *WebhookEventRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := ev.MerchantID + ":" + ev.ProviderName + ":" + ev.EventID
	s.webhooks[key] = cloneViaJSON(ev)
	if s.onMutate != nil {
		return s.onMutate()
	}
	return nil
}

func (s *MemoryStore) GetWebhookEvent(_ context.Context, merchantID, providerName, eventID string) (*WebhookEventRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := merchantID + ":" + providerName + ":" + eventID
	ev, ok := s.webhooks[key]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneViaJSON(ev), nil
}

func (s *MemoryStore) ListFailedWebhookEvents(_ context.Context, merchantID string) ([]*WebhookEventRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*WebhookEventRecord
	for _, ev := range s.webhooks {
		if (merchantID == "" || ev.MerchantID == merchantID) && ev.Status == WebhookFailed {
			out = append(out, cloneViaJSON(ev))
		}
	}
	return out, nil
}

type fileJournalSnapshot struct {
	Payments      map[string]*PaymentRecord       `json:"payments"`
	Idempotency   map[string]*IdempotencyRecord   `json:"idempotency"`
	Customers     map[string]*Customer            `json:"customers"`
	Methods       map[string]*PaymentMethodRecord `json:"methods"`
	Plans         map[string]Plan                 `json:"plans"`
	Subscriptions map[string]*Subscription        `json:"subscriptions"`
	Invoices      map[string]*Invoice             `json:"invoices"`
	Webhooks      map[string]*WebhookEventRecord  `json:"webhooks"`
}

// FileJournalStore wraps MemoryStore with atomic durable disk snapshots and write-through syncing
// so payment states, idempotency locks, and uncertain outcomes survive process crashes and restarts.
type FileJournalStore struct {
	*MemoryStore
	filePath string
	diskMu   sync.Mutex
}

// NewFileJournalStore opens or creates a durable FileJournalStore at filePath and recovers
// any existing state from disk. Any idempotency record that was left in IdemInProgress due to an
// abrupt process crash is automatically marked IdemUncertain and its PaymentRecord marked StatusUncertain!
func NewFileJournalStore(filePath string) (*FileJournalStore, error) {
	if strings.TrimSpace(filePath) == "" {
		return nil, errors.New("payment: FileJournalStore filePath cannot be empty")
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o750); err != nil {
		return nil, err
	}
	mem := NewMemoryStore()
	fjs := &FileJournalStore{
		MemoryStore: mem,
		filePath:    filePath,
	}
	if err := fjs.recoverFromDisk(); err != nil {
		return nil, err
	}
	mem.onMutate = fjs.flushLocked
	return fjs, nil
}

func (f *FileJournalStore) recoverFromDisk() error {
	f.diskMu.Lock()
	defer f.diskMu.Unlock()

	fHandle, err := os.Open(f.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer fHandle.Close()

	var snap fileJournalSnapshot
	scanner := bufio.NewScanner(fHandle)
	scanner.Buffer(make([]byte, 64*1024), 16<<20)
	var lastLine []byte
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			lastLine = []byte(line)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if len(lastLine) == 0 {
		return nil
	}
	if err := json.Unmarshal(lastLine, &snap); err != nil {
		return err
	}

	if snap.Payments != nil {
		f.payments = snap.Payments
	}
	if snap.Idempotency != nil {
		f.idempotency = snap.Idempotency
	}
	if snap.Customers != nil {
		f.customers = snap.Customers
	}
	if snap.Methods != nil {
		f.methods = snap.Methods
	}
	if snap.Plans != nil {
		f.plans = snap.Plans
	}
	if snap.Subscriptions != nil {
		f.subscriptions = snap.Subscriptions
	}
	if snap.Invoices != nil {
		f.invoices = snap.Invoices
	}
	if snap.Webhooks != nil {
		f.webhooks = snap.Webhooks
	}

	// Crash recovery invariant: any IdemInProgress operation interrupted by a crash
	// transitions to IdemUncertain, and its associated payment becomes StatusUncertain.
	for _, idem := range f.idempotency {
		if idem.State == IdemInProgress {
			idem.State = IdemUncertain
			if idem.ResourceID != "" {
				if p, ok := f.payments[idem.ResourceID]; ok && p.Status == StatusCreated {
					p.Status = StatusUncertain
					p.UncertainReason = "recovered_in_flight_operation_after_restart"
				}
			}
		}
	}
	return nil
}

func (f *FileJournalStore) flushLocked() error {
	f.diskMu.Lock()
	defer f.diskMu.Unlock()

	snap := fileJournalSnapshot{
		Payments:      f.payments,
		Idempotency:   f.idempotency,
		Customers:     f.customers,
		Methods:       f.methods,
		Plans:         f.plans,
		Subscriptions: f.subscriptions,
		Invoices:      f.invoices,
		Webhooks:      f.webhooks,
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmpPath := f.filePath + ".tmp"
	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, f.filePath)
}
