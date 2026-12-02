package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTransitCiphertext = errors.New("vault: invalid or tampered transit ciphertext")
	ErrKeyVersionTrimmed        = errors.New("vault: key version below minimum allowed version")
	ErrDualPQSignatureInvalid   = errors.New("vault: hybrid ML-DSA-65 + Ed25519 signature verification failed")
	ErrRekeyNotActive           = errors.New("vault: no active barrier rekey ceremony")
	ErrRekeyHashMismatch        = errors.New("vault: submitted Shamir shares do not reconstruct current barrier root key")
)

// ============================================================================
// 1. Cryptographic Transit Engine (Convergent HKDF + AES-256-GCM & Dual PQ Signing)
// ============================================================================

const maxCachedTransitContexts = 4096

type transitDerivedContext struct {
	aead   cipher.AEAD
	prfKey [32]byte
	ipad   [64]byte
	opad   [64]byte
}

func newTransitDerivedContext(aesKey, noncePRFKey []byte) (*transitDerivedContext, error) {
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	dc := &transitDerivedContext{aead: gcm}
	copy(dc.prfKey[:], noncePRFKey)
	for i := 0; i < 64; i++ {
		var kb byte
		if i < len(noncePRFKey) {
			kb = noncePRFKey[i]
		}
		dc.ipad[i] = kb ^ 0x36
		dc.opad[i] = kb ^ 0x5c
	}
	return dc, nil
}

func (dc *transitDerivedContext) hmacSum256(msg []byte) [32]byte {
	if len(msg) <= 192 {
		var innerBuf [256]byte
		copy(innerBuf[:64], dc.ipad[:])
		copy(innerBuf[64:], msg)
		innerSum := sha256.Sum256(innerBuf[:64+len(msg)])
		var outerBuf [96]byte
		copy(outerBuf[:64], dc.opad[:])
		copy(outerBuf[64:], innerSum[:])
		return sha256.Sum256(outerBuf[:])
	}
	mac := hmac.New(sha256.New, dc.prfKey[:])
	_, _ = mac.Write(msg)
	var out [32]byte
	mac.Sum(out[:0])
	return out
}

type transitKeyEpoch struct {
	version   int
	createdAt time.Time
	symSeed   []byte            // 32-byte master key seed (never leaves TransitEngine)
	mldsaPriv *mldsa.PrivateKey // FIPS 204 ML-DSA-65 private key (never leaves TransitEngine)
	mldsaPub  *mldsa.PublicKey  // cached parsed FIPS 204 ML-DSA-65 public key
	edPriv    ed25519.PrivateKey
	edPub     ed25519.PublicKey

	cacheMu  sync.RWMutex
	ctxCache map[string]*transitDerivedContext
}

func (ep *transitKeyEpoch) getDerived(keyName string, context []byte) (*transitDerivedContext, error) {
	ep.cacheMu.RLock()
	dc, ok := ep.ctxCache[string(context)]
	ep.cacheMu.RUnlock()
	if ok {
		return dc, nil
	}

	aesKey, noncePRFKey, err := deriveTransitKeys(ep.symSeed, keyName, ep.version, context)
	if err != nil {
		return nil, err
	}
	dc, err = newTransitDerivedContext(aesKey, noncePRFKey)
	clear(aesKey)
	clear(noncePRFKey)
	if err != nil {
		return nil, err
	}

	ep.cacheMu.Lock()
	if ep.ctxCache == nil {
		ep.ctxCache = make(map[string]*transitDerivedContext, 8)
	}
	if existing, exists := ep.ctxCache[string(context)]; exists {
		ep.cacheMu.Unlock()
		return existing, nil
	}
	if len(ep.ctxCache) >= maxCachedTransitContexts {
		for k := range ep.ctxCache {
			delete(ep.ctxCache, k)
			break
		}
	}
	ep.ctxCache[string(context)] = dc
	ep.cacheMu.Unlock()
	return dc, nil
}

type transitKeyRing struct {
	name                 string
	convergent           bool
	latestVersion        int
	minDecryptionVersion int
	createdAt            time.Time
	rotatedAt            time.Time
	epochs               map[int]*transitKeyEpoch
}

// TransitKeyInfo describes non-sensitive metadata of a TransitEngine key ring.
type TransitKeyInfo struct {
	Name                 string    `json:"name"`
	Convergent           bool      `json:"convergent"`
	LatestVersion        int       `json:"latest_version"`
	MinDecryptionVersion int       `json:"min_decryption_version"`
	CreatedAt            time.Time `json:"created_at"`
	RotatedAt            time.Time `json:"rotated_at"`
	MLDSA65PublicKeyB64  string    `json:"mldsa65_public_key_b64"`
	Ed25519PublicKeyB64  string    `json:"ed25519_public_key_b64"`
}

// DualPQSignature represents a hybrid post-quantum + classical signature (`ML-DSA-65` + `Ed25519`)
// emitted by TransitEngine without exposing raw signing keys.
type DualPQSignature struct {
	KeyVersion   int    `json:"key_version"`
	Algorithm    string `json:"algorithm"`
	MLDSA65Sig   []byte `json:"mldsa65_sig"`
	Ed25519Sig   []byte `json:"ed25519_sig"`
	WireEncoding string `json:"wire_encoding"` // vault:v<ver>:mldsa65+ed25519:<b64_pq>:<b64_ed>
}

// ParseDualPQSignature parses a wire-encoded `vault:v<ver>:mldsa65+ed25519:<b64_pq>:<b64_ed>` signature.
func ParseDualPQSignature(wire string) (DualPQSignature, error) {
	wire = strings.TrimSpace(wire)
	if !strings.HasPrefix(wire, "vault:v") {
		return DualPQSignature{}, ErrDualPQSignatureInvalid
	}
	rest := wire[7:]
	c1 := strings.IndexByte(rest, ':')
	if c1 <= 0 {
		return DualPQSignature{}, ErrDualPQSignatureInvalid
	}
	ver, err := strconv.Atoi(rest[:c1])
	if err != nil || ver < 1 {
		return DualPQSignature{}, ErrDualPQSignatureInvalid
	}
	rest = rest[c1+1:]
	const algPrefix = "mldsa65+ed25519:"
	if !strings.HasPrefix(rest, algPrefix) {
		return DualPQSignature{}, ErrDualPQSignatureInvalid
	}
	rest = rest[len(algPrefix):]
	c2 := strings.IndexByte(rest, ':')
	if c2 <= 0 || c2 == len(rest)-1 {
		return DualPQSignature{}, ErrDualPQSignatureInvalid
	}
	pqPart := rest[:c2]
	edPart := rest[c2+1:]
	if strings.IndexByte(edPart, ':') >= 0 {
		return DualPQSignature{}, ErrDualPQSignatureInvalid
	}
	pqBytes, err1 := decodeTransitBase64Alloc(pqPart)
	edBytes, err2 := decodeTransitBase64Alloc(edPart)
	if err1 != nil || err2 != nil || len(pqBytes) != mldsa.MLDSA65SignatureSize || len(edBytes) != ed25519.SignatureSize {
		return DualPQSignature{}, ErrDualPQSignatureInvalid
	}
	return DualPQSignature{
		KeyVersion:   ver,
		Algorithm:    "mldsa65+ed25519",
		MLDSA65Sig:   pqBytes,
		Ed25519Sig:   edBytes,
		WireEncoding: wire,
	}, nil
}

// TransitEngine provides cryptographic-as-a-service operations:
//   - Versioned `vault:v<ver>:<base64>` encryption via HKDF-SHA256 + AES-256-GCM
//   - Convergent context-derived SIV/PRF nonces for deterministic ciphertext equality per (plaintext, context)
//   - Zero-plaintext-exposure `RewrapCiphertext` key-epoch upgrades
//   - Dual post-quantum + classical signing (`ML-DSA-65` FIPS 204 + `Ed25519`) with enclave-isolated private keys
type TransitEngine struct {
	mu      sync.RWMutex
	backing *Vault
	keys    map[string]*transitKeyRing
}

// NewTransitEngine creates a new TransitEngine. An optional backing *Vault may be supplied
// to bind transit operations to the Vault's seal state and hash-chained audit trail.
func NewTransitEngine(backing ...*Vault) *TransitEngine {
	var b *Vault
	if len(backing) > 0 {
		b = backing[0]
	}
	return &TransitEngine{
		backing: b,
		keys:    make(map[string]*transitKeyRing),
	}
}

func (te *TransitEngine) checkUnsealedAndAudit(action, target string) error {
	if te.backing == nil {
		return nil
	}
	te.backing.mu.Lock()
	defer te.backing.mu.Unlock()
	if te.backing.sealed {
		return ErrVaultSealed
	}
	te.backing.appendAuditLocked(action, target)
	return nil
}

func newTransitEpoch(version int) (*transitKeyEpoch, error) {
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	pqPriv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		return nil, err
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &transitKeyEpoch{
		version:   version,
		createdAt: time.Now().UTC(),
		symSeed:   seed,
		mldsaPriv: pqPriv,
		mldsaPub:  pqPriv.PublicKey(),
		edPriv:    edPriv,
		edPub:     edPub,
		ctxCache:  make(map[string]*transitDerivedContext, 8),
	}, nil
}

func snapshotTransitKeyInfo(kr *transitKeyRing) TransitKeyInfo {
	ep := kr.epochs[kr.latestVersion]
	pub := ep.mldsaPub
	if pub == nil {
		pub = ep.mldsaPriv.PublicKey()
	}
	return TransitKeyInfo{
		Name:                 kr.name,
		Convergent:           kr.convergent,
		LatestVersion:        kr.latestVersion,
		MinDecryptionVersion: kr.minDecryptionVersion,
		CreatedAt:            kr.createdAt,
		RotatedAt:            kr.rotatedAt,
		MLDSA65PublicKeyB64:  base64.StdEncoding.EncodeToString(pub.Bytes()),
		Ed25519PublicKeyB64:  base64.StdEncoding.EncodeToString(ep.edPub),
	}
}

// CreateTransitKey initializes a named transit key ring at version 1.
// When convergent is true, EncryptConvergent derives deterministic context-scoped nonces via HKDF-SHA256 + HMAC-SHA256.
func (te *TransitEngine) CreateTransitKey(name string, convergent bool) (TransitKeyInfo, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return TransitKeyInfo{}, ErrKeyNotFound
	}
	if err := te.checkUnsealedAndAudit("transit.create_key", name); err != nil {
		return TransitKeyInfo{}, err
	}
	te.mu.Lock()
	defer te.mu.Unlock()
	if existing, ok := te.keys[name]; ok {
		return snapshotTransitKeyInfo(existing), nil
	}
	ep, err := newTransitEpoch(1)
	if err != nil {
		return TransitKeyInfo{}, err
	}
	kr := &transitKeyRing{
		name:                 name,
		convergent:           convergent,
		latestVersion:        1,
		minDecryptionVersion: 1,
		createdAt:            ep.createdAt,
		rotatedAt:            ep.createdAt,
		epochs:               map[int]*transitKeyEpoch{1: ep},
	}
	te.keys[name] = kr
	return snapshotTransitKeyInfo(kr), nil
}

// RotateTransitKey advances a transit key ring to version LatestVersion+1 with fresh symmetric, ML-DSA-65, and Ed25519 keys.
func (te *TransitEngine) RotateTransitKey(name string) (TransitKeyInfo, error) {
	name = strings.TrimSpace(name)
	if err := te.checkUnsealedAndAudit("transit.rotate_key", name); err != nil {
		return TransitKeyInfo{}, err
	}
	te.mu.Lock()
	defer te.mu.Unlock()
	kr, ok := te.keys[name]
	if !ok {
		return TransitKeyInfo{}, ErrKeyNotFound
	}
	nextVer := kr.latestVersion + 1
	ep, err := newTransitEpoch(nextVer)
	if err != nil {
		return TransitKeyInfo{}, err
	}
	kr.latestVersion = nextVer
	kr.rotatedAt = ep.createdAt
	kr.epochs[nextVer] = ep
	return snapshotTransitKeyInfo(kr), nil
}

// SetMinDecryptionVersion enforces a minimum key version policy for decryption and signature verification.
func (te *TransitEngine) SetMinDecryptionVersion(name string, minVer int) error {
	te.mu.Lock()
	defer te.mu.Unlock()
	kr, ok := te.keys[strings.TrimSpace(name)]
	if !ok {
		return ErrKeyNotFound
	}
	if minVer < 1 || minVer > kr.latestVersion {
		return ErrKeyVersionTrimmed
	}
	kr.minDecryptionVersion = minVer
	return nil
}

func deriveTransitKeys(symSeed []byte, keyName string, version int, context []byte) (aesKey []byte, noncePRFKey []byte, err error) {
	encInfo := fmt.Sprintf("rawgo.vault.transit.aes256gcm.dek/v2|%s|v%d", keyName, version)
	aesKey, err = hkdf.Key(sha256.New, symSeed, context, encInfo, 32)
	if err != nil {
		return nil, nil, err
	}
	prfInfo := fmt.Sprintf("rawgo.vault.transit.aes256gcm.nonce/v2|%s|v%d", keyName, version)
	noncePRFKey, err = hkdf.Key(sha256.New, symSeed, context, prfInfo, 32)
	if err != nil {
		clear(aesKey)
		return nil, nil, err
	}
	return aesKey, noncePRFKey, nil
}

func decodeTransitBase64Into(dst []byte, b64Part string) ([]byte, error) {
	enc := base64.RawStdEncoding
	if strings.IndexByte(b64Part, '=') >= 0 {
		enc = base64.StdEncoding
	}
	maxDec := enc.DecodedLen(len(b64Part))
	if maxDec <= len(dst) && len(b64Part) <= 384 {
		var srcBuf [384]byte
		copy(srcBuf[:], b64Part)
		n, err := enc.Decode(dst[:maxDec], srcBuf[:len(b64Part)])
		if err != nil {
			return nil, err
		}
		return dst[:n], nil
	}
	return enc.DecodeString(b64Part)
}

func decodeTransitBase64Alloc(b64Part string) ([]byte, error) {
	if strings.IndexByte(b64Part, '=') >= 0 {
		return base64.StdEncoding.DecodeString(b64Part)
	}
	return base64.RawStdEncoding.DecodeString(b64Part)
}

func encryptWithEpoch(keyName string, convergent bool, ep *transitKeyEpoch, plaintext, context []byte) (string, error) {
	dc, err := ep.getDerived(keyName, context)
	if err != nil {
		return "", err
	}
	nonceSize := dc.aead.NonceSize()
	sealedLen := nonceSize + len(plaintext) + dc.aead.Overhead()

	var stackSealed [256]byte
	var sealedBuf []byte
	if sealedLen <= len(stackSealed) {
		sealedBuf = stackSealed[:nonceSize]
	} else {
		sealedBuf = make([]byte, nonceSize, sealedLen)
	}

	if convergent {
		sum := dc.hmacSum256(plaintext)
		copy(sealedBuf[:nonceSize], sum[:nonceSize])
	} else {
		if _, err := rand.Read(sealedBuf[:nonceSize]); err != nil {
			return "", err
		}
	}

	sealed := dc.aead.Seal(sealedBuf[:nonceSize], sealedBuf[:nonceSize], plaintext, context)
	encCap := 7 + 12 + 1 + base64.RawStdEncoding.EncodedLen(len(sealed))
	var stackOut [512]byte
	var out []byte
	if encCap <= len(stackOut) {
		out = stackOut[:0]
	} else {
		out = make([]byte, 0, encCap)
	}
	out = append(out, "vault:v"...)
	out = strconv.AppendInt(out, int64(ep.version), 10)
	out = append(out, ':')
	out = base64.RawStdEncoding.AppendEncode(out, sealed)
	return string(out), nil
}

func parseTransitCiphertextInto(dst []byte, ct string) (int, []byte, error) {
	ct = strings.TrimSpace(ct)
	if !strings.HasPrefix(ct, "vault:v") {
		return 0, nil, ErrInvalidTransitCiphertext
	}
	rest := ct[7:]
	colon := strings.IndexByte(rest, ':')
	if colon <= 0 || colon == len(rest)-1 {
		return 0, nil, ErrInvalidTransitCiphertext
	}
	ver, err := strconv.Atoi(rest[:colon])
	if err != nil || ver < 1 {
		return 0, nil, ErrInvalidTransitCiphertext
	}
	b64Part := rest[colon+1:]
	if strings.IndexByte(b64Part, ':') >= 0 {
		return 0, nil, ErrInvalidTransitCiphertext
	}
	raw, err := decodeTransitBase64Into(dst, b64Part)
	if err != nil || len(raw) < 12+16 {
		return 0, nil, ErrInvalidTransitCiphertext
	}
	return ver, raw, nil
}

func decryptWithEpoch(keyName string, convergent bool, ep *transitKeyEpoch, rawSealed, context []byte) ([]byte, error) {
	dc, err := ep.getDerived(keyName, context)
	if err != nil {
		return nil, err
	}
	nonceSize := dc.aead.NonceSize()
	if len(rawSealed) < nonceSize+dc.aead.Overhead() {
		return nil, ErrInvalidTransitCiphertext
	}
	nonce := rawSealed[:nonceSize]
	body := rawSealed[nonceSize:]
	pt, err := dc.aead.Open(nil, nonce, body, context)
	if err != nil {
		return nil, ErrInvalidTransitCiphertext
	}
	if convergent {
		sum := dc.hmacSum256(pt)
		if !hmac.Equal(nonce, sum[:nonceSize]) {
			clear(pt)
			return nil, ErrInvalidTransitCiphertext
		}
	}
	return pt, nil
}

// EncryptConvergent encrypts plaintext under the latest version of keyName into `vault:v<ver>:<base64>`.
// When the transit key was created with Convergent=true, identical (plaintext, context) pairs under the same
// key version deterministically produce identical ciphertexts while distinct contexts yield distinct ciphertexts.
func (te *TransitEngine) EncryptConvergent(keyName string, plaintext, context []byte) (string, error) {
	keyName = strings.TrimSpace(keyName)
	if err := te.checkUnsealedAndAudit("transit.encrypt", keyName); err != nil {
		return "", err
	}
	te.mu.RLock()
	kr, ok := te.keys[keyName]
	if !ok {
		te.mu.RUnlock()
		return "", ErrKeyNotFound
	}
	ep := kr.epochs[kr.latestVersion]
	conv := kr.convergent
	te.mu.RUnlock()

	return encryptWithEpoch(keyName, conv, ep, plaintext, context)
}

// DecryptTransit decrypts a versioned `vault:v<ver>:<base64>` ciphertext using the matching historical key epoch.
func (te *TransitEngine) DecryptTransit(keyName, ciphertext string, context []byte) ([]byte, error) {
	keyName = strings.TrimSpace(keyName)
	if err := te.checkUnsealedAndAudit("transit.decrypt", keyName); err != nil {
		return nil, err
	}
	var stackRaw [256]byte
	ver, rawSealed, err := parseTransitCiphertextInto(stackRaw[:], ciphertext)
	if err != nil {
		return nil, err
	}

	te.mu.RLock()
	kr, ok := te.keys[keyName]
	if !ok {
		te.mu.RUnlock()
		return nil, ErrKeyNotFound
	}
	if ver < kr.minDecryptionVersion {
		te.mu.RUnlock()
		return nil, ErrKeyVersionTrimmed
	}
	ep, ok := kr.epochs[ver]
	conv := kr.convergent
	te.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: version %d", ErrKeyNotFound, ver)
	}
	return decryptWithEpoch(keyName, conv, ep, rawSealed, context)
}

// RewrapCiphertext upgrades an older `vault:v1:...` ciphertext to the latest key epoch (`vault:v<latest>:...`)
// inside TransitEngine, immediately zeroizing the transient plaintext buffer so plaintext is never exposed to callers.
func (te *TransitEngine) RewrapCiphertext(keyName, ciphertext string, context []byte) (string, error) {
	keyName = strings.TrimSpace(keyName)
	if err := te.checkUnsealedAndAudit("transit.rewrap", keyName); err != nil {
		return "", err
	}
	var stackRaw [256]byte
	ver, rawSealed, err := parseTransitCiphertextInto(stackRaw[:], ciphertext)
	if err != nil {
		return "", err
	}

	te.mu.RLock()
	kr, ok := te.keys[keyName]
	if !ok {
		te.mu.RUnlock()
		return "", ErrKeyNotFound
	}
	if ver < kr.minDecryptionVersion {
		te.mu.RUnlock()
		return "", ErrKeyVersionTrimmed
	}
	oldEp, ok := kr.epochs[ver]
	latestEp := kr.epochs[kr.latestVersion]
	conv := kr.convergent
	te.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("%w: version %d", ErrKeyNotFound, ver)
	}

	pt, err := decryptWithEpoch(keyName, conv, oldEp, rawSealed, context)
	if err != nil {
		return "", err
	}
	defer clear(pt)

	return encryptWithEpoch(keyName, conv, latestEp, pt, context)
}

func buildTransitSignTranscript(keyName string, version int, context, message []byte) (string, []byte) {
	ctxHash := sha256.Sum256(context)
	// <= 255-byte FIPS 204 ML-DSA context string binding keyName, version, and SHA-256(context)
	var pqBuf [320]byte
	b := pqBuf[:0]
	b = append(b, "rawgo.transit.v2|"...)
	b = append(b, keyName...)
	b = append(b, "|v"...)
	b = strconv.AppendInt(b, int64(version), 10)
	b = append(b, '|')
	var hexHash [32]byte
	hex.Encode(hexHash[:], ctxHash[:16])
	b = append(b, hexHash[:]...)
	if len(b) > 255 {
		b = b[:255]
	}
	pqCtx := string(b)
	edMsg := make([]byte, 0, len(pqCtx)+1+len(message))
	edMsg = append(edMsg, pqCtx...)
	edMsg = append(edMsg, 0x00)
	edMsg = append(edMsg, message...)
	return pqCtx, edMsg
}

// SignTransitDualPQ signs message under the latest version of keyName using BOTH FIPS 204 ML-DSA-65
// and Ed25519 without ever exposing raw private keys outside TransitEngine.
func (te *TransitEngine) SignTransitDualPQ(keyName string, message, context []byte) (DualPQSignature, error) {
	keyName = strings.TrimSpace(keyName)
	if err := te.checkUnsealedAndAudit("transit.sign_dual_pq", keyName); err != nil {
		return DualPQSignature{}, err
	}
	te.mu.RLock()
	kr, ok := te.keys[keyName]
	if !ok {
		te.mu.RUnlock()
		return DualPQSignature{}, ErrKeyNotFound
	}
	ep := kr.epochs[kr.latestVersion]
	te.mu.RUnlock()

	pqCtx, edTranscript := buildTransitSignTranscript(keyName, ep.version, context, message)
	pqSig, err := ep.mldsaPriv.Sign(rand.Reader, message, &mldsa.Options{Context: pqCtx})
	if err != nil {
		return DualPQSignature{}, err
	}
	edSig := ed25519.Sign(ep.edPriv, edTranscript)

	wireCap := 32 + base64.RawStdEncoding.EncodedLen(len(pqSig)) + 1 + base64.RawStdEncoding.EncodedLen(len(edSig))
	wireBuf := make([]byte, 0, wireCap)
	wireBuf = append(wireBuf, "vault:v"...)
	wireBuf = strconv.AppendInt(wireBuf, int64(ep.version), 10)
	wireBuf = append(wireBuf, ":mldsa65+ed25519:"...)
	wireBuf = base64.RawStdEncoding.AppendEncode(wireBuf, pqSig)
	wireBuf = append(wireBuf, ':')
	wireBuf = base64.RawStdEncoding.AppendEncode(wireBuf, edSig)
	wire := string(wireBuf)

	return DualPQSignature{
		KeyVersion:   ep.version,
		Algorithm:    "mldsa65+ed25519",
		MLDSA65Sig:   pqSig,
		Ed25519Sig:   edSig,
		WireEncoding: wire,
	}, nil
}

// VerifyTransitDualPQ verifies that BOTH the FIPS 204 ML-DSA-65 signature and the classical Ed25519
// signature in sig are cryptographically valid for (keyName, sig.KeyVersion, message, context).
func (te *TransitEngine) VerifyTransitDualPQ(keyName string, message, context []byte, sig DualPQSignature) error {
	keyName = strings.TrimSpace(keyName)
	if err := te.checkUnsealedAndAudit("transit.verify_dual_pq", keyName); err != nil {
		return err
	}
	if sig.WireEncoding != "" && (len(sig.MLDSA65Sig) == 0 || len(sig.Ed25519Sig) == 0) {
		parsed, err := ParseDualPQSignature(sig.WireEncoding)
		if err != nil {
			return err
		}
		sig = parsed
	}
	if sig.KeyVersion < 1 || len(sig.MLDSA65Sig) != mldsa.MLDSA65SignatureSize || len(sig.Ed25519Sig) != ed25519.SignatureSize {
		return ErrDualPQSignatureInvalid
	}

	te.mu.RLock()
	kr, ok := te.keys[keyName]
	if !ok {
		te.mu.RUnlock()
		return ErrKeyNotFound
	}
	if sig.KeyVersion < kr.minDecryptionVersion {
		te.mu.RUnlock()
		return ErrKeyVersionTrimmed
	}
	ep, ok := kr.epochs[sig.KeyVersion]
	te.mu.RUnlock()
	if !ok {
		return ErrDualPQSignatureInvalid
	}

	pub := ep.mldsaPub
	if pub == nil {
		pub = ep.mldsaPriv.PublicKey()
	}
	pqCtx, edTranscript := buildTransitSignTranscript(keyName, ep.version, context, message)
	if err := mldsa.Verify(pub, message, sig.MLDSA65Sig, &mldsa.Options{Context: pqCtx}); err != nil {
		return ErrDualPQSignatureInvalid
	}
	if !ed25519.Verify(ep.edPub, edTranscript, sig.Ed25519Sig) {
		return ErrDualPQSignatureInvalid
	}
	return nil
}

// ============================================================================
// 2. Shamir Barrier Rekeying Ceremony & Deterministic Share Commitments
// ============================================================================

// RekeyCeremony tracks an active threshold Shamir barrier rekeying operation on a Vault.
type RekeyCeremony struct {
	Nonce                  string         `json:"nonce"`
	NewThreshold           int            `json:"new_threshold"`
	NewTotalShares         int            `json:"new_total_shares"`
	RequiredExistingShares int            `json:"required_existing_shares"`
	SubmittedShares        int            `json:"submitted_shares"`
	Completed              bool           `json:"completed"`
	StartedAt              time.Time      `json:"started_at"`
	ShareCommitments       map[int]string `json:"share_commitments,omitempty"` // X -> SHA-256 commitment hex
	pendingShares          []Share
}

// RekeyResult reports progress or completion of SubmitUnsealShareForRekey.
type RekeyResult struct {
	CeremonyNonce    string         `json:"ceremony_nonce"`
	Completed        bool           `json:"completed"`
	Remaining        int            `json:"remaining"`
	NewShares        []Share        `json:"new_shares,omitempty"`
	ShareCommitments map[int]string `json:"share_commitments,omitempty"`
}

// ComputeShareCommitment computes a deterministic domain-separated SHA-256 commitment over a Shamir Share (X, Y).
func ComputeShareCommitment(sh Share) string {
	h := sha256.New()
	_, _ = h.Write([]byte("rawgo.vault.shamir.commitment/v2|"))
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(sh.X))
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(sh.Y)))
	_, _ = h.Write(hdr[:])
	_, _ = h.Write(sh.Y)
	return hex.EncodeToString(h.Sum(nil))
}

// VerifyShareCommitment verifies in constant time that Shamir share sh matches expectedCommitmentHex.
func VerifyShareCommitment(sh Share, expectedCommitmentHex string) bool {
	if sh.X < 1 || sh.X > 255 || len(sh.Y) == 0 {
		return false
	}
	expectedBytes, err := hex.DecodeString(strings.TrimSpace(expectedCommitmentHex))
	if err != nil || len(expectedBytes) != sha256.Size {
		return false
	}
	actualBytes, err := hex.DecodeString(ComputeShareCommitment(sh))
	if err != nil {
		return false
	}
	return hmac.Equal(actualBytes, expectedBytes)
}

// StartRekeyCeremony initiates an online/offline Shamir barrier rekeying ceremony to rotate the Vault's
// Root Master Key to a new (newThreshold, newTotalShares) GF(2^8) split after verifying a quorum of existing shares.
func (v *Vault) StartRekeyCeremony(newThreshold, newTotalShares int) (*RekeyCeremony, error) {
	if newThreshold < 2 || newTotalShares < newThreshold || newTotalShares > 255 {
		return nil, ErrInvalidThreshold
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.initialized {
		return nil, errors.New("vault: not initialized")
	}

	var nonceBytes [16]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return nil, err
	}
	ceremony := &RekeyCeremony{
		Nonce:                  hex.EncodeToString(nonceBytes[:]),
		NewThreshold:           newThreshold,
		NewTotalShares:         newTotalShares,
		RequiredExistingShares: v.threshold,
		SubmittedShares:        0,
		Completed:              false,
		StartedAt:              time.Now().UTC(),
	}
	v.rekey = ceremony
	v.appendAuditLocked("vault.rekey.start", fmt.Sprintf("nonce=%s,t'=%d,n'=%d", ceremony.Nonce, newThreshold, newTotalShares))
	_ = v.persistLocked()

	cp := *ceremony
	return &cp, nil
}

// SubmitUnsealShareForRekey submits an existing Shamir unseal share toward the active RekeyCeremony.
// Once v.threshold valid existing shares are collected, the Vault verifies the reconstructed root key,
// generates a new 256-bit Root Master Key + (t', n') Shamir shares with SHA-256 commitments, and atomically
// re-encrypts the barrier keyring without losing KEKs, secrets, leases, or scoped tokens.
func (v *Vault) SubmitUnsealShareForRekey(sh Share) (*RekeyResult, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if !v.initialized {
		return nil, errors.New("vault: not initialized")
	}
	if v.rekey == nil || v.rekey.Completed {
		return nil, ErrRekeyNotActive
	}
	if sh.X < 1 || sh.X > 255 || len(sh.Y) == 0 {
		return nil, ErrInvalidThreshold
	}

	for _, ex := range v.rekey.pendingShares {
		if ex.X == sh.X {
			rem := v.rekey.RequiredExistingShares - len(v.rekey.pendingShares)
			if rem < 0 {
				rem = 0
			}
			return &RekeyResult{
				CeremonyNonce: v.rekey.Nonce,
				Completed:     false,
				Remaining:     rem,
			}, nil
		}
	}

	v.rekey.pendingShares = append(v.rekey.pendingShares, Share{
		X: sh.X,
		Y: append([]byte(nil), sh.Y...),
	})
	v.rekey.SubmittedShares = len(v.rekey.pendingShares)

	if len(v.rekey.pendingShares) < v.rekey.RequiredExistingShares {
		return &RekeyResult{
			CeremonyNonce: v.rekey.Nonce,
			Completed:     false,
			Remaining:     v.rekey.RequiredExistingShares - len(v.rekey.pendingShares),
		}, nil
	}

	// Reconstruct and verify current Root Master Key from submitted quorum
	reconstructedOld, err := CombineShares(v.rekey.pendingShares[:v.rekey.RequiredExistingShares])
	if err != nil {
		v.rekey.pendingShares = nil
		v.rekey.SubmittedShares = 0
		return nil, err
	}
	defer clear(reconstructedOld)

	candHash := sha256.Sum256(reconstructedOld)
	if !hmac.Equal(candHash[:], v.masterHash[:]) {
		v.rekey.pendingShares = nil
		v.rekey.SubmittedShares = 0
		v.appendAuditLocked("vault.rekey.failed", "hash_mismatch")
		return nil, ErrRekeyHashMismatch
	}

	// Generate new 256-bit Root Master Key and split into (t', n') Shamir shares over GF(2^8)
	newRootKey := make([]byte, 32)
	if _, err := rand.Read(newRootKey); err != nil {
		return nil, err
	}
	newShares, err := SplitSecret(newRootKey, v.rekey.NewThreshold, v.rekey.NewTotalShares)
	if err != nil {
		clear(newRootKey)
		return nil, err
	}

	commitments := make(map[int]string, len(newShares))
	for _, nsh := range newShares {
		commitments[nsh.X] = ComputeShareCommitment(nsh)
	}

	// Atomically re-encrypt the barrier keyring/state under newRootKey
	if v.sealed {
		if len(v.sealedCipher) > 0 {
			plainJSON, err := aesGCMDecrypt(reconstructedOld, v.sealedCipher, []byte(vaultStateAAD))
			if err != nil {
				clear(newRootKey)
				return nil, fmt.Errorf("vault: decrypt barrier during rekey: %w", err)
			}
			newSealed, err := aesGCMEncrypt(newRootKey, plainJSON, []byte(vaultStateAAD))
			clear(plainJSON)
			if err != nil {
				clear(newRootKey)
				return nil, err
			}
			v.sealedCipher = newSealed
		}
		clear(newRootKey)
	} else {
		clear(v.masterKey)
		v.masterKey = newRootKey
		ct, err := v.encryptSensitiveStateLocked()
		if err != nil {
			return nil, err
		}
		v.sealedCipher = ct
	}

	if v.sealed {
		v.masterHash = sha256.Sum256(func() []byte {
			rec, _ := CombineShares(newShares[:v.rekey.NewThreshold])
			return rec
		}())
	} else {
		v.masterHash = sha256.Sum256(v.masterKey)
	}

	ceremonyNonce := v.rekey.Nonce
	v.threshold = v.rekey.NewThreshold
	v.totalShares = v.rekey.NewTotalShares
	v.pendingShares = nil
	v.rekey.Completed = true
	v.rekey.ShareCommitments = commitments
	v.rekey.pendingShares = nil

	v.appendAuditLocked("vault.rekey.complete", fmt.Sprintf("nonce=%s,t'=%d,n'=%d", ceremonyNonce, v.threshold, v.totalShares))
	if err := v.persistLocked(); err != nil {
		return nil, err
	}
	v.rekey = nil

	return &RekeyResult{
		CeremonyNonce:    ceremonyNonce,
		Completed:        true,
		Remaining:        0,
		NewShares:        newShares,
		ShareCommitments: commitments,
	}, nil
}

// ============================================================================
// 3. Hierarchical Lease Tree Manager (Prefix & Parent-Cascade TTL Revocation)
// ============================================================================

// HierarchicalLease represents a TTL-governed secret/session lease positioned inside a prefix & parent-child tree.
type HierarchicalLease struct {
	LeaseID       string            `json:"lease_id"`
	Prefix        string            `json:"prefix"`
	ParentLeaseID string            `json:"parent_lease_id,omitempty"`
	Children      []string          `json:"children,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	IssuedAt      time.Time         `json:"issued_at"`
	ExpiresAt     time.Time         `json:"expires_at"`
	Revoked       bool              `json:"revoked"`
	RevokedAt     time.Time         `json:"revoked_at,omitempty"`
}

// LeaseTreeManager manages hierarchical dynamic credential leases supporting both path-prefix
// bulk revocation and parent-to-descendant cascade revocation.
type LeaseTreeManager struct {
	mu     sync.RWMutex
	leases map[string]*HierarchicalLease
}

// NewLeaseTreeManager creates an empty concurrency-safe LeaseTreeManager.
func NewLeaseTreeManager() *LeaseTreeManager {
	return &LeaseTreeManager{
		leases: make(map[string]*HierarchicalLease),
	}
}

// IssueHierarchicalLease mints a new lease under prefix, optionally attached as a child of parentLeaseID.
// If parentLeaseID is specified, the parent must be active and unrevoked, and the child's expiration is
// clamped so a child credential can never outlive its parent lease.
func (m *LeaseTreeManager) IssueHierarchicalLease(prefix, parentLeaseID string, ttl time.Duration, metadata map[string]string) (*HierarchicalLease, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	cleanPrefix := strings.Trim(strings.TrimSpace(prefix), "/")
	if cleanPrefix == "" {
		cleanPrefix = "leases/default"
	}
	parentID := strings.TrimSpace(parentLeaseID)
	now := time.Now().UTC()
	exp := now.Add(ttl)

	m.mu.Lock()
	defer m.mu.Unlock()

	var parent *HierarchicalLease
	if parentID != "" {
		p, ok := m.leases[parentID]
		if !ok || p.Revoked || now.After(p.ExpiresAt) {
			return nil, ErrLeaseNotFound
		}
		parent = p
		if exp.After(parent.ExpiresAt) {
			exp = parent.ExpiresAt
		}
	}

	var randBuf [8]byte
	if _, err := rand.Read(randBuf[:]); err != nil {
		return nil, err
	}
	leaseID := cleanPrefix + "/" + hex.EncodeToString(randBuf[:])

	metaCopy := make(map[string]string, len(metadata))
	for k, v := range metadata {
		metaCopy[k] = v
	}

	lease := &HierarchicalLease{
		LeaseID:       leaseID,
		Prefix:        cleanPrefix,
		ParentLeaseID: parentID,
		Metadata:      metaCopy,
		IssuedAt:      now,
		ExpiresAt:     exp,
	}
	m.leases[leaseID] = lease
	if parent != nil {
		parent.Children = append(parent.Children, leaseID)
	}

	cp := *lease
	cp.Children = append([]string(nil), lease.Children...)
	return &cp, nil
}

// RevokeLeasePrefix revokes every active lease whose LeaseID or Prefix matches prefix,
// recursively cascading revocation down all descendant child leases in the hierarchy.
func (m *LeaseTreeManager) RevokeLeasePrefix(prefix string) ([]string, error) {
	target := strings.Trim(strings.TrimSpace(prefix), "/")
	if target == "" {
		return nil, ErrLeaseNotFound
	}
	now := time.Now().UTC()

	m.mu.Lock()
	defer m.mu.Unlock()

	queue := make([]string, 0)
	for id, l := range m.leases {
		if id == target || l.Prefix == target || strings.HasPrefix(id, target+"/") || strings.HasPrefix(l.Prefix, target+"/") {
			queue = append(queue, id)
		}
	}

	revokedSet := make(map[string]bool)
	var revokedIDs []string
	for len(queue) > 0 {
		currID := queue[0]
		queue = queue[1:]
		if revokedSet[currID] {
			continue
		}
		revokedSet[currID] = true
		l, ok := m.leases[currID]
		if !ok {
			continue
		}
		if !l.Revoked {
			l.Revoked = true
			l.RevokedAt = now
			revokedIDs = append(revokedIDs, currID)
		}
		for _, childID := range l.Children {
			if !revokedSet[childID] {
				queue = append(queue, childID)
			}
		}
	}

	sort.Strings(revokedIDs)
	return revokedIDs, nil
}

// IsLeaseActive reports whether leaseID exists, is unrevoked, and has not expired as of now.
func (m *LeaseTreeManager) IsLeaseActive(leaseID string, now time.Time) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	l, ok := m.leases[strings.TrimSpace(leaseID)]
	if !ok || l.Revoked || now.After(l.ExpiresAt) {
		return false
	}
	return true
}

// SweepExpired revokes all expired leases as of now (cascading to children) and returns all newly revoked IDs.
func (m *LeaseTreeManager) SweepExpired(now time.Time) []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var queue []string
	for id, l := range m.leases {
		if !l.Revoked && now.After(l.ExpiresAt) {
			queue = append(queue, id)
		}
	}
	seen := make(map[string]bool)
	var swept []string
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		l, ok := m.leases[id]
		if !ok {
			continue
		}
		if !l.Revoked {
			l.Revoked = true
			l.RevokedAt = now
			swept = append(swept, id)
		}
		for _, ch := range l.Children {
			if !seen[ch] {
				queue = append(queue, ch)
			}
		}
	}
	sort.Strings(swept)
	return swept
}
