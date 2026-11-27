package discovery

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CacheConfig configures a bounded CachingResolver.
type CacheConfig struct {
	// MaxEntries bounds the maximum number of distinct ResolveQuery keys cached (default 512).
	// When full, the least-recently-used entry is evicted.
	MaxEntries int
	// TTL is the fresh lifetime of cached non-empty resolution snapshots (default 5s).
	TTL time.Duration
	// NegativeTTL is the fresh lifetime of authoritative empty results (ErrNoEligibleEndpoints).
	// If <= 0, authoritative empty results are not cached (default 1s).
	NegativeTTL time.Duration
	// AllowStaleOnError explicitly opts into serving bounded stale cached endpoints when the
	// upstream authority fails with ErrAuthorityUnavailable. Defaults to false (fail-closed).
	AllowStaleOnError bool
	// MaxStaleTTL bounds how long past TTL a cached entry may be served on upstream authority error
	// when AllowStaleOnError is true (default 30s). Cached entries are NEVER served indefinitely.
	MaxStaleTTL time.Duration
	// Clock supplies the current time (defaults to time.Now).
	Clock func() time.Time
}

// DefaultCacheConfig returns conservative, fail-closed cache defaults.
func DefaultCacheConfig() CacheConfig {
	return CacheConfig{
		MaxEntries:        512,
		TTL:               5 * time.Second,
		NegativeTTL:       1 * time.Second,
		AllowStaleOnError: false,
		MaxStaleTTL:       30 * time.Second,
	}
}

// CacheMetricsSnapshot reports operational hit/miss/stale/eviction statistics for CachingResolver.
type CacheMetricsSnapshot struct {
	Entries              int    `json:"entries"`
	HitsFreshTotal       uint64 `json:"hits_fresh_total"`
	HitsNegativeTotal    uint64 `json:"hits_negative_total"`
	MissesTotal          uint64 `json:"misses_total"`
	StaleFallbacksTotal  uint64 `json:"stale_fallbacks_total"`
	StaleExpiredTotal    uint64 `json:"stale_expired_total"`
	UpstreamErrorsTotal  uint64 `json:"upstream_errors_total"`
	EvictionsTotal       uint64 `json:"evictions_total"`
}

type cachedResolveEntry struct {
	key          string
	result       ResolveResult
	isEmpty      bool
	cachedAt     time.Time
	expiresAt    time.Time
	staleUntil   time.Time
	lastAccessed int64
}

// CachingResolver wraps a Resolver with a size-bounded, TTL-bounded cache that
// exposes FreshnessInfo and distinguishes authoritative empty results from failed refreshes.
type CachingResolver struct {
	upstream Resolver
	cfg      CacheConfig
	clockFn  func() time.Time

	mu         sync.Mutex
	entries    map[string]*cachedResolveEntry
	accessTick int64

	hitsFresh      atomic.Uint64
	hitsNegative   atomic.Uint64
	misses         atomic.Uint64
	staleFallbacks atomic.Uint64
	staleExpired   atomic.Uint64
	upstreamErrors atomic.Uint64
	evictions      atomic.Uint64
}

// NewCachingResolver constructs a bounded CachingResolver around upstream.
func NewCachingResolver(upstream Resolver, cfg CacheConfig) (*CachingResolver, error) {
	if upstream == nil {
		return nil, newError(CodeInvalidInput, "upstream Resolver is required", ErrInvalidInput)
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 512
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 5 * time.Second
	}
	if cfg.AllowStaleOnError && cfg.MaxStaleTTL <= 0 {
		cfg.MaxStaleTTL = 30 * time.Second
	}
	clockFn := cfg.Clock
	if clockFn == nil {
		clockFn = time.Now
	}
	return &CachingResolver{
		upstream: upstream,
		cfg:      cfg,
		clockFn:  clockFn,
		entries:  make(map[string]*cachedResolveEntry),
	}, nil
}

// Resolve resolves query from the cache if fresh, or refreshes from upstream.
func (c *CachingResolver) Resolve(ctx context.Context, query ResolveQuery) (ResolveResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ResolveResult{}, err
	}

	key := canonicalResolveQueryKey(query)
	now := c.clockFn().UTC()

	c.mu.Lock()
	existing := c.entries[key]
	var existingCopy *cachedResolveEntry
	if existing != nil {
		c.accessTick++
		existing.lastAccessed = c.accessTick
		if now.Before(existing.expiresAt) {
			cp := cloneResolveResult(existing.result)
			cp.Freshness = FreshnessInfo{
				Source:     SourceCacheFresh,
				ObservedAt: existing.result.Freshness.ObservedAt,
				CachedAt:   existing.cachedAt,
				ExpiresAt:  existing.expiresAt,
				Stale:      false,
			}
			isEmpty := existing.isEmpty
			c.mu.Unlock()
			if isEmpty {
				c.hitsNegative.Add(1)
				return cp, &Error{
					Code:       CodeNoEligibleEndpoints,
					Message:    fmt.Sprintf("no eligible endpoints for service %s/%s (cached authoritative empty)", cp.Namespace, cp.Service),
					RegistryID: cp.RegistryID,
					Epoch:      cp.Epoch,
					Revision:   cp.Revision,
					Cause:      ErrNoEligibleEndpoints,
				}
			}
			c.hitsFresh.Add(1)
			return cp, nil
		}
		tmp := *existing
		tmp.result = cloneResolveResult(existing.result)
		existingCopy = &tmp
	}
	c.mu.Unlock()

	c.misses.Add(1)
	freshRes, err := c.upstream.Resolve(ctx, query)
	refreshTime := c.clockFn().UTC()

	if err == nil {
		c.storeEntry(key, freshRes, false, refreshTime)
		out := cloneResolveResult(freshRes)
		out.Freshness = FreshnessInfo{
			Source:     SourceAuthoritative,
			ObservedAt: refreshTime,
			CachedAt:   refreshTime,
			ExpiresAt:  refreshTime.Add(c.cfg.TTL),
			Stale:      false,
		}
		return out, nil
	}

	// Authoritative empty result: upstream authority succeeded and confirmed 0 eligible endpoints!
	// Never fall back to stale cache when the authority authoritatively reports 0 eligible endpoints.
	if errors.Is(err, ErrNoEligibleEndpoints) {
		if c.cfg.NegativeTTL > 0 {
			c.storeEntry(key, freshRes, true, refreshTime)
		} else {
			c.Invalidate(query)
		}
		out := cloneResolveResult(freshRes)
		out.Freshness = FreshnessInfo{
			Source:     SourceAuthoritative,
			ObservedAt: refreshTime,
			CachedAt:   refreshTime,
			ExpiresAt:  refreshTime.Add(maxDuration(c.cfg.NegativeTTL, 0)),
			Stale:      false,
		}
		return out, err
	}

	c.upstreamErrors.Add(1)

	// Never serve stale data on authorization/validation errors or context cancellation
	if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrInvalidInput) || ctx.Err() != nil {
		return ResolveResult{}, err
	}

	// Check opt-in bounded stale-on-error fallback
	if existingCopy != nil && !existingCopy.isEmpty {
		if c.cfg.AllowStaleOnError && refreshTime.Before(existingCopy.staleUntil) {
			c.staleFallbacks.Add(1)
			staleOut := cloneResolveResult(existingCopy.result)
			staleOut.Freshness = FreshnessInfo{
				Source:       SourceCacheStale,
				ObservedAt:   existingCopy.result.Freshness.ObservedAt,
				CachedAt:     existingCopy.cachedAt,
				ExpiresAt:    existingCopy.expiresAt,
				Stale:        true,
				RefreshError: err.Error(),
			}
			return staleOut, nil
		}
		c.staleExpired.Add(1)
		return ResolveResult{}, &Error{
			Code:    CodeStaleDataExpired,
			Message: fmt.Sprintf("cached discovery data expired at %s and refresh failed: %v", existingCopy.staleUntil.Format(time.RFC3339Nano), err),
			Cause:   ErrStaleDataExpired,
		}
	}

	return ResolveResult{}, err
}

func (c *CachingResolver) storeEntry(key string, res ResolveResult, isEmpty bool, now time.Time) {
	ttl := c.cfg.TTL
	if isEmpty {
		ttl = c.cfg.NegativeTTL
	}
	if ttl <= 0 {
		return
	}
	staleDur := time.Duration(0)
	if c.cfg.AllowStaleOnError && !isEmpty {
		staleDur = c.cfg.MaxStaleTTL
	}
	entry := &cachedResolveEntry{
		key:        key,
		result:     cloneResolveResult(res),
		isEmpty:    isEmpty,
		cachedAt:   now,
		expiresAt:  now.Add(ttl),
		staleUntil: now.Add(ttl + staleDur),
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.accessTick++
	entry.lastAccessed = c.accessTick

	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.cfg.MaxEntries {
		c.evictOldestLocked()
	}
	c.entries[key] = entry
}

func (c *CachingResolver) evictOldestLocked() {
	var oldestKey string
	var oldestTick int64
	first := true
	for k, e := range c.entries {
		if first || e.lastAccessed < oldestTick {
			first = false
			oldestKey = k
			oldestTick = e.lastAccessed
		}
	}
	if !first {
		delete(c.entries, oldestKey)
		c.evictions.Add(1)
	}
}

// Invalidate removes the cached entry for query.
func (c *CachingResolver) Invalidate(query ResolveQuery) {
	key := canonicalResolveQueryKey(query)
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

// Clear purges all cached entries.
func (c *CachingResolver) Clear() {
	c.mu.Lock()
	c.entries = make(map[string]*cachedResolveEntry)
	c.mu.Unlock()
}

// MetricsSnapshot returns operational statistics for the cache.
func (c *CachingResolver) MetricsSnapshot() CacheMetricsSnapshot {
	c.mu.Lock()
	n := len(c.entries)
	c.mu.Unlock()
	return CacheMetricsSnapshot{
		Entries:             n,
		HitsFreshTotal:      c.hitsFresh.Load(),
		HitsNegativeTotal:   c.hitsNegative.Load(),
		MissesTotal:         c.misses.Load(),
		StaleFallbacksTotal: c.staleFallbacks.Load(),
		StaleExpiredTotal:   c.staleExpired.Load(),
		UpstreamErrorsTotal: c.upstreamErrors.Load(),
		EvictionsTotal:      c.evictions.Load(),
	}
}

func canonicalResolveQueryKey(q ResolveQuery) string {
	ns := strings.ToLower(strings.TrimSpace(q.Namespace))
	if ns == "" {
		ns = DefaultNamespace
	}
	svc := strings.ToLower(strings.TrimSpace(q.Service))
	var b strings.Builder
	b.WriteString(ns)
	b.WriteByte('|')
	b.WriteString(svc)
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(q.Version))
	b.WriteByte('|')
	b.WriteString(strings.ToLower(strings.TrimSpace(q.Zone)))
	b.WriteByte('|')
	b.WriteString(strings.ToLower(strings.TrimSpace(q.Region)))
	b.WriteByte('|')
	b.WriteString(strings.ToLower(strings.TrimSpace(q.Protocol)))
	b.WriteByte('|')
	b.WriteString(strings.ToLower(strings.TrimSpace(q.EndpointName)))
	b.WriteByte('|')
	if q.IncludeIneligible {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('|')
	if len(q.RequiredMetaKeys) > 0 {
		keys := append([]string(nil), q.RequiredMetaKeys...)
		sort.Strings(keys)
		b.WriteString(strings.Join(keys, ","))
	}
	b.WriteByte('|')
	if len(q.Metadata) > 0 {
		mkeys := make([]string, 0, len(q.Metadata))
		for k := range q.Metadata {
			mkeys = append(mkeys, k)
		}
		sort.Strings(mkeys)
		for _, k := range mkeys {
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(q.Metadata[k])
			b.WriteByte(';')
		}
	}
	b.WriteByte('|')
	b.WriteString(q.Cursor)
	b.WriteByte('|')
	b.WriteString(fmt.Sprintf("%d", q.Limit))
	return b.String()
}

func cloneResolveResult(r ResolveResult) ResolveResult {
	cp := r
	if len(r.Instances) > 0 {
		cp.Instances = make([]Instance, len(r.Instances))
		for i := range r.Instances {
			cp.Instances[i] = r.Instances[i].Clone()
		}
	}
	return cp
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
