// Package cache provides a concurrency-safe TTL cache with prefix and tag
// invalidation, singleflight stampede-coalesced Remember loading, and hit/miss
// telemetry using only the Go standard library.
package cache

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type entry struct {
	value     any
	expiresAt time.Time
	hasExpiry bool
	tags      map[string]bool
}

func (e *entry) expired(now time.Time) bool {
	return e.hasExpiry && !now.Before(e.expiresAt)
}

type call struct {
	wg  sync.WaitGroup
	val any
	err error
}

// Stats reports cache hit, miss, set, and invalidation counters.
type Stats struct {
	Hits          int64 `json:"hits"`
	Misses        int64 `json:"misses"`
	Sets          int64 `json:"sets"`
	Invalidations int64 `json:"invalidations"`
	Entries       int   `json:"entries"`
}

// Cache is a thread-safe TTL cache with singleflight stampede protection and optional RESP2 distributed L2 backing.
type Cache struct {
	mu          sync.RWMutex
	items       map[string]*entry
	maxCapacity int
	resp        *RESPClient

	flightMu sync.Mutex
	flights  map[string]*call

	hits          atomic.Int64
	misses        atomic.Int64
	sets          atomic.Int64
	invalidations atomic.Int64
}

// New creates a new Cache with an optional maximum entry capacity (defaults to 10000 if <= 0).
func New(maxCapacity int) *Cache {
	if maxCapacity <= 0 {
		maxCapacity = 10000
	}
	return &Cache{
		items:       make(map[string]*entry),
		maxCapacity: maxCapacity,
		flights:     make(map[string]*call),
	}
}

// WithRESPBackend attaches a distributed TCP RESP2 client as an L2 cache tier.
func (c *Cache) WithRESPBackend(client *RESPClient) *Cache {
	c.mu.Lock()
	c.resp = client
	c.mu.Unlock()
	return c
}

// Get retrieves key from the cache if present and not expired.
func (c *Cache) Get(ctx context.Context, key string) (any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	now := time.Now()
	c.mu.RLock()
	item, ok := c.items[key]
	resp := c.resp
	if !ok {
		c.mu.RUnlock()
		if resp != nil {
			if remoteVal, found, err := resp.Get(ctx, key); err == nil && found {
				c.hits.Add(1)
				return remoteVal, true, nil
			}
		}
		c.misses.Add(1)
		return nil, false, nil
	}
	if item.expired(now) {
		c.mu.RUnlock()
		c.mu.Lock()
		if curr, still := c.items[key]; still && curr.expired(now) {
			delete(c.items, key)
		}
		c.mu.Unlock()
		if resp != nil {
			if remoteVal, found, err := resp.Get(ctx, key); err == nil && found {
				c.hits.Add(1)
				return remoteVal, true, nil
			}
		}
		c.misses.Add(1)
		return nil, false, nil
	}
	val := item.value
	c.mu.RUnlock()
	c.hits.Add(1)
	return val, true, nil
}

// Set stores value under key with ttl (if ttl > 0) and optional invalidation tags.
func (c *Cache) Set(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now()
	tagSet := make(map[string]bool, len(tags))
	for _, t := range tags {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			tagSet[trimmed] = true
		}
	}
	e := &entry{
		value:     value,
		hasExpiry: ttl > 0,
		tags:      tagSet,
	}
	if ttl > 0 {
		e.expiresAt = now.Add(ttl)
	}

	c.mu.Lock()
	if _, exists := c.items[key]; !exists && len(c.items) >= c.maxCapacity {
		c.evictOneLocked(now)
	}
	c.items[key] = e
	resp := c.resp
	c.mu.Unlock()
	if resp != nil {
		if err := resp.Set(ctx, key, fmt.Sprint(value), ttl); err != nil {
			return err
		}
	}
	c.sets.Add(1)
	return nil
}

func (c *Cache) evictOneLocked(now time.Time) {
	var soonestKey string
	var soonestExp time.Time
	var arbitraryKey string
	for k, v := range c.items {
		if v.expired(now) {
			delete(c.items, k)
			return
		}
		if arbitraryKey == "" {
			arbitraryKey = k
		}
		if v.hasExpiry && (soonestKey == "" || v.expiresAt.Before(soonestExp)) {
			soonestKey = k
			soonestExp = v.expiresAt
		}
	}
	if soonestKey != "" {
		delete(c.items, soonestKey)
	} else if arbitraryKey != "" {
		delete(c.items, arbitraryKey)
	}
}

// Delete removes a single key from the cache.
func (c *Cache) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	_, existed := c.items[key]
	delete(c.items, key)
	resp := c.resp
	c.mu.Unlock()
	if resp != nil {
		if n, _ := resp.Del(ctx, key); n > 0 {
			existed = true
		}
	}
	if existed {
		c.invalidations.Add(1)
	}
	return nil
}

// InvalidatePrefix removes all entries whose key starts with prefix.
func (c *Cache) InvalidatePrefix(ctx context.Context, prefix string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	c.mu.Lock()
	removed := 0
	for k := range c.items {
		if strings.HasPrefix(k, prefix) {
			delete(c.items, k)
			removed++
		}
	}
	c.mu.Unlock()
	if removed > 0 {
		c.invalidations.Add(int64(removed))
	}
	return removed, nil
}

// InvalidateTag removes all entries associated with tag.
func (c *Cache) InvalidateTag(ctx context.Context, tag string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	c.mu.Lock()
	removed := 0
	for k, v := range c.items {
		if v.tags[tag] {
			delete(c.items, k)
			removed++
		}
	}
	c.mu.Unlock()
	if removed > 0 {
		c.invalidations.Add(int64(removed))
	}
	return removed, nil
}

// Remember returns the cached value for key if present, or executes loader once
// across concurrent callers for the same key and caches the successful result.
// Errors returned by loader are never cached.
func (c *Cache) Remember(ctx context.Context, key string, ttl time.Duration, loader func(context.Context) (any, error), tags ...string) (any, error) {
	if val, ok, err := c.Get(ctx, key); err != nil || ok {
		return val, err
	}

	c.flightMu.Lock()
	if val, ok, err := c.Get(ctx, key); err != nil || ok {
		c.flightMu.Unlock()
		return val, err
	}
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
		_ = c.Set(ctx, key, val, ttl, tags...)
	}

	c.flightMu.Lock()
	cl.val = val
	cl.err = err
	delete(c.flights, key)
	cl.wg.Done()
	c.flightMu.Unlock()

	return val, err
}

// Stats returns a snapshot of cache counters and live entry count.
func (c *Cache) Stats() Stats {
	c.mu.RLock()
	n := len(c.items)
	c.mu.RUnlock()
	return Stats{
		Hits:          c.hits.Load(),
		Misses:        c.misses.Load(),
		Sets:          c.sets.Load(),
		Invalidations: c.invalidations.Load(),
		Entries:       n,
	}
}
