package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// CipherAES256GCM selects authenticated AES-256-GCM column encryption.
	CipherAES256GCM = "aes-256-gcm"
	// CipherChaCha20Poly1305 selects authenticated RFC 8439 ChaCha20-Poly1305 column encryption.
	CipherChaCha20Poly1305 = "chacha20-poly1305"
	// CipherXChaCha20Poly1305 selects authenticated XChaCha20-Poly1305 column encryption.
	CipherXChaCha20Poly1305 = "xchacha20-poly1305"

	blindIndexPrefix = "bidx:v1:"
)

var (
	// ErrCiphertextTampered is returned when an encrypted column value fails AEAD tag authentication.
	ErrCiphertextTampered = errors.New("store: encrypted column authentication failed")
	// ErrUnknownEncryptionKey is returned when an encrypted column references a key ID not in the DB KeyRing.
	ErrUnknownEncryptionKey = errors.New("store: unknown encryption key ID")
)

// FieldCipherProvider is an optional interface that allows binding an external
// primitives/crypto.KeyRing (or custom KMS/HSM provider) directly to a store.DB.
type FieldCipherProvider interface {
	PrimaryKeyID() string
	PrimaryAlgorithmName() string
	EncryptField(alg string, plaintext, aad []byte) (string, error)
	DecryptField(envelope string, aad []byte) (plaintext []byte, keyID string, alg string, err error)
	NeedsFieldRotation(envelope string, targetAlg string) bool
	ComputeBlindIndex(indexName, plaintext string) string
	ComputeBlindIndexCandidates(indexName, plaintext string) []string
}

// TenantFieldCipherProvider extends FieldCipherProvider with per-tenant HKDF subkey
// derivation, encryption, decryption, blind indexing, and online key rotation for RLS models.
type TenantFieldCipherProvider interface {
	FieldCipherProvider
	TenantPrimaryKeyID(tenantID string) string
	TenantPrimaryAlgorithmName(tenantID string) string
	EncryptFieldForTenant(tenantID, alg string, plaintext, aad []byte) (string, error)
	DecryptFieldForTenant(tenantID, envelope string, aad []byte) (plaintext []byte, keyID string, alg string, err error)
	NeedsFieldRotationForTenant(tenantID, envelope, targetAlg string) bool
	ComputeTenantBlindIndex(tenantID, indexName, plaintext string) string
	ComputeTenantBlindIndexCandidates(tenantID, indexName, plaintext string) []string
	RotateTenantKey(tenantID, newKeyID string, newKey []byte, alg ...string) error
}

// KeyRotationReport summarizes an online encryption & blind-index key rotation pass on a table.
type KeyRotationReport struct {
	Table               string    `json:"table"`
	TenantID            string    `json:"tenant_id,omitempty"`
	ActiveKeyID         string    `json:"active_key_id"`
	ActiveAlgorithm     string    `json:"active_algorithm"`
	RecordsScanned      int       `json:"records_scanned"`
	RecordsRotated      int       `json:"records_rotated"`
	ColumnsRotated      int       `json:"columns_rotated"`
	BlindIndexesUpdated int       `json:"blind_indexes_updated"`
	RotatedAt           time.Time `json:"rotated_at"`
}

// =============================================================================
// Pure-Go RFC 8439 ChaCha20-Poly1305 & XChaCha20-Poly1305 (First-Party Copy)
// =============================================================================

func storeQuarterRound(a, b, c, d *uint32) {
	*a += *b
	*d = bits.RotateLeft32(*d^*a, 16)
	*c += *d
	*b = bits.RotateLeft32(*b^*c, 12)
	*a += *b
	*d = bits.RotateLeft32(*d^*a, 8)
	*c += *d
	*b = bits.RotateLeft32(*b^*c, 7)
}

func storeChaCha20Block(key []byte, counter uint32, nonce []byte, out *[64]byte) {
	var s [16]uint32
	s[0] = 0x61707865
	s[1] = 0x3320646e
	s[2] = 0x79622d32
	s[3] = 0x6b206574
	s[4] = binary.LittleEndian.Uint32(key[0:4])
	s[5] = binary.LittleEndian.Uint32(key[4:8])
	s[6] = binary.LittleEndian.Uint32(key[8:12])
	s[7] = binary.LittleEndian.Uint32(key[12:16])
	s[8] = binary.LittleEndian.Uint32(key[16:20])
	s[9] = binary.LittleEndian.Uint32(key[20:24])
	s[10] = binary.LittleEndian.Uint32(key[24:28])
	s[11] = binary.LittleEndian.Uint32(key[28:32])
	s[12] = counter
	s[13] = binary.LittleEndian.Uint32(nonce[0:4])
	s[14] = binary.LittleEndian.Uint32(nonce[4:8])
	s[15] = binary.LittleEndian.Uint32(nonce[8:12])

	w := s
	for i := 0; i < 10; i++ {
		storeQuarterRound(&w[0], &w[4], &w[8], &w[12])
		storeQuarterRound(&w[1], &w[5], &w[9], &w[13])
		storeQuarterRound(&w[2], &w[6], &w[10], &w[14])
		storeQuarterRound(&w[3], &w[7], &w[11], &w[15])
		storeQuarterRound(&w[0], &w[5], &w[10], &w[15])
		storeQuarterRound(&w[1], &w[6], &w[11], &w[12])
		storeQuarterRound(&w[2], &w[7], &w[8], &w[13])
		storeQuarterRound(&w[3], &w[4], &w[9], &w[14])
	}
	for i := 0; i < 16; i++ {
		binary.LittleEndian.PutUint32(out[i*4:(i+1)*4], w[i]+s[i])
	}
}

func storeHChaCha20(key, nonce16 []byte) [32]byte {
	var w [16]uint32
	w[0] = 0x61707865
	w[1] = 0x3320646e
	w[2] = 0x79622d32
	w[3] = 0x6b206574
	w[4] = binary.LittleEndian.Uint32(key[0:4])
	w[5] = binary.LittleEndian.Uint32(key[4:8])
	w[6] = binary.LittleEndian.Uint32(key[8:12])
	w[7] = binary.LittleEndian.Uint32(key[12:16])
	w[8] = binary.LittleEndian.Uint32(key[16:20])
	w[9] = binary.LittleEndian.Uint32(key[20:24])
	w[10] = binary.LittleEndian.Uint32(key[24:28])
	w[11] = binary.LittleEndian.Uint32(key[28:32])
	w[12] = binary.LittleEndian.Uint32(nonce16[0:4])
	w[13] = binary.LittleEndian.Uint32(nonce16[4:8])
	w[14] = binary.LittleEndian.Uint32(nonce16[8:12])
	w[15] = binary.LittleEndian.Uint32(nonce16[12:16])

	for i := 0; i < 10; i++ {
		storeQuarterRound(&w[0], &w[4], &w[8], &w[12])
		storeQuarterRound(&w[1], &w[5], &w[9], &w[13])
		storeQuarterRound(&w[2], &w[6], &w[10], &w[14])
		storeQuarterRound(&w[3], &w[7], &w[11], &w[15])
		storeQuarterRound(&w[0], &w[5], &w[10], &w[15])
		storeQuarterRound(&w[1], &w[6], &w[11], &w[12])
		storeQuarterRound(&w[2], &w[7], &w[8], &w[13])
		storeQuarterRound(&w[3], &w[4], &w[9], &w[14])
	}
	var out [32]byte
	binary.LittleEndian.PutUint32(out[0:4], w[0])
	binary.LittleEndian.PutUint32(out[4:8], w[1])
	binary.LittleEndian.PutUint32(out[8:12], w[2])
	binary.LittleEndian.PutUint32(out[12:16], w[3])
	binary.LittleEndian.PutUint32(out[16:20], w[12])
	binary.LittleEndian.PutUint32(out[20:24], w[13])
	binary.LittleEndian.PutUint32(out[24:28], w[14])
	binary.LittleEndian.PutUint32(out[28:32], w[15])
	return out
}

func storeChaCha20XOR(dst, src, key, nonce []byte, counter uint32) {
	var block [64]byte
	off := 0
	for off < len(src) {
		storeChaCha20Block(key, counter, nonce, &block)
		counter++
		n := len(src) - off
		if n > 64 {
			n = 64
		}
		for i := 0; i < n; i++ {
			dst[off+i] = src[off+i] ^ block[i]
		}
		off += n
	}
}

func storePoly1305Sum(msg []byte, key *[32]byte) [16]byte {
	r0 := (binary.LittleEndian.Uint32(key[0:4])) & 0x3ffffff
	r1 := (binary.LittleEndian.Uint32(key[3:7]) >> 2) & 0x3ffff03
	r2 := (binary.LittleEndian.Uint32(key[6:10]) >> 4) & 0x3ffc0ff
	r3 := (binary.LittleEndian.Uint32(key[9:13]) >> 6) & 0x3f03fff
	r4 := (binary.LittleEndian.Uint32(key[12:16]) >> 8) & 0x00fffff

	s1 := r1 * 5
	s2 := r2 * 5
	s3 := r3 * 5
	s4 := r4 * 5

	var h0, h1, h2, h3, h4 uint32
	off := 0
	for off < len(msg) {
		var block [17]byte
		rem := len(msg) - off
		if rem >= 16 {
			copy(block[:16], msg[off:off+16])
			block[16] = 1
			off += 16
		} else {
			copy(block[:rem], msg[off:])
			block[rem] = 1
			off += rem
		}
		t0 := binary.LittleEndian.Uint32(block[0:4])
		t1 := binary.LittleEndian.Uint32(block[3:7]) >> 2
		t2 := binary.LittleEndian.Uint32(block[6:10]) >> 4
		t3 := binary.LittleEndian.Uint32(block[9:13]) >> 6
		t4 := (binary.LittleEndian.Uint32(block[12:16]) >> 8) | (uint32(block[16]) << 24)

		h0 += t0 & 0x3ffffff
		h1 += t1 & 0x3ffffff
		h2 += t2 & 0x3ffffff
		h3 += t3 & 0x3ffffff
		h4 += t4

		d0 := uint64(h0)*uint64(r0) + uint64(h1)*uint64(s4) + uint64(h2)*uint64(s3) + uint64(h3)*uint64(s2) + uint64(h4)*uint64(s1)
		d1 := uint64(h0)*uint64(r1) + uint64(h1)*uint64(r0) + uint64(h2)*uint64(s4) + uint64(h3)*uint64(s3) + uint64(h4)*uint64(s2)
		d2 := uint64(h0)*uint64(r2) + uint64(h1)*uint64(r1) + uint64(h2)*uint64(r0) + uint64(h3)*uint64(s4) + uint64(h4)*uint64(s3)
		d3 := uint64(h0)*uint64(r3) + uint64(h1)*uint64(r2) + uint64(h2)*uint64(r1) + uint64(h3)*uint64(r0) + uint64(h4)*uint64(s4)
		d4 := uint64(h0)*uint64(r4) + uint64(h1)*uint64(r3) + uint64(h2)*uint64(r2) + uint64(h3)*uint64(r1) + uint64(h4)*uint64(r0)

		c := uint32(d0 >> 26)
		h0 = uint32(d0) & 0x3ffffff
		d1 += uint64(c)
		c = uint32(d1 >> 26)
		h1 = uint32(d1) & 0x3ffffff
		d2 += uint64(c)
		c = uint32(d2 >> 26)
		h2 = uint32(d2) & 0x3ffffff
		d3 += uint64(c)
		c = uint32(d3 >> 26)
		h3 = uint32(d3) & 0x3ffffff
		d4 += uint64(c)
		c = uint32(d4 >> 26)
		h4 = uint32(d4) & 0x3ffffff
		h0 += c * 5
		c = h0 >> 26
		h0 &= 0x3ffffff
		h1 += c
	}

	c := h1 >> 26
	h1 &= 0x3ffffff
	h2 += c
	c = h2 >> 26
	h2 &= 0x3ffffff
	h3 += c
	c = h3 >> 26
	h3 &= 0x3ffffff
	h4 += c
	c = h4 >> 26
	h4 &= 0x3ffffff
	h0 += c * 5
	c = h0 >> 26
	h0 &= 0x3ffffff
	h1 += c

	g0 := h0 + 5
	c = g0 >> 26
	g0 &= 0x3ffffff
	g1 := h1 + c
	c = g1 >> 26
	g1 &= 0x3ffffff
	g2 := h2 + c
	c = g2 >> 26
	g2 &= 0x3ffffff
	g3 := h3 + c
	c = g3 >> 26
	g3 &= 0x3ffffff
	g4 := h4 + c - (1 << 26)

	mask := (g4 >> 31) - 1
	g0 &= mask
	g1 &= mask
	g2 &= mask
	g3 &= mask
	g4 &= mask
	invMask := ^mask
	h0 = (h0 & invMask) | g0
	h1 = (h1 & invMask) | g1
	h2 = (h2 & invMask) | g2
	h3 = (h3 & invMask) | g3
	h4 = (h4 & invMask) | g4

	w0 := uint64(h0) | (uint64(h1) << 26)
	w1 := (w0 >> 32) | (uint64(h2) << 20)
	w2 := (w1 >> 32) | (uint64(h3) << 14)
	w3 := (w2 >> 32) | (uint64(h4) << 8)

	f := uint64(uint32(w0)) + uint64(binary.LittleEndian.Uint32(key[16:20]))
	mac0 := uint32(f)
	f = uint64(uint32(w1)) + uint64(binary.LittleEndian.Uint32(key[20:24])) + (f >> 32)
	mac1 := uint32(f)
	f = uint64(uint32(w2)) + uint64(binary.LittleEndian.Uint32(key[24:28])) + (f >> 32)
	mac2 := uint32(f)
	f = uint64(uint32(w3)) + uint64(binary.LittleEndian.Uint32(key[28:32])) + (f >> 32)
	mac3 := uint32(f)

	var out [16]byte
	binary.LittleEndian.PutUint32(out[0:4], mac0)
	binary.LittleEndian.PutUint32(out[4:8], mac1)
	binary.LittleEndian.PutUint32(out[8:12], mac2)
	binary.LittleEndian.PutUint32(out[12:16], mac3)
	return out
}

func storeChaChaPolyTag(polyKey *[32]byte, aad, ct []byte) [16]byte {
	aadPad := (16 - (len(aad) % 16)) % 16
	ctPad := (16 - (len(ct) % 16)) % 16
	buf := make([]byte, 0, len(aad)+aadPad+len(ct)+ctPad+16)
	buf = append(buf, aad...)
	if aadPad > 0 {
		buf = append(buf, make([]byte, aadPad)...)
	}
	buf = append(buf, ct...)
	if ctPad > 0 {
		buf = append(buf, make([]byte, ctPad)...)
	}
	var lengths [16]byte
	binary.LittleEndian.PutUint64(lengths[0:8], uint64(len(aad)))
	binary.LittleEndian.PutUint64(lengths[8:16], uint64(len(ct)))
	buf = append(buf, lengths[:]...)
	return storePoly1305Sum(buf, polyKey)
}

type storeChaCha20Poly1305 struct {
	key [32]byte
}

func newStoreChaCha20Poly1305(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("store: invalid chacha20-poly1305 key size %d", len(key))
	}
	c := new(storeChaCha20Poly1305)
	copy(c.key[:], key)
	return c, nil
}

func (c *storeChaCha20Poly1305) NonceSize() int { return 12 }
func (c *storeChaCha20Poly1305) Overhead() int  { return 16 }

func (c *storeChaCha20Poly1305) Seal(dst, nonce, plaintext, additionalData []byte) []byte {
	var block0 [64]byte
	storeChaCha20Block(c.key[:], 0, nonce, &block0)
	var polyKey [32]byte
	copy(polyKey[:], block0[:32])

	total := len(dst) + len(plaintext) + 16
	out := make([]byte, total)
	copy(out, dst)
	ct := out[len(dst) : len(dst)+len(plaintext)]
	tagOut := out[len(dst)+len(plaintext):]

	storeChaCha20XOR(ct, plaintext, c.key[:], nonce, 1)
	tag := storeChaChaPolyTag(&polyKey, additionalData, ct)
	copy(tagOut, tag[:])
	return out
}

func (c *storeChaCha20Poly1305) Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error) {
	if len(nonce) != 12 || len(ciphertext) < 16 {
		return nil, ErrCiphertextTampered
	}
	ct := ciphertext[:len(ciphertext)-16]
	tag := ciphertext[len(ciphertext)-16:]

	var block0 [64]byte
	storeChaCha20Block(c.key[:], 0, nonce, &block0)
	var polyKey [32]byte
	copy(polyKey[:], block0[:32])

	expected := storeChaChaPolyTag(&polyKey, additionalData, ct)
	if subtle.ConstantTimeCompare(expected[:], tag) != 1 {
		return nil, ErrCiphertextTampered
	}
	out := make([]byte, len(dst)+len(ct))
	copy(out, dst)
	storeChaCha20XOR(out[len(dst):], ct, c.key[:], nonce, 1)
	return out, nil
}

type storeXChaCha20Poly1305 struct {
	key [32]byte
}

func newStoreXChaCha20Poly1305(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("store: invalid xchacha20-poly1305 key size %d", len(key))
	}
	c := new(storeXChaCha20Poly1305)
	copy(c.key[:], key)
	return c, nil
}

func (x *storeXChaCha20Poly1305) NonceSize() int { return 24 }
func (x *storeXChaCha20Poly1305) Overhead() int  { return 16 }

func (x *storeXChaCha20Poly1305) Seal(dst, nonce, plaintext, additionalData []byte) []byte {
	subkey := storeHChaCha20(x.key[:], nonce[:16])
	var ietfNonce [12]byte
	copy(ietfNonce[4:12], nonce[16:24])
	inner, _ := newStoreChaCha20Poly1305(subkey[:])
	return inner.Seal(dst, ietfNonce[:], plaintext, additionalData)
}

func (x *storeXChaCha20Poly1305) Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error) {
	if len(nonce) != 24 {
		return nil, ErrCiphertextTampered
	}
	subkey := storeHChaCha20(x.key[:], nonce[:16])
	var ietfNonce [12]byte
	copy(ietfNonce[4:12], nonce[16:24])
	inner, _ := newStoreChaCha20Poly1305(subkey[:])
	return inner.Open(dst, ietfNonce[:], ciphertext, additionalData)
}

func normalizeStoreCipherAlg(alg string) string {
	switch strings.ToLower(strings.TrimSpace(alg)) {
	case "", "encrypted", "aes-256-gcm", "aes256gcm", "aes-gcm", "aes":
		return CipherAES256GCM
	case "chacha20-poly1305", "chacha20poly1305", "chacha20":
		return CipherChaCha20Poly1305
	case "xchacha20-poly1305", "xchacha20poly1305", "xchacha20":
		return CipherXChaCha20Poly1305
	default:
		return CipherAES256GCM
	}
}

func newStoreAEAD(alg string, key []byte) (cipher.AEAD, error) {
	switch normalizeStoreCipherAlg(alg) {
	case CipherChaCha20Poly1305:
		return newStoreChaCha20Poly1305(key)
	case CipherXChaCha20Poly1305:
		return newStoreXChaCha20Poly1305(key)
	default:
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		return cipher.NewGCM(block)
	}
}

func storeHKDFSubkey(masterKey, salt []byte, info string) []byte {
	if len(salt) == 0 {
		salt = []byte("rawgo-crypto-salt-v1")
	}
	mac := hmac.New(sha256.New, salt)
	mac.Write(masterKey)
	prk := mac.Sum(nil)

	expand := hmac.New(sha256.New, prk)
	expand.Write([]byte(info))
	expand.Write([]byte{1})
	return expand.Sum(nil)
}

// =============================================================================
// StoreKeyRing (Built-In Versioned KeyRing for store.DB)
// =============================================================================

type storeKeyEntry struct {
	ID        string
	Algorithm string
	MasterKey []byte
	EncKey    []byte
	BlindKey  []byte
	LegacyKey []byte
}

// StoreKeyRing manages versioned encryption and HMAC blind-index keys on a store.DB instance.
type StoreKeyRing struct {
	mu           sync.RWMutex
	tenantID     string
	primaryKeyID string
	keys         map[string]*storeKeyEntry
	order        []string
	tenantRings  map[string]*StoreKeyRing
}

// NewStoreKeyRing creates a new StoreKeyRing with an initial primary key.
func NewStoreKeyRing(primaryKeyID string, rawKey []byte, alg ...string) *StoreKeyRing {
	kr := &StoreKeyRing{
		keys:        make(map[string]*storeKeyEntry),
		tenantRings: make(map[string]*StoreKeyRing),
	}
	_ = kr.AddKey(primaryKeyID, rawKey, alg...)
	return kr
}

func buildStoreKeyEntry(keyID string, rawKey []byte, alg string) *storeKeyEntry {
	cleanID := strings.TrimSpace(keyID)
	if cleanID == "" || strings.Contains(cleanID, ":") {
		cleanID = "k1"
	}
	master := deriveStoreAESKey(rawKey)
	normAlg := normalizeStoreCipherAlg(alg)
	encSub := storeHKDFSubkey(master, []byte("rawgo-crypto-salt-v1"), "rawgo:crypto:enc:v1:"+cleanID)
	blindSub := storeHKDFSubkey(master, []byte("rawgo-crypto-salt-v1"), "rawgo:crypto:bidx:v1:"+cleanID)
	return &storeKeyEntry{
		ID:        cleanID,
		Algorithm: normAlg,
		MasterKey: master,
		EncKey:    encSub,
		BlindKey:  blindSub,
		LegacyKey: master,
	}
}

func buildTenantStoreKeyEntry(tenantID string, parentEntry *storeKeyEntry) *storeKeyEntry {
	cleanTenant := strings.TrimSpace(tenantID)
	salt := []byte("rawgo-crypto-tenant-salt-v1:" + cleanTenant)
	encSub := storeHKDFSubkey(parentEntry.MasterKey, salt, "rawgo:crypto:tenant:"+cleanTenant+":enc:v1:"+parentEntry.ID)
	blindSub := storeHKDFSubkey(parentEntry.MasterKey, salt, "rawgo:crypto:tenant:"+cleanTenant+":bidx:v1:"+parentEntry.ID)
	return &storeKeyEntry{
		ID:        parentEntry.ID,
		Algorithm: parentEntry.Algorithm,
		MasterKey: parentEntry.MasterKey,
		EncKey:    encSub,
		BlindKey:  blindSub,
		LegacyKey: encSub,
	}
}

// TenantID returns the tenant identifier if this StoreKeyRing was derived via TenantKeyRing, or "" for the root ring.
func (kr *StoreKeyRing) TenantID() string {
	if kr == nil {
		return ""
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	return kr.tenantID
}

// TenantKeyRing derives (or returns a cached) cryptographically isolated per-tenant StoreKeyRing
// whose encryption and blind-index subkeys are derived via HKDF-SHA256 from this ring's master keys.
func (kr *StoreKeyRing) TenantKeyRing(tenantID string) *StoreKeyRing {
	if kr == nil {
		return NewStoreKeyRing("k1", nil, CipherAES256GCM).TenantKeyRing(tenantID)
	}
	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		return kr
	}
	kr.mu.RLock()
	if kr.tenantID == cleanTenant {
		kr.mu.RUnlock()
		return kr
	}
	if existing, ok := kr.tenantRings[cleanTenant]; ok && existing != nil {
		kr.mu.RUnlock()
		return existing
	}
	kr.mu.RUnlock()

	kr.mu.Lock()
	defer kr.mu.Unlock()
	if kr.tenantRings == nil {
		kr.tenantRings = make(map[string]*StoreKeyRing)
	}
	if existing, ok := kr.tenantRings[cleanTenant]; ok && existing != nil {
		return existing
	}
	if len(kr.keys) == 0 {
		defEntry := buildStoreKeyEntry("k1", nil, CipherAES256GCM)
		kr.keys = map[string]*storeKeyEntry{defEntry.ID: defEntry}
		kr.order = []string{defEntry.ID}
		kr.primaryKeyID = defEntry.ID
	}
	derived := &StoreKeyRing{
		tenantID:     cleanTenant,
		primaryKeyID: kr.primaryKeyID,
		keys:         make(map[string]*storeKeyEntry, len(kr.keys)),
		order:        append([]string(nil), kr.order...),
		tenantRings:  make(map[string]*StoreKeyRing),
	}
	for _, id := range kr.order {
		if e := kr.keys[id]; e != nil {
			derived.keys[id] = buildTenantStoreKeyEntry(cleanTenant, e)
		}
	}
	kr.tenantRings[cleanTenant] = derived
	return derived
}

// AddKey registers a key version in the StoreKeyRing.
func (kr *StoreKeyRing) AddKey(keyID string, rawKey []byte, alg ...string) error {
	if kr == nil {
		return nil
	}
	chosenAlg := CipherAES256GCM
	if len(alg) > 0 && strings.TrimSpace(alg[0]) != "" {
		chosenAlg = normalizeStoreCipherAlg(alg[0])
	}
	kr.mu.Lock()
	defer kr.mu.Unlock()
	baseEntry := buildStoreKeyEntry(keyID, rawKey, chosenAlg)
	entry := baseEntry
	if kr.tenantID != "" {
		entry = buildTenantStoreKeyEntry(kr.tenantID, baseEntry)
	}
	if kr.keys == nil {
		kr.keys = make(map[string]*storeKeyEntry)
	}
	if _, exists := kr.keys[entry.ID]; !exists {
		kr.order = append(kr.order, entry.ID)
	}
	kr.keys[entry.ID] = entry
	if kr.primaryKeyID == "" {
		kr.primaryKeyID = entry.ID
	}
	for tID, tr := range kr.tenantRings {
		if tr == nil {
			continue
		}
		tr.mu.Lock()
		tEntry := buildTenantStoreKeyEntry(tID, baseEntry)
		if _, exists := tr.keys[tEntry.ID]; !exists {
			tr.order = append(tr.order, tEntry.ID)
		}
		tr.keys[tEntry.ID] = tEntry
		if tr.primaryKeyID == "" {
			tr.primaryKeyID = tEntry.ID
		}
		tr.mu.Unlock()
	}
	return nil
}

// RotateKey adds newKeyID and promotes it to the active primary key while keeping all previous keys in the ring.
func (kr *StoreKeyRing) RotateKey(newKeyID string, newKey []byte, alg ...string) error {
	if kr == nil {
		return nil
	}
	chosenAlg := CipherAES256GCM
	if len(alg) > 0 && strings.TrimSpace(alg[0]) != "" {
		chosenAlg = normalizeStoreCipherAlg(alg[0])
	} else {
		kr.mu.RLock()
		if cur, ok := kr.keys[kr.primaryKeyID]; ok && cur.Algorithm != "" {
			chosenAlg = cur.Algorithm
		}
		kr.mu.RUnlock()
	}
	kr.mu.Lock()
	defer kr.mu.Unlock()
	baseEntry := buildStoreKeyEntry(newKeyID, newKey, chosenAlg)
	entry := baseEntry
	if kr.tenantID != "" {
		entry = buildTenantStoreKeyEntry(kr.tenantID, baseEntry)
	}
	if kr.keys == nil {
		kr.keys = make(map[string]*storeKeyEntry)
	}
	if _, exists := kr.keys[entry.ID]; !exists {
		kr.order = append(kr.order, entry.ID)
	}
	kr.keys[entry.ID] = entry
	kr.primaryKeyID = entry.ID
	for tID, tr := range kr.tenantRings {
		if tr == nil {
			continue
		}
		tr.mu.Lock()
		tEntry := buildTenantStoreKeyEntry(tID, baseEntry)
		if _, exists := tr.keys[tEntry.ID]; !exists {
			tr.order = append(tr.order, tEntry.ID)
		}
		tr.keys[tEntry.ID] = tEntry
		tr.primaryKeyID = tEntry.ID
		tr.mu.Unlock()
	}
	return nil
}

// RotateTenantKey rotates the active key specifically for tenantID without modifying other tenants' active keys.
func (kr *StoreKeyRing) RotateTenantKey(tenantID, newKeyID string, newKey []byte, alg ...string) error {
	if kr == nil {
		return nil
	}
	tr := kr.TenantKeyRing(tenantID)
	return tr.RotateKey(newKeyID, newKey, alg...)
}

// TenantPrimaryKeyID returns the active primary key ID for tenantID.
func (kr *StoreKeyRing) TenantPrimaryKeyID(tenantID string) string {
	return kr.TenantKeyRing(tenantID).PrimaryKeyID()
}

// TenantPrimaryAlgorithmName returns the active primary cipher algorithm for tenantID.
func (kr *StoreKeyRing) TenantPrimaryAlgorithmName(tenantID string) string {
	return kr.TenantKeyRing(tenantID).PrimaryAlgorithmName()
}

// EncryptFieldForTenant encrypts plaintext using tenantID's HKDF-derived encryption subkey.
func (kr *StoreKeyRing) EncryptFieldForTenant(tenantID, alg string, plaintext, aad []byte) (string, error) {
	return kr.TenantKeyRing(tenantID).EncryptField(alg, plaintext, aad)
}

// DecryptFieldForTenant decrypts envelope using tenantID's HKDF-derived encryption subkeys.
func (kr *StoreKeyRing) DecryptFieldForTenant(tenantID, envelope string, aad []byte) ([]byte, string, string, error) {
	return kr.TenantKeyRing(tenantID).DecryptField(envelope, aad)
}

// NeedsFieldRotationForTenant reports whether envelope requires rotation for tenantID.
func (kr *StoreKeyRing) NeedsFieldRotationForTenant(tenantID, envelope, targetAlg string) bool {
	return kr.TenantKeyRing(tenantID).NeedsFieldRotation(envelope, targetAlg)
}

// ComputeTenantBlindIndex computes the HMAC-SHA256 blind index token for tenantID.
func (kr *StoreKeyRing) ComputeTenantBlindIndex(tenantID, indexName, plaintext string) string {
	return kr.TenantKeyRing(tenantID).ComputeBlindIndex(indexName, plaintext)
}

// ComputeTenantBlindIndexCandidates returns all candidate blind index tokens across active and historical keys for tenantID.
func (kr *StoreKeyRing) ComputeTenantBlindIndexCandidates(tenantID, indexName, plaintext string) []string {
	return kr.TenantKeyRing(tenantID).ComputeBlindIndexCandidates(indexName, plaintext)
}

// PrimaryKeyID returns the active primary key ID.
func (kr *StoreKeyRing) PrimaryKeyID() string {
	if kr == nil {
		return "k1"
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	if kr.primaryKeyID == "" {
		return "k1"
	}
	return kr.primaryKeyID
}

// PrimaryAlgorithmName returns the active primary key's default AEAD cipher algorithm.
func (kr *StoreKeyRing) PrimaryAlgorithmName() string {
	if kr == nil {
		return CipherAES256GCM
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	if cur, ok := kr.keys[kr.primaryKeyID]; ok && cur.Algorithm != "" {
		return cur.Algorithm
	}
	return CipherAES256GCM
}

// KeyIDs returns all key IDs in the StoreKeyRing (primary key first, then historical keys newest-to-oldest).
func (kr *StoreKeyRing) KeyIDs() []string {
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

// EncryptField encrypts plaintext under the active primary key using alg (or the primary key's algorithm if alg == "").
func (kr *StoreKeyRing) EncryptField(alg string, plaintext, aad []byte) (string, error) {
	kr.mu.RLock()
	entry := kr.keys[kr.primaryKeyID]
	kr.mu.RUnlock()
	if entry == nil {
		entry = buildStoreKeyEntry("k1", nil, CipherAES256GCM)
	}
	chosenAlg := entry.Algorithm
	if strings.TrimSpace(alg) != "" {
		chosenAlg = normalizeStoreCipherAlg(alg)
	}
	aead, err := newStoreAEAD(chosenAlg, entry.EncKey)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, plaintext, aad)
	return fmt.Sprintf("%s%s:%s:%s", encryptedValuePrefix, entry.ID, chosenAlg, base64.RawStdEncoding.EncodeToString(sealed)), nil
}

// DecryptField decrypts an encrypted column envelope ("enc:v1:<keyID>:<alg>:<b64>", "enc:v2:...", or legacy "enc:v1:<b64>").
func (kr *StoreKeyRing) DecryptField(envelope string, aad []byte) ([]byte, string, string, error) {
	trimmed := strings.TrimSpace(envelope)
	var body string
	switch {
	case strings.HasPrefix(trimmed, encryptedValuePrefix):
		body = strings.TrimPrefix(trimmed, encryptedValuePrefix)
	case strings.HasPrefix(trimmed, "enc:v2:"):
		body = strings.TrimPrefix(trimmed, "enc:v2:")
	default:
		return []byte(envelope), "", "", nil
	}

	parts := strings.Split(body, ":")
	if len(parts) == 1 {
		raw, err := base64.RawStdEncoding.DecodeString(parts[0])
		if err != nil {
			return nil, "", "", err
		}
		kr.mu.RLock()
		candidates := make([]*storeKeyEntry, 0, len(kr.order)+1)
		for i := len(kr.order) - 1; i >= 0; i-- {
			if e := kr.keys[kr.order[i]]; e != nil {
				candidates = append(candidates, e)
			}
		}
		kr.mu.RUnlock()
		if len(candidates) == 0 {
			candidates = append(candidates, buildStoreKeyEntry("k1", nil, CipherAES256GCM))
		}
		for _, entry := range candidates {
			for _, keyBytes := range [][]byte{entry.LegacyKey, entry.EncKey} {
				aead, aerr := newStoreAEAD(CipherAES256GCM, keyBytes)
				if aerr != nil || len(raw) < aead.NonceSize()+aead.Overhead() {
					continue
				}
				nonce := raw[:aead.NonceSize()]
				ct := raw[aead.NonceSize():]
				if plain, oerr := aead.Open(nil, nonce, ct, aad); oerr == nil {
					return plain, entry.ID, CipherAES256GCM, nil
				}
				if len(aad) > 0 && kr.tenantID == "" {
					if plain, oerr := aead.Open(nil, nonce, ct, nil); oerr == nil {
						return plain, entry.ID, CipherAES256GCM, nil
					}
				}
			}
		}
		return nil, "", CipherAES256GCM, ErrCiphertextTampered
	}

	if len(parts) != 3 {
		return nil, "", "", ErrCiphertextTampered
	}
	keyID := strings.TrimSpace(parts[0])
	alg := normalizeStoreCipherAlg(parts[1])
	raw, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, keyID, alg, err
	}

	kr.mu.RLock()
	entry := kr.keys[keyID]
	kr.mu.RUnlock()
	if entry == nil && keyID == "k1" && len(kr.keys) == 0 {
		entry = buildStoreKeyEntry("k1", nil, alg)
	}
	if entry == nil {
		return nil, keyID, alg, fmt.Errorf("%w: %q", ErrUnknownEncryptionKey, keyID)
	}

	aead, err := newStoreAEAD(alg, entry.EncKey)
	if err != nil {
		return nil, keyID, alg, err
	}
	if len(raw) < aead.NonceSize()+aead.Overhead() {
		return nil, keyID, alg, ErrCiphertextTampered
	}
	nonce := raw[:aead.NonceSize()]
	ct := raw[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, ct, aad)
	if err != nil && len(aad) > 0 && kr.tenantID == "" {
		plain, err = aead.Open(nil, nonce, ct, nil)
	}
	if err != nil {
		return nil, keyID, alg, ErrCiphertextTampered
	}
	return plain, keyID, alg, nil
}

// NeedsFieldRotation reports whether envelope uses a legacy format, an older key version, or a different cipher algorithm than targetAlg.
func (kr *StoreKeyRing) NeedsFieldRotation(envelope string, targetAlg string) bool {
	trimmed := strings.TrimSpace(envelope)
	var body string
	switch {
	case strings.HasPrefix(trimmed, encryptedValuePrefix):
		body = strings.TrimPrefix(trimmed, encryptedValuePrefix)
	case strings.HasPrefix(trimmed, "enc:v2:"):
		body = strings.TrimPrefix(trimmed, "enc:v2:")
	default:
		return true
	}
	parts := strings.Split(body, ":")
	if len(parts) != 3 {
		return true
	}
	wantAlg := kr.PrimaryAlgorithmName()
	if strings.TrimSpace(targetAlg) != "" {
		wantAlg = normalizeStoreCipherAlg(targetAlg)
	}
	return parts[0] != kr.PrimaryKeyID() || normalizeStoreCipherAlg(parts[1]) != wantAlg
}

func normalizeStoreBlindInput(val string) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return ""
	}
	if strings.ContainsAny(trimmed, " \t\n\r") {
		var b strings.Builder
		b.Grow(len(trimmed))
		inSpace := false
		for _, r := range trimmed {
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
		trimmed = b.String()
	}
	return strings.ToLower(trimmed)
}

func computeStoreBlindToken(keyID string, blindKey []byte, indexName, plaintext string) string {
	if plaintext == "" {
		return ""
	}
	if strings.HasPrefix(plaintext, blindIndexPrefix) {
		return plaintext
	}
	norm := normalizeStoreBlindInput(plaintext)
	if norm == "" {
		return ""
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
	return fmt.Sprintf("%s%s:%s", blindIndexPrefix, keyID, hex.EncodeToString(sum[:16]))
}

// ComputeBlindIndex computes the HMAC-SHA256 blind index token ("bidx:v1:<primaryKeyID>:<hex>") for plaintext.
func (kr *StoreKeyRing) ComputeBlindIndex(indexName, plaintext string) string {
	if plaintext == "" {
		return ""
	}
	if strings.HasPrefix(plaintext, blindIndexPrefix) {
		return plaintext
	}
	kr.mu.RLock()
	entry := kr.keys[kr.primaryKeyID]
	kr.mu.RUnlock()
	if entry == nil {
		entry = buildStoreKeyEntry("k1", nil, CipherAES256GCM)
	}
	return computeStoreBlindToken(entry.ID, entry.BlindKey, indexName, plaintext)
}

// ComputeBlindIndexCandidates returns the candidate blind index tokens across all keys in the StoreKeyRing
// (active primary key first, then historical keys).
func (kr *StoreKeyRing) ComputeBlindIndexCandidates(indexName, plaintext string) []string {
	if plaintext == "" {
		return nil
	}
	if strings.HasPrefix(plaintext, blindIndexPrefix) {
		return []string{plaintext}
	}
	kr.mu.RLock()
	entries := make([]*storeKeyEntry, 0, len(kr.order)+1)
	if primary, ok := kr.keys[kr.primaryKeyID]; ok && primary != nil {
		entries = append(entries, primary)
	}
	for i := len(kr.order) - 1; i >= 0; i-- {
		id := kr.order[i]
		if id != kr.primaryKeyID {
			if e := kr.keys[id]; e != nil {
				entries = append(entries, e)
			}
		}
	}
	kr.mu.RUnlock()
	if len(entries) == 0 {
		entries = append(entries, buildStoreKeyEntry("k1", nil, CipherAES256GCM))
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if tok := computeStoreBlindToken(e.ID, e.BlindKey, indexName, plaintext); tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

// =============================================================================
// DB KeyRing, FieldCipherProvider & Rotation Methods
// =============================================================================

func (db *DB) activeCipherProvider() FieldCipherProvider {
	if db == nil {
		return NewStoreKeyRing("k1", nil, CipherAES256GCM)
	}
	db.eloquentMu.RLock()
	ext := db.cipherProvider
	kr := db.keyRing
	rawKey := db.encryptionKey
	db.eloquentMu.RUnlock()

	if ext != nil {
		return ext
	}
	if kr != nil {
		return kr
	}

	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if db.cipherProvider != nil {
		return db.cipherProvider
	}
	if db.keyRing == nil {
		db.keyRing = NewStoreKeyRing("k1", rawKey, CipherAES256GCM)
	}
	return db.keyRing
}

// KeyRing returns the DB's built-in *StoreKeyRing, initializing it if needed.
func (db *DB) KeyRing() *StoreKeyRing {
	if db == nil {
		return NewStoreKeyRing("k1", nil, CipherAES256GCM)
	}
	db.eloquentMu.RLock()
	kr := db.keyRing
	rawKey := db.encryptionKey
	db.eloquentMu.RUnlock()
	if kr != nil {
		return kr
	}
	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if db.keyRing == nil {
		db.keyRing = NewStoreKeyRing("k1", rawKey, CipherAES256GCM)
	}
	return db.keyRing
}

// SetCipherProvider binds an external FieldCipherProvider (such as a primitives/crypto.KeyRing adapter) to db.
func (db *DB) SetCipherProvider(provider FieldCipherProvider) {
	if db == nil {
		return
	}
	db.eloquentMu.Lock()
	db.cipherProvider = provider
	db.eloquentMu.Unlock()
}

// AddEncryptionKey registers a versioned encryption & blind-index key in db's KeyRing.
func (db *DB) AddEncryptionKey(keyID string, key []byte, alg ...string) error {
	if db == nil {
		return nil
	}
	return db.KeyRing().AddKey(keyID, key, alg...)
}

// RotateEncryptionKey adds newKeyID and promotes it to the active primary key on db's KeyRing
// while retaining all previous keys for transparent decryption and historical blind-index search.
func (db *DB) RotateEncryptionKey(newKeyID string, newKey []byte, alg ...string) error {
	if db == nil {
		return nil
	}
	db.eloquentMu.Lock()
	if len(newKey) > 0 {
		sum := deriveStoreAESKey(newKey)
		db.encryptionKey = sum
	}
	db.eloquentMu.Unlock()
	return db.KeyRing().RotateKey(newKeyID, newKey, alg...)
}

func columnAAD(tableName, colName string) []byte {
	if tableName == "" || colName == "" {
		return nil
	}
	return []byte(tableName + "." + colName)
}

func blindIndexScopeName(tableName, blindCol string) string {
	t := strings.TrimSpace(tableName)
	c := strings.TrimSpace(blindCol)
	if t == "" {
		return c
	}
	return t + "." + c
}

func (db *DB) encryptFieldValue(plaintext, tableName, colName, cipherAlg string) string {
	if plaintext == "" || strings.HasPrefix(plaintext, encryptedValuePrefix) || strings.HasPrefix(plaintext, "enc:v2:") {
		return plaintext
	}
	provider := db.activeCipherProvider()
	env, err := provider.EncryptField(cipherAlg, []byte(plaintext), columnAAD(tableName, colName))
	if err != nil {
		return encryptColumnString(plaintext, db)
	}
	return env
}

func (db *DB) decryptFieldValue(ciphertext, tableName, colName string) string {
	if !strings.HasPrefix(ciphertext, encryptedValuePrefix) && !strings.HasPrefix(ciphertext, "enc:v2:") {
		return ciphertext
	}
	provider := db.activeCipherProvider()
	plain, _, _, err := provider.DecryptField(ciphertext, columnAAD(tableName, colName))
	if err == nil {
		return string(plain)
	}
	return decryptColumnString(ciphertext, db)
}

// ComputeBlindIndex computes the active primary-key blind index token for (tableName, blindCol, plaintext).
func (db *DB) ComputeBlindIndex(tableName, blindCol, plaintext string) string {
	if plaintext == "" {
		return ""
	}
	return db.activeCipherProvider().ComputeBlindIndex(blindIndexScopeName(tableName, blindCol), plaintext)
}

// ComputeBlindIndexCandidates returns all candidate blind index tokens across active and historical keys in db's KeyRing.
func (db *DB) ComputeBlindIndexCandidates(tableName, blindCol, plaintext string) []string {
	if plaintext == "" {
		return nil
	}
	return db.activeCipherProvider().ComputeBlindIndexCandidates(blindIndexScopeName(tableName, blindCol), plaintext)
}

// RotateModelEncryption re-encrypts all encrypted columns and recomputes all blind_index columns
// for model T under the DB KeyRing's current primary key and algorithm.
func RotateModelEncryption[T any](ctx context.Context, db *DB) (KeyRotationReport, error) {
	if db == nil {
		return KeyRotationReport{}, ErrClosed
	}
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil || meta == nil {
		return KeyRotationReport{}, ErrSchemaViolation
	}
	return db.rotateTableWithMeta(ctx, meta.TableName, meta)
}

// RotateTableEncryption re-encrypts all encrypted columns and recomputes all blind_index columns
// for a registered table by name.
func (db *DB) RotateTableEncryption(ctx context.Context, tableName string) (KeyRotationReport, error) {
	if db == nil {
		return KeyRotationReport{}, ErrClosed
	}
	clean := strings.TrimSpace(tableName)
	meta := lookupTableMeta(clean)
	if meta == nil {
		return KeyRotationReport{}, fmt.Errorf("%w: no registered model metadata for table %q", ErrSchemaViolation, clean)
	}
	return db.rotateTableWithMeta(ctx, clean, meta)
}

func (db *DB) rotateTableWithMeta(ctx context.Context, tableName string, meta *modelMeta, filterTenant ...string) (KeyRotationReport, error) {
	provider := db.activeCipherProvider()
	targetTenant := ""
	if len(filterTenant) > 0 {
		targetTenant = strings.TrimSpace(filterTenant[0])
	}
	activeKeyID := provider.PrimaryKeyID()
	activeAlg := provider.PrimaryAlgorithmName()
	if targetTenant != "" {
		if tp, ok := provider.(TenantFieldCipherProvider); ok {
			activeKeyID = tp.TenantPrimaryKeyID(targetTenant)
			activeAlg = tp.TenantPrimaryAlgorithmName(targetTenant)
		}
	}
	report := KeyRotationReport{
		Table:           tableName,
		TenantID:        targetTenant,
		ActiveKeyID:     activeKeyID,
		ActiveAlgorithm: activeAlg,
		RotatedAt:       time.Now().UTC(),
	}

	var encFields []*fieldMeta
	for _, fm := range meta.Fields {
		if fm.Encrypted || fm.Cast == "encrypted" || fm.Cast == "encrypted_json" {
			encFields = append(encFields, fm)
		}
	}
	if len(encFields) == 0 {
		return report, nil
	}

	err := db.WithTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(tableName) {
			return nil
		}
		qb := tx.Query(tableName)
		if targetTenant != "" && meta.RLSField != nil {
			qb = qb.WhereEq(meta.RLSField.Column, targetTenant)
		}
		recs, err := qb.All()
		if err != nil {
			return err
		}
		report.RecordsScanned = len(recs)

		for _, rec := range recs {
			id := rec.String("id")
			if meta.PrimaryField != nil && meta.PrimaryField.Column != "" {
				id = rec.String(meta.PrimaryField.Column)
			}
			if id == "" {
				continue
			}

			rowTenant := targetTenant
			if meta.RLSField != nil {
				rt := strings.TrimSpace(rec.String(meta.RLSField.Column))
				if targetTenant != "" && rt != targetTenant {
					continue
				}
				rowTenant = rt
			}

			rowKeyID := activeKeyID
			if rowTenant != "" && targetTenant == "" {
				if tp, ok := provider.(TenantFieldCipherProvider); ok {
					rowKeyID = tp.TenantPrimaryKeyID(rowTenant)
				}
			}
			rowActivePrefix := blindIndexPrefix + rowKeyID + ":"

			patch := make(map[string]any)
			rowColsRotated := 0
			rowBidxUpdated := 0

			for _, fm := range encFields {
				rawVal := rec.String(fm.Column)
				if rawVal == "" {
					continue
				}
				var plain string
				if rowTenant != "" {
					plain = db.decryptFieldValueForTenant(rowTenant, rawVal, tableName, fm.Column)
				} else {
					plain = db.decryptFieldValue(rawVal, tableName, fm.Column)
				}
				targetAlg := fm.CipherAlg
				needsRot := false
				if rowTenant != "" {
					needsRot = db.needsFieldRotationForTenant(rowTenant, rawVal, targetAlg)
				} else {
					needsRot = provider.NeedsFieldRotation(rawVal, targetAlg)
				}
				if needsRot {
					var newEnv string
					var encErr error
					if rowTenant != "" {
						newEnv, encErr = db.encryptFieldValueForTenantErr(rowTenant, plain, tableName, fm.Column, targetAlg)
					} else {
						newEnv, encErr = provider.EncryptField(targetAlg, []byte(plain), columnAAD(tableName, fm.Column))
					}
					if encErr != nil {
						return encErr
					}
					patch[fm.Column] = newEnv
					rowColsRotated++
				}
				if fm.BlindIndexColumn != "" {
					curBidx := rec.String(fm.BlindIndexColumn)
					var newBidx string
					if rowTenant != "" {
						newBidx = db.ComputeBlindIndexForTenant(rowTenant, tableName, fm.BlindIndexColumn, plain)
					} else {
						newBidx = db.ComputeBlindIndex(tableName, fm.BlindIndexColumn, plain)
					}
					if newBidx != "" && (curBidx != newBidx || !strings.HasPrefix(curBidx, rowActivePrefix)) {
						patch[fm.BlindIndexColumn] = newBidx
						rowBidxUpdated++
					}
				}
			}

			if len(patch) > 0 {
				if _, uerr := tx.Update(tableName, id, patch); uerr != nil {
					return uerr
				}
				report.RecordsRotated++
				report.ColumnsRotated += rowColsRotated
				report.BlindIndexesUpdated += rowBidxUpdated
			}
		}
		return nil
	})
	return report, err
}
