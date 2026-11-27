package live

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// CRDTLiveEnvelope represents a real-time CRDT delta/state synchronization frame delivered over /ws/live.
type CRDTLiveEnvelope struct {
	Type         string            `json:"type"`
	Channel      string            `json:"channel"`
	DocID        string            `json:"doc_id"`
	FromNodeID   string            `json:"from_node_id"`
	VectorClock  map[string]uint64 `json:"vector_clock"`
	MerkleDigest string            `json:"merkle_digest"`
	State        map[string]any    `json:"state,omitempty"`
	OpsJSON      json.RawMessage   `json:"ops_json,omitempty"`
	SentAt       time.Time         `json:"sent_at"`
}

// CRDTLiveChannelTracker tracks per-document converged state and subscriber sessions for /ws/live CRDT channels.
type CRDTLiveChannelTracker struct {
	mu      sync.RWMutex
	docs    map[string]CRDTLiveEnvelope
	history []CRDTLiveEnvelope
}

// NewCRDTLiveChannelTracker creates a real-time CRDT convergence tracker for /ws/live.
func NewCRDTLiveChannelTracker() *CRDTLiveChannelTracker {
	return &CRDTLiveChannelTracker{
		docs: make(map[string]CRDTLiveEnvelope),
	}
}

// PublishConvergenceFrame records and normalizes a CRDT delta/state envelope for /ws/live broadcast.
func (t *CRDTLiveChannelTracker) PublishConvergenceFrame(env CRDTLiveEnvelope) CRDTLiveEnvelope {
	env.DocID = strings.TrimSpace(env.DocID)
	if env.Type == "" {
		env.Type = "crdt.convergence"
	}
	if env.Channel == "" {
		env.Channel = "crdt:" + env.DocID
	}
	if env.SentAt.IsZero() {
		env.SentAt = time.Now().UTC()
	}
	if env.MerkleDigest == "" && env.State != nil {
		raw, _ := json.Marshal(env.State)
		sum := sha256.Sum256(raw)
		env.MerkleDigest = hex.EncodeToString(sum[:])
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.docs[env.DocID] = env
	t.history = append(t.history, env)
	if len(t.history) > 256 {
		t.history = t.history[len(t.history)-256:]
	}
	return env
}

// LatestDocumentEnvelope returns the most recent converged CRDT envelope for docID.
func (t *CRDTLiveChannelTracker) LatestDocumentEnvelope(docID string) (CRDTLiveEnvelope, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	env, ok := t.docs[strings.TrimSpace(docID)]
	return env, ok
}

// RecentEnvelopes returns a copy of recent CRDT convergence envelopes.
func (t *CRDTLiveChannelTracker) RecentEnvelopes() []CRDTLiveEnvelope {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]CRDTLiveEnvelope, len(t.history))
	copy(out, t.history)
	return out
}
