package graphql

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// BatchFunc is the batch loading function signature for DataLoader[K, V].
// Given a deduplicated slice of keys, it returns a map of key -> value and an optional error.
type BatchFunc[K comparable, V any] func(ctx context.Context, keys []K) (map[K]V, error)

// DataLoaderOptions configures batch window, maximum batch size, and per-request caching on a DataLoader.
type DataLoaderOptions struct {
	BatchWindow  time.Duration
	MaxBatchSize int
	DisableCache bool
}

type loaderFuture[V any] struct {
	done chan struct{}
	val  V
	err  error
}

type pendingRequest[K comparable, V any] struct {
	key    K
	future *loaderFuture[V]
}

type loaderBatch[K comparable, V any] struct {
	requests []pendingRequest[K, V]
	timer    *time.Timer
	closing  bool
}

// DataLoader coalesces concurrent individual Load(ctx, key) and LoadMany(ctx, keys) calls
// within a configurable BatchWindow into a single BatchFunc invocation, eliminating N+1 queries.
type DataLoader[K comparable, V any] struct {
	batchFn      BatchFunc[K, V]
	batchWindow  time.Duration
	maxBatchSize int
	disableCache bool

	mu          sync.Mutex
	cache       map[K]*loaderFuture[V]
	activeBatch *loaderBatch[K, V]

	batchCalls      atomic.Int64
	totalKeysLoaded atomic.Int64
	cacheHits       atomic.Int64
}

// NewDataLoader creates a new N+1 batching DataLoader[K, V].
func NewDataLoader[K comparable, V any](batchFn BatchFunc[K, V], opts ...DataLoaderOptions) *DataLoader[K, V] {
	window := 2 * time.Millisecond
	maxSize := 250
	disableCache := false
	if len(opts) > 0 {
		if opts[0].BatchWindow > 0 {
			window = opts[0].BatchWindow
		}
		if opts[0].MaxBatchSize > 0 {
			maxSize = opts[0].MaxBatchSize
		}
		disableCache = opts[0].DisableCache
	}
	return &DataLoader[K, V]{
		batchFn:      batchFn,
		batchWindow:  window,
		maxBatchSize: maxSize,
		disableCache: disableCache,
		cache:        make(map[K]*loaderFuture[V]),
	}
}

// Load schedules key for batch loading (or returns the memoized result) and blocks until the batch resolves.
func (dl *DataLoader[K, V]) Load(ctx context.Context, key K) (V, error) {
	fut := dl.enqueue(ctx, key)
	select {
	case <-fut.done:
		return fut.val, fut.err
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
}

// LoadMany schedules multiple keys concurrently and returns their results in the exact order of keys.
func (dl *DataLoader[K, V]) LoadMany(ctx context.Context, keys []K) ([]V, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	futs := make([]*loaderFuture[V], len(keys))
	for i, k := range keys {
		futs[i] = dl.enqueue(ctx, k)
	}
	out := make([]V, len(keys))
	for i, fut := range futs {
		select {
		case <-fut.done:
			if fut.err != nil {
				return nil, fut.err
			}
			out[i] = fut.val
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return out, nil
}

// Prime pre-populates the DataLoader cache with key -> value.
func (dl *DataLoader[K, V]) Prime(key K, val V) {
	if dl.disableCache {
		return
	}
	dl.mu.Lock()
	defer dl.mu.Unlock()
	if _, exists := dl.cache[key]; !exists {
		fut := &loaderFuture[V]{
			done: make(chan struct{}),
			val:  val,
		}
		close(fut.done)
		dl.cache[key] = fut
	}
}

// Clear removes key from the memoization cache.
func (dl *DataLoader[K, V]) Clear(key K) {
	dl.mu.Lock()
	delete(dl.cache, key)
	dl.mu.Unlock()
}

// ClearAll clears all entries from the memoization cache.
func (dl *DataLoader[K, V]) ClearAll() {
	dl.mu.Lock()
	clear(dl.cache)
	dl.mu.Unlock()
}

// BatchCalls returns the total number of batch invocations executed by this DataLoader.
func (dl *DataLoader[K, V]) BatchCalls() int64 {
	return dl.batchCalls.Load()
}

// TotalKeysLoaded returns the total number of distinct keys passed to BatchFunc across all batches.
func (dl *DataLoader[K, V]) TotalKeysLoaded() int64 {
	return dl.totalKeysLoaded.Load()
}

// CacheHits returns the number of Load requests satisfied from the in-memory memoization cache.
func (dl *DataLoader[K, V]) CacheHits() int64 {
	return dl.cacheHits.Load()
}

func (dl *DataLoader[K, V]) enqueue(ctx context.Context, key K) *loaderFuture[V] {
	dl.mu.Lock()
	if !dl.disableCache {
		if existing, ok := dl.cache[key]; ok {
			dl.mu.Unlock()
			dl.cacheHits.Add(1)
			return existing
		}
	}

	fut := &loaderFuture[V]{
		done: make(chan struct{}),
	}
	if !dl.disableCache {
		dl.cache[key] = fut
	}

	batch := dl.activeBatch
	if batch == nil {
		batch = &loaderBatch[K, V]{}
		dl.activeBatch = batch
		batch.timer = time.AfterFunc(dl.batchWindow, func() {
			dl.dispatchBatch(context.WithoutCancel(ctx), batch)
		})
	}

	batch.requests = append(batch.requests, pendingRequest[K, V]{key: key, future: fut})
	shouldDispatchNow := len(batch.requests) >= dl.maxBatchSize
	if shouldDispatchNow {
		dl.activeBatch = nil
		batch.closing = true
		if batch.timer != nil {
			batch.timer.Stop()
		}
	}
	dl.mu.Unlock()

	if shouldDispatchNow {
		go dl.executeBatch(context.WithoutCancel(ctx), batch)
	}
	return fut
}

func (dl *DataLoader[K, V]) dispatchBatch(ctx context.Context, batch *loaderBatch[K, V]) {
	dl.mu.Lock()
	if dl.activeBatch != batch || batch.closing {
		dl.mu.Unlock()
		return
	}
	dl.activeBatch = nil
	batch.closing = true
	dl.mu.Unlock()

	dl.executeBatch(ctx, batch)
}

func (dl *DataLoader[K, V]) executeBatch(ctx context.Context, batch *loaderBatch[K, V]) {
	uniqueKeys := make([]K, 0, len(batch.requests))
	seen := make(map[K]bool, len(batch.requests))
	for _, req := range batch.requests {
		if !seen[req.key] {
			seen[req.key] = true
			uniqueKeys = append(uniqueKeys, req.key)
		}
	}

	dl.batchCalls.Add(1)
	dl.totalKeysLoaded.Add(int64(len(uniqueKeys)))

	resultsMap, err := dl.batchFn(ctx, uniqueKeys)
	for _, req := range batch.requests {
		if err != nil {
			req.future.err = err
		} else {
			req.future.val = resultsMap[req.key]
		}
		close(req.future.done)
	}
}

// LoaderRegistry holds named DataLoader instances scoped to a GraphQL execution request.
type LoaderRegistry struct {
	mu      sync.RWMutex
	loaders map[string]any
}

// NewLoaderRegistry creates an empty LoaderRegistry.
func NewLoaderRegistry() *LoaderRegistry {
	return &LoaderRegistry{
		loaders: make(map[string]any),
	}
}

// Register stores a named DataLoader in the registry.
func (r *LoaderRegistry) Register(name string, loader any) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.loaders[name] = loader
	r.mu.Unlock()
}

// Get retrieves a named loader from the registry.
func (r *LoaderRegistry) Get(name string) (any, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	v, ok := r.loaders[name]
	r.mu.RUnlock()
	return v, ok
}

type loaderContextKey struct{}

// WithLoaders attaches a LoaderRegistry to ctx.
func WithLoaders(ctx context.Context, reg *LoaderRegistry) context.Context {
	return context.WithValue(ctx, loaderContextKey{}, reg)
}

// LoadersFromContext returns the LoaderRegistry attached to ctx, or nil if none is present.
func LoadersFromContext(ctx context.Context) *LoaderRegistry {
	if ctx == nil {
		return nil
	}
	reg, _ := ctx.Value(loaderContextKey{}).(*LoaderRegistry)
	return reg
}

// GetLoader retrieves a typed *DataLoader[K, V] by name from ctx.
func GetLoader[K comparable, V any](ctx context.Context, name string) (*DataLoader[K, V], bool) {
	reg := LoadersFromContext(ctx)
	if reg == nil {
		return nil, false
	}
	raw, ok := reg.Get(name)
	if !ok {
		return nil, false
	}
	typed, ok := raw.(*DataLoader[K, V])
	return typed, ok
}
