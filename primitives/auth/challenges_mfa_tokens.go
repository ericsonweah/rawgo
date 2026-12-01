package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// ChallengeNotification represents an out-of-band challenge ready for delivery
// (e.g., via email, SMS, or audit sink). RawToken is redacted in String/GoString.
type ChallengeNotification struct {
	ID        string
	Purpose   ChallengePurpose
	AccountID string
	TenantID  string
	Target    string
	RawToken  string
	ExpiresAt time.Time
	Metadata  map[string]string
}

// String returns a redacted summary of ChallengeNotification safe for logging.
func (n ChallengeNotification) String() string {
	return fmt.Sprintf("ChallengeNotification{ID:%q, Purpose:%q, AccountID:%q, Target:%q, RawToken:\"[REDACTED]\"}",
		n.ID, n.Purpose, n.AccountID, n.Target)
}

// GoString returns a redacted summary of ChallengeNotification safe for %#v formatting.
func (n ChallengeNotification) GoString() string {
	return n.String()
}

// ChallengeDeliverer delivers out-of-band challenges (verification links, reset links, magic links).
type ChallengeDeliverer interface {
	DeliverChallenge(ctx context.Context, notification ChallengeNotification) error
}

// ChallengeDelivererFunc adapts a function to ChallengeDeliverer.
type ChallengeDelivererFunc func(ctx context.Context, notification ChallengeNotification) error

// DeliverChallenge calls f(ctx, notification).
func (f ChallengeDelivererFunc) DeliverChallenge(ctx context.Context, notification ChallengeNotification) error {
	return f(ctx, notification)
}

// MemoryChallengeInbox captures delivered ChallengeNotifications in memory for testing and local development.
type MemoryChallengeInbox struct {
	mu       sync.RWMutex
	messages []ChallengeNotification
}

// NewMemoryChallengeInbox creates a new in-memory challenge delivery sink.
func NewMemoryChallengeInbox() *MemoryChallengeInbox {
	return &MemoryChallengeInbox{}
}

// DeliverChallenge appends notification to the in-memory inbox.
func (m *MemoryChallengeInbox) DeliverChallenge(ctx context.Context, notification ChallengeNotification) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, notification)
	return nil
}

// LastForTarget returns the most recent ChallengeNotification sent to target for purpose.
func (m *MemoryChallengeInbox) LastForTarget(target string, purpose ChallengePurpose) (ChallengeNotification, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	norm := NormalizeEmail(target)
	for i := len(m.messages) - 1; i >= 0; i-- {
		msg := m.messages[i]
		if (NormalizeEmail(msg.Target) == norm || msg.Target == target) && (purpose == "" || msg.Purpose == purpose) {
			return msg, true
		}
	}
	return ChallengeNotification{}, false
}

// Count returns the total number of delivered challenge notifications.
func (m *MemoryChallengeInbox) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.messages)
}

// TOTPConfig configures RFC 6238 Time-Based One-Time Password generation and verification.
type TOTPConfig struct {
	Issuer            string
	Digits            int
	Period            int64
	SkewSteps         int64
	RecoveryCodeCount int
}

// DefaultTOTPConfig returns RFC 6238 standard settings (6 digits, 30s period, ±1 step skew, 8 recovery codes).
func DefaultTOTPConfig() TOTPConfig {
	return TOTPConfig{
		Issuer:            "RawGo",
		Digits:            6,
		Period:            30,
		SkewSteps:         1,
		RecoveryCodeCount: 8,
	}
}

// MFAEnrollmentTicket holds the unconfirmed TOTP seed and provisioning URI returned by BeginMFAEnrollment.
// Secret and OTPAuthURI are redacted from String/GoString output.
type MFAEnrollmentTicket struct {
	AccountID   string `json:"account_id"`
	Issuer      string `json:"issuer"`
	AccountName string `json:"account_name"`
	Secret      string `json:"secret"`
	OTPAuthURI  string `json:"otpauth_uri"`
	Digits      int    `json:"digits"`
	Period      int64  `json:"period"`
}

// String redacts the raw TOTP secret and URI.
func (t MFAEnrollmentTicket) String() string {
	return fmt.Sprintf("MFAEnrollmentTicket{AccountID:%q, Issuer:%q, AccountName:%q, Secret:\"[REDACTED]\"}",
		t.AccountID, t.Issuer, t.AccountName)
}

// GoString redacts the raw TOTP secret and URI.
func (t MFAEnrollmentTicket) GoString() string {
	return t.String()
}

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateTOTPSecret generates a 160-bit (20-byte) CSPRNG secret encoded as unpadded Base32.
func GenerateTOTPSecret() (string, error) {
	buf := make([]byte, 20)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return base32NoPad.EncodeToString(buf), nil
}

// FormatOTPAuthURI formats a standard otpauth://totp URI for authenticator apps.
func FormatOTPAuthURI(issuer, accountName, secret string, digits int, period int64) string {
	if issuer == "" {
		issuer = "RawGo"
	}
	if digits <= 0 {
		digits = 6
	}
	if period <= 0 {
		period = 30
	}
	label := url.PathEscape(issuer + ":" + accountName)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprintf("%d", digits))
	q.Set("period", fmt.Sprintf("%d", period))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// GenerateTOTPCode computes the RFC 6238 TOTP code and time-step index at timestamp at.
func GenerateTOTPCode(secretBase32 string, at time.Time, period int64, digits int) (string, int64, error) {
	if period <= 0 {
		period = 30
	}
	if digits != 6 && digits != 8 {
		digits = 6
	}
	clean := strings.ToUpper(strings.TrimRight(strings.ReplaceAll(secretBase32, " ", ""), "="))
	key, err := base32NoPad.DecodeString(clean)
	if err != nil || len(key) == 0 {
		return "", 0, ErrInvalidMFACode
	}
	step := at.Unix() / period
	return computeHOTP(key, step, digits), step, nil
}

// VerifyTOTPCode verifies candidateCode against secretBase32 within ±skewSteps of at.
// Returns (true, matchedStep) when valid.
func VerifyTOTPCode(secretBase32, candidateCode string, at time.Time, period, skewSteps int64, digits int) (bool, int64) {
	if period <= 0 {
		period = 30
	}
	if digits != 6 && digits != 8 {
		digits = 6
	}
	if skewSteps < 0 {
		skewSteps = 0
	}
	if skewSteps > 4 {
		skewSteps = 4
	}
	candidate := strings.TrimSpace(candidateCode)
	if len(candidate) != digits {
		return false, 0
	}

	clean := strings.ToUpper(strings.TrimRight(strings.ReplaceAll(secretBase32, " ", ""), "="))
	key, err := base32NoPad.DecodeString(clean)
	if err != nil || len(key) == 0 {
		return false, 0
	}

	baseStep := at.Unix() / period
	var matched bool
	var matchedStep int64
	for offset := -skewSteps; offset <= skewSteps; offset++ {
		step := baseStep + offset
		expected := computeHOTP(key, step, digits)
		if subtle.ConstantTimeCompare([]byte(expected), []byte(candidate)) == 1 {
			matched = true
			matchedStep = step
		}
	}
	return matched, matchedStep
}

func computeHOTP(key []byte, counter int64, digits int) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(counter))
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]&0xff) << 16) |
		(uint32(sum[offset+2]&0xff) << 8) |
		uint32(sum[offset+3]&0xff)

	mod := uint32(1000000)
	if digits == 8 {
		mod = 100000000
	}
	otp := binCode % mod
	if digits == 8 {
		return fmt.Sprintf("%08d", otp)
	}
	return fmt.Sprintf("%06d", otp)
}

const recoveryAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ" // unambiguous 32-char alphabet

// GenerateRecoveryCodes generates count high-entropy single-use recovery codes
// formatted as XXXX-XXXX-XXXX along with their SHA-256 hex digests for storage.
func GenerateRecoveryCodes(count int) (plainCodes []string, hashes []string, err error) {
	if count <= 0 {
		count = 8
	}
	plainCodes = make([]string, count)
	hashes = make([]string, count)
	var raw [12]byte
	for i := 0; i < count; i++ {
		if _, err := io.ReadFull(rand.Reader, raw[:]); err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		b.Grow(14)
		for j := 0; j < 12; j++ {
			if j == 4 || j == 8 {
				b.WriteByte('-')
			}
			b.WriteByte(recoveryAlphabet[int(raw[j])%len(recoveryAlphabet)])
		}
		code := b.String()
		plainCodes[i] = code
		hashes[i] = HashRecoveryCode(code)
	}
	return plainCodes, hashes, nil
}

// HashRecoveryCode normalizes a recovery code (uppercase, hyphens/spaces stripped) and returns its SHA-256 hex digest.
func HashRecoveryCode(code string) string {
	norm := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(code), "-", ""), " ", ""))
	return sha256Hex("recovery:" + norm)
}

// IssuedAPIKey holds a newly minted or rotated API key. RawKey is only available at issuance.
type IssuedAPIKey struct {
	RawKey string        `json:"raw_key"`
	Record *APIKeyRecord `json:"record"`
}

// String redacts RawKey when logging IssuedAPIKey.
func (k IssuedAPIKey) String() string {
	id := ""
	if k.Record != nil {
		id = k.Record.ID
	}
	return fmt.Sprintf("IssuedAPIKey{ID:%q, RawKey:\"[REDACTED]\"}", id)
}

// GoString redacts RawKey when formatting with %#v.
func (k IssuedAPIKey) GoString() string {
	return k.String()
}

// ParseRawAPIKey splits an opaque API key of the form "rgo_live_<id>_<secret>" into (id, secret).
func ParseRawAPIKey(rawKey string) (id string, secret string, err error) {
	trimmed := strings.TrimSpace(rawKey)
	if len(trimmed) < 24 || len(trimmed) > 256 || !strings.HasPrefix(trimmed, "rgo_live_") {
		return "", "", ErrTokenInvalid
	}
	rest := strings.TrimPrefix(trimmed, "rgo_live_")
	id, secret, ok := strings.Cut(rest, "_")
	if !ok || len(id) < 8 || len(secret) < 16 {
		return "", "", ErrTokenInvalid
	}
	return id, secret, nil
}

// IssuedRememberToken holds a newly issued or rotated split selector:validator persistent login token.
type IssuedRememberToken struct {
	RawToken  string    `json:"raw_token"`
	Selector  string    `json:"selector"`
	ExpiresAt time.Time `json:"expires_at"`
}

// String redacts RawToken.
func (t IssuedRememberToken) String() string {
	return fmt.Sprintf("IssuedRememberToken{Selector:%q, ExpiresAt:%q, RawToken:\"[REDACTED]\"}",
		t.Selector, t.ExpiresAt.Format(time.RFC3339))
}

// GoString redacts RawToken.
func (t IssuedRememberToken) GoString() string {
	return t.String()
}

// ParseRememberToken splits "rgo_rm_<selector>.<validator>" into (selector, validator).
func ParseRememberToken(rawToken string) (selector string, validator string, err error) {
	trimmed := strings.TrimSpace(rawToken)
	if !strings.HasPrefix(trimmed, "rgo_rm_") {
		return "", "", ErrTokenInvalid
	}
	rest := strings.TrimPrefix(trimmed, "rgo_rm_")
	selector, validator, ok := strings.Cut(rest, ".")
	if !ok || len(selector) < 8 || len(validator) < 16 {
		return "", "", ErrTokenInvalid
	}
	return selector, validator, nil
}

// ThrottleConfig configures dual-bucket brute-force protection.
type ThrottleConfig struct {
	// MaxPairFailures is the maximum failed attempts for a specific (IP, Account) pair
	// within Window before locking that pair for LockoutDuration (default: 5).
	MaxPairFailures int
	// MaxIPFailures is the maximum failed attempts from a single IP across any accounts
	// within Window before throttling that IP (default: 25).
	MaxIPFailures int
	// Window is the failure observation window (default: 15 minutes).
	Window time.Duration
	// LockoutDuration is how long a tripped bucket blocks new attempts (default: 15 minutes).
	LockoutDuration time.Duration
	// MaxEntries bounds memory usage under spoofed-IP floods (default: 65536).
	MaxEntries int
}

// DefaultThrottleConfig returns safe anti-lockout defaults.
func DefaultThrottleConfig() ThrottleConfig {
	return ThrottleConfig{
		MaxPairFailures: 5,
		MaxIPFailures:   25,
		Window:          15 * time.Minute,
		LockoutDuration: 15 * time.Minute,
		MaxEntries:      65536,
	}
}

type throttleBucket struct {
	failures    int
	windowStart time.Time
	lockedUntil time.Time
	lastSeen    time.Time
}

const loginThrottleShards = 16

type throttleTableShard struct {
	mu      sync.Mutex
	buckets map[string]*throttleBucket
}

func fnvThrottleShard(key string) int {
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return int(h & (loginThrottleShards - 1))
}

// LoginThrottler implements dual-bucket rate limiting keyed independently by (IP, Account)
// and by IP using 16 FNV-1a striped lock shards. This stops credential stuffing and single-account
// brute-force attacks without global lock serialization across unrelated logins.
type LoginThrottler struct {
	cfg           ThrottleConfig
	perShardMax   int
	pairShards    [loginThrottleShards]throttleTableShard
	ipShards      [loginThrottleShards]throttleTableShard
}

// NewLoginThrottler creates a LoginThrottler with the given configuration.
func NewLoginThrottler(cfg ThrottleConfig) *LoginThrottler {
	if cfg.MaxPairFailures <= 0 {
		cfg.MaxPairFailures = 5
	}
	if cfg.MaxIPFailures <= 0 {
		cfg.MaxIPFailures = 25
	}
	if cfg.Window <= 0 {
		cfg.Window = 15 * time.Minute
	}
	if cfg.LockoutDuration <= 0 {
		cfg.LockoutDuration = 15 * time.Minute
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 65536
	}
	perShard := (cfg.MaxEntries + loginThrottleShards - 1) / loginThrottleShards
	if perShard < 4 {
		perShard = 4
	}
	lt := &LoginThrottler{
		cfg:         cfg,
		perShardMax: perShard,
	}
	for i := 0; i < loginThrottleShards; i++ {
		lt.pairShards[i].buckets = make(map[string]*throttleBucket)
		lt.ipShards[i].buckets = make(map[string]*throttleBucket)
	}
	return lt
}

func normalizeThrottleKeys(ip, accountKey string) (normIP, pairKey string) {
	normIP = strings.TrimSpace(ip)
	if normIP == "" {
		normIP = "unknown-ip"
	}
	normAcct := strings.ToLower(strings.TrimSpace(accountKey))
	pairKey = normIP + "|" + normAcct
	return normIP, pairKey
}

// Check verifies whether an authentication attempt from ip for accountKey is currently allowed.
func (t *LoginThrottler) Check(ip, accountKey string, now time.Time) (time.Duration, error) {
	normIP, pairKey := normalizeThrottleKeys(ip, accountKey)

	ps := &t.pairShards[fnvThrottleShard(pairKey)]
	ps.mu.Lock()
	var pairWait time.Duration
	if b, ok := ps.buckets[pairKey]; ok && now.Before(b.lockedUntil) {
		pairWait = b.lockedUntil.Sub(now)
	}
	ps.mu.Unlock()
	if pairWait > 0 {
		return pairWait, ErrRateLimited
	}

	is := &t.ipShards[fnvThrottleShard(normIP)]
	is.mu.Lock()
	var ipWait time.Duration
	if b, ok := is.buckets[normIP]; ok && now.Before(b.lockedUntil) {
		ipWait = b.lockedUntil.Sub(now)
	}
	is.mu.Unlock()
	if ipWait > 0 {
		return ipWait, ErrRateLimited
	}
	return 0, nil
}

// RecordFailure records a failed authentication attempt and returns ErrRateLimited if a threshold is tripped.
func (t *LoginThrottler) RecordFailure(ip, accountKey string, now time.Time) (time.Duration, error) {
	normIP, pairKey := normalizeThrottleKeys(ip, accountKey)

	ps := &t.pairShards[fnvThrottleShard(pairKey)]
	ps.mu.Lock()
	if len(ps.buckets) >= t.perShardMax {
		t.evictShardLocked(ps.buckets, now)
	}
	pairWait := t.bumpBucketLocked(ps.buckets, pairKey, t.cfg.MaxPairFailures, now)
	ps.mu.Unlock()

	is := &t.ipShards[fnvThrottleShard(normIP)]
	is.mu.Lock()
	if len(is.buckets) >= t.perShardMax {
		t.evictShardLocked(is.buckets, now)
	}
	ipWait := t.bumpBucketLocked(is.buckets, normIP, t.cfg.MaxIPFailures, now)
	is.mu.Unlock()

	wait := pairWait
	if ipWait > wait {
		wait = ipWait
	}
	if wait > 0 {
		return wait, ErrRateLimited
	}
	return 0, nil
}

// RecordSuccess clears the (IP, Account) failure counter after a successful login.
func (t *LoginThrottler) RecordSuccess(ip, accountKey string) {
	_, pairKey := normalizeThrottleKeys(ip, accountKey)
	ps := &t.pairShards[fnvThrottleShard(pairKey)]
	ps.mu.Lock()
	delete(ps.buckets, pairKey)
	ps.mu.Unlock()
}

func (t *LoginThrottler) bumpBucketLocked(table map[string]*throttleBucket, key string, limit int, now time.Time) time.Duration {
	b, ok := table[key]
	if !ok {
		b = &throttleBucket{windowStart: now, lastSeen: now}
		table[key] = b
	}
	if now.Before(b.lockedUntil) {
		return b.lockedUntil.Sub(now)
	}
	if now.Sub(b.windowStart) > t.cfg.Window {
		b.failures = 0
		b.windowStart = now
	}
	b.failures++
	b.lastSeen = now
	if b.failures >= limit {
		b.lockedUntil = now.Add(t.cfg.LockoutDuration)
		return t.cfg.LockoutDuration
	}
	return 0
}

func (t *LoginThrottler) evictShardLocked(table map[string]*throttleBucket, now time.Time) {
	for k, b := range table {
		if now.Sub(b.lastSeen) > t.cfg.Window && !now.Before(b.lockedUntil) {
			delete(table, k)
		}
	}
	if len(table) >= t.perShardMax {
		keys := make([]string, 0, len(table))
		for k := range table {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		evictN := len(keys) / 4
		if evictN < 1 {
			evictN = 1
		}
		for i := 0; i < evictN; i++ {
			delete(table, keys[i])
		}
	}
}
