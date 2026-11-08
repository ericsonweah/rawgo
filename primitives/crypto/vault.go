package crypto

import (
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Algorithm identifies an authenticated encryption-at-rest AEAD cipher.
type Algorithm string

const (
	// AlgAES256GCM is NIST SP 800-38D AES-256-GCM (32-byte key, 12-byte nonce, 16-byte tag).
	AlgAES256GCM Algorithm = "aes-256-gcm"
	// AlgChaCha20Poly1305 is RFC 8439 ChaCha20-Poly1305 (32-byte key, 12-byte nonce, 16-byte tag).
	AlgChaCha20Poly1305 Algorithm = "chacha20-poly1305"
	// AlgXChaCha20Poly1305 is extended-nonce XChaCha20-Poly1305 (32-byte key, 24-byte nonce, 16-byte tag).
	AlgXChaCha20Poly1305 Algorithm = "xchacha20-poly1305"

	// Ergonomic aliases for Algorithm constants.
	AES256GCM         Algorithm = AlgAES256GCM
	ChaCha20Poly1305  Algorithm = AlgChaCha20Poly1305
	XChaCha20Poly1305 Algorithm = AlgXChaCha20Poly1305
)

const (
	// EnvelopePrefixV1 is the canonical prefix for encrypted column values ("enc:v1:").
	EnvelopePrefixV1 = "enc:v1:"
	// EnvelopePrefixV2 is accepted as an alias for versioned envelopes ("enc:v2:").
	EnvelopePrefixV2 = "enc:v2:"
	// BlindIndexPrefixV1 is the canonical prefix for zero-knowledge HMAC blind index tokens ("bidx:v1:").
	BlindIndexPrefixV1 = "bidx:v1:"
)

var (
	// ErrEmptyKeyRing is returned when attempting to encrypt or compute a blind index on a KeyRing with no keys.
	ErrEmptyKeyRing = errors.New("crypto: keyring has no configured keys")
	// ErrUnknownKeyID is returned when an envelope or operation references a key ID not present in the KeyRing.
	ErrUnknownKeyID = errors.New("crypto: unknown key ID in keyring")
	// ErrUnsupportedAlgorithm is returned when an unknown AEAD algorithm is requested.
	ErrUnsupportedAlgorithm = errors.New("crypto: unsupported AEAD algorithm")
	// ErrMalformedEnvelope is returned when an encrypted envelope cannot be parsed.
	ErrMalformedEnvelope = errors.New("crypto: malformed encrypted envelope")
)

// ParseAlgorithm normalizes an algorithm name (e.g. "aes-256-gcm", "aes", "chacha20-poly1305", "chacha20", "xchacha20-poly1305").
func ParseAlgorithm(raw string) (Algorithm, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "aes-256-gcm", "aes256gcm", "aes-gcm", "aes":
		return AlgAES256GCM, nil
	case "chacha20-poly1305", "chacha20poly1305", "chacha20":
		return AlgChaCha20Poly1305, nil
	case "xchacha20-poly1305", "xchacha20poly1305", "xchacha20":
		return AlgXChaCha20Poly1305, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, raw)
	}
}

// NewAEAD constructs a cipher.AEAD for alg using a 32-byte key.
func NewAEAD(alg Algorithm, key []byte) (cipher.AEAD, error) {
	normAlg, err := ParseAlgorithm(string(alg))
	if err != nil {
		return nil, err
	}
	switch normAlg {
	case AlgAES256GCM:
		return NewAES256GCM(key)
	case AlgChaCha20Poly1305:
		return NewChaCha20Poly1305(key)
	case AlgXChaCha20Poly1305:
		return NewXChaCha20Poly1305(key)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, alg)
	}
}

// =============================================================================
// RFC 5869 HKDF-SHA256 Key Derivation (Domain-Separated Subkeys)
// =============================================================================

// HKDFExtract computes the RFC 5869 Section 2.2 pseudorandom key PRK = HMAC-SHA256(salt, ikm).
func HKDFExtract(salt, ikm []byte) []byte {
	if len(salt) == 0 {
		salt = make([]byte, sha256.Size)
	}
	mac := hmac.New(sha256.New, salt)
	mac.Write(ikm)
	return mac.Sum(nil)
}

// HKDFExpand expands PRK with context info into length bytes per RFC 5869 Section 2.3.
func HKDFExpand(prk, info []byte, length int) ([]byte, error) {
	if length <= 0 || length > 255*sha256.Size {
		return nil, fmt.Errorf("crypto: invalid HKDF output length %d", length)
	}
	var out []byte
	var prev []byte
	counter := byte(1)
	for len(out) < length {
		mac := hmac.New(sha256.New, prk)
		mac.Write(prev)
		mac.Write(info)
		mac.Write([]byte{counter})
		prev = mac.Sum(nil)
		out = append(out, prev...)
		counter++
	}
	return out[:length], nil
}

// DeriveSubkey derives a cryptographic subkey of length bytes from masterKey, optional salt, and domain info string.
func DeriveSubkey(masterKey, salt []byte, info string, length int) ([]byte, error) {
	if len(masterKey) == 0 {
		return nil, ErrInvalidKeySize
	}
	prk := HKDFExtract(salt, masterKey)
	return HKDFExpand(prk, []byte(info), length)
}

// NormalizeMasterKey normalizes arbitrary non-empty key material into a 32-byte master key.
// If rawKey is already 32 bytes, a copy is returned directly; otherwise SHA-256(rawKey) is returned.
func NormalizeMasterKey(rawKey []byte) ([]byte, error) {
	if len(rawKey) == 0 {
		return nil, ErrInvalidKeySize
	}
	if len(rawKey) == KeySize {
		cp := make([]byte, KeySize)
		copy(cp, rawKey)
		return cp, nil
	}
	sum := sha256.Sum256(rawKey)
	return sum[:], nil
}

// =============================================================================
// Versioned KeyRing, Envelope Encryption & Key Rotation
// =============================================================================

// KeyVersion represents a single versioned key in a KeyRing with domain-separated
// HKDF subkeys for AEAD column encryption and zero-knowledge HMAC blind indexing.
type KeyVersion struct {
	ID        string    `json:"id"`
	Algorithm Algorithm `json:"algorithm"`
	MasterKey []byte    `json:"-"`
	EncKey    []byte    `json:"-"`
	BlindKey  []byte    `json:"-"`
	LegacyKey []byte    `json:"-"` // Direct SHA-256/32-byte key for backward-compatible enc:v1:<b64> decryption
	CreatedAt time.Time `json:"created_at"`
	Primary   bool      `json:"primary"`
}

// EnvelopeMetadata describes the parsed header of an encrypted column envelope.
type EnvelopeMetadata struct {
	Version    string    `json:"version"`
	KeyID      string    `json:"key_id"`
	Algorithm  Algorithm `json:"algorithm"`
	Ciphertext []byte    `json:"-"`
	LegacyV1   bool      `json:"legacy_v1"`
}

// InspectEnvelope parses an encrypted column string ("enc:v1:<keyID>:<alg>:<b64>",
// "enc:v2:<keyID>:<alg>:<b64>", or legacy "enc:v1:<b64>") and returns its metadata.
func InspectEnvelope(envelope string) (EnvelopeMetadata, error) {
	trimmed := strings.TrimSpace(envelope)
	var body string
	var version string
	switch {
	case strings.HasPrefix(trimmed, EnvelopePrefixV1):
		version = "v1"
		body = strings.TrimPrefix(trimmed, EnvelopePrefixV1)
	case strings.HasPrefix(trimmed, EnvelopePrefixV2):
		version = "v2"
		body = strings.TrimPrefix(trimmed, EnvelopePrefixV2)
	default:
		return EnvelopeMetadata{}, ErrMalformedEnvelope
	}

	parts := strings.Split(body, ":")
	if len(parts) == 1 {
		raw, err := base64.RawStdEncoding.DecodeString(parts[0])
		if err != nil {
			return EnvelopeMetadata{}, fmt.Errorf("%w: %v", ErrMalformedEnvelope, err)
		}
		return EnvelopeMetadata{
			Version:    version,
			KeyID:      "legacy",
			Algorithm:  AlgAES256GCM,
			Ciphertext: raw,
			LegacyV1:   true,
		}, nil
	}
	if len(parts) != 3 {
		return EnvelopeMetadata{}, ErrMalformedEnvelope
	}
	keyID := strings.TrimSpace(parts[0])
	alg, err := ParseAlgorithm(parts[1])
	if err != nil {
		return EnvelopeMetadata{}, err
	}
	raw, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return EnvelopeMetadata{}, fmt.Errorf("%w: %v", ErrMalformedEnvelope, err)
	}
	return EnvelopeMetadata{
		Version:    version,
		KeyID:      keyID,
		Algorithm:  alg,
		Ciphertext: raw,
		LegacyV1:   false,
	}, nil
}

// IsEncryptedEnvelope reports whether s is a formatted encrypted envelope ("enc:v1:..." or "enc:v2:...").
func IsEncryptedEnvelope(s string) bool {
	return strings.HasPrefix(s, EnvelopePrefixV1) || strings.HasPrefix(s, EnvelopePrefixV2)
}

// KeyRing manages versioned encryption and blind-index keys, supporting zero-downtime key rotation,
// multi-algorithm AEAD (AES-256-GCM, ChaCha20-Poly1305, XChaCha20-Poly1305), multi-key blind-index queries,
// and per-tenant HKDF-SHA256 cryptographic isolation (TenantKeyRing).
type KeyRing struct {
	mu           sync.RWMutex
	tenantID     string
	primaryKeyID string
	keys         map[string]*KeyVersion
	order        []string            // insertion order (oldest to newest)
	tenantRings  map[string]*KeyRing // cached per-tenant HKDF-derived child KeyRings
}

// NewKeyRing creates a new KeyRing initialized with primaryKeyID and masterKey.
// If alg is omitted, AlgAES256GCM is used as the default algorithm for primaryKeyID.
func NewKeyRing(primaryKeyID string, masterKey []byte, alg ...Algorithm) (*KeyRing, error) {
	kr := &KeyRing{
		keys:        make(map[string]*KeyVersion),
		tenantRings: make(map[string]*KeyRing),
	}
	if err := kr.AddKey(primaryKeyID, masterKey, alg...); err != nil {
		return nil, err
	}
	return kr, nil
}

// TenantID returns the tenant identifier bound to this KeyRing (or "" for the root KeyRing).
func (kr *KeyRing) TenantID() string {
	if kr == nil {
		return ""
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	return kr.tenantID
}

func deriveTenantMasterKey(rootMaster []byte, tenantID, keyID string) ([]byte, error) {
	cleanTenant := strings.TrimSpace(tenantID)
	salt := []byte("rawgo-tenant-salt-v1:" + cleanTenant)
	info := "rawgo:crypto:tenant:v1:" + cleanTenant + ":" + strings.TrimSpace(keyID)
	return DeriveSubkey(rootMaster, salt, info, KeySize)
}

func buildKeyVersion(keyID string, masterKey []byte, alg Algorithm) (*KeyVersion, error) {
	cleanID := strings.TrimSpace(keyID)
	if cleanID == "" {
		cleanID = "k1"
	}
	if strings.Contains(cleanID, ":") {
		return nil, fmt.Errorf("crypto: key ID %q must not contain ':'", cleanID)
	}
	normMaster, err := NormalizeMasterKey(masterKey)
	if err != nil {
		return nil, err
	}
	normAlg, err := ParseAlgorithm(string(alg))
	if err != nil {
		return nil, err
	}
	encKey, err := DeriveSubkey(normMaster, []byte("rawgo-crypto-salt-v1"), "rawgo:crypto:enc:v1:"+cleanID, KeySize)
	if err != nil {
		return nil, err
	}
	blindKey, err := DeriveSubkey(normMaster, []byte("rawgo-crypto-salt-v1"), "rawgo:crypto:bidx:v1:"+cleanID, KeySize)
	if err != nil {
		return nil, err
	}
	return &KeyVersion{
		ID:        cleanID,
		Algorithm: normAlg,
		MasterKey: normMaster,
		EncKey:    encKey,
		BlindKey:  blindKey,
		LegacyKey: normMaster,
		CreatedAt: time.Now().UTC(),
	}, nil
}

// AddKey registers a key version in the KeyRing. If the KeyRing had no primary key, this key becomes primary.
func (kr *KeyRing) AddKey(keyID string, masterKey []byte, alg ...Algorithm) error {
	if kr == nil {
		return ErrEmptyKeyRing
	}
	chosenAlg := AlgAES256GCM
	if len(alg) > 0 && alg[0] != "" {
		chosenAlg = alg[0]
	}
	kv, err := buildKeyVersion(keyID, masterKey, chosenAlg)
	if err != nil {
		return err
	}

	kr.mu.Lock()
	defer kr.mu.Unlock()
	if kr.keys == nil {
		kr.keys = make(map[string]*KeyVersion)
	}
	if _, exists := kr.keys[kv.ID]; !exists {
		kr.order = append(kr.order, kv.ID)
	}
	if kr.primaryKeyID == "" {
		kr.primaryKeyID = kv.ID
		kv.Primary = true
	} else if kr.primaryKeyID == kv.ID {
		kv.Primary = true
	}
	kr.keys[kv.ID] = kv
	for tID, tRing := range kr.tenantRings {
		if subMaster, derr := deriveTenantMasterKey(kv.MasterKey, tID, kv.ID); derr == nil {
			_ = tRing.AddKey(kv.ID, subMaster, kv.Algorithm)
		}
	}
	return nil
}

// RotateKey adds newKeyID (or updates it if already present) and promotes it to the active primary key
// while keeping all previous keys in the KeyRing for decrypting historical ciphertexts and matching historical blind indexes.
func (kr *KeyRing) RotateKey(newKeyID string, newMasterKey []byte, alg ...Algorithm) error {
	if kr == nil {
		return ErrEmptyKeyRing
	}
	chosenAlg := AlgAES256GCM
	if len(alg) > 0 && alg[0] != "" {
		chosenAlg = alg[0]
	} else {
		kr.mu.RLock()
		if cur, ok := kr.keys[kr.primaryKeyID]; ok && cur.Algorithm != "" {
			chosenAlg = cur.Algorithm
		}
		kr.mu.RUnlock()
	}
	kv, err := buildKeyVersion(newKeyID, newMasterKey, chosenAlg)
	if err != nil {
		return err
	}

	kr.mu.Lock()
	defer kr.mu.Unlock()
	if kr.keys == nil {
		kr.keys = make(map[string]*KeyVersion)
	}
	for _, existing := range kr.keys {
		existing.Primary = false
	}
	if _, exists := kr.keys[kv.ID]; !exists {
		kr.order = append(kr.order, kv.ID)
	}
	kv.Primary = true
	kr.keys[kv.ID] = kv
	kr.primaryKeyID = kv.ID
	for tID, tRing := range kr.tenantRings {
		if subMaster, derr := deriveTenantMasterKey(kv.MasterKey, tID, kv.ID); derr == nil {
			_ = tRing.RotateKey(kv.ID, subMaster, kv.Algorithm)
		}
	}
	return nil
}

// PromoteKey promotes an existing keyID in the KeyRing to be the active primary key.
func (kr *KeyRing) PromoteKey(keyID string) error {
	if kr == nil {
		return ErrEmptyKeyRing
	}
	cleanID := strings.TrimSpace(keyID)
	kr.mu.Lock()
	defer kr.mu.Unlock()
	target, ok := kr.keys[cleanID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownKeyID, cleanID)
	}
	for _, k := range kr.keys {
		k.Primary = false
	}
	target.Primary = true
	kr.primaryKeyID = cleanID
	for _, tRing := range kr.tenantRings {
		_ = tRing.PromoteKey(cleanID)
	}
	return nil
}

// PrimaryKeyID returns the ID of the currently active primary key.
func (kr *KeyRing) PrimaryKeyID() string {
	if kr == nil {
		return ""
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	return kr.primaryKeyID
}

// PrimaryAlgorithm returns the default AEAD algorithm of the currently active primary key.
func (kr *KeyRing) PrimaryAlgorithm() Algorithm {
	if kr == nil {
		return AlgAES256GCM
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	if kv, ok := kr.keys[kr.primaryKeyID]; ok && kv.Algorithm != "" {
		return kv.Algorithm
	}
	return AlgAES256GCM
}

// KeyIDs returns all key IDs registered in the KeyRing, ordered with the active primary key first
// followed by historical keys from newest to oldest.
func (kr *KeyRing) KeyIDs() []string {
	if kr == nil {
		return nil
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	out := make([]string, 0, len(kr.order))
	if kr.primaryKeyID != "" {
		out = append(out, kr.primaryKeyID)
	}
	for i := len(kr.order) - 1; i >= 0; i-- {
		id := kr.order[i]
		if id != kr.primaryKeyID {
			out = append(out, id)
		}
	}
	return out
}

// Encrypt encrypts plaintext using the active primary key and its configured Algorithm,
// returning a self-describing envelope: "enc:v1:<keyID>:<alg>:<base64RawStd(nonce || ciphertext || tag)>".
func (kr *KeyRing) Encrypt(plaintext, aad []byte) (string, error) {
	return kr.EncryptWithAlgorithm("", plaintext, aad)
}

// EncryptWithAlgorithm encrypts plaintext using the active primary key and the specified AEAD algorithm
// (or the primary key's default algorithm if alg == "").
func (kr *KeyRing) EncryptWithAlgorithm(alg Algorithm, plaintext, aad []byte) (string, error) {
	if kr == nil {
		return "", ErrEmptyKeyRing
	}
	kr.mu.RLock()
	kv, ok := kr.keys[kr.primaryKeyID]
	kr.mu.RUnlock()
	if !ok || kv == nil {
		return "", ErrEmptyKeyRing
	}

	chosenAlg := kv.Algorithm
	if alg != "" {
		parsedAlg, err := ParseAlgorithm(string(alg))
		if err != nil {
			return "", err
		}
		chosenAlg = parsedAlg
	}

	aead, err := NewAEAD(chosenAlg, kv.EncKey)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, plaintext, aad)
	encoded := base64.RawStdEncoding.EncodeToString(sealed)
	return fmt.Sprintf("%s%s:%s:%s", EnvelopePrefixV1, kv.ID, chosenAlg, encoded), nil
}

// EncryptString encrypts a plaintext string with optional AAD context (e.g. "users.email").
func (kr *KeyRing) EncryptString(plaintext string, aad ...string) (string, error) {
	return kr.EncryptStringWithAlgorithm("", plaintext, aad...)
}

// EncryptStringWithAlgorithm encrypts a plaintext string using alg and optional AAD context.
func (kr *KeyRing) EncryptStringWithAlgorithm(alg Algorithm, plaintext string, aad ...string) (string, error) {
	var aadBytes []byte
	if len(aad) > 0 && aad[0] != "" {
		aadBytes = []byte(aad[0])
	}
	return kr.EncryptWithAlgorithm(alg, []byte(plaintext), aadBytes)
}

// Decrypt decrypts and authenticates an encrypted envelope using the matching key version in the KeyRing,
// returning the plaintext bytes, the keyID that encrypted it, and the AEAD algorithm used.
func (kr *KeyRing) Decrypt(envelope string, aad []byte) (plaintext []byte, keyID string, alg Algorithm, err error) {
	if kr == nil {
		return nil, "", "", ErrEmptyKeyRing
	}
	meta, err := InspectEnvelope(envelope)
	if err != nil {
		return nil, "", "", err
	}

	if meta.LegacyV1 {
		// Try all keys in the ring using their LegacyKey (and EncKey) with AES-256-GCM
		kr.mu.RLock()
		candidates := make([]*KeyVersion, 0, len(kr.order))
		for i := len(kr.order) - 1; i >= 0; i-- {
			if kv := kr.keys[kr.order[i]]; kv != nil {
				candidates = append(candidates, kv)
			}
		}
		kr.mu.RUnlock()

		for _, kv := range candidates {
			for _, keyCandidate := range [][]byte{kv.LegacyKey, kv.EncKey} {
				aead, aerr := NewAES256GCM(keyCandidate)
				if aerr != nil || len(meta.Ciphertext) < aead.NonceSize()+aead.Overhead() {
					continue
				}
				nonce := meta.Ciphertext[:aead.NonceSize()]
				ct := meta.Ciphertext[aead.NonceSize():]
				if plain, oerr := aead.Open(nil, nonce, ct, aad); oerr == nil {
					return plain, kv.ID, AlgAES256GCM, nil
				}
				if len(aad) > 0 {
					if plain, oerr := aead.Open(nil, nonce, ct, nil); oerr == nil {
						return plain, kv.ID, AlgAES256GCM, nil
					}
				}
			}
		}
		return nil, "", AlgAES256GCM, ErrAuthFailed
	}

	kr.mu.RLock()
	kv, ok := kr.keys[meta.KeyID]
	kr.mu.RUnlock()
	if !ok || kv == nil {
		return nil, meta.KeyID, meta.Algorithm, fmt.Errorf("%w: %q", ErrUnknownKeyID, meta.KeyID)
	}

	aead, err := NewAEAD(meta.Algorithm, kv.EncKey)
	if err != nil {
		return nil, meta.KeyID, meta.Algorithm, err
	}
	if len(meta.Ciphertext) < aead.NonceSize()+aead.Overhead() {
		return nil, meta.KeyID, meta.Algorithm, ErrMalformedEnvelope
	}
	nonce := meta.Ciphertext[:aead.NonceSize()]
	ct := meta.Ciphertext[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, ct, aad)
	if err != nil && len(aad) > 0 {
		// Fallback if envelope was originally sealed without column AAD
		plain, err = aead.Open(nil, nonce, ct, nil)
	}
	if err != nil {
		return nil, meta.KeyID, meta.Algorithm, ErrAuthFailed
	}
	return plain, meta.KeyID, meta.Algorithm, nil
}

// DecryptString decrypts an encrypted envelope string and returns the plaintext string and keyID.
func (kr *KeyRing) DecryptString(envelope string, aad ...string) (string, string, error) {
	var aadBytes []byte
	if len(aad) > 0 && aad[0] != "" {
		aadBytes = []byte(aad[0])
	}
	plain, keyID, _, err := kr.Decrypt(envelope, aadBytes)
	if err != nil {
		return "", keyID, err
	}
	return string(plain), keyID, nil
}

// NeedsRotation reports whether envelope was encrypted with a legacy format, a non-primary key ID,
// or a different algorithm than targetAlg (or the primary key's algorithm if targetAlg is empty).
func (kr *KeyRing) NeedsRotation(envelope string, targetAlg ...Algorithm) bool {
	if kr == nil {
		return false
	}
	meta, err := InspectEnvelope(envelope)
	if err != nil || meta.LegacyV1 {
		return true
	}
	wantAlg := kr.PrimaryAlgorithm()
	if len(targetAlg) > 0 && targetAlg[0] != "" {
		if parsed, perr := ParseAlgorithm(string(targetAlg[0])); perr == nil {
			wantAlg = parsed
		}
	}
	return meta.KeyID != kr.PrimaryKeyID() || meta.Algorithm != wantAlg
}

// RotateEnvelope decrypts envelope using whatever historical key version encrypted it and
// re-encrypts it under the current primary key (and optional targetAlg).
// If envelope is already encrypted with the current primary key and target algorithm, it returns (envelope, false, nil).
func (kr *KeyRing) RotateEnvelope(envelope string, aad []byte, targetAlg ...Algorithm) (string, bool, error) {
	if !kr.NeedsRotation(envelope, targetAlg...) {
		return envelope, false, nil
	}
	plain, _, _, err := kr.Decrypt(envelope, aad)
	if err != nil {
		return "", false, err
	}
	var chosenAlg Algorithm
	if len(targetAlg) > 0 {
		chosenAlg = targetAlg[0]
	}
	reencrypted, err := kr.EncryptWithAlgorithm(chosenAlg, plain, aad)
	if err != nil {
		return "", false, err
	}
	return reencrypted, true, nil
}

// =============================================================================
// Zero-Knowledge Blind Indexing (Domain-Separated HMAC-SHA256)
// =============================================================================

// BlindIndexOptions configures canonicalization and output formatting for a blind index.
type BlindIndexOptions struct {
	PreserveCase       bool // default false (lowercases input for case-insensitive equality search)
	PreserveWhitespace bool // default false (trims and collapses whitespace)
	TokenBytes         int  // default 16 bytes (32 hex chars); max 32 bytes (64 hex chars)
}

// NormalizeBlindInput canonicalizes a plaintext value before computing its blind-index HMAC
// so queries like "  Alice@Example.COM " and "alice@example.com" produce the exact same blind index.
func NormalizeBlindInput(val string, opts ...BlindIndexOptions) string {
	var opt BlindIndexOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	out := val
	if !opt.PreserveWhitespace {
		out = strings.TrimSpace(out)
		if strings.ContainsAny(out, " \t\n\r") {
			var b strings.Builder
			b.Grow(len(out))
			inSpace := false
			for _, r := range out {
				if unicode.IsSpace(r) {
					if !inSpace {
						b.WriteByte(' ')
						inSpace = true
					}
				} else {
					b.WriteRune(r)
					inSpace = false
				}
			}
			out = b.String()
		}
	}
	if !opt.PreserveCase {
		out = strings.ToLower(out)
	}
	return out
}

func computeBlindTokenWithSubkey(keyID string, blindKey []byte, indexName, plaintext string, opts ...BlindIndexOptions) string {
	if plaintext == "" {
		return ""
	}
	if strings.HasPrefix(plaintext, BlindIndexPrefixV1) {
		return plaintext
	}
	norm := NormalizeBlindInput(plaintext, opts...)
	if norm == "" {
		return ""
	}
	tokenBytes := 16
	if len(opts) > 0 && opts[0].TokenBytes > 0 {
		tokenBytes = opts[0].TokenBytes
		if tokenBytes > sha256.Size {
			tokenBytes = sha256.Size
		}
	}
	domain := strings.ToLower(strings.TrimSpace(indexName))
	if domain == "" {
		domain = "default"
	}
	mac := hmac.New(sha256.New, blindKey)
	mac.Write([]byte("rawgo:bidx:v1:"))
	mac.Write([]byte(domain))
	mac.Write([]byte{0})
	mac.Write([]byte(norm))
	sum := mac.Sum(nil)
	return fmt.Sprintf("%s%s:%s", BlindIndexPrefixV1, keyID, hex.EncodeToString(sum[:tokenBytes]))
}

// ComputeBlindIndex computes a deterministic, zero-knowledge HMAC-SHA256 blind index token
// ("bidx:v1:<primaryKeyID>:<hex>") for plaintext scoped to indexName (e.g. "users.email_bidx" or "email_bidx").
func (kr *KeyRing) ComputeBlindIndex(indexName, plaintext string, opts ...BlindIndexOptions) string {
	if kr == nil || plaintext == "" {
		return ""
	}
	if strings.HasPrefix(plaintext, BlindIndexPrefixV1) {
		return plaintext
	}
	kr.mu.RLock()
	kv, ok := kr.keys[kr.primaryKeyID]
	kr.mu.RUnlock()
	if !ok || kv == nil {
		return ""
	}
	return computeBlindTokenWithSubkey(kv.ID, kv.BlindKey, indexName, plaintext, opts...)
}

// ComputeBlindIndexWithKey computes a blind index token using a specific keyID in the KeyRing.
func (kr *KeyRing) ComputeBlindIndexWithKey(keyID, indexName, plaintext string, opts ...BlindIndexOptions) (string, error) {
	if kr == nil {
		return "", ErrEmptyKeyRing
	}
	cleanID := strings.TrimSpace(keyID)
	kr.mu.RLock()
	kv, ok := kr.keys[cleanID]
	kr.mu.RUnlock()
	if !ok || kv == nil {
		return "", fmt.Errorf("%w: %q", ErrUnknownKeyID, cleanID)
	}
	return computeBlindTokenWithSubkey(kv.ID, kv.BlindKey, indexName, plaintext, opts...), nil
}

// ComputeBlindIndexCandidates computes the blind index token for plaintext across ALL keys in the KeyRing
// (ordered with the current primary key first, followed by historical keys).
// This enables zero-downtime equality queries across both newly written rows and not-yet-rotated historical rows.
func (kr *KeyRing) ComputeBlindIndexCandidates(indexName, plaintext string, opts ...BlindIndexOptions) []string {
	if kr == nil || plaintext == "" {
		return nil
	}
	if strings.HasPrefix(plaintext, BlindIndexPrefixV1) {
		return []string{plaintext}
	}
	kr.mu.RLock()
	ordered := make([]*KeyVersion, 0, len(kr.order))
	if primary, ok := kr.keys[kr.primaryKeyID]; ok && primary != nil {
		ordered = append(ordered, primary)
	}
	for i := len(kr.order) - 1; i >= 0; i-- {
		id := kr.order[i]
		if id != kr.primaryKeyID {
			if kv := kr.keys[id]; kv != nil {
				ordered = append(ordered, kv)
			}
		}
	}
	kr.mu.RUnlock()

	out := make([]string, 0, len(ordered))
	for _, kv := range ordered {
		if tok := computeBlindTokenWithSubkey(kv.ID, kv.BlindKey, indexName, plaintext, opts...); tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

// VerifyBlindIndex performs a constant-time comparison to check whether token matches plaintext
// under any key version in the KeyRing for indexName.
func (kr *KeyRing) VerifyBlindIndex(token, indexName, plaintext string, opts ...BlindIndexOptions) bool {
	if kr == nil || token == "" || plaintext == "" {
		return false
	}
	for _, candidate := range kr.ComputeBlindIndexCandidates(indexName, plaintext, opts...) {
		if subtle.ConstantTimeCompare([]byte(token), []byte(candidate)) == 1 {
			return true
		}
	}
	return false
}

// =============================================================================
// Per-Tenant HKDF-SHA256 KeyRing Isolation (TenantKeyRing)
// =============================================================================

// TenantKeyRing returns a cryptographically isolated child *KeyRing for tenantID,
// deriving per-tenant encryption and blind-index keys via RFC 5869 HKDF-SHA256 from every key version in kr.
// If tenantID is empty, kr itself is returned.
func (kr *KeyRing) TenantKeyRing(tenantID string) (*KeyRing, error) {
	if kr == nil {
		return nil, ErrEmptyKeyRing
	}
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return kr, nil
	}

	kr.mu.RLock()
	if kr.tenantID == cleanTenant {
		kr.mu.RUnlock()
		return kr, nil
	}
	if existing, ok := kr.tenantRings[cleanTenant]; ok && existing != nil {
		kr.mu.RUnlock()
		return existing, nil
	}
	kr.mu.RUnlock()

	kr.mu.Lock()
	defer kr.mu.Unlock()
	if kr.tenantRings == nil {
		kr.tenantRings = make(map[string]*KeyRing)
	}
	if existing, ok := kr.tenantRings[cleanTenant]; ok && existing != nil {
		return existing, nil
	}
	if len(kr.order) == 0 {
		return nil, ErrEmptyKeyRing
	}

	child := &KeyRing{
		tenantID:    cleanTenant,
		keys:        make(map[string]*KeyVersion, len(kr.order)),
		tenantRings: make(map[string]*KeyRing),
	}
	for _, id := range kr.order {
		kv := kr.keys[id]
		if kv == nil {
			continue
		}
		subMaster, err := deriveTenantMasterKey(kv.MasterKey, cleanTenant, kv.ID)
		if err != nil {
			return nil, err
		}
		if err := child.AddKey(kv.ID, subMaster, kv.Algorithm); err != nil {
			return nil, err
		}
	}
	if kr.primaryKeyID != "" {
		_ = child.PromoteKey(kr.primaryKeyID)
	}
	kr.tenantRings[cleanTenant] = child
	return child, nil
}

// MustTenantKeyRing returns the HKDF-derived child *KeyRing for tenantID (or kr if tenantID is empty).
func (kr *KeyRing) MustTenantKeyRing(tenantID string) *KeyRing {
	tr, err := kr.TenantKeyRing(tenantID)
	if err != nil {
		return kr
	}
	return tr
}

// RotateTenantKey rotates only tenantID's isolated TenantKeyRing to a new primary key version
// (supporting Bring-Your-Own-Key / per-tenant key rotation while retaining the tenant's previous keys).
func (kr *KeyRing) RotateTenantKey(tenantID, newKeyID string, newMasterKey []byte, alg ...Algorithm) error {
	tr, err := kr.TenantKeyRing(tenantID)
	if err != nil {
		return err
	}
	subMaster, err := deriveTenantMasterKey(newMasterKey, tenantID, newKeyID)
	if err != nil {
		return err
	}
	return tr.RotateKey(newKeyID, subMaster, alg...)
}

// EncryptForTenant encrypts plaintext using tenantID's HKDF-isolated TenantKeyRing.
func (kr *KeyRing) EncryptForTenant(tenantID string, plaintext, aad []byte) (string, error) {
	return kr.EncryptForTenantWithAlgorithm(tenantID, "", plaintext, aad)
}

// EncryptForTenantWithAlgorithm encrypts plaintext using tenantID's HKDF-isolated TenantKeyRing and alg.
func (kr *KeyRing) EncryptForTenantWithAlgorithm(tenantID string, alg Algorithm, plaintext, aad []byte) (string, error) {
	tr, err := kr.TenantKeyRing(tenantID)
	if err != nil {
		return "", err
	}
	return tr.EncryptWithAlgorithm(alg, plaintext, aad)
}

// DecryptForTenant decrypts and authenticates envelope using tenantID's HKDF-isolated TenantKeyRing.
// Attempting to decrypt a ciphertext belonging to tenant A using tenant B's TenantKeyRing fails with ErrAuthFailed.
func (kr *KeyRing) DecryptForTenant(tenantID, envelope string, aad []byte) ([]byte, string, Algorithm, error) {
	tr, err := kr.TenantKeyRing(tenantID)
	if err != nil {
		return nil, "", "", err
	}
	return tr.Decrypt(envelope, aad)
}

// NeedsRotationForTenant reports whether envelope needs key or algorithm rotation under tenantID's TenantKeyRing.
func (kr *KeyRing) NeedsRotationForTenant(tenantID, envelope string, targetAlg ...Algorithm) bool {
	tr, err := kr.TenantKeyRing(tenantID)
	if err != nil {
		return false
	}
	return tr.NeedsRotation(envelope, targetAlg...)
}

// ComputeTenantBlindIndex computes a tenant-isolated HMAC-SHA256 blind index token using tenantID's TenantKeyRing.
func (kr *KeyRing) ComputeTenantBlindIndex(tenantID, indexName, plaintext string, opts ...BlindIndexOptions) string {
	tr, err := kr.TenantKeyRing(tenantID)
	if err != nil {
		return ""
	}
	domain := strings.TrimSpace(indexName)
	if cleanTenant := strings.TrimSpace(tenantID); cleanTenant != "" {
		domain = "tenant:" + cleanTenant + ":" + domain
	}
	return tr.ComputeBlindIndex(domain, plaintext, opts...)
}

// ComputeTenantBlindIndexCandidates computes all candidate blind index tokens across active and historical keys
// in tenantID's TenantKeyRing.
func (kr *KeyRing) ComputeTenantBlindIndexCandidates(tenantID, indexName, plaintext string, opts ...BlindIndexOptions) []string {
	tr, err := kr.TenantKeyRing(tenantID)
	if err != nil {
		return nil
	}
	domain := strings.TrimSpace(indexName)
	if cleanTenant := strings.TrimSpace(tenantID); cleanTenant != "" {
		domain = "tenant:" + cleanTenant + ":" + domain
	}
	return tr.ComputeBlindIndexCandidates(domain, plaintext, opts...)
}

