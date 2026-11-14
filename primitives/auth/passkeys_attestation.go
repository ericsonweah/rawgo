package auth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Standard W3C WebAuthn attestation format and attestation type identifiers.
const (
	AttestationFormatNone    = "none"
	AttestationFormatPacked  = "packed"
	AttestationFormatFIDOU2F = "fido-u2f"

	AttestationTypeNone  = "none"
	AttestationTypeSelf  = "self"
	AttestationTypeBasic = "basic"

	AttestationConveyanceNone       = "none"
	AttestationConveyanceIndirect   = "indirect"
	AttestationConveyanceDirect     = "direct"
	AttestationConveyanceEnterprise = "enterprise"
)

// oidFIDOGenCEAAGUID is FIDO Alliance extension OID 1.3.6.1.4.1.45724.1.1.4 (id-fido-gen-ce-aaguid).
var oidFIDOGenCEAAGUID = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 45724, 1, 1, 4}

// WebAuthnAttestationPolicy defines relying-party verification rules for FIDO2 / WebAuthn attestation statements.
type WebAuthnAttestationPolicy struct {
	RequireAttestation        bool
	AllowedAttestationFormats []string
	TrustedAttestationRoots   *x509.CertPool
	AllowedAAGUIDs            []string
	AllowSelfAttestation      bool
	Now                       time.Time
}

// VerifiedAttestationResult holds the parsed authenticator data and verified attestation metadata.
type VerifiedAttestationResult struct {
	Format          string
	AttestationType string
	AAGUID          string
	AuthData        *ParsedAuthenticatorData
	Certificates    []*x509.Certificate
}

// NormalizeAAGUID normalizes either a canonical 36-char UUID ("xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx")
// or a 32-char hex string into lowercase canonical UUID format.
func NormalizeAAGUID(raw string) (string, error) {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	if cleaned == "" {
		return "", ErrWebAuthnAttestationInvalid
	}
	hexOnly := strings.ReplaceAll(cleaned, "-", "")
	if len(cleaned) == 36 {
		if cleaned[8] != '-' || cleaned[13] != '-' || cleaned[18] != '-' || cleaned[23] != '-' || len(hexOnly) != 32 {
			return "", fmt.Errorf("%w: malformed AAGUID UUID %q", ErrWebAuthnAttestationInvalid, raw)
		}
	} else if len(cleaned) != 32 {
		return "", fmt.Errorf("%w: malformed AAGUID %q", ErrWebAuthnAttestationInvalid, raw)
	}
	decoded, err := hex.DecodeString(hexOnly)
	if err != nil || len(decoded) != 16 {
		return "", fmt.Errorf("%w: malformed AAGUID hex %q", ErrWebAuthnAttestationInvalid, raw)
	}
	return formatUUID(decoded), nil
}

// VerifyWebAuthnAttestationObject decodes and cryptographically verifies a CBOR WebAuthn attestationObject
// ("none", "packed" full/AttCA x5c & self-attestation, and "fido-u2f") against clientDataJSON and policy.
func VerifyWebAuthnAttestationObject(attObjBytes, clientDataJSON []byte, policy WebAuthnAttestationPolicy) (*VerifiedAttestationResult, error) {
	if len(attObjBytes) == 0 || len(clientDataJSON) == 0 {
		return nil, ErrWebAuthnAttestationInvalid
	}
	decoded, err := DecodeCBOR(attObjBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid CBOR: %v", ErrWebAuthnAttestationInvalid, err)
	}
	root, ok := decoded.(*CBORMap)
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}

	fmtVal, ok := root.GetString("fmt")
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}
	attFmt, ok := fmtVal.(string)
	if !ok || strings.TrimSpace(attFmt) == "" {
		return nil, ErrWebAuthnAttestationInvalid
	}

	authDataVal, ok := root.GetString("authData")
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}
	authDataBytes, ok := authDataVal.([]byte)
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}

	attStmtVal, ok := root.GetString("attStmt")
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}
	attStmt, ok := attStmtVal.(*CBORMap)
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}

	authData, err := ParseAuthenticatorData(authDataBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWebAuthnAttestationInvalid, err)
	}
	if !authData.HasAttestedCredData || authData.ParsedCOSEPublicKey == nil || len(authDataBytes) < 53 {
		return nil, ErrWebAuthnAttestationInvalid
	}
	rawAAGUIDBytes := authDataBytes[37:53]

	if len(policy.AllowedAttestationFormats) > 0 {
		allowed := false
		for _, f := range policy.AllowedAttestationFormats {
			if strings.EqualFold(strings.TrimSpace(f), attFmt) {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, fmt.Errorf("%w: attestation format %q not permitted", ErrWebAuthnAttestationInvalid, attFmt)
		}
	}

	if len(policy.AllowedAAGUIDs) > 0 {
		normalizedAllowed := make([]string, 0, len(policy.AllowedAAGUIDs))
		for _, rawAllowed := range policy.AllowedAAGUIDs {
			norm, normErr := NormalizeAAGUID(rawAllowed)
			if normErr != nil {
				return nil, normErr
			}
			normalizedAllowed = append(normalizedAllowed, norm)
		}
		if !slices.Contains(normalizedAllowed, strings.ToLower(authData.AAGUID)) {
			return nil, fmt.Errorf("%w: authenticator AAGUID %q not in allowlist", ErrWebAuthnAttestationInvalid, authData.AAGUID)
		}
	}

	clientDataHash := sha256.Sum256(clientDataJSON)
	verifyNow := policy.Now
	if verifyNow.IsZero() {
		verifyNow = time.Now().UTC()
	}

	switch attFmt {
	case AttestationFormatNone:
		if attStmt.Len() != 0 {
			return nil, fmt.Errorf("%w: non-empty attStmt for fmt=\"none\"", ErrWebAuthnAttestationInvalid)
		}
		if policy.RequireAttestation || policy.TrustedAttestationRoots != nil {
			return nil, fmt.Errorf("%w: fmt=\"none\" rejected when attestation is required", ErrWebAuthnAttestationInvalid)
		}
		return &VerifiedAttestationResult{
			Format:          AttestationFormatNone,
			AttestationType: AttestationTypeNone,
			AAGUID:          authData.AAGUID,
			AuthData:        authData,
		}, nil

	case AttestationFormatPacked:
		return verifyPackedAttestation(authData, authDataBytes, rawAAGUIDBytes, clientDataHash, attStmt, policy, verifyNow)

	case AttestationFormatFIDOU2F:
		return verifyFIDOU2FAttestation(authData, clientDataHash, attStmt, policy, verifyNow)

	default:
		return nil, fmt.Errorf("%w: unsupported attestation format %q", ErrWebAuthnAttestationInvalid, attFmt)
	}
}

func verifyPackedAttestation(
	authData *ParsedAuthenticatorData,
	authDataBytes []byte,
	rawAAGUIDBytes []byte,
	clientDataHash [32]byte,
	attStmt *CBORMap,
	policy WebAuthnAttestationPolicy,
	verifyNow time.Time,
) (*VerifiedAttestationResult, error) {
	algVal, ok := attStmt.GetString("alg")
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}
	alg, ok := cborAsInt64(algVal)
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}
	sigVal, ok := attStmt.GetString("sig")
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}
	sigBytes, ok := sigVal.([]byte)
	if !ok || len(sigBytes) == 0 {
		return nil, ErrWebAuthnAttestationInvalid
	}

	signed := make([]byte, len(authDataBytes)+len(clientDataHash))
	copy(signed, authDataBytes)
	copy(signed[len(authDataBytes):], clientDataHash[:])

	if x5cVal, hasX5C := attStmt.GetString("x5c"); hasX5C {
		certs, err := parseAttestationX5CChain(x5cVal)
		if err != nil {
			return nil, err
		}
		leaf := certs[0]
		// WebAuthn L3 §8.2.1 packed attestation certificate requirements: Version 3 and BasicConstraints CA=false.
		if leaf.Version != 3 || leaf.IsCA {
			return nil, fmt.Errorf("%w: packed attestation leaf certificate must be X.509v3 non-CA", ErrWebAuthnAttestationInvalid)
		}
		if err := verifyPackedCertAAGUIDExtension(leaf, rawAAGUIDBytes); err != nil {
			return nil, err
		}
		if err := verifyCertSignature(leaf, alg, signed, sigBytes); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrWebAuthnAttestationInvalid, err)
		}
		if policy.TrustedAttestationRoots != nil {
			if err := verifyAttestationCertChain(certs, policy.TrustedAttestationRoots, verifyNow); err != nil {
				return nil, err
			}
		}
		return &VerifiedAttestationResult{
			Format:          AttestationFormatPacked,
			AttestationType: AttestationTypeBasic,
			AAGUID:          authData.AAGUID,
			AuthData:        authData,
			Certificates:    certs,
		}, nil
	}

	// Self-attestation (x5c absent).
	if policy.TrustedAttestationRoots != nil && !policy.AllowSelfAttestation {
		return nil, fmt.Errorf("%w: self-attestation rejected when TrustedAttestationRoots is configured", ErrWebAuthnAttestationInvalid)
	}
	if alg != authData.ParsedCOSEPublicKey.Alg {
		return nil, fmt.Errorf("%w: self-attestation alg mismatch", ErrWebAuthnAttestationInvalid)
	}
	if err := authData.ParsedCOSEPublicKey.Verify(signed, sigBytes); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWebAuthnAttestationInvalid, err)
	}
	return &VerifiedAttestationResult{
		Format:          AttestationFormatPacked,
		AttestationType: AttestationTypeSelf,
		AAGUID:          authData.AAGUID,
		AuthData:        authData,
	}, nil
}

func verifyPackedCertAAGUIDExtension(leaf *x509.Certificate, expectedAAGUID []byte) error {
	if len(expectedAAGUID) != 16 {
		return ErrWebAuthnAttestationInvalid
	}
	seen := false
	for _, ext := range leaf.Extensions {
		if !ext.Id.Equal(oidFIDOGenCEAAGUID) {
			continue
		}
		if seen {
			return fmt.Errorf("%w: duplicate id-fido-gen-ce-aaguid extension", ErrWebAuthnAttestationInvalid)
		}
		seen = true
		// WebAuthn §8.2.1: extension MUST NOT be critical and MUST encode DER OCTET STRING (04 10 <16-byte AAGUID>).
		if ext.Critical {
			return fmt.Errorf("%w: id-fido-gen-ce-aaguid extension must not be critical", ErrWebAuthnAttestationInvalid)
		}
		if len(ext.Value) != 18 || ext.Value[0] != 0x04 || ext.Value[1] != 0x10 {
			return fmt.Errorf("%w: malformed id-fido-gen-ce-aaguid OCTET STRING", ErrWebAuthnAttestationInvalid)
		}
		if subtle.ConstantTimeCompare(ext.Value[2:18], expectedAAGUID) != 1 {
			return fmt.Errorf("%w: certificate id-fido-gen-ce-aaguid does not match authenticatorData AAGUID", ErrWebAuthnAttestationInvalid)
		}
	}
	return nil
}

func verifyFIDOU2FAttestation(
	authData *ParsedAuthenticatorData,
	clientDataHash [32]byte,
	attStmt *CBORMap,
	policy WebAuthnAttestationPolicy,
	verifyNow time.Time,
) (*VerifiedAttestationResult, error) {
	sigVal, ok := attStmt.GetString("sig")
	if !ok {
		return nil, ErrWebAuthnAttestationInvalid
	}
	sigBytes, ok := sigVal.([]byte)
	if !ok || len(sigBytes) == 0 {
		return nil, ErrWebAuthnAttestationInvalid
	}
	x5cVal, hasX5C := attStmt.GetString("x5c")
	if !hasX5C {
		return nil, ErrWebAuthnAttestationInvalid
	}
	certs, err := parseAttestationX5CChain(x5cVal)
	if err != nil {
		return nil, err
	}
	// WebAuthn §8.6 Step 1: fido-u2f x5c MUST be a single element array containing attCert.
	if len(certs) != 1 {
		return nil, fmt.Errorf("%w: fido-u2f x5c must contain exactly one certificate", ErrWebAuthnAttestationInvalid)
	}
	attCert := certs[0]
	attPub, ok := attCert.PublicKey.(*ecdsa.PublicKey)
	if !ok || attPub.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: fido-u2f certificate public key must be P-256 ECDSA", ErrWebAuthnAttestationInvalid)
	}

	// Extract 65-byte uncompressed ANSI X9.62 P-256 point (0x04 || X || Y) from credential COSE key.
	coseKey := authData.ParsedCOSEPublicKey
	if coseKey == nil || coseKey.Alg != COSEAlgES256 || coseKey.ecdsa == nil || coseKey.ecdsa.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: fido-u2f credential key must be P-256 COSE ES256", ErrWebAuthnAttestationInvalid)
	}
	var userPublicKeyU2F [65]byte
	userPublicKeyU2F[0] = 0x04
	coseKey.ecdsa.X.FillBytes(userPublicKeyU2F[1:33])
	coseKey.ecdsa.Y.FillBytes(userPublicKeyU2F[33:65])

	// verificationData = 0x00 || rpIdHash(32) || clientDataHash(32) || credentialID || userPublicKeyU2F(65)
	verificationData := bytes.NewBuffer(make([]byte, 0, 1+32+32+len(authData.CredentialID)+65))
	verificationData.WriteByte(0x00)
	verificationData.Write(authData.RPIDHash[:])
	verificationData.Write(clientDataHash[:])
	verificationData.Write(authData.CredentialID)
	verificationData.Write(userPublicKeyU2F[:])

	digest := sha256.Sum256(verificationData.Bytes())
	if !ecdsa.VerifyASN1(attPub, digest[:], sigBytes) {
		return nil, fmt.Errorf("%w: %w", ErrWebAuthnAttestationInvalid, ErrPasskeySignatureInvalid)
	}

	if policy.TrustedAttestationRoots != nil {
		if err := verifyAttestationCertChain(certs, policy.TrustedAttestationRoots, verifyNow); err != nil {
			return nil, err
		}
	}

	return &VerifiedAttestationResult{
		Format:          AttestationFormatFIDOU2F,
		AttestationType: AttestationTypeBasic,
		AAGUID:          authData.AAGUID,
		AuthData:        authData,
		Certificates:    certs,
	}, nil
}

func parseAttestationX5CChain(x5cVal any) ([]*x509.Certificate, error) {
	rawList, ok := x5cVal.([]any)
	if !ok || len(rawList) == 0 || len(rawList) > 10 {
		return nil, fmt.Errorf("%w: invalid x5c certificate array", ErrWebAuthnAttestationInvalid)
	}
	certs := make([]*x509.Certificate, 0, len(rawList))
	for _, item := range rawList {
		der, ok := item.([]byte)
		if !ok || len(der) == 0 {
			return nil, fmt.Errorf("%w: invalid DER certificate in x5c", ErrWebAuthnAttestationInvalid)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("%w: x509 parse failed: %v", ErrWebAuthnAttestationInvalid, err)
		}
		certs = append(certs, cert)
	}
	return certs, nil
}

func verifyAttestationCertChain(certs []*x509.Certificate, roots *x509.CertPool, verifyNow time.Time) error {
	if len(certs) == 0 || roots == nil {
		return ErrWebAuthnAttestationInvalid
	}
	intermediates := x509.NewCertPool()
	for _, inter := range certs[1:] {
		intermediates.AddCert(inter)
	}
	chains, err := certs[0].Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   verifyNow,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	})
	if err != nil || len(chains) == 0 {
		return fmt.Errorf("%w: attestation X.509 trust chain verification failed: %v", ErrWebAuthnAttestationInvalid, err)
	}
	return nil
}
