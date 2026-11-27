package hash

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	stdhash "hash"
	"io"
	"strconv"
	"strings"
	"time"
)

// NewHMAC constructs a standard hash.Hash computing HMAC with the specified cryptographic algorithm.
// Key must be non-empty. Legacy algorithms (SHA-1, MD5) require Options{AllowLegacy: true}.
func NewHMAC(alg Algorithm, key []byte, opts ...Options) (Hash, error) {
	if len(key) == 0 {
		return nil, fmt.Errorf("%w: HMAC key must not be empty", ErrInvalidKeyLength)
	}
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if _, err := New(alg, o); err != nil {
		return nil, err
	}
	constructor := func() stdhash.Hash {
		h, err := New(alg, o)
		if err != nil {
			panic(err)
		}
		return h
	}
	return hmac.New(constructor, key), nil
}

// ComputeHMAC computes an HMAC digest over data using alg and key.
func ComputeHMAC(alg Algorithm, key, data []byte, opts ...Options) (Digest, error) {
	mac, err := NewHMAC(alg, key, opts...)
	if err != nil {
		return Digest{}, err
	}
	_, _ = mac.Write(data)
	return Digest{alg: alg, raw: mac.Sum(nil)}, nil
}

// ComputeHMACReader computes an HMAC digest over an io.Reader stream with context cancellation.
func ComputeHMACReader(ctx context.Context, alg Algorithm, key []byte, r io.Reader, opts ...Options) (Digest, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	mac, err := NewHMAC(alg, key, opts...)
	if err != nil {
		return Digest{}, 0, err
	}
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	bufSize := o.BufferSize
	if bufSize <= 0 {
		bufSize = 32 * 1024
	}
	buf := make([]byte, bufSize)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return Digest{}, total, err
		}
		n, readErr := r.Read(buf)
		if n > 0 {
			total += int64(n)
			if o.MaxBytes > 0 && total > o.MaxBytes {
				return Digest{}, total, fmt.Errorf("%w: stream exceeded %d bytes", ErrLimitExceeded, o.MaxBytes)
			}
			_, _ = mac.Write(buf[:n])
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return Digest{}, total, readErr
		}
	}
	return Digest{alg: alg, raw: mac.Sum(nil)}, total, nil
}

// VerifyHMAC computes the HMAC of data and compares it in constant time against expected.
func VerifyHMAC(alg Algorithm, key, data []byte, expected Digest, opts ...Options) error {
	actual, err := ComputeHMAC(alg, key, data, opts...)
	if err != nil {
		return err
	}
	if !actual.Equal(expected) {
		return &VerificationError{
			Algorithm: string(alg),
			Reason:    "HMAC tag mismatch",
			Err:       ErrDigestMismatch,
		}
	}
	return nil
}

// VerifyHMACHex computes the HMAC of data and compares it in constant time against expectedHex.
func VerifyHMACHex(alg Algorithm, key, data []byte, expectedHex string, opts ...Options) error {
	actual, err := ComputeHMAC(alg, key, data, opts...)
	if err != nil {
		return err
	}
	if !actual.EqualHex(expectedHex) {
		return &VerificationError{
			Algorithm: string(alg),
			Reason:    "HMAC hex tag mismatch",
			Err:       ErrDigestMismatch,
		}
	}
	return nil
}

// VerifyHMACBase64 computes the HMAC of data and compares it in constant time against expectedB64.
func VerifyHMACBase64(alg Algorithm, key, data []byte, expectedB64 string, opts ...Options) error {
	actual, err := ComputeHMAC(alg, key, data, opts...)
	if err != nil {
		return err
	}
	if !actual.EqualBase64(expectedB64) {
		return &VerificationError{
			Algorithm: string(alg),
			Reason:    "HMAC base64 tag mismatch",
			Err:       ErrDigestMismatch,
		}
	}
	return nil
}

// ComputeBLAKE2bMAC computes a native RFC 7693 keyed BLAKE2b MAC with output size (1..64 bytes)
// and key (1..64 bytes). Native keyed BLAKE2b is faster than HMAC-BLAKE2b because it processes
// the key in a single initialization block rather than inner/outer pads.
func ComputeBLAKE2bMAC(size int, key, data []byte) ([]byte, error) {
	if len(key) < 1 || len(key) > BLAKE2bMaxKey {
		return nil, fmt.Errorf("%w: BLAKE2b MAC key length must be between 1 and %d bytes", ErrInvalidKeyLength, BLAKE2bMaxKey)
	}
	h, err := NewBLAKE2b(size, key)
	if err != nil {
		return nil, err
	}
	_, _ = h.Write(data)
	return h.Sum(nil), nil
}

// VerifyBLAKE2bMAC verifies a native keyed BLAKE2b MAC in constant time.
func VerifyBLAKE2bMAC(size int, key, data, expectedTag []byte) error {
	actual, err := ComputeBLAKE2bMAC(size, key, data)
	if err != nil {
		return err
	}
	if !EqualBytes(actual, expectedTag) {
		return &VerificationError{
			Algorithm: fmt.Sprintf("blake2b-%d-mac", size*8),
			Reason:    "BLAKE2b MAC tag mismatch",
			Err:       ErrDigestMismatch,
		}
	}
	return nil
}

// ComputeCSHAKEMAC computes a domain-separated MAC using cSHAKE256 (NIST SP 800-185).
// The domain string binds the MAC to a specific application purpose so keys cannot
// be confused across subsystems.
func ComputeCSHAKEMAC(key, data []byte, domain string, outLen int) ([]byte, error) {
	if len(key) == 0 {
		return nil, fmt.Errorf("%w: cSHAKE MAC key must not be empty", ErrInvalidKeyLength)
	}
	if outLen <= 0 || outLen > maxXOFOutputBytes {
		return nil, fmt.Errorf("%w: invalid cSHAKE MAC output length %d", ErrInvalidOutputLength, outLen)
	}
	xof := NewCSHAKE256(nil, []byte(domain))
	// Encode key length in a canonical prefix so key and message boundaries cannot collide.
	var lenBuf [8]byte
	kLen := uint64(len(key))
	for i := 0; i < 8; i++ {
		lenBuf[i] = byte(kLen >> (8 * i))
	}
	_, _ = xof.Write(lenBuf[:])
	_, _ = xof.Write(key)
	_, _ = xof.Write(data)
	out := make([]byte, outLen)
	if _, err := xof.Read(out); err != nil {
		return nil, err
	}
	return out, nil
}

// VerifyCSHAKEMAC verifies a domain-separated cSHAKE256 MAC in constant time.
func VerifyCSHAKEMAC(key, data []byte, domain string, expectedTag []byte) error {
	if len(expectedTag) == 0 {
		return fmt.Errorf("%w: expected tag is empty", ErrInvalidOutputLength)
	}
	actual, err := ComputeCSHAKEMAC(key, data, domain, len(expectedTag))
	if err != nil {
		return err
	}
	if !EqualBytes(actual, expectedTag) {
		return &VerificationError{
			Algorithm: "cshake256",
			Reason:    "cSHAKE256 domain-separated MAC mismatch",
			Err:       ErrDigestMismatch,
		}
	}
	return nil
}

// MACRing manages a primary signing key and optional historical fallback verification keys
// for zero-downtime key rotation.
type MACRing struct {
	alg  Algorithm
	keys [][]byte
}

// NewMACRing constructs a MACRing with a primary key (index 0) and optional fallback keys.
func NewMACRing(alg Algorithm, primaryKey []byte, fallbackKeys ...[]byte) (*MACRing, error) {
	if _, err := New(alg); err != nil {
		return nil, err
	}
	if len(primaryKey) == 0 {
		return nil, fmt.Errorf("%w: primary key must not be empty", ErrInvalidKeyLength)
	}
	keys := make([][]byte, 0, 1+len(fallbackKeys))
	pk := make([]byte, len(primaryKey))
	copy(pk, primaryKey)
	keys = append(keys, pk)
	for i, fk := range fallbackKeys {
		if len(fk) == 0 {
			return nil, fmt.Errorf("%w: fallback key at index %d is empty", ErrInvalidKeyLength, i)
		}
		cp := make([]byte, len(fk))
		copy(cp, fk)
		keys = append(keys, cp)
	}
	return &MACRing{
		alg:  alg,
		keys: keys,
	}, nil
}

// Sign computes the HMAC of data using the primary key (index 0).
func (r *MACRing) Sign(data []byte) (Digest, error) {
	return ComputeHMAC(r.alg, r.keys[0], data)
}

// Verify checks expected against all keys in the ring without short-circuiting early,
// returning the index of the matching key (0 for primary, >0 for a rotated fallback key).
func (r *MACRing) Verify(data []byte, expected Digest) (int, error) {
	matchedIdx := -1
	for i, k := range r.keys {
		d, err := ComputeHMAC(r.alg, k, data)
		if err != nil {
			return -1, err
		}
		if d.Equal(expected) && matchedIdx == -1 {
			matchedIdx = i
		}
	}
	if matchedIdx >= 0 {
		return matchedIdx, nil
	}
	return -1, &VerificationError{
		Algorithm: string(r.alg),
		Reason:    "MAC did not match any active or fallback key in ring",
		Err:       ErrDigestMismatch,
	}
}

// VerifyHex checks a hex-encoded HMAC tag against all keys in the ring,
// returning the matching key index (0 for primary, >0 for fallback).
func (r *MACRing) VerifyHex(data []byte, expectedHex string) (int, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(expectedHex))
	if err != nil {
		return -1, fmt.Errorf("%w: invalid hex tag: %v", ErrInvalidDigestFormat, err)
	}
	expected, err := NewDigest(r.alg, raw)
	if err != nil {
		return -1, err
	}
	return r.Verify(data, expected)
}

// VerifyBase64 checks a base64-encoded HMAC tag against all keys in the ring,
// returning the matching key index.
func (r *MACRing) VerifyBase64(data []byte, expectedB64 string) (int, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(expectedB64))
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(strings.TrimSpace(expectedB64))
		if err != nil {
			return -1, fmt.Errorf("%w: invalid base64 tag: %v", ErrInvalidDigestFormat, err)
		}
	}
	expected, err := NewDigest(r.alg, raw)
	if err != nil {
		return -1, err
	}
	return r.Verify(data, expected)
}

// Zero scrubs all key material in the MACRing.
func (r *MACRing) Zero() {
	for i := range r.keys {
		ZeroBytes(r.keys[i])
	}
}

// WebhookSigner signs and verifies timestamped webhook payloads using the format
// "t=<unix_seconds>,v1=<hex_hmac>" over the canonical signed payload "<unix_seconds>.<payload>".
// It supports key rotation via MACRing and protects against replay attacks using a configurable tolerance window.
type WebhookSigner struct {
	ring      *MACRing
	tolerance time.Duration
}

// NewWebhookSigner creates a WebhookSigner with the given HMAC algorithm, replay tolerance,
// primary key, and optional fallback keys. If tolerance <= 0, DefaultWebhookTolerance (5 minutes) is used.
const DefaultWebhookTolerance = 5 * time.Minute

func NewWebhookSigner(alg Algorithm, tolerance time.Duration, primaryKey []byte, fallbackKeys ...[]byte) (*WebhookSigner, error) {
	ring, err := NewMACRing(alg, primaryKey, fallbackKeys...)
	if err != nil {
		return nil, err
	}
	if tolerance <= 0 {
		tolerance = DefaultWebhookTolerance
	}
	return &WebhookSigner{
		ring:      ring,
		tolerance: tolerance,
	}, nil
}

// Sign produces a "t=<unix>,v1=<hex>" signature header value for payload at timestamp ts.
func (w *WebhookSigner) Sign(payload []byte, ts time.Time) (string, error) {
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	unixSec := ts.UTC().Unix()
	msg := buildWebhookSignedPayload(unixSec, payload)
	d, err := w.ring.Sign(msg)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("t=%d,v1=%s", unixSec, d.Hex()), nil
}

// Verify parses header ("t=<unix>,v1=<hex>[,v1=<hex2>...]"), checks that at least one v1
// signature matches a key in the MACRing in constant time, and verifies that the timestamp
// is within the replay tolerance window around now.
func (w *WebhookSigner) Verify(payload []byte, header string, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	parts := strings.Split(strings.TrimSpace(header), ",")
	var tsStr string
	var sigs []string
	for _, part := range parts {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			tsStr = kv[1]
		case "v1":
			if kv[1] != "" {
				sigs = append(sigs, kv[1])
			}
		}
	}
	if tsStr == "" || len(sigs) == 0 {
		return fmt.Errorf("%w: missing t= or v1= fields in signature header", ErrWebhookSignatureInvalid)
	}
	unixSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid timestamp %q: %v", ErrWebhookSignatureInvalid, tsStr, err)
	}

	msg := buildWebhookSignedPayload(unixSec, payload)
	matched := false
	for _, sigHex := range sigs {
		if _, err := w.ring.VerifyHex(msg, sigHex); err == nil {
			matched = true
		}
	}
	if !matched {
		return fmt.Errorf("%w: signature mismatch", ErrWebhookSignatureInvalid)
	}

	signedAt := time.Unix(unixSec, 0).UTC()
	skew := now.UTC().Sub(signedAt)
	if skew < 0 {
		skew = -skew
	}
	if skew > w.tolerance {
		return fmt.Errorf("%w: timestamp skew %s exceeds tolerance %s", ErrWebhookExpired, skew, w.tolerance)
	}
	return nil
}

func buildWebhookSignedPayload(unixSec int64, payload []byte) []byte {
	prefix := strconv.FormatInt(unixSec, 10) + "."
	msg := make([]byte, len(prefix)+len(payload))
	copy(msg, prefix)
	copy(msg[len(prefix):], payload)
	return msg
}
