package live

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrMissingSecret       = errors.New("live/security: secret key (>= 16 bytes) is required")
	ErrInvalidSnapshot     = errors.New("live/security: malformed or tampered component snapshot")
	ErrExpiredSnapshot     = errors.New("live/security: component snapshot has expired")
	ErrSnapshotMismatch    = errors.New("live/security: component snapshot principal mismatch")
	ErrCSRFRejected        = errors.New("live/security: missing or invalid CSRF token")
	ErrOriginRejected      = errors.New("live/security: request origin rejected")
	ErrUnauthorizedAction  = errors.New("live/security: action not authorized")
	ErrUnauthorizedRoom    = errors.New("live/security: room subscription not authorized")
	ErrRateLimited         = errors.New("live/security: action rate limit exceeded")
	ErrPayloadTooLarge     = errors.New("live/security: payload exceeds configured limit")
	ErrRevisionConflict    = errors.New("live/security: concurrent state revision conflict")
	ErrInsecureWebSocket   = errors.New("live/security: secure WebSocket (wss://) required in production")
	ErrSessionExpired      = errors.New("live/security: session expired or revoked")
)

// ConflictError represents an optimistic concurrency or revision conflict with a client-safe message.
type ConflictError struct {
	Message        string
	ClientRevision uint64
	ServerRevision uint64
}

func (e *ConflictError) Error() string {
	if e == nil || e.Message == "" {
		return ErrRevisionConflict.Error()
	}
	return e.Message
}

func (e *ConflictError) Unwrap() error {
	return ErrRevisionConflict
}

func (e *ConflictError) PublicMessage() string {
	if e == nil || e.Message == "" {
		return "Component was updated concurrently; latest state has been synchronized."
	}
	return e.Message
}

// NewConflictError constructs a ConflictError that unwraps to ErrRevisionConflict.
func NewConflictError(msg string, clientRev, serverRev uint64) error {
	return &ConflictError{
		Message:        msg,
		ClientRevision: clientRev,
		ServerRevision: serverRev,
	}
}

// PublicError marks an error whose message is safe to display to end users.
// Errors that do not implement PublicError (and are not ValidationError) have their
// details redacted from client envelopes and logged server-side via OnError.
type PublicError interface {
	error
	PublicMessage() string
}

type publicErr struct {
	msg string
}

func (e publicErr) Error() string         { return e.msg }
func (e publicErr) PublicMessage() string { return e.msg }

// NewPublicError wraps a user-facing error message safe for client display.
func NewPublicError(msg string) error {
	return publicErr{msg: msg}
}

// SanitizeError returns a client-safe error string and a machine code without leaking internals.
func SanitizeError(err error) (code string, safeMsg string) {
	if err == nil {
		return "", ""
	}
	var confErr *ConflictError
	if errors.As(err, &confErr) {
		return "revision_conflict", confErr.PublicMessage()
	}
	if errors.Is(err, ErrRevisionConflict) {
		return "revision_conflict", "Component was updated concurrently; latest state has been synchronized."
	}
	if errors.Is(err, ErrSessionExpired) {
		return "session_expired", "Session expired or revoked. Please sign in again."
	}
	if errors.Is(err, ErrInsecureWebSocket) {
		return "insecure_websocket", "Secure WebSocket (wss://) connection is required in production."
	}
	var pub PublicError
	if errors.As(err, &pub) {
		return "application_error", pub.PublicMessage()
	}
	var valErr *ValidationError
	if errors.As(err, &valErr) {
		return "validation_failed", valErr.Message
	}
	switch {
	case errors.Is(err, ErrInvalidSnapshot):
		return "invalid_snapshot", "Component state signature could not be verified. Please reload the page."
	case errors.Is(err, ErrExpiredSnapshot):
		return "expired_snapshot", "Component session expired. Please reload the page."
	case errors.Is(err, ErrSnapshotMismatch):
		return "session_mismatch", "Component session belongs to a different security context."
	case errors.Is(err, ErrCSRFRejected):
		return "csrf_rejected", "Security token verification failed. Please reload and try again."
	case errors.Is(err, ErrOriginRejected):
		return "origin_rejected", "Cross-origin request rejected."
	case errors.Is(err, ErrUnauthorizedAction):
		return "forbidden_action", "You do not have permission to perform this action."
	case errors.Is(err, ErrUnauthorizedRoom):
		return "forbidden_room", "You do not have permission to subscribe to this channel."
	case errors.Is(err, ErrRateLimited):
		return "rate_limited", "Too many actions submitted. Please wait a moment."
	case errors.Is(err, ErrPayloadTooLarge):
		return "payload_too_large", "Submitted input exceeds the maximum allowed size."
	default:
		return "internal_error", "Action could not be completed."
	}
}

// Principal identifies the caller's session, user, and tenant boundaries.
type Principal struct {
	SessionID string            `json:"sessionId,omitempty"`
	UserID    string            `json:"userId,omitempty"`
	TenantID  string            `json:"tenantId,omitempty"`
	Roles     []string          `json:"roles,omitempty"`
	Meta      map[string]string `json:"meta,omitempty"`
}

type principalCtxKey struct{}

// WithPrincipal attaches a Principal to ctx.
func WithPrincipal(ctx interface{ Value(any) any }, _ Principal) {
	// Helper signature kept clean via context.WithValue in hub.go; see ContextWithPrincipal.
}

// SnapshotInner holds the state fields sealed inside a SnapshotPayload.
type SnapshotInner struct {
	State    map[string]any    `json:"state,omitempty"`
	Props    map[string]any    `json:"props,omitempty"`
	Children map[string]string `json:"children,omitempty"`
}

// SnapshotPayload represents the canonical signed (and optionally AES-256-GCM encrypted)
// server state envelope sent to the browser for stateless/recoverable hydration.
type SnapshotPayload struct {
	Version    int               `json:"v"`
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Revision   uint64            `json:"rev"`
	SessionID  string            `json:"sid,omitempty"`
	UserID     string            `json:"uid,omitempty"`
	TenantID   string            `json:"tid,omitempty"`
	IssuedAt   int64             `json:"iat"`
	ExpiresAt  int64             `json:"exp"`
	Encrypted  bool              `json:"enc,omitempty"`
	Ciphertext string            `json:"ct,omitempty"`
	State      map[string]any    `json:"state,omitempty"`
	Props      map[string]any    `json:"props,omitempty"`
	Children   map[string]string `json:"children,omitempty"`
}

// SnapshotCodec signs, verifies, and optionally encrypts component state snapshots.
type SnapshotCodec struct {
	Secret          []byte
	PreviousSecrets [][]byte
	MaxAge          time.Duration
	Encrypt         bool
	BindSession     bool
	BindUser        bool
	Now             func() time.Time
}

func (c *SnapshotCodec) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func deriveSubkey(secret []byte, purpose string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("rawgo-live/v1/" + purpose))
	return mac.Sum(nil) // 32 bytes for AES-256 or HMAC-SHA256
}

func snapshotAAD(id, name, sid, uid, tid string, iat, exp int64, rev uint64) []byte {
	return []byte(fmt.Sprintf("v1|%s|%s|%s|%s|%s|%d|%d|%d", id, name, sid, uid, tid, iat, exp, rev))
}

// Seal encodes, optionally encrypts with AES-256-GCM, and signs a SnapshotPayload.
func (c *SnapshotCodec) Seal(snap SnapshotPayload, p Principal) (string, error) {
	if c == nil || len(c.Secret) < 16 {
		return "", ErrMissingSecret
	}
	now := c.now()
	maxAge := c.MaxAge
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}

	snap.Version = 1
	snap.IssuedAt = now.UnixMilli()
	snap.ExpiresAt = now.Add(maxAge).UnixMilli()
	if c.BindSession {
		snap.SessionID = p.SessionID
	}
	if c.BindUser {
		snap.UserID = p.UserID
		snap.TenantID = p.TenantID
	}

	if c.Encrypt {
		innerBytes, err := json.Marshal(SnapshotInner{
			State:    snap.State,
			Props:    snap.Props,
			Children: snap.Children,
		})
		if err != nil {
			return "", err
		}
		encKey := deriveSubkey(c.Secret, "snapshot-aead")
		block, err := aes.NewCipher(encKey)
		if err != nil {
			return "", err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return "", err
		}
		nonce := make([]byte, gcm.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return "", err
		}
		aad := snapshotAAD(snap.ID, snap.Name, snap.SessionID, snap.UserID, snap.TenantID, snap.IssuedAt, snap.ExpiresAt, snap.Revision)
		sealed := gcm.Seal(nonce, nonce, innerBytes, aad)
		snap.Encrypted = true
		snap.Ciphertext = base64.RawURLEncoding.EncodeToString(sealed)
		snap.State = nil
		snap.Props = nil
		snap.Children = nil
	}

	raw, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	sig := computeSnapshotMAC(c.Secret, payloadB64)
	return payloadB64 + "." + sig, nil
}

// Open verifies the constant-time HMAC signature (supporting key rotation), checks
// TTL expiration and session/user/tenant isolation, and decrypts state when encrypted.
func (c *SnapshotCodec) Open(token string, current Principal) (SnapshotPayload, error) {
	var zero SnapshotPayload
	if c == nil || len(c.Secret) < 16 {
		return zero, ErrMissingSecret
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return zero, ErrInvalidSnapshot
	}
	payloadB64, sigHex := parts[0], parts[1]

	matchedSecret := c.verifyAnySecret(payloadB64, sigHex)
	if len(matchedSecret) == 0 {
		return zero, ErrInvalidSnapshot
	}

	raw, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return zero, ErrInvalidSnapshot
	}

	var snap SnapshotPayload
	if err := json.Unmarshal(raw, &snap); err != nil {
		return zero, ErrInvalidSnapshot
	}
	if snap.Version != 1 || snap.ID == "" || snap.Name == "" {
		return zero, ErrInvalidSnapshot
	}

	nowMs := c.now().UnixMilli()
	if snap.ExpiresAt > 0 && nowMs > snap.ExpiresAt {
		return zero, ErrExpiredSnapshot
	}

	if c.BindSession && snap.SessionID != "" && snap.SessionID != current.SessionID {
		return zero, ErrSnapshotMismatch
	}
	if c.BindUser {
		if snap.UserID != current.UserID || snap.TenantID != current.TenantID {
			return zero, ErrSnapshotMismatch
		}
	}

	if snap.Encrypted {
		ct, err := base64.RawURLEncoding.DecodeString(snap.Ciphertext)
		if err != nil {
			return zero, ErrInvalidSnapshot
		}
		encKey := deriveSubkey(matchedSecret, "snapshot-aead")
		block, err := aes.NewCipher(encKey)
		if err != nil {
			return zero, ErrInvalidSnapshot
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return zero, ErrInvalidSnapshot
		}
		if len(ct) < gcm.NonceSize() {
			return zero, ErrInvalidSnapshot
		}
		nonce := ct[:gcm.NonceSize()]
		aad := snapshotAAD(snap.ID, snap.Name, snap.SessionID, snap.UserID, snap.TenantID, snap.IssuedAt, snap.ExpiresAt, snap.Revision)
		plain, err := gcm.Open(nil, nonce, ct[gcm.NonceSize():], aad)
		if err != nil {
			return zero, ErrInvalidSnapshot
		}
		var inner SnapshotInner
		if err := json.Unmarshal(plain, &inner); err != nil {
			return zero, ErrInvalidSnapshot
		}
		snap.State = inner.State
		snap.Props = inner.Props
		snap.Children = inner.Children
		snap.Ciphertext = ""
	}
	return snap, nil
}

func (c *SnapshotCodec) verifyAnySecret(payloadB64, sigHex string) []byte {
	expected := computeSnapshotMAC(c.Secret, payloadB64)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(sigHex)) == 1 {
		return c.Secret
	}
	for _, prev := range c.PreviousSecrets {
		if len(prev) >= 16 {
			cand := computeSnapshotMAC(prev, payloadB64)
			if subtle.ConstantTimeCompare([]byte(cand), []byte(sigHex)) == 1 {
				return prev
			}
		}
	}
	return nil
}

func computeSnapshotMAC(secret []byte, payloadB64 string) string {
	key := deriveSubkey(secret, "snapshot-hmac")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payloadB64))
	return hex.EncodeToString(mac.Sum(nil))
}

// GenerateCSRF produces a session-bound, timestamped HMAC-SHA256 CSRF token.
func GenerateCSRF(secret []byte, sessionID string, now time.Time) string {
	var nonce [12]byte
	_, _ = rand.Read(nonce[:])
	nonceHex := hex.EncodeToString(nonce[:])
	ts := strconv.FormatInt(now.Unix(), 10)
	msg := sessionID + "|" + ts + "|" + nonceHex
	key := deriveSubkey(secret, "csrf-hmac")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	sig := hex.EncodeToString(mac.Sum(nil))
	return ts + "." + nonceHex + "." + sig
}

// VerifyCSRF validates a token created by GenerateCSRF across active and rotated secrets.
func VerifyCSRF(secret []byte, prev [][]byte, sessionID, token string, maxAge time.Duration, now time.Time) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	tsSec, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return false
	}
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}
	age := now.Sub(time.Unix(tsSec, 0))
	if age < -5*time.Minute || age > maxAge {
		return false
	}
	msg := sessionID + "|" + parts[0] + "|" + parts[1]
	check := func(sec []byte) bool {
		if len(sec) < 16 {
			return false
		}
		key := deriveSubkey(sec, "csrf-hmac")
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(msg))
		want := hex.EncodeToString(mac.Sum(nil))
		return subtle.ConstantTimeCompare([]byte(want), []byte(parts[2])) == 1
	}
	if check(secret) {
		return true
	}
	for _, p := range prev {
		if check(p) {
			return true
		}
	}
	return false
}

// ValidateOrigin checks the Origin header against r.Host (same-origin default) or allowedOrigins.
func ValidateOrigin(r *http.Request, allowedOrigins []string) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// Standard non-CORS navigations or non-browser Go clients may omit Origin;
		// check Sec-Fetch-Site if supplied by modern browsers.
		fetchSite := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))
		if fetchSite != "" && fetchSite != "same-origin" && fetchSite != "none" {
			return false
		}
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if len(allowedOrigins) == 0 {
		return strings.EqualFold(u.Host, r.Host)
	}
	for _, allowed := range allowedOrigins {
		allowed = strings.TrimSpace(allowed)
		if allowed == "*" {
			return true
		}
		if strings.EqualFold(allowed, origin) || strings.EqualFold(allowed, u.Host) {
			return true
		}
	}
	return false
}

// RateLimiter implements a concurrency-safe per-key token bucket limiter.
type RateLimiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*tokenBucket
}

type tokenBucket struct {
	tokens   float64
	lastTime time.Time
}

// NewRateLimiter creates a token-bucket limiter allowing ratePerSec sustained with burst capacity.
func NewRateLimiter(ratePerSec float64, burst int) *RateLimiter {
	if ratePerSec <= 0 {
		ratePerSec = 30
	}
	if burst <= 0 {
		burst = 60
	}
	return &RateLimiter{
		rate:    ratePerSec,
		burst:   float64(burst),
		buckets: make(map[string]*tokenBucket),
	}
}

// Allow consumes 1 token for key if available, otherwise returns false and the wait duration.
func (rl *RateLimiter) Allow(key string, now time.Time) (bool, time.Duration) {
	if rl == nil {
		return true, 0
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.buckets[key]
	if !ok {
		rl.buckets[key] = &tokenBucket{
			tokens:   rl.burst - 1,
			lastTime: now,
		}
		return true, 0
	}
	elapsed := now.Sub(b.lastTime).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * rl.rate
		if b.tokens > rl.burst {
			b.tokens = rl.burst
		}
		b.lastTime = now
	}
	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}
	deficit := 1.0 - b.tokens
	wait := time.Duration((deficit / rl.rate) * float64(time.Second))
	return false, wait
}

// Sweep removes buckets idle longer than maxIdle.
func (rl *RateLimiter) Sweep(now time.Time, maxIdle time.Duration) int {
	if rl == nil {
		return 0
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	removed := 0
	for k, b := range rl.buckets {
		if now.Sub(b.lastTime) > maxIdle {
			delete(rl.buckets, k)
			removed++
		}
	}
	return removed
}

// ActionOutcome records the committed result of a replay-safe action so that retries
// across socket reconnects or server restarts return a deterministic outcome without
// re-executing side effects.
type ActionOutcome struct {
	ActionID    string    `json:"actionId"`
	ScopeKey    string    `json:"scopeKey,omitempty"`
	SessionID   string    `json:"sessionId,omitempty"`
	UserID      string    `json:"userId,omitempty"`
	TenantID    string    `json:"tenantId,omitempty"`
	ComponentID string    `json:"componentId"`
	Component   string    `json:"component"`
	Action      string    `json:"action"`
	Revision    uint64    `json:"revision"`
	Sequence    uint64    `json:"sequence,omitempty"`
	Snapshot    string    `json:"snapshot,omitempty"`
	HTML        string    `json:"html,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

// ActionRecordStore is an optional durable store for persisting ActionOutcome records
// across server restarts (or commits inside the same transaction as domain mutations).
type ActionRecordStore interface {
	LookupActionOutcome(ctx context.Context, scopeKey, actionID string) (*ActionOutcome, bool, error)
	SaveActionOutcome(ctx context.Context, scopeKey string, outcome ActionOutcome, ttl time.Duration) error
}

// ActionCommitInfo carries the active action deduplication identity in context.Context
// so domain actions can commit their business mutation and deduplication record atomically.
type ActionCommitInfo struct {
	ActionID    string
	ScopeKey    string
	ComponentID string
	Component   string
	Action      string
	Revision    uint64
	Principal   Principal
}

type actionCommitKey struct{}

// ContextWithActionCommitInfo attaches ActionCommitInfo to ctx.
func ContextWithActionCommitInfo(ctx context.Context, info ActionCommitInfo) context.Context {
	return context.WithValue(ctx, actionCommitKey{}, info)
}

// ActionCommitInfoFromContext retrieves ActionCommitInfo from ctx if present.
func ActionCommitInfoFromContext(ctx context.Context) (ActionCommitInfo, bool) {
	if ctx == nil {
		return ActionCommitInfo{}, false
	}
	info, ok := ctx.Value(actionCommitKey{}).(ActionCommitInfo)
	return info, ok
}

// IdempotencyRing deduplicates retried action IDs within a session or component.
type IdempotencyRing struct {
	mu      sync.Mutex
	order   []string
	cursor  int
	seen    map[string]cachedActionAck
}

type cachedActionAck struct {
	revision uint64
	sequence uint64
	snapshot string
	html     string
	storedAt time.Time
}

// NewIdempotencyRing allocates a bounded ring buffer holding up to capacity action IDs.
func NewIdempotencyRing(capacity int) *IdempotencyRing {
	if capacity <= 0 {
		capacity = 256
	}
	return &IdempotencyRing{
		order: make([]string, capacity),
		seen:  make(map[string]cachedActionAck, capacity),
	}
}

func (r *IdempotencyRing) Lookup(key string) (cachedActionAck, bool) {
	return r.LookupWithTTL(key, time.Time{}, 0)
}

func (r *IdempotencyRing) LookupWithTTL(key string, now time.Time, ttl time.Duration) (cachedActionAck, bool) {
	if r == nil || key == "" {
		return cachedActionAck{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.seen[key]
	if !ok {
		return cachedActionAck{}, false
	}
	if ttl > 0 && !now.IsZero() && !v.storedAt.IsZero() && now.Sub(v.storedAt) > ttl {
		delete(r.seen, key)
		return cachedActionAck{}, false
	}
	return v, true
}

func (r *IdempotencyRing) Store(key string, ack cachedActionAck) {
	if r == nil || key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.seen[key]; exists {
		r.seen[key] = ack
		return
	}
	old := r.order[r.cursor]
	if old != "" {
		delete(r.seen, old)
	}
	r.order[r.cursor] = key
	r.cursor = (r.cursor + 1) % len(r.order)
	r.seen[key] = ack
}

// RevocationRegistry tracks revoked session IDs and user IDs so active sockets and subsequent
// requests for revoked identities are rejected immediately.
type RevocationRegistry struct {
	mu       sync.RWMutex
	sessions map[string]time.Time
	users    map[string]time.Time
}

func newRevocationRegistry() *RevocationRegistry {
	return &RevocationRegistry{
		sessions: make(map[string]time.Time),
		users:    make(map[string]time.Time),
	}
}

func (rr *RevocationRegistry) RevokeSession(sessionID string, now time.Time) {
	if rr == nil || sessionID == "" {
		return
	}
	rr.mu.Lock()
	rr.sessions[sessionID] = now
	rr.mu.Unlock()
}

func (rr *RevocationRegistry) RevokeUser(userID string, now time.Time) {
	if rr == nil || userID == "" {
		return
	}
	rr.mu.Lock()
	rr.users[userID] = now
	rr.mu.Unlock()
}

func (rr *RevocationRegistry) Clear(sessionID, userID string) {
	if rr == nil {
		return
	}
	rr.mu.Lock()
	if sessionID != "" {
		delete(rr.sessions, sessionID)
	}
	if userID != "" {
		delete(rr.users, userID)
	}
	rr.mu.Unlock()
}

func (rr *RevocationRegistry) IsRevoked(p Principal) bool {
	if rr == nil {
		return false
	}
	rr.mu.RLock()
	defer rr.mu.RUnlock()
	if p.SessionID != "" {
		if _, ok := rr.sessions[p.SessionID]; ok {
			return true
		}
	}
	if p.UserID != "" {
		if _, ok := rr.users[p.UserID]; ok {
			return true
		}
	}
	return false
}
