package hash

import (
	"crypto/hkdf"
	"crypto/pbkdf2"
	"fmt"
	stdhash "hash"
)

const (
	// MinHKDFSecretLength is the minimum recommended input keying material length (16 bytes / 128 bits)
	// for high-entropy HKDF derivation.
	MinHKDFSecretLength = 16

	// MinPBKDF2Iterations is the minimum allowed PBKDF2 iteration count to prevent trivial brute-force.
	MinPBKDF2Iterations = 10_000

	// DefaultPBKDF2SHA256Iterations is the OWASP-aligned default iteration count for PBKDF2-HMAC-SHA256.
	DefaultPBKDF2SHA256Iterations = 600_000

	// DefaultPBKDF2SHA512Iterations is the OWASP-aligned default iteration count for PBKDF2-HMAC-SHA512.
	DefaultPBKDF2SHA512Iterations = 210_000

	// MaxPasswordLength is the default maximum byte length for a password to prevent DoS.
	MaxPasswordLength = 1024

	// MinSaltLength is the minimum salt length in bytes for password hashing and PBKDF2.
	MinSaltLength = 8
)

func hashConstructor(alg Algorithm) (func() stdhash.Hash, int, error) {
	h, err := New(alg)
	if err != nil {
		return nil, 0, err
	}
	size := h.Size()
	return func() stdhash.Hash {
		inst, err := New(alg)
		if err != nil {
			panic(err)
		}
		return inst
	}, size, nil
}

// HKDFExtract computes a pseudorandom key (PRK) from high-entropy secret input keying material
// and an optional salt using RFC 5869 HKDF-Extract.
//
// WARNING: HKDF is designed for high-entropy secrets, NOT human-chosen passwords.
// For passwords, use Argon2idKey, PBKDF2Key, or PasswordManager.
func HKDFExtract(alg Algorithm, secret, salt []byte) ([]byte, error) {
	if len(secret) == 0 {
		return nil, fmt.Errorf("%w: HKDF secret must not be empty", ErrInvalidKeyLength)
	}
	fn, _, err := hashConstructor(alg)
	if err != nil {
		return nil, err
	}
	return hkdf.Extract(fn, secret, salt)
}

// HKDFExpand expands a pseudorandom key (PRK) into a derived key of keyLen bytes
// bound to context info using RFC 5869 HKDF-Expand.
func HKDFExpand(alg Algorithm, pseudorandomKey []byte, info string, keyLen int) ([]byte, error) {
	fn, hashLen, err := hashConstructor(alg)
	if err != nil {
		return nil, err
	}
	if len(pseudorandomKey) < hashLen {
		return nil, fmt.Errorf("%w: HKDF PRK length (%d) must be at least hash length (%d)", ErrInvalidKeyLength, len(pseudorandomKey), hashLen)
	}
	if keyLen <= 0 || keyLen > 255*hashLen {
		return nil, fmt.Errorf("%w: HKDF keyLen (%d) must be in 1..%d", ErrInvalidOutputLength, keyLen, 255*hashLen)
	}
	return hkdf.Expand(fn, pseudorandomKey, info, keyLen)
}

// HKDFKey derives a key of keyLen bytes from high-entropy secret, optional salt,
// and domain-separation info using RFC 5869 HKDF (Extract + Expand).
func HKDFKey(alg Algorithm, secret, salt []byte, info string, keyLen int) ([]byte, error) {
	if len(secret) == 0 {
		return nil, fmt.Errorf("%w: HKDF secret must not be empty", ErrInvalidKeyLength)
	}
	fn, hashLen, err := hashConstructor(alg)
	if err != nil {
		return nil, err
	}
	if keyLen <= 0 || keyLen > 255*hashLen {
		return nil, fmt.Errorf("%w: HKDF keyLen (%d) must be in 1..%d", ErrInvalidOutputLength, keyLen, 255*hashLen)
	}
	return hkdf.Key(fn, secret, salt, info, keyLen)
}

// DeriveSubkey derives a domain-separated SecretKey of keyLen bytes from a master SecretKey
// using HKDF-SHA256. The master key must be at least MinHKDFSecretLength (16) bytes.
func DeriveSubkey(master SecretKey, contextInfo string, keyLen int) (SecretKey, error) {
	if master.Len() < MinHKDFSecretLength {
		return SecretKey{}, fmt.Errorf("%w: master key must be at least %d bytes", ErrInvalidKeyLength, MinHKDFSecretLength)
	}
	if contextInfo == "" {
		return SecretKey{}, fmt.Errorf("%w: contextInfo must not be empty for domain separation", ErrInvalidKeyLength)
	}
	raw, err := HKDFKey(SHA256, master.raw, nil, contextInfo, keyLen)
	if err != nil {
		return SecretKey{}, err
	}
	sk := NewSecretKey(raw)
	ZeroBytes(raw)
	return sk, nil
}

// KeyHierarchy manages a pseudorandom root key extracted via HKDF so an application
// can deterministically derive isolated subkeys for distinct subsystems (e.g.,
// "session-signing", "cookie-encryption", "csrf-token", "webhook-mac").
type KeyHierarchy struct {
	alg       Algorithm
	namespace string
	prk       []byte
}

// NewKeyHierarchy extracts a root pseudorandom key from masterKey and optional salt using alg.
// If alg is empty, SHA256 is used. The masterKey must be at least MinHKDFSecretLength (16) bytes.
func NewKeyHierarchy(alg Algorithm, namespace string, masterKey, salt []byte) (*KeyHierarchy, error) {
	if alg == "" {
		alg = SHA256
	}
	if len(masterKey) < MinHKDFSecretLength {
		return nil, fmt.Errorf("%w: masterKey must be at least %d bytes", ErrInvalidKeyLength, MinHKDFSecretLength)
	}
	prk, err := HKDFExtract(alg, masterKey, salt)
	if err != nil {
		return nil, err
	}
	return &KeyHierarchy{
		alg:       alg,
		namespace: namespace,
		prk:       prk,
	}, nil
}

// Derive expands a subkey for the specified purpose and length.
// The effective HKDF info string is "<namespace>:<purpose>" when namespace is non-empty,
// or "<purpose>" otherwise.
func (kh *KeyHierarchy) Derive(purpose string, keyLen int) (SecretKey, error) {
	if purpose == "" {
		return SecretKey{}, fmt.Errorf("%w: subkey purpose must not be empty", ErrInvalidKeyLength)
	}
	info := purpose
	if kh.namespace != "" {
		info = kh.namespace + ":" + purpose
	}
	raw, err := HKDFExpand(kh.alg, kh.prk, info, keyLen)
	if err != nil {
		return SecretKey{}, err
	}
	sk := NewSecretKey(raw)
	ZeroBytes(raw)
	return sk, nil
}

// Zero scrubs the internal pseudorandom key from memory.
func (kh *KeyHierarchy) Zero() {
	ZeroBytes(kh.prk)
}

// PBKDF2Key derives a cryptographic key of keyLen bytes from a password and salt using
// RFC 8018 PBKDF2 with the specified hash algorithm.
//
// Salt must be at least 8 bytes, iterations must be at least MinPBKDF2Iterations (10,000),
// and keyLen must be between 16 and 1024 bytes.
func PBKDF2Key(alg Algorithm, password, salt []byte, iterations, keyLen int) ([]byte, error) {
	if len(password) == 0 {
		return nil, ErrEmptyPassword
	}
	if len(password) > MaxPasswordLength {
		return nil, fmt.Errorf("%w: length %d exceeds max %d", ErrPasswordTooLong, len(password), MaxPasswordLength)
	}
	if len(salt) < MinSaltLength {
		return nil, fmt.Errorf("%w: PBKDF2 salt must be at least %d bytes", ErrUnsafeWorkFactor, MinSaltLength)
	}
	if iterations < MinPBKDF2Iterations {
		return nil, fmt.Errorf("%w: PBKDF2 iterations (%d) below minimum (%d)", ErrUnsafeWorkFactor, iterations, MinPBKDF2Iterations)
	}
	if keyLen < 16 || keyLen > 1024 {
		return nil, fmt.Errorf("%w: PBKDF2 keyLen (%d) must be in 16..1024", ErrInvalidOutputLength, keyLen)
	}
	fn, _, err := hashConstructor(alg)
	if err != nil {
		return nil, err
	}
	return pbkdf2.Key(fn, string(password), salt, iterations, keyLen)
}

// PBKDF2Raw computes RFC 8018 PBKDF2 without enforcing OWASP minimum salt/iteration policy bounds,
// suitable for standards-vector verification or protocol-mandated KDF parameters.
func PBKDF2Raw(alg Algorithm, password, salt []byte, iterations, keyLen int, opts ...Options) ([]byte, error) {
	if iterations < 1 {
		return nil, fmt.Errorf("%w: iterations must be >= 1", ErrUnsafeWorkFactor)
	}
	if keyLen < 1 || keyLen > 4096 {
		return nil, fmt.Errorf("%w: keyLen must be in 1..4096", ErrInvalidOutputLength)
	}
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if _, err := New(alg, o); err != nil {
		return nil, err
	}
	fn := func() stdhash.Hash {
		h, err := New(alg, o)
		if err != nil {
			panic(err)
		}
		return h
	}
	return pbkdf2.Key(fn, string(password), salt, iterations, keyLen)
}
