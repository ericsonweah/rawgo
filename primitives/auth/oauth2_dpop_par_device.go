package auth

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PARRequestURIPrefix is the standard RFC 9126 §2.2 request_uri URN prefix.
const PARRequestURIPrefix = "urn:ietf:params:oauth:request_uri:"

// deviceUserCodeCharset is the RFC 8628 §6.1 unambiguous 20-consonant alphabet.
const deviceUserCodeCharset = "BCDFGHJKLMNPQRSTVWXZ"

var forbiddenJWKPrivateMembers = []string{
	"d", "p", "q", "dp", "dq", "qi", "oth", "k",
}

type canonicalECJWK struct {
	Crv string `json:"crv"`
	Kty string `json:"kty"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type canonicalRSAJWK struct {
	E   string `json:"e"`
	Kty string `json:"kty"`
	N   string `json:"n"`
}

type canonicalOKPJWK struct {
	Crv string `json:"crv"`
	Kty string `json:"kty"`
	X   string `json:"x"`
}

// ComputeJWKThumbprintSHA256 computes the RFC 7638 / RFC 8037 base64url(SHA-256) JWK Thumbprint
// over the lexicographically ordered required public members ("crv","kty","x","y" for EC;
// "e","kty","n" for RSA; "crv","kty","x" for OKP). Any JWK containing private or symmetric key members is rejected.
func ComputeJWKThumbprintSHA256(jwk map[string]any) (string, error) {
	if len(jwk) == 0 {
		return "", ErrInvalidDPoPProof
	}
	for _, priv := range forbiddenJWKPrivateMembers {
		if _, exists := jwk[priv]; exists {
			return "", fmt.Errorf("%w: JWK must not contain private or symmetric key member %q", ErrInvalidDPoPProof, priv)
		}
	}

	kty, ok := jwk["kty"].(string)
	if !ok || strings.TrimSpace(kty) == "" {
		return "", ErrInvalidDPoPProof
	}

	var canonical []byte
	var err error
	switch kty {
	case "EC":
		crv, okCrv := jwk["crv"].(string)
		xStr, okX := jwk["x"].(string)
		yStr, okY := jwk["y"].(string)
		if !okCrv || !okX || !okY || crv == "" || xStr == "" || yStr == "" {
			return "", ErrInvalidDPoPProof
		}
		xBytes, errX := decodeStrictBase64URL(xStr)
		yBytes, errY := decodeStrictBase64URL(yStr)
		if errX != nil || errY != nil || len(xBytes) == 0 || len(yBytes) == 0 {
			return "", ErrInvalidDPoPProof
		}
		canonical, err = json.Marshal(canonicalECJWK{
			Crv: crv,
			Kty: "EC",
			X:   xStr,
			Y:   yStr,
		})
	case "RSA":
		eStr, okE := jwk["e"].(string)
		nStr, okN := jwk["n"].(string)
		if !okE || !okN || eStr == "" || nStr == "" {
			return "", ErrInvalidDPoPProof
		}
		eBytes, errE := decodeStrictBase64URL(eStr)
		nBytes, errN := decodeStrictBase64URL(nStr)
		if errE != nil || errN != nil || len(eBytes) == 0 || len(nBytes) == 0 {
			return "", ErrInvalidDPoPProof
		}
		canonical, err = json.Marshal(canonicalRSAJWK{
			E:   eStr,
			Kty: "RSA",
			N:   nStr,
		})
	case "OKP":
		crv, okCrv := jwk["crv"].(string)
		xStr, okX := jwk["x"].(string)
		if !okCrv || !okX || crv != "Ed25519" || xStr == "" {
			return "", ErrInvalidDPoPProof
		}
		xBytes, errX := decodeStrictBase64URL(xStr)
		if errX != nil || len(xBytes) != ed25519.PublicKeySize {
			return "", ErrInvalidDPoPProof
		}
		canonical, err = json.Marshal(canonicalOKPJWK{
			Crv: crv,
			Kty: "OKP",
			X:   xStr,
		})
	default:
		return "", ErrInvalidDPoPProof
	}
	if err != nil {
		return "", ErrInvalidDPoPProof
	}

	sum := sha256.Sum256(canonical)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

func decodeStrictBase64URL(s string) ([]byte, error) {
	if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "=+/\r\n\t ") {
		return nil, ErrInvalidDPoPProof
	}
	return base64.RawURLEncoding.DecodeString(s)
}

func isValidJWKThumbprint(jkt string) bool {
	if len(jkt) != 43 {
		return false
	}
	b, err := decodeStrictBase64URL(jkt)
	return err == nil && len(b) == 32
}

// ComputeDPoPATH computes the RFC 9449 §4.2 access token hash: base64url(SHA-256(ascii(accessToken))).
func ComputeDPoPATH(accessToken string) string {
	sum := sha256.Sum256([]byte(accessToken))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// NormalizeDPoPHTU normalizes an HTTP target URI per RFC 9449 §4.2 (scheme + authority + path,
// stripping query and fragment components and canonicalizing default ports :80 / :443).
func NormalizeDPoPHTU(rawURI string) (string, error) {
	trimmed := strings.TrimSpace(rawURI)
	if trimmed == "" {
		return "", ErrInvalidDPoPProof
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return "", ErrInvalidDPoPProof
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", ErrInvalidDPoPProof
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", ErrInvalidDPoPProof
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	var authority string
	if strings.Contains(host, ":") {
		if port != "" {
			authority = "[" + host + "]:" + port
		} else {
			authority = "[" + host + "]"
		}
	} else if port != "" {
		authority = net.JoinHostPort(host, port)
	} else {
		authority = host
	}
	pathPart := u.EscapedPath()
	if pathPart == "" {
		pathPart = "/"
	}
	return scheme + "://" + authority + pathPart, nil
}

// ExtractRequestDPoPHTU reconstructs the normalized RFC 9449 §4.2 target URI (htu) from r,
// stripping query parameters and fragments.
func ExtractRequestDPoPHTU(r *http.Request, trustForwarded bool) (string, error) {
	if r == nil || r.URL == nil {
		return "", ErrInvalidDPoPProof
	}
	scheme := strings.ToLower(strings.TrimSpace(r.URL.Scheme))
	if trustForwarded {
		if xfp := firstForwardedValue(r.Header.Get("X-Forwarded-Proto")); xfp != "" {
			scheme = strings.ToLower(xfp)
		}
	}
	if scheme == "" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	host := strings.TrimSpace(r.URL.Host)
	if trustForwarded {
		if xfh := firstForwardedValue(r.Header.Get("X-Forwarded-Host")); xfh != "" {
			host = xfh
		}
	}
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		return "", ErrInvalidDPoPProof
	}
	pathPart := r.URL.EscapedPath()
	if pathPart == "" {
		pathPart = "/"
	}
	return NormalizeDPoPHTU(scheme + "://" + host + pathPart)
}

func firstForwardedValue(raw string) string {
	if raw == "" {
		return ""
	}
	first, _, _ := strings.Cut(raw, ",")
	return strings.TrimSpace(first)
}

// DPoPReplayCache is a concurrency-safe, memory-bounded replay cache for DPoP proof jti values.
type DPoPReplayCache struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[string]time.Time
	order      []string
}

// NewDPoPReplayCache constructs a bounded DPoPReplayCache with capacity maxEntries.
func NewDPoPReplayCache(maxEntries int) *DPoPReplayCache {
	if maxEntries <= 0 {
		maxEntries = 16384
	}
	return &DPoPReplayCache{
		maxEntries: maxEntries,
		entries:    make(map[string]time.Time),
	}
}

// CheckAndRecord returns false if key is already active at now; otherwise records key until expiresAt and returns true.
func (c *DPoPReplayCache) CheckAndRecord(key string, now, expiresAt time.Time) bool {
	if c == nil || key == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if exp, exists := c.entries[key]; exists && now.Before(exp) {
		return false
	}

	if len(c.entries) >= c.maxEntries {
		// Sweep expired entries first.
		compacted := c.order[:0]
		for _, k := range c.order {
			exp, ok := c.entries[k]
			if !ok {
				continue
			}
			if !now.Before(exp) {
				delete(c.entries, k)
				continue
			}
			compacted = append(compacted, k)
		}
		c.order = compacted

		// If still at capacity, evict oldest FIFO entries to maintain strict memory bound.
		for len(c.entries) >= c.maxEntries && len(c.order) > 0 {
			oldest := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, oldest)
		}
	}

	c.entries[key] = expiresAt
	c.order = append(c.order, key)
	return true
}

var defaultDPoPReplayCache = NewDPoPReplayCache(16384)

// IssueDPoPNonce generates a fresh, cryptographically signed stateless HMAC-SHA256 DPoP-Nonce.
func IssueDPoPNonce(secret []byte, now time.Time) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("auth: DPoP nonce secret required")
	}
	var rnd [12]byte
	if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
		return "", err
	}
	tsHex := strconv.FormatInt(now.UTC().Unix(), 16)
	rndB64 := base64.RawURLEncoding.EncodeToString(rnd[:])
	payload := tsHex + "." + rndB64
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("dpop-nonce:v1:" + payload))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sigB64, nil
}

// VerifyDPoPNonce validates a stateless HMAC-SHA256 DPoP-Nonce issued by IssueDPoPNonce within ttl and maxSkew.
func VerifyDPoPNonce(secret []byte, nonce string, now time.Time, ttl, maxSkew time.Duration) bool {
	if len(secret) == 0 || nonce == "" {
		return false
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}
	parts := strings.Split(strings.TrimSpace(nonce), ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return false
	}
	tsSec, err := strconv.ParseInt(parts[0], 16, 64)
	if err != nil || tsSec <= 0 {
		return false
	}
	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil {
		return false
	}
	payload := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("dpop-nonce:v1:" + payload))
	if subtle.ConstantTimeCompare(sigBytes, mac.Sum(nil)) != 1 {
		return false
	}
	issuedAt := time.Unix(tsSec, 0).UTC()
	nowUTC := now.UTC()
	if issuedAt.Sub(nowUTC) > maxSkew {
		return false
	}
	if nowUTC.Sub(issuedAt) > ttl {
		return false
	}
	return true
}

// DPoPVerifyOptions configures RFC 9449 DPoP proof verification.
type DPoPVerifyOptions struct {
	ExpectedMethod        string
	ExpectedHTU           string
	ExpectedAccessToken   string
	ExpectedJKT           string
	RequireNonce          bool
	ExpectedNonce         string
	NonceSecret           []byte
	NonceTTL              time.Duration
	NonceVerifier         func(nonce string, now time.Time) bool
	AllowedAlgs           []string
	MaxClockSkew          time.Duration
	ReplayCache           *DPoPReplayCache
	DisableReplayCache    bool
	TrustForwardedHeaders bool
	Now                   func() time.Time
}

// DPoPProofClaims holds the verified header thumbprint and payload claims of an RFC 9449 DPoP proof JWT.
type DPoPProofClaims struct {
	JWTID           string         `json:"jti"`
	HTTPMethod      string         `json:"htm"`
	HTTPTargetURI   string         `json:"htu"`
	IssuedAt        int64          `json:"iat"`
	AccessTokenHash string         `json:"ath,omitempty"`
	Nonce           string         `json:"nonce,omitempty"`
	JKT             string         `json:"-"`
	Alg             string         `json:"-"`
	PublicJWK       map[string]any `json:"-"`
}

// VerifyDPoPProof validates the HTTP DPoP header on r per RFC 9449 §4.3.
func VerifyDPoPProof(r *http.Request, opts DPoPVerifyOptions) (*DPoPProofClaims, error) {
	if r == nil {
		return nil, ErrInvalidDPoPProof
	}
	vals := r.Header.Values("DPoP")
	if len(vals) == 0 {
		return nil, ErrDPoPRequired
	}
	if len(vals) > 1 {
		return nil, ErrInvalidDPoPProof
	}
	rawProof := strings.TrimSpace(vals[0])
	if rawProof == "" || len(rawProof) > 16384 || strings.ContainsAny(rawProof, " \t\r\n,") {
		return nil, ErrInvalidDPoPProof
	}

	parts := strings.Split(rawProof, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidDPoPProof
	}

	headerBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	var hdr struct {
		Typ string         `json:"typ"`
		Alg string         `json:"alg"`
		JWK map[string]any `json:"jwk"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return nil, ErrInvalidDPoPProof
	}
	if hdr.Typ != "dpop+jwt" {
		return nil, ErrInvalidDPoPProof
	}

	allowedAlgs := opts.AllowedAlgs
	if len(allowedAlgs) == 0 {
		allowedAlgs = []string{"ES256", "RS256"}
	}
	if hdr.Alg == "" || hdr.Alg == "none" || hdr.Alg == "HS256" || !slices.Contains(allowedAlgs, hdr.Alg) {
		return nil, ErrInvalidDPoPProof
	}
	if len(hdr.JWK) == 0 {
		return nil, ErrInvalidDPoPProof
	}

	jkt, err := ComputeJWKThumbprintSHA256(hdr.JWK)
	if err != nil {
		return nil, err
	}

	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return nil, ErrInvalidDPoPProof
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	if err := verifyDPoPSignature(hdr.Alg, hdr.JWK, signingInput, sigBytes); err != nil {
		return nil, err
	}

	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	var claims DPoPProofClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrInvalidDPoPProof
	}
	if claims.JWTID == "" || len(claims.JWTID) > 512 {
		return nil, ErrInvalidDPoPProof
	}

	expectedMethod := strings.TrimSpace(opts.ExpectedMethod)
	if expectedMethod == "" {
		expectedMethod = r.Method
	}
	if claims.HTTPMethod == "" || subtle.ConstantTimeCompare([]byte(claims.HTTPMethod), []byte(expectedMethod)) != 1 {
		return nil, ErrInvalidDPoPProof
	}

	// RFC 9449 §4.3: The proof's htu claim MUST NOT contain query or fragment components.
	if claims.HTTPTargetURI == "" || strings.ContainsAny(claims.HTTPTargetURI, "?#") {
		return nil, ErrInvalidDPoPProof
	}
	normProofHTU, err := NormalizeDPoPHTU(claims.HTTPTargetURI)
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}

	var normExpectedHTU string
	if strings.TrimSpace(opts.ExpectedHTU) != "" {
		normExpectedHTU, err = NormalizeDPoPHTU(opts.ExpectedHTU)
	} else {
		normExpectedHTU, err = ExtractRequestDPoPHTU(r, opts.TrustForwardedHeaders)
	}
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	if len(normProofHTU) != len(normExpectedHTU) || subtle.ConstantTimeCompare([]byte(normProofHTU), []byte(normExpectedHTU)) != 1 {
		return nil, ErrInvalidDPoPProof
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()
	maxSkew := opts.MaxClockSkew
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}
	if claims.IssuedAt <= 0 {
		return nil, ErrInvalidDPoPProof
	}
	iatTime := time.Unix(claims.IssuedAt, 0).UTC()
	if now.Sub(iatTime) > maxSkew || iatTime.Sub(now) > maxSkew {
		return nil, ErrInvalidDPoPProof
	}

	if opts.ExpectedAccessToken != "" {
		if claims.AccessTokenHash == "" {
			return nil, ErrInvalidDPoPProof
		}
		expectedATH := ComputeDPoPATH(opts.ExpectedAccessToken)
		if len(claims.AccessTokenHash) != len(expectedATH) ||
			subtle.ConstantTimeCompare([]byte(claims.AccessTokenHash), []byte(expectedATH)) != 1 {
			return nil, ErrInvalidDPoPProof
		}
	}

	if opts.ExpectedJKT != "" {
		if len(jkt) != len(opts.ExpectedJKT) || subtle.ConstantTimeCompare([]byte(jkt), []byte(opts.ExpectedJKT)) != 1 {
			return nil, ErrInvalidDPoPProof
		}
	}

	if opts.RequireNonce {
		if claims.Nonce == "" {
			return nil, ErrDPoPNonceRequired
		}
		nonceValid := false
		switch {
		case opts.ExpectedNonce != "":
			nonceValid = len(claims.Nonce) == len(opts.ExpectedNonce) &&
				subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(opts.ExpectedNonce)) == 1
		case opts.NonceVerifier != nil:
			nonceValid = opts.NonceVerifier(claims.Nonce, now)
		case len(opts.NonceSecret) > 0:
			nonceValid = VerifyDPoPNonce(opts.NonceSecret, claims.Nonce, now, opts.NonceTTL, maxSkew)
		}
		if !nonceValid {
			return nil, ErrDPoPNonceRequired
		}
	}

	if !opts.DisableReplayCache {
		cache := opts.ReplayCache
		if cache == nil {
			cache = defaultDPoPReplayCache
		}
		if !cache.CheckAndRecord(claims.JWTID, now, now.Add(2*maxSkew+time.Minute)) {
			return nil, ErrInvalidDPoPProof
		}
	}

	claims.JKT = jkt
	claims.Alg = hdr.Alg
	claims.PublicJWK = clonePublicJWK(hdr.JWK)
	return &claims, nil
}

func clonePublicJWK(jwk map[string]any) map[string]any {
	out := make(map[string]any, 4)
	for _, k := range []string{"kty", "crv", "x", "y", "n", "e"} {
		if v, ok := jwk[k].(string); ok {
			out[k] = v
		}
	}
	return out
}

func verifyDPoPSignature(alg string, jwk map[string]any, signingInput, sigBytes []byte) error {
	digest := sha256.Sum256(signingInput)

	switch alg {
	case "ES256":
		kty, _ := jwk["kty"].(string)
		crv, _ := jwk["crv"].(string)
		xStr, _ := jwk["x"].(string)
		yStr, _ := jwk["y"].(string)
		if kty != "EC" || crv != "P-256" {
			return ErrInvalidDPoPProof
		}
		xBytes, errX := decodeStrictBase64URL(xStr)
		yBytes, errY := decodeStrictBase64URL(yStr)
		if errX != nil || errY != nil || len(xBytes) != 32 || len(yBytes) != 32 {
			return ErrInvalidDPoPProof
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return ErrInvalidDPoPProof
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}
		if len(sigBytes) == 64 {
			rInt := new(big.Int).SetBytes(sigBytes[:32])
			sInt := new(big.Int).SetBytes(sigBytes[32:])
			if !ecdsa.Verify(pub, digest[:], rInt, sInt) {
				return ErrInvalidDPoPProof
			}
			return nil
		}
		if !ecdsa.VerifyASN1(pub, digest[:], sigBytes) {
			return ErrInvalidDPoPProof
		}
		return nil

	case "RS256":
		kty, _ := jwk["kty"].(string)
		nStr, _ := jwk["n"].(string)
		eStr, _ := jwk["e"].(string)
		if kty != "RSA" {
			return ErrInvalidDPoPProof
		}
		nBytes, errN := decodeStrictBase64URL(nStr)
		eBytes, errE := decodeStrictBase64URL(eStr)
		if errN != nil || errE != nil || len(nBytes) < 256 || len(nBytes) > 1024 || len(eBytes) == 0 || len(eBytes) > 4 {
			return ErrInvalidDPoPProof
		}
		nBig := new(big.Int).SetBytes(nBytes)
		if nBig.BitLen() < 2048 {
			return ErrInvalidDPoPProof
		}
		eBig := new(big.Int).SetBytes(eBytes)
		if !eBig.IsInt64() {
			return ErrInvalidDPoPProof
		}
		eInt := int(eBig.Int64())
		if eInt < 65537 || eInt%2 == 0 {
			return ErrInvalidDPoPProof
		}
		pub := &rsa.PublicKey{
			N: nBig,
			E: eInt,
		}
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sigBytes); err != nil {
			return ErrInvalidDPoPProof
		}
		return nil

	case "EdDSA":
		kty, _ := jwk["kty"].(string)
		crv, _ := jwk["crv"].(string)
		xStr, _ := jwk["x"].(string)
		if kty != "OKP" || crv != "Ed25519" {
			return ErrInvalidDPoPProof
		}
		xBytes, errX := decodeStrictBase64URL(xStr)
		if errX != nil || len(xBytes) != ed25519.PublicKeySize || len(sigBytes) != ed25519.SignatureSize {
			return ErrInvalidDPoPProof
		}
		if !ed25519.Verify(ed25519.PublicKey(xBytes), signingInput, sigBytes) {
			return ErrInvalidDPoPProof
		}
		return nil

	default:
		return ErrInvalidDPoPProof
	}
}

// NextDPoPNonce issues a fresh HMAC-signed DPoP-Nonce using the server's signing key and clock.
func (s *OAuth2Server) NextDPoPNonce() string {
	nonce, err := IssueDPoPNonce(s.signingKey, s.now())
	if err != nil {
		return ""
	}
	return nonce
}

// VerifyDPoPNonce checks whether nonce is a valid, unexpired server-issued DPoP-Nonce.
func (s *OAuth2Server) VerifyDPoPNonce(nonce string) bool {
	return VerifyDPoPNonce(s.signingKey, nonce, s.now(), s.cfg.DPoPNonceTTL, s.cfg.DPoPMaxClockSkew)
}

// VerifyRequestDPoP validates an incoming HTTP request's DPoP proof against s's replay cache, clock, and nonce policy.
func (s *OAuth2Server) VerifyRequestDPoP(r *http.Request, opts DPoPVerifyOptions) (*DPoPProofClaims, error) {
	if opts.Now == nil {
		opts.Now = s.now
	}
	if opts.MaxClockSkew <= 0 {
		opts.MaxClockSkew = s.cfg.DPoPMaxClockSkew
	}
	if opts.ReplayCache == nil {
		opts.ReplayCache = s.dpopReplayCache
	}
	if opts.NonceVerifier == nil && len(opts.NonceSecret) == 0 && opts.ExpectedNonce == "" {
		opts.NonceVerifier = func(nonce string, now time.Time) bool {
			return VerifyDPoPNonce(s.signingKey, nonce, now, s.cfg.DPoPNonceTTL, s.cfg.DPoPMaxClockSkew)
		}
	}
	return VerifyDPoPProof(r, opts)
}

type dpopProofCtxKey struct{}
type accessTokenClaimsCtxKey struct{}

// WithDPoPProof attaches verified DPoPProofClaims to ctx.
func WithDPoPProof(ctx context.Context, proof *DPoPProofClaims) context.Context {
	return context.WithValue(ctx, dpopProofCtxKey{}, proof)
}

// DPoPProofFromContext retrieves verified DPoPProofClaims from ctx if present.
func DPoPProofFromContext(ctx context.Context) (*DPoPProofClaims, bool) {
	p, ok := ctx.Value(dpopProofCtxKey{}).(*DPoPProofClaims)
	return p, ok && p != nil
}

// WithAccessTokenClaims attaches verified AccessTokenClaims to ctx.
func WithAccessTokenClaims(ctx context.Context, claims *AccessTokenClaims) context.Context {
	return context.WithValue(ctx, accessTokenClaimsCtxKey{}, claims)
}

// AccessTokenClaimsFromContext retrieves verified AccessTokenClaims from ctx if present.
func AccessTokenClaimsFromContext(ctx context.Context) (*AccessTokenClaims, bool) {
	c, ok := ctx.Value(accessTokenClaimsCtxKey{}).(*AccessTokenClaims)
	return c, ok && c != nil
}

// DPoPResourceOptions configures OAuth2Server.DPoPResourceMiddleware.
type DPoPResourceOptions struct {
	RequiredIssuer   string
	RequiredAudience string
	RequiredScopes   []string
	// AllowBearer permits non-sender-constrained (unbound) access tokens over Authorization: Bearer.
	// Tokens carrying cnf.jkt ALWAYS reject Authorization: Bearer with 401 invalid_token per RFC 9449 §7.1!
	AllowBearer    bool
	RequireNonce   bool
	TrustForwarded bool
}

// DPoPResourceMiddleware enforces RFC 9449 sender-constrained access token verification on protected HTTP resources.
func (s *OAuth2Server) DPoPResourceMiddleware(opts DPoPResourceOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			authz := strings.TrimSpace(r.Header.Get("Authorization"))
			if authz == "" {
				w.Header().Set("WWW-Authenticate", `DPoP algs="ES256 RS256"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "invalid_token",
					"error_description": ErrUnauthenticated.Error(),
				})
				return
			}

			// 1. Authorization: Bearer <token> — MUST reject any cnf.jkt sender-constrained token!
			if len(authz) >= 7 && strings.EqualFold(authz[:7], "Bearer ") {
				rawTok := strings.TrimSpace(authz[7:])
				if rawTok == "" {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "invalid_token",
						"error_description": ErrInvalidToken.Error(),
					})
					return
				}
				p, claims, err := s.VerifyAccessTokenPrincipal(ctx, rawTok, opts.RequiredIssuer, opts.RequiredAudience, nil)
				if err != nil {
					if errors.Is(err, ErrStoreUnavailable) {
						writeOAuthJSON(w, http.StatusServiceUnavailable, map[string]string{
							"error":             "temporarily_unavailable",
							"error_description": err.Error(),
						})
						return
					}
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "invalid_token",
						"error_description": ErrInvalidToken.Error(),
					})
					return
				}
				if claims.Confirmation != nil && claims.Confirmation.JKT != "" {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="DPoP-bound token cannot be used with Bearer scheme"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "invalid_token",
						"error_description": "auth: DPoP-bound access token cannot be presented as Bearer",
					})
					return
				}
				if !opts.AllowBearer {
					w.Header().Set("WWW-Authenticate", `DPoP error="invalid_token", algs="ES256 RS256"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "invalid_token",
						"error_description": ErrDPoPRequired.Error(),
					})
					return
				}
				var isMTLSPoP bool
				if claims.Confirmation != nil && claims.Confirmation.X5TS256 != "" {
					cert, certErr := ExtractClientCertificate(r, s.cfg.MTLSExtractOptions)
					if certErr != nil || cert == nil {
						w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="client certificate required for certificate-bound token"`)
						writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
							"error":             "invalid_token",
							"error_description": ErrMTLSRequired.Error(),
						})
						return
					}
					thumb, thumbErr := ComputeCertThumbprintSHA256(cert)
					if thumbErr != nil || len(thumb) != len(claims.Confirmation.X5TS256) ||
						subtle.ConstantTimeCompare([]byte(thumb), []byte(claims.Confirmation.X5TS256)) != 1 {
						w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="client certificate thumbprint mismatch"`)
						writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
							"error":             "invalid_token",
							"error_description": ErrCertificateThumbprintMismatch.Error(),
						})
						return
					}
					isMTLSPoP = true
					ctx = WithClientCertificate(ctx, cert)
				}
				confined, scErr := enforceStrictBearerConfinement(p, opts.RequiredScopes)
				if scErr != nil {
					w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
					writeOAuthJSON(w, http.StatusForbidden, map[string]string{
						"error":             "insufficient_scope",
						"error_description": scErr.Error(),
					})
					return
				}
				if isMTLSPoP {
					confined.Method = MethodMTLS
				}
				ctx = WithPrincipal(ctx, confined)
				ctx = WithAccessTokenClaims(ctx, claims)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// 2. Authorization: DPoP <token>
			if len(authz) < 5 || !strings.EqualFold(authz[:5], "DPoP ") {
				w.Header().Set("WWW-Authenticate", `DPoP error="invalid_request", algs="ES256 RS256"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "invalid_request",
					"error_description": "unsupported Authorization scheme",
				})
				return
			}

			rawTok := strings.TrimSpace(authz[5:])
			if rawTok == "" {
				w.Header().Set("WWW-Authenticate", `DPoP error="invalid_token", algs="ES256 RS256"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "invalid_token",
					"error_description": ErrInvalidToken.Error(),
				})
				return
			}

			p, claims, err := s.VerifyAccessTokenPrincipal(ctx, rawTok, opts.RequiredIssuer, opts.RequiredAudience, nil)
			if err != nil {
				if errors.Is(err, ErrStoreUnavailable) {
					writeOAuthJSON(w, http.StatusServiceUnavailable, map[string]string{
						"error":             "temporarily_unavailable",
						"error_description": err.Error(),
					})
					return
				}
				w.Header().Set("WWW-Authenticate", `DPoP error="invalid_token", algs="ES256 RS256"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "invalid_token",
					"error_description": err.Error(),
				})
				return
			}
			if claims.Confirmation == nil || claims.Confirmation.JKT == "" {
				w.Header().Set("WWW-Authenticate", `DPoP error="invalid_token", algs="ES256 RS256"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "invalid_token",
					"error_description": "auth: access token lacks DPoP confirmation (cnf.jkt)",
				})
				return
			}

			requireNonce := opts.RequireNonce || s.cfg.RequireDPoPNonce
			var proof *DPoPProofClaims
			var dpopErr error
			if existing, ok := DPoPProofFromContext(ctx); ok && existing != nil &&
				existing.JKT == claims.Confirmation.JKT &&
				existing.AccessTokenHash == ComputeDPoPATH(rawTok) {
				if requireNonce && (existing.Nonce == "" || !s.VerifyDPoPNonce(existing.Nonce)) {
					dpopErr = ErrDPoPNonceRequired
				} else {
					proof = existing
				}
			} else {
				proof, dpopErr = s.VerifyRequestDPoP(r, DPoPVerifyOptions{
					ExpectedAccessToken:   rawTok,
					ExpectedJKT:           claims.Confirmation.JKT,
					RequireNonce:          requireNonce,
					TrustForwardedHeaders: opts.TrustForwarded,
				})
			}
			if dpopErr != nil {
				if errors.Is(dpopErr, ErrDPoPNonceRequired) {
					w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
					w.Header().Set("WWW-Authenticate", `DPoP error="use_dpop_nonce", algs="ES256 RS256"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "use_dpop_nonce",
						"error_description": dpopErr.Error(),
					})
					return
				}
				w.Header().Set("WWW-Authenticate", `DPoP error="invalid_dpop_proof", algs="ES256 RS256"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "invalid_dpop_proof",
					"error_description": dpopErr.Error(),
				})
				return
			}

			if claims.Confirmation.X5TS256 != "" {
				cert, certErr := ExtractClientCertificate(r, s.cfg.MTLSExtractOptions)
				if certErr != nil || cert == nil {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="client certificate required for certificate-bound token"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "invalid_token",
						"error_description": ErrMTLSRequired.Error(),
					})
					return
				}
				thumb, thumbErr := ComputeCertThumbprintSHA256(cert)
				if thumbErr != nil || len(thumb) != len(claims.Confirmation.X5TS256) ||
					subtle.ConstantTimeCompare([]byte(thumb), []byte(claims.Confirmation.X5TS256)) != 1 {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="client certificate thumbprint mismatch"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "invalid_token",
						"error_description": ErrCertificateThumbprintMismatch.Error(),
					})
					return
				}
				ctx = WithClientCertificate(ctx, cert)
			}

			confined, scErr := enforceStrictBearerConfinement(p, opts.RequiredScopes)
			if scErr != nil {
				w.Header().Set("WWW-Authenticate", `DPoP error="insufficient_scope", algs="ES256 RS256"`)
				writeOAuthJSON(w, http.StatusForbidden, map[string]string{
					"error":             "insufficient_scope",
					"error_description": scErr.Error(),
				})
				return
			}
			confined.Method = MethodDPoP
			if requireNonce {
				w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
			}

			ctx = WithPrincipal(ctx, confined)
			ctx = WithAccessTokenClaims(ctx, claims)
			ctx = WithDPoPProof(ctx, proof)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ============================================================================
// RFC 9126: OAuth 2.0 Pushed Authorization Requests (PAR)
// ============================================================================

type parTicketRecord struct {
	RequestURIHash       string
	ClientID             string
	RedirectURI          string
	ResponseType         string
	Scopes               []string
	Audience             []string
	AuthorizationDetails []AuthorizationDetail
	State                string
	Nonce                string
	CodeChallenge        string
	CodeChallengeMethod  string
	DPoPJKT              string
	ACRValues            string
	MaxAge               *int64
	FromSignedRequest    bool
	IssuedAt             time.Time
	ExpiresAt            time.Time
	Consumed             bool
}

// PushedAuthorizationRequest holds parameters for RFC 9126 POST /oauth/par (including RFC 9101 JAR, RFC 9396 RAR, and RFC 9470 Step-Up).
type PushedAuthorizationRequest struct {
	ClientID             string
	ClientSecret         string
	ClientCertificate    *x509.Certificate
	RedirectURI          string
	ResponseType         string
	Scopes               []string
	Audience             string
	State                string
	Nonce                string
	CodeChallenge        string
	CodeChallengeMethod  string
	DPoPJKT              string
	ACRValues            string
	MaxAge               *int64
	RequestObject        string
	AuthorizationDetails []AuthorizationDetail
	RequestURI           string // Forbidden inside PAR per RFC 9126 §2.1

	dpopFromHeader bool
}

// PushedAuthorizationResponse represents an RFC 9126 §2.2 201 Created response.
type PushedAuthorizationResponse struct {
	RequestURI string `json:"request_uri"`
	ExpiresIn  int64  `json:"expires_in"`
}

// PushAuthorizationRequest validates an RFC 9126 Pushed Authorization Request (optionally carrying an RFC 9101
// signed `request` JWT and/or RFC 9396 `authorization_details`) and stores a short-lived single-use ticket.
func (s *OAuth2Server) PushAuthorizationRequest(ctx context.Context, req PushedAuthorizationRequest) (*PushedAuthorizationResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// RFC 9126 §2.1: request_uri MUST NOT be provided inside a Pushed Authorization Request.
	if strings.TrimSpace(req.RequestURI) != "" {
		return nil, ErrInvalidRequestURI
	}

	rawRequestObj := strings.TrimSpace(req.RequestObject)
	if rawRequestObj != "" {
		if s.cfg.DisableRequestObject {
			return nil, ErrRequestNotSupported
		}
		if cid := strings.TrimSpace(req.ClientID); cid != "" {
			if iss := s.peekRequestObjectIssuer(rawRequestObj); iss != "" && subtle.ConstantTimeCompare([]byte(iss), []byte(cid)) != 1 {
				return nil, ErrInvalidRequestObject
			}
		} else if req.ClientCertificate != nil {
			req.ClientID = s.peekRequestObjectIssuer(rawRequestObj)
		} else {
			return nil, ErrInvalidRequestObject
		}
	}

	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeAuthorizationCode, false)
	if err != nil {
		return nil, err
	}

	requireSigned := s.cfg.RequireSignedRequestObject || s.cfg.RequireEncryptedRequestObject || cl.RequireSignedRequestObject
	_, fromHTTP := ctx.Value(httpClientAuthMetaKey{}).(httpClientAuthMeta)

	effRedirectURI := req.RedirectURI
	effResponseType := req.ResponseType
	effScopes := req.Scopes
	effAudience := req.Audience
	effState := req.State
	effNonce := req.Nonce
	effChallenge := req.CodeChallenge
	effChallengeMethod := req.CodeChallengeMethod
	effDPoPJKT := req.DPoPJKT
	effACRValues := req.ACRValues
	var effMaxAge *int64
	if req.MaxAge != nil {
		v := *req.MaxAge
		effMaxAge = &v
	}
	effAuthDetails := req.AuthorizationDetails
	fromSignedRequest := false

	if rawRequestObj != "" {
		jarClaims, err := s.VerifyAuthorizationRequestObject(rawRequestObj, cl.ClientID)
		if err != nil {
			return nil, err
		}
		fromSignedRequest = true

		if jarClaims.DPoPJKT != "" && strings.TrimSpace(req.DPoPJKT) != "" &&
			subtle.ConstantTimeCompare([]byte(jarClaims.DPoPJKT), []byte(strings.TrimSpace(req.DPoPJKT))) != 1 {
			return nil, ErrInvalidDPoPProof
		}

		if requireSigned {
			effRedirectURI = jarClaims.RedirectURI
			effResponseType = jarClaims.ResponseType
			effScopes = nil
			if strings.TrimSpace(jarClaims.Scope) != "" {
				effScopes = strings.Fields(jarClaims.Scope)
			}
			effAudience = jarClaims.resourceAudience
			effState = jarClaims.State
			effNonce = jarClaims.Nonce
			effChallenge = jarClaims.CodeChallenge
			effChallengeMethod = jarClaims.CodeChallengeMethod
			if jarClaims.DPoPJKT != "" {
				effDPoPJKT = jarClaims.DPoPJKT
			} else if fromHTTP && !req.dpopFromHeader {
				effDPoPJKT = ""
			}
			effACRValues = jarClaims.ACRValues
			if jarClaims.hasMaxAge {
				v := jarClaims.MaxAge
				effMaxAge = &v
			} else {
				effMaxAge = nil
			}
			effAuthDetails = jarClaims.AuthorizationDetails
		} else {
			if jarClaims.RedirectURI != "" {
				effRedirectURI = jarClaims.RedirectURI
			}
			if jarClaims.ResponseType != "" {
				effResponseType = jarClaims.ResponseType
			}
			if strings.TrimSpace(jarClaims.Scope) != "" {
				effScopes = strings.Fields(jarClaims.Scope)
			}
			if jarClaims.resourceAudience != "" {
				effAudience = jarClaims.resourceAudience
			}
			if jarClaims.State != "" {
				effState = jarClaims.State
			}
			if jarClaims.Nonce != "" {
				effNonce = jarClaims.Nonce
			}
			if jarClaims.CodeChallenge != "" {
				effChallenge = jarClaims.CodeChallenge
			}
			if jarClaims.CodeChallengeMethod != "" {
				effChallengeMethod = jarClaims.CodeChallengeMethod
			}
			if jarClaims.DPoPJKT != "" {
				effDPoPJKT = jarClaims.DPoPJKT
			}
			if jarClaims.ACRValues != "" {
				effACRValues = jarClaims.ACRValues
			}
			if jarClaims.hasMaxAge {
				v := jarClaims.MaxAge
				effMaxAge = &v
			}
			if len(jarClaims.AuthorizationDetails) > 0 {
				effAuthDetails = jarClaims.AuthorizationDetails
			}
		}
	} else if requireSigned {
		return nil, ErrInvalidRequestObject
	}

	if effMaxAge != nil && *effMaxAge < 0 {
		return nil, ErrInvalidBackchannelRequest
	}

	// RFC 9101 §6.2: inside a JAR request object response_type should be "code" (or default when PAR + JAR supplies code flow).
	if strings.TrimSpace(effResponseType) != "code" {
		return nil, ErrUnsupportedGrantType
	}

	if err := ValidateOAuthRedirectURI(effRedirectURI); err != nil {
		return nil, err
	}
	if !matchesExactRedirectURI(effRedirectURI, cl.RedirectURIs) {
		return nil, ErrInvalidRedirectURI
	}

	challenge := strings.TrimSpace(effChallenge)
	if challenge == "" {
		return nil, ErrPKCERequired
	}
	if effChallengeMethod != "S256" {
		return nil, ErrPKCEPlainForbidden
	}
	if !isValidPKCES256Challenge(challenge) {
		return nil, ErrPKCERequired
	}

	scopes, err := validateRequestedScopes(effScopes, cl.AllowedScopes)
	if err != nil {
		return nil, err
	}
	audiences, err := s.resolveAudiences(effAudience, cl)
	if err != nil {
		return nil, err
	}
	authDetails, err := s.validateAuthorizationDetailsForClient(effAuthDetails, cl)
	if err != nil {
		return nil, err
	}

	dpopJKT := strings.TrimSpace(effDPoPJKT)
	if dpopJKT != "" && !isValidJWKThumbprint(dpopJKT) {
		return nil, ErrInvalidDPoPProof
	}

	randToken, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	requestURI := PARRequestURIPrefix + randToken
	uriHash := sha256Hex("oauth2-par:" + requestURI)

	now := s.now()
	exp := now.Add(s.cfg.PARTicketTTL)

	rec := &parTicketRecord{
		RequestURIHash:       uriHash,
		ClientID:             cl.ClientID,
		RedirectURI:          effRedirectURI,
		ResponseType:         "code",
		Scopes:               scopes,
		Audience:             audiences,
		AuthorizationDetails: authDetails,
		State:                effState,
		Nonce:                effNonce,
		CodeChallenge:        challenge,
		CodeChallengeMethod:  "S256",
		DPoPJKT:              dpopJKT,
		ACRValues:            strings.TrimSpace(effACRValues),
		MaxAge:               effMaxAge,
		FromSignedRequest:    fromSignedRequest,
		IssuedAt:             now,
		ExpiresAt:            exp,
	}

	s.mu.Lock()
	s.evictPARLocked(now)
	s.parTickets[uriHash] = rec
	s.parOrder = append(s.parOrder, uriHash)
	s.mu.Unlock()

	return &PushedAuthorizationResponse{
		RequestURI: requestURI,
		ExpiresIn:  int64(s.cfg.PARTicketTTL.Seconds()),
	}, nil
}

func (s *OAuth2Server) evictPARLocked(now time.Time) {
	if len(s.parTickets) < s.cfg.PARMaxTickets {
		return
	}
	compacted := s.parOrder[:0]
	for _, h := range s.parOrder {
		rec, ok := s.parTickets[h]
		if !ok {
			continue
		}
		if rec.Consumed || !now.Before(rec.ExpiresAt) {
			delete(s.parTickets, h)
			continue
		}
		compacted = append(compacted, h)
	}
	s.parOrder = compacted

	for len(s.parTickets) >= s.cfg.PARMaxTickets && len(s.parOrder) > 0 {
		oldest := s.parOrder[0]
		s.parOrder = s.parOrder[1:]
		delete(s.parTickets, oldest)
	}
}

func (s *OAuth2Server) consumePARTicket(rawRequestURI, clientID string, now time.Time) (*parTicketRecord, error) {
	if !strings.HasPrefix(rawRequestURI, PARRequestURIPrefix) {
		return nil, ErrInvalidRequestURI
	}
	uriHash := sha256Hex("oauth2-par:" + rawRequestURI)

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.parTickets[uriHash]
	if !ok || rec.Consumed {
		return nil, ErrInvalidRequestURI
	}
	// Single-use burn on presentation per RFC 9126 §4 / §7.2.
	rec.Consumed = true
	delete(s.parTickets, uriHash)

	if !now.Before(rec.ExpiresAt) {
		return nil, ErrInvalidRequestURI
	}
	if len(rec.ClientID) != len(clientID) || subtle.ConstantTimeCompare([]byte(rec.ClientID), []byte(clientID)) != 1 {
		return nil, ErrInvalidRequestURI
	}
	return rec, nil
}

// PushedAuthorizationHandler aliases PARHandler for RFC 9126 POST /oauth/par callers.
func (s *OAuth2Server) PushedAuthorizationHandler() http.Handler {
	return s.PARHandler()
}

// PARHandler returns an http.Handler for POST /oauth/par implementing RFC 9126, RFC 9101 JAR, RFC 9396 RAR, and RFC 9449 §10 DPoP binding.
func (s *OAuth2Server) PARHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		if err := r.ParseForm(); err != nil {
			writeOAuthTokenError(w, ErrInvalidGrant)
			return
		}
		if len(r.PostForm["request"]) > 1 {
			writeOAuthTokenError(w, ErrInvalidRequestObject)
			return
		}
		if len(r.PostForm["authorization_details"]) > 1 {
			writeOAuthTokenError(w, ErrInvalidAuthorizationDetails)
			return
		}

		ctx, clientID, clientSecret, clientCert, _, err := s.prepareHTTPClientAuth(r)
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}

		dpopJKT := strings.TrimSpace(r.PostForm.Get("dpop_jkt"))
		dpopFromHeader := false
		if len(r.Header.Values("DPoP")) > 0 {
			proofClaims, dpopErr := s.VerifyRequestDPoP(r, DPoPVerifyOptions{
				RequireNonce: s.cfg.RequireDPoPNonce,
			})
			if dpopErr != nil {
				if errors.Is(dpopErr, ErrDPoPNonceRequired) {
					w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
				}
				writeOAuthTokenError(w, dpopErr)
				return
			}
			if dpopJKT != "" && subtle.ConstantTimeCompare([]byte(dpopJKT), []byte(proofClaims.JKT)) != 1 {
				writeOAuthTokenError(w, ErrInvalidDPoPProof)
				return
			}
			dpopJKT = proofClaims.JKT
			dpopFromHeader = true
			if s.cfg.RequireDPoPNonce {
				w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
			}
		}

		var authDetails []AuthorizationDetail
		if rawAD, hasAD := r.PostForm["authorization_details"]; hasAD {
			parsedAD, adErr := ParseAuthorizationDetailsJSON(rawAD[0])
			if adErr != nil {
				writeOAuthTokenError(w, adErr)
				return
			}
			authDetails = parsedAD
		}

		var scopes []string
		if rawScope := strings.TrimSpace(r.PostForm.Get("scope")); rawScope != "" {
			scopes = strings.Fields(rawScope)
		}

		var maxAgePtr *int64
		if rawMaxAgeVals, hasMaxAge := r.PostForm["max_age"]; hasMaxAge {
			if len(rawMaxAgeVals) > 1 {
				writeOAuthTokenError(w, ErrInvalidBackchannelRequest)
				return
			}
			if trimmedMaxAge := strings.TrimSpace(rawMaxAgeVals[0]); trimmedMaxAge != "" {
				parsedMaxAge, maErr := strconv.ParseInt(trimmedMaxAge, 10, 64)
				if maErr != nil || parsedMaxAge < 0 {
					writeOAuthTokenError(w, ErrInvalidBackchannelRequest)
					return
				}
				maxAgePtr = &parsedMaxAge
			}
		}

		res, err := s.PushAuthorizationRequest(ctx, PushedAuthorizationRequest{
			ClientID:             clientID,
			ClientSecret:         clientSecret,
			ClientCertificate:    clientCert,
			RedirectURI:          r.PostForm.Get("redirect_uri"),
			ResponseType:         r.PostForm.Get("response_type"),
			Scopes:               scopes,
			Audience:             r.PostForm.Get("audience"),
			State:                r.PostForm.Get("state"),
			Nonce:                r.PostForm.Get("nonce"),
			CodeChallenge:        r.PostForm.Get("code_challenge"),
			CodeChallengeMethod:  r.PostForm.Get("code_challenge_method"),
			DPoPJKT:              dpopJKT,
			ACRValues:            r.PostForm.Get("acr_values"),
			MaxAge:               maxAgePtr,
			RequestObject:        r.PostForm.Get("request"),
			AuthorizationDetails: authDetails,
			RequestURI:           r.PostForm.Get("request_uri"),
			dpopFromHeader:       dpopFromHeader,
		})
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		writeOAuthJSON(w, http.StatusCreated, res)
	})
}

// ============================================================================
// RFC 8628: OAuth 2.0 Device Authorization Grant
// ============================================================================

type deviceAuthStatus uint8

const (
	deviceStatusPending deviceAuthStatus = iota
	deviceStatusApproved
	deviceStatusDenied
)

type deviceCodeRecord struct {
	DeviceCodeHash       string
	NormalizedUser       string
	FormattedUser        string
	FamilyID             string
	ClientID             string
	RequestedScopes      []string
	ApprovedScopes       []string
	RequestedAuthDetails []AuthorizationDetail
	ApprovedAuthDetails  []AuthorizationDetail
	Audience             []string
	AccountID            string
	TenantID             string
	SecurityEpoch        int64
	Status               deviceAuthStatus
	PollInterval         time.Duration
	LastPolledAt         time.Time
	IssuedAt             time.Time
	ExpiresAt            time.Time
	ApprovedAt           time.Time
	DeniedAt             time.Time
	Consumed             bool
	ConsumedAt           time.Time
}

// DeviceAuthorizationRequest holds parameters for RFC 8628 POST /oauth/device_authorization.
type DeviceAuthorizationRequest struct {
	ClientID             string
	ClientSecret         string
	ClientCertificate    *x509.Certificate
	Scopes               []string
	Audience             string
	AuthorizationDetails []AuthorizationDetail
}

// DeviceAuthorizationResponse represents an RFC 8628 §3.2 Device Authorization Response.
type DeviceAuthorizationResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"`
}

// String redacts DeviceCode when logging DeviceAuthorizationResponse.
func (r DeviceAuthorizationResponse) String() string {
	return fmt.Sprintf("DeviceAuthorizationResponse{UserCode:%q, ExpiresIn:%d, Interval:%d, DeviceCode:\"[REDACTED]\"}", r.UserCode, r.ExpiresIn, r.Interval)
}

// GoString redacts DeviceCode when formatting with %#v.
func (r DeviceAuthorizationResponse) GoString() string {
	return r.String()
}

func generateDeviceUserCode() (formatted, normalized string, err error) {
	var chars [8]byte
	var buf [32]byte
	filled := 0
	for filled < 8 {
		if _, err := io.ReadFull(rand.Reader, buf[:]); err != nil {
			return "", "", err
		}
		for _, b := range buf {
			// 240 is the largest multiple of 20 <= 255 (eliminates modulo bias).
			if b < 240 {
				chars[filled] = deviceUserCodeCharset[int(b)%len(deviceUserCodeCharset)]
				filled++
				if filled == 8 {
					break
				}
			}
		}
	}
	norm := string(chars[:])
	return norm[:4] + "-" + norm[4:], norm, nil
}

func normalizeDeviceUserCode(raw string) (string, bool) {
	var out [8]byte
	n := 0
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '-' || c == ' ' || c == '\t' {
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if !strings.ContainsRune(deviceUserCodeCharset, rune(c)) {
			return "", false
		}
		if n >= 8 {
			return "", false
		}
		out[n] = c
		n++
	}
	if n != 8 {
		return "", false
	}
	return string(out[:]), true
}

// StartDeviceAuthorization initiates an RFC 8628 Device Authorization Grant, issuing a high-entropy
// device_code and an unambiguous XXXX-XXXX consonant user_code.
func (s *OAuth2Server) StartDeviceAuthorization(ctx context.Context, req DeviceAuthorizationRequest) (*DeviceAuthorizationResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeDeviceCode, false)
	if err != nil {
		return nil, err
	}
	scopes, err := validateRequestedScopes(req.Scopes, cl.AllowedScopes)
	if err != nil {
		return nil, err
	}
	audiences, err := s.resolveAudiences(req.Audience, cl)
	if err != nil {
		return nil, err
	}
	authDetails, err := s.validateAuthorizationDetailsForClient(req.AuthorizationDetails, cl)
	if err != nil {
		return nil, err
	}

	rawRand, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	rawDeviceCode := "rgo_dc_" + rawRand
	dcHash := sha256Hex("oauth2-dc:" + rawDeviceCode)
	familyID, err := randomHexID(16)
	if err != nil {
		return nil, err
	}

	now := s.now()
	exp := now.Add(s.cfg.DeviceCodeTTL)

	s.mu.Lock()
	s.evictDeviceCodesLocked(now)

	var formattedCode, normCode string
	for attempt := 0; attempt < 16; attempt++ {
		fc, nc, gErr := generateDeviceUserCode()
		if gErr != nil {
			s.mu.Unlock()
			return nil, gErr
		}
		if existingHash, taken := s.deviceHashByUserCode[nc]; taken {
			if ex, ok := s.deviceByHash[existingHash]; ok && !ex.Consumed && now.Before(ex.ExpiresAt) {
				continue
			}
		}
		formattedCode = fc
		normCode = nc
		break
	}
	if normCode == "" {
		s.mu.Unlock()
		return nil, errors.New("auth: failed to allocate unique device user_code")
	}

	rec := &deviceCodeRecord{
		DeviceCodeHash:       dcHash,
		NormalizedUser:       normCode,
		FormattedUser:        formattedCode,
		FamilyID:             "fam_" + familyID,
		ClientID:             cl.ClientID,
		RequestedScopes:      scopes,
		RequestedAuthDetails: authDetails,
		Audience:             audiences,
		Status:               deviceStatusPending,
		PollInterval:         s.cfg.DevicePollInterval,
		IssuedAt:             now,
		ExpiresAt:            exp,
	}
	s.deviceByHash[dcHash] = rec
	s.deviceHashByUserCode[normCode] = dcHash
	s.deviceOrder = append(s.deviceOrder, dcHash)
	s.mu.Unlock()

	verifyURI := strings.TrimSpace(s.cfg.DeviceVerificationURI)
	completeURI := verifyURI
	if u, pErr := url.Parse(verifyURI); pErr == nil {
		q := u.Query()
		q.Set("user_code", formattedCode)
		u.RawQuery = q.Encode()
		completeURI = u.String()
	}

	intervalSec := int64(s.cfg.DevicePollInterval.Seconds())
	if intervalSec < 1 {
		intervalSec = 1
	}

	return &DeviceAuthorizationResponse{
		DeviceCode:              rawDeviceCode,
		UserCode:                formattedCode,
		VerificationURI:         verifyURI,
		VerificationURIComplete: completeURI,
		ExpiresIn:               int64(s.cfg.DeviceCodeTTL.Seconds()),
		Interval:                intervalSec,
	}, nil
}

func (s *OAuth2Server) evictDeviceCodesLocked(now time.Time) {
	if len(s.deviceByHash) < s.cfg.DeviceMaxPending {
		return
	}
	compacted := s.deviceOrder[:0]
	for _, h := range s.deviceOrder {
		rec, ok := s.deviceByHash[h]
		if !ok {
			continue
		}
		if rec.Consumed || !now.Before(rec.ExpiresAt) {
			delete(s.deviceByHash, h)
			if s.deviceHashByUserCode[rec.NormalizedUser] == h {
				delete(s.deviceHashByUserCode, rec.NormalizedUser)
			}
			continue
		}
		compacted = append(compacted, h)
	}
	s.deviceOrder = compacted

	for len(s.deviceByHash) >= s.cfg.DeviceMaxPending && len(s.deviceOrder) > 0 {
		oldest := s.deviceOrder[0]
		s.deviceOrder = s.deviceOrder[1:]
		if rec, ok := s.deviceByHash[oldest]; ok {
			if s.deviceHashByUserCode[rec.NormalizedUser] == oldest {
				delete(s.deviceHashByUserCode, rec.NormalizedUser)
			}
			delete(s.deviceByHash, oldest)
		}
	}
}

// ApproveDeviceAuthorization binds an authenticated Principal and approved scopes to a pending user_code.
func (s *OAuth2Server) ApproveDeviceAuthorization(ctx context.Context, userCode string, principal *Principal, approvedScopes []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if principal == nil || strings.TrimSpace(principal.AccountID) == "" {
		return ErrUnauthenticated
	}
	normCode, ok := normalizeDeviceUserCode(userCode)
	if !ok {
		return ErrInvalidGrant
	}

	now := s.now()
	accountID := strings.TrimSpace(principal.AccountID)
	tenantID := NormalizeTenant(principal.TenantID)
	epoch := principal.SecurityEpoch
	if epoch <= 0 {
		epoch = 1
	}

	if s.cfg.Store != nil {
		acct, err := s.cfg.Store.GetAccountByID(ctx, accountID)
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return err
			}
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			return err
		}
		epoch = acct.SecurityEpoch
		if principal.TenantID == "" && acct.TenantID != "" {
			tenantID = NormalizeTenant(acct.TenantID)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	dcHash, exists := s.deviceHashByUserCode[normCode]
	if !exists {
		return ErrInvalidGrant
	}
	rec, exists := s.deviceByHash[dcHash]
	if !exists || rec.Consumed {
		return ErrInvalidGrant
	}
	if !now.Before(rec.ExpiresAt) {
		delete(s.deviceHashByUserCode, normCode)
		return ErrDeviceCodeExpired
	}
	if rec.Status != deviceStatusPending {
		return ErrInvalidGrant
	}

	cl, clOK := s.clients[rec.ClientID]
	if !clOK {
		return ErrInvalidClient
	}

	finalScopes := slices.Clone(rec.RequestedScopes)
	if len(approvedScopes) > 0 {
		validated, err := validateRequestedScopes(approvedScopes, cl.AllowedScopes)
		if err != nil {
			return err
		}
		finalScopes = validated
	}

	rec.AccountID = accountID
	rec.TenantID = tenantID
	rec.SecurityEpoch = epoch
	rec.ApprovedScopes = finalScopes
	rec.ApprovedAuthDetails = cloneAuthorizationDetails(rec.RequestedAuthDetails)
	rec.Status = deviceStatusApproved
	rec.ApprovedAt = now
	delete(s.deviceHashByUserCode, normCode)
	return nil
}

// DenyDeviceAuthorization marks a pending RFC 8628 user_code as denied by the resource owner ("access_denied").
func (s *OAuth2Server) DenyDeviceAuthorization(ctx context.Context, userCode string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normCode, ok := normalizeDeviceUserCode(userCode)
	if !ok {
		return ErrInvalidGrant
	}
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()

	dcHash, exists := s.deviceHashByUserCode[normCode]
	if !exists {
		return ErrInvalidGrant
	}
	rec, exists := s.deviceByHash[dcHash]
	if !exists || rec.Consumed {
		return ErrInvalidGrant
	}
	if !now.Before(rec.ExpiresAt) {
		delete(s.deviceHashByUserCode, normCode)
		return ErrDeviceCodeExpired
	}
	if rec.Status != deviceStatusPending {
		return ErrInvalidGrant
	}
	rec.Status = deviceStatusDenied
	rec.DeniedAt = now
	delete(s.deviceHashByUserCode, normCode)
	return nil
}

func (s *OAuth2Server) exchangeDeviceCode(ctx context.Context, req TokenExchangeRequest) (*TokenResponse, error) {
	now := s.now()
	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeDeviceCode, false)
	if err != nil {
		return nil, err
	}
	effectiveCertThumb, err := s.resolveTokenCertThumbprint(ctx, cl, req.ClientCertificate, req.CertThumbprint)
	if err != nil {
		return nil, err
	}

	reqJKT := strings.TrimSpace(req.DPoPJKT)
	if reqJKT != "" && !isValidJWKThumbprint(reqJKT) {
		return nil, ErrInvalidDPoPProof
	}
	if cl.RequireDPoP && reqJKT == "" {
		return nil, ErrDPoPRequired
	}

	rawDC := strings.TrimSpace(req.DeviceCode)
	if rawDC == "" {
		return nil, ErrInvalidGrant
	}
	dcHash := sha256Hex("oauth2-dc:" + rawDC)

	s.mu.RLock()
	peekRec, exists := s.deviceByHash[dcHash]
	var peekAcctID string
	var peekStatus deviceAuthStatus
	if exists {
		peekAcctID = peekRec.AccountID
		peekStatus = peekRec.Status
	}
	s.mu.RUnlock()

	var liveAcct *Account
	var liveEpoch int64
	var liveUsername string
	if exists && peekStatus == deviceStatusApproved && s.cfg.Store != nil && peekAcctID != "" {
		acct, err := s.cfg.Store.GetAccountByID(ctx, peekAcctID)
		if err != nil {
			return nil, ErrInvalidGrant
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			return nil, ErrInvalidGrant
		}
		liveAcct = acct
		liveEpoch = acct.SecurityEpoch
		liveUsername = acct.Username
		if liveUsername == "" {
			liveUsername = acct.Email
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.deviceByHash[dcHash]
	if !ok || rec.Consumed {
		return nil, ErrInvalidGrant
	}
	if subtle.ConstantTimeCompare([]byte(rec.ClientID), []byte(cl.ClientID)) != 1 {
		return nil, ErrInvalidGrant
	}
	if !now.Before(rec.ExpiresAt) {
		rec.Consumed = true
		rec.ConsumedAt = now
		delete(s.deviceHashByUserCode, rec.NormalizedUser)
		return nil, ErrDeviceCodeExpired
	}
	if rec.Status == deviceStatusDenied {
		rec.Consumed = true
		rec.ConsumedAt = now
		return nil, ErrAccessDenied
	}

	// RFC 8628 §3.5: Enforce polling interval; if polled too fast, increase required interval by +5 seconds!
	if !rec.LastPolledAt.IsZero() && now.Sub(rec.LastPolledAt) < rec.PollInterval {
		rec.PollInterval += 5 * time.Second
		rec.LastPolledAt = now
		return nil, ErrSlowDown
	}

	if rec.Status == deviceStatusPending {
		rec.LastPolledAt = now
		return nil, ErrAuthorizationPending
	}

	// Approved! Narrow any requested authorization_details before consuming single-use device_code.
	authDetails, err := s.ValidateAndNarrowAuthorizationDetails(req.AuthorizationDetails, rec.ApprovedAuthDetails, cl)
	if err != nil {
		return nil, err
	}
	rec.Consumed = true
	rec.ConsumedAt = now

	if s.cfg.Store != nil && rec.AccountID != "" && liveEpoch != rec.SecurityEpoch {
		return nil, ErrInvalidGrant
	}

	scopes := slices.Clone(rec.ApprovedScopes)
	audiences := slices.Clone(rec.Audience)
	epoch := rec.SecurityEpoch
	if liveEpoch > 0 {
		epoch = liveEpoch
	}

	rawAccess, err := s.mintAccessTokenWithConfirmationsAndRARLocked(
		GrantTypeDeviceCode,
		rec.FamilyID,
		cl.ClientID,
		rec.AccountID,
		liveUsername,
		rec.TenantID,
		audiences,
		scopes,
		authDetails,
		epoch,
		reqJKT,
		effectiveCertThumb,
		now,
	)
	if err != nil {
		return nil, err
	}

	var rawRefresh string
	if slices.Contains(scopes, "offline_access") {
		rawRefresh, err = s.mintRefreshTokenWithConfirmationsAndRARLocked(
			rec.FamilyID,
			cl.ClientID,
			rec.AccountID,
			rec.TenantID,
			audiences,
			scopes,
			authDetails,
			epoch,
			reqJKT,
			effectiveCertThumb,
			now,
		)
		if err != nil {
			return nil, err
		}
	}

	var rawIDToken string
	if slices.Contains(scopes, "openid") && rec.AccountID != "" {
		rawIDToken, err = s.signOIDCIDTokenExt(
			cl.ClientID,
			rec.AccountID,
			rec.TenantID,
			"",
			scopes,
			rawAccess,
			liveAcct,
			now,
			oidcIDTokenOptions{
				CertThumbprint: effectiveCertThumb,
				DPoPJKT:        reqJKT,
			},
		)
		if err != nil {
			return nil, err
		}
	}

	tokType := "Bearer"
	if reqJKT != "" {
		tokType = "DPoP"
	}
	return &TokenResponse{
		AccessToken:          rawAccess,
		TokenType:            tokType,
		ExpiresIn:            int64(s.cfg.AccessTokenTTL.Seconds()),
		RefreshToken:         rawRefresh,
		IDToken:              rawIDToken,
		Scope:                strings.Join(scopes, " "),
		AuthorizationDetails: cloneAuthorizationDetails(authDetails),
	}, nil
}

// DeviceAuthorizationHandler returns an http.Handler for POST /oauth/device_authorization (RFC 8628 §3.1).
func (s *OAuth2Server) DeviceAuthorizationHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		if err := r.ParseForm(); err != nil {
			writeOAuthTokenError(w, ErrInvalidGrant)
			return
		}
		if len(r.PostForm["authorization_details"]) > 1 {
			writeOAuthTokenError(w, ErrInvalidAuthorizationDetails)
			return
		}
		ctx, clientID, clientSecret, clientCert, _, err := s.prepareHTTPClientAuth(r)
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		var authDetails []AuthorizationDetail
		if rawAD, hasAD := r.PostForm["authorization_details"]; hasAD {
			parsedAD, adErr := ParseAuthorizationDetailsJSON(rawAD[0])
			if adErr != nil {
				writeOAuthTokenError(w, adErr)
				return
			}
			authDetails = parsedAD
		}
		var scopes []string
		if rawScope := strings.TrimSpace(r.PostForm.Get("scope")); rawScope != "" {
			scopes = strings.Fields(rawScope)
		}
		res, err := s.StartDeviceAuthorization(ctx, DeviceAuthorizationRequest{
			ClientID:             clientID,
			ClientSecret:         clientSecret,
			ClientCertificate:    clientCert,
			Scopes:               scopes,
			Audience:             r.PostForm.Get("audience"),
			AuthorizationDetails: authDetails,
		})
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		writeOAuthJSON(w, http.StatusOK, res)
	})
}

// DeviceVerificationHandler handles POST /oauth/device/verify for an authenticated Principal approving or denying a user_code.
func (s *OAuth2Server) DeviceVerificationHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil || p.AccountID == "" {
			writeAuthError(w, r, http.StatusUnauthorized, ErrUnauthenticated)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)

		var userCode, action, rawScope string
		if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
			var body struct {
				UserCode string `json:"user_code"`
				Action   string `json:"action"`
				Scope    string `json:"scope"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeOAuthTokenError(w, ErrInvalidGrant)
				return
			}
			userCode = body.UserCode
			action = body.Action
			rawScope = body.Scope
		} else {
			if err := r.ParseForm(); err != nil {
				writeOAuthTokenError(w, ErrInvalidGrant)
				return
			}
			userCode = r.PostForm.Get("user_code")
			action = r.PostForm.Get("action")
			rawScope = r.PostForm.Get("scope")
		}

		switch strings.ToLower(strings.TrimSpace(action)) {
		case "deny":
			if err := s.DenyDeviceAuthorization(r.Context(), userCode); err != nil {
				writeOAuthTokenError(w, err)
				return
			}
			writeOAuthJSON(w, http.StatusOK, map[string]string{"status": "denied"})
		case "", "approve":
			var approvedScopes []string
			if strings.TrimSpace(rawScope) != "" {
				approvedScopes = strings.Fields(rawScope)
			}
			if err := s.ApproveDeviceAuthorization(r.Context(), userCode, p, approvedScopes); err != nil {
				writeOAuthTokenError(w, err)
				return
			}
			writeOAuthJSON(w, http.StatusOK, map[string]string{"status": "approved"})
		default:
			writeOAuthTokenError(w, ErrInvalidGrant)
		}
	})
}

// ============================================================================
// RFC 7591: OAuth 2.0 Dynamic Client Registration Protocol
// ============================================================================

// JWKSet represents an RFC 7517 JSON Web Key Set (`{"keys":[...]}`) for client metadata registration.
type JWKSet struct {
	Keys []map[string]any `json:"keys,omitempty"`
}

// DynamicClientRegistrationRequest represents an RFC 7591 §2 / RFC 8705 / RFC 9101 / RFC 9396 / OpenID CIBA Client Metadata registration payload.
type DynamicClientRegistrationRequest struct {
	ClientName                            string   `json:"client_name,omitempty"`
	RedirectURIs                          []string `json:"redirect_uris,omitempty"`
	GrantTypes                            []string `json:"grant_types,omitempty"`
	ResponseTypes                         []string `json:"response_types,omitempty"`
	TokenEndpointAuthMethod               string   `json:"token_endpoint_auth_method,omitempty"`
	Scope                                 string   `json:"scope,omitempty"`
	Audiences                             []string `json:"audiences,omitempty"`
	TenantID                              string   `json:"tenant_id,omitempty"`
	DPoPBoundAccessTokens                 bool     `json:"dpop_bound_access_tokens,omitempty"`
	RequirePushedAuthReq                  bool     `json:"require_pushed_authorization_requests,omitempty"`
	RequireSignedRequestObject            bool     `json:"require_signed_request_object,omitempty"`
	RequestObjectSigningAlg               string   `json:"request_object_signing_alg,omitempty"`
	AuthorizationDetailsTypes             []string `json:"authorization_details_types,omitempty"`
	TLSClientAuthSubjectDN                string   `json:"tls_client_auth_subject_dn,omitempty"`
	TLSClientAuthSANDNS                   string   `json:"tls_client_auth_san_dns,omitempty"`
	TLSClientAuthSANURI                   string   `json:"tls_client_auth_san_uri,omitempty"`
	TLSClientAuthSANIP                    string   `json:"tls_client_auth_san_ip,omitempty"`
	TLSClientAuthSANEmail                 string   `json:"tls_client_auth_san_email,omitempty"`
	TLSClientCertificateBoundAccessTokens bool     `json:"tls_client_certificate_bound_access_tokens,omitempty"`
	ClientCertThumbprintSHA256            string   `json:"client_cert_thumbprint_sha256,omitempty"`
	ClientCertPEM                         string   `json:"client_cert_pem,omitempty"`
	JWKS                                  *JWKSet  `json:"jwks,omitempty"`
	BackchannelTokenDeliveryMode          string   `json:"backchannel_token_delivery_mode,omitempty"`
	BackchannelClientNotificationEndpoint string   `json:"backchannel_client_notification_endpoint,omitempty"`
	BackchannelUserCodeParameter          bool     `json:"backchannel_user_code_parameter,omitempty"`
}

// DynamicClientRegistrationResponse represents an RFC 7591 §3.2.1 201 Created client information response.
type DynamicClientRegistrationResponse struct {
	ClientID                              string   `json:"client_id"`
	ClientSecret                          string   `json:"client_secret,omitempty"`
	ClientIDIssuedAt                      int64    `json:"client_id_issued_at"`
	ClientSecretExpiresAt                 int64    `json:"client_secret_expires_at,omitempty"`
	ClientName                            string   `json:"client_name,omitempty"`
	RedirectURIs                          []string `json:"redirect_uris,omitempty"`
	GrantTypes                            []string `json:"grant_types"`
	ResponseTypes                         []string `json:"response_types,omitempty"`
	TokenEndpointAuthMethod               string   `json:"token_endpoint_auth_method"`
	Scope                                 string   `json:"scope,omitempty"`
	DPoPBoundAccessTokens                 bool     `json:"dpop_bound_access_tokens,omitempty"`
	RequirePushedAuthReq                  bool     `json:"require_pushed_authorization_requests,omitempty"`
	RequireSignedRequestObject            bool     `json:"require_signed_request_object,omitempty"`
	RequestObjectSigningAlg               string   `json:"request_object_signing_alg,omitempty"`
	AuthorizationDetailsTypes             []string `json:"authorization_details_types,omitempty"`
	TLSClientAuthSubjectDN                string   `json:"tls_client_auth_subject_dn,omitempty"`
	TLSClientAuthSANDNS                   string   `json:"tls_client_auth_san_dns,omitempty"`
	TLSClientAuthSANURI                   string   `json:"tls_client_auth_san_uri,omitempty"`
	TLSClientAuthSANIP                    string   `json:"tls_client_auth_san_ip,omitempty"`
	TLSClientAuthSANEmail                 string   `json:"tls_client_auth_san_email,omitempty"`
	TLSClientCertificateBoundAccessTokens bool     `json:"tls_client_certificate_bound_access_tokens,omitempty"`
	BackchannelTokenDeliveryMode          string   `json:"backchannel_token_delivery_mode,omitempty"`
	BackchannelClientNotificationEndpoint string   `json:"backchannel_client_notification_endpoint,omitempty"`
	BackchannelUserCodeParameter          bool     `json:"backchannel_user_code_parameter,omitempty"`
}

// String redacts ClientSecret when logging DynamicClientRegistrationResponse.
func (r DynamicClientRegistrationResponse) String() string {
	return fmt.Sprintf("DynamicClientRegistrationResponse{ClientID:%q, AuthMethod:%q, ClientSecret:\"[REDACTED]\"}", r.ClientID, r.TokenEndpointAuthMethod)
}

// GoString redacts ClientSecret when formatting with %#v.
func (r DynamicClientRegistrationResponse) GoString() string {
	return r.String()
}

// RegisterDynamicClient validates and registers a new OAuth 2.0 client per RFC 7591, RFC 8705, and OpenID CIBA Core 1.0.
// Secret-based confidential clients receive a one-time high-entropy client_secret while OAuth2Server stores only HashClientSecretSHA256.
func (s *OAuth2Server) RegisterDynamicClient(ctx context.Context, req DynamicClientRegistrationRequest) (*DynamicClientRegistrationResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !s.cfg.EnableDynamicClientRegistration {
		return nil, ErrDynamicRegistrationDisabled
	}

	authMethod := strings.TrimSpace(req.TokenEndpointAuthMethod)
	if authMethod == "" {
		authMethod = "client_secret_basic"
	}
	var isPublic bool
	var issueSecret bool
	switch authMethod {
	case "none":
		isPublic = true
	case "client_secret_basic", "client_secret_post":
		issueSecret = true
	case ClientAuthTLSClientAuth, ClientAuthSelfSignedTLS, ClientAuthPrivateKeyJWT:
		isPublic = false
	default:
		return nil, ErrInvalidClientMetadata
	}

	grantTypes := slices.Clone(req.GrantTypes)
	if len(grantTypes) == 0 {
		grantTypes = []string{GrantTypeAuthorizationCode}
	}
	dedupGrants := make([]string, 0, len(grantTypes))
	for _, gt := range grantTypes {
		trimmed := strings.TrimSpace(gt)
		switch trimmed {
		case GrantTypeAuthorizationCode, GrantTypeRefreshToken, GrantTypeDeviceCode:
		case GrantTypeClientCredentials, GrantTypeCIBA:
			if isPublic {
				return nil, ErrInvalidClientMetadata
			}
		default:
			return nil, ErrInvalidClientMetadata
		}
		if !slices.Contains(dedupGrants, trimmed) {
			dedupGrants = append(dedupGrants, trimmed)
		}
	}

	hasAuthCode := slices.Contains(dedupGrants, GrantTypeAuthorizationCode)
	var responseTypes []string
	if len(req.ResponseTypes) > 0 {
		for _, rt := range req.ResponseTypes {
			if strings.TrimSpace(rt) != "code" || !hasAuthCode {
				return nil, ErrInvalidClientMetadata
			}
		}
		responseTypes = []string{"code"}
	} else if hasAuthCode {
		responseTypes = []string{"code"}
	}

	if hasAuthCode && len(req.RedirectURIs) == 0 {
		return nil, ErrInvalidRedirectURI
	}
	redirectURIs := make([]string, 0, len(req.RedirectURIs))
	for _, uri := range req.RedirectURIs {
		if err := ValidateOAuthRedirectURI(uri); err != nil {
			return nil, ErrInvalidRedirectURI
		}
		if !slices.Contains(redirectURIs, uri) {
			redirectURIs = append(redirectURIs, uri)
		}
	}

	var allowedScopes []string
	if strings.TrimSpace(req.Scope) != "" {
		normScopes, err := normalizeScopeList([]string{req.Scope})
		if err != nil {
			return nil, ErrInvalidClientMetadata
		}
		allowedScopes = normScopes
	} else {
		allowedScopes = []string{"openid", "profile", "email", "offline_access"}
	}

	idHex, err := randomHexID(16)
	if err != nil {
		return nil, err
	}
	clientID := "rgo_cl_" + idHex

	var rawSecret, secretHash string
	if issueSecret {
		secRand, err := randomBase64URL(32)
		if err != nil {
			return nil, err
		}
		rawSecret = "rgo_cs_" + secRand
		secretHash = HashClientSecretSHA256(rawSecret)
	}

	var jwksKeys []map[string]any
	if req.JWKS != nil && len(req.JWKS.Keys) > 0 {
		jwksKeys = req.JWKS.Keys
	}

	now := s.now()
	clCfg := OAuthClientConfig{
		ClientID:                              clientID,
		ClientName:                            strings.TrimSpace(req.ClientName),
		TenantID:                              NormalizeTenant(req.TenantID),
		Public:                                isPublic,
		ClientSecretHash:                      secretHash,
		TokenEndpointAuthMethod:               authMethod,
		RedirectURIs:                          redirectURIs,
		AllowedGrantTypes:                     dedupGrants,
		AllowedScopes:                         allowedScopes,
		Audiences:                             slices.Clone(req.Audiences),
		RequireDPoP:                           req.DPoPBoundAccessTokens,
		RequirePAR:                            req.RequirePushedAuthReq,
		RequireSignedRequestObject:            req.RequireSignedRequestObject,
		RequestObjectSigningAlg:               req.RequestObjectSigningAlg,
		AuthorizationDetailsTypes:             slices.Clone(req.AuthorizationDetailsTypes),
		TLSClientAuthSubjectDN:                req.TLSClientAuthSubjectDN,
		TLSClientAuthSANDNS:                   req.TLSClientAuthSANDNS,
		TLSClientAuthSANURI:                   req.TLSClientAuthSANURI,
		TLSClientAuthSANIP:                    req.TLSClientAuthSANIP,
		TLSClientAuthSANEmail:                 req.TLSClientAuthSANEmail,
		ClientCertThumbprintSHA256:            req.ClientCertThumbprintSHA256,
		ClientCertPEM:                         req.ClientCertPEM,
		JWKS:                                  jwksKeys,
		TLSClientCertificateBoundAccessTokens: req.TLSClientCertificateBoundAccessTokens,
		BackchannelTokenDeliveryMode:          req.BackchannelTokenDeliveryMode,
		BackchannelClientNotificationEndpoint: req.BackchannelClientNotificationEndpoint,
		BackchannelUserCodeParameter:          req.BackchannelUserCodeParameter,
	}
	if err := s.validateAndNormalizeClientConfig(&clCfg); err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.dynamicClientCount >= s.cfg.DynamicClientMaxCount {
		s.mu.Unlock()
		return nil, ErrInvalidClientMetadata
	}
	s.clients[clientID] = clCfg.Clone()
	s.dynamicClientCount++
	s.mu.Unlock()

	return &DynamicClientRegistrationResponse{
		ClientID:                              clientID,
		ClientSecret:                          rawSecret,
		ClientIDIssuedAt:                      now.Unix(),
		ClientSecretExpiresAt:                 0,
		ClientName:                            clCfg.ClientName,
		RedirectURIs:                          slices.Clone(clCfg.RedirectURIs),
		GrantTypes:                            slices.Clone(clCfg.AllowedGrantTypes),
		ResponseTypes:                         responseTypes,
		TokenEndpointAuthMethod:               clCfg.TokenEndpointAuthMethod,
		Scope:                                 strings.Join(clCfg.AllowedScopes, " "),
		DPoPBoundAccessTokens:                 clCfg.RequireDPoP,
		RequirePushedAuthReq:                  clCfg.RequirePAR,
		RequireSignedRequestObject:            clCfg.RequireSignedRequestObject,
		RequestObjectSigningAlg:               clCfg.RequestObjectSigningAlg,
		AuthorizationDetailsTypes:             slices.Clone(clCfg.AuthorizationDetailsTypes),
		TLSClientAuthSubjectDN:                clCfg.TLSClientAuthSubjectDN,
		TLSClientAuthSANDNS:                   clCfg.TLSClientAuthSANDNS,
		TLSClientAuthSANURI:                   clCfg.TLSClientAuthSANURI,
		TLSClientAuthSANIP:                    clCfg.TLSClientAuthSANIP,
		TLSClientAuthSANEmail:                 clCfg.TLSClientAuthSANEmail,
		TLSClientCertificateBoundAccessTokens: clCfg.TLSClientCertificateBoundAccessTokens,
		BackchannelTokenDeliveryMode:          clCfg.BackchannelTokenDeliveryMode,
		BackchannelClientNotificationEndpoint: clCfg.BackchannelClientNotificationEndpoint,
		BackchannelUserCodeParameter:          clCfg.BackchannelUserCodeParameter,
	}, nil
}

// DynamicClientRegistrationHandler returns an http.Handler for POST /oauth/register implementing RFC 7591.
func (s *OAuth2Server) DynamicClientRegistrationHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !s.cfg.EnableDynamicClientRegistration {
			writeOAuthJSON(w, http.StatusForbidden, map[string]string{
				"error":             "access_denied",
				"error_description": ErrDynamicRegistrationDisabled.Error(),
			})
			return
		}

		if expectedTok := strings.TrimSpace(s.cfg.InitialRegistrationToken); expectedTok != "" {
			authz := strings.TrimSpace(r.Header.Get("Authorization"))
			var presented string
			if len(authz) >= 7 && strings.EqualFold(authz[:7], "Bearer ") {
				presented = strings.TrimSpace(authz[7:])
			}
			if len(presented) != len(expectedTok) || subtle.ConstantTimeCompare([]byte(presented), []byte(expectedTok)) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "invalid_token",
					"error_description": "auth: valid initial registration access token required",
				})
				return
			}
		}

		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var req DynamicClientRegistrationRequest
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&req); err != nil {
			writeOAuthJSON(w, http.StatusBadRequest, map[string]string{
				"error":             "invalid_client_metadata",
				"error_description": "malformed JSON registration request",
			})
			return
		}

		res, err := s.RegisterDynamicClient(r.Context(), req)
		if err != nil {
			errCode := "invalid_client_metadata"
			if errors.Is(err, ErrInvalidRedirectURI) {
				errCode = "invalid_redirect_uri"
			}
			writeOAuthJSON(w, http.StatusBadRequest, map[string]string{
				"error":             errCode,
				"error_description": err.Error(),
			})
			return
		}
		writeOAuthJSON(w, http.StatusCreated, res)
	})
}

// ============================================================================
// RFC 8414 / OpenID Connect Discovery 1.0 & UserInfo
// ============================================================================

// OIDCDiscoveryDocument represents the OpenID Connect Discovery 1.0 / RFC 8414 / RFC 8705 / RFC 9101 / RFC 9396 / OpenID CIBA metadata document.
type OIDCDiscoveryDocument struct {
	Issuer                                    string   `json:"issuer"`
	JWKSURI                                   string   `json:"jwks_uri,omitempty"`
	AuthorizationEndpoint                     string   `json:"authorization_endpoint"`
	TokenEndpoint                             string   `json:"token_endpoint"`
	UserInfoEndpoint                          string   `json:"userinfo_endpoint"`
	RevocationEndpoint                        string   `json:"revocation_endpoint"`
	IntrospectionEndpoint                     string   `json:"introspection_endpoint"`
	PushedAuthorizationRequestEndpoint        string   `json:"pushed_authorization_request_endpoint"`
	DeviceAuthorizationEndpoint               string   `json:"device_authorization_endpoint"`
	BackchannelAuthenticationEndpoint         string   `json:"backchannel_authentication_endpoint"`
	RegistrationEndpoint                      string   `json:"registration_endpoint,omitempty"`
	ResponseTypesSupported                    []string `json:"response_types_supported"`
	GrantTypesSupported                       []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported             []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported         []string `json:"token_endpoint_auth_methods_supported"`
	DPoPSigningAlgValuesSupported             []string `json:"dpop_signing_alg_values_supported"`
	IDTokenSigningAlgValuesSupported          []string `json:"id_token_signing_alg_values_supported"`
	TLSClientCertificateBoundAccessTokens     bool     `json:"tls_client_certificate_bound_access_tokens"`
	BackchannelTokenDeliveryModesSupported    []string `json:"backchannel_token_delivery_modes_supported"`
	BackchannelUserCodeParameterSupported     bool     `json:"backchannel_user_code_parameter_supported"`
	RequestParameterSupported                 bool     `json:"request_parameter_supported"`
	RequestURIParameterSupported              bool     `json:"request_uri_parameter_supported"`
	RequireSignedRequestObject                bool     `json:"require_signed_request_object,omitempty"`
	RequireEncryptedRequestObject             bool     `json:"require_encrypted_request_object,omitempty"`
	RequestObjectSigningAlgValuesSupported    []string `json:"request_object_signing_alg_values_supported,omitempty"`
	RequestObjectEncryptionAlgValuesSupported []string `json:"request_object_encryption_alg_values_supported,omitempty"`
	RequestObjectEncryptionEncValuesSupported []string `json:"request_object_encryption_enc_values_supported,omitempty"`
	AuthorizationDetailsTypesSupported        []string `json:"authorization_details_types_supported,omitempty"`
	ACRValuesSupported                        []string `json:"acr_values_supported,omitempty"`
	ScopesSupported                           []string `json:"scopes_supported"`
}

// DiscoveryMetadata builds the server's current OIDCDiscoveryDocument.
func (s *OAuth2Server) DiscoveryMetadata() OIDCDiscoveryDocument {
	base := strings.TrimRight(s.cfg.Issuer, "/")
	doc := OIDCDiscoveryDocument{
		Issuer:                             s.cfg.Issuer,
		JWKSURI:                            base + "/.well-known/jwks.json",
		AuthorizationEndpoint:              base + "/oauth/authorize",
		TokenEndpoint:                      base + "/oauth/token",
		UserInfoEndpoint:                   base + "/oauth/userinfo",
		RevocationEndpoint:                 base + "/oauth/revoke",
		IntrospectionEndpoint:              base + "/oauth/introspect",
		PushedAuthorizationRequestEndpoint: base + "/oauth/par",
		DeviceAuthorizationEndpoint:        base + "/oauth/device_authorization",
		BackchannelAuthenticationEndpoint:  base + "/oauth/bc-authorize",
		ResponseTypesSupported:             []string{"code"},
		GrantTypesSupported: []string{
			GrantTypeAuthorizationCode,
			GrantTypeRefreshToken,
			GrantTypeClientCredentials,
			GrantTypeDeviceCode,
			GrantTypeCIBA,
			GrantTypePreAuthorizedCode,
			GrantTypeTokenExchange,
		},
		CodeChallengeMethodsSupported: []string{"S256"},
		TokenEndpointAuthMethodsSupported: []string{
			"client_secret_basic",
			"client_secret_post",
			ClientAuthPrivateKeyJWT,
			ClientAuthTLSClientAuth,
			ClientAuthSelfSignedTLS,
			"none",
		},
		DPoPSigningAlgValuesSupported:          []string{"ES256", "RS256"},
		IDTokenSigningAlgValuesSupported:       []string{"HS256"},
		TLSClientCertificateBoundAccessTokens:  true,
		BackchannelTokenDeliveryModesSupported: []string{CIBADeliveryPoll, CIBADeliveryPing, CIBADeliveryPush},
		BackchannelUserCodeParameterSupported:  true,
		RequestParameterSupported:              !s.cfg.DisableRequestObject,
		RequestURIParameterSupported:           true,
		RequireSignedRequestObject:             s.cfg.RequireSignedRequestObject || s.cfg.RequireEncryptedRequestObject,
		AuthorizationDetailsTypesSupported:     slices.Clone(s.cfg.AuthorizationDetailsTypesSupported),
		ACRValuesSupported:                     s.supportedACRValues(),
		ScopesSupported:                        []string{"openid", "profile", "email", "offline_access"},
	}
	if !s.cfg.DisableRequestObject {
		doc.RequestObjectSigningAlgValuesSupported = []string{"ES256", "RS256", "EdDSA"}
		if len(s.cfg.RequestObjectEncryptionKeys) > 0 {
			doc.RequireEncryptedRequestObject = s.cfg.RequireEncryptedRequestObject
			doc.RequestObjectEncryptionAlgValuesSupported = []string{JWEAlgRSAOAEP256, JWEAlgECDHES, JWEAlgECDHESA256KW}
			doc.RequestObjectEncryptionEncValuesSupported = []string{JWEEncA256GCM}
		}
	}
	if s.cfg.EnableDynamicClientRegistration {
		doc.RegistrationEndpoint = base + "/oauth/register"
	}
	return doc
}

// DiscoveryHandler serves GET /.well-known/openid-configuration (and /.well-known/oauth-authorization-server).
func (s *OAuth2Server) DiscoveryHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeOAuthJSON(w, http.StatusOK, s.DiscoveryMetadata())
	})
}

// UserInfoHandler serves OIDC /oauth/userinfo supporting both DPoP-bound and standard Bearer access tokens.
func (s *OAuth2Server) UserInfoHandler() http.Handler {
	core := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		p, _ := PrincipalFromContext(r.Context())
		claims, ok := AccessTokenClaimsFromContext(r.Context())
		if !ok || claims == nil {
			writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
			return
		}
		info := map[string]any{
			"sub":       claims.Subject,
			"client_id": claims.ClientID,
			"scope":     claims.Scope,
		}
		if claims.TenantID != "" {
			info["tenant_id"] = claims.TenantID
		}
		if p != nil {
			if slices.Contains(claims.Scopes, "profile") || slices.Contains(claims.Scopes, "openid") {
				if p.Username != "" {
					info["preferred_username"] = p.Username
				}
				if p.DisplayName != "" {
					info["name"] = p.DisplayName
				}
			}
			if slices.Contains(claims.Scopes, "email") && p.Email != "" {
				info["email"] = p.Email
				if s.cfg.Store != nil {
					if acct, err := s.cfg.Store.GetAccountByID(r.Context(), p.AccountID); err == nil && acct != nil {
						info["email_verified"] = acct.EmailVerified || !acct.EmailVerifiedAt.IsZero()
					}
				}
			}
		}
		writeOAuthJSON(w, http.StatusOK, info)
	})
	return s.DPoPResourceMiddleware(DPoPResourceOptions{
		AllowBearer: true,
	})(core)
}
