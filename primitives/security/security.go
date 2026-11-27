// Package security provides standard-library cryptographic password hashing (PBKDF2-SHA256),
// HKDF key derivation, AES-256-GCM authenticated encryption, HMAC signed tokens,
// CSRF protection, security headers, rate limiting, authentication principals,
// and RBAC/policy authorization with zero third-party dependencies.
package security

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrUnauthenticated indicates no valid authenticated principal is present.
	ErrUnauthenticated = errors.New("security: authentication required")
	// ErrForbidden indicates the authenticated principal lacks permission for the operation.
	ErrForbidden = errors.New("security: access forbidden")
	// ErrInvalidToken indicates a token or signature is malformed, tampered, or expired.
	ErrInvalidToken = errors.New("security: invalid or expired token")
	// ErrCSRFInvalid indicates a CSRF token or cross-site origin check failed.
	ErrCSRFInvalid = errors.New("security: CSRF token verification failed")
)

const (
	// DefaultPBKDF2Iterations is the default iteration count for PBKDF2-SHA256 password hashing.
	DefaultPBKDF2Iterations = 120000
	minPBKDF2Iterations     = 10000
	pbkdf2SaltBytes         = 16
	pbkdf2KeyBytes          = 32
)

// PasswordHasher hashes and verifies passwords using RFC 8018 PBKDF2-HMAC-SHA256.
type PasswordHasher struct {
	Iterations int
}

// NewPasswordHasher creates a PasswordHasher with the given iteration count
// (defaults to DefaultPBKDF2Iterations if <= 0).
func NewPasswordHasher(iterations int) *PasswordHasher {
	if iterations <= 0 {
		iterations = DefaultPBKDF2Iterations
	}
	if iterations < minPBKDF2Iterations {
		iterations = minPBKDF2Iterations
	}
	return &PasswordHasher{Iterations: iterations}
}

// Hash derives a salted PBKDF2-SHA256 hash encoded as "$pbkdf2-sha256$i=<iter>$<salt>$<dk>".
func (h *PasswordHasher) Hash(password string) (string, error) {
	if password == "" {
		return "", errors.New("security: password cannot be empty")
	}
	iter := h.Iterations
	if iter < minPBKDF2Iterations {
		iter = DefaultPBKDF2Iterations
	}
	salt := make([]byte, pbkdf2SaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("security: generate salt: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, iter, pbkdf2KeyBytes)
	if err != nil {
		return "", fmt.Errorf("security: pbkdf2 derive: %w", err)
	}
	return fmt.Sprintf("$pbkdf2-sha256$i=%d$%s$%s",
		iter,
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(dk),
	), nil
}

// Verify checks password against encodedHash in constant time.
func (h *PasswordHasher) Verify(encodedHash, password string) (bool, error) {
	if encodedHash == "" || password == "" {
		return false, nil
	}
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 5 || parts[1] != "pbkdf2-sha256" || !strings.HasPrefix(parts[2], "i=") {
		return false, errors.New("security: malformed password hash format")
	}
	iter, err := strconv.Atoi(strings.TrimPrefix(parts[2], "i="))
	if err != nil || iter < minPBKDF2Iterations || iter > 10_000_000 {
		return false, errors.New("security: invalid pbkdf2 iteration count")
	}
	salt, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(salt) < 8 {
		return false, errors.New("security: invalid pbkdf2 salt")
	}
	expectedDK, err := base64.RawURLEncoding.DecodeString(parts[4])
	if err != nil || len(expectedDK) < 16 {
		return false, errors.New("security: invalid pbkdf2 key")
	}
	actualDK, err := pbkdf2.Key(sha256.New, password, salt, iter, len(expectedDK))
	if err != nil {
		return false, err
	}
	match := subtle.ConstantTimeCompare(expectedDK, actualDK) == 1
	return match, nil
}

// DeriveKey derives a cryptographic subkey of length bytes from masterSecret and context info
// using RFC 5869 HKDF-SHA256.
func DeriveKey(masterSecret []byte, info string, length int) ([]byte, error) {
	if len(masterSecret) < 16 {
		return nil, errors.New("security: master secret must be at least 16 bytes")
	}
	if length <= 0 || length > 255*sha256.Size {
		return nil, errors.New("security: invalid derived key length")
	}
	return hkdf.Key(sha256.New, masterSecret, nil, info, length)
}

// AESCipher performs AES-256-GCM authenticated encryption and decryption with optional keyring rotation.
type AESCipher struct {
	aead      cipher.AEAD
	fallbacks []cipher.AEAD
}

// NewAESCipher initializes an AES-256-GCM cipher from a 32-byte key (or derives one via HKDF if >16 bytes).
func NewAESCipher(keyMaterial []byte) (*AESCipher, error) {
	var key []byte
	if len(keyMaterial) == 32 {
		key = make([]byte, 32)
		copy(key, keyMaterial)
	} else {
		var err error
		key, err = DeriveKey(keyMaterial, "rawgo-aes-256-gcm", 32)
		if err != nil {
			return nil, err
		}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &AESCipher{aead: aead}, nil
}

// NewAESCipherRing initializes an AES-256-GCM cipher that encrypts (`Seal`) with primaryKey
// and decrypts (`Open`) using primaryKey first, falling back to previousKeys for zero-downtime key rotation.
func NewAESCipherRing(primaryKey []byte, previousKeys ...[]byte) (*AESCipher, error) {
	primary, err := NewAESCipher(primaryKey)
	if err != nil {
		return nil, err
	}
	for _, prev := range previousKeys {
		if len(prev) == 0 {
			continue
		}
		fb, err := NewAESCipher(prev)
		if err != nil {
			return nil, fmt.Errorf("security: invalid fallback key in AESCipherRing: %w", err)
		}
		primary.fallbacks = append(primary.fallbacks, fb.aead)
	}
	return primary, nil
}

// Seal encrypts and authenticates plaintext with optional additional authenticated data (aad),
// returning a base64url-encoded nonce+ciphertext string.
func (c *AESCipher) Seal(plaintext, aad []byte) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, plaintext, aad)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Open decodes, authenticates, and decrypts an encoded ciphertext string with aad,
// trying the primary key first and any configured fallback keys in order.
func (c *AESCipher) Open(encoded string, aad []byte) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, ErrInvalidToken
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns+c.aead.Overhead() {
		return nil, ErrInvalidToken
	}
	nonce := raw[:ns]
	ciphertext := raw[ns:]
	if plain, err := c.aead.Open(nil, nonce, ciphertext, aad); err == nil {
		return plain, nil
	}
	for _, fb := range c.fallbacks {
		if plain, err := fb.Open(nil, nonce, ciphertext, aad); err == nil {
			return plain, nil
		}
	}
	return nil, ErrInvalidToken
}

// TokenClaims represents verified payload claims inside a signed token.
type TokenClaims struct {
	Subject   string            `json:"sub"`
	IssuedAt  int64             `json:"iat"`
	ExpiresAt int64             `json:"exp"`
	Metadata  map[string]string `json:"meta,omitempty"`
}

// TokenSigner signs and verifies compact HMAC-SHA256 tokens with optional keyring rotation.
type TokenSigner struct {
	key       []byte
	fallbacks [][]byte
}

// NewTokenSigner creates a TokenSigner using secret (must be at least 16 bytes).
func NewTokenSigner(secret []byte) (*TokenSigner, error) {
	derived, err := DeriveKey(secret, "rawgo-hmac-token-signer", 32)
	if err != nil {
		return nil, err
	}
	return &TokenSigner{key: derived}, nil
}

// NewTokenSignerRing creates a TokenSigner that signs with primarySecret and verifies
// against primarySecret or any previousSecrets for zero-downtime secret rotation.
func NewTokenSignerRing(primarySecret []byte, previousSecrets ...[]byte) (*TokenSigner, error) {
	primary, err := NewTokenSigner(primarySecret)
	if err != nil {
		return nil, err
	}
	for _, prev := range previousSecrets {
		if len(prev) == 0 {
			continue
		}
		derived, err := DeriveKey(prev, "rawgo-hmac-token-signer", 32)
		if err != nil {
			return nil, fmt.Errorf("security: invalid fallback secret in TokenSignerRing: %w", err)
		}
		primary.fallbacks = append(primary.fallbacks, derived)
	}
	return primary, nil
}

// Sign produces a compact signed token string for subject valid for ttl.
func (ts *TokenSigner) Sign(subject string, ttl time.Duration, metadata map[string]string) (string, error) {
	if strings.TrimSpace(subject) == "" {
		return "", errors.New("security: token subject cannot be empty")
	}
	now := time.Now().UTC()
	claims := TokenClaims{
		Subject:   subject,
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(ttl).Unix(),
		Metadata:  metadata,
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadJSON)
	mac := hmac.New(sha256.New, ts.key)
	mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64, nil
}

// Verify checks the HMAC signature (against the primary or fallback keys) and expiration of token.
func (ts *TokenSigner) Verify(token string) (*TokenClaims, error) {
	dot := strings.IndexByte(token, '.')
	if dot <= 0 || dot == len(token)-1 {
		return nil, ErrInvalidToken
	}
	payloadB64 := token[:dot]
	sigB64 := token[dot+1:]
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, ErrInvalidToken
	}
	matched := verifyHMACKey(ts.key, payloadB64, sig)
	if !matched {
		for _, fb := range ts.fallbacks {
			if verifyHMACKey(fb, payloadB64, sig) {
				matched = true
				break
			}
		}
	}
	if !matched {
		return nil, ErrInvalidToken
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, ErrInvalidToken
	}
	var claims TokenClaims
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return nil, ErrInvalidToken
	}
	if time.Now().UTC().Unix() > claims.ExpiresAt {
		return nil, ErrInvalidToken
	}
	return &claims, nil
}

func verifyHMACKey(key []byte, payloadB64 string, sig []byte) bool {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payloadB64))
	expected := mac.Sum(nil)
	return subtle.ConstantTimeCompare(sig, expected) == 1
}

// TOTPManager implements RFC 6238 Time-Based One-Time Passwords (TOTP) with clock-skew
// tolerance, bounded replay protection, and one-time recovery codes.
type TOTPManager struct {
	Issuer    string
	Period    int64
	SkewSteps int
	mu        sync.Mutex
	usedCodes map[string]int64
}

// NewTOTPManager creates a TOTPManager for issuer with a 30-second period and +-1 step skew tolerance.
func NewTOTPManager(issuer string) *TOTPManager {
	if strings.TrimSpace(issuer) == "" {
		issuer = "RawGo"
	}
	return &TOTPManager{
		Issuer:    issuer,
		Period:    30,
		SkewSteps: 1,
		usedCodes: make(map[string]int64),
	}
}

// GenerateSecret generates a 160-bit (20-byte) random secret encoded as RFC 4648 Base32 without padding.
func (m *TOTPManager) GenerateSecret() (string, error) {
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
}

// ProvisionURI builds a standard otpauth://totp/ URI suitable for authenticator apps.
func (m *TOTPManager) ProvisionURI(accountName, base32Secret string) string {
	period := m.Period
	if period <= 0 {
		period = 30
	}
	q := url.Values{}
	q.Set("secret", strings.ToUpper(strings.TrimRight(strings.TrimSpace(base32Secret), "=")))
	q.Set("issuer", m.Issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", strconv.FormatInt(period, 10))
	label := url.PathEscape(m.Issuer + ":" + accountName)
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// GenerateCodeAt computes the 6-digit RFC 6238 TOTP code for base32Secret at the given timestamp.
func (m *TOTPManager) GenerateCodeAt(base32Secret string, at time.Time) (string, error) {
	period := m.Period
	if period <= 0 {
		period = 30
	}
	step := at.UTC().Unix() / period
	return generateHOTP(base32Secret, uint64(step))
}

func generateHOTP(base32Secret string, counter uint64) (string, error) {
	clean := strings.ToUpper(strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(base32Secret), " ", ""), "="))
	if clean == "" {
		return "", errors.New("security: empty TOTP secret")
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(clean)
	if err != nil || len(key) < 10 {
		return "", errors.New("security: invalid Base32 TOTP secret")
	}
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binCode := (int(sum[offset]&0x7f) << 24) |
		(int(sum[offset+1]&0xff) << 16) |
		(int(sum[offset+2]&0xff) << 8) |
		int(sum[offset+3]&0xff)
	otp := binCode % 1_000_000
	return fmt.Sprintf("%06d", otp), nil
}

// VerifyCode verifies code against base32Secret at the current UTC time and rejects replayed codes.
func (m *TOTPManager) VerifyCode(base32Secret, code string) bool {
	return m.VerifyCodeAt(base32Secret, code, time.Now().UTC())
}

// VerifyCodeAt verifies code against base32Secret at timestamp at within [-SkewSteps, +SkewSteps]
// and records the consumed code to prevent replay within the active window.
func (m *TOTPManager) VerifyCodeAt(base32Secret, code string, at time.Time) bool {
	cleanCode := strings.TrimSpace(code)
	if len(cleanCode) != 6 {
		return false
	}
	period := m.Period
	if period <= 0 {
		period = 30
	}
	skew := m.SkewSteps
	if skew < 0 {
		skew = 0
	}
	baseStep := at.UTC().Unix() / period

	matched := false
	var matchedStep int64
	for delta := -skew; delta <= skew; delta++ {
		step := baseStep + int64(delta)
		if step < 0 {
			continue
		}
		candidate, err := generateHOTP(base32Secret, uint64(step))
		if err != nil {
			return false
		}
		if subtle.ConstantTimeCompare([]byte(cleanCode), []byte(candidate)) == 1 {
			matched = true
			matchedStep = step
		}
	}
	if !matched {
		return false
	}

	secretSum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(base32Secret))))
	replayKey := hex.EncodeToString(secretSum[:8]) + ":" + cleanCode

	m.mu.Lock()
	defer m.mu.Unlock()
	if prevStep, used := m.usedCodes[replayKey]; used && matchedStep-prevStep <= int64(skew)+1 {
		return false
	}
	if len(m.usedCodes) >= 4096 {
		for k, s := range m.usedCodes {
			if baseStep-s > int64(skew)+2 {
				delete(m.usedCodes, k)
			}
		}
	}
	m.usedCodes[replayKey] = matchedStep
	return true
}

// GenerateRecoveryCodes generates count one-time backup recovery codes (formatted as XXXX-XXXX)
// along with their SHA-256 hex digests for safe persistence.
func GenerateRecoveryCodes(count int) (plainCodes []string, hashedCodes []string, err error) {
	if count <= 0 {
		count = 8
	}
	plainCodes = make([]string, count)
	hashedCodes = make([]string, count)
	for i := 0; i < count; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, nil, err
		}
		rawHex := strings.ToUpper(hex.EncodeToString(b[:]))
		formatted := rawHex[:4] + "-" + rawHex[4:]
		plainCodes[i] = formatted
		sum := sha256.Sum256([]byte(formatted))
		hashedCodes[i] = hex.EncodeToString(sum[:])
	}
	return plainCodes, hashedCodes, nil
}

// VerifyRecoveryCode checks plainCode against hashedCodes in constant time and returns
// the matched index (or -1, false if not matched).
func VerifyRecoveryCode(plainCode string, hashedCodes []string) (int, bool) {
	normalized := strings.ToUpper(strings.TrimSpace(plainCode))
	if normalized == "" {
		return -1, false
	}
	sum := sha256.Sum256([]byte(normalized))
	candidate := hex.EncodeToString(sum[:])
	matchedIdx := -1
	for i, h := range hashedCodes {
		if subtle.ConstantTimeCompare([]byte(candidate), []byte(h)) == 1 {
			matchedIdx = i
		}
	}
	return matchedIdx, matchedIdx >= 0
}

// GeneratePKCE generates an RFC 7636 OAuth2 PKCE code_verifier and its S256 code_challenge.
func GeneratePKCE() (verifier string, challengeS256 string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challengeS256 = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challengeS256, nil
}

// VerifyPKCE verifies an RFC 7636 code_verifier against an S256 code_challenge in constant time.
func VerifyPKCE(verifier, challengeS256 string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || challengeS256 == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	expected := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(expected), []byte(challengeS256)) == 1
}

// SignJWSWithPrivateKey creates a compact RFC 7515 JSON Web Signature (JWS) using EdDSA (ed25519.PrivateKey)
// or ES256 (*ecdsa.PrivateKey on P-256).
func SignJWSWithPrivateKey(payload []byte, priv crypto.PrivateKey) (string, error) {
	switch k := priv.(type) {
	case ed25519.PrivateKey:
		hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","typ":"JWT"}`))
		pl := base64.RawURLEncoding.EncodeToString(payload)
		signingInput := hdr + "." + pl
		sig := ed25519.Sign(k, []byte(signingInput))
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
	case *ecdsa.PrivateKey:
		if k == nil || k.Curve != elliptic.P256() {
			return "", errors.New("security: ES256 requires a P-256 *ecdsa.PrivateKey")
		}
		hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256","typ":"JWT"}`))
		pl := base64.RawURLEncoding.EncodeToString(payload)
		signingInput := hdr + "." + pl
		digest := sha256.Sum256([]byte(signingInput))
		r, s, err := ecdsa.Sign(rand.Reader, k, digest[:])
		if err != nil {
			return "", err
		}
		var rawSig [64]byte
		r.FillBytes(rawSig[:32])
		s.FillBytes(rawSig[32:])
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(rawSig[:]), nil
	default:
		return "", errors.New("security: unsupported JWS private key type")
	}
}

// VerifyJWSWithPublicKey verifies a compact RFC 7515 JWS token against an ed25519.PublicKey (EdDSA)
// or *ecdsa.PublicKey (ES256) and returns the verified payload bytes.
func VerifyJWSWithPublicKey(token string, pub crypto.PublicKey) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrInvalidToken
	}
	hdrJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrInvalidToken
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil {
		return nil, ErrInvalidToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidToken
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrInvalidToken
	}
	signingInput := []byte(parts[0] + "." + parts[1])

	switch k := pub.(type) {
	case ed25519.PublicKey:
		if hdr.Alg != "EdDSA" || len(k) != ed25519.PublicKeySize {
			return nil, ErrInvalidToken
		}
		if !ed25519.Verify(k, signingInput, sig) {
			return nil, ErrInvalidToken
		}
		return payload, nil
	case *ecdsa.PublicKey:
		if hdr.Alg != "ES256" || k == nil || k.Curve != elliptic.P256() || len(sig) != 64 {
			return nil, ErrInvalidToken
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		digest := sha256.Sum256(signingInput)
		if !ecdsa.Verify(k, digest[:], r, s) {
			return nil, ErrInvalidToken
		}
		return payload, nil
	default:
		return nil, ErrInvalidToken
	}
}

type ctxKey int

const (
	csrfTokenCtxKey ctxKey = 1
	principalCtxKey ctxKey = 2
)

// CSRFTokenFromContext returns the active CSRF token for the request, or "".
func CSRFTokenFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if tok, ok := ctx.Value(csrfTokenCtxKey).(string); ok {
		return tok
	}
	return ""
}

// MaskedCSRFTokenFromContext returns a BREACH-resistant one-time-pad XOR-masked
// representation of the active CSRF token for embedding in compressed HTML responses.
func MaskedCSRFTokenFromContext(ctx context.Context) string {
	raw := CSRFTokenFromContext(ctx)
	if raw == "" {
		return ""
	}
	masked, err := MaskCSRFToken(raw)
	if err != nil {
		return raw
	}
	return masked
}

// MaskCSRFToken applies a random one-time-pad XOR mask ("m1.<padB64>.<xoredB64>")
// to rawToken to defeat BREACH compression side-channel attacks on rendered HTML forms.
func MaskCSRFToken(rawToken string) (string, error) {
	if rawToken == "" {
		return "", ErrCSRFInvalid
	}
	rawBytes := []byte(rawToken)
	pad := make([]byte, len(rawBytes))
	if _, err := rand.Read(pad); err != nil {
		return "", err
	}
	xored := make([]byte, len(rawBytes))
	for i := range rawBytes {
		xored[i] = rawBytes[i] ^ pad[i]
	}
	return "m1." + base64.RawURLEncoding.EncodeToString(pad) + "." + base64.RawURLEncoding.EncodeToString(xored), nil
}

// UnmaskCSRFToken reverses a "m1.<padB64>.<xoredB64>" BREACH mask, or returns token
// unchanged if it is an unmasked signed token.
func UnmaskCSRFToken(token string) string {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, "m1.") {
		return token
	}
	rest := token[3:]
	dot := strings.IndexByte(rest, '.')
	if dot <= 0 || dot == len(rest)-1 {
		return ""
	}
	pad, err1 := base64.RawURLEncoding.DecodeString(rest[:dot])
	xored, err2 := base64.RawURLEncoding.DecodeString(rest[dot+1:])
	if err1 != nil || err2 != nil || len(pad) == 0 || len(pad) > 512 || len(pad) != len(xored) {
		return ""
	}
	out := make([]byte, len(pad))
	for i := range pad {
		out[i] = pad[i] ^ xored[i]
	}
	return string(out)
}

// CSRFOptions configures CSRF protection middleware.
type CSRFOptions struct {
	Secret            []byte
	CookieName        string
	FormField         string
	HeaderName        string
	SecureCookie      bool
	TrustedOrigins    []string
	EnforceSameOrigin bool
	MaxBodyBytes      int64
	Auditor           *SecurityAuditor
	ErrorHandler      func(w http.ResponseWriter, r *http.Request, err error)
}

// CSRFProtector generates and verifies HMAC-signed CSRF tokens (both raw and BREACH-masked)
// and enforces Fetch Metadata (Sec-Fetch-Site) and Origin boundaries on state-changing requests.
type CSRFProtector struct {
	key               []byte
	cookieName        string
	formField         string
	headerName        string
	secureCookie      bool
	trustedOrigins    map[string]bool
	enforceSameOrigin bool
	maxBodyBytes      int64
	auditor           *SecurityAuditor
	errorHandler      func(w http.ResponseWriter, r *http.Request, err error)
}

// NewCSRFProtector creates a CSRFProtector.
func NewCSRFProtector(opts CSRFOptions) (*CSRFProtector, error) {
	key, err := DeriveKey(opts.Secret, "rawgo-csrf-protector", 32)
	if err != nil {
		return nil, err
	}
	cookieName := opts.CookieName
	if cookieName == "" {
		cookieName = "rawgo_csrf"
	}
	formField := opts.FormField
	if formField == "" {
		formField = "_csrf"
	}
	headerName := opts.HeaderName
	if headerName == "" {
		headerName = "X-CSRF-Token"
	}
	trusted := make(map[string]bool, len(opts.TrustedOrigins))
	for _, o := range opts.TrustedOrigins {
		trusted[strings.ToLower(strings.TrimSpace(o))] = true
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 8 << 20 // 8 MiB default form/multipart parse cap
	}
	errH := opts.ErrorHandler
	if errH == nil {
		errH = func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "Forbidden: invalid or missing CSRF token", http.StatusForbidden)
		}
	}
	return &CSRFProtector{
		key:               key,
		cookieName:        cookieName,
		formField:         formField,
		headerName:        headerName,
		secureCookie:      opts.SecureCookie,
		trustedOrigins:    trusted,
		enforceSameOrigin: opts.EnforceSameOrigin,
		maxBodyBytes:      maxBody,
		auditor:           opts.Auditor,
		errorHandler:      errH,
	}, nil
}

func (c *CSRFProtector) issueToken() (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	nonceB64 := base64.RawURLEncoding.EncodeToString(nonce)
	sig := c.signNonce(nonceB64)
	return nonceB64 + "." + sig, nil
}

func (c *CSRFProtector) signNonce(nonceB64 string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(nonceB64))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c *CSRFProtector) validSignedToken(token string) bool {
	dot := strings.IndexByte(token, '.')
	if dot <= 0 || dot == len(token)-1 {
		return false
	}
	nonceB64 := token[:dot]
	sigB64 := token[dot+1:]
	expected := c.signNonce(nonceB64)
	return subtle.ConstantTimeCompare([]byte(sigB64), []byte(expected)) == 1
}

// VerifyTokens validates a submitted token (raw or BREACH-masked) against cookieToken in constant time.
func (c *CSRFProtector) VerifyTokens(cookieToken, submittedToken string) bool {
	unmaskedCookie := UnmaskCSRFToken(cookieToken)
	unmaskedSubmitted := UnmaskCSRFToken(submittedToken)
	if unmaskedCookie == "" || unmaskedSubmitted == "" {
		return false
	}
	if !c.validSignedToken(unmaskedCookie) || !c.validSignedToken(unmaskedSubmitted) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(unmaskedSubmitted), []byte(unmaskedCookie)) == 1
}

func (c *CSRFProtector) isAllowedOrigin(r *http.Request, origin string) bool {
	if origin == "null" {
		return false
	}
	if c.trustedOrigins[origin] {
		return true
	}
	if c.enforceSameOrigin {
		reqHost := strings.ToLower(strings.TrimSpace(r.Host))
		if reqHost != "" && (origin == "https://"+reqHost || origin == "http://"+reqHost) {
			return true
		}
	}
	return false
}

func (c *CSRFProtector) reject(w http.ResponseWriter, r *http.Request, reason string) {
	if c.auditor != nil {
		c.auditor.Record(SecurityEvent{
			Category:      EventCSRFFailure,
			Control:       "csrf_protector",
			Outcome:       OutcomeDeny,
			Mode:          ModeEnforce,
			Reason:        reason,
			Method:        r.Method,
			Path:          r.URL.Path,
			TenantID:      TenantIDFromContext(r.Context()),
			CorrelationID: CorrelationIDFromContext(r.Context()),
		})
	}
	c.errorHandler(w, r, ErrCSRFInvalid)
}

// Middleware returns an http.Handler middleware enforcing CSRF protection on unsafe methods.
func (c *CSRFProtector) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cookieToken string
		if ck, err := r.Cookie(c.cookieName); err == nil && c.validSignedToken(ck.Value) {
			cookieToken = ck.Value
		}
		if cookieToken == "" {
			var err error
			cookieToken, err = c.issueToken()
			if err != nil {
				http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name:     c.cookieName,
				Value:    cookieToken,
				Path:     "/",
				HttpOnly: true,
				Secure:   c.secureCookie,
				SameSite: http.SameSiteLaxMode,
			})
		}

		ctx := context.WithValue(r.Context(), csrfTokenCtxKey, cookieToken)
		r = r.WithContext(ctx)

		if isSafeMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}

		// Check Fetch Metadata Sec-Fetch-Site header if present
		if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
			if sfs != "same-origin" && sfs != "none" {
				c.reject(w, r, "cross_site_sec_fetch_site")
				return
			}
		}

		// Reject sandboxed "Origin: null" unconditionally, and enforce Origin against TrustedOrigins / same-origin when configured
		if origin := strings.ToLower(strings.TrimSpace(r.Header.Get("Origin"))); origin != "" {
			if origin == "null" {
				c.reject(w, r, "null_origin_forbidden")
				return
			}
			if (len(c.trustedOrigins) > 0 || c.enforceSameOrigin) && !c.isAllowedOrigin(r, origin) {
				c.reject(w, r, "untrusted_origin")
				return
			}
		}

		submitted := strings.TrimSpace(r.Header.Get(c.headerName))
		if submitted == "" {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, c.maxBodyBytes)
			}
			ct := strings.ToLower(r.Header.Get("Content-Type"))
			if strings.HasPrefix(ct, "multipart/form-data") {
				_ = r.ParseMultipartForm(c.maxBodyBytes)
			} else {
				_ = r.ParseForm()
			}
			submitted = strings.TrimSpace(r.FormValue(c.formField))
			if submitted == "" && c.formField != "_token" {
				submitted = strings.TrimSpace(r.FormValue("_token"))
			}
		}
		if !c.VerifyTokens(cookieToken, submitted) {
			c.reject(w, r, "missing_or_mismatched_csrf_token")
			return
		}

		next.ServeHTTP(w, r)
	})
}

func isSafeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	default:
		return false
	}
}

// SecurityHeadersOptions configures HTTP response security headers.
type SecurityHeadersOptions struct {
	ContentSecurityPolicy     string
	FrameOptions              string
	ReferrerPolicy            string
	PermissionsPolicy         string
	HSTSMaxAgeSeconds         int
	HSTSIncludeSubDomains     bool
	HSTSPreload               bool
	ForceHSTS                 bool
	CrossOriginOpenerPolicy   string
	CrossOriginResourcePolicy string
	CrossOriginEmbedderPolicy string
	EnableCSPNonce            bool
	ReportOnly                bool
}

// SecurityHeadersMiddleware sets defensive HTTP security headers on every response.
func SecurityHeadersMiddleware(opts SecurityHeadersOptions) func(http.Handler) http.Handler {
	baseCSP := opts.ContentSecurityPolicy
	if baseCSP == "" {
		baseCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
	}
	frame := opts.FrameOptions
	if frame == "" {
		frame = "DENY"
	}
	ref := opts.ReferrerPolicy
	if ref == "" {
		ref = "strict-origin-when-cross-origin"
	}
	perm := opts.PermissionsPolicy
	if perm == "" {
		perm = "camera=(), microphone=(), geolocation=()"
	}

	var hstsValue string
	if opts.HSTSMaxAgeSeconds > 0 {
		hstsValue = "max-age=" + strconv.Itoa(opts.HSTSMaxAgeSeconds)
		if opts.HSTSIncludeSubDomains {
			hstsValue += "; includeSubDomains"
		}
		if opts.HSTSPreload {
			hstsValue += "; preload"
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			activeCSP := baseCSP

			if opts.EnableCSPNonce {
				nonceBytes := make([]byte, 16)
				if _, err := rand.Read(nonceBytes); err == nil {
					nonce := base64.RawStdEncoding.EncodeToString(nonceBytes)
					r = r.WithContext(WithCSPNonce(r.Context(), nonce))
					if strings.Contains(activeCSP, "script-src ") {
						activeCSP = strings.Replace(activeCSP, "script-src ", "script-src 'nonce-"+nonce+"' ", 1)
					} else {
						activeCSP += "; script-src 'nonce-" + nonce + "'"
					}
					if h.Get("Cache-Control") == "" {
						h.Set("Cache-Control", "no-store")
					}
				}
			}

			if opts.ReportOnly {
				h.Set("Content-Security-Policy-Report-Only", activeCSP)
			}
			h.Set("Content-Security-Policy", activeCSP)
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", frame)
			h.Set("Referrer-Policy", ref)
			h.Set("Permissions-Policy", perm)

			if hstsValue != "" && (opts.ForceHSTS || r.TLS != nil || (r.URL != nil && strings.EqualFold(r.URL.Scheme, "https"))) {
				h.Set("Strict-Transport-Security", hstsValue)
			}
			if opts.CrossOriginOpenerPolicy != "" {
				h.Set("Cross-Origin-Opener-Policy", opts.CrossOriginOpenerPolicy)
			}
			if opts.CrossOriginResourcePolicy != "" {
				h.Set("Cross-Origin-Resource-Policy", opts.CrossOriginResourcePolicy)
			}
			if opts.CrossOriginEmbedderPolicy != "" {
				h.Set("Cross-Origin-Embedder-Policy", opts.CrossOriginEmbedderPolicy)
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RateLimiter implements a bounded token-bucket / fixed-window rate limiter per client key.
type RateLimiter struct {
	mu          sync.Mutex
	buckets     map[string]*rateBucket
	limit       int
	window      time.Duration
	maxTracked  int
	keyExtractor func(r *http.Request) string
}

type rateBucket struct {
	count   int
	resetAt time.Time
}

// NewRateLimiter creates a RateLimiter allowing limit requests per window per key,
// tracking at most maxTracked keys concurrently.
func NewRateLimiter(limit int, window time.Duration, maxTracked int) *RateLimiter {
	if limit <= 0 {
		limit = 60
	}
	if window <= 0 {
		window = time.Minute
	}
	if maxTracked <= 0 {
		maxTracked = 4096
	}
	return &RateLimiter{
		buckets:    make(map[string]*rateBucket),
		limit:      limit,
		window:     window,
		maxTracked: maxTracked,
		keyExtractor: func(r *http.Request) string {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err == nil && host != "" {
				return host
			}
			return r.RemoteAddr
		},
	}
}

// Allow reports whether key is allowed to proceed at the current instant and returns
// the remaining quota and reset duration.
func (rl *RateLimiter) Allow(key string) (bool, int, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	b, ok := rl.buckets[key]
	if !ok || !now.Before(b.resetAt) {
		if !ok && len(rl.buckets) >= rl.maxTracked {
			rl.evictExpiredOrOldest(now)
		}
		b = &rateBucket{
			count:   1,
			resetAt: now.Add(rl.window),
		}
		rl.buckets[key] = b
		return true, rl.limit - 1, rl.window
	}
	if b.count >= rl.limit {
		return false, 0, b.resetAt.Sub(now)
	}
	b.count++
	return true, rl.limit - b.count, b.resetAt.Sub(now)
}

func (rl *RateLimiter) evictExpiredOrOldest(now time.Time) {
	var oldestKey string
	var oldestTime time.Time
	for k, b := range rl.buckets {
		if !now.Before(b.resetAt) {
			delete(rl.buckets, k)
			return
		}
		if oldestKey == "" || b.resetAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.resetAt
		}
	}
	if oldestKey != "" {
		delete(rl.buckets, oldestKey)
	}
}

// Middleware returns an http.Handler middleware enforcing the rate limit.
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := rl.keyExtractor(r)
		allowed, _, retryAfter := rl.Allow(key)
		if !allowed {
			secs := int(retryAfter.Seconds())
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Principal represents an authenticated user or service identity.
type Principal struct {
	ID         string            `json:"id"`
	Username   string            `json:"username"`
	Email      string            `json:"email"`
	Roles      []string          `json:"roles"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// HasRole reports whether Principal holds the specified role.
func (p *Principal) HasRole(role string) bool {
	if p == nil {
		return false
	}
	for _, r := range p.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// WithPrincipal binds an authenticated Principal to ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalCtxKey, p)
}

// PrincipalFromContext retrieves the authenticated Principal from ctx.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	if ctx == nil {
		return nil, false
	}
	p, ok := ctx.Value(principalCtxKey).(*Principal)
	return p, ok && p != nil && p.ID != ""
}

// PolicyFunc evaluates whether Principal p is permitted to perform an action on resource.
type PolicyFunc func(ctx context.Context, p *Principal, resource any) bool

// Gate manages role permissions (RBAC) and resource-level authorization policies.
type Gate struct {
	mu              sync.RWMutex
	rolePermissions map[string]map[string]bool
	policies        map[string]PolicyFunc
	superAdminRole  string
}

// NewGate creates a new authorization Gate. If superAdminRole is non-empty, principals
// with that role are granted access by default unless a policy explicitly evaluates otherwise.
func NewGate(superAdminRole string) *Gate {
	return &Gate{
		rolePermissions: make(map[string]map[string]bool),
		policies:        make(map[string]PolicyFunc),
		superAdminRole:  superAdminRole,
	}
}

// GrantRolePermissions assigns one or more action permissions to role.
func (g *Gate) GrantRolePermissions(role string, permissions ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.rolePermissions[role] == nil {
		g.rolePermissions[role] = make(map[string]bool)
	}
	for _, perm := range permissions {
		g.rolePermissions[role][perm] = true
	}
}

// DefinePolicy registers a resource-aware policy function for action.
func (g *Gate) DefinePolicy(action string, fn PolicyFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.policies[action] = fn
}

// Allows reports whether p is authorized for action on resource.
func (g *Gate) Allows(ctx context.Context, p *Principal, action string, resource any) bool {
	if p == nil || p.ID == "" {
		return false
	}
	g.mu.RLock()
	policy := g.policies[action]
	superRole := g.superAdminRole
	hasRolePerm := false
	for _, r := range p.Roles {
		if perms := g.rolePermissions[r]; perms != nil && perms[action] {
			hasRolePerm = true
			break
		}
	}
	g.mu.RUnlock()

	if policy != nil {
		return policy(ctx, p, resource)
	}
	if superRole != "" && p.HasRole(superRole) {
		return true
	}
	return hasRolePerm
}

// Authorize returns nil if p is permitted to perform action on resource,
// ErrUnauthenticated if p is nil/unauthenticated, or ErrForbidden if denied.
func (g *Gate) Authorize(ctx context.Context, p *Principal, action string, resource any) error {
	if p == nil || p.ID == "" {
		return ErrUnauthenticated
	}
	if !g.Allows(ctx, p, action, resource) {
		return ErrForbidden
	}
	return nil
}

// RequireAuthMiddleware ensures a Principal is present in the request context.
// If loginRedirectURL is non-empty and the client accepts HTML, unauthenticated GET
// requests redirect to loginRedirectURL; otherwise 401 Unauthorized is returned.
func RequireAuthMiddleware(loginRedirectURL string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := PrincipalFromContext(r.Context()); !ok {
				if loginRedirectURL != "" && r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
					http.Redirect(w, r, loginRedirectURL, http.StatusSeeOther)
					return
				}
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequirePermissionMiddleware enforces that the request Principal satisfies Gate.Allows(action, nil).
func (g *Gate) RequirePermissionMiddleware(action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, _ := PrincipalFromContext(r.Context())
			err := g.Authorize(r.Context(), p, action, nil)
			if errors.Is(err, ErrUnauthenticated) {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			if err != nil {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
