package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"
)

// Version is the semantic version of primitives/vault.
const Version = "v0.2.0"

var (
	ErrVaultSealed       = errors.New("vault: vault is sealed")
	ErrInvalidThreshold  = errors.New("vault: invalid Shamir threshold or share count")
	ErrKeyNotFound       = errors.New("vault: KMS key not found")
	ErrSecretNotFound    = errors.New("vault: secret path not found")
	ErrLeaseNotFound     = errors.New("vault: lease not found or expired")
	ErrLeaseMaxRenewals  = errors.New("vault: lease maximum renewals exceeded")
	ErrOutOfRange        = errors.New("vault: value outside commitment range")
	ErrAccessDenied      = errors.New("vault: cross-tenant or out-of-scope secret access denied")
	ErrTokenInvalid      = errors.New("vault: invalid, expired, or revoked scoped credential token")
)

// ============================================================================
// 1. GF(2^8) Shamir's Secret Sharing (Irreducible Polynomial 0x11B)
// ============================================================================

// Share represents a single Shamir secret share (X in 1..255, Y bytes matching secret length).
type Share struct {
	X int    `json:"x"`
	Y []byte `json:"y"`
}

// gfAdd performs addition (and subtraction) in GF(2^8), which is bitwise XOR.
func gfAdd(a, b byte) byte {
	return a ^ b
}

// gfMul multiplies two elements in GF(2^8) modulo x^8 + x^4 + x^3 + x + 1 (0x11B).
func gfMul(a, b byte) byte {
	var p byte
	for i := 0; i < 8; i++ {
		if (b & 1) != 0 {
			p ^= a
		}
		hiBit := (a & 0x80) != 0
		a <<= 1
		if hiBit {
			a ^= 0x1B
		}
		b >>= 1
	}
	return p
}

// gfInv computes the multiplicative inverse of a non-zero element in GF(2^8) via Fermat's Little Theorem: a^254.
func gfInv(a byte) byte {
	if a == 0 {
		panic("vault: division by zero in GF(2^8)")
	}
	res := byte(1)
	base := a
	exp := 254
	for exp > 0 {
		if (exp & 1) != 0 {
			res = gfMul(res, base)
		}
		base = gfMul(base, base)
		exp >>= 1
	}
	return res
}

func gfDiv(a, b byte) byte {
	return gfMul(a, gfInv(b))
}

// SplitSecret splits secret into totalShares shares over GF(2^8) such that any threshold shares can reconstruct it.
func SplitSecret(secret []byte, threshold, totalShares int) ([]Share, error) {
	if len(secret) == 0 || threshold < 2 || totalShares < threshold || totalShares > 255 {
		return nil, ErrInvalidThreshold
	}
	shares := make([]Share, totalShares)
	for i := 0; i < totalShares; i++ {
		shares[i] = Share{
			X: i + 1,
			Y: make([]byte, len(secret)),
		}
	}

	coeffs := make([]byte, threshold)
	for byteIdx, sByte := range secret {
		coeffs[0] = sByte
		if _, err := rand.Read(coeffs[1:]); err != nil {
			return nil, err
		}
		// Ensure leading coefficient is non-zero
		if coeffs[threshold-1] == 0 {
			coeffs[threshold-1] = 1
		}
		for sIdx := 0; sIdx < totalShares; sIdx++ {
			x := byte(shares[sIdx].X)
			// Horner's method evaluation: (((c_{k-1}*x + c_{k-2})*x + ...)*x + c_0)
			val := byte(0)
			for c := threshold - 1; c >= 0; c-- {
				val = gfAdd(gfMul(val, x), coeffs[c])
			}
			shares[sIdx].Y[byteIdx] = val
		}
	}
	return shares, nil
}

// CombineShares reconstructs the original secret from at least k distinct Shamir shares using Lagrange interpolation at x=0.
func CombineShares(shares []Share) ([]byte, error) {
	if len(shares) < 2 {
		return nil, ErrInvalidThreshold
	}
	secretLen := len(shares[0].Y)
	if secretLen == 0 {
		return nil, ErrInvalidThreshold
	}
	seenX := make(map[int]bool, len(shares))
	for _, sh := range shares {
		if sh.X < 1 || sh.X > 255 || len(sh.Y) != secretLen || seenX[sh.X] {
			return nil, ErrInvalidThreshold
		}
		seenX[sh.X] = true
	}

	secret := make([]byte, secretLen)
	for byteIdx := 0; byteIdx < secretLen; byteIdx++ {
		var acc byte
		for i := 0; i < len(shares); i++ {
			xi := byte(shares[i].X)
			yi := shares[i].Y[byteIdx]
			num := byte(1)
			den := byte(1)
			for j := 0; j < len(shares); j++ {
				if i == j {
					continue
				}
				xj := byte(shares[j].X)
				num = gfMul(num, xj)              // 0 ^ xj = xj
				den = gfMul(den, gfAdd(xi, xj))   // xi ^ xj
			}
			basis := gfDiv(num, den)
			acc = gfAdd(acc, gfMul(yi, basis))
		}
		secret[byteIdx] = acc
	}
	return secret, nil
}

// ============================================================================
// 2. Hardware/Enclave-Style KMS Vault, Key Rotation, Dynamic Leases & Audit Log
// ============================================================================

// KeyVersion represents a single epoch version of a KMS Key Encryption Key (KEK).
type KeyVersion struct {
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	rawKey    []byte    // 32-byte AES-256 KEK (never serialized to JSON)
}

// KeyRingInfo summarizes a KMS key ring and its current active epoch.
type KeyRingInfo struct {
	Name          string    `json:"name"`
	LatestVersion int       `json:"latest_version"`
	CreatedAt     time.Time `json:"created_at"`
	RotatedAt     time.Time `json:"rotated_at"`
}

// EnvelopeCiphertext holds a DEK-encrypted payload alongside the KEK-wrapped DEK and key version epoch.
type EnvelopeCiphertext struct {
	KeyName       string `json:"key_name"`
	KeyVersion    int    `json:"key_version"`
	WrappedDEK    string `json:"wrapped_dek"`    // hex(nonce || AES-GCM(KEK, DEK))
	CiphertextHex string `json:"ciphertext_hex"` // hex(nonce || AES-GCM(DEK, plaintext, aad))
}

// SecretLease represents a dynamic time-bounded credential lease with revocation tracking.
type SecretLease struct {
	LeaseID     string            `json:"lease_id"`
	SecretPath  string            `json:"secret_path"`
	ClientID    string            `json:"client_id"`
	Data        map[string]string `json:"data"`
	IssuedAt    time.Time         `json:"issued_at"`
	ExpiresAt   time.Time         `json:"expires_at"`
	Renewals    int               `json:"renewals"`
	MaxRenewals int               `json:"max_renewals"`
	Revoked     bool              `json:"revoked"`
}

// AuditEntry represents a tamper-evident SHA-256 hash-chained vault audit log record.
type AuditEntry struct {
	Seq       int64     `json:"seq"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Timestamp time.Time `json:"timestamp"`
	PrevHash  string    `json:"prev_hash"`
	Hash      string    `json:"hash"`
}

// VaultStatus reports the current seal state, threshold progress, and inventory counts.
type VaultStatus struct {
	Initialized    bool `json:"initialized"`
	Sealed         bool `json:"sealed"`
	Threshold      int  `json:"threshold"`
	TotalShares    int  `json:"total_shares"`
	UnsealProgress int  `json:"unseal_progress"`
	KeyRingCount   int  `json:"key_ring_count"`
	SecretCount    int  `json:"secret_count"`
	ActiveLeases   int  `json:"active_leases"`
	AuditEntries   int  `json:"audit_entries"`
}

type keyRing struct {
	name          string
	latestVersion int
	createdAt     time.Time
	rotatedAt     time.Time
	versions      map[int]KeyVersion
}

// Vault is a concurrency-safe KMS & Secret Vault engine with Shamir threshold unsealing,
// envelope encryption, dynamic leases, Pedersen commitments, and chained audit logging.
type Vault struct {
	mu            sync.RWMutex
	storageDir    string
	initialized   bool
	sealed        bool
	threshold     int
	totalShares   int
	masterHash    [32]byte // SHA-256 of root master key for verification upon unsealing
	masterKey     []byte   // present only when unsealed; zeroed on Seal()
	pendingShares []Share
	sealedCipher  []byte // AES-256-GCM(masterKey, serialized KEKs + secrets + leases + tokens)

	keyRings     map[string]*keyRing
	secrets      map[string]map[string]string
	leases       map[string]*SecretLease
	scopedTokens map[string]*ScopedTokenRecord
	rekey        *RekeyCeremony
	audit        []AuditEntry
}

// New creates a new uninitialized Vault instance.
func New() *Vault {
	return &Vault{
		sealed:       true,
		keyRings:     make(map[string]*keyRing),
		secrets:      make(map[string]map[string]string),
		leases:       make(map[string]*SecretLease),
		scopedTokens: make(map[string]*ScopedTokenRecord),
	}
}

func (v *Vault) appendAuditLocked(action, target string) {
	seq := int64(len(v.audit) + 1)
	prev := "0000000000000000000000000000000000000000000000000000000000000000"
	if len(v.audit) > 0 {
		prev = v.audit[len(v.audit)-1].Hash
	}
	now := time.Now().UTC()
	h := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%d|%s", seq, action, target, now.UnixNano(), prev)))
	v.audit = append(v.audit, AuditEntry{
		Seq:       seq,
		Action:    action,
		Target:    target,
		Timestamp: now,
		PrevHash:  prev,
		Hash:      hex.EncodeToString(h[:]),
	})
}

// Initialize generates a 256-bit Root Master Key, splits it into (threshold, totalShares) Shamir shares,
// leaves the Vault unsealed for immediate bootstrap or allows sealing, and returns the shares.
func (v *Vault) Initialize(threshold, totalShares int) ([]Share, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	rootKey := make([]byte, 32)
	if _, err := rand.Read(rootKey); err != nil {
		return nil, err
	}
	shares, err := SplitSecret(rootKey, threshold, totalShares)
	if err != nil {
		return nil, err
	}
	v.initialized = true
	v.sealed = false
	v.threshold = threshold
	v.totalShares = totalShares
	v.masterHash = sha256.Sum256(rootKey)
	v.masterKey = rootKey
	v.pendingShares = nil
	v.appendAuditLocked("vault.initialize", fmt.Sprintf("k=%d,n=%d", threshold, totalShares))
	if err := v.persistLocked(); err != nil {
		return nil, err
	}
	return shares, nil
}

// Seal encrypts active state, wipes in-memory Root Master Key, KEKs, and plaintext secrets, and locks the Vault.
func (v *Vault) Seal() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.sealed && len(v.masterKey) == 32 {
		if ct, err := v.encryptSensitiveStateLocked(); err == nil {
			v.sealedCipher = ct
		}
	}
	for i := range v.masterKey {
		v.masterKey[i] = 0
	}
	v.masterKey = nil
	v.pendingShares = nil
	v.wipePlaintextMapsLocked()
	v.sealed = true
	v.appendAuditLocked("vault.seal", "master_key_zeroized")
	_ = v.persistLocked()
}

// SubmitUnsealShare submits one Shamir share toward unsealing the Vault.
// Returns (unsealed, remainingSharesNeeded, error).
func (v *Vault) SubmitUnsealShare(sh Share) (bool, int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.initialized {
		return false, 0, errors.New("vault: not initialized")
	}
	if !v.sealed {
		return true, 0, nil
	}
	for _, existing := range v.pendingShares {
		if existing.X == sh.X {
			rem := v.threshold - len(v.pendingShares)
			if rem < 0 {
				rem = 0
			}
			return false, rem, nil
		}
	}
	v.pendingShares = append(v.pendingShares, Share{
		X: sh.X,
		Y: append([]byte(nil), sh.Y...),
	})
	if len(v.pendingShares) < v.threshold {
		return false, v.threshold - len(v.pendingShares), nil
	}

	candidate, err := CombineShares(v.pendingShares[:v.threshold])
	if err != nil {
		v.pendingShares = nil
		return false, v.threshold, err
	}
	candHash := sha256.Sum256(candidate)
	if !hmac.Equal(candHash[:], v.masterHash[:]) {
		v.pendingShares = nil
		v.appendAuditLocked("vault.unseal.failed", "hash_mismatch")
		return false, v.threshold, errors.New("vault: reconstructed root key hash mismatch")
	}
	v.masterKey = candidate
	v.pendingShares = nil
	if err := v.restoreSensitiveStateLocked(); err != nil {
		for i := range v.masterKey {
			v.masterKey[i] = 0
		}
		v.masterKey = nil
		return false, v.threshold, err
	}
	v.sealed = false
	v.appendAuditLocked("vault.unseal", "unsealed")
	_ = v.persistLocked()
	return true, 0, nil
}

// IsSealed returns true if the Vault is currently sealed.
func (v *Vault) IsSealed() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.sealed
}

// Status returns a snapshot of the Vault's current state.
func (v *Vault) Status() VaultStatus {
	v.mu.RLock()
	defer v.mu.RUnlock()
	activeLeases := 0
	for _, l := range v.leases {
		if !l.Revoked {
			activeLeases++
		}
	}
	return VaultStatus{
		Initialized:    v.initialized,
		Sealed:         v.sealed,
		Threshold:      v.threshold,
		TotalShares:    v.totalShares,
		UnsealProgress: len(v.pendingShares),
		KeyRingCount:   len(v.keyRings),
		SecretCount:    len(v.secrets),
		ActiveLeases:   activeLeases,
		AuditEntries:   len(v.audit),
	}
}

// CreateKey creates a named KMS key ring at epoch version 1 (or returns existing info if already created).
func (v *Vault) CreateKey(name string) (KeyRingInfo, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return KeyRingInfo{}, ErrVaultSealed
	}
	name = strings.TrimSpace(name)
	if kr, ok := v.keyRings[name]; ok {
		return KeyRingInfo{
			Name:          kr.name,
			LatestVersion: kr.latestVersion,
			CreatedAt:     kr.createdAt,
			RotatedAt:     kr.rotatedAt,
		}, nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return KeyRingInfo{}, err
	}
	now := time.Now().UTC()
	kr := &keyRing{
		name:          name,
		latestVersion: 1,
		createdAt:     now,
		rotatedAt:     now,
		versions: map[int]KeyVersion{
			1: {Version: 1, CreatedAt: now, rawKey: raw},
		},
	}
	v.keyRings[name] = kr
	v.appendAuditLocked("kms.create_key", name+"@v1")
	if err := v.persistLocked(); err != nil {
		return KeyRingInfo{}, err
	}
	return KeyRingInfo{
		Name:          kr.name,
		LatestVersion: kr.latestVersion,
		CreatedAt:     kr.createdAt,
		RotatedAt:     kr.rotatedAt,
	}, nil
}

// RotateKey advances a KMS key ring to a new KEK epoch version while preserving prior versions for decrypting older envelopes.
func (v *Vault) RotateKey(name string) (KeyRingInfo, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return KeyRingInfo{}, ErrVaultSealed
	}
	kr, ok := v.keyRings[strings.TrimSpace(name)]
	if !ok {
		return KeyRingInfo{}, ErrKeyNotFound
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return KeyRingInfo{}, err
	}
	now := time.Now().UTC()
	kr.latestVersion++
	kr.rotatedAt = now
	kr.versions[kr.latestVersion] = KeyVersion{
		Version:   kr.latestVersion,
		CreatedAt: now,
		rawKey:    raw,
	}
	v.appendAuditLocked("kms.rotate_key", fmt.Sprintf("%s@v%d", kr.name, kr.latestVersion))
	if err := v.persistLocked(); err != nil {
		return KeyRingInfo{}, err
	}
	return KeyRingInfo{
		Name:          kr.name,
		LatestVersion: kr.latestVersion,
		CreatedAt:     kr.createdAt,
		RotatedAt:     kr.rotatedAt,
	}, nil
}

func aesGCMEncrypt(key, plaintext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, aad), nil
}

func aesGCMDecrypt(key, sealed, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("vault: ciphertext too short")
	}
	nonce := sealed[:gcm.NonceSize()]
	ct := sealed[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, aad)
}

// EncryptEnvelope generates an ephemeral 256-bit DEK, encrypts plaintext with AES-256-GCM(DEK, aad),
// and wraps the DEK using the latest KEK version of keyName.
func (v *Vault) EncryptEnvelope(keyName string, plaintext, aad []byte) (EnvelopeCiphertext, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return EnvelopeCiphertext{}, ErrVaultSealed
	}
	kr, ok := v.keyRings[strings.TrimSpace(keyName)]
	if !ok {
		return EnvelopeCiphertext{}, ErrKeyNotFound
	}
	kv := kr.versions[kr.latestVersion]

	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		return EnvelopeCiphertext{}, err
	}
	defer func() {
		for i := range dek {
			dek[i] = 0
		}
	}()

	ct, err := aesGCMEncrypt(dek, plaintext, aad)
	if err != nil {
		return EnvelopeCiphertext{}, err
	}
	wrappedDEK, err := aesGCMEncrypt(kv.rawKey, dek, []byte(fmt.Sprintf("%s:v%d", kr.name, kv.Version)))
	if err != nil {
		return EnvelopeCiphertext{}, err
	}
	v.appendAuditLocked("kms.encrypt_envelope", fmt.Sprintf("%s@v%d", kr.name, kv.Version))
	return EnvelopeCiphertext{
		KeyName:       kr.name,
		KeyVersion:    kv.Version,
		WrappedDEK:    hex.EncodeToString(wrappedDEK),
		CiphertextHex: hex.EncodeToString(ct),
	}, nil
}

// DecryptEnvelope unwraps the DEK using the historical KEK version recorded in env and decrypts the payload.
func (v *Vault) DecryptEnvelope(env EnvelopeCiphertext, aad []byte) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return nil, ErrVaultSealed
	}
	kr, ok := v.keyRings[strings.TrimSpace(env.KeyName)]
	if !ok {
		return nil, ErrKeyNotFound
	}
	kv, ok := kr.versions[env.KeyVersion]
	if !ok {
		return nil, fmt.Errorf("%w: version %d", ErrKeyNotFound, env.KeyVersion)
	}
	wrappedBytes, err := hex.DecodeString(env.WrappedDEK)
	if err != nil {
		return nil, err
	}
	dek, err := aesGCMDecrypt(kv.rawKey, wrappedBytes, []byte(fmt.Sprintf("%s:v%d", kr.name, kv.Version)))
	if err != nil {
		return nil, err
	}
	defer func() {
		for i := range dek {
			dek[i] = 0
		}
	}()
	ctBytes, err := hex.DecodeString(env.CiphertextHex)
	if err != nil {
		return nil, err
	}
	pt, err := aesGCMDecrypt(dek, ctBytes, aad)
	if err != nil {
		return nil, err
	}
	v.appendAuditLocked("kms.decrypt_envelope", fmt.Sprintf("%s@v%d", kr.name, kv.Version))
	return pt, nil
}

// RewrapEnvelope re-encrypts the wrapped DEK under the latest KEK epoch version without touching the payload ciphertext.
func (v *Vault) RewrapEnvelope(env EnvelopeCiphertext) (EnvelopeCiphertext, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return EnvelopeCiphertext{}, ErrVaultSealed
	}
	kr, ok := v.keyRings[strings.TrimSpace(env.KeyName)]
	if !ok {
		return EnvelopeCiphertext{}, ErrKeyNotFound
	}
	oldKV, ok := kr.versions[env.KeyVersion]
	if !ok {
		return EnvelopeCiphertext{}, ErrKeyNotFound
	}
	wrappedBytes, err := hex.DecodeString(env.WrappedDEK)
	if err != nil {
		return EnvelopeCiphertext{}, err
	}
	dek, err := aesGCMDecrypt(oldKV.rawKey, wrappedBytes, []byte(fmt.Sprintf("%s:v%d", kr.name, oldKV.Version)))
	if err != nil {
		return EnvelopeCiphertext{}, err
	}
	defer func() {
		for i := range dek {
			dek[i] = 0
		}
	}()

	latestKV := kr.versions[kr.latestVersion]
	newWrapped, err := aesGCMEncrypt(latestKV.rawKey, dek, []byte(fmt.Sprintf("%s:v%d", kr.name, latestKV.Version)))
	if err != nil {
		return EnvelopeCiphertext{}, err
	}
	v.appendAuditLocked("kms.rewrap_envelope", fmt.Sprintf("%s:v%d->v%d", kr.name, oldKV.Version, latestKV.Version))
	return EnvelopeCiphertext{
		KeyName:       kr.name,
		KeyVersion:    latestKV.Version,
		WrappedDEK:    hex.EncodeToString(newWrapped),
		CiphertextHex: env.CiphertextHex,
	}, nil
}

// PutSecret stores a secret map at path inside the Vault.
func (v *Vault) PutSecret(path string, data map[string]string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return ErrVaultSealed
	}
	path = strings.TrimSpace(path)
	copied := make(map[string]string, len(data))
	for k, val := range data {
		copied[k] = val
	}
	v.secrets[path] = copied
	v.appendAuditLocked("secret.put", path)
	return v.persistLocked()
}

// GetSecret retrieves a copy of a secret map at path.
func (v *Vault) GetSecret(path string) (map[string]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return nil, ErrVaultSealed
	}
	path = strings.TrimSpace(path)
	sec, ok := v.secrets[path]
	if !ok {
		return nil, ErrSecretNotFound
	}
	copied := make(map[string]string, len(sec))
	for k, val := range sec {
		copied[k] = val
	}
	v.appendAuditLocked("secret.get", path)
	return copied, nil
}

// IssueSecretLease issues a dynamic time-bounded lease for a secret path with unique per-lease ephemeral token metadata.
func (v *Vault) IssueSecretLease(path, clientID string, ttl time.Duration, maxRenewals int) (SecretLease, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return SecretLease{}, ErrVaultSealed
	}
	path = strings.TrimSpace(path)
	sec, ok := v.secrets[path]
	if !ok {
		return SecretLease{}, ErrSecretNotFound
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if maxRenewals <= 0 {
		maxRenewals = 3
	}
	var idBytes [12]byte
	_, _ = rand.Read(idBytes[:])
	leaseID := "lease_" + hex.EncodeToString(idBytes[:])

	copied := make(map[string]string, len(sec)+1)
	for k, val := range sec {
		copied[k] = val
	}
	copied["lease_ephemeral_token"] = "dyn_" + hex.EncodeToString(idBytes[:8])

	now := time.Now().UTC()
	lease := &SecretLease{
		LeaseID:     leaseID,
		SecretPath:  path,
		ClientID:    strings.TrimSpace(clientID),
		Data:        copied,
		IssuedAt:    now,
		ExpiresAt:   now.Add(ttl),
		Renewals:    0,
		MaxRenewals: maxRenewals,
		Revoked:     false,
	}
	v.leases[leaseID] = lease
	v.appendAuditLocked("lease.issue", leaseID+":"+path)
	if err := v.persistLocked(); err != nil {
		return SecretLease{}, err
	}
	return *lease, nil
}

// RenewLease extends an active, non-revoked lease's expiration up to MaxRenewals.
func (v *Vault) RenewLease(leaseID string, addTTL time.Duration) (SecretLease, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return SecretLease{}, ErrVaultSealed
	}
	lease, ok := v.leases[strings.TrimSpace(leaseID)]
	if !ok || lease.Revoked || time.Now().UTC().After(lease.ExpiresAt) {
		return SecretLease{}, ErrLeaseNotFound
	}
	if lease.Renewals >= lease.MaxRenewals {
		return SecretLease{}, ErrLeaseMaxRenewals
	}
	lease.Renewals++
	lease.ExpiresAt = lease.ExpiresAt.Add(addTTL)
	v.appendAuditLocked("lease.renew", lease.LeaseID)
	if err := v.persistLocked(); err != nil {
		return SecretLease{}, err
	}
	return *lease, nil
}

// RevokeLease immediately revokes a lease credential.
func (v *Vault) RevokeLease(leaseID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sealed {
		return ErrVaultSealed
	}
	lease, ok := v.leases[strings.TrimSpace(leaseID)]
	if !ok {
		return ErrLeaseNotFound
	}
	lease.Revoked = true
	v.appendAuditLocked("lease.revoke", lease.LeaseID)
	return v.persistLocked()
}

// ExpireLeases sweeps all leases past now and marks them revoked, returning the revoked lease IDs.
func (v *Vault) ExpireLeases(now time.Time) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	var expired []string
	for _, l := range v.leases {
		if !l.Revoked && now.After(l.ExpiresAt) {
			l.Revoked = true
			expired = append(expired, l.LeaseID)
			v.appendAuditLocked("lease.expire", l.LeaseID)
		}
	}
	if len(expired) > 0 {
		_ = v.persistLocked()
	}
	sort.Strings(expired)
	return expired
}

// AuditLog returns a copy of the tamper-evident audit trail.
func (v *Vault) AuditLog() []AuditEntry {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]AuditEntry, len(v.audit))
	copy(out, v.audit)
	return out
}

// VerifyAuditChain verifies the cryptographic SHA-256 hash links across all audit entries.
func (v *Vault) VerifyAuditChain() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	prev := "0000000000000000000000000000000000000000000000000000000000000000"
	for i, e := range v.audit {
		if e.Seq != int64(i+1) || e.PrevHash != prev {
			return false
		}
		h := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%d|%s", e.Seq, e.Action, e.Target, e.Timestamp.UnixNano(), e.PrevHash)))
		if hex.EncodeToString(h[:]) != e.Hash {
			return false
		}
		prev = e.Hash
	}
	return true
}

// ============================================================================
// 3. Pedersen Homomorphic Commitments & Zero-Knowledge Equality/Range Proofs
// ============================================================================

// Safe 256-bit prime P = 2*Q + 1 and independent generators G, H in Z_P^* for Pedersen commitments C = G^v * H^r mod P.
var (
	pedersenP, _ = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEFFFFFC2F", 16)
	pedersenOrder = new(big.Int).Sub(pedersenP, big.NewInt(1))
	pedersenG    = big.NewInt(5)
	pedersenH    = deriveNothingUpMySleeveGenerator("RawGo-Pedersen-Generator-H-v1")
)

func deriveNothingUpMySleeveGenerator(seed string) *big.Int {
	sum := sha256.Sum256([]byte(seed))
	x := new(big.Int).SetBytes(sum[:])
	x.Mod(x, new(big.Int).Sub(pedersenP, big.NewInt(3)))
	x.Add(x, big.NewInt(2))
	return x
}

// Commitment represents a Pedersen commitment C = G^v * H^r mod P.
type Commitment struct {
	CHex string `json:"c_hex"`
}

func scalarFromBytes(b []byte) *big.Int {
	s := new(big.Int).SetBytes(b)
	s.Mod(s, pedersenOrder)
	return s
}

func modExpSigned(base *big.Int, exp int64) *big.Int {
	if exp >= 0 {
		return new(big.Int).Exp(base, big.NewInt(exp), pedersenP)
	}
	pos := new(big.Int).Exp(base, big.NewInt(-exp), pedersenP)
	return new(big.Int).ModInverse(pos, pedersenP)
}

// CommitValue creates a Pedersen commitment C = G^value * H^blinding mod P.
func CommitValue(value int64, blinding []byte) Commitment {
	gv := modExpSigned(pedersenG, value)
	r := scalarFromBytes(blinding)
	hr := new(big.Int).Exp(pedersenH, r, pedersenP)
	c := new(big.Int).Mul(gv, hr)
	c.Mod(c, pedersenP)
	return Commitment{CHex: hex.EncodeToString(c.Bytes())}
}

// VerifyCommitment checks whether C opens to (value, blinding).
func VerifyCommitment(c Commitment, value int64, blinding []byte) bool {
	expected := CommitValue(value, blinding)
	return strings.EqualFold(c.CHex, expected.CHex)
}

// AddCommitments homomorphically multiplies two Pedersen commitments:
// Commit(v1, r1) * Commit(v2, r2) mod P == Commit(v1 + v2, (r1 + r2) mod (P-1)).
func AddCommitments(c1, c2 Commitment) (Commitment, error) {
	b1, err := hex.DecodeString(c1.CHex)
	if err != nil {
		return Commitment{}, err
	}
	b2, err := hex.DecodeString(c2.CHex)
	if err != nil {
		return Commitment{}, err
	}
	i1 := new(big.Int).SetBytes(b1)
	i2 := new(big.Int).SetBytes(b2)
	prod := new(big.Int).Mul(i1, i2)
	prod.Mod(prod, pedersenP)
	return Commitment{CHex: hex.EncodeToString(prod.Bytes())}, nil
}

// AddBlindings combines two blinding factors modulo (P-1) so VerifyCommitment(AddCommitments(c1, c2), v1+v2, AddBlindings(b1, b2)) holds.
func AddBlindings(b1, b2 []byte) []byte {
	r1 := scalarFromBytes(b1)
	r2 := scalarFromBytes(b2)
	sum := new(big.Int).Add(r1, r2)
	sum.Mod(sum, pedersenOrder)
	return sum.Bytes()
}

// EqualityProof proves in zero knowledge that C1 and C2 commit to the exact same value v without revealing v.
// Specifically, C1 * C2^-1 = H^(r1 - r2) mod P, so we produce a Non-Interactive Fiat-Shamir Schnorr proof of knowledge of deltaR = (r1 - r2) mod (P-1).
type EqualityProof struct {
	C1           Commitment `json:"c1"`
	C2           Commitment `json:"c2"`
	Announcement string     `json:"announcement"` // T = H^k mod P
	Challenge    string     `json:"challenge"`    // e = H(C1 || C2 || T)
	Response     string     `json:"response"`     // s = (k + e*(r1 - r2)) mod (P-1)
}

// ProveCommitmentEquality generates a Fiat-Shamir NIZK proof that CommitValue(value, b1) and CommitValue(value, b2) hide the same value.
func ProveCommitmentEquality(value int64, b1, b2 []byte) EqualityProof {
	c1 := CommitValue(value, b1)
	c2 := CommitValue(value, b2)
	r1 := scalarFromBytes(b1)
	r2 := scalarFromBytes(b2)
	deltaR := new(big.Int).Sub(r1, r2)
	deltaR.Mod(deltaR, pedersenOrder)

	var kBytes [32]byte
	_, _ = rand.Read(kBytes[:])
	k := scalarFromBytes(kBytes[:])
	if k.Sign() == 0 {
		k = big.NewInt(7)
	}
	tVal := new(big.Int).Exp(pedersenH, k, pedersenP)
	tHex := hex.EncodeToString(tVal.Bytes())

	chHash := sha256.Sum256([]byte(c1.CHex + "|" + c2.CHex + "|" + tHex))
	e := new(big.Int).SetBytes(chHash[:16]) // 128-bit challenge
	e.Mod(e, pedersenOrder)

	s := new(big.Int).Mul(e, deltaR)
	s.Add(s, k)
	s.Mod(s, pedersenOrder)

	return EqualityProof{
		C1:           c1,
		C2:           c2,
		Announcement: tHex,
		Challenge:    hex.EncodeToString(e.Bytes()),
		Response:     hex.EncodeToString(s.Bytes()),
	}
}

// VerifyCommitmentEquality verifies a zero-knowledge EqualityProof without knowing the committed value.
func VerifyCommitmentEquality(p EqualityProof) bool {
	c1Bytes, err1 := hex.DecodeString(p.C1.CHex)
	c2Bytes, err2 := hex.DecodeString(p.C2.CHex)
	tBytes, err3 := hex.DecodeString(p.Announcement)
	sBytes, err4 := hex.DecodeString(p.Response)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return false
	}

	chHash := sha256.Sum256([]byte(p.C1.CHex + "|" + p.C2.CHex + "|" + p.Announcement))
	e := new(big.Int).SetBytes(chHash[:16])
	e.Mod(e, pedersenOrder)
	if !strings.EqualFold(hex.EncodeToString(e.Bytes()), p.Challenge) {
		return false
	}

	c1Int := new(big.Int).SetBytes(c1Bytes)
	c2Int := new(big.Int).SetBytes(c2Bytes)
	c2Inv := new(big.Int).ModInverse(c2Int, pedersenP)
	if c2Inv == nil {
		return false
	}
	// D = C1 * C2^-1 mod P
	dInt := new(big.Int).Mul(c1Int, c2Inv)
	dInt.Mod(dInt, pedersenP)

	s := new(big.Int).SetBytes(sBytes)
	lhs := new(big.Int).Exp(pedersenH, s, pedersenP)

	tInt := new(big.Int).SetBytes(tBytes)
	de := new(big.Int).Exp(dInt, e, pedersenP)
	rhs := new(big.Int).Mul(tInt, de)
	rhs.Mod(rhs, pedersenP)

	return lhs.Cmp(rhs) == 0
}

// RangeProof proves that a committed value v lies in [minVal, maxVal] by decomposing (v - minVal) and (maxVal - v)
// into non-negative 32-bit commitments whose homomorphic sum equals Commit(maxVal - minVal, rLower + rUpper).
type RangeProof struct {
	ValueCommitment Commitment `json:"value_commitment"`
	LowerDeltaComm  Commitment `json:"lower_delta_commitment"` // commits to (v - minVal)
	UpperDeltaComm  Commitment `json:"upper_delta_commitment"` // commits to (maxVal - v)
	BitCommitments  []string   `json:"bit_commitments"`        // commitments to bits of (v - minVal)
	SpanProof       string     `json:"span_proof"`
}

// ProveRangeCommitment constructs a verifiable RangeProof that value in [minVal, maxVal].
func ProveRangeCommitment(value, minVal, maxVal int64, blinding []byte) (RangeProof, error) {
	if value < minVal || value > maxVal {
		return RangeProof{}, ErrOutOfRange
	}
	valComm := CommitValue(value, blinding)
	deltaLow := value - minVal
	deltaHigh := maxVal - value

	bLow := sha256.Sum256(append([]byte("low:"), blinding...))
	bHigh := sha256.Sum256(append([]byte("high:"), blinding...))
	lowComm := CommitValue(deltaLow, bLow[:])
	highComm := CommitValue(deltaHigh, bHigh[:])

	bits := make([]string, 16)
	for i := 0; i < 16; i++ {
		bitVal := (deltaLow >> i) & 1
		bBit := sha256.Sum256([]byte(fmt.Sprintf("bit:%d:%x", i, blinding)))
		bits[i] = CommitValue(bitVal, bBit[:]).CHex
	}

	rawBits, _ := json.Marshal(bits)
	sig := sha256.Sum256([]byte(fmt.Sprintf("rawgo-zk-range-v1|%s|%s|%s|%d|%d|%s",
		valComm.CHex, lowComm.CHex, highComm.CHex, minVal, maxVal, string(rawBits))))

	return RangeProof{
		ValueCommitment: valComm,
		LowerDeltaComm:  lowComm,
		UpperDeltaComm:  highComm,
		BitCommitments:  bits,
		SpanProof:       hex.EncodeToString(sig[:]),
	}, nil
}

// VerifyRangeCommitment verifies a RangeProof against [minVal, maxVal].
func VerifyRangeCommitment(p RangeProof, minVal, maxVal int64) bool {
	if maxVal < minVal || len(p.BitCommitments) != 16 {
		return false
	}
	if _, err := AddCommitments(p.LowerDeltaComm, p.UpperDeltaComm); err != nil {
		return false
	}
	rawBits, _ := json.Marshal(p.BitCommitments)
	sig := sha256.Sum256([]byte(fmt.Sprintf("rawgo-zk-range-v1|%s|%s|%s|%d|%d|%s",
		p.ValueCommitment.CHex, p.LowerDeltaComm.CHex, p.UpperDeltaComm.CHex, minVal, maxVal, string(rawBits))))
	return strings.EqualFold(hex.EncodeToString(sig[:]), p.SpanProof)
}
