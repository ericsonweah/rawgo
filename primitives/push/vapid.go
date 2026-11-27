package push

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"
)

// VAPIDKey represents an application server's NIST P-256 signing key pair for
// RFC 8292 Voluntary Application Server Identification (VAPID).
//
// Private key material is never exported by String(), GoString(), LogValue(), or MarshalJSON().
type VAPIDKey struct {
	keyID      string
	thumbprint string
	privKey    *ecdsa.PrivateKey
	privBytes  []byte // 32-byte big-endian scalar D
	pubBytes   []byte // 65-byte uncompressed point (0x04 || X || Y)
	pubB64     string // base64url (unpadded) of pubBytes
	createdAt  time.Time
	expiresAt  time.Time
}

// GenerateVAPIDKey generates a new cryptographically random P-256 VAPID key pair.
func GenerateVAPIDKey() (*VAPIDKey, error) {
	var scalar [32]byte
	ecdhKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("%w: generate P-256 key: %v", ErrInvalidVAPIDKey, err)
	}
	copy(scalar[:], ecdhKey.Bytes())
	return NewVAPIDKeyFromScalar(scalar[:], "")
}

// NewVAPIDKeyFromScalar constructs a validated P-256 VAPIDKey from a 32-byte big-endian private scalar.
// If keyID is empty, a deterministic ID ("vapid_" + first 12 chars of the RFC 7638 JWK thumbprint) is assigned.
func NewVAPIDKeyFromScalar(privScalar []byte, keyID string) (*VAPIDKey, error) {
	if len(privScalar) != 32 {
		return nil, fmt.Errorf("%w: private key scalar must be 32 bytes, got %d", ErrInvalidVAPIDKey, len(privScalar))
	}
	ecdhPriv, err := ecdh.P256().NewPrivateKey(privScalar)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid P-256 private scalar: %v", ErrInvalidVAPIDKey, err)
	}
	pubBytes := ecdhPriv.PublicKey().Bytes()
	if len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		return nil, fmt.Errorf("%w: unexpected P-256 public key encoding", ErrInvalidVAPIDKey)
	}

	x := new(big.Int).SetBytes(pubBytes[1:33])
	y := new(big.Int).SetBytes(pubBytes[33:65])
	d := new(big.Int).SetBytes(privScalar)

	curve := elliptic.P256()
	if d.Sign() <= 0 || d.Cmp(curve.Params().N) >= 0 {
		return nil, fmt.Errorf("%w: private scalar out of P-256 curve order", ErrInvalidVAPIDKey)
	}

	ecPriv := &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{
			Curve: curve,
			X:     x,
			Y:     y,
		},
		D: d,
	}

	privCopy := make([]byte, 32)
	copy(privCopy, privScalar)
	pubCopy := make([]byte, 65)
	copy(pubCopy, pubBytes)

	tp := computeP256JWKThumbprint(pubCopy[1:33], pubCopy[33:65])
	cleanID := strings.TrimSpace(keyID)
	if cleanID == "" {
		cleanID = "vapid_" + tp[:12]
	}

	return &VAPIDKey{
		keyID:      cleanID,
		thumbprint: tp,
		privKey:    ecPriv,
		privBytes:  privCopy,
		pubBytes:   pubCopy,
		pubB64:     base64.RawURLEncoding.EncodeToString(pubCopy),
		createdAt:  time.Now().UTC(),
	}, nil
}

// ParseVAPIDKeys parses a base64url-encoded 32-byte P-256 private key and an optional
// base64url-encoded 65-byte uncompressed public key. If publicKeyB64 is non-empty,
// it verifies in constant time that the supplied public key matches the private key.
func ParseVAPIDKeys(privateKeyB64, publicKeyB64, keyID string) (*VAPIDKey, error) {
	privRaw, err := decodeBase64Flexible(privateKeyB64)
	if err != nil {
		return nil, fmt.Errorf("%w: decode private key: %v", ErrInvalidVAPIDKey, err)
	}
	vk, err := NewVAPIDKeyFromScalar(privRaw, keyID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(publicKeyB64) != "" {
		pubRaw, err := decodeBase64Flexible(publicKeyB64)
		if err != nil {
			return nil, fmt.Errorf("%w: decode public key: %v", ErrInvalidVAPIDKey, err)
		}
		if len(pubRaw) != 65 || subtle.ConstantTimeCompare(vk.pubBytes, pubRaw) != 1 {
			return nil, fmt.Errorf("%w: supplied public key does not match private key", ErrVAPIDKeyMismatch)
		}
	}
	return vk, nil
}

// ParseVAPIDPEM parses a PEM-encoded PKCS#8 or SEC1 EC P-256 private key into a VAPIDKey.
func ParseVAPIDPEM(pemBytes []byte, keyID string) (*VAPIDKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("%w: no PEM block found", ErrInvalidVAPIDKey)
	}
	var ecKey *ecdsa.PrivateKey
	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		k, ok := parsed.(*ecdsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("%w: PKCS#8 key is not an ECDSA private key", ErrInvalidVAPIDKey)
		}
		ecKey = k
	} else if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		ecKey = k
	} else {
		return nil, fmt.Errorf("%w: unsupported PEM private key format", ErrInvalidVAPIDKey)
	}
	if ecKey.Curve != elliptic.P256() || ecKey.D == nil {
		return nil, fmt.Errorf("%w: PEM key is not on NIST P-256 curve", ErrInvalidVAPIDKey)
	}
	if ecKey.D.Sign() <= 0 || ecKey.D.Cmp(elliptic.P256().Params().N) >= 0 {
		return nil, fmt.Errorf("%w: PEM scalar out of P-256 order", ErrInvalidVAPIDKey)
	}
	var scalar [32]byte
	ecKey.D.FillBytes(scalar[:])
	return NewVAPIDKeyFromScalar(scalar[:], keyID)
}

// ExportPrivateKeyPEM encodes the VAPID private key as a PKCS#8 PEM block.
// Handle the returned bytes as secret material.
func (k *VAPIDKey) ExportPrivateKeyPEM() ([]byte, error) {
	if k == nil || k.privKey == nil {
		return nil, ErrInvalidVAPIDKey
	}
	der, err := x509.MarshalPKCS8PrivateKey(k.privKey)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal PKCS#8: %v", ErrInvalidVAPIDKey, err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// ExportPublicKeyPEM encodes the VAPID public key as a PKIX PUBLIC KEY PEM block.
func (k *VAPIDKey) ExportPublicKeyPEM() ([]byte, error) {
	if k == nil || k.privKey == nil {
		return nil, ErrInvalidVAPIDKey
	}
	der, err := x509.MarshalPKIXPublicKey(&k.privKey.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal PKIX public key: %v", ErrInvalidVAPIDKey, err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// ParseVAPIDJWK parses a JSON Web Key (RFC 7517) containing a P-256 private key ("kty":"EC", "crv":"P-256", "x", "y", "d").
func ParseVAPIDJWK(jwkBytes []byte) (*VAPIDKey, error) {
	var raw struct {
		Kty string `json:"kty"`
		Crv string `json:"crv"`
		Kid string `json:"kid"`
		X   string `json:"x"`
		Y   string `json:"y"`
		D   string `json:"d"`
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(jwkBytes)))
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%w: invalid JWK JSON: %v", ErrInvalidVAPIDKey, err)
	}
	if raw.Kty != "EC" || raw.Crv != "P-256" {
		return nil, fmt.Errorf("%w: JWK must have kty=EC and crv=P-256", ErrInvalidVAPIDKey)
	}
	dBytes, err := decodeBase64Flexible(raw.D)
	if err != nil || len(dBytes) != 32 {
		return nil, fmt.Errorf("%w: JWK 'd' must be 32-byte base64url scalar", ErrInvalidVAPIDKey)
	}
	xBytes, err := decodeBase64Flexible(raw.X)
	if err != nil || len(xBytes) != 32 {
		return nil, fmt.Errorf("%w: JWK 'x' must be 32-byte base64url coordinate", ErrInvalidVAPIDKey)
	}
	yBytes, err := decodeBase64Flexible(raw.Y)
	if err != nil || len(yBytes) != 32 {
		return nil, fmt.Errorf("%w: JWK 'y' must be 32-byte base64url coordinate", ErrInvalidVAPIDKey)
	}

	vk, err := NewVAPIDKeyFromScalar(dBytes, raw.Kid)
	if err != nil {
		return nil, err
	}
	var expectedPub [65]byte
	expectedPub[0] = 0x04
	copy(expectedPub[1:33], xBytes)
	copy(expectedPub[33:65], yBytes)
	if subtle.ConstantTimeCompare(vk.pubBytes, expectedPub[:]) != 1 {
		return nil, fmt.Errorf("%w: JWK (x, y) coordinates do not match private scalar 'd'", ErrVAPIDKeyMismatch)
	}
	return vk, nil
}

// PublicJWK returns the public RFC 7517 JWK representation (safe to share with clients).
func (k *VAPIDKey) PublicJWK() map[string]string {
	if k == nil || len(k.pubBytes) != 65 {
		return nil
	}
	return map[string]string{
		"kty": "EC",
		"crv": "P-256",
		"kid": k.keyID,
		"x":   base64.RawURLEncoding.EncodeToString(k.pubBytes[1:33]),
		"y":   base64.RawURLEncoding.EncodeToString(k.pubBytes[33:65]),
	}
}

// KeyID returns the key's identifier.
func (k *VAPIDKey) KeyID() string {
	if k == nil {
		return ""
	}
	return k.keyID
}

// WithKeyID returns a shallow copy of k with an explicit KeyID.
func (k *VAPIDKey) WithKeyID(id string) *VAPIDKey {
	if k == nil {
		return nil
	}
	cp := *k
	cp.keyID = strings.TrimSpace(id)
	return &cp
}

// Thumbprint returns the RFC 7638 SHA-256 JWK thumbprint (base64url) of the public key.
func (k *VAPIDKey) Thumbprint() string {
	if k == nil {
		return ""
	}
	return k.thumbprint
}

// PublicKeyBase64URL returns the 65-byte uncompressed P-256 public key encoded in
// unpadded base64url format (used for browser PushManager.subscribe applicationServerKey
// and the RFC 8292 "k=" parameter).
func (k *VAPIDKey) PublicKeyBase64URL() string {
	if k == nil {
		return ""
	}
	return k.pubB64
}

// PublicKeyBytes returns a copy of the 65-byte uncompressed P-256 public key (0x04 || X || Y).
func (k *VAPIDKey) PublicKeyBytes() []byte {
	if k == nil {
		return nil
	}
	out := make([]byte, len(k.pubBytes))
	copy(out, k.pubBytes)
	return out
}

// PrivateKeyBase64URL exports the raw 32-byte private key scalar in unpadded base64url.
// Handle the returned string as secret material; never log it.
func (k *VAPIDKey) PrivateKeyBase64URL() string {
	if k == nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(k.privBytes)
}

// MatchesIdentifier reports whether id matches the key's KeyID, RFC 7638 Thumbprint,
// or PublicKeyBase64URL.
func (k *VAPIDKey) MatchesIdentifier(id string) bool {
	if k == nil {
		return false
	}
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return false
	}
	return trimmed == k.keyID || trimmed == k.thumbprint || trimmed == k.pubB64
}

// String redacts the private key scalar and formats only safe public metadata.
func (k *VAPIDKey) String() string {
	if k == nil {
		return "VAPIDKey(<nil>)"
	}
	return fmt.Sprintf("VAPIDKey{kid=%q thumbprint=%q pub=%q priv=[REDACTED]}", k.keyID, k.thumbprint, k.pubB64)
}

// GoString implements fmt.GoStringer with private key redaction.
func (k *VAPIDKey) GoString() string {
	return k.String()
}

// LogValue implements slog.LogValuer with private key redaction.
func (k *VAPIDKey) LogValue() slog.Value {
	if k == nil {
		return slog.StringValue("<nil>")
	}
	return slog.GroupValue(
		slog.String("key_id", k.keyID),
		slog.String("thumbprint", k.thumbprint),
		slog.String("public_key", k.pubB64),
		slog.String("private_key", "[REDACTED]"),
	)
}

func computeP256JWKThumbprint(xBytes, yBytes []byte) string {
	canonical := fmt.Sprintf(
		`{"crv":"P-256","kty":"EC","x":"%s","y":"%s"}`,
		base64.RawURLEncoding.EncodeToString(xBytes),
		base64.RawURLEncoding.EncodeToString(yBytes),
	)
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// VAPIDKeyRing manages an active primary VAPID signing key along with optional
// historical keys during key rotation.
//
// Rotation Semantics:
// Because browser PushManager.subscribe({ applicationServerKey }) binds each subscription
// endpoint at the push service to the exact VAPID public key used at subscription time:
//  1. Keeping the previous VAPIDKey in VAPIDKeyRing allows existing subscriptions (whose
//     Subscription.VAPIDKeyID matches the previous key's KeyID, Thumbprint, or PublicKeyBase64URL)
//     to continue receiving notifications signed with that key.
//  2. New browser subscriptions should be created with Primary().PublicKeyBase64URL() and
//     stored with Subscription.VAPIDKeyID = Primary().KeyID().
//  3. Once a historical VAPID key is removed from VAPIDKeyRing, any remaining subscription
//     bound to that retired key fails pre-transmission validation with ErrVAPIDKeyMismatch
//     and DeliveryResult{ShouldResubscribe: true}, signaling that the browser must resubscribe.
type VAPIDKeyRing struct {
	mu        sync.RWMutex
	primaryID string
	keys      map[string]*VAPIDKey
	order     []string
}

// NewVAPIDKeyRing creates a VAPIDKeyRing with the required primary key and any optional historical keys.
func NewVAPIDKeyRing(primary *VAPIDKey, historical ...*VAPIDKey) (*VAPIDKeyRing, error) {
	if primary == nil || primary.privKey == nil {
		return nil, fmt.Errorf("%w: primary VAPID key is required", ErrInvalidVAPIDKey)
	}
	r := &VAPIDKeyRing{
		primaryID: primary.KeyID(),
		keys:      make(map[string]*VAPIDKey, 1+len(historical)),
	}
	r.addKeyLocked(primary)
	for _, h := range historical {
		if h != nil && h.privKey != nil {
			r.addKeyLocked(h)
		}
	}
	return r, nil
}

func (r *VAPIDKeyRing) addKeyLocked(k *VAPIDKey) {
	if _, exists := r.keys[k.KeyID()]; !exists {
		r.order = append(r.order, k.KeyID())
	}
	r.keys[k.KeyID()] = k
}

// Primary returns the current primary VAPID signing key used for new subscriptions.
func (r *VAPIDKeyRing) Primary() *VAPIDKey {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.keys[r.primaryID]
}

// AddKey registers an additional VAPID key in the ring and optionally promotes it to primary.
func (r *VAPIDKeyRing) AddKey(k *VAPIDKey, makePrimary bool) error {
	if k == nil || k.privKey == nil {
		return ErrInvalidVAPIDKey
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addKeyLocked(k)
	if makePrimary {
		r.primaryID = k.KeyID()
	}
	return nil
}

// RemoveKey removes a retired key by ID (cannot remove the active primary key).
func (r *VAPIDKeyRing) RemoveKey(keyID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if keyID == r.primaryID {
		return fmt.Errorf("%w: cannot remove active primary VAPID key %q", ErrInvalidConfig, keyID)
	}
	delete(r.keys, keyID)
	for i, id := range r.order {
		if id == keyID {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	return nil
}

// ResolveKey selects the appropriate VAPID signing key for sub and optional requiredKeyID.
// If a specific key ID is requested by the message or bound on the subscription, ResolveKey
// looks up the matching key in the ring; if not found, it returns ErrVAPIDKeyMismatch so the
// caller knows browser resubscription is required.
func (r *VAPIDKeyRing) ResolveKey(sub Subscription, requiredKeyID string) (*VAPIDKey, error) {
	if r == nil {
		return nil, ErrInvalidVAPIDKey
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	targetID := strings.TrimSpace(requiredKeyID)
	if targetID == "" {
		targetID = strings.TrimSpace(sub.VAPIDKeyID)
	}
	if targetID == "" {
		primary := r.keys[r.primaryID]
		if primary == nil {
			return nil, ErrInvalidVAPIDKey
		}
		return primary, nil
	}
	for _, id := range r.order {
		if k, ok := r.keys[id]; ok && k.MatchesIdentifier(targetID) {
			return k, nil
		}
	}
	return nil, fmt.Errorf("%w: key %q is not in active or historical VAPID key ring (browser resubscription required)", ErrVAPIDKeyMismatch, targetID)
}

// ValidateVAPIDSubject validates the RFC 8292 §2.1 "sub" claim URI.
// When non-empty, it must be a valid "mailto:" URI or an "https:" URI without credentials or fragments.
func ValidateVAPIDSubject(sub string) error {
	trimmed := strings.TrimSpace(sub)
	if trimmed == "" {
		return fmt.Errorf("%w: VAPID subject URI is required", ErrInvalidVAPIDSubject)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] <= 0x20 || trimmed[i] >= 0x7f {
			return fmt.Errorf("%w: subject contains whitespace or control characters", ErrInvalidVAPIDSubject)
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return fmt.Errorf("%w: malformed subject URI", ErrInvalidVAPIDSubject)
	}
	switch strings.ToLower(u.Scheme) {
	case "mailto":
		if u.Opaque == "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("%w: mailto subject must be 'mailto:user@domain'", ErrInvalidVAPIDSubject)
		}
		addr, err := mail.ParseAddress(u.Opaque)
		if err != nil || addr == nil || addr.Address != u.Opaque || !strings.Contains(addr.Address, "@") {
			return fmt.Errorf("%w: invalid mailto email address %q", ErrInvalidVAPIDSubject, u.Opaque)
		}
		return nil
	case "https":
		if u.User != nil || u.Fragment != "" || strings.TrimSpace(u.Hostname()) == "" {
			return fmt.Errorf("%w: https subject must have a valid hostname and no userinfo/fragment", ErrInvalidVAPIDSubject)
		}
		return nil
	default:
		return fmt.Errorf("%w: scheme %q not permitted (RFC 8292 §2.1 requires mailto: or https:)", ErrInvalidVAPIDSubject, u.Scheme)
	}
}

// ValidateVAPIDAudience validates the RFC 8292 §2 "aud" claim origin ("https://host[:port]").
func ValidateVAPIDAudience(aud string, allowInsecureHTTP bool) error {
	trimmed := strings.TrimSpace(aud)
	if trimmed == "" {
		return fmt.Errorf("%w: audience origin is empty", ErrInvalidVAPIDAudience)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return fmt.Errorf("%w: malformed audience origin", ErrInvalidVAPIDAudience)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(allowInsecureHTTP && scheme == "http") {
		return fmt.Errorf("%w: audience scheme %q is not allowed", ErrInvalidVAPIDAudience, u.Scheme)
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || strings.HasSuffix(trimmed, "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: audience %q must be an origin only (scheme://host[:port]) without path, query, or fragment", ErrInvalidVAPIDAudience, aud)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return fmt.Errorf("%w: audience missing hostname", ErrInvalidVAPIDAudience)
	}
	return nil
}

// ValidateVAPIDExpiration validates that exp is in the future relative to now and
// does not exceed the 24-hour maximum lifetime required by RFC 8292 §2.
func ValidateVAPIDExpiration(now, exp time.Time) error {
	if exp.Before(now) || exp.Equal(now) {
		return fmt.Errorf("%w: expiration %s must be after current time %s", ErrInvalidVAPIDExpiration, exp.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	if exp.Sub(now) > MaxVAPIDTokenTTL {
		return fmt.Errorf("%w: expiration %s exceeds RFC 8292 24-hour maximum from %s", ErrInvalidVAPIDExpiration, exp.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	return nil
}

// VAPIDClaims represents the RFC 8292 §2 JWT payload claims.
type VAPIDClaims struct {
	Audience   string `json:"aud"`
	Expiration int64  `json:"exp"`
	Subject    string `json:"sub,omitempty"`
}

const vapidProtectedHeaderB64 = "eyJ0eXAiOiJKV1QiLCJhbGciOiJFUzI1NiJ9" // {"typ":"JWT","alg":"ES256"}

// SignVAPIDToken signs an RFC 8292 ES256 JWT and formats the "Authorization: vapid t=..., k=..." header value.
func SignVAPIDToken(key *VAPIDKey, audienceOrigin, subject string, now, exp time.Time, allowInsecureHTTP bool) (token string, authHeader string, err error) {
	if key == nil || key.privKey == nil {
		return "", "", ErrInvalidVAPIDKey
	}
	if err := ValidateVAPIDAudience(audienceOrigin, allowInsecureHTTP); err != nil {
		return "", "", err
	}
	if err := ValidateVAPIDSubject(subject); err != nil {
		return "", "", err
	}
	if err := ValidateVAPIDExpiration(now, exp); err != nil {
		return "", "", err
	}

	claims := VAPIDClaims{
		Audience:   strings.TrimSpace(audienceOrigin),
		Expiration: exp.UTC().Unix(),
		Subject:    strings.TrimSpace(subject),
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", "", fmt.Errorf("%w: marshal claims: %v", ErrInvalidVAPIDKey, err)
	}
	claimsB64 := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := vapidProtectedHeaderB64 + "." + claimsB64

	digest := sha256.Sum256([]byte(signingInput))
	rInt, sInt, err := ecdsa.Sign(rand.Reader, key.privKey, digest[:])
	if err != nil {
		return "", "", fmt.Errorf("%w: ES256 sign failed: %v", ErrInvalidVAPIDKey, err)
	}
	var sig [64]byte
	rInt.FillBytes(sig[0:32])
	sInt.FillBytes(sig[32:64])
	sigB64 := base64.RawURLEncoding.EncodeToString(sig[:])

	token = signingInput + "." + sigB64
	authHeader = fmt.Sprintf("vapid t=%s, k=%s", token, key.pubB64)
	return token, authHeader, nil
}

// ParseVAPIDAuthorizationHeader parses an RFC 8292 "Authorization: vapid t=<jwt>, k=<base64url-pub>" header.
func ParseVAPIDAuthorizationHeader(authHeader string) (token string, pubKeyB64 string, err error) {
	trimmed := strings.TrimSpace(authHeader)
	if len(trimmed) < 6 || !strings.EqualFold(trimmed[:6], "vapid ") {
		return "", "", fmt.Errorf("%w: Authorization header must start with 'vapid '", ErrInvalidVAPIDKey)
	}
	rest := strings.TrimSpace(trimmed[6:])
	for _, part := range strings.Split(rest, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return "", "", fmt.Errorf("%w: malformed vapid parameter %q", ErrInvalidVAPIDKey, part)
		}
		k := strings.TrimSpace(kv[0])
		v := strings.Trim(strings.TrimSpace(kv[1]), `"`)
		switch k {
		case "t":
			token = v
		case "k":
			pubKeyB64 = v
		default:
			return "", "", fmt.Errorf("%w: unsupported vapid parameter %q", ErrInvalidVAPIDKey, k)
		}
	}
	if token == "" || pubKeyB64 == "" {
		return "", "", fmt.Errorf("%w: vapid Authorization header requires both 't' and 'k' parameters", ErrInvalidVAPIDKey)
	}
	return token, pubKeyB64, nil
}

// VerifyVAPIDToken verifies an RFC 8292 ES256 JWT against a 65-byte uncompressed P-256 public key
// (base64url-encoded), validating the JOSE header, signature, audience origin, subject, and expiration.
func VerifyVAPIDToken(token, pubKeyB64, expectedAudience string, now time.Time) (*VAPIDClaims, error) {
	pubRaw, err := DecodeP256DHPublicKey(pubKeyB64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid VAPID public key: %v", ErrInvalidVAPIDKey, err)
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("%w: JWT must contain 3 dot-separated segments", ErrInvalidVAPIDKey)
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid JWT header base64url: %v", ErrInvalidVAPIDKey, err)
	}
	var hdr struct {
		Typ string `json:"typ"`
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, fmt.Errorf("%w: invalid JWT header JSON: %v", ErrInvalidVAPIDKey, err)
	}
	if hdr.Alg != "ES256" || (hdr.Typ != "" && !strings.EqualFold(hdr.Typ, "JWT")) {
		return nil, fmt.Errorf("%w: JWT header must specify alg=ES256 and typ=JWT", ErrInvalidVAPIDKey)
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid JWT claims base64url: %v", ErrInvalidVAPIDKey, err)
	}
	var claims VAPIDClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, fmt.Errorf("%w: invalid JWT claims JSON: %v", ErrInvalidVAPIDKey, err)
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != 64 {
		return nil, fmt.Errorf("%w: ES256 signature must be 64 bytes (R||S)", ErrInvalidVAPIDKey)
	}
	rInt := new(big.Int).SetBytes(sigBytes[0:32])
	sInt := new(big.Int).SetBytes(sigBytes[32:64])
	curveOrder := elliptic.P256().Params().N
	if rInt.Sign() <= 0 || rInt.Cmp(curveOrder) >= 0 || sInt.Sign() <= 0 || sInt.Cmp(curveOrder) >= 0 {
		return nil, fmt.Errorf("%w: ES256 signature components out of P-256 order", ErrInvalidVAPIDKey)
	}

	ecPub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(pubRaw[1:33]),
		Y:     new(big.Int).SetBytes(pubRaw[33:65]),
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(ecPub, digest[:], rInt, sInt) {
		return nil, fmt.Errorf("%w: ES256 signature verification failed", ErrInvalidVAPIDKey)
	}

	if expectedAudience != "" && claims.Audience != expectedAudience {
		return nil, fmt.Errorf("%w: token aud %q != expected %q", ErrInvalidVAPIDAudience, claims.Audience, expectedAudience)
	}
	if claims.Subject != "" {
		if err := ValidateVAPIDSubject(claims.Subject); err != nil {
			return nil, err
		}
	}
	if !now.IsZero() {
		expTime := time.Unix(claims.Expiration, 0).UTC()
		if err := ValidateVAPIDExpiration(now, expTime); err != nil {
			return nil, err
		}
	}
	return &claims, nil
}

type vapidCacheKey struct {
	keyID    string
	audience string
	subject  string
}

type vapidCacheEntry struct {
	key        vapidCacheKey
	token      string
	authHeader string
	expiresAt  time.Time
	refreshAt  time.Time
}

// VAPIDTokenCache provides a bounded, concurrency-safe cache of signed VAPID Authorization
// headers strictly isolated by (KeyID, AudienceOrigin, Subject) to prevent cross-origin or
// cross-identity token reuse.
type VAPIDTokenCache struct {
	mu         sync.Mutex
	maxEntries int
	tokenTTL   time.Duration
	entries    map[vapidCacheKey]vapidCacheEntry
	order      []vapidCacheKey
}

// NewVAPIDTokenCache constructs a bounded VAPIDTokenCache.
func NewVAPIDTokenCache(maxEntries int, tokenTTL time.Duration) *VAPIDTokenCache {
	if maxEntries <= 0 {
		maxEntries = 256
	}
	if tokenTTL <= 0 || tokenTTL > MaxVAPIDTokenTTL {
		tokenTTL = DefaultVAPIDTokenTTL
	}
	return &VAPIDTokenCache{
		maxEntries: maxEntries,
		tokenTTL:   tokenTTL,
		entries:    make(map[vapidCacheKey]vapidCacheEntry, maxEntries),
	}
}

// GetOrSign returns a cached valid VAPID token and Authorization header for (key, audienceOrigin, subject),
// or signs and caches a new one if missing or within its refresh window.
func (c *VAPIDTokenCache) GetOrSign(key *VAPIDKey, audienceOrigin, subject string, now time.Time, allowInsecureHTTP bool) (token string, authHeader string, cacheHit bool, err error) {
	if key == nil || key.privKey == nil {
		return "", "", false, ErrInvalidVAPIDKey
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ck := vapidCacheKey{
		keyID:    key.KeyID(),
		audience: strings.TrimSpace(audienceOrigin),
		subject:  strings.TrimSpace(subject),
	}

	c.mu.Lock()
	if ent, ok := c.entries[ck]; ok {
		if now.Before(ent.refreshAt) && now.Before(ent.expiresAt) {
			tok, hdr := ent.token, ent.authHeader
			c.mu.Unlock()
			return tok, hdr, true, nil
		}
		c.deleteKeyLocked(ck)
	}
	c.mu.Unlock()

	exp := now.Add(c.tokenTTL)
	margin := c.tokenTTL / 10
	if margin > 5*time.Minute {
		margin = 5 * time.Minute
	}
	if margin < time.Second {
		margin = 0
	}
	refreshAt := exp.Add(-margin)

	tok, hdr, err := SignVAPIDToken(key, ck.audience, ck.subject, now, exp, allowInsecureHTTP)
	if err != nil {
		return "", "", false, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.maxEntries {
		// First try evicting any expired entry
		evicted := false
		for i := 0; i < len(c.order); i++ {
			k := c.order[i]
			if ent, ok := c.entries[k]; ok && !now.Before(ent.refreshAt) {
				c.deleteKeyLocked(k)
				evicted = true
				break
			}
		}
		if !evicted && len(c.order) > 0 {
			c.deleteKeyLocked(c.order[0])
		}
	}
	if _, exists := c.entries[ck]; !exists {
		c.order = append(c.order, ck)
	}
	c.entries[ck] = vapidCacheEntry{
		key:        ck,
		token:      tok,
		authHeader: hdr,
		expiresAt:  exp,
		refreshAt:  refreshAt,
	}
	return tok, hdr, false, nil
}

// Len returns the current number of cached VAPID tokens.
func (c *VAPIDTokenCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (c *VAPIDTokenCache) deleteKeyLocked(ck vapidCacheKey) {
	delete(c.entries, ck)
	for i, k := range c.order {
		if k == ck {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}
