package security

import (
	"bytes"
	"container/list"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type nonceEntry struct {
	key       string
	expiresAt time.Time
}

// NonceStore is a concurrency-safe, bounded-memory atomic single-use token store
// used for replay protection in webhooks, signed requests, and one-time challenges.
type NonceStore struct {
	mu         sync.Mutex
	items      map[string]*list.Element
	order      *list.List
	maxEntries int
	nowFunc    func() time.Time
}

// NewNonceStore creates a NonceStore with a strict upper bound on stored nonces.
func NewNonceStore(maxEntries int) *NonceStore {
	if maxEntries <= 0 {
		maxEntries = 32768
	}
	return &NonceStore{
		items:      make(map[string]*list.Element),
		order:      list.New(),
		maxEntries: maxEntries,
		nowFunc:    time.Now,
	}
}

// ConsumeOnce atomically records nonce for ttl if it is not currently active.
// It returns true on first use, and false if nonce was already consumed within its TTL.
func (s *NonceStore) ConsumeOnce(nonce string, ttl time.Duration) bool {
	if nonce == "" || ttl <= 0 {
		return false
	}
	now := s.nowFunc()
	s.mu.Lock()
	defer s.mu.Unlock()

	if elem, exists := s.items[nonce]; exists {
		entry := elem.Value.(*nonceEntry)
		if now.Before(entry.expiresAt) {
			return false
		}
		s.order.Remove(elem)
		delete(s.items, nonce)
	}

	// Opportunistically purge expired entries from the oldest end of the queue.
	for s.order.Len() > 0 {
		back := s.order.Back()
		entry := back.Value.(*nonceEntry)
		if now.After(entry.expiresAt) {
			s.order.Remove(back)
			delete(s.items, entry.key)
		} else {
			break
		}
	}

	// Enforce strict capacity ceiling in O(1).
	if s.order.Len() >= s.maxEntries {
		back := s.order.Back()
		if back != nil {
			evicted := s.order.Remove(back).(*nonceEntry)
			delete(s.items, evicted.key)
		}
	}

	entry := &nonceEntry{
		key:       nonce,
		expiresAt: now.Add(ttl),
	}
	elem := s.order.PushFront(entry)
	s.items[nonce] = elem
	return true
}

// Len returns the current number of tracked nonces.
func (s *NonceStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.order.Len()
}

// WebhookSigner generates timestamped HMAC-SHA256 webhook signatures.
type WebhookSigner struct {
	secret []byte
}

// NewWebhookSigner creates a WebhookSigner. Secrets shorter than 16 bytes are rejected.
func NewWebhookSigner(secret []byte) (*WebhookSigner, error) {
	if len(secret) < 16 {
		return nil, fmt.Errorf("%w: webhook secret must be at least 16 bytes", ErrInvalidConfiguration)
	}
	cp := make([]byte, len(secret))
	copy(cp, secret)
	return &WebhookSigner{secret: cp}, nil
}

// SignPayload produces a signature header value of the form "t=<unix>,v1=<hex>".
func (s *WebhookSigner) SignPayload(ts time.Time, payload []byte) string {
	return s.SignPayloadWithID("", ts, payload)
}

// SignPayloadWithID produces a signature header value including an optional delivery ID:
// "id=<id>,t=<unix>,v1=<hex>" (or "t=<unix>,v1=<hex>" when id is empty).
func (s *WebhookSigner) SignPayloadWithID(id string, ts time.Time, payload []byte) string {
	unixStr := strconv.FormatInt(ts.Unix(), 10)
	mac := computeWebhookMAC(s.secret, id, unixStr, payload)
	sigHex := hex.EncodeToString(mac)
	if id != "" {
		return fmt.Sprintf("id=%s,t=%s,v1=%s", id, unixStr, sigHex)
	}
	return fmt.Sprintf("t=%s,v1=%s", unixStr, sigHex)
}

func computeWebhookMAC(secret []byte, id, unixStr string, payload []byte) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte("rawgo.webhook.v1:"))
	if id != "" {
		h.Write([]byte(id))
		h.Write([]byte("."))
	}
	h.Write([]byte(unixStr))
	h.Write([]byte("."))
	h.Write(payload)
	return h.Sum(nil)
}

// WebhookVerifierOptions configures webhook signature verification, key rotation, and replay defense.
type WebhookVerifierOptions struct {
	Secrets         [][]byte
	Tolerance       time.Duration
	MaxBodyBytes    int64
	SignatureHeader string
	NonceStore      *NonceStore
	Now             func() time.Time
	Auditor         *SecurityAuditor
}

// WebhookVerifier validates incoming webhook signatures across active and rotated secrets.
type WebhookVerifier struct {
	secrets         [][]byte
	tolerance       time.Duration
	maxBodyBytes    int64
	signatureHeader string
	nonceStore      *NonceStore
	nowFunc         func() time.Time
	auditor         *SecurityAuditor
}

// NewWebhookVerifier constructs a WebhookVerifier with key rotation and replay protection.
func NewWebhookVerifier(opts WebhookVerifierOptions) (*WebhookVerifier, error) {
	if len(opts.Secrets) == 0 {
		return nil, fmt.Errorf("%w: at least one webhook secret is required", ErrInvalidConfiguration)
	}
	copied := make([][]byte, 0, len(opts.Secrets))
	for i, sec := range opts.Secrets {
		if len(sec) < 16 {
			return nil, fmt.Errorf("%w: webhook secret at index %d must be at least 16 bytes", ErrInvalidConfiguration, i)
		}
		cp := make([]byte, len(sec))
		copy(cp, sec)
		copied = append(copied, cp)
	}
	if opts.Tolerance <= 0 {
		opts.Tolerance = 5 * time.Minute
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 1 << 20 // 1 MiB default
	}
	if opts.SignatureHeader == "" {
		opts.SignatureHeader = "X-Webhook-Signature"
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &WebhookVerifier{
		secrets:         copied,
		tolerance:       opts.Tolerance,
		maxBodyBytes:    opts.MaxBodyBytes,
		signatureHeader: opts.SignatureHeader,
		nonceStore:      opts.NonceStore,
		nowFunc:         nowFn,
		auditor:         opts.Auditor,
	}, nil
}

// VerifyHeaderAndPayload validates a signature header string against payload bytes.
func (v *WebhookVerifier) VerifyHeaderAndPayload(headerVal string, payload []byte) error {
	headerVal = strings.TrimSpace(headerVal)
	if headerVal == "" {
		return ErrWebhookSignatureFailed
	}

	var idStr, tsStr string
	var v1Sigs [][]byte

	parts := strings.Split(headerVal, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		k, val, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		val = strings.TrimSpace(val)
		switch k {
		case "id":
			idStr = val
		case "t":
			tsStr = val
		case "v1":
			decoded, err := hex.DecodeString(val)
			if err == nil && len(decoded) == sha256.Size {
				v1Sigs = append(v1Sigs, decoded)
			}
		}
	}

	if tsStr == "" || len(v1Sigs) == 0 {
		return ErrWebhookSignatureFailed
	}

	unixSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ErrWebhookSignatureFailed
	}

	now := v.nowFunc()
	ts := time.Unix(unixSec, 0)
	skew := now.Sub(ts)
	if skew < 0 {
		skew = -skew
	}
	if skew > v.tolerance {
		return ErrWebhookTimestampSkew
	}

	matched := false
	var matchedSigHex string
	for _, secret := range v.secrets {
		expected := computeWebhookMAC(secret, idStr, tsStr, payload)
		for _, candidate := range v1Sigs {
			if subtle.ConstantTimeCompare(expected, candidate) == 1 {
				matched = true
				matchedSigHex = hex.EncodeToString(candidate)
				break
			}
		}
		if matched {
			break
		}
	}

	if !matched {
		return ErrWebhookSignatureFailed
	}

	if v.nonceStore != nil {
		replayKey := "wh:" + idStr + ":" + tsStr + ":" + matchedSigHex
		if !v.nonceStore.ConsumeOnce(replayKey, 2*v.tolerance) {
			return ErrNonceReplayed
		}
	}

	return nil
}

// VerifyRequest reads the bounded request body, verifies the webhook signature header,
// and restores r.Body so downstream handlers can read the verified payload.
func (v *WebhookVerifier) VerifyRequest(r *http.Request) ([]byte, error) {
	if r == nil {
		return nil, ErrWebhookSignatureFailed
	}
	headerVal := r.Header.Get(v.signatureHeader)
	var body []byte
	if r.Body != nil {
		limited := io.LimitReader(r.Body, v.maxBodyBytes+1)
		b, err := io.ReadAll(limited)
		if err != nil {
			return nil, err
		}
		if int64(len(b)) > v.maxBodyBytes {
			return nil, fmt.Errorf("%w: webhook payload exceeds %d bytes", ErrWebhookSignatureFailed, v.maxBodyBytes)
		}
		body = b
		r.Body = io.NopCloser(bytes.NewReader(body))
	}

	if err := v.VerifyHeaderAndPayload(headerVal, body); err != nil {
		if v.auditor != nil {
			v.auditor.Record(SecurityEvent{
				Category:      EventWebhookFailure,
				Control:       "webhook_verifier",
				Outcome:       OutcomeDeny,
				Mode:          ModeEnforce,
				Reason:        err.Error(),
				Method:        r.Method,
				Path:          r.URL.Path,
				TenantID:      TenantIDFromContext(r.Context()),
				CorrelationID: CorrelationIDFromContext(r.Context()),
			})
		}
		return nil, err
	}
	return body, nil
}

// SignedRequestOptions configures canonical service-to-service HTTP request signing and verification.
type SignedRequestOptions struct {
	Purpose      string
	Keys         map[string][]byte
	Tolerance    time.Duration
	MaxBodyBytes int64
	NonceStore   *NonceStore
	Now          func() time.Time
	Auditor      *SecurityAuditor
}

// SignedRequestAuth signs and verifies canonical HTTP requests with key IDs, timestamps,
// single-use nonces, and SHA-256 payload digests.
type SignedRequestAuth struct {
	purpose      string
	keys         map[string][]byte
	tolerance    time.Duration
	maxBodyBytes int64
	nonceStore   *NonceStore
	nowFunc      func() time.Time
	auditor      *SecurityAuditor
}

// NewSignedRequestAuth creates a SignedRequestAuth instance.
func NewSignedRequestAuth(opts SignedRequestOptions) (*SignedRequestAuth, error) {
	if len(opts.Keys) == 0 {
		return nil, fmt.Errorf("%w: SignedRequestAuth requires at least one key in Keys", ErrInvalidConfiguration)
	}
	copiedKeys := make(map[string][]byte, len(opts.Keys))
	for k, sec := range opts.Keys {
		k = strings.TrimSpace(k)
		if k == "" || len(sec) < 16 {
			return nil, fmt.Errorf("%w: key %q must be non-empty with at least 16 secret bytes", ErrInvalidConfiguration, k)
		}
		cp := make([]byte, len(sec))
		copy(cp, sec)
		copiedKeys[k] = cp
	}
	if opts.Purpose == "" {
		opts.Purpose = "rawgo.signed-http.v1"
	}
	if opts.Tolerance <= 0 {
		opts.Tolerance = 5 * time.Minute
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 4 << 20 // 4 MiB default
	}
	ns := opts.NonceStore
	if ns == nil {
		ns = NewNonceStore(16384)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &SignedRequestAuth{
		purpose:      opts.Purpose,
		keys:         copiedKeys,
		tolerance:    opts.Tolerance,
		maxBodyBytes: opts.MaxBodyBytes,
		nonceStore:   ns,
		nowFunc:      nowFn,
		auditor:      opts.Auditor,
	}, nil
}

// SignRequest attaches X-Signature-Key-Id, X-Signature-Timestamp, X-Signature-Nonce,
// and X-Signature headers to an outbound http.Request.
func (s *SignedRequestAuth) SignRequest(r *http.Request, keyID string) error {
	secret, ok := s.keys[keyID]
	if !ok {
		return fmt.Errorf("%w: unknown signing key ID %q", ErrInvalidConfiguration, keyID)
	}

	var bodyBytes []byte
	if r.Body != nil {
		b, err := io.ReadAll(io.LimitReader(r.Body, s.maxBodyBytes+1))
		if err != nil {
			return err
		}
		if int64(len(b)) > s.maxBodyBytes {
			return fmt.Errorf("%w: request body exceeds %d bytes", ErrSignedRequestInvalid, s.maxBodyBytes)
		}
		bodyBytes = b
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}

	nonceBytes := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, nonceBytes); err != nil {
		return err
	}
	nonce := hex.EncodeToString(nonceBytes)
	tsStr := strconv.FormatInt(s.nowFunc().Unix(), 10)

	mac := s.computeRequestMAC(secret, r.Method, r.URL.Path, r.URL.RawQuery, tsStr, nonce, bodyBytes)
	r.Header.Set("X-Signature-Key-Id", keyID)
	r.Header.Set("X-Signature-Timestamp", tsStr)
	r.Header.Set("X-Signature-Nonce", nonce)
	r.Header.Set("X-Signature", "v1="+hex.EncodeToString(mac))
	return nil
}

func (s *SignedRequestAuth) computeRequestMAC(secret []byte, method, path, rawQuery, tsStr, nonce string, body []byte) []byte {
	bodySum := sha256.Sum256(body)
	bodyHex := hex.EncodeToString(bodySum[:])
	if path == "" {
		path = "/"
	}
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(s.purpose))
	h.Write([]byte("\n"))
	h.Write([]byte(strings.ToUpper(method)))
	h.Write([]byte("\n"))
	h.Write([]byte(path))
	h.Write([]byte("\n"))
	h.Write([]byte(rawQuery))
	h.Write([]byte("\n"))
	h.Write([]byte(tsStr))
	h.Write([]byte("\n"))
	h.Write([]byte(nonce))
	h.Write([]byte("\n"))
	h.Write([]byte(bodyHex))
	return h.Sum(nil)
}

// VerifyRequest authenticates an inbound signed HTTP request and returns the verified keyID.
func (s *SignedRequestAuth) VerifyRequest(r *http.Request) (string, error) {
	if r == nil || r.URL == nil {
		return "", ErrSignedRequestInvalid
	}
	keyID := strings.TrimSpace(r.Header.Get("X-Signature-Key-Id"))
	tsStr := strings.TrimSpace(r.Header.Get("X-Signature-Timestamp"))
	nonce := strings.TrimSpace(r.Header.Get("X-Signature-Nonce"))
	sigHeader := strings.TrimSpace(r.Header.Get("X-Signature"))

	if keyID == "" || tsStr == "" || len(nonce) < 16 || !strings.HasPrefix(sigHeader, "v1=") {
		s.recordFailure(r, "missing_or_malformed_signature_headers")
		return "", ErrSignedRequestInvalid
	}

	secret, ok := s.keys[keyID]
	if !ok {
		s.recordFailure(r, "unknown_signature_key_id")
		return "", ErrSignedRequestInvalid
	}

	unixSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		s.recordFailure(r, "invalid_signature_timestamp")
		return "", ErrSignedRequestInvalid
	}

	now := s.nowFunc()
	skew := now.Sub(time.Unix(unixSec, 0))
	if skew < 0 {
		skew = -skew
	}
	if skew > s.tolerance {
		s.recordFailure(r, "signature_timestamp_out_of_tolerance")
		return "", ErrSignedRequestInvalid
	}

	providedMAC, err := hex.DecodeString(strings.TrimPrefix(sigHeader, "v1="))
	if err != nil || len(providedMAC) != sha256.Size {
		s.recordFailure(r, "invalid_signature_hex")
		return "", ErrSignedRequestInvalid
	}

	var bodyBytes []byte
	if r.Body != nil {
		b, err := io.ReadAll(io.LimitReader(r.Body, s.maxBodyBytes+1))
		if err != nil {
			return "", ErrSignedRequestInvalid
		}
		if int64(len(b)) > s.maxBodyBytes {
			s.recordFailure(r, "signed_request_body_too_large")
			return "", ErrSignedRequestInvalid
		}
		bodyBytes = b
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}

	expectedMAC := s.computeRequestMAC(secret, r.Method, r.URL.Path, r.URL.RawQuery, tsStr, nonce, bodyBytes)
	if subtle.ConstantTimeCompare(expectedMAC, providedMAC) != 1 {
		s.recordFailure(r, "signature_mismatch")
		return "", ErrSignedRequestInvalid
	}

	if !s.nonceStore.ConsumeOnce("sreq:"+keyID+":"+nonce, 2*s.tolerance) {
		s.recordFailure(r, "signature_nonce_replayed")
		return "", ErrNonceReplayed
	}

	return keyID, nil
}

func (s *SignedRequestAuth) recordFailure(r *http.Request, reason string) {
	if s.auditor == nil || r == nil {
		return
	}
	path := ""
	if r.URL != nil {
		path = r.URL.Path
	}
	s.auditor.Record(SecurityEvent{
		Category:      EventSignedReqFailure,
		Control:       "signed_request_auth",
		Outcome:       OutcomeDeny,
		Mode:          ModeEnforce,
		Reason:        reason,
		Method:        r.Method,
		Path:          path,
		TenantID:      TenantIDFromContext(r.Context()),
		CorrelationID: CorrelationIDFromContext(r.Context()),
	})
}

// Middleware requires every request to carry a valid SignedRequestAuth signature.
func (s *SignedRequestAuth) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := s.VerifyRequest(r); err != nil {
				http.Error(w, "invalid or expired request signature", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
