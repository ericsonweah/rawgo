package provenance

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Version is the semantic version of github.com/ericsonweah/rawgo/primitives/provenance.
const Version = "0.2.0"

const (
	// InTotoStatementV1Type is the in-toto Statement v1 _type URI.
	InTotoStatementV1Type = "https://in-toto.io/Statement/v1"
	// SLSAProvenancePredicateTypeV1 is the SLSA v1.0 provenance predicateType URI.
	SLSAProvenancePredicateTypeV1 = "https://slsa.dev/provenance/v1"
	// SLSAProvenancePredicateTypeV1_1 is the SLSA v1.1 provenance predicateType URI.
	SLSAProvenancePredicateTypeV1_1 = "https://slsa.dev/provenance/v1.1"
	// InTotoPayloadType is the DSSE payloadType for in-toto attestations.
	InTotoPayloadType = "application/vnd.in-toto+json"

	// SigAlgEd25519 identifies classical RFC 8032 Ed25519 DSSE signatures.
	SigAlgEd25519 = "ed25519"
	// SigAlgMLDSA65 identifies post-quantum FIPS 204 ML-DSA-65 DSSE signatures.
	SigAlgMLDSA65 = "mldsa65"

	dsseMLDSAContext = "rawgo-dsse-intoto-v1"
)

var (
	// ErrInvalidProvenanceStatement indicates a malformed in-toto Statement v1 or SLSA v1.0/v1.1 predicate.
	ErrInvalidProvenanceStatement = errors.New("provenance: invalid in-toto Statement v1 or SLSA predicate")
	// ErrHybridSignatureInvalid indicates DSSE Ed25519 + ML-DSA-65 hybrid verification failed.
	ErrHybridSignatureInvalid = errors.New("provenance: DSSE Ed25519 + ML-DSA-65 hybrid signature verification failed")
	// ErrLineageCycleDetected indicates an attempted edge or build activity would create a cycle in LineageDAG.
	ErrLineageCycleDetected = errors.New("provenance: cycle rejected in W3C PROV-DM LineageDAG")
	// ErrArtifactNotFound indicates a queried SHA-256 digest does not exist in LineageDAG.
	ErrArtifactNotFound = errors.New("provenance: artifact SHA-256 digest not found in LineageDAG")
	// ErrHermeticPolicyFailed indicates an artifact's transitive build chain violated SLSA Level 3 hermeticity policy.
	ErrHermeticPolicyFailed = errors.New("provenance: transitive build chain failed SLSA Level 3 hermeticity gate")
)

// ============================================================================
// 1. SLSA v1.0/v1.1 & in-toto Statement v1 + Hybrid Ed25519/ML-DSA-65 DSSE
// ============================================================================

// ResourceDescriptor represents an in-toto v1 subject, dependency, or byproduct descriptor.
type ResourceDescriptor struct {
	Name             string            `json:"name,omitempty"`
	URI              string            `json:"uri,omitempty"`
	Digest           map[string]string `json:"digest,omitempty"`
	DownloadLocation string            `json:"downloadLocation,omitempty"`
	MediaType        string            `json:"mediaType,omitempty"`
	Annotations      map[string]string `json:"annotations,omitempty"`
}

// SLSABuildDefinition describes the inputs and buildType of a SLSA v1.0/v1.1 build.
type SLSABuildDefinition struct {
	BuildType            string               `json:"buildType"`
	ExternalParameters   map[string]any       `json:"externalParameters,omitempty"`
	InternalParameters   map[string]any       `json:"internalParameters,omitempty"`
	ResolvedDependencies []ResourceDescriptor `json:"resolvedDependencies,omitempty"`
}

// SLSABuilder identifies the trusted build platform / runner executing a SLSA build.
type SLSABuilder struct {
	ID                  string               `json:"id"`
	BuilderDependencies []ResourceDescriptor `json:"builderDependencies,omitempty"`
	Version             map[string]string    `json:"version,omitempty"`
}

// SLSABuildMetadata records invocation timestamps and SLSA Build Level 3 isolation properties.
type SLSABuildMetadata struct {
	InvocationID         string     `json:"invocationId,omitempty"`
	StartedOn            *time.Time `json:"startedOn,omitempty"`
	FinishedOn           *time.Time `json:"finishedOn,omitempty"`
	Hermetic             bool       `json:"hermetic,omitempty"`
	EphemeralEnvironment bool       `json:"ephemeralEnvironment,omitempty"`
	IsolatedBuild        bool       `json:"isolatedBuild,omitempty"`
	Reproducible         bool       `json:"reproducible,omitempty"`
}

// SLSARunDetails captures builder identity, execution metadata, and build byproducts.
type SLSARunDetails struct {
	Builder    SLSABuilder          `json:"builder"`
	Metadata   SLSABuildMetadata    `json:"metadata,omitempty"`
	Byproducts []ResourceDescriptor `json:"byproducts,omitempty"`
}

// SLSAProvenancePredicateV1 represents a SLSA v1.0 / v1.1 provenance predicate.
type SLSAProvenancePredicateV1 struct {
	SchemaVersion   string              `json:"schemaVersion,omitempty"` // "1.0" or "1.1"
	BuildDefinition SLSABuildDefinition `json:"buildDefinition"`
	RunDetails      SLSARunDetails      `json:"runDetails"`
}

// InTotoStatementV1 represents an in-toto Attestation Framework Statement v1 binding subjects to SLSA provenance.
type InTotoStatementV1 struct {
	Type          string                    `json:"_type"`
	Subject       []ResourceDescriptor      `json:"subject"`
	PredicateType string                    `json:"predicateType"`
	Predicate     SLSAProvenancePredicateV1 `json:"predicate"`
}

// Validate checks structural conformance of an InTotoStatementV1 and its SLSA v1.0/v1.1 predicate.
func (s InTotoStatementV1) Validate() error {
	if s.Type != InTotoStatementV1Type {
		return fmt.Errorf("%w: _type must be %q, got %q", ErrInvalidProvenanceStatement, InTotoStatementV1Type, s.Type)
	}
	if s.PredicateType != SLSAProvenancePredicateTypeV1 && s.PredicateType != SLSAProvenancePredicateTypeV1_1 {
		return fmt.Errorf("%w: unsupported predicateType %q", ErrInvalidProvenanceStatement, s.PredicateType)
	}
	if len(s.Subject) == 0 {
		return fmt.Errorf("%w: at least one subject ResourceDescriptor is required", ErrInvalidProvenanceStatement)
	}
	for i, sub := range s.Subject {
		rawHex := sub.Digest["sha256"]
		if _, err := NormalizeSHA256Digest(rawHex); err != nil {
			return fmt.Errorf("%w: subject[%d] missing valid sha256 digest: %v", ErrInvalidProvenanceStatement, i, err)
		}
	}
	if strings.TrimSpace(s.Predicate.BuildDefinition.BuildType) == "" {
		return fmt.Errorf("%w: predicate.buildDefinition.buildType is required", ErrInvalidProvenanceStatement)
	}
	if strings.TrimSpace(s.Predicate.RunDetails.Builder.ID) == "" {
		return fmt.Errorf("%w: predicate.runDetails.builder.id is required", ErrInvalidProvenanceStatement)
	}
	return nil
}

// HybridSigningKeyPair holds classical Ed25519 + post-quantum FIPS 204 ML-DSA-65 signing keys.
type HybridSigningKeyPair struct {
	KeyID          string
	Ed25519Public  ed25519.PublicKey
	Ed25519Private ed25519.PrivateKey
	MLDSA65Public  *mldsa.PublicKey
	MLDSA65Private *mldsa.PrivateKey
}

// HybridVerificationKey holds classical Ed25519 + post-quantum FIPS 204 ML-DSA-65 public keys.
type HybridVerificationKey struct {
	KeyID         string
	Ed25519Public ed25519.PublicKey
	MLDSA65Public *mldsa.PublicKey
}

// GenerateHybridSigningKeyPair generates a fresh Ed25519 + FIPS 204 ML-DSA-65 keypair using crypto/rand.
func GenerateHybridSigningKeyPair(keyID string) (*HybridSigningKeyPair, error) {
	if strings.TrimSpace(keyID) == "" {
		return nil, errors.New("provenance: keyID must not be empty")
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pqPriv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		return nil, err
	}
	return &HybridSigningKeyPair{
		KeyID:          strings.TrimSpace(keyID),
		Ed25519Public:  edPub,
		Ed25519Private: edPriv,
		MLDSA65Public:  pqPriv.PublicKey(),
		MLDSA65Private: pqPriv,
	}, nil
}

// VerificationKey extracts the public HybridVerificationKey from kp.
func (kp *HybridSigningKeyPair) VerificationKey() HybridVerificationKey {
	if kp == nil {
		return HybridVerificationKey{}
	}
	return HybridVerificationKey{
		KeyID:         kp.KeyID,
		Ed25519Public: append(ed25519.PublicKey(nil), kp.Ed25519Public...),
		MLDSA65Public: kp.MLDSA65Public,
	}
}

// DSSESignature represents a single signature entry inside a DSSEEnvelope.
type DSSESignature struct {
	KeyID string `json:"keyid"`
	Alg   string `json:"alg,omitempty"`
	Sig   string `json:"sig"`
}

// DSSEEnvelope is a Dead Simple Signing Envelope carrying hybrid classical + PQ signatures.
type DSSEEnvelope struct {
	PayloadType string          `json:"payloadType"`
	Payload     string          `json:"payload"`
	Signatures  []DSSESignature `json:"signatures"`
}

// EncodeDSSEPAE computes the exact DSSEv1 Pre-Authentication Encoding:
//
//	"DSSEv1 " + len(payloadType) + " " + payloadType + " " + len(payload) + " " + payload
func EncodeDSSEPAE(payloadType string, payload []byte) []byte {
	prefix := fmt.Sprintf("DSSEv1 %d %s %d ", len(payloadType), payloadType, len(payload))
	out := make([]byte, len(prefix)+len(payload))
	copy(out, prefix)
	copy(out[len(prefix):], payload)
	return out
}

// SignProvenanceDSSE validates stmt, serializes it into a DSSEv1 envelope, and signs its PAE
// with BOTH classical Ed25519 and post-quantum FIPS 204 ML-DSA-65.
func SignProvenanceDSSE(stmt InTotoStatementV1, signer *HybridSigningKeyPair) (*DSSEEnvelope, error) {
	if signer == nil || len(signer.Ed25519Private) != ed25519.PrivateKeySize || signer.MLDSA65Private == nil {
		return nil, errors.New("provenance: complete Ed25519 + ML-DSA-65 HybridSigningKeyPair is required")
	}
	if stmt.Type == "" {
		stmt.Type = InTotoStatementV1Type
	}
	if stmt.PredicateType == "" {
		if stmt.Predicate.SchemaVersion == "1.1" {
			stmt.PredicateType = SLSAProvenancePredicateTypeV1_1
		} else {
			stmt.PredicateType = SLSAProvenancePredicateTypeV1
		}
	}
	if stmt.Predicate.SchemaVersion == "" {
		if stmt.PredicateType == SLSAProvenancePredicateTypeV1_1 {
			stmt.Predicate.SchemaVersion = "1.1"
		} else {
			stmt.Predicate.SchemaVersion = "1.0"
		}
	}
	if err := stmt.Validate(); err != nil {
		return nil, err
	}

	payloadBytes, err := json.Marshal(stmt)
	if err != nil {
		return nil, err
	}
	pae := EncodeDSSEPAE(InTotoPayloadType, payloadBytes)

	edSig := ed25519.Sign(signer.Ed25519Private, pae)
	pqSig, err := signer.MLDSA65Private.Sign(rand.Reader, pae, &mldsa.Options{Context: dsseMLDSAContext})
	if err != nil {
		return nil, err
	}

	return &DSSEEnvelope{
		PayloadType: InTotoPayloadType,
		Payload:     base64.StdEncoding.EncodeToString(payloadBytes),
		Signatures: []DSSESignature{
			{
				KeyID: signer.KeyID,
				Alg:   SigAlgEd25519,
				Sig:   base64.StdEncoding.EncodeToString(edSig),
			},
			{
				KeyID: signer.KeyID,
				Alg:   SigAlgMLDSA65,
				Sig:   base64.StdEncoding.EncodeToString(pqSig),
			},
		},
	}, nil
}

// VerifyProvenanceDSSE verifies a DSSEEnvelope against trusted HybridVerificationKeys.
// Verification succeeds ONLY if a single trusted keyID has BOTH a valid Ed25519 signature
// AND a valid FIPS 204 ML-DSA-65 signature over the DSSEv1 PAE, and the inner InTotoStatementV1 is valid.
func VerifyProvenanceDSSE(env *DSSEEnvelope, verifiers ...HybridVerificationKey) (*InTotoStatementV1, error) {
	if env == nil {
		return nil, fmt.Errorf("%w: nil DSSE envelope", ErrHybridSignatureInvalid)
	}
	if env.PayloadType != InTotoPayloadType {
		return nil, fmt.Errorf("%w: unexpected payloadType %q", ErrHybridSignatureInvalid, env.PayloadType)
	}
	if len(verifiers) == 0 {
		return nil, fmt.Errorf("%w: no trusted HybridVerificationKeys supplied", ErrHybridSignatureInvalid)
	}
	payloadBytes, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid payload base64: %v", ErrHybridSignatureInvalid, err)
	}
	pae := EncodeDSSEPAE(env.PayloadType, payloadBytes)

	hybridOK := false
	for _, vk := range verifiers {
		if vk.KeyID == "" || len(vk.Ed25519Public) != ed25519.PublicKeySize || vk.MLDSA65Public == nil {
			continue
		}
		var edVerified, pqVerified bool
		for _, sigEntry := range env.Signatures {
			if sigEntry.KeyID != vk.KeyID {
				continue
			}
			rawSig, decErr := base64.StdEncoding.DecodeString(sigEntry.Sig)
			if decErr != nil {
				continue
			}
			switch sigEntry.Alg {
			case SigAlgEd25519:
				if len(rawSig) == ed25519.SignatureSize && ed25519.Verify(vk.Ed25519Public, pae, rawSig) {
					edVerified = true
				}
			case SigAlgMLDSA65:
				if mldsa.Verify(vk.MLDSA65Public, pae, rawSig, &mldsa.Options{Context: dsseMLDSAContext}) == nil {
					pqVerified = true
				}
			}
		}
		if edVerified && pqVerified {
			hybridOK = true
			break
		}
	}
	if !hybridOK {
		return nil, ErrHybridSignatureInvalid
	}

	var stmt InTotoStatementV1
	if err := json.Unmarshal(payloadBytes, &stmt); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProvenanceStatement, err)
	}
	if err := stmt.Validate(); err != nil {
		return nil, err
	}
	return &stmt, nil
}

// ============================================================================
// 2. W3C PROV-DM Lineage DAG, Blast-Radius Taint & SLSA L3 Hermetic Gate
// ============================================================================

// PROVEntityKind classifies content-addressed W3C PROV-DM entities.
type PROVEntityKind string

const (
	EntitySourceMaterial PROVEntityKind = "SOURCE_MATERIAL"
	EntityToolchain      PROVEntityKind = "TOOLCHAIN"
	EntityBuildArtifact  PROVEntityKind = "BUILD_ARTIFACT"
)

// PROVEntity represents a W3C PROV-DM Entity addressed by canonical "sha256:<64-hex>" digest.
type PROVEntity struct {
	Digest      string            `json:"digest"`
	Name        string            `json:"name,omitempty"`
	URI         string            `json:"uri,omitempty"`
	Kind        PROVEntityKind    `json:"kind"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// PROVAgent represents a W3C PROV-DM Agent (such as a SLSA builder service).
type PROVAgent struct {
	ID      string            `json:"id"`
	Version map[string]string `json:"version,omitempty"`
}

// PROVBuildActivity represents a W3C PROV-DM Activity linking input Entities (`used`),
// output Entities (`wasGeneratedBy`), and a Builder Agent (`wasAssociatedWith`).
type PROVBuildActivity struct {
	ActivityID           string        `json:"activity_id"`
	BuildType            string        `json:"build_type"`
	AssociatedBuilderID  string        `json:"associated_builder_id"`
	UsedDigests          []string      `json:"used_digests"`
	GeneratedDigests     []string      `json:"generated_digests"`
	Hermetic             bool          `json:"hermetic"`
	EphemeralEnvironment bool          `json:"ephemeral_environment"`
	IsolatedBuild        bool          `json:"isolated_build"`
	StartedAt            time.Time     `json:"started_at,omitempty"`
	FinishedAt           time.Time     `json:"finished_at,omitempty"`
	Attestation          *DSSEEnvelope `json:"attestation,omitempty"`
}

// NormalizeSHA256Digest normalizes either "<64-hex>" or "sha256:<64-hex>" into lowercase "sha256:<64-hex>".
func NormalizeSHA256Digest(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	trimmed = strings.TrimPrefix(trimmed, "sha256:")
	if len(trimmed) != sha256.Size*2 {
		return "", fmt.Errorf("expected 64 hex chars for sha256, got %d in %q", len(trimmed), raw)
	}
	if _, err := hex.DecodeString(trimmed); err != nil {
		return "", fmt.Errorf("invalid sha256 hex %q: %w", raw, err)
	}
	return "sha256:" + trimmed, nil
}

// HashBytesSHA256 computes the canonical "sha256:<64-hex>" content address of data.
func HashBytesSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// LineageDAG is a concurrency-safe W3C PROV-DM content-addressed artifact/builder/source DAG
// enforcing strict acyclicity across all derivation edges.
type LineageDAG struct {
	mu             sync.RWMutex
	entities       map[string]PROVEntity         // sha256:<hex> -> Entity
	agents         map[string]PROVAgent          // builder ID -> Agent
	activities     map[string]PROVBuildActivity  // activity ID -> Activity
	generatedBy    map[string]string             // artifact digest -> activity ID (wasGeneratedBy)
	downstreamDeps map[string]map[string]struct{} // upstream digest -> set of derived downstream digests
	upstreamDeps   map[string]map[string]struct{} // downstream digest -> set of used upstream digests (wasDerivedFrom)
}

// NewLineageDAG constructs an empty W3C PROV-DM LineageDAG.
func NewLineageDAG() *LineageDAG {
	return &LineageDAG{
		entities:       make(map[string]PROVEntity),
		agents:         make(map[string]PROVAgent),
		activities:     make(map[string]PROVBuildActivity),
		generatedBy:    make(map[string]string),
		downstreamDeps: make(map[string]map[string]struct{}),
		upstreamDeps:   make(map[string]map[string]struct{}),
	}
}

// RegisterEntity adds or updates a content-addressed PROVEntity in the DAG.
func (g *LineageDAG) RegisterEntity(ent PROVEntity) error {
	norm, err := NormalizeSHA256Digest(ent.Digest)
	if err != nil {
		return err
	}
	ent.Digest = norm
	if ent.Kind == "" {
		ent.Kind = EntitySourceMaterial
	}
	g.mu.Lock()
	g.entities[norm] = ent
	g.mu.Unlock()
	return nil
}

// RegisterAgent registers a W3C PROV-DM builder agent.
func (g *LineageDAG) RegisterAgent(agent PROVAgent) error {
	id := strings.TrimSpace(agent.ID)
	if id == "" {
		return errors.New("provenance: PROVAgent.ID is required")
	}
	agent.ID = id
	g.mu.Lock()
	g.agents[id] = agent
	g.mu.Unlock()
	return nil
}

// RecordBuildActivity records a build activity (`used`, `wasGeneratedBy`, `wasAssociatedWith`,
// and induced `wasDerivedFrom` edges), atomically rejecting any cycle with ErrLineageCycleDetected.
func (g *LineageDAG) RecordBuildActivity(act PROVBuildActivity) error {
	actID := strings.TrimSpace(act.ActivityID)
	if actID == "" {
		return errors.New("provenance: ActivityID is required")
	}
	if len(act.GeneratedDigests) == 0 {
		return errors.New("provenance: at least one GeneratedDigest is required")
	}

	normUsed := make([]string, 0, len(act.UsedDigests))
	seenUsed := make(map[string]bool, len(act.UsedDigests))
	for _, u := range act.UsedDigests {
		nu, err := NormalizeSHA256Digest(u)
		if err != nil {
			return err
		}
		if !seenUsed[nu] {
			seenUsed[nu] = true
			normUsed = append(normUsed, nu)
		}
	}

	normGen := make([]string, 0, len(act.GeneratedDigests))
	seenGen := make(map[string]bool, len(act.GeneratedDigests))
	for _, out := range act.GeneratedDigests {
		no, err := NormalizeSHA256Digest(out)
		if err != nil {
			return err
		}
		if seenUsed[no] {
			// Self-loop: output artifact cannot simultaneously be an input to itself!
			return fmt.Errorf("%w: self-dependency on %s", ErrLineageCycleDetected, no)
		}
		if !seenGen[no] {
			seenGen[no] = true
			normGen = append(normGen, no)
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	// Acyclicity check: adding edge (u -> out) creates a cycle iff u is already reachable from out!
	for _, out := range normGen {
		for _, u := range normUsed {
			if g.canReachLocked(out, u) {
				return fmt.Errorf("%w: %s -> %s closes a directed cycle", ErrLineageCycleDetected, u, out)
			}
		}
	}

	// Commit entities, agent, activity, and edges atomically.
	for _, u := range normUsed {
		if _, exists := g.entities[u]; !exists {
			g.entities[u] = PROVEntity{Digest: u, Kind: EntitySourceMaterial}
		}
	}
	for _, out := range normGen {
		if existing, exists := g.entities[out]; !exists {
			g.entities[out] = PROVEntity{Digest: out, Kind: EntityBuildArtifact}
		} else {
			existing.Kind = EntityBuildArtifact
			g.entities[out] = existing
		}
		g.generatedBy[out] = actID
	}
	if bID := strings.TrimSpace(act.AssociatedBuilderID); bID != "" {
		if _, exists := g.agents[bID]; !exists {
			g.agents[bID] = PROVAgent{ID: bID}
		}
	}
	for _, u := range normUsed {
		if g.downstreamDeps[u] == nil {
			g.downstreamDeps[u] = make(map[string]struct{})
		}
		for _, out := range normGen {
			g.downstreamDeps[u][out] = struct{}{}
			if g.upstreamDeps[out] == nil {
				g.upstreamDeps[out] = make(map[string]struct{})
			}
			g.upstreamDeps[out][u] = struct{}{}
		}
	}

	act.ActivityID = actID
	act.UsedDigests = normUsed
	act.GeneratedDigests = normGen
	g.activities[actID] = act
	return nil
}

func (g *LineageDAG) canReachLocked(start, target string) bool {
	if start == target {
		return true
	}
	visited := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for nxt := range g.downstreamDeps[cur] {
			if nxt == target {
				return true
			}
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return false
}

// IngestSignedAttestation verifies a hybrid Ed25519 + ML-DSA-65 DSSE provenance envelope and
// ingests its subjects, resolvedDependencies, builderDependencies, and run metadata into LineageDAG.
func (g *LineageDAG) IngestSignedAttestation(env *DSSEEnvelope, verifiers ...HybridVerificationKey) (*InTotoStatementV1, error) {
	stmt, err := VerifyProvenanceDSSE(env, verifiers...)
	if err != nil {
		return nil, err
	}

	var used []string
	var pendingEntities []PROVEntity

	for _, dep := range stmt.Predicate.BuildDefinition.ResolvedDependencies {
		rawHex, ok := dep.Digest["sha256"]
		if !ok {
			continue
		}
		nd, err := NormalizeSHA256Digest(rawHex)
		if err != nil {
			return nil, err
		}
		used = append(used, nd)
		pendingEntities = append(pendingEntities, PROVEntity{
			Digest:      nd,
			Name:        dep.Name,
			URI:         dep.URI,
			Kind:        EntitySourceMaterial,
			Annotations: dep.Annotations,
		})
	}
	for _, bdep := range stmt.Predicate.RunDetails.Builder.BuilderDependencies {
		rawHex, ok := bdep.Digest["sha256"]
		if !ok {
			continue
		}
		nd, err := NormalizeSHA256Digest(rawHex)
		if err != nil {
			return nil, err
		}
		used = append(used, nd)
		pendingEntities = append(pendingEntities, PROVEntity{
			Digest:      nd,
			Name:        bdep.Name,
			URI:         bdep.URI,
			Kind:        EntityToolchain,
			Annotations: bdep.Annotations,
		})
	}

	var generated []string
	for _, sub := range stmt.Subject {
		nd, err := NormalizeSHA256Digest(sub.Digest["sha256"])
		if err != nil {
			return nil, err
		}
		generated = append(generated, nd)
		pendingEntities = append(pendingEntities, PROVEntity{
			Digest:      nd,
			Name:        sub.Name,
			URI:         sub.URI,
			Kind:        EntityBuildArtifact,
			Annotations: sub.Annotations,
		})
	}

	actID := strings.TrimSpace(stmt.Predicate.RunDetails.Metadata.InvocationID)
	if actID == "" {
		actID = "build-" + strings.TrimPrefix(generated[0], "sha256:")[:16]
	}
	var started, finished time.Time
	if stmt.Predicate.RunDetails.Metadata.StartedOn != nil {
		started = stmt.Predicate.RunDetails.Metadata.StartedOn.UTC()
	}
	if stmt.Predicate.RunDetails.Metadata.FinishedOn != nil {
		finished = stmt.Predicate.RunDetails.Metadata.FinishedOn.UTC()
	}

	for _, ent := range pendingEntities {
		if err := g.RegisterEntity(ent); err != nil {
			return nil, err
		}
	}
	if err := g.RegisterAgent(PROVAgent{
		ID:      stmt.Predicate.RunDetails.Builder.ID,
		Version: stmt.Predicate.RunDetails.Builder.Version,
	}); err != nil {
		return nil, err
	}

	if err := g.RecordBuildActivity(PROVBuildActivity{
		ActivityID:           actID,
		BuildType:            stmt.Predicate.BuildDefinition.BuildType,
		AssociatedBuilderID:  stmt.Predicate.RunDetails.Builder.ID,
		UsedDigests:          used,
		GeneratedDigests:     generated,
		Hermetic:             stmt.Predicate.RunDetails.Metadata.Hermetic,
		EphemeralEnvironment: stmt.Predicate.RunDetails.Metadata.EphemeralEnvironment,
		IsolatedBuild:        stmt.Predicate.RunDetails.Metadata.IsolatedBuild,
		StartedAt:            started,
		FinishedAt:           finished,
		Attestation:          env,
	}); err != nil {
		return nil, err
	}
	return stmt, nil
}

// TaintedArtifact describes a single downstream artifact impacted by an upstream compromise.
type TaintedArtifact struct {
	Digest               string   `json:"digest"`
	Name                 string   `json:"name,omitempty"`
	URI                  string   `json:"uri,omitempty"`
	HopDistance          int      `json:"hop_distance"`
	TaintPath            []string `json:"taint_path"`
	GeneratingActivityID string   `json:"generating_activity_id,omitempty"`
	BuilderID            string   `json:"builder_id,omitempty"`
}

// BlastRadiusReport enumerates the transitive downstream compromise blast radius in LineageDAG.
type BlastRadiusReport struct {
	RootCompromised    []string          `json:"root_compromised"`
	Reason             string            `json:"reason"`
	AffectedArtifacts  []TaintedArtifact `json:"affected_artifacts"`
	AffectedActivities []string          `json:"affected_activities"`
	TotalBlastRadius   int               `json:"total_blast_radius"`
}

// PropagateCompromiseTaint computes the complete transitive downstream blast radius when one or
// more upstream material/artifact SHA-256 digests are marked compromised.
func PropagateCompromiseTaint(dag *LineageDAG, compromisedDigests []string, reason string) (*BlastRadiusReport, error) {
	if dag == nil {
		return nil, errors.New("provenance: nil LineageDAG")
	}
	if len(compromisedDigests) == 0 {
		return nil, errors.New("provenance: at least one compromised digest is required")
	}

	roots := make([]string, 0, len(compromisedDigests))
	seenRoot := make(map[string]bool, len(compromisedDigests))
	for _, raw := range compromisedDigests {
		nd, err := NormalizeSHA256Digest(raw)
		if err != nil {
			return nil, err
		}
		if !seenRoot[nd] {
			seenRoot[nd] = true
			roots = append(roots, nd)
		}
	}
	sort.Strings(roots)

	dag.mu.RLock()
	defer dag.mu.RUnlock()

	type bfsItem struct {
		digest string
		hops   int
		path   []string
	}
	visited := make(map[string]bool, len(roots))
	queue := make([]bfsItem, 0, len(roots))
	for _, r := range roots {
		visited[r] = true
		queue = append(queue, bfsItem{digest: r, hops: 0, path: []string{r}})
	}

	var affected []TaintedArtifact
	actSet := make(map[string]bool)

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		// Sort children for deterministic traversal order
		children := make([]string, 0, len(dag.downstreamDeps[cur.digest]))
		for ch := range dag.downstreamDeps[cur.digest] {
			children = append(children, ch)
		}
		sort.Strings(children)

		for _, child := range children {
			if visited[child] {
				continue
			}
			visited[child] = true
			nextPath := append(append([]string(nil), cur.path...), child)
			ent := dag.entities[child]
			actID := dag.generatedBy[child]
			var builderID string
			if actID != "" {
				actSet[actID] = true
				builderID = dag.activities[actID].AssociatedBuilderID
			}
			affected = append(affected, TaintedArtifact{
				Digest:               child,
				Name:                 ent.Name,
				URI:                  ent.URI,
				HopDistance:          cur.hops + 1,
				TaintPath:            nextPath,
				GeneratingActivityID: actID,
				BuilderID:            builderID,
			})
			queue = append(queue, bfsItem{digest: child, hops: cur.hops + 1, path: nextPath})
		}
	}

	actList := make([]string, 0, len(actSet))
	for id := range actSet {
		actList = append(actList, id)
	}
	sort.Strings(actList)

	return &BlastRadiusReport{
		RootCompromised:    roots,
		Reason:             strings.TrimSpace(reason),
		AffectedArtifacts:  affected,
		AffectedActivities: actList,
		TotalBlastRadius:   len(affected),
	}, nil
}

// HermeticGatePolicy defines admission requirements for SLSA Build Level 3 hermetic build chains.
type HermeticGatePolicy struct {
	TrustedBuilders           []string
	TrustedVerifiers          []HybridVerificationKey
	RequireHermetic           bool
	RequireEphemeralIsolated  bool
	RequirePinnedDependencies bool
	CompromisedDigests        map[string]string // normalized or hex sha256 -> advisory/reason
}

// HermeticChainVerdict summarizes transitive SLSA Build Level 3 verification of a target artifact.
type HermeticChainVerdict struct {
	TargetDigest      string   `json:"target_digest"`
	Allowed           bool     `json:"allowed"`
	AchievedSLSALevel int      `json:"achieved_slsa_level"`
	VerifiedSteps     int      `json:"verified_steps"`
	VisitedMaterials  []string `json:"visited_materials"`
	Violations        []string `json:"violations,omitempty"`
}

// VerifyHermeticBuildChain walks the complete upstream build lineage of targetArtifactDigest in dag,
// verifying hybrid Ed25519 + ML-DSA-65 DSSE signatures, builder allowlists, SLSA Build Level 3
// hermetic/ephemeral/isolated execution flags, dependency digest pinning, and absence of compromised materials.
func VerifyHermeticBuildChain(dag *LineageDAG, targetArtifactDigest string, policy HermeticGatePolicy) (*HermeticChainVerdict, error) {
	if dag == nil {
		return nil, errors.New("provenance: nil LineageDAG")
	}
	normTarget, err := NormalizeSHA256Digest(targetArtifactDigest)
	if err != nil {
		return nil, err
	}

	compMap := make(map[string]string, len(policy.CompromisedDigests))
	for k, reason := range policy.CompromisedDigests {
		if nk, kErr := NormalizeSHA256Digest(k); kErr == nil {
			compMap[nk] = reason
		}
	}

	dag.mu.RLock()
	defer dag.mu.RUnlock()

	if _, exists := dag.entities[normTarget]; !exists {
		return nil, fmt.Errorf("%w: %s", ErrArtifactNotFound, normTarget)
	}

	verdict := &HermeticChainVerdict{
		TargetDigest: normTarget,
	}

	if _, hasGen := dag.generatedBy[normTarget]; !hasGen {
		verdict.Violations = append(verdict.Violations, fmt.Sprintf("target artifact %s has no generating SLSA build attestation", normTarget))
	}

	visited := make(map[string]bool)
	queue := []string{normTarget}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		verdict.VisitedMaterials = append(verdict.VisitedMaterials, cur)

		if reason, tainted := compMap[cur]; tainted {
			verdict.Violations = append(verdict.Violations, fmt.Sprintf("material %s is marked compromised (%s)", cur, reason))
		}

		actID, isBuilt := dag.generatedBy[cur]
		if !isBuilt {
			// Leaf source material / pinned base input
			continue
		}
		act := dag.activities[actID]
		verdict.VerifiedSteps++

		if len(policy.TrustedBuilders) > 0 && !slices.Contains(policy.TrustedBuilders, act.AssociatedBuilderID) {
			verdict.Violations = append(verdict.Violations, fmt.Sprintf("activity %s used untrusted builder %q", actID, act.AssociatedBuilderID))
		}
		if policy.RequireHermetic && !act.Hermetic {
			verdict.Violations = append(verdict.Violations, fmt.Sprintf("activity %s is not hermetic (network access was not disabled)", actID))
		}
		if policy.RequireEphemeralIsolated && (!act.EphemeralEnvironment || !act.IsolatedBuild) {
			verdict.Violations = append(verdict.Violations, fmt.Sprintf("activity %s lacks ephemeral/isolated SLSA L3 environment", actID))
		}

		if len(policy.TrustedVerifiers) > 0 {
			if act.Attestation == nil {
				verdict.Violations = append(verdict.Violations, fmt.Sprintf("activity %s missing signed DSSE provenance attestation", actID))
			} else {
				stmt, vErr := VerifyProvenanceDSSE(act.Attestation, policy.TrustedVerifiers...)
				if vErr != nil {
					verdict.Violations = append(verdict.Violations, fmt.Sprintf("activity %s failed hybrid DSSE verification: %v", actID, vErr))
				} else {
					subjectMatched := false
					for _, sub := range stmt.Subject {
						if nd, sErr := NormalizeSHA256Digest(sub.Digest["sha256"]); sErr == nil && nd == cur {
							subjectMatched = true
							break
						}
					}
					if !subjectMatched {
						verdict.Violations = append(verdict.Violations, fmt.Sprintf("activity %s DSSE statement subject does not match %s", actID, cur))
					}
					if policy.RequirePinnedDependencies {
						for idx, dep := range stmt.Predicate.BuildDefinition.ResolvedDependencies {
							if _, dErr := NormalizeSHA256Digest(dep.Digest["sha256"]); dErr != nil {
								verdict.Violations = append(verdict.Violations, fmt.Sprintf("activity %s resolvedDependencies[%d] (%q) lacks pinned sha256 digest", actID, idx, dep.URI))
							}
						}
					}
				}
			}
		}

		parents := make([]string, 0, len(dag.upstreamDeps[cur]))
		for p := range dag.upstreamDeps[cur] {
			parents = append(parents, p)
		}
		sort.Strings(parents)
		queue = append(queue, parents...)
	}

	sort.Strings(verdict.VisitedMaterials)
	if len(verdict.Violations) == 0 && verdict.VerifiedSteps > 0 {
		verdict.Allowed = true
		if policy.RequireHermetic && policy.RequireEphemeralIsolated && len(policy.TrustedVerifiers) > 0 {
			verdict.AchievedSLSALevel = 3
		} else {
			verdict.AchievedSLSALevel = 2
		}
		return verdict, nil
	}
	return verdict, ErrHermeticPolicyFailed
}
