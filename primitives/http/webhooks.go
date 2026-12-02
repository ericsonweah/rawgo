package rawhttp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// HeaderWebhookID is the Standard Webhooks unique message identifier header.
	HeaderWebhookID = "webhook-id"
	// HeaderWebhookTimestamp is the Standard Webhooks Unix epoch timestamp header.
	HeaderWebhookTimestamp = "webhook-timestamp"
	// HeaderWebhookSignature is the Standard Webhooks space-delimited signature header.
	HeaderWebhookSignature = "webhook-signature"

	webhookSecretPrefix = "whsec_"
)

var (
	// ErrWebhookHeadersMissing indicates one or more Standard Webhooks headers are missing.
	ErrWebhookHeadersMissing = errors.New("rawhttp: missing required webhook-id, webhook-timestamp, or webhook-signature header")
	// ErrWebhookTimestampSkew indicates webhook-timestamp fell outside the allowed replay tolerance window.
	ErrWebhookTimestampSkew = errors.New("rawhttp: webhook timestamp outside allowed tolerance window")
	// ErrWebhookSignatureInvalid indicates no v1/v1a signature matched any configured key.
	ErrWebhookSignatureInvalid = errors.New("rawhttp: webhook cryptographic signature verification failed")
	// ErrWebhookReplay indicates webhook-id was already processed within the deduplication window.
	ErrWebhookReplay = errors.New("rawhttp: duplicate webhook-id replay rejected")
	// ErrSSRFBlockedAddress indicates outbound dial resolution resolved to a private, loopback, or metadata IP.
	ErrSSRFBlockedAddress = errors.New("rawhttp: outbound webhook target IP blocked by SSRF policy")
)

type verifiedWebhookCtxKeyType struct{}

var verifiedWebhookCtxKey = verifiedWebhookCtxKeyType{}

// VerifiedWebhook holds authenticated metadata and raw body bytes for an inbound Standard Webhook.
type VerifiedWebhook struct {
	ID        string
	Timestamp time.Time
	Payload   []byte
	Scheme    string // "v1" (HMAC-SHA256) or "v1a" (Ed25519)
}

// VerifiedWebhookFromContext retrieves a verified webhook payload stored by WebhookVerifier.Middleware.
func VerifiedWebhookFromContext(ctx context.Context) (*VerifiedWebhook, bool) {
	if ctx == nil {
		return nil, false
	}
	vw, ok := ctx.Value(verifiedWebhookCtxKey).(*VerifiedWebhook)
	return vw, ok && vw != nil
}

// DecodeWebhookSecret decodes a Standard Webhooks secret ("whsec_<base64>" or raw key string).
func DecodeWebhookSecret(secret string) ([]byte, error) {
	s := strings.TrimSpace(secret)
	if s == "" {
		return nil, errors.New("rawhttp: empty webhook secret")
	}
	if strings.HasPrefix(s, webhookSecretPrefix) {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, webhookSecretPrefix))
		if err != nil {
			return nil, fmt.Errorf("rawhttp: invalid base64 after %s: %w", webhookSecretPrefix, err)
		}
		if len(raw) < 16 {
			return nil, errors.New("rawhttp: decoded webhook secret must be at least 16 bytes")
		}
		return raw, nil
	}
	return []byte(s), nil
}

// GenerateWebhookID mints a cryptographically random "msg_<hex>" Standard Webhooks identifier.
func GenerateWebhookID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "msg_" + hex.EncodeToString(b[:])
}

// WebhookSigner signs outbound Standard Webhooks with one or more symmetric HMAC-SHA256 secrets ("v1")
// and/or an asymmetric Ed25519 private key ("v1a") for zero-downtime key rotation.
type WebhookSigner struct {
	hmacKeys [][]byte
	edKey    ed25519.PrivateKey
}

// NewWebhookSigner creates a WebhookSigner from one or more symmetric secrets ("whsec_<base64>" or raw).
func NewWebhookSigner(secrets ...string) (*WebhookSigner, error) {
	s := &WebhookSigner{}
	for _, sec := range secrets {
		if strings.TrimSpace(sec) == "" {
			continue
		}
		key, err := DecodeWebhookSecret(sec)
		if err != nil {
			return nil, err
		}
		s.hmacKeys = append(s.hmacKeys, key)
	}
	if len(s.hmacKeys) == 0 {
		return nil, errors.New("rawhttp: NewWebhookSigner requires at least one secret")
	}
	return s, nil
}

// WithEd25519PrivateKey attaches an optional Ed25519 private key to emit asymmetric "v1a,<base64>" signatures.
func (s *WebhookSigner) WithEd25519PrivateKey(priv ed25519.PrivateKey) *WebhookSigner {
	if len(priv) == ed25519.PrivateKeySize {
		s.edKey = bytes.Clone(priv)
	}
	return s
}

// Sign computes the space-delimited Standard Webhooks signature header value for (msgID, ts, payload).
func (s *WebhookSigner) Sign(msgID string, ts time.Time, payload []byte) (string, error) {
	if strings.TrimSpace(msgID) == "" || strings.ContainsAny(msgID, " .\r\n") {
		return "", errors.New("rawhttp: invalid webhook-id")
	}
	if len(s.hmacKeys) == 0 && len(s.edKey) == 0 {
		return "", errors.New("rawhttp: signer has no signing keys configured")
	}
	toSign := buildWebhookSigningInput(msgID, ts.Unix(), payload)
	var parts []string
	for _, key := range s.hmacKeys {
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write(toSign)
		sum := mac.Sum(nil)
		parts = append(parts, "v1,"+base64.StdEncoding.EncodeToString(sum))
	}
	if len(s.edKey) == ed25519.PrivateKeySize {
		sig := ed25519.Sign(s.edKey, toSign)
		parts = append(parts, "v1a,"+base64.StdEncoding.EncodeToString(sig))
	}
	return strings.Join(parts, " "), nil
}

// SignHeaders populates webhook-id, webhook-timestamp, and webhook-signature on hdr.
func (s *WebhookSigner) SignHeaders(hdr http.Header, msgID string, ts time.Time, payload []byte) error {
	sig, err := s.Sign(msgID, ts, payload)
	if err != nil {
		return err
	}
	hdr.Set(HeaderWebhookID, msgID)
	hdr.Set(HeaderWebhookTimestamp, strconv.FormatInt(ts.Unix(), 10))
	hdr.Set(HeaderWebhookSignature, sig)
	return nil
}

func buildWebhookSigningInput(msgID string, unixSec int64, payload []byte) []byte {
	tsStr := strconv.FormatInt(unixSec, 10)
	buf := make([]byte, 0, len(msgID)+1+len(tsStr)+1+len(payload))
	buf = append(buf, msgID...)
	buf = append(buf, '.')
	buf = append(buf, tsStr...)
	buf = append(buf, '.')
	buf = append(buf, payload...)
	return buf
}

// WebhookVerifierConfig configures inbound Standard Webhooks verification and replay protection.
type WebhookVerifierConfig struct {
	Secrets           []string
	Ed25519PublicKeys []ed25519.PublicKey
	MaxSkew           time.Duration
	MaxBodyBytes      int64
	MaxReplayEntries  int
	DisableReplayLock bool
	NowFunc           func() time.Time
}

// WebhookVerifier authenticates inbound Standard Webhooks ("v1" HMAC-SHA256 & "v1a" Ed25519)
// with constant-time signature checks, clock-skew enforcement, and bounded replay-ID deduplication.
type WebhookVerifier struct {
	hmacKeys   [][]byte
	edPubKeys  []ed25519.PublicKey
	maxSkew    time.Duration
	maxBody    int64
	nowFn      func() time.Time
	replayOn   bool
	maxReplay  int
	mu         sync.Mutex
	seenIDs    map[string]time.Time
}

// NewWebhookVerifier constructs an inbound Standard Webhooks verifier.
func NewWebhookVerifier(cfg WebhookVerifierConfig) (*WebhookVerifier, error) {
	v := &WebhookVerifier{
		maxSkew:   cfg.MaxSkew,
		maxBody:   cfg.MaxBodyBytes,
		nowFn:     cfg.NowFunc,
		replayOn:  !cfg.DisableReplayLock,
		maxReplay: cfg.MaxReplayEntries,
		seenIDs:   make(map[string]time.Time),
	}
	if v.maxSkew <= 0 {
		v.maxSkew = 5 * time.Minute
	}
	if v.maxBody <= 0 {
		v.maxBody = DefaultMaxJSONBytes
	}
	if v.maxReplay <= 0 {
		v.maxReplay = 16384
	}
	if v.nowFn == nil {
		v.nowFn = func() time.Time { return time.Now().UTC() }
	}

	for _, sec := range cfg.Secrets {
		if strings.TrimSpace(sec) == "" {
			continue
		}
		key, err := DecodeWebhookSecret(sec)
		if err != nil {
			return nil, err
		}
		v.hmacKeys = append(v.hmacKeys, key)
	}
	for _, pub := range cfg.Ed25519PublicKeys {
		if len(pub) == ed25519.PublicKeySize {
			v.edPubKeys = append(v.edPubKeys, bytes.Clone(pub))
		}
	}
	if len(v.hmacKeys) == 0 && len(v.edPubKeys) == 0 {
		return nil, errors.New("rawhttp: NewWebhookVerifier requires at least one symmetric secret or Ed25519 public key")
	}
	return v, nil
}

// Verify authenticates raw payload bytes against Standard Webhooks headers.
func (v *WebhookVerifier) Verify(hdr http.Header, payload []byte) (*VerifiedWebhook, error) {
	msgID := strings.TrimSpace(hdr.Get(HeaderWebhookID))
	tsRaw := strings.TrimSpace(hdr.Get(HeaderWebhookTimestamp))
	sigHeader := strings.TrimSpace(hdr.Get(HeaderWebhookSignature))
	if msgID == "" || tsRaw == "" || sigHeader == "" {
		return nil, ErrWebhookHeadersMissing
	}

	unixSec, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid timestamp", ErrWebhookTimestampSkew)
	}
	now := v.nowFn()
	ts := time.Unix(unixSec, 0).UTC()
	skew := now.Sub(ts)
	if skew < -v.maxSkew || skew > v.maxSkew {
		return nil, ErrWebhookTimestampSkew
	}

	toSign := buildWebhookSigningInput(msgID, unixSec, payload)
	matchedScheme := ""

	for _, token := range strings.Fields(sigHeader) {
		ver, b64Sig, ok := strings.Cut(token, ",")
		if !ok || b64Sig == "" {
			continue
		}
		rawSig, decErr := base64.StdEncoding.DecodeString(b64Sig)
		if decErr != nil {
			continue
		}
		switch ver {
		case "v1":
			for _, key := range v.hmacKeys {
				mac := hmac.New(sha256.New, key)
				_, _ = mac.Write(toSign)
				if hmac.Equal(rawSig, mac.Sum(nil)) {
					matchedScheme = "v1"
					break
				}
			}
		case "v1a":
			if len(rawSig) == ed25519.SignatureSize {
				for _, pub := range v.edPubKeys {
					if ed25519.Verify(pub, toSign, rawSig) {
						matchedScheme = "v1a"
						break
					}
				}
			}
		}
		if matchedScheme != "" {
			break
		}
	}

	if matchedScheme == "" {
		return nil, ErrWebhookSignatureInvalid
	}

	if v.replayOn {
		if !v.claimWebhookID(msgID, now) {
			return nil, ErrWebhookReplay
		}
	}

	return &VerifiedWebhook{
		ID:        msgID,
		Timestamp: ts,
		Payload:   bytes.Clone(payload),
		Scheme:    matchedScheme,
	}, nil
}

func (v *WebhookVerifier) claimWebhookID(msgID string, now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()

	if exp, seen := v.seenIDs[msgID]; seen && now.Before(exp) {
		return false
	}
	if len(v.seenIDs) >= v.maxReplay {
		var oldestKey string
		var oldestExp time.Time
		for k, exp := range v.seenIDs {
			if !now.Before(exp) {
				delete(v.seenIDs, k)
				oldestKey = ""
				break
			}
			if oldestKey == "" || exp.Before(oldestExp) {
				oldestKey = k
				oldestExp = exp
			}
		}
		if oldestKey != "" {
			delete(v.seenIDs, oldestKey)
		}
	}
	v.seenIDs[msgID] = now.Add(v.maxSkew * 2)
	return true
}

// Middleware verifies inbound Standard Webhooks, restores r.Body for downstream handlers,
// stores *VerifiedWebhook in context, and returns RFC 9457 ProblemDetails on failure.
func (v *WebhookVerifier) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bodyBytes, err := readBoundedBodyAndRestore(w, r, v.maxBody)
			if err != nil {
				_ = WriteError(w, r, err)
				return
			}
			verified, err := v.Verify(r.Header, bodyBytes)
			if err != nil {
				status := http.StatusUnauthorized
				code := "webhook_unauthorized"
				if errors.Is(err, ErrWebhookReplay) {
					status = http.StatusConflict
					code = "webhook_replay_detected"
				} else if errors.Is(err, ErrWebhookHeadersMissing) {
					status = http.StatusBadRequest
					code = "webhook_headers_missing"
				}
				_ = WriteProblem(w, r, ProblemDetails{
					Status: status,
					Title:  http.StatusText(status),
					Code:   code,
					Detail: err.Error(),
				})
				return
			}
			ctx := context.WithValue(r.Context(), verifiedWebhookCtxKey, verified)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// --- SSRF-Safe Outbound Webhook Dispatcher & Dead-Letter Queue ---

// SSRFDialConfig configures DNS-rebinding-resistant outbound IP validation.
type SSRFDialConfig struct {
	AllowLoopback bool // Opt-in exclusively for local 127.0.0.1 / ::1 test servers.
	Timeout       time.Duration
}

// IsBlockedSSRFAddr reports whether ip is private, link-local/cloud-metadata, CGNAT, multicast,
// unspecified, or loopback (unless allowLoopback is true).
func IsBlockedSSRFAddr(ip netip.Addr, allowLoopback bool) bool {
	if !ip.IsValid() {
		return true
	}
	ip = ip.Unmap()
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	if ip.IsLoopback() {
		return !allowLoopback
	}
	if ip.IsPrivate() {
		return true
	}
	// Block RFC 6598 Shared CGNAT 100.64.0.0/10 and benchmarking 198.18.0.0/15
	if ip.Is4() {
		b := ip.As4()
		if b[0] == 100 && (b[1]&0xc0) == 64 {
			return true
		}
		if b[0] == 198 && (b[1] == 18 || b[1] == 19) {
			return true
		}
	}
	return false
}

// NewSSRFSafeDialContext returns a DialContext function that resolves DNS and verifies every
// candidate IP against IsBlockedSSRFAddr immediately prior to opening a TCP socket, defeating DNS rebinding.
func NewSSRFSafeDialContext(cfg SSRFDialConfig) func(ctx context.Context, network, addr string) (net.Conn, error) {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	resolver := net.DefaultResolver

	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if parsed, parseErr := netip.ParseAddr(host); parseErr == nil {
			if IsBlockedSSRFAddr(parsed, cfg.AllowLoopback) {
				return nil, fmt.Errorf("%w: %s", ErrSSRFBlockedAddress, parsed.String())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(parsed.String(), port))
		}

		ipAddrs, err := resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ipAddrs) == 0 {
			return nil, fmt.Errorf("rawhttp: no IP addresses resolved for %q", host)
		}
		for _, ip := range ipAddrs {
			if IsBlockedSSRFAddr(ip, cfg.AllowLoopback) {
				return nil, fmt.Errorf("%w: %s resolved to %s", ErrSSRFBlockedAddress, host, ip.String())
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ipAddrs[0].String(), port))
	}
}

// OutboundWebhook describes a signed event to be delivered to a subscriber endpoint.
type OutboundWebhook struct {
	ID          string            `json:"id"`
	TargetURL   string            `json:"target_url"`
	EventType   string            `json:"event_type,omitempty"`
	Payload     []byte            `json:"payload"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// WebhookDeliveryResult reports the final outcome of an OutboundWebhook delivery.
type WebhookDeliveryResult struct {
	ID         string        `json:"id"`
	TargetURL  string        `json:"target_url"`
	Delivered  bool          `json:"delivered"`
	StatusCode int           `json:"status_code,omitempty"`
	Attempts   int           `json:"attempts"`
	LastError  string        `json:"last_error,omitempty"`
	Duration   time.Duration `json:"duration"`
}

// DeadLetterWebhook stores an exhausted or permanently failed outbound webhook for inspection and replay.
type DeadLetterWebhook struct {
	Webhook    OutboundWebhook `json:"webhook"`
	StatusCode int             `json:"status_code,omitempty"`
	Attempts   int             `json:"attempts"`
	Reason     string          `json:"reason"`
	FailedAt   time.Time       `json:"failed_at"`
}

// WebhookDispatcherConfig configures outbound Standard Webhooks signing, SSRF protection, retries, and DLQ bounds.
type WebhookDispatcherConfig struct {
	Signer           *WebhookSigner
	MaxAttempts      int
	InitialBackoff   time.Duration
	MaxBackoff       time.Duration
	RequestTimeout   time.Duration
	AllowLoopback    bool
	MaxDeadLetters   int
	QueueSize        int
	Workers          int
	Transport        http.RoundTripper // Optional override; defaults to SSRF-safe http.Transport
}

// WebhookDispatcher delivers signed Standard Webhooks with SSRF-guarded dialing, Retry-After backoff,
// and a bounded Dead-Letter Queue. Zero background goroutines exist unless Start(ctx) is called.
type WebhookDispatcher struct {
	cfg     WebhookDispatcherConfig
	client  *http.Client

	mu      sync.Mutex
	dlq     []DeadLetterWebhook
	queue   chan OutboundWebhook
	wg      sync.WaitGroup
	started bool
	closed  bool
}

// NewWebhookDispatcher constructs a WebhookDispatcher with zero background goroutines.
func NewWebhookDispatcher(cfg WebhookDispatcherConfig) (*WebhookDispatcher, error) {
	if cfg.Signer == nil {
		return nil, errors.New("rawhttp: WebhookDispatcher requires a non-nil WebhookSigner")
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = 50 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 2 * time.Second
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 10 * time.Second
	}
	if cfg.MaxDeadLetters <= 0 {
		cfg.MaxDeadLetters = 1024
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 256
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}

	rt := cfg.Transport
	if rt == nil {
		rt = &http.Transport{
			DialContext:           NewSSRFSafeDialContext(SSRFDialConfig{AllowLoopback: cfg.AllowLoopback, Timeout: cfg.RequestTimeout}),
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          64,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: cfg.RequestTimeout,
		}
	}

	client := &http.Client{
		Transport: rt,
		Timeout:   cfg.RequestTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// Never follow untrusted redirects on outbound webhooks (prevents open-redirect SSRF & signature stripping).
			return http.ErrUseLastResponse
		},
	}

	return &WebhookDispatcher{
		cfg:    cfg,
		client: client,
	}, nil
}

// Deliver synchronously signs and delivers wh with bounded retries and Retry-After support.
// Exhausted or permanently rejected deliveries are recorded in the Dead-Letter Queue.
func (d *WebhookDispatcher) Deliver(ctx context.Context, wh OutboundWebhook) WebhookDeliveryResult {
	start := time.Now()
	if strings.TrimSpace(wh.ID) == "" {
		wh.ID = GenerateWebhookID()
	}
	res := WebhookDeliveryResult{
		ID:        wh.ID,
		TargetURL: wh.TargetURL,
	}

	u, err := url.Parse(wh.TargetURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		res.Attempts = 1
		res.LastError = "invalid webhook target URL"
		d.recordDeadLetter(wh, 0, 1, res.LastError)
		return res
	}

	backoff := d.cfg.InitialBackoff
	for attempt := 1; attempt <= d.cfg.MaxAttempts; attempt++ {
		res.Attempts = attempt
		reqCtx, cancel := context.WithTimeout(ctx, d.cfg.RequestTimeout)
		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPost, wh.TargetURL, bytes.NewReader(wh.Payload))
		if reqErr != nil {
			cancel()
			res.LastError = reqErr.Error()
			break
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("User-Agent", "RawGo-StandardWebhooks/1.0")
		if wh.EventType != "" {
			req.Header.Set("X-Webhook-Event", SanitizeHeaderValue(wh.EventType))
		}
		for k, v := range wh.Headers {
			req.Header.Set(k, SanitizeHeaderValue(v))
		}
		if err := d.cfg.Signer.SignHeaders(req.Header, wh.ID, time.Now().UTC(), wh.Payload); err != nil {
			cancel()
			res.LastError = err.Error()
			break
		}

		resp, doErr := d.client.Do(req)
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
		cancel()

		if doErr == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			res.Delivered = true
			res.StatusCode = resp.StatusCode
			res.LastError = ""
			res.Duration = time.Since(start)
			return res
		}

		var waitDur = backoff
		retryable := true
		if doErr != nil {
			res.LastError = doErr.Error()
			if errors.Is(doErr, ErrSSRFBlockedAddress) || ctx.Err() != nil {
				retryable = false
			}
		} else {
			res.StatusCode = resp.StatusCode
			res.LastError = fmt.Sprintf("upstream returned HTTP %d", resp.StatusCode)
			// Only 408 Request Timeout, 429 Too Many Requests, and 5xx are retryable
			if resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
				retryable = false
			} else if ra := parseRetryAfterHeader(resp.Header.Get("Retry-After"), time.Now().UTC()); ra > 0 {
				waitDur = min(ra, d.cfg.MaxBackoff)
			}
		}

		if !retryable || attempt == d.cfg.MaxAttempts {
			break
		}

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			res.LastError = ctx.Err().Error()
			res.Duration = time.Since(start)
			d.recordDeadLetter(wh, res.StatusCode, res.Attempts, res.LastError)
			return res
		case <-timer.C:
		}
		backoff = min(backoff*2, d.cfg.MaxBackoff)
	}

	res.Duration = time.Since(start)
	d.recordDeadLetter(wh, res.StatusCode, res.Attempts, res.LastError)
	return res
}

func parseRetryAfterHeader(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func (d *WebhookDispatcher) recordDeadLetter(wh OutboundWebhook, status, attempts int, reason string) {
	cp := wh
	cp.Payload = bytes.Clone(wh.Payload)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.dlq) >= d.cfg.MaxDeadLetters {
		copy(d.dlq, d.dlq[1:])
		d.dlq = d.dlq[:len(d.dlq)-1]
	}
	d.dlq = append(d.dlq, DeadLetterWebhook{
		Webhook:    cp,
		StatusCode: status,
		Attempts:   attempts,
		Reason:     reason,
		FailedAt:   time.Now().UTC(),
	})
}

// DeadLetters returns a snapshot of all retained Dead-Letter Queue entries.
func (d *WebhookDispatcher) DeadLetters() []DeadLetterWebhook {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.dlq)
}

// ReplayDeadLetter attempts immediate redelivery of a dead-lettered webhook by ID,
// removing it from the Dead-Letter Queue if delivery succeeds.
func (d *WebhookDispatcher) ReplayDeadLetter(ctx context.Context, id string) (WebhookDeliveryResult, error) {
	d.mu.Lock()
	idx := -1
	var target OutboundWebhook
	for i, entry := range d.dlq {
		if entry.Webhook.ID == id {
			idx = i
			target = entry.Webhook
			break
		}
	}
	if idx < 0 {
		d.mu.Unlock()
		return WebhookDeliveryResult{}, fmt.Errorf("rawhttp: dead-letter webhook %q not found", id)
	}
	// Remove prior entry before redelivering (Deliver re-adds to DLQ if it fails again)
	d.dlq = append(d.dlq[:idx], d.dlq[idx+1:]...)
	d.mu.Unlock()

	return d.Deliver(ctx, target), nil
}

// Start launches the explicit bounded background delivery worker pool.
func (d *WebhookDispatcher) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("rawhttp: WebhookDispatcher is closed")
	}
	if d.started {
		return nil
	}
	d.queue = make(chan OutboundWebhook, d.cfg.QueueSize)
	d.started = true
	for i := 0; i < d.cfg.Workers; i++ {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			for wh := range d.queue {
				_ = d.Deliver(ctx, wh)
			}
		}()
	}
	return nil
}

// Enqueue submits an OutboundWebhook to the bounded background queue with non-blocking backpressure.
func (d *WebhookDispatcher) Enqueue(wh OutboundWebhook) error {
	d.mu.Lock()
	if !d.started || d.closed {
		d.mu.Unlock()
		return errors.New("rawhttp: WebhookDispatcher is not running")
	}
	q := d.queue
	d.mu.Unlock()

	if strings.TrimSpace(wh.ID) == "" {
		wh.ID = GenerateWebhookID()
	}
	select {
	case q <- wh:
		return nil
	default:
		return errors.New("rawhttp: webhook queue full (backpressure)")
	}
}

// Shutdown drains all queued webhooks deterministically within ctx's deadline.
func (d *WebhookDispatcher) Shutdown(ctx context.Context) error {
	d.mu.Lock()
	if !d.started || d.closed {
		d.closed = true
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	close(d.queue)
	d.mu.Unlock()

	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()

	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
