package gossip

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"slices"
	"sort"
	"sync"
	"time"
)

var (
	// ErrStoreFull indicates AntiEntropyStore reached its configured MaxEntries capacity for live/tombstone records.
	ErrStoreFull = errors.New("gossip: anti-entropy store capacity exceeded")
	// ErrPayloadTooLarge indicates a key, value, UDP datagram, or TCP stream frame exceeded configured byte bounds.
	ErrPayloadTooLarge = errors.New("gossip: payload exceeds configured byte limit")
	// ErrInvalidDatagram indicates a truncated, corrupt, or unsupported wire packet.
	ErrInvalidDatagram = errors.New("gossip: malformed or unsupported wire packet")
	// ErrAuthFailed indicates constant-time HMAC-SHA256 cluster authentication failed.
	ErrAuthFailed = errors.New("gossip: cluster HMAC-SHA256 authentication failed")
	// ErrAgentClosed indicates an operation was attempted on a stopped or unstarted ClusterAgent.
	ErrAgentClosed = errors.New("gossip: cluster agent is not running")
	// ErrProbeTimeout indicates both direct PING and indirect PING-REQ(k) probes timed out.
	ErrProbeTimeout = errors.New("gossip: direct and indirect SWIM probes timed out")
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

// Forget removes tracked heartbeat history for peerID when a dead node is reaped.
func (d *PhiAccrualDetector) Forget(peerID string) {
	d.mu.Lock()
	delete(d.lastTimeMs, peerID)
	delete(d.intervalsMs, peerID)
	d.mu.Unlock()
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
// 2. SWIM Epidemic Membership, Suspicion Window & Incarnation Refutation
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
	TCPAddr     string       `json:"tcp_addr,omitempty"`
	Status      MemberStatus `json:"status"`
	Incarnation uint64       `json:"incarnation"`
}

// GossipUpdate is a piggybacked membership state transition.
type GossipUpdate struct {
	NodeID      string       `json:"node_id"`
	Addr        string       `json:"addr"`
	TCPAddr     string       `json:"tcp_addr,omitempty"`
	Status      MemberStatus `json:"status"`
	Incarnation uint64       `json:"incarnation"`
	Transmits   int          `json:"transmits"`
}

// SWIMConfig configures suspicion timeouts, dead-peer retention, and membership listeners for SWIMNode.
type SWIMConfig struct {
	SelfTCPAddr    string
	MaxTransmits   int
	SuspectTimeout time.Duration
	DeadRetention  time.Duration
	OnChange       func(Member)
}

// SWIMNode manages SWIM membership state, incarnation numbers, suspicion timers, and infection piggyback queues.
type SWIMNode struct {
	mu             sync.RWMutex
	selfID         string
	selfAddr       string
	selfTCPAddr    string
	incarnation    uint64
	maxTransmits   int
	suspectTimeout time.Duration
	deadRetention  time.Duration
	onChange       func(Member)
	onPeerReaped   func(string)
	members        map[string]Member
	updates        map[string]*GossipUpdate
	suspectSince   map[string]time.Time
	deadSince      map[string]time.Time
	probeCursor    int
}

// NewSWIMNode creates a SWIM protocol membership node with default suspicion timeout (1.5s).
func NewSWIMNode(selfID, selfAddr string, maxTransmits int) *SWIMNode {
	return NewSWIMNodeWithConfig(selfID, selfAddr, SWIMConfig{
		MaxTransmits:   maxTransmits,
		SuspectTimeout: 1500 * time.Millisecond,
	})
}

// NewSWIMNodeWithConfig creates a SWIM protocol membership node with explicit timing and listener configuration.
func NewSWIMNodeWithConfig(selfID, selfAddr string, cfg SWIMConfig) *SWIMNode {
	if cfg.MaxTransmits <= 0 {
		cfg.MaxTransmits = 3
	}
	if cfg.SuspectTimeout <= 0 {
		cfg.SuspectTimeout = 1500 * time.Millisecond
	}
	n := &SWIMNode{
		selfID:         selfID,
		selfAddr:       selfAddr,
		selfTCPAddr:    cfg.SelfTCPAddr,
		incarnation:    1,
		maxTransmits:   cfg.MaxTransmits,
		suspectTimeout: cfg.SuspectTimeout,
		deadRetention:  cfg.DeadRetention,
		onChange:       cfg.OnChange,
		members:        make(map[string]Member),
		updates:        make(map[string]*GossipUpdate),
		suspectSince:   make(map[string]time.Time),
		deadSince:      make(map[string]time.Time),
	}
	selfMem := Member{
		NodeID:      selfID,
		Addr:        selfAddr,
		TCPAddr:     cfg.SelfTCPAddr,
		Status:      StatusAlive,
		Incarnation: 1,
	}
	n.members[selfID] = selfMem
	n.enqueueLocked(GossipUpdate{
		NodeID:      selfID,
		Addr:        selfAddr,
		TCPAddr:     cfg.SelfTCPAddr,
		Status:      StatusAlive,
		Incarnation: 1,
	})
	return n
}

// Self returns this node's current Member descriptor.
func (n *SWIMNode) Self() Member {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.members[n.selfID]
}

// SetSelfAddresses updates this node's bound UDP and TCP addresses (useful when binding port :0) and bumps incarnation if already advertised.
func (n *SWIMNode) SetSelfAddresses(udpAddr, tcpAddr string) {
	n.mu.Lock()
	n.selfAddr = udpAddr
	n.selfTCPAddr = tcpAddr
	mem := Member{
		NodeID:      n.selfID,
		Addr:        udpAddr,
		TCPAddr:     tcpAddr,
		Status:      StatusAlive,
		Incarnation: n.incarnation,
	}
	n.members[n.selfID] = mem
	n.enqueueLocked(GossipUpdate{
		NodeID:      n.selfID,
		Addr:        udpAddr,
		TCPAddr:     tcpAddr,
		Status:      StatusAlive,
		Incarnation: n.incarnation,
	})
	n.mu.Unlock()
}

// ApplyUpdate applies a SWIM membership transition using SWIM's incarnation precedence rules:
//   - If update is about self and marks self SUSPECT, self refutes by incrementing its incarnation and broadcasting ALIVE.
//   - For other nodes:
//   - Higher incarnation always wins.
//   - At equal incarnation: DEAD > SUSPECT > ALIVE.
func (n *SWIMNode) ApplyUpdate(u GossipUpdate) bool {
	return n.ApplyUpdateAt(u, time.Now().UTC())
}

// ApplyUpdateAt applies a SWIM membership transition stamped at now for deterministic suspicion timers.
func (n *SWIMNode) ApplyUpdateAt(u GossipUpdate, now time.Time) bool {
	if u.NodeID == "" {
		return false
	}
	var changed *Member
	var cb func(Member)

	n.mu.Lock()
	cb = n.onChange
	if u.NodeID == n.selfID {
		if (u.Status == StatusSuspect || u.Status == StatusDead) && u.Incarnation >= n.incarnation {
			n.incarnation = u.Incarnation + 1
			selfMem := Member{
				NodeID:      n.selfID,
				Addr:        n.selfAddr,
				TCPAddr:     n.selfTCPAddr,
				Status:      StatusAlive,
				Incarnation: n.incarnation,
			}
			n.members[n.selfID] = selfMem
			n.enqueueLocked(GossipUpdate{
				NodeID:      n.selfID,
				Addr:        n.selfAddr,
				TCPAddr:     n.selfTCPAddr,
				Status:      StatusAlive,
				Incarnation: n.incarnation,
			})
			changed = &selfMem
			n.mu.Unlock()
			if cb != nil && changed != nil {
				cb(*changed)
			}
			return true
		}
		n.mu.Unlock()
		return false
	}

	cur, exists := n.members[u.NodeID]
	if !exists || overrides(u.Status, u.Incarnation, cur.Status, cur.Incarnation) {
		addr := u.Addr
		if addr == "" && exists {
			addr = cur.Addr
		}
		tcpAddr := u.TCPAddr
		if tcpAddr == "" && exists {
			tcpAddr = cur.TCPAddr
		}
		next := Member{
			NodeID:      u.NodeID,
			Addr:        addr,
			TCPAddr:     tcpAddr,
			Status:      u.Status,
			Incarnation: u.Incarnation,
		}
		n.members[u.NodeID] = next
		switch u.Status {
		case StatusAlive:
			delete(n.suspectSince, u.NodeID)
			delete(n.deadSince, u.NodeID)
		case StatusSuspect:
			if _, already := n.suspectSince[u.NodeID]; !already || cur.Status != StatusSuspect {
				n.suspectSince[u.NodeID] = now
			}
			delete(n.deadSince, u.NodeID)
		case StatusDead:
			delete(n.suspectSince, u.NodeID)
			n.deadSince[u.NodeID] = now
		}
		u.Addr = addr
		u.TCPAddr = tcpAddr
		n.enqueueLocked(u)
		changed = &next
		n.mu.Unlock()
		if cb != nil {
			cb(*changed)
		}
		return true
	}
	// Backfill newly discovered TCPAddr without changing SWIM state
	if exists && cur.TCPAddr == "" && u.TCPAddr != "" {
		cur.TCPAddr = u.TCPAddr
		n.members[u.NodeID] = cur
	}
	n.mu.Unlock()
	return false
}

// MarkSuspect transitions a currently ALIVE peer to SUSPECT at its current incarnation and starts its suspicion timer.
func (n *SWIMNode) MarkSuspect(nodeID string, now time.Time) bool {
	n.mu.RLock()
	cur, ok := n.members[nodeID]
	n.mu.RUnlock()
	if !ok || nodeID == n.selfID || cur.Status != StatusAlive {
		return false
	}
	return n.ApplyUpdateAt(GossipUpdate{
		NodeID:      cur.NodeID,
		Addr:        cur.Addr,
		TCPAddr:     cur.TCPAddr,
		Status:      StatusSuspect,
		Incarnation: cur.Incarnation,
	}, now)
}

// SweepTimeouts promotes expired SUSPECT peers to DEAD and reaps DEAD entries older than DeadRetention (when > 0).
func (n *SWIMNode) SweepTimeouts(now time.Time) []GossipUpdate {
	var transitions []GossipUpdate
	var callbacks []Member
	var reaped []string

	n.mu.Lock()
	cb := n.onChange
	reapFn := n.onPeerReaped
	for id, since := range n.suspectSince {
		mem, ok := n.members[id]
		if !ok || mem.Status != StatusSuspect {
			delete(n.suspectSince, id)
			continue
		}
		if now.Sub(since) >= n.suspectTimeout {
			delete(n.suspectSince, id)
			mem.Status = StatusDead
			n.members[id] = mem
			n.deadSince[id] = now
			upd := GossipUpdate{
				NodeID:      mem.NodeID,
				Addr:        mem.Addr,
				TCPAddr:     mem.TCPAddr,
				Status:      StatusDead,
				Incarnation: mem.Incarnation,
			}
			n.enqueueLocked(upd)
			transitions = append(transitions, upd)
			callbacks = append(callbacks, mem)
		}
	}
	if n.deadRetention > 0 {
		for id, since := range n.deadSince {
			if id == n.selfID {
				continue
			}
			if now.Sub(since) >= n.deadRetention {
				delete(n.deadSince, id)
				delete(n.members, id)
				reaped = append(reaped, id)
			}
		}
	}
	n.mu.Unlock()

	if reapFn != nil {
		for _, id := range reaped {
			reapFn(id)
		}
	}
	if cb != nil {
		for _, m := range callbacks {
			cb(m)
		}
	}
	return transitions
}

// Leave produces and enqueues an authoritative DEAD update at incarnation+1 for graceful cluster departure.
func (n *SWIMNode) Leave() GossipUpdate {
	n.mu.Lock()
	n.incarnation++
	upd := GossipUpdate{
		NodeID:      n.selfID,
		Addr:        n.selfAddr,
		TCPAddr:     n.selfTCPAddr,
		Status:      StatusDead,
		Incarnation: n.incarnation,
	}
	mem := n.members[n.selfID]
	mem.Status = StatusDead
	mem.Incarnation = n.incarnation
	n.members[n.selfID] = mem
	n.enqueueLocked(upd)
	n.mu.Unlock()
	return upd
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

func (n *SWIMNode) sortedPendingUpdatesLocked() []*GossipUpdate {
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
	return list
}

// SelectPiggyback selects up to limit pending gossip updates prioritized by lowest transmit count,
// incrementing their transmit counters and pruning updates that reach maxTransmits.
func (n *SWIMNode) SelectPiggyback(limit int) []GossipUpdate {
	selected, _ := n.SelectPiggybackFitting(limit, nil)
	return selected
}

// SelectPiggybackFitting selects up to limit pending gossip updates while ensuring fits(selected) returns true
// (for example, enforcing UDP MaxDatagramBytes MTU limits without consuming transmit counts on trimmed updates).
func (n *SWIMNode) SelectPiggybackFitting(limit int, fits func([]GossipUpdate) bool) ([]GossipUpdate, int) {
	n.mu.Lock()
	defer n.mu.Unlock()

	if limit <= 0 || len(n.updates) == 0 {
		return nil, 0
	}
	list := n.sortedPendingUpdatesLocked()
	if limit > len(list) {
		limit = len(list)
	}
	candidate := make([]GossipUpdate, limit)
	for i := 0; i < limit; i++ {
		cp := *list[i]
		cp.Transmits++
		candidate[i] = cp
	}

	keep := limit
	if fits != nil {
		for keep > 0 && !fits(candidate[:keep]) {
			keep--
		}
	}
	trimmed := limit - keep
	if keep == 0 {
		return nil, trimmed
	}

	for i := 0; i < keep; i++ {
		u := list[i]
		u.Transmits++
		if u.Transmits >= n.maxTransmits {
			delete(n.updates, u.NodeID)
		}
	}
	return candidate[:keep], trimmed
}

// NextProbeTarget selects the next non-DEAD peer in round-robin order for SWIM failure detection.
func (n *SWIMNode) NextProbeTarget() (Member, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()

	peers := make([]Member, 0, len(n.members))
	for _, m := range n.members {
		if m.NodeID != n.selfID && m.Status != StatusDead && m.Addr != "" {
			peers = append(peers, m)
		}
	}
	if len(peers) == 0 {
		return Member{}, false
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].NodeID < peers[j].NodeID })
	target := peers[n.probeCursor%len(peers)]
	n.probeCursor++
	return target, true
}

// SelectIndirectRelays returns up to k non-DEAD peers excluding self and excludeNodeID.
func (n *SWIMNode) SelectIndirectRelays(excludeNodeID string, k int) []Member {
	if k <= 0 {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()

	peers := make([]Member, 0, len(n.members))
	for _, m := range n.members {
		if m.NodeID == n.selfID || m.NodeID == excludeNodeID || m.Status == StatusDead || m.Addr == "" {
			continue
		}
		peers = append(peers, m)
	}
	if len(peers) == 0 {
		return nil
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].NodeID < peers[j].NodeID })
	if k >= len(peers) {
		return peers
	}
	out := make([]Member, 0, k)
	start := n.probeCursor % len(peers)
	for i := 0; i < k; i++ {
		out = append(out, peers[(start+i)%len(peers)])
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
// 3. Incremental Dirty-Bucket SHA-256 Merkle Anti-Entropy State Store
// ============================================================================

const MerkleBucketCount = 16

// StateEntry represents a Last-Write-Wins (LWW) replicated key-value entry or deletion tombstone.
type StateEntry struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	TimestampNs int64  `json:"timestamp_ns"`
	OriginNode  string `json:"origin_node"`
	Deleted     bool   `json:"deleted,omitempty"`
}

// MerkleDigest is a 16-bucket SHA-256 Merkle summary of an AntiEntropyStore.
type MerkleDigest struct {
	RootHash   string                    `json:"root_hash"`
	BucketHash [MerkleBucketCount]string `json:"bucket_hash"`
}

// AntiEntropyOptions configures capacity bounds for AntiEntropyStore.
type AntiEntropyOptions struct {
	MaxEntries    int
	MaxKeyBytes   int
	MaxValueBytes int
}

// AntiEntropyStore maintains LWW key-value state partitioned into 16 deterministic Merkle buckets
// with incremental dirty-bucket digest caching and tombstoned deletions.
type AntiEntropyStore struct {
	mu              sync.RWMutex
	nodeID          string
	opts            AntiEntropyOptions
	totalRecords    int
	tombstones      int
	bucketEntries   [MerkleBucketCount]map[string]StateEntry
	bucketScratch   [MerkleBucketCount][]StateEntry
	hashScratch     []byte
	bucketDirty     [MerkleBucketCount]bool
	cachedBucketRaw [MerkleBucketCount][32]byte
	cachedBucketHex [MerkleBucketCount]string
	cachedRoot      string
	rootDirty       bool
}

// NewAntiEntropyStore creates a new LWW anti-entropy state store for nodeID.
func NewAntiEntropyStore(nodeID string) *AntiEntropyStore {
	return NewAntiEntropyStoreWithOptions(nodeID, AntiEntropyOptions{})
}

// NewAntiEntropyStoreWithOptions creates a bounded LWW anti-entropy state store for nodeID.
func NewAntiEntropyStoreWithOptions(nodeID string, opts AntiEntropyOptions) *AntiEntropyStore {
	s := &AntiEntropyStore{
		nodeID:    nodeID,
		opts:      opts,
		rootDirty: true,
	}
	for b := 0; b < MerkleBucketCount; b++ {
		s.bucketEntries[b] = make(map[string]StateEntry)
		s.bucketDirty[b] = true
	}
	return s
}

func bucketForKey(key string) int {
	var stackBuf [128]byte
	if len(key) <= len(stackBuf) {
		n := copy(stackBuf[:], key)
		sum := sha256.Sum256(stackBuf[:n])
		return int(sum[0] & 0x0F)
	}
	sum := sha256.Sum256([]byte(key))
	return int(sum[0] & 0x0F)
}

// Put writes or updates a key with LWW timestamp precedence.
func (s *AntiEntropyStore) Put(key, value string, timestampNs int64) {
	_ = s.PutChecked(key, value, timestampNs)
}

// PutChecked writes or updates a key with LWW timestamp precedence, enforcing configured byte and entry limits.
func (s *AntiEntropyStore) PutChecked(key, value string, timestampNs int64) error {
	if s.opts.MaxKeyBytes > 0 && len(key) > s.opts.MaxKeyBytes {
		return ErrPayloadTooLarge
	}
	if s.opts.MaxValueBytes > 0 && len(value) > s.opts.MaxValueBytes {
		return ErrPayloadTooLarge
	}
	b := bucketForKey(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.putEntryInBucketLocked(b, StateEntry{
		Key:         key,
		Value:       value,
		TimestampNs: timestampNs,
		OriginNode:  s.nodeID,
		Deleted:     false,
	})
	return err
}

// Delete records an LWW deletion tombstone at timestampNs so deletions replicate deterministically across peers.
func (s *AntiEntropyStore) Delete(key string, timestampNs int64) bool {
	if s.opts.MaxKeyBytes > 0 && len(key) > s.opts.MaxKeyBytes {
		return false
	}
	b := bucketForKey(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	updated, err := s.putEntryInBucketLocked(b, StateEntry{
		Key:         key,
		Value:       "",
		TimestampNs: timestampNs,
		OriginNode:  s.nodeID,
		Deleted:     true,
	})
	return err == nil && updated
}

// PruneTombstones evicts replicated deletion tombstones with TimestampNs <= cutoffTimestampNs and returns the number pruned.
func (s *AntiEntropyStore) PruneTombstones(cutoffTimestampNs int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	pruned := 0
	for b := 0; b < MerkleBucketCount; b++ {
		bm := s.bucketEntries[b]
		for k, e := range bm {
			if e.Deleted && e.TimestampNs <= cutoffTimestampNs {
				delete(bm, k)
				s.totalRecords--
				s.tombstones--
				s.bucketDirty[b] = true
				s.rootDirty = true
				pruned++
			}
		}
	}
	return pruned
}

func lwwWins(candidate, current StateEntry) bool {
	if candidate.TimestampNs != current.TimestampNs {
		return candidate.TimestampNs > current.TimestampNs
	}
	if candidate.OriginNode != current.OriginNode {
		return candidate.OriginNode > current.OriginNode
	}
	if candidate.Deleted != current.Deleted {
		return candidate.Deleted
	}
	return false
}

func (s *AntiEntropyStore) putEntryInBucketLocked(b int, e StateEntry) (bool, error) {
	bm := s.bucketEntries[b]
	cur, ok := bm[e.Key]
	if !ok {
		if s.opts.MaxEntries > 0 && s.totalRecords >= s.opts.MaxEntries {
			return false, ErrStoreFull
		}
		bm[e.Key] = e
		s.totalRecords++
		if e.Deleted {
			s.tombstones++
		}
		s.bucketDirty[b] = true
		s.rootDirty = true
		return true, nil
	}
	if lwwWins(e, cur) {
		if cur.Deleted && !e.Deleted {
			s.tombstones--
		} else if !cur.Deleted && e.Deleted {
			s.tombstones++
		}
		bm[e.Key] = e
		s.bucketDirty[b] = true
		s.rootDirty = true
		return true, nil
	}
	return false, nil
}

// Get retrieves a live (non-deleted) entry by key.
func (s *AntiEntropyStore) Get(key string) (StateEntry, bool) {
	b := bucketForKey(key)
	s.mu.RLock()
	e, ok := s.bucketEntries[b][key]
	s.mu.RUnlock()
	if !ok || e.Deleted {
		return StateEntry{}, false
	}
	return e, true
}

// GetRaw retrieves an entry by key, including LWW deletion tombstones.
func (s *AntiEntropyStore) GetRaw(key string) (StateEntry, bool) {
	b := bucketForKey(key)
	s.mu.RLock()
	e, ok := s.bucketEntries[b][key]
	s.mu.RUnlock()
	return e, ok
}

// Len returns the count of live (non-deleted) entries in the store.
func (s *AntiEntropyStore) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.totalRecords - s.tombstones
}

// TombstoneCount returns the count of active LWW deletion tombstones in the store.
func (s *AntiEntropyStore) TombstoneCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.tombstones
}

// ComputeDigest computes the 16-bucket SHA-256 Merkle digest of the store,
// incrementally rehashing only buckets mutated since the previous digest computation.
func (s *AntiEntropyStore) ComputeDigest() MerkleDigest {
	s.mu.RLock()
	if !s.rootDirty {
		out := MerkleDigest{
			RootHash:   s.cachedRoot,
			BucketHash: s.cachedBucketHex,
		}
		s.mu.RUnlock()
		return out
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.rootDirty {
		return MerkleDigest{
			RootHash:   s.cachedRoot,
			BucketHash: s.cachedBucketHex,
		}
	}

	for b := 0; b < MerkleBucketCount; b++ {
		if !s.bucketDirty[b] {
			continue
		}
		bm := s.bucketEntries[b]
		items := s.bucketScratch[b][:0]
		if cap(items) < len(bm) {
			items = make([]StateEntry, 0, len(bm))
		}
		for _, e := range bm {
			items = append(items, e)
		}
		slices.SortFunc(items, func(a, b StateEntry) int {
			return cmp.Compare(a.Key, b.Key)
		})

		buf := s.hashScratch[:0]
		for i := range items {
			item := &items[i]
			buf = append(buf, item.Key...)
			buf = append(buf, 0)
			if item.Deleted {
				buf = append(buf, 1, 0)
			} else {
				buf = append(buf, item.Value...)
				buf = append(buf, 0)
			}
			buf = binary.BigEndian.AppendUint64(buf, uint64(item.TimestampNs))
			buf = append(buf, item.OriginNode...)
			buf = append(buf, '\n')
		}
		sum := sha256.Sum256(buf)
		s.hashScratch = buf[:0]
		s.cachedBucketRaw[b] = sum
		s.cachedBucketHex[b] = hex.EncodeToString(sum[:])
		clear(items)
		s.bucketScratch[b] = items[:0]
		s.bucketDirty[b] = false
	}

	var rootIn [MerkleBucketCount * 32]byte
	for b := 0; b < MerkleBucketCount; b++ {
		copy(rootIn[b*32:(b+1)*32], s.cachedBucketRaw[b][:])
	}
	rootSum := sha256.Sum256(rootIn[:])
	s.cachedRoot = hex.EncodeToString(rootSum[:])
	s.rootDirty = false

	return MerkleDigest{
		RootHash:   s.cachedRoot,
		BucketHash: s.cachedBucketHex,
	}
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

// EntriesForBuckets exports all StateEntries (including tombstones) belonging to the specified bucket indices.
func (s *AntiEntropyStore) EntriesForBuckets(buckets []int) []StateEntry {
	if len(buckets) == 0 {
		return nil
	}
	var seen [MerkleBucketCount]bool
	s.mu.RLock()
	defer s.mu.RUnlock()

	total := 0
	for _, b := range buckets {
		if b >= 0 && b < MerkleBucketCount && !seen[b] {
			seen[b] = true
			total += len(s.bucketEntries[b])
		}
	}
	if total == 0 {
		return nil
	}
	out := make([]StateEntry, 0, total)
	for b := 0; b < MerkleBucketCount; b++ {
		if !seen[b] {
			continue
		}
		for _, e := range s.bucketEntries[b] {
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
	if len(remoteEntries) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	updated := 0
	for _, e := range remoteEntries {
		if s.opts.MaxKeyBytes > 0 && len(e.Key) > s.opts.MaxKeyBytes {
			continue
		}
		if !e.Deleted && s.opts.MaxValueBytes > 0 && len(e.Value) > s.opts.MaxValueBytes {
			continue
		}
		b := bucketForKey(e.Key)
		if ok, err := s.putEntryInBucketLocked(b, e); err == nil && ok {
			updated++
		}
	}
	return updated
}
