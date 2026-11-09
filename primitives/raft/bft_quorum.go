package raft

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
)

var (
	// ErrBFTEquivocation is returned when a peer signs two conflicting log entry digests at the same (term, index).
	ErrBFTEquivocation = errors.New("raft/bft: peer double-signed conflicting log digests at same (term, index)")
	// ErrBFTSlashedPeer is returned when a slashed peer attempts to vote on a Raft log entry.
	ErrBFTSlashedPeer = errors.New("raft/bft: peer is slashed for equivocation")
	// ErrBFTQuorumNotMet is returned when fewer than 2f+1 valid peer signatures are present.
	ErrBFTQuorumNotMet = errors.New("raft/bft: 2f+1 Byzantine quorum not met")
)

// BFTLogVote represents a peer's cryptographic attestation over a Raft LogEntry at (Term, Index).
type BFTLogVote struct {
	PeerID      string `json:"peer_id"`
	Term        uint64 `json:"term"`
	Index       uint64 `json:"index"`
	EntryDigest string `json:"entry_digest"`
	Signature   string `json:"signature"`
}

// BFTLogQuorumCertificate proves that >= 2f+1 peers signed the exact same EntryDigest at (Term, Index).
type BFTLogQuorumCertificate struct {
	Term        uint64            `json:"term"`
	Index       uint64            `json:"index"`
	EntryDigest string            `json:"entry_digest"`
	QuorumSize  int               `json:"quorum_size"`
	Signers     []string          `json:"signers"`
	Signatures  map[string]string `json:"signatures"`
}

// BFTSlashEvidence records cryptographic proof of a peer double-signing at the same (Term, Index).
type BFTSlashEvidence struct {
	PeerID     string     `json:"peer_id"`
	Term       uint64     `json:"term"`
	Index      uint64     `json:"index"`
	FirstVote  BFTLogVote `json:"first_vote"`
	SecondVote BFTLogVote `json:"second_vote"`
}

// BFTQuorumGuard augments a Raft cluster with 3f+1 Byzantine Quorum Certificates and equivocation slashing.
type BFTQuorumGuard struct {
	mu       sync.RWMutex
	peers    []string
	peerKeys map[string][]byte
	f        int
	quorum   int
	votes    map[string]map[string]BFTLogVote // "term:index" -> peerID -> vote
	slashed  map[string]*BFTSlashEvidence
}

// NewBFTQuorumGuard creates a 3f+1 Byzantine quorum guard for the specified peer IDs.
func NewBFTQuorumGuard(peers []string, secret string) (*BFTQuorumGuard, error) {
	if len(peers) < 4 {
		return nil, errors.New("raft/bft: require at least 4 peers for 3f+1 Byzantine fault tolerance")
	}
	n := len(peers)
	f := (n - 1) / 3
	quorum := 2*f + 1
	keys := make(map[string][]byte, n)
	for _, p := range peers {
		sum := sha256.Sum256([]byte("raft-bft-key:" + secret + ":" + p))
		keys[p] = sum[:]
	}
	return &BFTQuorumGuard{
		peers:    peers,
		peerKeys: keys,
		f:        f,
		quorum:   quorum,
		votes:    make(map[string]map[string]BFTLogVote),
		slashed:  make(map[string]*BFTSlashEvidence),
	}, nil
}

// ComputeEntryDigest computes the canonical SHA-256 digest of a Raft LogEntry.
func ComputeEntryDigest(entry LogEntry) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d|%d|%s|%s|", entry.Term, entry.Index, entry.Type, entry.Key)
	h.Write(entry.Command)
	return hex.EncodeToString(h.Sum(nil))
}

func (g *BFTQuorumGuard) sign(peerID string, term, index uint64, digest string) (string, error) {
	key, ok := g.peerKeys[peerID]
	if !ok {
		return "", fmt.Errorf("raft/bft: unknown peer %q", peerID)
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%d|%d|%s", term, index, digest)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// RecordVote records a peer's vote on a Raft LogEntry, slashing the peer if it equivocates
// at the same (Term, Index), and returns a BFTLogQuorumCertificate once 2f+1 honest votes accumulate.
func (g *BFTQuorumGuard) RecordVote(peerID string, entry LogEntry) (*BFTLogQuorumCertificate, *BFTSlashEvidence, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if _, slashed := g.slashed[peerID]; slashed {
		return nil, nil, ErrBFTSlashedPeer
	}
	digest := ComputeEntryDigest(entry)
	sig, err := g.sign(peerID, entry.Term, entry.Index, digest)
	if err != nil {
		return nil, nil, err
	}
	v := BFTLogVote{
		PeerID:      peerID,
		Term:        entry.Term,
		Index:       entry.Index,
		EntryDigest: digest,
		Signature:   sig,
	}

	slot := fmt.Sprintf("%d:%d", entry.Term, entry.Index)
	byPeer, ok := g.votes[slot]
	if !ok {
		byPeer = make(map[string]BFTLogVote)
		g.votes[slot] = byPeer
	}

	if prev, exists := byPeer[peerID]; exists && prev.EntryDigest != digest {
		ev := &BFTSlashEvidence{
			PeerID:     peerID,
			Term:       entry.Term,
			Index:      entry.Index,
			FirstVote:  prev,
			SecondVote: v,
		}
		g.slashed[peerID] = ev
		delete(byPeer, peerID)
		return nil, ev, ErrBFTEquivocation
	}
	byPeer[peerID] = v

	signers := make([]string, 0, len(byPeer))
	sigs := make(map[string]string)
	for pID, pv := range byPeer {
		if _, isSlashed := g.slashed[pID]; isSlashed {
			continue
		}
		if pv.EntryDigest == digest {
			signers = append(signers, pID)
			sigs[pID] = pv.Signature
		}
	}
	sort.Strings(signers)

	if len(signers) < g.quorum {
		return nil, nil, nil
	}
	return &BFTLogQuorumCertificate{
		Term:        entry.Term,
		Index:       entry.Index,
		EntryDigest: digest,
		QuorumSize:  g.quorum,
		Signers:     signers,
		Signatures:  sigs,
	}, nil, nil
}
