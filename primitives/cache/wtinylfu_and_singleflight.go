package cache

import (
	"context"
	"fmt"
	"hash/maphash"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. Caffeine-Style Generic W-TinyLFU Cache (1% Window + 99% SLRU + Doorkeeper + 4-bit CMS)
// ============================================================================

const (
	wtSegWindow uint8 = iota
	wtSegProbation
	wtSegProtected
)

// SWRWTinyLFUOptions configures a generic SWRWTinyLFUCache[K, V].
type SWRWTinyLFUOptions[K comparable, V any] struct {
	// DefaultTTL optionally sets a default expiration duration for Set(key, val).
	DefaultTTL time.Duration
	// SampleWindow sets the number of recorded accesses before 4-bit CMS counters halve (0.5x)
	// and the 1-bit Doorkeeper resets (defaults to 10 * capacity).
	SampleWindow int
	// Clock supplies wall-clock time for TTL/SWR expiration (defaults to time.Now).
	Clock func() time.Time
	// OnEvict is invoked outside the cache mutex whenever an entry is evicted or expired.
	OnEvict func(key K, val V)
}

// SWRWTinyLFUStats reports operational telemetry for a SWRWTinyLFUCache[K, V].
type SWRWTinyLFUStats struct {
	Hits               int64   `json:"hits"`
	Misses             int64   `json:"misses"`
	StaleHits          int64   `json:"stale_hits"`
	HitRate            float64 `json:"hit_rate"`
	Evictions          int64   `json:"evictions"`
	RejectedAdmissions int64   `json:"rejected_admissions"`
	Promotions         int64   `json:"promotions"`
	Demotions          int64   `json:"demotions"`
	Expired            int64   `json:"expired"`
	SketchHalvings     int64   `json:"sketch_halvings"`
	WindowLen          int     `json:"window_len"`
	ProbationLen       int     `json:"probation_len"`
	ProtectedLen       int     `json:"protected_len"`
}

type wtNode[K comparable, V any] struct {
	key            K
	val            V
	hash           uint64
	expiresAtNano  int64
	staleUntilNano int64
	seg            uint8
	prev           *wtNode[K, V]
	next           *wtNode[K, V]
}

func (n *wtNode[K, V]) isCompletelyExpired(nowNano int64) bool {
	if n.expiresAtNano <= 0 {
		return false
	}
	if n.staleUntilNano > n.expiresAtNano {
		return nowNano >= n.staleUntilNano
	}
	return nowNano >= n.expiresAtNano
}

func (n *wtNode[K, V]) isStaleButUsable(nowNano int64) bool {
	if n.expiresAtNano <= 0 || nowNano < n.expiresAtNano {
		return false
	}
	return n.staleUntilNano > n.expiresAtNano && nowNano < n.staleUntilNano
}

type wtLRUList[K comparable, V any] struct {
	head *wtNode[K, V]
	tail *wtNode[K, V]
	size int
}

func (l *wtLRUList[K, V]) pushFront(n *wtNode[K, V]) {
	n.prev = nil
	n.next = l.head
	if l.head != nil {
		l.head.prev = n
	}
	l.head = n
	if l.tail == nil {
		l.tail = n
	}
	l.size++
}

func (l *wtLRUList[K, V]) remove(n *wtNode[K, V]) {
	if n.prev != nil {
		n.prev.next = n.next
	} else if l.head == n {
		l.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else if l.tail == n {
		l.tail = n.prev
	}
	n.prev = nil
	n.next = nil
	l.size--
}

func (l *wtLRUList[K, V]) moveToFront(n *wtNode[K, V]) {
	if l.head == n {
		return
	}
	l.remove(n)
	l.pushFront(n)
}

func (l *wtLRUList[K, V]) popTail() *wtNode[K, V] {
	if l.tail == nil {
		return nil
	}
	t := l.tail
	l.remove(t)
	return t
}

func (l *wtLRUList[K, V]) clear() {
	l.head = nil
	l.tail = nil
	l.size = 0
}

// wtDoorkeeper is a 1-bit Bloom filter shielding the 4-bit Count-Min Sketch from one-hit wonders.
type wtDoorkeeper struct {
	bits []uint64
	mask uint64
}

func newWTDoorkeeper(capacity int) wtDoorkeeper {
	targetBits := swrNextPow2Uint64(uint64(max(256, capacity*8)))
	return wtDoorkeeper{
		bits: make([]uint64, targetBits/64),
		mask: targetBits - 1,
	}
}

func (d *wtDoorkeeper) insertIfAbsent(h uint64) bool {
	h1 := h
	h2 := (h >> 32) | 1
	allPresent := true
	for i := uint64(0); i < 4; i++ {
		bitPos := (h1 + i*h2) & d.mask
		word := bitPos >> 6
		bitMask := uint64(1) << (bitPos & 63)
		if (d.bits[word] & bitMask) == 0 {
			allPresent = false
			d.bits[word] |= bitMask
		}
	}
	return allPresent
}

func (d *wtDoorkeeper) mayContain(h uint64) bool {
	h1 := h
	h2 := (h >> 32) | 1
	for i := uint64(0); i < 4; i++ {
		bitPos := (h1 + i*h2) & d.mask
		if (d.bits[bitPos>>6] & (uint64(1) << (bitPos & 63))) == 0 {
			return false
		}
	}
	return true
}

func (d *wtDoorkeeper) reset() {
	clear(d.bits)
}

// wtCMS4Bit is a 4-row Count-Min Sketch with 16 4-bit counters packed into each uint64 word
// and SWAR (SIMD-Within-A-Register) 0.5x periodic aging.
type wtCMS4Bit struct {
	rows      [4][]uint64
	widthMask uint64
}

func newWTCMS4Bit(capacity int) wtCMS4Bit {
	width := swrNextPow2Uint64(uint64(max(64, capacity*4)))
	words := width / 16
	var c wtCMS4Bit
	c.widthMask = width - 1
	for r := 0; r < 4; r++ {
		c.rows[r] = make([]uint64, words)
	}
	return c
}

var swrCMSRowSeeds = [4]uint64{
	0x9e3779b97f4a7c15,
	0xbf58476d1ce4e5b9,
	0x94d049bb133111eb,
	0xd6e8feb86659fd93,
}

func (c *wtCMS4Bit) colIndex(h uint64, row int) uint64 {
	z := h + swrCMSRowSeeds[row]
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z = z ^ (z >> 31)
	return z & c.widthMask
}

func (c *wtCMS4Bit) getNibble(row int, col uint64) uint8 {
	word := col >> 4
	shift := (col & 15) << 2
	return uint8((c.rows[row][word] >> shift) & 0xF)
}

// increment applies conservative update across the 4 rows up to max counter 15.
func (c *wtCMS4Bit) increment(h uint64) bool {
	var cols [4]uint64
	var vals [4]uint8
	minVal := uint8(15)
	for r := 0; r < 4; r++ {
		cols[r] = c.colIndex(h, r)
		vals[r] = c.getNibble(r, cols[r])
		if vals[r] < minVal {
			minVal = vals[r]
		}
	}
	if minVal >= 15 {
		return false
	}
	updated := false
	for r := 0; r < 4; r++ {
		if vals[r] == minVal {
			word := cols[r] >> 4
			shift := (cols[r] & 15) << 2
			c.rows[r][word] += uint64(1) << shift
			updated = true
		}
	}
	return updated
}

func (c *wtCMS4Bit) estimate(h uint64) uint8 {
	minVal := uint8(15)
	for r := 0; r < 4; r++ {
		v := c.getNibble(r, c.colIndex(h, r))
		if v < minVal {
			minVal = v
		}
	}
	return minVal
}

// halveAll divides every packed 4-bit counter by 2 in O(words) SWAR bit shifts.
func (c *wtCMS4Bit) halveAll() {
	const mask = uint64(0x7777777777777777)
	for r := 0; r < 4; r++ {
		row := c.rows[r]
		for i, w := range row {
			row[i] = (w >> 1) & mask
		}
	}
}

func (c *wtCMS4Bit) reset() {
	for r := 0; r < 4; r++ {
		clear(c.rows[r])
	}
}

func swrNextPow2Uint64(x uint64) uint64 {
	if x <= 1 {
		return 1
	}
	x--
	x |= x >> 1
	x |= x >> 2
	x |= x >> 4
	x |= x >> 8
	x |= x >> 16
	x |= x >> 32
	return x + 1
}

type wtEvictedItem[K comparable, V any] struct {
	key K
	val V
}

// SWRWTinyLFUCache implements a Caffeine-style generic W-TinyLFU cache:
//   - 1% Admission Window LRU (`windowCap`)
//   - 99% Segmented LRU (`20%` Probationary + `80%` Protected)
//   - 1-bit Doorkeeper Bloom filter + uint64-packed 4-bit Count-Min Sketch with periodic 0.5x aging
//   - Optional per-entry TTL and Stale-While-Revalidate (`GetOrLoad` / `GetOrLoadSWR`)
type SWRWTinyLFUCache[K comparable, V any] struct {
	mu           sync.Mutex
	seed         maphash.Seed
	capacity     int
	windowCap    int
	mainCap      int
	probationCap int
	protectedCap int
	sampleWindow int
	sampleCount  int

	defaultTTL time.Duration
	clock      func() time.Time
	onEvict    func(K, V)

	items      map[K]*wtNode[K, V]
	window     wtLRUList[K, V]
	probation  wtLRUList[K, V]
	protected  wtLRUList[K, V]
	doorkeeper wtDoorkeeper
	sketch     wtCMS4Bit

	sf    *SingleflightGroup[K, V]
	bgMu  sync.Mutex
	bgSet map[K]bool

	hits               atomic.Int64
	misses             atomic.Int64
	staleHits          atomic.Int64
	evictions          atomic.Int64
	rejectedAdmissions atomic.Int64
	promotions         atomic.Int64
	demotions          atomic.Int64
	expired            atomic.Int64
	sketchHalvings     atomic.Int64
}

// NewSWRSWRWTinyLFUCache constructs a generic SWRWTinyLFUCache[K, V] with total capacity >= 1.
func NewSWRSWRWTinyLFUCache[K comparable, V any](capacity int, opts ...SWRWTinyLFUOptions[K, V]) *SWRWTinyLFUCache[K, V] {
	if capacity < 1 {
		capacity = 1
	}
	var opt SWRWTinyLFUOptions[K, V]
	if len(opts) > 0 {
		opt = opts[0]
	}

	var wCap, mainCap, probCap, protCap int
	if capacity == 1 {
		wCap = 1
	} else {
		wCap = capacity / 100
		if wCap < 1 {
			wCap = 1
		}
		mainCap = capacity - wCap
		protCap = (mainCap * 80) / 100
		probCap = mainCap - protCap
		if probCap < 1 && mainCap >= 1 {
			probCap = 1
			protCap = mainCap - 1
		}
	}

	sampleWin := opt.SampleWindow
	if sampleWin <= 0 {
		sampleWin = capacity * 10
	}
	clk := opt.Clock
	if clk == nil {
		clk = time.Now
	}

	return &SWRWTinyLFUCache[K, V]{
		seed:         maphash.MakeSeed(),
		capacity:     capacity,
		windowCap:    wCap,
		mainCap:      mainCap,
		probationCap: probCap,
		protectedCap: protCap,
		sampleWindow: sampleWin,
		defaultTTL:   opt.DefaultTTL,
		clock:        clk,
		onEvict:      opt.OnEvict,
		items:        make(map[K]*wtNode[K, V], capacity),
		doorkeeper:   newWTDoorkeeper(capacity),
		sketch:       newWTCMS4Bit(capacity),
		sf:           NewSingleflightGroup[K, V](),
		bgSet:        make(map[K]bool),
	}
}

func (c *SWRWTinyLFUCache[K, V]) nowNano() int64 {
	return c.clock().UnixNano()
}

func (c *SWRWTinyLFUCache[K, V]) hashKey(key K) uint64 {
	return maphash.Comparable(c.seed, key)
}

func (c *SWRWTinyLFUCache[K, V]) recordAccessLocked(h uint64) {
	alreadyInDK := c.doorkeeper.insertIfAbsent(h)
	if alreadyInDK {
		c.sketch.increment(h)
	}
	c.sampleCount++
	if c.sampleCount >= c.sampleWindow {
		c.sketch.halveAll()
		c.doorkeeper.reset()
		c.sampleCount = 0
		c.sketchHalvings.Add(1)
	}
}

func (c *SWRWTinyLFUCache[K, V]) estimateFreqLocked(h uint64) uint8 {
	est := c.sketch.estimate(h)
	if c.doorkeeper.mayContain(h) && est < 16 {
		est++
	}
	return est
}

func (c *SWRWTinyLFUCache[K, V]) touchHitLocked(node *wtNode[K, V]) {
	switch node.seg {
	case wtSegWindow:
		c.window.moveToFront(node)
	case wtSegProbation:
		c.probation.remove(node)
		if c.protectedCap > 0 {
			node.seg = wtSegProtected
			c.protected.pushFront(node)
			c.promotions.Add(1)
			for c.protected.size > c.protectedCap {
				demoted := c.protected.popTail()
				demoted.seg = wtSegProbation
				c.probation.pushFront(demoted)
				c.demotions.Add(1)
			}
		} else {
			c.probation.pushFront(node)
		}
	case wtSegProtected:
		c.protected.moveToFront(node)
	}
}

func (c *SWRWTinyLFUCache[K, V]) unlinkNodeLocked(node *wtNode[K, V]) {
	switch node.seg {
	case wtSegWindow:
		c.window.remove(node)
	case wtSegProbation:
		c.probation.remove(node)
	case wtSegProtected:
		c.protected.remove(node)
	}
	delete(c.items, node.key)
}

// Get retrieves key from the cache, updating TinyLFU frequency and promoting Probationary -> Protected on hit.
func (c *SWRWTinyLFUCache[K, V]) Get(key K) (V, bool) {
	var zero V
	var evicted *wtEvictedItem[K, V]

	c.mu.Lock()
	node, ok := c.items[key]
	if !ok {
		c.mu.Unlock()
		c.misses.Add(1)
		return zero, false
	}
	if node.expiresAtNano > 0 {
		now := c.nowNano()
		if now >= node.expiresAtNano {
			if node.isCompletelyExpired(now) {
				c.unlinkNodeLocked(node)
				c.expired.Add(1)
				if c.onEvict != nil {
					evicted = &wtEvictedItem[K, V]{key: node.key, val: node.val}
				}
			}
			c.mu.Unlock()
			if evicted != nil {
				c.onEvict(evicted.key, evicted.val)
			}
			c.misses.Add(1)
			return zero, false
		}
	}

	c.recordAccessLocked(node.hash)
	c.touchHitLocked(node)
	val := node.val
	c.mu.Unlock()

	c.hits.Add(1)
	return val, true
}

// Peek inspects key without altering TinyLFU frequencies or segment LRU positions.
func (c *SWRWTinyLFUCache[K, V]) Peek(key K) (V, bool) {
	var zero V
	c.mu.Lock()
	defer c.mu.Unlock()
	node, ok := c.items[key]
	if !ok {
		return zero, false
	}
	if node.expiresAtNano > 0 && c.nowNano() >= node.expiresAtNano {
		return zero, false
	}
	return node.val, true
}

// Set inserts or updates key -> val using DefaultTTL (or non-expiring if DefaultTTL <= 0).
func (c *SWRWTinyLFUCache[K, V]) Set(key K, val V) {
	c.SetWithSWR(key, val, c.defaultTTL, 0)
}

// SetWithTTL inserts or updates key -> val with an explicit TTL (ttl <= 0 means non-expiring).
func (c *SWRWTinyLFUCache[K, V]) SetWithTTL(key K, val V, ttl time.Duration) {
	c.SetWithSWR(key, val, ttl, 0)
}

// SetWithSWR inserts or updates key -> val with a freshTTL and an additional staleTTL window
// usable by GetOrLoadSWR.
func (c *SWRWTinyLFUCache[K, V]) SetWithSWR(key K, val V, freshTTL, staleTTL time.Duration) {
	var expNano, staleNano int64
	if freshTTL > 0 {
		now := c.nowNano()
		expNano = now + freshTTL.Nanoseconds()
		if staleTTL > 0 {
			staleNano = expNano + staleTTL.Nanoseconds()
		}
	}

	h := c.hashKey(key)
	var evicted []wtEvictedItem[K, V]

	c.mu.Lock()
	if existing, ok := c.items[key]; ok {
		existing.val = val
		existing.expiresAtNano = expNano
		existing.staleUntilNano = staleNano
		c.recordAccessLocked(h)
		c.touchHitLocked(existing)
		c.mu.Unlock()
		return
	}

	c.recordAccessLocked(h)
	node := &wtNode[K, V]{
		key:            key,
		val:            val,
		hash:           h,
		expiresAtNano:  expNano,
		staleUntilNano: staleNano,
		seg:            wtSegWindow,
	}
	c.items[key] = node
	c.window.pushFront(node)

	if c.window.size > c.windowCap {
		candidate := c.window.popTail()
		if c.mainCap == 0 {
			delete(c.items, candidate.key)
			c.evictions.Add(1)
			if c.onEvict != nil {
				evicted = append(evicted, wtEvictedItem[K, V]{key: candidate.key, val: candidate.val})
			}
		} else if c.probation.size+c.protected.size < c.mainCap {
			candidate.seg = wtSegProbation
			c.probation.pushFront(candidate)
		} else {
			// Ensure Probationary has at least 1 victim if Protected temporarily filled mainCap.
			for c.probation.size == 0 && c.protected.size > 0 {
				demoted := c.protected.popTail()
				demoted.seg = wtSegProbation
				c.probation.pushFront(demoted)
				c.demotions.Add(1)
			}
			victim := c.probation.tail
			now := int64(0)
			victimExpired := false
			if victim.expiresAtNano > 0 {
				now = c.nowNano()
				victimExpired = victim.isCompletelyExpired(now)
			}

			candFreq := c.estimateFreqLocked(candidate.hash)
			victimFreq := c.estimateFreqLocked(victim.hash)
			if victimFreq < 1 {
				// Resident Main entry was observed at least once even if Doorkeeper recently reset.
				victimFreq = 1
			}

			// W-TinyLFU Admission Duel: candidate replaces victim iff victim expired or candFreq > victimFreq.
			if victimExpired || candFreq > victimFreq {
				c.probation.remove(victim)
				delete(c.items, victim.key)
				if victimExpired {
					c.expired.Add(1)
				} else {
					c.evictions.Add(1)
				}
				if c.onEvict != nil {
					evicted = append(evicted, wtEvictedItem[K, V]{key: victim.key, val: victim.val})
				}
				candidate.seg = wtSegProbation
				c.probation.pushFront(candidate)
			} else {
				delete(c.items, candidate.key)
				c.rejectedAdmissions.Add(1)
				c.evictions.Add(1)
				if c.onEvict != nil {
					evicted = append(evicted, wtEvictedItem[K, V]{key: candidate.key, val: candidate.val})
				}
			}
		}
	}
	c.mu.Unlock()

	if c.onEvict != nil {
		for _, ev := range evicted {
			c.onEvict(ev.key, ev.val)
		}
	}
}

// Delete removes key from the cache and returns true if it was present.
func (c *SWRWTinyLFUCache[K, V]) Delete(key K) bool {
	var evicted *wtEvictedItem[K, V]
	c.mu.Lock()
	node, ok := c.items[key]
	if ok {
		c.unlinkNodeLocked(node)
		if c.onEvict != nil {
			evicted = &wtEvictedItem[K, V]{key: node.key, val: node.val}
		}
	}
	c.mu.Unlock()
	if evicted != nil {
		c.onEvict(evicted.key, evicted.val)
	}
	return ok
}

// Purge clears all cached entries and resets the TinyLFU Doorkeeper and 4-bit sketch.
func (c *SWRWTinyLFUCache[K, V]) Purge() {
	c.mu.Lock()
	clear(c.items)
	c.window.clear()
	c.probation.clear()
	c.protected.clear()
	c.doorkeeper.reset()
	c.sketch.reset()
	c.sampleCount = 0
	c.mu.Unlock()
}

// Len returns the current total number of resident items across Window + Probationary + Protected.
func (c *SWRWTinyLFUCache[K, V]) Len() int {
	c.mu.Lock()
	n := len(c.items)
	c.mu.Unlock()
	return n
}

// Capacity returns the configured maximum item capacity.
func (c *SWRWTinyLFUCache[K, V]) Capacity() int { return c.capacity }

// SegmentCapacities returns the (window, probationary, protected) slot capacities.
func (c *SWRWTinyLFUCache[K, V]) SegmentCapacities() (window, probation, protected int) {
	return c.windowCap, c.probationCap, c.protectedCap
}

// SegmentLengths returns the current (window, probationary, protected) resident item counts.
func (c *SWRWTinyLFUCache[K, V]) SegmentLengths() (window, probation, protected int) {
	c.mu.Lock()
	w, pb, pt := c.window.size, c.probation.size, c.protected.size
	c.mu.Unlock()
	return w, pb, pt
}

// EstimateFrequency returns the current TinyLFU estimated frequency (0..16) for key.
func (c *SWRWTinyLFUCache[K, V]) EstimateFrequency(key K) uint8 {
	h := c.hashKey(key)
	c.mu.Lock()
	est := c.estimateFreqLocked(h)
	c.mu.Unlock()
	return est
}

// Stats returns a snapshot of hit/miss/admission/sketch telemetry.
func (c *SWRWTinyLFUCache[K, V]) Stats() SWRWTinyLFUStats {
	hits := c.hits.Load()
	misses := c.misses.Load()
	stale := c.staleHits.Load()
	total := hits + stale + misses
	var rate float64
	if total > 0 {
		rate = float64(hits+stale) / float64(total)
	}
	w, pb, pt := c.SegmentLengths()
	return SWRWTinyLFUStats{
		Hits:               hits,
		Misses:             misses,
		StaleHits:          stale,
		HitRate:            rate,
		Evictions:          c.evictions.Load(),
		RejectedAdmissions: c.rejectedAdmissions.Load(),
		Promotions:         c.promotions.Load(),
		Demotions:          c.demotions.Load(),
		Expired:            c.expired.Load(),
		SketchHalvings:     c.sketchHalvings.Load(),
		WindowLen:          w,
		ProbationLen:       pb,
		ProtectedLen:       pt,
	}
}

// GetOrLoad returns the cached value for key, or coalesces concurrent misses through
// SingleflightGroup so loader runs exactly once per stampede.
func (c *SWRWTinyLFUCache[K, V]) GetOrLoad(
	ctx context.Context,
	key K,
	ttl time.Duration,
	loader func(context.Context, K) (V, error),
) (V, error) {
	if val, ok := c.Get(key); ok {
		return val, nil
	}
	val, _, err := c.sf.Do(ctx, key, func(ldrCtx context.Context) (V, error) {
		if v, ok := c.Get(key); ok {
			return v, nil
		}
		loaded, err := loader(ldrCtx, key)
		if err != nil {
			return loaded, err
		}
		c.SetWithTTL(key, loaded, ttl)
		return loaded, nil
	})
	return val, err
}

// GetOrLoadSWR implements generic Stale-While-Revalidate on SWRWTinyLFUCache:
//   - Fresh hit: returns (val, false, nil) immediately.
//   - Stale-but-usable hit: returns (staleVal, true, nil) immediately without blocking and
//     triggers at most 1 singleflight background refresh to repopulate freshTTL + staleTTL.
//   - Cold miss / completely expired: coalesces concurrent callers via SingleflightGroup.
func (c *SWRWTinyLFUCache[K, V]) GetOrLoadSWR(
	ctx context.Context,
	key K,
	freshTTL, staleTTL time.Duration,
	loader func(context.Context, K) (V, error),
) (val V, stale bool, err error) {
	c.mu.Lock()
	node, exists := c.items[key]
	if exists {
		now := c.nowNano()
		if node.expiresAtNano <= 0 || now < node.expiresAtNano {
			c.recordAccessLocked(node.hash)
			c.touchHitLocked(node)
			v := node.val
			c.mu.Unlock()
			c.hits.Add(1)
			return v, false, nil
		}
		if node.isStaleButUsable(now) {
			c.recordAccessLocked(node.hash)
			c.touchHitLocked(node)
			staleVal := node.val
			c.mu.Unlock()
			c.staleHits.Add(1)
			c.triggerBackgroundSWR(key, freshTTL, staleTTL, loader)
			return staleVal, true, nil
		}
		c.unlinkNodeLocked(node)
		c.expired.Add(1)
	}
	c.mu.Unlock()
	c.misses.Add(1)

	loaded, _, loadErr := c.sf.Do(ctx, key, func(ldrCtx context.Context) (V, error) {
		v, err := loader(ldrCtx, key)
		if err != nil {
			return v, err
		}
		c.SetWithSWR(key, v, freshTTL, staleTTL)
		return v, nil
	})
	return loaded, false, loadErr
}

func (c *SWRWTinyLFUCache[K, V]) triggerBackgroundSWR(
	key K,
	freshTTL, staleTTL time.Duration,
	loader func(context.Context, K) (V, error),
) {
	c.bgMu.Lock()
	if c.bgSet[key] {
		c.bgMu.Unlock()
		return
	}
	c.bgSet[key] = true
	c.bgMu.Unlock()

	go func() {
		defer func() {
			c.bgMu.Lock()
			delete(c.bgSet, key)
			c.bgMu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _, _ = c.sf.Do(bgCtx, key, func(ldrCtx context.Context) (V, error) {
			v, err := loader(ldrCtx, key)
			if err == nil {
				c.SetWithSWR(key, v, freshTTL, staleTTL)
			}
			return v, err
		})
	}()
}

// ============================================================================
// 2. Generic Stampede-Coalescing SingleflightGroup[K, V] & SWRLoader[K, V]
// ============================================================================

// SingleflightPanicError wraps a panic recovered inside a SingleflightGroup loader callback.
type SingleflightPanicError[K comparable] struct {
	Key   K
	Value any
	Stack []byte
}

func (e *SingleflightPanicError[K]) Error() string {
	return fmt.Sprintf("cache: singleflight panic for key %v: %v", e.Key, e.Value)
}

type sfCall[V any] struct {
	done       chan struct{}
	val        V
	err        error
	waiters    int
	everShared bool
	forgotten  bool
	cancelLdr  context.CancelFunc
}

// SingleflightGroup coalesces N concurrent calls for the same comparable key K into
// a single underlying function invocation, with context-cancellation isolation,
// panic-safe error propagation, and Forget(key) support.
type SingleflightGroup[K comparable, V any] struct {
	mu    sync.Mutex
	calls map[K]*sfCall[V]
}

// NewSingleflightGroup creates a new generic SingleflightGroup[K, V].
func NewSingleflightGroup[K comparable, V any]() *SingleflightGroup[K, V] {
	return &SingleflightGroup[K, V]{
		calls: make(map[K]*sfCall[V]),
	}
}

// Do executes fn once for all concurrent callers sharing key, returning (val, shared, err).
// If one caller's ctx cancels while other waiters remain active, only the cancelled caller
// returns ctx.Err() while healthy peers continue waiting; if all waiters cancel, the
// underlying loader context is cancelled immediately.
func (g *SingleflightGroup[K, V]) Do(
	ctx context.Context,
	key K,
	fn func(context.Context) (V, error),
) (val V, shared bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		var zero V
		return zero, false, err
	}

	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[K]*sfCall[V])
	}
	if existing, ok := g.calls[key]; ok {
		existing.waiters++
		existing.everShared = true
		g.mu.Unlock()
		return g.waitCall(ctx, key, existing)
	}

	if ctx.Done() == nil {
		call := &sfCall[V]{
			done:    make(chan struct{}),
			waiters: 1,
		}
		g.calls[key] = call
		g.mu.Unlock()

		g.runLeader(ctx, key, call, fn)

		g.mu.Lock()
		shared = call.everShared
		g.mu.Unlock()
		return call.val, shared, call.err
	}

	ldrCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	call := &sfCall[V]{
		done:      make(chan struct{}),
		waiters:   1,
		cancelLdr: cancel,
	}
	g.calls[key] = call
	g.mu.Unlock()

	go g.runLeader(ldrCtx, key, call, fn)
	return g.waitCall(ctx, key, call)
}

func (g *SingleflightGroup[K, V]) runLeader(
	ldrCtx context.Context,
	key K,
	call *sfCall[V],
	fn func(context.Context) (V, error),
) {
	defer func() {
		if r := recover(); r != nil {
			call.err = &SingleflightPanicError[K]{
				Key:   key,
				Value: r,
				Stack: debug.Stack(),
			}
		}
		if call.cancelLdr != nil {
			call.cancelLdr()
		}
		g.mu.Lock()
		if !call.forgotten && g.calls[key] == call {
			delete(g.calls, key)
		}
		close(call.done)
		g.mu.Unlock()
	}()

	call.val, call.err = fn(ldrCtx)
}

func (g *SingleflightGroup[K, V]) waitCall(
	ctx context.Context,
	key K,
	call *sfCall[V],
) (V, bool, error) {
	if ctx.Done() == nil {
		<-call.done
		g.mu.Lock()
		shared := call.everShared
		g.mu.Unlock()
		return call.val, shared, call.err
	}

	select {
	case <-call.done:
		g.mu.Lock()
		shared := call.everShared
		g.mu.Unlock()
		return call.val, shared, call.err

	case <-ctx.Done():
		g.mu.Lock()
		// Re-check if call finished concurrently with ctx cancellation!
		select {
		case <-call.done:
			shared := call.everShared
			g.mu.Unlock()
			return call.val, shared, call.err
		default:
		}
		call.waiters--
		shared := call.everShared
		if call.waiters <= 0 {
			if !call.forgotten && g.calls[key] == call {
				delete(g.calls, key)
			}
			if call.cancelLdr != nil {
				call.cancelLdr()
			}
		}
		g.mu.Unlock()
		var zero V
		return zero, shared, ctx.Err()
	}
}

// Forget removes key from the active flight table so subsequent Do calls trigger a fresh execution.
func (g *SingleflightGroup[K, V]) Forget(key K) {
	g.mu.Lock()
	if call, ok := g.calls[key]; ok {
		call.forgotten = true
		delete(g.calls, key)
	}
	g.mu.Unlock()
}

// InFlight returns the number of keys currently executing in the SingleflightGroup.
func (g *SingleflightGroup[K, V]) InFlight() int {
	g.mu.Lock()
	n := len(g.calls)
	g.mu.Unlock()
	return n
}

// SWRLoader pairs a SWRWTinyLFUCache[K, V] with stampede-coalescing Stale-While-Revalidate loading.
type SWRLoader[K comparable, V any] struct {
	cache    *SWRWTinyLFUCache[K, V]
	freshTTL time.Duration
	staleTTL time.Duration
	loader   func(context.Context, K) (V, error)
}

// NewSWRLoader constructs a generic Stale-While-Revalidate loader backed by cache.
func NewSWRLoader[K comparable, V any](
	cache *SWRWTinyLFUCache[K, V],
	freshTTL, staleTTL time.Duration,
	loader func(context.Context, K) (V, error),
) *SWRLoader[K, V] {
	return &SWRLoader[K, V]{
		cache:    cache,
		freshTTL: freshTTL,
		staleTTL: staleTTL,
		loader:   loader,
	}
}

// Get returns (value, isStale, err) using Stale-While-Revalidate and Singleflight coalescing.
func (l *SWRLoader[K, V]) Get(ctx context.Context, key K) (V, bool, error) {
	return l.cache.GetOrLoadSWR(ctx, key, l.freshTTL, l.staleTTL, l.loader)
}
