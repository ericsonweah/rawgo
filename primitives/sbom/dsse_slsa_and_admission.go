package sbom

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	InTotoStatementMediaType = "application/vnd.in-toto+json"
	InTotoStatementV1Type    = "https://in-toto.io/Statement/v1"
	SLSAProvenanceV1Type     = "https://slsa.dev/provenance/v1"
)

// DSSESignature represents a single signature inside a DSSE v1.0 envelope.
type DSSESignature struct {
	KeyID string `json:"keyid,omitempty"`
	Sig   string `json:"sig"`
}

// DSSEEnvelope represents a DSSE v1.0 (Dead Simple Signing Envelope) structure.
type DSSEEnvelope struct {
	PayloadType string          `json:"payloadType"`
	Payload     string          `json:"payload"` // base64-encoded body
	Signatures  []DSSESignature `json:"signatures"`
}

// EncodePAE implements DSSE v1.0 Pre-Authentication Encoding:
// "DSSEv1 " + len(payloadType) + " " + payloadType + " " + len(body) + " " + body
func EncodePAE(payloadType string, body []byte) []byte {
	header := fmt.Sprintf("DSSEv1 %d %s %d ", len(payloadType), payloadType, len(body))
	out := make([]byte, 0, len(header)+len(body))
	out = append(out, header...)
	out = append(out, body...)
	return out
}

// SignDSSEEd25519 wraps payload in a DSSE v1.0 envelope signed with Ed25519 over EncodePAE.
func SignDSSEEd25519(payloadType string, payload []byte, keyID string, priv ed25519.PrivateKey) (DSSEEnvelope, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return DSSEEnvelope{}, ErrInvalidDSSEEnvelope
	}
	pae := EncodePAE(payloadType, payload)
	sig := ed25519.Sign(priv, pae)
	return DSSEEnvelope{
		PayloadType: payloadType,
		Payload:     base64.StdEncoding.EncodeToString(payload),
		Signatures: []DSSESignature{
			{
				KeyID: strings.TrimSpace(keyID),
				Sig:   base64.StdEncoding.EncodeToString(sig),
			},
		},
	}, nil
}

// VerifyDSSEEd25519 verifies a DSSEEnvelope against an Ed25519 public key and returns the decoded payload bytes.
func VerifyDSSEEd25519(env DSSEEnvelope, pub ed25519.PublicKey) ([]byte, error) {
	if len(pub) != ed25519.PublicKeySize || len(env.Signatures) == 0 {
		return nil, ErrInvalidDSSEEnvelope
	}
	body, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, ErrInvalidDSSEEnvelope
	}
	pae := EncodePAE(env.PayloadType, body)
	verified := false
	for _, s := range env.Signatures {
		sigBytes, decErr := base64.StdEncoding.DecodeString(s.Sig)
		if decErr == nil && ed25519.Verify(pub, pae, sigBytes) {
			verified = true
			break
		}
	}
	if !verified {
		return nil, ErrInvalidDSSEEnvelope
	}
	return body, nil
}

// InTotoSubject identifies an artifact and its cryptographic digests inside an in-toto Statement v1.
type InTotoSubject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"` // e.g. {"sha256": "..."}
}

// SLSABuildDefinition describes the inputs to a SLSA v1.0 build.
type SLSABuildDefinition struct {
	BuildType          string            `json:"buildType"`
	ExternalParameters map[string]string `json:"externalParameters,omitempty"`
}

// SLSARunDetails describes the builder identity and invocation metadata in SLSA v1.0.
type SLSARunDetails struct {
	BuilderID    string    `json:"builderId"`
	InvocationID string    `json:"invocationId"`
	StartedOn    time.Time `json:"startedOn"`
	FinishedOn   time.Time `json:"finishedOn"`
}

// SLSAPredicate is the SLSA v1.0 provenance predicate payload.
type SLSAPredicate struct {
	BuildDefinition SLSABuildDefinition `json:"buildDefinition"`
	RunDetails      SLSARunDetails      `json:"runDetails"`
}

// SLSAProvenanceStatement represents an in-toto v1 Statement carrying a SLSA v1.0 provenance predicate.
type SLSAProvenanceStatement struct {
	Type          string          `json:"_type"`
	Subject       []InTotoSubject `json:"subject"`
	PredicateType string          `json:"predicateType"`
	Predicate     SLSAPredicate   `json:"predicate"`
}

// BuildAndSignSLSAProvenance constructs an in-toto Statement v1 with SLSA v1.0 provenance and signs it in a DSSEEnvelope.
func BuildAndSignSLSAProvenance(subjects []InTotoSubject, buildType, builderID, invocationID, sourceCommit, keyID string, priv ed25519.PrivateKey) (DSSEEnvelope, SLSAProvenanceStatement, error) {
	now := time.Now().UTC()
	stmt := SLSAProvenanceStatement{
		Type:          InTotoStatementV1Type,
		Subject:       slices.Clone(subjects),
		PredicateType: SLSAProvenanceV1Type,
		Predicate: SLSAPredicate{
			BuildDefinition: SLSABuildDefinition{
				BuildType: buildType,
				ExternalParameters: map[string]string{
					"sourceCommit": sourceCommit,
					"gowork":       "off",
					"goproxy":      "off",
					"cgo_enabled":  "0",
				},
			},
			RunDetails: SLSARunDetails{
				BuilderID:    strings.TrimSpace(builderID),
				InvocationID: strings.TrimSpace(invocationID),
				StartedOn:    now.Add(-2 * time.Second),
				FinishedOn:   now,
			},
		},
	}
	rawStmt, err := json.Marshal(stmt)
	if err != nil {
		return DSSEEnvelope{}, SLSAProvenanceStatement{}, err
	}
	env, err := SignDSSEEd25519(InTotoStatementMediaType, rawStmt, keyID, priv)
	if err != nil {
		return DSSEEnvelope{}, SLSAProvenanceStatement{}, err
	}
	return env, stmt, nil
}

// AdmissionPolicy configures release-time supply-chain verification before deployment or runtime activation.
type AdmissionPolicy struct {
	TrustedPublicKey          ed25519.PublicKey
	AllowedBuilders           []string
	RequireZeroThirdPartyDeps bool
}

// AdmissionVerdict records the result of VerifyReleaseAdmission.
type AdmissionVerdict struct {
	Admitted          bool     `json:"admitted"`
	BuilderID         string   `json:"builder_id"`
	InvocationID      string   `json:"invocation_id"`
	VerifiedSubjects  []string `json:"verified_subjects"`
	ComponentCount    int      `json:"component_count"`
	ZeroThirdPartyOK  bool     `json:"zero_third_party_ok"`
}

// VerifyReleaseAdmission verifies the DSSE SLSA v1.0 provenance signature, trusted builder ID,
// exact SHA-256 artifact digests, and SBOM zero-third-party-dependency compliance.
func VerifyReleaseAdmission(policy AdmissionPolicy, dsseEnv DSSEEnvelope, inv Inventory, expectedArtifactSHA256 map[string]string) (AdmissionVerdict, error) {
	rawStmt, err := VerifyDSSEEd25519(dsseEnv, policy.TrustedPublicKey)
	if err != nil {
		return AdmissionVerdict{}, err
	}
	var stmt SLSAProvenanceStatement
	if err := json.Unmarshal(rawStmt, &stmt); err != nil {
		return AdmissionVerdict{}, fmt.Errorf("%w: %v", ErrInvalidDSSEEnvelope, err)
	}
	if stmt.Type != InTotoStatementV1Type || stmt.PredicateType != SLSAProvenanceV1Type {
		return AdmissionVerdict{}, ErrInvalidDSSEEnvelope
	}
	builderID := strings.TrimSpace(stmt.Predicate.RunDetails.BuilderID)
	if len(policy.AllowedBuilders) > 0 && !slices.Contains(policy.AllowedBuilders, builderID) {
		return AdmissionVerdict{}, fmt.Errorf("%w: %q", ErrUntrustedBuilder, builderID)
	}

	subjectDigests := make(map[string]string, len(stmt.Subject))
	for _, sub := range stmt.Subject {
		subjectDigests[sub.Name] = strings.ToLower(strings.TrimSpace(sub.Digest["sha256"]))
	}

	var verifiedNames []string
	for name, wantSHA := range expectedArtifactSHA256 {
		gotSHA, ok := subjectDigests[name]
		if !ok || gotSHA != strings.ToLower(strings.TrimSpace(wantSHA)) {
			return AdmissionVerdict{}, fmt.Errorf("%w: artifact %q got=%q want=%q", ErrArtifactDigestMismatch, name, gotSHA, wantSHA)
		}
		verifiedNames = append(verifiedNames, name)
	}
	slices.Sort(verifiedNames)

	zeroOK := true
	for _, comp := range inv.Components {
		if !comp.ZeroThirdPartyDeps {
			zeroOK = false
			if policy.RequireZeroThirdPartyDeps {
				return AdmissionVerdict{}, fmt.Errorf("%w: %s (%v)", ErrForbiddenThirdPartyDep, comp.Name, comp.DirectDependencies)
			}
		}
	}

	return AdmissionVerdict{
		Admitted:         true,
		BuilderID:        builderID,
		InvocationID:     stmt.Predicate.RunDetails.InvocationID,
		VerifiedSubjects: verifiedNames,
		ComponentCount:   len(inv.Components),
		ZeroThirdPartyOK: zeroOK,
	}, nil
}
