// Package merkle implements an independent, zero-dependency RFC 9162 Merkle
// Transparency Log, Ed25519 Signed Tree Heads (STH), Regional Witness
// Cosignatures, and a Byzantine Fault-Tolerant Gossip Split-View Detector.
//
// Provenance note: RFC 9162 leaf/interior domain-separation hashing corresponds
// to RFC 9162 Section 2.1 and is maintained independently within primitives/merkle
// with zero cross-primitive imports per RawGo architecture rules.
package merkle

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidMerkleRange indicates an out-of-bounds leaf index or consistency tree size pair.
	ErrInvalidMerkleRange = errors.New("merkle: invalid RFC 9162 tree index or consistency size range")
	// ErrInvalidSTHSignature indicates that a SignedTreeHead failed Ed25519 verification.
	ErrInvalidSTHSignature = errors.New("merkle: invalid Ed25519 signature on SignedTreeHead")
	// ErrInvalidWitnessCosig indicates that a WitnessCosignature failed Ed25519 or root/size binding verification.
	ErrInvalidWitnessCosig = errors.New("merkle: invalid witness cosignature or mismatched tree head")
	// ErrSplitViewEquivocation indicates cryptographic proof of conflicting log checkpoints.
	ErrSplitViewEquivocation = errors.New("merkle: byzantine split-view equivocation detected across witness gossip")
)

// LeafHash computes RFC 9162 Section 2.1 leaf hash: SHA-256(0x00 || data).
func LeafHash(data []byte) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte{0x00})
	_, _ = h.Write(data)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// NodeHash computes RFC 9162 Section 2.1 interior node hash: SHA-256(0x01 || left || right).
func NodeHash(left, right [32]byte) [32]byte {
	var buf [65]byte
	buf[0] = 0x01
	copy(buf[1:33], left[:])
	copy(buf[33:65], right[:])
	return sha256.Sum256(buf[:])
}

func largestPowerOfTwoLessThan(n int) int {
	k := 1
	for (k << 1) < n {
		k <<= 1
	}
	return k
}

func mthFromLeafHashes(leaves [][32]byte) [32]byte {
	n := len(leaves)
	if n == 0 {
		return sha256.Sum256(nil)
	}
	if n == 1 {
		return leaves[0]
	}
	k := largestPowerOfTwoLessThan(n)
	return NodeHash(mthFromLeafHashes(leaves[:k]), mthFromLeafHashes(leaves[k:]))
}

func inclusionAuditPath(index int, leaves [][32]byte) [][32]byte {
	n := len(leaves)
	if n <= 1 {
		return nil
	}
	k := largestPowerOfTwoLessThan(n)
	if index < k {
		sub := inclusionAuditPath(index, leaves[:k])
		return append(sub, mthFromLeafHashes(leaves[k:]))
	}
	sub := inclusionAuditPath(index-k, leaves[k:])
	return append(sub, mthFromLeafHashes(leaves[:k]))
}

func consistencySubproof(m int, leaves [][32]byte, completePrefix bool) [][32]byte {
	n := len(leaves)
	if m == n {
		if completePrefix {
			return nil
		}
		return [][32]byte{mthFromLeafHashes(leaves)}
	}
	k := largestPowerOfTwoLessThan(n)
	if m <= k {
		sub := consistencySubproof(m, leaves[:k], completePrefix)
		return append(sub, mthFromLeafHashes(leaves[k:]))
	}
	sub := consistencySubproof(m-k, leaves[k:], false)
	return append(sub, mthFromLeafHashes(leaves[:k]))
}

// InclusionProof proves a leaf belongs to an RFC 9162 Merkle tree of size TreeSize.
type InclusionProof struct {
	LeafIndex     int      `json:"leaf_index"`
	TreeSize      int      `json:"tree_size"`
	LeafHashHex   string   `json:"leaf_hash_hex"`
	RootHashHex   string   `json:"root_hash_hex"`
	AuditPathHex  []string `json:"audit_path_hex"`
}

// VerifyInclusion verifies an RFC 9162 Merkle inclusion proof per Section 2.1.3.2.
func VerifyInclusion(proof InclusionProof) bool {
	if proof.LeafIndex < 0 || proof.TreeSize <= 0 || proof.LeafIndex >= proof.TreeSize {
		return false
	}
	leafBytes, err := hex.DecodeString(proof.LeafHashHex)
	if err != nil || len(leafBytes) != 32 {
		return false
	}
	rootBytes, err := hex.DecodeString(proof.RootHashHex)
	if err != nil || len(rootBytes) != 32 {
		return false
	}
	var r, expected [32]byte
	copy(r[:], leafBytes)
	copy(expected[:], rootBytes)

	fn := proof.LeafIndex
	sn := proof.TreeSize - 1
	for _, stepHex := range proof.AuditPathHex {
		pBytes, err := hex.DecodeString(stepHex)
		if err != nil || len(pBytes) != 32 || sn == 0 {
			return false
		}
		var p [32]byte
		copy(p[:], pBytes)
		if (fn&1) == 1 || fn == sn {
			r = NodeHash(p, r)
			for (fn&1) == 0 && fn != 0 {
				fn >>= 1
				sn >>= 1
			}
		} else {
			r = NodeHash(r, p)
		}
		fn >>= 1
		sn >>= 1
	}
	return sn == 0 && r == expected
}

// ConsistencyProof proves an older tree of size FirstSize is an append-only prefix of SecondSize.
type ConsistencyProof struct {
	FirstSize        int      `json:"first_size"`
	SecondSize       int      `json:"second_size"`
	FirstRootHex     string   `json:"first_root_hex"`
	SecondRootHex    string   `json:"second_root_hex"`
	ConsistencyNodes []string `json:"consistency_nodes"`
}

// VerifyConsistency verifies an RFC 9162 Merkle consistency proof per Section 2.1.4.2.
func VerifyConsistency(proof ConsistencyProof) bool {
	if proof.FirstSize < 0 || proof.SecondSize < 0 || proof.FirstSize > proof.SecondSize {
		return false
	}
	firstBytes, err := hex.DecodeString(proof.FirstRootHex)
	if err != nil || len(firstBytes) != 32 {
		return false
	}
	secondBytes, err := hex.DecodeString(proof.SecondRootHex)
	if err != nil || len(secondBytes) != 32 {
		return false
	}
	var firstRoot, secondRoot [32]byte
	copy(firstRoot[:], firstBytes)
	copy(secondRoot[:], secondBytes)

	if proof.FirstSize == 0 {
		emptyRoot := sha256.Sum256(nil)
		return firstRoot == emptyRoot && len(proof.ConsistencyNodes) == 0
	}
	if proof.FirstSize == proof.SecondSize {
		return firstRoot == secondRoot && len(proof.ConsistencyNodes) == 0
	}

	decoded := make([][32]byte, 0, len(proof.ConsistencyNodes)+1)
	if (proof.FirstSize & (proof.FirstSize - 1)) == 0 {
		decoded = append(decoded, firstRoot)
	}
	for _, hHex := range proof.ConsistencyNodes {
		raw, err := hex.DecodeString(hHex)
		if err != nil || len(raw) != 32 {
			return false
		}
		var node [32]byte
		copy(node[:], raw)
		decoded = append(decoded, node)
	}
	if len(decoded) == 0 {
		return false
	}

	fn := proof.FirstSize - 1
	sn := proof.SecondSize - 1
	for (fn & 1) == 1 {
		fn >>= 1
		sn >>= 1
	}

	fr := decoded[0]
	sr := decoded[0]
	for _, p := range decoded[1:] {
		if sn == 0 {
			return false
		}
		if (fn&1) == 1 || fn == sn {
			fr = NodeHash(p, fr)
			sr = NodeHash(p, sr)
			for (fn&1) == 0 && fn != 0 {
				fn >>= 1
				sn >>= 1
			}
		} else {
			sr = NodeHash(sr, p)
		}
		fn >>= 1
		sn >>= 1
	}
	return sn == 0 && fr == firstRoot && sr == secondRoot
}

// SignedTreeHead represents an Ed25519-authenticated log checkpoint at a specific TreeSize.
type SignedTreeHead struct {
	LogID           string `json:"log_id"`
	Origin          string `json:"origin"`
	TreeSize        int    `json:"tree_size"`
	RootHashHex     string `json:"root_hash_hex"`
	IssuedAtUnix    int64  `json:"issued_at_unix"`
	LogPublicKeyHex string `json:"log_public_key_hex"`
	LogSignatureHex string `json:"log_signature_hex"`
}

func sthSigningPayload(origin string, treeSize int, rootHashHex string, issuedAtUnix int64) []byte {
	return []byte(fmt.Sprintf("rawgo.rfc9162.sth.v1\n%s\n%d\n%s\n%d\n",
		strings.TrimSpace(origin), treeSize, strings.ToLower(strings.TrimSpace(rootHashHex)), issuedAtUnix))
}

// VerifySTHSignature validates the Ed25519 checkpoint signature on a SignedTreeHead.
func VerifySTHSignature(sth SignedTreeHead) error {
	pubBytes, err := hex.DecodeString(sth.LogPublicKeyHex)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return ErrInvalidSTHSignature
	}
	sigBytes, err := hex.DecodeString(sth.LogSignatureHex)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrInvalidSTHSignature
	}
	rootBytes, err := hex.DecodeString(sth.RootHashHex)
	if err != nil || len(rootBytes) != 32 || sth.TreeSize < 0 {
		return ErrInvalidSTHSignature
	}
	payload := sthSigningPayload(sth.Origin, sth.TreeSize, sth.RootHashHex, sth.IssuedAtUnix)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), payload, sigBytes) {
		return ErrInvalidSTHSignature
	}
	return nil
}

// WitnessCosignature represents an independent regional witness attestation over a SignedTreeHead.
type WitnessCosignature struct {
	WitnessID           string `json:"witness_id"`
	Region              string `json:"region"`
	TreeSize            int    `json:"tree_size"`
	RootHashHex         string `json:"root_hash_hex"`
	ObservedAtUnix      int64  `json:"observed_at_unix"`
	WitnessPublicKeyHex string `json:"witness_public_key_hex"`
	SignatureHex        string `json:"signature_hex"`
}

func witnessSigningPayload(origin string, treeSize int, rootHashHex, witnessID, region string, observedAtUnix int64) []byte {
	return []byte(fmt.Sprintf("rawgo.rfc9162.witness.v1\n%s\n%d\n%s\n%s\n%s\n%d\n",
		strings.TrimSpace(origin),
		treeSize,
		strings.ToLower(strings.TrimSpace(rootHashHex)),
		strings.TrimSpace(witnessID),
		strings.TrimSpace(region),
		observedAtUnix,
	))
}

// SignWitnessObservation creates an Ed25519 witness cosignature after validating the STH signature.
func SignWitnessObservation(witnessID, region string, priv ed25519.PrivateKey, sth SignedTreeHead, observedAtUnix int64) (WitnessCosignature, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return WitnessCosignature{}, errors.New("merkle: invalid Ed25519 witness private key")
	}
	if err := VerifySTHSignature(sth); err != nil {
		return WitnessCosignature{}, err
	}
	if observedAtUnix <= 0 {
		observedAtUnix = time.Now().UTC().Unix()
	}
	pub := priv.Public().(ed25519.PublicKey)
	msg := witnessSigningPayload(sth.Origin, sth.TreeSize, sth.RootHashHex, witnessID, region, observedAtUnix)
	sig := ed25519.Sign(priv, msg)
	return WitnessCosignature{
		WitnessID:           strings.TrimSpace(witnessID),
		Region:              strings.TrimSpace(region),
		TreeSize:            sth.TreeSize,
		RootHashHex:         strings.ToLower(strings.TrimSpace(sth.RootHashHex)),
		ObservedAtUnix:      observedAtUnix,
		WitnessPublicKeyHex: hex.EncodeToString(pub),
		SignatureHex:        hex.EncodeToString(sig),
	}, nil
}

// VerifyWitnessObservation validates that cosig binds to sth and carries a valid Ed25519 signature.
func VerifyWitnessObservation(sth SignedTreeHead, cosig WitnessCosignature) error {
	if cosig.TreeSize != sth.TreeSize || !strings.EqualFold(cosig.RootHashHex, sth.RootHashHex) {
		return ErrInvalidWitnessCosig
	}
	pubBytes, err := hex.DecodeString(cosig.WitnessPublicKeyHex)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return ErrInvalidWitnessCosig
	}
	sigBytes, err := hex.DecodeString(cosig.SignatureHex)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrInvalidWitnessCosig
	}
	msg := witnessSigningPayload(sth.Origin, sth.TreeSize, sth.RootHashHex, cosig.WitnessID, cosig.Region, cosig.ObservedAtUnix)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
		return ErrInvalidWitnessCosig
	}
	return nil
}

// TransparencyEntry records an append-only domain event or release artifact anchored in the log.
type TransparencyEntry struct {
	LeafIndex   int    `json:"leaf_index"`
	DomainTag   string `json:"domain_tag"`
	SubjectID   string `json:"subject_id"`
	PayloadHex  string `json:"payload_hex"`
	LeafHashHex string `json:"leaf_hash_hex"`
	AppendedAt  string `json:"appended_at"`
}

// GossipCheckpointView captures the STH and witness cosignatures reported by a regional gossip peer.
type GossipCheckpointView struct {
	ObserverID   string               `json:"observer_id"`
	Region       string               `json:"region"`
	STH          SignedTreeHead       `json:"sth"`
	Cosignatures []WitnessCosignature `json:"cosignatures"`
}

// EquivocationProof provides non-repudiable cryptographic evidence of conflicting signed checkpoints.
type EquivocationProof struct {
	ConflictReason    string         `json:"conflict_reason"`
	ObserverA         string         `json:"observer_a"`
	ObserverB         string         `json:"observer_b"`
	CheckpointA       SignedTreeHead `json:"checkpoint_a"`
	CheckpointB       SignedTreeHead `json:"checkpoint_b"`
	ProofDigestSHA256 string         `json:"proof_digest_sha256"`
}

// WitnessAuditSummary reports the verification outcome for one witness/gossip peer.
type WitnessAuditSummary struct {
	WitnessID       string `json:"witness_id"`
	Region          string `json:"region"`
	ObservedSize    int    `json:"observed_size"`
	ObservedRootHex string `json:"observed_root_hex"`
	SignatureValid  bool   `json:"signature_valid"`
	PrefixConsistent bool  `json:"prefix_consistent"`
	Status          string `json:"status"`
}

// GossipSplitViewAuditReport summarizes cross-witness gossip verification and equivocation detection.
type GossipSplitViewAuditReport struct {
	AuditID                   string                `json:"audit_id"`
	LogID                     string                `json:"log_id"`
	Origin                    string                `json:"origin"`
	Verdict                   string                `json:"verdict"`
	QuorumSatisfied           bool                  `json:"quorum_satisfied"`
	RequiredWitnesses         int                   `json:"required_witnesses"`
	VerifiedWitnesses         int                   `json:"verified_witnesses"`
	MaxTreeSize               int                   `json:"max_tree_size"`
	CanonicalRootHashHex      string                `json:"canonical_root_hash_hex"`
	PairwiseConsistencyChecks int                   `json:"pairwise_consistency_checks"`
	VerifiedConsistencyProofs int                   `json:"verified_consistency_proofs"`
	WitnessSummaries          []WitnessAuditSummary `json:"witness_summaries"`
	Equivocation              *EquivocationProof    `json:"equivocation,omitempty"`
	EvaluatedAt               string                `json:"evaluated_at"`
}

type registeredWitness struct {
	ID     string
	Region string
	Pub    ed25519.PublicKey
	Priv   ed25519.PrivateKey
}

// TransparencyGossipEngine manages an RFC 9162 append-only log, regional witness keys,
// and Byzantine gossip split-view consistency auditing.
type TransparencyGossipEngine struct {
	mu         sync.RWMutex
	logID      string
	origin     string
	logPub     ed25519.PublicKey
	logPriv    ed25519.PrivateKey
	entries    []TransparencyEntry
	leafHashes [][32]byte
	witnesses  []registeredWitness
}

// NewTransparencyGossipEngine creates a standalone RFC 9162 log + 3 geo-distributed witnesses.
func NewTransparencyGossipEngine(origin string) (*TransparencyGossipEngine, error) {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		origin = "rawgo.transparency.log/v1"
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	idSum := sha256.Sum256(pub)
	eng := &TransparencyGossipEngine{
		logID:   "tlog_" + hex.EncodeToString(idSum[:6]),
		origin:  origin,
		logPub:  pub,
		logPriv: priv,
	}
	defaultRegions := []struct {
		id     string
		region string
	}{
		{id: "witness-iad-01", region: "us-east-iad"},
		{id: "witness-fra-01", region: "eu-central-fra"},
		{id: "witness-nrt-01", region: "ap-northeast-nrt"},
	}
	for _, w := range defaultRegions {
		wPub, wPriv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		eng.witnesses = append(eng.witnesses, registeredWitness{
			ID:     w.id,
			Region: w.region,
			Pub:    wPub,
			Priv:   wPriv,
		})
	}
	return eng, nil
}

// LogPublicKeyHex returns the hex-encoded Ed25519 public key of the transparency log.
func (e *TransparencyGossipEngine) LogPublicKeyHex() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return hex.EncodeToString(e.logPub)
}

// TreeSize returns the current number of leaves in the transparency log.
func (e *TransparencyGossipEngine) TreeSize() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.leafHashes)
}

// Entries returns a snapshot copy of all anchored transparency entries.
func (e *TransparencyGossipEngine) Entries() []TransparencyEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]TransparencyEntry, len(e.entries))
	copy(out, e.entries)
	return out
}

func (e *TransparencyGossipEngine) signSTHLocked(treeSize int, root [32]byte, issuedAt int64) SignedTreeHead {
	rootHex := hex.EncodeToString(root[:])
	if issuedAt <= 0 {
		issuedAt = time.Now().UTC().Unix()
	}
	msg := sthSigningPayload(e.origin, treeSize, rootHex, issuedAt)
	sig := ed25519.Sign(e.logPriv, msg)
	return SignedTreeHead{
		LogID:           e.logID,
		Origin:          e.origin,
		TreeSize:        treeSize,
		RootHashHex:     rootHex,
		IssuedAtUnix:    issuedAt,
		LogPublicKeyHex: hex.EncodeToString(e.logPub),
		LogSignatureHex: hex.EncodeToString(sig),
	}
}

// CurrentCheckpoint signs and returns the SignedTreeHead for the current log state.
func (e *TransparencyGossipEngine) CurrentCheckpoint() SignedTreeHead {
	e.mu.RLock()
	defer e.mu.RUnlock()
	root := mthFromLeafHashes(e.leafHashes)
	return e.signSTHLocked(len(e.leafHashes), root, time.Now().UTC().Unix())
}

// CheckpointAtSize signs and returns the historical prefix SignedTreeHead at size (0 <= size <= TreeSize).
func (e *TransparencyGossipEngine) CheckpointAtSize(size int) (SignedTreeHead, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if size < 0 || size > len(e.leafHashes) {
		return SignedTreeHead{}, ErrInvalidMerkleRange
	}
	root := mthFromLeafHashes(e.leafHashes[:size])
	return e.signSTHLocked(size, root, time.Now().UTC().Unix()), nil
}

// AppendRecord appends a domain-tagged payload leaf and issues an updated SignedTreeHead + witness cosignatures.
func (e *TransparencyGossipEngine) AppendRecord(domainTag, subjectID string, payload []byte) (TransparencyEntry, SignedTreeHead, []WitnessCosignature, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	domainTag = strings.TrimSpace(domainTag)
	if domainTag == "" {
		domainTag = "release.attestation"
	}
	subjectID = strings.TrimSpace(subjectID)
	if subjectID == "" {
		subjectID = fmt.Sprintf("entry_%d", len(e.entries)+1)
	}
	canonicalLeaf := []byte(fmt.Sprintf("%s|%s|%x", domainTag, subjectID, sha256.Sum256(payload)))
	lh := LeafHash(canonicalLeaf)
	idx := len(e.leafHashes)
	now := time.Now().UTC()
	entry := TransparencyEntry{
		LeafIndex:   idx,
		DomainTag:   domainTag,
		SubjectID:   subjectID,
		PayloadHex:  hex.EncodeToString(payload),
		LeafHashHex: hex.EncodeToString(lh[:]),
		AppendedAt:  now.Format(time.RFC3339),
	}
	e.leafHashes = append(e.leafHashes, lh)
	e.entries = append(e.entries, entry)

	root := mthFromLeafHashes(e.leafHashes)
	sth := e.signSTHLocked(len(e.leafHashes), root, now.Unix())

	cosigs := make([]WitnessCosignature, 0, len(e.witnesses))
	for _, w := range e.witnesses {
		cs, err := SignWitnessObservation(w.ID, w.Region, w.Priv, sth, now.Unix())
		if err != nil {
			return TransparencyEntry{}, SignedTreeHead{}, nil, err
		}
		cosigs = append(cosigs, cs)
	}
	return entry, sth, cosigs, nil
}

// ProveInclusion builds an RFC 9162 inclusion proof for leafIndex at treeSize.
func (e *TransparencyGossipEngine) ProveInclusion(leafIndex, treeSize int) (InclusionProof, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if treeSize <= 0 || treeSize > len(e.leafHashes) || leafIndex < 0 || leafIndex >= treeSize {
		return InclusionProof{}, ErrInvalidMerkleRange
	}
	sub := e.leafHashes[:treeSize]
	root := mthFromLeafHashes(sub)
	path := inclusionAuditPath(leafIndex, sub)
	pathHex := make([]string, len(path))
	for i, p := range path {
		pathHex[i] = hex.EncodeToString(p[:])
	}
	return InclusionProof{
		LeafIndex:    leafIndex,
		TreeSize:     treeSize,
		LeafHashHex:  hex.EncodeToString(sub[leafIndex][:]),
		RootHashHex:  hex.EncodeToString(root[:]),
		AuditPathHex: pathHex,
	}, nil
}

// ProveConsistency builds an RFC 9162 consistency proof between firstSize and secondSize.
func (e *TransparencyGossipEngine) ProveConsistency(firstSize, secondSize int) (ConsistencyProof, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if firstSize < 0 || secondSize < 0 || firstSize > secondSize || secondSize > len(e.leafHashes) {
		return ConsistencyProof{}, ErrInvalidMerkleRange
	}
	firstRoot := mthFromLeafHashes(e.leafHashes[:firstSize])
	secondRoot := mthFromLeafHashes(e.leafHashes[:secondSize])
	var nodes [][32]byte
	if firstSize > 0 && firstSize < secondSize {
		nodes = consistencySubproof(firstSize, e.leafHashes[:secondSize], true)
	}
	nodeHex := make([]string, len(nodes))
	for i, n := range nodes {
		nodeHex[i] = hex.EncodeToString(n[:])
	}
	return ConsistencyProof{
		FirstSize:        firstSize,
		SecondSize:       secondSize,
		FirstRootHex:     hex.EncodeToString(firstRoot[:]),
		SecondRootHex:    hex.EncodeToString(secondRoot[:]),
		ConsistencyNodes: nodeHex,
	}, nil
}

// BuildRegionalGossipViews synthesizes realistic gossip checkpoint views across registered regional
// witnesses (including lagging prefix checkpoints that must still pass RFC 9162 prefix consistency).
// If injectSplitView is true, one witness receives a cryptographically signed shadow-fork checkpoint
// at an existing tree size with an altered leaf, triggering non-repudiable equivocation detection
// without mutating the canonical append-only log.
func (e *TransparencyGossipEngine) BuildRegionalGossipViews(injectSplitView bool, extraCosigs []WitnessCosignature) ([]GossipCheckpointView, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	n := len(e.leafHashes)
	now := time.Now().UTC().Unix()
	views := make([]GossipCheckpointView, 0, len(e.witnesses)+len(extraCosigs))

	for idx, w := range e.witnesses {
		obsSize := n
		// Allow second witness to represent a slightly lagging checkpoint (prefix consistency test) when n >= 2.
		if idx == 1 && n >= 2 && !injectSplitView {
			obsSize = n - 1
		}
		var sth SignedTreeHead
		if injectSplitView && idx == len(e.witnesses)-1 && n >= 1 {
			// Construct shadow fork with divergent leaf at position n-1 signed by logPriv (simulating compromised log split-view).
			forkLeaves := make([][32]byte, n)
			copy(forkLeaves, e.leafHashes)
			forkLeaves[n-1] = LeafHash([]byte(fmt.Sprintf("byzantine-shadow-fork|%d|%d", n, now)))
			forkRoot := mthFromLeafHashes(forkLeaves)
			sth = e.signSTHLocked(n, forkRoot, now)
		} else {
			obsRoot := mthFromLeafHashes(e.leafHashes[:obsSize])
			sth = e.signSTHLocked(obsSize, obsRoot, now)
		}
		cs, err := SignWitnessObservation(w.ID, w.Region, w.Priv, sth, now)
		if err != nil {
			return nil, err
		}
		views = append(views, GossipCheckpointView{
			ObserverID:   w.ID,
			Region:       w.Region,
			STH:          sth,
			Cosignatures: []WitnessCosignature{cs},
		})
	}

	// Include any external host-agent witness cosignatures bound to current canonical STH.
	if len(extraCosigs) > 0 {
		canonRoot := mthFromLeafHashes(e.leafHashes)
		canonSTH := e.signSTHLocked(n, canonRoot, now)
		for _, ec := range extraCosigs {
			if ec.TreeSize == canonSTH.TreeSize && strings.EqualFold(ec.RootHashHex, canonSTH.RootHashHex) {
				views = append(views, GossipCheckpointView{
					ObserverID:   ec.WitnessID,
					Region:       ec.Region,
					STH:          canonSTH,
					Cosignatures: []WitnessCosignature{ec},
				})
			}
		}
	}
	return views, nil
}

func buildEquivocationProof(reason string, a, b GossipCheckpointView) *EquivocationProof {
	raw := fmt.Sprintf("%s|%s|%d|%s|%s|%s|%d|%s|%s",
		reason,
		a.ObserverID, a.STH.TreeSize, a.STH.RootHashHex, a.STH.LogSignatureHex,
		b.ObserverID, b.STH.TreeSize, b.STH.RootHashHex, b.STH.LogSignatureHex,
	)
	sum := sha256.Sum256([]byte(raw))
	return &EquivocationProof{
		ConflictReason:    reason,
		ObserverA:         a.ObserverID,
		ObserverB:         b.ObserverID,
		CheckpointA:       a.STH,
		CheckpointB:       b.STH,
		ProofDigestSHA256: hex.EncodeToString(sum[:]),
	}
}

// AuditWitnessGossip cross-verifies regional witness checkpoint views for Ed25519 authenticity,
// witness quorum, and pairwise RFC 9162 append-only prefix consistency.
func (e *TransparencyGossipEngine) AuditWitnessGossip(views []GossipCheckpointView, minWitnessQuorum int) (GossipSplitViewAuditReport, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if minWitnessQuorum <= 0 {
		minWitnessQuorum = 2
	}
	now := time.Now().UTC()
	idSeed := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", e.logID, len(views), now.UnixNano())))
	report := GossipSplitViewAuditReport{
		AuditID:           "tga_" + hex.EncodeToString(idSeed[:6]),
		LogID:             e.logID,
		Origin:            e.origin,
		RequiredWitnesses: minWitnessQuorum,
		EvaluatedAt:       now.Format(time.RFC3339),
	}
	if len(views) == 0 {
		report.Verdict = "DEGRADED_WITNESS_QUORUM"
		return report, nil
	}

	expectedPubHex := hex.EncodeToString(e.logPub)
	validViews := make([]GossipCheckpointView, 0, len(views))
	uniqueWitnesses := make(map[string]struct{}, len(views))
	summaries := make([]WitnessAuditSummary, 0, len(views))

	for _, v := range views {
		summary := WitnessAuditSummary{
			WitnessID:       v.ObserverID,
			Region:          v.Region,
			ObservedSize:    v.STH.TreeSize,
			ObservedRootHex: v.STH.RootHashHex,
		}
		if !strings.EqualFold(v.STH.LogPublicKeyHex, expectedPubHex) || VerifySTHSignature(v.STH) != nil {
			summary.Status = "INVALID_STH_SIGNATURE"
			summaries = append(summaries, summary)
			continue
		}
		cosigOK := len(v.Cosignatures) > 0
		for _, cs := range v.Cosignatures {
			if VerifyWitnessObservation(v.STH, cs) != nil {
				cosigOK = false
				break
			}
		}
		if !cosigOK {
			summary.Status = "INVALID_WITNESS_COSIG"
			summaries = append(summaries, summary)
			continue
		}
		summary.SignatureValid = true
		summary.PrefixConsistent = true
		summary.Status = "VERIFIED_CONSISTENT"
		summaries = append(summaries, summary)
		validViews = append(validViews, v)
		uniqueWitnesses[v.ObserverID] = struct{}{}
		if v.STH.TreeSize > report.MaxTreeSize {
			report.MaxTreeSize = v.STH.TreeSize
			report.CanonicalRootHashHex = v.STH.RootHashHex
		}
	}
	report.VerifiedWitnesses = len(uniqueWitnesses)

	// Sort validViews by TreeSize ascending for deterministic pairwise RFC 9162 prefix checks.
	sorted := make([]GossipCheckpointView, len(validViews))
	copy(sorted, validViews)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].STH.TreeSize == sorted[j].STH.TreeSize {
			return sorted[i].ObserverID < sorted[j].ObserverID
		}
		return sorted[i].STH.TreeSize < sorted[j].STH.TreeSize
	})

	var equiv *EquivocationProof
	inconsistentObservers := make(map[string]struct{})

	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			a := sorted[i]
			b := sorted[j]
			report.PairwiseConsistencyChecks++

			if a.STH.TreeSize == b.STH.TreeSize {
				if !strings.EqualFold(a.STH.RootHashHex, b.STH.RootHashHex) {
					if equiv == nil {
						equiv = buildEquivocationProof("EQUAL_SIZE_DIVERGENT_ROOT", a, b)
					}
					inconsistentObservers[a.ObserverID] = struct{}{}
					inconsistentObservers[b.ObserverID] = struct{}{}
				} else {
					report.VerifiedConsistencyProofs++
				}
				continue
			}

			// Verify that checkpoint A is a cryptographic RFC 9162 prefix of checkpoint B against our log tree.
			if b.STH.TreeSize > len(e.leafHashes) {
				if equiv == nil {
					equiv = buildEquivocationProof("UNANCHORED_FUTURE_TREE_HEAD", a, b)
				}
				inconsistentObservers[b.ObserverID] = struct{}{}
				continue
			}
			var nodes [][32]byte
			if a.STH.TreeSize > 0 && a.STH.TreeSize < b.STH.TreeSize {
				nodes = consistencySubproof(a.STH.TreeSize, e.leafHashes[:b.STH.TreeSize], true)
			}
			nodeHex := make([]string, len(nodes))
			for k, n := range nodes {
				nodeHex[k] = hex.EncodeToString(n[:])
			}
			cp := ConsistencyProof{
				FirstSize:        a.STH.TreeSize,
				SecondSize:       b.STH.TreeSize,
				FirstRootHex:     a.STH.RootHashHex,
				SecondRootHex:    b.STH.RootHashHex,
				ConsistencyNodes: nodeHex,
			}
			if !VerifyConsistency(cp) {
				if equiv == nil {
					equiv = buildEquivocationProof("INVALID_PREFIX_CONSISTENCY_PROOF", a, b)
				}
				inconsistentObservers[a.ObserverID] = struct{}{}
				inconsistentObservers[b.ObserverID] = struct{}{}
			} else {
				report.VerifiedConsistencyProofs++
			}
		}
	}

	for idx := range summaries {
		if _, bad := inconsistentObservers[summaries[idx].WitnessID]; bad {
			summaries[idx].PrefixConsistent = false
			summaries[idx].Status = "EQUIVOCATION_CONFLICT"
		}
	}
	report.WitnessSummaries = summaries

	if equiv != nil {
		report.Equivocation = equiv
		report.Verdict = "SPLIT_VIEW_EQUIVOCATION"
		report.QuorumSatisfied = false
		return report, ErrSplitViewEquivocation
	}

	if report.VerifiedWitnesses >= minWitnessQuorum {
		report.QuorumSatisfied = true
		report.Verdict = "CONSISTENT_QUORUM"
		if report.MaxTreeSize <= len(e.leafHashes) {
			canon := mthFromLeafHashes(e.leafHashes[:report.MaxTreeSize])
			report.CanonicalRootHashHex = hex.EncodeToString(canon[:])
		}
	} else {
		report.QuorumSatisfied = false
		report.Verdict = "DEGRADED_WITNESS_QUORUM"
	}
	return report, nil
}
