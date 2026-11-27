package push

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"strings"
	"time"
)

// MaxEndpointLength bounds the maximum length of a Web Push subscription endpoint URL.
const MaxEndpointLength = 4096

// SubscriptionKeys holds the client encryption key material from a browser PushSubscription.
// Both fields are sensitive capability material and are redacted in String(), GoString(), and LogValue().
type SubscriptionKeys struct {
	// P256DH is the base64url-encoded 65-byte uncompressed NIST P-256 public key (0x04 || X || Y).
	P256DH string `json:"p256dh"`
	// Auth is the base64url-encoded 16-byte client authentication secret (RFC 8291 §3.2).
	Auth string `json:"auth"`
}

// String redacts the cryptographic key material.
func (k SubscriptionKeys) String() string {
	return "SubscriptionKeys{p256dh:[REDACTED] auth:[REDACTED]}"
}

// GoString redacts the cryptographic key material.
func (k SubscriptionKeys) GoString() string {
	return k.String()
}

// LogValue implements slog.LogValuer with redacted keys.
func (k SubscriptionKeys) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("p256dh", "[REDACTED]"),
		slog.String("auth", "[REDACTED]"),
	)
}

// Subscription represents a browser or PWA Web Push subscription (W3C Push API)
// along with optional application-owned binding metadata (UserID, TenantID, DeviceID, VAPIDKeyID).
//
// Persistence stays application-owned: rawgo-push validates, normalizes, and delivers
// to Subscription values directly without requiring a database or in-memory registry.
type Subscription struct {
	ID             string           `json:"id,omitempty"`
	UserID         string           `json:"user_id,omitempty"`
	TenantID       string           `json:"tenant_id,omitempty"`
	DeviceID       string           `json:"device_id,omitempty"`
	UserAgent      string           `json:"user_agent,omitempty"`
	Endpoint       string           `json:"endpoint"`
	ExpirationTime *int64           `json:"expirationTime"`
	Keys           SubscriptionKeys `json:"keys"`
	// VAPIDKeyID records the identifier or thumbprint of the application server's
	// VAPID signing key used when the browser created this subscription.
	VAPIDKeyID string    `json:"vapid_key_id,omitempty"`
	CreatedAt  time.Time `json:"created_at,omitempty"`
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
}

// Clone returns a deep copy of Subscription.
func (s Subscription) Clone() Subscription {
	cp := s
	if s.ExpirationTime != nil {
		v := *s.ExpirationTime
		cp.ExpirationTime = &v
	}
	return cp
}

// String returns a redacted representation of Subscription that never leaks the
// capability endpoint path or encryption keys.
func (s Subscription) String() string {
	return fmt.Sprintf(
		"Subscription{id=%q user=%q tenant=%q endpoint=%s fp=%s vapid_key_id=%q}",
		s.ID, s.UserID, s.TenantID, s.RedactedEndpoint(), s.Fingerprint(), s.VAPIDKeyID,
	)
}

// GoString implements fmt.GoStringer with secret-safe redaction.
func (s Subscription) GoString() string {
	return s.String()
}

// LogValue implements slog.LogValuer with secret-safe redaction.
func (s Subscription) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", s.ID),
		slog.String("user_id", s.UserID),
		slog.String("tenant_id", s.TenantID),
		slog.String("device_id", s.DeviceID),
		slog.String("redacted_endpoint", s.RedactedEndpoint()),
		slog.String("fingerprint", s.Fingerprint()),
		slog.String("vapid_key_id", s.VAPIDKeyID),
	)
}

// RedactedEndpoint returns a log-safe identifier for the subscription endpoint
// ("scheme://host/...[sha256:8hex]") without exposing the secret capability token path or query.
func (s Subscription) RedactedEndpoint() string {
	return RedactEndpoint(s.Endpoint)
}

// RedactEndpoint formats rawURL as "scheme://host/...[sha256:8hex]" so capability URLs are never leaked.
func RedactEndpoint(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "<empty>"
	}
	sum := sha256.Sum256([]byte(trimmed))
	shortHash := hex.EncodeToString(sum[:4])
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" {
		return fmt.Sprintf("<invalid-endpoint>[%s]", shortHash)
	}
	return fmt.Sprintf("%s://%s/...[%s]", strings.ToLower(u.Scheme), strings.ToLower(u.Host), shortHash)
}

// Fingerprint returns a deterministic 32-hex-character SHA-256 prefix over the
// normalized endpoint, p256dh, and auth fields. Safe for deduplication, indexing, and logs.
func (s Subscription) Fingerprint() string {
	h := sha256.New()
	_, _ = h.Write([]byte(strings.TrimSpace(s.Endpoint)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(s.Keys.P256DH)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(s.Keys.Auth)))
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:16])
}

// AudienceOrigin extracts the RFC 8292 §2 VAPID "aud" origin ("scheme://host[:non-default-port]")
// from the subscription's endpoint URL.
func (s Subscription) AudienceOrigin() (string, error) {
	u, err := parseAndValidateEndpointStructure(s.Endpoint, true)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") || port == "" {
		return scheme + "://" + host, nil
	}
	return scheme + "://" + host + ":" + port, nil
}

// DecodeKeys validates and decodes the subscription's p256dh (65-byte uncompressed P-256 public key)
// and auth (16-byte authentication secret).
func (s Subscription) DecodeKeys() (uaPublic []byte, authSecret []byte, err error) {
	_, uaPublic, authSecret, err = s.decodeParsedKeys()
	return uaPublic, authSecret, err
}

func (s Subscription) decodeParsedKeys() (uaPubKey *ecdh.PublicKey, uaPublic []byte, authSecret []byte, err error) {
	uaPubKey, uaPublic, err = decodeP256DHPublicKeyParsed(s.Keys.P256DH)
	if err != nil {
		return nil, nil, nil, err
	}
	authSecret, err = DecodeAuthSecret(s.Keys.Auth)
	if err != nil {
		return nil, nil, nil, err
	}
	return uaPubKey, uaPublic, authSecret, nil
}

// Normalize canonicalizes the subscription's endpoint whitespace and normalizes
// Keys.P256DH and Keys.Auth to canonical unpadded base64url strings after validating them.
func (s *Subscription) Normalize(now time.Time) error {
	if s == nil {
		return fmt.Errorf("%w: nil subscription", ErrInvalidSubscription)
	}
	if err := s.Validate(now); err != nil {
		return err
	}
	uaPub, authSec, err := s.DecodeKeys()
	if err != nil {
		return err
	}
	s.Endpoint = strings.TrimSpace(s.Endpoint)
	s.Keys.P256DH = base64.RawURLEncoding.EncodeToString(uaPub)
	s.Keys.Auth = base64.RawURLEncoding.EncodeToString(authSec)
	return nil
}

// Validate checks the subscription's endpoint structure (requiring HTTPS), expiration time,
// P-256 curve membership of p256dh, and 16-byte length of auth.
func (s Subscription) Validate(now time.Time) error {
	return s. validateInternal(now, false)
}

// ValidateWithPolicy validates the subscription and checks its endpoint against the given DestinationPolicy.
func (s Subscription) ValidateWithPolicy(now time.Time, policy *DestinationPolicy) error {
	if policy == nil {
		policy = DefaultDestinationPolicy()
	}
	if err := s.validateInternal(now, policy.allowInsecureHTTP); err != nil {
		return err
	}
	if _, err := policy.ValidateEndpointURL(s.Endpoint); err != nil {
		return err
	}
	return nil
}

func (s Subscription) validateInternal(now time.Time, allowHTTP bool) error {
	if _, err := parseAndValidateEndpointStructure(s.Endpoint, allowHTTP); err != nil {
		return err
	}
	if s.ExpirationTime != nil && *s.ExpirationTime > 0 && !now.IsZero() {
		if now.UnixMilli() >= *s.ExpirationTime {
			return fmt.Errorf("%w: expirationTime %d <= now %d", ErrExpiredSubscription, *s.ExpirationTime, now.UnixMilli())
		}
	}
	if _, _, err := s.DecodeKeys(); err != nil {
		return err
	}
	return nil
}

func parseAndValidateEndpointStructure(rawEndpoint string, allowHTTP bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawEndpoint)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: endpoint is empty", ErrInvalidEndpoint)
	}
	if len(trimmed) > MaxEndpointLength {
		return nil, fmt.Errorf("%w: endpoint length %d exceeds maximum %d", ErrInvalidEndpoint, len(trimmed), MaxEndpointLength)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] <= 0x20 || trimmed[i] == 0x7f {
			return nil, fmt.Errorf("%w: endpoint contains whitespace or control characters", ErrInvalidEndpoint)
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidEndpoint)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(allowHTTP && scheme == "http") {
		return nil, fmt.Errorf("%w: scheme %q is not allowed (HTTPS required)", ErrInvalidEndpoint, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo credentials in endpoint URL are forbidden", ErrInvalidEndpoint)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: URL fragments in endpoint URL are forbidden", ErrInvalidEndpoint)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return nil, fmt.Errorf("%w: missing hostname", ErrInvalidEndpoint)
	}
	if u.Path == "" || u.Path == "/" {
		return nil, fmt.Errorf("%w: endpoint must include a non-root subscription capability path", ErrInvalidEndpoint)
	}
	return u, nil
}

// DecodeP256DHPublicKey decodes a base64url/base64 client P-256 public key, verifies it is
// a 65-byte uncompressed point (0x04 || X || Y), and validates that it lies on the NIST P-256 curve.
func DecodeP256DHPublicKey(encoded string) ([]byte, error) {
	_, raw, err := decodeP256DHPublicKeyParsed(encoded)
	return raw, err
}

func decodeP256DHPublicKeyParsed(encoded string) (*ecdh.PublicKey, []byte, error) {
	raw, err := decodeBase64Flexible(encoded)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: base64 decode failed: %v", ErrInvalidP256DH, err)
	}
	if len(raw) != 65 || raw[0] != 0x04 {
		return nil, nil, fmt.Errorf("%w: expected 65-byte uncompressed P-256 point (0x04||X||Y), got %d bytes", ErrInvalidP256DH, len(raw))
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: point is not on P-256 curve: %v", ErrInvalidP256DH, err)
	}
	return pub, raw, nil
}

// DecodeAuthSecret decodes a base64url/base64 client auth secret and verifies it is 16 bytes (128 bits)
// per RFC 8291 §3.2.
func DecodeAuthSecret(encoded string) ([]byte, error) {
	raw, err := decodeBase64Flexible(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w: base64 decode failed: %v", ErrInvalidAuthSecret, err)
	}
	if len(raw) != 16 {
		return nil, fmt.Errorf("%w: expected 16-byte auth secret per RFC 8291 §3.2, got %d bytes", ErrInvalidAuthSecret, len(raw))
	}
	return raw, nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("empty string")
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return nil, fmt.Errorf("contains whitespace or non-ASCII character")
		}
	}
	stripped := strings.TrimRight(s, "=")
	if len(s)-len(stripped) > 2 {
		return nil, fmt.Errorf("excessive base64 padding")
	}
	if strings.ContainsAny(stripped, "+/") {
		if strings.ContainsAny(stripped, "-_") {
			return nil, fmt.Errorf("mixed base64 and base64url alphabets")
		}
		return base64.RawStdEncoding.DecodeString(stripped)
	}
	return base64.RawURLEncoding.DecodeString(stripped)
}

// ParseSubscriptionJSON parses a browser PushSubscription JSON payload (or application wrapper),
// rejecting unknown fields and normalizing keys.
func ParseSubscriptionJSON(data []byte) (Subscription, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return Subscription{}, fmt.Errorf("%w: empty JSON payload", ErrInvalidSubscription)
	}
	if len(trimmed) > 16384 {
		return Subscription{}, fmt.Errorf("%w: subscription JSON exceeds 16 KiB limit", ErrInvalidSubscription)
	}

	type rawSubJSON struct {
		ID             string           `json:"id,omitempty"`
		UserID         string           `json:"user_id,omitempty"`
		TenantID       string           `json:"tenant_id,omitempty"`
		DeviceID       string           `json:"device_id,omitempty"`
		UserAgent      string           `json:"user_agent,omitempty"`
		Endpoint       string           `json:"endpoint"`
		ExpirationTime *float64         `json:"expirationTime"`
		Keys           SubscriptionKeys `json:"keys"`
		VAPIDKeyID     string           `json:"vapid_key_id,omitempty"`
		CreatedAt      time.Time        `json:"created_at,omitempty"`
		UpdatedAt      time.Time        `json:"updated_at,omitempty"`
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var raw rawSubJSON
	if err := dec.Decode(&raw); err != nil {
		return Subscription{}, fmt.Errorf("%w: %v", ErrInvalidSubscription, err)
	}
	if dec.More() {
		return Subscription{}, fmt.Errorf("%w: trailing JSON data", ErrInvalidSubscription)
	}

	var expPtr *int64
	if raw.ExpirationTime != nil {
		f := *raw.ExpirationTime
		if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > float64(math.MaxInt64) {
			return Subscription{}, fmt.Errorf("%w: invalid expirationTime value", ErrInvalidSubscription)
		}
		v := int64(f)
		expPtr = &v
	}

	sub := Subscription{
		ID:             strings.TrimSpace(raw.ID),
		UserID:         strings.TrimSpace(raw.UserID),
		TenantID:       strings.TrimSpace(raw.TenantID),
		DeviceID:       strings.TrimSpace(raw.DeviceID),
		UserAgent:      strings.TrimSpace(raw.UserAgent),
		Endpoint:       strings.TrimSpace(raw.Endpoint),
		ExpirationTime: expPtr,
		Keys:           raw.Keys,
		VAPIDKeyID:     strings.TrimSpace(raw.VAPIDKeyID),
		CreatedAt:      raw.CreatedAt,
		UpdatedAt:      raw.UpdatedAt,
	}
	if err := sub.Normalize(time.Time{}); err != nil {
		return Subscription{}, err
	}
	return sub, nil
}

// SubscriptionLifecycleHook provides optional, narrowly-scoped callbacks so consuming
// applications can remove permanently expired subscriptions (HTTP 404/410) or mark
// subscriptions requiring browser resubscription after VAPID key retirement.
//
// Providing this hook is completely optional; Sender never requires a storage backend.
type SubscriptionLifecycleHook struct {
	// OnStaleSubscription is invoked when a push service returns 404 Not Found or 410 Gone.
	OnStaleSubscription func(ctx context.Context, sub Subscription, result DeliveryResult)
	// OnResubscribeRequired is invoked when a subscription's VAPIDKeyID is no longer available.
	OnResubscribeRequired func(ctx context.Context, sub Subscription, result DeliveryResult)
}
