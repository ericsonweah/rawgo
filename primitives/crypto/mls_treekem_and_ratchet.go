package crypto

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"sync"
)

// Sentinel errors for RFC 9420 MLS TreeKEM and Signal Double Ratchet protocols.
var (
	ErrMLSInvalidCipherSuite  = errors.New("crypto/mls: unsupported MLS cipher suite")
	ErrMLSInvalidKeyPackage   = errors.New("crypto/mls: invalid or untrusted MLS KeyPackage signature")
	ErrMLSInvalidCommit       = errors.New("crypto/mls: invalid or out-of-epoch MLS Commit")
	ErrMLSConfirmationFailed  = errors.New("crypto/mls: MLS epoch confirmation tag verification failed")
	ErrMLSMemberRemoved       = errors.New("crypto/mls: member has been removed from the MLS group")
	ErrMLSInvalidLeaf         = errors.New("crypto/mls: invalid or blank MLS leaf index")
	ErrMLSDecryptionFailed    = errors.New("crypto/mls: failed to decrypt TreeKEM path secret or application message")

	ErrDoubleRatchetNotReady        = errors.New("crypto/ratchet: responder cannot send before receiving initial DH ratchet message")
	ErrDoubleRatchetMaxSkipExceeded = errors.New("crypto/ratchet: skipped message count exceeds MaxSkip bound")
	ErrDoubleRatchetInvalidHeader   = errors.New("crypto/ratchet: invalid Double Ratchet message header")
	ErrDoubleRatchetReplayOrAuth    = errors.New("crypto/ratchet: message authentication failed or replayed message rejected")
)

// =============================================================================
// 1. RFC 9420-Style Messaging Layer Security (MLS) TreeKEM Group Key Agreement
// =============================================================================

// MLSCipherSuite identifies the KEM curve, AEAD, hash, and signature scheme of an MLS group.
type MLSCipherSuite uint16

const (
	// MLSSuiteX25519AES256GCM uses X25519 ECDH, AES-256-GCM, HKDF-SHA256, and Ed25519 credentials.
	MLSSuiteX25519AES256GCM MLSCipherSuite = 0x0003
	// MLSSuiteP256AES256GCM uses NIST P-256 ECDH, AES-256-GCM, HKDF-SHA256, and Ed25519 credentials.
	MLSSuiteP256AES256GCM MLSCipherSuite = 0x0004
)

func (s MLSCipherSuite) ecdhCurve() (ecdh.Curve, error) {
	switch s {
	case MLSSuiteX25519AES256GCM:
		return ecdh.X25519(), nil
	case MLSSuiteP256AES256GCM:
		return ecdh.P256(), nil
	default:
		return nil, ErrMLSInvalidCipherSuite
	}
}

// mlsExpandLabel implements RFC 9420 Section 8 ExpandWithLabel over HKDF-SHA256.
func mlsExpandLabel(secret []byte, label string, context []byte, length int) ([32]byte, error) {
	var out [32]byte
	if length <= 0 || length > 32 {
		return out, fmt.Errorf("crypto/mls: unsupported label expand length %d", length)
	}
	fullLabel := "MLS 1.0 " + label
	info := make([]byte, 0, 2+1+len(fullLabel)+4+len(context))
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(length))
	info = append(info, lenBuf[:]...)
	info = append(info, byte(len(fullLabel)))
	info = append(info, []byte(fullLabel)...)
	var ctxLen [4]byte
	binary.BigEndian.PutUint32(ctxLen[:], uint32(len(context)))
	info = append(info, ctxLen[:]...)
	info = append(info, context...)

	expanded, err := HKDFExpand(secret, info, length)
	if err != nil {
		return out, err
	}
	copy(out[:], expanded)
	return out, nil
}

// deriveMLSNodeKeyPair deterministically derives an ECDH keypair from a 32-byte TreeKEM node/leaf secret.
func deriveMLSNodeKeyPair(suite MLSCipherSuite, nodeSecret [32]byte) (*ecdh.PrivateKey, error) {
	curve, err := suite.ecdhCurve()
	if err != nil {
		return nil, err
	}
	prk := HKDFExtract([]byte("rawgo-mls-dkp-salt-v1"), nodeSecret[:])
	for counter := 0; counter < 256; counter++ {
		cand, err := mlsExpandLabel(prk, "node dkp", []byte{byte(counter)}, 32)
		if err != nil {
			return nil, err
		}
		priv, err := curve.NewPrivateKey(cand[:])
		clear(cand[:])
		if err == nil {
			return priv, nil
		}
	}
	return nil, errors.New("crypto/mls: failed to derive ECDH node keypair")
}

// MLSHPKECiphertext encapsulates an ephemeral ECDH KEM output and AES-256-GCM ciphertext.
type MLSHPKECiphertext struct {
	EphemeralPub []byte
	Ciphertext   []byte
}

func mlsHPKESeal(suite MLSCipherSuite, recipientPubBytes, aad, plaintext []byte) (MLSHPKECiphertext, error) {
	curve, err := suite.ecdhCurve()
	if err != nil {
		return MLSHPKECiphertext{}, err
	}
	recipientPub, err := curve.NewPublicKey(recipientPubBytes)
	if err != nil {
		return MLSHPKECiphertext{}, err
	}
	ephPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return MLSHPKECiphertext{}, err
	}
	shared, err := ephPriv.ECDH(recipientPub)
	if err != nil {
		return MLSHPKECiphertext{}, err
	}
	defer clear(shared)

	ephPubBytes := ephPriv.PublicKey().Bytes()
	kemContext := make([]byte, 0, len(ephPubBytes)+len(recipientPubBytes))
	kemContext = append(kemContext, ephPubBytes...)
	kemContext = append(kemContext, recipientPubBytes...)

	prk := HKDFExtract([]byte("rawgo-mls-hpke-kem-v1"), shared)
	keyMat, err := HKDFExpand(prk, append([]byte("rawgo-mls-hpke-aead:"), kemContext...), 32+12)
	if err != nil {
		return MLSHPKECiphertext{}, err
	}
	defer clear(keyMat)

	aead, err := NewAES256GCM(keyMat[:32])
	if err != nil {
		return MLSHPKECiphertext{}, err
	}
	ct := aead.Seal(nil, keyMat[32:44], plaintext, aad)
	return MLSHPKECiphertext{
		EphemeralPub: ephPubBytes,
		Ciphertext:   ct,
	}, nil
}

func mlsHPKEOpen(suite MLSCipherSuite, recipientPriv *ecdh.PrivateKey, ct MLSHPKECiphertext, aad []byte) ([]byte, error) {
	if recipientPriv == nil {
		return nil, ErrMLSDecryptionFailed
	}
	curve, err := suite.ecdhCurve()
	if err != nil {
		return nil, err
	}
	ephPub, err := curve.NewPublicKey(ct.EphemeralPub)
	if err != nil {
		return nil, ErrMLSDecryptionFailed
	}
	shared, err := recipientPriv.ECDH(ephPub)
	if err != nil {
		return nil, ErrMLSDecryptionFailed
	}
	defer clear(shared)

	recipientPubBytes := recipientPriv.PublicKey().Bytes()
	kemContext := make([]byte, 0, len(ct.EphemeralPub)+len(recipientPubBytes))
	kemContext = append(kemContext, ct.EphemeralPub...)
	kemContext = append(kemContext, recipientPubBytes...)

	prk := HKDFExtract([]byte("rawgo-mls-hpke-kem-v1"), shared)
	keyMat, err := HKDFExpand(prk, append([]byte("rawgo-mls-hpke-aead:"), kemContext...), 32+12)
	if err != nil {
		return nil, err
	}
	defer clear(keyMat)

	aead, err := NewAES256GCM(keyMat[:32])
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, keyMat[32:44], ct.Ciphertext, aad)
	if err != nil {
		return nil, ErrMLSDecryptionFailed
	}
	return plain, nil
}

// MLSKeyPackage represents a member's signed pre-published join package (RFC 9420 Section 10).
type MLSKeyPackage struct {
	Suite      MLSCipherSuite
	Identity   string
	SigningPub ed25519.PublicKey
	LeafPub    []byte // Initial TreeKEM leaf ECDH public key
	InitPub    []byte // One-time HPKE init ECDH public key for Welcome decryption
	Signature  []byte // Ed25519 signature over (Suite || Identity || LeafPub || InitPub)
}

// MLSKeyPackageBundle holds a member's public MLSKeyPackage plus private keys needed to create or join a group.
type MLSKeyPackageBundle struct {
	Public      MLSKeyPackage
	SigningPriv ed25519.PrivateKey
	LeafSecret  [32]byte
	LeafPriv    *ecdh.PrivateKey
	InitPriv    *ecdh.PrivateKey
}

func keyPackageSignInput(suite MLSCipherSuite, identity string, leafPub, initPub []byte) []byte {
	h := sha256.New()
	h.Write([]byte("rawgo-mls-keypkg-v1:"))
	var sb [2]byte
	binary.BigEndian.PutUint16(sb[:], uint16(suite))
	h.Write(sb[:])
	var idLen [4]byte
	binary.BigEndian.PutUint32(idLen[:], uint32(len(identity)))
	h.Write(idLen[:])
	h.Write([]byte(identity))
	binary.BigEndian.PutUint32(idLen[:], uint32(len(leafPub)))
	h.Write(idLen[:])
	h.Write(leafPub)
	binary.BigEndian.PutUint32(idLen[:], uint32(len(initPub)))
	h.Write(idLen[:])
	h.Write(initPub)
	return h.Sum(nil)
}

// GenerateMLSKeyPackage creates a signed MLSKeyPackageBundle for identity and suite.
func GenerateMLSKeyPackage(identity string, suite MLSCipherSuite) (*MLSKeyPackageBundle, error) {
	curve, err := suite.ecdhCurve()
	if err != nil {
		return nil, err
	}
	if identity == "" {
		return nil, fmt.Errorf("%w: empty credential identity", ErrMLSInvalidKeyPackage)
	}
	sigPub, sigPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var leafSecret [32]byte
	if _, err := io.ReadFull(rand.Reader, leafSecret[:]); err != nil {
		return nil, err
	}
	leafPriv, err := deriveMLSNodeKeyPair(suite, leafSecret)
	if err != nil {
		return nil, err
	}
	initPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	leafPub := leafPriv.PublicKey().Bytes()
	initPub := initPriv.PublicKey().Bytes()
	sig := ed25519.Sign(sigPriv, keyPackageSignInput(suite, identity, leafPub, initPub))

	return &MLSKeyPackageBundle{
		Public: MLSKeyPackage{
			Suite:      suite,
			Identity:   identity,
			SigningPub: sigPub,
			LeafPub:    leafPub,
			InitPub:    initPub,
			Signature:  sig,
		},
		SigningPriv: sigPriv,
		LeafSecret:  leafSecret,
		LeafPriv:    leafPriv,
		InitPriv:    initPriv,
	}, nil
}

// VerifyMLSKeyPackage validates curve membership and the Ed25519 credential signature of kp.
func VerifyMLSKeyPackage(kp *MLSKeyPackage) error {
	if kp == nil || kp.Identity == "" || len(kp.SigningPub) != ed25519.PublicKeySize || len(kp.Signature) != ed25519.SignatureSize {
		return ErrMLSInvalidKeyPackage
	}
	curve, err := kp.Suite.ecdhCurve()
	if err != nil {
		return err
	}
	if _, err := curve.NewPublicKey(kp.LeafPub); err != nil {
		return fmt.Errorf("%w: invalid LeafPub: %v", ErrMLSInvalidKeyPackage, err)
	}
	if _, err := curve.NewPublicKey(kp.InitPub); err != nil {
		return fmt.Errorf("%w: invalid InitPub: %v", ErrMLSInvalidKeyPackage, err)
	}
	toVerify := keyPackageSignInput(kp.Suite, kp.Identity, kp.LeafPub, kp.InitPub)
	if !ed25519.Verify(kp.SigningPub, toVerify, kp.Signature) {
		return ErrMLSInvalidKeyPackage
	}
	return nil
}

// TreeKEMNode represents either an even-indexed LeafNode or an odd-indexed ParentNode
// in an RFC 9420 Appendix C left-balanced array-represented binary ratchet tree.
type TreeKEMNode struct {
	Blank          bool
	PublicKey      []byte            // ECDH public key (leaf or parent)
	Identity       string            // Leaf only
	SigningPub     ed25519.PublicKey // Leaf only
	LeafSignature  []byte            // Leaf only (Ed25519 signature binding leaf index + credential + PublicKey)
	UnmergedLeaves []uint32          // Parent only
}

func (n TreeKEMNode) clone() TreeKEMNode {
	return TreeKEMNode{
		Blank:          n.Blank,
		PublicKey:      append([]byte(nil), n.PublicKey...),
		Identity:       n.Identity,
		SigningPub:     append(ed25519.PublicKey(nil), n.SigningPub...),
		LeafSignature:  append([]byte(nil), n.LeafSignature...),
		UnmergedLeaves: append([]uint32(nil), n.UnmergedLeaves...),
	}
}

func signLeafNode(sigPriv ed25519.PrivateKey, suite MLSCipherSuite, leafIdx uint32, identity string, sigPub ed25519.PublicKey, ecdhPub []byte) []byte {
	msg := leafSignInput(suite, leafIdx, identity, sigPub, ecdhPub)
	return ed25519.Sign(sigPriv, msg)
}

func leafSignInput(suite MLSCipherSuite, leafIdx uint32, identity string, sigPub ed25519.PublicKey, ecdhPub []byte) []byte {
	h := sha256.New()
	h.Write([]byte("rawgo-mls-leaf-v1:"))
	var buf [6]byte
	binary.BigEndian.PutUint16(buf[0:2], uint16(suite))
	binary.BigEndian.PutUint32(buf[2:6], leafIdx)
	h.Write(buf[:])
	h.Write([]byte(identity))
	h.Write([]byte{0})
	h.Write(sigPub)
	h.Write(ecdhPub)
	return h.Sum(nil)
}

// TreeKEMRatchetTree implements an RFC 9420 Appendix C left-balanced array-represented
// binary ratchet tree over LeafCap leaves (2*LeafCap - 1 total node slots).
type TreeKEMRatchetTree struct {
	Suite   MLSCipherSuite
	LeafCap int
	Nodes   []TreeKEMNode
}

// NewTreeKEMRatchetTree initializes a blank ratchet tree with capacity for at least initialLeaves.
func NewTreeKEMRatchetTree(suite MLSCipherSuite, initialLeaves int) (*TreeKEMRatchetTree, error) {
	if _, err := suite.ecdhCurve(); err != nil {
		return nil, err
	}
	capPow2 := 1
	for capPow2 < initialLeaves {
		capPow2 <<= 1
	}
	nodes := make([]TreeKEMNode, 2*capPow2-1)
	for i := range nodes {
		nodes[i].Blank = true
	}
	return &TreeKEMRatchetTree{
		Suite:   suite,
		LeafCap: capPow2,
		Nodes:   nodes,
	}, nil
}

// Clone returns a deep copy of the ratchet tree.
func (t *TreeKEMRatchetTree) Clone() *TreeKEMRatchetTree {
	if t == nil {
		return nil
	}
	cp := &TreeKEMRatchetTree{
		Suite:   t.Suite,
		LeafCap: t.LeafCap,
		Nodes:   make([]TreeKEMNode, len(t.Nodes)),
	}
	for i := range t.Nodes {
		cp.Nodes[i] = t.Nodes[i].clone()
	}
	return cp
}

func mlsNodeLevel(x int) uint {
	return uint(bits.TrailingZeros(^uint(x)))
}

func mlsLeftChild(x int) int {
	k := mlsNodeLevel(x)
	return x - (1 << (k - 1))
}

func mlsRightChild(x int) int {
	k := mlsNodeLevel(x)
	return x + (1 << (k - 1))
}

func mlsParentNode(x, leafCap int) int {
	if x == leafCap-1 {
		return x
	}
	k := mlsNodeLevel(x)
	b := (x >> (k + 1)) & 1
	if b == 0 {
		return x + (1 << k)
	}
	return x - (1 << k)
}

func mlsSiblingNode(x, leafCap int) int {
	p := mlsParentNode(x, leafCap)
	if x < p {
		return mlsRightChild(p)
	}
	return mlsLeftChild(p)
}

func mlsLeafInSubtree(leafIdx uint32, subtreeRoot int) bool {
	target := int(2 * leafIdx)
	k := mlsNodeLevel(subtreeRoot)
	span := (1 << k) - 1
	return target >= subtreeRoot-span && target <= subtreeRoot+span
}

// RootNodeIndex returns the node index of the tree root (LeafCap - 1).
func (t *TreeKEMRatchetTree) RootNodeIndex() int {
	return t.LeafCap - 1
}

// ActiveMemberCount returns the number of non-blank leaf nodes in the tree.
func (t *TreeKEMRatchetTree) ActiveMemberCount() int {
	count := 0
	for i := 0; i < t.LeafCap; i++ {
		if !t.Nodes[2*i].Blank {
			count++
		}
	}
	return count
}

// DirectPath returns the ancestor parent node indices from 2*leafIdx's parent up to the root.
func (t *TreeKEMRatchetTree) DirectPath(leafIdx uint32) []int {
	if int(leafIdx) >= t.LeafCap || t.LeafCap <= 1 {
		return nil
	}
	root := t.RootNodeIndex()
	var path []int
	cur := int(2 * leafIdx)
	for cur != root {
		cur = mlsParentNode(cur, t.LeafCap)
		path = append(path, cur)
	}
	return path
}

// Copath returns the sibling node indices corresponding to each step along DirectPath(leafIdx).
func (t *TreeKEMRatchetTree) Copath(leafIdx uint32) []int {
	if int(leafIdx) >= t.LeafCap || t.LeafCap <= 1 {
		return nil
	}
	root := t.RootNodeIndex()
	var copath []int
	cur := int(2 * leafIdx)
	for cur != root {
		copath = append(copath, mlsSiblingNode(cur, t.LeafCap))
		cur = mlsParentNode(cur, t.LeafCap)
	}
	return copath
}

// Resolution computes the RFC 9420 Section 7.4 minimal set of non-blank node indices
// covering all active leaves in nodeIdx's subtree (including unmerged leaves).
func (t *TreeKEMRatchetTree) Resolution(nodeIdx int) []int {
	if nodeIdx < 0 || nodeIdx >= len(t.Nodes) {
		return nil
	}
	n := t.Nodes[nodeIdx]
	if n.Blank {
		if nodeIdx%2 == 0 {
			return nil
		}
		leftRes := t.Resolution(mlsLeftChild(nodeIdx))
		rightRes := t.Resolution(mlsRightChild(nodeIdx))
		return append(leftRes, rightRes...)
	}
	out := make([]int, 0, 1+len(n.UnmergedLeaves))
	out = append(out, nodeIdx)
	for _, u := range n.UnmergedLeaves {
		leafNode := int(2 * u)
		if leafNode < len(t.Nodes) && !t.Nodes[leafNode].Blank {
			out = append(out, leafNode)
		}
	}
	return out
}

// ComputeTreeHash computes the canonical RFC 9420 Section 7.8 Merkle tree hash of the ratchet tree.
func (t *TreeKEMRatchetTree) ComputeTreeHash() [32]byte {
	if t == nil || len(t.Nodes) == 0 {
		return [32]byte{}
	}
	return t.hashSubtree(t.RootNodeIndex())
}

func (t *TreeKEMRatchetTree) hashSubtree(nodeIdx int) [32]byte {
	h := sha256.New()
	n := t.Nodes[nodeIdx]
	if nodeIdx%2 == 0 {
		// Leaf node hash
		h.Write([]byte{0x01})
		var idxBuf [4]byte
		binary.BigEndian.PutUint32(idxBuf[:], uint32(nodeIdx/2))
		h.Write(idxBuf[:])
		if n.Blank {
			h.Write([]byte{0x00})
		} else {
			h.Write([]byte{0x01})
			h.Write(n.PublicKey)
			h.Write([]byte(n.Identity))
			h.Write([]byte{0x00})
			h.Write(n.SigningPub)
			h.Write(n.LeafSignature)
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		return sum
	}

	// Parent node hash
	leftHash := t.hashSubtree(mlsLeftChild(nodeIdx))
	rightHash := t.hashSubtree(mlsRightChild(nodeIdx))
	h.Write([]byte{0x02})
	if n.Blank {
		h.Write([]byte{0x00})
	} else {
		h.Write([]byte{0x01})
		h.Write(n.PublicKey)
		var uBuf [4]byte
		binary.BigEndian.PutUint32(uBuf[:], uint32(len(n.UnmergedLeaves)))
		h.Write(uBuf[:])
		for _, u := range n.UnmergedLeaves {
			binary.BigEndian.PutUint32(uBuf[:], u)
			h.Write(uBuf[:])
		}
	}
	h.Write(leftHash[:])
	h.Write(rightHash[:])
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func (t *TreeKEMRatchetTree) insertNewcomerLeaf(kp MLSKeyPackage) uint32 {
	// Find leftmost blank leaf or double LeafCap.
	chosenLeaf := -1
	for i := 0; i < t.LeafCap; i++ {
		if t.Nodes[2*i].Blank {
			chosenLeaf = i
			break
		}
	}
	if chosenLeaf < 0 {
		chosenLeaf = t.LeafCap
		newCap := t.LeafCap * 2
		expanded := make([]TreeKEMNode, 2*newCap-1)
		copy(expanded, t.Nodes)
		for idx := len(t.Nodes); idx < len(expanded); idx++ {
			expanded[idx].Blank = true
		}
		t.LeafCap = newCap
		t.Nodes = expanded
	}

	leafIdx := uint32(chosenLeaf)
	t.Nodes[2*chosenLeaf] = TreeKEMNode{
		Blank:         false,
		PublicKey:     append([]byte(nil), kp.LeafPub...),
		Identity:      kp.Identity,
		SigningPub:    append(ed25519.PublicKey(nil), kp.SigningPub...),
		LeafSignature: append([]byte(nil), kp.Signature...),
	}

	// Mark leafIdx as unmerged on all currently non-blank ancestors.
	for _, p := range t.DirectPath(leafIdx) {
		if !t.Nodes[p].Blank {
			t.Nodes[p].UnmergedLeaves = append(t.Nodes[p].UnmergedLeaves, leafIdx)
		}
	}
	return leafIdx
}

func (t *TreeKEMRatchetTree) blankLeafAndDirectPath(leafIdx uint32) {
	if int(leafIdx) >= t.LeafCap {
		return
	}
	t.Nodes[2*int(leafIdx)] = TreeKEMNode{Blank: true}
	for _, p := range t.DirectPath(leafIdx) {
		t.Nodes[p] = TreeKEMNode{Blank: true}
	}
	// Remove leafIdx from any remaining UnmergedLeaves lists.
	for idx := range t.Nodes {
		if len(t.Nodes[idx].UnmergedLeaves) == 0 {
			continue
		}
		filtered := t.Nodes[idx].UnmergedLeaves[:0]
		for _, u := range t.Nodes[idx].UnmergedLeaves {
			if u != leafIdx {
				filtered = append(filtered, u)
			}
		}
		t.Nodes[idx].UnmergedLeaves = filtered
	}
}

// MLSEpochSecrets contains the RFC 9420 Section 8 epoch key schedule outputs.
type MLSEpochSecrets struct {
	InitSecret         [32]byte
	JoinerSecret       [32]byte
	EpochSecret        [32]byte
	SenderDataSecret   [32]byte
	EncryptionSecret   [32]byte
	ExporterSecret     [32]byte
	EpochAuthenticator [32]byte
}

func buildMLSGroupContext(suite MLSCipherSuite, groupID []byte, epoch uint64, treeHash [32]byte) []byte {
	buf := make([]byte, 0, 2+4+len(groupID)+8+32)
	var u16 [2]byte
	binary.BigEndian.PutUint16(u16[:], uint16(suite))
	buf = append(buf, u16[:]...)
	var u32 [4]byte
	binary.BigEndian.PutUint32(u32[:], uint32(len(groupID)))
	buf = append(buf, u32[:]...)
	buf = append(buf, groupID...)
	var u64 [8]byte
	binary.BigEndian.PutUint64(u64[:], epoch)
	buf = append(buf, u64[:]...)
	buf = append(buf, treeHash[:]...)
	return buf
}

// DeriveEpochKeySchedule derives the RFC 9420 Section 8 key schedule from prevInitSecret,
// commitSecret, groupID, epoch, and treeHash.
func DeriveEpochKeySchedule(suite MLSCipherSuite, prevInitSecret, commitSecret [32]byte, groupID []byte, epoch uint64, treeHash [32]byte) (MLSEpochSecrets, error) {
	ctx := buildMLSGroupContext(suite, groupID, epoch, treeHash)
	extracted := HKDFExtract(prevInitSecret[:], commitSecret[:])
	joinerSecret, err := mlsExpandLabel(extracted, "joiner", ctx, 32)
	if err != nil {
		return MLSEpochSecrets{}, err
	}
	return deriveEpochKeyScheduleFromJoiner(suite, joinerSecret, groupID, epoch, treeHash)
}

func deriveEpochKeyScheduleFromJoiner(suite MLSCipherSuite, joinerSecret [32]byte, groupID []byte, epoch uint64, treeHash [32]byte) (MLSEpochSecrets, error) {
	ctx := buildMLSGroupContext(suite, groupID, epoch, treeHash)
	var zeroPSK [32]byte
	epochPRK := HKDFExtract(joinerSecret[:], zeroPSK[:])
	epochSecret, err := mlsExpandLabel(epochPRK, "epoch", ctx, 32)
	if err != nil {
		return MLSEpochSecrets{}, err
	}
	senderData, err := mlsExpandLabel(epochSecret[:], "sender data", ctx, 32)
	if err != nil {
		return MLSEpochSecrets{}, err
	}
	encSecret, err := mlsExpandLabel(epochSecret[:], "encryption", ctx, 32)
	if err != nil {
		return MLSEpochSecrets{}, err
	}
	expSecret, err := mlsExpandLabel(epochSecret[:], "exporter", ctx, 32)
	if err != nil {
		return MLSEpochSecrets{}, err
	}
	epochAuth, err := mlsExpandLabel(epochSecret[:], "authentication", ctx, 32)
	if err != nil {
		return MLSEpochSecrets{}, err
	}
	nextInit, err := mlsExpandLabel(epochSecret[:], "init", ctx, 32)
	if err != nil {
		return MLSEpochSecrets{}, err
	}
	return MLSEpochSecrets{
		InitSecret:         nextInit,
		JoinerSecret:       joinerSecret,
		EpochSecret:        epochSecret,
		SenderDataSecret:   senderData,
		EncryptionSecret:   encSecret,
		ExporterSecret:     expSecret,
		EpochAuthenticator: epochAuth,
	}, nil
}

// MLSUpdatePathNode carries the new parent ECDH public key and the O(1)-amortized
// resolution-encrypted path secret ciphertexts for one level of a Commit's UpdatePath.
type MLSUpdatePathNode struct {
	ParentPub           []byte
	EncryptedPathSecret []MLSHPKECiphertext
}

// MLSUpdatePath represents the cryptographic TreeKEM UpdatePath of an MLS Commit.
type MLSUpdatePath struct {
	LeafPub       []byte
	LeafSignature []byte
	Nodes         []MLSUpdatePathNode
}

// MLSCommit represents an epoch-advancing MLS Commit (Add, Remove, or UpdatePath) signed by SenderLeaf.
type MLSCommit struct {
	GroupID         []byte
	Epoch           uint64 // Epoch BEFORE applying this Commit
	SenderLeaf      uint32
	AddedKeyPackage *MLSKeyPackage
	AddedLeaf       *uint32
	RemovedLeaf     *uint32
	UpdatePath      MLSUpdatePath
	ConfirmationTag [32]byte
	Signature       []byte
}

// CiphertextCount returns the total number of HPKE ciphertexts in the Commit's UpdatePath
// (demonstrating O(log N) group synchronization cost when internal nodes are populated).
func (c *MLSCommit) CiphertextCount() int {
	if c == nil {
		return 0
	}
	total := 0
	for _, n := range c.UpdatePath.Nodes {
		total += len(n.EncryptedPathSecret)
	}
	return total
}

// MLSWelcome carries encrypted group secrets and the public ratchet tree snapshot for a newly added member.
type MLSWelcome struct {
	Suite            MLSCipherSuite
	GroupID          []byte
	Epoch            uint64
	AssignedLeaf     uint32
	TreeSnapshot     *TreeKEMRatchetTree
	EncryptedSecrets MLSHPKECiphertext // Encrypted to newcomer's one-time InitPub
	ConfirmationTag  [32]byte
}

// MLSApplicationMessage represents an AEAD-encrypted group message authenticated under the current epoch.
type MLSApplicationMessage struct {
	GroupID    []byte
	Epoch      uint64
	SenderLeaf uint32
	Generation uint32
	Ciphertext []byte
}

// MLSGroup manages a single member's local TreeKEM ratchet state, private node keys,
// epoch key schedule, and per-sender symmetric ratchets.
type MLSGroup struct {
	mu          sync.Mutex
	groupID     []byte
	suite       MLSCipherSuite
	epoch       uint64
	selfLeaf    uint32
	identity    string
	signingPriv ed25519.PrivateKey
	signingPub  ed25519.PublicKey
	tree        *TreeKEMRatchetTree
	privNodes   map[int]*ecdh.PrivateKey
	secrets     MLSEpochSecrets
	sendGen     uint32
	usedRecvGen map[uint64]bool // (uint64(senderLeaf)<<32 | uint64(gen)) -> replay defense
	removed     bool
}

// CreateMLSGroup initializes a new 1-member MLS group at Epoch 0 from creatorBundle.
func CreateMLSGroup(groupID []byte, creatorBundle *MLSKeyPackageBundle) (*MLSGroup, error) {
	if len(groupID) == 0 || creatorBundle == nil {
		return nil, ErrMLSInvalidKeyPackage
	}
	if err := VerifyMLSKeyPackage(&creatorBundle.Public); err != nil {
		return nil, err
	}
	suite := creatorBundle.Public.Suite
	tree, err := NewTreeKEMRatchetTree(suite, 1)
	if err != nil {
		return nil, err
	}
	leafPub := creatorBundle.LeafPriv.PublicKey().Bytes()
	leafSig := signLeafNode(creatorBundle.SigningPriv, suite, 0, creatorBundle.Public.Identity, creatorBundle.Public.SigningPub, leafPub)
	tree.Nodes[0] = TreeKEMNode{
		Blank:         false,
		PublicKey:     leafPub,
		Identity:      creatorBundle.Public.Identity,
		SigningPub:    append(ed25519.PublicKey(nil), creatorBundle.Public.SigningPub...),
		LeafSignature: leafSig,
	}

	var zeroInit [32]byte
	initCommit, err := mlsExpandLabel(creatorBundle.LeafSecret[:], "path", nil, 32)
	if err != nil {
		return nil, err
	}
	treeHash := tree.ComputeTreeHash()
	secrets, err := DeriveEpochKeySchedule(suite, zeroInit, initCommit, groupID, 0, treeHash)
	if err != nil {
		return nil, err
	}

	return &MLSGroup{
		groupID:     append([]byte(nil), groupID...),
		suite:       suite,
		epoch:       0,
		selfLeaf:    0,
		identity:    creatorBundle.Public.Identity,
		signingPriv: append(ed25519.PrivateKey(nil), creatorBundle.SigningPriv...),
		signingPub:  append(ed25519.PublicKey(nil), creatorBundle.Public.SigningPub...),
		tree:        tree,
		privNodes:   map[int]*ecdh.PrivateKey{0: creatorBundle.LeafPriv},
		secrets:     secrets,
		usedRecvGen: make(map[uint64]bool),
	}, nil
}

// Epoch returns the group's current epoch counter.
func (g *MLSGroup) Epoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

// SelfLeaf returns this member's leaf index in the ratchet tree.
func (g *MLSGroup) SelfLeaf() uint32 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.selfLeaf
}

// EpochAuthenticator returns the current epoch's 32-byte RFC 9420 epoch_authenticator.
func (g *MLSGroup) EpochAuthenticator() [32]byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.secrets.EpochAuthenticator
}

// ExporterSecret returns the current epoch's 32-byte exporter_secret.
func (g *MLSGroup) ExporterSecret() [32]byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.secrets.ExporterSecret
}

// EpochSecrets returns a copy of all current MLSEpochSecrets.
func (g *MLSGroup) EpochSecrets() MLSEpochSecrets {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.secrets
}

// ComputeTreeHash returns the current 32-byte Merkle root hash of the ratchet tree.
func (g *MLSGroup) ComputeTreeHash() [32]byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tree.ComputeTreeHash()
}

// RatchetTree returns a cloned snapshot of the group's public TreeKEMRatchetTree.
func (g *MLSGroup) RatchetTree() *TreeKEMRatchetTree {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tree.Clone()
}

// ExportSecret derives an application-specific secret via RFC 9420 Section 8.5 MLS-Exporter.
func (g *MLSGroup) ExportSecret(label string, context []byte, length int) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.removed {
		return nil, ErrMLSMemberRemoved
	}
	ctxHash := sha256.Sum256(context)
	derived, err := mlsExpandLabel(g.secrets.ExporterSecret[:], label, ctxHash[:], 32)
	if err != nil {
		return nil, err
	}
	return HKDFExpand(derived[:], []byte("mls-exported:"+label), length)
}

func pathEncryptAAD(groupID []byte, nextEpoch uint64, parentNode, targetNode int) []byte {
	buf := make([]byte, 0, len(groupID)+16+16)
	buf = append(buf, []byte("mls-path-v1:")...)
	buf = append(buf, groupID...)
	var tmp [16]byte
	binary.BigEndian.PutUint64(tmp[0:8], nextEpoch)
	binary.BigEndian.PutUint32(tmp[8:12], uint32(parentNode))
	binary.BigEndian.PutUint32(tmp[12:16], uint32(targetNode))
	buf = append(buf, tmp[:]...)
	return buf
}

func (g *MLSGroup) generateUpdatePathLocked(workingTree *TreeKEMRatchetTree, nextEpoch uint64) (
	up MLSUpdatePath,
	newPrivNodes map[int]*ecdh.PrivateKey,
	pathSecrets [][32]byte,
	commitSecret [32]byte,
	err error,
) {
	var freshLeafSecret [32]byte
	if _, err = io.ReadFull(rand.Reader, freshLeafSecret[:]); err != nil {
		return
	}
	defer clear(freshLeafSecret[:])

	leafPriv, err := deriveMLSNodeKeyPair(g.suite, freshLeafSecret)
	if err != nil {
		return
	}
	leafPub := leafPriv.PublicKey().Bytes()
	leafSig := signLeafNode(g.signingPriv, g.suite, g.selfLeaf, g.identity, g.signingPub, leafPub)

	leafNodeIdx := int(2 * g.selfLeaf)
	workingTree.Nodes[leafNodeIdx] = TreeKEMNode{
		Blank:         false,
		PublicKey:     leafPub,
		Identity:      g.identity,
		SigningPub:    append(ed25519.PublicKey(nil), g.signingPub...),
		LeafSignature: leafSig,
	}

	newPrivNodes = make(map[int]*ecdh.PrivateKey, len(g.privNodes)+4)
	for k, v := range g.privNodes {
		if k < len(workingTree.Nodes) && !workingTree.Nodes[k].Blank {
			newPrivNodes[k] = v
		}
	}
	newPrivNodes[leafNodeIdx] = leafPriv

	dp := workingTree.DirectPath(g.selfLeaf)
	cp := workingTree.Copath(g.selfLeaf)
	pathSecrets = make([][32]byte, len(dp))
	nodesOut := make([]MLSUpdatePathNode, len(dp))

	prevSecret := freshLeafSecret
	for i, parentIdx := range dp {
		ps, derr := mlsExpandLabel(prevSecret[:], "path", nil, 32)
		if derr != nil {
			err = derr
			return
		}
		pathSecrets[i] = ps
		prevSecret = ps

		parentPriv, derr := deriveMLSNodeKeyPair(g.suite, ps)
		if derr != nil {
			err = derr
			return
		}
		parentPub := parentPriv.PublicKey().Bytes()
		workingTree.Nodes[parentIdx] = TreeKEMNode{
			Blank:          false,
			PublicKey:      parentPub,
			UnmergedLeaves: nil,
		}
		newPrivNodes[parentIdx] = parentPriv

		res := workingTree.Resolution(cp[i])
		encList := make([]MLSHPKECiphertext, len(res))
		for rIdx, targetIdx := range res {
			aad := pathEncryptAAD(g.groupID, nextEpoch, parentIdx, targetIdx)
			ct, serr := mlsHPKESeal(g.suite, workingTree.Nodes[targetIdx].PublicKey, aad, ps[:])
			if serr != nil {
				err = serr
				return
			}
			encList[rIdx] = ct
		}
		nodesOut[i] = MLSUpdatePathNode{
			ParentPub:           parentPub,
			EncryptedPathSecret: encList,
		}
	}

	commitSecret, err = mlsExpandLabel(prevSecret[:], "path", nil, 32)
	if err != nil {
		return
	}
	up = MLSUpdatePath{
		LeafPub:       leafPub,
		LeafSignature: leafSig,
		Nodes:         nodesOut,
	}
	return
}

func commitSignInput(c *MLSCommit) []byte {
	h := sha256.New()
	h.Write([]byte("rawgo-mls-commit-v1:"))
	h.Write(c.GroupID)
	var hdr [12]byte
	binary.BigEndian.PutUint64(hdr[0:8], c.Epoch)
	binary.BigEndian.PutUint32(hdr[8:12], c.SenderLeaf)
	h.Write(hdr[:])
	if c.AddedLeaf != nil {
		h.Write([]byte{0x01})
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], *c.AddedLeaf)
		h.Write(b[:])
		if c.AddedKeyPackage != nil {
			h.Write(c.AddedKeyPackage.Signature)
		}
	}
	if c.RemovedLeaf != nil {
		h.Write([]byte{0x02})
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], *c.RemovedLeaf)
		h.Write(b[:])
	}
	h.Write(c.UpdatePath.LeafPub)
	h.Write(c.UpdatePath.LeafSignature)
	h.Write(c.ConfirmationTag[:])
	return h.Sum(nil)
}

func (g *MLSGroup) zeroCurrentEpochSecretsLocked() {
	clear(g.secrets.JoinerSecret[:])
	clear(g.secrets.EpochSecret[:])
	clear(g.secrets.SenderDataSecret[:])
	clear(g.secrets.EncryptionSecret[:])
	clear(g.secrets.ExporterSecret[:])
	clear(g.secrets.EpochAuthenticator[:])
}

// AddMember adds newcomerKP to the MLS group, rotates the committer's TreeKEM direct path,
// advances the group epoch, and returns the MLSCommit (for existing members) and MLSWelcome (for the newcomer).
func (g *MLSGroup) AddMember(newcomerKP *MLSKeyPackage) (*MLSCommit, *MLSWelcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.removed {
		return nil, nil, ErrMLSMemberRemoved
	}
	if newcomerKP == nil || newcomerKP.Suite != g.suite {
		return nil, nil, ErrMLSInvalidKeyPackage
	}
	if err := VerifyMLSKeyPackage(newcomerKP); err != nil {
		return nil, nil, err
	}

	workingTree := g.tree.Clone()
	addedLeaf := workingTree.insertNewcomerLeaf(*newcomerKP)
	nextEpoch := g.epoch + 1

	up, newPrivNodes, pathSecrets, commitSecret, err := g.generateUpdatePathLocked(workingTree, nextEpoch)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		clear(commitSecret[:])
		for i := range pathSecrets {
			clear(pathSecrets[i][:])
		}
	}()

	treeHash := workingTree.ComputeTreeHash()
	nextSecrets, err := DeriveEpochKeySchedule(g.suite, g.secrets.InitSecret, commitSecret, g.groupID, nextEpoch, treeHash)
	if err != nil {
		return nil, nil, err
	}

	// Find LCA step between g.selfLeaf and addedLeaf to supply newcomer's Welcome path secret.
	dp := workingTree.DirectPath(g.selfLeaf)
	cp := workingTree.Copath(g.selfLeaf)
	lcaStep := -1
	for i, copathNode := range cp {
		if mlsLeafInSubtree(addedLeaf, copathNode) {
			lcaStep = i
			break
		}
	}
	if lcaStep < 0 {
		return nil, nil, ErrMLSInvalidCommit
	}

	// Serialize Welcome payload: joiner_secret (32) || uint32(lcaNodeIdx) || lca_path_secret (32)
	welcomePlain := make([]byte, 32+4+32)
	copy(welcomePlain[0:32], nextSecrets.JoinerSecret[:])
	binary.BigEndian.PutUint32(welcomePlain[32:36], uint32(dp[lcaStep]))
	copy(welcomePlain[36:68], pathSecrets[lcaStep][:])
	defer clear(welcomePlain)

	welcomeAAD := buildMLSGroupContext(g.suite, g.groupID, nextEpoch, treeHash)
	encWelcome, err := mlsHPKESeal(g.suite, newcomerKP.InitPub, welcomeAAD, welcomePlain)
	if err != nil {
		return nil, nil, err
	}

	kpCopy := *newcomerKP
	addedCopy := addedLeaf
	commit := &MLSCommit{
		GroupID:         append([]byte(nil), g.groupID...),
		Epoch:           g.epoch,
		SenderLeaf:      g.selfLeaf,
		AddedKeyPackage: &kpCopy,
		AddedLeaf:       &addedCopy,
		UpdatePath:      up,
		ConfirmationTag: nextSecrets.EpochAuthenticator,
	}
	commit.Signature = ed25519.Sign(g.signingPriv, commitSignInput(commit))

	welcome := &MLSWelcome{
		Suite:            g.suite,
		GroupID:          append([]byte(nil), g.groupID...),
		Epoch:            nextEpoch,
		AssignedLeaf:     addedLeaf,
		TreeSnapshot:     workingTree.Clone(),
		EncryptedSecrets: encWelcome,
		ConfirmationTag:  nextSecrets.EpochAuthenticator,
	}

	g.zeroCurrentEpochSecretsLocked()
	clear(g.secrets.InitSecret[:])
	g.tree = workingTree
	g.privNodes = newPrivNodes
	g.epoch = nextEpoch
	g.secrets = nextSecrets
	g.sendGen = 0
	g.usedRecvGen = make(map[uint64]bool)

	return commit, welcome, nil
}

// JoinMLSGroupFromWelcome initializes a new member's MLSGroup state from an MLSWelcome and their MLSKeyPackageBundle,
// consuming and zeroizing the one-time InitPriv key for Forward Secrecy.
func JoinMLSGroupFromWelcome(welcome *MLSWelcome, bundle *MLSKeyPackageBundle) (*MLSGroup, error) {
	if welcome == nil || bundle == nil || bundle.InitPriv == nil || welcome.TreeSnapshot == nil {
		return nil, ErrMLSInvalidKeyPackage
	}
	if welcome.Suite != bundle.Public.Suite {
		return nil, ErrMLSInvalidCipherSuite
	}
	tree := welcome.TreeSnapshot.Clone()
	if int(welcome.AssignedLeaf) >= tree.LeafCap || tree.Nodes[2*int(welcome.AssignedLeaf)].Blank {
		return nil, ErrMLSInvalidLeaf
	}
	treeHash := tree.ComputeTreeHash()
	welcomeAAD := buildMLSGroupContext(welcome.Suite, welcome.GroupID, welcome.Epoch, treeHash)

	plain, err := mlsHPKEOpen(welcome.Suite, bundle.InitPriv, welcome.EncryptedSecrets, welcomeAAD)
	if err != nil || len(plain) != 68 {
		return nil, ErrMLSDecryptionFailed
	}
	defer clear(plain)

	var joinerSecret [32]byte
	copy(joinerSecret[:], plain[0:32])
	lcaNodeIdx := int(binary.BigEndian.Uint32(plain[32:36]))
	var lcaPathSecret [32]byte
	copy(lcaPathSecret[:], plain[36:68])
	defer clear(lcaPathSecret[:])

	secrets, err := deriveEpochKeyScheduleFromJoiner(welcome.Suite, joinerSecret, welcome.GroupID, welcome.Epoch, treeHash)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(secrets.EpochAuthenticator[:], welcome.ConfirmationTag[:]) != 1 {
		return nil, ErrMLSConfirmationFailed
	}

	privNodes := map[int]*ecdh.PrivateKey{
		int(2 * welcome.AssignedLeaf): bundle.LeafPriv,
	}
	// Derive private keys along direct path from lcaNodeIdx up to the root.
	dp := tree.DirectPath(welcome.AssignedLeaf)
	foundLCA := false
	curSecret := lcaPathSecret
	for _, p := range dp {
		if p == lcaNodeIdx {
			foundLCA = true
			nodePriv, err := deriveMLSNodeKeyPair(welcome.Suite, curSecret)
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(nodePriv.PublicKey().Bytes(), tree.Nodes[p].PublicKey) {
				return nil, ErrMLSInvalidCommit
			}
			privNodes[p] = nodePriv
			continue
		}
		if foundLCA {
			nextPS, err := mlsExpandLabel(curSecret[:], "path", nil, 32)
			if err != nil {
				return nil, err
			}
			curSecret = nextPS
			nodePriv, err := deriveMLSNodeKeyPair(welcome.Suite, curSecret)
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(nodePriv.PublicKey().Bytes(), tree.Nodes[p].PublicKey) {
				return nil, ErrMLSInvalidCommit
			}
			privNodes[p] = nodePriv
		}
	}
	if !foundLCA {
		return nil, ErrMLSInvalidCommit
	}

	// Consume one-time InitPriv for Forward Secrecy.
	bundle.InitPriv = nil

	return &MLSGroup{
		groupID:     append([]byte(nil), welcome.GroupID...),
		suite:       welcome.Suite,
		epoch:       welcome.Epoch,
		selfLeaf:    welcome.AssignedLeaf,
		identity:    bundle.Public.Identity,
		signingPriv: append(ed25519.PrivateKey(nil), bundle.SigningPriv...),
		signingPub:  append(ed25519.PublicKey(nil), bundle.Public.SigningPub...),
		tree:        tree,
		privNodes:   privNodes,
		secrets:     secrets,
		usedRecvGen: make(map[uint64]bool),
	}, nil
}

// CommitUpdatePath generates a fresh random leaf secret for g.SelfLeaf, rotates all
// keys along DirectPath(g.SelfLeaf), encrypts path secrets to O(log N) copath resolutions,
// and advances the group epoch (providing Forward Secrecy & Post-Compromise Security).
func (g *MLSGroup) CommitUpdatePath() (*MLSCommit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.removed {
		return nil, ErrMLSMemberRemoved
	}

	workingTree := g.tree.Clone()
	nextEpoch := g.epoch + 1
	up, newPrivNodes, pathSecrets, commitSecret, err := g.generateUpdatePathLocked(workingTree, nextEpoch)
	if err != nil {
		return nil, err
	}
	defer func() {
		clear(commitSecret[:])
		for i := range pathSecrets {
			clear(pathSecrets[i][:])
		}
	}()

	treeHash := workingTree.ComputeTreeHash()
	nextSecrets, err := DeriveEpochKeySchedule(g.suite, g.secrets.InitSecret, commitSecret, g.groupID, nextEpoch, treeHash)
	if err != nil {
		return nil, err
	}

	commit := &MLSCommit{
		GroupID:         append([]byte(nil), g.groupID...),
		Epoch:           g.epoch,
		SenderLeaf:      g.selfLeaf,
		UpdatePath:      up,
		ConfirmationTag: nextSecrets.EpochAuthenticator,
	}
	commit.Signature = ed25519.Sign(g.signingPriv, commitSignInput(commit))

	g.zeroCurrentEpochSecretsLocked()
	clear(g.secrets.InitSecret[:])
	g.tree = workingTree
	g.privNodes = newPrivNodes
	g.epoch = nextEpoch
	g.secrets = nextSecrets
	g.sendGen = 0
	g.usedRecvGen = make(map[uint64]bool)

	return commit, nil
}

// RemoveMember blanks removedLeaf and its ancestor direct path in the ratchet tree,
// rotates the group's TreeKEM path secrets, and advances the epoch so removedLeaf
// has zero cryptographic access to future epochs.
func (g *MLSGroup) RemoveMember(removedLeaf uint32) (*MLSCommit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.removed {
		return nil, ErrMLSMemberRemoved
	}
	if removedLeaf == g.selfLeaf || int(removedLeaf) >= g.tree.LeafCap || g.tree.Nodes[2*int(removedLeaf)].Blank {
		return nil, ErrMLSInvalidLeaf
	}

	workingTree := g.tree.Clone()
	workingTree.blankLeafAndDirectPath(removedLeaf)
	nextEpoch := g.epoch + 1

	up, newPrivNodes, pathSecrets, commitSecret, err := g.generateUpdatePathLocked(workingTree, nextEpoch)
	if err != nil {
		return nil, err
	}
	defer func() {
		clear(commitSecret[:])
		for i := range pathSecrets {
			clear(pathSecrets[i][:])
		}
	}()

	treeHash := workingTree.ComputeTreeHash()
	nextSecrets, err := DeriveEpochKeySchedule(g.suite, g.secrets.InitSecret, commitSecret, g.groupID, nextEpoch, treeHash)
	if err != nil {
		return nil, err
	}

	remCopy := removedLeaf
	commit := &MLSCommit{
		GroupID:         append([]byte(nil), g.groupID...),
		Epoch:           g.epoch,
		SenderLeaf:      g.selfLeaf,
		RemovedLeaf:     &remCopy,
		UpdatePath:      up,
		ConfirmationTag: nextSecrets.EpochAuthenticator,
	}
	commit.Signature = ed25519.Sign(g.signingPriv, commitSignInput(commit))

	g.zeroCurrentEpochSecretsLocked()
	clear(g.secrets.InitSecret[:])
	g.tree = workingTree
	g.privNodes = newPrivNodes
	g.epoch = nextEpoch
	g.secrets = nextSecrets
	g.sendGen = 0
	g.usedRecvGen = make(map[uint64]bool)

	return commit, nil
}

// ProcessCommit validates and applies an MLSCommit from another group member,
// synchronizing this member's TreeKEM ratchet tree and epoch key schedule to Epoch + 1.
func (g *MLSGroup) ProcessCommit(commit *MLSCommit) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.removed {
		return ErrMLSMemberRemoved
	}
	if commit == nil || !bytes.Equal(commit.GroupID, g.groupID) || commit.Epoch != g.epoch {
		return ErrMLSInvalidCommit
	}
	if commit.SenderLeaf == g.selfLeaf || int(commit.SenderLeaf) >= g.tree.LeafCap {
		return ErrMLSInvalidCommit
	}
	senderNode := g.tree.Nodes[2*int(commit.SenderLeaf)]
	if senderNode.Blank {
		return ErrMLSInvalidCommit
	}
	if !ed25519.Verify(senderNode.SigningPub, commitSignInput(commit), commit.Signature) {
		return ErrMLSInvalidCommit
	}

	workingTree := g.tree.Clone()

	// 1. Apply Add or Remove proposal if present.
	if commit.AddedKeyPackage != nil {
		if err := VerifyMLSKeyPackage(commit.AddedKeyPackage); err != nil {
			return err
		}
		inserted := workingTree.insertNewcomerLeaf(*commit.AddedKeyPackage)
		if commit.AddedLeaf == nil || inserted != *commit.AddedLeaf {
			return ErrMLSInvalidCommit
		}
	}
	if commit.RemovedLeaf != nil {
		if *commit.RemovedLeaf == g.selfLeaf {
			g.removed = true
			g.zeroCurrentEpochSecretsLocked()
			clear(g.secrets.InitSecret[:])
			g.privNodes = nil
			return ErrMLSMemberRemoved
		}
		workingTree.blankLeafAndDirectPath(*commit.RemovedLeaf)
	}

	// 2. Verify sender's updated leaf signature and apply public keys along sender's DirectPath.
	leafCheckMsg := leafSignInput(g.suite, commit.SenderLeaf, senderNode.Identity, senderNode.SigningPub, commit.UpdatePath.LeafPub)
	if !ed25519.Verify(senderNode.SigningPub, leafCheckMsg, commit.UpdatePath.LeafSignature) {
		return ErrMLSInvalidCommit
	}
	curve, err := g.suite.ecdhCurve()
	if err != nil {
		return err
	}
	if _, err := curve.NewPublicKey(commit.UpdatePath.LeafPub); err != nil {
		return ErrMLSInvalidCommit
	}

	workingTree.Nodes[2*int(commit.SenderLeaf)] = TreeKEMNode{
		Blank:         false,
		PublicKey:     append([]byte(nil), commit.UpdatePath.LeafPub...),
		Identity:      senderNode.Identity,
		SigningPub:    append(ed25519.PublicKey(nil), senderNode.SigningPub...),
		LeafSignature: append([]byte(nil), commit.UpdatePath.LeafSignature...),
	}

	senderDP := workingTree.DirectPath(commit.SenderLeaf)
	senderCP := workingTree.Copath(commit.SenderLeaf)
	if len(commit.UpdatePath.Nodes) != len(senderDP) {
		return ErrMLSInvalidCommit
	}

	lcaStep := -1
	for i, parentIdx := range senderDP {
		if _, err := curve.NewPublicKey(commit.UpdatePath.Nodes[i].ParentPub); err != nil {
			return ErrMLSInvalidCommit
		}
		workingTree.Nodes[parentIdx] = TreeKEMNode{
			Blank:          false,
			PublicKey:      append([]byte(nil), commit.UpdatePath.Nodes[i].ParentPub...),
			UnmergedLeaves: nil,
		}
		if mlsLeafInSubtree(g.selfLeaf, senderCP[i]) {
			lcaStep = i
		}
	}
	if lcaStep < 0 {
		return ErrMLSDecryptionFailed
	}

	// 3. Decrypt the path secret at lcaStep using our matching node private key in Resolution(senderCP[lcaStep]).
	res := workingTree.Resolution(senderCP[lcaStep])
	encSecrets := commit.UpdatePath.Nodes[lcaStep].EncryptedPathSecret
	if len(encSecrets) != len(res) {
		return ErrMLSInvalidCommit
	}

	nextEpoch := g.epoch + 1
	var decryptedPS [32]byte
	decryptedOK := false
	for rIdx, targetNodeIdx := range res {
		priv, exists := g.privNodes[targetNodeIdx]
		if !exists || priv == nil {
			continue
		}
		aad := pathEncryptAAD(g.groupID, nextEpoch, senderDP[lcaStep], targetNodeIdx)
		plain, derr := mlsHPKEOpen(g.suite, priv, encSecrets[rIdx], aad)
		if derr == nil && len(plain) == 32 {
			copy(decryptedPS[:], plain)
			clear(plain)
			decryptedOK = true
			break
		}
	}
	if !decryptedOK {
		return ErrMLSDecryptionFailed
	}
	defer clear(decryptedPS[:])

	// 4. Retain valid unaffected private keys and hash path secrets forward from lcaStep to root.
	nextPrivNodes := make(map[int]*ecdh.PrivateKey, len(g.privNodes)+4)
	for nodeIdx, priv := range g.privNodes {
		if nodeIdx < len(workingTree.Nodes) && !workingTree.Nodes[nodeIdx].Blank {
			nextPrivNodes[nodeIdx] = priv
		}
	}

	curSecret := decryptedPS
	for step := lcaStep; step < len(senderDP); step++ {
		if step > lcaStep {
			nextPS, derr := mlsExpandLabel(curSecret[:], "path", nil, 32)
			if derr != nil {
				return derr
			}
			curSecret = nextPS
		}
		parentIdx := senderDP[step]
		derivedPriv, derr := deriveMLSNodeKeyPair(g.suite, curSecret)
		if derr != nil {
			return derr
		}
		if !bytes.Equal(derivedPriv.PublicKey().Bytes(), workingTree.Nodes[parentIdx].PublicKey) {
			return ErrMLSInvalidCommit
		}
		nextPrivNodes[parentIdx] = derivedPriv
	}

	commitSecret, err := mlsExpandLabel(curSecret[:], "path", nil, 32)
	if err != nil {
		return err
	}
	defer clear(commitSecret[:])

	treeHash := workingTree.ComputeTreeHash()
	nextSecrets, err := DeriveEpochKeySchedule(g.suite, g.secrets.InitSecret, commitSecret, g.groupID, nextEpoch, treeHash)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(nextSecrets.EpochAuthenticator[:], commit.ConfirmationTag[:]) != 1 {
		return ErrMLSConfirmationFailed
	}

	g.zeroCurrentEpochSecretsLocked()
	clear(g.secrets.InitSecret[:])
	g.tree = workingTree
	g.privNodes = nextPrivNodes
	g.epoch = nextEpoch
	g.secrets = nextSecrets
	g.sendGen = 0
	g.usedRecvGen = make(map[uint64]bool)

	return nil
}

func deriveMLSAppKeyAndNonce(encSecret [32]byte, groupID []byte, epoch uint64, senderLeaf, generation uint32) ([]byte, []byte, []byte, error) {
	ctx := make([]byte, 0, len(groupID)+16)
	ctx = append(ctx, groupID...)
	var meta [16]byte
	binary.BigEndian.PutUint64(meta[0:8], epoch)
	binary.BigEndian.PutUint32(meta[8:12], senderLeaf)
	binary.BigEndian.PutUint32(meta[12:16], generation)
	ctx = append(ctx, meta[:]...)

	mat, err := HKDFExpand(encSecret[:], append([]byte("mls10-app-msg:"), ctx...), 32+12)
	if err != nil {
		return nil, nil, nil, err
	}
	return mat[:32], mat[32:44], ctx, nil
}

// EncryptApplicationMessage encrypts plaintext under the current epoch's EncryptionSecret
// bound to (GroupID, Epoch, SelfLeaf, Generation) and optional aad.
func (g *MLSGroup) EncryptApplicationMessage(plaintext, aad []byte) (*MLSApplicationMessage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.removed {
		return nil, ErrMLSMemberRemoved
	}
	gen := g.sendGen
	g.sendGen++

	key, nonce, hdrCtx, err := deriveMLSAppKeyAndNonce(g.secrets.EncryptionSecret, g.groupID, g.epoch, g.selfLeaf, gen)
	if err != nil {
		return nil, err
	}
	defer clear(key)

	aead, err := NewAES256GCM(key)
	if err != nil {
		return nil, err
	}
	fullAAD := append(hdrCtx, aad...)
	ct := aead.Seal(nil, nonce, plaintext, fullAAD)
	return &MLSApplicationMessage{
		GroupID:    append([]byte(nil), g.groupID...),
		Epoch:      g.epoch,
		SenderLeaf: g.selfLeaf,
		Generation: gen,
		Ciphertext: ct,
	}, nil
}

// DecryptApplicationMessage authenticates and decrypts an MLSApplicationMessage in the current epoch
// while rejecting replays, removed senders, or stale/future epoch ciphertexts.
func (g *MLSGroup) DecryptApplicationMessage(msg *MLSApplicationMessage, aad []byte) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.removed {
		return nil, ErrMLSMemberRemoved
	}
	if msg == nil || !bytes.Equal(msg.GroupID, g.groupID) || msg.Epoch != g.epoch {
		return nil, ErrMLSDecryptionFailed
	}
	if int(msg.SenderLeaf) >= g.tree.LeafCap || g.tree.Nodes[2*int(msg.SenderLeaf)].Blank {
		return nil, ErrMLSDecryptionFailed
	}
	replayKey := (uint64(msg.SenderLeaf) << 32) | uint64(msg.Generation)
	if g.usedRecvGen[replayKey] {
		return nil, ErrMLSDecryptionFailed
	}

	key, nonce, hdrCtx, err := deriveMLSAppKeyAndNonce(g.secrets.EncryptionSecret, g.groupID, g.epoch, msg.SenderLeaf, msg.Generation)
	if err != nil {
		return nil, err
	}
	defer clear(key)

	aead, err := NewAES256GCM(key)
	if err != nil {
		return nil, err
	}
	fullAAD := append(hdrCtx, aad...)
	plain, err := aead.Open(nil, nonce, msg.Ciphertext, fullAAD)
	if err != nil {
		return nil, ErrMLSDecryptionFailed
	}
	g.usedRecvGen[replayKey] = true
	return plain, nil
}

// =============================================================================
// 2. Signal-Style Asymmetric + Symmetric DoubleRatchetSession (X25519 + HKDF + AES-256-GCM)
// =============================================================================

// DefaultDoubleRatchetMaxSkip is the default upper bound on out-of-order skipped messages.
const DefaultDoubleRatchetMaxSkip uint32 = 64

// DoubleRatchetHeader carries the sender's current X25519 ratchet public key,
// the previous sending chain length (PN), and the message number (N).
type DoubleRatchetHeader struct {
	DHPub        [32]byte
	PrevChainLen uint32
	MsgNum       uint32
}

func (h DoubleRatchetHeader) encode() []byte {
	var buf [40]byte
	copy(buf[0:32], h.DHPub[:])
	binary.BigEndian.PutUint32(buf[32:36], h.PrevChainLen)
	binary.BigEndian.PutUint32(buf[36:40], h.MsgNum)
	return buf[:]
}

// DoubleRatchetMessage encapsulates an authenticated header and AES-256-GCM ciphertext.
type DoubleRatchetMessage struct {
	Header     DoubleRatchetHeader
	Ciphertext []byte
}

type skippedMsgKeyID struct {
	dhPub  [32]byte
	msgNum uint32
}

// DoubleRatchetSession implements the Signal Double Ratchet protocol combining an
// asymmetric X25519 Diffie-Hellman ratchet with separate sending/receiving symmetric
// KDF chains and a bounded MaxSkip out-of-order skipped-message key ring.
type DoubleRatchetSession struct {
	mu           sync.Mutex
	dhSelfPriv   *ecdh.PrivateKey
	dhSelfPub    [32]byte
	dhRemotePub  *ecdh.PublicKey
	hasRemotePub bool

	rootKey      [32]byte
	chainKeySend [32]byte
	hasSendChain bool
	chainKeyRecv [32]byte
	hasRecvChain bool

	sendCount     uint32
	recvCount     uint32
	prevSendCount uint32

	maxSkip      uint32
	skippedKeys  map[skippedMsgKeyID][32]byte
	skippedOrder []skippedMsgKeyID
}

func kdfRK(rk [32]byte, dhOut []byte) (nextRK, chainKey [32]byte, err error) {
	prk := HKDFExtract(rk[:], dhOut)
	expanded, err := HKDFExpand(prk, []byte("rawgo-double-ratchet-rk-v1"), 64)
	if err != nil {
		return nextRK, chainKey, err
	}
	copy(nextRK[:], expanded[:32])
	copy(chainKey[:], expanded[32:64])
	clear(expanded)
	return nextRK, chainKey, nil
}

func kdfCK(ck [32]byte) (nextCK, msgKey [32]byte) {
	m1 := hmac.New(sha256.New, ck[:])
	m1.Write([]byte{0x01})
	copy(msgKey[:], m1.Sum(nil))

	m2 := hmac.New(sha256.New, ck[:])
	m2.Write([]byte{0x02})
	copy(nextCK[:], m2.Sum(nil))
	return nextCK, msgKey
}

func ratchetAEADKeyAndNonce(msgKey [32]byte) (key [32]byte, nonce [12]byte, err error) {
	prk := HKDFExtract([]byte("rawgo-dr-msg-salt-v1"), msgKey[:])
	mat, err := HKDFExpand(prk, []byte("rawgo-dr-aead-v1"), 44)
	if err != nil {
		return key, nonce, err
	}
	copy(key[:], mat[:32])
	copy(nonce[:], mat[32:44])
	clear(mat)
	return key, nonce, nil
}

func buildRatchetAAD(userAAD []byte, hdr DoubleRatchetHeader) []byte {
	hdrBytes := hdr.encode()
	out := make([]byte, 0, len(userAAD)+4+len(hdrBytes))
	var lBuf [4]byte
	binary.BigEndian.PutUint32(lBuf[:], uint32(len(userAAD)))
	out = append(out, lBuf[:]...)
	out = append(out, userAAD...)
	out = append(out, hdrBytes...)
	return out
}

// NewDoubleRatchetInitiator initializes the initiator (Alice) side of a Double Ratchet session
// from a 32-byte shared root secret (e.g. X3DH / PQ-X3DH output) and responderRatchetPub.
func NewDoubleRatchetInitiator(sharedSecret [32]byte, responderRatchetPub *ecdh.PublicKey, maxSkip uint32) (*DoubleRatchetSession, error) {
	if responderRatchetPub == nil || responderRatchetPub.Curve() != ecdh.X25519() {
		return nil, ErrDoubleRatchetInvalidHeader
	}
	if maxSkip == 0 {
		maxSkip = DefaultDoubleRatchetMaxSkip
	}
	selfPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	dhOut, err := selfPriv.ECDH(responderRatchetPub)
	if err != nil {
		return nil, err
	}
	defer clear(dhOut)

	rk, cks, err := kdfRK(sharedSecret, dhOut)
	if err != nil {
		return nil, err
	}
	var selfPub [32]byte
	copy(selfPub[:], selfPriv.PublicKey().Bytes())

	return &DoubleRatchetSession{
		dhSelfPriv:   selfPriv,
		dhSelfPub:    selfPub,
		dhRemotePub:  responderRatchetPub,
		hasRemotePub: true,
		rootKey:      rk,
		chainKeySend: cks,
		hasSendChain: true,
		maxSkip:      maxSkip,
		skippedKeys:  make(map[skippedMsgKeyID][32]byte),
	}, nil
}

// NewDoubleRatchetResponder initializes the responder (Bob) side of a Double Ratchet session
// from the 32-byte shared root secret and responderRatchetPriv.
func NewDoubleRatchetResponder(sharedSecret [32]byte, responderRatchetPriv *ecdh.PrivateKey, maxSkip uint32) (*DoubleRatchetSession, error) {
	if responderRatchetPriv == nil || responderRatchetPriv.Curve() != ecdh.X25519() {
		return nil, ErrDoubleRatchetInvalidHeader
	}
	if maxSkip == 0 {
		maxSkip = DefaultDoubleRatchetMaxSkip
	}
	var selfPub [32]byte
	copy(selfPub[:], responderRatchetPriv.PublicKey().Bytes())

	return &DoubleRatchetSession{
		dhSelfPriv:  responderRatchetPriv,
		dhSelfPub:   selfPub,
		rootKey:     sharedSecret,
		maxSkip:     maxSkip,
		skippedKeys: make(map[skippedMsgKeyID][32]byte),
	}, nil
}

// CloneSnapshot creates an isolated deep copy of s (useful for testing compromise / break-in recovery).
func (s *DoubleRatchetSession) CloneSnapshot() *DoubleRatchetSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cloneLocked()
}

func (s *DoubleRatchetSession) cloneLocked() *DoubleRatchetSession {
	cp := &DoubleRatchetSession{
		dhSelfPriv:    s.dhSelfPriv,
		dhSelfPub:     s.dhSelfPub,
		dhRemotePub:   s.dhRemotePub,
		hasRemotePub:  s.hasRemotePub,
		rootKey:       s.rootKey,
		chainKeySend:  s.chainKeySend,
		hasSendChain:  s.hasSendChain,
		chainKeyRecv:  s.chainKeyRecv,
		hasRecvChain:  s.hasRecvChain,
		sendCount:     s.sendCount,
		recvCount:     s.recvCount,
		prevSendCount: s.prevSendCount,
		maxSkip:       s.maxSkip,
		skippedKeys:   make(map[skippedMsgKeyID][32]byte, len(s.skippedKeys)),
		skippedOrder:  append([]skippedMsgKeyID(nil), s.skippedOrder...),
	}
	for k, v := range s.skippedKeys {
		cp.skippedKeys[k] = v
	}
	return cp
}

// EncryptMessage advances the symmetric sending chain, derives a single-use message key,
// encrypts plaintext with AES-256-GCM bound to (aad || header), and zeroizes the message key.
func (s *DoubleRatchetSession) EncryptMessage(plaintext, aad []byte) (*DoubleRatchetMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.hasSendChain {
		return nil, ErrDoubleRatchetNotReady
	}
	nextCK, mk := kdfCK(s.chainKeySend)
	defer clear(mk[:])

	hdr := DoubleRatchetHeader{
		DHPub:        s.dhSelfPub,
		PrevChainLen: s.prevSendCount,
		MsgNum:       s.sendCount,
	}

	key, nonce, err := ratchetAEADKeyAndNonce(mk)
	if err != nil {
		return nil, err
	}
	defer clear(key[:])

	aead, err := NewAES256GCM(key[:])
	if err != nil {
		return nil, err
	}
	ct := aead.Seal(nil, nonce[:], plaintext, buildRatchetAAD(aad, hdr))

	clear(s.chainKeySend[:])
	s.chainKeySend = nextCK
	s.sendCount++

	return &DoubleRatchetMessage{
		Header:     hdr,
		Ciphertext: ct,
	}, nil
}

// DecryptMessage authenticates and decrypts msg, handling DH ratchet transitions,
// bounded out-of-order skipped message keys, and strict replay rejection.
// Session state is committed ONLY after AEAD authentication succeeds.
func (s *DoubleRatchetSession) DecryptMessage(msg *DoubleRatchetMessage, aad []byte) ([]byte, error) {
	if msg == nil {
		return nil, ErrDoubleRatchetInvalidHeader
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	// 1. Check bounded skipped-message key ring first.
	skipID := skippedMsgKeyID{dhPub: msg.Header.DHPub, msgNum: msg.Header.MsgNum}
	if mk, exists := s.skippedKeys[skipID]; exists {
		plain, err := decryptWithRatchetMsgKey(mk, msg, aad)
		if err != nil {
			return nil, ErrDoubleRatchetReplayOrAuth
		}
		clear(mk[:])
		delete(s.skippedKeys, skipID)
		for i, id := range s.skippedOrder {
			if id == skipID {
				s.skippedOrder = append(s.skippedOrder[:i], s.skippedOrder[i+1:]...)
				break
			}
		}
		return plain, nil
	}

	remotePub, err := ecdh.X25519().NewPublicKey(msg.Header.DHPub[:])
	if err != nil {
		return nil, ErrDoubleRatchetInvalidHeader
	}

	// 2. Work on a tentative state copy so forged ciphertexts never advance chains.
	tentative := s.cloneLocked()

	needDHRatchet := !tentative.hasRemotePub || !bytes.Equal(tentative.dhRemotePub.Bytes(), msg.Header.DHPub[:])
	if needDHRatchet {
		if tentative.hasRecvChain {
			if err := tentative.skipMessageKeysLocked(msg.Header.PrevChainLen); err != nil {
				return nil, err
			}
		}
		if err := tentative.dhRatchetStepLocked(remotePub); err != nil {
			return nil, err
		}
	}

	if msg.Header.MsgNum < tentative.recvCount {
		// Message number already consumed and not in skippedKeys -> replay!
		return nil, ErrDoubleRatchetReplayOrAuth
	}
	if err := tentative.skipMessageKeysLocked(msg.Header.MsgNum); err != nil {
		return nil, err
	}

	nextCKr, mk := kdfCK(tentative.chainKeyRecv)
	defer clear(mk[:])
	tentative.chainKeyRecv = nextCKr
	tentative.recvCount++

	plain, err := decryptWithRatchetMsgKey(mk, msg, aad)
	if err != nil {
		return nil, ErrDoubleRatchetReplayOrAuth
	}

	// 3. Commit verified ratchet state and zeroize superseded secrets.
	clear(s.rootKey[:])
	clear(s.chainKeySend[:])
	clear(s.chainKeyRecv[:])
	s.dhSelfPriv = tentative.dhSelfPriv
	s.dhSelfPub = tentative.dhSelfPub
	s.dhRemotePub = tentative.dhRemotePub
	s.hasRemotePub = tentative.hasRemotePub
	s.rootKey = tentative.rootKey
	s.chainKeySend = tentative.chainKeySend
	s.hasSendChain = tentative.hasSendChain
	s.chainKeyRecv = tentative.chainKeyRecv
	s.hasRecvChain = tentative.hasRecvChain
	s.sendCount = tentative.sendCount
	s.recvCount = tentative.recvCount
	s.prevSendCount = tentative.prevSendCount
	s.skippedKeys = tentative.skippedKeys
	s.skippedOrder = tentative.skippedOrder

	return plain, nil
}

func (s *DoubleRatchetSession) skipMessageKeysLocked(until uint32) error {
	if !s.hasRecvChain {
		return nil
	}
	if until < s.recvCount {
		return nil
	}
	if uint64(until)-uint64(s.recvCount) > uint64(s.maxSkip) {
		return ErrDoubleRatchetMaxSkipExceeded
	}
	var remPub [32]byte
	copy(remPub[:], s.dhRemotePub.Bytes())

	for s.recvCount < until {
		nextCKr, mk := kdfCK(s.chainKeyRecv)
		s.chainKeyRecv = nextCKr
		id := skippedMsgKeyID{dhPub: remPub, msgNum: s.recvCount}
		s.storeSkippedKeyLocked(id, mk)
		s.recvCount++
	}
	return nil
}

func (s *DoubleRatchetSession) storeSkippedKeyLocked(id skippedMsgKeyID, mk [32]byte) {
	if uint32(len(s.skippedOrder)) >= s.maxSkip && len(s.skippedOrder) > 0 {
		oldest := s.skippedOrder[0]
		s.skippedOrder = s.skippedOrder[1:]
		if oldMK, ok := s.skippedKeys[oldest]; ok {
			clear(oldMK[:])
			delete(s.skippedKeys, oldest)
		}
	}
	s.skippedKeys[id] = mk
	s.skippedOrder = append(s.skippedOrder, id)
}

func (s *DoubleRatchetSession) dhRatchetStepLocked(newRemotePub *ecdh.PublicKey) error {
	s.prevSendCount = s.sendCount
	s.sendCount = 0
	s.recvCount = 0
	s.dhRemotePub = newRemotePub
	s.hasRemotePub = true

	dhRecv, err := s.dhSelfPriv.ECDH(s.dhRemotePub)
	if err != nil {
		return err
	}
	rk1, ckr, err := kdfRK(s.rootKey, dhRecv)
	clear(dhRecv)
	if err != nil {
		return err
	}

	freshPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	dhSend, err := freshPriv.ECDH(s.dhRemotePub)
	if err != nil {
		return err
	}
	rk2, cks, err := kdfRK(rk1, dhSend)
	clear(dhSend)
	clear(rk1[:])
	if err != nil {
		return err
	}

	s.dhSelfPriv = freshPriv
	copy(s.dhSelfPub[:], freshPriv.PublicKey().Bytes())
	s.rootKey = rk2
	s.chainKeyRecv = ckr
	s.hasRecvChain = true
	s.chainKeySend = cks
	s.hasSendChain = true
	return nil
}

func decryptWithRatchetMsgKey(mk [32]byte, msg *DoubleRatchetMessage, aad []byte) ([]byte, error) {
	key, nonce, err := ratchetAEADKeyAndNonce(mk)
	if err != nil {
		return nil, err
	}
	defer clear(key[:])

	aead, err := NewAES256GCM(key[:])
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nonce[:], msg.Ciphertext, buildRatchetAAD(aad, msg.Header))
}
