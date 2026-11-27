package phone

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Sentinel errors for telephony delivery and OTP ownership verification.
var (
	ErrConsentRequired       = errors.New("phone: explicit user consent is required before sending SMS or initiating voice calls")
	ErrPremiumRateBlocked    = errors.New("phone: outbound telephony to premium-rate numbers is blocked")
	ErrProviderNotConfigured = errors.New("phone: required telephony provider is not configured")
	ErrRateLimited           = errors.New("phone: verification rate limit exceeded for destination or client IP")
	ErrCooldownActive        = errors.New("phone: verification resend cooldown is still active")
	ErrChallengeNotFound     = errors.New("phone: verification challenge not found")
	ErrChallengeExpired      = errors.New("phone: verification challenge has expired")
	ErrChallengeConsumed     = errors.New("phone: verification challenge has already been verified")
	ErrMaxAttemptsExceeded   = errors.New("phone: maximum verification code attempts exceeded")
	ErrInvalidVerification   = errors.New("phone: invalid verification code or destination mismatch")
	ErrInvalidAttestation    = errors.New("phone: invalid or expired ownership attestation signature")
)

// VerificationChannel identifies the delivery channel used for ownership verification.
type VerificationChannel string

const (
	ChannelSMS   VerificationChannel = "sms"
	ChannelVoice VerificationChannel = "voice"
)

// SMSMessage represents an outbound transactional SMS request.
type SMSMessage struct {
	ID             string            `json:"id"`
	To             PhoneNumber       `json:"to"`
	From           string            `json:"from,omitempty"`
	Body           string            `json:"body"`
	Purpose        string            `json:"purpose,omitempty"`
	ConsentGranted bool              `json:"consent_granted"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
}

// SMSReceipt records the outcome of an outbound SMS transmission.
type SMSReceipt struct {
	MessageID string    `json:"message_id"`
	Provider  string    `json:"provider"`
	ToE164    string    `json:"to_e164"`
	Status    string    `json:"status"`
	Segments  int       `json:"segments"`
	Encoding  string    `json:"encoding"`
	SentAt    time.Time `json:"sent_at"`
}

// SMSProvider is the provider-neutral contract for outbound SMS delivery.
type SMSProvider interface {
	SendSMS(ctx context.Context, msg SMSMessage) (SMSReceipt, error)
}

// VoiceCallRequest represents an outbound programmable voice call request (e.g., spoken OTP).
type VoiceCallRequest struct {
	ID             string      `json:"id"`
	To             PhoneNumber `json:"to"`
	From           string      `json:"from,omitempty"`
	SpokenPrompt   string      `json:"spoken_prompt"`
	DTMFDigits     string      `json:"dtmf_digits,omitempty"`
	Purpose        string      `json:"purpose,omitempty"`
	ConsentGranted bool        `json:"consent_granted"`
	IdempotencyKey string      `json:"idempotency_key,omitempty"`
	CreatedAt      time.Time   `json:"created_at"`
}

// VoiceCallReceipt records the initiation of a voice call.
type VoiceCallReceipt struct {
	CallID      string    `json:"call_id"`
	Provider    string    `json:"provider"`
	ToE164      string    `json:"to_e164"`
	Status      string    `json:"status"`
	InitiatedAt time.Time `json:"initiated_at"`
}

// VoiceProvider is the provider-neutral contract for outbound voice calls.
type VoiceProvider interface {
	InitiateVoiceCall(ctx context.Context, req VoiceCallRequest) (VoiceCallReceipt, error)
}

// CalculateSMSSegments calculates the number of carrier SMS segments and character encoding
// ("GSM-7" or "UCS-2") required to transmit body.
func CalculateSMSSegments(body string) (segments int, encoding string) {
	if body == "" {
		return 0, "GSM-7"
	}
	if isGSM7Compatible(body) {
		septets := countGSM7Septets(body)
		if septets <= 160 {
			return 1, "GSM-7"
		}
		return (septets + 152) / 153, "GSM-7"
	}
	runes := utf8.RuneCountInString(body)
	if runes <= 70 {
		return 1, "UCS-2"
	}
	return (runes + 66) / 67, "UCS-2"
}

func isGSM7Compatible(s string) bool {
	for _, r := range s {
		if !isGSM7Basic(r) && !isGSM7Extended(r) {
			return false
		}
	}
	return true
}

func countGSM7Septets(s string) int {
	count := 0
	for _, r := range s {
		if isGSM7Extended(r) {
			count += 2
		} else {
			count++
		}
	}
	return count
}

func isGSM7Basic(r rune) bool {
	if r >= 0x20 && r <= 0x7A && r != '`' && r != '^' && r != '{' && r != '}' && r != '\\' && r != '[' && r != '~' && r != ']' && r != '|' {
		return true
	}
	switch r {
	case '\n', '\r', '@', '£', '$', '¥', 'è', 'é', 'ù', 'ì', 'ò', 'Ç', 'Ø', 'ø', 'Å', 'å', 'Δ', '_', 'Φ', 'Γ', 'Λ', 'Ω', 'Π', 'Ψ', 'Σ', 'Θ', 'Ξ', 'Æ', 'æ', 'ß', 'É', '¡', 'Ä', 'Ö', 'Ñ', 'Ü', '§', '¿', 'ä', 'ö', 'ñ', 'ü', 'à':
		return true
	default:
		return false
	}
}

func isGSM7Extended(r rune) bool {
	switch r {
	case '^', '{', '}', '\\', '[', '~', ']', '|', '€', '\f':
		return true
	default:
		return false
	}
}

// MemoryTelephonyProvider is a concurrency-safe, in-memory SMSProvider and VoiceProvider
// for local development, integration testing, and deterministic OTP inspection.
type MemoryTelephonyProvider struct {
	mu                sync.RWMutex
	AllowReservedTest bool
	smsLog            []SMSMessage
	smsReceipts       map[string]SMSReceipt
	voiceLog          []VoiceCallRequest
	voiceReceipts     map[string]VoiceCallReceipt
	lastOTPByE164     map[string]string
}

// NewMemoryTelephonyProvider constructs an initialized MemoryTelephonyProvider.
func NewMemoryTelephonyProvider() *MemoryTelephonyProvider {
	return &MemoryTelephonyProvider{
		smsReceipts:   make(map[string]SMSReceipt),
		voiceReceipts: make(map[string]VoiceCallReceipt),
		lastOTPByE164: make(map[string]string),
	}
}

// SendSMS validates consent and number safety, records the message in memory, and returns an SMSReceipt.
func (m *MemoryTelephonyProvider) SendSMS(ctx context.Context, msg SMSMessage) (SMSReceipt, error) {
	if err := ctx.Err(); err != nil {
		return SMSReceipt{}, err
	}
	if err := validateOutboundTarget(msg.To, msg.ConsentGranted, m.AllowReservedTest); err != nil {
		return SMSReceipt{}, err
	}
	if strings.TrimSpace(msg.Body) == "" {
		return SMSReceipt{}, ErrEmptyInput
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if msg.IdempotencyKey != "" {
		if existing, ok := m.smsReceipts[msg.IdempotencyKey]; ok {
			return existing, nil
		}
	}

	id := msg.ID
	if id == "" {
		id = randomHexID("sms", 8)
	}
	now := msg.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	msg.ID = id
	msg.CreatedAt = now

	segs, enc := CalculateSMSSegments(msg.Body)
	receipt := SMSReceipt{
		MessageID: id,
		Provider:  "memory",
		ToE164:    msg.To.E164,
		Status:    "SENT",
		Segments:  segs,
		Encoding:  enc,
		SentAt:    now,
	}

	m.smsLog = append(m.smsLog, msg)
	if msg.IdempotencyKey != "" {
		m.smsReceipts[msg.IdempotencyKey] = receipt
	}
	if code := msg.Metadata["otp_code"]; code != "" {
		m.lastOTPByE164[msg.To.E164] = code
	}
	return receipt, nil
}

// InitiateVoiceCall validates consent and number safety, records the voice call in memory, and returns a VoiceCallReceipt.
func (m *MemoryTelephonyProvider) InitiateVoiceCall(ctx context.Context, req VoiceCallRequest) (VoiceCallReceipt, error) {
	if err := ctx.Err(); err != nil {
		return VoiceCallReceipt{}, err
	}
	if err := validateOutboundTarget(req.To, req.ConsentGranted, m.AllowReservedTest); err != nil {
		return VoiceCallReceipt{}, err
	}
	if strings.TrimSpace(req.SpokenPrompt) == "" {
		return VoiceCallReceipt{}, ErrEmptyInput
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if req.IdempotencyKey != "" {
		if existing, ok := m.voiceReceipts[req.IdempotencyKey]; ok {
			return existing, nil
		}
	}

	id := req.ID
	if id == "" {
		id = randomHexID("call", 8)
	}
	now := req.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	req.ID = id
	req.CreatedAt = now

	receipt := VoiceCallReceipt{
		CallID:      id,
		Provider:    "memory",
		ToE164:      req.To.E164,
		Status:      "INITIATED",
		InitiatedAt: now,
	}

	m.voiceLog = append(m.voiceLog, req)
	if req.IdempotencyKey != "" {
		m.voiceReceipts[req.IdempotencyKey] = receipt
	}
	if req.DTMFDigits != "" {
		m.lastOTPByE164[req.To.E164] = req.DTMFDigits
	}
	return receipt, nil
}

// SentSMS returns a copy of all SMS messages recorded by the provider.
func (m *MemoryTelephonyProvider) SentSMS() []SMSMessage {
	m.mu.RLock()
	out := make([]SMSMessage, len(m.smsLog))
	copy(out, m.smsLog)
	m.mu.RUnlock()
	return out
}

// InitiatedCalls returns a copy of all voice calls recorded by the provider.
func (m *MemoryTelephonyProvider) InitiatedCalls() []VoiceCallRequest {
	m.mu.RLock()
	out := make([]VoiceCallRequest, len(m.voiceLog))
	copy(out, m.voiceLog)
	m.mu.RUnlock()
	return out
}

// LastOTPCodeFor returns the most recent OTP verification code dispatched to e164 (for test assertions).
func (m *MemoryTelephonyProvider) LastOTPCodeFor(e164 string) (string, bool) {
	m.mu.RLock()
	code, ok := m.lastOTPByE164[e164]
	m.mu.RUnlock()
	return code, ok
}

// Reset clears all recorded messages and calls.
func (m *MemoryTelephonyProvider) Reset() {
	m.mu.Lock()
	m.smsLog = nil
	m.smsReceipts = make(map[string]SMSReceipt)
	m.voiceLog = nil
	m.voiceReceipts = make(map[string]VoiceCallReceipt)
	m.lastOTPByE164 = make(map[string]string)
	m.mu.Unlock()
}

// WebhookSMSProvider dispatches outbound SMS messages over HTTPS/HTTP JSON webhooks signed with HMAC-SHA256.
type WebhookSMSProvider struct {
	EndpointURL       string
	SigningSecret     []byte
	Client            *http.Client
	AllowReservedTest bool
}

// SendSMS posts an HMAC-signed JSON payload to EndpointURL and parses or constructs an SMSReceipt.
func (w *WebhookSMSProvider) SendSMS(ctx context.Context, msg SMSMessage) (SMSReceipt, error) {
	if err := ctx.Err(); err != nil {
		return SMSReceipt{}, err
	}
	if strings.TrimSpace(w.EndpointURL) == "" {
		return SMSReceipt{}, ErrProviderNotConfigured
	}
	if err := validateOutboundTarget(msg.To, msg.ConsentGranted, w.AllowReservedTest); err != nil {
		return SMSReceipt{}, err
	}
	if msg.ID == "" {
		msg.ID = randomHexID("sms", 8)
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}

	segs, enc := CalculateSMSSegments(msg.Body)
	payload := map[string]any{
		"id":              msg.ID,
		"to_e164":         msg.To.E164,
		"region_iso2":     msg.To.RegionISO2,
		"from":            msg.From,
		"body":            msg.Body,
		"purpose":         msg.Purpose,
		"segments":        segs,
		"encoding":        enc,
		"idempotency_key": msg.IdempotencyKey,
		"created_at":      msg.CreatedAt.Format(time.RFC3339Nano),
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return SMSReceipt{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.EndpointURL, bytes.NewReader(rawBody))
	if err != nil {
		return SMSReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if msg.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", msg.IdempotencyKey)
	}
	if len(w.SigningSecret) > 0 {
		mac := hmac.New(sha256.New, w.SigningSecret)
		mac.Write(rawBody)
		req.Header.Set("X-RawGo-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	client := w.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return SMSReceipt{}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return SMSReceipt{}, fmt.Errorf("phone: webhook SMS provider returned HTTP %d", resp.StatusCode)
	}

	return SMSReceipt{
		MessageID: msg.ID,
		Provider:  "webhook",
		ToE164:    msg.To.E164,
		Status:    "SENT",
		Segments:  segs,
		Encoding:  enc,
		SentAt:    msg.CreatedAt,
	}, nil
}

func validateOutboundTarget(num PhoneNumber, consent bool, allowReserved bool) error {
	if !consent {
		return ErrConsentRequired
	}
	if num.IsZero() || !strings.HasPrefix(num.E164, "+") {
		return ErrInvalidSyntax
	}
	if num.Type == TypePremiumRate {
		return ErrPremiumRateBlocked
	}
	if num.IsReservedTest && !allowReserved {
		return ErrReservedTestNumber
	}
	return nil
}

// VerificationConfig configures the OTP phone ownership verification workflow.
type VerificationConfig struct {
	CodeLength         int
	TTL                time.Duration
	Cooldown           time.Duration
	MaxAttempts        int
	MaxStartsPerWindow int
	RateLimitWindow    time.Duration
	AttestationTTL     time.Duration
	SigningSecret      []byte
	AppName            string
	AllowReservedTest  bool
	Registry           *MetadataRegistry
	SMS                SMSProvider
	Voice              VoiceProvider
	Now                func() time.Time
}

// StartVerificationRequest initiates an OTP verification challenge for a phone number.
type StartVerificationRequest struct {
	RawPhone       string
	DefaultRegion  string
	Channel        VerificationChannel
	ClientIP       string
	Purpose        string
	ConsentGranted bool
}

// VerificationChallenge represents an active OTP verification challenge.
// The raw OTP code is never exposed in VerificationChallenge or stored in plaintext.
type VerificationChallenge struct {
	ChallengeID       string              `json:"challenge_id"`
	Phone             PhoneNumber         `json:"phone"`
	MaskedDestination string              `json:"masked_destination"`
	Channel           VerificationChannel `json:"channel"`
	Purpose           string              `json:"purpose"`
	ExpiresAt         time.Time           `json:"expires_at"`
	ResendAvailableAt time.Time           `json:"resend_available_at"`
}

// CheckVerificationRequest submits a user-entered OTP code against an active challenge.
type CheckVerificationRequest struct {
	ChallengeID   string
	RawPhone      string
	DefaultRegion string
	Code          string
}

// OwnershipAttestation is a cryptographically signed proof that the holder verified control of E164
// over Channel at VerifiedAt.
type OwnershipAttestation struct {
	ChallengeID string              `json:"challenge_id"`
	E164        string              `json:"e164"`
	RegionISO2  string              `json:"region_iso2"`
	Channel     VerificationChannel `json:"channel"`
	Purpose     string              `json:"purpose"`
	VerifiedAt  time.Time           `json:"verified_at"`
	ExpiresAt   time.Time           `json:"expires_at"`
	Signature   string              `json:"signature"`
}

type storedChallenge struct {
	challenge   VerificationChallenge
	saltHex     string
	codeHash    []byte
	attempts    int
	maxAttempts int
	consumed    bool
}

// VerificationService manages OTP generation, rate limiting, salted hashing, constant-time verification,
// and cryptographic ownership attestations.
type VerificationService struct {
	mu          sync.Mutex
	cfg         VerificationConfig
	challenges  map[string]*storedChallenge
	lastStartBy map[string]time.Time
	rateWindows map[string][]time.Time
}

// NewVerificationService constructs a VerificationService with safe defaults.
func NewVerificationService(cfg VerificationConfig) *VerificationService {
	if cfg.CodeLength < 4 || cfg.CodeLength > 10 {
		cfg.CodeLength = 6
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 5 * time.Minute
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 30 * time.Second
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 5
	}
	if cfg.MaxStartsPerWindow <= 0 {
		cfg.MaxStartsPerWindow = 5
	}
	if cfg.RateLimitWindow <= 0 {
		cfg.RateLimitWindow = 15 * time.Minute
	}
	if cfg.AttestationTTL <= 0 {
		cfg.AttestationTTL = 24 * time.Hour
	}
	if len(cfg.SigningSecret) == 0 {
		secret := make([]byte, 32)
		_, _ = rand.Read(secret)
		cfg.SigningSecret = secret
	}
	if strings.TrimSpace(cfg.AppName) == "" {
		cfg.AppName = "RawGo"
	}
	if cfg.Registry == nil {
		cfg.Registry = DefaultRegistry()
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &VerificationService{
		cfg:         cfg,
		challenges:  make(map[string]*storedChallenge),
		lastStartBy: make(map[string]time.Time),
		rateWindows: make(map[string][]time.Time),
	}
}

// StartVerification parses and validates the phone number, enforces consent, rate limits, and cooldowns,
// generates a CSPRNG OTP code, stores only its salted SHA-256 hash, and dispatches it via SMS or Voice.
func (s *VerificationService) StartVerification(ctx context.Context, req StartVerificationRequest) (VerificationChallenge, error) {
	if err := ctx.Err(); err != nil {
		return VerificationChallenge{}, err
	}
	if !req.ConsentGranted {
		return VerificationChallenge{}, ErrConsentRequired
	}

	num, err := ParseWithOptions(req.RawPhone, ParseOptions{
		DefaultRegion:      req.DefaultRegion,
		Registry:           s.cfg.Registry,
		RejectReservedTest: !s.cfg.AllowReservedTest,
	})
	if err != nil {
		return VerificationChallenge{}, err
	}
	if num.Type == TypePremiumRate {
		return VerificationChallenge{}, ErrPremiumRateBlocked
	}

	channel := req.Channel
	if channel == "" {
		channel = ChannelSMS
	}
	switch channel {
	case ChannelSMS:
		if s.cfg.SMS == nil {
			return VerificationChallenge{}, ErrProviderNotConfigured
		}
	case ChannelVoice:
		if s.cfg.Voice == nil {
			return VerificationChallenge{}, ErrProviderNotConfigured
		}
	default:
		return VerificationChallenge{}, fmt.Errorf("phone: unsupported verification channel %q", channel)
	}

	purpose := strings.TrimSpace(req.Purpose)
	if purpose == "" {
		purpose = "ownership_verification"
	}

	now := s.cfg.Now()

	s.mu.Lock()
	// Check resend cooldown for destination
	if last, ok := s.lastStartBy[num.E164]; ok && now.Sub(last) < s.cfg.Cooldown {
		s.mu.Unlock()
		return VerificationChallenge{}, ErrCooldownActive
	}
	// Check sliding window rate limit for destination E.164
	if !s.allowRateWindowLocked("dest:"+num.E164, now) {
		s.mu.Unlock()
		return VerificationChallenge{}, ErrRateLimited
	}
	// Check sliding window rate limit for ClientIP if provided
	if ip := strings.TrimSpace(req.ClientIP); ip != "" {
		if !s.allowRateWindowLocked("ip:"+ip, now) {
			s.mu.Unlock()
			return VerificationChallenge{}, ErrRateLimited
		}
	}

	code, err := generateNumericOTP(s.cfg.CodeLength)
	if err != nil {
		s.mu.Unlock()
		return VerificationChallenge{}, err
	}
	challengeID := randomHexID("vfy", 12)
	saltHex := randomHexID("salt", 16)
	codeHash := hashOTP(saltHex, challengeID, num.E164, code)

	ch := VerificationChallenge{
		ChallengeID:       challengeID,
		Phone:             num,
		MaskedDestination: Mask(num),
		Channel:           channel,
		Purpose:           purpose,
		ExpiresAt:         now.Add(s.cfg.TTL),
		ResendAvailableAt: now.Add(s.cfg.Cooldown),
	}
	s.challenges[challengeID] = &storedChallenge{
		challenge:   ch,
		saltHex:     saltHex,
		codeHash:    codeHash,
		maxAttempts: s.cfg.MaxAttempts,
	}
	s.lastStartBy[num.E164] = now
	s.mu.Unlock()

	// Dispatch outside the lock
	switch channel {
	case ChannelSMS:
		body := fmt.Sprintf("[%s] Your verification code is %s. It expires in %d minutes. Never share this code.", s.cfg.AppName, code, int(s.cfg.TTL.Minutes()))
		_, err = s.cfg.SMS.SendSMS(ctx, SMSMessage{
			ID:             "sms_" + challengeID,
			To:             num,
			Body:           body,
			Purpose:        purpose,
			ConsentGranted: true,
			IdempotencyKey: challengeID,
			Metadata: map[string]string{
				"challenge_id": challengeID,
				"otp_code":     code,
			},
			CreatedAt: now,
		})
	case ChannelVoice:
		spokenDigits := strings.Join(strings.Split(code, ""), ", ")
		prompt := fmt.Sprintf("Hello from %s. Your verification code is %s. Again, %s.", s.cfg.AppName, spokenDigits, spokenDigits)
		_, err = s.cfg.Voice.InitiateVoiceCall(ctx, VoiceCallRequest{
			ID:             "call_" + challengeID,
			To:             num,
			SpokenPrompt:   prompt,
			DTMFDigits:     code,
			Purpose:        purpose,
			ConsentGranted: true,
			IdempotencyKey: challengeID,
			CreatedAt:      now,
		})
	}
	if err != nil {
		s.mu.Lock()
		delete(s.challenges, challengeID)
		delete(s.lastStartBy, num.E164)
		s.mu.Unlock()
		return VerificationChallenge{}, err
	}

	return ch, nil
}

// CheckVerification verifies a user-submitted OTP code in constant time and returns a signed OwnershipAttestation
// and an updated ValidationResult with OwnershipVerified=true on success.
func (s *VerificationService) CheckVerification(req CheckVerificationRequest) (OwnershipAttestation, ValidationResult, error) {
	num, err := ParseWithOptions(req.RawPhone, ParseOptions{
		DefaultRegion:      req.DefaultRegion,
		Registry:           s.cfg.Registry,
		RejectReservedTest: !s.cfg.AllowReservedTest,
	})
	if err != nil {
		return OwnershipAttestation{}, ValidationResult{}, err
	}

	code := strings.TrimSpace(req.Code)
	now := s.cfg.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.challenges[strings.TrimSpace(req.ChallengeID)]
	if !ok {
		return OwnershipAttestation{}, ValidationResult{}, ErrChallengeNotFound
	}
	if entry.consumed {
		return OwnershipAttestation{}, ValidationResult{}, ErrChallengeConsumed
	}
	if now.After(entry.challenge.ExpiresAt) {
		return OwnershipAttestation{}, ValidationResult{}, ErrChallengeExpired
	}
	if entry.attempts >= entry.maxAttempts {
		return OwnershipAttestation{}, ValidationResult{}, ErrMaxAttemptsExceeded
	}

	entry.attempts++

	// Verify both canonical E.164 match and constant-time salted SHA-256 OTP comparison.
	candidateHash := hashOTP(entry.saltHex, entry.challenge.ChallengeID, num.E164, code)
	e164Match := subtle.ConstantTimeCompare([]byte(entry.challenge.Phone.E164), []byte(num.E164)) == 1
	hashMatch := subtle.ConstantTimeCompare(entry.codeHash, candidateHash) == 1

	if !e164Match || !hashMatch {
		if entry.attempts >= entry.maxAttempts {
			return OwnershipAttestation{}, ValidationResult{}, ErrMaxAttemptsExceeded
		}
		return OwnershipAttestation{}, ValidationResult{}, ErrInvalidVerification
	}

	entry.consumed = true
	delete(s.lastStartBy, num.E164)

	att := OwnershipAttestation{
		ChallengeID: entry.challenge.ChallengeID,
		E164:        num.E164,
		RegionISO2:  num.RegionISO2,
		Channel:     entry.challenge.Channel,
		Purpose:     entry.challenge.Purpose,
		VerifiedAt:  now,
		ExpiresAt:   now.Add(s.cfg.AttestationTTL),
	}
	att.Signature = s.signAttestation(att)

	valRes := ValidateWithOptions(num.E164, ParseOptions{
		DefaultRegion: num.RegionISO2,
		Registry:      s.cfg.Registry,
	})
	valRes.OwnershipVerified = true
	valRes.VerificationDisclaimer = "Ownership verified via one-time challenge (" + string(att.Channel) + ") at " + now.Format(time.RFC3339)

	return att, valRes, nil
}

// VerifyAttestation validates the HMAC-SHA256 signature and expiration timestamp of an OwnershipAttestation.
func (s *VerificationService) VerifyAttestation(att OwnershipAttestation) error {
	if att.ChallengeID == "" || att.E164 == "" || att.Signature == "" {
		return ErrInvalidAttestation
	}
	now := s.cfg.Now()
	if now.After(att.ExpiresAt) {
		return ErrInvalidAttestation
	}
	expected := s.signAttestation(att)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(att.Signature)) != 1 {
		return ErrInvalidAttestation
	}
	return nil
}

func (s *VerificationService) signAttestation(att OwnershipAttestation) string {
	mac := hmac.New(sha256.New, s.cfg.SigningSecret)
	canonical := fmt.Sprintf("%s|%s|%s|%s|%s|%d|%d",
		att.ChallengeID,
		att.E164,
		att.RegionISO2,
		att.Channel,
		att.Purpose,
		att.VerifiedAt.UTC().UnixNano(),
		att.ExpiresAt.UTC().UnixNano(),
	)
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *VerificationService) allowRateWindowLocked(key string, now time.Time) bool {
	cutoff := now.Add(-s.cfg.RateLimitWindow)
	history := s.rateWindows[key]
	kept := history[:0]
	for _, ts := range history {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= s.cfg.MaxStartsPerWindow {
		s.rateWindows[key] = kept
		return false
	}
	s.rateWindows[key] = append(kept, now)
	return true
}

func hashOTP(saltHex, challengeID, e164, code string) []byte {
	h := sha256.New()
	h.Write([]byte(saltHex))
	h.Write([]byte(":"))
	h.Write([]byte(challengeID))
	h.Write([]byte(":"))
	h.Write([]byte(e164))
	h.Write([]byte(":"))
	h.Write([]byte(code))
	return h.Sum(nil)
}

func generateNumericOTP(length int) (string, error) {
	var b strings.Builder
	b.Grow(length)
	ten := big.NewInt(10)
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, ten)
		if err != nil {
			return "", err
		}
		b.WriteByte(byte('0' + n.Int64()))
	}
	return b.String(), nil
}

func randomHexID(prefix string, byteLen int) string {
	buf := make([]byte, byteLen)
	_, _ = rand.Read(buf)
	return prefix + "_" + hex.EncodeToString(buf)
}

// PhoneInputConfig configures the server-rendered progressive-enhancement HTML phone input control.
type PhoneInputConfig struct {
	IDPrefix        string
	FieldName       string
	RegionFieldName string
	DefaultRegion   string
	Value           string
	Label           string
	Placeholder     string
	Required        bool
	AllowedRegions  []string
	ErrorMessage    string
	Registry        *MetadataRegistry
}

// RenderPhoneInputHTML renders a semantic, accessible HTML phone number form widget with a region
// selector and `<input type="tel">` that works without JavaScript and progressively enhances when
// paired with PhoneInputEnhancerJS().
func RenderPhoneInputHTML(cfg PhoneInputConfig) string {
	reg := cfg.Registry
	if reg == nil {
		reg = DefaultRegistry()
	}
	idPrefix := strings.TrimSpace(cfg.IDPrefix)
	if idPrefix == "" {
		idPrefix = "rawgo-phone"
	}
	fieldName := strings.TrimSpace(cfg.FieldName)
	if fieldName == "" {
		fieldName = "phone"
	}
	regionField := strings.TrimSpace(cfg.RegionFieldName)
	if regionField == "" {
		regionField = fieldName + "_region"
	}
	defaultISO2 := strings.ToUpper(strings.TrimSpace(cfg.DefaultRegion))
	if defaultISO2 == "" {
		defaultISO2 = "US"
	}
	label := strings.TrimSpace(cfg.Label)
	if label == "" {
		label = "Phone number"
	}

	var plans []RegionPlan
	if len(cfg.AllowedRegions) > 0 {
		for _, iso := range cfg.AllowedRegions {
			if p, ok := reg.RegionByISO2(iso); ok {
				plans = append(plans, p)
			}
		}
	} else {
		plans = reg.AllRegions()
	}

	placeholder := cfg.Placeholder
	if placeholder == "" {
		if defPlan, ok := reg.RegionByISO2(defaultISO2); ok && defPlan.ExampleMobileE164 != "" {
			if parsed, err := ParseWithOptions(defPlan.ExampleMobileE164, ParseOptions{DefaultRegion: defaultISO2, Registry: reg}); err == nil {
				placeholder = FormatWithRegistry(parsed, FormatNational, reg)
			}
		}
		if placeholder == "" {
			placeholder = "+1 415-555-2671"
		}
	}

	var b strings.Builder
	b.WriteString(`<div class="rawgo-phone-field" data-rawgo-phone-widget="true">`)
	b.WriteString(`<label class="rawgo-phone-label" for="` + html.EscapeString(idPrefix+"-input") + `">` + html.EscapeString(label) + `</label>`)
	b.WriteString(`<div class="rawgo-phone-controls">`)
	b.WriteString(`<select class="rawgo-phone-region" id="` + html.EscapeString(idPrefix+"-region") + `" name="` + html.EscapeString(regionField) + `" aria-label="Country or region calling code">`)
	for _, p := range plans {
		selected := ""
		if p.ISO2 == defaultISO2 {
			selected = ` selected`
		}
		exampleNat := p.ExampleMobileE164
		if parsed, err := ParseWithOptions(p.ExampleMobileE164, ParseOptions{DefaultRegion: p.ISO2, Registry: reg}); err == nil {
			exampleNat = FormatWithRegistry(parsed, FormatNational, reg)
		}
		b.WriteString(fmt.Sprintf(
			`<option value="%s" data-calling-code="+%s" data-example="%s"%s>%s (+%s)</option>`,
			html.EscapeString(p.ISO2),
			html.EscapeString(p.CallingCode),
			html.EscapeString(exampleNat),
			selected,
			html.EscapeString(p.CountryName),
			html.EscapeString(p.CallingCode),
		))
	}
	b.WriteString(`</select>`)

	reqAttr := ""
	if cfg.Required {
		reqAttr = ` required`
	}
	ariaInvalid := "false"
	if cfg.ErrorMessage != "" {
		ariaInvalid = "true"
	}
	b.WriteString(fmt.Sprintf(
		`<input class="rawgo-phone-input" type="tel" inputmode="tel" autocomplete="tel" id="%s" name="%s" value="%s" placeholder="%s" aria-invalid="%s" aria-describedby="%s"%s>`,
		html.EscapeString(idPrefix+"-input"),
		html.EscapeString(fieldName),
		html.EscapeString(cfg.Value),
		html.EscapeString(placeholder),
		ariaInvalid,
		html.EscapeString(idPrefix+"-feedback"),
		reqAttr,
	))
	b.WriteString(`</div>`)

	errClass := "rawgo-phone-feedback"
	if cfg.ErrorMessage != "" {
		errClass += " rawgo-phone-feedback-error"
	}
	b.WriteString(fmt.Sprintf(
		`<div class="%s" id="%s" role="status" aria-live="polite">%s</div>`,
		errClass,
		html.EscapeString(idPrefix+"-feedback"),
		html.EscapeString(cfg.ErrorMessage),
	))
	b.WriteString(`</div>`)
	return b.String()
}

// PhoneInputEnhancerJS returns a zero-dependency vanilla JavaScript progressive-enhancement script
// that updates placeholders and provides live formatting hints for `.rawgo-phone-field` widgets.
func PhoneInputEnhancerJS() string {
	return `(function() {
  "use strict";
  function initPhoneWidget(root) {
    var select = root.querySelector(".rawgo-phone-region");
    var input = root.querySelector(".rawgo-phone-input");
    var feedback = root.querySelector(".rawgo-phone-feedback");
    if (!select || !input) return;

    function updateRegionHint() {
      var opt = select.options[select.selectedIndex];
      if (!opt) return;
      var example = opt.getAttribute("data-example");
      if (example) {
        input.setAttribute("placeholder", example);
      }
    }

    select.addEventListener("change", updateRegionHint);
    input.addEventListener("input", function() {
      var val = input.value.trim();
      if (val.indexOf("+") === 0) {
        for (var i = 0; i < select.options.length; i++) {
          var code = select.options[i].getAttribute("data-calling-code");
          if (code && val.indexOf(code) === 0) {
            select.selectedIndex = i;
            break;
          }
        }
      }
      if (feedback && input.getAttribute("aria-invalid") === "true") {
        input.setAttribute("aria-invalid", "false");
        feedback.textContent = "";
      }
    });
  }

  function initAll() {
    var widgets = document.querySelectorAll("[data-rawgo-phone-widget='true']");
    for (var i = 0; i < widgets.length; i++) {
      initPhoneWidget(widgets[i]);
    }
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", initAll);
  } else {
		initAll();
  }
})();`
}

// ParseHTTPFormPhone extracts and validates a phone number and region from an HTTP form request.
func ParseHTTPFormPhone(r *http.Request, phoneField, regionField, fallbackRegion string) (PhoneNumber, ValidationResult, error) {
	if r == nil {
		return PhoneNumber{}, ValidationResult{}, ErrEmptyInput
	}
	if err := r.ParseForm(); err != nil {
		return PhoneNumber{}, ValidationResult{}, err
	}
	if phoneField == "" {
		phoneField = "phone"
	}
	if regionField == "" {
		regionField = phoneField + "_region"
	}
	rawPhone := r.FormValue(phoneField)
	region := strings.TrimSpace(r.FormValue(regionField))
	if region == "" {
		region = fallbackRegion
	}
	valRes := Validate(rawPhone, region)
	num, err := Parse(rawPhone, region)
	return num, valRes, err
}
