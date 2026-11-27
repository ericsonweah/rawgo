package hash

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	stdhash "hash"
	"io"
	"strings"
	"sync"
)

// Re-export standard library hash interfaces for ergonomic single-import usage.
type (
	Hash   = stdhash.Hash
	Hash32 = stdhash.Hash32
	Hash64 = stdhash.Hash64
)

// Algorithm identifies a cryptographic digest algorithm.
type Algorithm string

// Supported cryptographic digest algorithms.
const (
	SHA224      Algorithm = "sha224"
	SHA256      Algorithm = "sha256"
	SHA384      Algorithm = "sha384"
	SHA512      Algorithm = "sha512"
	SHA512_224  Algorithm = "sha512-224"
	SHA512_256  Algorithm = "sha512-256"
	SHA3_224    Algorithm = "sha3-224"
	SHA3_256    Algorithm = "sha3-256"
	SHA3_384    Algorithm = "sha3-384"
	SHA3_512    Algorithm = "sha3-512"
	BLAKE2b_256 Algorithm = "blake2b-256"
	BLAKE2b_384 Algorithm = "blake2b-384"
	BLAKE2b_512 Algorithm = "blake2b-512"

	// Legacy algorithms disabled by default unless Options.AllowLegacy is explicitly true.
	SHA1 Algorithm = "sha1"
	MD5  Algorithm = "md5"

	// DefaultAlgorithm is the safe default cryptographic digest algorithm (SHA-256).
	DefaultAlgorithm Algorithm = SHA256
)

// AllSecureAlgorithms returns the list of all recommended cryptographic digest algorithms.
func AllSecureAlgorithms() []Algorithm {
	return []Algorithm{
		SHA224, SHA256, SHA384, SHA512, SHA512_224, SHA512_256,
		SHA3_224, SHA3_256, SHA3_384, SHA3_512,
		BLAKE2b_256, BLAKE2b_384, BLAKE2b_512,
	}
}

// ParseAlgorithm normalizes and validates a cryptographic algorithm name.
func ParseAlgorithm(name string) (Algorithm, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	norm = strings.ReplaceAll(norm, "_", "-")
	switch norm {
	case "sha224", "sha-224":
		return SHA224, nil
	case "sha256", "sha-256":
		return SHA256, nil
	case "sha384", "sha-384":
		return SHA384, nil
	case "sha512", "sha-512":
		return SHA512, nil
	case "sha512-224", "sha-512-224", "sha512/224":
		return SHA512_224, nil
	case "sha512-256", "sha-512-256", "sha512/256":
		return SHA512_256, nil
	case "sha3-224":
		return SHA3_224, nil
	case "sha3-256":
		return SHA3_256, nil
	case "sha3-384":
		return SHA3_384, nil
	case "sha3-512":
		return SHA3_512, nil
	case "blake2b-256", "blake2b256":
		return BLAKE2b_256, nil
	case "blake2b-384", "blake2b384":
		return BLAKE2b_384, nil
	case "blake2b-512", "blake2b512", "blake2b":
		return BLAKE2b_512, nil
	case "sha1", "sha-1":
		return SHA1, nil
	case "md5":
		return MD5, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, name)
	}
}

// IsLegacy reports whether a is a legacy collision-weak algorithm (MD5 or SHA-1).
func (a Algorithm) IsLegacy() bool {
	return a == SHA1 || a == MD5
}

// IsSecure reports whether a is a modern collision-resistant cryptographic hash algorithm.
func (a Algorithm) IsSecure() bool {
	_, err := a.Size()
	return err == nil && !a.IsLegacy()
}

// Size returns the output digest size in bytes for a.
func (a Algorithm) Size() (int, error) {
	switch a {
	case MD5:
		return md5.Size, nil
	case SHA1:
		return sha1.Size, nil
	case SHA224, SHA512_224, SHA3_224:
		return 28, nil
	case SHA256, SHA512_256, SHA3_256, BLAKE2b_256:
		return 32, nil
	case SHA384, SHA3_384, BLAKE2b_384:
		return 48, nil
	case SHA512, SHA3_512, BLAKE2b_512:
		return 64, nil
	default:
		return 0, fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, a)
	}
}

// Options configures algorithm selection policy and stream processing bounds.
type Options struct {
	// AllowLegacy explicitly permits legacy algorithms (SHA-1 and MD5) for non-security compatibility.
	AllowLegacy bool
	// MaxBytes bounds the maximum number of bytes read from a stream (0 means unlimited).
	MaxBytes int64
	// BufferSize configures the stream read buffer size (defaults to 32 KiB when <= 0).
	BufferSize int
}

func resolveOptions(opts []Options) Options {
	if len(opts) > 0 {
		return opts[0]
	}
	return Options{}
}

// New returns a standard library hash.Hash for alg, enforcing Options.AllowLegacy.
func New(alg Algorithm, opts ...Options) (stdhash.Hash, error) {
	return NewStdHash(alg, opts...)
}

// NewStdHash returns a standard library hash.Hash for alg, enforcing Options.AllowLegacy.
func NewStdHash(alg Algorithm, opts ...Options) (stdhash.Hash, error) {
	if alg == "" {
		alg = DefaultAlgorithm
	}
	o := resolveOptions(opts)
	if alg.IsLegacy() && !o.AllowLegacy {
		return nil, fmt.Errorf("%w: %s", ErrLegacyAlgorithmDisabled, alg)
	}
	switch alg {
	case SHA224:
		return sha256.New224(), nil
	case SHA256:
		return sha256.New(), nil
	case SHA384:
		return sha512.New384(), nil
	case SHA512:
		return sha512.New(), nil
	case SHA512_224:
		return sha512.New512_224(), nil
	case SHA512_256:
		return sha512.New512_256(), nil
	case SHA3_224:
		return sha3.New224(), nil
	case SHA3_256:
		return sha3.New256(), nil
	case SHA3_384:
		return sha3.New384(), nil
	case SHA3_512:
		return sha3.New512(), nil
	case BLAKE2b_256:
		return NewBLAKE2b256(), nil
	case BLAKE2b_384:
		return NewBLAKE2b384(), nil
	case BLAKE2b_512:
		return NewBLAKE2b512(), nil
	case SHA1:
		return sha1.New(), nil
	case MD5:
		return md5.New(), nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, alg)
	}
}

// Digest represents an immutable cryptographic digest along with its algorithm identifier.
type Digest struct {
	alg Algorithm
	raw []byte
}

// NewDigest constructs a validated Digest from alg and raw digest bytes.
func NewDigest(alg Algorithm, raw []byte) (Digest, error) {
	sz, err := alg.Size()
	if err != nil {
		return Digest{}, err
	}
	if len(raw) != sz {
		return Digest{}, fmt.Errorf("%w: %s digest length=%d, want %d", ErrInvalidDigestFormat, alg, len(raw), sz)
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return Digest{alg: alg, raw: cp}, nil
}

// Algorithm returns the digest's cryptographic algorithm.
func (d Digest) Algorithm() Algorithm { return d.alg }

// Len returns the byte length of the raw digest.
func (d Digest) Len() int { return len(d.raw) }

// IsZero reports whether the digest is empty.
func (d Digest) IsZero() bool { return len(d.raw) == 0 }

// Bytes returns a defensive copy of the raw binary digest.
func (d Digest) Bytes() []byte {
	if len(d.raw) == 0 {
		return nil
	}
	cp := make([]byte, len(d.raw))
	copy(cp, d.raw)
	return cp
}

// Hex returns the lowercase hexadecimal representation of the digest.
func (d Digest) Hex() string {
	return hex.EncodeToString(d.raw)
}

// Base64 returns the standard padded Base64 representation of the digest.
func (d Digest) Base64() string {
	return base64.StdEncoding.EncodeToString(d.raw)
}

// Base64Raw returns the unpadded standard Base64 representation of the digest.
func (d Digest) Base64Raw() string {
	return base64.RawStdEncoding.EncodeToString(d.raw)
}

// Base64URL returns the unpadded URL-safe Base64 representation of the digest.
func (d Digest) Base64URL() string {
	return base64.RawURLEncoding.EncodeToString(d.raw)
}

// Prefixed returns the self-describing "<alg>:<hex>" representation (e.g. "sha256:e3b0c442...").
func (d Digest) Prefixed() string {
	if d.IsZero() {
		return ""
	}
	return string(d.alg) + ":" + d.Hex()
}

// SRI returns the W3C Subresource Integrity representation "<alg>-<base64>" (e.g. "sha384-oqVuAfXRKap7fdgcCY5uykM6+R9GqQ8K/uxy9rx7HNQlGYl1kPzQho1wx4JwY8wC").
func (d Digest) SRI() string {
	if d.IsZero() {
		return ""
	}
	return string(d.alg) + "-" + d.Base64()
}

// String returns the self-describing Prefixed() representation.
func (d Digest) String() string {
	return d.Prefixed()
}

// Equal performs a constant-time comparison of both algorithm and digest bytes.
func (d Digest) Equal(other Digest) bool {
	if d.alg == "" || d.alg != other.alg || len(d.raw) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(d.raw, other.raw) == 1
}

// EqualBytes performs a constant-time comparison against raw binary digest bytes.
func (d Digest) EqualBytes(raw []byte) bool {
	if len(d.raw) == 0 || len(raw) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(d.raw, raw) == 1
}

// EqualHex performs a constant-time comparison against a hexadecimal digest string.
func (d Digest) EqualHex(hexStr string) bool {
	b, err := hex.DecodeString(strings.TrimSpace(hexStr))
	if err != nil {
		return false
	}
	return d.EqualBytes(b)
}

// EqualBase64 performs a constant-time comparison against a Base64 digest string.
func (d Digest) EqualBase64(b64Str string) bool {
	b, err := decodeFlexibleBase64(strings.TrimSpace(b64Str))
	if err != nil {
		return false
	}
	return d.EqualBytes(b)
}

// MarshalText implements encoding.TextMarshaler using "<alg>:<hex>".
func (d Digest) MarshalText() ([]byte, error) {
	return []byte(d.Prefixed()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Digest) UnmarshalText(text []byte) error {
	parsed, err := ParseDigest(string(text))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// ParseDigest parses a self-describing digest string in either "<alg>:<hex|base64>" format
// or W3C Subresource Integrity "<alg>-<base64>" format.
func ParseDigest(s string) (Digest, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Digest{}, ErrInvalidDigestFormat
	}

	// 1. Check "<alg>:<encoded>" format
	if colonIdx := strings.IndexByte(s, ':'); colonIdx > 0 {
		algName := s[:colonIdx]
		valPart := strings.TrimSpace(s[colonIdx+1:])
		alg, err := ParseAlgorithm(algName)
		if err != nil {
			return Digest{}, err
		}
		sz, _ := alg.Size()
		if len(valPart) == sz*2 {
			raw, herr := hex.DecodeString(valPart)
			if herr == nil {
				return NewDigest(alg, raw)
			}
		}
		raw, berr := decodeFlexibleBase64(valPart)
		if berr != nil {
			return Digest{}, fmt.Errorf("%w: cannot decode payload for %s", ErrInvalidDigestFormat, alg)
		}
		return NewDigest(alg, raw)
	}

	// 2. Check W3C SRI "<alg>-<base64>" format (find separator dash after known algorithm prefix)
	for _, cand := range []Algorithm{
		SHA512_256, SHA512_224, SHA3_224, SHA3_256, SHA3_384, SHA3_512,
		BLAKE2b_256, BLAKE2b_384, BLAKE2b_512,
		SHA224, SHA256, SHA384, SHA512, SHA1, MD5,
	} {
		prefix := string(cand) + "-"
		if strings.HasPrefix(strings.ToLower(s), prefix) {
			b64Part := s[len(prefix):]
			// Strip optional SRI options after '?' per W3C SRI §3.3
			if qIdx := strings.IndexByte(b64Part, '?'); qIdx >= 0 {
				b64Part = b64Part[:qIdx]
			}
			raw, err := decodeFlexibleBase64(b64Part)
			if err != nil {
				return Digest{}, fmt.Errorf("%w: invalid SRI base64 payload", ErrInvalidDigestFormat)
			}
			return NewDigest(cand, raw)
		}
	}

	return Digest{}, fmt.Errorf("%w: unrecognized digest format %q", ErrInvalidDigestFormat, s)
}

// ParseDigestWithDefault parses a self-describing digest ("<alg>:<hex>", "<alg>-<base64>")
// or a bare hex/base64 digest using defaultAlg when no algorithm prefix is present.
func ParseDigestWithDefault(s string, defaultAlg Algorithm, opts ...Options) (Digest, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Digest{}, ErrInvalidDigestFormat
	}
	if strings.ContainsAny(s, ":-") {
		if d, err := ParseDigest(s); err == nil {
			o := resolveOptions(opts)
			if d.alg.IsLegacy() && !o.AllowLegacy {
				return Digest{}, fmt.Errorf("%w: %s", ErrLegacyAlgorithmDisabled, d.alg)
			}
			return d, nil
		}
	}
	if defaultAlg == "" {
		defaultAlg = DefaultAlgorithm
	}
	o := resolveOptions(opts)
	if defaultAlg.IsLegacy() && !o.AllowLegacy {
		return Digest{}, fmt.Errorf("%w: %s", ErrLegacyAlgorithmDisabled, defaultAlg)
	}
	sz, err := defaultAlg.Size()
	if err != nil {
		return Digest{}, err
	}
	if len(s) == sz*2 {
		if raw, herr := hex.DecodeString(s); herr == nil {
			return NewDigest(defaultAlg, raw)
		}
	}
	raw, berr := decodeFlexibleBase64(s)
	if berr != nil {
		return Digest{}, fmt.Errorf("%w: unrecognized digest %q for %s", ErrInvalidDigestFormat, s, defaultAlg)
	}
	return NewDigest(defaultAlg, raw)
}

// ParseSRI parses a W3C Subresource Integrity attribute containing one or more whitespace-separated
// integrity tokens (e.g. "sha256-... sha384-...").
func ParseSRI(sriAttr string) ([]Digest, error) {
	fields := strings.Fields(sriAttr)
	if len(fields) == 0 {
		return nil, ErrInvalidDigestFormat
	}
	var out []Digest
	for _, tok := range fields {
		d, err := ParseDigest(tok)
		if err != nil {
			continue
		}
		out = append(out, d)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no valid SRI tokens found in %q", ErrInvalidDigestFormat, sriAttr)
	}
	return out, nil
}

// Sum computes a one-shot cryptographic Digest of data using alg.
func Sum(alg Algorithm, data []byte, opts ...Options) (Digest, error) {
	if alg == "" {
		alg = DefaultAlgorithm
	}
	o := resolveOptions(opts)
	if alg.IsLegacy() && !o.AllowLegacy {
		return Digest{}, fmt.Errorf("%w: %s", ErrLegacyAlgorithmDisabled, alg)
	}

	// Fast stack-allocated paths for standard algorithms.
	switch alg {
	case SHA224:
		sum := sha256.Sum224(data)
		return Digest{alg: SHA224, raw: sum[:]}, nil
	case SHA256:
		sum := sha256.Sum256(data)
		return Digest{alg: SHA256, raw: sum[:]}, nil
	case SHA384:
		sum := sha512.Sum384(data)
		return Digest{alg: SHA384, raw: sum[:]}, nil
	case SHA512:
		sum := sha512.Sum512(data)
		return Digest{alg: SHA512, raw: sum[:]}, nil
	case SHA512_224:
		sum := sha512.Sum512_224(data)
		return Digest{alg: SHA512_224, raw: sum[:]}, nil
	case SHA512_256:
		sum := sha512.Sum512_256(data)
		return Digest{alg: SHA512_256, raw: sum[:]}, nil
	case SHA3_224:
		sum := sha3.Sum224(data)
		return Digest{alg: SHA3_224, raw: sum[:]}, nil
	case SHA3_256:
		sum := sha3.Sum256(data)
		return Digest{alg: SHA3_256, raw: sum[:]}, nil
	case SHA3_384:
		sum := sha3.Sum384(data)
		return Digest{alg: SHA3_384, raw: sum[:]}, nil
	case SHA3_512:
		sum := sha3.Sum512(data)
		return Digest{alg: SHA3_512, raw: sum[:]}, nil
	case BLAKE2b_256:
		sum := SumBLAKE2b256(data)
		return Digest{alg: BLAKE2b_256, raw: sum[:]}, nil
	case BLAKE2b_384:
		sum := SumBLAKE2b384(data)
		return Digest{alg: BLAKE2b_384, raw: sum[:]}, nil
	case BLAKE2b_512:
		sum := SumBLAKE2b512(data)
		return Digest{alg: BLAKE2b_512, raw: sum[:]}, nil
	case SHA1:
		sum := sha1.Sum(data)
		return Digest{alg: SHA1, raw: sum[:]}, nil
	case MD5:
		sum := md5.Sum(data)
		return Digest{alg: MD5, raw: sum[:]}, nil
	default:
		return Digest{}, fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, alg)
	}
}

// SumString computes a one-shot cryptographic Digest of s using alg.
func SumString(alg Algorithm, s string, opts ...Options) (Digest, error) {
	return Sum(alg, []byte(s), opts...)
}

// Ergonomic one-shot helpers for common algorithms.
func SHA256Bytes(data []byte) Digest {
	sum := sha256.Sum256(data)
	return Digest{alg: SHA256, raw: sum[:]}
}

func SHA256String(s string) Digest { return SHA256Bytes([]byte(s)) }
func SHA256Hex(data []byte) string { return SHA256Bytes(data).Hex() }

func SHA384Bytes(data []byte) Digest {
	sum := sha512.Sum384(data)
	return Digest{alg: SHA384, raw: sum[:]}
}

func SHA512Bytes(data []byte) Digest {
	sum := sha512.Sum512(data)
	return Digest{alg: SHA512, raw: sum[:]}
}

func SHA512_256Bytes(data []byte) Digest {
	sum := sha512.Sum512_256(data)
	return Digest{alg: SHA512_256, raw: sum[:]}
}

func SHA3_256Bytes(data []byte) Digest {
	sum := sha3.Sum256(data)
	return Digest{alg: SHA3_256, raw: sum[:]}
}

func SHA3_512Bytes(data []byte) Digest {
	sum := sha3.Sum512(data)
	return Digest{alg: SHA3_512, raw: sum[:]}
}

func BLAKE2b256Bytes(data []byte) Digest {
	sum := SumBLAKE2b256(data)
	return Digest{alg: BLAKE2b_256, raw: sum[:]}
}

func BLAKE2b512Bytes(data []byte) Digest {
	sum := SumBLAKE2b512(data)
	return Digest{alg: BLAKE2b_512, raw: sum[:]}
}

// Verify computes the digest of data using expected.Algorithm() and verifies it in constant time.
func Verify(expected Digest, data []byte, opts ...Options) error {
	if expected.IsZero() {
		return ErrInvalidDigestFormat
	}
	actual, err := Sum(expected.alg, data, opts...)
	if err != nil {
		return err
	}
	if !expected.Equal(actual) {
		return &VerificationError{
			Algorithm: string(expected.alg),
			Reason:    "computed digest does not match expected digest",
			Err:       ErrDigestMismatch,
		}
	}
	return nil
}

// VerifyFormatted parses expectedFormatted ("<alg>:<hex>" or SRI "<alg>-<base64>") and verifies data against it.
func VerifyFormatted(expectedFormatted string, data []byte, opts ...Options) error {
	expected, err := ParseDigest(expectedFormatted)
	if err != nil {
		return err
	}
	return Verify(expected, data, opts...)
}

// VerifySRI verifies data against a W3C Subresource Integrity attribute string.
// Per W3C SRI §3.3, if multiple tokens are present, the strongest algorithm group is selected,
// and verification succeeds if data matches any token in the strongest group.
func VerifySRI(sriMetadata string, data []byte) error {
	tokens, err := ParseSRI(sriMetadata)
	if err != nil {
		return err
	}
	maxStrength := 0
	for _, t := range tokens {
		if t.alg.IsLegacy() {
			continue
		}
		if s := sriStrength(t.alg); s > maxStrength {
			maxStrength = s
		}
	}
	if maxStrength == 0 {
		return ErrLegacyAlgorithmDisabled
	}
	for _, t := range tokens {
		if sriStrength(t.alg) != maxStrength {
			continue
		}
		if Verify(t, data) == nil {
			return nil
		}
	}
	return &VerificationError{
		Algorithm: "sri",
		Reason:    "payload did not match any strongest W3C SRI digest token",
		Err:       ErrDigestMismatch,
	}
}

func sriStrength(alg Algorithm) int {
	switch alg {
	case SHA512, SHA3_512, BLAKE2b_512:
		return 3
	case SHA384, SHA3_384, BLAKE2b_384:
		return 2
	case SHA256, SHA512_256, SHA3_256, BLAKE2b_256:
		return 1
	default:
		return 0
	}
}

// Extendable-Output Functions (XOF) backed by standard-library FIPS 202 crypto/sha3.

const maxXOFOutputBytes = 64 * 1024 * 1024 // 64 MiB upper guard

// NewSHAKE128 returns a new streaming SHAKE128 extendable-output function instance.
func NewSHAKE128() *sha3.SHAKE { return sha3.NewSHAKE128() }

// NewSHAKE256 returns a new streaming SHAKE256 extendable-output function instance.
func NewSHAKE256() *sha3.SHAKE { return sha3.NewSHAKE256() }

// NewCSHAKE128 returns a new streaming cSHAKE128 extendable-output function instance.
func NewCSHAKE128(functionName, customization []byte) *sha3.SHAKE {
	return sha3.NewCSHAKE128(functionName, customization)
}

// NewCSHAKE256 returns a new streaming cSHAKE256 extendable-output function instance.
func NewCSHAKE256(functionName, customization []byte) *sha3.SHAKE {
	return sha3.NewCSHAKE256(functionName, customization)
}

// SHAKE128 computes outLen bytes from the FIPS 202 SHAKE128 extendable-output function.
func SHAKE128(data []byte, outLen int) ([]byte, error) {
	if outLen <= 0 || outLen > maxXOFOutputBytes {
		return nil, fmt.Errorf("%w: SHAKE128 requested %d bytes", ErrInvalidOutputLength, outLen)
	}
	return sha3.SumSHAKE128(data, outLen), nil
}

// SHAKE256 computes outLen bytes from the FIPS 202 SHAKE256 extendable-output function.
func SHAKE256(data []byte, outLen int) ([]byte, error) {
	if outLen <= 0 || outLen > maxXOFOutputBytes {
		return nil, fmt.Errorf("%w: SHAKE256 requested %d bytes", ErrInvalidOutputLength, outLen)
	}
	return sha3.SumSHAKE256(data, outLen), nil
}

// CSHAKE128 computes outLen bytes from NIST SP 800-185 cSHAKE128 with domain-separation parameters N and S.
func CSHAKE128(data, functionName, customization []byte, outLen int) ([]byte, error) {
	if outLen <= 0 || outLen > maxXOFOutputBytes {
		return nil, fmt.Errorf("%w: cSHAKE128 requested %d bytes", ErrInvalidOutputLength, outLen)
	}
	h := sha3.NewCSHAKE128(functionName, customization)
	_, _ = h.Write(data)
	out := make([]byte, outLen)
	_, _ = h.Read(out)
	return out, nil
}

// CSHAKE256 computes outLen bytes from NIST SP 800-185 cSHAKE256 with domain-separation parameters N and S.
func CSHAKE256(data, functionName, customization []byte, outLen int) ([]byte, error) {
	if outLen <= 0 || outLen > maxXOFOutputBytes {
		return nil, fmt.Errorf("%w: cSHAKE256 requested %d bytes", ErrInvalidOutputLength, outLen)
	}
	h := sha3.NewCSHAKE256(functionName, customization)
	_, _ = h.Write(data)
	out := make([]byte, outLen)
	_, _ = h.Read(out)
	return out, nil
}

// Hasher wraps a standard hash.Hash with typed Digest output and algorithm metadata.
// A single Hasher instance is not safe for concurrent writes from multiple goroutines without synchronization.
type Hasher struct {
	alg Algorithm
	h   stdhash.Hash
}

// NewHasher creates a reusable incremental Hasher for alg.
func NewHasher(alg Algorithm, opts ...Options) (*Hasher, error) {
	if alg == "" {
		alg = DefaultAlgorithm
	}
	h, err := NewStdHash(alg, opts...)
	if err != nil {
		return nil, err
	}
	return &Hasher{alg: alg, h: h}, nil
}

func (h *Hasher) Algorithm() Algorithm        { return h.alg }
func (h *Hasher) Write(p []byte) (int, error) { return h.h.Write(p) }
func (h *Hasher) WriteBytes(p []byte) (int, error) {
	return h.h.Write(p)
}
func (h *Hasher) WriteString(s string) (int, error) {
	return io.WriteString(h.h, s)
}
func (h *Hasher) Sum(b []byte) []byte { return h.h.Sum(b) }
func (h *Hasher) Reset()              { h.h.Reset() }
func (h *Hasher) Size() int           { return h.h.Size() }
func (h *Hasher) BlockSize() int      { return h.h.BlockSize() }

// SumDigest returns the current accumulated Digest without resetting the Hasher.
func (h *Hasher) SumDigest() Digest {
	raw := h.h.Sum(nil)
	return Digest{alg: h.alg, raw: raw}
}

var streamBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// HashReader streams r in 32 KiB chunks, checking ctx for cancellation before each chunk,
// and returns the computed Digest and total bytes read.
func HashReader(ctx context.Context, alg Algorithm, r io.Reader, opts ...Options) (Digest, int64, error) {
	h, err := NewHasher(alg, opts...)
	if err != nil {
		return Digest{}, 0, err
	}
	o := resolveOptions(opts)
	n, err := copyWithContextAndLimit(ctx, h, r, o.MaxBytes)
	if err != nil {
		return Digest{}, n, err
	}
	return h.SumDigest(), n, nil
}

func copyWithContextAndLimit(ctx context.Context, dst io.Writer, src io.Reader, maxBytes int64) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	bufPtr := streamBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer streamBufPool.Put(bufPtr)

	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		readSlice := buf
		if maxBytes > 0 {
			rem := maxBytes - total + 1
			if rem < int64(len(readSlice)) {
				readSlice = readSlice[:rem]
			}
		}
		nr, rerr := src.Read(readSlice)
		if nr > 0 {
			total += int64(nr)
			if maxBytes > 0 && total > maxBytes {
				return total, fmt.Errorf("%w: stream exceeded %d bytes", ErrLimitExceeded, maxBytes)
			}
			if _, werr := dst.Write(readSlice[:nr]); werr != nil {
				return total, werr
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return total, nil
			}
			return total, rerr
		}
	}
}

// MultiHasher computes multiple cryptographic digests over a single input stream in one pass.
type MultiHasher struct {
	order   []Algorithm
	hashers map[Algorithm]*Hasher
	writer  io.Writer
}

// NewMultiHasher creates a MultiHasher for the specified algorithms.
func NewMultiHasher(opts Options, algs ...Algorithm) (*MultiHasher, error) {
	if len(algs) == 0 {
		algs = []Algorithm{DefaultAlgorithm}
	}
	order := make([]Algorithm, 0, len(algs))
	hashers := make(map[Algorithm]*Hasher, len(algs))
	writers := make([]io.Writer, 0, len(algs))

	for _, alg := range algs {
		if _, exists := hashers[alg]; exists {
			continue
		}
		h, err := NewHasher(alg, opts)
		if err != nil {
			return nil, err
		}
		order = append(order, alg)
		hashers[alg] = h
		writers = append(writers, h)
	}
	return &MultiHasher{
		order:   order,
		hashers: hashers,
		writer:  io.MultiWriter(writers...),
	}, nil
}

func (m *MultiHasher) Write(p []byte) (int, error) {
	return m.writer.Write(p)
}

func (m *MultiHasher) Reset() {
	for _, h := range m.hashers {
		h.Reset()
	}
}

// Sums returns a map of Algorithm -> Digest for all configured algorithms.
func (m *MultiHasher) Sums() map[Algorithm]Digest {
	out := make(map[Algorithm]Digest, len(m.hashers))
	for alg, h := range m.hashers {
		out[alg] = h.SumDigest()
	}
	return out
}

// OrderedSums returns the computed Digests in the order the algorithms were registered.
func (m *MultiHasher) OrderedSums() []Digest {
	out := make([]Digest, len(m.order))
	for i, alg := range m.order {
		out[i] = m.hashers[alg].SumDigest()
	}
	return out
}

// MultiHashReader computes multiple digests over r in a single streaming pass.
func MultiHashReader(ctx context.Context, r io.Reader, opts Options, algs ...Algorithm) (map[Algorithm]Digest, int64, error) {
	mh, err := NewMultiHasher(opts, algs...)
	if err != nil {
		return nil, 0, err
	}
	n, err := copyWithContextAndLimit(ctx, mh, r, opts.MaxBytes)
	if err != nil {
		return nil, n, err
	}
	return mh.Sums(), n, nil
}

// HashingReader wraps an io.Reader and transparently hashes every byte read through it.
type HashingReader struct {
	r     io.Reader
	multi *MultiHasher
	bytes int64
}

// NewHashingReader wraps r so all bytes read from it are hashed across algs in a single pass.
func NewHashingReader(r io.Reader, algs ...Algorithm) (*HashingReader, error) {
	mh, err := NewMultiHasher(Options{}, algs...)
	if err != nil {
		return nil, err
	}
	return &HashingReader{r: r, multi: mh}, nil
}

func (hr *HashingReader) Read(p []byte) (int, error) {
	n, err := hr.r.Read(p)
	if n > 0 {
		hr.bytes += int64(n)
		_, _ = hr.multi.Write(p[:n])
	}
	return n, err
}

func (hr *HashingReader) BytesRead() int64               { return hr.bytes }
func (hr *HashingReader) Sums() map[Algorithm]Digest     { return hr.multi.Sums() }
func (hr *HashingReader) Digest(alg Algorithm) Digest    { return hr.multi.Sums()[alg] }

// HashingWriter wraps an io.Writer and transparently hashes every byte written through it.
type HashingWriter struct {
	w     io.Writer
	multi *MultiHasher
	bytes int64
}

// NewHashingWriter wraps w so all bytes written to it are hashed across algs in a single pass.
func NewHashingWriter(w io.Writer, algs ...Algorithm) (*HashingWriter, error) {
	mh, err := NewMultiHasher(Options{}, algs...)
	if err != nil {
		return nil, err
	}
	return &HashingWriter{w: w, multi: mh}, nil
}

func (hw *HashingWriter) Write(p []byte) (int, error) {
	n, err := hw.w.Write(p)
	if n > 0 {
		hw.bytes += int64(n)
		_, _ = hw.multi.Write(p[:n])
	}
	return n, err
}

func (hw *HashingWriter) BytesWritten() int64            { return hw.bytes }
func (hw *HashingWriter) Sums() map[Algorithm]Digest     { return hw.multi.Sums() }
func (hw *HashingWriter) Digest(alg Algorithm) Digest    { return hw.multi.Sums()[alg] }
