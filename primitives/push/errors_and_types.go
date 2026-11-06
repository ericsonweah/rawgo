package push

import (
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Sentinel errors returned by rawgo-push operations and inspectable via errors.Is.
var (
	ErrInvalidConfig           = errors.New("push: invalid configuration")
	ErrInvalidSubscription     = errors.New("push: invalid subscription")
	ErrExpiredSubscription     = errors.New("push: subscription has expired")
	ErrInvalidEndpoint         = errors.New("push: invalid subscription endpoint")
	ErrInvalidP256DH           = errors.New("push: invalid p256dh client public key")
	ErrInvalidAuthSecret       = errors.New("push: invalid subscription auth secret")
	ErrInvalidVAPIDKey         = errors.New("push: invalid VAPID P-256 key")
	ErrInvalidVAPIDSubject     = errors.New("push: invalid VAPID subject URI")
	ErrInvalidVAPIDAudience    = errors.New("push: invalid VAPID audience origin")
	ErrInvalidVAPIDExpiration  = errors.New("push: invalid VAPID token expiration")
	ErrVAPIDKeyMismatch        = errors.New("push: subscription VAPID key does not match available signing keys")
	ErrKeySeparationViolation  = errors.New("push: signing and encryption keys must not be reused")
	ErrPayloadTooLarge         = errors.New("push: payload exceeds RFC 8291 4096-byte encrypted body limit")
	ErrUnsupportedEncoding     = errors.New("push: unsupported content encoding (only aes128gcm is supported)")
	ErrInvalidRecordSize       = errors.New("push: invalid RFC 8188 record size")
	ErrDecryptionFailed        = errors.New("push: aes128gcm payload decryption failed")
	ErrInvalidTTL              = errors.New("push: invalid TTL seconds")
	ErrInvalidUrgency          = errors.New("push: invalid urgency value")
	ErrInvalidTopic            = errors.New("push: invalid RFC 8030 topic")
	ErrMessageExpired          = errors.New("push: application message lifetime has expired")
	ErrSSRFBlocked             = errors.New("push: outbound destination blocked by security policy")
	ErrRedirectBlocked         = errors.New("push: outbound HTTP redirect blocked by security policy")
	ErrQueueFull               = errors.New("push: sender admission queue is full")
	ErrSenderClosed            = errors.New("push: sender is closed or shutting down")
	ErrUncertainOutcome        = errors.New("push: delivery outcome is uncertain after request transmission")
	ErrPermanentRejection      = errors.New("push: push service permanently rejected subscription")
	ErrAuthOrConfigRejection   = errors.New("push: push service rejected request due to authentication or request format")
	ErrThrottled               = errors.New("push: push service rate-limited request")
	ErrTransientServiceFailure = errors.New("push: push service returned transient server error")
	ErrTransportFailure        = errors.New("push: pre-transmission network transport failure")
)

// Protocol limits and defaults per RFC 8030, RFC 8188, RFC 8291, and RFC 8292.
const (
	// EncodingAES128GCM is the mandatory RFC 8291 / RFC 8188 content coding.
	EncodingAES128GCM = "aes128gcm"

	// DefaultRecordSize is the standard 4096-octet record size per RFC 8291 §4.
	DefaultRecordSize uint32 = 4096

	// MinRecordSize is the minimum valid RFC 8188 §2.1 record size (18 octets: 1 byte + delimiter + 16-byte tag).
	MinRecordSize uint32 = 18

	// MaxEncryptedBodyBytes is the 4096-octet encrypted body limit per RFC 8291 §4.
	MaxEncryptedBodyBytes = 4096

	// AES128GCMHeaderBytes is the 86-octet RFC 8188 header length for Web Push
	// (16-byte salt + 4-byte rs + 1-byte idlen + 65-byte uncompressed P-256 keyid).
	AES128GCMHeaderBytes = 86

	// AES128GCMTagBytes is the 16-octet AES-128-GCM authentication tag length.
	AES128GCMTagBytes = 16

	// AES128GCMDelimiterBytes is the 1-octet RFC 8188 record padding delimiter (0x02 for final record).
	AES128GCMDelimiterBytes = 1

	// AES128GCMOverheadBytes is the total encryption overhead for a single-record Web Push message (86 + 1 + 16 = 103 bytes).
	AES128GCMOverheadBytes = AES128GCMHeaderBytes + AES128GCMDelimiterBytes + AES128GCMTagBytes

	// MaxPlaintextBytes is the maximum unpadded plaintext size (3993 bytes) that fits within a 4096-byte encrypted Web Push body.
	MaxPlaintextBytes = MaxEncryptedBodyBytes - AES128GCMOverheadBytes

	// DefaultTTLSeconds is the default push service retention TTL (24 hours) when Message.TTL is not explicitly set.
	DefaultTTLSeconds = 86400

	// MaxTTLSeconds is the maximum allowed TTL (28 days / 4 weeks = 2,419,200 seconds).
	MaxTTLSeconds = 2419200

	// MaxTopicLength is the maximum length of a Web Push Topic header per RFC 8030 §5.4 (32 characters).
	MaxTopicLength = 32

	// MaxVAPIDTokenTTL is the maximum VAPID JWT lifetime permitted by RFC 8292 §2 (24 hours).
	MaxVAPIDTokenTTL = 24 * time.Hour

	// DefaultVAPIDTokenTTL is the default VAPID JWT validity duration (12 hours).
	DefaultVAPIDTokenTTL = 12 * time.Hour
)

// OutcomeStatus classifies the honest result of a Web Push delivery operation.
//
// IMPORTANT: OutcomeAccepted indicates only that the push service accepted the
// encrypted message for queuing/delivery (HTTP 201 Created). It does NOT prove
// that the end-user device is online, received the push event, displayed a
// notification, or that the user read it.
type OutcomeStatus string

const (
	// OutcomeAccepted indicates the push service accepted the message (HTTP 201 Created, or 200/202).
	OutcomeAccepted OutcomeStatus = "accepted"

	// OutcomeValidationFailed indicates local pre-transmission validation failed
	// (malformed subscription, invalid keys, oversized payload, invalid TTL/topic/urgency,
	// expired application message, or VAPID key mismatch). No network request was sent.
	OutcomeValidationFailed OutcomeStatus = "validation_failed"

	// OutcomeNotAttempted indicates the target was never started (e.g. sender closed,
	// queue saturated under AdmissionFailFast, bulk limit exceeded, or caller context
	// already canceled before work began). No network request was sent.
	OutcomeNotAttempted OutcomeStatus = "not_attempted"

	// OutcomeRejectedPermanent indicates the push service confirmed the subscription
	// is permanently invalid or expired (HTTP 404 Not Found or 410 Gone).
	// ShouldDeleteSubscription is true.
	OutcomeRejectedPermanent OutcomeStatus = "rejected_permanent"

	// OutcomeRejectedAuthOrConfig indicates the push service rejected the request due
	// to VAPID authentication, key mismatch, or request formatting (HTTP 400, 401, 403).
	// ShouldDeleteSubscription is false so server configuration errors do not wipe valid user subscriptions.
	OutcomeRejectedAuthOrConfig OutcomeStatus = "rejected_auth_or_config"

	// OutcomeRejectedPayloadTooLarge indicates the push service rejected the payload size (HTTP 413).
	// ShouldDeleteSubscription is false.
	OutcomeRejectedPayloadTooLarge OutcomeStatus = "rejected_payload_too_large"

	// OutcomeThrottled indicates the push service rate-limited the request (HTTP 429 Too Many Requests).
	// RetryAfter is populated when provided by the server.
	OutcomeThrottled OutcomeStatus = "throttled"

	// OutcomeFailedTransient indicates a transient push-service server failure (HTTP 500, 502, 503, 504).
	OutcomeFailedTransient OutcomeStatus = "failed_transient"

	// OutcomeTransportFailure indicates a pre-transmission network failure (DNS, dial, TLS, SSRF block,
	// or redirect block) where request bytes were NOT transmitted to the endpoint.
	OutcomeTransportFailure OutcomeStatus = "transport_failure"

	// OutcomeCanceled indicates the caller context was canceled or timed out before request bytes were transmitted.
	OutcomeCanceled OutcomeStatus = "canceled"

	// OutcomeUncertain indicates a timeout, context cancellation, or connection reset occurred AFTER
	// HTTP request transmission began. The push service may or may not have accepted the message;
	// blind retries risk duplicate delivery.
	OutcomeUncertain OutcomeStatus = "uncertain"
)

// Urgency represents the RFC 8030 §5.3 Urgency header value.
type Urgency string

const (
	UrgencyVeryLow Urgency = "very-low"
	UrgencyLow     Urgency = "low"
	UrgencyNormal  Urgency = "normal"
	UrgencyHigh    Urgency = "high"
)

// ValidateUrgency validates u against RFC 8030 §5.3 values ("very-low", "low", "normal", "high").
// An empty Urgency is permitted and defaults to the Sender's DefaultUrgency.
func ValidateUrgency(u Urgency) error {
	switch u {
	case "", UrgencyVeryLow, UrgencyLow, UrgencyNormal, UrgencyHigh:
		return nil
	default:
		return fmt.Errorf("%w: %q (must be very-low, low, normal, or high)", ErrInvalidUrgency, string(u))
	}
}

// ValidateTopic validates topic against RFC 8030 §5.4:
//   - Optional (empty string is valid and omits the Topic header).
//   - When non-empty, must be 1..32 ASCII characters from the URL-safe base64 alphabet [A-Za-z0-9\-_].
//
// Semantic Note: Per RFC 8030 §5.4, a Topic header causes the push service to
// replace an undelivered pending message with the same topic for THAT SINGLE
// SUBSCRIPTION. It is NOT a broadcast channel, recipient group, or an
// exactly-once delivery mechanism, and cannot recall a message already
// delivered to the user agent.
func ValidateTopic(topic string) error {
	if topic == "" {
		return nil
	}
	if len(topic) > MaxTopicLength {
		return fmt.Errorf("%w: length %d exceeds maximum %d characters", ErrInvalidTopic, len(topic), MaxTopicLength)
	}
	for i := 0; i < len(topic); i++ {
		c := topic[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return fmt.Errorf("%w: invalid character %q at index %d (must match [A-Za-z0-9\\-_])", ErrInvalidTopic, c, i)
		}
	}
	return nil
}

// Message represents an outbound Web Push message to be encrypted and delivered.
//
// Distinguish the three time controls on a delivery:
//  1. Caller context deadline (ctx): bounds how long the local Go call waits for HTTP completion.
//  2. Application message expiry (ExpiresAt): defines when the notification content becomes stale
//     for the business workflow; expired messages are never sent or retried.
//  3. Provider TTL (TTL): the RFC 8030 §5.2 header telling the push service how many seconds to
//     retain the message if the user agent is offline. When ClampTTLToExpiry is true and ExpiresAt
//     is set, the transmitted TTL header is clamped so the provider does not hold the message past ExpiresAt.
type Message struct {
	// ID is an optional correlation identifier for operational logs and hooks.
	ID string

	// Payload is the raw plaintext payload (e.g. JSON notification payload).
	// If empty (len == 0), an unencrypted empty-body push (Content-Length: 0) is sent per RFC 8030 §5.
	Payload []byte

	// PaddingBytes specifies optional zero-padding bytes (0..3993) added inside the encrypted
	// RFC 8188 record to obscure exact plaintext length.
	PaddingBytes int

	// TTL is the RFC 8030 §5.2 Time-To-Live header in seconds.
	// Use WithTTL(0) or set TTLSet: true with TTL: 0 to request immediate delivery or drop.
	// When TTLSet is false and TTL == 0, the Sender's DefaultTTL is used.
	TTL int

	// TTLSet explicitly indicates that TTL was configured (allowing TTL: 0).
	TTLSet bool

	// Urgency sets the optional RFC 8030 §5.3 Urgency header ("very-low", "low", "normal", "high").
	Urgency Urgency

	// Topic sets the optional RFC 8030 §5.4 Topic header (1..32 URL-safe base64 chars) to replace
	// pending undelivered messages with the same topic for the same subscription.
	Topic string

	// ContentEncoding defaults to "aes128gcm" (RFC 8291 / RFC 8188). Setting any other non-empty
	// value returns ErrUnsupportedEncoding.
	ContentEncoding string

	// ExpiresAt is an optional application-level expiration timestamp. If non-zero and now >= ExpiresAt,
	// the message fails validation with ErrMessageExpired before transmission or retry.
	ExpiresAt time.Time

	// ClampTTLToExpiry clamps the outbound provider TTL header to the remaining seconds until ExpiresAt
	// when ExpiresAt is non-zero.
	ClampTTLToExpiry bool

	// RequiredVAPIDKeyID optionally enforces that a specific VAPID signing key ID is used.
	RequiredVAPIDKeyID string
}

// NewMessage constructs a Message with the given plaintext payload and default TTL behavior.
func NewMessage(payload []byte) Message {
	var cp []byte
	if len(payload) > 0 {
		cp = append([]byte(nil), payload...)
	}
	return Message{
		Payload: cp,
		Urgency: UrgencyNormal,
	}
}

// NewMessageWithTTL constructs a Message with an explicit TTL in seconds (including TTL == 0).
func NewMessageWithTTL(payload []byte, ttlSeconds int) Message {
	m := NewMessage(payload)
	m.TTL = ttlSeconds
	m.TTLSet = true
	return m
}

// Clone returns a deep copy of Message so caller mutations after dispatch cannot race with workers.
func (m Message) Clone() Message {
	cp := m
	if m.Payload != nil {
		cp.Payload = append([]byte(nil), m.Payload...)
	}
	return cp
}

// DeliveryResult reports the per-target outcome of a single or bulk Web Push send.
// All fields formatted by String(), GoString(), or LogValue() are redacted and safe for logging.
type DeliveryResult struct {
	TargetIndex              int           `json:"target_index"`
	MessageID                string        `json:"message_id,omitempty"`
	SubscriptionID           string        `json:"subscription_id,omitempty"`
	SubscriptionFingerprint  string        `json:"subscription_fingerprint,omitempty"`
	RedactedEndpoint         string        `json:"redacted_endpoint"`
	ProviderHost             string        `json:"provider_host,omitempty"`
	VAPIDKeyID               string        `json:"vapid_key_id,omitempty"`
	Outcome                  OutcomeStatus `json:"outcome"`
	StatusCode               int           `json:"status_code,omitempty"`
	EffectiveTTL             int           `json:"effective_ttl"`
	LocationPresent          bool          `json:"location_present,omitempty"`
	RetryAfter               time.Duration `json:"retry_after,omitempty"`
	RetryAfterAt             time.Time     `json:"retry_after_at,omitempty"`
	Attempts                 int           `json:"attempts"`
	Duration                 time.Duration `json:"duration"`
	PlaintextBytes           int           `json:"plaintext_bytes"`
	CiphertextBytes          int           `json:"ciphertext_bytes"`
	ShouldDeleteSubscription bool          `json:"should_delete_subscription"`
	ShouldResubscribe        bool          `json:"should_resubscribe"`
	Retryable                bool          `json:"retryable"`
	UncertainDelivery        bool          `json:"uncertain_delivery"`
	ProviderErrorBody        string        `json:"provider_error_body,omitempty"`
	Err                      error         `json:"-"`
}

// String returns a redacted, secret-safe summary of the DeliveryResult.
func (r DeliveryResult) String() string {
	errMsg := ""
	if r.Err != nil {
		errMsg = r.Err.Error()
	}
	return fmt.Sprintf(
		"DeliveryResult{outcome=%s status=%d endpoint=%s key_id=%s attempts=%d delete_sub=%t uncertain=%t err=%q}",
		r.Outcome, r.StatusCode, r.RedactedEndpoint, r.VAPIDKeyID, r.Attempts,
		r.ShouldDeleteSubscription, r.UncertainDelivery, errMsg,
	)
}

// GoString implements fmt.GoStringer with secret-safe redaction.
func (r DeliveryResult) GoString() string {
	return r.String()
}

// LogValue implements slog.LogValuer with secret-safe fields.
func (r DeliveryResult) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.Int("target_index", r.TargetIndex),
		slog.String("outcome", string(r.Outcome)),
		slog.Int("status_code", r.StatusCode),
		slog.String("redacted_endpoint", r.RedactedEndpoint),
		slog.String("provider_host", r.ProviderHost),
		slog.String("vapid_key_id", r.VAPIDKeyID),
		slog.Int("attempts", r.Attempts),
		slog.Duration("duration", r.Duration),
		slog.Bool("should_delete_subscription", r.ShouldDeleteSubscription),
		slog.Bool("should_resubscribe", r.ShouldResubscribe),
		slog.Bool("retryable", r.Retryable),
		slog.Bool("uncertain_delivery", r.UncertainDelivery),
	}
	if r.SubscriptionID != "" {
		attrs = append(attrs, slog.String("subscription_id", r.SubscriptionID))
	}
	if r.SubscriptionFingerprint != "" {
		attrs = append(attrs, slog.String("subscription_fingerprint", r.SubscriptionFingerprint))
	}
	if r.RetryAfter > 0 {
		attrs = append(attrs, slog.Duration("retry_after", r.RetryAfter))
	}
	if r.Err != nil {
		attrs = append(attrs, slog.String("error", r.Err.Error()))
	}
	return slog.GroupValue(attrs...)
}

// BulkResult summarizes a bounded bulk send operation across multiple subscriptions.
type BulkResult struct {
	TotalTargets             int              `json:"total_targets"`
	AcceptedCount            int              `json:"accepted_count"`
	ValidationFailedCount    int              `json:"validation_failed_count"`
	NotAttemptedCount        int              `json:"not_attempted_count"`
	RejectedPermanentCount   int              `json:"rejected_permanent_count"`
	RejectedAuthOrConfig     int              `json:"rejected_auth_or_config_count"`
	RejectedPayloadTooLarge  int              `json:"rejected_payload_too_large_count"`
	ThrottledCount           int              `json:"throttled_count"`
	FailedTransientCount     int              `json:"failed_transient_count"`
	TransportFailureCount    int              `json:"transport_failure_count"`
	CanceledCount            int              `json:"canceled_count"`
	UncertainCount           int              `json:"uncertain_count"`
	StaleSubscriptionIndices []int            `json:"stale_subscription_indices,omitempty"`
	Duration                 time.Duration    `json:"duration"`
	Results                  []DeliveryResult `json:"results"`
}
