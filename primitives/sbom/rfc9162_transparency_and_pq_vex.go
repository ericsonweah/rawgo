package sbom

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	OpenVEXNamespaceV020 = "https://openvex.dev/ns/v0.2.0"
	OpenVEXMediaType     = "application/vnd.openvex+json"
)

var (
	ErrInvalidTreeRange        = errors.New("sbom: invalid RFC 9162 Merkle tree index or size")
	ErrInvalidCheckpointSig    = errors.New("sbom: invalid transparency log checkpoint signature")
	ErrVEXBlockingAdvisory     = errors.New("sbom: release blocked by exploitable, under-investigation, or unattested CVE")
)

// ============================================================================
// 1. RFC 9162 Certificate/Artifact Transparency Merkle Hash Tree Log
// ============================================================================

// RFC9162LeafHash computes MTH({d_0}) = SHA-256(0x00 || leaf) per RFC 9162 Section 2.1.
func RFC9162LeafHash(leaf []byte) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte{0x00})
	_, _ = h.Write(leaf)
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// RFC9162NodeHash computes SHA-256(0x01 || left || right) per RFC 9162 Section 2.1.
func RFC9162NodeHash(left, right [32]byte) [32]byte {
	var buf [65]byte
	buf[0] = 0x01
	copy(buf[1:33], left[:])
	copy(buf[33:65], right[:])
	return sha256.Sum256(buf[:])
}

// largestPowerOfTwoLessThan returns the greatest k = 2^i such that k < n (for n >= 2).
func largestPowerOfTwoLessThan(n int) int {
	k := 1
	for (k << 1) < n {
		k <<= 1
	}
	return k
}

func mthFromLeaves(leafHashes [][32]byte) [32]byte {
	n := len(leafHashes)
	if n == 0 {
		return sha256.Sum256(nil)
	}
	if n == 1 {
		return leafHashes[0]
	}
	k := largestPowerOfTwoLessThan(n)
	left := mthFromLeaves(leafHashes[:k])
	right := mthFromLeaves(leafHashes[k:])
	return RFC9162NodeHash(left, right)
}

func rfc9162AuditPath(m int, leafHashes [][32]byte) [][32]byte {
	n := len(leafHashes)
	if n <= 1 {
		return nil
	}
	k := largestPowerOfTwoLessThan(n)
	if m < k {
		sub := rfc9162AuditPath(m, leafHashes[:k])
		return append(sub, mthFromLeaves(leafHashes[k:]))
	}
	sub := rfc9162AuditPath(m-k, leafHashes[k:])
	return append(sub, mthFromLeaves(leafHashes[:k]))
}

func rfc9162Subproof(m int, leafHashes [][32]byte, isCompletePrefix bool) [][32]byte {
	n := len(leafHashes)
	if m == n {
		if isCompletePrefix {
			return nil
		}
		return [][32]byte{mthFromLeaves(leafHashes)}
	}
	k := largestPowerOfTwoLessThan(n)
	if m <= k {
		sub := rfc9162Subproof(m, leafHashes[:k], isCompletePrefix)
		return append(sub, mthFromLeaves(leafHashes[k:]))
	}
	sub := rfc9162Subproof(m-k, leafHashes[k:], false)
	return append(sub, mthFromLeaves(leafHashes[:k]))
}

// TreeHeadCheckpoint represents a signed RFC 9162 / C2SP-note style Signed Tree Head (STH).
type TreeHeadCheckpoint struct {
	Origin           string    `json:"origin"`
	TreeSize         int       `json:"tree_size"`
	RootHash         [32]byte  `json:"root_hash"`
	RootHashHex      string    `json:"root_hash_hex"`
	Timestamp        time.Time `json:"timestamp"`
	KeyID            string    `json:"key_id"`
	NoteBody         string    `json:"note_body"`
	Ed25519SigBase64 string    `json:"ed25519_sig_base64"`
	MLDSA65SigBase64 string    `json:"mldsa65_sig_base64,omitempty"`
}

// InclusionProof proves that LeafHash at LeafIndex is incorporated into a Merkle tree of size TreeSize.
type InclusionProof struct {
	LeafIndex int        `json:"leaf_index"`
	TreeSize  int        `json:"tree_size"`
	LeafHash  [32]byte   `json:"leaf_hash"`
	RootHash  [32]byte   `json:"root_hash"`
	AuditPath [][32]byte `json:"audit_path"`
}

// ConsistencyProof proves that an older tree of FirstSize is an append-only prefix of SecondSize.
type ConsistencyProof struct {
	FirstSize  int        `json:"first_size"`
	SecondSize int        `json:"second_size"`
	FirstRoot  [32]byte   `json:"first_root"`
	SecondRoot [32]byte   `json:"second_root"`
	Path       [][32]byte `json:"path"`
}

// TransparencyLog is an append-only RFC 9162 Merkle transparency log for SBOMs, SLSA attestations, and binaries.
type TransparencyLog struct {
	mu         sync.RWMutex
	origin     string
	leafHashes [][32]byte
}

// NewTransparencyLog creates an empty RFC 9162 TransparencyLog.
func NewTransparencyLog(origin ...string) *TransparencyLog {
	orig := "rawgo.sbom.transparency/v2"
	if len(origin) > 0 && strings.TrimSpace(origin[0]) != "" {
		orig = strings.TrimSpace(origin[0])
	}
	return &TransparencyLog{
		origin: orig,
	}
}

// AppendArtifact hashes artifactBytes as `SHA-256(0x00 || artifactBytes)`, appends it to the log,
// and returns `(leafIndex, leafHash, newTreeSize, newRootHash)`.
func (l *TransparencyLog) AppendArtifact(artifactBytes []byte) (int, [32]byte, int, [32]byte) {
	lh := RFC9162LeafHash(artifactBytes)
	l.mu.Lock()
	defer l.mu.Unlock()
	idx := len(l.leafHashes)
	l.leafHashes = append(l.leafHashes, lh)
	size := len(l.leafHashes)
	root := mthFromLeaves(l.leafHashes)
	return idx, lh, size, root
}

// TreeSize returns the current number of leaves in the transparency log.
func (l *TransparencyLog) TreeSize() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.leafHashes)
}

// RootHashAt computes the exact RFC 9162 Merkle Tree Head (MTH) at historical treeSize (0 <= treeSize <= TreeSize()).
func (l *TransparencyLog) RootHashAt(treeSize int) ([32]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if treeSize < 0 || treeSize > len(l.leafHashes) {
		return [32]byte{}, ErrInvalidTreeRange
	}
	return mthFromLeaves(l.leafHashes[:treeSize]), nil
}

// SignCheckpoint produces a cryptographically signed TreeHeadCheckpoint over the current log head.
// Always signs with Ed25519; if an optional *mldsa.PrivateKey (ML-DSA-65) is provided, attaches a hybrid PQ signature too.
func (l *TransparencyLog) SignCheckpoint(keyID string, edPriv ed25519.PrivateKey, pqPriv ...*mldsa.PrivateKey) (TreeHeadCheckpoint, error) {
	if len(edPriv) != ed25519.PrivateKeySize {
		return TreeHeadCheckpoint{}, ErrInvalidCheckpointSig
	}
	l.mu.RLock()
	size := len(l.leafHashes)
	root := mthFromLeaves(l.leafHashes)
	origin := l.origin
	l.mu.RUnlock()

	now := time.Now().UTC()
	noteBody := fmt.Sprintf("%s\n%d\n%s\n", origin, size, base64.StdEncoding.EncodeToString(root[:]))
	edSig := ed25519.Sign(edPriv, []byte(noteBody))

	cp := TreeHeadCheckpoint{
		Origin:           origin,
		TreeSize:         size,
		RootHash:         root,
		RootHashHex:      hex.EncodeToString(root[:]),
		Timestamp:        now,
		KeyID:            strings.TrimSpace(keyID),
		NoteBody:         noteBody,
		Ed25519SigBase64: base64.StdEncoding.EncodeToString(edSig),
	}
	if len(pqPriv) > 0 && pqPriv[0] != nil {
		if pqPriv[0].PublicKey().Parameters() != mldsa.MLDSA65() {
			return TreeHeadCheckpoint{}, ErrInvalidCheckpointSig
		}
		pqSig, err := pqPriv[0].Sign(rand.Reader, []byte(noteBody), &mldsa.Options{Context: "rawgo.rfc9162.checkpoint/v2"})
		if err != nil {
			return TreeHeadCheckpoint{}, err
		}
		cp.MLDSA65SigBase64 = base64.StdEncoding.EncodeToString(pqSig)
	}
	return cp, nil
}

// VerifyCheckpoint verifies a TreeHeadCheckpoint's canonical note text, root digest, Ed25519 signature,
// and (if pqPub is supplied or MLDSA65SigBase64 is present) FIPS 204 ML-DSA-65 signature.
func VerifyCheckpoint(cp TreeHeadCheckpoint, edPub ed25519.PublicKey, pqPub ...*mldsa.PublicKey) error {
	if len(edPub) != ed25519.PublicKeySize || cp.TreeSize < 0 {
		return ErrInvalidCheckpointSig
	}
	expectedNote := fmt.Sprintf("%s\n%d\n%s\n", cp.Origin, cp.TreeSize, base64.StdEncoding.EncodeToString(cp.RootHash[:]))
	if cp.NoteBody != expectedNote || !strings.EqualFold(cp.RootHashHex, hex.EncodeToString(cp.RootHash[:])) {
		return ErrInvalidCheckpointSig
	}
	edSig, err := base64.StdEncoding.DecodeString(cp.Ed25519SigBase64)
	if err != nil || !ed25519.Verify(edPub, []byte(expectedNote), edSig) {
		return ErrInvalidCheckpointSig
	}
	if len(pqPub) > 0 && pqPub[0] != nil {
		pqSig, err := base64.StdEncoding.DecodeString(cp.MLDSA65SigBase64)
		if err != nil {
			return ErrInvalidCheckpointSig
		}
		if err := mldsa.Verify(pqPub[0], []byte(expectedNote), pqSig, &mldsa.Options{Context: "rawgo.rfc9162.checkpoint/v2"}); err != nil {
			return ErrInvalidCheckpointSig
		}
	}
	return nil
}

// ProveInclusion generates an RFC 9162 Section 2.1.3.1 inclusion proof for leafIndex in tree of size treeSize.
// If treeSize == 0, defaults to the current log size.
func (l *TransparencyLog) ProveInclusion(leafIndex, treeSize int) (InclusionProof, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if treeSize == 0 {
		treeSize = len(l.leafHashes)
	}
	if treeSize < 1 || treeSize > len(l.leafHashes) || leafIndex < 0 || leafIndex >= treeSize {
		return InclusionProof{}, ErrInvalidTreeRange
	}
	slice := l.leafHashes[:treeSize]
	return InclusionProof{
		LeafIndex: leafIndex,
		TreeSize:  treeSize,
		LeafHash:  slice[leafIndex],
		RootHash:  mthFromLeaves(slice),
		AuditPath: rfc9162AuditPath(leafIndex, slice),
	}, nil
}

// VerifyInclusionProof implements exact RFC 9162 Section 2.1.3.2 audit-path verification in constant-time root comparison.
func VerifyInclusionProof(proof InclusionProof, expectedRoot [32]byte) bool {
	m := proof.LeafIndex
	n := proof.TreeSize
	if m < 0 || n < 1 || m >= n {
		return false
	}
	if n == 1 {
		return len(proof.AuditPath) == 0 && hmac.Equal(proof.LeafHash[:], expectedRoot[:])
	}
	fn := m
	sn := n - 1
	r := proof.LeafHash

	for _, s := range proof.AuditPath {
		if sn == 0 {
			return false
		}
		if (fn&1) == 1 || fn == sn {
			r = RFC9162NodeHash(s, r)
			if (fn & 1) == 0 {
				for (fn&1) == 0 && fn != 0 {
					fn >>= 1
					sn >>= 1
				}
			}
		} else {
			r = RFC9162NodeHash(r, s)
		}
		fn >>= 1
		sn >>= 1
	}
	return sn == 0 && hmac.Equal(r[:], expectedRoot[:])
}

// ProveConsistency generates an RFC 9162 Section 2.1.4.1 append-only consistency proof for 1 <= firstSize <= secondSize <= TreeSize().
func (l *TransparencyLog) ProveConsistency(firstSize, secondSize int) (ConsistencyProof, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if firstSize < 1 || secondSize < firstSize || secondSize > len(l.leafHashes) {
		return ConsistencyProof{}, ErrInvalidTreeRange
	}
	firstSlice := l.leafHashes[:firstSize]
	secondSlice := l.leafHashes[:secondSize]
	return ConsistencyProof{
		FirstSize:  firstSize,
		SecondSize: secondSize,
		FirstRoot:  mthFromLeaves(firstSlice),
		SecondRoot: mthFromLeaves(secondSlice),
		Path:       rfc9162Subproof(firstSize, secondSlice, true),
	}, nil
}

// VerifyConsistencyProof implements exact RFC 9162 Section 2.1.4.2 consistency verification between
// (firstSize, firstRoot) and (secondSize, secondRoot), detecting any historical mutation or split-view fork.
func VerifyConsistencyProof(proof ConsistencyProof, firstRoot, secondRoot [32]byte) bool {
	m := proof.FirstSize
	n := proof.SecondSize
	if m < 1 || n < m {
		return false
	}
	if m == n {
		return len(proof.Path) == 0 && hmac.Equal(firstRoot[:], secondRoot[:])
	}
	if len(proof.Path) == 0 {
		return false
	}

	var path [][32]byte
	if (m & (m - 1)) == 0 {
		// m is an exact power of 2: prepend firstRoot per RFC 9162 Section 2.1.4.2 Step 2
		path = make([][32]byte, 0, len(proof.Path)+1)
		path = append(path, firstRoot)
		path = append(path, proof.Path...)
	} else {
		path = proof.Path
	}

	fn := m - 1
	sn := n - 1
	for (fn & 1) == 1 {
		fn >>= 1
		sn >>= 1
	}

	fr := path[0]
	sr := path[0]
	for _, c := range path[1:] {
		if sn == 0 {
			return false
		}
		if (fn&1) == 1 || fn == sn {
			fr = RFC9162NodeHash(c, fr)
			sr = RFC9162NodeHash(c, sr)
			if (fn & 1) == 0 {
				for (fn&1) == 0 && fn != 0 {
					fn >>= 1
					sn >>= 1
				}
			}
		} else {
			sr = RFC9162NodeHash(sr, c)
		}
		fn >>= 1
		sn >>= 1
	}

	return sn == 0 && hmac.Equal(fr[:], firstRoot[:]) && hmac.Equal(sr[:], secondRoot[:])
}

// ============================================================================
// 2. Hybrid Post-Quantum DSSE (`ML-DSA-65 + Ed25519`) & OpenVEX Release Gate
// ============================================================================

// VEXStatus represents an OpenVEX vulnerability exploitability status.
type VEXStatus string

const (
	VEXNotAffected        VEXStatus = "not_affected"
	VEXAffected           VEXStatus = "affected"
	VEXFixed              VEXStatus = "fixed"
	VEXUnderInvestigation VEXStatus = "under_investigation"
)

// VEXJustification enumerates standard machine-readable OpenVEX `not_affected` justifications.
type VEXJustification string

const (
	VEXComponentNotPresent                         VEXJustification = "component_not_present"
	VEXVulnerableCodeNotPresent                    VEXJustification = "vulnerable_code_not_present"
	VEXVulnerableCodeNotInExecutePath              VEXJustification = "vulnerable_code_not_in_execute_path"
	VEXVulnerableCodeCannotBeControlledByAdversary VEXJustification = "vulnerable_code_cannot_be_controlled_by_adversary"
	VEXInlineMitigationsAlreadyExist               VEXJustification = "inline_mitigations_already_exist"
)

// VEXStatement represents a single advisory disposition statement inside an OpenVEX v0.2.0 document.
type VEXStatement struct {
	VulnerabilityID string           `json:"vulnerability"`
	Products        []string         `json:"products"`
	Status          VEXStatus        `json:"status"`
	Justification   VEXJustification `json:"justification,omitempty"`
	ImpactStatement string           `json:"impact_statement,omitempty"`
	ActionStatement string           `json:"action_statement,omitempty"`
	Timestamp       time.Time        `json:"timestamp"`
}

// VEXDocument represents an OpenVEX v0.2.0 machine-readable vulnerability exploitability exchange document.
type VEXDocument struct {
	Context    string         `json:"@context"`
	ID         string         `json:"@id"`
	Author     string         `json:"author"`
	Version    int            `json:"version"`
	Timestamp  time.Time      `json:"timestamp"`
	Statements []VEXStatement `json:"statements"`
}

// SignDSSEHybridMLDSA65 signs payload over DSSE v1.0 Pre-Authentication Encoding (`EncodePAE`)
// using BOTH FIPS 204 `crypto/mldsa` (`ML-DSA-65`) and classical `crypto/ed25519`.
func SignDSSEHybridMLDSA65(
	payloadType string,
	payload []byte,
	keyID string,
	mldsaPriv *mldsa.PrivateKey,
	edPriv ed25519.PrivateKey,
) (DSSEEnvelope, error) {
	if mldsaPriv == nil || mldsaPriv.PublicKey().Parameters() != mldsa.MLDSA65() || len(edPriv) != ed25519.PrivateKeySize {
		return DSSEEnvelope{}, ErrInvalidDSSEEnvelope
	}
	pae := EncodePAE(payloadType, payload)
	pqSig, err := mldsaPriv.Sign(rand.Reader, pae, nil)
	if err != nil {
		return DSSEEnvelope{}, err
	}
	edSig := ed25519.Sign(edPriv, pae)

	baseKeyID := strings.TrimSpace(keyID)
	if baseKeyID == "" {
		baseKeyID = "hybrid-key"
	}
	return DSSEEnvelope{
		PayloadType: payloadType,
		Payload:     base64.StdEncoding.EncodeToString(payload),
		Signatures: []DSSESignature{
			{
				KeyID: baseKeyID + ":mldsa65",
				Sig:   base64.StdEncoding.EncodeToString(pqSig),
			},
			{
				KeyID: baseKeyID + ":ed25519",
				Sig:   base64.StdEncoding.EncodeToString(edSig),
			},
		},
	}, nil
}

// VerifyDSSEHybridMLDSA65 verifies a hybrid DSSEEnvelope, strictly requiring BOTH a valid FIPS 204
// ML-DSA-65 signature AND a valid Ed25519 signature over EncodePAE(payloadType, body).
func VerifyDSSEHybridMLDSA65(
	env DSSEEnvelope,
	mldsaPub *mldsa.PublicKey,
	edPub ed25519.PublicKey,
) ([]byte, error) {
	if mldsaPub == nil || mldsaPub.Parameters() != mldsa.MLDSA65() || len(edPub) != ed25519.PublicKeySize || len(env.Signatures) < 2 {
		return nil, ErrInvalidDSSEEnvelope
	}
	body, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, ErrInvalidDSSEEnvelope
	}
	pae := EncodePAE(env.PayloadType, body)

	pqOK := false
	edOK := false
	for _, s := range env.Signatures {
		rawSig, decErr := base64.StdEncoding.DecodeString(s.Sig)
		if decErr != nil {
			continue
		}
		if !pqOK && len(rawSig) == mldsa.MLDSA65SignatureSize {
			if mldsa.Verify(mldsaPub, pae, rawSig, nil) == nil {
				pqOK = true
			}
		}
		if !edOK && len(rawSig) == ed25519.SignatureSize {
			if ed25519.Verify(edPub, pae, rawSig) {
				edOK = true
			}
		}
	}
	if !pqOK || !edOK {
		return nil, ErrInvalidDSSEEnvelope
	}
	return body, nil
}

// VEXAdmissionPolicy configures hybrid PQ-attested OpenVEX vulnerability release gating.
type VEXAdmissionPolicy struct {
	TrustedMLDSAPublicKey   *mldsa.PublicKey
	TrustedEd25519PublicKey ed25519.PublicKey
	TargetProducts          []string
	AllowedJustifications   []VEXJustification
}

// VEXAdmissionVerdict reports the outcome of EvaluateVEXReleaseGate.
type VEXAdmissionVerdict struct {
	Admitted          bool     `json:"admitted"`
	VerifiedVEXID     string   `json:"verified_vex_id"`
	SuppressedCVEs    []string `json:"suppressed_cves,omitempty"`
	FixedCVEs         []string `json:"fixed_cves,omitempty"`
	BlockingCVEs      []string `json:"blocking_cves,omitempty"`
	BlockingReasons   []string `json:"blocking_reasons,omitempty"`
}

func defaultAllowedVEXJustifications() []VEXJustification {
	return []VEXJustification{
		VEXComponentNotPresent,
		VEXVulnerableCodeNotPresent,
		VEXVulnerableCodeNotInExecutePath,
		VEXVulnerableCodeCannotBeControlledByAdversary,
		VEXInlineMitigationsAlreadyExist,
	}
}

func statementAppliesToTargets(stmtProducts, targetProducts []string) bool {
	if len(targetProducts) == 0 {
		return true
	}
	for _, tp := range targetProducts {
		if slices.Contains(stmtProducts, tp) || slices.Contains(stmtProducts, "*") {
			return true
		}
	}
	return false
}

// EvaluateVEXReleaseGate verifies a Hybrid Post-Quantum DSSE-signed VEXDocument (`ML-DSA-65 + Ed25519`)
// and evaluates all detectedCVEs plus explicit VEX statements against release admission policy:
//   - Blocks `affected` and `under_investigation` CVEs
//   - Blocks detected CVEs lacking a signed OpenVEX statement for TargetProducts
//   - Admits `fixed` CVEs and `not_affected` CVEs carrying an allowed OpenVEX VEXJustification
func EvaluateVEXReleaseGate(
	policy VEXAdmissionPolicy,
	detectedCVEs []string,
	vexEnvelope DSSEEnvelope,
) (VEXAdmissionVerdict, error) {
	rawDoc, err := VerifyDSSEHybridMLDSA65(vexEnvelope, policy.TrustedMLDSAPublicKey, policy.TrustedEd25519PublicKey)
	if err != nil {
		return VEXAdmissionVerdict{}, err
	}

	var doc VEXDocument
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		return VEXAdmissionVerdict{}, fmt.Errorf("%w: %v", ErrInvalidDSSEEnvelope, err)
	}

	allowedJust := policy.AllowedJustifications
	if len(allowedJust) == 0 {
		allowedJust = defaultAllowedVEXJustifications()
	}

	// Latest applicable statement per CVE wins (per OpenVEX chronological override semantics)
	byCVE := make(map[string]VEXStatement)
	var orderedCVEs []string
	seenCVE := make(map[string]bool)

	for _, cve := range detectedCVEs {
		c := strings.TrimSpace(cve)
		if c != "" && !seenCVE[c] {
			seenCVE[c] = true
			orderedCVEs = append(orderedCVEs, c)
		}
	}
	for _, st := range doc.Statements {
		if !statementAppliesToTargets(st.Products, policy.TargetProducts) {
			continue
		}
		c := strings.TrimSpace(st.VulnerabilityID)
		if c == "" {
			continue
		}
		byCVE[c] = st
		if !seenCVE[c] {
			seenCVE[c] = true
			orderedCVEs = append(orderedCVEs, c)
		}
	}
	slices.Sort(orderedCVEs)

	verdict := VEXAdmissionVerdict{
		VerifiedVEXID: doc.ID,
	}

	for _, cve := range orderedCVEs {
		st, exists := byCVE[cve]
		if !exists {
			verdict.BlockingCVEs = append(verdict.BlockingCVEs, cve)
			verdict.BlockingReasons = append(verdict.BlockingReasons, fmt.Sprintf("%s: no attested VEX disposition", cve))
			continue
		}
		switch st.Status {
		case VEXAffected:
			verdict.BlockingCVEs = append(verdict.BlockingCVEs, cve)
			verdict.BlockingReasons = append(verdict.BlockingReasons, fmt.Sprintf("%s: status=affected (%s)", cve, st.ActionStatement))
		case VEXUnderInvestigation:
			verdict.BlockingCVEs = append(verdict.BlockingCVEs, cve)
			verdict.BlockingReasons = append(verdict.BlockingReasons, fmt.Sprintf("%s: status=under_investigation", cve))
		case VEXFixed:
			verdict.FixedCVEs = append(verdict.FixedCVEs, cve)
		case VEXNotAffected:
			if !slices.Contains(allowedJust, st.Justification) {
				verdict.BlockingCVEs = append(verdict.BlockingCVEs, cve)
				verdict.BlockingReasons = append(verdict.BlockingReasons, fmt.Sprintf("%s: not_affected missing allowed justification (%q)", cve, st.Justification))
				continue
			}
			verdict.SuppressedCVEs = append(verdict.SuppressedCVEs, cve)
		default:
			verdict.BlockingCVEs = append(verdict.BlockingCVEs, cve)
			verdict.BlockingReasons = append(verdict.BlockingReasons, fmt.Sprintf("%s: unknown VEX status %q", cve, st.Status))
		}
	}

	if len(verdict.BlockingCVEs) > 0 {
		return verdict, fmt.Errorf("%w: %s", ErrVEXBlockingAdvisory, strings.Join(verdict.BlockingReasons, "; "))
	}
	verdict.Admitted = true
	return verdict, nil
}
