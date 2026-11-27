package crypto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var (
	// ErrAttestationSignatureInvalid indicates a host quote failed Ed25519 signature verification.
	ErrAttestationSignatureInvalid = errors.New("crypto: confidential host attestation quote signature invalid")
	// ErrAttestationNonceMismatch indicates an attestation quote failed challenge-response freshness binding.
	ErrAttestationNonceMismatch = errors.New("crypto: confidential host attestation nonce or freshness mismatch")
	// ErrPCRMeasurementMismatch indicates host PCR boot/binary measurements diverged from sealed policy.
	ErrPCRMeasurementMismatch = errors.New("crypto: confidential host PCR measurement mismatch; secret unwrap denied")
)

// HostMeasurementRegisters captures canonical TPM 2.0 / TEE Enclave boot and binary SHA-256 measurements.
type HostMeasurementRegisters struct {
	EnclaveProfile string `json:"enclave_profile"` // "tpm2-quote", "sev-snp", "tdx", "software-measured-boot"
	PCR0Hex        string `json:"pcr0_hex"`        // Firmware / kernel / OS boot measurement (SHA-256)
	PCR4Hex        string `json:"pcr4_hex"`        // HostAgent executable binary measurement (SHA-256)
	PCR7Hex        string `json:"pcr7_hex"`        // Secure Boot / pinned TLS identity binding (SHA-256)
}

// ComputeCompositeDigest returns the domain-separated SHA-256 composite measurement across profile + PCR0 + PCR4 + PCR7.
func (m HostMeasurementRegisters) ComputeCompositeDigest() string {
	prof := strings.ToLower(strings.TrimSpace(m.EnclaveProfile))
	if prof == "" {
		prof = "software-measured-boot"
	}
	h := sha256.New()
	h.Write([]byte("rawgo:enclave:pcr:v1|" + prof + "|"))
	h.Write([]byte(strings.ToLower(strings.TrimSpace(m.PCR0Hex)) + "|"))
	h.Write([]byte(strings.ToLower(strings.TrimSpace(m.PCR4Hex)) + "|"))
	h.Write([]byte(strings.ToLower(strings.TrimSpace(m.PCR7Hex))))
	return hex.EncodeToString(h.Sum(nil))
}

// SignedAttestationQuote is a challenge-bound Ed25519 cryptographic attestation quote produced by a host enclave/agent.
type SignedAttestationQuote struct {
	HostID                     string                   `json:"host_id"`
	NonceHex                   string                   `json:"nonce_hex"`
	Registers                  HostMeasurementRegisters `json:"registers"`
	CompositeMeasurementSHA256 string                   `json:"composite_measurement_sha256"`
	QuotePublicKeyHex          string                   `json:"quote_public_key_hex"`
	QuoteSignatureHex          string                   `json:"quote_signature_hex"`
	QuotedAt                   time.Time                `json:"quoted_at"`
}

// AttestationBaselinePolicy defines golden PCR measurements required for confidential secret unsealing.
type AttestationBaselinePolicy struct {
	AllowedPCR0      []string      `json:"allowed_pcr0,omitempty"`
	AllowedPCR4      []string      `json:"allowed_pcr4,omitempty"`
	AllowedPCR7      []string      `json:"allowed_pcr7,omitempty"`
	MaxQuoteAge      time.Duration `json:"max_quote_age,omitempty"`
	PinnedQuotePubHex string       `json:"pinned_quote_pub_hex,omitempty"`
}

// PCRSealedEnvelope wraps sensitive secret material so it can ONLY be decrypted alongside a matching PCR measurement set.
type PCRSealedEnvelope struct {
	Version                    string    `json:"version"`
	HostID                     string    `json:"host_id"`
	BoundCompositeMeasurement  string    `json:"bound_composite_measurement"`
	SaltHex                    string    `json:"salt_hex"`
	NonceBase64                string    `json:"nonce_base64"`
	CiphertextBase64           string    `json:"ciphertext_base64"`
	SealedAt                   time.Time `json:"sealed_at"`
}

func canonicalQuoteSigningPayload(q SignedAttestationQuote) []byte {
	return []byte(fmt.Sprintf(
		"rawgo:quote:v1|host=%s|nonce=%s|profile=%s|pcr0=%s|pcr4=%s|pcr7=%s|comp=%s|ts=%d",
		strings.TrimSpace(q.HostID),
		strings.ToLower(strings.TrimSpace(q.NonceHex)),
		strings.ToLower(strings.TrimSpace(q.Registers.EnclaveProfile)),
		strings.ToLower(strings.TrimSpace(q.Registers.PCR0Hex)),
		strings.ToLower(strings.TrimSpace(q.Registers.PCR4Hex)),
		strings.ToLower(strings.TrimSpace(q.Registers.PCR7Hex)),
		strings.ToLower(strings.TrimSpace(q.CompositeMeasurementSHA256)),
		q.QuotedAt.UTC().UnixNano(),
	))
}

// GenerateHostAttestationQuote signs a fresh challenge-bound measurement quote with privKey.
func GenerateHostAttestationQuote(
	hostID string,
	nonceHex string,
	regs HostMeasurementRegisters,
	privKey ed25519.PrivateKey,
	now time.Time,
) (SignedAttestationQuote, error) {
	if len(privKey) != ed25519.PrivateKeySize {
		return SignedAttestationQuote{}, errors.New("crypto: invalid Ed25519 attestation private key")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if strings.TrimSpace(regs.EnclaveProfile) == "" {
		regs.EnclaveProfile = "software-measured-boot"
	}
	regs.PCR0Hex = strings.ToLower(strings.TrimSpace(regs.PCR0Hex))
	regs.PCR4Hex = strings.ToLower(strings.TrimSpace(regs.PCR4Hex))
	regs.PCR7Hex = strings.ToLower(strings.TrimSpace(regs.PCR7Hex))

	pub := privKey.Public().(ed25519.PublicKey)
	q := SignedAttestationQuote{
		HostID:                     strings.TrimSpace(hostID),
		NonceHex:                   strings.ToLower(strings.TrimSpace(nonceHex)),
		Registers:                  regs,
		CompositeMeasurementSHA256: regs.ComputeCompositeDigest(),
		QuotePublicKeyHex:          hex.EncodeToString(pub),
		QuotedAt:                   now,
	}
	sig := ed25519.Sign(privKey, canonicalQuoteSigningPayload(q))
	q.QuoteSignatureHex = hex.EncodeToString(sig)
	return q, nil
}

func matchesHexAllowlist(candidate string, allowlist []string) bool {
	if len(allowlist) == 0 {
		return true
	}
	cand := []byte(strings.ToLower(strings.TrimSpace(candidate)))
	for _, raw := range allowlist {
		w := []byte(strings.ToLower(strings.TrimSpace(raw)))
		if len(w) == len(cand) && subtle.ConstantTimeCompare(cand, w) == 1 {
			return true
		}
	}
	return false
}

// VerifyHostAttestationQuote validates the Ed25519 signature, challenge nonce, freshness, and golden PCR baseline.
func VerifyHostAttestationQuote(
	q SignedAttestationQuote,
	expectedNonceHex string,
	policy AttestationBaselinePolicy,
	now time.Time,
) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	pubBytes, err := hex.DecodeString(strings.TrimSpace(q.QuotePublicKeyHex))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return ErrAttestationSignatureInvalid
	}
	if pinned := strings.ToLower(strings.TrimSpace(policy.PinnedQuotePubHex)); pinned != "" {
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(q.QuotePublicKeyHex))), []byte(pinned)) != 1 {
			return ErrAttestationSignatureInvalid
		}
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(q.QuoteSignatureHex))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrAttestationSignatureInvalid
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), canonicalQuoteSigningPayload(q), sigBytes) {
		return ErrAttestationSignatureInvalid
	}

	if expNonce := strings.ToLower(strings.TrimSpace(expectedNonceHex)); expNonce != "" {
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(q.NonceHex))), []byte(expNonce)) != 1 {
			return ErrAttestationNonceMismatch
		}
	}
	maxAge := policy.MaxQuoteAge
	if maxAge <= 0 {
		maxAge = 5 * time.Minute
	}
	age := now.Sub(q.QuotedAt)
	if age < -1*time.Minute || age > maxAge {
		return ErrAttestationNonceMismatch
	}

	recomputed := q.Registers.ComputeCompositeDigest()
	if subtle.ConstantTimeCompare([]byte(recomputed), []byte(strings.ToLower(strings.TrimSpace(q.CompositeMeasurementSHA256)))) != 1 {
		return ErrPCRMeasurementMismatch
	}
	if !matchesHexAllowlist(q.Registers.PCR0Hex, policy.AllowedPCR0) ||
		!matchesHexAllowlist(q.Registers.PCR4Hex, policy.AllowedPCR4) ||
		!matchesHexAllowlist(q.Registers.PCR7Hex, policy.AllowedPCR7) {
		return ErrPCRMeasurementMismatch
	}
	return nil
}

// SealSecretToPCRs encrypts plaintext under an HKDF-SHA256 AES-256-GCM key cryptographically bound to
// (masterKey, hostID, compositeMeasurementSHA256) so tampered hosts cannot decrypt it even if ciphertext leaks.
func SealSecretToPCRs(
	masterKey []byte,
	hostID string,
	regs HostMeasurementRegisters,
	plaintext []byte,
) (PCRSealedEnvelope, error) {
	normMaster, err := NormalizeMasterKey(masterKey)
	if err != nil {
		return PCRSealedEnvelope{}, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return PCRSealedEnvelope{}, err
	}
	comp := regs.ComputeCompositeDigest()
	info := fmt.Sprintf("rawgo:pcr-seal:v1|host=%s|comp=%s", strings.TrimSpace(hostID), comp)
	subkey, err := DeriveSubkey(normMaster, salt, info, KeySize)
	if err != nil {
		return PCRSealedEnvelope{}, err
	}
	aead, err := NewAES256GCM(subkey)
	if err != nil {
		return PCRSealedEnvelope{}, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return PCRSealedEnvelope{}, err
	}
	aad := []byte("pcr-aad|" + strings.TrimSpace(hostID) + "|" + comp)
	ct := aead.Seal(nil, nonce, plaintext, aad)
	return PCRSealedEnvelope{
		Version:                   "pcr-seal-v1",
		HostID:                    strings.TrimSpace(hostID),
		BoundCompositeMeasurement: comp,
		SaltHex:                   hex.EncodeToString(salt),
		NonceBase64:               base64.StdEncoding.EncodeToString(nonce),
		CiphertextBase64:          base64.StdEncoding.EncodeToString(ct),
		SealedAt:                  time.Now().UTC(),
	}, nil
}

// UnsealSecretWithQuote verifies liveQuote against policy and derives the PCR-bound key directly from liveQuote's
// attested measurements to decrypt env. Any PCR drift fails both policy validation and AES-256-GCM authentication.
func UnsealSecretWithQuote(
	masterKey []byte,
	env PCRSealedEnvelope,
	liveQuote SignedAttestationQuote,
	expectedNonceHex string,
	policy AttestationBaselinePolicy,
	now time.Time,
) ([]byte, error) {
	if err := VerifyHostAttestationQuote(liveQuote, expectedNonceHex, policy, now); err != nil {
		return nil, err
	}
	if strings.TrimSpace(liveQuote.HostID) != strings.TrimSpace(env.HostID) {
		return nil, ErrPCRMeasurementMismatch
	}
	liveComp := liveQuote.Registers.ComputeCompositeDigest()
	if subtle.ConstantTimeCompare([]byte(liveComp), []byte(strings.ToLower(strings.TrimSpace(env.BoundCompositeMeasurement)))) != 1 {
		return nil, ErrPCRMeasurementMismatch
	}
	normMaster, err := NormalizeMasterKey(masterKey)
	if err != nil {
		return nil, err
	}
	salt, err := hex.DecodeString(strings.TrimSpace(env.SaltHex))
	if err != nil {
		return nil, ErrMalformedEnvelope
	}
	nonce, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.NonceBase64))
	if err != nil {
		return nil, ErrMalformedEnvelope
	}
	ct, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.CiphertextBase64))
	if err != nil {
		return nil, ErrMalformedEnvelope
	}
	info := fmt.Sprintf("rawgo:pcr-seal:v1|host=%s|comp=%s", strings.TrimSpace(liveQuote.HostID), liveComp)
	subkey, err := DeriveSubkey(normMaster, salt, info, KeySize)
	if err != nil {
		return nil, err
	}
	aead, err := NewAES256GCM(subkey)
	if err != nil {
		return nil, err
	}
	aad := []byte("pcr-aad|" + strings.TrimSpace(liveQuote.HostID) + "|" + liveComp)
	pt, err := aead.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, ErrPCRMeasurementMismatch
	}
	return slices.Clone(pt), nil
}
