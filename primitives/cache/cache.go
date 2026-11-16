// Package cache provides rawgo-cache: a zero-dependency, 64-shard, cache-line-padded
// L1/L2 caching engine with configurable eviction policies (Clock-TinyLFU with scan-resistant
// admission, LRU, LFU, FIFO, Random), O(1) sharded inverted tag indexing, Stale-While-Revalidate (SWR),
// proactive refresh-ahead, negative caching, single-lock atomic conditional operations (Add, Replace,
// CompareAndSwap, Increment, Pull), compile-time Go generics, crash-safe FileBackend persistence,
// Gzip compression, key-bound AES-256-GCM encryption, Write-Through / Write-Behind modes,
// multi-node Pub/Sub L1 coherence, and Web-Cache-Deception-safe HTTP ETag middleware.
package cache

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	numCacheShards       = 64
	shardMask            = numCacheShards - 1
	numTagShards         = 32
	tagShardMask         = numTagShards - 1
	invalidationChannel  = "__rawgo:cache:invalidate"
	l2EnvelopePrefix     = "__rawgo_l2_v1__:"
	tinyLFUCountersCount = 4096
	defaultMaxKeyBytes   = 4096
)

// EvictionPolicy selects the victim-selection and admission strategy per cache shard.
type EvictionPolicy uint8

const (
	// PolicyClockTinyLFU (default) uses an O(1) second-chance intrusive ring weighted by
	// a 4-bit Count-Min frequency sketch, with optional TinyLFU cold-scan admission rejection.
	PolicyClockTinyLFU EvictionPolicy = iota
	// PolicyLRU evicts the strict Least-Recently-Used entry at the shard tail, promoting hits.
	PolicyLRU
	// PolicyLFU evicts the entry with the lowest sketch + local access frequency in a bounded tail window.
	PolicyLFU
	// PolicyFIFO evicts entries in strict First-In-First-Out insertion order.
	PolicyFIFO
	// PolicyRandom evicts a pseudo-randomly selected entry in the shard.
	PolicyRandom
	// PolicyWTinyLFU uses a 1% Admission Window LRU + 99% Segmented SLRU
	// (20% Probation + 80% Protected) backed by a 1-bit Doorkeeper Bloom filter
	// and a 4-row, 4-bit Count-Min Sketch with periodic W = 10*capacity halving.
	PolicyWTinyLFU
)

// EvictReason identifies why an entry was removed from L1 memory.
type EvictReason string

const (
	EvictReasonCapacity    EvictReason = "capacity"
	EvictReasonBytes       EvictReason = "max_bytes"
	EvictReasonExpired     EvictReason = "expired"
	EvictReasonDeleted     EvictReason = "deleted"
	EvictReasonInvalidated EvictReason = "invalidated"
	EvictReasonReplaced    EvictReason = "replaced"
	EvictReasonFlushed     EvictReason = "flushed"
)

// EvictCallback is invoked outside shard locks whenever an entry is removed from L1.
type EvictCallback func(key string, value any, reason EvictReason)

// WriteMode controls how mutations propagate to an attached L2 / persistent backend.
type WriteMode uint8

const (
	// WriteModeThrough synchronously writes to L1 and L2 before returning (default).
	WriteModeThrough WriteMode = iota
	// WriteModeBehind writes to L1 immediately and queues asynchronous L2 persistence.
	WriteModeBehind
)

// WriteBehindOverflowPolicy governs behavior when the bounded write-behind buffer is full.
type WriteBehindOverflowPolicy uint8

const (
	// WriteBehindBlock blocks the caller until queue space frees or ctx cancels (default).
	WriteBehindBlock WriteBehindOverflowPolicy = iota
	// WriteBehindSyncFallback falls back to a synchronous L2 write instead of dropping or failing.
	WriteBehindSyncFallback
	// WriteBehindReject returns ErrWriteBehindFull immediately.
	WriteBehindReject
)

type negativeSentinel struct{}

type evictedNotice struct {
	key    string
	val    any
	reason EvictReason
}

// EntryMeta contains value and metadata returned by GetWithMeta for CAS and diagnostics.
type EntryMeta struct {
	Key        string
	Value      any
	Version    uint64
	CostBytes  int64
	ExpiresAt  time.Time
	StaleUntil time.Time
	IsStale    bool
	Tags       []string
}

// entry represents a single cached item inside a cacheShard's intrusive doubly-linked ring.
// Using int64 UnixNano timestamps eliminates two 24-byte time.Time structs (saving 32 bytes/entry
// and avoiding GC pointer scans on *time.Location).
type entry struct {
	key              string
	value            any
	cost             int64
	version          uint64
	expiresAtNano    int64
	staleUntilNano   int64
	refreshAfterNano int64
	computeNanos     int64
	hash             uint64
	tags             []string
	freq             atomic.Uint32
	negative         bool
	wseg             uint8

	prev *entry
	next *entry
}

func (e *entry) hasExpiry() bool { return e.expiresAtNano > 0 }
func (e *entry) hasStale() bool  { return e.staleUntilNano > e.expiresAtNano && e.expiresAtNano > 0 }

func (e *entry) isFresh(nowNano int64) bool {
	return e.expiresAtNano <= 0 || nowNano < e.expiresAtNano
}

func (e *entry) isStaleButUsable(nowNano int64) bool {
	if e.expiresAtNano <= 0 || nowNano < e.expiresAtNano {
		return false
	}
	return e.staleUntilNano > e.expiresAtNano && nowNano < e.staleUntilNano
}

func (e *entry) isCompletelyExpired(nowNano int64) bool {
	if e.expiresAtNano <= 0 {
		return false
	}
	if e.staleUntilNano > e.expiresAtNano {
		return nowNano >= e.staleUntilNano
	}
	return nowNano >= e.expiresAtNano
}

// Stats reports cache hit, miss, SWR, negative hit, eviction, admission, L2, and memory metrics.
type Stats struct {
	Hits               int64   `json:"hits"`
	Misses             int64   `json:"misses"`
	HitRatio           float64 `json:"hit_ratio"`
	StaleHits          int64   `json:"stale_hits"`
	NegativeHits       int64   `json:"negative_hits"`
	RefreshAheadRuns   int64   `json:"refresh_ahead_runs"`
	Sets               int64   `json:"sets"`
	Evictions          int64   `json:"evictions"`
	ExpiredCleaned     int64   `json:"expired_cleaned"`
	RejectedAdmissions int64   `json:"rejected_admissions"`
	Invalidations      int64   `json:"invalidations"`
	CoherentEvicts     int64   `json:"coherent_evicts"`
	L2Promotions       int64   `json:"l2_promotions"`
	L2Errors           int64   `json:"l2_errors"`
	WriteBehindQueued   int64   `json:"write_behind_queued"`
	WriteBehindPending  int     `json:"write_behind_pending"`
	XFetchRefreshes     int64   `json:"xfetch_refreshes"`
	CuckooShortCircuits int64   `json:"cuckoo_short_circuits"`
	Entries             int     `json:"entries"`
	BytesUsed           int64   `json:"bytes_used"`
}

// HealthStatus describes the operational state of L1 memory and any attached L2 backend.
type HealthStatus struct {
	Healthy      bool   `json:"healthy"`
	Degraded     bool   `json:"degraded"`
	Closed       bool   `json:"closed"`
	L1Entries    int    `json:"l1_entries"`
	L1BytesUsed  int64  `json:"l1_bytes_used"`
	L2Configured bool   `json:"l2_configured"`
	L2Error      string `json:"l2_error,omitempty"`
}

// ObserverFunc receives lifecycle and telemetry notifications from a Cache instance.
type ObserverFunc func(ctx context.Context, eventName string, meta map[string]any)

// DistributedBackend defines a standard-library L2 storage and Pub/Sub coherence contract
// so external distributed or persistent stores (such as rawgo-redis or FileBackend) can back Cache.
type DistributedBackend interface {
	Get(ctx context.Context, key string) (value string, found bool, err error)
	PTTL(ctx context.Context, key string) (time.Duration, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	Del(ctx context.Context, keys ...string) (int64, error)
	Publish(ctx context.Context, channel, payload string) error
	Subscribe(ctx context.Context, channel string, onMessage func(payload string)) (io.Closer, error)
}

// Options configures a 64-shard Cache instance.
type Options struct {
	// MaxCapacity is the maximum total number of entries across all shards (default 10000).
	MaxCapacity int
	// MaxBytes is an optional maximum memory budget in bytes across all shards (0 = unlimited).
	MaxBytes int64
	// MaxEntryBytes caps the maximum byte cost of any single entry (0 = bounded by MaxBytes if set).
	MaxEntryBytes int64
	// MaxKeyBytes caps the maximum byte length of a key (default 4096).
	MaxKeyBytes int
	// DefaultTTL is used when a negative TTL is passed (0 means non-expiring unless specified per call).
	DefaultTTL time.Duration
	// NegativeTTL caches ErrNotFound results from Remember/ReadThrough loaders for this duration when > 0.
	NegativeTTL time.Duration
	// TTLJitterRatio applies random uniform jitter in [-ratio, +ratio] (0.0..0.5) to positive TTLs to prevent cache avalanches.
	TTLJitterRatio float64
	// RefreshAheadRatio (0.0..0.9) triggers proactive background refresh in Remember/RememberSWR when
	// less than this fraction of freshTTL remains (e.g. 0.2 refreshes in the final 20% of TTL).
	RefreshAheadRatio float64
	// LoaderTimeout bounds detached singleflight loader execution (default 30s).
	LoaderTimeout time.Duration
	// CleanupInterval starts an optional background active-expiration sweep ticker ONLY when > 0.
	CleanupInterval time.Duration

	// Policy selects the shard eviction strategy (default PolicyClockTinyLFU).
	Policy EvictionPolicy
	// RejectColdAdmissions enables strict TinyLFU admission filtering under PolicyClockTinyLFU,
	// rejecting cold scan items whose estimated frequency is lower than the eviction victim's.
	RejectColdAdmissions bool
	// OnEvict is invoked outside shard locks when entries are evicted, expired, replaced, or deleted.
	OnEvict EvictCallback
	// DefaultLoader enables automatic read-through loading on Get(ctx, key) misses when non-nil.
	DefaultLoader func(ctx context.Context, key string) (any, error)

	// Codec customizes L2/persistent value serialization (default JSONCodec).
	Codec Codec
	// CompressThresholdBytes gzip-compresses L2/persistent envelopes >= this byte size when > 0.
	CompressThresholdBytes int
	// MaxDecompressedBytes caps gzip decompression size on L2/persistent reads (default 64 MiB).
	MaxDecompressedBytes int64
	// EncryptionKey (16, 24, or 32 bytes) enables key-bound AES-GCM authenticated encryption on L2/persistent envelopes.
	EncryptionKey []byte

	// WriteMode selects WriteModeThrough (default) or WriteModeBehind for L2 mutations.
	WriteMode WriteMode
	// WriteBehindBufferSize sets the bounded channel capacity when WriteMode == WriteModeBehind (default 1024).
	WriteBehindBufferSize int
	// WriteBehindWorkers sets the async worker count when WriteMode == WriteModeBehind (default 2).
	WriteBehindWorkers int
	// WriteBehindOverflow governs behavior when the write-behind buffer is full (default WriteBehindBlock).
	WriteBehindOverflow WriteBehindOverflowPolicy
	// FailOpenL2 degrades gracefully to L1 when L2 reads/writes fail rather than returning L2 errors.
	FailOpenL2 bool

	// NodeID identifies this Cache instance in multi-node Pub/Sub invalidation (auto-generated if empty).
	NodeID string
	// CuckooFilter optionally attaches a pre-populated or maintained *CuckooFilter to short-circuit definite L2 misses.
	CuckooFilter *CuckooFilter
}

// tinyLFUSketch is a compact Count-Min frequency sketch for TinyLFU admission/eviction weighting.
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

// cacheShard is one of 64 independent lock-partitioned cache segments, padded to avoid false sharing.
type cacheShard struct {
	mu       sync.RWMutex
	items    map[string]*entry
	head     *entry
	tail     *entry
	wtlfu    *shardWTinyLFU
	capacity int
	rngState uint64
	hits     atomic.Int64
	_        [24]byte // cache-line padding to isolate adjacent shard mutexes & hit counters across CPU cores
}

func newCacheShard(capPerShard int, seed uint64) *cacheShard {
	if capPerShard < 1 {
		capPerShard = 1
	}
	if seed == 0 {
		seed = 0x9e3779b97f4a7c15
	}
	return &cacheShard{
		items:    make(map[string]*entry),
		capacity: capPerShard,
		rngState: seed,
	}
}

func (s *cacheShard) nextRandLocked() uint64 {
	x := s.rngState
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	s.rngState = x
	return x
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
	if s.wtlfu != nil && e.wseg != 0 {
		s.wtlfu.removeLocked(e)
		return
	}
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

type tagShard struct {
	mu      sync.RWMutex
	tagKeys map[string]map[string]struct{}
	_       [48]byte
}

type flightCall struct {
	done      chan struct{}
	val       any
	err       error
	waiters   int
	cancelLdr context.CancelFunc
}

type flightShard struct {
	mu        sync.Mutex
	flights   map[string]*flightCall
	bgFlights map[string]bool
	_         [40]byte
}

type writeBehindOp struct {
	isDel   bool
	keys    []string
	key     string
	encoded string
	ttl     time.Duration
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

// Cache is a 64-shard, thread-safe L1/L2 cache with configurable eviction policies,
// sharded inverted tag invalidation, Stale-While-Revalidate (SWR), proactive refresh-ahead,
// negative caching, sharded singleflight stampede coalescing, persistent/remote L2 backing,
// optional Gzip + key-bound AES-GCM envelopes, and Write-Through / Write-Behind modes.
type Cache struct {
	shards               [numCacheShards]*cacheShard
	tagShards            [numTagShards]tagShard
	flightShards         [numCacheShards]flightShard
	sketch               tinyLFUSketch
	maxCapacity          int
	maxBytes             int64
	maxEntryBytes        int64
	maxKeyBytes          int
	defaultTTL           time.Duration
	negativeTTL          time.Duration
	ttlJitterRatio       float64
	refreshAheadRatio    float64
	loaderTimeout        time.Duration
	policy               EvictionPolicy
	rejectColdAdmissions bool
	onEvict              EvictCallback
	defaultLoader        func(context.Context, string) (any, error)
	writeMode            WriteMode
	wbOverflow           WriteBehindOverflowPolicy
	failOpenL2           bool
	nodeID               string

	transformer    *envelopeTransformer
	transformerErr error
	jitterSeed     atomic.Uint64
	xfetchSeed     atomic.Uint64
	versionSeq     atomic.Uint64
	cuckooFilter   atomic.Pointer[CuckooFilter]

	// L2 Distributed / Persistent Tiers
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

	// Optional background lifecycle (reaper & write-behind workers — started ONLY when configured)
	closed    atomic.Bool
	stopCh    chan struct{}
	wbCh      chan writeBehindOp
	bgWG      sync.WaitGroup
	closeOnce sync.Once
	closeErr  error

	// Lock-free telemetry counters
	hits               atomic.Int64
	misses             atomic.Int64
	staleHits          atomic.Int64
	negativeHits       atomic.Int64
	refreshAheadRuns   atomic.Int64
	sets               atomic.Int64
	evictions          atomic.Int64
	expiredCleaned     atomic.Int64
	rejectedAdmissions atomic.Int64
	invalidations      atomic.Int64
	coherentEvicts     atomic.Int64
	l2Promotions       atomic.Int64
	l2Errors           atomic.Int64
	wbQueued            atomic.Int64
	wbInFlight          atomic.Int64
	xfetchRefreshes     atomic.Int64
	cuckooShortCircuits atomic.Int64
	entryCount          atomic.Int64
	bytesUsed           atomic.Int64
}

// New creates a new 64-shard Cache with an optional maximum entry capacity (defaults to 10000 if <= 0).
func New(maxCapacity int) *Cache {
	return NewWithOptions(Options{MaxCapacity: maxCapacity})
}

// NewChecked creates a new 64-shard Cache and validates cryptographic / configuration options up front.
func NewChecked(opts Options) (*Cache, error) {
	c := NewWithOptions(opts)
	if c.transformerErr != nil {
		_ = c.Close()
		return nil, c.transformerErr
	}
	return c, nil
}

// NewWithOptions creates a new 64-shard Cache configured with Options.
// Zero background goroutines are started unless CleanupInterval > 0 or WriteMode == WriteModeBehind.
func NewWithOptions(opts Options) *Cache {
	if opts.MaxCapacity <= 0 {
		opts.MaxCapacity = 10000
	}
	if opts.MaxKeyBytes <= 0 {
		opts.MaxKeyBytes = defaultMaxKeyBytes
	}
	if opts.LoaderTimeout <= 0 {
		opts.LoaderTimeout = 30 * time.Second
	}
	if opts.TTLJitterRatio < 0 {
		opts.TTLJitterRatio = 0
	} else if opts.TTLJitterRatio > 0.5 {
		opts.TTLJitterRatio = 0.5
	}
	if opts.RefreshAheadRatio < 0 {
		opts.RefreshAheadRatio = 0
	} else if opts.RefreshAheadRatio > 0.9 {
		opts.RefreshAheadRatio = 0.9
	}

	nodeID := strings.TrimSpace(opts.NodeID)
	var seedBytes [8]byte
	_, _ = rand.Read(seedBytes[:])
	if nodeID == "" {
		nodeID = "node_" + hex.EncodeToString(seedBytes[:])
	}

	var encKeyCopy []byte
	if len(opts.EncryptionKey) > 0 {
		encKeyCopy = make([]byte, len(opts.EncryptionKey))
		copy(encKeyCopy, opts.EncryptionKey)
	}
	tr, trErr := newEnvelopeTransformer(opts.Codec, opts.CompressThresholdBytes, opts.MaxDecompressedBytes, encKeyCopy)

	c := &Cache{
		maxCapacity:          opts.MaxCapacity,
		maxBytes:             opts.MaxBytes,
		maxEntryBytes:        opts.MaxEntryBytes,
		maxKeyBytes:          opts.MaxKeyBytes,
		defaultTTL:           opts.DefaultTTL,
		negativeTTL:          opts.NegativeTTL,
		ttlJitterRatio:       opts.TTLJitterRatio,
		refreshAheadRatio:    opts.RefreshAheadRatio,
		loaderTimeout:        opts.LoaderTimeout,
		policy:               opts.Policy,
		rejectColdAdmissions: opts.RejectColdAdmissions,
		onEvict:              opts.OnEvict,
		defaultLoader:        opts.DefaultLoader,
		writeMode:            opts.WriteMode,
		wbOverflow:           opts.WriteBehindOverflow,
		failOpenL2:           opts.FailOpenL2,
		nodeID:               nodeID,
		transformer:          tr,
		transformerErr:       trErr,
		stopCh:               make(chan struct{}),
	}
	c.jitterSeed.Store(uint64(time.Now().UnixNano()) ^ 0x517cc1b727220a95)
	c.xfetchSeed.Store(uint64(time.Now().UnixNano()) ^ 0x9e3779b97f4a7c15)
	if opts.CuckooFilter != nil {
		c.cuckooFilter.Store(opts.CuckooFilter)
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
		sh := newCacheShard(shardCap, uint64(i+1)*0x9e3779b97f4a7c15)
		if opts.Policy == PolicyWTinyLFU {
			sh.wtlfu = newShardWTinyLFU(shardCap)
		}
		c.shards[i] = sh
		c.flightShards[i].flights = make(map[string]*flightCall)
		c.flightShards[i].bgFlights = make(map[string]bool)
	}
	for i := 0; i < numTagShards; i++ {
		c.tagShards[i].tagKeys = make(map[string]map[string]struct{})
	}

	if opts.CleanupInterval > 0 {
		c.bgWG.Add(1)
		go c.reaperLoop(opts.CleanupInterval)
	}
	if opts.WriteMode == WriteModeBehind {
		bufSize := opts.WriteBehindBufferSize
		if bufSize <= 0 {
			bufSize = 1024
		}
		workers := opts.WriteBehindWorkers
		if workers <= 0 {
			workers = 2
		}
		c.wbCh = make(chan writeBehindOp, bufSize)
		for w := 0; w < workers; w++ {
			c.bgWG.Add(1)
			go c.writeBehindWorker()
		}
	}
	return c
}

func (c *Cache) validateKey(key string) error {
	_, err := c.hashAndValidateKey(key)
	return err
}

func (c *Cache) hashAndValidateKey(key string) (uint64, error) {
	n := len(key)
	if n == 0 || n > c.maxKeyBytes {
		return 0, ErrInvalidKey
	}
	var h uint64 = 14695981039346656037
	for i := 0; i < n; i++ {
		b := key[i]
		if b == 0 {
			return 0, ErrInvalidKey
		}
		h ^= uint64(b)
		h *= 1099511628211
	}
	return h, nil
}

func (c *Cache) applyJitter(ttl time.Duration) time.Duration {
	if ttl <= 0 || c.ttlJitterRatio <= 0 {
		return ttl
	}
	s := c.jitterSeed.Add(0x9e3779b97f4a7c15)
	s = (s ^ (s >> 30)) * 0xbf58476d1ce4e5b9
	s = (s ^ (s >> 27)) * 0x94d049bb133111eb
	s = s ^ (s >> 31)
	// Map s into [-1.0, +1.0]
	unit := (float64(s&0xFFFF)/32767.5 - 1.0) * c.ttlJitterRatio
	jittered := time.Duration(float64(ttl) * (1.0 + unit))
	if jittered < time.Millisecond {
		return time.Millisecond
	}
	return jittered
}

func (c *Cache) checkEntryBudget(cost int64) error {
	if c.maxEntryBytes > 0 && cost > c.maxEntryBytes {
		return ErrEntryTooLarge
	}
	if c.maxBytes > 0 && cost > c.maxBytes {
		return ErrEntryTooLarge
	}
	return nil
}

func (c *Cache) reaperLoop(interval time.Duration) {
	defer c.bgWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			_ = c.DeleteExpired(context.Background())
		}
	}
}

func (c *Cache) writeBehindWorker() {
	defer c.bgWG.Done()
	for op := range c.wbCh {
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if op.isDel {
			_ = c.execL2DeleteSync(bgCtx, op.keys...)
		} else {
			_ = c.execL2SetEncodedSync(bgCtx, op.key, op.encoded, op.ttl)
		}
		cancel()
		c.wbInFlight.Add(-1)
	}
}

// FlushWriteBehind waits until all queued and in-flight WriteModeBehind operations have finished writing to L2.
func (c *Cache) FlushWriteBehind(ctx context.Context) error {
	if c.wbCh == nil {
		return nil
	}
	for len(c.wbCh) > 0 || c.wbInFlight.Load() > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	return nil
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

func (c *Cache) fireEvicted(notices []evictedNotice) {
	if c.onEvict == nil || len(notices) == 0 {
		return
	}
	for _, n := range notices {
		if _, isNeg := n.val.(negativeSentinel); !isNeg {
			c.onEvict(n.key, n.val, n.reason)
		}
	}
}

// WithRESPBackend attaches a distributed pooled TCP RESP2 client as an L2 cache tier.
func (c *Cache) WithRESPBackend(client *RESPClient) *Cache {
	c.tierMu.Lock()
	c.resp = client
	c.tierMu.Unlock()
	return c
}

// WithRedisTier attaches a *RedisClient as an L2 cache tier with automatic L2->L1
// read-through promotion and real-time Pub/Sub cross-node L1 invalidation.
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
		c.bgWG.Add(1)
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

// WithDistributedBackend attaches any consumer-supplied DistributedBackend (such as rawgo-redis or FileBackend)
// as an L2 cache tier with optional Pub/Sub L1 invalidation coherence.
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

// Close stops background reapers, drains pending write-behind operations, closes Pub/Sub
// invalidation subscriptions, and waits for active background SWR tasks to finish.
func (c *Cache) Close() error {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		close(c.stopCh)
		if c.wbCh != nil {
			close(c.wbCh)
		}

		c.tierMu.Lock()
		if c.distSubCloser != nil {
			if err := c.distSubCloser.Close(); err != nil && c.closeErr == nil {
				c.closeErr = err
			}
			c.distSubCloser = nil
		}
		if c.redisSub != nil {
			if err := c.redisSub.Close(); err != nil && c.closeErr == nil {
				c.closeErr = err
			}
			c.redisSub = nil
		}
		c.tierMu.Unlock()

		c.bgWG.Wait()
	})
	return c.closeErr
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
	defer c.bgWG.Done()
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
		if c.deleteLocalOnly(pkt.Target, EvictReasonInvalidated) {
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

func estimateEntryBytes(key string, val any) int64 {
	cost := int64(len(key)) + 64
	switch v := val.(type) {
	case string:
		cost += int64(len(v))
	case []byte:
		cost += int64(len(v))
	case CachedHTTPResponse:
		cost += int64(len(v.Body) + len(v.ETag) + 64)
	case rawCodecPayload:
		cost += int64(len(v.data))
	case negativeSentinel:
		cost += 8
	default:
		cost += 64
	}
	return cost
}

func (c *Cache) indexTags(key string, tags []string) {
	for _, t := range tags {
		ts := &c.tagShards[fnv64a(t)&tagShardMask]
		ts.mu.Lock()
		m, ok := ts.tagKeys[t]
		if !ok {
			m = make(map[string]struct{})
			ts.tagKeys[t] = m
		}
		m[key] = struct{}{}
		ts.mu.Unlock()
	}
}

func (c *Cache) unindexTags(key string, tags []string) {
	for _, t := range tags {
		ts := &c.tagShards[fnv64a(t)&tagShardMask]
		ts.mu.Lock()
		if m, ok := ts.tagKeys[t]; ok {
			delete(m, key)
			if len(m) == 0 {
				delete(ts.tagKeys, t)
			}
		}
		ts.mu.Unlock()
	}
}

type unindexPair struct {
	key  string
	tags []string
}

// detachShardEntryLocked removes e from sh.items and the ring while holding sh.mu.Lock(),
// returning tag cleanup and eviction notice work to execute AFTER sh.mu.Unlock() (eliminating nested locks).
func (c *Cache) detachShardEntryLocked(sh *cacheShard, e *entry, reason EvictReason, unindex *[]unindexPair, notices *[]evictedNotice) {
	delete(sh.items, e.key)
	sh.removeNodeLocked(e)
	c.bytesUsed.Add(-e.cost)
	c.entryCount.Add(-1)
	if len(e.tags) > 0 {
		*unindex = append(*unindex, unindexPair{key: e.key, tags: e.tags})
	}
	if c.onEvict != nil {
		*notices = append(*notices, evictedNotice{key: e.key, val: e.value, reason: reason})
	}
}

func (c *Cache) evictOneLocked(sh *cacheShard, nowNano int64, incomingFreq uint32, reason EvictReason, unindex *[]unindexPair, notices *[]evictedNotice) (admit bool) {
	if len(sh.items) == 0 {
		return true
	}

	switch c.policy {
	case PolicyLRU, PolicyFIFO:
		// Tail is oldest (FIFO) or least-recently-used (LRU)
		curr := sh.tail
		for steps := 0; curr != nil && steps < 4; steps++ {
			if curr.isCompletelyExpired(nowNano) {
				c.detachShardEntryLocked(sh, curr, EvictReasonExpired, unindex, notices)
				c.expiredCleaned.Add(1)
				return true
			}
			curr = curr.prev
		}
		c.detachShardEntryLocked(sh, sh.tail, reason, unindex, notices)
		c.evictions.Add(1)
		return true

	case PolicyRandom:
		target := int(sh.nextRandLocked() % uint64(len(sh.items)))
		i := 0
		for _, cand := range sh.items {
			if cand.isCompletelyExpired(nowNano) {
				c.detachShardEntryLocked(sh, cand, EvictReasonExpired, unindex, notices)
				c.expiredCleaned.Add(1)
				return true
			}
			if i == target {
				c.detachShardEntryLocked(sh, cand, reason, unindex, notices)
				c.evictions.Add(1)
				return true
			}
			i++
		}
		return true

	case PolicyLFU:
		curr := sh.tail
		var victim *entry
		var minScore uint32 = ^uint32(0)
		for steps := 0; curr != nil && steps < 12; steps++ {
			if curr.isCompletelyExpired(nowNano) {
				c.detachShardEntryLocked(sh, curr, EvictReasonExpired, unindex, notices)
				c.expiredCleaned.Add(1)
				return true
			}
			score := c.sketch.estimate(fnv64a(curr.key)) + curr.freq.Load()
			if score <= minScore {
				minScore = score
				victim = curr
			}
			curr = curr.prev
		}
		if victim == nil {
			victim = sh.tail
		}
		c.detachShardEntryLocked(sh, victim, reason, unindex, notices)
		c.evictions.Add(1)
		return true

	default: // PolicyClockTinyLFU
		curr := sh.tail
		var victim *entry
		var minScore uint32 = ^uint32(0)
		for steps := 0; curr != nil && steps < 8; steps++ {
			prev := curr.prev
			if curr.isCompletelyExpired(nowNano) {
				c.detachShardEntryLocked(sh, curr, EvictReasonExpired, unindex, notices)
				c.expiredCleaned.Add(1)
				return true
			}
			f := curr.freq.Load()
			if f > 1 {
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
		}
		if victim == nil {
			victim = sh.tail
			if victim != nil {
				minScore = c.sketch.estimate(fnv64a(victim.key)) + victim.freq.Load()
			}
		}
		if c.rejectColdAdmissions && victim != nil && incomingFreq < minScore {
			c.rejectedAdmissions.Add(1)
			return false
		}
		if victim != nil {
			c.detachShardEntryLocked(sh, victim, reason, unindex, notices)
			c.evictions.Add(1)
		}
		return true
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

func (c *Cache) buildEntry(key string, value any, freshTTL, staleTTL time.Duration, tags []string, isNegative bool) (*entry, error) {
	if freshTTL < 0 {
		freshTTL = c.defaultTTL
	}
	if freshTTL > 0 && !isNegative {
		freshTTL = c.applyJitter(freshTTL)
	}
	clean := cleanTags(tags)
	cost := estimateEntryBytes(key, value)
	if err := c.checkEntryBudget(cost); err != nil {
		return nil, err
	}

	e := &entry{
		key:      key,
		value:    value,
		cost:     cost,
		version:  c.versionSeq.Add(1),
		tags:     clean,
		negative: isNegative,
	}
	if freshTTL > 0 {
		nowNano := time.Now().UnixNano()
		e.expiresAtNano = nowNano + freshTTL.Nanoseconds()
		if staleTTL > 0 {
			e.staleUntilNano = e.expiresAtNano + staleTTL.Nanoseconds()
		}
		if c.refreshAheadRatio > 0 && !isNegative {
			leadNano := int64(float64(freshTTL.Nanoseconds()) * (1.0 - c.refreshAheadRatio))
			e.refreshAfterNano = nowNano + leadNano
		}
	}
	return e, nil
}

func (c *Cache) setLocalEntry(h uint64, e *entry) {
	e.hash = h
	if c.policy == PolicyWTinyLFU {
		c.setLocalEntryWTinyLFU(h, e)
		return
	}
	c.sketch.record(h)
	incomingFreq := c.sketch.estimate(h)
	sh := c.shards[h&shardMask]
	var nowNano int64
	if e.expiresAtNano > 0 || len(sh.items) >= sh.capacity || c.maxBytes > 0 {
		nowNano = time.Now().UnixNano()
	}

	var unindex []unindexPair
	var notices []evictedNotice

	sh.mu.Lock()
	if existing, ok := sh.items[e.key]; ok {
		c.detachShardEntryLocked(sh, existing, EvictReasonReplaced, &unindex, &notices)
	} else {
		for len(sh.items) >= sh.capacity || (c.maxBytes > 0 && c.bytesUsed.Load()+e.cost > c.maxBytes && len(sh.items) > 0) {
			reason := EvictReasonCapacity
			if len(sh.items) < sh.capacity {
				reason = EvictReasonBytes
			}
			if !c.evictOneLocked(sh, nowNano, incomingFreq, reason, &unindex, &notices) {
				sh.mu.Unlock()
				for _, u := range unindex {
					c.unindexTags(u.key, u.tags)
				}
				c.fireEvicted(notices)
				return
			}
		}
	}
	sh.items[e.key] = e
	sh.pushFrontLocked(e)
	c.bytesUsed.Add(e.cost)
	c.entryCount.Add(1)
	sh.mu.Unlock()

	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	if len(e.tags) > 0 {
		c.indexTags(e.key, e.tags)
	}
	c.fireEvicted(notices)
}

func unwrapUntyped(val any) any {
	rcp, ok := val.(rawCodecPayload)
	if !ok {
		return val
	}
	var out any
	if err := rcp.codec.Unmarshal(rcp.data, &out); err != nil {
		return string(rcp.data)
	}
	return out
}

// Get retrieves key from the cache if present and not expired.
// Hot path: non-expiring L1 hits require zero syscalls (skipping time.Now()), zero allocations,
// and only a shard-local RLock.
func (c *Cache) Get(ctx context.Context, key string) (any, bool, error) {
	return c.getInternal(ctx, key, true)
}

func (c *Cache) getInternal(ctx context.Context, key string, unwrap bool) (any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if c.closed.Load() {
		return nil, false, ErrClosed
	}
	h, err := c.hashAndValidateKey(key)
	if err != nil {
		return nil, false, err
	}

	sh := c.shards[h&shardMask]

	if c.policy == PolicyLRU {
		// PolicyLRU requires promoting hits to the ring head under Lock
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
				sh.mu.Unlock()
				if isNeg {
					c.negativeHits.Add(1)
					return nil, false, nil
				}
				sh.hits.Add(1)
				if c.hasObserver.Load() {
					c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l1_memory"})
				}
				if unwrap {
					val = unwrapUntyped(val)
				}
				return val, true, nil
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
		} else {
			sh.mu.Unlock()
		}
	} else if c.policy == PolicyWTinyLFU {
		if val, hit, handled := c.getLocalWTinyLFU(ctx, sh, h, key, unwrap); handled {
			return val, hit, nil
		}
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
				if item.freq.Load() < 16 {
					item.freq.Add(1)
					c.sketch.record(h)
				}
				sh.mu.RUnlock()
				if isNeg {
					c.negativeHits.Add(1)
					return nil, false, nil
				}
				sh.hits.Add(1)
				if c.hasObserver.Load() {
					c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l1_memory"})
				}
				if unwrap {
					val = unwrapUntyped(val)
				}
				return val, true, nil
			}
			sh.mu.RUnlock()
			// Lazy cleanup of completely expired entry outside RLock
			var unindex []unindexPair
			var notices []evictedNotice
			sh.mu.Lock()
			if curr, still := sh.items[key]; still && !curr.isFresh(nowNano) && !curr.isStaleButUsable(nowNano) {
				c.detachShardEntryLocked(sh, curr, EvictReasonExpired, &unindex, &notices)
				c.expiredCleaned.Add(1)
			}
			sh.mu.Unlock()
			for _, u := range unindex {
				c.unindexTags(u.key, u.tags)
			}
			c.fireEvicted(notices)
		} else {
			sh.mu.RUnlock()
		}
	}

	// Check L2 Tiers and promote back into L1 on hit
	if val, found, err := c.fetchAndPromoteFromL2(ctx, key, h); err != nil || found {
		if unwrap && found {
			val = unwrapUntyped(val)
		}
		return val, found, err
	}

	// Optional read-through DefaultLoader
	if c.defaultLoader != nil {
		val, err := c.rememberSWRInternal(ctx, key, c.defaultTTL, 0, func(lctx context.Context) (any, error) {
			return c.defaultLoader(lctx, key)
		}, unwrap)
		if errors.Is(err, ErrNotFound) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		return val, true, nil
	}

	c.misses.Add(1)
	if c.hasObserver.Load() {
		c.emitEvent(ctx, "cache.miss", map[string]any{"key": key})
	}
	return nil, false, nil
}

// GetWithMeta returns the cached entry together with its monotonic CAS version, TTL deadlines, and tags.
func (c *Cache) GetWithMeta(ctx context.Context, key string) (EntryMeta, bool, error) {
	if err := ctx.Err(); err != nil {
		return EntryMeta{}, false, err
	}
	if c.closed.Load() {
		return EntryMeta{}, false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return EntryMeta{}, false, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	nowNano := time.Now().UnixNano()

	sh.mu.RLock()
	item, ok := sh.items[key]
	if !ok || item.negative || (!item.isFresh(nowNano) && !item.isStaleButUsable(nowNano)) {
		sh.mu.RUnlock()
		return EntryMeta{}, false, nil
	}
	meta := EntryMeta{
		Key:       key,
		Value:     unwrapUntyped(item.value),
		Version:   item.version,
		CostBytes: item.cost,
		IsStale:   !item.isFresh(nowNano),
	}
	if item.expiresAtNano > 0 {
		meta.ExpiresAt = time.Unix(0, item.expiresAtNano)
	}
	if item.staleUntilNano > 0 {
		meta.StaleUntil = time.Unix(0, item.staleUntilNano)
	}
	if len(item.tags) > 0 {
		meta.Tags = append([]string(nil), item.tags...)
	}
	sh.mu.RUnlock()
	c.hits.Add(1)
	return meta, true, nil
}

// Has reports whether key currently exists as a fresh, non-negative entry without mutating frequency or promoting L2.
func (c *Cache) Has(ctx context.Context, key string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.closed.Load() {
		return false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return false, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	sh.mu.RLock()
	item, ok := sh.items[key]
	if !ok || item.negative {
		sh.mu.RUnlock()
		return false, nil
	}
	fresh := item.expiresAtNano <= 0 || time.Now().UnixNano() < item.expiresAtNano
	sh.mu.RUnlock()
	return fresh, nil
}

// TTL returns the remaining fresh lifetime of key (0 and true if non-expiring; 0 and false if missing/expired).
func (c *Cache) TTL(ctx context.Context, key string) (time.Duration, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if c.closed.Load() {
		return 0, false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return 0, false, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	sh.mu.RLock()
	item, ok := sh.items[key]
	if !ok || item.negative {
		sh.mu.RUnlock()
		return 0, false, nil
	}
	if item.expiresAtNano <= 0 {
		sh.mu.RUnlock()
		return 0, true, nil
	}
	rem := item.expiresAtNano - time.Now().UnixNano()
	sh.mu.RUnlock()
	if rem <= 0 {
		return 0, false, nil
	}
	return time.Duration(rem), true, nil
}

// Touch updates the TTL of an existing fresh entry in place without re-allocating its value.
func (c *Cache) Touch(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.closed.Load() {
		return false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return false, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	nowNano := time.Now().UnixNano()

	sh.mu.Lock()
	item, ok := sh.items[key]
	if !ok || item.negative || !item.isFresh(nowNano) {
		sh.mu.Unlock()
		return false, nil
	}
	if ttl <= 0 {
		item.expiresAtNano = 0
		item.staleUntilNano = 0
		item.refreshAfterNano = 0
	} else {
		item.expiresAtNano = nowNano + ttl.Nanoseconds()
		item.staleUntilNano = 0
		if c.refreshAheadRatio > 0 {
			item.refreshAfterNano = nowNano + int64(float64(ttl.Nanoseconds())*(1.0-c.refreshAheadRatio))
		}
	}
	item.version = c.versionSeq.Add(1)
	val := item.value
	tags := item.tags
	sh.mu.Unlock()

	if c.hasL2() {
		_ = c.writeL2(ctx, key, val, ttl, tags)
	}
	return true, nil
}

func (c *Cache) hasL2() bool {
	c.tierMu.RLock()
	has := c.distBackend != nil || c.redisClient != nil || c.resp != nil
	c.tierMu.RUnlock()
	return has
}

func (c *Cache) handleL2Err(err error) error {
	if err == nil {
		return nil
	}
	c.l2Errors.Add(1)
	if c.failOpenL2 && !errors.Is(err, ErrIntegrityFailure) {
		return nil
	}
	return err
}

func (c *Cache) fetchAndPromoteFromL2(ctx context.Context, key string, h uint64) (any, bool, error) {
	c.tierMu.RLock()
	dist := c.distBackend
	rc := c.redisClient
	resp := c.resp
	c.tierMu.RUnlock()

	if dist == nil && rc == nil && resp == nil {
		return nil, false, nil
	}
	if c.CheckNegativeCuckoo(key) {
		c.cuckooShortCircuits.Add(1)
		return nil, false, nil
	}
	if c.transformerErr != nil {
		return nil, false, c.transformerErr
	}

	if dist != nil {
		raw, found, err := dist.Get(ctx, key)
		if err != nil {
			return nil, false, c.handleL2Err(err)
		}
		if found {
			val, tags, derr := c.transformer.decode(key, raw)
			if derr != nil {
				c.l2Errors.Add(1)
				return nil, false, derr
			}
			ttl := 30 * time.Second
			if dttl, perr := dist.PTTL(ctx, key); perr == nil {
				if dttl > 0 {
					ttl = dttl
				} else if dttl == -1*time.Second {
					ttl = 0
				}
			}
			if e, berr := c.buildEntry(key, val, ttl, 0, tags, false); berr == nil {
				c.setLocalEntry(h, e)
			}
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
		if err != nil {
			return nil, false, c.handleL2Err(err)
		}
		if found {
			val, tags, derr := c.transformer.decode(key, raw)
			if derr != nil {
				c.l2Errors.Add(1)
				return nil, false, derr
			}
			ttl := 30 * time.Second
			if pttlRes, perr := rc.Do(ctx, "PTTL", key); perr == nil {
				if pttlRes.Int > 0 {
					ttl = time.Duration(pttlRes.Int) * time.Millisecond
				} else if pttlRes.Int == -1 {
					ttl = 0
				}
			}
			if e, berr := c.buildEntry(key, val, ttl, 0, tags, false); berr == nil {
				c.setLocalEntry(h, e)
			}
			c.l2Promotions.Add(1)
			c.hits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l2_redis", "promoted": true})
			}
			return val, true, nil
		}
	}

	if resp != nil {
		raw, found, err := resp.Get(ctx, key)
		if err != nil {
			return nil, false, c.handleL2Err(err)
		}
		if found {
			val, tags, derr := c.transformer.decode(key, raw)
			if derr != nil {
				c.l2Errors.Add(1)
				return nil, false, derr
			}
			ttl := 30 * time.Second
			if dttl, perr := resp.PTTL(ctx, key); perr == nil {
				if dttl > 0 {
					ttl = dttl
				} else if dttl == -1*time.Second {
					ttl = 0
				}
			}
			if e, berr := c.buildEntry(key, val, ttl, 0, tags, false); berr == nil {
				c.setLocalEntry(h, e)
			}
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

func (c *Cache) execL2SetEncodedSync(ctx context.Context, key, encoded string, totalL2TTL time.Duration) error {
	c.tierMu.RLock()
	dist := c.distBackend
	rc := c.redisClient
	resp := c.resp
	c.tierMu.RUnlock()

	if dist != nil {
		if err := dist.Set(ctx, key, encoded, totalL2TTL); err != nil {
			return c.handleL2Err(err)
		}
		c.publishCoherenceInvalidation(ctx, "key", key)
	}
	if rc != nil {
		if err := rc.Set(ctx, key, encoded, totalL2TTL); err != nil {
			return c.handleL2Err(err)
		}
		if dist == nil {
			c.publishCoherenceInvalidation(ctx, "key", key)
		}
	}
	if resp != nil {
		if err := resp.Set(ctx, key, encoded, totalL2TTL); err != nil {
			return c.handleL2Err(err)
		}
	}
	return nil
}

func (c *Cache) writeL2(ctx context.Context, key string, value any, totalL2TTL time.Duration, cleanTags []string) error {
	if !c.hasL2() {
		return nil
	}
	if c.transformerErr != nil {
		return c.transformerErr
	}
	encoded, err := c.transformer.encode(key, value, cleanTags)
	if err != nil {
		return err
	}
	if c.writeMode == WriteModeBehind && c.wbCh != nil && !c.closed.Load() {
		op := writeBehindOp{key: key, encoded: encoded, ttl: totalL2TTL}
		c.wbInFlight.Add(1)
		switch c.wbOverflow {
		case WriteBehindReject:
			select {
			case c.wbCh <- op:
				c.wbQueued.Add(1)
				return nil
			default:
				c.wbInFlight.Add(-1)
				return ErrWriteBehindFull
			}
		case WriteBehindSyncFallback:
			select {
			case c.wbCh <- op:
				c.wbQueued.Add(1)
				return nil
			default:
				c.wbInFlight.Add(-1)
				return c.execL2SetEncodedSync(ctx, key, encoded, totalL2TTL)
			}
		default: // WriteBehindBlock
			select {
			case c.wbCh <- op:
				c.wbQueued.Add(1)
				return nil
			case <-ctx.Done():
				c.wbInFlight.Add(-1)
				return ctx.Err()
			}
		}
	}
	return c.execL2SetEncodedSync(ctx, key, encoded, totalL2TTL)
}

func (c *Cache) execL2DeleteSync(ctx context.Context, keys ...string) bool {
	if len(keys) == 0 {
		return false
	}
	c.tierMu.RLock()
	dist := c.distBackend
	rc := c.redisClient
	resp := c.resp
	c.tierMu.RUnlock()

	existed := false
	if dist != nil {
		n, err := dist.Del(ctx, keys...)
		if err != nil {
			c.l2Errors.Add(1)
		} else if n > 0 {
			existed = true
		}
		for _, k := range keys {
			c.publishCoherenceInvalidation(ctx, "key", k)
		}
	}
	if rc != nil {
		n, err := rc.Del(ctx, keys...)
		if err != nil {
			c.l2Errors.Add(1)
		} else if n > 0 {
			existed = true
		}
		if dist == nil {
			for _, k := range keys {
				c.publishCoherenceInvalidation(ctx, "key", k)
			}
		}
	}
	if resp != nil {
		n, err := resp.Del(ctx, keys...)
		if err != nil {
			c.l2Errors.Add(1)
		} else if n > 0 {
			existed = true
		}
	}
	return existed
}

// Set stores value under key with ttl (0 = non-expiring, <0 = DefaultTTL) and optional invalidation tags.
func (c *Cache) Set(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) error {
	return c.SetWithStale(ctx, key, value, ttl, 0, tags...)
}

// SetWithStale stores value under key with freshTTL and an additional staleTTL window for Stale-While-Revalidate.
func (c *Cache) SetWithStale(ctx context.Context, key string, value any, freshTTL, staleTTL time.Duration, tags ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.closed.Load() {
		return ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return err
	}
	e, err := c.buildEntry(key, value, freshTTL, staleTTL, tags, false)
	if err != nil {
		return err
	}
	h := fnv64a(key)
	c.setLocalEntry(h, e)
	c.syncCuckooInsert(key)

	effFresh := freshTTL
	if effFresh < 0 {
		effFresh = c.defaultTTL
	}
	totalL2TTL := effFresh + staleTTL
	if err := c.writeL2(ctx, key, value, totalL2TTL, e.tags); err != nil {
		return err
	}

	c.sets.Add(1)
	if c.hasObserver.Load() {
		c.emitEvent(ctx, "cache.set", map[string]any{"key": key, "ttl_ms": effFresh.Milliseconds(), "tags": e.tags})
	}
	return nil
}

// Add atomically stores value under key ONLY if key is not currently present and fresh (NX).
// Executed under a single shard lock to guarantee zero TOCTOU races across concurrent goroutines.
func (c *Cache) Add(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.closed.Load() {
		return false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return false, err
	}
	e, err := c.buildEntry(key, value, ttl, 0, tags, false)
	if err != nil {
		return false, err
	}
	h := fnv64a(key)
	e.hash = h
	var incomingFreq uint32
	if c.policy != PolicyWTinyLFU {
		c.sketch.record(h)
		incomingFreq = c.sketch.estimate(h)
	}
	sh := c.shards[h&shardMask]
	nowNano := time.Now().UnixNano()

	var unindex []unindexPair
	var notices []evictedNotice

	sh.mu.Lock()
	if existing, ok := sh.items[key]; ok {
		if !existing.negative && existing.isFresh(nowNano) {
			sh.mu.Unlock()
			return false, nil
		}
		prevSeg := existing.wseg
		c.detachShardEntryLocked(sh, existing, EvictReasonReplaced, &unindex, &notices)
		sh.items[key] = e
		sh.insertReplacedLocked(h, e, prevSeg)
		c.bytesUsed.Add(e.cost)
		c.entryCount.Add(1)
	} else if c.policy == PolicyWTinyLFU && sh.wtlfu != nil {
		if !c.admitNewWTinyLFULocked(sh, h, e, nowNano, &unindex, &notices) {
			sh.mu.Unlock()
			for _, u := range unindex {
				c.unindexTags(u.key, u.tags)
			}
			c.fireEvicted(notices)
			return false, nil
		}
	} else {
		for len(sh.items) >= sh.capacity || (c.maxBytes > 0 && c.bytesUsed.Load()+e.cost > c.maxBytes && len(sh.items) > 0) {
			if !c.evictOneLocked(sh, nowNano, incomingFreq, EvictReasonCapacity, &unindex, &notices) {
				sh.mu.Unlock()
				for _, u := range unindex {
					c.unindexTags(u.key, u.tags)
				}
				c.fireEvicted(notices)
				return false, nil
			}
		}
		sh.items[key] = e
		sh.pushFrontLocked(e)
		c.bytesUsed.Add(e.cost)
		c.entryCount.Add(1)
	}
	sh.mu.Unlock()

	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	if len(e.tags) > 0 {
		c.indexTags(key, e.tags)
	}
	c.fireEvicted(notices)
	c.syncCuckooInsert(key)

	if err := c.writeL2(ctx, key, value, ttl, e.tags); err != nil {
		return false, err
	}
	c.sets.Add(1)
	return true, nil
}

// Replace atomically stores value under key ONLY if key currently exists and is fresh (XX).
func (c *Cache) Replace(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.closed.Load() {
		return false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return false, err
	}
	e, err := c.buildEntry(key, value, ttl, 0, tags, false)
	if err != nil {
		return false, err
	}
	h := fnv64a(key)
	e.hash = h
	sh := c.shards[h&shardMask]
	nowNano := time.Now().UnixNano()

	var unindex []unindexPair
	var notices []evictedNotice

	sh.mu.Lock()
	existing, ok := sh.items[key]
	if !ok || existing.negative || !existing.isFresh(nowNano) {
		sh.mu.Unlock()
		return false, nil
	}
	prevSeg := existing.wseg
	c.detachShardEntryLocked(sh, existing, EvictReasonReplaced, &unindex, &notices)
	sh.items[key] = e
	sh.insertReplacedLocked(h, e, prevSeg)
	c.bytesUsed.Add(e.cost)
	c.entryCount.Add(1)
	sh.mu.Unlock()

	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	if len(e.tags) > 0 {
		c.indexTags(key, e.tags)
	}
	c.fireEvicted(notices)
	c.syncCuckooInsert(key)

	if err := c.writeL2(ctx, key, value, ttl, e.tags); err != nil {
		return false, err
	}
	c.sets.Add(1)
	return true, nil
}

// CompareAndSwap atomically updates key to nextValue ONLY if its current monotonic version equals expectedVersion.
// Pass expectedVersion == 0 to succeed only when key does not currently exist (atomic CAS create).
func (c *Cache) CompareAndSwap(ctx context.Context, key string, expectedVersion uint64, nextValue any, ttl time.Duration, tags ...string) (uint64, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if c.closed.Load() {
		return 0, false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return 0, false, err
	}
	e, err := c.buildEntry(key, nextValue, ttl, 0, tags, false)
	if err != nil {
		return 0, false, err
	}
	h := fnv64a(key)
	e.hash = h
	sh := c.shards[h&shardMask]
	nowNano := time.Now().UnixNano()

	var unindex []unindexPair
	var notices []evictedNotice
	var prevSeg uint8

	sh.mu.Lock()
	existing, ok := sh.items[key]
	alive := ok && !existing.negative && existing.isFresh(nowNano)
	if expectedVersion == 0 {
		if alive {
			sh.mu.Unlock()
			return existing.version, false, nil
		}
		if ok {
			prevSeg = existing.wseg
			c.detachShardEntryLocked(sh, existing, EvictReasonReplaced, &unindex, &notices)
		} else if c.policy == PolicyWTinyLFU && sh.wtlfu != nil {
			if !c.admitNewWTinyLFULocked(sh, h, e, nowNano, &unindex, &notices) {
				sh.mu.Unlock()
				for _, u := range unindex {
					c.unindexTags(u.key, u.tags)
				}
				c.fireEvicted(notices)
				return 0, false, nil
			}
			sh.mu.Unlock()
			for _, u := range unindex {
				c.unindexTags(u.key, u.tags)
			}
			if len(e.tags) > 0 {
				c.indexTags(key, e.tags)
			}
			c.fireEvicted(notices)
			c.syncCuckooInsert(key)
			if err := c.writeL2(ctx, key, nextValue, ttl, e.tags); err != nil {
				return 0, false, err
			}
			c.sets.Add(1)
			return e.version, true, nil
		}
	} else {
		if !alive || existing.version != expectedVersion {
			var curVer uint64
			if alive {
				curVer = existing.version
			}
			sh.mu.Unlock()
			return curVer, false, nil
		}
		prevSeg = existing.wseg
		c.detachShardEntryLocked(sh, existing, EvictReasonReplaced, &unindex, &notices)
	}
	sh.items[key] = e
	sh.insertReplacedLocked(h, e, prevSeg)
	c.bytesUsed.Add(e.cost)
	c.entryCount.Add(1)
	sh.mu.Unlock()

	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	if len(e.tags) > 0 {
		c.indexTags(key, e.tags)
	}
	c.fireEvicted(notices)
	c.syncCuckooInsert(key)

	if err := c.writeL2(ctx, key, nextValue, ttl, e.tags); err != nil {
		return 0, false, err
	}
	c.sets.Add(1)
	return e.version, true, nil
}

// CompareAndSwapValue atomically replaces key's value with nextValue if its current fresh value equals expectedValue.
func (c *Cache) CompareAndSwapValue(ctx context.Context, key string, expectedValue, nextValue any, ttl time.Duration, tags ...string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.closed.Load() {
		return false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return false, err
	}
	e, err := c.buildEntry(key, nextValue, ttl, 0, tags, false)
	if err != nil {
		return false, err
	}
	h := fnv64a(key)
	e.hash = h
	sh := c.shards[h&shardMask]
	nowNano := time.Now().UnixNano()

	var unindex []unindexPair
	var notices []evictedNotice

	sh.mu.Lock()
	existing, ok := sh.items[key]
	if !ok || existing.negative || !existing.isFresh(nowNano) || !reflect.DeepEqual(existing.value, expectedValue) {
		sh.mu.Unlock()
		return false, nil
	}
	prevSeg := existing.wseg
	c.detachShardEntryLocked(sh, existing, EvictReasonReplaced, &unindex, &notices)
	sh.items[key] = e
	sh.insertReplacedLocked(h, e, prevSeg)
	c.bytesUsed.Add(e.cost)
	c.entryCount.Add(1)
	sh.mu.Unlock()

	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	if len(e.tags) > 0 {
		c.indexTags(key, e.tags)
	}
	c.fireEvicted(notices)
	c.syncCuckooInsert(key)

	if err := c.writeL2(ctx, key, nextValue, ttl, e.tags); err != nil {
		return false, err
	}
	c.sets.Add(1)
	return true, nil
}

// Pull atomically retrieves and deletes key under a single shard lock so at most one caller claims the value.
func (c *Cache) Pull(ctx context.Context, key string) (any, bool, error) {
	return c.pullInternal(ctx, key, true)
}

func (c *Cache) pullInternal(ctx context.Context, key string, unwrap bool) (any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if c.closed.Load() {
		return nil, false, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return nil, false, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	nowNano := time.Now().UnixNano()

	var unindex []unindexPair
	var notices []evictedNotice
	var val any
	foundLocal := false

	sh.mu.Lock()
	if existing, ok := sh.items[key]; ok {
		if !existing.negative && existing.isFresh(nowNano) {
			val = existing.value
			foundLocal = true
		}
		c.detachShardEntryLocked(sh, existing, EvictReasonDeleted, &unindex, &notices)
	}
	sh.mu.Unlock()

	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	c.fireEvicted(notices)

	if !foundLocal && c.hasL2() {
		if l2Val, ok, err := c.fetchAndPromoteFromL2(ctx, key, h); err == nil && ok {
			val = l2Val
			foundLocal = true
			c.deleteLocalOnly(key, EvictReasonDeleted)
		}
	}
	if foundLocal {
		if c.hasL2() {
			c.execL2DeleteSync(ctx, key)
		}
		c.hits.Add(1)
		c.invalidations.Add(1)
		if unwrap {
			val = unwrapUntyped(val)
		}
		return val, true, nil
	}
	c.misses.Add(1)
	return nil, false, nil
}

// Increment atomically adds delta to an integer entry at key under a single shard lock (initializing to delta if missing).
func (c *Cache) Increment(ctx context.Context, key string, delta int64) (int64, error) {
	return c.IncrementWithTTL(ctx, key, delta, 0)
}

// IncrementWithTTL atomically adds delta to an integer entry at key, applying initTTL when creating a missing key.
func (c *Cache) IncrementWithTTL(ctx context.Context, key string, delta int64, initTTL time.Duration) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c.closed.Load() {
		return 0, ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return 0, err
	}
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	nowNano := time.Now().UnixNano()

	sh.mu.Lock()
	if existing, ok := sh.items[key]; ok && !existing.negative && existing.isFresh(nowNano) {
		var current int64
		switch v := existing.value.(type) {
		case int64:
			current = v
		case int:
			current = int64(v)
		case string:
			parsed, perr := strconv.ParseInt(v, 10, 64)
			if perr != nil {
				sh.mu.Unlock()
				return 0, fmt.Errorf("cache: value at key %q is not an integer", key)
			}
			current = parsed
		default:
			sh.mu.Unlock()
			return 0, fmt.Errorf("cache: value at key %q (%T) is not an integer", key, existing.value)
		}
		nextVal := current + delta
		existing.value = nextVal
		existing.version = c.versionSeq.Add(1)
		existing.freq.Add(1)
		var remTTL time.Duration
		if existing.expiresAtNano > 0 {
			remTTL = time.Duration(existing.expiresAtNano - nowNano)
		}
		tags := existing.tags
		sh.mu.Unlock()

		c.sets.Add(1)
		if err := c.writeL2(ctx, key, nextVal, remTTL, tags); err != nil {
			return 0, err
		}
		return nextVal, nil
	}

	e, err := c.buildEntry(key, delta, initTTL, 0, nil, false)
	if err != nil {
		sh.mu.Unlock()
		return 0, err
	}
	e.hash = h
	var unindex []unindexPair
	var notices []evictedNotice
	if existing, ok := sh.items[key]; ok {
		prevSeg := existing.wseg
		c.detachShardEntryLocked(sh, existing, EvictReasonReplaced, &unindex, &notices)
		sh.items[key] = e
		sh.insertReplacedLocked(h, e, prevSeg)
		c.bytesUsed.Add(e.cost)
		c.entryCount.Add(1)
	} else if c.policy == PolicyWTinyLFU && sh.wtlfu != nil {
		_ = c.admitNewWTinyLFULocked(sh, h, e, nowNano, &unindex, &notices)
	} else {
		for len(sh.items) >= sh.capacity {
			c.evictOneLocked(sh, nowNano, 1, EvictReasonCapacity, &unindex, &notices)
		}
		sh.items[key] = e
		sh.pushFrontLocked(e)
		c.bytesUsed.Add(e.cost)
		c.entryCount.Add(1)
	}
	sh.mu.Unlock()

	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	c.fireEvicted(notices)
	c.syncCuckooInsert(key)

	c.sets.Add(1)
	if err := c.writeL2(ctx, key, delta, initTTL, nil); err != nil {
		return 0, err
	}
	return delta, nil
}

// Decrement atomically subtracts delta from an integer entry at key.
func (c *Cache) Decrement(ctx context.Context, key string, delta int64) (int64, error) {
	return c.Increment(ctx, key, -delta)
}

// GetMany retrieves multiple keys efficiently by grouping L1 lookups per shard (acquiring each shard lock at most once)
// using a stack-allocated index list to eliminate per-shard slice allocations.
func (c *Cache) GetMany(ctx context.Context, keys ...string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.closed.Load() {
		return nil, ErrClosed
	}
	out := make(map[string]any, len(keys))
	if len(keys) == 0 {
		return out, nil
	}

	var shardHead [numCacheShards]int
	var nextStack [128]int
	var nextIdx []int
	if len(keys) <= len(nextStack) {
		nextIdx = nextStack[:len(keys)]
	} else {
		nextIdx = make([]int, len(keys))
	}

	for i, k := range keys {
		h, err := c.hashAndValidateKey(k)
		if err != nil {
			return nil, err
		}
		idx := h & shardMask
		nextIdx[i] = shardHead[idx]
		shardHead[idx] = i + 1
	}

	var misses []string
	nowNano := time.Now().UnixNano()
	for idx := 0; idx < numCacheShards; idx++ {
		head := shardHead[idx]
		if head == 0 {
			continue
		}
		sh := c.shards[idx]
		sh.mu.RLock()
		for cur := head; cur != 0; cur = nextIdx[cur-1] {
			k := keys[cur-1]
			if item, ok := sh.items[k]; ok && item.isFresh(nowNano) {
				if item.negative {
					c.negativeHits.Add(1)
					continue
				}
				out[k] = unwrapUntyped(item.value)
				if item.freq.Load() < 16 {
					item.freq.Add(1)
				}
				sh.hits.Add(1)
			} else {
				misses = append(misses, k)
			}
		}
		sh.mu.RUnlock()
	}

	if len(misses) > 0 {
		hasL2 := c.hasL2()
		for _, mk := range misses {
			if hasL2 {
				if val, found, err := c.fetchAndPromoteFromL2(ctx, mk, fnv64a(mk)); err != nil {
					return nil, err
				} else if found {
					out[mk] = unwrapUntyped(val)
					continue
				}
			}
			c.misses.Add(1)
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

// DeleteMany removes multiple keys across shards and any attached L2 backend in one batched operation.
func (c *Cache) DeleteMany(ctx context.Context, keys ...string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c.closed.Load() {
		return 0, ErrClosed
	}
	if len(keys) == 0 {
		return 0, nil
	}

	var shardHead [numCacheShards]int
	var nextStack [128]int
	var nextIdx []int
	if len(keys) <= len(nextStack) {
		nextIdx = nextStack[:len(keys)]
	} else {
		nextIdx = make([]int, len(keys))
	}

	for i, k := range keys {
		h, err := c.hashAndValidateKey(k)
		if err != nil {
			return 0, err
		}
		idx := h & shardMask
		nextIdx[i] = shardHead[idx]
		shardHead[idx] = i + 1
	}

	removed := 0
	var unindex []unindexPair
	var notices []evictedNotice
	for idx := 0; idx < numCacheShards; idx++ {
		head := shardHead[idx]
		if head == 0 {
			continue
		}
		sh := c.shards[idx]
		sh.mu.Lock()
		for cur := head; cur != 0; cur = nextIdx[cur-1] {
			k := keys[cur-1]
			if existing, ok := sh.items[k]; ok {
				c.detachShardEntryLocked(sh, existing, EvictReasonDeleted, &unindex, &notices)
				removed++
			}
		}
		sh.mu.Unlock()
	}
	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	c.fireEvicted(notices)

	if c.hasL2() {
		if c.writeMode == WriteModeBehind && c.wbCh != nil && !c.closed.Load() {
			c.wbInFlight.Add(1)
			select {
			case c.wbCh <- writeBehindOp{isDel: true, keys: append([]string(nil), keys...)}:
				c.wbQueued.Add(1)
			default:
				c.wbInFlight.Add(-1)
				c.execL2DeleteSync(ctx, keys...)
			}
		} else {
			c.execL2DeleteSync(ctx, keys...)
		}
	}
	if removed > 0 {
		c.invalidations.Add(int64(removed))
	}
	return removed, nil
}

// Warm concurrently populates keys using a bounded worker pool (concurrency >= 1) and respects ctx cancellation.
func (c *Cache) Warm(ctx context.Context, keys []string, ttl time.Duration, concurrency int, loader func(context.Context, string) (any, error), tags ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.closed.Load() {
		return ErrClosed
	}
	if len(keys) == 0 {
		return nil
	}
	if concurrency < 1 {
		concurrency = 4
	}
	if concurrency > len(keys) {
		concurrency = len(keys)
	}

	workCh := make(chan string, len(keys))
	for _, k := range keys {
		workCh <- k
	}
	close(workCh)

	ctxWarm, cancel := context.WithCancel(ctx)
	defer cancel()

	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range workCh {
				if ctxWarm.Err() != nil {
					return
				}
				val, err := loader(ctxWarm, k)
				if errors.Is(err, ErrNotFound) && c.negativeTTL > 0 {
					if ne, berr := c.buildEntry(k, negativeSentinel{}, c.negativeTTL, 0, nil, true); berr == nil {
						c.setLocalEntry(fnv64a(k), ne)
					}
					continue
				}
				if err != nil {
					errOnce.Do(func() {
						firstErr = err
						cancel()
					})
					return
				}
				if err := c.Set(ctxWarm, k, val, ttl, tags...); err != nil {
					errOnce.Do(func() {
						firstErr = err
						cancel()
					})
					return
				}
			}
		}()
	}
	wg.Wait()
	return firstErr
}

func (c *Cache) deleteLocalOnly(key string, reason EvictReason) bool {
	h := fnv64a(key)
	sh := c.shards[h&shardMask]
	var unindex []unindexPair
	var notices []evictedNotice
	sh.mu.Lock()
	existing, existed := sh.items[key]
	if existed {
		c.detachShardEntryLocked(sh, existing, reason, &unindex, &notices)
	}
	sh.mu.Unlock()
	for _, u := range unindex {
		c.unindexTags(u.key, u.tags)
	}
	c.fireEvicted(notices)
	return existed
}

// Delete removes a single key from L1 and any attached L2 tier.
func (c *Cache) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.closed.Load() {
		return ErrClosed
	}
	if err := c.validateKey(key); err != nil {
		return err
	}
	existed := c.deleteLocalOnly(key, EvictReasonDeleted)
	if c.hasL2() {
		if c.writeMode == WriteModeBehind && c.wbCh != nil && !c.closed.Load() {
			c.wbInFlight.Add(1)
			select {
			case c.wbCh <- writeBehindOp{isDel: true, keys: []string{key}}:
				c.wbQueued.Add(1)
			default:
				c.wbInFlight.Add(-1)
				if c.execL2DeleteSync(ctx, key) {
					existed = true
				}
			}
		} else if c.execL2DeleteSync(ctx, key) {
			existed = true
		}
	}
	if existed {
		c.syncCuckooDelete(key)
		c.invalidations.Add(1)
		if c.hasObserver.Load() {
			c.emitEvent(ctx, "cache.invalidated", map[string]any{"key": key, "count": 1})
		}
	}
	return nil
}

// DeleteExpired sweeps all 64 shards and removes completely expired entries, returning the count removed.
func (c *Cache) DeleteExpired(ctx context.Context) int {
	if ctx.Err() != nil || c.closed.Load() {
		return 0
	}
	nowNano := time.Now().UnixNano()
	removed := 0
	for i := 0; i < numCacheShards; i++ {
		if ctx.Err() != nil {
			break
		}
		sh := c.shards[i]
		var unindex []unindexPair
		var notices []evictedNotice
		sh.mu.Lock()
		for _, e := range sh.items {
			if e.isCompletelyExpired(nowNano) {
				c.detachShardEntryLocked(sh, e, EvictReasonExpired, &unindex, &notices)
				removed++
			}
		}
		sh.mu.Unlock()
		for _, u := range unindex {
			c.unindexTags(u.key, u.tags)
		}
		c.fireEvicted(notices)
	}
	if removed > 0 {
		c.expiredCleaned.Add(int64(removed))
	}
	return removed
}

func (c *Cache) invalidatePrefixLocalKeys(prefix string) (int, []string) {
	removed := 0
	var matchedKeys []string
	for i := 0; i < numCacheShards; i++ {
		sh := c.shards[i]
		var unindex []unindexPair
		var notices []evictedNotice
		sh.mu.Lock()
		for k, e := range sh.items {
			if strings.HasPrefix(k, prefix) {
				matchedKeys = append(matchedKeys, k)
				c.detachShardEntryLocked(sh, e, EvictReasonInvalidated, &unindex, &notices)
				removed++
			}
		}
		sh.mu.Unlock()
		for _, u := range unindex {
			c.unindexTags(u.key, u.tags)
		}
		c.fireEvicted(notices)
	}
	return removed, matchedKeys
}

func (c *Cache) invalidatePrefixLocalOnly(prefix string) int {
	n, _ := c.invalidatePrefixLocalKeys(prefix)
	return n
}

// InvalidatePrefix removes all entries whose key starts with prefix across all 64 shards, deletes
// known matching keys from L2, and broadcasts prefix invalidation to peer L1 nodes.
func (c *Cache) InvalidatePrefix(ctx context.Context, prefix string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c.closed.Load() {
		return 0, ErrClosed
	}
	removed, keys := c.invalidatePrefixLocalKeys(prefix)
	if len(keys) > 0 && c.hasL2() {
		c.execL2DeleteSync(ctx, keys...)
	}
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
	ts := &c.tagShards[fnv64a(tag)&tagShardMask]
	ts.mu.Lock()
	keySet, ok := ts.tagKeys[tag]
	if !ok || len(keySet) == 0 {
		ts.mu.Unlock()
		return 0, nil
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	delete(ts.tagKeys, tag)
	ts.mu.Unlock()

	removed := 0
	for _, k := range keys {
		if c.deleteLocalOnly(k, EvictReasonInvalidated) {
			removed++
		}
	}
	return removed, keys
}

// InvalidateTag removes all entries associated with tag in O(K) using the sharded inverted tag index,
// deletes known tagged keys from any attached L2 tier, and broadcasts tag invalidation to peer L1 nodes.
func (c *Cache) InvalidateTag(ctx context.Context, tag string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c.closed.Load() {
		return 0, ErrClosed
	}
	removed, keys := c.invalidateTagLocalKeys(tag)
	if len(keys) > 0 && c.hasL2() {
		c.execL2DeleteSync(ctx, keys...)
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
		if sh.wtlfu != nil {
			sh.wtlfu.resetLocked()
		}
		sh.mu.Unlock()
	}
	for i := 0; i < numTagShards; i++ {
		ts := &c.tagShards[i]
		ts.mu.Lock()
		ts.tagKeys = make(map[string]map[string]struct{})
		ts.mu.Unlock()
	}
	c.entryCount.Store(0)
	c.bytesUsed.Store(0)
}

// Flush clears all entries from all 64 L1 shards and broadcasts a flush invalidation to peer L1 nodes.
func (c *Cache) Flush(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.closed.Load() {
		return ErrClosed
	}
	c.flushLocalOnly()
	c.tierMu.RLock()
	dist := c.distBackend
	c.tierMu.RUnlock()
	if fb, ok := dist.(*FileBackend); ok {
		_ = fb.Flush(ctx)
	}
	c.publishCoherenceInvalidation(ctx, "flush", "*")
	if c.hasObserver.Load() {
		c.emitEvent(ctx, "cache.flushed", nil)
	}
	return nil
}

// Remember returns the cached value for key if present, or executes loader once
// across concurrent callers for the same key and caches the successful result.
// If loader returns ErrNotFound and Options.NegativeTTL > 0, the miss is negatively cached.
func (c *Cache) Remember(ctx context.Context, key string, ttl time.Duration, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return c.RememberSWR(ctx, key, ttl, 0, loader, tags...)
}

// RememberForever returns the cached value for key or computes and caches it without expiration.
func (c *Cache) RememberForever(ctx context.Context, key string, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return c.RememberSWR(ctx, key, 0, 0, loader, tags...)
}

// RememberSWR implements Stale-While-Revalidate + Refresh-Ahead + Negative Caching + Sharded Singleflight:
//   - Fresh hit: returned immediately (triggering proactive background refresh if within RefreshAheadRatio).
//   - Negative sentinel hit: returns (nil, ErrNotFound) immediately without calling loader.
//   - Stale-but-usable hit: returns stale value immediately while refreshing in background via singleflight.
//   - Miss: coalesces concurrent callers via sharded channel broadcast with zero extra goroutines per waiter,
//     running loader under a detached context so a single cancelled caller never aborts remaining waiters.
func (c *Cache) RememberSWR(ctx context.Context, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return c.rememberSWRInternal(ctx, key, freshTTL, staleTTL, loader, true, tags...)
}

func (c *Cache) rememberSWRInternal(ctx context.Context, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (any, error), unwrap bool, tags ...string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.closed.Load() {
		return nil, ErrClosed
	}
	h, err := c.hashAndValidateKey(key)
	if err != nil {
		return nil, err
	}

	sh := c.shards[h&shardMask]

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
			needRefreshAhead := !isNeg && item.refreshAfterNano > 0 && nowNano >= item.refreshAfterNano
			if item.freq.Load() < 16 {
				item.freq.Add(1)
				c.sketch.record(h)
			}
			sh.mu.RUnlock()
			if isNeg {
				c.negativeHits.Add(1)
				return nil, ErrNotFound
			}
			sh.hits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.hit", map[string]any{"key": key, "tier": "l1_memory"})
			}
			if needRefreshAhead {
				c.triggerBackgroundRevalidate(h, key, freshTTL, staleTTL, loader, tags, true)
			}
			if unwrap {
				val = unwrapUntyped(val)
			}
			return val, nil
		}
		if !item.negative && item.isStaleButUsable(nowNano) {
			staleVal := item.value
			if item.freq.Load() < 16 {
				item.freq.Add(1)
			}
			sh.mu.RUnlock()
			sh.hits.Add(1)
			c.staleHits.Add(1)
			if c.hasObserver.Load() {
				c.emitEvent(ctx, "cache.swr.stale_served", map[string]any{"key": key})
			}
			c.triggerBackgroundRevalidate(h, key, freshTTL, staleTTL, loader, tags, false)
			if unwrap {
				staleVal = unwrapUntyped(staleVal)
			}
			return staleVal, nil
		}
	}
	sh.mu.RUnlock()

	c.sketch.record(h)

	if val, found, err := c.fetchAndPromoteFromL2(ctx, key, h); err != nil || found {
		if unwrap && found {
			val = unwrapUntyped(val)
		}
		return val, err
	}

	c.misses.Add(1)
	if c.hasObserver.Load() {
		c.emitEvent(ctx, "cache.miss", map[string]any{"key": key})
	}

	fs := &c.flightShards[h&shardMask]
	fs.mu.Lock()
	// Double-check L1 under flight shard lock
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
		val, err := loader(ldrCtx)
		cancelLdr()

		if !c.closed.Load() {
			if err == nil {
				storeCtx := context.WithoutCancel(ctx)
				_ = c.SetWithStale(storeCtx, key, val, freshTTL, staleTTL, tags...)
			} else if errors.Is(err, ErrNotFound) && c.negativeTTL > 0 {
				if ne, berr := c.buildEntry(key, negativeSentinel{}, c.negativeTTL, 0, nil, true); berr == nil {
					c.setLocalEntry(h, ne)
				}
			}
		}

		fs.mu.Lock()
		cl.val = val
		cl.err = err
		delete(fs.flights, key)
		close(cl.done)
		fs.mu.Unlock()
	}

	if ctx.Done() == nil {
		runLeader()
		val, err := cl.val, cl.err
		if unwrap && err == nil {
			val = unwrapUntyped(val)
		}
		return val, err
	}

	go runLeader()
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

func (c *Cache) triggerBackgroundRevalidate(h uint64, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (any, error), tags []string, isRefreshAhead bool) {
	if c.closed.Load() {
		return
	}
	fs := &c.flightShards[h&shardMask]
	fs.mu.Lock()
	if fs.bgFlights[key] || c.closed.Load() {
		fs.mu.Unlock()
		return
	}
	fs.bgFlights[key] = true
	c.bgWG.Add(1)
	fs.mu.Unlock()

	if isRefreshAhead {
		c.refreshAheadRuns.Add(1)
	}

	go func() {
		defer c.bgWG.Done()
		defer func() {
			fs.mu.Lock()
			delete(fs.bgFlights, key)
			fs.mu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), c.loaderTimeout)
		defer cancel()
		doneCh := make(chan struct{})
		go func() {
			select {
			case <-c.stopCh:
				cancel()
			case <-doneCh:
			}
		}()
		val, err := loader(bgCtx)
		close(doneCh)
		if err == nil && !c.closed.Load() {
			_ = c.SetWithStale(bgCtx, key, val, freshTTL, staleTTL, tags...)
			if c.hasObserver.Load() {
				evName := "cache.swr.revalidated"
				if isRefreshAhead {
					evName = "cache.refresh_ahead.completed"
				}
				c.emitEvent(bgCtx, evName, map[string]any{"key": key})
			}
		}
	}()
}

// SaveSnapshot exports all live, non-expired, non-negative L1 entries to path using CRC32-checksummed
// FileBackend framing (including optional Compression and AES-GCM Encryption configured on c).
func (c *Cache) SaveSnapshot(ctx context.Context, path string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c.closed.Load() {
		return 0, ErrClosed
	}
	if c.transformerErr != nil {
		return 0, c.transformerErr
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	tmpPath := path + ".snap.tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriterSize(f, 32*1024)
	if _, err := bw.Write([]byte(fileMagicHeader)); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return 0, err
	}

	nowNano := time.Now().UnixNano()
	saved := 0
	for i := 0; i < numCacheShards; i++ {
		sh := c.shards[i]
		type snapItem struct {
			key     string
			val     any
			expNano int64
			tags    []string
		}
		sh.mu.RLock()
		items := make([]snapItem, 0, len(sh.items))
		for k, e := range sh.items {
			if !e.negative && e.isFresh(nowNano) {
				items = append(items, snapItem{key: k, val: e.value, expNano: e.expiresAtNano, tags: e.tags})
			}
		}
		sh.mu.RUnlock()

		for _, it := range items {
			enc, err := c.transformer.encode(it.key, it.val, it.tags)
			if err != nil {
				_ = f.Close()
				_ = os.Remove(tmpPath)
				return saved, err
			}
			if err := writeFileRecord(bw, fileOpSet, it.expNano, it.key, enc); err != nil {
				_ = f.Close()
				_ = os.Remove(tmpPath)
				return saved, err
			}
			saved++
		}
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return saved, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return saved, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return saved, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return saved, err
	}
	return saved, nil
}

// LoadSnapshot imports live, non-expired entries from a FileBackend / SaveSnapshot file at path into L1.
func (c *Cache) LoadSnapshot(ctx context.Context, path string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c.closed.Load() {
		return 0, ErrClosed
	}
	if c.transformerErr != nil {
		return 0, c.transformerErr
	}
	fb := &FileBackend{path: path, items: make(map[string]fileEntry)}
	if err := fb.replayExisting(); err != nil {
		return 0, err
	}
	nowNano := time.Now().UnixNano()
	loaded := 0
	for k, fe := range fb.items {
		if fe.expired(nowNano) {
			continue
		}
		val, tags, err := c.transformer.decode(k, fe.value)
		if err != nil {
			return loaded, err
		}
		var ttl time.Duration
		if fe.expiresAtNano > 0 {
			ttl = time.Duration(fe.expiresAtNano - nowNano)
		}
		if e, berr := c.buildEntry(k, val, ttl, 0, tags, false); berr == nil {
			e.expiresAtNano = fe.expiresAtNano
			c.setLocalEntry(fnv64a(k), e)
			c.syncCuckooInsert(k)
			loaded++
		}
	}
	return loaded, nil
}

// CheckHealth inspects L1 state and probes any attached L2 tier.
func (c *Cache) CheckHealth(ctx context.Context) HealthStatus {
	st := HealthStatus{
		Healthy:     !c.closed.Load(),
		Closed:      c.closed.Load(),
		L1Entries:   int(c.entryCount.Load()),
		L1BytesUsed: c.bytesUsed.Load(),
	}
	if st.Closed {
		return st
	}
	c.tierMu.RLock()
	dist := c.distBackend
	rc := c.redisClient
	resp := c.resp
	c.tierMu.RUnlock()

	if dist == nil && rc == nil && resp == nil {
		return st
	}
	st.L2Configured = true
	var l2Err error
	if dist != nil {
		_, _, l2Err = dist.Get(ctx, "__rawgo:cache:healthz")
	} else if rc != nil {
		l2Err = rc.Ping(ctx)
	} else if resp != nil {
		l2Err = resp.Ping(ctx)
	}
	if l2Err != nil {
		st.L2Error = l2Err.Error()
		if c.failOpenL2 {
			st.Degraded = true
			st.Healthy = true
		} else {
			st.Healthy = false
		}
	}
	return st
}

// HealthCheck implements standard func(context.Context) error health probing (suitable for mvc.App.Health).
func (c *Cache) HealthCheck(ctx context.Context) error {
	hs := c.CheckHealth(ctx)
	if hs.Closed {
		return ErrClosed
	}
	if !hs.Healthy {
		return fmt.Errorf("cache: L2 backend unhealthy: %s", hs.L2Error)
	}
	return nil
}

// Stats returns an O(1) lock-free snapshot of cache counters, hit ratio, entry count, and memory usage.
func (c *Cache) Stats() Stats {
	hits := c.hits.Load()
	for i := 0; i < numCacheShards; i++ {
		hits += c.shards[i].hits.Load()
	}
	misses := c.misses.Load()
	var ratio float64
	if total := hits + misses; total > 0 {
		ratio = float64(hits) / float64(total)
	}
	wbPending := 0
	if c.wbCh != nil {
		wbPending = len(c.wbCh)
	}
	return Stats{
		Hits:               hits,
		Misses:             misses,
		HitRatio:           ratio,
		StaleHits:          c.staleHits.Load(),
		NegativeHits:       c.negativeHits.Load(),
		RefreshAheadRuns:   c.refreshAheadRuns.Load(),
		Sets:               c.sets.Load(),
		Evictions:          c.evictions.Load(),
		ExpiredCleaned:     c.expiredCleaned.Load(),
		RejectedAdmissions: c.rejectedAdmissions.Load(),
		Invalidations:      c.invalidations.Load(),
		CoherentEvicts:     c.coherentEvicts.Load(),
		L2Promotions:       c.l2Promotions.Load(),
		L2Errors:           c.l2Errors.Load(),
		WriteBehindQueued:   c.wbQueued.Load(),
		WriteBehindPending:  wbPending,
		XFetchRefreshes:     c.xfetchRefreshes.Load(),
		CuckooShortCircuits: c.cuckooShortCircuits.Load(),
		Entries:             int(c.entryCount.Load()),
		BytesUsed:           c.bytesUsed.Load(),
	}
}
