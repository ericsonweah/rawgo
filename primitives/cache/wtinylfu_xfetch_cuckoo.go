package cache

import (
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"math"
	"math/bits"
	"sync"
	"time"
)

// Version is the semantic version of the rawgo-cache primitive module.
const Version = "0.3.0"

// ============================================================================
// 1. Window-TinyLFU (1% Window LRU + 99% SLRU [20% Probation + 80% Protected])
//    with 1-Bit Doorkeeper Bloom Filter + 4-Row 4-Bit Count-Min Sketch
// ============================================================================

const (
	wsegNone      uint8 = 0
	wsegWindow    uint8 = 1
	wsegProbation uint8 = 2
	wsegProtected uint8 = 3

	defaultWTinyLFUSampleMultiplier = 10
)

var cmsRowSeeds = [4]uint64{
	0xc3a5c85c97cb3127,
	0xb492b66fbe98f273,
	0x9ae16a3b2f90404f,
	0xcbf29ce484222325,
}

func nextPow2Uint64(v uint64) uint64 {
	if v <= 1 {
		return 1
	}
	return 1 << bits.Len64(v-1)
}

func mixHash64(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}

// wTinyLFUSketch implements the TinyLFU frequency estimator (Einziger, Friedman, Manes):
//   - A 1-bit Doorkeeper Bloom filter (4 hash probes) absorbs one-hit-wonder cold items
//     so scan bursts do not pollute the main frequency counters.
//   - A 4-row, 4-bit saturating Count-Min Sketch (0..15 per counter, 16 counters packed per uint64)
//     tracks items seen beyond the Doorkeeper.
//   - Periodic aging at sample size W = sampleMultiplier * capacity (default 10 * capacity)
//     halves all 4-bit counters in parallel via SWAR bit-shifts and clears the Doorkeeper.
type wTinyLFUSketch struct {
	table        []uint64 // each uint64 packs 16 4-bit counters (4 rows x 4 sub-columns)
	tableMask    uint64
	doorkeeper   []uint64 // 1-bit Bloom filter words
	dkBitMask    uint64
	sampleCount  uint64
	sampleWindow uint64
	resets       uint64
}

func newWTinyLFUSketch(capacity int, sampleMultiplier int) *wTinyLFUSketch {
	if capacity < 1 {
		capacity = 1
	}
	if sampleMultiplier <= 0 {
		sampleMultiplier = defaultWTinyLFUSampleMultiplier
	}
	words := nextPow2Uint64(uint64(capacity))
	if words < 4 {
		words = 4
	}
	// Size Doorkeeper to >= 64 bits per capacity slot (1 uint64 word per capacity slot, min 16 words = 1024 bits)
	// so even a pure cold scan of 10*capacity items keeps Doorkeeper false-positive rate minimal.
	dkBits := nextPow2Uint64(uint64(capacity) * 64)
	if dkBits < 1024 {
		dkBits = 1024
	}
	dkWords := dkBits >> 6

	return &wTinyLFUSketch{
		table:        make([]uint64, words),
		tableMask:    words - 1,
		doorkeeper:   make([]uint64, dkWords),
		dkBitMask:    dkBits - 1,
		sampleWindow: uint64(capacity) * uint64(sampleMultiplier),
	}
}

func (s *wTinyLFUSketch) dkInsertOrContains(h uint64) (alreadyPresent bool) {
	h1 := mixHash64(h ^ 0x9e3779b97f4a7c15)
	h2 := mixHash64(h ^ 0x517cc1b727220a95)
	if h2 == 0 {
		h2 = 0x27d4eb2f165667c5
	}
	allSet := true
	for i := uint64(0); i < 4; i++ {
		bitPos := (h1 + i*h2) & s.dkBitMask
		wordIdx := bitPos >> 6
		mask := uint64(1) << (bitPos & 63)
		if s.doorkeeper[wordIdx]&mask == 0 {
			allSet = false
			s.doorkeeper[wordIdx] |= mask
		}
	}
	return allSet
}

func (s *wTinyLFUSketch) dkContains(h uint64) bool {
	h1 := mixHash64(h ^ 0x9e3779b97f4a7c15)
	h2 := mixHash64(h ^ 0x517cc1b727220a95)
	if h2 == 0 {
		h2 = 0x27d4eb2f165667c5
	}
	for i := uint64(0); i < 4; i++ {
		bitPos := (h1 + i*h2) & s.dkBitMask
		if s.doorkeeper[bitPos>>6]&(uint64(1)<<(bitPos&63)) == 0 {
			return false
		}
	}
	return true
}

func (s *wTinyLFUSketch) cmsMin(h uint64) uint8 {
	minVal := uint8(15)
	for row := 0; row < 4; row++ {
		rh := mixHash64(h ^ cmsRowSeeds[row])
		wIdx := rh & s.tableMask
		nibble := (uint(row) << 2) | uint((rh>>32)&3)
		shift := nibble << 2
		val := uint8((s.table[wIdx] >> shift) & 0xF)
		if val < minVal {
			minVal = val
		}
	}
	return minVal
}

func (s *wTinyLFUSketch) record(h uint64) {
	wasInDK := s.dkInsertOrContains(h)
	if wasInDK || s.cmsMin(h) > 0 {
		for row := 0; row < 4; row++ {
			rh := mixHash64(h ^ cmsRowSeeds[row])
			wIdx := rh & s.tableMask
			// 4 nibbles per row within the 64-bit word: nibble index in [row*4 .. row*4+3]
			nibble := (uint(row) << 2) | uint((rh>>32)&3)
			shift := nibble << 2
			val := (s.table[wIdx] >> shift) & 0xF
			if val == 0 && wasInDK {
				s.table[wIdx] |= uint64(2) << shift
			} else if val < 15 {
				s.table[wIdx] += uint64(1) << shift
			}
		}
	}
	s.sampleCount++
	if s.sampleCount >= s.sampleWindow {
		s.halve()
	}
}

func (s *wTinyLFUSketch) estimate(h uint64) uint8 {
	minVal := s.cmsMin(h)
	if minVal > 0 {
		return minVal
	}
	if s.dkContains(h) {
		return 1
	}
	return 0
}

func (s *wTinyLFUSketch) halve() {
	// SWAR parallel right-shift of all 16 4-bit counters in each 64-bit word.
	for i := range s.table {
		s.table[i] = (s.table[i] >> 1) & 0x7777777777777777
	}
	clear(s.doorkeeper)
	s.sampleCount >>= 1
	s.resets++
}

func (s *wTinyLFUSketch) reset() {
	clear(s.table)
	clear(s.doorkeeper)
	s.sampleCount = 0
	s.resets = 0
}

// computeWTinyLFUSegmentCaps partitions capacity into:
//   - 1% Admission Window LRU
//   - 99% Main SLRU (20% Probation + 80% Protected)
// with graceful non-zero segment floors for small per-shard capacities.
func computeWTinyLFUSegmentCaps(capacity int) (winCap, probCap, protCap int) {
	if capacity <= 1 {
		return 0, 1, 0
	}
	if capacity == 2 {
		return 0, 1, 1
	}
	winCap = capacity / 100
	if winCap < 1 {
		winCap = 1
	}
	mainCap := capacity - winCap
	protCap = (mainCap * 80) / 100
	probCap = mainCap - protCap
	if probCap < 1 {
		probCap = 1
		protCap = mainCap - 1
	}
	return winCap, probCap, protCap
}

// shardWTinyLFU manages the 3 intrusive LRU segments (Window, Probation, Protected)
// and the 4-bit CMS + Doorkeeper frequency sketch inside a *Cache shard when PolicyWTinyLFU is active.
type shardWTinyLFU struct {
	winHead, winTail   *entry
	winLen, winCap     int
	probHead, probTail *entry
	probLen, probCap   int
	protHead, protTail *entry
	protLen, protCap   int
	sketch             *wTinyLFUSketch
}

func newShardWTinyLFU(shardCap int) *shardWTinyLFU {
	wCap, pCap, prCap := computeWTinyLFUSegmentCaps(shardCap)
	return &shardWTinyLFU{
		winCap:  wCap,
		probCap: pCap,
		protCap: prCap,
		sketch:  newWTinyLFUSketch(shardCap, defaultWTinyLFUSampleMultiplier),
	}
}

func (w *shardWTinyLFU) resetLocked() {
	w.winHead, w.winTail, w.winLen = nil, nil, 0
	w.probHead, w.probTail, w.probLen = nil, nil, 0
	w.protHead, w.protTail, w.protLen = nil, nil, 0
	w.sketch.reset()
}

func (w *shardWTinyLFU) pushSegFrontLocked(e *entry, seg uint8) {
	e.wseg = seg
	e.prev = nil
	switch seg {
	case wsegWindow:
		e.next = w.winHead
		if w.winHead != nil {
			w.winHead.prev = e
		} else {
			w.winTail = e
		}
		w.winHead = e
		w.winLen++
	case wsegProbation:
		e.next = w.probHead
		if w.probHead != nil {
			w.probHead.prev = e
		} else {
			w.probTail = e
		}
		w.probHead = e
		w.probLen++
	case wsegProtected:
		e.next = w.protHead
		if w.protHead != nil {
			w.protHead.prev = e
		} else {
			w.protTail = e
		}
		w.protHead = e
		w.protLen++
	}
}

func (w *shardWTinyLFU) removeLocked(e *entry) {
	seg := e.wseg
	if seg == wsegNone {
		return
	}
	switch seg {
	case wsegWindow:
		if e.prev != nil {
			e.prev.next = e.next
		} else if w.winHead == e {
			w.winHead = e.next
		}
		if e.next != nil {
			e.next.prev = e.prev
		} else if w.winTail == e {
			w.winTail = e.prev
		}
		w.winLen--
	case wsegProbation:
		if e.prev != nil {
			e.prev.next = e.next
		} else if w.probHead == e {
			w.probHead = e.next
		}
		if e.next != nil {
			e.next.prev = e.prev
		} else if w.probTail == e {
			w.probTail = e.prev
		}
		w.probLen--
	case wsegProtected:
		if e.prev != nil {
			e.prev.next = e.next
		} else if w.protHead == e {
			w.protHead = e.next
		}
		if e.next != nil {
			e.next.prev = e.prev
		} else if w.protTail == e {
			w.protTail = e.prev
		}
		w.protLen--
	}
	e.prev = nil
	e.next = nil
	e.wseg = wsegNone
}

func (w *shardWTinyLFU) onHitLocked(e *entry) {
	switch e.wseg {
	case wsegWindow:
		if w.winHead != e {
			w.removeLocked(e)
			w.pushSegFrontLocked(e, wsegWindow)
		}
	case wsegProtected:
		if w.protHead != e {
			w.removeLocked(e)
			w.pushSegFrontLocked(e, wsegProtected)
		}
	case wsegProbation:
		w.removeLocked(e)
		if w.protCap <= 0 {
			w.pushSegFrontLocked(e, wsegProbation)
			return
		}
		if w.protLen >= w.protCap && w.protTail != nil {
			demoted := w.protTail
			w.removeLocked(demoted)
			w.pushSegFrontLocked(demoted, wsegProbation)
		}
		w.pushSegFrontLocked(e, wsegProtected)
	}
}

func (s *cacheShard) insertReplacedLocked(h uint64, e *entry, prevSeg uint8) {
	if s.wtlfu == nil {
		s.pushFrontLocked(e)
		return
	}
	s.wtlfu.sketch.record(h)
	switch prevSeg {
	case wsegProtected:
		s.wtlfu.pushSegFrontLocked(e, wsegProtected)
	case wsegProbation:
		if s.wtlfu.protCap > 0 {
			if s.wtlfu.protLen >= s.wtlfu.protCap && s.wtlfu.protTail != nil {
				demoted := s.wtlfu.protTail
				s.wtlfu.removeLocked(demoted)
				s.wtlfu.pushSegFrontLocked(demoted, wsegProbation)
			}
			s.wtlfu.pushSegFrontLocked(e, wsegProtected)
		} else {
			s.wtlfu.pushSegFrontLocked(e, wsegProbation)
		}
	default:
		if s.wtlfu.winCap > 0 {
			s.wtlfu.pushSegFrontLocked(e, wsegWindow)
		} else {
			s.wtlfu.pushSegFrontLocked(e, wsegProbation)
		}
	}
}

func (c *Cache) admitNewWTinyLFULocked(sh *cacheShard, h uint64, e *entry, nowNano int64, unindex *[]unindexPair, notices *[]evictedNotice) bool {
	w := sh.wtlfu
	w.sketch.record(h)
	e.hash = h

	// Enforce optional byte budget before admitting
	for c.maxBytes > 0 && c.bytesUsed.Load()+e.cost > c.maxBytes && len(sh.items) > 0 {
		victim := w.probTail
		if victim == nil {
			victim = w.winTail
		}
		if victim == nil {
			victim = w.protTail
		}
		if victim == nil {
			break
		}
		c.detachShardEntryLocked(sh, victim, EvictReasonBytes, unindex, notices)
		c.evictions.Add(1)
	}

	// Small-capacity edge case where winCap == 0 (shardCap <= 2): duel directly into Probation
	if w.winCap == 0 {
		mainCap := w.probCap + w.protCap
		if w.probLen+w.protLen < mainCap {
			sh.items[e.key] = e
			w.pushSegFrontLocked(e, wsegProbation)
			c.bytesUsed.Add(e.cost)
			c.entryCount.Add(1)
			return true
		}
		victim := w.probTail
		if victim == nil {
			victim = w.protTail
		}
		if victim != nil && victim.isCompletelyExpired(nowNano) {
			c.detachShardEntryLocked(sh, victim, EvictReasonExpired, unindex, notices)
			c.expiredCleaned.Add(1)
			sh.items[e.key] = e
			w.pushSegFrontLocked(e, wsegProbation)
			c.bytesUsed.Add(e.cost)
			c.entryCount.Add(1)
			return true
		}
		if victim != nil && w.sketch.estimate(h) <= w.sketch.estimate(victim.hash) {
			c.rejectedAdmissions.Add(1)
			return false
		}
		if victim != nil {
			c.detachShardEntryLocked(sh, victim, EvictReasonCapacity, unindex, notices)
			c.evictions.Add(1)
		}
		sh.items[e.key] = e
		w.pushSegFrontLocked(e, wsegProbation)
		c.bytesUsed.Add(e.cost)
		c.entryCount.Add(1)
		return true
	}

	// Standard W-TinyLFU path: every new item enters the 1% Admission Window MRU head first.
	sh.items[e.key] = e
	w.pushSegFrontLocked(e, wsegWindow)
	c.bytesUsed.Add(e.cost)
	c.entryCount.Add(1)

	if w.winLen <= w.winCap {
		return true
	}

	// Window overflowed: pop the Window LRU tail as candidate for the Main SLRU Probation segment.
	candidate := w.winTail
	w.removeLocked(candidate)

	mainCap := w.probCap + w.protCap
	if w.probLen+w.protLen < mainCap {
		w.pushSegFrontLocked(candidate, wsegProbation)
		return true
	}

	victim := w.probTail
	if victim == nil {
		victim = w.protTail
	}
	if victim == nil {
		w.pushSegFrontLocked(candidate, wsegProbation)
		return true
	}

	// Reclaim expired Probation tail without requiring a frequency duel
	if victim.isCompletelyExpired(nowNano) {
		c.detachShardEntryLocked(sh, victim, EvictReasonExpired, unindex, notices)
		c.expiredCleaned.Add(1)
		w.pushSegFrontLocked(candidate, wsegProbation)
		return true
	}

	// TinyLFU Admission Duel: freq(candidate) > freq(victim) admits candidate and evicts victim;
	// otherwise candidate is rejected and victim remains in Probation.
	candFreq := w.sketch.estimate(candidate.hash)
	victimFreq := w.sketch.estimate(victim.hash)
	if candFreq > victimFreq {
		c.detachShardEntryLocked(sh, victim, EvictReasonCapacity, unindex, notices)
		c.evictions.Add(1)
		w.pushSegFrontLocked(candidate, wsegProbation)
	} else {
		// Candidate is already detached from Window list; remove from map and account bytes/count.
		delete(sh.items, candidate.key)
		c.bytesUsed.Add(-candidate.cost)
		c.entryCount.Add(-1)
		if len(candidate.tags) > 0 {
			*unindex = append(*unindex, unindexPair{key: candidate.key, tags: candidate.tags})
		}
		if c.onEvict != nil {
			*notices = append(*notices, evictedNotice{key: candidate.key, val: candidate.value, reason: EvictReasonCapacity})
		}
		c.evictions.Add(1)
		c.rejectedAdmissions.Add(1)
	}
	return true
}

func (c *Cache) setLocalEntryWTinyLFU(h uint64, e *entry) {
	sh := c.shards[h&shardMask]
	var nowNano int64
	if e.expiresAtNano > 0 || len(sh.items) >= sh.capacity || c.maxBytes > 0 {
		nowNano = time.Now().UnixNano()
	}

	var unindex []unindexPair
	var notices []evictedNotice

	sh.mu.Lock()
	if existing, ok := sh.items[e.key]; ok {
		prevSeg := existing.wseg
		c.detachShardEntryLocked(sh, existing, EvictReasonReplaced, &unindex, &notices)
		sh.items[e.key] = e
		sh.insertReplacedLocked(h, e, prevSeg)
		c.bytesUsed.Add(e.cost)
		c.entryCount.Add(1)
	} else {
		_ = c.admitNewWTinyLFULocked(sh, h, e, nowNano, &unindex, &notices)
	}
	sh.mu.Unlock()

	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	if len(e.tags) > 0 {
		c.indexTags(e.key, e.tags)
	}
	c.fireEvicted(notices)
}

func (c *Cache) getLocalWTinyLFU(ctx context.Context, sh *cacheShard, h uint64, key string, unwrap bool) (any, bool, bool) {
	sh.mu.Lock()
	item, ok := sh.items[key]
	if !ok {
		sh.mu.Unlock()
		return nil, false, false
	}
	var nowNano int64
	if item.expiresAtNano > 0 {
		nowNano = time.Now().UnixNano()
	}
	if item.isFresh(nowNano) {
		sh.wtlfu.sketch.record(h)
		sh.wtlfu.onHitLocked(item)
		isNeg := item.negative
		val := item.value
		sh.mu.Unlock()
		if isNeg {
			c.negativeHits.Add(1)
			return nil, false, true
		}
		sh.hits.Add(1)
		if c.hasObserver.Load() {
			c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l1_memory"})
		}
		if unwrap {
			val = unwrapUntyped(val)
		}
		return val, true, true
	}
	var unindex []unindexPair
	var notices []evictedNotice
	if !item.isStaleButUsable(nowNano) {
		c.detachShardEntryLocked(sh, item, EvictReasonExpired, &unindex, &notices)
		c.expiredCleaned.Add(1)
	}
	sh.mu.Unlock()
	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	c.fireEvicted(notices)
	return nil, false, false
}

// ============================================================================
// Generic Sharded WTinyLFUCache[K comparable, V any]
// ============================================================================

// WTinyLFUOptions configures a generic sharded WTinyLFUCache[K, V].
type WTinyLFUOptions[K comparable, V any] struct {
	// Capacity is the total maximum entry count across all shards (default 1024).
	Capacity int
	// Shards is the power-of-2 shard count (0 selects automatically based on Capacity).
	Shards int
	// SampleMultiplier sets the CMS reset window W = SampleMultiplier * Capacity (default 10).
	SampleMultiplier int
	// OnEvict is an optional callback invoked outside shard locks when an entry is evicted.
	OnEvict func(key K, value V)
}

// WTinyLFUStats reports hit, miss, admission, promotion, demotion, and segment telemetry.
type WTinyLFUStats struct {
	Hits               uint64  `json:"hits"`
	Misses             uint64  `json:"misses"`
	HitRatio           float64 `json:"hit_ratio"`
	Evictions          uint64  `json:"evictions"`
	RejectedAdmissions uint64  `json:"rejected_admissions"`
	Promotions         uint64  `json:"promotions"`
	Demotions          uint64  `json:"demotions"`
	SketchResets       uint64  `json:"sketch_resets"`
	Entries            int     `json:"entries"`
	WindowEntries      int     `json:"window_entries"`
	ProbationEntries   int     `json:"probation_entries"`
	ProtectedEntries   int     `json:"protected_entries"`
}

type wtlfuNode[K comparable, V any] struct {
	key        K
	val        V
	hash       uint64
	seg        uint8
	prev, next *wtlfuNode[K, V]
}

type wtlfuGenericShard[K comparable, V any] struct {
	mu                 sync.Mutex
	items              map[K]*wtlfuNode[K, V]
	winHead, winTail   *wtlfuNode[K, V]
	winLen, winCap     int
	probHead, probTail *wtlfuNode[K, V]
	probLen, probCap   int
	protHead, protTail *wtlfuNode[K, V]
	protLen, protCap   int
	freeNode           *wtlfuNode[K, V]
	sketch             *wTinyLFUSketch
	hits               uint64
	misses             uint64
	evictions          uint64
	rejected           uint64
	promotions         uint64
	demotions          uint64
	_                  [24]byte // cache-line isolation padding
}

// WTinyLFUCache is a high-speed, zero-hit-allocation generic sharded cache implementing
// Window-TinyLFU: 1% Admission Window LRU + 99% Segmented SLRU (20% Probation + 80% Protected)
// backed by a 1-bit Doorkeeper Bloom filter and a 4-row 4-bit Count-Min Sketch (W = 10*capacity).
type WTinyLFUCache[K comparable, V any] struct {
	shards    []*wtlfuGenericShard[K, V]
	shardMask uint64
	seed      maphash.Seed
	capacity  int
	onEvict   func(K, V)
}

// NewWTinyLFUCache creates a generic WTinyLFUCache with the specified total capacity.
func NewWTinyLFUCache[K comparable, V any](capacity int) *WTinyLFUCache[K, V] {
	return NewWTinyLFUCacheWithOptions(WTinyLFUOptions[K, V]{Capacity: capacity})
}

// NewWTinyLFUCacheWithOptions creates a generic WTinyLFUCache configured with opts.
func NewWTinyLFUCacheWithOptions[K comparable, V any](opts WTinyLFUOptions[K, V]) *WTinyLFUCache[K, V] {
	capTotal := opts.Capacity
	if capTotal <= 0 {
		capTotal = 1024
	}
	numShards := opts.Shards
	if numShards <= 0 {
		switch {
		case capTotal >= 8192:
			numShards = 64
		case capTotal >= 2048:
			numShards = 16
		case capTotal >= 512:
			numShards = 4
		default:
			numShards = 1
		}
	} else {
		numShards = int(nextPow2Uint64(uint64(numShards)))
	}
	if numShards > capTotal && capTotal >= 1 {
		numShards = int(nextPow2Uint64(uint64(capTotal)))
		if numShards > capTotal {
			numShards >>= 1
		}
		if numShards < 1 {
			numShards = 1
		}
	}

	sampleMult := opts.SampleMultiplier
	if sampleMult <= 0 {
		sampleMult = defaultWTinyLFUSampleMultiplier
	}

	shards := make([]*wtlfuGenericShard[K, V], numShards)
	base := capTotal / numShards
	rem := capTotal % numShards
	for i := 0; i < numShards; i++ {
		sc := base
		if i < rem {
			sc++
		}
		if sc < 1 {
			sc = 1
		}
		wCap, pCap, prCap := computeWTinyLFUSegmentCaps(sc)
		shards[i] = &wtlfuGenericShard[K, V]{
			items:   make(map[K]*wtlfuNode[K, V], sc),
			winCap:  wCap,
			probCap: pCap,
			protCap: prCap,
			sketch:  newWTinyLFUSketch(sc, sampleMult),
		}
	}

	return &WTinyLFUCache[K, V]{
		shards:    shards,
		shardMask: uint64(numShards - 1),
		seed:      maphash.MakeSeed(),
		capacity:  capTotal,
		onEvict:   opts.OnEvict,
	}
}

func (c *WTinyLFUCache[K, V]) hashKey(key K) uint64 {
	return maphash.Comparable(c.seed, key)
}

func (sh *wtlfuGenericShard[K, V]) allocNodeLocked(key K, val V, h uint64) *wtlfuNode[K, V] {
	if n := sh.freeNode; n != nil {
		sh.freeNode = n.next
		n.key = key
		n.val = val
		n.hash = h
		n.seg = wsegNone
		n.prev = nil
		n.next = nil
		return n
	}
	return &wtlfuNode[K, V]{key: key, val: val, hash: h}
}

func (sh *wtlfuGenericShard[K, V]) recycleNodeLocked(n *wtlfuNode[K, V]) {
	var zeroK K
	var zeroV V
	n.key = zeroK
	n.val = zeroV
	n.hash = 0
	n.seg = wsegNone
	n.prev = nil
	n.next = sh.freeNode
	sh.freeNode = n
}

func (sh *wtlfuGenericShard[K, V]) pushFrontLocked(n *wtlfuNode[K, V], seg uint8) {
	n.seg = seg
	n.prev = nil
	switch seg {
	case wsegWindow:
		n.next = sh.winHead
		if sh.winHead != nil {
			sh.winHead.prev = n
		} else {
			sh.winTail = n
		}
		sh.winHead = n
		sh.winLen++
	case wsegProbation:
		n.next = sh.probHead
		if sh.probHead != nil {
			sh.probHead.prev = n
		} else {
			sh.probTail = n
		}
		sh.probHead = n
		sh.probLen++
	case wsegProtected:
		n.next = sh.protHead
		if sh.protHead != nil {
			sh.protHead.prev = n
		} else {
			sh.protTail = n
		}
		sh.protHead = n
		sh.protLen++
	}
}

func (sh *wtlfuGenericShard[K, V]) unlinkLocked(n *wtlfuNode[K, V]) {
	switch n.seg {
	case wsegWindow:
		if n.prev != nil {
			n.prev.next = n.next
		} else if sh.winHead == n {
			sh.winHead = n.next
		}
		if n.next != nil {
			n.next.prev = n.prev
		} else if sh.winTail == n {
			sh.winTail = n.prev
		}
		sh.winLen--
	case wsegProbation:
		if n.prev != nil {
			n.prev.next = n.next
		} else if sh.probHead == n {
			sh.probHead = n.next
		}
		if n.next != nil {
			n.next.prev = n.prev
		} else if sh.probTail == n {
			sh.probTail = n.prev
		}
		sh.probLen--
	case wsegProtected:
		if n.prev != nil {
			n.prev.next = n.next
		} else if sh.protHead == n {
			sh.protHead = n.next
		}
		if n.next != nil {
			n.next.prev = n.prev
		} else if sh.protTail == n {
			sh.protTail = n.prev
		}
		sh.protLen--
	}
	n.prev = nil
	n.next = nil
	n.seg = wsegNone
}

func (sh *wtlfuGenericShard[K, V]) touchLocked(n *wtlfuNode[K, V]) {
	switch n.seg {
	case wsegWindow:
		if sh.winHead != n {
			sh.unlinkLocked(n)
			sh.pushFrontLocked(n, wsegWindow)
		}
	case wsegProtected:
		if sh.protHead != n {
			sh.unlinkLocked(n)
			sh.pushFrontLocked(n, wsegProtected)
		}
	case wsegProbation:
		sh.unlinkLocked(n)
		if sh.protCap <= 0 {
			sh.pushFrontLocked(n, wsegProbation)
			return
		}
		if sh.protLen >= sh.protCap && sh.protTail != nil {
			demoted := sh.protTail
			sh.unlinkLocked(demoted)
			sh.pushFrontLocked(demoted, wsegProbation)
			sh.demotions++
		}
		sh.pushFrontLocked(n, wsegProtected)
		sh.promotions++
	}
}

// Get retrieves key from the cache, updating its CMS frequency and SLRU segment in O(1) with 0 heap allocations.
func (c *WTinyLFUCache[K, V]) Get(key K) (V, bool) {
	h := c.hashKey(key)
	sh := c.shards[h&c.shardMask]
	sh.mu.Lock()
	n, ok := sh.items[key]
	if !ok {
		sh.misses++
		sh.mu.Unlock()
		var zero V
		return zero, false
	}
	sh.hits++
	sh.sketch.record(h)
	sh.touchLocked(n)
	val := n.val
	sh.mu.Unlock()
	return val, true
}

// Peek returns the value associated with key without altering CMS frequencies or LRU order.
func (c *WTinyLFUCache[K, V]) Peek(key K) (V, bool) {
	h := c.hashKey(key)
	sh := c.shards[h&c.shardMask]
	sh.mu.Lock()
	n, ok := sh.items[key]
	if !ok {
		sh.mu.Unlock()
		var zero V
		return zero, false
	}
	val := n.val
	sh.mu.Unlock()
	return val, true
}

// Set inserts or updates key with value using Window-TinyLFU admission and SLRU promotion.
func (c *WTinyLFUCache[K, V]) Set(key K, value V) {
	h := c.hashKey(key)
	sh := c.shards[h&c.shardMask]

	var evictedKey K
	var evictedVal V
	hasEvicted := false

	sh.mu.Lock()
	sh.sketch.record(h)

	if existing, ok := sh.items[key]; ok {
		existing.val = value
		sh.touchLocked(existing)
		sh.mu.Unlock()
		return
	}

	if sh.winCap == 0 {
		mainCap := sh.probCap + sh.protCap
		if sh.probLen+sh.protLen < mainCap {
			node := sh.allocNodeLocked(key, value, h)
			sh.items[key] = node
			sh.pushFrontLocked(node, wsegProbation)
			sh.mu.Unlock()
			return
		}
		victim := sh.probTail
		if victim == nil {
			victim = sh.protTail
		}
		if victim != nil && sh.sketch.estimate(h) <= sh.sketch.estimate(victim.hash) {
			sh.rejected++
			sh.evictions++
			evictedKey, evictedVal, hasEvicted = key, value, c.onEvict != nil
			sh.mu.Unlock()
			if hasEvicted {
				c.onEvict(evictedKey, evictedVal)
			}
			return
		}
		if victim != nil {
			sh.unlinkLocked(victim)
			delete(sh.items, victim.key)
			evictedKey, evictedVal, hasEvicted = victim.key, victim.val, c.onEvict != nil
			sh.recycleNodeLocked(victim)
			sh.evictions++
		}
		node := sh.allocNodeLocked(key, value, h)
		sh.items[key] = node
		sh.pushFrontLocked(node, wsegProbation)
		sh.mu.Unlock()
		if hasEvicted {
			c.onEvict(evictedKey, evictedVal)
		}
		return
	}

	node := sh.allocNodeLocked(key, value, h)
	sh.items[key] = node
	sh.pushFrontLocked(node, wsegWindow)

	if sh.winLen <= sh.winCap {
		sh.mu.Unlock()
		return
	}

	candidate := sh.winTail
	sh.unlinkLocked(candidate)

	mainCap := sh.probCap + sh.protCap
	if sh.probLen+sh.protLen < mainCap {
		sh.pushFrontLocked(candidate, wsegProbation)
		sh.mu.Unlock()
		return
	}

	victim := sh.probTail
	if victim == nil {
		victim = sh.protTail
	}
	if victim == nil {
		sh.pushFrontLocked(candidate, wsegProbation)
		sh.mu.Unlock()
		return
	}

	candFreq := sh.sketch.estimate(candidate.hash)
	victimFreq := sh.sketch.estimate(victim.hash)
	if candFreq > victimFreq {
		sh.unlinkLocked(victim)
		delete(sh.items, victim.key)
		evictedKey, evictedVal, hasEvicted = victim.key, victim.val, c.onEvict != nil
		sh.recycleNodeLocked(victim)
		sh.evictions++
		sh.pushFrontLocked(candidate, wsegProbation)
	} else {
		delete(sh.items, candidate.key)
		evictedKey, evictedVal, hasEvicted = candidate.key, candidate.val, c.onEvict != nil
		sh.recycleNodeLocked(candidate)
		sh.evictions++
		sh.rejected++
	}
	sh.mu.Unlock()

	if hasEvicted {
		c.onEvict(evictedKey, evictedVal)
	}
}

// Delete removes key from the cache if present.
func (c *WTinyLFUCache[K, V]) Delete(key K) bool {
	h := c.hashKey(key)
	sh := c.shards[h&c.shardMask]
	var evictedKey K
	var evictedVal V
	hasEvicted := false

	sh.mu.Lock()
	n, ok := sh.items[key]
	if ok {
		sh.unlinkLocked(n)
		delete(sh.items, key)
		evictedKey, evictedVal, hasEvicted = n.key, n.val, c.onEvict != nil
		sh.recycleNodeLocked(n)
	}
	sh.mu.Unlock()

	if hasEvicted {
		c.onEvict(evictedKey, evictedVal)
	}
	return ok
}

// Len returns the current number of cached entries across all shards.
func (c *WTinyLFUCache[K, V]) Len() int {
	total := 0
	for _, sh := range c.shards {
		sh.mu.Lock()
		total += len(sh.items)
		sh.mu.Unlock()
	}
	return total
}

// SegmentCapacities returns the aggregate Window (1%), Probation (20% of 99%), and Protected (80% of 99%) capacities.
func (c *WTinyLFUCache[K, V]) SegmentCapacities() (window, probation, protected int) {
	for _, sh := range c.shards {
		window += sh.winCap
		probation += sh.probCap
		protected += sh.protCap
	}
	return window, probation, protected
}

// EstimateFrequency returns the current Doorkeeper + 4-bit CMS frequency estimate (0..16) for key.
func (c *WTinyLFUCache[K, V]) EstimateFrequency(key K) uint8 {
	h := c.hashKey(key)
	sh := c.shards[h&c.shardMask]
	sh.mu.Lock()
	est := sh.sketch.estimate(h)
	sh.mu.Unlock()
	return est
}

// Clear removes all entries and resets frequency sketches across all shards.
func (c *WTinyLFUCache[K, V]) Clear() {
	for _, sh := range c.shards {
		sh.mu.Lock()
		clear(sh.items)
		sh.winHead, sh.winTail, sh.winLen = nil, nil, 0
		sh.probHead, sh.probTail, sh.probLen = nil, nil, 0
		sh.protHead, sh.protTail, sh.protLen = nil, nil, 0
		sh.freeNode = nil
		sh.sketch.reset()
		sh.mu.Unlock()
	}
}

// Stats returns an aggregate snapshot of hit ratio, admission duels, promotions, and segment occupancy.
func (c *WTinyLFUCache[K, V]) Stats() WTinyLFUStats {
	var st WTinyLFUStats
	for _, sh := range c.shards {
		sh.mu.Lock()
		st.Hits += sh.hits
		st.Misses += sh.misses
		st.Evictions += sh.evictions
		st.RejectedAdmissions += sh.rejected
		st.Promotions += sh.promotions
		st.Demotions += sh.demotions
		st.SketchResets += sh.sketch.resets
		st.Entries += len(sh.items)
		st.WindowEntries += sh.winLen
		st.ProbationEntries += sh.probLen
		st.ProtectedEntries += sh.protLen
		sh.mu.Unlock()
	}
	if total := st.Hits + st.Misses; total > 0 {
		st.HitRatio = float64(st.Hits) / float64(total)
	}
	return st
}

// ============================================================================
// 2. Vattani-Chierichetti-Lowenstein XFetch Probabilistic Early Expiration
//    (VLDB 2015: Optimal Probabilistic Cache Stampede Prevention)
// ============================================================================

func (c *Cache) nextUniformOpenClosed01() float64 {
	s := c.xfetchSeed.Add(0x9e3779b97f4a7c15)
	s = mixHash64(s)
	// Map 53 random bits onto [1, 2^53] and scale by 2^-53 -> strictly in (0, 1].
	top53 := (s >> 11) + 1
	return float64(top53) * (1.0 / (1 << 53))
}

// ShouldXFetchRecompute evaluates the VLDB 2015 optimal early expiration inequality:
//
//	now - delta * beta * ln(u) >= expiresAt,   u in (0, 1]
//
// Computed in remaining-TTL offset space (-delta * beta * ln(u) >= expiresAt - now)
// so 64-bit UnixNano timestamps suffer zero float64 mantissa rounding error.
func ShouldXFetchRecompute(nowNano, expiresAtNano, computeNanos int64, beta, u float64) bool {
	if expiresAtNano <= 0 {
		return false
	}
	rem := expiresAtNano - nowNano
	if rem <= 0 {
		return true
	}
	if computeNanos <= 0 {
		return false
	}
	if beta <= 0 {
		beta = 1.0
	}
	if u <= 0 {
		u = 1.0 / (1 << 53)
	} else if u > 1.0 {
		u = 1.0
	}
	earlyLead := -float64(computeNanos) * beta * math.Log(u)
	return earlyLead >= float64(rem)
}

func (c *Cache) storeXFetchEntry(ctx context.Context, h uint64, key string, value any, ttl time.Duration, computeNanos int64, tags []string) error {
	e, err := c.buildEntry(key, value, ttl, 0, tags, false)
	if err != nil {
		return err
	}
	if computeNanos < 1 {
		computeNanos = 1
	}
	e.computeNanos = computeNanos
	c.setLocalEntry(h, e)
	c.syncCuckooInsert(key)

	effTTL := ttl
	if effTTL < 0 {
		effTTL = c.defaultTTL
	}
	if err := c.writeL2(ctx, key, value, effTTL, e.tags); err != nil {
		return err
	}
	c.sets.Add(1)
	return nil
}

// RememberXFetch implements Vattani-Chierichetti-Lowenstein (VLDB 2015) probabilistic early
// recomputation:
//
//	now - delta * beta * ln(u) >= expiresAt,   u in (0, 1]
//
// where delta (computeNanos) is the measured wall-clock execution duration of loader stored
// alongside the cached entry and beta > 0 (default 1.0 if <= 0) tunes refresh eagerness.
// When triggered before hard expiry, RememberXFetch immediately returns the still-valid cached
// value to concurrent readers while launching a singleflight background recomputation,
// preventing cache-miss stampedes across TTL boundaries.
func (c *Cache) RememberXFetch(ctx context.Context, key string, ttl time.Duration, beta float64, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return c.rememberXFetchInternal(ctx, key, ttl, beta, loader, true, tags...)
}

// RememberTypedXFetch is the strongly-typed generic version of RememberXFetch.
func RememberTypedXFetch[T any](ctx context.Context, c *Cache, key string, ttl time.Duration, beta float64, loader func(context.Context) (T, error), tags ...string) (T, error) {
	var zero T
	if raw, hit, needBG, h, err := c.tryXFetchLocalHit(ctx, key, beta); err != nil {
		return zero, err
	} else if hit {
		if needBG {
			c.triggerXFetchBackground(h, key, ttl, func(lctx context.Context) (any, error) {
				return loader(lctx)
			}, tags)
		}
		val, ok := coerceTypedValue[T](raw)
		if !ok {
			return zero, fmt.Errorf("cache: failed to coerce XFetch value for key %q into %T", key, zero)
		}
		return val, nil
	}

	raw, err := c.rememberXFetchSlowPath(ctx, key, ttl, func(lctx context.Context) (any, error) {
		return loader(lctx)
	}, false, tags...)
	if err != nil {
		return zero, err
	}
	val, ok := coerceTypedValue[T](raw)
	if !ok {
		return zero, fmt.Errorf("cache: failed to coerce XFetch value for key %q into %T", key, zero)
	}
	return val, nil
}

// RememberXFetch loads or returns a typed value T using XFetch probabilistic early expiration.
func (tc *TypedCache[T]) RememberXFetch(ctx context.Context, key string, ttl time.Duration, beta float64, loader func(context.Context) (T, error), tags ...string) (T, error) {
	return RememberTypedXFetch[T](ctx, tc.cache, tc.fullKey(key), ttl, beta, loader, tags...)
}

// RememberXFetch loads or returns a value inside this Namespace using XFetch probabilistic early expiration.
func (ns *Namespace) RememberXFetch(ctx context.Context, key string, ttl time.Duration, beta float64, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return ns.cache.RememberXFetch(ctx, ns.k(key), ttl, beta, loader, tags...)
}

func (c *Cache) tryXFetchLocalHit(ctx context.Context, key string, beta float64) (any, bool, bool, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, false, 0, err
	}
	if c.closed.Load() {
		return nil, false, false, 0, ErrClosed
	}
	h, err := c.hashAndValidateKey(key)
	if err != nil {
		return nil, false, false, 0, err
	}
	if beta <= 0 {
		beta = 1.0
	}

	sh := c.shards[h&shardMask]

	if c.policy == PolicyWTinyLFU && sh.wtlfu != nil {
		sh.mu.Lock()
		item, ok := sh.items[key]
		if ok {
			var nowNano int64
			if item.expiresAtNano > 0 {
				nowNano = time.Now().UnixNano()
			}
			if item.isFresh(nowNano) {
				sh.wtlfu.sketch.record(h)
				sh.wtlfu.onHitLocked(item)
				isNeg := item.negative
				val := item.value
				expNano := item.expiresAtNano
				compNano := item.computeNanos
				sh.mu.Unlock()
				if isNeg {
					c.negativeHits.Add(1)
					return nil, false, false, h, ErrNotFound
				}
				sh.hits.Add(1)
				needBG := expNano > 0 && ShouldXFetchRecompute(nowNano, expNano, compNano, beta, c.nextUniformOpenClosed01())
				return val, true, needBG, h, nil
			}
		}
		sh.mu.Unlock()
	} else if c.policy == PolicyLRU {
		sh.mu.Lock()
		item, ok := sh.items[key]
		if ok {
			var nowNano int64
			if item.expiresAtNano > 0 {
				nowNano = time.Now().UnixNano()
			}
			if item.isFresh(nowNano) {
				sh.moveToFrontLocked(item)
				isNeg := item.negative
				val := item.value
				expNano := item.expiresAtNano
				compNano := item.computeNanos
				sh.mu.Unlock()
				if isNeg {
					c.negativeHits.Add(1)
					return nil, false, false, h, ErrNotFound
				}
				sh.hits.Add(1)
				needBG := expNano > 0 && ShouldXFetchRecompute(nowNano, expNano, compNano, beta, c.nextUniformOpenClosed01())
				return val, true, needBG, h, nil
			}
		}
		sh.mu.Unlock()
	} else {
		sh.mu.RLock()
		item, ok := sh.items[key]
		if ok {
			var nowNano int64
			if item.expiresAtNano > 0 {
				nowNano = time.Now().UnixNano()
			}
			if item.isFresh(nowNano) {
				isNeg := item.negative
				val := item.value
				expNano := item.expiresAtNano
				compNano := item.computeNanos
				if item.freq.Load() < 16 {
					item.freq.Add(1)
					c.sketch.record(h)
				}
				sh.mu.RUnlock()
				if isNeg {
					c.negativeHits.Add(1)
					return nil, false, false, h, ErrNotFound
				}
				sh.hits.Add(1)
				needBG := expNano > 0 && ShouldXFetchRecompute(nowNano, expNano, compNano, beta, c.nextUniformOpenClosed01())
				return val, true, needBG, h, nil
			}
		}
		sh.mu.RUnlock()
	}
	return nil, false, false, h, nil
}

func (c *Cache) rememberXFetchInternal(ctx context.Context, key string, ttl time.Duration, beta float64, loader func(context.Context) (any, error), unwrap bool, tags ...string) (any, error) {
	raw, hit, needBG, h, err := c.tryXFetchLocalHit(ctx, key, beta)
	if err != nil {
		return nil, err
	}
	if hit {
		if needBG {
			c.triggerXFetchBackground(h, key, ttl, loader, tags)
		}
		if unwrap {
			raw = unwrapUntyped(raw)
		}
		return raw, nil
	}
	return c.rememberXFetchSlowPath(ctx, key, ttl, loader, unwrap, tags...)
}

func (c *Cache) rememberXFetchSlowPath(ctx context.Context, key string, ttl time.Duration, loader func(context.Context) (any, error), unwrap bool, tags ...string) (any, error) {
	h, err := c.hashAndValidateKey(key)
	if err != nil {
		return nil, err
	}
	sh := c.shards[h&shardMask]

	if val, found, l2err := c.fetchAndPromoteFromL2(ctx, key, h); l2err != nil || found {
		if unwrap && found {
			val = unwrapUntyped(val)
		}
		return val, l2err
	}

	// Hard miss: coalesce concurrent callers (including any in-flight XFetch refresh!) via singleflight.
	fs := &c.flightShards[h&shardMask]
	fs.mu.Lock()
	sh.mu.RLock()
	if item2, ok2 := sh.items[key]; ok2 {
		var nowNano2 int64
		if item2.expiresAtNano > 0 {
			nowNano2 = time.Now().UnixNano()
		}
		if item2.isFresh(nowNano2) {
			isNeg2 := item2.negative
			val2 := item2.value
			sh.mu.RUnlock()
			fs.mu.Unlock()
			if isNeg2 {
				c.negativeHits.Add(1)
				return nil, ErrNotFound
			}
			c.hits.Add(1)
			if unwrap {
				val2 = unwrapUntyped(val2)
			}
			return val2, nil
		}
	}
	sh.mu.RUnlock()

	c.misses.Add(1)
	if cl, inFlight := fs.flights[key]; inFlight {
		cl.waiters++
		fs.mu.Unlock()
		select {
		case <-cl.done:
			val, err := cl.val, cl.err
			if unwrap && err == nil {
				val = unwrapUntyped(val)
			}
			return val, err
		case <-ctx.Done():
			fs.mu.Lock()
			cl.waiters--
			if cl.waiters <= 0 && cl.cancelLdr != nil {
				cl.cancelLdr()
			}
			fs.mu.Unlock()
			return nil, ctx.Err()
		}
	}

	ldrBase := context.WithoutCancel(ctx)
	ldrCtx, cancelLdr := context.WithTimeout(ldrBase, c.loaderTimeout)
	cl := &flightCall{
		done:      make(chan struct{}),
		waiters:   1,
		cancelLdr: cancelLdr,
	}
	fs.flights[key] = cl
	fs.mu.Unlock()

	runLeader := func() {
		start := time.Now()
		val, lerr := loader(ldrCtx)
		elapsed := time.Since(start).Nanoseconds()
		cancelLdr()

		if !c.closed.Load() {
			if lerr == nil {
				storeCtx := context.WithoutCancel(ctx)
				_ = c.storeXFetchEntry(storeCtx, h, key, val, ttl, elapsed, tags)
			} else if errors.Is(lerr, ErrNotFound) && c.negativeTTL > 0 {
				if ne, berr := c.buildEntry(key, negativeSentinel{}, c.negativeTTL, 0, nil, true); berr == nil {
					c.setLocalEntry(h, ne)
				}
			}
		}

		fs.mu.Lock()
		cl.val = val
		cl.err = lerr
		delete(fs.flights, key)
		close(cl.done)
		fs.mu.Unlock()
	}

	if ctx.Done() == nil {
		runLeader()
		val, lerr := cl.val, cl.err
		if unwrap && lerr == nil {
			val = unwrapUntyped(val)
		}
		return val, lerr
	}

	go runLeader()
	select {
	case <-cl.done:
		val, lerr := cl.val, cl.err
		if unwrap && lerr == nil {
			val = unwrapUntyped(val)
		}
		return val, lerr
	case <-ctx.Done():
		fs.mu.Lock()
		cl.waiters--
		if cl.waiters <= 0 && cl.cancelLdr != nil {
			cl.cancelLdr()
		}
		fs.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *Cache) triggerXFetchBackground(h uint64, key string, ttl time.Duration, loader func(context.Context) (any, error), tags []string) {
	if c.closed.Load() {
		return
	}
	fs := &c.flightShards[h&shardMask]
	fs.mu.Lock()
	if fs.bgFlights[key] || fs.flights[key] != nil || c.closed.Load() {
		fs.mu.Unlock()
		return
	}
	bgCtx, cancelLdr := context.WithTimeout(context.Background(), c.loaderTimeout)
	cl := &flightCall{
		done:      make(chan struct{}),
		waiters:   1, // keep flight alive even if any coalesced hard-expiry waiter cancels
		cancelLdr: nil,
	}
	fs.bgFlights[key] = true
	fs.flights[key] = cl
	c.bgWG.Add(1)
	fs.mu.Unlock()

	c.xfetchRefreshes.Add(1)
	c.refreshAheadRuns.Add(1)

	go func() {
		defer c.bgWG.Done()
		doneCh := make(chan struct{})
		go func() {
			select {
			case <-c.stopCh:
				cancelLdr()
			case <-doneCh:
			}
		}()

		start := time.Now()
		val, err := loader(bgCtx)
		elapsed := time.Since(start).Nanoseconds()
		close(doneCh)
		cancelLdr()

		if err == nil && !c.closed.Load() {
			_ = c.storeXFetchEntry(context.Background(), h, key, val, ttl, elapsed, tags)
			if c.hasObserver.Load() {
				c.emitEvent(context.Background(), "cache.xfetch.revalidated", map[string]any{"key": key, "compute_ns": elapsed})
			}
		}

		fs.mu.Lock()
		cl.val = val
		cl.err = err
		delete(fs.bgFlights, key)
		delete(fs.flights, key)
		close(cl.done)
		fs.mu.Unlock()
	}()
}

// ============================================================================
// 3. Compact 4-Slot Bucket Cuckoo Filter (Fan-Andersen-Kaminsky-Mitzenmacher, CoNEXT 2014)
// ============================================================================

const (
	cuckooBucketSlots = 4
	maxCuckooKicks    = 500
)

type cuckooBucket [cuckooBucketSlots]uint16

// CuckooFilter is a compact, thread-safe probabilistic set membership filter supporting
// dynamic insertions, zero-allocation lookups, and safe deletions using 4-slot buckets of
// 16-bit fingerprints, partial-key cuckoo hashing (i2 = i1 ^ hash(tag)), bounded displacement
// kicks, and a 1-entry victim cache (Fan, Andersen, Kaminsky, Mitzenmacher, CoNEXT 2014).
type CuckooFilter struct {
	mu         sync.RWMutex
	buckets    []cuckooBucket
	bucketMask uint64
	count      uint64
	rngState   uint64
	victimTag  uint16
	victimIdx  uint64
	hasVictim  bool
}

// NewCuckooFilter allocates a 4-slot-per-bucket CuckooFilter sized to hold at least capacity items
// below the 95.5% cuckoo load threshold.
func NewCuckooFilter(capacity uint64) *CuckooFilter {
	if capacity == 0 {
		capacity = 1024
	}
	minBuckets := (capacity + cuckooBucketSlots - 1) / cuckooBucketSlots
	numBuckets := nextPow2Uint64(minBuckets)
	if numBuckets < 2 {
		numBuckets = 2
	}
	if float64(capacity)/float64(numBuckets*cuckooBucketSlots) > 0.95 {
		numBuckets <<= 1
	}
	return &CuckooFilter{
		buckets:    make([]cuckooBucket, numBuckets),
		bucketMask: numBuckets - 1,
		rngState:   0x9e3779b97f4a7c15 ^ capacity,
	}
}

func cuckooHashBytes(data []byte) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(data); i++ {
		h ^= uint64(data[i])
		h *= 1099511628211
	}
	return mixHash64(h)
}

func cuckooHashString(s string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return mixHash64(h)
}

func cuckooTagHash(tag uint16, bucketMask uint64) uint64 {
	th := mixHash64(uint64(tag)*0x9e3779b97f4a7c15) & bucketMask
	if th == 0 && bucketMask > 0 {
		// Ensures i2 != i1 while strictly preserving the XOR involution (i1 ^ th) ^ th == i1
		// because th depends exclusively on tag and bucketMask.
		th = 1
	}
	return th
}

func (cf *CuckooFilter) indexAndTag(h uint64) (uint64, uint16) {
	i1 := h & cf.bucketMask
	fp := uint16(h >> 48)
	if fp == 0 {
		fp = 1
	}
	return i1, fp
}

func (cf *CuckooFilter) altIndex(idx uint64, tag uint16) uint64 {
	return (idx ^ cuckooTagHash(tag, cf.bucketMask)) & cf.bucketMask
}

func (cf *CuckooFilter) nextRandLocked() uint64 {
	x := cf.rngState
	if x == 0 {
		x = 0x517cc1b727220a95
	}
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	cf.rngState = x
	return x
}

// Insert adds item to the Cuckoo filter, returning false only if the filter and victim cache are saturated.
func (cf *CuckooFilter) Insert(item []byte) bool {
	return cf.insertHash(cuckooHashBytes(item))
}

// InsertString adds s to the Cuckoo filter with zero byte-slice conversion allocations.
func (cf *CuckooFilter) InsertString(s string) bool {
	return cf.insertHash(cuckooHashString(s))
}

func (cf *CuckooFilter) insertHash(h uint64) bool {
	i1, tag := cf.indexAndTag(h)
	i2 := cf.altIndex(i1, tag)

	cf.mu.Lock()
	defer cf.mu.Unlock()

	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[i1][s] == 0 {
			cf.buckets[i1][s] = tag
			cf.count++
			return true
		}
	}
	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[i2][s] == 0 {
			cf.buckets[i2][s] = tag
			cf.count++
			return true
		}
	}

	if cf.hasVictim {
		return false
	}

	curIdx := i1
	if cf.nextRandLocked()&1 == 1 {
		curIdx = i2
	}
	curTag := tag

	for kick := 0; kick < maxCuckooKicks; kick++ {
		slot := cf.nextRandLocked() & (cuckooBucketSlots - 1)
		curTag, cf.buckets[curIdx][slot] = cf.buckets[curIdx][slot], curTag
		curIdx = cf.altIndex(curIdx, curTag)

		for s := 0; s < cuckooBucketSlots; s++ {
			if cf.buckets[curIdx][s] == 0 {
				cf.buckets[curIdx][s] = curTag
				cf.count++
				return true
			}
		}
	}

	// Park displaced tag in the 1-item victim cache
	cf.victimIdx = curIdx
	cf.victimTag = curTag
	cf.hasVictim = true
	cf.count++
	return true
}

// Lookup reports whether item may be in the filter (0% false negatives for inserted items, 0 B/op, 0 allocs/op).
func (cf *CuckooFilter) Lookup(item []byte) bool {
	return cf.lookupHash(cuckooHashBytes(item))
}

// LookupString reports whether s may be in the filter with 0 B/op and 0 allocs/op.
func (cf *CuckooFilter) LookupString(s string) bool {
	return cf.lookupHash(cuckooHashString(s))
}

func (cf *CuckooFilter) lookupHash(h uint64) bool {
	i1, tag := cf.indexAndTag(h)
	i2 := cf.altIndex(i1, tag)

	cf.mu.RLock()
	b1 := cf.buckets[i1]
	if b1[0] == tag || b1[1] == tag || b1[2] == tag || b1[3] == tag {
		cf.mu.RUnlock()
		return true
	}
	b2 := cf.buckets[i2]
	if b2[0] == tag || b2[1] == tag || b2[2] == tag || b2[3] == tag {
		cf.mu.RUnlock()
		return true
	}
	hitVictim := cf.hasVictim && cf.victimTag == tag && (cf.victimIdx == i1 || cf.victimIdx == i2)
	cf.mu.RUnlock()
	return hitVictim
}

// Delete removes one matching fingerprint for item from the filter, returning true if found and removed.
func (cf *CuckooFilter) Delete(item []byte) bool {
	return cf.deleteHash(cuckooHashBytes(item))
}

// DeleteString removes one matching fingerprint for s from the filter with zero allocations.
func (cf *CuckooFilter) DeleteString(s string) bool {
	return cf.deleteHash(cuckooHashString(s))
}

func (cf *CuckooFilter) deleteHash(h uint64) bool {
	i1, tag := cf.indexAndTag(h)
	i2 := cf.altIndex(i1, tag)

	cf.mu.Lock()
	defer cf.mu.Unlock()

	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[i1][s] == tag {
			cf.buckets[i1][s] = 0
			cf.count--
			cf.tryPromoteVictimLocked()
			return true
		}
	}
	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[i2][s] == tag {
			cf.buckets[i2][s] = 0
			cf.count--
			cf.tryPromoteVictimLocked()
			return true
		}
	}
	if cf.hasVictim && cf.victimTag == tag && (cf.victimIdx == i1 || cf.victimIdx == i2) {
		cf.hasVictim = false
		cf.victimTag = 0
		cf.victimIdx = 0
		cf.count--
		return true
	}
	return false
}

func (cf *CuckooFilter) tryPromoteVictimLocked() {
	if !cf.hasVictim {
		return
	}
	vIdx1 := cf.victimIdx
	vIdx2 := cf.altIndex(vIdx1, cf.victimTag)
	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[vIdx1][s] == 0 {
			cf.buckets[vIdx1][s] = cf.victimTag
			cf.hasVictim = false
			cf.victimTag = 0
			cf.victimIdx = 0
			return
		}
	}
	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[vIdx2][s] == 0 {
			cf.buckets[vIdx2][s] = cf.victimTag
			cf.hasVictim = false
			cf.victimTag = 0
			cf.victimIdx = 0
			return
		}
	}
}

// Count returns the number of items currently stored in the filter.
func (cf *CuckooFilter) Count() uint64 {
	cf.mu.RLock()
	n := cf.count
	cf.mu.RUnlock()
	return n
}

// Capacity returns the total number of 16-bit fingerprint slots across all buckets.
func (cf *CuckooFilter) Capacity() uint64 {
	return uint64(len(cf.buckets)) * cuckooBucketSlots
}

// LoadFactor returns the current slot occupancy ratio Count() / Capacity().
func (cf *CuckooFilter) LoadFactor() float64 {
	cf.mu.RLock()
	n := cf.count
	totalSlots := uint64(len(cf.buckets)) * cuckooBucketSlots
	cf.mu.RUnlock()
	if totalSlots == 0 {
		return 0
	}
	return float64(n) / float64(totalSlots)
}

// Reset clears all buckets and the victim cache.
func (cf *CuckooFilter) Reset() {
	cf.mu.Lock()
	clear(cf.buckets)
	cf.count = 0
	cf.hasVictim = false
	cf.victimTag = 0
	cf.victimIdx = 0
	cf.mu.Unlock()
}

// AttachCuckooFilter attaches (or detaches when cf == nil) a *CuckooFilter to c
// so definite cache misses are short-circuited in O(1) before querying slow L2 backends.
func (c *Cache) AttachCuckooFilter(cf *CuckooFilter) *Cache {
	c.cuckooFilter.Store(cf)
	return c
}

// CuckooFilter returns the currently attached *CuckooFilter, or nil if none is attached.
func (c *Cache) CuckooFilter() *CuckooFilter {
	return c.cuckooFilter.Load()
}

// CheckNegativeCuckoo returns true when a CuckooFilter is attached to c and key is
// definitely absent from the filter, enabling immediate L2 negative-lookup short-circuiting.
func (c *Cache) CheckNegativeCuckoo(key string) bool {
	cf := c.cuckooFilter.Load()
	if cf == nil {
		return false
	}
	return !cf.LookupString(key)
}

func (c *Cache) syncCuckooInsert(key string) {
	cf := c.cuckooFilter.Load()
	if cf == nil {
		return
	}
	if !cf.LookupString(key) {
		cf.InsertString(key)
	}
}

func (c *Cache) syncCuckooDelete(key string) {
	cf := c.cuckooFilter.Load()
	if cf == nil {
		return
	}
	cf.DeleteString(key)
}
