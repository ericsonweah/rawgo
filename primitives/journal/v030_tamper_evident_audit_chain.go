package journal

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrAuditChainTampered indicates a broken PrevHash link, tampered EntryHash, or invalid Ed25519 checkpoint signature.
	ErrAuditChainTampered = errors.New("journal: tamper-evident audit chain or checkpoint verification failed")
)

const genesisAuditPrevHash = "0000000000000000000000000000000000000000000000000000000000000000"

// ChainedAuditEntry represents a single append-only, SHA-256 hash-chained security audit event.
type ChainedAuditEntry struct {
	Seq           uint64    `json:"seq"`
	EventID       string    `json:"event_id"`
	TenantID      string    `json:"tenant_id"`
	Actor         string    `json:"actor"`
	Action        string    `json:"action"`
	Scope         string    `json:"scope"`
	Outcome       string    `json:"outcome"`
	PayloadSHA256 string    `json:"payload_sha256"`
	Timestamp     time.Time `json:"timestamp"`
	PrevHash      string    `json:"prev_hash"`
	EntryHash     string    `json:"entry_hash"`
}

// SignedAuditCheckpoint anchors a sequence of ChainedAuditEntry records via an RFC 9162 Merkle root
// and an Ed25519 cryptographic signature.
type SignedAuditCheckpoint struct {
	TenantID      string    `json:"tenant_id"`
	ThroughSeq    uint64    `json:"through_seq"`
	EntryCount    int       `json:"entry_count"`
	HeadEntryHash string    `json:"head_entry_hash"`
	MerkleRootHex string    `json:"merkle_root_hex"`
	SignerKeyID   string    `json:"signer_key_id"`
	PublicKeyHex  string    `json:"public_key_hex"`
	SignatureHex  string    `json:"signature_hex"`
	SignedAt      time.Time `json:"signed_at"`
}

func computeChainedEntryHash(e ChainedAuditEntry) string {
	h := sha256.New()
	_, _ = h.Write([]byte("rawgo.journal.audit_entry.v1:"))
	_, _ = h.Write([]byte(strconv.FormatUint(e.Seq, 10)))
	_, _ = h.Write([]byte("|" + e.PrevHash))
	_, _ = h.Write([]byte("|" + e.EventID))
	_, _ = h.Write([]byte("|" + e.TenantID))
	_, _ = h.Write([]byte("|" + e.Actor))
	_, _ = h.Write([]byte("|" + e.Action))
	_, _ = h.Write([]byte("|" + e.Scope))
	_, _ = h.Write([]byte("|" + e.Outcome))
	_, _ = h.Write([]byte("|" + e.PayloadSHA256))
	_, _ = h.Write([]byte("|" + e.Timestamp.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(h.Sum(nil))
}

// AppendChainedAuditEntry constructs the next ChainedAuditEntry linked to prev (or genesis when prev == nil).
func AppendChainedAuditEntry(
	prev *ChainedAuditEntry,
	eventID, tenantID, actor, action, scope, outcome string,
	canonicalPayload []byte,
	ts time.Time,
) ChainedAuditEntry {
	var seq uint64 = 1
	prevHash := genesisAuditPrevHash
	if prev != nil {
		seq = prev.Seq + 1
		prevHash = prev.EntryHash
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	} else {
		ts = ts.UTC()
	}
	pSum := sha256.Sum256(canonicalPayload)
	entry := ChainedAuditEntry{
		Seq:           seq,
		EventID:       strings.TrimSpace(eventID),
		TenantID:      strings.TrimSpace(tenantID),
		Actor:         strings.TrimSpace(actor),
		Action:        strings.TrimSpace(action),
		Scope:         strings.TrimSpace(scope),
		Outcome:       strings.TrimSpace(outcome),
		PayloadSHA256: hex.EncodeToString(pSum[:]),
		Timestamp:     ts,
		PrevHash:      prevHash,
	}
	entry.EntryHash = computeChainedEntryHash(entry)
	return entry
}

// VerifyAuditHashChain verifies sequential PrevHash linkage, monotonic sequence numbers, and exact EntryHash integrity.
func VerifyAuditHashChain(entries []ChainedAuditEntry) (int, error) {
	expectedPrev := genesisAuditPrevHash
	for i, e := range entries {
		wantSeq := uint64(i + 1)
		if e.Seq != wantSeq {
			return i, fmt.Errorf("%w: sequence gap at index %d (got seq=%d, want %d)", ErrAuditChainTampered, i, e.Seq, wantSeq)
		}
		if e.PrevHash != expectedPrev {
			return i, fmt.Errorf("%w: broken prev_hash at seq %d", ErrAuditChainTampered, e.Seq)
		}
		wantHash := computeChainedEntryHash(e)
		if e.EntryHash != wantHash {
			return i, fmt.Errorf("%w: tampered entry_hash at seq %d", ErrAuditChainTampered, e.Seq)
		}
		expectedPrev = e.EntryHash
	}
	return len(entries), nil
}

func computeAuditMerkleRoot(entries []ChainedAuditEntry) string {
	leaves := make([][32]byte, len(entries))
	for i, e := range entries {
		h := sha256.New()
		_, _ = h.Write([]byte{0x00})
		_, _ = h.Write([]byte(e.EntryHash))
		copy(leaves[i][:], h.Sum(nil))
	}
	root := computeRFC9162Root(leaves)
	return hex.EncodeToString(root[:])
}

func checkpointSigningPayload(cp SignedAuditCheckpoint) []byte {
	return []byte(fmt.Sprintf(
		"rawgo.journal.audit_checkpoint.v1|%s|%d|%d|%s|%s|%s",
		cp.TenantID,
		cp.ThroughSeq,
		cp.EntryCount,
		cp.HeadEntryHash,
		cp.MerkleRootHex,
		cp.SignedAt.UTC().Format(time.RFC3339Nano),
	))
}

// SignAuditCheckpointEd25519 verifies entries, computes an RFC 9162 Merkle root over the chain,
// and signs a tamper-evident checkpoint with priv.
func SignAuditCheckpointEd25519(
	tenantID string,
	entries []ChainedAuditEntry,
	keyID string,
	priv ed25519.PrivateKey,
	now time.Time,
) (SignedAuditCheckpoint, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return SignedAuditCheckpoint{}, ErrAuditChainTampered
	}
	if _, err := VerifyAuditHashChain(entries); err != nil {
		return SignedAuditCheckpoint{}, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	var throughSeq uint64
	headHash := genesisAuditPrevHash
	if len(entries) > 0 {
		last := entries[len(entries)-1]
		throughSeq = last.Seq
		headHash = last.EntryHash
	}
	pub := priv.Public().(ed25519.PublicKey)
	cp := SignedAuditCheckpoint{
		TenantID:      strings.TrimSpace(tenantID),
		ThroughSeq:    throughSeq,
		EntryCount:    len(entries),
		HeadEntryHash: headHash,
		MerkleRootHex: computeAuditMerkleRoot(entries),
		SignerKeyID:   strings.TrimSpace(keyID),
		PublicKeyHex:  hex.EncodeToString(pub),
		SignedAt:      now,
	}
	sig := ed25519.Sign(priv, checkpointSigningPayload(cp))
	cp.SignatureHex = hex.EncodeToString(sig)
	return cp, nil
}

// VerifyAuditCheckpointEd25519 verifies the hash chain, RFC 9162 Merkle root, and Ed25519 checkpoint signature.
func VerifyAuditCheckpointEd25519(cp SignedAuditCheckpoint, entries []ChainedAuditEntry, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return ErrAuditChainTampered
	}
	if _, err := VerifyAuditHashChain(entries); err != nil {
		return err
	}
	if cp.EntryCount != len(entries) {
		return fmt.Errorf("%w: checkpoint entry_count=%d != actual=%d", ErrAuditChainTampered, cp.EntryCount, len(entries))
	}
	wantHead := genesisAuditPrevHash
	var wantSeq uint64
	if len(entries) > 0 {
		wantHead = entries[len(entries)-1].EntryHash
		wantSeq = entries[len(entries)-1].Seq
	}
	if cp.ThroughSeq != wantSeq || cp.HeadEntryHash != wantHead {
		return fmt.Errorf("%w: checkpoint head mismatch", ErrAuditChainTampered)
	}
	if cp.MerkleRootHex != computeAuditMerkleRoot(entries) {
		return fmt.Errorf("%w: merkle root mismatch", ErrAuditChainTampered)
	}
	sigBytes, err := hex.DecodeString(cp.SignatureHex)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrAuditChainTampered
	}
	if !ed25519.Verify(pub, checkpointSigningPayload(cp), sigBytes) {
		return fmt.Errorf("%w: Ed25519 signature invalid", ErrAuditChainTampered)
	}
	return nil
}
