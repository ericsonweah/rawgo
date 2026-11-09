package gossip

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"sort"
	"sync"
)

// ============================================================================
// 1. Hayashibara Phi-Accrual Adaptive Failure Detector
// ============================================================================

// PhiAccrualDetector tracks heartbeat inter-arrival intervals per peer and computes
// Hayashibara's suspicion level: phi(t_now) = -log10(P_later(t_now - t_last)).
type PhiAccrualDetector struct {
	mu          sync.RWMutex
	windowSize  int
	minStdDevMs float64
	lastTimeMs  map[string]int64
	intervalsMs map[string][]float64
}

// NewPhiAccrualDetector creates a Phi-Accrual failure detector with a sliding window of heartbeat intervals.
func NewPhiAccrualDetector(windowSize int, minStdDevMs float64) *PhiAccrualDetector {
	if windowSize <= 2 {
		windowSize = 32
	}
	if minStdDevMs <= 0 {
		minStdDevMs = 10.0
	}
	return &PhiAccrualDetector{
		windowSize:  windowSize,
		minStdDevMs: minStdDevMs,
		lastTimeMs:  make(map[string]int64),
		intervalsMs: make(map[string][]float64),
	}
}

// RecordHeartbeat records a heartbeat arrival at timestampMs for peerID.
func (d *PhiAccrualDetector) RecordHeartbeat(peerID string, timestampMs int64) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if prev, ok := d.lastTimeMs[peerID]; ok && timestampMs > prev {
		delta := float64(timestampMs - prev)
		win := append(d.intervalsMs[peerID], delta)
		if len(win) > d.windowSize {
			win = win[len(win)-d.windowSize:]
		}
		d.intervalsMs[peerID] = win
	}
	d.lastTimeMs[peerID] = timestampMs
}

// Phi computes the suspicion level for peerID at nowMs.
func (d *PhiAccrualDetector) Phi(peerID string, nowMs int64) float64 {
	d.mu.RLock()
	defer d.mu.RUnlock()

	last, ok := d.lastTimeMs[peerID]
	if !ok {
		return 0.0
	}
	win := d.intervalsMs[peerID]
	if len(win) == 0 {
		return 0.0
	}
	elapsed := float64(nowMs - last)
	if elapsed <= 0 {
		return 0.0
	}

	mean := 0.0
	for _, v := range win {
		mean += v
	}
	mean /= float64(len(win))

	variance := 0.0
	for _, v := range win {
		diff := v - mean
		variance += diff * diff
	}
	variance /= float64(len(win))
	stdDev := math.Sqrt(variance)
	if stdDev < d.minStdDevMs {
		stdDev = d.minStdDevMs
	}

	// P_later(t) = 0.5 * erfc((t - mean) / (stdDev * sqrt(2)))
	z := (elapsed - mean) / (stdDev * math.Sqrt2)
	pLater := 0.5 * math.Erfc(z)
	if pLater <= 1e-100 {
		return 100.0
	}
	return -math.Log10(pLater)
}

// ============================================================================
// 2. SWIM Epidemic Membership & Incarnation Suspicion Refutation
// ============================================================================

// MemberStatus represents the SWIM lifecycle state of a cluster peer.
type MemberStatus string

const (
	StatusAlive   MemberStatus = "ALIVE"
	StatusSuspect MemberStatus = "SUSPECT"
	StatusDead    MemberStatus = "DEAD"
)

// Member represents a peer in the SWIM membership table.
type Member struct {
	NodeID      string       `json:"node_id"`
	Addr        string       `json:"addr"`
	Status      MemberStatus `json:"status"`
	Incarnation uint64       `json:"incarnation"`
}

// GossipUpdate is a piggybacked membership state transition.
type GossipUpdate struct {
	NodeID      string       `json:"node_id"`
	Addr        string       `json:"addr"`
	Status      MemberStatus `json:"status"`
	Incarnation uint64       `json:"incarnation"`
	Transmits   int          `json:"transmits"`
}

// SWIMNode manages SWIM membership state, incarnation numbers, and infection-style piggyback queues.
type SWIMNode struct {
	mu           sync.RWMutex
	selfID       string
	selfAddr     string
	incarnation  uint64
	maxTransmits int
	members      map[string]Member
	updates      map[string]*GossipUpdate
}

// NewSWIMNode creates a SWIM protocol membership node.
func NewSWIMNode(selfID, selfAddr string, maxTransmits int) *SWIMNode {
	if maxTransmits <= 0 {
		maxTransmits = 3
	}
	n := &SWIMNode{
		selfID:       selfID,
		selfAddr:     selfAddr,
		incarnation:  1,
		maxTransmits: maxTransmits,
		members:      make(map[string]Member),
		updates:      make(map[string]*GossipUpdate),
	}
	n.members[selfID] = Member{
		NodeID:      selfID,
		Addr:        selfAddr,
		Status:      StatusAlive,
		Incarnation: 1,
	}
	return n
}

// ApplyUpdate applies a SWIM membership transition using SWIM's incarnation precedence rules:
//   - If update is about self and marks self SUSPECT, self refutes by incrementing its incarnation and broadcasting ALIVE!
//   - For other nodes:
//     - Higher incarnation always wins.
//     - At equal incarnation: DEAD > SUSPECT > ALIVE.
func (n *SWIMNode) ApplyUpdate(u GossipUpdate) bool {
	n.mu.Lock()
	defer n.mu.Unlock()

	if u.NodeID == n.selfID {
		if u.Status == StatusSuspect && u.Incarnation >= n.incarnation {
			n.incarnation = u.Incarnation + 1
			selfMem := Member{
				NodeID:      n.selfID,
				Addr:        n.selfAddr,
				Status:      StatusAlive,
				Incarnation: n.incarnation,
			}
			n.members[n.selfID] = selfMem
			n.enqueueLocked(GossipUpdate{
				NodeID:      n.selfID,
				Addr:        n.selfAddr,
				Status:      StatusAlive,
				Incarnation: n.incarnation,
			})
			return true
		}
		return false
	}

	cur, exists := n.members[u.NodeID]
	if !exists || overrides(u.Status, u.Incarnation, cur.Status, cur.Incarnation) {
		n.members[u.NodeID] = Member{
			NodeID:      u.NodeID,
			Addr:        u.Addr,
			Status:      u.Status,
			Incarnation: u.Incarnation,
		}
		n.enqueueLocked(u)
		return true
	}
	return false
}

func statusRank(s MemberStatus) int {
	switch s {
	case StatusAlive:
		return 1
	case StatusSuspect:
		return 2
	case StatusDead:
		return 3
	default:
		return 0
	}
}

func overrides(newStatus MemberStatus, newInc uint64, curStatus MemberStatus, curInc uint64) bool {
	if newInc > curInc {
		return true
	}
	if newInc < curInc {
		return false
	}
	return statusRank(newStatus) > statusRank(curStatus)
}

func (n *SWIMNode) enqueueLocked(u GossipUpdate) {
	u.Transmits = 0
	n.updates[u.NodeID] = &u
}

// SelectPiggyback selects up to limit pending gossip updates prioritized by lowest transmit count,
// incrementing their transmit counters and pruning updates that reach maxTransmits.
func (n *SWIMNode) SelectPiggyback(limit int) []GossipUpdate {
	n.mu.Lock()
	defer n.mu.Unlock()

	if limit <= 0 || len(n.updates) == 0 {
		return nil
	}
	list := make([]*GossipUpdate, 0, len(n.updates))
	for _, u := range n.updates {
		list = append(list, u)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Transmits != list[j].Transmits {
			return list[i].Transmits < list[j].Transmits
		}
		return list[i].NodeID < list[j].NodeID
	})
	if limit > len(list) {
		limit = len(list)
	}
	out := make([]GossipUpdate, 0, limit)
	for i := 0; i < limit; i++ {
		u := list[i]
		u.Transmits++
		out = append(out, *u)
		if u.Transmits >= n.maxTransmits {
			delete(n.updates, u.NodeID)
		}
	}
	return out
}

// Members returns a sorted snapshot of the cluster membership table.
func (n *SWIMNode) Members() []Member {
	n.mu.RLock()
	defer n.mu.RUnlock()
	out := make([]Member, 0, len(n.members))
	for _, m := range n.members {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].NodeID < out[j].NodeID
	})
	return out
}

// ============================================================================
// 3. Bucketed SHA-256 Merkle Anti-Entropy State Store
// ============================================================================

const MerkleBucketCount = 16

// StateEntry represents a Last-Write-Wins (LWW) replicated key-value entry.
type StateEntry struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	TimestampNs int64  `json:"timestamp_ns"`
	OriginNode  string `json:"origin_node"`
}

// MerkleDigest is a 16-bucket SHA-256 Merkle summary of an AntiEntropyStore.
type MerkleDigest struct {
	RootHash    string                     `json:"root_hash"`
	BucketHash  [MerkleBucketCount]string  `json:"bucket_hash"`
}

// AntiEntropyStore maintains LWW key-value state partitioned into 16 deterministic Merkle buckets.
type AntiEntropyStore struct {
	mu      sync.RWMutex
	nodeID  string
	entries map[string]StateEntry
}

// NewAntiEntropyStore creates a new LWW anti-entropy state store for nodeID.
func NewAntiEntropyStore(nodeID string) *AntiEntropyStore {
	return &AntiEntropyStore{
		nodeID:  nodeID,
		entries: make(map[string]StateEntry),
	}
}

func bucketForKey(key string) int {
	sum := sha256.Sum256([]byte(key))
	return int(sum[0] & 0x0F)
}

// Put writes or updates a key with LWW timestamp precedence.
func (s *AntiEntropyStore) Put(key, value string, timestampNs int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.putEntryLocked(StateEntry{
		Key:         key,
		Value:       value,
		TimestampNs: timestampNs,
		OriginNode:  s.nodeID,
	})
}

func (s *AntiEntropyStore) putEntryLocked(e StateEntry) bool {
	cur, ok := s.entries[e.Key]
	if !ok || e.TimestampNs > cur.TimestampNs || (e.TimestampNs == cur.TimestampNs && e.OriginNode > cur.OriginNode) {
		s.entries[e.Key] = e
		return true
	}
	return false
}

// Get retrieves an entry by key.
func (s *AntiEntropyStore) Get(key string) (StateEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[key]
	return e, ok
}

// ComputeDigest computes the 16-bucket SHA-256 Merkle digest of the store.
func (s *AntiEntropyStore) ComputeDigest() MerkleDigest {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var buckets [MerkleBucketCount][]StateEntry
	for _, e := range s.entries {
		b := bucketForKey(e.Key)
		buckets[b] = append(buckets[b], e)
	}

	var digest MerkleDigest
	rootHasher := sha256.New()
	for b := 0; b < MerkleBucketCount; b++ {
		items := buckets[b]
		sort.Slice(items, func(i, j int) bool {
			return items[i].Key < items[j].Key
		})
		bh := sha256.New()
		var tsBuf [8]byte
		for _, item := range items {
			bh.Write([]byte(item.Key))
			bh.Write([]byte{0})
			bh.Write([]byte(item.Value))
			bh.Write([]byte{0})
			binary.BigEndian.PutUint64(tsBuf[:], uint64(item.TimestampNs))
			bh.Write(tsBuf[:])
			bh.Write([]byte(item.OriginNode))
			bh.Write([]byte{'\n'})
		}
		sum := bh.Sum(nil)
		digest.BucketHash[b] = hex.EncodeToString(sum)
		rootHasher.Write(sum)
	}
	digest.RootHash = hex.EncodeToString(rootHasher.Sum(nil))
	return digest
}

// DiffBuckets returns the bucket indices (0..15) whose Merkle hashes differ between local and remote.
func (s *AntiEntropyStore) DiffBuckets(remote MerkleDigest) []int {
	local := s.ComputeDigest()
	if local.RootHash == remote.RootHash {
		return nil
	}
	var diffs []int
	for b := 0; b < MerkleBucketCount; b++ {
		if local.BucketHash[b] != remote.BucketHash[b] {
			diffs = append(diffs, b)
		}
	}
	return diffs
}

// EntriesForBuckets exports all StateEntries belonging to the specified bucket indices.
func (s *AntiEntropyStore) EntriesForBuckets(buckets []int) []StateEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	set := make(map[int]struct{}, len(buckets))
	for _, b := range buckets {
		set[b] = struct{}{}
	}
	var out []StateEntry
	for _, e := range s.entries {
		if _, ok := set[bucketForKey(e.Key)]; ok {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key < out[j].Key
	})
	return out
}

// Merge applies remote entries using LWW tie-breaking and returns the number of updated keys.
func (s *AntiEntropyStore) Merge(remoteEntries []StateEntry) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	updated := 0
	for _, e := range remoteEntries {
		if s.putEntryLocked(e) {
			updated++
		}
	}
	return updated
}
