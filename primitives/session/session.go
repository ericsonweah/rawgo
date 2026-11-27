package session

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultMaxSessionBytes = 64 * 1024 // 64 KiB
	defaultMaxKeys         = 256
)

// FlashMessage is a one-time notification message stored in the session across a redirect.
type FlashMessage struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Data represents the persisted state of a session.
type Data struct {
	ID                string            `json:"id"`
	Version           uint64            `json:"version,omitempty"`
	UserID            string            `json:"user_id,omitempty"`
	UserSecurityEpoch uint64            `json:"user_security_epoch,omitempty"`
	Values            map[string]string `json:"values"`
	Flashes           []FlashMessage    `json:"flashes,omitempty"`
	FlashBag          map[string]string `json:"flash_bag,omitempty"`
	OldInput          map[string]string `json:"old_input,omitempty"`
	CSRFSecret        string            `json:"csrf_secret,omitempty"`
	ClientIP          string            `json:"client_ip,omitempty"`
	UserAgent         string            `json:"user_agent,omitempty"`
	DeviceName        string            `json:"device_name,omitempty"`
	DeviceMeta        DeviceMetadata    `json:"device_meta,omitempty"`
	AuthAt            time.Time         `json:"auth_at,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	LastActiveAt      time.Time         `json:"last_active_at"`
	ExpiresAt         time.Time         `json:"expires_at"`
	AbsoluteExpiresAt time.Time         `json:"absolute_expires_at,omitempty"`

	// Internal fields used for concurrency control and delta merging; never serialized.
	loadedVersion uint64
	allowCreate   bool
	policy        ConcurrencyPolicy
	base          *Data
}

// String returns a redacted summary of Data that never leaks raw session IDs or secrets.
func (d Data) String() string {
	prefix := d.ID
	if len(prefix) > 8 {
		prefix = prefix[:8] + "..."
	}
	return fmt.Sprintf("session.Data{ID:%q, Version:%d, UserID:%q, Keys:%d}", prefix, d.Version, d.UserID, len(d.Values))
}

// GoString prevents accidental credential leakage when formatting Data with %#v.
func (d Data) GoString() string {
	return d.String()
}

// DeviceSession summarizes an active user session for multi-device security dashboards.
type DeviceSession struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	ClientIP     string    `json:"client_ip"`
	UserAgent    string    `json:"user_agent"`
	DeviceName   string    `json:"device_name"`
	CreatedAt    time.Time `json:"created_at"`
	LastActiveAt time.Time `json:"last_active_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	Current      bool      `json:"current"`
}

// EventKind categorizes session lifecycle and security observability events.
type EventKind string

const (
	EventCreated             EventKind = "session.created"
	EventLoaded              EventKind = "session.loaded"
	EventRegenerated         EventKind = "session.regenerated"
	EventDestroyed           EventKind = "session.destroyed"
	EventExpired             EventKind = "session.expired"
	EventInvalidCookie       EventKind = "session.invalid_cookie"
	EventFingerprintRejected EventKind = "session.fingerprint_rejected"
	EventConflict            EventKind = "session.conflict"
	EventStoreError          EventKind = "session.store_error"
	EventCSRFRejected        EventKind = "session.csrf_rejected"
	EventEpochRevoked        EventKind = "session.epoch_revoked"
	EventAnomalyStepUp       EventKind = "session.anomaly_step_up"
	EventAnomalyRevoked      EventKind = "session.anomaly_revoked"
)

// Event represents an operational or security event emitted by a Manager.
// SessionIDPrefix contains at most the first 8 hex characters of the session ID
// so raw credentials are never exposed to logs or telemetry sinks.
type Event struct {
	Kind            EventKind
	SessionIDPrefix string
	UserID          string
	ClientIP        string
	Err             error
	At              time.Time
}

func redactIDPrefix(id string) string {
	if len(id) >= 8 {
		return id[:8]
	}
	return ""
}

// ============================================================================
// Session State, Compile-Time Generics, Typed Helpers, Flashes & CSRF
// ============================================================================

// Session represents the active request's session state.
type Session struct {
	mu                 sync.Mutex
	manager            *Manager
	data               *Data
	base               *Data
	dirty              bool
	destroyed          bool
	isNew              bool
	idRotated          bool
	epochStampedOnAuth bool
	lastErr            error
}

// String returns a redacted representation of Session safe for logging.
func (s *Session) String() string {
	if s == nil {
		return "session.Session{<nil>}"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		return "session.Session{<empty>}"
	}
	return fmt.Sprintf("session.Session{ID:%q, Version:%d, UserID:%q, Dirty:%t, IsNew:%t}",
		redactIDPrefix(s.data.ID)+"...", s.data.Version, s.data.UserID, s.dirty, s.isNew)
}

// GoString prevents `%#v` formatting from leaking raw session identifiers or secrets.
func (s *Session) GoString() string {
	return s.String()
}

func (s *Session) now() time.Time {
	if s.manager != nil {
		return s.manager.now()
	}
	return time.Now().UTC()
}

// ID returns the session ID.
func (s *Session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.ID
}

// Version returns the monotonic version of the session record.
func (s *Session) Version() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Version
}

// IsNew reports whether the session was newly initialized during the current request.
func (s *Session) IsNew() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isNew
}

// IsDirty reports whether the session has uncommitted changes.
func (s *Session) IsDirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dirty
}

// IsDestroyed reports whether the session has been destroyed during the current request.
func (s *Session) IsDestroyed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.destroyed
}

// LastError returns the most recent error encountered during session mutation or commit.
func (s *Session) LastError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// CreatedAt returns the UTC timestamp when the session was originally created.
func (s *Session) CreatedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.CreatedAt
}

// LastActiveAt returns the UTC timestamp when the session was last active.
func (s *Session) LastActiveAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.LastActiveAt
}

// ExpiresAt returns the current UTC expiration timestamp of the session.
func (s *Session) ExpiresAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.ExpiresAt
}

// AbsoluteExpiresAt returns the immutable UTC absolute lifetime ceiling of the session.
func (s *Session) AbsoluteExpiresAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.AbsoluteExpiresAt
}

// UserID returns the authenticated UserID bound to the session, or "".
func (s *Session) UserID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.UserID
}

// SetUserID binds a UserID to the session, stamps AuthAt and the user's current
// SecurityEpoch on newly authenticated sessions, and marks the session dirty.
func (s *Session) SetUserID(userID string) {
	s.mu.Lock()
	prevUser := s.data.UserID
	isNew := s.isNew
	mgr := s.manager
	s.data.UserID = userID
	if userID == "" {
		s.data.UserSecurityEpoch = 0
		s.epochStampedOnAuth = false
	} else {
		if s.data.AuthAt.IsZero() || prevUser != userID {
			s.data.AuthAt = s.now()
		}
		if prevUser != userID || isNew {
			s.epochStampedOnAuth = true
		}
	}
	s.dirty = true
	s.mu.Unlock()

	if userID != "" && (prevUser != userID || isNew) && mgr != nil {
		if ep, err := mgr.UserSecurityEpoch(context.Background(), userID); err == nil {
			s.mu.Lock()
			if s.data.UserID == userID && s.epochStampedOnAuth {
				s.data.UserSecurityEpoch = ep
			}
			s.mu.Unlock()
		}
	}
}

// Get retrieves a string value by key.
func (s *Session) Get(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Values[key]
}

// Lookup retrieves a string value by key and reports whether the key was present.
func (s *Session) Lookup(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data.Values[key]
	return v, ok
}

// Has reports whether key exists in the session values.
func (s *Session) Has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data.Values[key]
	return ok
}

// Len returns the number of keys currently stored in the session values.
func (s *Session) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data.Values)
}

// Keys returns all keys currently stored in the session in sorted order.
func (s *Session) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.data.Values))
	for k := range s.data.Values {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// All returns a defensive copy of all key/value pairs in the session.
func (s *Session) All() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.data.Values))
	for k, v := range s.data.Values {
		out[k] = v
	}
	return out
}

func (s *Session) checkBudgetLocked(newKey, newVal string) error {
	maxKeys := defaultMaxKeys
	maxBytes := defaultMaxSessionBytes
	if s.manager != nil {
		if s.manager.maxKeys > 0 {
			maxKeys = s.manager.maxKeys
		}
		if s.manager.maxSessionBytes > 0 {
			maxBytes = s.manager.maxSessionBytes
		}
	}
	_, exists := s.data.Values[newKey]
	if !exists && len(s.data.Values)+1 > maxKeys {
		return ErrSessionTooLarge
	}
	totalBytes := len(newKey) + len(newVal)
	for k, v := range s.data.Values {
		if k == newKey {
			continue
		}
		totalBytes += len(k) + len(v)
	}
	for _, f := range s.data.Flashes {
		totalBytes += len(f.Kind) + len(f.Message)
	}
	for k, v := range s.data.FlashBag {
		totalBytes += len(k) + len(v)
	}
	for k, v := range s.data.OldInput {
		totalBytes += len(k) + len(v)
	}
	if totalBytes > maxBytes {
		return ErrSessionTooLarge
	}
	return nil
}

// TrySet writes a key/value pair into the session after verifying MaxKeys and MaxSessionBytes limits.
func (s *Session) TrySet(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Values == nil {
		s.data.Values = make(map[string]string)
	}
	if err := s.checkBudgetLocked(key, value); err != nil {
		s.lastErr = err
		return err
	}
	s.data.Values[key] = value
	s.dirty = true
	return nil
}

// Set writes a key/value pair into the session. If the write exceeds configured
// MaxKeys or MaxSessionBytes limits, the mutation is rejected and recorded in LastError().
func (s *Session) Set(key, value string) {
	_ = s.TrySet(key, value)
}

// PutMap writes multiple key/value pairs into the session.
func (s *Session) PutMap(values map[string]string) {
	for k, v := range values {
		_ = s.TrySet(k, v)
	}
}

// Pull retrieves a string value by key and deletes it from the session in one atomic step.
func (s *Session) Pull(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	val, ok := s.data.Values[key]
	if ok {
		delete(s.data.Values, key)
		s.dirty = true
	}
	return val
}

// DeleteKey removes key from the session values.
func (s *Session) DeleteKey(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Values[key]; ok {
		delete(s.data.Values, key)
		s.dirty = true
	}
}

// Forget removes one or more keys from the session values.
func (s *Session) Forget(keys ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range keys {
		if _, ok := s.data.Values[k]; ok {
			delete(s.data.Values, k)
			s.dirty = true
		}
	}
}

// Clear removes all key/value pairs, flashes, and old input from the session while
// retaining the current session ID, UserID, and creation metadata.
func (s *Session) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Values = make(map[string]string)
	s.data.Flashes = nil
	s.data.FlashBag = nil
	s.data.OldInput = nil
	s.dirty = true
}

// GetInt retrieves an integer value by key, or returns def if missing/invalid.
func (s *Session) GetInt(key string, def int) int {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

// SetInt stores an integer value under key.
func (s *Session) SetInt(key string, val int) {
	s.Set(key, strconv.Itoa(val))
}

// GetInt64 retrieves an int64 value by key, or returns def if missing/invalid.
func (s *Session) GetInt64(key string, def int64) int64 {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return def
	}
	return n
}

// SetInt64 stores an int64 value under key.
func (s *Session) SetInt64(key string, val int64) {
	s.Set(key, strconv.FormatInt(val, 10))
}

// GetBool retrieves a boolean value by key, or returns def if missing/invalid.
func (s *Session) GetBool(key string, def bool) bool {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return def
	}
	return b
}

// SetBool stores a boolean value under key.
func (s *Session) SetBool(key string, val bool) {
	s.Set(key, strconv.FormatBool(val))
}

// GetFloat64 retrieves a float64 value by key, or returns def if missing/invalid.
func (s *Session) GetFloat64(key string, def float64) float64 {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return def
	}
	return f
}

// SetFloat64 stores a float64 value under key.
func (s *Session) SetFloat64(key string, val float64) {
	s.Set(key, strconv.FormatFloat(val, 'g', -1, 64))
}

// GetTime retrieves an RFC3339Nano time.Time value by key, or returns def if missing/invalid.
func (s *Session) GetTime(key string, def time.Time) time.Time {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return def
	}
	return t
}

// SetTime stores a time.Time value under key in UTC RFC3339Nano format.
func (s *Session) SetTime(key string, val time.Time) {
	s.Set(key, val.UTC().Format(time.RFC3339Nano))
}

// GetDuration retrieves a time.Duration value by key, or returns def if missing/invalid.
func (s *Session) GetDuration(key string, def time.Duration) time.Duration {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return def
	}
	return d
}

// SetDuration stores a time.Duration value under key.
func (s *Session) SetDuration(key string, val time.Duration) {
	s.Set(key, val.String())
}

// Increment atomically adds delta to an integer counter stored at key and returns the new value.
func (s *Session) Increment(key string, delta int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Values == nil {
		s.data.Values = make(map[string]string)
	}
	cur, _ := strconv.ParseInt(s.data.Values[key], 10, 64)
	next := cur + delta
	valStr := strconv.FormatInt(next, 10)
	if err := s.checkBudgetLocked(key, valStr); err != nil {
		s.lastErr = err
		return cur
	}
	s.data.Values[key] = valStr
	s.dirty = true
	return next
}

// Decrement atomically subtracts delta from an integer counter stored at key and returns the new value.
func (s *Session) Decrement(key string, delta int64) int64 {
	return s.Increment(key, -delta)
}

// GetTyped retrieves and JSON-decodes a strongly-typed value T from the session.
func GetTyped[T any](s *Session, key string) (T, bool) {
	var zero T
	if s == nil {
		return zero, false
	}
	raw, ok := s.Lookup(key)
	if !ok || raw == "" {
		return zero, false
	}
	var out T
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return zero, false
	}
	return out, true
}

// SetTyped JSON-encodes and stores a strongly-typed value T in the session.
func SetTyped[T any](s *Session, key string, val T) error {
	if s == nil {
		return errors.New("session: nil Session")
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnsupportedValue, err)
	}
	return s.TrySet(key, string(raw))
}

// PullTyped retrieves, JSON-decodes, and deletes a strongly-typed value T from the session in one atomic step.
func PullTyped[T any](s *Session, key string) (T, bool) {
	var zero T
	if s == nil {
		return zero, false
	}
	raw := s.Pull(key)
	if raw == "" {
		return zero, false
	}
	var out T
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return zero, false
	}
	return out, true
}

// RememberTyped returns the existing typed value at key or computes and stores it via fn.
func RememberTyped[T any](s *Session, key string, fn func() (T, error)) (T, error) {
	if existing, ok := GetTyped[T](s, key); ok {
		return existing, nil
	}
	val, err := fn()
	if err != nil {
		var zero T
		return zero, err
	}
	if err := SetTyped(s, key, val); err != nil {
		var zero T
		return zero, err
	}
	return val, nil
}

// AddFlash appends a one-time FlashMessage to the session.
func (s *Session) AddFlash(kind, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Flashes = append(s.data.Flashes, FlashMessage{Kind: kind, Message: message})
	s.dirty = true
}

// PeekFlashes returns a copy of queued flash messages without consuming them.
func (s *Session) PeekFlashes() []FlashMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.Flashes) == 0 {
		return nil
	}
	return slices.Clone(s.data.Flashes)
}

// PopFlashes returns and clears all queued flash messages.
func (s *Session) PopFlashes() []FlashMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.Flashes) == 0 {
		return nil
	}
	out := make([]FlashMessage, len(s.data.Flashes))
	copy(out, s.data.Flashes)
	s.data.Flashes = nil
	s.dirty = true
	return out
}

// FlashValue stores a named one-time flash key/value pair across the next redirect.
func (s *Session) FlashValue(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.FlashBag == nil {
		s.data.FlashBag = make(map[string]string)
	}
	s.data.FlashBag[key] = value
	s.dirty = true
}

// PeekFlashValue reads a named flash value without consuming it.
func (s *Session) PeekFlashValue(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.FlashBag) == 0 {
		return "", false
	}
	val, ok := s.data.FlashBag[key]
	return val, ok
}

// PopFlashValue retrieves and deletes a named one-time flash value by key.
func (s *Session) PopFlashValue(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.FlashBag) == 0 {
		return "", false
	}
	val, ok := s.data.FlashBag[key]
	if ok {
		delete(s.data.FlashBag, key)
		s.dirty = true
	}
	return val, ok
}

// FlashInput stores sanitized form input values across a redirect (PRG pattern).
func (s *Session) FlashInput(input map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.OldInput = make(map[string]string, len(input))
	for k, v := range input {
		s.data.OldInput[k] = v
	}
	s.dirty = true
}

// PeekOldInput returns a copy of flashed form input values without consuming them.
func (s *Session) PeekOldInput() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.OldInput) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.data.OldInput))
	for k, v := range s.data.OldInput {
		out[k] = v
	}
	return out
}

// Old returns a single flashed form input field without clearing the rest, or def if absent.
func (s *Session) Old(key, def string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.data.OldInput[key]; ok {
		return v
	}
	return def
}

// PopOldInput retrieves and clears flashed form input values.
func (s *Session) PopOldInput() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.OldInput) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.data.OldInput))
	for k, v := range s.data.OldInput {
		out[k] = v
	}
	s.data.OldInput = nil
	s.dirty = true
	return out
}

// CSRFToken generates a BREACH-resistant masked CSRF token bound to this session.
// If the session does not yet have a CSRFSecret, a 256-bit secret is generated and
// the session is marked dirty so its cookie is persisted.
func (s *Session) CSRFToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.CSRFSecret) != 64 {
		secret, err := generateSessionID()
		if err != nil {
			return ""
		}
		s.data.CSRFSecret = secret
		s.dirty = true
	}
	secretBytes, err := hex.DecodeString(s.data.CSRFSecret)
	if err != nil || len(secretBytes) != 32 {
		return ""
	}
	var mask [32]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return s.data.CSRFSecret
	}
	var token [64]byte
	copy(token[:32], mask[:])
	for i := 0; i < 32; i++ {
		token[32+i] = mask[i] ^ secretBytes[i]
	}
	return hex.EncodeToString(token[:])
}

// VerifyCSRFToken verifies a masked (128-hex-char) or raw (64-hex-char) CSRF token
// against the session's bound CSRFSecret in constant time.
func (s *Session) VerifyCSRFToken(candidate string) bool {
	s.mu.Lock()
	secretHex := s.data.CSRFSecret
	s.mu.Unlock()

	if len(secretHex) != 64 {
		return false
	}
	secretBytes, err := hex.DecodeString(secretHex)
	if err != nil || len(secretBytes) != 32 {
		return false
	}
	candBytes, err := hex.DecodeString(strings.TrimSpace(candidate))
	if err != nil {
		return false
	}
	if len(candBytes) == 64 {
		var unmasked [32]byte
		for i := 0; i < 32; i++ {
			unmasked[i] = candBytes[i] ^ candBytes[32+i]
		}
		return subtle.ConstantTimeCompare(unmasked[:], secretBytes) == 1
	}
	if len(candBytes) == 32 {
		return subtle.ConstantTimeCompare(candBytes, secretBytes) == 1
	}
	return false
}

// SetDeviceName sets a human-readable device label (e.g. "MacBook Pro · Chrome") on the session.
func (s *Session) SetDeviceName(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.DeviceName = strings.TrimSpace(name)
	s.dirty = true
}

// DeviceInfo returns the session's current DeviceSession metadata snapshot.
func (s *Session) DeviceInfo() DeviceSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return DeviceSession{
		ID:           s.data.ID,
		UserID:       s.data.UserID,
		ClientIP:     s.data.ClientIP,
		UserAgent:    s.data.UserAgent,
		DeviceName:   s.data.DeviceName,
		CreatedAt:    s.data.CreatedAt,
		LastActiveAt: s.data.LastActiveAt,
		ExpiresAt:    s.data.ExpiresAt,
		Current:      true,
	}
}

// MarkAuthenticatedNow stamps the current UTC time as the session's step-up authentication time.
func (s *Session) MarkAuthenticatedNow() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.AuthAt = s.now()
	s.dirty = true
}

// AuthTime returns the timestamp when primary/step-up authentication was last verified.
func (s *Session) AuthTime() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.AuthAt
}

// IsRecentlyAuthenticated reports whether the session was authenticated within maxAge.
func (s *Session) IsRecentlyAuthenticated(maxAge time.Duration) bool {
	s.mu.Lock()
	authAt := s.data.AuthAt
	s.mu.Unlock()
	if authAt.IsZero() || maxAge <= 0 {
		return false
	}
	return s.now().Sub(authAt) <= maxAge
}

// DestroyOtherSessions revokes all other active sessions belonging to the same UserID while keeping s alive.
func (s *Session) DestroyOtherSessions(ctx context.Context) (int, error) {
	s.mu.Lock()
	uid := s.data.UserID
	sid := s.data.ID
	mgr := s.manager
	s.mu.Unlock()
	if uid == "" || mgr == nil {
		return 0, nil
	}
	return mgr.DestroyOtherUserSessions(ctx, uid, sid)
}

// Migrate rotates the session ID while preserving session data and original CreatedAt /
// AbsoluteExpiresAt ceiling. When destroyOld is true, the previous session ID is deleted
// and tombstoned immediately in the backing Store.
func (s *Session) Migrate(ctx context.Context, destroyOld bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldID := s.data.ID
	if destroyOld && oldID != "" && !s.isNew && s.manager != nil && s.manager.store != nil {
		if err := s.manager.store.Delete(ctx, oldID); err != nil {
			s.lastErr = err
			return err
		}
	}
	newID, err := generateSessionID()
	if err != nil {
		s.lastErr = err
		return err
	}
	now := s.now()
	if s.data.CreatedAt.IsZero() {
		s.data.CreatedAt = now
	}
	s.data.ID = newID
	s.data.Version = 0
	s.data.loadedVersion = 0
	s.data.allowCreate = true
	s.data.LastActiveAt = now
	s.data.AuthAt = now
	// Rotate CSRFSecret on session regeneration so pre-login CSRF tokens cannot be replayed post-login
	if newCSRF, err := generateSessionID(); err == nil {
		s.data.CSRFSecret = newCSRF
	}
	if s.manager != nil {
		if s.data.AbsoluteExpiresAt.IsZero() {
			s.data.AbsoluteExpiresAt = s.data.CreatedAt.Add(s.manager.absoluteLifetime)
		}
		s.data.ExpiresAt = s.manager.computeExpiryWithCeiling(s.data.CreatedAt, s.data.AbsoluteExpiresAt, now)
		s.manager.regeneratedTotal.Add(1)
		s.manager.emit(ctx, Event{
			Kind:            EventRegenerated,
			SessionIDPrefix: redactIDPrefix(newID),
			UserID:          s.data.UserID,
			ClientIP:        s.data.ClientIP,
			At:              now,
		})
	}
	s.base = nil
	s.dirty = true
	s.destroyed = false
	s.isNew = true
	s.idRotated = true
	return nil
}

// Regenerate rotates the session ID to prevent session fixation attacks (e.g. upon login
// or privilege elevation), deleting and tombstoning the old session record in the backing
// Store immediately while preserving existing session values and the original CreatedAt /
// AbsoluteExpiresAt ceiling.
func (s *Session) Regenerate(ctx context.Context) error {
	return s.Migrate(ctx, true)
}

// RegenerateClean rotates the session ID and clears any pre-existing unauthenticated
// session values, flashes, and old input while preserving the original CreatedAt /
// AbsoluteExpiresAt ceiling.
func (s *Session) RegenerateClean(ctx context.Context) error {
	if err := s.Migrate(ctx, true); err != nil {
		return err
	}
	s.Clear()
	return nil
}

// Reset destroys the current session record in the backing Store and initializes a
// completely fresh session with a new ID, empty values, and a new CreatedAt timestamp.
func (s *Session) Reset(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldID := s.data.ID
	if oldID != "" && !s.isNew && s.manager != nil && s.manager.store != nil {
		if err := s.manager.store.Delete(ctx, oldID); err != nil {
			s.lastErr = err
			return err
		}
	}
	newID, err := generateSessionID()
	if err != nil {
		s.lastErr = err
		return err
	}
	now := s.now()
	s.data = &Data{
		ID:           newID,
		Values:       make(map[string]string),
		ClientIP:     s.data.ClientIP,
		UserAgent:    s.data.UserAgent,
		DeviceName:   s.data.DeviceName,
		CreatedAt:    now,
		LastActiveAt: now,
		allowCreate:  true,
	}
	if s.manager != nil {
		s.data.AbsoluteExpiresAt = now.Add(s.manager.absoluteLifetime)
		s.data.ExpiresAt = s.manager.computeExpiryWithCeiling(now, s.data.AbsoluteExpiresAt, now)
		s.data.policy = s.manager.concurrencyPolicy
		s.manager.createdTotal.Add(1)
	}
	s.base = nil
	s.dirty = true
	s.destroyed = false
	s.isNew = true
	s.idRotated = true
	s.epochStampedOnAuth = false
	return nil
}

// Destroy invalidates the session, deletes and tombstones it in the backing Store,
// and marks the client cookie for removal.
func (s *Session) Destroy(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldID := s.data.ID
	uid := s.data.UserID
	ip := s.data.ClientIP
	wasPersisted := !s.isNew || s.data.Version > 0
	s.data.Values = make(map[string]string)
	s.data.Flashes = nil
	s.data.FlashBag = nil
	s.data.OldInput = nil
	s.data.CSRFSecret = ""
	s.data.UserID = ""
	s.data.UserSecurityEpoch = 0
	s.epochStampedOnAuth = false
	s.destroyed = true
	s.dirty = true
	if s.manager != nil {
		s.manager.destroyedTotal.Add(1)
		s.manager.emit(ctx, Event{
			Kind:            EventDestroyed,
			SessionIDPrefix: redactIDPrefix(oldID),
			UserID:          uid,
			ClientIP:        ip,
			At:              s.now(),
		})
		if oldID != "" && wasPersisted && s.manager.store != nil {
			if err := s.manager.store.Delete(ctx, oldID); err != nil {
				s.lastErr = err
				return err
			}
		}
	}
	return nil
}

// Save explicitly commits the session to the backing Store and writes any necessary
// Set-Cookie header to w.
func (s *Session) Save(ctx context.Context, w http.ResponseWriter) error {
	if s == nil || s.manager == nil {
		return nil
	}
	return s.manager.Commit(ctx, w, s)
}

type ctxKey int

const sessionCtxKey ctxKey = 1

// FromContext retrieves the active *Session from ctx, or returns nil.
func FromContext(ctx context.Context) *Session {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(sessionCtxKey).(*Session)
	return s
}

// WithSession attaches s to ctx.
func WithSession(ctx context.Context, s *Session) context.Context {
	return context.WithValue(ctx, sessionCtxKey, s)
}

// ============================================================================
// Manager, Cookie Security, Trusted Proxies, Middleware & Telemetry
// ============================================================================

// Options configures a session Manager.
type Options struct {
	Store              Store
	Secret             []byte
	PreviousSecrets    [][]byte
	CookieName         string
	CookiePath         string
	CookieDomain       string
	IdleTimeout        time.Duration
	AbsoluteLifetime   time.Duration
	TouchInterval      time.Duration
	SecureCookie       bool
	DisableHTTPOnly    bool // Defaults to false (HttpOnly=true)
	SessionOnlyCookie  bool // If true, omits MaxAge/Expires so cookie is cleared when browser closes
	SameSite           http.SameSite
	StatelessCookie    bool
	BindUserAgent      bool
	BindIPPrefix       bool
	TrustedProxies     []string // Optional CIDR/IP list allowed to supply X-Forwarded-For client IPs
	MaxSessionsPerUser int
	MaxSessions        int // Max sessions in default MemoryStore (0 = unlimited)
	MaxSessionBytes    int // Max byte budget per session (default 64 KiB)
	MaxKeys            int // Max key count per session (default 256)
	ConcurrencyPolicy  ConcurrencyPolicy
	Now                func() time.Time
	Observer           func(ctx context.Context, evt Event)
	OnError            func(w http.ResponseWriter, r *http.Request, err error)
}

// SessionStats reports live operational telemetry from the session Manager.
type SessionStats struct {
	CreatedTotal        uint64
	LoadedTotal         uint64
	RegeneratedTotal    uint64
	DestroyedTotal      uint64
	ExpiredCleanedTotal uint64
	FingerprintRejects  uint64
	InvalidCookieTotal  uint64
	ConflictsTotal      uint64
	StoreErrorsTotal    uint64
	CSRFRejectsTotal    uint64
	EpochRejectsTotal   uint64
	AnomalyStepUpsTotal uint64
	AnomalyRevokesTotal uint64
}

// Manager coordinates session loading, cookie signing/encryption, multi-device limits,
// client fingerprint verification, expiration, CSRF verification, and HTTP middleware.
type Manager struct {
	store              Store
	secret             []byte
	previousSecrets    [][]byte
	cookieCodec        *EncryptedCookieCodec
	statelessCookie    bool
	cookieName         string
	cookiePath         string
	cookieDomain       string
	idleTimeout        time.Duration
	absoluteLifetime   time.Duration
	touchInterval      time.Duration
	secureCookie       bool
	httpOnly           bool
	sessionOnlyCookie  bool
	sameSite           http.SameSite
	bindUserAgent      bool
	bindIPPrefix       bool
	trustedNets        []*net.IPNet
	trustedIPs         []net.IP
	maxSessionsPerUser int
	maxSessionBytes    int
	maxKeys            int
	concurrencyPolicy  ConcurrencyPolicy
	nowFn              func() time.Time
	observer           func(ctx context.Context, evt Event)
	onError            func(w http.ResponseWriter, r *http.Request, err error)

	createdTotal        atomic.Uint64
	loadedTotal         atomic.Uint64
	regeneratedTotal    atomic.Uint64
	destroyedTotal      atomic.Uint64
	expiredCleanedTotal atomic.Uint64
	fingerprintRejects  atomic.Uint64
	invalidCookieTotal  atomic.Uint64
	conflictsTotal      atomic.Uint64
	storeErrorsTotal    atomic.Uint64
	csrfRejectsTotal    atomic.Uint64
	epochRejectsTotal   atomic.Uint64
	anomalyStepUpsTotal atomic.Uint64
	anomalyRevokesTotal atomic.Uint64

	statelessEpochMu sync.RWMutex
	statelessEpochs  map[string]uint64
}

// NewManager creates a session Manager.
func NewManager(opts Options) (*Manager, error) {
	if len(opts.Secret) < 16 {
		return nil, errors.New("session: secret must be at least 16 bytes")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	store := opts.Store
	if store == nil && !opts.StatelessCookie {
		store = NewBoundedMemoryStore(opts.MaxSessions)
	}
	switch st := store.(type) {
	case *MemoryStore:
		st.nowFn = nowFn
	case *FileStore:
		st.setNowFunc(nowFn)
	case *KVStore:
		st.nowFn = nowFn
	}

	cookieName := strings.TrimSpace(opts.CookieName)
	if cookieName == "" {
		cookieName = "rawgo_sid"
	}
	cookiePath := strings.TrimSpace(opts.CookiePath)
	if cookiePath == "" {
		cookiePath = "/"
	}
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = 2 * time.Hour
	}
	abs := opts.AbsoluteLifetime
	if abs <= 0 {
		abs = 24 * time.Hour
	}
	if abs < idle {
		abs = idle
	}
	sameSite := opts.SameSite
	if sameSite == 0 {
		sameSite = http.SameSiteLaxMode
	}
	maxBytes := opts.MaxSessionBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxSessionBytes
	}
	maxKeys := opts.MaxKeys
	if maxKeys <= 0 {
		maxKeys = defaultMaxKeys
	}

	var trustedNets []*net.IPNet
	var trustedIPs []net.IP
	for _, rawProxy := range opts.TrustedProxies {
		rawProxy = strings.TrimSpace(rawProxy)
		if rawProxy == "" {
			continue
		}
		if strings.Contains(rawProxy, "/") {
			_, cidr, err := net.ParseCIDR(rawProxy)
			if err != nil {
				return nil, fmt.Errorf("session: invalid trusted proxy CIDR %q: %w", rawProxy, err)
			}
			trustedNets = append(trustedNets, cidr)
		} else {
			ip := net.ParseIP(rawProxy)
			if ip == nil {
				return nil, fmt.Errorf("session: invalid trusted proxy IP %q", rawProxy)
			}
			trustedIPs = append(trustedIPs, ip)
		}
	}

	key := make([]byte, len(opts.Secret))
	copy(key, opts.Secret)
	var prevKeys [][]byte
	for _, prev := range opts.PreviousSecrets {
		if len(prev) == 0 {
			continue
		}
		if len(prev) < 16 {
			return nil, errors.New("session: previous secret must be at least 16 bytes")
		}
		cp := make([]byte, len(prev))
		copy(cp, prev)
		prevKeys = append(prevKeys, cp)
	}

	var codec *EncryptedCookieCodec
	if opts.StatelessCookie {
		var err error
		codec, err = NewEncryptedCookieCodec(key, prevKeys...)
		if err != nil {
			return nil, err
		}
		codec.nowFn = nowFn
	}

	return &Manager{
		store:              store,
		secret:             key,
		previousSecrets:    prevKeys,
		cookieCodec:        codec,
		statelessCookie:    opts.StatelessCookie,
		cookieName:         cookieName,
		cookiePath:         cookiePath,
		cookieDomain:       strings.TrimSpace(opts.CookieDomain),
		idleTimeout:        idle,
		absoluteLifetime:   abs,
		touchInterval:      opts.TouchInterval,
		secureCookie:       opts.SecureCookie,
		httpOnly:           !opts.DisableHTTPOnly,
		sessionOnlyCookie:  opts.SessionOnlyCookie,
		sameSite:           sameSite,
		bindUserAgent:      opts.BindUserAgent,
		bindIPPrefix:       opts.BindIPPrefix,
		trustedNets:        trustedNets,
		trustedIPs:         trustedIPs,
		maxSessionsPerUser: opts.MaxSessionsPerUser,
		maxSessionBytes:    maxBytes,
		maxKeys:            maxKeys,
		concurrencyPolicy:  opts.ConcurrencyPolicy,
		nowFn:              nowFn,
		observer:           opts.Observer,
		onError:            opts.OnError,
	}, nil
}

func (m *Manager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (m *Manager) emit(ctx context.Context, evt Event) {
	if m.observer != nil {
		m.observer(ctx, evt)
	}
}

// Store returns the underlying session Store.
func (m *Manager) Store() Store {
	return m.store
}

// Stats returns a live snapshot of session lifecycle and security counters.
func (m *Manager) Stats() SessionStats {
	return SessionStats{
		CreatedTotal:        m.createdTotal.Load(),
		LoadedTotal:         m.loadedTotal.Load(),
		RegeneratedTotal:    m.regeneratedTotal.Load(),
		DestroyedTotal:      m.destroyedTotal.Load(),
		ExpiredCleanedTotal: m.expiredCleanedTotal.Load(),
		FingerprintRejects:  m.fingerprintRejects.Load(),
		InvalidCookieTotal:  m.invalidCookieTotal.Load(),
		ConflictsTotal:      m.conflictsTotal.Load(),
		StoreErrorsTotal:    m.storeErrorsTotal.Load(),
		CSRFRejectsTotal:    m.csrfRejectsTotal.Load(),
		EpochRejectsTotal:   m.epochRejectsTotal.Load(),
		AnomalyStepUpsTotal: m.anomalyStepUpsTotal.Load(),
		AnomalyRevokesTotal: m.anomalyRevokesTotal.Load(),
	}
}

// StartGC starts a background garbage-collection goroutine that periodically purges expired sessions
// from the backing Store until ctx is cancelled.
func (m *Manager) StartGC(ctx context.Context, interval time.Duration) {
	if m.store == nil {
		return
	}
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := m.now()
				if removed, err := m.store.CleanupExpired(ctx, now); err == nil && removed > 0 {
					m.expiredCleanedTotal.Add(uint64(removed))
					m.emit(ctx, Event{Kind: EventExpired, At: now})
				}
			}
		}
	}()
}

// ListUserSessions lists all active sessions belonging to userID (requires a Store implementing UserSessionStore).
func (m *Manager) ListUserSessions(ctx context.Context, userID string, currentSessionID ...string) ([]DeviceSession, error) {
	ust, ok := m.store.(UserSessionStore)
	if !ok || ust == nil {
		return nil, nil
	}
	curID := ""
	if len(currentSessionID) > 0 {
		curID = currentSessionID[0]
	}
	rawList, err := ust.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	curEpoch, epErr := m.UserSecurityEpoch(ctx, userID)
	if epErr != nil {
		return nil, epErr
	}
	out := make([]DeviceSession, 0, len(rawList))
	for _, d := range rawList {
		if d.UserSecurityEpoch < curEpoch {
			continue
		}
		out = append(out, DeviceSession{
			ID:           d.ID,
			UserID:       d.UserID,
			ClientIP:     d.ClientIP,
			UserAgent:    d.UserAgent,
			DeviceName:   d.DeviceName,
			CreatedAt:    d.CreatedAt,
			LastActiveAt: d.LastActiveAt,
			ExpiresAt:    d.ExpiresAt,
			Current:      curID != "" && d.ID == curID,
		})
	}
	return out, nil
}

// DestroyUserSessions revokes all active sessions for userID across all devices.
func (m *Manager) DestroyUserSessions(ctx context.Context, userID string) (int, error) {
	return m.DestroyOtherUserSessions(ctx, userID, "")
}

// DestroyOtherUserSessions revokes all active sessions for userID except keepSessionID.
func (m *Manager) DestroyOtherUserSessions(ctx context.Context, userID, keepSessionID string) (int, error) {
	ust, ok := m.store.(UserSessionStore)
	if !ok || ust == nil {
		return 0, nil
	}
	n, err := ust.DeleteByUser(ctx, userID, keepSessionID)
	if n > 0 {
		m.destroyedTotal.Add(uint64(n))
	}
	return n, err
}

func (m *Manager) enforceMaxSessionsPerUser(ctx context.Context, userID, currentID string) {
	if m.maxSessionsPerUser <= 0 || userID == "" {
		return
	}
	ust, ok := m.store.(UserSessionStore)
	if !ok || ust == nil {
		return
	}
	sessions, err := ust.ListByUser(ctx, userID)
	if err != nil || len(sessions) <= m.maxSessionsPerUser {
		return
	}
	for i := m.maxSessionsPerUser; i < len(sessions); i++ {
		if sessions[i].ID == currentID {
			continue
		}
		if err := m.store.Delete(ctx, sessions[i].ID); err == nil {
			m.destroyedTotal.Add(1)
		}
	}
}

func (m *Manager) computeExpiry(createdAt, now time.Time) time.Time {
	return m.computeExpiryWithCeiling(createdAt, createdAt.Add(m.absoluteLifetime), now)
}

func (m *Manager) computeExpiryWithCeiling(createdAt, absCeiling, now time.Time) time.Time {
	idleExp := now.Add(m.idleTimeout)
	absExp := absCeiling
	if absExp.IsZero() {
		absExp = createdAt.Add(m.absoluteLifetime)
	}
	if absExp.Before(idleExp) {
		return absExp
	}
	return idleExp
}

func signCookieValueWithKey(key []byte, id string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	var sum [32]byte
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(sum[:0]))
	return id + "." + sig
}

func (m *Manager) signCookieValue(id string) string {
	return signCookieValueWithKey(m.secret, id)
}

func (m *Manager) verifyCookieValue(cookieVal string) (string, bool, bool) {
	if len(cookieVal) > 256 {
		return "", false, false
	}
	dot := strings.IndexByte(cookieVal, '.')
	if dot <= 0 || dot == len(cookieVal)-1 {
		return "", false, false
	}
	id := cookieVal[:dot]
	if !isValidHexSessionID(id) {
		return "", false, false
	}
	expected := m.signCookieValue(id)
	if subtle.ConstantTimeCompare([]byte(cookieVal), []byte(expected)) == 1 {
		return id, true, true
	}
	for _, prevKey := range m.previousSecrets {
		prevExpected := signCookieValueWithKey(prevKey, id)
		if subtle.ConstantTimeCompare([]byte(cookieVal), []byte(prevExpected)) == 1 {
			return id, false, true
		}
	}
	return "", false, false
}

func (m *Manager) isTrustedProxy(rawIP string) bool {
	if len(m.trustedNets) == 0 && len(m.trustedIPs) == 0 {
		return false
	}
	ip := net.ParseIP(strings.TrimSpace(rawIP))
	if ip == nil {
		return false
	}
	for _, tip := range m.trustedIPs {
		if tip.Equal(ip) {
			return true
		}
	}
	for _, cidr := range m.trustedNets {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

func (m *Manager) extractClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	peerIP := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(peerIP); err == nil && host != "" {
		peerIP = host
	}
	if !m.isTrustedProxy(peerIP) {
		return peerIP
	}
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return peerIP
	}
	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		cand := strings.TrimSpace(parts[i])
		if net.ParseIP(cand) == nil {
			continue
		}
		if !m.isTrustedProxy(cand) {
			return cand
		}
	}
	return peerIP
}

func ipSubnetPrefix(rawIP string) string {
	ip := net.ParseIP(strings.TrimSpace(rawIP))
	if ip == nil {
		return rawIP
	}
	if v4 := ip.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2])
	}
	v6 := ip.To16()
	if v6 != nil {
		return hex.EncodeToString(v6[:6]) + "::/48"
	}
	return rawIP
}

func inferDeviceName(ua string) string {
	uaLower := strings.ToLower(ua)
	var osName string
	switch {
	case strings.Contains(uaLower, "iphone") || strings.Contains(uaLower, "ipad"):
		osName = "iOS"
	case strings.Contains(uaLower, "mac os") || strings.Contains(uaLower, "macintosh"):
		osName = "macOS"
	case strings.Contains(uaLower, "android"):
		osName = "Android"
	case strings.Contains(uaLower, "windows"):
		osName = "Windows"
	case strings.Contains(uaLower, "linux"):
		osName = "Linux"
	default:
		osName = "Device"
	}
	var browser string
	switch {
	case strings.Contains(uaLower, "edg/"):
		browser = "Edge"
	case strings.Contains(uaLower, "chrome/") || strings.Contains(uaLower, "crios/"):
		browser = "Chrome"
	case strings.Contains(uaLower, "firefox/"):
		browser = "Firefox"
	case strings.Contains(uaLower, "safari/"):
		browser = "Safari"
	default:
		browser = "Client"
	}
	return osName + " · " + browser
}

func (m *Manager) verifyFingerprint(data *Data, r *http.Request) bool {
	if r == nil || data == nil {
		return true
	}
	if m.bindUserAgent && data.UserAgent != "" {
		reqUA := strings.TrimSpace(r.UserAgent())
		if subtle.ConstantTimeCompare([]byte(data.UserAgent), []byte(reqUA)) != 1 {
			return false
		}
	}
	if m.bindIPPrefix && data.ClientIP != "" {
		expectedPrefix := ipSubnetPrefix(data.ClientIP)
		actualPrefix := ipSubnetPrefix(m.extractClientIP(r))
		if subtle.ConstantTimeCompare([]byte(expectedPrefix), []byte(actualPrefix)) != 1 {
			return false
		}
	}
	return true
}

func (m *Manager) newBlankSession(r *http.Request) (*Session, error) {
	id, err := generateSessionID()
	if err != nil {
		return nil, err
	}
	now := m.now()
	var clientIP, ua, devName string
	if r != nil {
		clientIP = m.extractClientIP(r)
		ua = strings.TrimSpace(r.UserAgent())
		if ua != "" {
			devName = inferDeviceName(ua)
		}
	}
	absExp := now.Add(m.absoluteLifetime)
	m.createdTotal.Add(1)
	if r != nil {
		m.emit(r.Context(), Event{
			Kind:            EventCreated,
			SessionIDPrefix: redactIDPrefix(id),
			ClientIP:        clientIP,
			At:              now,
		})
	}
	return &Session{
		manager: m,
		isNew:   true,
		data: &Data{
			ID:                id,
			Values:            make(map[string]string),
			ClientIP:          clientIP,
			UserAgent:         ua,
			DeviceName:        devName,
			CreatedAt:         now,
			LastActiveAt:      now,
			ExpiresAt:         m.computeExpiryWithCeiling(now, absExp, now),
			AbsoluteExpiresAt: absExp,
			allowCreate:       true,
			policy:            m.concurrencyPolicy,
		},
	}, nil
}

// LoadRequest loads an existing valid session from r or initializes a fresh session.
// If multiple cookies with the configured CookieName are present (e.g. from overlapping
// paths or domains), LoadRequest evaluates each candidate in order until a valid live
// session is found. If the backing Store returns ErrStoreUnavailable, that error is
// returned rather than silently resetting the user's session.
func (m *Manager) LoadRequest(r *http.Request) (*Session, error) {
	if r == nil {
		return m.newBlankSession(nil)
	}
	now := m.now()
	var matchingCookies []*http.Cookie
	for _, ck := range r.Cookies() {
		if ck.Name == m.cookieName && ck.Value != "" {
			matchingCookies = append(matchingCookies, ck)
		}
	}

	for _, ck := range matchingCookies {
		if m.statelessCookie && m.cookieCodec != nil {
			data, matchedPrimary, err := m.cookieCodec.Decode(m.cookieName, ck.Value)
			if err != nil {
				m.invalidCookieTotal.Add(1)
				m.emit(r.Context(), Event{
					Kind:     EventInvalidCookie,
					ClientIP: m.extractClientIP(r),
					Err:      err,
					At:       now,
				})
				continue
			}
			absCeiling := data.AbsoluteExpiresAt
			if absCeiling.IsZero() {
				absCeiling = data.CreatedAt.Add(m.absoluteLifetime)
				data.AbsoluteExpiresAt = absCeiling
			}
			if !now.Before(absCeiling) {
				continue
			}
			if !m.verifyFingerprint(data, r) {
				m.fingerprintRejects.Add(1)
				m.emit(r.Context(), Event{
					Kind:            EventFingerprintRejected,
					SessionIDPrefix: redactIDPrefix(data.ID),
					UserID:          data.UserID,
					ClientIP:        m.extractClientIP(r),
					Err:             ErrSessionFingerprintMismatch,
					At:              now,
				})
				continue
			}
			if data.UserID != "" {
				curEpoch, epErr := m.UserSecurityEpoch(r.Context(), data.UserID)
				if epErr != nil {
					return nil, epErr
				}
				if data.UserSecurityEpoch < curEpoch {
					m.epochRejectsTotal.Add(1)
					m.destroyedTotal.Add(1)
					m.emit(r.Context(), Event{
						Kind:            EventEpochRevoked,
						SessionIDPrefix: redactIDPrefix(data.ID),
						UserID:          data.UserID,
						ClientIP:        m.extractClientIP(r),
						Err:             ErrSessionEpochRevoked,
						At:              now,
					})
					return nil, ErrSessionEpochRevoked
				}
			}
			baseSnap := cloneData(data)
			data.LastActiveAt = now
			data.ExpiresAt = m.computeExpiryWithCeiling(data.CreatedAt, absCeiling, now)
			data.policy = m.concurrencyPolicy
			data.base = baseSnap
			m.loadedTotal.Add(1)
			m.emit(r.Context(), Event{
				Kind:            EventLoaded,
				SessionIDPrefix: redactIDPrefix(data.ID),
				UserID:          data.UserID,
				ClientIP:        m.extractClientIP(r),
				At:              now,
			})
			return &Session{
				manager: m,
				data:    data,
				base:    baseSnap,
				dirty:   !matchedPrimary,
				isNew:   false,
			}, nil
		}

		id, matchedPrimary, ok := m.verifyCookieValue(ck.Value)
		if !ok {
			m.invalidCookieTotal.Add(1)
			m.emit(r.Context(), Event{
				Kind:     EventInvalidCookie,
				ClientIP: m.extractClientIP(r),
				Err:      ErrInvalidSessionID,
				At:       now,
			})
			continue
		}
		if m.store == nil {
			continue
		}
		data, err := m.store.Load(r.Context(), id)
		if err != nil {
			if errors.Is(err, ErrStoreUnavailable) {
				m.storeErrorsTotal.Add(1)
				m.emit(r.Context(), Event{
					Kind:            EventStoreError,
					SessionIDPrefix: redactIDPrefix(id),
					ClientIP:        m.extractClientIP(r),
					Err:             err,
					At:              now,
				})
				return nil, err
			}
			continue
		}
		absCeiling := data.AbsoluteExpiresAt
		if absCeiling.IsZero() {
			absCeiling = data.CreatedAt.Add(m.absoluteLifetime)
			data.AbsoluteExpiresAt = absCeiling
		}
		if !now.Before(absCeiling) {
			_ = m.store.Delete(r.Context(), id)
			continue
		}
		if !m.verifyFingerprint(data, r) {
			m.fingerprintRejects.Add(1)
			_ = m.store.Delete(r.Context(), id)
			m.emit(r.Context(), Event{
				Kind:            EventFingerprintRejected,
				SessionIDPrefix: redactIDPrefix(id),
				UserID:          data.UserID,
				ClientIP:        m.extractClientIP(r),
				Err:             ErrSessionFingerprintMismatch,
				At:              now,
			})
			continue
		}
		if data.UserID != "" {
			curEpoch, epErr := m.UserSecurityEpoch(r.Context(), data.UserID)
			if epErr != nil {
				if errors.Is(epErr, ErrStoreUnavailable) {
					m.storeErrorsTotal.Add(1)
					m.emit(r.Context(), Event{
						Kind:            EventStoreError,
						SessionIDPrefix: redactIDPrefix(id),
						UserID:          data.UserID,
						ClientIP:        m.extractClientIP(r),
						Err:             epErr,
						At:              now,
					})
				}
				return nil, epErr
			}
			if data.UserSecurityEpoch < curEpoch {
				_ = m.store.Delete(r.Context(), id)
				m.epochRejectsTotal.Add(1)
				m.destroyedTotal.Add(1)
				m.emit(r.Context(), Event{
					Kind:            EventEpochRevoked,
					SessionIDPrefix: redactIDPrefix(id),
					UserID:          data.UserID,
					ClientIP:        m.extractClientIP(r),
					Err:             ErrSessionEpochRevoked,
					At:              now,
				})
				return nil, ErrSessionEpochRevoked
			}
		}
		baseSnap := cloneData(data)
		prevActive := data.LastActiveAt
		data.LastActiveAt = now
		data.ExpiresAt = m.computeExpiryWithCeiling(data.CreatedAt, absCeiling, now)
		data.policy = m.concurrencyPolicy
		data.base = baseSnap
		needTouchSave := !matchedPrimary
		if m.touchInterval > 0 && now.Sub(prevActive) >= m.touchInterval {
			needTouchSave = true
		} else if m.touchInterval == 0 {
			if err := m.store.Save(r.Context(), data); err != nil {
				if errors.Is(err, ErrStoreUnavailable) {
					m.storeErrorsTotal.Add(1)
					return nil, err
				}
				continue
			}
			baseSnap = cloneData(data)
			data.base = baseSnap
		}
		m.loadedTotal.Add(1)
		m.emit(r.Context(), Event{
			Kind:            EventLoaded,
			SessionIDPrefix: redactIDPrefix(id),
			UserID:          data.UserID,
			ClientIP:        m.extractClientIP(r),
			At:              now,
		})
		return &Session{
			manager: m,
			data:    data,
			base:    baseSnap,
			dirty:   needTouchSave,
			isNew:   false,
		}, nil
	}

	return m.newBlankSession(r)
}

func (m *Manager) writeClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName,
		Value:    "",
		Path:     m.cookiePath,
		Domain:   m.cookieDomain,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: m.httpOnly,
		Secure:   m.secureCookie,
		SameSite: m.sameSite,
	})
}

// Commit saves any session changes to the store and writes the Set-Cookie header to w.
func (m *Manager) Commit(ctx context.Context, w http.ResponseWriter, s *Session) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	headersWritten := false
	if cw, ok := w.(*commitWriter); ok && cw.headersWritten {
		headersWritten = true
	}

	if s.destroyed {
		if headersWritten {
			s.lastErr = ErrHeaderAlreadyWritten
			return ErrHeaderAlreadyWritten
		}
		m.writeClearCookie(w)
		s.dirty = false
		return nil
	}

	if !s.dirty && s.isNew {
		return nil
	}
	if !s.dirty && !s.isNew {
		return nil
	}

	needsSetCookie := s.isNew || s.idRotated || m.statelessCookie || !s.dirty
	if headersWritten && (s.isNew || s.idRotated || m.statelessCookie) {
		s.lastErr = ErrHeaderAlreadyWritten
		return ErrHeaderAlreadyWritten
	}
	_ = needsSetCookie

	now := m.now()

	if s.data.UserID != "" {
		curEpoch, epErr := m.UserSecurityEpoch(ctx, s.data.UserID)
		if epErr != nil {
			s.lastErr = epErr
			return epErr
		}
		if s.epochStampedOnAuth && (s.isNew || s.base == nil || s.base.UserID != s.data.UserID) {
			if s.data.UserSecurityEpoch < curEpoch {
				s.data.UserSecurityEpoch = curEpoch
			}
		} else if s.data.UserSecurityEpoch < curEpoch {
			if m.store != nil && s.data.ID != "" {
				_ = m.store.Delete(ctx, s.data.ID)
			}
			s.destroyed = true
			s.dirty = false
			s.lastErr = ErrSessionEpochRevoked
			m.epochRejectsTotal.Add(1)
			m.destroyedTotal.Add(1)
			if !headersWritten {
				m.writeClearCookie(w)
			}
			m.emit(ctx, Event{
				Kind:            EventEpochRevoked,
				SessionIDPrefix: redactIDPrefix(s.data.ID),
				UserID:          s.data.UserID,
				ClientIP:        s.data.ClientIP,
				Err:             ErrSessionEpochRevoked,
				At:              now,
			})
			return ErrSessionEpochRevoked
		}
	}

	s.data.LastActiveAt = now
	if s.data.AbsoluteExpiresAt.IsZero() {
		s.data.AbsoluteExpiresAt = s.data.CreatedAt.Add(m.absoluteLifetime)
	}
	s.data.ExpiresAt = m.computeExpiryWithCeiling(s.data.CreatedAt, s.data.AbsoluteExpiresAt, now)
	s.data.policy = m.concurrencyPolicy
	s.data.base = s.base
	if s.isNew {
		s.data.allowCreate = true
	} else {
		s.data.allowCreate = false
	}

	var cookieValue string
	if m.statelessCookie && m.cookieCodec != nil {
		encVal, err := m.cookieCodec.Encode(m.cookieName, s.data)
		if err != nil {
			s.lastErr = err
			return err
		}
		cookieValue = encVal
	} else {
		if err := m.store.Save(ctx, s.data); err != nil {
			s.lastErr = err
			if errors.Is(err, ErrSessionRevoked) {
				if !headersWritten {
					m.writeClearCookie(w)
				}
				return err
			}
			if errors.Is(err, ErrSessionConflict) {
				m.conflictsTotal.Add(1)
				m.emit(ctx, Event{
					Kind:            EventConflict,
					SessionIDPrefix: redactIDPrefix(s.data.ID),
					UserID:          s.data.UserID,
					Err:             err,
					At:              now,
				})
				return err
			}
			if errors.Is(err, ErrStoreUnavailable) {
				m.storeErrorsTotal.Add(1)
				m.emit(ctx, Event{
					Kind:            EventStoreError,
					SessionIDPrefix: redactIDPrefix(s.data.ID),
					UserID:          s.data.UserID,
					Err:             err,
					At:              now,
				})
			}
			return err
		}
		if s.data.UserID != "" && m.maxSessionsPerUser > 0 {
			m.enforceMaxSessionsPerUser(ctx, s.data.UserID, s.data.ID)
		}
		cookieValue = m.signCookieValue(s.data.ID)
	}

	if !headersWritten {
		ck := &http.Cookie{
			Name:     m.cookieName,
			Value:    cookieValue,
			Path:     m.cookiePath,
			Domain:   m.cookieDomain,
			HttpOnly: m.httpOnly,
			Secure:   m.secureCookie,
			SameSite: m.sameSite,
		}
		if !m.sessionOnlyCookie {
			maxAge := int(s.data.ExpiresAt.Sub(now).Seconds())
			if maxAge < 1 {
				maxAge = 1
			}
			ck.MaxAge = maxAge
			ck.Expires = s.data.ExpiresAt
		}
		http.SetCookie(w, ck)
	}
	s.base = cloneData(s.data)
	s.dirty = false
	s.isNew = false
	s.idRotated = false
	s.epochStampedOnAuth = false
	return nil
}

type commitWriter struct {
	http.ResponseWriter
	ctx            context.Context
	manager        *Manager
	session        *Session
	committed      bool
	headersWritten bool
}

func (cw *commitWriter) commitBeforeHeaders() {
	if !cw.committed {
		cw.committed = true
		_ = cw.manager.Commit(cw.ctx, cw.ResponseWriter, cw.session)
	}
	cw.headersWritten = true
}

func (cw *commitWriter) WriteHeader(code int) {
	cw.commitBeforeHeaders()
	cw.ResponseWriter.WriteHeader(code)
}

func (cw *commitWriter) Write(b []byte) (int, error) {
	cw.commitBeforeHeaders()
	return cw.ResponseWriter.Write(b)
}

func (cw *commitWriter) Flush() {
	cw.commitBeforeHeaders()
	if f, ok := cw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
		return
	}
	_ = http.NewResponseController(cw.ResponseWriter).Flush()
}

func (cw *commitWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	cw.commitBeforeHeaders()
	if h, ok := cw.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return http.NewResponseController(cw.ResponseWriter).Hijack()
}

func (cw *commitWriter) Unwrap() http.ResponseWriter {
	return cw.ResponseWriter
}

// Middleware loads the session for each request and automatically commits any changes
// before response headers are sent (and persists post-header server-side updates on return).
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, err := m.LoadRequest(r)
		if err != nil {
			if errors.Is(err, ErrSessionEpochRevoked) {
				m.writeClearCookie(w)
				if m.onError != nil {
					m.onError(w, r, err)
					return
				}
				http.Error(w, "Unauthorized: session invalidated by security epoch", http.StatusUnauthorized)
				return
			}
			if m.onError != nil {
				m.onError(w, r, err)
				return
			}
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		ctx := WithSession(r.Context(), sess)
		cw := &commitWriter{
			ResponseWriter: w,
			ctx:            ctx,
			manager:        m,
			session:        sess,
		}
		next.ServeHTTP(cw, r.WithContext(ctx))
		if !cw.committed {
			cw.committed = true
			if err := m.Commit(ctx, cw.ResponseWriter, sess); err != nil && m.onError != nil {
				m.onError(cw.ResponseWriter, r, err)
			}
		} else if sess.IsDirty() {
			// Handler modified session after headers were already flushed
			if err := m.Commit(ctx, cw, sess); err != nil && m.onError != nil {
				m.onError(cw.ResponseWriter, r, err)
			}
		}
	})
}

// CSRFMiddleware enforces session-bound BREACH-resistant CSRF token validation on
// state-changing HTTP methods (POST, PUT, PATCH, DELETE). Safe methods (GET, HEAD,
// OPTIONS, TRACE) pass through. Tokens may be supplied via the X-CSRF-Token header,
// X-XSRF-Token header, or _csrf form parameter.
func (m *Manager) CSRFMiddleware(onError http.HandlerFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess := FromContext(r.Context())
			if sess == nil {
				var err error
				sess, err = m.LoadRequest(r)
				if err != nil {
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
					return
				}
				r = r.WithContext(WithSession(r.Context(), sess))
			}

			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
				next.ServeHTTP(w, r)
				return
			}

			candidate := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
			if candidate == "" {
				candidate = strings.TrimSpace(r.Header.Get("X-XSRF-Token"))
			}
			if candidate == "" {
				_ = r.ParseForm()
				candidate = strings.TrimSpace(r.FormValue("_csrf"))
			}

			if !sess.VerifyCSRFToken(candidate) {
				m.csrfRejectsTotal.Add(1)
				m.emit(r.Context(), Event{
					Kind:            EventCSRFRejected,
					SessionIDPrefix: redactIDPrefix(sess.ID()),
					UserID:          sess.UserID(),
					ClientIP:        m.extractClientIP(r),
					Err:             ErrInvalidCSRFToken,
					At:              m.now(),
				})
				if onError != nil {
					onError(w, r)
					return
				}
				http.Error(w, "Forbidden: invalid or missing CSRF token", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireRecentAuthMiddleware enforces that the current session has been authenticated within maxAge
// (Step-Up / Sudo mode). If not, it invokes onStepUpRequired (or returns 403 Forbidden if nil).
func (m *Manager) RequireRecentAuthMiddleware(maxAge time.Duration, onStepUpRequired http.HandlerFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess := FromContext(r.Context())
			if sess == nil || sess.UserID() == "" {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			if !sess.IsRecentlyAuthenticated(maxAge) {
				if onStepUpRequired != nil {
					onStepUpRequired(w, r)
					return
				}
				http.Error(w, "Forbidden: recent authentication required", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
