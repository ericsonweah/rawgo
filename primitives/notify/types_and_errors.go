package notify

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Sentinel errors returned by rawgo-notification.
var (
	// ErrNotFound indicates a notification or outbox record does not exist.
	ErrNotFound = errors.New("notify: notification not found")
	// ErrForbiddenRecipient indicates a user attempted to access another recipient's notification.
	ErrForbiddenRecipient = errors.New("notify: recipient access denied")
	// ErrCrossTenantAccess indicates an operation attempted to cross a tenant boundary.
	ErrCrossTenantAccess = errors.New("notify: cross-tenant access denied")
	// ErrInvalidNotification indicates missing recipient, title, or invalid notification fields.
	ErrInvalidNotification = errors.New("notify: invalid notification request")
	// ErrInvalidRecipient indicates an empty or malformed recipient identifier.
	ErrInvalidRecipient = errors.New("notify: invalid recipient identifier")
	// ErrInvalidChannel indicates an empty or malformed channel name.
	ErrInvalidChannel = errors.New("notify: invalid channel name")
	// ErrInvalidHandler indicates a nil delivery handler.
	ErrInvalidHandler = errors.New("notify: delivery handler cannot be nil")
	// ErrDuplicateChannel indicates a channel with the same name is already registered.
	ErrDuplicateChannel = errors.New("notify: duplicate channel registration")
	// ErrChannelNotRegistered indicates no handler is registered for the selected channel.
	ErrChannelNotRegistered = errors.New("notify: channel is not registered")
	// ErrUnavailableChannel indicates a channel is administratively disabled.
	ErrUnavailableChannel = errors.New("notify: channel is disabled or unavailable")
	// ErrInvalidDestination indicates a destination address/token is missing or invalid.
	ErrInvalidDestination = errors.New("notify: invalid or missing channel destination")
	// ErrInvalidConfig indicates invalid dispatcher or policy configuration.
	ErrInvalidConfig = errors.New("notify: invalid dispatcher configuration")
	// ErrTooManyRecipients indicates a request exceeded MaxRecipientsPerBatch.
	ErrTooManyRecipients = errors.New("notify: recipient count exceeds batch limit")
	// ErrTooManyChannels indicates a request exceeded MaxChannelsPerNotification.
	ErrTooManyChannels = errors.New("notify: channel count exceeds limit")
	// ErrPayloadTooLarge indicates a payload exceeded MaxPayloadBytes.
	ErrPayloadTooLarge = errors.New("notify: payload size exceeds limit")
	// ErrMetadataLimitExceeded indicates metadata count or key/value length exceeded limits.
	ErrMetadataLimitExceeded = errors.New("notify: metadata exceeds configured limits")
	// ErrNotificationExpired indicates the notification's ExpiresAt timestamp has passed.
	ErrNotificationExpired = errors.New("notify: notification has expired")
	// ErrChannelRateLimited indicates a channel's outbound token-bucket rate limit was exceeded.
	ErrChannelRateLimited = errors.New("notify: channel outbound rate limit exceeded")
	// ErrPreferenceLookupFailed indicates the PreferenceProvider returned an error.
	ErrPreferenceLookupFailed = errors.New("notify: preference lookup failed")
	// ErrDestinationLookupFailed indicates the DestinationResolver returned an error.
	ErrDestinationLookupFailed = errors.New("notify: destination lookup failed")
	// ErrAudienceResolutionFailed indicates the AudienceResolver returned an error.
	ErrAudienceResolutionFailed = errors.New("notify: audience resolution failed")
	// ErrRenderFailed indicates the ContentRenderer failed to render localized/channel content.
	ErrRenderFailed = errors.New("notify: content rendering failed")
	// ErrDeliveryFailed indicates one or more notification channels failed or were rejected.
	ErrDeliveryFailed = errors.New("notify: channel delivery failed")
	// ErrUncertainDelivery indicates a handler timed out, was canceled mid-flight, or panicked,
	// leaving the downstream delivery state uncertain.
	ErrUncertainDelivery = errors.New("notify: delivery outcome is uncertain")
	// ErrOverloaded indicates the dispatcher's bounded admission or async queue is full.
	ErrOverloaded = errors.New("notify: dispatcher admission capacity exceeded")
	// ErrAsyncNotStarted indicates EnqueueAsync was called before StartAsync.
	ErrAsyncNotStarted = errors.New("notify: async workers have not been started")
	// ErrDispatcherClosed indicates the dispatcher has been shut down.
	ErrDispatcherClosed = errors.New("notify: dispatcher is closed")
	// ErrReentrantShutdown indicates Shutdown/Close was invoked from inside an active callback.
	ErrReentrantShutdown = errors.New("notify: reentrant shutdown from handler or worker")
)

// OutcomeStatus represents the explicit outcome of a per-recipient, per-channel decision or attempt.
type OutcomeStatus string

const (
	// OutcomeAccepted indicates the application handler returned nil error.
	// It does not imply downstream recipient device display or reading.
	OutcomeAccepted OutcomeStatus = "accepted"
	// OutcomeConfirmed indicates the handler returned explicit delivery confirmation evidence.
	OutcomeConfirmed OutcomeStatus = "confirmed"
	// OutcomeSuppressed indicates policy prevented delivery (opt-out, disabled channel,
	// duplicate recipient, idempotency duplicate, frequency cap, or coalescing).
	OutcomeSuppressed OutcomeStatus = "suppressed"
	// OutcomeDeferred indicates delivery is currently ineligible due to recipient-local
	// quiet hours or a rate-limit window; NextEligibleAt reports when it becomes eligible.
	OutcomeDeferred OutcomeStatus = "deferred"
	// OutcomeRejected indicates validation, tenant scope, preference lookup failure,
	// missing destination, missing handler, rendering error, or expiry prevented handoff.
	OutcomeRejected OutcomeStatus = "rejected"
	// OutcomeFailedTransient indicates retryable handler errors exhausted the retry budget.
	OutcomeFailedTransient OutcomeStatus = "failed_transient"
	// OutcomeFailedPermanent indicates a non-retryable handler error occurred.
	OutcomeFailedPermanent OutcomeStatus = "failed_permanent"
	// OutcomeUncertain indicates cancellation, timeout, panic, or explicit uncertainty occurred
	// during handler execution. Never treated as a proven non-delivery.
	OutcomeUncertain OutcomeStatus = "uncertain"
	// OutcomePlanned is used exclusively in DispatchPlan previews for eligible deliveries.
	OutcomePlanned OutcomeStatus = "planned"
)

// DecisionReason identifies the machine-readable reason for a delivery decision or outcome.
type DecisionReason string

const (
	ReasonEligible                   DecisionReason = "eligible"
	ReasonEmergencyOverride          DecisionReason = "emergency_override"
	ReasonFallbackSelected           DecisionReason = "fallback_selected"
	ReasonGlobalOptOut               DecisionReason = "global_opt_out"
	ReasonCategoryOptOut             DecisionReason = "category_opt_out"
	ReasonMissingExplicitConsent     DecisionReason = "missing_explicit_consent"
	ReasonChannelOptOut              DecisionReason = "channel_opt_out"
	ReasonOptedOutAfterPlan          DecisionReason = "opted_out_after_plan"
	ReasonChannelExcluded            DecisionReason = "channel_excluded"
	ReasonTenantChannelDisabled      DecisionReason = "tenant_channel_disabled"
	ReasonChannelDisabled            DecisionReason = "channel_disabled"
	ReasonDuplicateRecipient         DecisionReason = "duplicate_recipient"
	ReasonDuplicateIdempotencyKey    DecisionReason = "duplicate_idempotency_key"
	ReasonIdempotencyInFlight        DecisionReason = "idempotency_in_flight"
	ReasonIdempotencyUncertainPrior  DecisionReason = "idempotency_uncertain_prior"
	ReasonFrequencyCapExceeded       DecisionReason = "frequency_cap_exceeded"
	ReasonChannelRateLimited         DecisionReason = "channel_rate_limited"
	ReasonCoalesced                  DecisionReason = "coalesced"
	ReasonQuietHours                 DecisionReason = "quiet_hours"
	ReasonMissingTimeZone            DecisionReason = "missing_time_zone"
	ReasonInvalidTimeZone            DecisionReason = "invalid_time_zone"
	ReasonExpired                    DecisionReason = "expired"
	ReasonInvalidInput               DecisionReason = "invalid_input"
	ReasonCrossTenant                DecisionReason = "cross_tenant"
	ReasonPreferenceLookupFailed     DecisionReason = "preference_lookup_failed"
	ReasonDestinationLookupFailed    DecisionReason = "destination_lookup_failed"
	ReasonMissingDestination         DecisionReason = "missing_destination"
	ReasonInvalidDestination         DecisionReason = "invalid_destination"
	ReasonMissingHandler             DecisionReason = "missing_handler"
	ReasonRenderFailed               DecisionReason = "render_failed"
	ReasonContextCanceledBeforeStart DecisionReason = "context_canceled_before_start"
	ReasonOverloaded                 DecisionReason = "overloaded"
	ReasonHandlerAccepted            DecisionReason = "handler_accepted"
	ReasonHandlerConfirmed           DecisionReason = "handler_confirmed"
	ReasonHandlerTransientFailure    DecisionReason = "handler_transient_failure"
	ReasonHandlerPermanentFailure    DecisionReason = "handler_permanent_failure"
	ReasonHandlerTimeoutOrCanceled   DecisionReason = "handler_timeout_or_canceled"
	ReasonHandlerPanicked            DecisionReason = "handler_panicked"
	ReasonHandlerUncertain           DecisionReason = "handler_uncertain"
)

// SelectionSource records which precedence layer selected the candidate channel list.
type SelectionSource string

const (
	SelectionSourceEmergencyOverride   SelectionSource = "emergency_override"
	SelectionSourcePerSendRequest      SelectionSource = "per_send_request"
	SelectionSourceRecipientCategory   SelectionSource = "recipient_category_preference"
	SelectionSourceRecipientPreference SelectionSource = "recipient_preference"
	SelectionSourceCategoryPolicy      SelectionSource = "category_policy"
	SelectionSourceTenantPolicy        SelectionSource = "tenant_policy"
	SelectionSourceApplicationDefault  SelectionSource = "application_default"
)

// FailureKind classifies handler or pre-handoff errors for retry and fallback orchestration.
type FailureKind string

const (
	FailureNone       FailureKind = "none"
	FailureValidation FailureKind = "validation"
	FailureLookup     FailureKind = "lookup"
	FailureRender     FailureKind = "render"
	FailureTransient  FailureKind = "transient"
	FailurePermanent  FailureKind = "permanent"
	FailureUncertain  FailureKind = "uncertain"
)

// Priority represents notification urgency. Priority never overrides recipient consent
// or channel availability restrictions.
type Priority string

const (
	PriorityLow    Priority = "low"
	PriorityNormal Priority = "normal"
	PriorityHigh   Priority = "high"
	PriorityUrgent Priority = "urgent"
)

// HandlerFailureError wraps an error from a channel handler with explicit retryability
// and optional provider Retry-After hint.
type HandlerFailureError struct {
	Kind       FailureKind
	RetryAfter time.Duration
	Cause      error
}

func (e *HandlerFailureError) Error() string {
	if e == nil || e.Cause == nil {
		return "notify: handler failure"
	}
	return e.Cause.Error()
}

func (e *HandlerFailureError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// RetryableError marks err as a transient failure eligible for bounded retry,
// optionally carrying a provider Retry-After duration hint.
func RetryableError(err error, retryAfter time.Duration) error {
	if err == nil {
		return nil
	}
	return &HandlerFailureError{
		Kind:       FailureTransient,
		RetryAfter: retryAfter,
		Cause:      err,
	}
}

// PermanentError marks err as a permanent non-retryable handler failure.
func PermanentError(err error) error {
	if err == nil {
		return nil
	}
	return &HandlerFailureError{
		Kind:  FailurePermanent,
		Cause: err,
	}
}

// UncertainError marks err as having an uncertain delivery outcome (e.g., connection dropped
// after writing request bytes before reading response). It prevents automatic retries and fallback.
func UncertainError(err error) error {
	if err == nil {
		return nil
	}
	return &HandlerFailureError{
		Kind:  FailureUncertain,
		Cause: fmt.Errorf("%w: %w", ErrUncertainDelivery, err),
	}
}

// HandlerPanicError records a recovered panic from a channel handler or application callback.
type HandlerPanicError struct {
	Component string
	Channel   string
	Value     any
}

func (e *HandlerPanicError) Error() string {
	return fmt.Sprintf("notify: panic in %s (%s): %v", e.Component, e.Channel, e.Value)
}

func (e *HandlerPanicError) Unwrap() error {
	return ErrUncertainDelivery
}

// CloneablePayload can be implemented by custom payload structs to provide a deep copy
// per handler invocation so concurrent or sequential handlers cannot mutate shared state.
type CloneablePayload interface {
	ClonePayload() any
}

func cloneAnyPayload(p any) any {
	if p == nil {
		return nil
	}
	if cp, ok := p.(CloneablePayload); ok {
		return cp.ClonePayload()
	}
	switch v := p.(type) {
	case []byte:
		return append([]byte(nil), v...)
	case map[string]string:
		out := make(map[string]string, len(v))
		for k, val := range v {
			out[k] = val
		}
		return out
	case map[string]any:
		return cloneMapAny(v)
	case []string:
		return append([]string(nil), v...)
	default:
		return p
	}
}

func cloneMapAny(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyPayload(v)
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func estimatePayloadBytes(title, body string, payload any) int {
	total := len(title) + len(body)
	if payload == nil {
		return total
	}
	switch v := payload.(type) {
	case []byte:
		return total + len(v)
	case string:
		return total + len(v)
	case map[string]string:
		for k, val := range v {
			total += len(k) + len(val)
		}
		return total
	case map[string]any:
		for k, val := range v {
			total += len(k) + estimatePayloadBytes("", "", val)
		}
		return total
	default:
		return total + 64
	}
}

// DeliveryReceipt records the delivery outcome for a specific channel on a Notification.
// Preserved for full backward compatibility with v0.1.0 callers while carrying extended
// outcome and correlation fields.
type DeliveryReceipt struct {
	Channel           string         `json:"channel"`
	Status            string         `json:"status"` // "delivered", "failed", "suppressed", "deferred", "uncertain", "rejected"
	Outcome           OutcomeStatus  `json:"outcome,omitempty"`
	Reason            DecisionReason `json:"reason,omitempty"`
	Attempts          int            `json:"attempts"`
	AttemptID         string         `json:"attempt_id,omitempty"`
	ProviderMessageID string         `json:"provider_message_id,omitempty"`
	MaskedDestination string         `json:"masked_destination,omitempty"`
	NextEligibleAt    *time.Time     `json:"next_eligible_at,omitempty"`
	Error             string         `json:"error,omitempty"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

// Notification represents an application notification targeted at a single recipient.
type Notification struct {
	ID               string                     `json:"id"`
	TenantID         string                     `json:"tenant_id,omitempty"`
	CorrelationID    string                     `json:"correlation_id,omitempty"`
	IdempotencyKey   string                     `json:"idempotency_key,omitempty"`
	CoalesceKey      string                     `json:"coalesce_key,omitempty"`
	RecipientID      string                     `json:"recipient_id"`
	RecipientAddress string                     `json:"recipient_address,omitempty"`
	Destinations     map[string]string          `json:"destinations,omitempty"`
	Locale           string                     `json:"locale,omitempty"`
	TimeZone         string                     `json:"time_zone,omitempty"`
	Title            string                     `json:"title"`
	Body             string                     `json:"body"`
	HTMLBody         string                     `json:"html_body,omitempty"`
	MarkdownBody     string                     `json:"markdown_body,omitempty"`
	Category         string                     `json:"category,omitempty"`
	Priority         Priority                   `json:"priority,omitempty"`
	ActionURL        string                     `json:"action_url,omitempty"`
	TemplateID       string                     `json:"template_id,omitempty"`
	Payload          any                        `json:"payload,omitempty"`
	Channels         []string                   `json:"channels"`
	AllowedChannels  []string                   `json:"allowed_channels,omitempty"`
	ExcludedChannels []string                   `json:"excluded_channels,omitempty"`
	ExpiresAt        *time.Time                 `json:"expires_at,omitempty"`
	Metadata         map[string]string          `json:"metadata,omitempty"`
	Read             bool                       `json:"read"`
	CreatedAt        time.Time                  `json:"created_at"`
	ReadAt           *time.Time                 `json:"read_at,omitempty"`
	Dismissed        bool                       `json:"dismissed,omitempty"`
	DismissedAt      *time.Time                 `json:"dismissed_at,omitempty"`
	Deliveries       map[string]DeliveryReceipt `json:"deliveries"`
}

// Clone returns a deep copy of Notification so mutations never affect other handlers or callers.
func (n Notification) Clone() Notification {
	cp := n
	if n.Channels != nil {
		cp.Channels = append([]string(nil), n.Channels...)
	}
	if n.AllowedChannels != nil {
		cp.AllowedChannels = append([]string(nil), n.AllowedChannels...)
	}
	if n.ExcludedChannels != nil {
		cp.ExcludedChannels = append([]string(nil), n.ExcludedChannels...)
	}
	if n.Destinations != nil {
		cp.Destinations = cloneStringMap(n.Destinations)
	}
	if n.Metadata != nil {
		cp.Metadata = cloneStringMap(n.Metadata)
	}
	if n.Payload != nil {
		cp.Payload = cloneAnyPayload(n.Payload)
	}
	if n.Deliveries != nil {
		cp.Deliveries = make(map[string]DeliveryReceipt, len(n.Deliveries))
		for k, v := range n.Deliveries {
			if v.NextEligibleAt != nil {
				t := *v.NextEligibleAt
				v.NextEligibleAt = &t
			}
			cp.Deliveries[k] = v
		}
	}
	if n.ExpiresAt != nil {
		t := *n.ExpiresAt
		cp.ExpiresAt = &t
	}
	if n.ReadAt != nil {
		t := *n.ReadAt
		cp.ReadAt = &t
	}
	if n.DismissedAt != nil {
		t := *n.DismissedAt
		cp.DismissedAt = &t
	}
	return cp
}

// RecipientTarget identifies a recipient and optional explicit per-channel destinations,
// locale, and time zone overrides.
type RecipientTarget struct {
	RecipientID      string            `json:"recipient_id"`
	RecipientAddress string            `json:"recipient_address,omitempty"`
	Destinations     map[string]string `json:"destinations,omitempty"`
	Locale           string            `json:"locale,omitempty"`
	TimeZone         string            `json:"time_zone,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// Clone returns a deep copy of RecipientTarget.
func (rt RecipientTarget) Clone() RecipientTarget {
	cp := rt
	cp.Destinations = cloneStringMap(rt.Destinations)
	cp.Metadata = cloneStringMap(rt.Metadata)
	return cp
}

// Request represents a rich single-recipient or multi-recipient notification dispatch or plan request.
type Request struct {
	ID                  string            `json:"id,omitempty"`
	TenantID            string            `json:"tenant_id,omitempty"`
	CorrelationID       string            `json:"correlation_id,omitempty"`
	IdempotencyKey      string            `json:"idempotency_key,omitempty"`
	CoalesceKey         string            `json:"coalesce_key,omitempty"`
	Category            string            `json:"category,omitempty"`
	Priority            Priority          `json:"priority,omitempty"`
	RecipientID         string            `json:"recipient_id,omitempty"`
	RecipientAddress    string            `json:"recipient_address,omitempty"`
	Destinations        map[string]string `json:"destinations,omitempty"`
	Locale              string            `json:"locale,omitempty"`
	TimeZone            string            `json:"time_zone,omitempty"`
	Recipients          []RecipientTarget `json:"recipients,omitempty"`
	AudienceID          string            `json:"audience_id,omitempty"`
	Channels            []string          `json:"channels,omitempty"`
	AllowedChannels     []string          `json:"allowed_channels,omitempty"`
	ExcludedChannels    []string          `json:"excluded_channels,omitempty"`
	FallbackChannels    []string          `json:"fallback_channels,omitempty"`
	FallbackMode        FallbackMode      `json:"fallback_mode,omitempty"`
	Title               string            `json:"title"`
	Body                string            `json:"body"`
	MarkdownBody        string            `json:"markdown_body,omitempty"`
	ActionURL           string            `json:"action_url,omitempty"`
	TemplateID          string            `json:"template_id,omitempty"`
	Payload             any               `json:"payload,omitempty"`
	Metadata            map[string]string `json:"metadata,omitempty"`
	ExpiresAt           *time.Time        `json:"expires_at,omitempty"`
	Now                 time.Time         `json:"-"` // Optional deterministic clock override for evaluation
	StoreInInbox        *bool             `json:"store_in_inbox,omitempty"`
	ForceRetryUncertain bool              `json:"force_retry_uncertain,omitempty"`
}

// Clone returns a deep copy of Request.
func (r Request) Clone() Request {
	cp := r
	cp.Destinations = cloneStringMap(r.Destinations)
	if r.Recipients != nil {
		cp.Recipients = make([]RecipientTarget, len(r.Recipients))
		for i, rt := range r.Recipients {
			cp.Recipients[i] = rt.Clone()
		}
	}
	if r.Channels != nil {
		cp.Channels = append([]string(nil), r.Channels...)
	}
	if r.AllowedChannels != nil {
		cp.AllowedChannels = append([]string(nil), r.AllowedChannels...)
	}
	if r.ExcludedChannels != nil {
		cp.ExcludedChannels = append([]string(nil), r.ExcludedChannels...)
	}
	if r.FallbackChannels != nil {
		cp.FallbackChannels = append([]string(nil), r.FallbackChannels...)
	}
	cp.Metadata = cloneStringMap(r.Metadata)
	cp.Payload = cloneAnyPayload(r.Payload)
	if r.ExpiresAt != nil {
		t := *r.ExpiresAt
		cp.ExpiresAt = &t
	}
	if r.StoreInInbox != nil {
		b := *r.StoreInInbox
		cp.StoreInInbox = &b
	}
	return cp
}

// SendRequest is an alias for Request.
type SendRequest = Request

// BatchRequest wraps multiple independent notification Requests for bounded batch execution.
type BatchRequest struct {
	BatchID        string    `json:"batch_id,omitempty"`
	TenantID       string    `json:"tenant_id,omitempty"`
	CorrelationID  string    `json:"correlation_id,omitempty"`
	MaxConcurrency int       `json:"max_concurrency,omitempty"`
	Requests       []Request `json:"requests"`
}

// DeliveryEnvelope is passed to a DeliveryHandler for a single recipient and channel attempt.
// Each attempt receives an isolated deep copy of Payload and Metadata.
type DeliveryEnvelope struct {
	NotificationID string            `json:"notification_id"`
	AttemptID      string            `json:"attempt_id"`
	CorrelationID  string            `json:"correlation_id,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	TenantID       string            `json:"tenant_id,omitempty"`
	RecipientID    string            `json:"recipient_id"`
	Channel        string            `json:"channel"`
	Destination    string            `json:"destination"`
	Category       string            `json:"category,omitempty"`
	Priority       Priority          `json:"priority,omitempty"`
	Locale               string            `json:"locale,omitempty"`
	Title                string            `json:"title"`
	Body                 string            `json:"body"`
	HTMLBody             string            `json:"html_body,omitempty"`
	MarkdownBody         string            `json:"markdown_body,omitempty"`
	ActionURL            string            `json:"action_url,omitempty"`
	ContentType          string            `json:"content_type,omitempty"`
	MultipartAlternative bool              `json:"multipart_alternative,omitempty"`
	Payload              any               `json:"payload,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	AttemptNumber  int               `json:"attempt_number"`
	MaxAttempts    int               `json:"max_attempts"`
	DispatchedAt   time.Time         `json:"dispatched_at"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
}

// HandlerResult carries optional confirmation and provider metadata returned by a DeliveryHandler.
type HandlerResult struct {
	// ProviderMessageID is an optional downstream correlation or receipt ID.
	ProviderMessageID string `json:"provider_message_id,omitempty"`
	// Confirmed should be set true only when the handler has verified synchronous delivery
	// confirmation (promoting OutcomeAccepted to OutcomeConfirmed).
	Confirmed bool `json:"confirmed,omitempty"`
	// RetryAfter is an optional provider-supplied backoff hint when returning a transient error.
	RetryAfter time.Duration `json:"retry_after,omitempty"`
	// Retryable optionally overrides automatic error classification when returning a non-nil error.
	Retryable *bool `json:"retryable,omitempty"`
}

// DeliveryHandler is the rich channel handler interface supporting delivery confirmation
// evidence and provider retry hints.
type DeliveryHandler interface {
	Name() string
	Deliver(ctx context.Context, env DeliveryEnvelope) (HandlerResult, error)
}

// HandlerFunc adapts a function into a DeliveryHandler.
type HandlerFunc struct {
	ChannelName string
	Fn          func(ctx context.Context, env DeliveryEnvelope) (HandlerResult, error)
}

// Name returns the channel name.
func (hf HandlerFunc) Name() string { return hf.ChannelName }

// Deliver invokes hf.Fn.
func (hf HandlerFunc) Deliver(ctx context.Context, env DeliveryEnvelope) (HandlerResult, error) {
	return hf.Fn(ctx, env)
}

// Channel is the simple notification transport interface (preserved from v0.1.0).
// Any Channel registered via RegisterChannel is seamlessly adapted into the unified engine.
type Channel interface {
	Name() string
	Send(ctx context.Context, n Notification) error
}

// ChannelFunc adapts a function to the Channel interface.
type ChannelFunc struct {
	ChannelName string
	Fn          func(ctx context.Context, n Notification) error
}

// Name returns the channel name.
func (cf ChannelFunc) Name() string { return cf.ChannelName }

// Send invokes cf.Fn.
func (cf ChannelFunc) Send(ctx context.Context, n Notification) error {
	return cf.Fn(ctx, n)
}

// DestinationNormalizer validates and normalizes a raw destination string for a channel.
type DestinationNormalizer func(channel, raw string) (string, error)

// ChannelConfig configures a channel handler and optional per-channel policy overrides.
type ChannelConfig struct {
	Name                  string
	Handler               DeliveryHandler
	LegacyChannel         Channel
	Enabled               bool
	RequireDestination    bool
	DestinationNormalizer DestinationNormalizer
	RetryPolicy           *RetryPolicy
}

// ChannelOutcome records the complete decision, attempt history, and final outcome for one
// recipient and one channel.
type ChannelOutcome struct {
	NotificationID    string            `json:"notification_id"`
	CorrelationID     string            `json:"correlation_id,omitempty"`
	AttemptID         string            `json:"attempt_id,omitempty"`
	TenantID          string            `json:"tenant_id,omitempty"`
	RecipientID       string            `json:"recipient_id"`
	Channel           string            `json:"channel"`
	Outcome           OutcomeStatus     `json:"outcome"`
	Reason            DecisionReason    `json:"reason"`
	SelectionSource   SelectionSource   `json:"selection_source,omitempty"`
	FailureKind       FailureKind       `json:"failure_kind,omitempty"`
	Attempts          int               `json:"attempts"`
	IsFallback        bool              `json:"is_fallback,omitempty"`
	PrimaryChannel    string            `json:"primary_channel,omitempty"`
	MaskedDestination string            `json:"masked_destination,omitempty"`
	RawDestination    string            `json:"raw_destination,omitempty"` // Populated only when IncludeSensitiveDiagnostics is true
	ProviderMessageID string            `json:"provider_message_id,omitempty"`
	NextEligibleAt    *time.Time        `json:"next_eligible_at,omitempty"`
	Duration          time.Duration     `json:"duration,omitempty"`
	Panicked          bool              `json:"panicked,omitempty"`
	Error             string            `json:"error,omitempty"`
	Explanation       string            `json:"explanation,omitempty"`
	DecidedAt         time.Time         `json:"decided_at"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// RecipientReport aggregates the preference state, channel decisions, and delivery outcomes
// for a single recipient within a Request.
type RecipientReport struct {
	NotificationID  string           `json:"notification_id"`
	TenantID        string           `json:"tenant_id,omitempty"`
	RecipientID     string           `json:"recipient_id"`
	PreferenceState PreferenceState  `json:"preference_state"`
	SelectionSource SelectionSource  `json:"selection_source,omitempty"`
	Outcomes        []ChannelOutcome `json:"outcomes"`
	Delivered       bool             `json:"delivered"`
	Suppressed      bool             `json:"suppressed"`
	Deferred        bool             `json:"deferred"`
	Rejected        bool             `json:"rejected"`
	Uncertain       bool             `json:"uncertain"`
	Failed          bool             `json:"failed"`

	preChannelBlocked bool
	inAppOptedOut     bool
	isEmergency       bool
	renderedInApp     *RenderedContent
}

// DispatchReport summarizes the execution of a Request across all resolved recipients and channels.
type DispatchReport struct {
	RequestID           string            `json:"request_id"`
	TenantID            string            `json:"tenant_id,omitempty"`
	CorrelationID       string            `json:"correlation_id,omitempty"`
	Category            string            `json:"category,omitempty"`
	StartedAt           time.Time         `json:"started_at"`
	CompletedAt         time.Time         `json:"completed_at"`
	Duration            time.Duration     `json:"duration"`
	Recipients          []RecipientReport `json:"recipients"`
	AcceptedCount       int               `json:"accepted_count"`
	ConfirmedCount      int               `json:"confirmed_count"`
	SuppressedCount     int               `json:"suppressed_count"`
	DeferredCount       int               `json:"deferred_count"`
	RejectedCount       int               `json:"rejected_count"`
	FailedCount         int               `json:"failed_count"`
	UncertainCount      int               `json:"uncertain_count"`
	TotalAttempts       int               `json:"total_attempts"`
	StoredNotifications []Notification    `json:"stored_notifications,omitempty"`
}

// BatchReport summarizes the execution of a BatchRequest.
type BatchReport struct {
	BatchID         string           `json:"batch_id"`
	TenantID        string           `json:"tenant_id,omitempty"`
	CorrelationID   string           `json:"correlation_id,omitempty"`
	StartedAt       time.Time        `json:"started_at"`
	CompletedAt     time.Time        `json:"completed_at"`
	Duration        time.Duration    `json:"duration"`
	Reports         []DispatchReport `json:"reports"`
	AcceptedCount   int              `json:"accepted_count"`
	ConfirmedCount  int              `json:"confirmed_count"`
	SuppressedCount int              `json:"suppressed_count"`
	DeferredCount   int              `json:"deferred_count"`
	RejectedCount   int              `json:"rejected_count"`
	FailedCount     int              `json:"failed_count"`
	UncertainCount  int              `json:"uncertain_count"`
}

// PlannedRecipient captures the side-effect-free preview for one recipient in a DispatchPlan.
type PlannedRecipient struct {
	NotificationID  string           `json:"notification_id"`
	TenantID        string           `json:"tenant_id,omitempty"`
	RecipientID     string           `json:"recipient_id"`
	PreferenceState PreferenceState  `json:"preference_state"`
	SelectionSource SelectionSource  `json:"selection_source,omitempty"`
	Decisions       []ChannelOutcome `json:"decisions"`
	FallbackChain   []string         `json:"fallback_chain,omitempty"`
}

// DispatchPlan is an inspectable, side-effect-free delivery preview produced by Dispatcher.Plan.
type DispatchPlan struct {
	PlanID        string             `json:"plan_id"`
	Request       Request            `json:"request"`
	PlannedAt     time.Time          `json:"planned_at"`
	Recipients    []PlannedRecipient `json:"recipients"`
	EligibleCount int                `json:"eligible_count"`
	Suppressed    int                `json:"suppressed_count"`
	Deferred      int                `json:"deferred_count"`
	Rejected      int                `json:"rejected_count"`
}

// DispatchError aggregates one or more per-recipient or per-channel failures while preserving
// errors.Is compatibility with ErrDeliveryFailed, ErrUncertainDelivery, and underlying causes.
type DispatchError struct {
	Causes []error
}

func (e *DispatchError) Error() string {
	if e == nil || len(e.Causes) == 0 {
		return ErrDeliveryFailed.Error()
	}
	if len(e.Causes) == 1 {
		return e.Causes[0].Error()
	}
	var sb strings.Builder
	sb.WriteString(ErrDeliveryFailed.Error())
	sb.WriteString(": ")
	for i, c := range e.Causes {
		if i > 0 {
			sb.WriteString("; ")
		}
		sb.WriteString(c.Error())
	}
	return sb.String()
}

func (e *DispatchError) Unwrap() []error {
	if e == nil {
		return nil
	}
	return e.Causes
}

// MaskDestination produces a privacy-safe diagnostic representation of an email address,
// phone number, webhook URL, or push device token so private destinations are not leaked
// in logs, plans, or metrics.
func MaskDestination(channel, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	chLower := strings.ToLower(strings.TrimSpace(channel))

	// URL masking (e.g., webhook URLs)
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") || chLower == "webhook" {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			return u.Scheme + "://" + u.Host + "/***"
		}
	}

	// Email masking
	if at := strings.IndexByte(raw, '@'); at > 0 {
		local := raw[:at]
		domain := raw[at+1:]
		if len(local) <= 1 {
			return "*@" + domain
		}
		if len(local) == 2 {
			return local[:1] + "*@" + domain
		}
		return local[:1] + "***" + local[len(local)-1:] + "@" + domain
	}

	// Phone / token masking
	if len(raw) <= 4 {
		return "****"
	}
	if strings.HasPrefix(raw, "+") && len(raw) > 6 {
		return raw[:2] + strings.Repeat("*", len(raw)-6) + raw[len(raw)-4:]
	}
	if len(raw) > 8 {
		return raw[:3] + "****" + raw[len(raw)-3:]
	}
	return raw[:1] + "***" + raw[len(raw)-1:]
}

var sensitiveMetadataFragments = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"api_key",
	"apikey",
	"private_key",
	"authorization",
	"cookie",
	"credential",
	"webhook_url",
}

func isSensitiveMetadataKey(k string) bool {
	lower := strings.ToLower(strings.TrimSpace(k))
	for _, frag := range sensitiveMetadataFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

// RedactMetadata returns a copy of meta with sensitive keys replaced by "[REDACTED]".
func RedactMetadata(meta map[string]string) map[string]string {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		if isSensitiveMetadataKey(k) {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

// DefaultNormalizeDestination performs standard, deterministic normalization and basic syntax
// validation for common channel types ("mail"/"email", "sms"/"voice"/"phone", "webhook", "in_app").
func DefaultNormalizeDestination(channel, raw string) (string, error) {
	ch := strings.ToLower(strings.TrimSpace(channel))
	trimmed := strings.TrimSpace(raw)
	if ch == "in_app" {
		return trimmed, nil
	}
	if trimmed == "" {
		return "", ErrInvalidDestination
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", fmt.Errorf("%w: destination contains control characters", ErrInvalidDestination)
	}
	switch ch {
	case "mail", "email":
		at := strings.LastIndexByte(trimmed, '@')
		if at <= 0 || at == len(trimmed)-1 || !strings.Contains(trimmed[at+1:], ".") {
			return "", fmt.Errorf("%w: malformed email destination", ErrInvalidDestination)
		}
		return strings.ToLower(trimmed), nil
	case "webhook":
		u, err := url.Parse(trimmed)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", fmt.Errorf("%w: webhook destination must be an http(s) URL", ErrInvalidDestination)
		}
		return trimmed, nil
	case "sms", "voice", "phone":
		// Strip visual separators while preserving leading '+' and digits
		var sb strings.Builder
		for i, r := range trimmed {
			if r == '+' && i == 0 {
				sb.WriteRune(r)
			} else if r >= '0' && r <= '9' {
				sb.WriteRune(r)
			} else if r == ' ' || r == '-' || r == '(' || r == ')' || r == '.' {
				continue
			} else {
				return "", fmt.Errorf("%w: invalid character in phone destination", ErrInvalidDestination)
			}
		}
		norm := sb.String()
		digits := strings.TrimPrefix(norm, "+")
		if len(digits) < 7 || len(digits) > 15 {
			return "", fmt.Errorf("%w: phone destination must have 7..15 digits", ErrInvalidDestination)
		}
		return norm, nil
	default:
		return trimmed, nil
	}
}

// ObservationHooks provides low-cardinality, privacy-safe callbacks for decisions,
// attempts, retries, fallbacks, suppressions, deferrals, overload, and shutdown.
// Panics inside any hook are recovered and counted without disrupting dispatch.
type ObservationHooks struct {
	OnPlan            func(plan *DispatchPlan)
	OnDecision        func(outcome ChannelOutcome)
	OnAttemptStart    func(env DeliveryEnvelope)
	OnAttemptComplete func(outcome ChannelOutcome)
	OnRetry           func(env DeliveryEnvelope, nextDelay time.Duration, err error)
	OnFallback        func(tenantID, recipientID, fromChannel, toChannel string, reason DecisionReason)
	OnSuppressed      func(outcome ChannelOutcome)
	OnDeferred        func(outcome ChannelOutcome)
	OnOverload        func(tenantID, category string, policy OverloadPolicy)
	OnShutdown        func(stats DispatcherStats)
}

// DispatcherStats reports point-in-time operational counters for a Dispatcher.
type DispatcherStats struct {
	RegisteredChannels   int    `json:"registered_channels"`
	InboxCount           int    `json:"inbox_count"`
	AsyncWorkers         int    `json:"async_workers"`
	AsyncQueued          int    `json:"async_queued"`
	InFlightHandlers     int64  `json:"in_flight_handlers"`
	PlansTotal           uint64 `json:"plans_total"`
	DispatchesTotal      uint64 `json:"dispatches_total"`
	AcceptedTotal        uint64 `json:"accepted_total"`
	ConfirmedTotal       uint64 `json:"confirmed_total"`
	SuppressedTotal      uint64 `json:"suppressed_total"`
	DeferredTotal        uint64 `json:"deferred_total"`
	RejectedTotal        uint64 `json:"rejected_total"`
	FailedTransientTotal uint64 `json:"failed_transient_total"`
	FailedPermanentTotal uint64 `json:"failed_permanent_total"`
	UncertainTotal       uint64 `json:"uncertain_total"`
	RetriesTotal         uint64 `json:"retries_total"`
	FallbacksTotal       uint64 `json:"fallbacks_total"`
	OverloadsTotal       uint64 `json:"overloads_total"`
	HandlerPanicsTotal   uint64 `json:"handler_panics_total"`
	ObserverPanicsTotal  uint64 `json:"observer_panics_total"`
}
