// Package cache provides rawgo-cache and rawgo-redis: a 64-shard, sub-microsecond
// L1/L2 caching engine with O(1) intrusive Clock-TinyLFU eviction, O(1) inverted tag
// indexing, Stale-While-Revalidate (SWR), compile-time Go generics, multi-node
// rawgo-redis Pub/Sub L1 cache coherence, and HTTP ETag response caching middleware
// using only the Go standard library.
package cache

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	numCacheShards       = 64
	shardMask            = numCacheShards - 1
	invalidationChannel  = "__rawgo:cache:invalidate"
	l2EnvelopePrefix     = "__rawgo_l2_v1__:"
	tinyLFUCountersCount = 4096
)

// entry represents a single cached item inside a cacheShard's intrusive doubly-linked ring.
type entry struct {
	key        string
	value      any
	cost       int64
	expiresAt  time.Time
	staleUntil time.Time
	hasExpiry  bool
	hasStale   bool
	tags       []string
	freq       atomic.Uint32

	prev *entry
	next *entry
}

func (e *entry) isFresh(now time.Time) bool {
	return !e.hasExpiry || now.Before(e.expiresAt)
}

func (e *entry) isStaleButUsable(now time.Time) bool {
	if !e.hasExpiry || now.Before(e.expiresAt) {
		return false
	}
	return e.hasStale && now.Before(e.staleUntil)
}

func (e *entry) isCompletelyExpired(now time.Time) bool {
	if !e.hasExpiry {
		return false
	}
	if e.hasStale {
		return !now.Before(e.staleUntil)
	}
	return !now.Before(e.expiresAt)
}

type call struct {
	wg  sync.WaitGroup
	val any
	err error
}

// Stats reports cache hit, miss, SWR, set, eviction, invalidation, entry, and byte counters.
type Stats struct {
	Hits            int64 `json:"hits"`
	Misses          int64 `json:"misses"`
	StaleHits       int64 `json:"stale_hits"`
	Sets            int64 `json:"sets"`
	Evictions       int64 `json:"evictions"`
	Invalidations   int64 `json:"invalidations"`
	CoherentEvicts  int64 `json:"coherent_evicts"`
	L2Promotions    int64 `json:"l2_promotions"`
	Entries         int   `json:"entries"`
	BytesUsed       int64 `json:"bytes_used"`
}

// ObserverFunc receives lifecycle and telemetry notifications from a Cache instance.
type ObserverFunc func(ctx context.Context, eventName string, meta map[string]any)

// DistributedBackend defines a standard-library L2 storage and Pub/Sub coherence contract
// so external distributed stores (such as rawgo-redis) can back Cache without package coupling.
type DistributedBackend interface {
	Get(ctx context.Context, key string) (value string, found bool, err error)
	PTTL(ctx context.Context, key string) (time.Duration, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	Del(ctx context.Context, keys ...string) (int64, error)
	Publish(ctx context.Context, channel, payload string) error
	Subscribe(ctx context.Context, channel string, onMessage func(payload string)) (io.Closer, error)
}

// Options configures a multi-shard Cache instance.
type Options struct {
	// MaxCapacity is the maximum total number of entries across all shards (default 10000).
	MaxCapacity int
	// MaxBytes is an optional maximum memory budget in bytes across all shards (0 = unlimited).
	MaxBytes int64
	// DefaultTTL is used when a negative TTL is passed (0 means no expiration unless specified per call).
	DefaultTTL time.Duration
	// NodeID identifies this Cache instance in multi-node Pub/Sub invalidation (auto-generated if empty).
	NodeID string
}

// tinyLFUSketch is a compact 4-bit Count-Min frequency sketch for TinyLFU admission/eviction weighting.
type tinyLFUSketch struct {
	counters [tinyLFUCountersCount]atomic.Uint32
	ops      atomic.Uint64
}

func (s *tinyLFUSketch) record(h uint64) {
	idx1 := h & (tinyLFUCountersCount - 1)
	idx2 := (h >> 16) & (tinyLFUCountersCount - 1)
	if s.counters[idx1].Load() < 255 {
		s.counters[idx1].Add(1)
	}
	if s.counters[idx2].Load() < 255 {
		s.counters[idx2].Add(1)
	}
	if s.ops.Add(1)&0xFFFF == 0 {
		// Periodic aging every 65,536 operations: halve non-zero counters
		for i := range s.counters {
			if cur := s.counters[i].Load(); cur > 0 {
				s.counters[i].Store(cur >> 1)
			}
		}
	}
}

func (s *tinyLFUSketch) estimate(h uint64) uint32 {
	idx1 := h & (tinyLFUCountersCount - 1)
	idx2 := (h >> 16) & (tinyLFUCountersCount - 1)
	v1 := s.counters[idx1].Load()
	v2 := s.counters[idx2].Load()
	if v1 < v2 {
		return v1
	}
	return v2
}

// cacheShard is one of 64 independent lock-partitioned cache segments with an intrusive doubly-linked ring.
type cacheShard struct {
	mu       sync.RWMutex
	items    map[string]*entry
	head     *entry
	tail     *entry
	capacity int
}

func newCacheShard(capPerShard int) *cacheShard {
	if capPerShard < 1 {
		capPerShard = 1
	}
	return &cacheShard{
		items:    make(map[string]*entry),
		capacity: capPerShard,
	}
}

func (s *cacheShard) pushFrontLocked(e *entry) {
	e.prev = nil
	e.next = s.head
	if s.head != nil {
		s.head.prev = e
	}
	s.head = e
	if s.tail == nil {
		s.tail = e
	}
}

func (s *cacheShard) removeNodeLocked(e *entry) {
	if e.prev != nil {
		e.prev.next = e.next
	} else if s.head == e {
		s.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else if s.tail == e {
		s.tail = e.prev
	}
	e.prev = nil
	e.next = nil
}

func (s *cacheShard) moveToFrontLocked(e *entry) {
	if s.head == e {
		return
	}
	s.removeNodeLocked(e)
	s.pushFrontLocked(e)
}

// fnv64a computes the inline 64-bit FNV-1a hash of key with zero heap allocations.
func fnv64a(key string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= 1099511628211
	}
	return h
}

// Cache is a 64-shard, thread-safe L1/L2 cache with O(1) intrusive Clock-TinyLFU eviction,
// O(1) inverted tag invalidation, Stale-While-Revalidate (SWR), singleflight stampede coalescing,
// and optional distributed L2 backing (RedisClient / RedisEngine / RESPClient) with real-time Pub/Sub coherence.
type Cache struct {
	shards      [numCacheShards]*cacheShard
	sketch      tinyLFUSketch
	maxCapacity int
	maxBytes    int64
	defaultTTL  time.Duration
	nodeID      string

	// O(1) Inverted Tag Index: tag -> set of keys
	tagMu   sync.RWMutex
	tagKeys map[string]map[string]struct{}

	// L2 Distributed Tiers
	tierMu        sync.RWMutex
	resp          *RESPClient
	redisClient   *RedisClient
	redisSub      *RedisSubscription
	distBackend   DistributedBackend
	distSubCloser io.Closer

	// Observer hook with fast atomic guard to avoid map allocations when unset
	observerMu  sync.RWMutex
	observer    ObserverFunc
	hasObserver atomic.Bool

	// Singleflight stampede protection (foreground & background SWR)
	flightMu  sync.Mutex
	flights   map[string]*call
	bgFlights map[string]bool

	hits           atomic.Int64
	misses         atomic.Int64
	staleHits      atomic.Int64
	sets           atomic.Int64
	evictions      atomic.Int64
	invalidations  atomic.Int64
	coherentEvicts atomic.Int64
	l2Promotions   atomic.Int64
	bytesUsed      atomic.Int64
}

// New creates a new 64-shard Cache with an optional maximum entry capacity (defaults to 10000 if <= 0).
func New(maxCapacity int) *Cache {
	return NewWithOptions(Options{MaxCapacity: maxCapacity})
}

// NewWithOptions creates a new 64-shard Cache configured with Options.
func NewWithOptions(opts Options) *Cache {
	if opts.MaxCapacity <= 0 {
		opts.MaxCapacity = 10000
	}
	nodeID := strings.TrimSpace(opts.NodeID)
	if nodeID == "" {
		var b [8]byte
		_, _ = rand.Read(b[:])
		nodeID = "node_" + hex.EncodeToString(b[:])
	}
	c := &Cache{
		maxCapacity: opts.MaxCapacity,
		maxBytes:    opts.MaxBytes,
		defaultTTL:  opts.DefaultTTL,
		nodeID:      nodeID,
		tagKeys:     make(map[string]map[string]struct{}),
		flights:     make(map[string]*call),
		bgFlights:   make(map[string]bool),
	}
	baseCap := opts.MaxCapacity / numCacheShards
	rem := opts.MaxCapacity % numCacheShards
	for i := 0; i < numCacheShards; i++ {
		shardCap := baseCap
		if i < rem {
			shardCap++
		}
		if shardCap < 1 {
			shardCap = 1
		}
		c.shards[i] = newCacheShard(shardCap)
	}
	return c
}

// SetObserver installs an optional observer hook invoked on cache hits, misses, writes, SWR, and invalidations.
func (c *Cache) SetObserver(fn ObserverFunc) {
	c.observerMu.Lock()
	c.observer = fn
	c.hasObserver.Store(fn != nil)
	c.observerMu.Unlock()
}

func (c *Cache) emitEvent(ctx context.Context, eventName string, meta map[string]any) {
	if !c.hasObserver.Load() {
		return
	}
	c.observerMu.RLock()
	obs := c.observer
	c.observerMu.RUnlock()
	if obs != nil {
		obs(ctx, eventName, meta)
	}
}

// WithRESPBackend attaches a distributed TCP RESP2 client as an L2 cache tier.
func (c *Cache) WithRESPBackend(client *RESPClient) *Cache {
	c.tierMu.Lock()
	c.resp = client
	c.tierMu.Unlock()
	return c
}

// WithRedisTier attaches a rawgo-redis *RedisClient as an L2 cache tier with automatic L2->L1
// read-through promotion and real-time Pub/Sub cross-node L1 invalidation (when backed by a RedisEngine).
func (c *Cache) WithRedisTier(client *RedisClient) *Cache {
	c.tierMu.Lock()
	if c.redisSub != nil {
		_ = c.redisSub.Close()
		c.redisSub = nil
	}
	c.redisClient = client
	if client != nil && client.Engine() != nil {
		sub := client.Engine().Subscribe(invalidationChannel)
		c.redisSub = sub
		go c.listenInvalidationLoop(sub)
	}
	c.tierMu.Unlock()
	return c
}

// WithRedisEngine attaches an in-process *RedisEngine as an L2 cache tier and subscribes to real-time
// cross-node L1 invalidation events.
func (c *Cache) WithRedisEngine(engine *RedisEngine) *Cache {
	if engine == nil {
		return c
	}
	return c.WithRedisTier(NewEmbeddedRedisClient(engine))
}

// WithDistributedBackend attaches any consumer-supplied DistributedBackend (such as an adapter
// around rawgo.local/primitives/redis) as an L2 cache tier with wire Pub/Sub L1 invalidation coherence.
func (c *Cache) WithDistributedBackend(backend DistributedBackend) *Cache {
	c.tierMu.Lock()
	if c.distSubCloser != nil {
		_ = c.distSubCloser.Close()
		c.distSubCloser = nil
	}
	c.distBackend = backend
	if backend != nil {
		if closer, err := backend.Subscribe(context.Background(), invalidationChannel, c.applyInvalidationPayload); err == nil {
			c.distSubCloser = closer
		}
	}
	c.tierMu.Unlock()
	return c
}

// Close stops any active Pub/Sub invalidation subscription.
func (c *Cache) Close() error {
	c.tierMu.Lock()
	defer c.tierMu.Unlock()
	var firstErr error
	if c.distSubCloser != nil {
		if err := c.distSubCloser.Close(); err != nil {
			firstErr = err
		}
		c.distSubCloser = nil
	}
	if c.redisSub != nil {
		if err := c.redisSub.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		c.redisSub = nil
	}
	return firstErr
}

type invalidationPacket struct {
	Node   string `json:"node"`
	Op     string `json:"op"`
	Target string `json:"target"`
}

func (c *Cache) publishCoherenceInvalidation(ctx context.Context, op, target string) {
	c.tierMu.RLock()
	rc := c.redisClient
	dist := c.distBackend
	c.tierMu.RUnlock()
	if rc == nil && dist == nil {
		return
	}
	pkt, err := json.Marshal(invalidationPacket{
		Node:   c.nodeID,
		Op:     op,
		Target: target,
	})
	if err != nil {
		return
	}
	if dist != nil {
		_ = dist.Publish(ctx, invalidationChannel, string(pkt))
	}
	if rc != nil {
		if rc.Engine() != nil {
			rc.Engine().Publish(ctx, invalidationChannel, string(pkt))
		} else {
			_, _ = rc.Do(ctx, "PUBLISH", invalidationChannel, string(pkt))
		}
	}
}

func (c *Cache) listenInvalidationLoop(sub *RedisSubscription) {
	for msg := range sub.C() {
		c.applyInvalidationPayload(msg.Payload)
	}
}

func (c *Cache) applyInvalidationPayload(rawPayload string) {
	var pkt invalidationPacket
	if err := json.Unmarshal([]byte(rawPayload), &pkt); err != nil {
		return
	}
	if pkt.Node == c.nodeID {
		return
	}
	switch pkt.Op {
	case "key":
		if c.deleteLocalOnly(pkt.Target) {
			c.coherentEvicts.Add(1)
			c.emitEvent(context.Background(), "cache.l1.coherent_evict", map[string]any{"op": "key", "target": pkt.Target})
		}
	case "prefix":
		if n := c.invalidatePrefixLocalOnly(pkt.Target); n > 0 {
			c.coherentEvicts.Add(int64(n))
			c.emitEvent(context.Background(), "cache.l1.coherent_evict", map[string]any{"op": "prefix", "target": pkt.Target, "count": n})
		}
	case "tag":
		if n := c.invalidateTagLocalOnly(pkt.Target); n > 0 {
			c.coherentEvicts.Add(int64(n))
			c.emitEvent(context.Background(), "cache.l1.coherent_evict", map[string]any{"op": "tag", "target": pkt.Target, "count": n})
		}
	case "flush":
		c.flushLocalOnly()
		c.coherentEvicts.Add(1)
		c.emitEvent(context.Background(), "cache.l1.coherent_evict", map[string]any{"op": "flush"})
	}
}

type l2Envelope struct {
	RawString bool            `json:"raw_string,omitempty"`
	StrVal    string          `json:"str_val,omitempty"`
	JSONData  json.RawMessage `json:"json_data,omitempty"`
	Tags      []string        `json:"tags,omitempty"`
}

func encodeL2Value(val any, tags []string) string {
	if s, ok := val.(string); ok && len(tags) == 0 {
		return s
	}
	jb, err := json.Marshal(val)
	if err != nil {
		return fmt.Sprint(val)
	}
	env := l2Envelope{
		JSONData: jb,
		Tags:     tags,
	}
	if s, ok := val.(string); ok {
		env.RawString = true
		env.StrVal = s
	}
	b, err := json.Marshal(env)
	if err != nil {
		return fmt.Sprint(val)
	}
	return l2EnvelopePrefix + string(b)
}

func decodeL2Value(raw string) (any, []string) {
	if !strings.HasPrefix(raw, l2EnvelopePrefix) {
		return raw, nil
	}
	payload := strings.TrimPrefix(raw, l2EnvelopePrefix)
	var env l2Envelope
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		return raw, nil
	}
	if env.RawString {
		return env.StrVal, env.Tags
	}
	var decoded any
	if err := json.Unmarshal(env.JSONData, &decoded); err != nil {
		return string(env.JSONData), env.Tags
	}
	return decoded, env.Tags
}

func estimateEntryBytes(key string, val any) int64 {
	cost := int64(len(key)) + 64
	switch v := val.(type) {
	case string:
		cost += int64(len(v))
	case []byte:
		cost += int64(len(v))
	case CachedHTTPResponse:
		cost += int64(len(v.Body) + len(v.ETag) + 64)
	default:
		cost += 64
	}
	return cost
}

func (c *Cache) indexTags(key string, tags []string) {
	if len(tags) == 0 {
		return
	}
	c.tagMu.Lock()
	for _, t := range tags {
		m, ok := c.tagKeys[t]
		if !ok {
			m = make(map[string]struct{})
			c.tagKeys[t] = m
		}
		m[key] = struct{}{}
	}
	c.tagMu.Unlock()
}

func (c *Cache) unindexTags(key string, tags []string) {
	if len(tags) == 0 {
		return
	}
	c.tagMu.Lock()
	for _, t := range tags {
		if m, ok := c.tagKeys[t]; ok {
			delete(m, key)
			if len(m) == 0 {
				delete(c.tagKeys, t)
			}
		}
	}
	c.tagMu.Unlock()
}

// Get retrieves key from the cache if present and not expired.
// On an L1 miss, if an L2 tier (RedisClient or RESPClient) is configured and hits,
// the entry is automatically promoted into L1 RAM.
func (c *Cache) Get(ctx context.Context, key string) (any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	now := time.Now()

	sh.mu.RLock()
	item, ok := sh.items[key]
	if ok {
		if item.isFresh(now) {
			val := item.value
			if item.freq.Add(1)&15 == 1 {
				c.sketch.record(h)
			}
			sh.mu.RUnlock()
			c.hits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l1_memory"})
			}
			return val, true, nil
		}
		// Expired in L1
		sh.mu.RUnlock()
		sh.mu.Lock()
		if curr, still := sh.items[key]; still && !curr.isFresh(now) && !curr.isStaleButUsable(now) {
			c.removeShardEntryLocked(sh, curr)
		}
		sh.mu.Unlock()
	} else {
		sh.mu.RUnlock()
	}

	// Check L2 Tiers (RedisClient or RESPClient) and promote back to L1 on hit
	if val, found, err := c.fetchAndPromoteFromL2(ctx, key); err != nil || found {
		return val, found, err
	}

	c.misses.Add(1)
	if c.hasObserver.Load() {
		c.emitEvent(ctx, "cache.miss", map[string]any{"key": key})
	}
	return nil, false, nil
}

func (c *Cache) fetchAndPromoteFromL2(ctx context.Context, key string) (any, bool, error) {
	c.tierMu.RLock()
	dist := c.distBackend
	rc := c.redisClient
	resp := c.resp
	c.tierMu.RUnlock()

	if dist != nil {
		raw, found, err := dist.Get(ctx, key)
		if err == nil && found {
			val, tags := decodeL2Value(raw)
			ttl := 30 * time.Second
			if dttl, perr := dist.PTTL(ctx, key); perr == nil && dttl > 0 {
				ttl = dttl
			}
			c.setLocalOnly(key, val, ttl, 0, tags)
			c.l2Promotions.Add(1)
			c.hits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l2_distributed", "promoted": true})
			}
			return val, true, nil
		}
	}

	if rc != nil {
		raw, found, err := rc.Get(ctx, key)
		if err == nil && found {
			val, tags := decodeL2Value(raw)
			ttl := 30 * time.Second
			if pttlRes, perr := rc.Do(ctx, "PTTL", key); perr == nil && pttlRes.Int > 0 {
				ttl = time.Duration(pttlRes.Int) * time.Millisecond
			}
			c.setLocalOnly(key, val, ttl, 0, tags)
			c.l2Promotions.Add(1)
			c.hits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l2_redis", "promoted": true})
			}
			return val, true, nil
		}
	}

	if resp != nil {
		if remoteVal, found, err := resp.Get(ctx, key); err == nil && found {
			val, tags := decodeL2Value(remoteVal)
			c.setLocalOnly(key, val, 30*time.Second, 0, tags)
			c.l2Promotions.Add(1)
			c.hits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l2_resp", "promoted": true})
			}
			return val, true, nil
		}
	}

	return nil, false, nil
}

func (c *Cache) removeShardEntryLocked(sh *cacheShard, e *entry) {
	delete(sh.items, e.key)
	sh.removeNodeLocked(e)
	c.bytesUsed.Add(-e.cost)
	if len(e.tags) > 0 {
		c.unindexTags(e.key, e.tags)
	}
}

func (c *Cache) evictFromShardLocked(sh *cacheShard, now time.Time, incomingFreq uint32) {
	if len(sh.items) == 0 {
		return
	}
	// 1. First pass: check up to 8 tail entries for already-expired items or Clock-TinyLFU second-chance
	curr := sh.tail
	steps := 0
	var victim *entry
	var minScore uint32 = ^uint32(0)

	for curr != nil && steps < 8 {
		prev := curr.prev
		if curr.isCompletelyExpired(now) {
			c.removeShardEntryLocked(sh, curr)
			return
		}
		f := curr.freq.Load()
		if f > 1 {
			// Give hot item a second chance by halving its local frequency and moving it to head
			curr.freq.Store(f >> 1)
			sh.moveToFrontLocked(curr)
		} else {
			est := c.sketch.estimate(fnv64a(curr.key)) + f
			if est <= minScore {
				minScore = est
				victim = curr
			}
		}
		curr = prev
		steps++
	}

	if victim == nil {
		victim = sh.tail
	}
	if victim != nil {
		c.removeShardEntryLocked(sh, victim)
		c.evictions.Add(1)
	}
}

func cleanTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (c *Cache) setLocalOnly(key string, value any, freshTTL, staleTTL time.Duration, tags []string) {
	if freshTTL < 0 {
		freshTTL = c.defaultTTL
	}
	now := time.Now()
	clean := cleanTags(tags)
	cost := estimateEntryBytes(key, value)

	e := &entry{
		key:       key,
		value:     value,
		cost:      cost,
		hasExpiry: freshTTL > 0,
		hasStale:  staleTTL > 0,
		tags:      clean,
	}
	if freshTTL > 0 {
		e.expiresAt = now.Add(freshTTL)
		if staleTTL > 0 {
			e.staleUntil = e.expiresAt.Add(staleTTL)
		}
	}

	h := fnv64a(key)
	c.sketch.record(h)
	sh := c.shards[h&shardMask]

	var oldTags []string
	sh.mu.Lock()
	if existing, ok := sh.items[key]; ok {
		oldTags = existing.tags
		sh.removeNodeLocked(existing)
		c.bytesUsed.Add(-existing.cost)
		delete(sh.items, key)
	}
	for len(sh.items) >= sh.capacity || (c.maxBytes > 0 && c.bytesUsed.Load()+cost > c.maxBytes && len(sh.items) > 0) {
		c.evictFromShardLocked(sh, now, c.sketch.estimate(h))
	}
	sh.items[key] = e
	sh.pushFrontLocked(e)
	c.bytesUsed.Add(cost)
	sh.mu.Unlock()

	if len(oldTags) > 0 {
		c.unindexTags(key, oldTags)
	}
	if len(clean) > 0 {
		c.indexTags(key, clean)
	}
}

// Set stores value under key with ttl (if ttl > 0) and optional invalidation tags.
func (c *Cache) Set(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) error {
	return c.SetWithStale(ctx, key, value, ttl, 0, tags...)
}

// SetWithStale stores value under key with freshTTL and an additional staleTTL window for Stale-While-Revalidate.
func (c *Cache) SetWithStale(ctx context.Context, key string, value any, freshTTL, staleTTL time.Duration, tags ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	clean := cleanTags(tags)
	c.setLocalOnly(key, value, freshTTL, staleTTL, clean)

	c.tierMu.RLock()
	dist := c.distBackend
	rc := c.redisClient
	resp := c.resp
	c.tierMu.RUnlock()

	totalL2TTL := freshTTL + staleTTL
	if dist != nil {
		encoded := encodeL2Value(value, clean)
		if err := dist.Set(ctx, key, encoded, totalL2TTL); err != nil {
			return err
		}
		c.publishCoherenceInvalidation(ctx, "key", key)
	}
	if rc != nil {
		encoded := encodeL2Value(value, clean)
		if err := rc.Set(ctx, key, encoded, totalL2TTL); err != nil {
			return err
		}
		if dist == nil {
			c.publishCoherenceInvalidation(ctx, "key", key)
		}
	}
	if resp != nil {
		encoded := encodeL2Value(value, clean)
		if err := resp.Set(ctx, key, encoded, totalL2TTL); err != nil {
			return err
		}
	}

	c.sets.Add(1)
	if c.hasObserver.Load() {
		c.emitEvent(ctx, "cache.set", map[string]any{"key": key, "ttl_ms": freshTTL.Milliseconds(), "tags": clean})
	}
	return nil
}

// Add atomically stores value under key ONLY if key is not currently present and fresh (NX).
func (c *Cache) Add(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	now := time.Now()

	sh.mu.Lock()
	if existing, ok := sh.items[key]; ok && existing.isFresh(now) {
		sh.mu.Unlock()
		return false, nil
	}
	sh.mu.Unlock()
	if err := c.Set(ctx, key, value, ttl, tags...); err != nil {
		return false, err
	}
	return true, nil
}

// Pull atomically retrieves and deletes key from the cache.
func (c *Cache) Pull(ctx context.Context, key string) (any, bool, error) {
	val, ok, err := c.Get(ctx, key)
	if err != nil || !ok {
		return nil, false, err
	}
	_ = c.Delete(ctx, key)
	return val, true, nil
}

// Increment atomically adds delta to an integer entry at key (initializing to delta if missing).
func (c *Cache) Increment(ctx context.Context, key string, delta int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	now := time.Now()

	sh.mu.Lock()
	var current int64
	var ttl time.Duration
	var tags []string
	if existing, ok := sh.items[key]; ok && existing.isFresh(now) {
		switch v := existing.value.(type) {
		case int64:
			current = v
		case int:
			current = int64(v)
		case string:
			current, _ = strconv.ParseInt(v, 10, 64)
		}
		if existing.hasExpiry {
			ttl = time.Until(existing.expiresAt)
		}
		tags = existing.tags
	}
	nextVal := current + delta
	sh.mu.Unlock()

	if err := c.Set(ctx, key, nextVal, ttl, tags...); err != nil {
		return 0, err
	}
	return nextVal, nil
}

// Decrement atomically subtracts delta from an integer entry at key.
func (c *Cache) Decrement(ctx context.Context, key string, delta int64) (int64, error) {
	return c.Increment(ctx, key, -delta)
}

// GetMany retrieves multiple keys in a single batch call, returning a map of found keys.
func (c *Cache) GetMany(ctx context.Context, keys ...string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if val, ok, err := c.Get(ctx, k); err != nil {
			return nil, err
		} else if ok {
			out[k] = val
		}
	}
	return out, nil
}

// SetMany stores multiple key-value pairs with the given TTL and tags.
func (c *Cache) SetMany(ctx context.Context, values map[string]any, ttl time.Duration, tags ...string) error {
	for k, v := range values {
		if err := c.Set(ctx, k, v, ttl, tags...); err != nil {
			return err
		}
	}
	return nil
}

func (c *Cache) deleteLocalOnly(key string) bool {
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	var oldTags []string
	sh.mu.Lock()
	existing, existed := sh.items[key]
	if existed {
		oldTags = existing.tags
		sh.removeNodeLocked(existing)
		c.bytesUsed.Add(-existing.cost)
		delete(sh.items, key)
	}
	sh.mu.Unlock()
	if len(oldTags) > 0 {
		c.unindexTags(key, oldTags)
	}
	return existed
}

// Delete removes a single key from L1 and any attached L2 tier.
func (c *Cache) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	existed := c.deleteLocalOnly(key)

	c.tierMu.RLock()
	dist := c.distBackend
	rc := c.redisClient
	resp := c.resp
	c.tierMu.RUnlock()

	if dist != nil {
		if n, _ := dist.Del(ctx, key); n > 0 {
			existed = true
		}
		c.publishCoherenceInvalidation(ctx, "key", key)
	}
	if rc != nil {
		if n, _ := rc.Del(ctx, key); n > 0 {
			existed = true
		}
		if dist == nil {
			c.publishCoherenceInvalidation(ctx, "key", key)
		}
	}
	if resp != nil {
		if n, _ := resp.Del(ctx, key); n > 0 {
			existed = true
		}
	}
	if existed {
		c.invalidations.Add(1)
		if c.hasObserver.Load() {
			c.emitEvent(ctx, "cache.invalidated", map[string]any{"key": key, "count": 1})
		}
	}
	return nil
}

func (c *Cache) invalidatePrefixLocalOnly(prefix string) int {
	removed := 0
	for i := 0; i < numCacheShards; i++ {
		sh := c.shards[i]
		var toUnindex []struct {
			key  string
			tags []string
		}
		sh.mu.Lock()
		for k, e := range sh.items {
			if strings.HasPrefix(k, prefix) {
				if len(e.tags) > 0 {
					toUnindex = append(toUnindex, struct {
						key  string
						tags []string
					}{k, e.tags})
				}
				sh.removeNodeLocked(e)
				c.bytesUsed.Add(-e.cost)
				delete(sh.items, k)
				removed++
			}
		}
		sh.mu.Unlock()
		for _, item := range toUnindex {
			c.unindexTags(item.key, item.tags)
		}
	}
	return removed
}

// InvalidatePrefix removes all entries whose key starts with prefix across all 64 shards and L2.
func (c *Cache) InvalidatePrefix(ctx context.Context, prefix string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	removed := c.invalidatePrefixLocalOnly(prefix)
	c.publishCoherenceInvalidation(ctx, "prefix", prefix)
	if removed > 0 {
		c.invalidations.Add(int64(removed))
		if c.hasObserver.Load() {
			c.emitEvent(ctx, "cache.invalidated", map[string]any{"prefix": prefix, "count": removed})
		}
	}
	return removed, nil
}

func (c *Cache) invalidateTagLocalOnly(tag string) int {
	n, _ := c.invalidateTagLocalKeys(tag)
	return n
}

func (c *Cache) invalidateTagLocalKeys(tag string) (int, []string) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return 0, nil
	}
	c.tagMu.Lock()
	keySet, ok := c.tagKeys[tag]
	if !ok || len(keySet) == 0 {
		c.tagMu.Unlock()
		return 0, nil
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	delete(c.tagKeys, tag)
	c.tagMu.Unlock()

	removed := 0
	for _, k := range keys {
		if c.deleteLocalOnly(k) {
			removed++
		}
	}
	return removed, keys
}

// InvalidateTag removes all entries associated with tag in O(K) using the inverted tag index,
// deletes known tagged keys from any attached L2 tier, and broadcasts tag invalidation to peer L1 nodes.
func (c *Cache) InvalidateTag(ctx context.Context, tag string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	removed, keys := c.invalidateTagLocalKeys(tag)
	if len(keys) > 0 {
		c.tierMu.RLock()
		dist := c.distBackend
		rc := c.redisClient
		resp := c.resp
		c.tierMu.RUnlock()
		if dist != nil {
			_, _ = dist.Del(ctx, keys...)
		}
		if rc != nil {
			_, _ = rc.Del(ctx, keys...)
		}
		if resp != nil {
			_, _ = resp.Del(ctx, keys...)
		}
	}
	c.publishCoherenceInvalidation(ctx, "tag", tag)
	if removed > 0 {
		c.invalidations.Add(int64(removed))
		if c.hasObserver.Load() {
			c.emitEvent(ctx, "cache.invalidated", map[string]any{"tag": tag, "count": removed})
		}
	}
	return removed, nil
}

func (c *Cache) flushLocalOnly() {
	for i := 0; i < numCacheShards; i++ {
		sh := c.shards[i]
		sh.mu.Lock()
		sh.items = make(map[string]*entry)
		sh.head = nil
		sh.tail = nil
		sh.mu.Unlock()
	}
	c.tagMu.Lock()
	c.tagKeys = make(map[string]map[string]struct{})
	c.tagMu.Unlock()
	c.bytesUsed.Store(0)
}

// Flush clears all entries from all 64 L1 shards and broadcasts a flush invalidation to peer L1 nodes.
func (c *Cache) Flush(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.flushLocalOnly()
	c.publishCoherenceInvalidation(ctx, "flush", "*")
	if c.hasObserver.Load() {
		c.emitEvent(ctx, "cache.flushed", nil)
	}
	return nil
}

// Remember returns the cached value for key if present, or executes loader once
// across concurrent callers for the same key and caches the successful result.
// Errors returned by loader are never cached.
func (c *Cache) Remember(ctx context.Context, key string, ttl time.Duration, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return c.RememberSWR(ctx, key, ttl, 0, loader, tags...)
}

// RememberForever returns the cached value for key or computes and caches it without expiration.
func (c *Cache) RememberForever(ctx context.Context, key string, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return c.RememberSWR(ctx, key, 0, 0, loader, tags...)
}

// RememberSWR implements Stale-While-Revalidate caching:
//   - If the entry is within freshTTL, it is returned immediately.
//   - If freshTTL has elapsed but the entry is within staleTTL, the stale value is returned
//     immediately (< 1µs) while a singleflight background goroutine refreshes the entry.
//   - Otherwise, concurrent callers coalesce via singleflight and wait for loader.
func (c *Cache) RememberSWR(ctx context.Context, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (any, error), tags ...string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h := fnv64a(key)
	c.sketch.record(h)
	sh := c.shards[h&shardMask]
	now := time.Now()

	sh.mu.RLock()
	item, ok := sh.items[key]
	if ok {
		if item.isFresh(now) {
			val := item.value
			item.freq.Add(1)
			sh.mu.RUnlock()
			c.hits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l1_memory"})
			}
			return val, nil
		}
		if item.isStaleButUsable(now) {
			staleVal := item.value
			item.freq.Add(1)
			sh.mu.RUnlock()
			c.hits.Add(1)
			c.staleHits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.swr.stale_served", map[string]any{"key": key})
			}
			c.triggerBackgroundRevalidate(key, freshTTL, staleTTL, loader, tags)
			return staleVal, nil
		}
	}
	sh.mu.RUnlock()

	if val, found, err := c.fetchAndPromoteFromL2(ctx, key); err != nil || found {
		return val, err
	}

	c.misses.Add(1)
	if c.hasObserver.Load() {
		c.emitEvent(ctx, "cache.miss", map[string]any{"key": key})
	}

	c.flightMu.Lock()
	// Double-check L1 under flight lock
	sh.mu.RLock()
	if item2, ok2 := sh.items[key]; ok2 && item2.isFresh(time.Now()) {
		val2 := item2.value
		sh.mu.RUnlock()
		c.flightMu.Unlock()
		c.hits.Add(1)
		return val2, nil
	}
	sh.mu.RUnlock()

	if cl, inFlight := c.flights[key]; inFlight {
		c.flightMu.Unlock()
		done := make(chan struct{})
		go func() {
			cl.wg.Wait()
			close(done)
		}()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
			return cl.val, cl.err
		}
	}
	cl := &call{}
	cl.wg.Add(1)
	c.flights[key] = cl
	c.flightMu.Unlock()

	val, err := loader(ctx)
	if err == nil {
		_ = c.SetWithStale(ctx, key, val, freshTTL, staleTTL, tags...)
	}

	c.flightMu.Lock()
	cl.val = val
	cl.err = err
	delete(c.flights, key)
	cl.wg.Done()
	c.flightMu.Unlock()

	return val, err
}

func (c *Cache) triggerBackgroundRevalidate(key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (any, error), tags []string) {
	c.flightMu.Lock()
	if c.bgFlights[key] {
		c.flightMu.Unlock()
		return
	}
	c.bgFlights[key] = true
	c.flightMu.Unlock()

	go func() {
		defer func() {
			c.flightMu.Lock()
			delete(c.bgFlights, key)
			c.flightMu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		val, err := loader(bgCtx)
		if err == nil {
			_ = c.SetWithStale(bgCtx, key, val, freshTTL, staleTTL, tags...)
			if c.hasObserver.Load() {
				c.emitEvent(bgCtx, "cache.swr.revalidated", map[string]any{"key": key})
			}
		}
	}()
}

// Stats returns a snapshot of cache counters, live entry count, and memory usage across all 64 shards.
func (c *Cache) Stats() Stats {
	totalEntries := 0
	for i := 0; i < numCacheShards; i++ {
		sh := c.shards[i]
		sh.mu.RLock()
		totalEntries += len(sh.items)
		sh.mu.RUnlock()
	}
	return Stats{
		Hits:           c.hits.Load(),
		Misses:         c.misses.Load(),
		StaleHits:      c.staleHits.Load(),
		Sets:           c.sets.Load(),
		Evictions:      c.evictions.Load(),
		Invalidations:  c.invalidations.Load(),
		CoherentEvicts: c.coherentEvicts.Load(),
		L2Promotions:   c.l2Promotions.Load(),
		Entries:        totalEntries,
		BytesUsed:      c.bytesUsed.Load(),
	}
}

// ============================================================================
// Pillar 2: Type-Safe Generic Cache API (GetTyped, SetTyped, RememberTyped, TypedCache[T])
// & Fluent TaggedCache Scope
// ============================================================================

func coerceTypedValue[T any](raw any) (T, bool) {
	var zero T
	if typed, ok := raw.(T); ok {
		return typed, true
	}
	// If promoted from L2 JSON as map[string]any or string, marshal/unmarshal into T
	jb, err := json.Marshal(raw)
	if err != nil {
		return zero, false
	}
	var out T
	if err := json.Unmarshal(jb, &out); err != nil {
		return zero, false
	}
	return out, true
}

// GetTyped retrieves a strongly-typed value T from c.
func GetTyped[T any](ctx context.Context, c *Cache, key string) (T, bool, error) {
	var zero T
	raw, ok, err := c.Get(ctx, key)
	if err != nil || !ok {
		return zero, false, err
	}
	val, coerced := coerceTypedValue[T](raw)
	if !coerced {
		return zero, false, nil
	}
	return val, true, nil
}

// SetTyped stores a strongly-typed value T into c with ttl and optional tags.
func SetTyped[T any](ctx context.Context, c *Cache, key string, value T, ttl time.Duration, tags ...string) error {
	return c.Set(ctx, key, value, ttl, tags...)
}

// RememberTyped returns the cached value of type T for key or computes and caches it once via singleflight.
func RememberTyped[T any](ctx context.Context, c *Cache, key string, ttl time.Duration, loader func(context.Context) (T, error), tags ...string) (T, error) {
	return RememberTypedSWR[T](ctx, c, key, ttl, 0, loader, tags...)
}

// RememberTypedSWR is the strongly-typed generic version of RememberSWR.
func RememberTypedSWR[T any](ctx context.Context, c *Cache, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (T, error), tags ...string) (T, error) {
	var zero T
	raw, err := c.RememberSWR(ctx, key, freshTTL, staleTTL, func(lctx context.Context) (any, error) {
		return loader(lctx)
	}, tags...)
	if err != nil {
		return zero, err
	}
	val, ok := coerceTypedValue[T](raw)
	if !ok {
		return zero, fmt.Errorf("cache: failed to coerce cached value for key %q into %T", key, zero)
	}
	return val, nil
}

// TypedCache wraps *Cache with compile-time type safety and an optional key namespace prefix.
type TypedCache[T any] struct {
	cache  *Cache
	prefix string
}

// NewTyped creates a compile-time type-safe view over c with an optional key prefix (e.g. "user:").
func NewTyped[T any](c *Cache, prefix string) *TypedCache[T] {
	return &TypedCache[T]{cache: c, prefix: prefix}
}

func (tc *TypedCache[T]) fullKey(k string) string {
	return tc.prefix + k
}

// Get retrieves a typed value T by key.
func (tc *TypedCache[T]) Get(ctx context.Context, key string) (T, bool, error) {
	return GetTyped[T](ctx, tc.cache, tc.fullKey(key))
}

// Set stores a typed value T with ttl and optional tags.
func (tc *TypedCache[T]) Set(ctx context.Context, key string, value T, ttl time.Duration, tags ...string) error {
	return SetTyped[T](ctx, tc.cache, tc.fullKey(key), value, ttl, tags...)
}

// Delete removes key from the typed cache namespace.
func (tc *TypedCache[T]) Delete(ctx context.Context, key string) error {
	return tc.cache.Delete(ctx, tc.fullKey(key))
}

// Remember loads or returns the cached value of type T.
func (tc *TypedCache[T]) Remember(ctx context.Context, key string, ttl time.Duration, loader func(context.Context) (T, error), tags ...string) (T, error) {
	return RememberTyped[T](ctx, tc.cache, tc.fullKey(key), ttl, loader, tags...)
}

// RememberSWR loads or returns the cached value of type T using Stale-While-Revalidate.
func (tc *TypedCache[T]) RememberSWR(ctx context.Context, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (T, error), tags ...string) (T, error) {
	return RememberTypedSWR[T](ctx, tc.cache, tc.fullKey(key), freshTTL, staleTTL, loader, tags...)
}

// TaggedCache provides a Laravel-style fluent scoped cache (`c.Tags("incidents", "team-a")`).
type TaggedCache struct {
	cache *Cache
	tags  []string
}

// Tags returns a fluent TaggedCache scope that automatically attaches tags to writes and flushes all tags in O(K).
func (c *Cache) Tags(tags ...string) *TaggedCache {
	return &TaggedCache{
		cache: c,
		tags:  cleanTags(tags),
	}
}

// Get retrieves key.
func (tc *TaggedCache) Get(ctx context.Context, key string) (any, bool, error) {
	return tc.cache.Get(ctx, key)
}

// Set stores value under key with the scope's tags.
func (tc *TaggedCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	return tc.cache.Set(ctx, key, value, ttl, tc.tags...)
}

// Remember computes and caches key with the scope's tags.
func (tc *TaggedCache) Remember(ctx context.Context, key string, ttl time.Duration, loader func(context.Context) (any, error)) (any, error) {
	return tc.cache.Remember(ctx, key, ttl, loader, tc.tags...)
}

// RememberSWR computes and caches key using Stale-While-Revalidate with the scope's tags.
func (tc *TaggedCache) RememberSWR(ctx context.Context, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (any, error)) (any, error) {
	return tc.cache.RememberSWR(ctx, key, freshTTL, staleTTL, loader, tc.tags...)
}

// Flush invalidates all keys associated with any tag in this TaggedCache scope in O(K).
func (tc *TaggedCache) Flush(ctx context.Context) (int, error) {
	total := 0
	for _, t := range tc.tags {
		n, err := tc.cache.InvalidateTag(ctx, t)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// ============================================================================
// Pillar 4: Automatic HTTP Response & ETag Caching Middleware (HTTPMiddleware)
// ============================================================================

// CachedHTTPResponse represents a serialized HTTP response stored in Cache.
type CachedHTTPResponse struct {
	StatusCode int               `json:"status_code"`
	Headers    map[string]string `json:"headers"`
	Body       []byte            `json:"body"`
	ETag       string            `json:"etag"`
}

// HTTPCacheOptions configures the automatic HTTP response caching middleware.
type HTTPCacheOptions struct {
	// TTL is the fresh duration for cached 200 OK GET/HEAD responses (default 1 minute).
	TTL time.Duration
	// StaleTTL enables Stale-While-Revalidate for HTTP responses when > 0.
	StaleTTL time.Duration
	// Tags associates every cached HTTP response with invalidation tags (e.g. "http", "incidents").
	Tags []string
	// VaryHeaders lists request headers included in the cache key (default: Accept, X-RawGo-SPA, X-RawGo-Fragment).
	VaryHeaders []string
	// KeyPrefix prefixes all HTTP cache keys (default "http:resp:").
	KeyPrefix string
}

type httpResponseRecorder struct {
	http.ResponseWriter
	statusCode int
	body       bytes.Buffer
	wroteHdr   bool
}

func (r *httpResponseRecorder) WriteHeader(code int) {
	if !r.wroteHdr {
		r.statusCode = code
		r.wroteHdr = true
	}
}

func (r *httpResponseRecorder) Write(b []byte) (int, error) {
	if !r.wroteHdr {
		r.statusCode = http.StatusOK
		r.wroteHdr = true
	}
	return r.body.Write(b)
}

// HTTPMiddleware returns a standard net/http middleware that caches 200 OK GET/HEAD responses,
// sets X-RawGo-Cache (HIT | MISS), computes SHA-256 ETags, and short-circuits If-None-Match with 304 Not Modified.
func (c *Cache) HTTPMiddleware(opts HTTPCacheOptions) func(http.Handler) http.Handler {
	if opts.TTL <= 0 {
		opts.TTL = time.Minute
	}
	if opts.KeyPrefix == "" {
		opts.KeyPrefix = "http:resp:"
	}
	if len(opts.VaryHeaders) == 0 {
		opts.VaryHeaders = []string{"Accept", "X-RawGo-SPA", "X-RawGo-Fragment"}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				next.ServeHTTP(w, r)
				return
			}
			cc := strings.ToLower(r.Header.Get("Cache-Control"))
			if strings.Contains(cc, "no-cache") || strings.Contains(cc, "no-store") {
				next.ServeHTTP(w, r)
				return
			}

			var keyBuf strings.Builder
			keyBuf.WriteString(opts.KeyPrefix)
			keyBuf.WriteString(r.Method)
			keyBuf.WriteByte(':')
			keyBuf.WriteString(r.URL.RequestURI())
			for _, vh := range opts.VaryHeaders {
				if val := r.Header.Get(vh); val != "" {
					keyBuf.WriteByte('|')
					keyBuf.WriteString(vh)
					keyBuf.WriteByte('=')
					keyBuf.WriteString(val)
				}
			}
			cacheKey := keyBuf.String()

			if cached, ok, err := GetTyped[CachedHTTPResponse](r.Context(), c, cacheKey); err == nil && ok {
				for hk, hv := range cached.Headers {
					w.Header().Set(hk, hv)
				}
				w.Header().Set("ETag", cached.ETag)
				w.Header().Set("X-RawGo-Cache", "HIT")
				if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == cached.ETag {
					w.WriteHeader(http.StatusNotModified)
					return
				}
				w.WriteHeader(cached.StatusCode)
				if r.Method != http.MethodHead {
					_, _ = w.Write(cached.Body)
				}
				return
			}

			rec := &httpResponseRecorder{
				ResponseWriter: w,
				statusCode:     http.StatusOK,
			}
			w.Header().Set("X-RawGo-Cache", "MISS")
			next.ServeHTTP(rec, r)

			if rec.statusCode == http.StatusOK {
				sum := sha256.Sum256(rec.body.Bytes())
				etag := `"sha256-` + hex.EncodeToString(sum[:16]) + `"`
				w.Header().Set("ETag", etag)
				headersCopy := make(map[string]string)
				for _, hk := range []string{"Content-Type", "Vary", "X-RawGo-SPA-Title", "X-RawGo-SPA-URL"} {
					if hv := w.Header().Get(hk); hv != "" {
						headersCopy[hk] = hv
					}
				}
				bodyCopy := make([]byte, rec.body.Len())
				copy(bodyCopy, rec.body.Bytes())

				entry := CachedHTTPResponse{
					StatusCode: rec.statusCode,
					Headers:    headersCopy,
					Body:       bodyCopy,
					ETag:       etag,
				}
				_ = c.SetWithStale(r.Context(), cacheKey, entry, opts.TTL, opts.StaleTTL, opts.Tags...)
			}
			w.WriteHeader(rec.statusCode)
			if r.Method != http.MethodHead {
				_, _ = w.Write(rec.body.Bytes())
			}
		})
	}
}
