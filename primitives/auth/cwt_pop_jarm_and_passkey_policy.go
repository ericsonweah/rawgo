package auth

import (
	"bytes"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// Sentinel Errors (v0.16.0: RFC 8747 CWT-PoP, FAPI 2.0 JARM, Passkey Policy)
// ============================================================================

var (
	// ErrInvalidCWT indicates an RFC 8392 / RFC 8747 CBOR Web Token is malformed, untrusted, or failed signature/claim checks.
	// Unwraps to ErrInvalidToken.
	ErrInvalidCWT error = &wrappedSentinelError{
		msg:   "auth: invalid, malformed, or untrusted RFC 8392/8747 CBOR Web Token (CWT)",
		cause: ErrInvalidToken,
	}

	// ErrExpiredCWT indicates an RFC 8392 CWT or CWT-PoP presentation has expired or is not yet valid.
	// Unwraps to ErrTokenExpired.
	ErrExpiredCWT error = &wrappedSentinelError{
		msg:   "auth: expired or premature RFC 8392/8747 CBOR Web Token (CWT)",
		cause: ErrTokenExpired,
	}

	// ErrInvalidCWTPoP indicates an RFC 8747 CWT Proof-of-Possession presentation failed holder key confirmation,
	// CWT digest binding, audience, nonce, HTTP method, or target URI verification.
	// Unwraps to ErrInvalidCWT.
	ErrInvalidCWTPoP error = &wrappedSentinelError{
		msg:   "auth: invalid, unbound, or mismatched RFC 8747 CWT-PoP presentation",
		cause: ErrInvalidCWT,
	}

	// ErrCWTPoPReplay indicates a CWT-PoP presentation (cti/jti or nonce) was replayed within the deduplication window.
	// Unwraps to ErrInvalidCWTPoP.
	ErrCWTPoPReplay error = &wrappedSentinelError{
		msg:   "auth: RFC 8747 CWT-PoP presentation replay detected",
		cause: ErrInvalidCWTPoP,
	}

	// ErrInvalidJARMResponse indicates an OAuth 2.0 / FAPI 2.0 JARM authorization response JWT is malformed,
	// expired, untrusted, or failed issuer/audience/claim validation.
	// Unwraps to ErrInvalidToken.
	ErrInvalidJARMResponse error = &wrappedSentinelError{
		msg:   "auth: invalid, expired, or untrusted OAuth2 JARM authorization response",
		cause: ErrInvalidToken,
	}

	// ErrJARMReplay indicates a single-use OAuth 2.0 JARM response JWT (jti) was presented more than once.
	// Unwraps to ErrInvalidJARMResponse.
	ErrJARMReplay error = &wrappedSentinelError{
		msg:   "auth: OAuth2 JARM response jti replay detected",
		cause: ErrInvalidJARMResponse,
	}

	// ErrJARMStateMismatch indicates the signed state claim in a JARM response did not match the client's expected CSRF state.
	// Unwraps to ErrCSRFInvalid.
	ErrJARMStateMismatch error = &wrappedSentinelError{
		msg:   "auth: OAuth2 JARM state claim does not match expected CSRF state",
		cause: ErrCSRFInvalid,
	}

	// ErrPasskeyPolicyDenied indicates an authenticator failed the Relying Party's PasskeyAssuranceTier policy.
	// Unwraps to ErrUnauthenticated.
	ErrPasskeyPolicyDenied error = &wrappedSentinelError{
		msg:   "auth: passkey authenticator rejected by assurance policy",
		cause: ErrUnauthenticated,
	}

	// ErrPasskeyInvalidAuthenticatorFlags indicates WebAuthn authenticatorData flags violate WebAuthn Level 3 invariants
	// (e.g., UP=0, or BS=1 when BE=0, or BE state mutation after registration).
	// Unwraps to ErrPasskeyInvalidAttestation.
	ErrPasskeyInvalidAuthenticatorFlags error = &wrappedSentinelError{
		msg:   "auth: invalid or inconsistent WebAuthn authenticatorData flags",
		cause: ErrPasskeyInvalidAttestation,
	}

	// ErrPasskeySyncedCredentialDisallowed indicates a multi-device backup-eligible/backed-up passkey (BE=1 or BS=1)
	// was presented to a hardware-bound tier policy requiring BE=0, BS=0.
	// Unwraps to ErrPasskeyPolicyDenied.
	ErrPasskeySyncedCredentialDisallowed error = &wrappedSentinelError{
		msg:   "auth: multi-device synced passkey (BE=1/BS=1) disallowed for hardware-bound assurance tier",
		cause: ErrPasskeyPolicyDenied,
	}

	// ErrPasskeyAAGUIDDisallowed indicates an authenticator AAGUID matched a denylist or was absent from a configured allowlist.
	// Unwraps to ErrPasskeyPolicyDenied.
	ErrPasskeyAAGUIDDisallowed error = &wrappedSentinelError{
		msg:   "auth: passkey authenticator AAGUID is disallowed by policy",
		cause: ErrPasskeyPolicyDenied,
	}

	// ErrPasskeyMonotonicCounterRequired indicates a hardware-bound policy required positive monotonic signCount progression
	// (signCount > 0 && signCount > prevSignCount), but the authenticator reported signCount == 0.
	// Unwraps to ErrPasskeyPolicyDenied.
	ErrPasskeyMonotonicCounterRequired error = &wrappedSentinelError{
		msg:   "auth: monotonic non-zero hardware signCount progression is required by policy",
		cause: ErrPasskeyPolicyDenied,
	}
)

// ============================================================================
// 1. RFC 8949 Deterministic CBOR, RFC 9052 COSE_Sign1, RFC 9679 Thumbprint &
//    RFC 8392 / RFC 8747 Proof-of-Possession CBOR Web Tokens (CWT-PoP)
// ============================================================================

// CBOR semantic tags & RFC 8392 / RFC 8747 / RFC 9200 CWT claim keys.
const (
	CBORTagCOSESign1 uint64 = 18 // RFC 9052 §4.2 COSE_Sign1 Single Signer Data Object
	CBORTagCWT       uint64 = 61 // RFC 8392 §6 CBOR Web Token tag

	CWTClaimIss    int64 = 1  // RFC 8392 §3.1.1 Issuer (tstr)
	CWTClaimSub    int64 = 2  // RFC 8392 §3.1.2 Subject (tstr)
	CWTClaimAud    int64 = 3  // RFC 8392 §3.1.3 Audience (tstr)
	CWTClaimExp    int64 = 4  // RFC 8392 §3.1.4 Expiration Time (NumericDate int)
	CWTClaimNBF    int64 = 5  // RFC 8392 §3.1.5 Not Before (NumericDate int)
	CWTClaimIAT    int64 = 6  // RFC 8392 §3.1.6 Issued At (NumericDate int)
	CWTClaimCTI    int64 = 7  // RFC 8392 §3.1.7 CWT ID (bstr)
	CWTClaimCnf    int64 = 8  // RFC 8747 §3.1 Confirmation (map)
	CWTClaimScope  int64 = 9  // RFC 9200 §5.3 Scope (tstr)
	CWTClaimCNonce int64 = 39 // RFC 9200 §5.3 Client Nonce (bstr/tstr)

	// RFC 8747 Confirmation Method map keys inside claim 8 (`cnf`).
	CWTCnfCOSEKey int64 = 1 // RFC 8747 §3.1 `COSE_Key` confirmation
	CWTCnfKeyID   int64 = 3 // RFC 8747 §3.3 `kid` (RFC 9679 SHA-256 COSE_Key thumbprint) confirmation

	// COSEUnprotectedHeaderHolderCOSEKey is a private-use COSE header label carrying the holder's public COSE_Key
	// when a CWT uses compact thumbprint confirmation (`cnf: {3: kid}`) and the verifier does not pre-index keys.
	COSEUnprotectedHeaderHolderCOSEKey int64 = -65537

	defaultCWTTTL               = 10 * time.Minute
	defaultCWTPoPTTL            = 2 * time.Minute
	defaultCWTClockSkew         = 30 * time.Second
	defaultCWTPoPReplayMaxItems = 16384
	maxCWTWireBytes             = 64 * 1024
)

// CWTConfirmationMode selects how the holder's public key is bound inside CWT claim 8 (`cnf`).
type CWTConfirmationMode string

const (
	// CWTConfirmationCOSEKey embeds `cnf: {1: COSE_Key}` per RFC 8747 §3.1 (default).
	CWTConfirmationCOSEKey CWTConfirmationMode = "cose_key"
	// CWTConfirmationKeyID embeds `cnf: {3: sha256_cose_key_thumbprint}` per RFC 8747 §3.3 & RFC 9679.
	CWTConfirmationKeyID CWTConfirmationMode = "kid"
)

// EncodeDeterministicCBOR encodes v into RFC 8949 §4.2.1 Core Deterministic CBOR bytes,
// sorting map keys in bytewise lexicographic order of their deterministic CBOR encodings
// and using shortest exact IEEE 754 float16/float32/float64 encodings for non-integer floats.
func EncodeDeterministicCBOR(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodeDeterministicCBORItem(&buf, v, 0); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeDeterministicCBORItem(buf *bytes.Buffer, v any, depth int) error {
	if depth > MaxCBORDepth {
		return fmt.Errorf("cbor: exceeded max nesting depth %d", MaxCBORDepth)
	}
	switch val := v.(type) {
	case nil:
		buf.WriteByte(0xf6)
		return nil
	case bool:
		if val {
			buf.WriteByte(0xf5)
		} else {
			buf.WriteByte(0xf4)
		}
		return nil
	case int:
		return encodeCBORInt64(buf, int64(val))
	case int8:
		return encodeCBORInt64(buf, int64(val))
	case int16:
		return encodeCBORInt64(buf, int64(val))
	case int32:
		return encodeCBORInt64(buf, int64(val))
	case int64:
		return encodeCBORInt64(buf, val)
	case uint:
		writeCBORHeader(buf, 0, uint64(val))
		return nil
	case uint8:
		writeCBORHeader(buf, 0, uint64(val))
		return nil
	case uint16:
		writeCBORHeader(buf, 0, uint64(val))
		return nil
	case uint32:
		writeCBORHeader(buf, 0, uint64(val))
		return nil
	case uint64:
		writeCBORHeader(buf, 0, val)
		return nil
	case float32:
		return encodeDeterministicFloat64(buf, float64(val))
	case float64:
		return encodeDeterministicFloat64(buf, val)
	case []byte:
		writeCBORHeader(buf, 2, uint64(len(val)))
		buf.Write(val)
		return nil
	case string:
		writeCBORHeader(buf, 3, uint64(len(val)))
		buf.WriteString(val)
		return nil
	case []string:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, s := range val {
			writeCBORHeader(buf, 3, uint64(len(s)))
			buf.WriteString(s)
		}
		return nil
	case []any:
		writeCBORHeader(buf, 4, uint64(len(val)))
		for _, elem := range val {
			if err := encodeDeterministicCBORItem(buf, elem, depth+1); err != nil {
				return err
			}
		}
		return nil
	case CBORTag:
		writeCBORHeader(buf, 6, val.Number)
		return encodeDeterministicCBORItem(buf, val.Content, depth+1)
	case *CBORTag:
		if val == nil {
			buf.WriteByte(0xf6)
			return nil
		}
		writeCBORHeader(buf, 6, val.Number)
		return encodeDeterministicCBORItem(buf, val.Content, depth+1)
	case *CBORMap:
		if val == nil {
			writeCBORHeader(buf, 5, 0)
			return nil
		}
		return encodeDeterministicMapEntries(buf, val.Entries, depth+1)
	case map[string]any:
		entries := make([]CBORMapEntry, 0, len(val))
		for k, item := range val {
			entries = append(entries, CBORMapEntry{Key: k, Value: item})
		}
		return encodeDeterministicMapEntries(buf, entries, depth+1)
	case map[int64]any:
		entries := make([]CBORMapEntry, 0, len(val))
		for k, item := range val {
			entries = append(entries, CBORMapEntry{Key: k, Value: item})
		}
		return encodeDeterministicMapEntries(buf, entries, depth+1)
	case map[int]any:
		entries := make([]CBORMapEntry, 0, len(val))
		for k, item := range val {
			entries = append(entries, CBORMapEntry{Key: int64(k), Value: item})
		}
		return encodeDeterministicMapEntries(buf, entries, depth+1)
	case map[any]any:
		entries := make([]CBORMapEntry, 0, len(val))
		for k, item := range val {
			entries = append(entries, CBORMapEntry{Key: k, Value: item})
		}
		return encodeDeterministicMapEntries(buf, entries, depth+1)
	default:
		return fmt.Errorf("cbor: unsupported type %T", v)
	}
}

func encodeDeterministicMapEntries(buf *bytes.Buffer, entries []CBORMapEntry, depth int) error {
	type encodedKV struct {
		k []byte
		v []byte
	}
	pairs := make([]encodedKV, 0, len(entries))
	for _, e := range entries {
		var kb, vb bytes.Buffer
		if err := encodeDeterministicCBORItem(&kb, e.Key, depth); err != nil {
			return err
		}
		if err := encodeDeterministicCBORItem(&vb, e.Value, depth); err != nil {
			return err
		}
		pairs = append(pairs, encodedKV{k: kb.Bytes(), v: vb.Bytes()})
	}
	sort.Slice(pairs, func(i, j int) bool {
		return bytes.Compare(pairs[i].k, pairs[j].k) < 0
	})
	for i := 1; i < len(pairs); i++ {
		if bytes.Equal(pairs[i-1].k, pairs[i].k) {
			return errors.New("cbor: duplicate deterministic map key")
		}
	}
	writeCBORHeader(buf, 5, uint64(len(pairs)))
	for _, p := range pairs {
		buf.Write(p.k)
		buf.Write(p.v)
	}
	return nil
}

func encodeDeterministicFloat64(buf *bytes.Buffer, f float64) error {
	if math.IsNaN(f) {
		// RFC 8949 §4.2.1 canonical quiet NaN in IEEE 754 binary16.
		buf.Write([]byte{0xf9, 0x7e, 0x00})
		return nil
	}
	if math.IsInf(f, 1) {
		buf.Write([]byte{0xf9, 0x7c, 0x00})
		return nil
	}
	if math.IsInf(f, -1) {
		buf.Write([]byte{0xf9, 0xfc, 0x00})
		return nil
	}
	f32 := float32(f)
	if float64(f32) == f && math.Signbit(float64(f32)) == math.Signbit(f) {
		if h, exact := float32ToExactFloat16(f32); exact {
			var b [3]byte
			b[0] = 0xf9
			binary.BigEndian.PutUint16(b[1:], h)
			buf.Write(b[:])
			return nil
		}
		var b [5]byte
		b[0] = 0xfa
		binary.BigEndian.PutUint32(b[1:], math.Float32bits(f32))
		buf.Write(b[:])
		return nil
	}
	var b [9]byte
	b[0] = 0xfb
	binary.BigEndian.PutUint64(b[1:], math.Float64bits(f))
	buf.Write(b[:])
	return nil
}

func float32ToExactFloat16(f float32) (uint16, bool) {
	bits := math.Float32bits(f)
	sign := uint16((bits >> 16) & 0x8000)
	exp := int((bits>>23)&0xff) - 127
	mant := bits & 0x7fffff

	if exp == -127 && mant == 0 {
		return sign, true
	}
	if exp < -24 || exp > 15 {
		return 0, false
	}
	if exp < -14 {
		// Subnormal float16: mantissa has implicit leading 1 shifted right by (-14 - exp).
		shift := uint(-14 - exp)
		fullMant := mant | 0x800000
		mask := uint32((1 << (13 + shift)) - 1)
		if (fullMant & mask) != 0 {
			return 0, false
		}
		hMant := uint16(fullMant >> (13 + shift))
		return sign | hMant, true
	}
	if (mant & 0x1fff) != 0 {
		return 0, false
	}
	hExp := uint16(exp+15) << 10
	hMant := uint16(mant >> 13)
	return sign | hExp | hMant, true
}

// ComputeCOSEKeyThumbprint computes the RFC 9679 SHA-256 thumbprint of a public key
// (*ecdsa.PublicKey P-256, ed25519.PublicKey, JWK map[string]any, CBOR COSE_Key []byte, or *CBORMap).
func ComputeCOSEKeyThumbprint(pub any) ([32]byte, error) {
	var zero [32]byte
	resolvedPub, _, err := resolveCWTHolderPublicKey(pub)
	if err != nil {
		return zero, err
	}
	var canonical map[int64]any
	switch k := resolvedPub.(type) {
	case *ecdsa.PublicKey:
		if k == nil || k.Curve != elliptic.P256() {
			return zero, ErrInvalidCWT
		}
		var xBuf, yBuf [32]byte
		k.X.FillBytes(xBuf[:])
		k.Y.FillBytes(yBuf[:])
		// RFC 9679 §4.2 EC2 canonical thumbprint members: kty (1), crv (-1), x (-2), y (-3).
		canonical = map[int64]any{
			1:  int64(2),
			-1: int64(1),
			-2: xBuf[:],
			-3: yBuf[:],
		}
	case ed25519.PublicKey:
		if len(k) != ed25519.PublicKeySize {
			return zero, ErrInvalidCWT
		}
		// RFC 9679 §4.1 OKP canonical thumbprint members: kty (1), crv (-1), x (-2).
		canonical = map[int64]any{
			1:  int64(1),
			-1: int64(6),
			-2: []byte(k),
		}
	default:
		return zero, ErrInvalidCWT
	}
	encoded, err := EncodeDeterministicCBOR(canonical)
	if err != nil {
		return zero, fmt.Errorf("%w: %v", ErrInvalidCWT, err)
	}
	return sha256.Sum256(encoded), nil
}

func resolveCWTHolderPublicKey(input any) (crypto.PublicKey, map[int64]any, error) {
	if m, ok := input.(*CBORMap); ok {
		pub, coseMap, err := parseMDOCDeviceCOSEKeyMap(m)
		if err != nil {
			return nil, nil, ErrInvalidCWT
		}
		return pub, coseMap, nil
	}
	if m, ok := input.(map[int64]any); ok {
		raw, err := EncodeDeterministicCBOR(m)
		if err != nil {
			return nil, nil, ErrInvalidCWT
		}
		pub, coseMap, err := resolveMDOCDevicePublicKey(raw)
		if err != nil {
			return nil, nil, ErrInvalidCWT
		}
		return pub, coseMap, nil
	}
	pub, coseMap, err := resolveMDOCDevicePublicKey(input)
	if err != nil {
		return nil, nil, ErrInvalidCWT
	}
	return pub, coseMap, nil
}

// SignCOSESign1Message signs payload as an RFC 9052 COSE_Sign1 structure using ES256 (-7, P-256)
// or EdDSA (-8, Ed25519), optionally wrapping the 4-element array in CBOR Tag 18 (0xd2).
func SignCOSESign1Message(signer crypto.Signer, keyID []byte, payload, externalAAD []byte, tagged bool) ([]byte, error) {
	return signCOSESign1WithExtraUnprotected(signer, keyID, nil, payload, externalAAD, tagged)
}

func signCOSESign1WithExtraUnprotected(
	signer crypto.Signer,
	keyID []byte,
	extraUnprotected map[int64]any,
	payload []byte,
	externalAAD []byte,
	tagged bool,
) ([]byte, error) {
	if signer == nil || len(payload) == 0 {
		return nil, ErrInvalidCWT
	}
	alg, err := coseAlgForSigner(signer)
	if err != nil {
		return nil, ErrInvalidCWT
	}
	protectedBytes, err := EncodeDeterministicCBOR(map[int64]any{1: alg})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCWT, err)
	}
	unprotected := make(map[int64]any, len(extraUnprotected)+1)
	for k, v := range extraUnprotected {
		unprotected[k] = v
	}
	if len(keyID) > 0 {
		unprotected[4] = bytes.Clone(keyID)
	}
	aad := externalAAD
	if aad == nil {
		aad = []byte{}
	}
	sigStructure, err := EncodeDeterministicCBOR([]any{
		"Signature1",
		protectedBytes,
		aad,
		payload,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCWT, err)
	}

	var sigBytes []byte
	switch alg {
	case COSEAlgES256:
		ecPriv, ok := signer.(*ecdsa.PrivateKey)
		if !ok || ecPriv == nil || ecPriv.Curve != elliptic.P256() {
			return nil, ErrInvalidCWT
		}
		sum := sha256.Sum256(sigStructure)
		rInt, sInt, err := ecdsa.Sign(rand.Reader, ecPriv, sum[:])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidCWT, err)
		}
		sigBytes = make([]byte, 64)
		rInt.FillBytes(sigBytes[0:32])
		sInt.FillBytes(sigBytes[32:64])
	case COSEAlgEdDSA:
		edPriv, ok := signer.(ed25519.PrivateKey)
		if !ok || len(edPriv) != ed25519.PrivateKeySize {
			return nil, ErrInvalidCWT
		}
		sigBytes = ed25519.Sign(edPriv, sigStructure)
	default:
		return nil, ErrInvalidCWT
	}

	var root any = []any{protectedBytes, unprotected, bytes.Clone(payload), sigBytes}
	if tagged {
		root = CBORTag{Number: CBORTagCOSESign1, Content: root}
	}
	return EncodeDeterministicCBOR(root)
}

// VerifyCOSESign1Message decodes and cryptographically verifies an RFC 9052 COSE_Sign1 byte slice
// (accepting optional outer CBOR Tag 61 CWT and/or Tag 18 COSE_Sign1 wrappers) against trustedKeys.
func VerifyCOSESign1Message(
	raw []byte,
	externalAAD []byte,
	trustedKeys []crypto.PublicKey,
) ([]byte, int64, []byte, *CBORMap, error) {
	if len(raw) == 0 || len(raw) > maxCWTWireBytes || len(trustedKeys) == 0 {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	decoded, err := DecodeCBOR(raw)
	if err != nil {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	unwrapped := unwrapCWTCBORTags(decoded)
	coseArr, ok := unwrapped.([]any)
	if !ok || len(coseArr) != 4 {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	protectedBytes, ok := coseArr[0].([]byte)
	if !ok || len(protectedBytes) == 0 {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	unprotMap, ok := coseArr[1].(*CBORMap)
	if !ok || unprotMap == nil {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	payloadBytes, ok := coseArr[2].([]byte)
	if !ok || len(payloadBytes) == 0 {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	sigBytes, ok := coseArr[3].([]byte)
	if !ok || len(sigBytes) != 64 {
		return nil, 0, nil, nil, ErrInvalidCWT
	}

	protDecoded, err := DecodeCBOR(protectedBytes)
	if err != nil {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	protMap, ok := protDecoded.(*CBORMap)
	if !ok || protMap == nil {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	// Reject unknown critical COSE headers (label 2 = crit).
	if _, hasCrit := protMap.GetInt(2); hasCrit {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	algVal, ok := protMap.GetInt(1)
	if !ok {
		return nil, 0, nil, nil, ErrInvalidCWT
	}
	alg, ok := cborAsInt64(algVal)
	if !ok || (alg != COSEAlgES256 && alg != COSEAlgEdDSA) {
		return nil, 0, nil, nil, ErrInvalidCWT
	}

	var kid []byte
	if kidVal, hasKID := protMap.GetInt(4); hasKID {
		if b, ok := kidVal.([]byte); ok {
			kid = bytes.Clone(b)
		}
	}
	if len(kid) == 0 {
		if kidVal, hasKID := unprotMap.GetInt(4); hasKID {
			if b, ok := kidVal.([]byte); ok {
				kid = bytes.Clone(b)
			}
		}
	}

	aad := externalAAD
	if aad == nil {
		aad = []byte{}
	}
	toBeSigned, err := EncodeDeterministicCBOR([]any{
		"Signature1",
		protectedBytes,
		aad,
		payloadBytes,
	})
	if err != nil {
		return nil, 0, nil, nil, ErrInvalidCWT
	}

	for _, key := range trustedKeys {
		switch alg {
		case COSEAlgES256:
			ecPub, ok := key.(*ecdsa.PublicKey)
			if !ok || ecPub == nil || ecPub.Curve != elliptic.P256() {
				continue
			}
			rInt := new(big.Int).SetBytes(sigBytes[0:32])
			sInt := new(big.Int).SetBytes(sigBytes[32:64])
			if rInt.Sign() <= 0 || sInt.Sign() <= 0 || rInt.Cmp(p256OrderN) >= 0 || sInt.Cmp(p256OrderN) >= 0 {
				continue
			}
			sum := sha256.Sum256(toBeSigned)
			if ecdsa.Verify(ecPub, sum[:], rInt, sInt) {
				return bytes.Clone(payloadBytes), alg, kid, unprotMap, nil
			}
		case COSEAlgEdDSA:
			edPub, ok := key.(ed25519.PublicKey)
			if !ok || len(edPub) != ed25519.PublicKeySize {
				continue
			}
			if ed25519.Verify(edPub, toBeSigned, sigBytes) {
				return bytes.Clone(payloadBytes), alg, kid, unprotMap, nil
			}
		}
	}
	return nil, 0, nil, nil, ErrInvalidCWT
}

func unwrapCWTCBORTags(v any) any {
	cur := v
	for i := 0; i < 4; i++ {
		tag, ok := cur.(CBORTag)
		if !ok {
			break
		}
		if tag.Number != CBORTagCWT && tag.Number != CBORTagCOSESign1 {
			break
		}
		cur = tag.Content
	}
	return cur
}

// PoPCWTIssueOptions configures RFC 8392 / RFC 8747 Proof-of-Possession CWT issuance.
type PoPCWTIssueOptions struct {
	Issuer           string
	Subject          string
	Audience         string
	Scope            string
	CTI              []byte
	IssuedAt         time.Time
	NotBefore        time.Time
	ExpiresAt        time.Time
	TTL              time.Duration
	IssuerSigner     crypto.Signer
	IssuerKeyID      string
	HolderPublicKey  any // *ecdsa.PublicKey (P-256), ed25519.PublicKey, JWK map[string]any, or COSE_Key []byte
	ConfirmationMode CWTConfirmationMode
	WrapCBORTags     bool
	ExtraClaims      map[int64]any
}

// IssuedPoPCWT holds a signed RFC 8747 Proof-of-Possession CWT and its metadata.
type IssuedPoPCWT struct {
	Raw                   []byte
	Base64URL             string
	CTI                   []byte
	HolderKeyThumbprint   [32]byte
	ConfirmationMode      CWTConfirmationMode
	Algorithm             int64
	IssuedAt              time.Time
	ExpiresAt             time.Time
}

// IssuePoPCWT mints an RFC 8392 / RFC 8747 Proof-of-Possession CBOR Web Token (`CWT`) signed with
// ES256 (P-256) or EdDSA (Ed25519), embedding the holder's `COSE_Key` (`cnf: {1: COSE_Key}` per RFC 8747 §3.1)
// or RFC 9679 SHA-256 `COSE_Key` thumbprint (`cnf: {3: kid}` per RFC 8747 §3.3) inside claim 8 (`cnf`).
func IssuePoPCWT(opts PoPCWTIssueOptions) (*IssuedPoPCWT, error) {
	if opts.IssuerSigner == nil || opts.HolderPublicKey == nil {
		return nil, ErrInvalidCWT
	}
	iss := strings.TrimSpace(opts.Issuer)
	sub := strings.TrimSpace(opts.Subject)
	if iss == "" || sub == "" {
		return nil, fmt.Errorf("%w: issuer and subject are required", ErrInvalidCWT)
	}
	holderPub, holderCOSEMap, err := resolveCWTHolderPublicKey(opts.HolderPublicKey)
	if err != nil {
		return nil, err
	}
	thumbprint, err := ComputeCOSEKeyThumbprint(holderPub)
	if err != nil {
		return nil, err
	}

	iat := opts.IssuedAt.UTC()
	if iat.IsZero() {
		iat = time.Now().UTC()
	}
	exp := opts.ExpiresAt.UTC()
	if exp.IsZero() {
		ttl := opts.TTL
		if ttl <= 0 {
			ttl = defaultCWTTTL
		}
		exp = iat.Add(ttl)
	}
	if !exp.After(iat) {
		return nil, fmt.Errorf("%w: exp must be after iat", ErrInvalidCWT)
	}

	cti := bytes.Clone(opts.CTI)
	if len(cti) == 0 {
		cti = make([]byte, 16)
		if _, err := rand.Read(cti); err != nil {
			return nil, fmt.Errorf("%w: csprng failure: %v", ErrInvalidCWT, err)
		}
	}

	mode := opts.ConfirmationMode
	if mode == "" {
		mode = CWTConfirmationCOSEKey
	}
	var cnfMap map[int64]any
	switch mode {
	case CWTConfirmationCOSEKey:
		cnfMap = map[int64]any{
			CWTCnfCOSEKey: holderCOSEMap,
		}
	case CWTConfirmationKeyID:
		cnfMap = map[int64]any{
			CWTCnfKeyID: bytes.Clone(thumbprint[:]),
		}
	default:
		return nil, fmt.Errorf("%w: unsupported confirmation mode %q", ErrInvalidCWT, mode)
	}

	claims := make(map[int64]any, 8+len(opts.ExtraClaims))
	for k, v := range opts.ExtraClaims {
		claims[k] = v
	}
	claims[CWTClaimIss] = iss
	claims[CWTClaimSub] = sub
	if aud := strings.TrimSpace(opts.Audience); aud != "" {
		claims[CWTClaimAud] = aud
	}
	claims[CWTClaimExp] = exp.Unix()
	if !opts.NotBefore.IsZero() {
		claims[CWTClaimNBF] = opts.NotBefore.UTC().Unix()
	}
	claims[CWTClaimIAT] = iat.Unix()
	claims[CWTClaimCTI] = cti
	claims[CWTClaimCnf] = cnfMap
	if scope := strings.TrimSpace(opts.Scope); scope != "" {
		claims[CWTClaimScope] = scope
	}

	payloadBytes, err := EncodeDeterministicCBOR(claims)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCWT, err)
	}
	var kidBytes []byte
	if trimmedKID := strings.TrimSpace(opts.IssuerKeyID); trimmedKID != "" {
		kidBytes = []byte(trimmedKID)
	}
	coseBytes, err := SignCOSESign1Message(opts.IssuerSigner, kidBytes, payloadBytes, nil, opts.WrapCBORTags)
	if err != nil {
		return nil, err
	}
	if opts.WrapCBORTags {
		decodedCOSE, decErr := DecodeCBOR(coseBytes)
		if decErr != nil {
			return nil, decErr
		}
		coseBytes, err = EncodeDeterministicCBOR(CBORTag{Number: CBORTagCWT, Content: decodedCOSE})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidCWT, err)
		}
	}
	alg, _ := coseAlgForSigner(opts.IssuerSigner)
	return &IssuedPoPCWT{
		Raw:                 coseBytes,
		Base64URL:           base64.RawURLEncoding.EncodeToString(coseBytes),
		CTI:                 cti,
		HolderKeyThumbprint: thumbprint,
		ConfirmationMode:    mode,
		Algorithm:           alg,
		IssuedAt:            iat,
		ExpiresAt:           exp,
	}, nil
}

// CWTPoPReplayCache deduplicates CWT-PoP presentations by PoP `cti` and `(cwt_cti, nonce)` within a bounded ring.
type CWTPoPReplayCache struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[string]time.Time
}

// NewCWTPoPReplayCache constructs a bounded, thread-safe anti-replay cache for RFC 8747 CWT-PoP presentations.
func NewCWTPoPReplayCache(maxEntries int) *CWTPoPReplayCache {
	if maxEntries <= 0 {
		maxEntries = defaultCWTPoPReplayMaxItems
	}
	return &CWTPoPReplayCache{
		maxEntries: maxEntries,
		entries:    make(map[string]time.Time),
	}
}

// CheckAndRecord atomically returns false if key is already active at now, or records it until expiresAt and returns true.
func (c *CWTPoPReplayCache) CheckAndRecord(key string, now, expiresAt time.Time) bool {
	if c == nil || key == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if exp, exists := c.entries[key]; exists && now.Before(exp) {
		return false
	}
	if len(c.entries) >= c.maxEntries {
		for k, exp := range c.entries {
			if !now.Before(exp) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxEntries {
			var oldestKey string
			var oldestExp time.Time
			for k, exp := range c.entries {
				if oldestKey == "" || exp.Before(oldestExp) {
					oldestKey = k
					oldestExp = exp
				}
			}
			if oldestKey != "" {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[key] = expiresAt
	return true
}

// CWTPoPPresentationOptions configures holder generation of an audience-, nonce-, HTTP-method/URI-,
// and timestamp-bound RFC 8747 CWT-PoP presentation.
type CWTPoPPresentationOptions struct {
	CWT                []byte
	CWTBase64URL       string
	HolderSigner       crypto.Signer
	Audience           string
	Nonce              string
	HTTPMethod         string
	TargetURI          string
	CTI                []byte
	IssuedAt           time.Time
	TTL                time.Duration
	DetachCWT          bool
	IncludeHolderCOSEKey bool
}

// CWTPoPPresentation contains a signed RFC 8747 CWT-PoP presentation and its bound digests.
type CWTPoPPresentation struct {
	Raw         []byte
	Base64URL   string
	CTI         []byte
	CWTSHA256   [32]byte
	IssuedAt    time.Time
	ExpiresAt   time.Time
	TargetURI   string
	HTTPMethod  string
}

// CanonicalizeCWTPoPTargetURI normalizes an HTTP(S) target URI to `scheme://host[:port]/path`
// (stripping query and fragment per RFC 9449 §4.2) for deterministic CWT-PoP binding across Go and JS.
func CanonicalizeCWTPoPTargetURI(rawURI string) (string, error) {
	trimmed := strings.TrimSpace(rawURI)
	if trimmed == "" {
		return "", ErrInvalidCWTPoP
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("%w: invalid target URI", ErrInvalidCWTPoP)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", fmt.Errorf("%w: unsupported target URI scheme %q", ErrInvalidCWTPoP, parsed.Scheme)
	}
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	u := url.URL{
		Scheme: scheme,
		Host:   strings.ToLower(parsed.Host),
		Path:   path,
	}
	// Preserve exact escaped path when RawPath was supplied.
	return scheme + "://" + u.Host + path, nil
}

// CreateCWTPoPPresentation signs an RFC 8747 CWT-PoP `COSE_Sign1` presentation bound to the SHA-256
// digest of the issuer CWT, target audience, verifier nonce, HTTP method, canonical target URI, and timestamp.
func CreateCWTPoPPresentation(opts CWTPoPPresentationOptions) (*CWTPoPPresentation, error) {
	if opts.HolderSigner == nil {
		return nil, ErrInvalidCWTPoP
	}
	cwtBytes := bytes.Clone(opts.CWT)
	if len(cwtBytes) == 0 && strings.TrimSpace(opts.CWTBase64URL) != "" {
		decoded, err := decodeBase64URLBounded(opts.CWTBase64URL, maxCWTWireBytes)
		if err != nil {
			return nil, ErrInvalidCWTPoP
		}
		cwtBytes = decoded
	}
	if len(cwtBytes) == 0 || len(cwtBytes) > maxCWTWireBytes {
		return nil, ErrInvalidCWTPoP
	}
	aud := strings.TrimSpace(opts.Audience)
	if aud == "" {
		return nil, fmt.Errorf("%w: audience is required", ErrInvalidCWTPoP)
	}

	var normMethod, normURI string
	if strings.TrimSpace(opts.HTTPMethod) != "" {
		normMethod = strings.ToUpper(strings.TrimSpace(opts.HTTPMethod))
	}
	if strings.TrimSpace(opts.TargetURI) != "" {
		var err error
		normURI, err = CanonicalizeCWTPoPTargetURI(opts.TargetURI)
		if err != nil {
			return nil, err
		}
	}

	iat := opts.IssuedAt.UTC()
	if iat.IsZero() {
		iat = time.Now().UTC()
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultCWTPoPTTL
	}
	exp := iat.Add(ttl)

	popCTI := bytes.Clone(opts.CTI)
	if len(popCTI) == 0 {
		popCTI = make([]byte, 16)
		if _, err := rand.Read(popCTI); err != nil {
			return nil, fmt.Errorf("%w: csprng failure: %v", ErrInvalidCWTPoP, err)
		}
	}

	cwtSum := sha256.Sum256(cwtBytes)
	entries := []CBORMapEntry{
		{Key: CWTClaimAud, Value: aud},
		{Key: CWTClaimExp, Value: exp.Unix()},
		{Key: CWTClaimIAT, Value: iat.Unix()},
		{Key: CWTClaimCTI, Value: popCTI},
		{Key: "cwt_sha256", Value: cwtSum[:]},
	}
	if !opts.DetachCWT {
		entries = append(entries, CBORMapEntry{Key: "cwt", Value: cwtBytes})
	}
	if nonce := strings.TrimSpace(opts.Nonce); nonce != "" {
		entries = append(entries, CBORMapEntry{Key: "nonce", Value: nonce})
	}
	if normMethod != "" {
		entries = append(entries, CBORMapEntry{Key: "htm", Value: normMethod})
	}
	if normURI != "" {
		entries = append(entries, CBORMapEntry{Key: "htu", Value: normURI})
	}

	popPayloadBytes, err := EncodeDeterministicCBOR(&CBORMap{Entries: entries})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCWTPoP, err)
	}

	holderThumbprint, err := ComputeCOSEKeyThumbprint(opts.HolderSigner.Public())
	if err != nil {
		return nil, ErrInvalidCWTPoP
	}
	var extraUnprot map[int64]any
	if opts.IncludeHolderCOSEKey {
		_, holderCOSEMap, err := resolveCWTHolderPublicKey(opts.HolderSigner.Public())
		if err != nil {
			return nil, err
		}
		extraUnprot = map[int64]any{
			COSEUnprotectedHeaderHolderCOSEKey: holderCOSEMap,
		}
	}

	signedBytes, err := signCOSESign1WithExtraUnprotected(
		opts.HolderSigner,
		holderThumbprint[:],
		extraUnprot,
		popPayloadBytes,
		nil,
		false,
	)
	if err != nil {
		return nil, ErrInvalidCWTPoP
	}

	return &CWTPoPPresentation{
		Raw:        signedBytes,
		Base64URL:  base64.RawURLEncoding.EncodeToString(signedBytes),
		CTI:        popCTI,
		CWTSHA256:  cwtSum,
		IssuedAt:   iat,
		ExpiresAt:  exp,
		TargetURI:  normURI,
		HTTPMethod: normMethod,
	}, nil
}

// CWTPoPVerifyOptions configures Relying Party / Resource Server verification of an RFC 8747 CWT-PoP presentation.
type CWTPoPVerifyOptions struct {
	TrustedIssuerKeys     []crypto.PublicKey
	TrustedIssuerJWKs     []map[string]any
	ExpectedIssuer        string
	ExpectedCWTAudience   string
	ExpectedAudience      string
	ExpectedNonce         string
	ExpectedHTTPMethod    string
	ExpectedTargetURI     string
	DetachedCWT           []byte
	KnownHolderPublicKeys []crypto.PublicKey // Optional lookup ring when CWT uses `cnf: {3: kid}` without embedded key
	ReplayCache           *CWTPoPReplayCache
	Now                   func() time.Time
	ClockSkew             time.Duration
	MaxPoPAge             time.Duration
}

// VerifiedCWTPoPPresentation contains the verified CWT and PoP metadata extracted from a valid presentation.
type VerifiedCWTPoPPresentation struct {
	Issuer              string
	Subject             string
	CWTAudience         string
	Scope               string
	CWTCTI              []byte
	PoPCTI              []byte
	PresentationAud     string
	Nonce               string
	HTTPMethod          string
	TargetURI           string
	HolderKeyThumbprint [32]byte
	HolderPublicKey     crypto.PublicKey
	IssuerAlgorithm     int64
	HolderAlgorithm     int64
	CWTIssuedAt         time.Time
	CWTExpiresAt        time.Time
	PoPIssuedAt         time.Time
	PoPExpiresAt        time.Time
	CWTClaims           *CBORMap
}

// VerifyCWTPoPPresentation verifies both the issuer CWT signature/claims and the holder's COSE_Sign1 PoP
// signature, enforcing `cnf` key confirmation (`{1: COSE_Key}` or `{3: kid}`), `cwt_sha256` digest binding,
// audience, nonce, HTTP method, canonical target URI, expiry, and replay deduplication.
func VerifyCWTPoPPresentation(presentationBytes []byte, opts CWTPoPVerifyOptions) (*VerifiedCWTPoPPresentation, error) {
	if len(presentationBytes) == 0 || len(presentationBytes) > maxCWTWireBytes {
		return nil, ErrInvalidCWTPoP
	}
	issuerKeys, err := collectMDOCTrustedIssuerKeys(opts.TrustedIssuerKeys, opts.TrustedIssuerJWKs)
	if err != nil || len(issuerKeys) == 0 {
		return nil, ErrInvalidCWT
	}

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	skew := opts.ClockSkew
	if skew <= 0 {
		skew = defaultCWTClockSkew
	}
	maxPoPAge := opts.MaxPoPAge
	if maxPoPAge <= 0 {
		maxPoPAge = 5 * time.Minute
	}

	// Step 1: Parse outer PoP COSE_Sign1 structure to extract embedded/detached CWT bytes BEFORE trusting payload.
	outerDecoded, err := DecodeCBOR(presentationBytes)
	if err != nil {
		return nil, ErrInvalidCWTPoP
	}
	outerArr, ok := unwrapCWTCBORTags(outerDecoded).([]any)
	if !ok || len(outerArr) != 4 {
		return nil, ErrInvalidCWTPoP
	}
	outerUnprot, ok := outerArr[1].(*CBORMap)
	if !ok || outerUnprot == nil {
		return nil, ErrInvalidCWTPoP
	}
	rawPoPPayload, ok := outerArr[2].([]byte)
	if !ok || len(rawPoPPayload) == 0 {
		return nil, ErrInvalidCWTPoP
	}
	popMapDecoded, err := DecodeCBOR(rawPoPPayload)
	if err != nil {
		return nil, ErrInvalidCWTPoP
	}
	popMap, ok := popMapDecoded.(*CBORMap)
	if !ok || popMap == nil {
		return nil, ErrInvalidCWTPoP
	}

	var cwtBytes []byte
	if cwtVal, hasEmbedded := popMap.GetString("cwt"); hasEmbedded {
		b, ok := cwtVal.([]byte)
		if !ok || len(b) == 0 {
			return nil, ErrInvalidCWTPoP
		}
		if len(opts.DetachedCWT) > 0 && !bytes.Equal(b, opts.DetachedCWT) {
			return nil, ErrInvalidCWTPoP
		}
		cwtBytes = b
	} else if len(opts.DetachedCWT) > 0 {
		cwtBytes = opts.DetachedCWT
	} else {
		return nil, fmt.Errorf("%w: missing CWT in presentation", ErrInvalidCWTPoP)
	}

	// Step 2: Cryptographically verify the issuer CWT FIRST so untrusted CWT `cnf` keys are never used.
	cwtPayloadBytes, issuerAlg, _, _, err := VerifyCOSESign1Message(cwtBytes, nil, issuerKeys)
	if err != nil {
		return nil, ErrInvalidCWT
	}
	cwtClaimsDecoded, err := DecodeCBOR(cwtPayloadBytes)
	if err != nil {
		return nil, ErrInvalidCWT
	}
	cwtClaims, ok := cwtClaimsDecoded.(*CBORMap)
	if !ok || cwtClaims == nil {
		return nil, ErrInvalidCWT
	}

	iss, _ := cborGetStringClaim(cwtClaims, CWTClaimIss)
	sub, _ := cborGetStringClaim(cwtClaims, CWTClaimSub)
	cwtAud, _ := cborGetStringClaim(cwtClaims, CWTClaimAud)
	scope, _ := cborGetStringClaim(cwtClaims, CWTClaimScope)
	cwtCTI, _ := getCBORBytes(cwtClaims, CWTClaimCTI)

	if strings.TrimSpace(iss) == "" || strings.TrimSpace(sub) == "" {
		return nil, ErrInvalidCWT
	}
	if expIss := strings.TrimSpace(opts.ExpectedIssuer); expIss != "" {
		if subtle.ConstantTimeCompare([]byte(iss), []byte(expIss)) != 1 {
			return nil, fmt.Errorf("%w: CWT issuer mismatch", ErrInvalidCWT)
		}
	}
	if expCWTAud := strings.TrimSpace(opts.ExpectedCWTAudience); expCWTAud != "" {
		if subtle.ConstantTimeCompare([]byte(cwtAud), []byte(expCWTAud)) != 1 {
			return nil, fmt.Errorf("%w: CWT audience mismatch", ErrInvalidCWT)
		}
	}

	cwtExpUnix, hasCWTExp := cborGetInt64Claim(cwtClaims, CWTClaimExp)
	if !hasCWTExp {
		return nil, fmt.Errorf("%w: CWT missing exp claim", ErrInvalidCWT)
	}
	cwtExp := time.Unix(cwtExpUnix, 0).UTC()
	if now.After(cwtExp.Add(skew)) {
		return nil, ErrExpiredCWT
	}
	if cwtNBFUnix, hasNBF := cborGetInt64Claim(cwtClaims, CWTClaimNBF); hasNBF {
		if now.Add(skew).Before(time.Unix(cwtNBFUnix, 0).UTC()) {
			return nil, ErrExpiredCWT
		}
	}
	var cwtIAT time.Time
	if cwtIATUnix, hasIAT := cborGetInt64Claim(cwtClaims, CWTClaimIAT); hasIAT {
		cwtIAT = time.Unix(cwtIATUnix, 0).UTC()
		if cwtIAT.After(now.Add(skew)) {
			return nil, ErrExpiredCWT
		}
	}

	// Step 3: Resolve the confirmed holder public key from CWT claim 8 (`cnf`).
	cnfVal, hasCnf := cwtClaims.GetInt(CWTClaimCnf)
	if !hasCnf {
		return nil, fmt.Errorf("%w: CWT missing cnf claim (8)", ErrInvalidCWTPoP)
	}
	cnfMap, ok := cnfVal.(*CBORMap)
	if !ok || cnfMap == nil {
		return nil, ErrInvalidCWTPoP
	}

	confirmedHolderKey, holderThumbprint, err := extractConfirmedHolderKey(cnfMap, outerUnprot, opts.KnownHolderPublicKeys)
	if err != nil {
		return nil, err
	}

	// Step 4: Cryptographically verify the outer PoP COSE_Sign1 using ONLY the confirmed holder key!
	verifiedPoPPayload, holderAlg, _, _, err := VerifyCOSESign1Message(
		presentationBytes,
		nil,
		[]crypto.PublicKey{confirmedHolderKey},
	)
	if err != nil || !bytes.Equal(verifiedPoPPayload, rawPoPPayload) {
		return nil, fmt.Errorf("%w: holder PoP signature verification failed", ErrInvalidCWTPoP)
	}

	// Step 5: Verify `cwt_sha256` digest binding in constant time.
	claimedDigestVal, hasDigest := popMap.GetString("cwt_sha256")
	if !hasDigest {
		return nil, fmt.Errorf("%w: missing cwt_sha256 binding", ErrInvalidCWTPoP)
	}
	claimedDigest, ok := claimedDigestVal.([]byte)
	actualCWTDigest := sha256.Sum256(cwtBytes)
	if !ok || len(claimedDigest) != sha256.Size || subtle.ConstantTimeCompare(claimedDigest, actualCWTDigest[:]) != 1 {
		return nil, fmt.Errorf("%w: cwt_sha256 digest mismatch", ErrInvalidCWTPoP)
	}

	// Step 6: Verify PoP audience, nonce, HTTP method, canonical target URI, and freshness.
	popAud, _ := cborGetStringClaim(popMap, CWTClaimAud)
	if expAud := strings.TrimSpace(opts.ExpectedAudience); expAud != "" {
		if subtle.ConstantTimeCompare([]byte(popAud), []byte(expAud)) != 1 {
			return nil, fmt.Errorf("%w: PoP audience mismatch", ErrInvalidCWTPoP)
		}
	} else if strings.TrimSpace(popAud) == "" {
		return nil, fmt.Errorf("%w: PoP missing audience", ErrInvalidCWTPoP)
	}

	var popNonce string
	if nv, ok := popMap.GetString("nonce"); ok {
		if ns, ok := nv.(string); ok {
			popNonce = ns
		}
	}
	if expNonce := strings.TrimSpace(opts.ExpectedNonce); expNonce != "" {
		if subtle.ConstantTimeCompare([]byte(popNonce), []byte(expNonce)) != 1 {
			return nil, fmt.Errorf("%w: PoP nonce mismatch", ErrInvalidCWTPoP)
		}
	}

	var popMethod string
	if mv, ok := popMap.GetString("htm"); ok {
		if ms, ok := mv.(string); ok {
			popMethod = ms
		}
	}
	if expMethod := strings.ToUpper(strings.TrimSpace(opts.ExpectedHTTPMethod)); expMethod != "" {
		if subtle.ConstantTimeCompare([]byte(strings.ToUpper(popMethod)), []byte(expMethod)) != 1 {
			return nil, fmt.Errorf("%w: PoP HTTP method mismatch", ErrInvalidCWTPoP)
		}
	}

	var popURI string
	if uv, ok := popMap.GetString("htu"); ok {
		if us, ok := uv.(string); ok {
			popURI = us
		}
	}
	if strings.TrimSpace(opts.ExpectedTargetURI) != "" {
		normExpectedURI, err := CanonicalizeCWTPoPTargetURI(opts.ExpectedTargetURI)
		if err != nil {
			return nil, err
		}
		normActualURI, err := CanonicalizeCWTPoPTargetURI(popURI)
		if err != nil || subtle.ConstantTimeCompare([]byte(normActualURI), []byte(normExpectedURI)) != 1 {
			return nil, fmt.Errorf("%w: PoP target URI mismatch", ErrInvalidCWTPoP)
		}
		popURI = normActualURI
	}

	popIATUnix, hasPoPIAT := cborGetInt64Claim(popMap, CWTClaimIAT)
	popExpUnix, hasPoPExp := cborGetInt64Claim(popMap, CWTClaimExp)
	if !hasPoPIAT || !hasPoPExp || popExpUnix <= popIATUnix {
		return nil, fmt.Errorf("%w: PoP missing or invalid iat/exp", ErrInvalidCWTPoP)
	}
	popIAT := time.Unix(popIATUnix, 0).UTC()
	popExp := time.Unix(popExpUnix, 0).UTC()
	if popIAT.After(now.Add(skew)) || now.Sub(popIAT) > maxPoPAge+skew || now.After(popExp.Add(skew)) {
		return nil, ErrExpiredCWT
	}

	popCTI, hasPoPCTI := getCBORBytes(popMap, CWTClaimCTI)
	if !hasPoPCTI || len(popCTI) < 8 {
		return nil, fmt.Errorf("%w: PoP cti/jti must be at least 8 bytes", ErrInvalidCWTPoP)
	}

	// Step 7: Replay cache deduplication over PoP `cti` AND `(cwt_cti, nonce)` when ReplayCache is provided.
	if opts.ReplayCache != nil {
		replayExp := popExp.Add(skew)
		popKey := "pop_cti:" + hex.EncodeToString(holderThumbprint[:]) + ":" + hex.EncodeToString(popCTI)
		if !opts.ReplayCache.CheckAndRecord(popKey, now, replayExp) {
			return nil, ErrCWTPoPReplay
		}
		if len(cwtCTI) > 0 && popNonce != "" {
			nonceKey := "cwt_nonce:" + hex.EncodeToString(cwtCTI) + ":" + popNonce
			if !opts.ReplayCache.CheckAndRecord(nonceKey, now, replayExp) {
				return nil, ErrCWTPoPReplay
			}
		}
	}

	return &VerifiedCWTPoPPresentation{
		Issuer:              iss,
		Subject:             sub,
		CWTAudience:         cwtAud,
		Scope:               scope,
		CWTCTI:              bytes.Clone(cwtCTI),
		PoPCTI:              bytes.Clone(popCTI),
		PresentationAud:     popAud,
		Nonce:               popNonce,
		HTTPMethod:          popMethod,
		TargetURI:           popURI,
		HolderKeyThumbprint: holderThumbprint,
		HolderPublicKey:     confirmedHolderKey,
		IssuerAlgorithm:     issuerAlg,
		HolderAlgorithm:     holderAlg,
		CWTIssuedAt:         cwtIAT,
		CWTExpiresAt:        cwtExp,
		PoPIssuedAt:         popIAT,
		PoPExpiresAt:        popExp,
		CWTClaims:           cwtClaims,
	}, nil
}

func extractConfirmedHolderKey(
	cnfMap *CBORMap,
	outerUnprot *CBORMap,
	knownKeys []crypto.PublicKey,
) (crypto.PublicKey, [32]byte, error) {
	var zero [32]byte
	if coseKeyVal, hasCOSEKey := cnfMap.GetInt(CWTCnfCOSEKey); hasCOSEKey {
		coseKeyMap, ok := coseKeyVal.(*CBORMap)
		if !ok || coseKeyMap == nil {
			return nil, zero, ErrInvalidCWTPoP
		}
		pub, _, err := parseMDOCDeviceCOSEKeyMap(coseKeyMap)
		if err != nil {
			return nil, zero, ErrInvalidCWTPoP
		}
		thumb, err := ComputeCOSEKeyThumbprint(pub)
		if err != nil {
			return nil, zero, ErrInvalidCWTPoP
		}
		if kidBytes, hasKID := getCBORBytes(cnfMap, CWTCnfKeyID); hasKID {
			if len(kidBytes) != 32 || subtle.ConstantTimeCompare(kidBytes, thumb[:]) != 1 {
				return nil, zero, ErrInvalidCWTPoP
			}
		}
		return pub, thumb, nil
	}

	if kidBytes, hasKID := getCBORBytes(cnfMap, CWTCnfKeyID); hasKID && len(kidBytes) == 32 {
		// Check known holder keys first, then check unprotected header holder COSE_Key (verified via SHA-256 == kid).
		for _, candidate := range knownKeys {
			if candidate == nil {
				continue
			}
			thumb, err := ComputeCOSEKeyThumbprint(candidate)
			if err == nil && subtle.ConstantTimeCompare(kidBytes, thumb[:]) == 1 {
				return candidate, thumb, nil
			}
		}
		if hdrVal, hasHdrKey := outerUnprot.GetInt(COSEUnprotectedHeaderHolderCOSEKey); hasHdrKey {
			if hdrMap, ok := hdrVal.(*CBORMap); ok && hdrMap != nil {
				pub, _, err := parseMDOCDeviceCOSEKeyMap(hdrMap)
				if err == nil {
					thumb, err := ComputeCOSEKeyThumbprint(pub)
					if err == nil && subtle.ConstantTimeCompare(kidBytes, thumb[:]) == 1 {
						return pub, thumb, nil
					}
				}
			}
		}
		return nil, zero, fmt.Errorf("%w: unable to resolve holder key matching cnf kid thumbprint", ErrInvalidCWTPoP)
	}

	return nil, zero, fmt.Errorf("%w: unsupported cnf structure", ErrInvalidCWTPoP)
}

func cborGetStringClaim(m *CBORMap, key int64) (string, bool) {
	v, ok := m.GetInt(key)
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func cborGetInt64Claim(m *CBORMap, key int64) (int64, bool) {
	v, ok := m.GetInt(key)
	if !ok {
		return 0, false
	}
	return cborAsInt64(v)
}

// ============================================================================
// 2. OAuth 2.0 JARM (JWT-Secured Authorization Response Mode, FAPI 2.0)
// ============================================================================

// Standard OpenID FAPI 2.0 / OAuth 2.0 JARM `response_mode` & algorithm constants.
const (
	JARMResponseModeQueryJWT    = "query.jwt"
	JARMResponseModeFragmentJWT = "fragment.jwt"
	JARMResponseModeFormPostJWT = "form_post.jwt"
	JARMResponseModeJWT         = "jwt"

	JARMSigningAlgES256 = "ES256"
	JARMSigningAlgEdDSA = "EdDSA"
	JARMDefaultTyp      = "oauth-authz-resp+jwt"

	defaultJARMTTL             = 10 * time.Minute
	maxJARMTTL                 = 15 * time.Minute
	maxJARMTokenBytes          = 16 * 1024
	defaultJARMReplayMaxItems  = 16384
)

// JARMReplayCache enforces single-use `jti` anti-replay on OAuth 2.0 JARM authorization response JWTs.
type JARMReplayCache struct {
	inner *CWTPoPReplayCache
}

// NewJARMReplayCache constructs a bounded, thread-safe single-use `jti` replay cache for JARM responses.
func NewJARMReplayCache(maxEntries int) *JARMReplayCache {
	if maxEntries <= 0 {
		maxEntries = defaultJARMReplayMaxItems
	}
	return &JARMReplayCache{inner: NewCWTPoPReplayCache(maxEntries)}
}

// CheckAndRecord returns false if `(issuer, jti)` was already consumed before expiresAt.
func (c *JARMReplayCache) CheckAndRecord(issuer, jti string, now, expiresAt time.Time) bool {
	if c == nil || c.inner == nil || issuer == "" || jti == "" {
		return false
	}
	return c.inner.CheckAndRecord(issuer+"|"+jti, now, expiresAt)
}

// JARMClaims represents the signed payload claims of an OAuth 2.0 JARM authorization response JWT.
type JARMClaims struct {
	Issuer           string `json:"iss"`
	Audience         string `json:"aud"`
	ExpiresAt        int64  `json:"exp"`
	IssuedAt         int64  `json:"iat"`
	NotBefore        int64  `json:"nbf,omitempty"`
	JTI              string `json:"jti"`
	State            string `json:"state,omitempty"`
	Code             string `json:"code,omitempty"`
	Scope            string `json:"scope,omitempty"`
	Error            string `json:"error,omitempty"`
	ErrorDescription string `json:"error_description,omitempty"`
	ErrorURI         string `json:"error_uri,omitempty"`
}

// JARMIssueOptions configures issuance of an OAuth 2.0 JARM signed authorization response.
type JARMIssueOptions struct {
	Issuer           string
	ClientID         string
	RedirectURI      string
	ResponseMode     string // "query.jwt", "fragment.jwt", "form_post.jwt", or "jwt"
	ResponseType     string // Optional hint when ResponseMode == "jwt" (defaults to "code" -> "query.jwt")
	State            string
	Code             string
	Scope            string
	Error            string
	ErrorDescription string
	ErrorURI         string
	JTI              string
	IssuedAt         time.Time
	TTL              time.Duration
	Signer           crypto.Signer
	KeyID            string
	Typ              string
}

// JARMAuthorizationResponse holds the signed JARM JWT and its mode-specific HTTP redirect or HTML form_post payload.
type JARMAuthorizationResponse struct {
	ResponseJWT   string
	ResponseMode  string
	EffectiveMode string
	RedirectURL   string
	FormPostHTML  string
	Algorithm     string
	Claims        JARMClaims
}

// WriteHTTP writes the JARM authorization response to w with `Cache-Control: no-store` (`302 Found` redirect
// for `query.jwt`/`fragment.jwt`, or `200 OK` auto-submitting `text/html` form for `form_post.jwt`).
func (r *JARMAuthorizationResponse) WriteHTTP(w http.ResponseWriter) error {
	if r == nil || w == nil || r.ResponseJWT == "" {
		return ErrInvalidJARMResponse
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	switch r.EffectiveMode {
	case JARMResponseModeQueryJWT, JARMResponseModeFragmentJWT:
		w.Header().Set("Location", r.RedirectURL)
		w.WriteHeader(http.StatusFound)
		return nil
	case JARMResponseModeFormPostJWT:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Frame-Options", "DENY")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(r.FormPostHTML))
		return err
	default:
		return ErrInvalidJARMResponse
	}
}

// IssueJARMAuthorizationResponse signs an OAuth 2.0 / FAPI 2.0 JARM authorization response (`ES256` or `EdDSA`)
// and builds the corresponding `query.jwt`, `fragment.jwt`, or `form_post.jwt` delivery artifact.
func IssueJARMAuthorizationResponse(opts JARMIssueOptions) (*JARMAuthorizationResponse, error) {
	if opts.Signer == nil {
		return nil, ErrInvalidJARMResponse
	}
	iss := strings.TrimSpace(opts.Issuer)
	clientID := strings.TrimSpace(opts.ClientID)
	redirectURI := strings.TrimSpace(opts.RedirectURI)
	if iss == "" || clientID == "" || redirectURI == "" {
		return nil, fmt.Errorf("%w: issuer, client_id, and redirect_uri are required", ErrInvalidJARMResponse)
	}

	parsedRedirect, err := validateSafeJARMRedirectURI(redirectURI)
	if err != nil {
		return nil, err
	}

	requestedMode := strings.ToLower(strings.TrimSpace(opts.ResponseMode))
	if requestedMode == "" {
		requestedMode = JARMResponseModeJWT
	}
	effectiveMode, err := resolveJARMEffectiveMode(requestedMode, opts.ResponseType)
	if err != nil {
		return nil, err
	}

	code := strings.TrimSpace(opts.Code)
	oauthErr := strings.TrimSpace(opts.Error)
	if (code == "" && oauthErr == "") || (code != "" && oauthErr != "") {
		return nil, fmt.Errorf("%w: exactly one of code or error must be set", ErrInvalidJARMResponse)
	}

	alg, err := jarmAlgForSigner(opts.Signer)
	if err != nil {
		return nil, err
	}

	iat := opts.IssuedAt.UTC()
	if iat.IsZero() {
		iat = time.Now().UTC()
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultJARMTTL
	}
	if ttl > maxJARMTTL {
		return nil, fmt.Errorf("%w: JARM TTL exceeds maximum %s", ErrInvalidJARMResponse, maxJARMTTL)
	}
	exp := iat.Add(ttl)

	jti := strings.TrimSpace(opts.JTI)
	if jti == "" {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, fmt.Errorf("%w: csprng failure: %v", ErrInvalidJARMResponse, err)
		}
		jti = base64.RawURLEncoding.EncodeToString(rnd[:])
	}

	claims := JARMClaims{
		Issuer:           iss,
		Audience:         clientID,
		ExpiresAt:        exp.Unix(),
		IssuedAt:         iat.Unix(),
		JTI:              jti,
		State:            opts.State,
		Code:             code,
		Scope:            strings.TrimSpace(opts.Scope),
		Error:            oauthErr,
		ErrorDescription: strings.TrimSpace(opts.ErrorDescription),
		ErrorURI:         strings.TrimSpace(opts.ErrorURI),
	}

	typ := strings.TrimSpace(opts.Typ)
	if typ == "" {
		typ = JARMDefaultTyp
	}
	hdr := map[string]string{
		"alg": alg,
		"typ": typ,
	}
	if kid := strings.TrimSpace(opts.KeyID); kid != "" {
		hdr["kid"] = kid
	}

	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidJARMResponse, err)
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidJARMResponse, err)
	}

	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payloadJSON)
	sigBytes, err := signJARMCompactInput(opts.Signer, alg, []byte(signingInput))
	if err != nil {
		return nil, err
	}
	compactJWT := signingInput + "." + base64.RawURLEncoding.EncodeToString(sigBytes)

	out := &JARMAuthorizationResponse{
		ResponseJWT:   compactJWT,
		ResponseMode:  requestedMode,
		EffectiveMode: effectiveMode,
		Algorithm:     alg,
		Claims:        claims,
	}

	switch effectiveMode {
	case JARMResponseModeQueryJWT:
		uCopy := *parsedRedirect
		q := uCopy.Query()
		q.Set("response", compactJWT)
		uCopy.RawQuery = q.Encode()
		out.RedirectURL = uCopy.String()

	case JARMResponseModeFragmentJWT:
		uCopy := *parsedRedirect
		fragVals := url.Values{}
		fragVals.Set("response", compactJWT)
		uCopy.Fragment = fragVals.Encode()
		out.RedirectURL = uCopy.String()

	case JARMResponseModeFormPostJWT:
		out.FormPostHTML = buildJARMFormPostHTML(parsedRedirect.String(), compactJWT)
	}

	return out, nil
}

func validateSafeJARMRedirectURI(rawURI string) (*url.URL, error) {
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme == "" {
		return nil, fmt.Errorf("%w: malformed redirect_uri", ErrInvalidJARMResponse)
	}
	scheme := strings.ToLower(u.Scheme)
	// Block XSS-injectable schemes (`javascript:`, `data:`, `vbscript:`, `file:`) while allowing https/http and custom mobile schemes.
	switch scheme {
	case "javascript", "data", "vbscript", "blob", "file":
		return nil, fmt.Errorf("%w: forbidden redirect_uri scheme %q", ErrInvalidJARMResponse, scheme)
	}
	if (scheme == "https" || scheme == "http") && u.Host == "" {
		return nil, fmt.Errorf("%w: redirect_uri missing host", ErrInvalidJARMResponse)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: redirect_uri must not contain a fragment", ErrInvalidJARMResponse)
	}
	return u, nil
}

func resolveJARMEffectiveMode(mode, responseType string) (string, error) {
	switch mode {
	case JARMResponseModeQueryJWT, JARMResponseModeFragmentJWT, JARMResponseModeFormPostJWT:
		return mode, nil
	case JARMResponseModeJWT:
		rtTokens := strings.Fields(strings.ToLower(strings.TrimSpace(responseType)))
		if slices.Contains(rtTokens, "token") || slices.Contains(rtTokens, "id_token") {
			return JARMResponseModeFragmentJWT, nil
		}
		return JARMResponseModeQueryJWT, nil
	default:
		return "", fmt.Errorf("%w: unsupported JARM response_mode %q", ErrInvalidJARMResponse, mode)
	}
}

func buildJARMFormPostHTML(actionURI, responseJWT string) string {
	escAction := html.EscapeString(actionURI)
	escJWT := html.EscapeString(responseJWT)
	return "<!DOCTYPE html>\n" +
		"<html lang=\"en\">\n" +
		"<head><meta charset=\"utf-8\"><title>Submitting Authorization Response</title></head>\n" +
		"<body onload=\"document.forms[0].submit()\">\n" +
		"<form method=\"post\" action=\"" + escAction + "\">\n" +
		"<input type=\"hidden\" name=\"response\" value=\"" + escJWT + "\"/>\n" +
		"<noscript><button type=\"submit\">Continue</button></noscript>\n" +
		"</form>\n" +
		"</body>\n" +
		"</html>"
}

func jarmAlgForSigner(signer crypto.Signer) (string, error) {
	switch k := signer.(type) {
	case *ecdsa.PrivateKey:
		if k == nil || k.Curve != elliptic.P256() {
			return "", ErrInvalidJARMResponse
		}
		return JARMSigningAlgES256, nil
	case ed25519.PrivateKey:
		if len(k) != ed25519.PrivateKeySize {
			return "", ErrInvalidJARMResponse
		}
		return JARMSigningAlgEdDSA, nil
	default:
		return "", ErrInvalidJARMResponse
	}
}

func signJARMCompactInput(signer crypto.Signer, alg string, signingInput []byte) ([]byte, error) {
	switch alg {
	case JARMSigningAlgES256:
		ecPriv, ok := signer.(*ecdsa.PrivateKey)
		if !ok || ecPriv == nil || ecPriv.Curve != elliptic.P256() {
			return nil, ErrInvalidJARMResponse
		}
		sum := sha256.Sum256(signingInput)
		rInt, sInt, err := ecdsa.Sign(rand.Reader, ecPriv, sum[:])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidJARMResponse, err)
		}
		sig := make([]byte, 64)
		rInt.FillBytes(sig[0:32])
		sInt.FillBytes(sig[32:64])
		return sig, nil
	case JARMSigningAlgEdDSA:
		edPriv, ok := signer.(ed25519.PrivateKey)
		if !ok || len(edPriv) != ed25519.PrivateKeySize {
			return nil, ErrInvalidJARMResponse
		}
		return ed25519.Sign(edPriv, signingInput), nil
	default:
		return nil, ErrInvalidJARMResponse
	}
}

// ExtractJARMResponseToken extracts a compact JARM `response` JWT from a callback URL (`query.jwt` or `fragment.jwt`)
// or URL-encoded form body (`form_post.jwt`), rejecting plain unsigned `?code=`/`?error=` downgrade parameters.
func ExtractJARMResponseToken(rawURLOrBody string, expectedMode string) (string, string, error) {
	trimmed := strings.TrimSpace(rawURLOrBody)
	if trimmed == "" || len(trimmed) > maxJARMTokenBytes*2 {
		return "", "", ErrInvalidJARMResponse
	}
	normExpected := strings.ToLower(strings.TrimSpace(expectedMode))

	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", "", ErrInvalidJARMResponse
		}
		qVals, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return "", "", ErrInvalidJARMResponse
		}
		fVals, err := url.ParseQuery(u.Fragment)
		if err != nil {
			return "", "", ErrInvalidJARMResponse
		}
		qResp := qVals.Get("response")
		fResp := fVals.Get("response")
		if qResp != "" && fResp != "" {
			return "", "", fmt.Errorf("%w: ambiguous response token in both query and fragment", ErrInvalidJARMResponse)
		}
		if qResp != "" {
			if normExpected != "" && normExpected != JARMResponseModeQueryJWT && normExpected != JARMResponseModeJWT {
				return "", "", fmt.Errorf("%w: expected %s but received query.jwt", ErrInvalidJARMResponse, normExpected)
			}
			return qResp, JARMResponseModeQueryJWT, nil
		}
		if fResp != "" {
			if normExpected != "" && normExpected != JARMResponseModeFragmentJWT && normExpected != JARMResponseModeJWT {
				return "", "", fmt.Errorf("%w: expected %s but received fragment.jwt", ErrInvalidJARMResponse, normExpected)
			}
			return fResp, JARMResponseModeFragmentJWT, nil
		}
		return "", "", fmt.Errorf("%w: missing JARM response parameter", ErrInvalidJARMResponse)
	}

	vals, err := url.ParseQuery(trimmed)
	if err == nil && vals.Get("response") != "" {
		if normExpected != "" && normExpected != JARMResponseModeFormPostJWT {
			return "", "", fmt.Errorf("%w: expected %s but received form_post.jwt", ErrInvalidJARMResponse, normExpected)
		}
		return vals.Get("response"), JARMResponseModeFormPostJWT, nil
	}
	return "", "", ErrInvalidJARMResponse
}

// JARMVerifyOptions configures Relying Party verification of an OAuth 2.0 JARM authorization response JWT.
type JARMVerifyOptions struct {
	TrustedIssuerKeys []crypto.PublicKey
	TrustedIssuerJWKs []map[string]any
	ExpectedIssuer    string
	ExpectedClientID  string
	ExpectedState     string
	ReplayCache       *JARMReplayCache
	Now               func() time.Time
	ClockSkew         time.Duration
	MaxLifetime       time.Duration
}

// VerifiedJARMResponse contains the verified header and claims of an OAuth 2.0 JARM response JWT.
type VerifiedJARMResponse struct {
	Claims      JARMClaims
	Algorithm   string
	KeyID       string
	Typ         string
	IsOAuthErr  bool
}

// IsError reports whether the authenticated JARM response carries an OAuth 2.0 error rather than an authorization code.
func (v *VerifiedJARMResponse) IsError() bool {
	return v != nil && v.IsOAuthErr
}

// RequireCode returns the verified authorization code, or an error if the JARM response carries an OAuth 2.0 error.
func (v *VerifiedJARMResponse) RequireCode() (string, error) {
	if v == nil {
		return "", ErrInvalidJARMResponse
	}
	if v.IsOAuthErr {
		if v.Claims.Error == "access_denied" {
			return "", fmt.Errorf("%w: %s", ErrAccessDenied, v.Claims.ErrorDescription)
		}
		return "", fmt.Errorf("%w: oauth error %q: %s", ErrInvalidJARMResponse, v.Claims.Error, v.Claims.ErrorDescription)
	}
	if v.Claims.Code == "" {
		return "", ErrInvalidJARMResponse
	}
	return v.Claims.Code, nil
}

// VerifyJARMAuthorizationResponse cryptographically verifies an OAuth 2.0 / FAPI 2.0 JARM compact JWT (`ES256` / `EdDSA`),
// enforcing exact `iss`, exact `aud == client_id`, constant-time `state` CSRF binding, expiry/lifetime bounds,
// and single-use `jti` anti-replay.
func VerifyJARMAuthorizationResponse(rawJWT string, opts JARMVerifyOptions) (*VerifiedJARMResponse, error) {
	trimmed := strings.TrimSpace(rawJWT)
	if trimmed == "" || len(trimmed) > maxJARMTokenBytes {
		return nil, ErrInvalidJARMResponse
	}
	expIss := strings.TrimSpace(opts.ExpectedIssuer)
	expClientID := strings.TrimSpace(opts.ExpectedClientID)
	if expIss == "" || expClientID == "" {
		return nil, fmt.Errorf("%w: ExpectedIssuer and ExpectedClientID are required", ErrInvalidJARMResponse)
	}

	trustedKeys, err := collectMDOCTrustedIssuerKeys(opts.TrustedIssuerKeys, opts.TrustedIssuerJWKs)
	if err != nil || len(trustedKeys) == 0 {
		return nil, ErrInvalidJARMResponse
	}

	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidJARMResponse
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrInvalidJARMResponse
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidJARMResponse
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != 64 {
		return nil, ErrInvalidJARMResponse
	}

	var hdr struct {
		Alg  string   `json:"alg"`
		Typ  string   `json:"typ"`
		KID  string   `json:"kid"`
		Crit []string `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, ErrInvalidJARMResponse
	}
	if len(hdr.Crit) > 0 {
		return nil, ErrInvalidJARMResponse
	}
	if hdr.Alg != JARMSigningAlgES256 && hdr.Alg != JARMSigningAlgEdDSA {
		return nil, fmt.Errorf("%w: unsupported or insecure alg %q", ErrInvalidJARMResponse, hdr.Alg)
	}
	normTyp := strings.ToLower(strings.TrimSpace(hdr.Typ))
	if normTyp != "" && normTyp != "jwt" && normTyp != JARMDefaultTyp {
		return nil, fmt.Errorf("%w: unexpected JARM typ %q", ErrInvalidJARMResponse, hdr.Typ)
	}

	signingInput := []byte(parts[0] + "." + parts[1])
	if !verifyJARMCompactSignature(hdr.Alg, signingInput, sigBytes, trustedKeys) {
		return nil, fmt.Errorf("%w: signature verification failed", ErrInvalidJARMResponse)
	}

	var rawMap map[string]any
	dec := json.NewDecoder(bytes.NewReader(payloadBytes))
	dec.UseNumber()
	if err := dec.Decode(&rawMap); err != nil {
		return nil, ErrInvalidJARMResponse
	}

	// Enforce exact `aud == client_id` (reject multi-element audience array confusion per FAPI 2.0 JARM).
	audStr, ok := extractExactSingleAudience(rawMap["aud"])
	if !ok || subtle.ConstantTimeCompare([]byte(audStr), []byte(expClientID)) != 1 {
		return nil, fmt.Errorf("%w: aud does not match client_id", ErrInvalidJARMResponse)
	}

	var claims JARMClaims
	// Normalize single-element `["client_id"]` before struct unmarshaling if needed.
	rawMap["aud"] = audStr
	normPayload, err := json.Marshal(rawMap)
	if err != nil {
		return nil, ErrInvalidJARMResponse
	}
	if err := json.Unmarshal(normPayload, &claims); err != nil {
		return nil, ErrInvalidJARMResponse
	}

	if subtle.ConstantTimeCompare([]byte(claims.Issuer), []byte(expIss)) != 1 {
		return nil, fmt.Errorf("%w: iss mismatch", ErrInvalidJARMResponse)
	}

	// Constant-time CSRF `state` verification: exact match required, including rejecting unsolicited state when ExpectedState == "".
	if subtle.ConstantTimeCompare([]byte(claims.State), []byte(opts.ExpectedState)) != 1 {
		return nil, ErrJARMStateMismatch
	}

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	skew := opts.ClockSkew
	if skew <= 0 {
		skew = defaultCWTClockSkew
	}
	maxLife := opts.MaxLifetime
	if maxLife <= 0 {
		maxLife = maxJARMTTL
	}

	if claims.ExpiresAt <= 0 || claims.IssuedAt <= 0 || claims.ExpiresAt <= claims.IssuedAt {
		return nil, fmt.Errorf("%w: missing or invalid iat/exp", ErrInvalidJARMResponse)
	}
	expTime := time.Unix(claims.ExpiresAt, 0).UTC()
	iatTime := time.Unix(claims.IssuedAt, 0).UTC()
	if expTime.Sub(iatTime) > maxLife+skew {
		return nil, fmt.Errorf("%w: JARM lifetime exceeds maximum", ErrInvalidJARMResponse)
	}
	if now.After(expTime.Add(skew)) || iatTime.After(now.Add(skew)) {
		return nil, fmt.Errorf("%w: JARM token expired or issued in the future", ErrInvalidJARMResponse)
	}
	if claims.NotBefore > 0 && now.Add(skew).Before(time.Unix(claims.NotBefore, 0).UTC()) {
		return nil, fmt.Errorf("%w: JARM token not yet valid (nbf)", ErrInvalidJARMResponse)
	}

	hasCode := strings.TrimSpace(claims.Code) != ""
	hasErr := strings.TrimSpace(claims.Error) != ""
	if hasCode == hasErr {
		return nil, fmt.Errorf("%w: JARM payload must contain either code or error (not both or neither)", ErrInvalidJARMResponse)
	}

	if strings.TrimSpace(claims.JTI) == "" {
		return nil, fmt.Errorf("%w: missing jti claim", ErrInvalidJARMResponse)
	}
	if opts.ReplayCache != nil {
		if !opts.ReplayCache.CheckAndRecord(claims.Issuer, claims.JTI, now, expTime.Add(skew)) {
			return nil, ErrJARMReplay
		}
	}

	return &VerifiedJARMResponse{
		Claims:     claims,
		Algorithm:  hdr.Alg,
		KeyID:      hdr.KID,
		Typ:        hdr.Typ,
		IsOAuthErr: hasErr,
	}, nil
}

func extractExactSingleAudience(v any) (string, bool) {
	switch a := v.(type) {
	case string:
		if strings.TrimSpace(a) == "" {
			return "", false
		}
		return a, true
	case []any:
		if len(a) != 1 {
			return "", false
		}
		s, ok := a[0].(string)
		if !ok || strings.TrimSpace(s) == "" {
			return "", false
		}
		return s, true
	default:
		return "", false
	}
}

func verifyJARMCompactSignature(alg string, signingInput, sigBytes []byte, trustedKeys []crypto.PublicKey) bool {
	for _, key := range trustedKeys {
		switch alg {
		case JARMSigningAlgES256:
			ecPub, ok := key.(*ecdsa.PublicKey)
			if !ok || ecPub == nil || ecPub.Curve != elliptic.P256() {
				continue
			}
			rInt := new(big.Int).SetBytes(sigBytes[0:32])
			sInt := new(big.Int).SetBytes(sigBytes[32:64])
			if rInt.Sign() <= 0 || sInt.Sign() <= 0 || rInt.Cmp(p256OrderN) >= 0 || sInt.Cmp(p256OrderN) >= 0 {
				continue
			}
			sum := sha256.Sum256(signingInput)
			if ecdsa.Verify(ecPub, sum[:], rInt, sInt) {
				return true
			}
		case JARMSigningAlgEdDSA:
			edPub, ok := key.(ed25519.PublicKey)
			if !ok || len(edPub) != ed25519.PublicKeySize {
				continue
			}
			if ed25519.Verify(edPub, signingInput, sigBytes) {
				return true
			}
		}
	}
	return false
}

// ============================================================================
// 3. WebAuthn / FIDO2 Synced vs. Hardware-Bound Passkey Policy Engine
// ============================================================================

// PasskeyAssuranceTier classifies WebAuthn / FIDO2 Relying Party step-up assurance policies.
type PasskeyAssuranceTier string

const (
	// TierConsumerPasskey permits multi-device synced passkeys (`BE=1, BS=0|1`) as well as hardware keys
	// (`BE=0, BS=0`), requiring `UP=1` and `UV=1`, and permitting `signCount == 0` multi-device synced passkeys
	// while still catching any `signCount` regression when `prevSignCount > 0 || signCount > 0`.
	TierConsumerPasskey PasskeyAssuranceTier = "consumer_passkey"

	// TierEnterpriseManagedPasskey requires `UP=1` and `UV=1`, permitting `BE=1` synced passkeys ONLY when
	// their AAGUID appears in `AllowedAAGUIDs` (e.g. enterprise-managed vaults), while permitting hardware-bound keys.
	TierEnterpriseManagedPasskey PasskeyAssuranceTier = "enterprise_managed_passkey"

	// TierHighAssuranceHardwareBound strictly enforces hardware-bound single-device credentials (`UP=1, UV=1, BE=0, BS=0`)
	// and strictly requires positive monotonic `signCount` progression (`signCount > 0 && signCount > prevSignCount` on assertions).
	TierHighAssuranceHardwareBound PasskeyAssuranceTier = "high_assurance_hardware_bound"
)

// PasskeyCeremony distinguishes WebAuthn registration (`create`) from assertion (`get`) evaluations.
type PasskeyCeremony string

const (
	PasskeyCeremonyAssertion    PasskeyCeremony = "assertion"
	PasskeyCeremonyRegistration PasskeyCeremony = "registration"

	zeroAAGUIDUUID = "00000000-0000-0000-0000-000000000000"
)

// PasskeyAuthenticatorFlags holds the decoded WebAuthn Level 3 §6.1 `authenticatorData` flags byte.
type PasskeyAuthenticatorFlags struct {
	Raw byte `json:"raw"`
	UP  bool `json:"up"` // Bit 0 (0x01): User Present
	UV  bool `json:"uv"` // Bit 2 (0x04): User Verified
	BE  bool `json:"be"` // Bit 3 (0x08): Backup Eligibility
	BS  bool `json:"bs"` // Bit 4 (0x10): Backup State
	AT  bool `json:"at"` // Bit 6 (0x40): Attested Credential Data Included
	ED  bool `json:"ed"` // Bit 7 (0x80): Extension Data Included
}

// ParsePasskeyAuthenticatorFlags decodes the 6 standard WebAuthn Level 3 §6.1 bit flags from flagByte.
func ParsePasskeyAuthenticatorFlags(flagByte byte) PasskeyAuthenticatorFlags {
	return PasskeyAuthenticatorFlags{
		Raw: flagByte,
		UP:  (flagByte & AuthDataFlagUP) != 0,
		UV:  (flagByte & AuthDataFlagUV) != 0,
		BE:  (flagByte & AuthDataFlagBE) != 0,
		BS:  (flagByte & AuthDataFlagBS) != 0,
		AT:  (flagByte & AuthDataFlagAT) != 0,
		ED:  (flagByte & AuthDataFlagED) != 0,
	}
}

// PasskeyAuthenticatorPolicy configures step-up assurance tier, flag requirements, AAGUID allow/denylists,
// and signature-counter monotonicity rules for `EvaluatePasskeyAuthenticatorPolicy`.
type PasskeyAuthenticatorPolicy struct {
	Tier                        PasskeyAssuranceTier
	RequireUserPresence         *bool
	RequireUserVerification     *bool
	AllowBackupEligible         *bool
	AllowBackupState            *bool
	RequireMonotonicSignCount   *bool
	AllowedAAGUIDs              []string
	DeniedAAGUIDs               []string
	RejectZeroAAGUID            bool
	ExpectedRPID                string
}

// PasskeyPolicyEvaluationInput supplies the raw or parsed WebAuthn `authenticatorData` and credential state
// to `EvaluatePasskeyAuthenticatorPolicy`.
type PasskeyPolicyEvaluationInput struct {
	AuthenticatorData        []byte
	ParsedAuthData           *ParsedAuthenticatorData
	Ceremony                 PasskeyCeremony
	StoredCredential         *PasskeyRecord
	AAGUID                   string
	PreviousSignCount        uint32
	RegisteredBackupEligible *bool
}

// PasskeyPolicyDecision summarizes the verified flags, posture, counter progression, and ACR level
// produced by `EvaluatePasskeyAuthenticatorPolicy`.
type PasskeyPolicyDecision struct {
	Allowed           bool                      `json:"allowed"`
	Tier              PasskeyAssuranceTier      `json:"tier"`
	AssuranceACR      string                    `json:"assurance_acr"`
	Flags             PasskeyAuthenticatorFlags `json:"flags"`
	IsSyncedPasskey   bool                      `json:"is_synced_passkey"`
	IsBackedUp        bool                      `json:"is_backed_up"`
	IsHardwareBound   bool                      `json:"is_hardware_bound"`
	SignCount         uint32                    `json:"sign_count"`
	PreviousSignCount uint32                    `json:"previous_sign_count"`
	CounterMode       string                    `json:"counter_mode"`
	AAGUID            string                    `json:"aaguid,omitempty"`
	AuthenticatorName string                    `json:"authenticator_name"`
}

// EvaluatePasskeyAuthenticatorPolicy evaluates WebAuthn authenticatorData flags (`UP`, `UV`, `BE`, `BS`, `AT`, `ED`),
// `BE` immutability across ceremonies, `AAGUID` allowlists/denylists, and `signCount` clone-counter regression vs.
// multi-device `signCount == 0` rules under the configured `PasskeyAssuranceTier`.
func EvaluatePasskeyAuthenticatorPolicy(
	input PasskeyPolicyEvaluationInput,
	policy PasskeyAuthenticatorPolicy,
) (*PasskeyPolicyDecision, error) {
	authData := input.ParsedAuthData
	if authData == nil {
		if len(input.AuthenticatorData) < 37 {
			return nil, ErrPasskeyInvalidAuthenticatorFlags
		}
		// Pre-check illegal BE=0, BS=1 combination so we return the specific flags sentinel error.
		preFlags := ParsePasskeyAuthenticatorFlags(input.AuthenticatorData[32])
		if !preFlags.BE && preFlags.BS {
			return nil, ErrPasskeyInvalidAuthenticatorFlags
		}
		var err error
		authData, err = ParseAuthenticatorData(input.AuthenticatorData)
		if err != nil {
			return nil, err
		}
	}

	flags := ParsePasskeyAuthenticatorFlags(authData.Flags)
	// WebAuthn L3 §6.1: BS MUST NOT be 1 when BE is 0.
	if !flags.BE && flags.BS {
		return nil, ErrPasskeyInvalidAuthenticatorFlags
	}

	if expRPID := strings.TrimSpace(policy.ExpectedRPID); expRPID != "" {
		rpSum := sha256.Sum256([]byte(expRPID))
		if subtle.ConstantTimeCompare(authData.RPIDHash[:], rpSum[:]) != 1 {
			return nil, fmt.Errorf("%w: rpIdHash mismatch", ErrPasskeyPolicyDenied)
		}
	}

	ceremony := input.Ceremony
	if ceremony == "" {
		ceremony = PasskeyCeremonyAssertion
	}
	if ceremony == PasskeyCeremonyRegistration && !flags.AT {
		return nil, fmt.Errorf("%w: registration ceremony requires AT=1", ErrPasskeyInvalidAuthenticatorFlags)
	}

	tier := policy.Tier
	if tier == "" {
		tier = TierConsumerPasskey
	}

	reqUP := true
	if policy.RequireUserPresence != nil {
		reqUP = *policy.RequireUserPresence
	}
	reqUV := true
	if policy.RequireUserVerification != nil {
		reqUV = *policy.RequireUserVerification
	}

	var allowBE, allowBS, reqMonotonic bool
	switch tier {
	case TierConsumerPasskey:
		allowBE = true
		allowBS = true
		reqMonotonic = false
	case TierEnterpriseManagedPasskey:
		allowBE = true
		allowBS = true
		reqMonotonic = false
	case TierHighAssuranceHardwareBound:
		allowBE = false
		allowBS = false
		reqMonotonic = true
	default:
		return nil, fmt.Errorf("%w: unknown passkey assurance tier %q", ErrPasskeyPolicyDenied, tier)
	}

	if policy.AllowBackupEligible != nil {
		allowBE = *policy.AllowBackupEligible
	}
	if policy.AllowBackupState != nil {
		allowBS = *policy.AllowBackupState
	}
	if policy.RequireMonotonicSignCount != nil {
		reqMonotonic = *policy.RequireMonotonicSignCount
	}

	if reqUP && !flags.UP {
		return nil, ErrPasskeyInvalidAuthenticatorFlags
	}
	if reqUV && !flags.UV {
		return nil, ErrPasskeyUserVerificationRequired
	}

	// Enforce WebAuthn L3 §7.2 Step 18: BE flag is immutable after credential creation!
	var regBE *bool
	if input.RegisteredBackupEligible != nil {
		regBE = input.RegisteredBackupEligible
	} else if input.StoredCredential != nil && ceremony == PasskeyCeremonyAssertion {
		beCopy := input.StoredCredential.BackupEligible
		regBE = &beCopy
	}
	if regBE != nil && *regBE != flags.BE {
		return nil, fmt.Errorf("%w: BackupEligible (BE) mutated from registered state", ErrPasskeyInvalidAuthenticatorFlags)
	}

	if !allowBE && flags.BE {
		return nil, ErrPasskeySyncedCredentialDisallowed
	}
	if !allowBS && flags.BS {
		return nil, ErrPasskeySyncedCredentialDisallowed
	}

	// Resolve effective AAGUID from AT=1 authenticatorData, StoredCredential, or explicit input.
	rawAAGUID := strings.TrimSpace(authData.AAGUID)
	if rawAAGUID == "" && input.StoredCredential != nil {
		rawAAGUID = strings.TrimSpace(input.StoredCredential.AAGUID)
	}
	if rawAAGUID == "" {
		rawAAGUID = strings.TrimSpace(input.AAGUID)
	}
	var normAAGUID string
	if rawAAGUID != "" {
		var err error
		normAAGUID, err = NormalizeAAGUID(rawAAGUID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrPasskeyAAGUIDDisallowed, err)
		}
	}

	if policy.RejectZeroAAGUID && (normAAGUID == "" || normAAGUID == zeroAAGUIDUUID) {
		return nil, fmt.Errorf("%w: zero or missing AAGUID rejected", ErrPasskeyAAGUIDDisallowed)
	}

	if len(policy.DeniedAAGUIDs) > 0 {
		deniedSet, err := normalizeAAGUIDSlice(policy.DeniedAAGUIDs)
		if err != nil {
			return nil, err
		}
		if normAAGUID != "" && slices.Contains(deniedSet, normAAGUID) {
			return nil, fmt.Errorf("%w: AAGUID %s is denylisted", ErrPasskeyAAGUIDDisallowed, normAAGUID)
		}
	}

	if len(policy.AllowedAAGUIDs) > 0 {
		allowedSet, err := normalizeAAGUIDSlice(policy.AllowedAAGUIDs)
		if err != nil {
			return nil, err
		}
		if normAAGUID == "" || !slices.Contains(allowedSet, normAAGUID) {
			return nil, fmt.Errorf("%w: AAGUID %q not in allowlist", ErrPasskeyAAGUIDDisallowed, normAAGUID)
		}
	} else if tier == TierEnterpriseManagedPasskey && flags.BE {
		return nil, fmt.Errorf("%w: synced passkeys in enterprise_managed_passkey tier require AllowedAAGUIDs", ErrPasskeySyncedCredentialDisallowed)
	}

	// Evaluate signature counter monotonicity & clone regression rules.
	prevCount := input.PreviousSignCount
	if input.StoredCredential != nil && prevCount == 0 {
		prevCount = input.StoredCredential.SignCount
	}
	currCount := authData.SignCount
	var counterMode string

	if ceremony == PasskeyCeremonyRegistration {
		counterMode = "initial_registration"
	} else {
		// WebAuthn L3 §7.2 Step 21: if either stored SignCount > 0 or new SignCount > 0,
		// new SignCount MUST be strictly greater than stored SignCount; otherwise clone/replay!
		if (prevCount > 0 || currCount > 0) && currCount <= prevCount {
			return nil, ErrPasskeyClonedOrReplayed
		}
		if reqMonotonic {
			if currCount == 0 || currCount <= prevCount {
				return nil, ErrPasskeyMonotonicCounterRequired
			}
		}
		if currCount == 0 && prevCount == 0 {
			counterMode = "synced_zero"
		} else {
			counterMode = "monotonic_incremented"
		}
	}

	acr := ACRMultiFactor
	if !flags.BE && !flags.BS && flags.UV && (ceremony == PasskeyCeremonyRegistration || counterMode == "monotonic_incremented") {
		acr = ACRPhishingResistantHardware
	}

	return &PasskeyPolicyDecision{
		Allowed:           true,
		Tier:              tier,
		AssuranceACR:      acr,
		Flags:             flags,
		IsSyncedPasskey:   flags.BE,
		IsBackedUp:        flags.BS,
		IsHardwareBound:   !flags.BE && !flags.BS,
		SignCount:         currCount,
		PreviousSignCount: prevCount,
		CounterMode:       counterMode,
		AAGUID:            normAAGUID,
		AuthenticatorName: KnownAuthenticatorName(normAAGUID),
	}, nil
}

func normalizeAAGUIDSlice(rawList []string) ([]string, error) {
	out := make([]string, 0, len(rawList))
	for _, r := range rawList {
		norm, err := NormalizeAAGUID(r)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrPasskeyAAGUIDDisallowed, err)
		}
		out = append(out, norm)
	}
	return out, nil
}

// Compile-time check ensuring ecdh stays referenced if curves are validated directly.
var _ = ecdh.P256
