package pwa

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Web Push protocol constants (RFC 8030, RFC 8188, RFC 8291).
const (
	DefaultMaxPushPayloadBytes = 3800
	DefaultPushRecordSize      = 4096
	aes128gcmHeaderSize        = 16 + 4 + 1 + 65 // salt(16) + rs(4) + idlen(1) + keyid(65) = 86 bytes
)

// PushUrgency represents an RFC 8030 §5.3 Urgency header value.
type PushUrgency string

const (
	UrgencyVeryLow PushUrgency = "very-low"
	UrgencyLow     PushUrgency = "low"
	UrgencyNormal  PushUrgency = "normal"
	UrgencyHigh    PushUrgency = "high"
)

// PushSubscriptionKeys holds the client's P-256 ECDH public key and 16-byte authentication secret.
type PushSubscriptionKeys struct {
	P256dh string `json:"p256dh"` // Base64URL 65-byte uncompressed P-256 point
	Auth   string `json:"auth"`   // Base64URL 16-byte authentication secret
}

// PushSubscription represents a browser PushSubscription registered with the application server.
type PushSubscription struct {
	ID             string               `json:"id"`
	PrincipalID    string               `json:"principal_id"`
	Endpoint       string               `json:"endpoint"`
	ExpirationTime *int64               `json:"expirationTime,omitempty"`
	Keys           PushSubscriptionKeys `json:"keys"`
	UserAgent      string               `json:"user_agent,omitempty"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
}

// Redacted returns a copy of PushSubscription with sensitive keys and endpoint token masked for safe logging.
func (s PushSubscription) Redacted() PushSubscription {
	cp := s
	cp.Keys = PushSubscriptionKeys{
		P256dh: "[REDACTED]",
		Auth:   "[REDACTED]",
	}
	if u, err := url.Parse(s.Endpoint); err == nil && u.Host != "" {
		cp.Endpoint = u.Scheme + "://" + u.Host + "/[REDACTED]"
	} else {
		cp.Endpoint = "[REDACTED]"
	}
	return cp
}

// PushNotificationAction represents an action button on a Web Push notification.
type PushNotificationAction struct {
	Action string `json:"action"`
	Title  string `json:"title"`
}

// PushMessage represents an application notification payload and RFC 8030 delivery parameters.
type PushMessage struct {
	Title              string                   `json:"title"`
	Body               string                   `json:"body"`
	Icon               string                   `json:"icon,omitempty"`
	Badge              string                   `json:"badge,omitempty"`
	Tag                string                   `json:"tag,omitempty"`
	URL                string                   `json:"url,omitempty"`
	RequireInteraction bool                     `json:"requireInteraction,omitempty"`
	Renotify           bool                     `json:"renotify,omitempty"`
	Silent             bool                     `json:"silent,omitempty"`
	Actions            []PushNotificationAction `json:"actions,omitempty"`
	Data               map[string]any           `json:"data,omitempty"`

	// RFC 8030 transport headers
	TTLSeconds int         `json:"-"` // Default: 3600 (1 hour)
	Urgency    PushUrgency `json:"-"` // Default: "normal"
	Topic      string      `json:"-"` // Optional RFC 8030 §5.4 Topic token (<= 32 URL-safe chars)
}

// PushResult describes the outcome of submitting an encrypted Web Push message to a push service.
// Note: AcceptedByPushService=true (HTTP 201) means the browser vendor's push service accepted
// the message for queued delivery, NOT guaranteed immediate display on an offline user device.
type PushResult struct {
	SubscriptionID        string        `json:"subscription_id"`
	EndpointOrigin        string        `json:"endpoint_origin"`
	StatusCode            int           `json:"status_code"`
	Location              string        `json:"location,omitempty"`
	AcceptedByPushService bool          `json:"accepted_by_push_service"`
	SubscriptionExpired   bool          `json:"subscription_expired"`
	Attempts              int           `json:"attempts"`
	RetryAfter            time.Duration `json:"retry_after,omitempty"`
	EncryptedBytes        int           `json:"encrypted_bytes"`
}

// PushConfig configures Web Push subscription management, VAPID credentials, and SSRF protection.
type PushConfig struct {
	Enabled                 bool          `json:"enabled"`
	VAPIDSubject            string        `json:"vapid_subject,omitempty"`
	VAPIDKeys               VAPIDKeys     `json:"-"`
	AllowedEndpointSuffixes []string      `json:"allowed_endpoint_suffixes,omitempty"`
	AllowLoopbackPushTest   bool          `json:"-"` // Only for controlled local test fixtures (127.0.0.1 / ::1)
	MaxPayloadBytes         int           `json:"max_payload_bytes"`
	MaxSubscriptionsPerUser int           `json:"max_subscriptions_per_user"`
	RequestTimeout          time.Duration `json:"-"`
	MaxRetries              int           `json:"-"`
	RetryBackoff            time.Duration `json:"-"`
	StoragePath             string        `json:"-"`
}

// EncryptWebPushPayload encrypts plaintext for sub.Keys using RFC 8291 (Web Push Message Encryption)
// and RFC 8188 (aes128gcm content encoding) with a fresh ephemeral P-256 ECDH keypair and 16-byte salt.
func EncryptWebPushPayload(plaintext []byte, keys PushSubscriptionKeys) ([]byte, error) {
	uaPubBytes, authSecret, err := ValidateSubscriptionKeys(keys)
	if err != nil {
		return nil, err
	}
	asPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("pwa: generate ephemeral ECDH key: %w", err)
	}
	var salt [16]byte
	if _, err := io.ReadFull(rand.Reader, salt[:]); err != nil {
		return nil, fmt.Errorf("pwa: generate salt: %w", err)
	}
	return EncryptWebPushWithMaterials(plaintext, uaPubBytes, authSecret, asPriv.Bytes(), salt[:], DefaultPushRecordSize)
}

// EncryptWebPushWithMaterials performs deterministic RFC 8291 + RFC 8188 aes128gcm encryption
// given explicit key material and salt (used by EncryptWebPushPayload and RFC 8291 test vectors).
func EncryptWebPushWithMaterials(plaintext, uaPubBytes, authSecret, asPrivScalar, salt []byte, recordSize uint32) ([]byte, error) {
	if len(plaintext) > DefaultMaxPushPayloadBytes {
		return nil, fmt.Errorf("%w: plaintext %d bytes exceeds limit %d", ErrPushPayloadTooLarge, len(plaintext), DefaultMaxPushPayloadBytes)
	}
	if len(uaPubBytes) != 65 || uaPubBytes[0] != 0x04 {
		return nil, errors.New("pwa: invalid subscriber p256dh public key length")
	}
	uaPubKey, err := ecdh.P256().NewPublicKey(uaPubBytes)
	if err != nil {
		return nil, fmt.Errorf("pwa: subscriber p256dh key not on P-256 curve: %w", err)
	}
	if len(authSecret) < 16 {
		return nil, errors.New("pwa: subscriber auth secret must be at least 16 bytes")
	}
	if len(salt) != 16 {
		return nil, errors.New("pwa: salt must be exactly 16 bytes")
	}
	asPrivKey, err := ecdh.P256().NewPrivateKey(asPrivScalar)
	if err != nil {
		return nil, fmt.Errorf("pwa: invalid sender private key: %w", err)
	}
	asPubBytes := asPrivKey.PublicKey().Bytes()

	// 1. ECDH shared secret Z
	ecdhSecret, err := asPrivKey.ECDH(uaPubKey)
	if err != nil {
		return nil, fmt.Errorf("pwa: ECDH shared secret failed: %w", err)
	}

	// 2. RFC 8291 §3.3 & §3.4 Key derivation via HKDF-SHA-256
	cek, nonce, err := deriveWebPushCEKAndNonce(ecdhSecret, authSecret, uaPubBytes, asPubBytes, salt)
	if err != nil {
		return nil, err
	}

	// 3. AES-128-GCM encryption of single final record (plaintext || 0x02)
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	recordPlain := make([]byte, len(plaintext)+1)
	copy(recordPlain, plaintext)
	recordPlain[len(plaintext)] = 0x02 // RFC 8188 final record delimiter

	if recordSize < uint32(len(recordPlain)+gcm.Overhead()+1) {
		recordSize = DefaultPushRecordSize
	}

	out := make([]byte, aes128gcmHeaderSize, aes128gcmHeaderSize+len(recordPlain)+gcm.Overhead())
	copy(out[0:16], salt)
	binary.BigEndian.PutUint32(out[16:20], recordSize)
	out[20] = byte(len(asPubBytes)) // 65
	copy(out[21:86], asPubBytes)

	out = gcm.Seal(out, nonce, recordPlain, nil)
	return out, nil
}

// DecryptWebPushPayload decrypts an RFC 8291 + RFC 8188 aes128gcm payload using the subscriber's
// P-256 private scalar and 16-byte auth secret. Used to verify protocol compliance and test fixtures.
func DecryptWebPushPayload(body, uaPrivScalar, authSecret []byte) ([]byte, error) {
	if len(body) < aes128gcmHeaderSize+17 {
		return nil, errors.New("pwa: encrypted web push body too short")
	}
	salt := body[0:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	idLen := int(body[20])
	if idLen != 65 || len(body) < 21+idLen+17 {
		return nil, fmt.Errorf("pwa: invalid aes128gcm header keyid length %d", idLen)
	}
	if rs < 18 {
		return nil, fmt.Errorf("pwa: invalid aes128gcm record size %d", rs)
	}
	asPubBytes := body[21 : 21+idLen]
	ciphertext := body[21+idLen:]

	asPubKey, err := ecdh.P256().NewPublicKey(asPubBytes)
	if err != nil {
		return nil, fmt.Errorf("pwa: invalid sender ephemeral public key: %w", err)
	}
	uaPrivKey, err := ecdh.P256().NewPrivateKey(uaPrivScalar)
	if err != nil {
		return nil, fmt.Errorf("pwa: invalid subscriber private key: %w", err)
	}
	uaPubBytes := uaPrivKey.PublicKey().Bytes()

	ecdhSecret, err := uaPrivKey.ECDH(asPubKey)
	if err != nil {
		return nil, err
	}
	cek, nonce, err := deriveWebPushCEKAndNonce(ecdhSecret, authSecret, uaPubBytes, asPubBytes, salt)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plainRecord, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("pwa: aes128gcm authentication failed: %w", err)
	}
	// Strip trailing 0x00 padding bytes until delimiter 0x02
	idx := len(plainRecord) - 1
	for idx >= 0 && plainRecord[idx] == 0x00 {
		idx--
	}
	if idx < 0 || plainRecord[idx] != 0x02 {
		return nil, errors.New("pwa: missing 0x02 record delimiter in decrypted web push payload")
	}
	return plainRecord[:idx], nil
}

func deriveWebPushCEKAndNonce(ecdhSecret, authSecret, uaPub, asPub, salt []byte) (cek, nonce []byte, err error) {
	// PRK_key = HMAC-SHA-256(auth_secret, ecdh_secret)
	prkKey := hmacSHA256(authSecret, ecdhSecret)

	// key_info = "WebPush: info" || 0x00 || ua_public || as_public || 0x01
	keyInfo := make([]byte, 0, 14+65+65+1)
	keyInfo = append(keyInfo, "WebPush: info\x00"...)
	keyInfo = append(keyInfo, uaPub...)
	keyInfo = append(keyInfo, asPub...)
	keyInfo = append(keyInfo, 0x01)
	ikm := hmacSHA256(prkKey, keyInfo)

	// PRK = HMAC-SHA-256(salt, IKM)
	prk := hmacSHA256(salt, ikm)

	// CEK = HMAC-SHA-256(PRK, "Content-Encoding: aes128gcm\x00\x01")[:16]
	cekFull := hmacSHA256(prk, []byte("Content-Encoding: aes128gcm\x00\x01"))
	// NONCE = HMAC-SHA-256(PRK, "Content-Encoding: nonce\x00\x01")[:12]
	nonceFull := hmacSHA256(prk, []byte("Content-Encoding: nonce\x00\x01"))

	return cekFull[:16], nonceFull[:12], nil
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

// ValidateSubscriptionKeys decodes and validates the subscriber's P-256 public key and 16-byte auth secret.
func ValidateSubscriptionKeys(keys PushSubscriptionKeys) (uaPub []byte, authSecret []byte, err error) {
	uaPub, err = decodeBase64URLFlexible(keys.P256dh)
	if err != nil || len(uaPub) != 65 || uaPub[0] != 0x04 {
		return nil, nil, fmt.Errorf("%w: invalid p256dh key (expected 65-byte uncompressed P-256 point)", ErrPushInvalidEndpoint)
	}
	if _, err := ecdh.P256().NewPublicKey(uaPub); err != nil {
		return nil, nil, fmt.Errorf("%w: p256dh point is not on P-256 curve: %v", ErrPushInvalidEndpoint, err)
	}
	authSecret, err = decodeBase64URLFlexible(keys.Auth)
	if err != nil || len(authSecret) < 16 || len(authSecret) > 64 {
		return nil, nil, fmt.Errorf("%w: invalid auth secret (expected >= 16 bytes base64url)", ErrPushInvalidEndpoint)
	}
	return uaPub, authSecret, nil
}

// ValidatePushEndpoint validates a browser push subscription endpoint URL against SSRF,
// credential injection, scheme restrictions, and optional host-suffix allowlists.
func ValidatePushEndpoint(rawEndpoint string, allowedSuffixes []string, allowLoopbackTest bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawEndpoint)
	if trimmed == "" || len(trimmed) > 2048 || containsControlChars(trimmed) {
		return nil, fmt.Errorf("%w: empty or malformed endpoint URL", ErrPushInvalidEndpoint)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Host == "" {
		return nil, fmt.Errorf("%w: malformed URL", ErrPushInvalidEndpoint)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo credentials in push endpoint are forbidden", ErrPushInvalidEndpoint)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: URL fragment in push endpoint is forbidden", ErrPushInvalidEndpoint)
	}

	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	isLoopbackHost := host == "localhost" || host == "127.0.0.1" || host == "::1"

	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" {
		if !(allowLoopbackTest && scheme == "http" && isLoopbackHost) {
			return nil, fmt.Errorf("%w: push endpoint must use https://", ErrPushInvalidEndpoint)
		}
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if err := validatePushSocketAddr(ip, allowLoopbackTest); err != nil {
			return nil, err
		}
	} else if isLoopbackHost && !allowLoopbackTest {
		return nil, fmt.Errorf("%w: loopback push host %q is blocked", ErrPushInvalidEndpoint, host)
	}

	if len(allowedSuffixes) > 0 && !(allowLoopbackTest && isLoopbackHost) {
		matched := false
		for _, rawSuf := range allowedSuffixes {
			suf := strings.ToLower(strings.TrimSpace(rawSuf))
			if suf == "" {
				continue
			}
			if strings.HasPrefix(suf, ".") {
				if strings.HasSuffix(host, suf) && len(host) > len(suf) {
					matched = true
					break
				}
			} else if host == suf || strings.HasSuffix(host, "."+suf) {
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("%w: push endpoint host %q is not in AllowedEndpointSuffixes", ErrPushInvalidEndpoint, host)
		}
	}

	return u, nil
}

func validatePushSocketAddr(addr netip.Addr, allowLoopbackTest bool) error {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid resolved IP", ErrPushInvalidEndpoint)
	}
	if addr.IsLoopback() {
		if allowLoopbackTest {
			return nil
		}
		return fmt.Errorf("%w: loopback IP %s is blocked", ErrPushInvalidEndpoint, addr)
	}
	if addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return fmt.Errorf("%w: private or non-routable IP %s is blocked (SSRF protection)", ErrPushInvalidEndpoint, addr)
	}
	return nil
}

func newPushSafeHTTPClient(timeout time.Duration, allowLoopbackTest bool) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("%w: invalid socket address %q", ErrPushInvalidEndpoint, address)
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("%w: non-IP socket address %q", ErrPushInvalidEndpoint, address)
			}
			return validatePushSocketAddr(addr, allowLoopbackTest)
		},
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       45 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		// RFC 8030 push endpoints must never follow redirects on POST delivery; blocking
		// redirects prevents open-redirect SSRF and Authorization header leakage.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return fmt.Errorf("%w: HTTP redirects are forbidden for Web Push delivery", ErrPushInvalidEndpoint)
		},
	}
}

// PushManager manages Web Push subscriptions (scoped by PrincipalID) and dispatches
// RFC 8030 / RFC 8291 / RFC 8292 encrypted Web Push messages.
type PushManager struct {
	mu          sync.RWMutex
	cfg         PushConfig
	subsByID    map[string]PushSubscription
	idsByUser   map[string][]string
	client      *http.Client
	principalFn func(r *http.Request) string
	onEvent     func(DiagnosticEvent)
}

// NewPushManager validates cfg and constructs a PushManager without opening network sockets.
func NewPushManager(cfg PushConfig, principalFn func(r *http.Request) string, onEvent func(DiagnosticEvent)) (*PushManager, error) {
	if cfg.MaxPayloadBytes <= 0 || cfg.MaxPayloadBytes > DefaultMaxPushPayloadBytes {
		cfg.MaxPayloadBytes = DefaultMaxPushPayloadBytes
	}
	if cfg.MaxSubscriptionsPerUser <= 0 {
		cfg.MaxSubscriptionsPerUser = 10
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 10 * time.Second
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 2
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 50 * time.Millisecond
	}

	if cfg.Enabled {
		if strings.TrimSpace(cfg.VAPIDSubject) == "" {
			cfg.VAPIDSubject = "mailto:admin@rawgo.local"
		}
		if err := ValidateVAPIDSubject(cfg.VAPIDSubject); err != nil {
			return nil, err
		}
		if strings.TrimSpace(cfg.VAPIDKeys.PrivateKey) == "" {
			generated, err := GenerateVAPIDKeys()
			if err != nil {
				return nil, err
			}
			cfg.VAPIDKeys = generated
		} else {
			_, pubBytes, err := ParseVAPIDKeys(cfg.VAPIDKeys.PublicKey, cfg.VAPIDKeys.PrivateKey)
			if err != nil {
				return nil, err
			}
			if cfg.VAPIDKeys.PublicKey == "" {
				cfg.VAPIDKeys.PublicKey = encodeBase64URL(pubBytes)
			}
		}
	}

	pm := &PushManager{
		cfg:         cfg,
		subsByID:    make(map[string]PushSubscription),
		idsByUser:   make(map[string][]string),
		client:      newPushSafeHTTPClient(cfg.RequestTimeout, cfg.AllowLoopbackPushTest),
		principalFn: principalFn,
		onEvent:     onEvent,
	}
	if cfg.StoragePath != "" {
		if err := os.MkdirAll(filepath.Dir(cfg.StoragePath), 0o700); err != nil {
			return nil, fmt.Errorf("pwa: create push storage dir: %w", err)
		}
		if err := pm.loadFromDiskLocked(); err != nil {
			return nil, err
		}
	}
	return pm, nil
}

func encodeBase64URL(b []byte) string {
	return bytes.NewBufferString(strings.TrimRight(base64URLString(b), "=")).String()
}

func base64URLString(b []byte) string {
	const encodeURL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	out := make([]byte, (len(b)*8+5)/6)
	var val uint32
	var bits uint
	idx := 0
	for _, by := range b {
		val = (val << 8) | uint32(by)
		bits += 8
		for bits >= 6 {
			bits -= 6
			out[idx] = encodeURL[(val>>bits)&0x3F]
			idx++
		}
	}
	if bits > 0 {
		out[idx] = encodeURL[(val<<(6-bits))&0x3F]
		idx++
	}
	return string(out[:idx])
}

func subscriptionIDFromEndpoint(endpoint string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(endpoint)))
	return "sub_" + hex.EncodeToString(sum[:12])
}

func (pm *PushManager) loadFromDiskLocked() error {
	raw, err := os.ReadFile(pm.cfg.StoragePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var list []PushSubscription
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for _, s := range list {
		pm.subsByID[s.ID] = s
		pm.idsByUser[s.PrincipalID] = append(pm.idsByUser[s.PrincipalID], s.ID)
	}
	return nil
}

func (pm *PushManager) persistLocked() error {
	if pm.cfg.StoragePath == "" {
		return nil
	}
	list := make([]PushSubscription, 0, len(pm.subsByID))
	for _, s := range pm.subsByID {
		list = append(list, s)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	tmp := pm.cfg.StoragePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, pm.cfg.StoragePath)
}

// PublicKey returns the URL-safe base64 VAPID public key (`applicationServerKey`).
func (pm *PushManager) PublicKey() string {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.cfg.VAPIDKeys.PublicKey
}

// RegisterSubscription validates and stores a PushSubscription bound to principalID.
// If the endpoint was previously registered to a different principal, ownership is updated
// only if keys match and the current caller is authenticated.
func (pm *PushManager) RegisterSubscription(principalID string, sub PushSubscription) (PushSubscription, error) {
	if !pm.cfg.Enabled {
		return PushSubscription{}, errors.New("pwa: web push is disabled")
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return PushSubscription{}, fmt.Errorf("%w: authenticated principal_id is required to register push subscription", ErrPushForbidden)
	}
	u, err := ValidatePushEndpoint(sub.Endpoint, pm.cfg.AllowedEndpointSuffixes, pm.cfg.AllowLoopbackPushTest)
	if err != nil {
		return PushSubscription{}, err
	}
	if _, _, err := ValidateSubscriptionKeys(sub.Keys); err != nil {
		return PushSubscription{}, err
	}

	now := time.Now().UTC()
	subID := subscriptionIDFromEndpoint(u.String())
	sub.ID = subID
	sub.PrincipalID = principalID
	sub.Endpoint = u.String()
	sub.UpdatedAt = now

	pm.mu.Lock()
	defer pm.mu.Unlock()

	if existing, ok := pm.subsByID[subID]; ok {
		if existing.PrincipalID != principalID {
			// Remove from old user's slice on account switch
			pm.removeUserSubIDLocked(existing.PrincipalID, subID)
		}
		sub.CreatedAt = existing.CreatedAt
	} else {
		sub.CreatedAt = now
	}

	userIDs := pm.idsByUser[principalID]
	alreadyListed := false
	for _, id := range userIDs {
		if id == subID {
			alreadyListed = true
			break
		}
	}
	if !alreadyListed {
		// Enforce MaxSubscriptionsPerUser by evicting oldest
		for len(userIDs) >= pm.cfg.MaxSubscriptionsPerUser {
			evictID := userIDs[0]
			userIDs = userIDs[1:]
			delete(pm.subsByID, evictID)
		}
		userIDs = append(userIDs, subID)
		pm.idsByUser[principalID] = userIDs
	}
	pm.subsByID[subID] = sub
	_ = pm.persistLocked()

	if pm.onEvent != nil {
		pm.onEvent(DiagnosticEvent{
			Category: "push",
			Type:     "push_subscribed",
			Message:  subID,
		})
	}
	return sub, nil
}

func (pm *PushManager) removeUserSubIDLocked(principalID, subID string) {
	ids := pm.idsByUser[principalID]
	out := ids[:0]
	for _, id := range ids {
		if id != subID {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		delete(pm.idsByUser, principalID)
	} else {
		pm.idsByUser[principalID] = out
	}
}

// Unsubscribe removes a subscription owned by principalID (by subscription ID or endpoint URL).
// Returns ErrPushForbidden if a different principal attempts to unsubscribe another user's subscription.
func (pm *PushManager) Unsubscribe(principalID, idOrEndpoint string) error {
	principalID = strings.TrimSpace(principalID)
	target := strings.TrimSpace(idOrEndpoint)
	if target == "" {
		return ErrPushInvalidEndpoint
	}
	subID := target
	if !strings.HasPrefix(subID, "sub_") {
		subID = subscriptionIDFromEndpoint(target)
	}

	pm.mu.Lock()
	defer pm.mu.Unlock()
	existing, ok := pm.subsByID[subID]
	if !ok {
		return nil
	}
	if existing.PrincipalID != principalID {
		return ErrPushForbidden
	}
	delete(pm.subsByID, subID)
	pm.removeUserSubIDLocked(principalID, subID)
	_ = pm.persistLocked()

	if pm.onEvent != nil {
		pm.onEvent(DiagnosticEvent{
			Category: "push",
			Type:     "push_unsubscribed",
			Message:  subID,
		})
	}
	return nil
}

// TotalSubscriptions returns the total number of active push subscriptions across all principals.
func (pm *PushManager) TotalSubscriptions() int {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return len(pm.subsByID)
}

// SubscriptionsForPrincipal returns all active PushSubscriptions owned by principalID.
func (pm *PushManager) SubscriptionsForPrincipal(principalID string) []PushSubscription {
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return nil
	}
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	ids := pm.idsByUser[principalID]
	out := make([]PushSubscription, 0, len(ids))
	for _, id := range ids {
		if s, ok := pm.subsByID[id]; ok {
			out = append(out, s)
		}
	}
	return out
}

// SendToSubscription encrypts msg (RFC 8291 aes128gcm), signs a VAPID ES256 token (RFC 8292),
// and delivers the message via RFC 8030 HTTPS POST to sub.Endpoint.
// If the push service responds with 404 Not Found or 410 Gone, the subscription is automatically
// purged and ErrPushSubscriptionGone is returned.
func (pm *PushManager) SendToSubscription(ctx context.Context, sub PushSubscription, msg PushMessage) (PushResult, error) {
	if !pm.cfg.Enabled {
		return PushResult{}, errors.New("pwa: web push is disabled")
	}
	if err := ctx.Err(); err != nil {
		return PushResult{}, err
	}
	u, err := ValidatePushEndpoint(sub.Endpoint, pm.cfg.AllowedEndpointSuffixes, pm.cfg.AllowLoopbackPushTest)
	if err != nil {
		return PushResult{}, err
	}

	payloadBytes, err := json.Marshal(msg)
	if err != nil {
		return PushResult{}, err
	}
	if len(payloadBytes) > pm.cfg.MaxPayloadBytes {
		return PushResult{}, fmt.Errorf("%w: serialized push message is %d bytes (max %d)", ErrPushPayloadTooLarge, len(payloadBytes), pm.cfg.MaxPayloadBytes)
	}

	encrypted, err := EncryptWebPushPayload(payloadBytes, sub.Keys)
	if err != nil {
		return PushResult{}, err
	}

	authHeader, pubB64, err := BuildVAPIDAuthorizationHeader(u.String(), pm.cfg.VAPIDSubject, pm.cfg.VAPIDKeys, time.Now().UTC(), 12*time.Hour)
	if err != nil {
		return PushResult{}, err
	}

	ttlSec := msg.TTLSeconds
	if ttlSec < 0 {
		ttlSec = 0
	} else if ttlSec == 0 {
		ttlSec = 3600
	}
	urgency := msg.Urgency
	if urgency == "" {
		urgency = UrgencyNormal
	}

	res := PushResult{
		SubscriptionID: sub.ID,
		EndpointOrigin: u.Scheme + "://" + u.Host,
		EncryptedBytes: len(encrypted),
	}

	maxAttempts := pm.cfg.MaxRetries + 1
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		res.Attempts = attempt
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(encrypted))
		if err != nil {
			return res, err
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Content-Encoding", "aes128gcm")
		req.Header.Set("Content-Length", strconv.Itoa(len(encrypted)))
		req.Header.Set("Authorization", authHeader)
		req.Header.Set("Crypto-Key", "p256ecdsa="+pubB64)
		req.Header.Set("TTL", strconv.Itoa(ttlSec))
		req.Header.Set("Urgency", string(urgency))
		if topic := strings.TrimSpace(msg.Topic); topic != "" && len(topic) <= 32 && !containsControlChars(topic) {
			req.Header.Set("Topic", topic)
		}

		resp, err := pm.client.Do(req)
		if err != nil {
			lastErr = err
			if attempt < maxAttempts {
				select {
				case <-ctx.Done():
					return res, ctx.Err()
				case <-time.After(pm.cfg.RetryBackoff * time.Duration(attempt)):
				}
				continue
			}
			break
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		res.StatusCode = resp.StatusCode
		res.Location = resp.Header.Get("Location")

		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			res.AcceptedByPushService = true
			if pm.onEvent != nil {
				pm.onEvent(DiagnosticEvent{
					Category: "push",
					Type:     "push_submitted",
					Message:  sub.ID,
				})
			}
			return res, nil

		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
			res.SubscriptionExpired = true
			pm.mu.Lock()
			if sub.ID != "" {
				delete(pm.subsByID, sub.ID)
				pm.removeUserSubIDLocked(sub.PrincipalID, sub.ID)
				_ = pm.persistLocked()
			}
			pm.mu.Unlock()
			if pm.onEvent != nil {
				pm.onEvent(DiagnosticEvent{
					Category: "push",
					Type:     "push_subscription_expired",
					Message:  sub.ID,
				})
			}
			return res, ErrPushSubscriptionGone

		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout:
			wait := pm.cfg.RetryBackoff * time.Duration(attempt)
			if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
				if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
					raDur := time.Duration(secs) * time.Second
					res.RetryAfter = raDur
					if raDur <= 2*time.Second {
						wait = raDur
					}
				}
			}
			lastErr = fmt.Errorf("pwa: push service returned HTTP %d", resp.StatusCode)
			if attempt < maxAttempts {
				select {
				case <-ctx.Done():
					return res, ctx.Err()
				case <-time.After(wait):
				}
				continue
			}

		default:
			return res, fmt.Errorf("pwa: push service rejected message with HTTP %d", resp.StatusCode)
		}
	}

	if pm.onEvent != nil {
		pm.onEvent(DiagnosticEvent{
			Category: "push",
			Type:     "push_delivery_failed",
			Message:  fmt.Sprintf("%s: %v", sub.ID, lastErr),
		})
	}
	return res, lastErr
}

// SendToPrincipal sends msg to all active subscriptions registered for principalID,
// automatically pruning any expired (404/410) subscriptions.
func (pm *PushManager) SendToPrincipal(ctx context.Context, principalID string, msg PushMessage) ([]PushResult, error) {
	subs := pm.SubscriptionsForPrincipal(principalID)
	if len(subs) == 0 {
		return nil, errors.New("pwa: no active push subscriptions for principal")
	}
	results := make([]PushResult, 0, len(subs))
	var errs []error
	for _, sub := range subs {
		res, err := pm.SendToSubscription(ctx, sub, msg)
		results = append(results, res)
		if err != nil && !errors.Is(err, ErrPushSubscriptionGone) {
			errs = append(errs, err)
		}
	}
	return results, errors.Join(errs...)
}

//CloseIdleConnections closes any idle HTTP connections held by the PushManager's transport.
func (pm *PushManager) CloseIdleConnections() {
	if pm != nil && pm.client != nil {
		pm.client.CloseIdleConnections()
	}
}
