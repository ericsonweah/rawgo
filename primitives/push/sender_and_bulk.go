package push

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AdmissionPolicy controls how Sender behaves when MaxConcurrentSends is reached.
type AdmissionPolicy int

const (
	// AdmissionWait queues waiting requests up to MaxPendingQueue until a concurrency
	// slot opens or the caller's context expires. If MaxPendingQueue is also full,
	// the request fails immediately with OutcomeNotAttempted (ErrQueueFull).
	AdmissionWait AdmissionPolicy = iota

	// AdmissionFailFast immediately rejects requests with OutcomeNotAttempted (ErrQueueFull)
	// when all MaxConcurrentSends slots are busy.
	AdmissionFailFast
)

// RetryPolicy configures optional bounded immediate retries for retryable push service
// responses (HTTP 429 and 5xx).
//
// By default, MaxAttempts is 1 (no automatic retries). Durable retries across process
// restarts belong in application or MVC job queues (e.g. rawgo-queue).
type RetryPolicy struct {
	// MaxAttempts is the total number of transmission attempts per Send call (default 1, max 5).
	MaxAttempts int

	// InitialBackoff is the base backoff before the first retry when Retry-After is absent (default 50ms).
	InitialBackoff time.Duration

	// MaxBackoff caps exponential backoff between retries (default 2s).
	MaxBackoff time.Duration

	// MaxElapsedTime bounds the total wall-clock time spent across attempts and waits (default 5s).
	MaxElapsedTime time.Duration

	// JitterFraction adds uniform random jitter in [0, JitterFraction*backoff] (0.0..0.5, default 0.2).
	JitterFraction float64

	// RetryOnUncertain controls whether post-transmission ambiguous failures (OutcomeUncertain)
	// are retried. Defaults to false because retrying after bytes were sent risks duplicate notifications.
	RetryOnUncertain bool
}

// SenderConfig configures a Web Push Sender.
type SenderConfig struct {
	// VAPIDKey sets the primary VAPID signing key when VAPIDKeyRing is not provided.
	VAPIDKey *VAPIDKey

	// VAPIDKeyRing optionally provides a multi-key ring for graceful VAPID key rotation.
	VAPIDKeyRing *VAPIDKeyRing

	// VAPIDSubject is the required RFC 8292 §2.1 contact URI ("mailto:..." or "https://...").
	VAPIDSubject string

	// VAPIDTokenTTL is the lifetime of signed VAPID JWTs (default 12h, max 24h per RFC 8292 §2).
	VAPIDTokenTTL time.Duration

	// MaxVAPIDCacheEntries bounds the number of cached (KeyID, AudienceOrigin, Subject) tokens (default 256).
	MaxVAPIDCacheEntries int

	// DefaultTTL is the default RFC 8030 TTL header in seconds when Message.TTLSet is false (default 86400 = 24h).
	DefaultTTL int

	// MaxTTL bounds the maximum allowed Message.TTL in seconds (default 2419200 = 28 days).
	MaxTTL int

	// DefaultUrgency is the default RFC 8030 Urgency header when Message.Urgency is empty (default UrgencyNormal).
	DefaultUrgency Urgency

	// MaxPayloadBytes bounds the maximum encrypted payload size (default and maximum 4096 bytes per RFC 8291 §4).
	MaxPayloadBytes int

	// MaxResponseBodyBytes bounds how many bytes of a push service response body are read (default 4096).
	MaxResponseBodyBytes int64

	// MaxHeaderBytes bounds the maximum HTTP response header size (default 16384).
	MaxHeaderBytes int

	// RequestTimeout bounds a single HTTP attempt when the caller's context has no earlier deadline (default 10s).
	RequestTimeout time.Duration

	// MaxConcurrentSends bounds simultaneous in-flight HTTP requests across all Send and SendBulk calls (default 32).
	MaxConcurrentSends int

	// MaxPendingQueue bounds requests waiting for a concurrency slot under AdmissionWait (default 256).
	MaxPendingQueue int

	// AdmissionPolicy selects AdmissionWait (default) or AdmissionFailFast when concurrency is saturated.
	AdmissionPolicy AdmissionPolicy

	// MaxBulkTargets bounds the maximum number of targets processed in a single SendBulk call (default 1024).
	MaxBulkTargets int

	// RetryPolicy configures transmission attempts (defaults to MaxAttempts: 1, no retries).
	RetryPolicy RetryPolicy

	// DestinationPolicy enforces HTTPS, SSRF IP/CIDR blocks, DNS-rebinding defense, and redirect blocking.
	// Defaults to DefaultDestinationPolicy() (strict production policy).
	DestinationPolicy *DestinationPolicy

	// HTTPClient optionally supplies a caller-managed *http.Client.
	// Security Note: When HTTPClient or Transport is supplied, Sender still validates every request URL
	// against DestinationPolicy and enforces redirect blocking, but socket-level Dialer.Control SSRF
	// protection is the caller's responsibility unless the caller's Transport uses DestinationPolicy.
	// Sender.Close() / Shutdown() never closes caller-supplied transports.
	HTTPClient *http.Client

	// Transport optionally supplies a caller-managed http.RoundTripper.
	Transport http.RoundTripper

	// Hooks configures optional panic-safe operational telemetry callbacks.
	Hooks ObservabilityHooks

	// SubscriptionHook configures optional callbacks for stale subscriptions (404/410) or key mismatches.
	SubscriptionHook SubscriptionLifecycleHook

	// UserAgent sets the outbound HTTP User-Agent header (defaults to "RawGo-Push/1.0").
	UserAgent string

	// Now optionally overrides time.Now for deterministic testing.
	Now func() time.Time
}

// PreparedRequest represents a validated, encrypted, and VAPID-authenticated Web Push
// request ready for transmission. Sensitive headers are redacted in String().
type PreparedRequest struct {
	RedactedEndpoint string
	ProviderHost     string
	AudienceOrigin   string
	VAPIDKeyID       string
	EffectiveTTL     int
	Urgency          Urgency
	Topic            string
	PlaintextBytes   int
	CiphertextBytes  int
	ContentEncoding  string
	Headers          http.Header
	Body             []byte
}

// String returns a secret-safe summary of PreparedRequest (omitting the Authorization header and body).
func (p *PreparedRequest) String() string {
	if p == nil {
		return "PreparedRequest(<nil>)"
	}
	return fmt.Sprintf(
		"PreparedRequest{endpoint=%s key_id=%s ttl=%d urgency=%s topic=%q plain=%dB cipher=%dB}",
		p.RedactedEndpoint, p.VAPIDKeyID, p.EffectiveTTL, p.Urgency, p.Topic, p.PlaintextBytes, p.CiphertextBytes,
	)
}

// Sender is a concurrency-safe, resource-bounded Web Push application-server sender.
type Sender struct {
	keyRing              *VAPIDKeyRing
	vapidSubject         string
	tokenCache           *VAPIDTokenCache
	defaultTTL           int
	maxTTL               int
	defaultUrgency       Urgency
	maxPayloadBytes      int
	maxResponseBodyBytes int64
	requestTimeout       time.Duration
	maxConcurrent        int
	maxPending           int
	admissionPolicy      AdmissionPolicy
	maxBulkTargets       int
	retryPolicy          RetryPolicy
	destPolicy           *DestinationPolicy
	httpClient           *http.Client
	ownedTransport       *http.Transport
	ownsTransport        bool
	hooks                ObservabilityHooks
	subHook              SubscriptionLifecycleHook
	userAgent            string
	nowFn                func() time.Time

	sem          chan struct{}
	queueWaiting atomic.Int64
	closed       atomic.Bool
	inFlightWg   sync.WaitGroup
	metrics      metricsCollector
}

// NewSender validates cfg and constructs an explicitly owned Sender.
// NewSender never opens network connections or starts background goroutines at construction time.
func NewSender(cfg SenderConfig) (*Sender, error) {
	ring := cfg.VAPIDKeyRing
	if ring == nil {
		if cfg.VAPIDKey == nil {
			return nil, fmt.Errorf("%w: VAPIDKey or VAPIDKeyRing is required", ErrInvalidConfig)
		}
		var err error
		ring, err = NewVAPIDKeyRing(cfg.VAPIDKey)
		if err != nil {
			return nil, err
		}
	}
	if ring.Primary() == nil {
		return nil, fmt.Errorf("%w: VAPIDKeyRing has no primary key", ErrInvalidConfig)
	}
	if err := ValidateVAPIDSubject(cfg.VAPIDSubject); err != nil {
		return nil, err
	}

	tokenTTL := cfg.VAPIDTokenTTL
	if tokenTTL == 0 {
		tokenTTL = DefaultVAPIDTokenTTL
	}
	if tokenTTL < 0 || tokenTTL > MaxVAPIDTokenTTL {
		return nil, fmt.Errorf("%w: VAPIDTokenTTL (%s) must be in (0, 24h]", ErrInvalidVAPIDExpiration, tokenTTL)
	}

	maxCache := cfg.MaxVAPIDCacheEntries
	if maxCache <= 0 {
		maxCache = 256
	}

	maxTTL := cfg.MaxTTL
	if maxTTL <= 0 {
		maxTTL = MaxTTLSeconds
	}
	defaultTTL := cfg.DefaultTTL
	if defaultTTL < 0 || defaultTTL > maxTTL {
		return nil, fmt.Errorf("%w: DefaultTTL (%d) must be in 0..%d", ErrInvalidTTL, defaultTTL, maxTTL)
	}
	if defaultTTL == 0 {
		defaultTTL = DefaultTTLSeconds
		if defaultTTL > maxTTL {
			defaultTTL = maxTTL
		}
	}

	defUrgency := cfg.DefaultUrgency
	if defUrgency == "" {
		defUrgency = UrgencyNormal
	}
	if err := ValidateUrgency(defUrgency); err != nil {
		return nil, err
	}

	maxPayload := cfg.MaxPayloadBytes
	if maxPayload <= 0 {
		maxPayload = MaxEncryptedBodyBytes
	}
	if maxPayload > MaxEncryptedBodyBytes {
		return nil, fmt.Errorf("%w: MaxPayloadBytes (%d) cannot exceed RFC 8291 limit (%d)", ErrInvalidConfig, maxPayload, MaxEncryptedBodyBytes)
	}

	maxRespBody := cfg.MaxResponseBodyBytes
	if maxRespBody <= 0 {
		maxRespBody = 4096
	}
	maxHdr := cfg.MaxHeaderBytes
	if maxHdr <= 0 {
		maxHdr = 16384
	}
	reqTimeout := cfg.RequestTimeout
	if reqTimeout <= 0 {
		reqTimeout = 10 * time.Second
	}
	maxConc := cfg.MaxConcurrentSends
	if maxConc <= 0 {
		maxConc = 32
	}
	maxPend := cfg.MaxPendingQueue
	if maxPend <= 0 {
		maxPend = 256
	}
	maxBulk := cfg.MaxBulkTargets
	if maxBulk <= 0 {
		maxBulk = 1024
	}

	rp := cfg.RetryPolicy
	if rp.MaxAttempts <= 0 {
		rp.MaxAttempts = 1
	}
	if rp.MaxAttempts > 5 {
		return nil, fmt.Errorf("%w: RetryPolicy.MaxAttempts (%d) cannot exceed 5", ErrInvalidConfig, rp.MaxAttempts)
	}
	if rp.InitialBackoff <= 0 {
		rp.InitialBackoff = 50 * time.Millisecond
	}
	if rp.MaxBackoff <= 0 {
		rp.MaxBackoff = 2 * time.Second
	}
	if rp.MaxElapsedTime <= 0 {
		rp.MaxElapsedTime = 5 * time.Second
	}
	if rp.JitterFraction < 0 || rp.JitterFraction > 0.5 {
		rp.JitterFraction = 0.2
	}

	destPolicy := cfg.DestinationPolicy
	if destPolicy == nil {
		destPolicy = DefaultDestinationPolicy()
	}

	ua := strings.TrimSpace(cfg.UserAgent)
	if ua == "" {
		ua = "RawGo-Push/1.0"
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	var ownedTransport *http.Transport
	ownsTransport := false
	var baseRT http.RoundTripper

	if cfg.Transport != nil {
		baseRT = cfg.Transport
	} else if cfg.HTTPClient != nil && cfg.HTTPClient.Transport != nil {
		baseRT = cfg.HTTPClient.Transport
	} else {
		ownedTransport = destPolicy.buildHTTPTransport(maxConc, maxHdr)
		ownsTransport = true
		baseRT = ownedTransport
	}

	// Always wrap the RoundTripper with policy URL verification and redirect blocking.
	client := &http.Client{
		Transport: &policyRoundTripper{
			policy: destPolicy,
			base:   baseRT,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !destPolicy.allowRedirects {
				return fmt.Errorf("%w: push endpoint returned HTTP redirect", ErrRedirectBlocked)
			}
			if len(via) >= destPolicy.maxRedirects {
				return fmt.Errorf("%w: exceeded max redirects (%d)", ErrRedirectBlocked, destPolicy.maxRedirects)
			}
			if _, err := destPolicy.ValidateEndpointURL(req.URL.String()); err != nil {
				return err
			}
			// Never leak VAPID Authorization or Crypto-Key headers across origins on redirect
			if len(via) > 0 {
				prev := via[len(via)-1].URL
				if !strings.EqualFold(prev.Scheme, req.URL.Scheme) || !strings.EqualFold(prev.Host, req.URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("Crypto-Key")
				}
			}
			return nil
		},
	}

	return &Sender{
		keyRing:              ring,
		vapidSubject:         strings.TrimSpace(cfg.VAPIDSubject),
		tokenCache:           NewVAPIDTokenCache(maxCache, tokenTTL),
		defaultTTL:           defaultTTL,
		maxTTL:               maxTTL,
		defaultUrgency:       defUrgency,
		maxPayloadBytes:      maxPayload,
		maxResponseBodyBytes: maxRespBody,
		requestTimeout:       reqTimeout,
		maxConcurrent:        maxConc,
		maxPending:           maxPend,
		admissionPolicy:      cfg.AdmissionPolicy,
		maxBulkTargets:       maxBulk,
		retryPolicy:          rp,
		destPolicy:           destPolicy,
		httpClient:           client,
		ownedTransport:       ownedTransport,
		ownsTransport:        ownsTransport,
		hooks:                cfg.Hooks,
		subHook:              cfg.SubscriptionHook,
		userAgent:            ua,
		nowFn:                nowFn,
		sem:                  make(chan struct{}, maxConc),
	}, nil
}

type policyRoundTripper struct {
	policy *DestinationPolicy
	base   http.RoundTripper
}

func (rt *policyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, ErrInvalidEndpoint
	}
	if _, err := rt.policy.ValidateEndpointURL(req.URL.String()); err != nil {
		return nil, err
	}
	return rt.base.RoundTrip(req)
}

// Metrics returns a point-in-time snapshot of the Sender's operational counters and gauges.
func (s *Sender) Metrics() MetricsSnapshot {
	return s.metrics.snapshot()
}

// VAPIDPublicKeyBase64URL returns the active primary VAPID public key in base64url format
// for browser PushManager.subscribe({ applicationServerKey }).
func (s *Sender) VAPIDPublicKeyBase64URL() string {
	if s == nil || s.keyRing == nil || s.keyRing.Primary() == nil {
		return ""
	}
	return s.keyRing.Primary().PublicKeyBase64URL()
}

// VAPIDPrimaryKeyID returns the KeyID of the active primary VAPID signing key.
func (s *Sender) VAPIDPrimaryKeyID() string {
	if s == nil || s.keyRing == nil || s.keyRing.Primary() == nil {
		return ""
	}
	return s.keyRing.Primary().KeyID()
}

// PrepareRequest validates sub and msg, resolves the VAPID signing key, computes or retrieves
// the origin-bound VAPID Authorization header, and encrypts msg.Payload using RFC 8291 aes128gcm
// without performing network I/O.
func (s *Sender) PrepareRequest(ctx context.Context, sub Subscription, msg Message) (*PreparedRequest, error) {
	now := s.nowFn()
	if _, err := s.destPolicy.ValidateEndpointURL(sub.Endpoint); err != nil {
		if errors.Is(err, ErrSSRFBlocked) {
			s.metrics.ssrfBlockedTotal.Add(1)
		}
		return nil, err
	}
	if sub.ExpirationTime != nil && *sub.ExpirationTime > 0 && !now.IsZero() {
		if now.UnixMilli() >= *sub.ExpirationTime {
			return nil, fmt.Errorf("%w: expirationTime %d <= now %d", ErrExpiredSubscription, *sub.ExpirationTime, now.UnixMilli())
		}
	}
	uaPubKey, uaPub, authSecret, err := sub.decodeParsedKeys()
	if err != nil {
		return nil, err
	}

	// Enforce message encoding policy
	if msg.ContentEncoding != "" && msg.ContentEncoding != EncodingAES128GCM {
		return nil, fmt.Errorf("%w: got %q", ErrUnsupportedEncoding, msg.ContentEncoding)
	}

	// Check application-level message expiry before encryption or transmission
	if !msg.ExpiresAt.IsZero() && !now.Before(msg.ExpiresAt) {
		return nil, fmt.Errorf("%w: message expired at %s (now %s)", ErrMessageExpired, msg.ExpiresAt.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}

	// Validate TTL
	effectiveTTL := s.defaultTTL
	if msg.TTLSet || msg.TTL != 0 {
		if msg.TTL < 0 || msg.TTL > s.maxTTL {
			return nil, fmt.Errorf("%w: TTL %d outside allowed range 0..%d", ErrInvalidTTL, msg.TTL, s.maxTTL)
		}
		effectiveTTL = msg.TTL
	}
	if msg.ClampTTLToExpiry && !msg.ExpiresAt.IsZero() {
		remSec := int(msg.ExpiresAt.Sub(now).Seconds())
		if remSec < 0 {
			return nil, ErrMessageExpired
		}
		if remSec < effectiveTTL {
			effectiveTTL = remSec
		}
	}

	urgency := msg.Urgency
	if urgency == "" {
		urgency = s.defaultUrgency
	}
	if err := ValidateUrgency(urgency); err != nil {
		return nil, err
	}
	if err := ValidateTopic(msg.Topic); err != nil {
		return nil, err
	}

	// Resolve VAPID key for subscription and verify key separation
	vapidKey, err := s.keyRing.ResolveKey(sub, msg.RequiredVAPIDKeyID)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(uaPub, vapidKey.pubBytes) == 1 {
		return nil, fmt.Errorf("%w: subscription p256dh public key matches server VAPID signing key", ErrKeySeparationViolation)
	}

	audOrigin, err := sub.AudienceOrigin()
	if err != nil {
		return nil, err
	}
	_, authHeader, cacheHit, err := s.tokenCache.GetOrSign(vapidKey, audOrigin, s.vapidSubject, now, s.destPolicy.allowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	if cacheHit {
		s.metrics.vapidCacheHitsTotal.Add(1)
	} else {
		s.metrics.vapidCacheMissesTotal.Add(1)
	}

	parsedURL, _ := url.Parse(strings.TrimSpace(sub.Endpoint))
	providerHost := ""
	if parsedURL != nil {
		providerHost = strings.ToLower(parsedURL.Hostname())
	}

	hdrs := make(http.Header, 6)
	hdrs.Set("Authorization", authHeader)
	hdrs.Set("TTL", strconv.Itoa(effectiveTTL))
	hdrs.Set("Urgency", string(urgency))
	hdrs.Set("User-Agent", s.userAgent)
	if msg.Topic != "" {
		hdrs.Set("Topic", msg.Topic)
	}

	var bodyBytes []byte
	contentEnc := ""
	if len(msg.Payload) > 0 || msg.PaddingBytes > 0 {
		if err := ValidatePayloadSize(len(msg.Payload), msg.PaddingBytes, s.maxPayloadBytes); err != nil {
			return nil, err
		}
		encStart := time.Now()
		enc, err := encryptWebPushFast(msg.Payload, uaPubKey, uaPub, authSecret, msg.PaddingBytes)
		s.metrics.encryptCount.Add(1)
		s.metrics.encryptDurationNsTotal.Add(uint64(time.Since(encStart).Nanoseconds()))
		if err != nil {
			return nil, err
		}
		if len(enc.Body) > s.maxPayloadBytes {
			return nil, fmt.Errorf("%w: encrypted body %dB > limit %dB", ErrPayloadTooLarge, len(enc.Body), s.maxPayloadBytes)
		}
		bodyBytes = enc.Body
		contentEnc = EncodingAES128GCM
		hdrs.Set("Content-Type", "application/octet-stream")
		hdrs.Set("Content-Encoding", EncodingAES128GCM)
	} else {
		if msg.PaddingBytes < 0 {
			return nil, fmt.Errorf("%w: negative PaddingBytes", ErrPayloadTooLarge)
		}
	}

	return &PreparedRequest{
		RedactedEndpoint: sub.RedactedEndpoint(),
		ProviderHost:     providerHost,
		AudienceOrigin:   audOrigin,
		VAPIDKeyID:       vapidKey.KeyID(),
		EffectiveTTL:     effectiveTTL,
		Urgency:          urgency,
		Topic:            msg.Topic,
		PlaintextBytes:   len(msg.Payload),
		CiphertextBytes:  len(bodyBytes),
		ContentEncoding:  contentEnc,
		Headers:          hdrs,
		Body:             bodyBytes,
	}, nil
}

// Send validates, encrypts, and delivers msg to a single subscription sub.
// Send always returns a structured DeliveryResult (including res.Err when Outcome != OutcomeAccepted).
func (s *Sender) Send(ctx context.Context, sub Subscription, msg Message) DeliveryResult {
	return s.sendTarget(ctx, 0, sub.Clone(), msg.Clone())
}

func (s *Sender) sendTarget(ctx context.Context, targetIdx int, sub Subscription, msg Message) DeliveryResult {
	startWall := time.Now()
	parsedURL, _ := url.Parse(strings.TrimSpace(sub.Endpoint))
	providerHost := ""
	if parsedURL != nil {
		providerHost = strings.ToLower(parsedURL.Hostname())
	}

	baseRes := DeliveryResult{
		TargetIndex:             targetIdx,
		MessageID:               msg.ID,
		SubscriptionID:          sub.ID,
		SubscriptionFingerprint: sub.Fingerprint(),
		RedactedEndpoint:        sub.RedactedEndpoint(),
		ProviderHost:            providerHost,
		VAPIDKeyID:              sub.VAPIDKeyID,
		PlaintextBytes:          len(msg.Payload),
	}

	finalize := func(res DeliveryResult) DeliveryResult {
		res.Duration = time.Since(startWall)
		s.metrics.recordOutcome(res.Outcome)
		s.metrics.sendCount.Add(1)
		s.metrics.sendDurationNsTotal.Add(uint64(res.Duration.Nanoseconds()))
		if res.ShouldDeleteSubscription {
			s.hooks.emitCleanup(CleanupEvent{
				SubscriptionID:          res.SubscriptionID,
				SubscriptionFingerprint: res.SubscriptionFingerprint,
				RedactedEndpoint:        res.RedactedEndpoint,
				ProviderHost:            res.ProviderHost,
				StatusCode:              res.StatusCode,
				ShouldDelete:            true,
			})
			if s.subHook.OnStaleSubscription != nil {
				func() {
					defer func() { _ = recover() }()
					s.subHook.OnStaleSubscription(ctx, sub, res)
				}()
			}
		} else if res.ShouldResubscribe {
			s.metrics.resubscribeRequiredTotal.Add(1)
			s.hooks.emitCleanup(CleanupEvent{
				SubscriptionID:          res.SubscriptionID,
				SubscriptionFingerprint: res.SubscriptionFingerprint,
				RedactedEndpoint:        res.RedactedEndpoint,
				ProviderHost:            res.ProviderHost,
				StatusCode:              res.StatusCode,
				ShouldResubscribe:       true,
			})
			if s.subHook.OnResubscribeRequired != nil {
				func() {
					defer func() { _ = recover() }()
					s.subHook.OnResubscribeRequired(ctx, sub, res)
				}()
			}
		}
		s.hooks.emitResult(ResultEvent{Result: res})
		return res
	}

	if s.closed.Load() {
		baseRes.Outcome = OutcomeNotAttempted
		baseRes.Err = ErrSenderClosed
		return finalize(baseRes)
	}
	if err := ctx.Err(); err != nil {
		baseRes.Outcome = OutcomeNotAttempted
		baseRes.Err = err
		return finalize(baseRes)
	}

	// Acquire bounded concurrency slot before crypto/network work
	releaseSlot, admitOutcome, admitErr := s.acquireSlot(ctx)
	if admitErr != nil {
		baseRes.Outcome = admitOutcome
		baseRes.Err = admitErr
		return finalize(baseRes)
	}
	defer releaseSlot()

	prep, err := s.PrepareRequest(ctx, sub, msg)
	if err != nil {
		if errors.Is(err, ErrSSRFBlocked) {
			baseRes.Outcome = OutcomeTransportFailure
			baseRes.Err = err
			return finalize(baseRes)
		}
		baseRes.Outcome = OutcomeValidationFailed
		baseRes.ShouldResubscribe = errors.Is(err, ErrVAPIDKeyMismatch)
		baseRes.Err = err
		return finalize(baseRes)
	}
	baseRes.VAPIDKeyID = prep.VAPIDKeyID
	baseRes.EffectiveTTL = prep.EffectiveTTL
	baseRes.CiphertextBytes = prep.CiphertextBytes
	baseRes.ProviderHost = prep.ProviderHost

	maxAttempts := s.retryPolicy.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var lastRes DeliveryResult
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if s.closed.Load() {
			if attempt == 1 {
				baseRes.Outcome = OutcomeNotAttempted
				baseRes.Err = ErrSenderClosed
				return finalize(baseRes)
			}
			break
		}
		now := s.nowFn()
		if !msg.ExpiresAt.IsZero() && !now.Before(msg.ExpiresAt) {
			if attempt == 1 {
				baseRes.Outcome = OutcomeValidationFailed
				baseRes.Err = ErrMessageExpired
				return finalize(baseRes)
			}
			break
		}
		if err := ctx.Err(); err != nil {
			if attempt == 1 {
				baseRes.Outcome = OutcomeCanceled
				baseRes.Err = err
				return finalize(baseRes)
			}
			break
		}

		// Re-clamp TTL on retry if ClampTTLToExpiry is enabled
		if attempt > 1 && msg.ClampTTLToExpiry && !msg.ExpiresAt.IsZero() {
			remSec := int(msg.ExpiresAt.Sub(now).Seconds())
			if remSec <= 0 {
				break
			}
			if remSec < prep.EffectiveTTL {
				prep.EffectiveTTL = remSec
				prep.Headers.Set("TTL", strconv.Itoa(remSec))
				baseRes.EffectiveTTL = remSec
			}
		}

		if attempt > 1 {
			s.metrics.retriesTotal.Add(1)
		}
		s.metrics.attemptsTotal.Add(1)
		s.hooks.emitAttempt(AttemptEvent{
			MessageID:        msg.ID,
			ProviderHost:     prep.ProviderHost,
			RedactedEndpoint: prep.RedactedEndpoint,
			VAPIDKeyID:       prep.VAPIDKeyID,
			Attempt:          attempt,
			CiphertextBytes:  prep.CiphertextBytes,
			EffectiveTTL:     prep.EffectiveTTL,
			Urgency:          prep.Urgency,
		})

		lastRes = s.executeSingleAttempt(ctx, sub.Endpoint, prep, baseRes, attempt)
		if lastRes.Outcome == OutcomeAccepted {
			return finalize(lastRes)
		}
		if !lastRes.Retryable {
			if lastRes.Outcome != OutcomeUncertain || !s.retryPolicy.RetryOnUncertain {
				return finalize(lastRes)
			}
		}
		if attempt >= maxAttempts {
			return finalize(lastRes)
		}

		// Compute retry wait and verify it fits within MaxElapsedTime, ctx deadline, and Message.ExpiresAt
		waitDur := s.computeRetryDelay(attempt, lastRes.RetryAfter)
		if time.Since(startWall)+waitDur > s.retryPolicy.MaxElapsedTime {
			return finalize(lastRes)
		}
		if dl, ok := ctx.Deadline(); ok && time.Now().Add(waitDur).After(dl) {
			return finalize(lastRes)
		}
		if !msg.ExpiresAt.IsZero() && s.nowFn().Add(waitDur).After(msg.ExpiresAt) {
			return finalize(lastRes)
		}

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return finalize(lastRes)
		case <-timer.C:
		}
	}

	return finalize(lastRes)
}

func (s *Sender) acquireSlot(ctx context.Context) (release func(), outcome OutcomeStatus, err error) {
	s.inFlightWg.Add(1)
	cleanupWg := func() {
		s.inFlightWg.Done()
	}

	// Fast path: non-blocking slot acquisition
	select {
	case s.sem <- struct{}{}:
		s.metrics.inFlightCurrent.Add(1)
		return func() {
			s.metrics.inFlightCurrent.Add(-1)
			<-s.sem
			cleanupWg()
		}, "", nil
	default:
	}

	if s.admissionPolicy == AdmissionFailFast {
		s.metrics.saturationRejectedTotal.Add(1)
		s.hooks.emitSaturation(SaturationEvent{
			InFlight:     s.metrics.inFlightCurrent.Load(),
			QueueWaiting: s.metrics.queueWaitingCurrent.Load(),
			MaxInFlight:  s.maxConcurrent,
			MaxPending:   s.maxPending,
			Rejected:     true,
		})
		cleanupWg()
		return nil, OutcomeNotAttempted, ErrQueueFull
	}

	// Bounded waiting queue check
	waiting := s.queueWaiting.Add(1)
	s.metrics.queueWaitingCurrent.Store(waiting)
	if int(waiting) > s.maxPending {
		v := s.queueWaiting.Add(-1)
		s.metrics.queueWaitingCurrent.Store(v)
		s.metrics.saturationRejectedTotal.Add(1)
		s.hooks.emitSaturation(SaturationEvent{
			InFlight:     s.metrics.inFlightCurrent.Load(),
			QueueWaiting: v,
			MaxInFlight:  s.maxConcurrent,
			MaxPending:   s.maxPending,
			Rejected:     true,
		})
		cleanupWg()
		return nil, OutcomeNotAttempted, ErrQueueFull
	}

	s.hooks.emitSaturation(SaturationEvent{
		InFlight:     s.metrics.inFlightCurrent.Load(),
		QueueWaiting: waiting,
		MaxInFlight:  s.maxConcurrent,
		MaxPending:   s.maxPending,
		Rejected:     false,
	})

	select {
	case s.sem <- struct{}{}:
		v := s.queueWaiting.Add(-1)
		s.metrics.queueWaitingCurrent.Store(v)
		if s.closed.Load() {
			<-s.sem
			cleanupWg()
			return nil, OutcomeNotAttempted, ErrSenderClosed
		}
		s.metrics.inFlightCurrent.Add(1)
		return func() {
			s.metrics.inFlightCurrent.Add(-1)
			<-s.sem
			cleanupWg()
		}, "", nil
	case <-ctx.Done():
		v := s.queueWaiting.Add(-1)
		s.metrics.queueWaitingCurrent.Store(v)
		cleanupWg()
		return nil, OutcomeCanceled, ctx.Err()
	}
}

type trackingReader struct {
	r           *bytes.Reader
	transmitted *atomic.Bool
}

func (tr *trackingReader) Read(p []byte) (int, error) {
	tr.transmitted.Store(true)
	return tr.r.Read(p)
}

func (s *Sender) executeSingleAttempt(ctx context.Context, rawEndpoint string, prep *PreparedRequest, res DeliveryResult, attempt int) DeliveryResult {
	res.Attempts = attempt

	attemptCtx := ctx
	var cancel context.CancelFunc
	if s.requestTimeout > 0 {
		if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > s.requestTimeout {
			attemptCtx, cancel = context.WithTimeout(ctx, s.requestTimeout)
			defer cancel()
		}
	}

	var transmitted atomic.Bool
	trace := &httptrace.ClientTrace{
		WroteHeaderField: func(key string, value []string) {
			transmitted.Store(true)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				transmitted.Store(true)
			}
		},
	}
	reqCtx := httptrace.WithClientTrace(attemptCtx, trace)

	var bodyReader io.Reader
	if len(prep.Body) > 0 {
		bodyReader = &trackingReader{
			r:           bytes.NewReader(prep.Body),
			transmitted: &transmitted,
		}
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, strings.TrimSpace(rawEndpoint), bodyReader)
	if err != nil {
		res.Outcome = OutcomeValidationFailed
		res.Err = fmt.Errorf("%w: %v", ErrInvalidEndpoint, err)
		return res
	}
	req.ContentLength = int64(len(prep.Body))
	for k, vals := range prep.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, ErrSSRFBlocked) {
			s.metrics.ssrfBlockedTotal.Add(1)
			res.Outcome = OutcomeTransportFailure
			res.Err = err
			return res
		}
		if errors.Is(err, ErrRedirectBlocked) {
			res.Outcome = OutcomeTransportFailure
			res.Err = err
			return res
		}
		if transmitted.Load() {
			res.Outcome = OutcomeUncertain
			res.UncertainDelivery = true
			res.Err = fmt.Errorf("%w: %v", ErrUncertainOutcome, err)
			return res
		}
		if ctx.Err() != nil {
			res.Outcome = OutcomeCanceled
			res.Err = ctx.Err()
			return res
		}
		res.Outcome = OutcomeTransportFailure
		res.Err = fmt.Errorf("%w: %v", ErrTransportFailure, err)
		return res
	}
	defer resp.Body.Close()

	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, s.maxResponseBodyBytes))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	res.StatusCode = resp.StatusCode
	res.LocationPresent = strings.TrimSpace(resp.Header.Get("Location")) != ""
	if retryDur, retryAt, ok := parseRetryAfterHeader(resp.Header.Get("Retry-After"), s.nowFn()); ok {
		res.RetryAfter = retryDur
		res.RetryAfterAt = retryAt
	}

	switch {
	case resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted:
		res.Outcome = OutcomeAccepted
		res.Err = nil
		return res

	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		res.Outcome = OutcomeRejectedPermanent
		res.ShouldDeleteSubscription = true
		res.ProviderErrorBody = SanitizeProviderErrorBody(rawBody, 256)
		res.Err = fmt.Errorf("%w: HTTP %d", ErrPermanentRejection, resp.StatusCode)
		return res

	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		res.Outcome = OutcomeRejectedPayloadTooLarge
		res.ProviderErrorBody = SanitizeProviderErrorBody(rawBody, 256)
		res.Err = fmt.Errorf("%w: HTTP 413", ErrPayloadTooLarge)
		return res

	case resp.StatusCode == http.StatusTooManyRequests:
		res.Outcome = OutcomeThrottled
		res.Retryable = true
		res.ProviderErrorBody = SanitizeProviderErrorBody(rawBody, 256)
		res.Err = fmt.Errorf("%w: HTTP 429", ErrThrottled)
		s.hooks.emitThrottle(ThrottleEvent{
			ProviderHost:     prep.ProviderHost,
			RedactedEndpoint: prep.RedactedEndpoint,
			StatusCode:       resp.StatusCode,
			RetryAfter:       res.RetryAfter,
			RetryAfterAt:     res.RetryAfterAt,
			Attempt:          attempt,
		})
		return res

	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		res.Outcome = OutcomeRejectedAuthOrConfig
		res.ShouldDeleteSubscription = false
		res.ProviderErrorBody = SanitizeProviderErrorBody(rawBody, 256)
		res.Err = fmt.Errorf("%w: HTTP %d", ErrAuthOrConfigRejection, resp.StatusCode)
		return res

	case resp.StatusCode >= 500 && resp.StatusCode <= 599:
		res.Outcome = OutcomeFailedTransient
		res.Retryable = true
		res.ProviderErrorBody = SanitizeProviderErrorBody(rawBody, 256)
		res.Err = fmt.Errorf("%w: HTTP %d", ErrTransientServiceFailure, resp.StatusCode)
		if res.RetryAfter > 0 {
			s.hooks.emitThrottle(ThrottleEvent{
				ProviderHost:     prep.ProviderHost,
				RedactedEndpoint: prep.RedactedEndpoint,
				StatusCode:       resp.StatusCode,
				RetryAfter:       res.RetryAfter,
				RetryAfterAt:     res.RetryAfterAt,
				Attempt:          attempt,
			})
		}
		return res

	default:
		res.Outcome = OutcomeRejectedAuthOrConfig
		res.ShouldDeleteSubscription = false
		res.ProviderErrorBody = SanitizeProviderErrorBody(rawBody, 256)
		res.Err = fmt.Errorf("%w: unexpected HTTP %d", ErrAuthOrConfigRejection, resp.StatusCode)
		return res
	}
}

func (s *Sender) computeRetryDelay(attempt int, retryAfter time.Duration) time.Duration {
	backoff := s.retryPolicy.InitialBackoff
	for i := 1; i < attempt; i++ {
		backoff *= 2
		if backoff > s.retryPolicy.MaxBackoff {
			backoff = s.retryPolicy.MaxBackoff
			break
		}
	}
	if s.retryPolicy.JitterFraction > 0 && backoff > 0 {
		var rnd [8]byte
		_, _ = rand.Read(rnd[:])
		unit := float64(binary.BigEndian.Uint64(rnd[:])>>11) / (1 << 53)
		jitter := time.Duration(unit * s.retryPolicy.JitterFraction * float64(backoff))
		backoff += jitter
	}
	if retryAfter > backoff {
		return retryAfter
	}
	return backoff
}

func parseRetryAfterHeader(val string, now time.Time) (time.Duration, time.Time, bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0, time.Time{}, false
	}
	if secs, err := strconv.ParseInt(val, 10, 64); err == nil {
		if secs < 0 {
			secs = 0
		}
		dur := time.Duration(secs) * time.Second
		return dur, now.Add(dur), true
	}
	if t, err := http.ParseTime(val); err == nil {
		dur := t.Sub(now)
		if dur < 0 {
			dur = 0
		}
		return dur, t.UTC(), true
	}
	return 0, time.Time{}, false
}

// SendBulk delivers msg across subs using a bounded worker pool (never spawning one goroutine
// per subscription when len(subs) > MaxConcurrentSends).
//
// If len(subs) exceeds MaxBulkTargets, targets beyond MaxBulkTargets are recorded with
// OutcomeNotAttempted (ErrQueueFull) without starting network I/O. If ctx is canceled or
// Sender shuts down mid-batch, completed targets preserve their results and unstarted targets
// are reported as OutcomeNotAttempted.
func (s *Sender) SendBulk(ctx context.Context, subs []Subscription, msg Message) BulkResult {
	start := time.Now()
	total := len(subs)
	if total == 0 {
		return BulkResult{}
	}
	msgCopy := msg.Clone()
	results := make([]DeliveryResult, total)

	execLimit := total
	if execLimit > s.maxBulkTargets {
		execLimit = s.maxBulkTargets
		for i := s.maxBulkTargets; i < total; i++ {
			sub := subs[i]
			res := DeliveryResult{
				TargetIndex:             i,
				MessageID:               msgCopy.ID,
				SubscriptionID:          sub.ID,
				SubscriptionFingerprint: sub.Fingerprint(),
				RedactedEndpoint:        sub.RedactedEndpoint(),
				VAPIDKeyID:              sub.VAPIDKeyID,
				Outcome:                 OutcomeNotAttempted,
				PlaintextBytes:          len(msgCopy.Payload),
				Err:                     fmt.Errorf("%w: target index %d exceeds MaxBulkTargets (%d)", ErrQueueFull, i, s.maxBulkTargets),
			}
			s.metrics.recordOutcome(OutcomeNotAttempted)
			s.hooks.emitResult(ResultEvent{Result: res})
			results[i] = res
		}
	}

	workers := execLimit
	if workers > s.maxConcurrent {
		workers = s.maxConcurrent
	}

	var nextIdx atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= execLimit {
					return
				}
				results[idx] = s.sendTarget(ctx, idx, subs[idx].Clone(), msgCopy)
			}
		}()
	}
	wg.Wait()

	bulk := BulkResult{
		TotalTargets: total,
		Duration:     time.Since(start),
		Results:      results,
	}
	for i, r := range results {
		switch r.Outcome {
		case OutcomeAccepted:
			bulk.AcceptedCount++
		case OutcomeValidationFailed:
			bulk.ValidationFailedCount++
		case OutcomeNotAttempted:
			bulk.NotAttemptedCount++
		case OutcomeRejectedPermanent:
			bulk.RejectedPermanentCount++
		case OutcomeRejectedAuthOrConfig:
			bulk.RejectedAuthOrConfig++
		case OutcomeRejectedPayloadTooLarge:
			bulk.RejectedPayloadTooLarge++
		case OutcomeThrottled:
			bulk.ThrottledCount++
		case OutcomeFailedTransient:
			bulk.FailedTransientCount++
		case OutcomeTransportFailure:
			bulk.TransportFailureCount++
		case OutcomeCanceled:
			bulk.CanceledCount++
		case OutcomeUncertain:
			bulk.UncertainCount++
		}
		if r.ShouldDeleteSubscription {
			bulk.StaleSubscriptionIndices = append(bulk.StaleSubscriptionIndices, i)
		}
	}
	return bulk
}

// Shutdown stops accepting new Send/SendBulk requests, waits for in-flight requests to drain
// until ctx expires, and closes idle connections on the Sender-owned http.Transport (never
// closing caller-supplied transports).
func (s *Sender) Shutdown(ctx context.Context) error {
	s.closed.Store(true)
	done := make(chan struct{})
	go func() {
		s.inFlightWg.Wait()
		close(done)
	}()

	var waitErr error
	select {
	case <-done:
	case <-ctx.Done():
		waitErr = ctx.Err()
	}

	if s.ownsTransport && s.ownedTransport != nil {
		s.ownedTransport.CloseIdleConnections()
	}
	return waitErr
}

// Close immediately closes the Sender with a 5-second drain timeout.
func (s *Sender) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.Shutdown(ctx)
}
