package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"sync"
	"time"
)

// LedgerBlockAnchor records a sealed double-entry ledger block's StateRoot and BlockHash in a hash-chained journal anchor log.
type LedgerBlockAnchor struct {
	BlockHeight int       `json:"block_height"`
	BlockHash   string    `json:"block_hash"`
	StateRoot   string    `json:"state_root"`
	AnchorHash  string    `json:"anchor_hash"`
	AnchoredAt  time.Time `json:"anchored_at"`
}

// LedgerAnchorRegistry maintains an append-only hash chain of anchored ledger block state roots.
type LedgerAnchorRegistry struct {
	mu      sync.RWMutex
	anchors []LedgerBlockAnchor
}

// NewLedgerAnchorRegistry creates a new LedgerAnchorRegistry.
func NewLedgerAnchorRegistry() *LedgerAnchorRegistry {
	return &LedgerAnchorRegistry{}
}

// AnchorBlock appends a sealed block's StateRoot to the hash-chained anchor registry.
func (r *LedgerAnchorRegistry) AnchorBlock(height int, blockHash, stateRoot string) LedgerBlockAnchor {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev := "0000000000000000000000000000000000000000000000000000000000000000"
	if len(r.anchors) > 0 {
		prev = r.anchors[len(r.anchors)-1].AnchorHash
	}
	sum := sha256.Sum256([]byte(prev + "|" + strconv.Itoa(height) + "|" + blockHash + "|" + stateRoot))
	anc := LedgerBlockAnchor{
		BlockHeight: height,
		BlockHash:   blockHash,
		StateRoot:   stateRoot,
		AnchorHash:  hex.EncodeToString(sum[:]),
		AnchoredAt:  time.Now().UTC(),
	}
	r.anchors = append(r.anchors, anc)
	return anc
}

// Anchors returns a copy of all recorded LedgerBlockAnchors.
func (r *LedgerAnchorRegistry) Anchors() []LedgerBlockAnchor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]LedgerBlockAnchor, len(r.anchors))
	copy(out, r.anchors)
	return out
}
