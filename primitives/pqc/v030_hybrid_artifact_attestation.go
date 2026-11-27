package pqc

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrHybridAttestationInvalid indicates either the classical Ed25519 or post-quantum FIPS 204 ML-DSA signature failed verification.
	ErrHybridAttestationInvalid = errors.New("pqc: hybrid Ed25519 + ML-DSA attestation verification failed")
)

const hybridAttestDomainContext = "rawgo.hybrid.attest.v1"

// HybridPQCSigningKey bundles a classical Ed25519 seed/keypair with a NIST FIPS 204 ML-DSA seed/keypair.
type HybridPQCSigningKey struct {
	KeyID                string     `json:"key_id"`
	Level                MLDSALevel `json:"level"`
	Ed25519SeedHex       string     `json:"ed25519_seed_hex"`
	Ed25519PubHex        string     `json:"ed25519_pub_hex"`
	MLDSASeedHex         string     `json:"mldsa_seed_hex"`
	MLDSAPubBase64       string     `json:"mldsa_pub_base64"`
	KeyFingerprintSHA256 string     `json:"key_fingerprint_sha256"`
	CreatedAt            time.Time  `json:"created_at"`
}

// HybridPQCAttestation represents a dual-signed (Ed25519 + FIPS 204 ML-DSA) artifact or snapshot attestation.
type HybridPQCAttestation struct {
	KeyID            string     `json:"key_id"`
	Level            MLDSALevel `json:"level"`
	Subject          string     `json:"subject"`
	ArtifactSHA256   string     `json:"artifact_sha256"`
	CanonicalPayload string     `json:"canonical_payload"`
	Ed25519PubHex    string     `json:"ed25519_pub_hex"`
	MLDSAPubBase64   string     `json:"mldsa_pub_base64"`
	Ed25519SigHex    string     `json:"ed25519_sig_hex"`
	MLDSASigBase64   string     `json:"mldsa_sig_base64"`
	SignedAt         time.Time  `json:"signed_at"`
}

// GenerateHybridPQCSigningKey mints a fresh classical Ed25519 + NIST FIPS 204 ML-DSA dual-signing keypair.
func GenerateHybridPQCSigningKey(keyID string, level MLDSALevel, now time.Time) (HybridPQCSigningKey, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if level == "" {
		level = MLDSA65
	}
	var edSeed [ed25519.SeedSize]byte
	if _, err := rand.Read(edSeed[:]); err != nil {
		return HybridPQCSigningKey{}, err
	}
	edPriv := ed25519.NewKeyFromSeed(edSeed[:])
	edPub := edPriv.Public().(ed25519.PublicKey)

	mlKP, err := GenerateMLDSAKeyPair(level)
	if err != nil {
		return HybridPQCSigningKey{}, err
	}

	edPubHex := hex.EncodeToString(edPub)
	mlPubB64 := base64.StdEncoding.EncodeToString(mlKP.PublicKeyBytes)
	fpSum := sha256.Sum256([]byte(string(level) + ":" + edPubHex + ":" + mlPubB64))

	cleanID := strings.TrimSpace(keyID)
	if cleanID == "" {
		cleanID = "pqckey-" + hex.EncodeToString(fpSum[:6])
	}

	return HybridPQCSigningKey{
		KeyID:                cleanID,
		Level:                level,
		Ed25519SeedHex:       hex.EncodeToString(edSeed[:]),
		Ed25519PubHex:        edPubHex,
		MLDSASeedHex:         hex.EncodeToString(mlKP.Seed[:]),
		MLDSAPubBase64:       mlPubB64,
		KeyFingerprintSHA256: hex.EncodeToString(fpSum[:]),
		CreatedAt:            now.UTC(),
	}, nil
}

func canonicalHybridPayload(level MLDSALevel, keyID, subject, artifactSHA256 string) string {
	return fmt.Sprintf("rawgo-pqc-v1|level=%s|key=%s|subject=%s|sha256=%s",
		level,
		strings.TrimSpace(keyID),
		strings.TrimSpace(subject),
		strings.ToLower(strings.TrimSpace(artifactSHA256)),
	)
}

// SignHybridPQCArtifact signs subject + artifactSHA256 with BOTH Ed25519 and deterministic FIPS 204 ML-DSA.
func SignHybridPQCArtifact(key HybridPQCSigningKey, subject, artifactSHA256 string, now time.Time) (HybridPQCAttestation, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cleanSHA := strings.ToLower(strings.TrimSpace(artifactSHA256))
	if len(cleanSHA) != 64 {
		return HybridPQCAttestation{}, fmt.Errorf("%w: artifact_sha256 must be 64 hex chars", ErrHybridAttestationInvalid)
	}
	if _, err := hex.DecodeString(cleanSHA); err != nil {
		return HybridPQCAttestation{}, fmt.Errorf("%w: invalid artifact_sha256 hex", ErrHybridAttestationInvalid)
	}

	edSeedRaw, err := hex.DecodeString(strings.TrimSpace(key.Ed25519SeedHex))
	if err != nil || len(edSeedRaw) != ed25519.SeedSize {
		return HybridPQCAttestation{}, fmt.Errorf("%w: invalid Ed25519 seed", ErrHybridAttestationInvalid)
	}
	mlSeedRaw, err := hex.DecodeString(strings.TrimSpace(key.MLDSASeedHex))
	if err != nil || len(mlSeedRaw) != 32 {
		return HybridPQCAttestation{}, fmt.Errorf("%w: invalid ML-DSA 32-byte seed", ErrHybridAttestationInvalid)
	}
	var mlSeed [32]byte
	copy(mlSeed[:], mlSeedRaw)

	level := key.Level
	if level == "" {
		level = MLDSA65
	}
	mlKP, err := DeriveMLDSAKeyPairFromSeed(level, mlSeed)
	if err != nil {
		return HybridPQCAttestation{}, err
	}
	edPriv := ed25519.NewKeyFromSeed(edSeedRaw)
	edPub := edPriv.Public().(ed25519.PublicKey)

	canon := canonicalHybridPayload(level, key.KeyID, subject, cleanSHA)
	msg := []byte(canon)

	edSig := ed25519.Sign(edPriv, msg)
	mlSig, err := SignMLDSA(mlKP, msg, hybridAttestDomainContext, true)
	if err != nil {
		return HybridPQCAttestation{}, err
	}

	return HybridPQCAttestation{
		KeyID:            key.KeyID,
		Level:            level,
		Subject:          strings.TrimSpace(subject),
		ArtifactSHA256:   cleanSHA,
		CanonicalPayload: canon,
		Ed25519PubHex:    hex.EncodeToString(edPub),
		MLDSAPubBase64:   base64.StdEncoding.EncodeToString(mlKP.PublicKeyBytes),
		Ed25519SigHex:    hex.EncodeToString(edSig),
		MLDSASigBase64:   base64.StdEncoding.EncodeToString(mlSig),
		SignedAt:         now.UTC(),
	}, nil
}

// VerifyHybridPQCArtifact verifies that BOTH the classical Ed25519 signature and the NIST FIPS 204 ML-DSA
// post-quantum signature match the canonical payload and pinned public keys.
func VerifyHybridPQCArtifact(att HybridPQCAttestation, expectedEd25519PubHex, expectedMLDSAPubBase64 string) error {
	edPubHex := strings.TrimSpace(att.Ed25519PubHex)
	if expectedEd25519PubHex != "" && !strings.EqualFold(edPubHex, strings.TrimSpace(expectedEd25519PubHex)) {
		return fmt.Errorf("%w: Ed25519 public key mismatch", ErrHybridAttestationInvalid)
	}
	mlPubB64 := strings.TrimSpace(att.MLDSAPubBase64)
	if expectedMLDSAPubBase64 != "" && mlPubB64 != strings.TrimSpace(expectedMLDSAPubBase64) {
		return fmt.Errorf("%w: ML-DSA public key mismatch", ErrHybridAttestationInvalid)
	}

	wantCanon := canonicalHybridPayload(att.Level, att.KeyID, att.Subject, att.ArtifactSHA256)
	if att.CanonicalPayload != wantCanon {
		return fmt.Errorf("%w: canonical payload mismatch", ErrHybridAttestationInvalid)
	}
	msg := []byte(wantCanon)

	edPub, err := hex.DecodeString(edPubHex)
	if err != nil || len(edPub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid Ed25519 public key", ErrHybridAttestationInvalid)
	}
	edSig, err := hex.DecodeString(strings.TrimSpace(att.Ed25519SigHex))
	if err != nil || len(edSig) != ed25519.SignatureSize || !ed25519.Verify(ed25519.PublicKey(edPub), msg, edSig) {
		return fmt.Errorf("%w: classical Ed25519 signature verification failed", ErrHybridAttestationInvalid)
	}

	mlPub, err := base64.StdEncoding.DecodeString(mlPubB64)
	if err != nil {
		return fmt.Errorf("%w: invalid ML-DSA public key base64", ErrHybridAttestationInvalid)
	}
	mlSig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(att.MLDSASigBase64))
	if err != nil {
		return fmt.Errorf("%w: invalid ML-DSA signature base64", ErrHybridAttestationInvalid)
	}
	if err := VerifyMLDSA(att.Level, mlPub, msg, mlSig, hybridAttestDomainContext); err != nil {
		return fmt.Errorf("%w: post-quantum %s verification failed: %v", ErrHybridAttestationInvalid, att.Level, err)
	}
	return nil
}
