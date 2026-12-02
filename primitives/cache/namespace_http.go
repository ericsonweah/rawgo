package cache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// Compile-Time Go Generics (GetTyped, SetTyped, RememberTyped, TypedCache[T])
// ============================================================================

func coerceTypedValue[T any](raw any) (T, bool) {
	var zero T
	if typed, ok := raw.(T); ok {
		return typed, true
	}
	if rcp, ok := raw.(rawCodecPayload); ok {
		var out T
		if err := rcp.codec.Unmarshal(rcp.data, &out); err != nil {
			return zero, false
		}
		return out, true
	}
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
	raw, ok, err := c.getInternal(ctx, key, false)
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
	raw, err := c.rememberSWRInternal(ctx, key, freshTTL, staleTTL, func(lctx context.Context) (any, error) {
		return loader(lctx)
	}, false, tags...)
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
	if tc.prefix == "" {
		return k
	}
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

// Add stores value ONLY if key is not currently present and fresh (NX).
func (tc *TypedCache[T]) Add(ctx context.Context, key string, value T, ttl time.Duration, tags ...string) (bool, error) {
	return tc.cache.Add(ctx, tc.fullKey(key), value, ttl, tags...)
}

// Replace stores value ONLY if key currently exists and is fresh (XX).
func (tc *TypedCache[T]) Replace(ctx context.Context, key string, value T, ttl time.Duration, tags ...string) (bool, error) {
	return tc.cache.Replace(ctx, tc.fullKey(key), value, ttl, tags...)
}

// Pull atomically retrieves and deletes key from the typed cache namespace.
func (tc *TypedCache[T]) Pull(ctx context.Context, key string) (T, bool, error) {
	var zero T
	raw, ok, err := tc.cache.pullInternal(ctx, tc.fullKey(key), false)
	if err != nil || !ok {
		return zero, false, err
	}
	val, coerced := coerceTypedValue[T](raw)
	if !coerced {
		return zero, false, nil
	}
	return val, true, nil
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

// Flush invalidates all keys inside this TypedCache's prefix (requires a non-empty prefix to prevent accidental global flush).
func (tc *TypedCache[T]) Flush(ctx context.Context) (int, error) {
	if tc.prefix == "" {
		return 0, fmt.Errorf("%w: TypedCache.Flush requires a non-empty prefix", ErrInvalidKey)
	}
	return tc.cache.InvalidatePrefix(ctx, tc.prefix)
}

// ============================================================================
// First-Class Namespace Isolation & Fluent TaggedCache Scope
// ============================================================================

// Namespace provides logical multi-tenant or subsystem keyspace isolation over a shared *Cache.
// All keys are automatically prefixed, and Flush affects ONLY entries within this namespace.
type Namespace struct {
	cache  *Cache
	prefix string
}

// Namespace returns an isolated logical keyspace prefixed by prefix (normalizing trailing ":" if omitted).
func (c *Cache) Namespace(prefix string) *Namespace {
	p := strings.TrimSpace(prefix)
	if p != "" && !strings.HasSuffix(p, ":") {
		p += ":"
	}
	return &Namespace{cache: c, prefix: p}
}

// Prefix returns the normalized prefix string of this Namespace.
func (ns *Namespace) Prefix() string { return ns.prefix }

// Sub creates a nested child Namespace (`tenant:acme:` -> `tenant:acme:users:`).
func (ns *Namespace) Sub(subPrefix string) *Namespace {
	sp := strings.TrimSpace(subPrefix)
	if sp != "" && !strings.HasSuffix(sp, ":") {
		sp += ":"
	}
	return &Namespace{cache: ns.cache, prefix: ns.prefix + sp}
}

func (ns *Namespace) k(key string) string { return ns.prefix + key }

func (ns *Namespace) Get(ctx context.Context, key string) (any, bool, error) {
	return ns.cache.Get(ctx, ns.k(key))
}

func (ns *Namespace) Set(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) error {
	return ns.cache.Set(ctx, ns.k(key), value, ttl, tags...)
}

func (ns *Namespace) SetWithStale(ctx context.Context, key string, value any, freshTTL, staleTTL time.Duration, tags ...string) error {
	return ns.cache.SetWithStale(ctx, ns.k(key), value, freshTTL, staleTTL, tags...)
}

func (ns *Namespace) Add(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) (bool, error) {
	return ns.cache.Add(ctx, ns.k(key), value, ttl, tags...)
}

func (ns *Namespace) Replace(ctx context.Context, key string, value any, ttl time.Duration, tags ...string) (bool, error) {
	return ns.cache.Replace(ctx, ns.k(key), value, ttl, tags...)
}

func (ns *Namespace) Has(ctx context.Context, key string) (bool, error) {
	return ns.cache.Has(ctx, ns.k(key))
}

func (ns *Namespace) Pull(ctx context.Context, key string) (any, bool, error) {
	return ns.cache.Pull(ctx, ns.k(key))
}

func (ns *Namespace) Increment(ctx context.Context, key string, delta int64) (int64, error) {
	return ns.cache.Increment(ctx, ns.k(key), delta)
}

func (ns *Namespace) Decrement(ctx context.Context, key string, delta int64) (int64, error) {
	return ns.cache.Decrement(ctx, ns.k(key), delta)
}

func (ns *Namespace) Delete(ctx context.Context, key string) error {
	return ns.cache.Delete(ctx, ns.k(key))
}

func (ns *Namespace) DeleteMany(ctx context.Context, keys ...string) (int, error) {
	full := make([]string, len(keys))
	for i, k := range keys {
		full[i] = ns.k(k)
	}
	return ns.cache.DeleteMany(ctx, full...)
}

func (ns *Namespace) GetMany(ctx context.Context, keys ...string) (map[string]any, error) {
	full := make([]string, len(keys))
	for i, k := range keys {
		full[i] = ns.k(k)
	}
	rawMap, err := ns.cache.GetMany(ctx, full...)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(rawMap))
	for fk, v := range rawMap {
		out[strings.TrimPrefix(fk, ns.prefix)] = v
	}
	return out, nil
}

func (ns *Namespace) SetMany(ctx context.Context, values map[string]any, ttl time.Duration, tags ...string) error {
	for k, v := range values {
		if err := ns.cache.Set(ctx, ns.k(k), v, ttl, tags...); err != nil {
			return err
		}
	}
	return nil
}

func (ns *Namespace) Remember(ctx context.Context, key string, ttl time.Duration, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return ns.cache.Remember(ctx, ns.k(key), ttl, loader, tags...)
}

func (ns *Namespace) RememberSWR(ctx context.Context, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (any, error), tags ...string) (any, error) {
	return ns.cache.RememberSWR(ctx, ns.k(key), freshTTL, staleTTL, loader, tags...)
}

// Flush removes all entries belonging to this Namespace prefix without affecting sibling namespaces.
func (ns *Namespace) Flush(ctx context.Context) (int, error) {
	if ns.prefix == "" {
		return 0, fmt.Errorf("%w: Namespace.Flush requires a non-empty prefix", ErrInvalidKey)
	}
	return ns.cache.InvalidatePrefix(ctx, ns.prefix)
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

func (tc *TaggedCache) Get(ctx context.Context, key string) (any, bool, error) {
	return tc.cache.Get(ctx, key)
}

func (tc *TaggedCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	return tc.cache.Set(ctx, key, value, ttl, tc.tags...)
}

func (tc *TaggedCache) Remember(ctx context.Context, key string, ttl time.Duration, loader func(context.Context) (any, error)) (any, error) {
	return tc.cache.Remember(ctx, key, ttl, loader, tc.tags...)
}

func (tc *TaggedCache) RememberSWR(ctx context.Context, key string, freshTTL, staleTTL time.Duration, loader func(context.Context) (any, error)) (any, error) {
	return tc.cache.RememberSWR(ctx, key, freshTTL, staleTTL, loader, tc.tags...)
}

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
// Hardened Automatic HTTP Response & ETag Caching Middleware (HTTPMiddleware)
// ============================================================================

const defaultHTTPMaxBodyBytes = 4 << 20 // 4 MiB cap per cached HTTP response

// CachedHTTPResponse represents a serialized HTTP response stored in Cache.
type CachedHTTPResponse struct {
	StatusCode   int                 `json:"status_code"`
	Headers      map[string]string   `json:"headers"`
	MultiHeaders map[string][]string `json:"multi_headers,omitempty"`
	Body         []byte              `json:"body"`
	ETag         string              `json:"etag"`
}

// HTTPCacheOptions configures the automatic HTTP response caching middleware.
type HTTPCacheOptions struct {
	// TTL is the fresh duration for cached 200 OK GET/HEAD responses (default 1 minute).
	TTL time.Duration
	// StaleTTL enables Stale-While-Revalidate (RFC 5861 §3) for HTTP responses when > 0.
	StaleTTL time.Duration
	// StaleIfErrorTTL enables RFC 5861 §4 origin failure resilience when > 0: if the upstream
	// handler returns HTTP 500/502/503/504, a previously cached 200 OK response within
	// TTL + StaleIfErrorTTL is served with X-RawGo-Cache: STALE-IF-ERROR.
	StaleIfErrorTTL time.Duration
	// RespectOriginCacheControl parses s-maxage, max-age, stale-while-revalidate, and
	// stale-if-error directives from the origin's Cache-Control response header when present.
	RespectOriginCacheControl bool
	// ExtractSurrogateKeys indexes space- and comma-separated tags from Surrogate-Key and
	// Cache-Tag response headers into the Cache's O(1) inverted tag index.
	ExtractSurrogateKeys bool
	// StripSurrogateKeyHeader removes internal Surrogate-Key and Cache-Tag headers from
	// responses written to downstream HTTP clients.
	StripSurrogateKeyHeader bool
	// Tags associates every cached HTTP response with invalidation tags (e.g. "http", "incidents").
	Tags []string
	// VaryHeaders lists request headers included in the cache key (default: Accept, Accept-Encoding, X-RawGo-SPA, X-RawGo-Fragment).
	VaryHeaders []string
	// KeyPrefix prefixes all HTTP cache keys (default "http:resp:").
	KeyPrefix string
	// MaxBodyBytes caps the maximum response body size buffered into cache (default 4 MiB).
	// Responses exceeding MaxBodyBytes stream directly to the client without being cached.
	MaxBodyBytes int64
	// AllowAuthenticated permits caching requests carrying Authorization or Cookie headers ONLY when true
	// (default false to prevent Web Cache Deception / cross-user session bleed).
	AllowAuthenticated bool
	// DisableMissCoalescing disables singleflight coalescing of concurrent identical GET cache misses.
	DisableMissCoalescing bool
	// KeyFunc optionally overrides default cache key derivation.
	KeyFunc func(r *http.Request) string
	// ShouldCache optionally filters whether a response should be stored in cache.
	ShouldCache func(r *http.Request, statusCode int, hdr http.Header) bool
}

// CacheControlDirectives represents parsed RFC 9111 & RFC 5861 Cache-Control directives.
type CacheControlDirectives struct {
	NoStore              bool
	NoCache              bool
	Private              bool
	Public               bool
	MustRevalidate       bool
	HasMaxAge            bool
	MaxAge               time.Duration
	HasSMaxAge           bool
	SMaxAge              time.Duration
	HasStaleWhileReval   bool
	StaleWhileRevalidate time.Duration
	HasStaleIfError      bool
	StaleIfError         time.Duration
}

// ParseCacheControl parses an HTTP Cache-Control header value without regular expressions or heap allocations.
func ParseCacheControl(header string) CacheControlDirectives {
	var d CacheControlDirectives
	rem := header
	for len(rem) > 0 {
		var part string
		if idx := strings.IndexByte(rem, ','); idx >= 0 {
			part = rem[:idx]
			rem = rem[idx+1:]
		} else {
			part = rem
			rem = ""
		}
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var name, val string
		if eq := strings.IndexByte(part, '='); eq >= 0 {
			name = strings.TrimSpace(part[:eq])
			val = strings.TrimSpace(part[eq+1:])
			if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
				val = val[1 : len(val)-1]
			}
		} else {
			name = part
		}
		switch {
		case strings.EqualFold(name, "no-store"):
			d.NoStore = true
		case strings.EqualFold(name, "no-cache"):
			d.NoCache = true
		case strings.EqualFold(name, "private"):
			d.Private = true
		case strings.EqualFold(name, "public"):
			d.Public = true
		case strings.EqualFold(name, "must-revalidate"):
			d.MustRevalidate = true
		case strings.EqualFold(name, "max-age"):
			if secs, err := strconv.ParseInt(val, 10, 64); err == nil && secs >= 0 {
				d.HasMaxAge = true
				d.MaxAge = time.Duration(secs) * time.Second
			}
		case strings.EqualFold(name, "s-maxage"):
			if secs, err := strconv.ParseInt(val, 10, 64); err == nil && secs >= 0 {
				d.HasSMaxAge = true
				d.SMaxAge = time.Duration(secs) * time.Second
			}
		case strings.EqualFold(name, "stale-while-revalidate"):
			if secs, err := strconv.ParseInt(val, 10, 64); err == nil && secs >= 0 {
				d.HasStaleWhileReval = true
				d.StaleWhileRevalidate = time.Duration(secs) * time.Second
			}
		case strings.EqualFold(name, "stale-if-error"):
			if secs, err := strconv.ParseInt(val, 10, 64); err == nil && secs >= 0 {
				d.HasStaleIfError = true
				d.StaleIfError = time.Duration(secs) * time.Second
			}
		}
	}
	return d
}

// ExtractSurrogateTags extracts deduplicated invalidation tags from Surrogate-Key and Cache-Tag headers.
func ExtractSurrogateTags(h http.Header) []string {
	if len(h) == 0 {
		return nil
	}
	skVals := h.Values("Surrogate-Key")
	ctVals := h.Values("Cache-Tag")
	if len(skVals) == 0 && len(ctVals) == 0 {
		return nil
	}
	var tags []string
	addUnique := func(tok string) {
		for _, existing := range tags {
			if existing == tok {
				return
			}
		}
		tags = append(tags, tok)
	}
	appendTokens := func(vals []string) {
		for _, raw := range vals {
			for _, field := range strings.FieldsFunc(raw, func(r rune) bool {
				return r == ' ' || r == '\t' || r == ','
			}) {
				tok := strings.TrimSpace(field)
				if tok != "" {
					addUnique(tok)
				}
			}
		}
	}
	appendTokens(skVals)
	appendTokens(ctVals)
	return cleanTags(tags)
}

type boundedHTTPRecorder struct {
	w          http.ResponseWriter
	hdr        http.Header
	statusCode int
	body       bytes.Buffer
	maxBytes   int64
	overflowed bool
	wroteHdr   bool
}

var httpRecorderPool = sync.Pool{
	New: func() any {
		return &boundedHTTPRecorder{
			hdr: make(http.Header, 8),
		}
	},
}

func newBoundedHTTPRecorder(w http.ResponseWriter, maxBytes int64) *boundedHTTPRecorder {
	rec := httpRecorderPool.Get().(*boundedHTTPRecorder)
	clear(rec.hdr)
	rec.body.Reset()
	rec.w = w
	rec.statusCode = http.StatusOK
	rec.maxBytes = maxBytes
	rec.overflowed = false
	rec.wroteHdr = false
	return rec
}

func releaseBoundedHTTPRecorder(rec *boundedHTTPRecorder) {
	if rec == nil {
		return
	}
	clear(rec.hdr)
	if rec.body.Cap() <= 64<<10 {
		rec.body.Reset()
	} else {
		rec.body = bytes.Buffer{}
	}
	rec.w = nil
	httpRecorderPool.Put(rec)
}

func (r *boundedHTTPRecorder) Header() http.Header {
	if r.overflowed {
		return r.w.Header()
	}
	return r.hdr
}

func (r *boundedHTTPRecorder) WriteHeader(code int) {
	if !r.wroteHdr {
		r.statusCode = code
		r.wroteHdr = true
	}
}

func (r *boundedHTTPRecorder) spillToUnderlying() {
	if r.overflowed {
		return
	}
	r.overflowed = true
	dst := r.w.Header()
	for k, vals := range r.hdr {
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
	dst.Set("X-RawGo-Cache", "BYPASS-LARGE")
	r.w.WriteHeader(r.statusCode)
	if r.body.Len() > 0 {
		_, _ = r.w.Write(r.body.Bytes())
		r.body.Reset()
	}
}

func (r *boundedHTTPRecorder) Write(b []byte) (int, error) {
	if !r.wroteHdr {
		r.statusCode = http.StatusOK
		r.wroteHdr = true
	}
	if r.overflowed {
		return r.w.Write(b)
	}
	if r.maxBytes > 0 && int64(r.body.Len()+len(b)) > r.maxBytes {
		r.spillToUnderlying()
		return r.w.Write(b)
	}
	return r.body.Write(b)
}

func etagMatchesIfNoneMatch(inmHeader, targetETag string) bool {
	inm := strings.TrimSpace(inmHeader)
	if inm == "" || targetETag == "" {
		return false
	}
	if inm == "*" {
		return true
	}
	normTarget := strings.TrimPrefix(targetETag, "W/")
	for _, part := range strings.Split(inm, ",") {
		cand := strings.TrimSpace(part)
		cand = strings.TrimPrefix(cand, "W/")
		if cand == normTarget {
			return true
		}
	}
	return false
}

func notModifiedSince(imsHeader string, cached CachedHTTPResponse) bool {
	ims := strings.TrimSpace(imsHeader)
	if ims == "" {
		return false
	}
	var lastMod string
	if len(cached.MultiHeaders) > 0 {
		if vals := cached.MultiHeaders["Last-Modified"]; len(vals) > 0 {
			lastMod = vals[0]
		}
	}
	if lastMod == "" && len(cached.Headers) > 0 {
		lastMod = cached.Headers["Last-Modified"]
	}
	if lastMod == "" {
		return false
	}
	imsTime, err1 := http.ParseTime(ims)
	lmTime, err2 := http.ParseTime(lastMod)
	if err1 != nil || err2 != nil {
		return false
	}
	return !lmTime.Truncate(time.Second).After(imsTime.Truncate(time.Second))
}

func isOriginServerErrorStatus(code int) bool {
	return code == http.StatusInternalServerError ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func isUncacheableResponseHeader(h http.Header) bool {
	if len(h.Values("Set-Cookie")) > 0 {
		return true
	}
	if strings.TrimSpace(h.Get("Vary")) == "*" {
		return true
	}
	cc := ParseCacheControl(h.Get("Cache-Control"))
	if cc.Private || cc.NoStore || cc.NoCache {
		return true
	}
	if (cc.HasSMaxAge && cc.SMaxAge == 0) || (!cc.HasSMaxAge && cc.HasMaxAge && cc.MaxAge == 0) {
		return true
	}
	return false
}

func resolveEffectiveHTTPTTLs(opts HTTPCacheOptions, hdr http.Header) (freshTTL, swrTTL, sieTTL time.Duration, custom bool) {
	freshTTL = opts.TTL
	swrTTL = opts.StaleTTL
	sieTTL = opts.StaleIfErrorTTL
	if !opts.RespectOriginCacheControl {
		return freshTTL, swrTTL, sieTTL, false
	}
	cc := ParseCacheControl(hdr.Get("Cache-Control"))
	if cc.HasSMaxAge {
		freshTTL = cc.SMaxAge
		custom = true
	} else if cc.HasMaxAge {
		freshTTL = cc.MaxAge
		custom = true
	}
	if cc.HasStaleWhileReval {
		swrTTL = cc.StaleWhileRevalidate
		custom = true
	}
	if cc.HasStaleIfError {
		sieTTL = cc.StaleIfError
		custom = true
	}
	return freshTTL, swrTTL, sieTTL, custom
}

func mergeHTTPTags(base []string, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	combined := make([]string, 0, len(base)+len(extra))
	combined = append(combined, base...)
	combined = append(combined, extra...)
	return cleanTags(combined)
}

func writeCachedHTTPResponse(w http.ResponseWriter, r *http.Request, cached CachedHTTPResponse, cacheStatus string) {
	if len(cached.MultiHeaders) > 0 {
		for hk, vals := range cached.MultiHeaders {
			w.Header().Del(hk)
			for _, hv := range vals {
				w.Header().Add(hk, hv)
			}
		}
	} else {
		for hk, hv := range cached.Headers {
			w.Header().Set(hk, hv)
		}
	}
	if cached.ETag != "" {
		w.Header().Set("ETag", cached.ETag)
	}
	if cacheStatus == "STALE-IF-ERROR" {
		w.Header().Set("Warning", `111 - "Revalidation Failed"`)
	}
	w.Header().Set("X-RawGo-Cache", cacheStatus)
	if inm := r.Header.Get("If-None-Match"); inm != "" {
		if etagMatchesIfNoneMatch(inm, cached.ETag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	} else if notModifiedSince(r.Header.Get("If-Modified-Since"), cached) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(cached.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = w.Write(cached.Body)
	}
}

// HTTPMiddleware returns a standard net/http middleware that caches 200 OK GET/HEAD responses,
// sets X-RawGo-Cache (HIT | MISS | STALE-IF-ERROR | BYPASS), computes SHA-256 ETags, short-circuits
// If-None-Match and If-Modified-Since (RFC 9110) with 304 Not Modified, indexes Surrogate-Key /
// Cache-Tag headers, supports RFC 5861 stale-while-revalidate and stale-if-error resilience,
// coalesces concurrent cache misses, and blocks Web Cache Deception on authenticated or Set-Cookie responses.
func (c *Cache) HTTPMiddleware(opts HTTPCacheOptions) func(http.Handler) http.Handler {
	if opts.TTL <= 0 {
		opts.TTL = time.Minute
	}
	if opts.KeyPrefix == "" {
		opts.KeyPrefix = "http:resp:"
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = defaultHTTPMaxBodyBytes
	}
	if len(opts.VaryHeaders) == 0 {
		opts.VaryHeaders = []string{"Accept", "Accept-Encoding", "X-RawGo-SPA", "X-RawGo-Fragment"}
	}
	baseTags := cleanTags(opts.Tags)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				next.ServeHTTP(w, r)
				return
			}
			reqCC := ParseCacheControl(r.Header.Get("Cache-Control"))
			if reqCC.NoCache || reqCC.NoStore {
				next.ServeHTTP(w, r)
				return
			}
			// Web Cache Deception / Session Bleed defense: never cache authenticated or cookie-bearing requests
			// under a shared public key unless explicitly opted in via AllowAuthenticated or custom KeyFunc.
			if !opts.AllowAuthenticated && opts.KeyFunc == nil {
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					w.Header().Set("X-RawGo-Cache", "BYPASS")
					next.ServeHTTP(w, r)
					return
				}
			}

			var cacheKey string
			if opts.KeyFunc != nil {
				cacheKey = opts.KeyFunc(r)
			} else {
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
				cacheKey = keyBuf.String()
			}
			sieKey := "__sie:" + cacheKey

			if cached, ok, err := GetTyped[CachedHTTPResponse](r.Context(), c, cacheKey); err == nil && ok {
				writeCachedHTTPResponse(w, r, cached, "HIT")
				return
			}

			// Execute origin handler (coalescing concurrent GET misses when enabled)
			if !opts.DisableMissCoalescing && r.Method == http.MethodGet {
				var leaderExecuted atomic.Bool
				var servedStaleIfError atomic.Bool
				var uncacheableRes CachedHTTPResponse
				var dynamicTags []string
				var effFresh, effSWR, effSIE time.Duration
				var customTTL bool

				res, err := RememberTypedSWR[CachedHTTPResponse](r.Context(), c, cacheKey, opts.TTL, opts.StaleTTL, func(lctx context.Context) (CachedHTTPResponse, error) {
					leaderExecuted.Store(true)
					rec := newBoundedHTTPRecorder(w, opts.MaxBodyBytes)
					defer releaseBoundedHTTPRecorder(rec)
					next.ServeHTTP(rec, r.WithContext(lctx))
					if rec.overflowed {
						return CachedHTTPResponse{}, errBypassedStream
					}
					if isOriginServerErrorStatus(rec.statusCode) {
						if fallback, ok, fErr := GetTyped[CachedHTTPResponse](lctx, c, sieKey); fErr == nil && ok {
							servedStaleIfError.Store(true)
							uncacheableRes = fallback
							return CachedHTTPResponse{}, errStaleIfErrorFallback
						}
					}

					if opts.ExtractSurrogateKeys {
						dynamicTags = ExtractSurrogateTags(rec.hdr)
					}
					if opts.StripSurrogateKeyHeader {
						rec.hdr.Del("Surrogate-Key")
						rec.hdr.Del("Cache-Tag")
					}

					effFresh, effSWR, effSIE, customTTL = resolveEffectiveHTTPTTLs(opts, rec.hdr)
					cacheable := rec.statusCode == http.StatusOK && effFresh > 0 && !isUncacheableResponseHeader(rec.hdr)
					if opts.ShouldCache != nil {
						cacheable = cacheable && opts.ShouldCache(r, rec.statusCode, rec.hdr)
					}
					bodyCopy := make([]byte, rec.body.Len())
					copy(bodyCopy, rec.body.Bytes())

					headersSingle := make(map[string]string, len(rec.hdr))
					headersMulti := make(map[string][]string, len(rec.hdr))
					for hk, vals := range rec.hdr {
						if len(vals) > 0 {
							headersSingle[hk] = vals[0]
							headersMulti[hk] = append([]string(nil), vals...)
						}
					}
					if !cacheable {
						uncacheableRes = CachedHTTPResponse{
							StatusCode:   rec.statusCode,
							Headers:      headersSingle,
							MultiHeaders: headersMulti,
							Body:         bodyCopy,
						}
						return CachedHTTPResponse{}, errUncacheableResp
					}
					etag := rec.hdr.Get("ETag")
					if etag == "" {
						sum := sha256.Sum256(bodyCopy)
						etag = `"sha256-` + hex.EncodeToString(sum[:16]) + `"`
					}
					return CachedHTTPResponse{
						StatusCode:   rec.statusCode,
						Headers:      headersSingle,
						MultiHeaders: headersMulti,
						Body:         bodyCopy,
						ETag:         etag,
					}, nil
				}, baseTags...)

				if err == errBypassedStream {
					if !leaderExecuted.Load() {
						next.ServeHTTP(w, r)
					}
					return
				}
				if err == errStaleIfErrorFallback {
					if servedStaleIfError.Load() && uncacheableRes.StatusCode == http.StatusOK {
						writeCachedHTTPResponse(w, r, uncacheableRes, "STALE-IF-ERROR")
						return
					}
					if fallback, ok, fErr := GetTyped[CachedHTTPResponse](r.Context(), c, sieKey); fErr == nil && ok {
						writeCachedHTTPResponse(w, r, fallback, "STALE-IF-ERROR")
						return
					}
					next.ServeHTTP(w, r)
					return
				}
				if err == errUncacheableResp {
					if leaderExecuted.Load() {
						writeCachedHTTPResponse(w, r, uncacheableRes, "BYPASS")
					} else {
						w.Header().Set("X-RawGo-Cache", "BYPASS")
						next.ServeHTTP(w, r)
					}
					return
				}
				if err != nil {
					if fallback, ok, fErr := GetTyped[CachedHTTPResponse](r.Context(), c, sieKey); fErr == nil && ok {
						writeCachedHTTPResponse(w, r, fallback, "STALE-IF-ERROR")
						return
					}
					next.ServeHTTP(w, r)
					return
				}
				if leaderExecuted.Load() {
					allTags := mergeHTTPTags(baseTags, dynamicTags)
					if len(dynamicTags) > 0 || customTTL {
						_ = c.SetWithStale(r.Context(), cacheKey, res, effFresh, effSWR, allTags...)
					}
					if effSIE > 0 {
						_ = c.Set(r.Context(), sieKey, res, effFresh+effSIE, allTags...)
					}
				}
				statusLabel := "HIT"
				if leaderExecuted.Load() {
					statusLabel = "MISS"
				}
				writeCachedHTTPResponse(w, r, res, statusLabel)
				return
			}

			rec := newBoundedHTTPRecorder(w, opts.MaxBodyBytes)
			defer releaseBoundedHTTPRecorder(rec)
			next.ServeHTTP(rec, r)
			if rec.overflowed {
				return
			}
			if isOriginServerErrorStatus(rec.statusCode) {
				if fallback, ok, fErr := GetTyped[CachedHTTPResponse](r.Context(), c, sieKey); fErr == nil && ok {
					writeCachedHTTPResponse(w, r, fallback, "STALE-IF-ERROR")
					return
				}
			}

			var dynamicTags []string
			if opts.ExtractSurrogateKeys {
				dynamicTags = ExtractSurrogateTags(rec.hdr)
			}
			if opts.StripSurrogateKeyHeader {
				rec.hdr.Del("Surrogate-Key")
				rec.hdr.Del("Cache-Tag")
			}

			for hk, vals := range rec.hdr {
				for _, hv := range vals {
					w.Header().Add(hk, hv)
				}
			}
			effFresh, effSWR, effSIE, _ := resolveEffectiveHTTPTTLs(opts, rec.hdr)
			cacheable := rec.statusCode == http.StatusOK && effFresh > 0 && !isUncacheableResponseHeader(rec.hdr)
			if opts.ShouldCache != nil {
				cacheable = cacheable && opts.ShouldCache(r, rec.statusCode, rec.hdr)
			}
			if cacheable {
				bodyCopy := make([]byte, rec.body.Len())
				copy(bodyCopy, rec.body.Bytes())
				etag := rec.hdr.Get("ETag")
				if etag == "" {
					sum := sha256.Sum256(bodyCopy)
					etag = `"sha256-` + hex.EncodeToString(sum[:16]) + `"`
				}
				w.Header().Set("ETag", etag)
				w.Header().Set("X-RawGo-Cache", "MISS")

				headersSingle := make(map[string]string, len(rec.hdr))
				headersMulti := make(map[string][]string, len(rec.hdr))
				for hk, vals := range rec.hdr {
					if len(vals) > 0 {
						headersSingle[hk] = vals[0]
						headersMulti[hk] = append([]string(nil), vals...)
					}
				}
				cachedResp := CachedHTTPResponse{
					StatusCode:   rec.statusCode,
					Headers:      headersSingle,
					MultiHeaders: headersMulti,
					Body:         bodyCopy,
					ETag:         etag,
				}
				allTags := mergeHTTPTags(baseTags, dynamicTags)
				_ = c.SetWithStale(r.Context(), cacheKey, cachedResp, effFresh, effSWR, allTags...)
				if effSIE > 0 {
					_ = c.Set(r.Context(), sieKey, cachedResp, effFresh+effSIE, allTags...)
				}
			} else {
				w.Header().Set("X-RawGo-Cache", "BYPASS")
			}
			w.WriteHeader(rec.statusCode)
			if r.Method != http.MethodHead {
				_, _ = w.Write(rec.body.Bytes())
			}
		})
	}
}

var (
	errBypassedStream       = fmt.Errorf("cache: http stream bypassed MaxBodyBytes")
	errUncacheableResp      = fmt.Errorf("cache: http response not cacheable")
	errStaleIfErrorFallback = fmt.Errorf("cache: http origin 5xx served via stale-if-error")
)
