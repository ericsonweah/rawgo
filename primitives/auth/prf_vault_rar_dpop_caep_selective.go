package auth

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// ============================================================================
// 1. WebAuthn Level 3 PRF Envelope Vault Key Hierarchy
// ============================================================================

const (
	// PRFVaultEnvelopeVersion identifies the authenticated WebAuthn PRF DEK envelope wire format.
	PRFVaultEnvelopeVersion = "prf-vault-v1"

	prfVaultSaltDomainPrefix = "rawgo-webauthn-prf-vault-salt-v1\x00"
	prfVaultCommitDomain     = "rawgo-prf-commit-v1\x00"
	prfVaultGCMNonceSize     = 12
	prfVaultMinDEKBytes      = 16
	prfVaultMaxDEKBytes      = 512
)

// PRFVaultKeySet holds domain-separated AES-256-GCM Key-Encryption Key (KEK) and
// HMAC-SHA-256 key-commitment material derived from WebAuthn Level 3 `prf` outputs.
// Secret bytes are unexported and redacted across String(), GoString(), and MarshalJSON().
type PRFVaultKeySet struct {
	KeySetID        string
	RPID            string
	CredentialID    string
	Epoch           uint64
	HasSecondOutput bool
	kek             [32]byte
	commitmentKey   [32]byte
}

// String redacts secret KEK and commitment key material.
func (ks *PRFVaultKeySet) String() string {
	if ks == nil {
		return "<nil>"
	}
	return fmt.Sprintf("PRFVaultKeySet{KeySetID:%q, RPID:%q, CredentialID:%q, Epoch:%d, [REDACTED]}",
		ks.KeySetID, ks.RPID, ks.CredentialID, ks.Epoch)
}

// GoString redacts secret KEK and commitment key material when formatted with %#v.
func (ks *PRFVaultKeySet) GoString() string { return ks.String() }

// MarshalJSON exports only non-sensitive metadata and redacts secret key material.
func (ks *PRFVaultKeySet) MarshalJSON() ([]byte, error) {
	if ks == nil {
		return []byte("null"), nil
	}
	return json.Marshal(map[string]any{
		"keyset_id":         ks.KeySetID,
		"rp_id":             ks.RPID,
		"credential_id":     ks.CredentialID,
		"epoch":             ks.Epoch,
		"has_second_output": ks.HasSecondOutput,
		"keys":              "[REDACTED]",
	})
}

// Clone returns an independent copy of PRFVaultKeySet.
func (ks *PRFVaultKeySet) Clone() *PRFVaultKeySet {
	if ks == nil {
		return nil
	}
	cp := *ks
	return &cp
}

// Zeroize overwrites the in-memory KEK and HMAC commitment key bytes with zeroes.
func (ks *PRFVaultKeySet) Zeroize() {
	if ks == nil {
		return
	}
	clear(ks.kek[:])
	clear(ks.commitmentKey[:])
}

// KEKBytes returns a fresh copy of the 32-byte AES-256-GCM Key-Encryption Key.
func (ks *PRFVaultKeySet) KEKBytes() []byte {
	if ks == nil {
		return nil
	}
	return bytes.Clone(ks.kek[:])
}

// CommitmentKeyBytes returns a fresh copy of the 32-byte HMAC-SHA-256 commitment key.
func (ks *PRFVaultKeySet) CommitmentKeyBytes() []byte {
	if ks == nil {
		return nil
	}
	return bytes.Clone(ks.commitmentKey[:])
}

func (ks *PRFVaultKeySet) isZeroized() bool {
	var zero [32]byte
	return ks == nil ||
		subtle.ConstantTimeCompare(ks.kek[:], zero[:]) == 1 ||
		subtle.ConstantTimeCompare(ks.commitmentKey[:], zero[:]) == 1
}

// WrappedPRFEnvelope represents an authenticated, key-committing AES-256-GCM + HMAC-SHA256
// wrapped Data Encryption Key (DEK) bound to `(RPID, CredentialID, VaultID, Epoch, KeySetID)`.
type WrappedPRFEnvelope struct {
	Version        string `json:"v"`
	VaultID        string `json:"vault_id"`
	RPID           string `json:"rp_id"`
	CredentialID   string `json:"credential_id"`
	Epoch          uint64 `json:"epoch"`
	KeySetID       string `json:"keyset_id"`
	AdditionalData string `json:"aad_context,omitempty"`
	Nonce          []byte `json:"nonce"`
	Ciphertext     []byte `json:"ciphertext"`
	Commitment     []byte `json:"commitment"`
}

// Clone returns a deep copy of WrappedPRFEnvelope.
func (e *WrappedPRFEnvelope) Clone() *WrappedPRFEnvelope {
	if e == nil {
		return nil
	}
	return &WrappedPRFEnvelope{
		Version:        e.Version,
		VaultID:        e.VaultID,
		RPID:           e.RPID,
		CredentialID:   e.CredentialID,
		Epoch:          e.Epoch,
		KeySetID:       e.KeySetID,
		AdditionalData: e.AdditionalData,
		Nonce:          bytes.Clone(e.Nonce),
		Ciphertext:     bytes.Clone(e.Ciphertext),
		Commitment:     bytes.Clone(e.Commitment),
	}
}

func normalizePRFVaultIdentifier(raw string, lower bool) (string, error) {
	s := strings.TrimSpace(raw)
	if lower {
		s = strings.ToLower(s)
	}
	if s == "" || len(s) > 512 || !utf8.ValidString(s) {
		return "", ErrWebAuthnPRFInvalid
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", ErrWebAuthnPRFInvalid
		}
	}
	return s, nil
}

func computePRFVaultSalt(rpID, credentialID string, hasSecond bool, epoch uint64) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(prfVaultSaltDomainPrefix))
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(rpID)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(rpID))
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(credentialID)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(credentialID))
	if hasSecond {
		_, _ = h.Write([]byte{1})
	} else {
		_, _ = h.Write([]byte{0})
	}
	var epochBuf [8]byte
	binary.BigEndian.PutUint64(epochBuf[:], epoch)
	_, _ = h.Write(epochBuf[:])
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func buildPRFVaultCanonicalAAD(rpID, credentialID, vaultID string, epoch uint64, keySetID, additionalDataB64 string) []byte {
	if additionalDataB64 != "" {
		return fmt.Appendf(nil, "rawgo-prf-dek-wrap-v1|rp=%s|cred=%s|vault=%s|epoch=%d|ks=%s|ctx=%s",
			rpID, credentialID, vaultID, epoch, keySetID, additionalDataB64)
	}
	return fmt.Appendf(nil, "rawgo-prf-dek-wrap-v1|rp=%s|cred=%s|vault=%s|epoch=%d|ks=%s",
		rpID, credentialID, vaultID, epoch, keySetID)
}

func computePRFVaultCommitment(commitmentKey *[32]byte, aad, nonce, ciphertext []byte) []byte {
	mac := hmac.New(sha256.New, commitmentKey[:])
	_, _ = mac.Write([]byte(prfVaultCommitDomain))
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(aad)))
	_, _ = mac.Write(lenBuf[:])
	_, _ = mac.Write(aad)
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(nonce)))
	_, _ = mac.Write(lenBuf[:])
	_, _ = mac.Write(nonce)
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ciphertext)))
	_, _ = mac.Write(lenBuf[:])
	_, _ = mac.Write(ciphertext)
	return mac.Sum(nil)
}

// DeriveWebAuthnPRFVaultKeySet derives a domain-separated AES-256-GCM Key-Encryption Key (KEK)
// and an independent HMAC-SHA256 key-commitment key using Go 1.27 stdlib `crypto/hkdf` over
// `(rpID, credentialID, prfFirstOutput32, prfSecondOutput32, epoch)`.
func DeriveWebAuthnPRFVaultKeySet(
	rpID, credentialID string,
	prfFirstOutput32, prfSecondOutput32 []byte,
	epoch uint64,
) (*PRFVaultKeySet, error) {
	normRP, err := normalizePRFVaultIdentifier(rpID, true)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid rpID", ErrWebAuthnPRFInvalid)
	}
	normCred, err := normalizePRFVaultIdentifier(strings.TrimRight(strings.TrimSpace(credentialID), "="), false)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid credentialID", ErrWebAuthnPRFInvalid)
	}
	if len(prfFirstOutput32) != 32 || isAllZeroBytes(prfFirstOutput32) {
		return nil, fmt.Errorf("%w: prfFirstOutput32 must be 32 non-zero bytes", ErrWebAuthnPRFInvalid)
	}
	hasSecond := len(prfSecondOutput32) > 0
	if hasSecond && (len(prfSecondOutput32) != 32 || isAllZeroBytes(prfSecondOutput32)) {
		return nil, fmt.Errorf("%w: prfSecondOutput32 must be empty or 32 non-zero bytes", ErrWebAuthnPRFInvalid)
	}

	ikm := make([]byte, 0, 64)
	ikm = append(ikm, prfFirstOutput32...)
	if hasSecond {
		ikm = append(ikm, prfSecondOutput32...)
	}
	defer clear(ikm)

	salt := computePRFVaultSalt(normRP, normCred, hasSecond, epoch)
	kekInfo := fmt.Sprintf("rawgo-webauthn-prf-vault-v1|kek|rp=%s|cred=%s|epoch=%d", normRP, normCred, epoch)
	commitInfo := fmt.Sprintf("rawgo-webauthn-prf-vault-v1|commit-hmac|rp=%s|cred=%s|epoch=%d", normRP, normCred, epoch)
	idInfo := fmt.Sprintf("rawgo-webauthn-prf-vault-v1|keyset-id|rp=%s|cred=%s|epoch=%d", normRP, normCred, epoch)

	kekBytes, err := hkdf.Key(sha256.New, ikm, salt[:], kekInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWebAuthnPRFInvalid, err)
	}
	defer clear(kekBytes)

	commitBytes, err := hkdf.Key(sha256.New, ikm, salt[:], commitInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWebAuthnPRFInvalid, err)
	}
	defer clear(commitBytes)

	idBytes, err := hkdf.Key(sha256.New, ikm, salt[:], idInfo, 16)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWebAuthnPRFInvalid, err)
	}

	ks := &PRFVaultKeySet{
		KeySetID:        base64.RawURLEncoding.EncodeToString(idBytes),
		RPID:            normRP,
		CredentialID:    normCred,
		Epoch:           epoch,
		HasSecondOutput: hasSecond,
	}
	copy(ks.kek[:], kekBytes)
	copy(ks.commitmentKey[:], commitBytes)
	return ks, nil
}

// WrapDEKWithWebAuthnPRF wraps a per-vault Data Encryption Key (`dek`) using `keySet`'s AES-256-GCM KEK
// with canonical `(RPID, CredentialID, VaultID, Epoch, KeySetID)` AAD and an HMAC-SHA256 key commitment.
func WrapDEKWithWebAuthnPRF(keySet *PRFVaultKeySet, vaultID string, dek []byte) (*WrappedPRFEnvelope, error) {
	if keySet == nil || keySet.isZeroized() {
		return nil, fmt.Errorf("%w: nil or zeroized PRFVaultKeySet", ErrWebAuthnPRFInvalid)
	}
	normVault, err := normalizePRFVaultIdentifier(vaultID, false)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid vaultID", ErrPRFVaultEnvelopeInvalid)
	}
	if len(dek) < prfVaultMinDEKBytes || len(dek) > prfVaultMaxDEKBytes || isAllZeroBytes(dek) {
		return nil, fmt.Errorf("%w: DEK length must be %d..%d non-zero bytes",
			ErrPRFVaultEnvelopeInvalid, prfVaultMinDEKBytes, prfVaultMaxDEKBytes)
	}

	block, err := aes.NewCipher(keySet.kek[:])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPRFVaultEnvelopeInvalid, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPRFVaultEnvelopeInvalid, err)
	}

	nonce := make([]byte, prfVaultGCMNonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("%w: CSPRNG read failed: %v", ErrPRFVaultEnvelopeInvalid, err)
	}

	aad := buildPRFVaultCanonicalAAD(keySet.RPID, keySet.CredentialID, normVault, keySet.Epoch, keySet.KeySetID, "")
	ciphertext := gcm.Seal(nil, nonce, dek, aad)
	commitment := computePRFVaultCommitment(&keySet.commitmentKey, aad, nonce, ciphertext)

	return &WrappedPRFEnvelope{
		Version:      PRFVaultEnvelopeVersion,
		VaultID:      normVault,
		RPID:         keySet.RPID,
		CredentialID: keySet.CredentialID,
		Epoch:        keySet.Epoch,
		KeySetID:     keySet.KeySetID,
		Nonce:        nonce,
		Ciphertext:   ciphertext,
		Commitment:   commitment,
	}, nil
}

// UnwrapDEKWithWebAuthnPRF verifies the envelope metadata, constant-time HMAC-SHA256 key commitment,
// and AES-256-GCM authentication tag before returning the unwrapped per-vault DEK.
func UnwrapDEKWithWebAuthnPRF(keySet *PRFVaultKeySet, env *WrappedPRFEnvelope, expectedVaultID string) ([]byte, error) {
	if keySet == nil || keySet.isZeroized() {
		return nil, fmt.Errorf("%w: nil or zeroized PRFVaultKeySet", ErrWebAuthnPRFInvalid)
	}
	if env == nil || env.Version != PRFVaultEnvelopeVersion {
		return nil, ErrPRFVaultEnvelopeInvalid
	}
	normVault, err := normalizePRFVaultIdentifier(expectedVaultID, false)
	if err != nil {
		return nil, ErrPRFVaultEnvelopeInvalid
	}
	if len(env.Nonce) != prfVaultGCMNonceSize || len(env.Ciphertext) < prfVaultMinDEKBytes+16 || len(env.Commitment) != sha256.Size {
		return nil, ErrPRFVaultEnvelopeInvalid
	}
	if env.Epoch != keySet.Epoch ||
		subtle.ConstantTimeCompare([]byte(env.VaultID), []byte(normVault)) != 1 ||
		subtle.ConstantTimeCompare([]byte(env.RPID), []byte(keySet.RPID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(env.CredentialID), []byte(keySet.CredentialID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(env.KeySetID), []byte(keySet.KeySetID)) != 1 {
		return nil, ErrPRFVaultEnvelopeInvalid
	}

	if env.AdditionalData != "" {
		if _, err := pqCompDecodeStrictB64URL(env.AdditionalData); err != nil {
			return nil, ErrPRFVaultEnvelopeInvalid
		}
	}

	aad := buildPRFVaultCanonicalAAD(keySet.RPID, keySet.CredentialID, normVault, keySet.Epoch, keySet.KeySetID, env.AdditionalData)
	expectedCommit := computePRFVaultCommitment(&keySet.commitmentKey, aad, env.Nonce, env.Ciphertext)
	if !hmac.Equal(expectedCommit, env.Commitment) {
		return nil, ErrPRFVaultEnvelopeInvalid
	}

	block, err := aes.NewCipher(keySet.kek[:])
	if err != nil {
		return nil, ErrPRFVaultEnvelopeInvalid
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrPRFVaultEnvelopeInvalid
	}
	dek, err := gcm.Open(nil, env.Nonce, env.Ciphertext, aad)
	if err != nil {
		return nil, ErrPRFVaultEnvelopeInvalid
	}
	return dek, nil
}

// RotateWebAuthnPRFEnvelope performs zero-plaintext-leak epoch rotation from `oldKeySet` to `newKeySet`,
// enforcing strictly advancing `Epoch`, identical `RPID`, transient buffer zeroization (`clear`), and fresh GCM nonce/commitment.
func RotateWebAuthnPRFEnvelope(
	oldKeySet, newKeySet *PRFVaultKeySet,
	env *WrappedPRFEnvelope,
	expectedVaultID string,
) (*WrappedPRFEnvelope, error) {
	if oldKeySet == nil || newKeySet == nil || oldKeySet.isZeroized() || newKeySet.isZeroized() || env == nil {
		return nil, ErrPRFVaultEnvelopeInvalid
	}
	if subtle.ConstantTimeCompare([]byte(oldKeySet.RPID), []byte(newKeySet.RPID)) != 1 {
		return nil, fmt.Errorf("%w: cross-RP envelope rotation is forbidden", ErrPRFVaultEnvelopeInvalid)
	}
	if newKeySet.Epoch <= env.Epoch || newKeySet.Epoch <= oldKeySet.Epoch {
		return nil, fmt.Errorf("%w: target rotation epoch %d must exceed current epoch %d",
			ErrPRFVaultEnvelopeInvalid, newKeySet.Epoch, env.Epoch)
	}

	transientDEK, err := UnwrapDEKWithWebAuthnPRF(oldKeySet, env, expectedVaultID)
	if err != nil {
		return nil, err
	}
	defer clear(transientDEK)

	return WrapDEKWithWebAuthnPRF(newKeySet, expectedVaultID, transientDEK)
}

// ============================================================================
// 2. RFC 9396 RAR + RFC 9449 PQ-DPoP Cryptographic Transaction Binding &
//    RFC 9470 Step-Up Enforcement
// ============================================================================

const (
	// RARTypeFXSettlement is the canonical RFC 9396 `authorization_details` type for FX settlement transactions.
	RARTypeFXSettlement = "urn:rawgo:fx:settlement"
)

// FinancialRARTxDetail models a strongly typed ISO 20022 / RFC 9396 FX settlement authorization detail
// (`type: "urn:rawgo:fx:settlement"`, `instructed_amount_minor`, `currency`, `creditor_bic`, `uetr`).
type FinancialRARTxDetail struct {
	Type                  string   `json:"type"`
	InstructedAmountMinor int64    `json:"instructed_amount_minor"`
	Currency              string   `json:"currency"`
	CreditorBIC           string   `json:"creditor_bic"`
	UETR                  string   `json:"uetr"`
	Locations             []string `json:"locations,omitempty"`
	Actions               []string `json:"actions,omitempty"`
}

// Validate enforces structural and financial invariants on FinancialRARTxDetail.
func (tx FinancialRARTxDetail) Validate() error {
	typ := strings.TrimSpace(tx.Type)
	if typ == "" {
		typ = RARTypeFXSettlement
	}
	if typ != RARTypeFXSettlement {
		return fmt.Errorf("%w: expected RAR type %q, got %q", ErrInvalidAuthorizationDetails, RARTypeFXSettlement, typ)
	}
	if tx.InstructedAmountMinor <= 0 {
		return fmt.Errorf("%w: instructed_amount_minor must be > 0", ErrInvalidAuthorizationDetails)
	}
	if !isValidISO4217Currency(tx.Currency) {
		return fmt.Errorf("%w: invalid ISO 4217 currency %q", ErrInvalidAuthorizationDetails, tx.Currency)
	}
	if !isValidISO9362BIC(tx.CreditorBIC) {
		return fmt.Errorf("%w: invalid ISO 9362 creditor_bic %q", ErrInvalidAuthorizationDetails, tx.CreditorBIC)
	}
	if !isValidCanonicalUUID(tx.UETR) {
		return fmt.Errorf("%w: invalid ISO 20022 UETR UUID %q", ErrInvalidAuthorizationDetails, tx.UETR)
	}
	return nil
}

// ToAuthorizationDetail converts FinancialRARTxDetail into a validated RFC 9396 AuthorizationDetail.
func (tx FinancialRARTxDetail) ToAuthorizationDetail() (AuthorizationDetail, error) {
	if err := tx.Validate(); err != nil {
		return AuthorizationDetail{}, err
	}
	d := AuthorizationDetail{
		Type:      RARTypeFXSettlement,
		Locations: slices.Clone(tx.Locations),
		Actions:   slices.Clone(tx.Actions),
		Fields: map[string]any{
			"instructed_amount_minor": tx.InstructedAmountMinor,
			"currency":                tx.Currency,
			"creditor_bic":            tx.CreditorBIC,
			"uetr":                    strings.ToLower(strings.TrimSpace(tx.UETR)),
		},
	}
	if err := ValidateAuthorizationDetail(d); err != nil {
		return AuthorizationDetail{}, err
	}
	return d, nil
}

func isValidISO4217Currency(c string) bool {
	if len(c) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if c[i] < 'A' || c[i] > 'Z' {
			return false
		}
	}
	return true
}

func isValidISO9362BIC(bic string) bool {
	if len(bic) != 8 && len(bic) != 11 {
		return false
	}
	for i := 0; i < 6; i++ {
		if bic[i] < 'A' || bic[i] > 'Z' {
			return false
		}
	}
	for i := 6; i < len(bic); i++ {
		ch := bic[i]
		if !((ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')) {
			return false
		}
	}
	return true
}

func isValidCanonicalUUID(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		ch := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if ch != '-' {
				return false
			}
			continue
		}
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

// CanonicalizeRARAuthorizationDetails serializes `details` into deterministic RFC 8785 (JCS)
// canonical UTF-8 JSON bytes, matching `@rawgo/frontend` `canonicalizeRARAuthorizationDetails` bit-for-bit.
func CanonicalizeRARAuthorizationDetails(details []AuthorizationDetail) ([]byte, error) {
	if len(details) == 0 || len(details) > MaxAuthorizationDetailsItems {
		return nil, ErrInvalidAuthorizationDetails
	}
	items := make([]any, len(details))
	for i, d := range details {
		if err := ValidateAuthorizationDetail(d); err != nil {
			return nil, err
		}
		flat := make(map[string]any, len(d.Fields)+6)
		for k, v := range d.Fields {
			if slices.Contains(reservedRARFieldNames, k) {
				continue
			}
			flat[k] = v
		}
		flat["type"] = d.Type
		if len(d.Locations) > 0 {
			flat["locations"] = d.Locations
		}
		if len(d.Actions) > 0 {
			flat["actions"] = d.Actions
		}
		if len(d.DataTypes) > 0 {
			flat["datatypes"] = d.DataTypes
		}
		if d.Identifier != "" {
			flat["identifier"] = d.Identifier
		}
		if len(d.Privileges) > 0 {
			flat["privileges"] = d.Privileges
		}
		items[i] = flat
	}
	var buf bytes.Buffer
	if err := writeJCSCanonicalValue(&buf, items, 0); err != nil {
		return nil, err
	}
	if buf.Len() > MaxAuthorizationDetailsBytes {
		return nil, ErrInvalidAuthorizationDetails
	}
	return buf.Bytes(), nil
}

// ComputeRARDigestBase64URL computes the unpadded Base64URL SHA-256 digest of the RFC 8785 JCS
// canonical representation of `details` (`rar_sha256` / `rar_hash`).
func ComputeRARDigestBase64URL(details []AuthorizationDetail) (string, error) {
	canon, err := CanonicalizeRARAuthorizationDetails(details)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

func compareUTF16CodeUnits(a, b string) int {
	if a == b {
		return 0
	}
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	return slices.Compare(ua, ub)
}

func writeJCSCanonicalString(buf *bytes.Buffer, s string) error {
	if !utf8.ValidString(s) {
		return ErrInvalidAuthorizationDetails
	}
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
	return nil
}

func writeJCSCanonicalValue(buf *bytes.Buffer, v any, depth int) error {
	if depth > 16 {
		return ErrInvalidAuthorizationDetails
	}
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case string:
		return writeJCSCanonicalString(buf, x)
	case int:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		return nil
	case int8:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		return nil
	case int16:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		return nil
	case int32:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		return nil
	case int64:
		buf.WriteString(strconv.FormatInt(x, 10))
		return nil
	case uint:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
		return nil
	case uint8:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
		return nil
	case uint16:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
		return nil
	case uint32:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
		return nil
	case uint64:
		buf.WriteString(strconv.FormatUint(x, 10))
		return nil
	case float32:
		return writeJCSFloat64(buf, float64(x))
	case float64:
		return writeJCSFloat64(buf, x)
	case json.Number:
		if i, err := x.Int64(); err == nil && strconv.FormatInt(i, 10) == x.String() {
			buf.WriteString(strconv.FormatInt(i, 10))
			return nil
		}
		f, err := x.Float64()
		if err != nil {
			return ErrInvalidAuthorizationDetails
		}
		return writeJCSFloat64(buf, f)
	case []string:
		buf.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSCanonicalString(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case []any:
		buf.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSCanonicalValue(buf, item, depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			if !isValidRARKey(k) {
				return ErrInvalidAuthorizationDetails
			}
			keys = append(keys, k)
		}
		slices.SortFunc(keys, compareUTF16CodeUnits)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSCanonicalString(buf, k); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := writeJCSCanonicalValue(buf, x[k], depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case map[string]string:
		keys := make([]string, 0, len(x))
		for k := range x {
			if !isValidRARKey(k) {
				return ErrInvalidAuthorizationDetails
			}
			keys = append(keys, k)
		}
		slices.SortFunc(keys, compareUTF16CodeUnits)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSCanonicalString(buf, k); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := writeJCSCanonicalString(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	default:
		raw, err := json.Marshal(x)
		if err != nil {
			return ErrInvalidAuthorizationDetails
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		parsed, err := decodeStrictRARValue(dec, depth+1)
		if err != nil {
			return err
		}
		return writeJCSCanonicalValue(buf, parsed, depth+1)
	}
}

func writeJCSFloat64(buf *bytes.Buffer, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return ErrInvalidAuthorizationDetails
	}
	if f == 0 {
		buf.WriteByte('0')
		return nil
	}
	if math.Trunc(f) == f && f >= -9007199254740991 && f <= 9007199254740991 {
		buf.WriteString(strconv.FormatInt(int64(f), 10))
		return nil
	}
	buf.WriteString(strconv.FormatFloat(f, 'g', -1, 64))
	return nil
}

func resolveEffectiveRARDetails(txDetails []FinancialRARTxDetail, rawDetails []AuthorizationDetail) ([]AuthorizationDetail, []FinancialRARTxDetail, error) {
	if len(txDetails) > 0 {
		out := make([]AuthorizationDetail, 0, len(txDetails))
		normTx := make([]FinancialRARTxDetail, len(txDetails))
		for i, tx := range txDetails {
			if strings.TrimSpace(tx.Type) == "" {
				tx.Type = RARTypeFXSettlement
			}
			tx.UETR = strings.ToLower(strings.TrimSpace(tx.UETR))
			d, err := tx.ToAuthorizationDetail()
			if err != nil {
				return nil, nil, err
			}
			normTx[i] = tx
			out = append(out, d)
		}
		return out, normTx, nil
	}
	if len(rawDetails) == 0 {
		return nil, nil, ErrInvalidAuthorizationDetails
	}
	return cloneAuthorizationDetails(rawDetails), nil, nil
}

// RARBoundDPoPBundle bundles an `MLDSA65-Ed25519` RAR-bound access token together with its
// per-request `PQ-DPoP` proof (`ath` + `rar_hash`) and canonical RFC 9396 `authorization_details`.
type RARBoundDPoPBundle struct {
	AccessToken          string                 `json:"access_token"`
	DPoPProof            string                 `json:"dpop_proof,omitempty"`
	RARSHA256            string                 `json:"rar_sha256"`
	CanonicalRARJSON     string                 `json:"canonical_rar_json,omitempty"`
	HolderJKT            string                 `json:"holder_jkt"`
	TxDetails            []FinancialRARTxDetail `json:"tx_details,omitempty"`
	AuthorizationDetails []AuthorizationDetail  `json:"authorization_details,omitempty"`
}

// Clone returns a deep copy of RARBoundDPoPBundle.
func (b RARBoundDPoPBundle) Clone() RARBoundDPoPBundle {
	return RARBoundDPoPBundle{
		AccessToken:          b.AccessToken,
		DPoPProof:            b.DPoPProof,
		RARSHA256:            b.RARSHA256,
		CanonicalRARJSON:     b.CanonicalRARJSON,
		HolderJKT:            b.HolderJKT,
		TxDetails:            slices.Clone(b.TxDetails),
		AuthorizationDetails: cloneAuthorizationDetails(b.AuthorizationDetails),
	}
}

// RARBoundTokenIssueOptions configures `IssueRARBoundPQToken`.
type RARBoundTokenIssueOptions struct {
	Issuer               string
	Subject              string
	Audience             string
	ClientID             string
	Scope                string
	ACR                  string
	AuthTime             time.Time
	IssuedAt             time.Time
	ExpiresAt            time.Time
	TTL                  time.Duration
	JWTID                string
	SessionID            string
	HolderKey            CompositePQPublicKeyProvider
	HolderJKT            string
	TxDetails            []FinancialRARTxDetail
	AuthorizationDetails []AuthorizationDetail
	Deterministic        bool
}

// IssueRARBoundPQToken issues a sender-constrained `typ: "at+jwt"` access token signed with
// composite post-quantum `MLDSA65-Ed25519`, binding `cnf: {"jkt": holderJKT, "rar_sha256": digest}`,
// top-level `rar_sha256`, canonical `authorization_details`, `acr`, and `auth_time`.
func IssueRARBoundPQToken(issuerKP *CompositePQKeyPair, opts RARBoundTokenIssueOptions) (*RARBoundDPoPBundle, error) {
	if issuerKP == nil {
		return nil, ErrInvalidCompositePQKey
	}
	iss := strings.TrimSpace(opts.Issuer)
	sub := strings.TrimSpace(opts.Subject)
	aud := strings.TrimSpace(opts.Audience)
	if iss == "" || sub == "" || aud == "" {
		return nil, fmt.Errorf("%w: issuer, subject, and audience are required", ErrInvalidToken)
	}

	holderJKT := strings.TrimSpace(opts.HolderJKT)
	if opts.HolderKey != nil && opts.HolderKey.CompositePublicKey() != nil {
		derivedJKT, err := opts.HolderKey.CompositePublicKey().Thumbprint()
		if err != nil {
			return nil, err
		}
		if holderJKT != "" && subtle.ConstantTimeCompare([]byte(holderJKT), []byte(derivedJKT)) != 1 {
			return nil, fmt.Errorf("%w: HolderJKT and HolderKey thumbprint mismatch", ErrInvalidCompositePQKey)
		}
		holderJKT = derivedJKT
	}
	if !isValidJWKThumbprint(holderJKT) {
		return nil, fmt.Errorf("%w: valid HolderKey or HolderJKT is required", ErrInvalidCompositePQKey)
	}

	details, normTx, err := resolveEffectiveRARDetails(opts.TxDetails, opts.AuthorizationDetails)
	if err != nil {
		return nil, err
	}
	canonBytes, err := CanonicalizeRARAuthorizationDetails(details)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canonBytes)
	rarDigest := base64.RawURLEncoding.EncodeToString(sum[:])

	iat := opts.IssuedAt.UTC()
	if iat.IsZero() {
		iat = time.Now().UTC()
	}
	exp := opts.ExpiresAt.UTC()
	if exp.IsZero() {
		ttl := opts.TTL
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		exp = iat.Add(ttl)
	}
	if !exp.After(iat) {
		return nil, fmt.Errorf("%w: token expiration must be after iat", ErrInvalidToken)
	}

	jti := strings.TrimSpace(opts.JWTID)
	if jti == "" {
		var rnd [16]byte
		if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
			return nil, err
		}
		jti = "at_rar_" + base64.RawURLEncoding.EncodeToString(rnd[:])
	}

	claims := map[string]any{
		"iss":                   iss,
		"sub":                   sub,
		"aud":                   aud,
		"jti":                   jti,
		"iat":                   iat.Unix(),
		"exp":                   exp.Unix(),
		"rar_sha256":            rarDigest,
		"authorization_details": details,
		"cnf": map[string]any{
			"jkt":        holderJKT,
			"rar_sha256": rarDigest,
		},
	}
	if cid := strings.TrimSpace(opts.ClientID); cid != "" {
		claims["client_id"] = cid
	}
	if sc := strings.TrimSpace(opts.Scope); sc != "" {
		claims["scope"] = sc
	}
	if acr := strings.TrimSpace(opts.ACR); acr != "" {
		claims["acr"] = acr
	}
	if !opts.AuthTime.IsZero() {
		claims["auth_time"] = opts.AuthTime.UTC().Unix()
	}
	if sid := strings.TrimSpace(opts.SessionID); sid != "" {
		claims["sid"] = sid
	}

	jwtStr, err := SignCompositePQJWT(issuerKP, claims, &CompositePQSignOptions{
		Typ:           "at+jwt",
		Deterministic: opts.Deterministic,
	})
	if err != nil {
		return nil, err
	}

	return &RARBoundDPoPBundle{
		AccessToken:          jwtStr,
		RARSHA256:            rarDigest,
		CanonicalRARJSON:     string(canonBytes),
		HolderJKT:            holderJKT,
		TxDetails:            normTx,
		AuthorizationDetails: details,
	}, nil
}

// RARBoundPQDPoPOptions configures `CreateRARBoundPQDPoPProof`.
type RARBoundPQDPoPOptions struct {
	Method               string
	TargetURI            string
	AccessToken          string
	TxDetails            []FinancialRARTxDetail
	AuthorizationDetails []AuthorizationDetail
	Nonce                string
	JWTID                string
	IssuedAt             time.Time
	Deterministic        bool
}

// CreateRARBoundPQDPoPProof creates a per-request `typ: "dpop+jwt"` proof signed with `MLDSA65-Ed25519`,
// binding `htm`, normalized `htu`, `iat`, `jti`, `ath` (SHA-256 of `AccessToken`), AND `rar_hash`
// (SHA-256 of canonical `authorization_details`).
func CreateRARBoundPQDPoPProof(holderKP *CompositePQKeyPair, opts RARBoundPQDPoPOptions) (string, error) {
	if holderKP == nil || holderKP.pub == nil {
		return "", ErrInvalidCompositePQKey
	}
	htm := strings.ToUpper(strings.TrimSpace(opts.Method))
	if htm == "" {
		return "", fmt.Errorf("%w: HTTP method (htm) is required", ErrInvalidDPoPProof)
	}
	normHTU, err := NormalizeDPoPHTU(opts.TargetURI)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(opts.AccessToken) == "" {
		return "", fmt.Errorf("%w: AccessToken is required for RAR-bound PQ-DPoP proof", ErrInvalidDPoPProof)
	}

	details, _, err := resolveEffectiveRARDetails(opts.TxDetails, opts.AuthorizationDetails)
	if err != nil {
		return "", err
	}
	rarDigest, err := ComputeRARDigestBase64URL(details)
	if err != nil {
		return "", err
	}

	iat := opts.IssuedAt.UTC()
	if iat.IsZero() {
		iat = time.Now().UTC()
	}
	jti := strings.TrimSpace(opts.JWTID)
	if jti == "" {
		var rnd [16]byte
		if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
			return "", err
		}
		jti = base64.RawURLEncoding.EncodeToString(rnd[:])
	}

	pubJWK, err := pqCompExportMinimalDPoPJWK(holderKP.pub)
	if err != nil {
		return "", err
	}
	header := map[string]any{
		"typ": "dpop+jwt",
		"alg": AlgMLDSA65Ed25519,
		"jwk": pubJWK,
	}
	claims := map[string]any{
		"htm":      htm,
		"htu":      normHTU,
		"iat":      iat.Unix(),
		"jti":      jti,
		"ath":      ComputeDPoPATH(opts.AccessToken),
		"rar_hash": rarDigest,
	}
	if nonce := strings.TrimSpace(opts.Nonce); nonce != "" {
		claims["nonce"] = nonce
	}

	hdrJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	b64Hdr := base64.RawURLEncoding.EncodeToString(hdrJSON)
	b64Claims := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := []byte(b64Hdr + "." + b64Claims)

	sigBytes, err := pqCompSignInput(holderKP, signingInput, "", opts.Deterministic)
	if err != nil {
		return "", err
	}
	return b64Hdr + "." + b64Claims + "." + base64.RawURLEncoding.EncodeToString(sigBytes), nil
}

// RFC9470StepUpDecision captures the evaluation result of `EvaluateRFC9470StepUpPolicy`,
// including the exact RFC 9470 §3 `WWW-Authenticate` challenge header when authentication is insufficient.
type RFC9470StepUpDecision struct {
	Satisfied         bool     `json:"satisfied"`
	StatusCode        int      `json:"status_code"`
	ErrorCode         string   `json:"error,omitempty"`
	ErrorDescription  string   `json:"error_description,omitempty"`
	RequiredACRValues []string `json:"acr_values,omitempty"`
	MaxAgeSeconds     *int64   `json:"max_age,omitempty"`
	Scope             string   `json:"scope,omitempty"`
	WWWAuthenticate   string   `json:"www_authenticate,omitempty"`
}

// WriteChallenge writes the RFC 9470 `401 Unauthorized` `WWW-Authenticate` challenge response to `w`.
func (d *RFC9470StepUpDecision) WriteChallenge(w http.ResponseWriter) {
	if d == nil || d.Satisfied || w == nil {
		return
	}
	w.Header().Set("WWW-Authenticate", d.WWWAuthenticate)
	body := map[string]any{
		"error": d.ErrorCode,
	}
	if d.ErrorDescription != "" {
		body["error_description"] = d.ErrorDescription
	}
	if len(d.RequiredACRValues) > 0 {
		body["acr_values"] = strings.Join(d.RequiredACRValues, " ")
	}
	if d.MaxAgeSeconds != nil {
		body["max_age"] = *d.MaxAgeSeconds
	}
	if d.Scope != "" {
		body["scope"] = d.Scope
	}
	writeOAuthJSON(w, http.StatusUnauthorized, body)
}

// RARStepUpRequiredError is returned by `VerifyRARBoundPQTransaction` when RFC 9470 step-up
// authentication requirements (`acr_values` or `max_age`) are unmet. Unwraps to `ErrInsufficientUserAuthentication`.
type RARStepUpRequiredError struct {
	Decision *RFC9470StepUpDecision
}

func (e *RARStepUpRequiredError) Error() string {
	if e == nil || e.Decision == nil {
		return ErrInsufficientUserAuthentication.Error()
	}
	return fmt.Sprintf("%s (%s)", ErrInsufficientUserAuthentication.Error(), e.Decision.WWWAuthenticate)
}

func (e *RARStepUpRequiredError) Unwrap() error {
	return ErrInsufficientUserAuthentication
}

// WWWAuthenticateHeader returns the exact RFC 9470 `WWW-Authenticate` challenge header string.
func (e *RARStepUpRequiredError) WWWAuthenticateHeader() string {
	if e == nil || e.Decision == nil {
		return ""
	}
	return e.Decision.WWWAuthenticate
}

// EvaluateRFC9470StepUpPolicy evaluates `(acr, authTime)` against `policy` and, when insufficient,
// constructs the exact RFC 9470 `WWW-Authenticate: Bearer error="insufficient_user_authentication", acr_values="...", max_age=...`
// challenge header and returns `ErrInsufficientUserAuthentication`.
func EvaluateRFC9470StepUpPolicy(policy StepUpPolicy, acr string, authTime time.Time) (*RFC9470StepUpDecision, error) {
	now := time.Now().UTC()
	if policy.Now != nil {
		now = policy.Now().UTC()
	}

	requiredACRs := policy.effectiveRequiredACRs()
	trimmedACR := strings.TrimSpace(acr)
	var failureReason string

	if len(requiredACRs) > 0 {
		if !slices.Contains(requiredACRs, trimmedACR) {
			failureReason = "higher authentication context class (acr) required"
		}
	}
	if failureReason == "" && policy.MaxAge > 0 {
		if authTime.IsZero() || now.Sub(authTime.UTC()) > policy.MaxAge {
			failureReason = "recent user re-authentication required (max_age exceeded)"
		}
	}

	if failureReason == "" {
		return &RFC9470StepUpDecision{
			Satisfied:  true,
			StatusCode: http.StatusOK,
		}, nil
	}

	var params []string
	if realm := sanitizeAuthHeaderParam(policy.Realm); realm != "" {
		params = append(params, fmt.Sprintf(`realm="%s"`, realm))
	}
	params = append(params, fmt.Sprintf(`error="%s"`, ErrCodeInsufficientUserAuthentication))

	var cleanACRs []string
	for _, a := range requiredACRs {
		if c := sanitizeAuthHeaderParam(a); c != "" {
			cleanACRs = append(cleanACRs, c)
		}
	}
	if len(cleanACRs) > 0 {
		params = append(params, fmt.Sprintf(`acr_values="%s"`, strings.Join(cleanACRs, " ")))
	}

	var maxAgePtr *int64
	if policy.MaxAge > 0 {
		sec := int64(policy.MaxAge / time.Second)
		if sec <= 0 {
			sec = 1
		}
		maxAgePtr = &sec
		params = append(params, fmt.Sprintf("max_age=%d", sec))
	}

	cleanScope := sanitizeAuthHeaderParam(strings.Join(strings.Fields(policy.Scope), " "))
	if cleanScope != "" {
		params = append(params, fmt.Sprintf(`scope="%s"`, cleanScope))
	}
	if desc := sanitizeAuthHeaderParam(failureReason); desc != "" {
		params = append(params, fmt.Sprintf(`error_description="%s"`, desc))
	}

	wwwAuth := "Bearer " + strings.Join(params, ", ")
	decision := &RFC9470StepUpDecision{
		Satisfied:         false,
		StatusCode:        http.StatusUnauthorized,
		ErrorCode:         ErrCodeInsufficientUserAuthentication,
		ErrorDescription:  failureReason,
		RequiredACRValues: cleanACRs,
		MaxAgeSeconds:     maxAgePtr,
		Scope:             cleanScope,
		WWWAuthenticate:   wwwAuth,
	}
	return decision, &RARStepUpRequiredError{Decision: decision}
}

// RARBoundTransactionVerifyOptions configures `VerifyRARBoundPQTransaction`.
type RARBoundTransactionVerifyOptions struct {
	IssuerPublicKey    CompositePQPublicKeyProvider
	TrustedIssuerJWKS  []map[string]any
	ExpectedIssuer     string
	ExpectedAudience   string
	ExpectedMethod     string
	ExpectedHTU        string
	RequireNonce       bool
	ExpectedNonce      string
	MaxClockSkew       time.Duration
	ReplayCache        *DPoPReplayCache
	EnforceUETRSingleUse bool
	StepUpPolicy       *StepUpPolicy
	CAEPEngine         *CAEPStreamEngine
	Now                func() time.Time
}

// VerifiedRARBoundPQTransaction holds the verified identity, confirmation thumbprint, and RAR digest
// produced by `VerifyRARBoundPQTransaction`.
type VerifiedRARBoundPQTransaction struct {
	Subject              string
	Issuer               string
	Audience             []string
	ClientID             string
	SessionID            string
	JWTID                string
	DPoPJWTID            string
	HolderJKT            string
	RARSHA256            string
	ACR                  string
	AuthTime             time.Time
	AuthorizationDetails []AuthorizationDetail
	TokenClaims          map[string]any
}

// VerifyRARBoundPQTransaction cryptographically verifies a dual-bound `MLDSA65-Ed25519` access token
// AND per-request `PQ-DPoP` proof against the presented RFC 9396 `authorization_details`:
//   - Verifies both composite post-quantum (`ML-DSA-65 + Ed25519`) signatures (access token & DPoP proof)
//   - Verifies `cnf.jkt == dpop.jkt`, `dpop.ath == SHA256(accessToken)`, `htm`, `htu`, `iat`, and `jti` anti-replay
//   - Verifies `token.rar_sha256 == dpop.rar_hash == SHA256(JCS(presented_authorization_details))` in constant time
//   - Enforces optional RFC 9470 `StepUpPolicy` (`acr_values` + `max_age`) and live `CAEPStreamEngine` zero-trust posture
func VerifyRARBoundPQTransaction(
	bundle RARBoundDPoPBundle,
	opts RARBoundTransactionVerifyOptions,
) (*VerifiedRARBoundPQTransaction, error) {
	if strings.TrimSpace(bundle.AccessToken) == "" {
		return nil, ErrInvalidToken
	}
	if strings.TrimSpace(bundle.DPoPProof) == "" {
		return nil, ErrDPoPRequired
	}

	presentedDetails, _, err := resolveEffectiveRARDetails(bundle.TxDetails, bundle.AuthorizationDetails)
	if err != nil {
		return nil, err
	}
	expectedRARHash, err := ComputeRARDigestBase64URL(presentedDetails)
	if err != nil {
		return nil, err
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()

	verifiedTok, err := VerifyCompositePQJWT(bundle.AccessToken, opts.IssuerPublicKey, CompositePQVerifyOptions{
		ExpectedTyp:      "at+jwt",
		ExpectedIssuer:   opts.ExpectedIssuer,
		ExpectedAudience: opts.ExpectedAudience,
		ClockSkew:        opts.MaxClockSkew,
		TrustedJWKS:      opts.TrustedIssuerJWKS,
		Now:              nowFn,
	})
	if err != nil {
		return nil, err
	}

	tokRARHash, _ := verifiedTok.Claims["rar_sha256"].(string)
	cnfMap, _ := verifiedTok.Claims["cnf"].(map[string]any)
	cnfRARHash, _ := cnfMap["rar_sha256"].(string)
	if tokRARHash == "" ||
		subtle.ConstantTimeCompare([]byte(tokRARHash), []byte(expectedRARHash)) != 1 ||
		(cnfRARHash != "" && subtle.ConstantTimeCompare([]byte(cnfRARHash), []byte(expectedRARHash)) != 1) {
		return nil, fmt.Errorf("%w: token rar_sha256 does not match presented transaction", ErrRARTransactionBindingMismatch)
	}

	// Extract and verify `rar_hash` from the raw PQ-DPoP proof payload before recording replay cache entries.
	dpopParts := strings.Split(strings.TrimSpace(bundle.DPoPProof), ".")
	if len(dpopParts) != 3 {
		return nil, ErrInvalidDPoPProof
	}
	dpopPayloadBytes, err := pqCompDecodeStrictB64URL(dpopParts[1])
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	var dpopExtra struct {
		RARHash string `json:"rar_hash"`
	}
	if err := json.Unmarshal(dpopPayloadBytes, &dpopExtra); err != nil {
		return nil, ErrInvalidDPoPProof
	}
	if dpopExtra.RARHash == "" || subtle.ConstantTimeCompare([]byte(dpopExtra.RARHash), []byte(expectedRARHash)) != 1 {
		return nil, fmt.Errorf("%w: PQ-DPoP rar_hash missing or mismatched", ErrRARTransactionBindingMismatch)
	}

	replayCache := opts.ReplayCache
	if replayCache == nil {
		replayCache = defaultDPoPReplayCache
	}

	dpopClaims, err := VerifyPQDPoPProofString(bundle.DPoPProof, PQDPoPVerifyOptions{
		ExpectedMethod:      opts.ExpectedMethod,
		ExpectedHTU:         opts.ExpectedHTU,
		ExpectedAccessToken: bundle.AccessToken,
		ExpectedTokenClaims: verifiedTok.Claims,
		RequireNonce:        opts.RequireNonce,
		ExpectedNonce:       opts.ExpectedNonce,
		MaxClockSkew:        opts.MaxClockSkew,
		ReplayCache:         replayCache,
		Now:                 nowFn,
	})
	if err != nil {
		return nil, err
	}

	acr, _ := verifiedTok.Claims["acr"].(string)
	var authTime time.Time
	if authSec, ok := pqHybridJSONInt64(verifiedTok.Claims["auth_time"]); ok && authSec > 0 {
		authTime = time.Unix(authSec, 0).UTC()
	}
	sid, _ := verifiedTok.Claims["sid"].(string)
	cid, _ := verifiedTok.Claims["client_id"].(string)

	if opts.StepUpPolicy != nil {
		pol := *opts.StepUpPolicy
		if pol.Now == nil {
			pol.Now = nowFn
		}
		if _, stepErr := EvaluateRFC9470StepUpPolicy(pol, acr, authTime); stepErr != nil {
			return nil, stepErr
		}
	}

	if opts.CAEPEngine != nil {
		var reqACRs []string
		var maxAge time.Duration
		if opts.StepUpPolicy != nil {
			reqACRs = opts.StepUpPolicy.effectiveRequiredACRs()
			maxAge = opts.StepUpPolicy.MaxAge
		}
		if _, caepErr := EvaluateSessionZeroTrustPosture(opts.CAEPEngine, SessionZeroTrustContext{
			Issuer:            verifiedTok.Issuer,
			Subject:           verifiedTok.Subject,
			SessionID:         sid,
			TokenIssuedAt:     verifiedTok.IssuedAt,
			TokenACR:          acr,
			AuthTime:          authTime,
			RequiredACRValues: reqACRs,
			MaxAge:            maxAge,
			Now:               now,
		}); caepErr != nil {
			return nil, caepErr
		}
	}

	if opts.EnforceUETRSingleUse {
		for _, d := range presentedDetails {
			if uetr, ok := d.Fields["uetr"].(string); ok && strings.TrimSpace(uetr) != "" {
				uetrKey := "fx-uetr:" + strings.ToLower(strings.TrimSpace(uetr))
				expBound := verifiedTok.ExpiresAt
				if expBound.IsZero() || expBound.Before(now.Add(10*time.Minute)) {
					expBound = now.Add(10 * time.Minute)
				}
				if !replayCache.CheckAndRecord(uetrKey, now, expBound) {
					return nil, fmt.Errorf("%w: settlement UETR already executed", ErrInvalidDPoPProof)
				}
			}
		}
	}

	return &VerifiedRARBoundPQTransaction{
		Subject:              verifiedTok.Subject,
		Issuer:               verifiedTok.Issuer,
		Audience:             verifiedTok.Audience,
		ClientID:             cid,
		SessionID:            sid,
		JWTID:                verifiedTok.JWTID,
		DPoPJWTID:            dpopClaims.JWTID,
		HolderJKT:            dpopClaims.JKT,
		RARSHA256:            expectedRARHash,
		ACR:                  acr,
		AuthTime:             authTime,
		AuthorizationDetails: presentedDetails,
		TokenClaims:          verifiedTok.Claims,
	}, nil
}

// ============================================================================
// 3. OpenID Shared Signals CAEP Continuous Access Evaluation (`CAEPStreamEngine`)
// ============================================================================

// CAEPEventType enumerates the 5 canonical OpenID CAEP 1.0 Continuous Access Evaluation event types.
type CAEPEventType string

const (
	CAEPEventTypeSessionRevoked         CAEPEventType = "session-revoked"
	CAEPEventTypeTokenClaimsChange      CAEPEventType = "token-claims-change"
	CAEPEventTypeCredentialChange       CAEPEventType = "credential-change"
	CAEPEventTypeAssuranceLevelChange   CAEPEventType = "assurance-level-change"
	CAEPEventTypeDeviceComplianceChange CAEPEventType = "device-compliance-change"
)

// SchemaURI returns the canonical OpenID CAEP 1.0 Security Event Token URI for `t`.
func (t CAEPEventType) SchemaURI() string {
	short, uri, err := ParseCAEPEventType(string(t))
	if err != nil || short == "" {
		return ""
	}
	return uri
}

// ParseCAEPEventType normalizes either a short CAEP event slug (`"session-revoked"`, ...) or its full
// OpenID `https://schemas.openid.net/secevent/caep/event-type/...` URI into `(CAEPEventType, schemaURI, nil)`.
func ParseCAEPEventType(raw string) (CAEPEventType, string, error) {
	switch strings.TrimSpace(raw) {
	case string(CAEPEventTypeSessionRevoked), CAEPEventSessionRevoked:
		return CAEPEventTypeSessionRevoked, CAEPEventSessionRevoked, nil
	case string(CAEPEventTypeTokenClaimsChange), CAEPEventTokenClaimsChange:
		return CAEPEventTypeTokenClaimsChange, CAEPEventTokenClaimsChange, nil
	case string(CAEPEventTypeCredentialChange), CAEPEventCredentialChange:
		return CAEPEventTypeCredentialChange, CAEPEventCredentialChange, nil
	case string(CAEPEventTypeAssuranceLevelChange), CAEPEventAssuranceLevelChange:
		return CAEPEventTypeAssuranceLevelChange, CAEPEventAssuranceLevelChange, nil
	case string(CAEPEventTypeDeviceComplianceChange), CAEPEventDeviceComplianceChange:
		return CAEPEventTypeDeviceComplianceChange, CAEPEventDeviceComplianceChange, nil
	default:
		return "", "", fmt.Errorf("%w: unsupported CAEP event type %q", ErrInvalidSecurityEventToken, raw)
	}
}

// CAEPStreamEngineConfig configures `NewCAEPStreamEngine`.
type CAEPStreamEngineConfig struct {
	Issuer         string
	Audience       []string
	SigningKeyPair *CompositePQKeyPair
	MaxQueuedSETs  int
	Now            func() time.Time
}

type caepPostureRecord struct {
	revokedSince          int64
	credentialChangedAt   int64
	credentialRevoked     bool
	deviceCompliant       *bool
	deviceUpdatedAt       int64
	currentACR            string
	assuranceUpdatedAt    int64
	claims                map[string]any
	claimsUpdatedAt       int64
	lastEventType         CAEPEventType
	lastEventTimestamp    int64
}

// EmittedCAEPEvent represents a signed post-quantum (`MLDSA65-Ed25519`) RFC 8417 `secevent+jwt`
// emitted by `EmitCAEPEvent`.
type EmittedCAEPEvent struct {
	JWTID          string        `json:"jti"`
	EventType      CAEPEventType `json:"event_type"`
	EventSchemaURI string        `json:"event_schema_uri"`
	Subject        string        `json:"subject"`
	SessionID      string        `json:"session_id,omitempty"`
	SET            string        `json:"set"`
	IssuedAt       time.Time     `json:"issued_at"`
}

// CAEPStreamEngine is a concurrency-safe OpenID Shared Signals CAEP 1.0 continuous access evaluation
// engine that signs post-quantum `secevent+jwt` SETs (`MLDSA65-Ed25519`, omitting `exp` per RFC 8417 §2.2),
// ingests remote SETs, and evaluates real-time Zero-Trust session posture.
type CAEPStreamEngine struct {
	issuer      string
	audience    []string
	signingKP   *CompositePQKeyPair
	maxQueued   int
	clock       func() time.Time
	replayCache *DPoPReplayCache

	mu          sync.RWMutex
	bySubject   map[string]*caepPostureRecord
	bySession   map[string]*caepPostureRecord
	streamQueue []EmittedCAEPEvent
	subscribers []func(EmittedCAEPEvent)
}

// NewCAEPStreamEngine initializes a ready-to-use `CAEPStreamEngine`.
func NewCAEPStreamEngine(cfg CAEPStreamEngineConfig) (*CAEPStreamEngine, error) {
	iss := strings.TrimSpace(cfg.Issuer)
	if iss == "" {
		iss = "https://ssf.rawgo.local"
	}
	kp := cfg.SigningKeyPair
	if kp == nil {
		var err error
		kp, err = GenerateCompositePQKeyPair()
		if err != nil {
			return nil, err
		}
	}
	aud := slices.Clone(cfg.Audience)
	if len(aud) == 0 {
		aud = []string{iss}
	}
	maxQ := cfg.MaxQueuedSETs
	if maxQ <= 0 {
		maxQ = 4096
	}
	clk := cfg.Now
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	return &CAEPStreamEngine{
		issuer:      iss,
		audience:    aud,
		signingKP:   kp,
		maxQueued:   maxQ,
		clock:       clk,
		replayCache: NewDPoPReplayCache(16384),
		bySubject:   make(map[string]*caepPostureRecord),
		bySession:   make(map[string]*caepPostureRecord),
	}, nil
}

// PublicKey returns the composite `MLDSA65-Ed25519` public key used to verify SETs from `e`.
func (e *CAEPStreamEngine) PublicKey() *CompositePQPublicKey {
	if e == nil || e.signingKP == nil {
		return nil
	}
	return e.signingKP.PublicKey()
}

// Subscribe registers a reactive listener invoked synchronously whenever a CAEP event is emitted.
func (e *CAEPStreamEngine) Subscribe(fn func(EmittedCAEPEvent)) {
	if e == nil || fn == nil {
		return
	}
	e.mu.Lock()
	e.subscribers = append(e.subscribers, fn)
	e.mu.Unlock()
}

// DrainEvents returns a snapshot of queued CAEP events (optionally acknowledging `ackJTIs`).
func (e *CAEPStreamEngine) DrainEvents(ackJTIs ...string) []EmittedCAEPEvent {
	if e == nil {
		return nil
	}
	ack := make(map[string]bool, len(ackJTIs))
	for _, id := range ackJTIs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ack[trimmed] = true
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(ack) > 0 {
		filtered := e.streamQueue[:0]
		for _, item := range e.streamQueue {
			if !ack[item.JWTID] {
				filtered = append(filtered, item)
			}
		}
		e.streamQueue = filtered
	}
	return slices.Clone(e.streamQueue)
}

// CAEPEventInput describes a CAEP 1.0 security event to emit via `EmitCAEPEvent`.
type CAEPEventInput struct {
	EventType       CAEPEventType
	Subject         string
	SessionID       string
	Issuer          string
	Audience        []string
	Reason          string
	InitiatingEntity string
	ChangeType      string         // For credential-change: "revoke", "compromise", "update", "create"
	CredentialType  string         // e.g. "fido2-passkey", "password", "x509"
	CurrentACR      string         // For assurance-level-change
	PreviousACR     string         // For assurance-level-change
	CurrentStatus   string         // For device-compliance-change: "compliant" or "not-compliant"
	PreviousStatus  string         // For device-compliance-change
	Claims          map[string]any // For token-claims-change
	EventTimestamp  time.Time
	Deterministic   bool
}

// EmitCAEPEvent validates `evt`, signs a post-quantum `MLDSA65-Ed25519` RFC 8417 `secevent+jwt`
// (strictly omitting `exp`), updates `engine`'s zero-trust session/subject state, and notifies subscribers.
func EmitCAEPEvent(engine *CAEPStreamEngine, evt CAEPEventInput) (*EmittedCAEPEvent, error) {
	if engine == nil {
		return nil, ErrInvalidSecurityEventToken
	}
	normType, schemaURI, err := ParseCAEPEventType(string(evt.EventType))
	if err != nil {
		return nil, err
	}
	sub := strings.TrimSpace(evt.Subject)
	sid := strings.TrimSpace(evt.SessionID)
	if sub == "" && sid == "" {
		return nil, fmt.Errorf("%w: CAEP event requires non-empty Subject or SessionID", ErrInvalidSecurityEventToken)
	}

	now := engine.clock().UTC()
	evtTime := evt.EventTimestamp.UTC()
	if evtTime.IsZero() {
		evtTime = now
	}
	evtTS := evtTime.Unix()

	eventBody := map[string]any{
		"event_timestamp": evtTS,
	}
	if r := strings.TrimSpace(evt.Reason); r != "" {
		eventBody["reason_admin"] = map[string]string{"en": r}
	}
	if initEnt := strings.TrimSpace(evt.InitiatingEntity); initEnt != "" {
		eventBody["initiating_entity"] = initEnt
	}

	switch normType {
	case CAEPEventTypeSessionRevoked:
		// Standard session-revoked payload
	case CAEPEventTypeTokenClaimsChange:
		if len(evt.Claims) == 0 {
			return nil, fmt.Errorf("%w: token-claims-change requires non-empty Claims", ErrInvalidSecurityEventToken)
		}
		eventBody["claims"] = maps.Clone(evt.Claims)
	case CAEPEventTypeCredentialChange:
		ct := strings.ToLower(strings.TrimSpace(evt.ChangeType))
		if ct == "" {
			ct = "revoke"
		}
		credType := strings.TrimSpace(evt.CredentialType)
		if credType == "" {
			credType = "fido2"
		}
		eventBody["change_type"] = ct
		eventBody["credential_type"] = credType
	case CAEPEventTypeAssuranceLevelChange:
		cur := strings.TrimSpace(evt.CurrentACR)
		if cur == "" {
			return nil, fmt.Errorf("%w: assurance-level-change requires CurrentACR", ErrInvalidSecurityEventToken)
		}
		eventBody["current_level"] = cur
		if prev := strings.TrimSpace(evt.PreviousACR); prev != "" {
			eventBody["previous_level"] = prev
		}
	case CAEPEventTypeDeviceComplianceChange:
		cur := strings.ToLower(strings.TrimSpace(evt.CurrentStatus))
		if cur != "compliant" && cur != "not-compliant" {
			return nil, fmt.Errorf("%w: device-compliance-change CurrentStatus must be 'compliant' or 'not-compliant'", ErrInvalidSecurityEventToken)
		}
		eventBody["current_status"] = cur
		if prev := strings.ToLower(strings.TrimSpace(evt.PreviousStatus)); prev != "" {
			eventBody["previous_status"] = prev
		}
	}

	subIss := strings.TrimSpace(evt.Issuer)
	if subIss == "" {
		subIss = engine.issuer
	}
	var subID map[string]any
	if sid != "" && sub != "" {
		subID = map[string]any{"format": "session_id", "session_id": sid, "iss": subIss, "sub": sub}
	} else if sid != "" {
		subID = map[string]any{"format": "session_id", "session_id": sid}
	} else {
		subID = map[string]any{"format": "iss_sub", "iss": subIss, "sub": sub}
	}

	var rnd [16]byte
	if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
		return nil, err
	}
	jti := "set_pq_" + base64.RawURLEncoding.EncodeToString(rnd[:])

	aud := slices.Clone(evt.Audience)
	if len(aud) == 0 {
		aud = slices.Clone(engine.audience)
	}
	var audClaim any = aud
	if len(aud) == 1 {
		audClaim = aud[0]
	}

	// RFC 8417 §2.2: `exp` is intentionally omitted so SETs can never be confused with access tokens.
	setClaims := map[string]any{
		"iss":    engine.issuer,
		"aud":    audClaim,
		"jti":    jti,
		"iat":    now.Unix(),
		"toe":    evtTS,
		"sub_id": subID,
		"events": map[string]any{
			schemaURI: eventBody,
		},
	}
	if sub != "" {
		setClaims["sub"] = sub
	}

	rawSET, err := SignCompositePQJWT(engine.signingKP, setClaims, &CompositePQSignOptions{
		Typ:           SecurityEventTokenTyp,
		Deterministic: evt.Deterministic,
	})
	if err != nil {
		return nil, err
	}

	emitted := EmittedCAEPEvent{
		JWTID:          jti,
		EventType:      normType,
		EventSchemaURI: schemaURI,
		Subject:        sub,
		SessionID:      sid,
		SET:            rawSET,
		IssuedAt:       now,
	}

	var subs []func(EmittedCAEPEvent)
	engine.mu.Lock()
	engine.applyEventLocked(subIss, sub, sid, normType, evtTS, eventBody)
	if len(engine.streamQueue) >= engine.maxQueued {
		engine.streamQueue = engine.streamQueue[1:]
	}
	engine.streamQueue = append(engine.streamQueue, emitted)
	subs = slices.Clone(engine.subscribers)
	engine.mu.Unlock()

	for _, fn := range subs {
		fn(emitted)
	}
	return &emitted, nil
}

// IngestSignedCAEPEvent verifies an inbound `MLDSA65-Ed25519` `secevent+jwt` against `trustedPub`
// (rejecting any SET carrying `exp`, `scope`, or replayed `jti`) and updates `e`'s posture state.
func (e *CAEPStreamEngine) IngestSignedCAEPEvent(rawSET string, trustedPub CompositePQPublicKeyProvider) (*VerifiedCompositePQJWT, error) {
	if e == nil {
		return nil, ErrInvalidSecurityEventToken
	}
	if trustedPub == nil {
		trustedPub = e.signingKP
	}
	now := e.clock().UTC()
	verified, err := VerifyCompositePQJWT(rawSET, trustedPub, CompositePQVerifyOptions{
		ExpectedTyp: SecurityEventTokenTyp,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSecurityEventToken, err)
	}
	if _, hasExp := verified.Claims["exp"]; hasExp {
		return nil, fmt.Errorf("%w: RFC 8417 SET must not include exp claim", ErrInvalidSecurityEventToken)
	}
	if _, hasScope := verified.Claims["scope"]; hasScope {
		return nil, fmt.Errorf("%w: OAuth scope claim forbidden in SET", ErrInvalidSecurityEventToken)
	}
	if verified.JWTID == "" || !e.replayCache.CheckAndRecord("pqset:"+verified.Issuer+":"+verified.JWTID, now, now.Add(24*time.Hour)) {
		return nil, fmt.Errorf("%w: missing or replayed SET jti", ErrInvalidSecurityEventToken)
	}

	eventsObj, ok := verified.Claims["events"].(map[string]any)
	if !ok || len(eventsObj) == 0 {
		return nil, ErrInvalidSecurityEventToken
	}
	subIDMap, _ := verified.Claims["sub_id"].(map[string]any)
	subIss, _ := subIDMap["iss"].(string)
	if subIss == "" {
		subIss = verified.Issuer
	}
	sub, _ := subIDMap["sub"].(string)
	if sub == "" {
		sub = verified.Subject
	}
	sid, _ := subIDMap["session_id"].(string)

	defaultTS := verified.IssuedAt.Unix()
	if toeSec, ok := pqHybridJSONInt64(verified.Claims["toe"]); ok && toeSec > 0 {
		defaultTS = toeSec
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	for rawURI, rawBody := range eventsObj {
		evType, _, pErr := ParseCAEPEventType(rawURI)
		if pErr != nil {
			return nil, pErr
		}
		bodyMap, ok := rawBody.(map[string]any)
		if !ok {
			return nil, ErrInvalidSecurityEventToken
		}
		evtTS := defaultTS
		if tsSec, ok := pqHybridJSONInt64(bodyMap["event_timestamp"]); ok && tsSec > 0 {
			evtTS = tsSec
		}
		e.applyEventLocked(subIss, sub, sid, evType, evtTS, bodyMap)
	}
	return verified, nil
}

func (e *CAEPStreamEngine) applyEventLocked(iss, sub, sid string, evType CAEPEventType, evtTS int64, body map[string]any) {
	var targets []*caepPostureRecord
	if sid != "" {
		rec := e.bySession[sid]
		if rec == nil {
			rec = &caepPostureRecord{}
			e.bySession[sid] = rec
		}
		targets = append(targets, rec)
	}
	// Session-specific revocations apply to that session; subject-wide events (or events without sid) apply to subject.
	if sub != "" && (sid == "" || evType != CAEPEventTypeSessionRevoked) {
		subKey := strings.TrimSpace(iss) + "|" + sub
		rec := e.bySubject[subKey]
		if rec == nil {
			rec = &caepPostureRecord{}
			e.bySubject[subKey] = rec
		}
		targets = append(targets, rec)
	}

	for _, rec := range targets {
		if evtTS >= rec.lastEventTimestamp {
			rec.lastEventType = evType
			rec.lastEventTimestamp = evtTS
		}
		switch evType {
		case CAEPEventTypeSessionRevoked:
			if evtTS > rec.revokedSince {
				rec.revokedSince = evtTS
			}
		case CAEPEventTypeCredentialChange:
			ct, _ := body["change_type"].(string)
			ct = strings.ToLower(strings.TrimSpace(ct))
			if ct == "" || ct == "revoke" || ct == "compromise" || ct == "delete" || ct == "update" {
				rec.credentialRevoked = true
				if evtTS > rec.credentialChangedAt {
					rec.credentialChangedAt = evtTS
				}
			}
		case CAEPEventTypeDeviceComplianceChange:
			cur, _ := body["current_status"].(string)
			compliant := strings.EqualFold(strings.TrimSpace(cur), "compliant")
			if evtTS >= rec.deviceUpdatedAt {
				rec.deviceCompliant = &compliant
				rec.deviceUpdatedAt = evtTS
			}
		case CAEPEventTypeAssuranceLevelChange:
			cur, _ := body["current_level"].(string)
			if evtTS >= rec.assuranceUpdatedAt {
				rec.currentACR = strings.TrimSpace(cur)
				rec.assuranceUpdatedAt = evtTS
			}
		case CAEPEventTypeTokenClaimsChange:
			if claimsMap, ok := body["claims"].(map[string]any); ok {
				if rec.claims == nil {
					rec.claims = make(map[string]any, len(claimsMap))
				}
				for k, v := range claimsMap {
					rec.claims[k] = v
				}
				if evtTS > rec.claimsUpdatedAt {
					rec.claimsUpdatedAt = evtTS
				}
				if acrVal, ok := claimsMap["acr"].(string); ok && evtTS >= rec.assuranceUpdatedAt {
					rec.currentACR = strings.TrimSpace(acrVal)
					rec.assuranceUpdatedAt = evtTS
				}
			}
		}
	}
}

// SessionZeroTrustContext supplies session, token, and policy parameters to `EvaluateSessionZeroTrustPosture`.
type SessionZeroTrustContext struct {
	Issuer                 string
	Subject                string
	SessionID              string
	TokenIssuedAt          time.Time
	TokenACR               string
	AuthTime               time.Time
	TokenClaims            map[string]any
	RequiredACRValues      []string
	MaxAge                 time.Duration
	RequireCompliantDevice bool
	RequiredClaims         map[string]any
	Now                    time.Time
}

// ZeroTrustPostureDecision summarizes real-time CAEP Continuous Access Evaluation posture.
type ZeroTrustPostureDecision struct {
	Allowed          bool                   `json:"allowed"`
	DeniedByEvent    CAEPEventType          `json:"denied_by_event,omitempty"`
	Reason           string                 `json:"reason,omitempty"`
	EffectiveACR     string                 `json:"effective_acr,omitempty"`
	DeviceCompliant  bool                   `json:"device_compliant"`
	EffectiveClaims  map[string]any         `json:"effective_claims,omitempty"`
	StepUpDecision   *RFC9470StepUpDecision `json:"step_up_decision,omitempty"`
	WWWAuthenticate  string                 `json:"www_authenticate,omitempty"`
}

// EvaluateSessionZeroTrustPosture evaluates a live session/token against all CAEP 1.0 security events
// ingested by `engine` (`session-revoked`, `credential-change`, `device-compliance-change`,
// `assurance-level-change`, and `token-claims-change`).
func EvaluateSessionZeroTrustPosture(
	engine *CAEPStreamEngine,
	ctx SessionZeroTrustContext,
) (*ZeroTrustPostureDecision, error) {
	if engine == nil {
		return nil, ErrInvalidSecurityEventToken
	}
	sub := strings.TrimSpace(ctx.Subject)
	sid := strings.TrimSpace(ctx.SessionID)
	if sub == "" && sid == "" {
		return nil, ErrUnauthenticated
	}

	iss := strings.TrimSpace(ctx.Issuer)
	if iss == "" {
		iss = engine.issuer
	}
	now := ctx.Now.UTC()
	if now.IsZero() {
		now = engine.clock().UTC()
	}
	iatUnix := ctx.TokenIssuedAt.UTC().Unix()

	effectiveClaims := make(map[string]any, len(ctx.TokenClaims))
	maps.Copy(effectiveClaims, ctx.TokenClaims)
	effectiveACR := strings.TrimSpace(ctx.TokenACR)
	deviceCompliant := true
	hasDeviceSignal := false

	var revokedSince int64
	var credRevoked bool
	var credRevokedAt int64
	var latestAssuranceAt int64

	engine.mu.RLock()
	var records []*caepPostureRecord
	if sub != "" {
		if r := engine.bySubject[iss+"|"+sub]; r != nil {
			records = append(records, r)
		}
		if iss != engine.issuer {
			if r := engine.bySubject[engine.issuer+"|"+sub]; r != nil {
				records = append(records, r)
			}
		}
	}
	if sid != "" {
		if r := engine.bySession[sid]; r != nil {
			records = append(records, r)
		}
	}
	for _, r := range records {
		if r.revokedSince > revokedSince {
			revokedSince = r.revokedSince
		}
		if r.credentialRevoked && r.credentialChangedAt >= credRevokedAt {
			credRevoked = true
			credRevokedAt = r.credentialChangedAt
		}
		if r.deviceCompliant != nil {
			hasDeviceSignal = true
			if !*r.deviceCompliant {
				deviceCompliant = false
			}
		}
		if r.assuranceUpdatedAt > latestAssuranceAt && r.currentACR != "" {
			latestAssuranceAt = r.assuranceUpdatedAt
			effectiveACR = r.currentACR
		}
		for k, v := range r.claims {
			effectiveClaims[k] = v
		}
	}
	engine.mu.RUnlock()

	if revokedSince > 0 && (ctx.TokenIssuedAt.IsZero() || iatUnix <= revokedSince) {
		return &ZeroTrustPostureDecision{
			Allowed:         false,
			DeniedByEvent:   CAEPEventTypeSessionRevoked,
			Reason:          "session revoked via CAEP security event",
			WWWAuthenticate: `Bearer error="invalid_token", error_description="caep_session_revoked"`,
		}, ErrCAEPSessionRevoked
	}

	if credRevoked && (ctx.TokenIssuedAt.IsZero() || iatUnix <= credRevokedAt) {
		return &ZeroTrustPostureDecision{
			Allowed:         false,
			DeniedByEvent:   CAEPEventTypeCredentialChange,
			Reason:          "credential revoked or rotated via CAEP security event",
			WWWAuthenticate: `Bearer error="invalid_token", error_description="caep_credential_change"`,
		}, ErrCAEPSessionRevoked
	}

	if !deviceCompliant || (ctx.RequireCompliantDevice && !hasDeviceSignal) {
		return &ZeroTrustPostureDecision{
			Allowed:         false,
			DeniedByEvent:   CAEPEventTypeDeviceComplianceChange,
			Reason:          "endpoint failed Zero-Trust device compliance posture",
			DeviceCompliant: false,
			WWWAuthenticate: `Bearer error="invalid_token", error_description="caep_device_non_compliant"`,
		}, ErrCAEPSessionRevoked
	}

	if len(ctx.RequiredACRValues) > 0 || ctx.MaxAge > 0 {
		stepDecision, stepErr := EvaluateRFC9470StepUpPolicy(StepUpPolicy{
			RequiredACRValues: ctx.RequiredACRValues,
			MaxAge:            ctx.MaxAge,
			Now:               func() time.Time { return now },
		}, effectiveACR, ctx.AuthTime)
		if stepErr != nil {
			return &ZeroTrustPostureDecision{
				Allowed:         false,
				DeniedByEvent:   CAEPEventTypeAssuranceLevelChange,
				Reason:          stepDecision.ErrorDescription,
				EffectiveACR:    effectiveACR,
				DeviceCompliant: deviceCompliant,
				EffectiveClaims: effectiveClaims,
				StepUpDecision:  stepDecision,
				WWWAuthenticate: stepDecision.WWWAuthenticate,
			}, stepErr
		}
	}

	if len(ctx.RequiredClaims) > 0 {
		for reqKey, reqVal := range ctx.RequiredClaims {
			gotVal, exists := effectiveClaims[reqKey]
			if !exists || fmt.Sprint(gotVal) != fmt.Sprint(reqVal) {
				return &ZeroTrustPostureDecision{
					Allowed:         false,
					DeniedByEvent:   CAEPEventTypeTokenClaimsChange,
					Reason:          fmt.Sprintf("required claim %q does not satisfy zero-trust policy after token-claims-change", reqKey),
					EffectiveACR:    effectiveACR,
					DeviceCompliant: deviceCompliant,
					EffectiveClaims: effectiveClaims,
				}, ErrForbidden
			}
		}
	}

	return &ZeroTrustPostureDecision{
		Allowed:         true,
		EffectiveACR:    effectiveACR,
		DeviceCompliant: deviceCompliant,
		EffectiveClaims: effectiveClaims,
	}, nil
}

// ============================================================================
// 4. Post-Quantum Selective-Disclosure Salted Merkle Credentials
//    (`ML-DSA-65 + Ed25519` Root Signature + 128-bit Per-Leaf Blinding Salts)
// ============================================================================

const (
	// SelectiveMerkleCredentialTyp is the JOSE `typ` header for signed salted-Merkle root credentials.
	SelectiveMerkleCredentialTyp = "vc+merkle-pq+jwt"

	// SelectiveMerkleKeyBindingTyp is the JOSE `typ` header for holder key-binding proofs over Merkle presentations.
	SelectiveMerkleKeyBindingTyp = "kb+merkle-pq+jwt"

	selectiveMerkleSaltBytes  = 16 // 128-bit CSPRNG per-leaf blinding salt
	maxSelectiveMerkleClaims  = 256
	selectiveMerkleLeafDomain = "rawgo-merkle-vc-leaf-v1\x00"
	selectiveMerkleNodeDomain = "rawgo-merkle-vc-node-v1\x00"
)

// MerkleSiblingNode represents a single sibling hash along a directional RFC 9162 binary Merkle inclusion path.
type MerkleSiblingNode struct {
	Position string `json:"pos"`  // "left" or "right"
	Hash     string `json:"hash"` // unpadded Base64URL 32-byte SHA-256 node hash
}

// SelectiveMerkleLeaf represents a private salted claim leaf stored inside the holder's wallet.
type SelectiveMerkleLeaf struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	Value    any    `json:"value"`
	Salt     string `json:"salt"` // unpadded Base64URL of 16 CSPRNG bytes (128 bits)
	LeafHash string `json:"leaf_hash"`
	Decoy    bool   `json:"decoy,omitempty"`
}

// SelectiveDisclosedLeaf carries ONLY a holder-selected claim leaf and its sibling Merkle audit path.
type SelectiveDisclosedLeaf struct {
	Index     int                 `json:"index"`
	Name      string              `json:"name"`
	Value     any                 `json:"value"`
	Salt      string              `json:"salt"`
	AuditPath []MerkleSiblingNode `json:"audit_path"`
}

// SelectiveMerkleCredential represents an `MLDSA65-Ed25519`-signed salted Merkle attribute credential.
// String() and GoString() redact private attribute leaves and blinding salts.
type SelectiveMerkleCredential struct {
	CredentialID string                `json:"credential_id"`
	Issuer       string                `json:"issuer"`
	Subject      string                `json:"subject"`
	VCT          string                `json:"vct"`
	MerkleRoot   string                `json:"merkle_root"`
	LeafCount    int                   `json:"leaf_count"`
	HolderJKT    string                `json:"holder_jkt,omitempty"`
	IssuedAt     time.Time             `json:"issued_at"`
	ExpiresAt    time.Time             `json:"expires_at,omitempty"`
	IssuerJWT    string                `json:"issuer_jwt"`
	Leaves       []SelectiveMerkleLeaf `json:"leaves"`
}

// String redacts private attribute values and salts when formatting SelectiveMerkleCredential.
func (c *SelectiveMerkleCredential) String() string {
	if c == nil {
		return "<nil>"
	}
	return fmt.Sprintf("SelectiveMerkleCredential{ID:%q, VCT:%q, MerkleRoot:%q, Leaves:%d [REDACTED]}",
		c.CredentialID, c.VCT, c.MerkleRoot, c.LeafCount)
}

// GoString redacts private attribute values and salts when formatting with %#v.
func (c *SelectiveMerkleCredential) GoString() string { return c.String() }

// SelectivePresentation contains the `MLDSA65-Ed25519` signed root `IssuerJWT`, ONLY the disclosed
// leaves + sibling Merkle paths (`0` undisclosed claim names, values, or salts), and optional holder key binding.
type SelectivePresentation struct {
	IssuerJWT        string                   `json:"issuer_jwt"`
	MerkleRoot       string                   `json:"merkle_root"`
	LeafCount        int                      `json:"leaf_count"`
	DisclosedLeaves  []SelectiveDisclosedLeaf `json:"disclosed_leaves"`
	HolderBindingJWT string                   `json:"holder_binding_jwt,omitempty"`
}

// SelectiveMerkleIssueOptions configures `IssueSelectiveMerkleCredential`.
type SelectiveMerkleIssueOptions struct {
	CredentialID  string
	Issuer        string
	Subject       string
	VCT           string
	Claims        map[string]any
	DecoyLeaves   int
	HolderKey     CompositePQPublicKeyProvider
	Status        *StatusListReference
	IssuedAt      time.Time
	ExpiresAt     time.Time
	TTL           time.Duration
	Deterministic bool
}

// SelectivePresentationOptions configures `DeriveSelectiveMerklePresentation`.
type SelectivePresentationOptions struct {
	HolderKeyPair *CompositePQKeyPair
	Audience      string
	Nonce         string
	IssuedAt      time.Time
	Deterministic bool
}

// SelectiveVerifyOptions configures `VerifySelectiveMerklePresentation`.
type SelectiveVerifyOptions struct {
	ExpectedIssuer       string
	ExpectedVCT          string
	ExpectedAudience     string
	ExpectedNonce        string
	RequireHolderBinding bool
	RequiredClaims       []string
	TrustedIssuerJWKS    []map[string]any
	StatusListResolver   StatusListResolver
	ReplayCache          *DPoPReplayCache
	ClockSkew            time.Duration
	Now                  func() time.Time
}

// VerifiedSelectiveMerklePresentation holds the verified metadata and disclosed claims map
// extracted by `VerifySelectiveMerklePresentation`.
type VerifiedSelectiveMerklePresentation struct {
	CredentialID    string         `json:"credential_id"`
	Issuer          string         `json:"issuer"`
	Subject         string         `json:"subject"`
	VCT             string         `json:"vct"`
	MerkleRoot      string         `json:"merkle_root"`
	LeafCount       int            `json:"leaf_count"`
	HolderJKT       string         `json:"holder_jkt,omitempty"`
	IssuedAt        time.Time      `json:"issued_at"`
	ExpiresAt       time.Time      `json:"expires_at,omitempty"`
	DisclosedClaims map[string]any `json:"disclosed_claims"`
}

func computeSaltedMerkleLeafHash(index int, name string, value any, salt16 []byte, decoy bool) ([32]byte, error) {
	var zero [32]byte
	if index < 0 || len(salt16) != selectiveMerkleSaltBytes {
		return zero, ErrInvalidSelectiveMerkleCredential
	}
	var valCanon []byte
	if !decoy {
		if strings.TrimSpace(name) == "" || !isValidRARKey(name) {
			return zero, ErrInvalidSelectiveMerkleCredential
		}
		var buf bytes.Buffer
		if err := writeJCSCanonicalValue(&buf, value, 0); err != nil {
			return zero, ErrInvalidSelectiveMerkleCredential
		}
		valCanon = buf.Bytes()
	}

	h := sha256.New()
	_, _ = h.Write([]byte{0x00}) // RFC 9162 leaf domain byte
	_, _ = h.Write([]byte(selectiveMerkleLeafDomain))
	var u32 [4]byte
	binary.BigEndian.PutUint32(u32[:], uint32(index))
	_, _ = h.Write(u32[:])
	if decoy {
		_, _ = h.Write([]byte{1})
	} else {
		_, _ = h.Write([]byte{0})
	}
	binary.BigEndian.PutUint32(u32[:], uint32(len(name)))
	_, _ = h.Write(u32[:])
	_, _ = h.Write([]byte(name))
	binary.BigEndian.PutUint32(u32[:], uint32(len(salt16)))
	_, _ = h.Write(u32[:])
	_, _ = h.Write(salt16)
	binary.BigEndian.PutUint32(u32[:], uint32(len(valCanon)))
	_, _ = h.Write(u32[:])
	_, _ = h.Write(valCanon)

	var out [32]byte
	h.Sum(out[:0])
	return out, nil
}

func computeMerkleInteriorHash(left, right [32]byte) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte{0x01}) // RFC 9162 interior node domain byte
	_, _ = h.Write([]byte(selectiveMerkleNodeDomain))
	_, _ = h.Write(left[:])
	_, _ = h.Write(right[:])
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func largestPowerOfTwoLessThan(n int) int {
	k := 1
	for (k << 1) < n {
		k <<= 1
	}
	return k
}

func computeSelectiveMerkleRoot(leafHashes [][32]byte) [32]byte {
	n := len(leafHashes)
	if n == 0 {
		return sha256.Sum256(nil)
	}
	if n == 1 {
		return leafHashes[0]
	}
	k := largestPowerOfTwoLessThan(n)
	left := computeSelectiveMerkleRoot(leafHashes[:k])
	right := computeSelectiveMerkleRoot(leafHashes[k:])
	return computeMerkleInteriorHash(left, right)
}

func buildSelectiveMerkleAuditPath(leafHashes [][32]byte, targetIdx int) []MerkleSiblingNode {
	n := len(leafHashes)
	if n <= 1 {
		return nil
	}
	k := largestPowerOfTwoLessThan(n)
	if targetIdx < k {
		sub := buildSelectiveMerkleAuditPath(leafHashes[:k], targetIdx)
		rightRoot := computeSelectiveMerkleRoot(leafHashes[k:])
		return append(sub, MerkleSiblingNode{
			Position: "right",
			Hash:     base64.RawURLEncoding.EncodeToString(rightRoot[:]),
		})
	}
	sub := buildSelectiveMerkleAuditPath(leafHashes[k:], targetIdx-k)
	leftRoot := computeSelectiveMerkleRoot(leafHashes[:k])
	return append(sub, MerkleSiblingNode{
		Position: "left",
		Hash:     base64.RawURLEncoding.EncodeToString(leftRoot[:]),
	})
}

func expectedMerkleSiblingPositions(leafIndex, totalLeaves int) ([]string, error) {
	if totalLeaves <= 0 || leafIndex < 0 || leafIndex >= totalLeaves {
		return nil, ErrInvalidSelectiveMerklePresentation
	}
	var topDown []string
	offset := 0
	size := totalLeaves
	for size > 1 {
		k := largestPowerOfTwoLessThan(size)
		if leafIndex < offset+k {
			topDown = append(topDown, "right")
			size = k
		} else {
			topDown = append(topDown, "left")
			offset += k
			size -= k
		}
	}
	slices.Reverse(topDown) // Convert top-down split decisions to bottom-up audit path order
	return topDown, nil
}

func verifySelectiveMerkleAuditPath(leafHash [32]byte, leafIndex, totalLeaves int, path []MerkleSiblingNode, expectedRoot [32]byte) error {
	expectedPositions, err := expectedMerkleSiblingPositions(leafIndex, totalLeaves)
	if err != nil {
		return err
	}
	if len(path) != len(expectedPositions) {
		return fmt.Errorf("%w: audit path length %d does not match tree topology %d",
			ErrInvalidSelectiveMerklePresentation, len(path), len(expectedPositions))
	}
	cur := leafHash
	for i, step := range path {
		if step.Position != expectedPositions[i] {
			return fmt.Errorf("%w: audit path position mismatch at depth %d", ErrInvalidSelectiveMerklePresentation, i)
		}
		sibBytes, err := pqCompDecodeStrictB64URL(step.Hash)
		if err != nil || len(sibBytes) != sha256.Size {
			return fmt.Errorf("%w: invalid sibling hash encoding", ErrInvalidSelectiveMerklePresentation)
		}
		var sib [32]byte
		copy(sib[:], sibBytes)
		if step.Position == "right" {
			cur = computeMerkleInteriorHash(cur, sib)
		} else {
			cur = computeMerkleInteriorHash(sib, cur)
		}
	}
	if subtle.ConstantTimeCompare(cur[:], expectedRoot[:]) != 1 {
		return fmt.Errorf("%w: Merkle root mismatch", ErrInvalidSelectiveMerklePresentation)
	}
	return nil
}

func computeSelectivePresentationBindingHash(issuerJWT string, leaves []SelectiveDisclosedLeaf) (string, error) {
	h := sha256.New()
	_, _ = h.Write([]byte("rawgo-selective-merkle-pres-v1\x00"))
	_, _ = h.Write([]byte(issuerJWT))
	_, _ = h.Write([]byte{0x00})
	for _, leaf := range leaves {
		var valBuf bytes.Buffer
		if err := writeJCSCanonicalValue(&valBuf, leaf.Value, 0); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%d|%s|%s|", leaf.Index, leaf.Name, leaf.Salt)
		_, _ = h.Write(valBuf.Bytes())
		_, _ = h.Write([]byte{0x00})
	}
	sum := h.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(sum), nil
}

// IssueSelectiveMerkleCredential constructs a salted binary Merkle tree over `opts.Claims`
// using fresh 128-bit CSPRNG per-leaf blinding salts (plus optional `DecoyLeaves`) and signs
// ONLY the Merkle root and credential metadata using composite post-quantum `MLDSA65-Ed25519`.
func IssueSelectiveMerkleCredential(
	issuerKP *CompositePQKeyPair,
	opts SelectiveMerkleIssueOptions,
) (*SelectiveMerkleCredential, error) {
	if issuerKP == nil {
		return nil, ErrInvalidCompositePQKey
	}
	iss := strings.TrimSpace(opts.Issuer)
	sub := strings.TrimSpace(opts.Subject)
	vct := strings.TrimSpace(opts.VCT)
	if vct == "" {
		vct = "urn:rawgo:vc:selective-merkle:v1"
	}
	if iss == "" || sub == "" {
		return nil, fmt.Errorf("%w: issuer and subject are required", ErrInvalidSelectiveMerkleCredential)
	}
	if len(opts.Claims) == 0 || len(opts.Claims) > maxSelectiveMerkleClaims || opts.DecoyLeaves < 0 || len(opts.Claims)+opts.DecoyLeaves > maxSelectiveMerkleClaims {
		return nil, fmt.Errorf("%w: claims count must be 1..%d", ErrInvalidSelectiveMerkleCredential, maxSelectiveMerkleClaims)
	}

	claimKeys := make([]string, 0, len(opts.Claims))
	for k := range opts.Claims {
		if !isValidRARKey(k) {
			return nil, fmt.Errorf("%w: invalid claim name %q", ErrInvalidSelectiveMerkleCredential, k)
		}
		claimKeys = append(claimKeys, k)
	}
	slices.Sort(claimKeys)

	totalLeaves := len(claimKeys) + opts.DecoyLeaves
	leaves := make([]SelectiveMerkleLeaf, totalLeaves)
	leafHashes := make([][32]byte, totalLeaves)

	for i, name := range claimKeys {
		var salt16 [selectiveMerkleSaltBytes]byte
		if _, err := io.ReadFull(rand.Reader, salt16[:]); err != nil {
			return nil, err
		}
		valCopy := cloneRARValue(opts.Claims[name])
		lh, err := computeSaltedMerkleLeafHash(i, name, valCopy, salt16[:], false)
		if err != nil {
			return nil, err
		}
		leaves[i] = SelectiveMerkleLeaf{
			Index:    i,
			Name:     name,
			Value:    valCopy,
			Salt:     base64.RawURLEncoding.EncodeToString(salt16[:]),
			LeafHash: base64.RawURLEncoding.EncodeToString(lh[:]),
		}
		leafHashes[i] = lh
	}

	for d := 0; d < opts.DecoyLeaves; d++ {
		idx := len(claimKeys) + d
		var salt16 [selectiveMerkleSaltBytes]byte
		if _, err := io.ReadFull(rand.Reader, salt16[:]); err != nil {
			return nil, err
		}
		lh, err := computeSaltedMerkleLeafHash(idx, "", nil, salt16[:], true)
		if err != nil {
			return nil, err
		}
		leaves[idx] = SelectiveMerkleLeaf{
			Index:    idx,
			Salt:     base64.RawURLEncoding.EncodeToString(salt16[:]),
			LeafHash: base64.RawURLEncoding.EncodeToString(lh[:]),
			Decoy:    true,
		}
		leafHashes[idx] = lh
	}

	root := computeSelectiveMerkleRoot(leafHashes)
	merkleRootB64 := base64.RawURLEncoding.EncodeToString(root[:])

	iat := opts.IssuedAt.UTC()
	if iat.IsZero() {
		iat = time.Now().UTC()
	}
	exp := opts.ExpiresAt.UTC()
	if exp.IsZero() && opts.TTL > 0 {
		exp = iat.Add(opts.TTL)
	}
	if exp.IsZero() {
		exp = iat.Add(24 * time.Hour)
	}
	if !exp.After(iat) {
		return nil, ErrInvalidSelectiveMerkleCredential
	}

	credID := strings.TrimSpace(opts.CredentialID)
	if credID == "" {
		var rnd [16]byte
		if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
			return nil, err
		}
		credID = "vc_merkle_" + base64.RawURLEncoding.EncodeToString(rnd[:])
	}

	jwtClaims := map[string]any{
		"iss":         iss,
		"sub":         sub,
		"vct":         vct,
		"jti":         credID,
		"iat":         iat.Unix(),
		"exp":         exp.Unix(),
		"merkle_root": merkleRootB64,
		"leaf_count":  totalLeaves,
	}

	var holderJKT string
	if opts.HolderKey != nil && opts.HolderKey.CompositePublicKey() != nil {
		var err error
		holderJKT, err = BindCompositePQConfirmationJKT(jwtClaims, opts.HolderKey)
		if err != nil {
			return nil, err
		}
	}
	if opts.Status != nil {
		jwtClaims["status"] = map[string]any{
			"status_list": map[string]any{
				"idx": opts.Status.Idx,
				"uri": opts.Status.URI,
			},
		}
	}

	issuerJWT, err := SignCompositePQJWT(issuerKP, jwtClaims, &CompositePQSignOptions{
		Typ:           SelectiveMerkleCredentialTyp,
		Deterministic: opts.Deterministic,
	})
	if err != nil {
		return nil, err
	}

	return &SelectiveMerkleCredential{
		CredentialID: credID,
		Issuer:       iss,
		Subject:      sub,
		VCT:          vct,
		MerkleRoot:   merkleRootB64,
		LeafCount:    totalLeaves,
		HolderJKT:    holderJKT,
		IssuedAt:     iat,
		ExpiresAt:    exp,
		IssuerJWT:    issuerJWT,
		Leaves:       leaves,
	}, nil
}

// DeriveSelectiveMerklePresentation derives a minimal selective-disclosure presentation containing
// ONLY the requested `disclosedClaimNames` and their sibling Merkle inclusion paths, leaking `0`
// information about undisclosed attributes (protected by 128-bit random blinding salts).
func DeriveSelectiveMerklePresentation(
	cred *SelectiveMerkleCredential,
	disclosedClaimNames []string,
	opts SelectivePresentationOptions,
) (*SelectivePresentation, error) {
	if cred == nil || strings.TrimSpace(cred.IssuerJWT) == "" || len(cred.Leaves) == 0 || cred.LeafCount != len(cred.Leaves) {
		return nil, ErrInvalidSelectiveMerkleCredential
	}

	leafHashes := make([][32]byte, len(cred.Leaves))
	byName := make(map[string]int, len(cred.Leaves))
	for i, leaf := range cred.Leaves {
		lhBytes, err := pqCompDecodeStrictB64URL(leaf.LeafHash)
		if err != nil || len(lhBytes) != sha256.Size {
			return nil, ErrInvalidSelectiveMerkleCredential
		}
		copy(leafHashes[i][:], lhBytes)
		if !leaf.Decoy && leaf.Name != "" {
			byName[leaf.Name] = i
		}
	}

	seen := make(map[string]bool, len(disclosedClaimNames))
	selectedIndices := make([]int, 0, len(disclosedClaimNames))
	for _, rawName := range disclosedClaimNames {
		name := strings.TrimSpace(rawName)
		if name == "" || seen[name] {
			return nil, fmt.Errorf("%w: empty or duplicate requested claim %q", ErrInvalidSelectiveMerklePresentation, rawName)
		}
		idx, exists := byName[name]
		if !exists {
			return nil, fmt.Errorf("%w: unknown claim %q", ErrInvalidSelectiveMerklePresentation, name)
		}
		seen[name] = true
		selectedIndices = append(selectedIndices, idx)
	}
	slices.Sort(selectedIndices)

	disclosed := make([]SelectiveDisclosedLeaf, len(selectedIndices))
	for outIdx, leafIdx := range selectedIndices {
		src := cred.Leaves[leafIdx]
		disclosed[outIdx] = SelectiveDisclosedLeaf{
			Index:     src.Index,
			Name:      src.Name,
			Value:     cloneRARValue(src.Value),
			Salt:      src.Salt,
			AuditPath: buildSelectiveMerkleAuditPath(leafHashes, leafIdx),
		}
	}

	pres := &SelectivePresentation{
		IssuerJWT:       cred.IssuerJWT,
		MerkleRoot:      cred.MerkleRoot,
		LeafCount:       cred.LeafCount,
		DisclosedLeaves: disclosed,
	}

	if opts.HolderKeyPair != nil {
		if cred.HolderJKT != "" {
			kpJKT, err := opts.HolderKeyPair.Thumbprint()
			if err != nil || subtle.ConstantTimeCompare([]byte(kpJKT), []byte(cred.HolderJKT)) != 1 {
				return nil, fmt.Errorf("%w: holder key pair does not match credential cnf.jkt", ErrInvalidSelectiveMerklePresentation)
			}
		}
		presHash, err := computeSelectivePresentationBindingHash(cred.IssuerJWT, disclosed)
		if err != nil {
			return nil, err
		}
		iat := opts.IssuedAt.UTC()
		if iat.IsZero() {
			iat = time.Now().UTC()
		}
		var rnd [16]byte
		if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
			return nil, err
		}
		kbClaims := map[string]any{
			"iat":               iat.Unix(),
			"jti":               "kb_merkle_" + base64.RawURLEncoding.EncodeToString(rnd[:]),
			"merkle_root":       cred.MerkleRoot,
			"presentation_hash": presHash,
		}
		if aud := strings.TrimSpace(opts.Audience); aud != "" {
			kbClaims["aud"] = aud
		}
		if nonce := strings.TrimSpace(opts.Nonce); nonce != "" {
			kbClaims["nonce"] = nonce
		}
		kbJWT, err := SignCompositePQJWT(opts.HolderKeyPair, kbClaims, &CompositePQSignOptions{
			Typ:           SelectiveMerkleKeyBindingTyp,
			EmbedJWK:      true,
			Deterministic: opts.Deterministic,
		})
		if err != nil {
			return nil, err
		}
		pres.HolderBindingJWT = kbJWT
	}

	return pres, nil
}

// VerifySelectiveMerklePresentation verifies the issuer's composite `MLDSA65-Ed25519` root signature,
// every disclosed leaf's 128-bit salted Merkle audit path up to `merkle_root`, optional status list
// revocation, and optional holder `kb+merkle-pq+jwt` key-binding proof.
func VerifySelectiveMerklePresentation(
	pres *SelectivePresentation,
	issuerPub CompositePQPublicKeyProvider,
	opts SelectiveVerifyOptions,
) (*VerifiedSelectiveMerklePresentation, error) {
	if pres == nil || strings.TrimSpace(pres.IssuerJWT) == "" {
		return nil, ErrInvalidSelectiveMerklePresentation
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()

	verifiedRoot, err := VerifyCompositePQJWT(pres.IssuerJWT, issuerPub, CompositePQVerifyOptions{
		ExpectedTyp:    SelectiveMerkleCredentialTyp,
		ExpectedIssuer: opts.ExpectedIssuer,
		ClockSkew:      opts.ClockSkew,
		TrustedJWKS:    opts.TrustedIssuerJWKS,
		Now:            nowFn,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSelectiveMerkleCredential, err)
	}

	vct, _ := verifiedRoot.Claims["vct"].(string)
	if expVCT := strings.TrimSpace(opts.ExpectedVCT); expVCT != "" && vct != expVCT {
		return nil, fmt.Errorf("%w: vct mismatch (%q != %q)", ErrInvalidSelectiveMerklePresentation, vct, expVCT)
	}

	signedRootB64, _ := verifiedRoot.Claims["merkle_root"].(string)
	leafCount64, okLC := pqHybridJSONInt64(verifiedRoot.Claims["leaf_count"])
	if signedRootB64 == "" || !okLC || leafCount64 <= 0 || leafCount64 > maxSelectiveMerkleClaims {
		return nil, ErrInvalidSelectiveMerkleCredential
	}
	leafCount := int(leafCount64)
	if pres.LeafCount != leafCount || subtle.ConstantTimeCompare([]byte(pres.MerkleRoot), []byte(signedRootB64)) != 1 {
		return nil, ErrInvalidSelectiveMerklePresentation
	}

	rootBytes, err := pqCompDecodeStrictB64URL(signedRootB64)
	if err != nil || len(rootBytes) != sha256.Size {
		return nil, ErrInvalidSelectiveMerkleCredential
	}
	var expectedRoot [32]byte
	copy(expectedRoot[:], rootBytes)

	if opts.StatusListResolver != nil {
		if stRef, sErr := parseStatusListClaimMap(verifiedRoot.Claims["status"]); sErr != nil {
			return nil, sErr
		} else if stRef != nil {
			if _, cErr := CheckCredentialStatusRef(*stRef, opts.StatusListResolver); cErr != nil {
				return nil, cErr
			}
		}
	}

	if len(pres.DisclosedLeaves) > leafCount {
		return nil, ErrInvalidSelectiveMerklePresentation
	}
	seenIndices := make(map[int]bool, len(pres.DisclosedLeaves))
	seenNames := make(map[string]bool, len(pres.DisclosedLeaves))
	disclosedClaims := make(map[string]any, len(pres.DisclosedLeaves))

	for _, dl := range pres.DisclosedLeaves {
		if dl.Index < 0 || dl.Index >= leafCount || seenIndices[dl.Index] || dl.Name == "" || seenNames[dl.Name] {
			return nil, ErrInvalidSelectiveMerklePresentation
		}
		saltBytes, err := pqCompDecodeStrictB64URL(dl.Salt)
		if err != nil || len(saltBytes) != selectiveMerkleSaltBytes {
			return nil, fmt.Errorf("%w: disclosed leaf %q must carry 128-bit salt", ErrInvalidSelectiveMerklePresentation, dl.Name)
		}
		// Decode/normalize value cleanly to prevent mutation or forbidden keys.
		rawVal, err := json.Marshal(dl.Value)
		if err != nil {
			return nil, ErrInvalidSelectiveMerklePresentation
		}
		dec := json.NewDecoder(bytes.NewReader(rawVal))
		dec.UseNumber()
		cleanVal, err := decodeStrictRARValue(dec, 1)
		if err != nil {
			return nil, ErrInvalidSelectiveMerklePresentation
		}

		lh, err := computeSaltedMerkleLeafHash(dl.Index, dl.Name, cleanVal, saltBytes, false)
		if err != nil {
			return nil, ErrInvalidSelectiveMerklePresentation
		}
		if err := verifySelectiveMerkleAuditPath(lh, dl.Index, leafCount, dl.AuditPath, expectedRoot); err != nil {
			return nil, err
		}
		seenIndices[dl.Index] = true
		seenNames[dl.Name] = true
		disclosedClaims[dl.Name] = normalizeDecodedJSONNumbers(cleanVal)
	}

	for _, reqClaim := range opts.RequiredClaims {
		if _, ok := disclosedClaims[strings.TrimSpace(reqClaim)]; !ok {
			return nil, fmt.Errorf("%w: missing required disclosed claim %q", ErrInvalidSelectiveMerklePresentation, reqClaim)
		}
	}

	var verifiedHolderJKT string
	cnfMap, _ := verifiedRoot.Claims["cnf"].(map[string]any)
	boundJKT, _ := cnfMap["jkt"].(string)

	if opts.RequireHolderBinding || boundJKT != "" || strings.TrimSpace(pres.HolderBindingJWT) != "" {
		if strings.TrimSpace(pres.HolderBindingJWT) == "" {
			return nil, fmt.Errorf("%w: holder key-binding JWT is required", ErrInvalidSelectiveMerklePresentation)
		}
		kbParts := strings.Split(strings.TrimSpace(pres.HolderBindingJWT), ".")
		if len(kbParts) != 3 {
			return nil, ErrInvalidSelectiveMerklePresentation
		}
		kbHdrBytes, err := pqCompDecodeStrictB64URL(kbParts[0])
		if err != nil {
			return nil, ErrInvalidSelectiveMerklePresentation
		}
		var kbHdr struct {
			JWK map[string]any `json:"jwk"`
		}
		if err := json.Unmarshal(kbHdrBytes, &kbHdr); err != nil || len(kbHdr.JWK) == 0 {
			return nil, ErrInvalidSelectiveMerklePresentation
		}
		holderPub, err := ParseCompositePQJWK(kbHdr.JWK)
		if err != nil {
			return nil, ErrInvalidSelectiveMerklePresentation
		}
		verifiedKB, err := VerifyCompositePQJWT(pres.HolderBindingJWT, holderPub, CompositePQVerifyOptions{
			ExpectedTyp:      SelectiveMerkleKeyBindingTyp,
			ExpectedAudience: opts.ExpectedAudience,
			ClockSkew:        opts.ClockSkew,
			Now:              nowFn,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSelectiveMerklePresentation, err)
		}
		if boundJKT != "" && subtle.ConstantTimeCompare([]byte(verifiedKB.JKT), []byte(boundJKT)) != 1 {
			return nil, fmt.Errorf("%w: holder JKT mismatch", ErrInvalidSelectiveMerklePresentation)
		}
		skew := opts.ClockSkew
		if skew <= 0 {
			skew = 60 * time.Second
		}
		if verifiedKB.IssuedAt.IsZero() || now.Sub(verifiedKB.IssuedAt) > 5*time.Minute+skew {
			return nil, fmt.Errorf("%w: stale or missing holder binding iat", ErrInvalidSelectiveMerklePresentation)
		}
		if expNonce := strings.TrimSpace(opts.ExpectedNonce); expNonce != "" {
			gotNonce, _ := verifiedKB.Claims["nonce"].(string)
			if subtle.ConstantTimeCompare([]byte(gotNonce), []byte(expNonce)) != 1 {
				return nil, fmt.Errorf("%w: holder binding nonce mismatch", ErrInvalidSelectiveMerklePresentation)
			}
		}
		expectedPresHash, err := computeSelectivePresentationBindingHash(pres.IssuerJWT, pres.DisclosedLeaves)
		if err != nil {
			return nil, err
		}
		gotPresHash, _ := verifiedKB.Claims["presentation_hash"].(string)
		gotRoot, _ := verifiedKB.Claims["merkle_root"].(string)
		if subtle.ConstantTimeCompare([]byte(gotPresHash), []byte(expectedPresHash)) != 1 ||
			subtle.ConstantTimeCompare([]byte(gotRoot), []byte(signedRootB64)) != 1 {
			return nil, fmt.Errorf("%w: holder presentation_hash mismatch", ErrInvalidSelectiveMerklePresentation)
		}

		replayCache := opts.ReplayCache
		if replayCache == nil {
			replayCache = defaultDPoPReplayCache
		}
		if verifiedKB.JWTID == "" || !replayCache.CheckAndRecord("kbmerkle:"+verifiedKB.JKT+":"+verifiedKB.JWTID, now, now.Add(10*time.Minute)) {
			return nil, fmt.Errorf("%w: replayed holder key-binding JWT", ErrInvalidSelectiveMerklePresentation)
		}
		verifiedHolderJKT = verifiedKB.JKT
	}

	return &VerifiedSelectiveMerklePresentation{
		CredentialID:    verifiedRoot.JWTID,
		Issuer:          verifiedRoot.Issuer,
		Subject:         verifiedRoot.Subject,
		VCT:             vct,
		MerkleRoot:      signedRootB64,
		LeafCount:       leafCount,
		HolderJKT:       verifiedHolderJKT,
		IssuedAt:        verifiedRoot.IssuedAt,
		ExpiresAt:       verifiedRoot.ExpiresAt,
		DisclosedClaims: disclosedClaims,
	}, nil
}

func normalizeDecodedJSONNumbers(v any) any {
	switch x := v.(type) {
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) && math.Trunc(x) == x && x >= -9007199254740991 && x <= 9007199254740991 {
			return int64(x)
		}
		return x
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeDecodedJSONNumbers(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = normalizeDecodedJSONNumbers(item)
		}
		return out
	default:
		return v
	}
}
