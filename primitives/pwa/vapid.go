package pwa

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"
)

// VAPIDKeys holds a URL-safe base64-encoded P-256 keypair for RFC 8292 Voluntary
// Application Server Identification (VAPID).
type VAPIDKeys struct {
	PublicKey  string `json:"public_key"`  // Base64URL (unpadded) 65-byte uncompressed P-256 point (0x04 || X || Y)
	PrivateKey string `json:"private_key"` // Base64URL (unpadded) 32-byte P-256 private scalar (sensitive)
}

// Redacted returns a copy of VAPIDKeys with PrivateKey masked so it can never leak in logs.
func (k VAPIDKeys) Redacted() VAPIDKeys {
	out := k
	if out.PrivateKey != "" {
		out.PrivateKey = "[REDACTED]"
	}
	return out
}

// String implements fmt.Stringer with redaction of PrivateKey.
func (k VAPIDKeys) String() string {
	return fmt.Sprintf("VAPIDKeys{PublicKey:%q, PrivateKey:[REDACTED]}", k.PublicKey)
}

// GenerateVAPIDKeys generates a new P-256 keypair formatted per RFC 8292 (unpadded base64url).
func GenerateVAPIDKeys() (VAPIDKeys, error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return VAPIDKeys{}, fmt.Errorf("pwa: generate VAPID P-256 key: %w", err)
	}
	return VAPIDKeys{
		PublicKey:  base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		PrivateKey: base64.RawURLEncoding.EncodeToString(priv.Bytes()),
	}, nil
}

// ParseVAPIDKeys validates and decodes a base64url-encoded VAPID P-256 keypair into an
// *ecdsa.PrivateKey and raw 65-byte uncompressed public key.
func ParseVAPIDKeys(publicKeyB64, privateKeyB64 string) (*ecdsa.PrivateKey, []byte, error) {
	privBytes, err := decodeBase64URLFlexible(privateKeyB64)
	if err != nil || len(privBytes) != 32 {
		return nil, nil, errors.New("pwa: invalid VAPID private key (expected 32-byte base64url P-256 scalar)")
	}
	ecdhPriv, err := ecdh.P256().NewPrivateKey(privBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("pwa: invalid VAPID private scalar: %w", err)
	}
	derivedPub := ecdhPriv.PublicKey().Bytes()

	if strings.TrimSpace(publicKeyB64) != "" {
		pubBytes, err := decodeBase64URLFlexible(publicKeyB64)
		if err != nil || len(pubBytes) != 65 || pubBytes[0] != 0x04 {
			return nil, nil, errors.New("pwa: invalid VAPID public key (expected 65-byte uncompressed P-256 point)")
		}
		if !equalBytesConstant(pubBytes, derivedPub) {
			return nil, nil, errors.New("pwa: VAPID public key does not match private key")
		}
	}

	x := new(big.Int).SetBytes(derivedPub[1:33])
	y := new(big.Int).SetBytes(derivedPub[33:65])
	d := new(big.Int).SetBytes(privBytes)
	ecdsaPriv := &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     x,
			Y:     y,
		},
		D: d,
	}
	return ecdsaPriv, derivedPub, nil
}

func equalBytesConstant(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func decodeBase64URLFlexible(s string) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	trimmed = strings.TrimRight(trimmed, "=")
	if b, err := base64.RawURLEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(trimmed)
}

// ValidateVAPIDSubject checks that the VAPID subject claim is a valid `mailto:` or `https:` URI per RFC 8292 §2.1.
func ValidateVAPIDSubject(subject string) error {
	sub := strings.TrimSpace(subject)
	if sub == "" || containsControlChars(sub) {
		return errors.New("pwa: VAPID subject is required (mailto: or https: URI)")
	}
	if strings.HasPrefix(sub, "mailto:") {
		addr := strings.TrimPrefix(sub, "mailto:")
		if !strings.Contains(addr, "@") || len(addr) < 3 {
			return errors.New("pwa: invalid mailto: VAPID subject")
		}
		return nil
	}
	u, err := url.Parse(sub)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("pwa: VAPID subject must be a mailto: or https:// URI")
	}
	return nil
}

// BuildVAPIDAuthorizationHeader constructs the RFC 8292 `Authorization: vapid t=<jwt>, k=<pubKey>`
// header value and the legacy `Crypto-Key: p256ecdsa=<pubKey>` companion value for endpointURL.
// Per RFC 8292 §2, expiration is capped at 24 hours from now.
func BuildVAPIDAuthorizationHeader(endpointURL, subject string, keys VAPIDKeys, now time.Time, ttl time.Duration) (authHeader string, publicKeyB64 string, err error) {
	if err := ValidateVAPIDSubject(subject); err != nil {
		return "", "", err
	}
	u, err := url.Parse(strings.TrimSpace(endpointURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", "", fmt.Errorf("%w: invalid push endpoint URL", ErrPushInvalidEndpoint)
	}
	audience := u.Scheme + "://" + u.Host

	privKey, pubBytes, err := ParseVAPIDKeys(keys.PublicKey, keys.PrivateKey)
	if err != nil {
		return "", "", err
	}
	pubB64 := base64.RawURLEncoding.EncodeToString(pubBytes)

	if now.IsZero() {
		now = time.Now().UTC()
	}
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	if ttl > 24*time.Hour {
		ttl = 24 * time.Hour
	}
	exp := now.Add(ttl).Unix()

	headerJSON, err := json.Marshal(map[string]string{
		"typ": "JWT",
		"alg": "ES256",
	})
	if err != nil {
		return "", "", err
	}
	claimsJSON, err := json.Marshal(map[string]any{
		"aud": audience,
		"exp": exp,
		"sub": strings.TrimSpace(subject),
	})
	if err != nil {
		return "", "", err
	}

	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))

	rInt, sInt, err := ecdsa.Sign(rand.Reader, privKey, digest[:])
	if err != nil {
		return "", "", fmt.Errorf("pwa: sign VAPID JWT: %w", err)
	}
	var sig [64]byte
	rBytes := rInt.Bytes()
	sBytes := sInt.Bytes()
	copy(sig[32-len(rBytes):32], rBytes)
	copy(sig[64-len(sBytes):64], sBytes)

	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig[:])
	return fmt.Sprintf("vapid t=%s, k=%s", token, pubB64), pubB64, nil
}

// VerifyVAPIDToken parses and verifies an RFC 8292 `vapid t=<jwt>, k=<pub>` header against
// expectedAudience and now, returning the verified claims. Useful for protocol testing and push fixtures.
func VerifyVAPIDToken(authHeader, expectedAudience string, now time.Time) (map[string]any, error) {
	trimmed := strings.TrimSpace(authHeader)
	if !strings.HasPrefix(strings.ToLower(trimmed), "vapid ") {
		return nil, errors.New("pwa: missing 'vapid ' prefix in Authorization header")
	}
	rest := strings.TrimSpace(trimmed[6:])
	var tokenStr, keyB64 string
	for _, part := range strings.Split(rest, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch strings.TrimSpace(kv[0]) {
		case "t":
			tokenStr = strings.TrimSpace(kv[1])
		case "k":
			keyB64 = strings.TrimSpace(kv[1])
		}
	}
	if tokenStr == "" || keyB64 == "" {
		return nil, errors.New("pwa: VAPID header requires both t= and k= parameters")
	}

	pubBytes, err := decodeBase64URLFlexible(keyB64)
	if err != nil || len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		return nil, errors.New("pwa: invalid VAPID k= public key")
	}
	if _, err := ecdh.P256().NewPublicKey(pubBytes); err != nil {
		return nil, fmt.Errorf("pwa: VAPID public key not on P-256 curve: %w", err)
	}
	pubKey := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(pubBytes[1:33]),
		Y:     new(big.Int).SetBytes(pubBytes[33:65]),
	}

	segments := strings.Split(tokenStr, ".")
	if len(segments) != 3 {
		return nil, errors.New("pwa: malformed VAPID JWT")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(segments[0])
	if err != nil {
		return nil, err
	}
	var hdr map[string]string
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr["alg"] != "ES256" {
		return nil, errors.New("pwa: VAPID JWT header alg must be ES256")
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(segments[2])
	if err != nil || len(sigBytes) != 64 {
		return nil, errors.New("pwa: invalid ES256 signature length")
	}
	digest := sha256.Sum256([]byte(segments[0] + "." + segments[1]))
	rInt := new(big.Int).SetBytes(sigBytes[:32])
	sInt := new(big.Int).SetBytes(sigBytes[32:])
	if !ecdsa.Verify(pubKey, digest[:], rInt, sInt) {
		return nil, errors.New("pwa: VAPID JWT signature verification failed")
	}

	claimBytes, err := base64.RawURLEncoding.DecodeString(segments[1])
	if err != nil {
		return nil, err
	}
	var claims map[string]any
	if err := json.Unmarshal(claimBytes, &claims); err != nil {
		return nil, err
	}
	if expectedAudience != "" && claims["aud"] != expectedAudience {
		return nil, fmt.Errorf("pwa: VAPID aud mismatch: got %v, want %s", claims["aud"], expectedAudience)
	}
	expFloat, ok := claims["exp"].(float64)
	if !ok {
		return nil, errors.New("pwa: missing VAPID exp claim")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	expTime := time.Unix(int64(expFloat), 0)
	if now.After(expTime) {
		return nil, errors.New("pwa: VAPID JWT is expired")
	}
	if expTime.Sub(now) > 24*time.Hour+time.Minute {
		return nil, errors.New("pwa: VAPID JWT exp exceeds 24 hour maximum")
	}
	return claims, nil
}
