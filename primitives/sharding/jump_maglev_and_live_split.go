package sharding

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Version identifies the primitives/sharding release version.
const Version = "0.2.0"

// DefaultMaglevTableSize is Google's canonical prime lookup table size M = 65537 (NSDI 2016 §3.4).
const DefaultMaglevTableSize = 65537

var (
	// ErrEmptyMaglevBackends is returned when constructing or mutating a MaglevTable leaves zero backends.
	ErrEmptyMaglevBackends = errors.New("sharding: maglev table requires at least one backend")
	// ErrInvalidMaglevTableSize is returned when an explicit Maglev table size M is < 3 or non-prime.
	ErrInvalidMaglevTableSize = errors.New("sharding: maglev table size M must be a prime integer >= 3")
	// ErrInvalidSplitKey is returned when SplitKey is outside (StartKey, EndKey).
	ErrInvalidSplitKey = errors.New("sharding: split key must lie strictly inside parent shard range")
	// ErrKeyOutOfShardRange is returned when a key falls outside the orchestrated shard keyspace.
	ErrKeyOutOfShardRange = errors.New("sharding: key outside shard range")
	// ErrInvalidSplitTransition is returned when SplitPhase transitions are invoked out of sequence.
	ErrInvalidSplitTransition = errors.New("sharding: invalid online shard split phase transition")
)

// ============================================================================
// 1. Zero-Alloc Lamping-Veach Jump Consistent Hash (int & string variants)
// ============================================================================

// JumpConsistentHashBuckets computes Lamping & Veach's O(ln N), zero-allocation consistent hash
// mapping a 64-bit key uniformly into [0, numBuckets).
func JumpConsistentHashBuckets(key uint64, numBuckets int) int {
	if numBuckets <= 1 {
		return 0
	}
	var b int64 = -1
	var j int64 = 0
	limit := int64(numBuckets)
	for j < limit {
		b = j
		key = key*2862933555777941757 + 1
		j = int64(float64(b+1) * (float64(int64(1)<<31) / float64((key>>33)+1)))
	}
	return int(b)
}

// JumpConsistentHashKey hashes an arbitrary string key with zero heap allocations and maps it
// into [0, numBuckets) via Lamping & Veach's Jump Consistent Hash.
func JumpConsistentHashKey(key string, numBuckets int) int {
	return JumpConsistentHashBuckets(hash64(key), numBuckets)
}

// ============================================================================
// 2. Google Maglev O(1) Permutation Lookup Table (M = 65537, Weighted)
// ============================================================================

// MaglevBackend specifies a physical backend node and its relative capacity weight (>= 1).
type MaglevBackend struct {
	ID     string `json:"id"`
	Weight int    `json:"weight"`
}

func isPrimeInt(n int) bool {
	if n < 2 {
		return false
	}
	if n == 2 || n == 3 {
		return true
	}
	if n%2 == 0 || n%3 == 0 {
		return false
	}
	for d := 5; d*d <= n; d += 6 {
		if n%d == 0 || n%(d+2) == 0 {
			return false
		}
	}
	return true
}

// Two independent 64-bit hashes with distinct domain-separation seeds for Maglev (offset, skip).
func maglevHashPair(nodeID string) (h1 uint64, h2 uint64) {
	h1 = uint64(0xcbf29ce484222325)
	h2 = uint64(0x84222325cbf29ce4)
	for i := 0; i < len(nodeID); i++ {
		c := uint64(nodeID[i])
		h1 ^= c
		h1 *= 0x100000001b3
		h2 ^= c + 0x9e3779b97f4a7c15
		h2 *= 0xbf58476d1ce4e5b9
	}
	// Finalizer avalanche (SplitMix64)
	h1 ^= h1 >> 30
	h1 *= 0xbf58476d1ce4e5b9
	h1 ^= h1 >> 27
	h1 *= 0x94d049bb133111eb
	h1 ^= h1 >> 31

	h2 ^= h2 >> 33
	h2 *= 0xff51afd7ed558ccd
	h2 ^= h2 >> 33
	h2 *= 0xc4ceb9fe1a85ec53
	h2 ^= h2 >> 33
	return h1, h2
}

// MaglevTable implements Google's NSDI 2016 Maglev consistent hashing lookup table
// with prime table size M (default 65537), O(1) zero-allocation lookups, minimal disruption
// on backend additions/removals, and smooth heterogeneous backend weight support.
type MaglevTable struct {
	mu        sync.RWMutex
	tableSize int
	backends  []MaglevBackend // canonically sorted by ID
	slots     []int32         // len == tableSize; slots[k] indexes into backends
}

// NewMaglevTable constructs an unweighted MaglevTable over nodes (defaulting M to 65537).
func NewMaglevTable(nodes []string, tableSize ...int) (*MaglevTable, error) {
	m := DefaultMaglevTableSize
	if len(tableSize) > 0 && tableSize[0] > 0 {
		m = tableSize[0]
	}
	backends := make([]MaglevBackend, 0, len(nodes))
	for _, n := range nodes {
		if n != "" {
			backends = append(backends, MaglevBackend{ID: n, Weight: 1})
		}
	}
	return NewWeightedMaglevTable(backends, m)
}

// NewWeightedMaglevTable constructs a MaglevTable with heterogeneous backend weights and prime size M.
func NewWeightedMaglevTable(backends []MaglevBackend, tableSize int) (*MaglevTable, error) {
	if tableSize <= 0 {
		tableSize = DefaultMaglevTableSize
	}
	if tableSize < 3 || !isPrimeInt(tableSize) {
		return nil, ErrInvalidMaglevTableSize
	}
	dedup := make(map[string]int, len(backends))
	for _, b := range backends {
		if b.ID == "" {
			continue
		}
		w := b.Weight
		if w <= 0 {
			w = 1
		}
		dedup[b.ID] = w
	}
	if len(dedup) == 0 {
		return nil, ErrEmptyMaglevBackends
	}
	t := &MaglevTable{
		tableSize: tableSize,
	}
	t.rebuildFromMapLocked(dedup)
	return t, nil
}

func (t *MaglevTable) rebuildFromMapLocked(weights map[string]int) {
	sorted := make([]MaglevBackend, 0, len(weights))
	maxWeight := 1
	for id, w := range weights {
		if w <= 0 {
			w = 1
		}
		if w > maxWeight {
			maxWeight = w
		}
		sorted = append(sorted, MaglevBackend{ID: id, Weight: w})
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ID < sorted[j].ID
	})

	n := len(sorted)
	m := uint64(t.tableSize)
	offset := make([]uint64, n)
	skip := make([]uint64, n)
	next := make([]uint64, n)
	cumWeight := make([]int, n)

	for i, b := range sorted {
		h1, h2 := maglevHashPair(b.ID)
		offset[i] = h1 % m
		skip[i] = (h2 % (m - 1)) + 1
	}

	slots := make([]int32, t.tableSize)
	for k := range slots {
		slots[k] = -1
	}

	// Populate M slots:
	// - When all weights are equal, every backend has Weight == maxWeight and claims 1 slot per round,
	//   matching Google's NSDI 2016 Algorithm 1 bit-for-bit.
	// - When weights are heterogeneous, smooth cumulative-weight turn scheduling allocates slots
	//   strictly proportional to b.Weight while preserving minimal permutation disruption.
	populated := 0
	for populated < t.tableSize {
		for i := 0; i < n && populated < t.tableSize; i++ {
			cumWeight[i] += sorted[i].Weight
			for cumWeight[i] >= maxWeight && populated < t.tableSize {
				cumWeight[i] -= maxWeight
				c := (offset[i] + next[i]*skip[i]) % m
				for slots[c] >= 0 {
					next[i]++
					c = (offset[i] + next[i]*skip[i]) % m
				}
				slots[c] = int32(i)
				next[i]++
				populated++
			}
		}
	}

	t.backends = sorted
	t.slots = slots
}

// AddNode inserts or updates a backend node (default weight 1) and atomically rebuilds the permutation table.
func (t *MaglevTable) AddNode(nodeID string, weight ...int) error {
	if nodeID == "" {
		return nil
	}
	w := 1
	if len(weight) > 0 && weight[0] > 0 {
		w = weight[0]
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	mp := make(map[string]int, len(t.backends)+1)
	for _, b := range t.backends {
		mp[b.ID] = b.Weight
	}
	mp[nodeID] = w
	t.rebuildFromMapLocked(mp)
	return nil
}

// RemoveNode removes nodeID and atomically rebuilds the permutation table.
func (t *MaglevTable) RemoveNode(nodeID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	mp := make(map[string]int, len(t.backends))
	for _, b := range t.backends {
		if b.ID != nodeID {
			mp[b.ID] = b.Weight
		}
	}
	if len(mp) == 0 {
		return ErrEmptyMaglevBackends
	}
	t.rebuildFromMapLocked(mp)
	return nil
}

// Lookup maps key to its assigned backend ID in O(1) time with 0 heap allocations.
func (t *MaglevTable) Lookup(key string) string {
	return t.LookupHash(hash64(key))
}

// LookupHash maps a pre-hashed 64-bit key to its assigned backend ID in O(1) time with 0 allocations.
func (t *MaglevTable) LookupHash(h uint64) string {
	t.mu.RLock()
	if len(t.slots) == 0 {
		t.mu.RUnlock()
		return ""
	}
	idx := t.slots[h%uint64(len(t.slots))]
	out := t.backends[idx].ID
	t.mu.RUnlock()
	return out
}

// TableSize returns the prime slot count M of the Maglev table.
func (t *MaglevTable) TableSize() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.tableSize
}

// SlotDistribution returns the exact slot count assigned to each backend across the M-entry table.
func (t *MaglevTable) SlotDistribution() map[string]int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	dist := make(map[string]int, len(t.backends))
	for _, idx := range t.slots {
		dist[t.backends[idx].ID]++
	}
	return dist
}

// DisruptionRatio measures the fraction of slots in [0, M) that map to a different backend
// between t and other (requires identical tableSize M).
func (t *MaglevTable) DisruptionRatio(other *MaglevTable) (float64, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	other.mu.RLock()
	defer other.mu.RUnlock()
	if t.tableSize != other.tableSize || t.tableSize == 0 {
		return 0, fmt.Errorf("sharding: mismatched maglev table sizes (%d vs %d)", t.tableSize, other.tableSize)
	}
	changed := 0
	for k := 0; k < t.tableSize; k++ {
		b1 := t.backends[t.slots[k]].ID
		b2 := other.backends[other.slots[k]].ID
		if b1 != b2 {
			changed++
		}
	}
	return float64(changed) / float64(t.tableSize), nil
}

// ============================================================================
// 3. Zero-Downtime Online Shard Range-Split & Dual-Write State Machine
// ============================================================================

// SplitPhase enumerates the 4 deterministic states of an online zero-downtime shard range split.
type SplitPhase string

const (
	// SplitPhaseReadOld routes all reads and writes exclusively to the parent shard.
	SplitPhaseReadOld SplitPhase = "READ_OLD"
	// SplitPhaseBackfillShadow serves reads from parent, writes to parent + CDC delta log,
	// and copies historical snapshot batches into Left/Right shadow child shards.
	SplitPhaseBackfillShadow SplitPhase = "BACKFILL_SHADOW"
	// SplitPhaseDualWriteCatchup dual-writes every live mutation synchronously to parent + target child
	// while replaying any remaining CDC delta log entries from BACKFILL_SHADOW.
	SplitPhaseDualWriteCatchup SplitPhase = "DUAL_WRITE_CATCHUP"
	// SplitPhaseAtomicCutover routes 100% of reads and writes directly to LeftShard ([Start, Split))
	// and RightShard ([Split, End)), retiring the parent shard with zero lost or duplicate writes.
	SplitPhaseAtomicCutover SplitPhase = "ATOMIC_CUTOVER"
)

// VersionedRecord stores a value, optional integer counter, tombstone marker, and causal LSN sequence.
type VersionedRecord struct {
	Value     []byte `json:"value,omitempty"`
	Counter   int64  `json:"counter"`
	Seq       uint64 `json:"seq"`
	Tombstone bool   `json:"tombstone"`
}

func cloneRecord(r VersionedRecord) VersionedRecord {
	var cp []byte
	if r.Value != nil {
		cp = make([]byte, len(r.Value))
		copy(cp, r.Value)
	}
	return VersionedRecord{
		Value:     cp,
		Counter:   r.Counter,
		Seq:       r.Seq,
		Tombstone: r.Tombstone,
	}
}

// RangeShard is an in-memory MVCC/LSN-guarded range partition owning [StartKey, EndKey)
// (an empty EndKey denotes +infinity).
type RangeShard struct {
	ID       string
	StartKey string
	EndKey   string

	mu   sync.RWMutex
	data map[string]VersionedRecord
}

// NewRangeShard constructs a range shard for [startKey, endKey).
func NewRangeShard(id, startKey, endKey string) *RangeShard {
	return &RangeShard{
		ID:       id,
		StartKey: startKey,
		EndKey:   endKey,
		data:     make(map[string]VersionedRecord),
	}
}

// ContainsKey reports whether key belongs to [StartKey, EndKey).
func (s *RangeShard) ContainsKey(key string) bool {
	if key < s.StartKey {
		return false
	}
	if s.EndKey != "" && key >= s.EndKey {
		return false
	}
	return true
}

func (s *RangeShard) getRecord(key string) (VersionedRecord, bool) {
	s.mu.RLock()
	rec, ok := s.data[key]
	if ok {
		rec = cloneRecord(rec)
	}
	s.mu.RUnlock()
	return rec, ok
}

func (s *RangeShard) applyIfNewer(key string, incoming VersionedRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, exists := s.data[key]; exists && cur.Seq >= incoming.Seq {
		return false
	}
	s.data[key] = cloneRecord(incoming)
	return true
}

// LiveSnapshot returns a deep copy of all non-tombstoned records currently stored in the shard.
func (s *RangeShard) LiveSnapshot() map[string]VersionedRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]VersionedRecord, len(s.data))
	for k, v := range s.data {
		if !v.Tombstone {
			out[k] = cloneRecord(v)
		}
	}
	return out
}

func (s *RangeShard) fullRawSnapshot() map[string]VersionedRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]VersionedRecord, len(s.data))
	for k, v := range s.data {
		out[k] = cloneRecord(v)
	}
	return out
}

type cdcDelta struct {
	key string
	rec VersionedRecord
}

type dedupOutcome struct {
	seq     uint64
	counter int64
}

// SplitCutoverReport summarizes an online shard split execution and parity verification at ATOMIC_CUTOVER.
type SplitCutoverReport struct {
	Phase              SplitPhase `json:"phase"`
	SplitKey           string     `json:"split_key"`
	BackfilledKeys     int        `json:"backfilled_keys"`
	CDCReplayedEntries int        `json:"cdc_replayed_entries"`
	LeftLiveKeys       int        `json:"left_live_keys"`
	RightLiveKeys      int        `json:"right_live_keys"`
	CutoverSeq         uint64     `json:"cutover_seq"`
	ParityVerified     bool       `json:"parity_verified"`
}

// ShardSplitOrchestrator coordinates a zero-downtime live range split of ParentShard at SplitKey
// into LeftShard ([StartKey, SplitKey)) and RightShard ([SplitKey, EndKey)) across:
//
//	READ_OLD -> BACKFILL_SHADOW -> DUAL_WRITE_CATCHUP -> ATOMIC_CUTOVER
type ShardSplitOrchestrator struct {
	mu          sync.RWMutex
	phase       SplitPhase
	splitKey    string
	batchSize   int
	seq         uint64
	parent      *RangeShard
	left        *RangeShard
	right       *RangeShard
	cdcQueue    []cdcDelta
	dedupLedger map[string]dedupOutcome

	backfilledKeys     int
	cdcReplayedEntries int
}

// NewShardSplitOrchestrator creates an online shard range-split state machine starting in READ_OLD.
func NewShardSplitOrchestrator(parent *RangeShard, splitKey string, leftID, rightID string, batchSize int) (*ShardSplitOrchestrator, error) {
	if parent == nil || splitKey <= parent.StartKey || (parent.EndKey != "" && splitKey >= parent.EndKey) {
		return nil, ErrInvalidSplitKey
	}
	if batchSize <= 0 {
		batchSize = 64
	}
	return &ShardSplitOrchestrator{
		phase:       SplitPhaseReadOld,
		splitKey:    splitKey,
		batchSize:   batchSize,
		parent:      parent,
		left:        NewRangeShard(leftID, parent.StartKey, splitKey),
		right:       NewRangeShard(rightID, splitKey, parent.EndKey),
		dedupLedger: make(map[string]dedupOutcome),
	}, nil
}

// Phase returns the current SplitPhase.
func (o *ShardSplitOrchestrator) Phase() SplitPhase {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.phase
}

// ChildShards returns the Left ([StartKey, SplitKey)) and Right ([SplitKey, EndKey)) child shards.
func (o *ShardSplitOrchestrator) ChildShards() (left, right *RangeShard) {
	return o.left, o.right
}

func (o *ShardSplitOrchestrator) targetChild(key string) *RangeShard {
	if key < o.splitKey {
		return o.left
	}
	return o.right
}

// Get performs a linearizable key lookup routed according to the current SplitPhase:
//   - READ_OLD, BACKFILL_SHADOW, DUAL_WRITE_CATCHUP -> ParentShard
//   - ATOMIC_CUTOVER                                -> LeftShard or RightShard
func (o *ShardSplitOrchestrator) Get(key string) ([]byte, bool, error) {
	if !o.parent.ContainsKey(key) {
		return nil, false, ErrKeyOutOfShardRange
	}
	o.mu.RLock()
	phase := o.phase
	var rec VersionedRecord
	var ok bool
	if phase == SplitPhaseAtomicCutover {
		rec, ok = o.targetChild(key).getRecord(key)
	} else {
		rec, ok = o.parent.getRecord(key)
	}
	o.mu.RUnlock()

	if !ok || rec.Tombstone {
		return nil, false, nil
	}
	return rec.Value, true, nil
}

// GetCounter reads the current integer counter value for key across any SplitPhase.
func (o *ShardSplitOrchestrator) GetCounter(key string) (int64, bool, error) {
	if !o.parent.ContainsKey(key) {
		return 0, false, ErrKeyOutOfShardRange
	}
	o.mu.RLock()
	phase := o.phase
	var rec VersionedRecord
	var ok bool
	if phase == SplitPhaseAtomicCutover {
		rec, ok = o.targetChild(key).getRecord(key)
	} else {
		rec, ok = o.parent.getRecord(key)
	}
	o.mu.RUnlock()

	if !ok || rec.Tombstone {
		return 0, false, nil
	}
	return rec.Counter, true, nil
}

// Put writes key=value with optional idempotency mutationID, routing according to SplitPhase.
func (o *ShardSplitOrchestrator) Put(key string, value []byte, mutationID ...string) (uint64, error) {
	if !o.parent.ContainsKey(key) {
		return 0, ErrKeyOutOfShardRange
	}
	mutID := ""
	if len(mutationID) > 0 {
		mutID = mutationID[0]
	}

	o.mu.Lock()
	defer o.mu.Unlock()

	if mutID != "" {
		if prev, seen := o.dedupLedger[mutID]; seen {
			return prev.seq, nil
		}
	}

	o.seq++
	seq := o.seq
	var prevCounter int64
	if o.phase == SplitPhaseAtomicCutover {
		if cur, ok := o.targetChild(key).getRecord(key); ok && !cur.Tombstone {
			prevCounter = cur.Counter
		}
	} else {
		if cur, ok := o.parent.getRecord(key); ok && !cur.Tombstone {
			prevCounter = cur.Counter
		}
	}
	rec := VersionedRecord{
		Value:     append([]byte(nil), value...),
		Counter:   prevCounter,
		Seq:       seq,
		Tombstone: false,
	}
	o.applyMutationLocked(key, rec)
	if mutID != "" {
		o.dedupLedger[mutID] = dedupOutcome{seq: seq, counter: prevCounter}
	}
	return seq, nil
}

// Delete tombstones key with optional idempotency mutationID, routing according to SplitPhase.
func (o *ShardSplitOrchestrator) Delete(key string, mutationID ...string) (uint64, error) {
	if !o.parent.ContainsKey(key) {
		return 0, ErrKeyOutOfShardRange
	}
	mutID := ""
	if len(mutationID) > 0 {
		mutID = mutationID[0]
	}

	o.mu.Lock()
	defer o.mu.Unlock()

	if mutID != "" {
		if prev, seen := o.dedupLedger[mutID]; seen {
			return prev.seq, nil
		}
	}

	o.seq++
	seq := o.seq
	rec := VersionedRecord{
		Seq:       seq,
		Tombstone: true,
	}
	o.applyMutationLocked(key, rec)
	if mutID != "" {
		o.dedupLedger[mutID] = dedupOutcome{seq: seq}
	}
	return seq, nil
}

// IncrementCounter atomically adds delta to key's integer counter with optional idempotency mutationID.
// Because increments are non-idempotent deltas at the client level, translating them into LSN-stamped
// state records + dedupLedger guarantees zero double-application across shadow backfill, CDC catchup, and cutover.
func (o *ShardSplitOrchestrator) IncrementCounter(key string, delta int64, mutationID ...string) (newVal int64, seq uint64, err error) {
	if !o.parent.ContainsKey(key) {
		return 0, 0, ErrKeyOutOfShardRange
	}
	mutID := ""
	if len(mutationID) > 0 {
		mutID = mutationID[0]
	}

	o.mu.Lock()
	defer o.mu.Unlock()

	if mutID != "" {
		if prev, seen := o.dedupLedger[mutID]; seen {
			return prev.counter, prev.seq, nil
		}
	}

	var cur VersionedRecord
	var ok bool
	if o.phase == SplitPhaseAtomicCutover {
		cur, ok = o.targetChild(key).getRecord(key)
	} else {
		cur, ok = o.parent.getRecord(key)
	}
	var base int64
	var existingVal []byte
	if ok && !cur.Tombstone {
		base = cur.Counter
		existingVal = cur.Value
	}
	nextCounter := base + delta

	o.seq++
	seq = o.seq
	rec := VersionedRecord{
		Value:     existingVal,
		Counter:   nextCounter,
		Seq:       seq,
		Tombstone: false,
	}
	o.applyMutationLocked(key, rec)
	if mutID != "" {
		o.dedupLedger[mutID] = dedupOutcome{seq: seq, counter: nextCounter}
	}
	return nextCounter, seq, nil
}

func (o *ShardSplitOrchestrator) applyMutationLocked(key string, rec VersionedRecord) {
	switch o.phase {
	case SplitPhaseReadOld:
		o.parent.applyIfNewer(key, rec)
	case SplitPhaseBackfillShadow:
		o.parent.applyIfNewer(key, rec)
		o.cdcQueue = append(o.cdcQueue, cdcDelta{key: key, rec: cloneRecord(rec)})
	case SplitPhaseDualWriteCatchup:
		o.parent.applyIfNewer(key, rec)
		o.targetChild(key).applyIfNewer(key, rec)
	case SplitPhaseAtomicCutover:
		o.targetChild(key).applyIfNewer(key, rec)
	}
}

// RunBackfillShadow transitions READ_OLD -> BACKFILL_SHADOW, captures a consistent parent snapshot,
// and streams snapshot batches into LeftShard and RightShard without blocking live reads or writes.
func (o *ShardSplitOrchestrator) RunBackfillShadow() (backfilled int, err error) {
	o.mu.Lock()
	if o.phase != SplitPhaseReadOld {
		o.mu.Unlock()
		return 0, fmt.Errorf("%w: expected READ_OLD, got %s", ErrInvalidSplitTransition, o.phase)
	}
	o.phase = SplitPhaseBackfillShadow
	snap := o.parent.fullRawSnapshot()
	batchSize := o.batchSize
	o.mu.Unlock()

	keys := make([]string, 0, len(snap))
	for k := range snap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	count := 0
	for start := 0; start < len(keys); start += batchSize {
		end := start + batchSize
		if end > len(keys) {
			end = len(keys)
		}
		// Apply batch to shadow child shards using LSN-monotonic applyIfNewer:
		// concurrent live writes remain completely unblocked between batches!
		for _, k := range keys[start:end] {
			o.targetChild(k).applyIfNewer(k, snap[k])
			count++
		}
	}

	o.mu.Lock()
	o.backfilledKeys += count
	o.mu.Unlock()
	return count, nil
}

// RunDualWriteCatchup transitions BACKFILL_SHADOW -> DUAL_WRITE_CATCHUP (enabling synchronous dual-writes
// for all new mutations) and drains the CDC delta queue accumulated during BACKFILL_SHADOW in non-blocking batches.
func (o *ShardSplitOrchestrator) RunDualWriteCatchup() (replayed int, err error) {
	o.mu.Lock()
	if o.phase != SplitPhaseBackfillShadow {
		o.mu.Unlock()
		return 0, fmt.Errorf("%w: expected BACKFILL_SHADOW, got %s", ErrInvalidSplitTransition, o.phase)
	}
	o.phase = SplitPhaseDualWriteCatchup
	// Because new mutations in DUAL_WRITE_CATCHUP write directly to both parent and child,
	// cdcQueue stops growing once phase == SplitPhaseDualWriteCatchup!
	pending := o.cdcQueue
	o.cdcQueue = nil
	batchSize := o.batchSize
	o.mu.Unlock()

	total := 0
	for start := 0; start < len(pending); start += batchSize {
		end := start + batchSize
		if end > len(pending) {
			end = len(pending)
		}
		for _, item := range pending[start:end] {
			o.targetChild(item.key).applyIfNewer(item.key, item.rec)
			total++
		}
	}

	o.mu.Lock()
	o.cdcReplayedEntries += total
	o.mu.Unlock()
	return total, nil
}

// AtomicCutover transitions DUAL_WRITE_CATCHUP -> ATOMIC_CUTOVER under an exclusive barrier,
// drains any residual CDC deltas, verifies 100% key/value/counter/LSN parity between ParentShard
// and (LeftShard U RightShard), and flips live traffic exclusively to the child shards.
func (o *ShardSplitOrchestrator) AtomicCutover() (SplitCutoverReport, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.phase != SplitPhaseDualWriteCatchup {
		return SplitCutoverReport{}, fmt.Errorf("%w: expected DUAL_WRITE_CATCHUP, got %s", ErrInvalidSplitTransition, o.phase)
	}

	for _, item := range o.cdcQueue {
		o.targetChild(item.key).applyIfNewer(item.key, item.rec)
		o.cdcReplayedEntries++
	}
	o.cdcQueue = nil

	// Verify exact parity before flipping the routing pointer!
	parentLive := o.parent.LiveSnapshot()
	leftLive := o.left.LiveSnapshot()
	rightLive := o.right.LiveSnapshot()

	if len(parentLive) != len(leftLive)+len(rightLive) {
		return SplitCutoverReport{}, fmt.Errorf("sharding: cutover parity count mismatch: parent=%d vs left+right=%d",
			len(parentLive), len(leftLive)+len(rightLive))
	}
	for k, pRec := range parentLive {
		var cRec VersionedRecord
		var ok bool
		if k < o.splitKey {
			cRec, ok = leftLive[k]
		} else {
			cRec, ok = rightLive[k]
		}
		if !ok || cRec.Seq != pRec.Seq || cRec.Counter != pRec.Counter || !bytes.Equal(cRec.Value, pRec.Value) {
			return SplitCutoverReport{}, fmt.Errorf("sharding: cutover record mismatch on key %q", k)
		}
	}

	o.phase = SplitPhaseAtomicCutover
	return SplitCutoverReport{
		Phase:              SplitPhaseAtomicCutover,
		SplitKey:           o.splitKey,
		BackfilledKeys:     o.backfilledKeys,
		CDCReplayedEntries: o.cdcReplayedEntries,
		LeftLiveKeys:       len(leftLive),
		RightLiveKeys:      len(rightLive),
		CutoverSeq:         o.seq,
		ParityVerified:     true,
	}, nil
}
