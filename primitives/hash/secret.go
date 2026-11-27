package hash

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

const redactedSecretPlaceholder = "[REDACTED]"

// SecretKey holds sensitive cryptographic key material (such as HMAC keys, KDF master secrets,
// or password peppers) while preventing accidental exposure in logs, fmt.Printf, or JSON serialization.
type SecretKey struct {
	raw []byte
}

// NewSecretKey copies b into a new SecretKey.
func NewSecretKey(b []byte) SecretKey {
	if len(b) == 0 {
		return SecretKey{}
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return SecretKey{raw: cp}
}

// NewSecretKeyFromString copies s into a new SecretKey.
func NewSecretKeyFromString(s string) SecretKey {
	if len(s) == 0 {
		return SecretKey{}
	}
	return SecretKey{raw: []byte(s)}
}

// GenerateSecretKey generates a cryptographically random SecretKey of size bytes using crypto/rand.
func GenerateSecretKey(size int) (SecretKey, error) {
	if size <= 0 || size > 4096 {
		return SecretKey{}, fmt.Errorf("%w: requested %d bytes", ErrInvalidKeyLength, size)
	}
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return SecretKey{}, err
	}
	return SecretKey{raw: b}, nil
}

// GenerateSalt generates cryptographically random salt bytes of size length using crypto/rand.
func GenerateSalt(size int) ([]byte, error) {
	if size < 8 || size > 1024 {
		return nil, fmt.Errorf("%w: salt size %d must be between 8 and 1024 bytes", ErrInvalidKeyLength, size)
	}
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// Len returns the length of the key in bytes.
func (k SecretKey) Len() int {
	return len(k.raw)
}

// IsZero reports whether the key is empty.
func (k SecretKey) IsZero() bool {
	return len(k.raw) == 0
}

// Expose returns a defensive copy of the underlying key bytes for explicit cryptographic use.
func (k SecretKey) Expose() []byte {
	if len(k.raw) == 0 {
		return nil
	}
	cp := make([]byte, len(k.raw))
	copy(cp, k.raw)
	return cp
}

// Clone returns an independent copy of k.
func (k SecretKey) Clone() SecretKey {
	return NewSecretKey(k.raw)
}

// Zero overwrites the underlying key slice in memory with zeros.
func (k *SecretKey) Zero() {
	if k == nil {
		return
	}
	clear(k.raw)
	k.raw = nil
}

// Equal performs a constant-time comparison between two SecretKeys.
func (k SecretKey) Equal(other SecretKey) bool {
	if len(k.raw) == 0 && len(other.raw) == 0 {
		return true
	}
	return subtle.ConstantTimeCompare(k.raw, other.raw) == 1
}

// String always returns "[REDACTED]" so SecretKey is never leaked in logs.
func (SecretKey) String() string { return redactedSecretPlaceholder }

// GoString always returns "hash.SecretKey([REDACTED])" for %#v formatting.
func (SecretKey) GoString() string { return "hash.SecretKey(" + redactedSecretPlaceholder + ")" }

// Format implements fmt.Formatter to guarantee all format verbs (%s, %v, %+v, %#v, %q, %x) redact the key.
func (SecretKey) Format(f fmt.State, verb rune) {
	if verb == 'v' && f.Flag('#') {
		_, _ = f.Write([]byte("hash.SecretKey(" + redactedSecretPlaceholder + ")"))
		return
	}
	_, _ = f.Write([]byte(redactedSecretPlaceholder))
}

// MarshalText implements encoding.TextMarshaler by returning "[REDACTED]".
func (SecretKey) MarshalText() ([]byte, error) {
	return []byte(redactedSecretPlaceholder), nil
}

// MarshalJSON implements json.Marshaler by returning `"[REDACTED]"`.
func (SecretKey) MarshalJSON() ([]byte, error) {
	return []byte(`"` + redactedSecretPlaceholder + `"`), nil
}

// ZeroBytes overwrites b with zeros in place.
func ZeroBytes(b []byte) {
	clear(b)
}

// EqualBytes compares a and b in constant time.
func EqualBytes(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}

// EqualStrings compares a and b in constant time.
func EqualStrings(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// EqualHex decodes two hexadecimal digest strings and compares their raw bytes in constant time.
// Returns false if either string is not valid hexadecimal or is empty.
func EqualHex(hexA, hexB string) bool {
	a, errA := hex.DecodeString(strings.TrimSpace(hexA))
	b, errB := hex.DecodeString(strings.TrimSpace(hexB))
	if errA != nil || errB != nil || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}

// EqualBase64 decodes two base64 (standard, raw standard, URL, or raw URL) digest strings
// and compares their raw bytes in constant time.
func EqualBase64(b64A, b64B string) bool {
	a, errA := decodeFlexibleBase64(strings.TrimSpace(b64A))
	b, errB := decodeFlexibleBase64(strings.TrimSpace(b64B))
	if errA != nil || errB != nil || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}

func decodeFlexibleBase64(s string) ([]byte, error) {
	if s == "" {
		return nil, ErrInvalidDigestFormat
	}
	if strings.ContainsAny(s, "-_") {
		if strings.HasSuffix(s, "=") {
			return base64.URLEncoding.DecodeString(s)
		}
		return base64.RawURLEncoding.DecodeString(s)
	}
	if strings.HasSuffix(s, "=") {
		return base64.StdEncoding.DecodeString(s)
	}
	return base64.RawStdEncoding.DecodeString(s)
}
