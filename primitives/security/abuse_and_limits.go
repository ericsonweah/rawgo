package security

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const tokenBucketShardCount = 32

// LimiterStore allows plugging in an external or distributed rate-limit backend
// while preserving deterministic fail-closed or fail-open behavior on backend error.
type LimiterStore interface {
	AllowKey(ctx context.Context, key string, ratePerSecond float64, burst int) (allowed bool, remaining float64, retryAfter time.Duration, err error)
}

// TokenBucketOptions configures the 32-shard O(1) LRU TokenBucketLimiter.
type TokenBucketOptions struct {
	RatePerSecond float64
	Burst         int
	EntryTTL      time.Duration
	MaxEntries    int
	TrustedProxy  *TrustedProxyExtractor
	KeyExtractor  func(r *http.Request) string
	Store         LimiterStore
	// FailOpen controls behavior when Store returns an error.
	// By default (FailOpen == false), store errors fail closed with HTTP 503.
	FailOpen bool
	Auditor  *SecurityAuditor
}

type tokenBucketNode struct {
	key        string
	tokens     float64
	lastRefill time.Time
	prev       *tokenBucketNode
	next       *tokenBucketNode
}

type tokenBucketShard struct {
	mu      sync.Mutex
	items   map[string]*tokenBucketNode
	root    tokenBucketNode // intrusive circular doubly-linked LRU sentinel
	maxSize int
}

func (s *tokenBucketShard) moveToFront(n *tokenBucketNode) {
	if s.root.next == n {
		return
	}
	n.prev.next = n.next
	n.next.prev = n.prev
	n.prev = &s.root
	n.next = s.root.next
	s.root.next.prev = n
	s.root.next = n
}

func (s *tokenBucketShard) pushFront(n *tokenBucketNode) {
	n.prev = &s.root
	n.next = s.root.next
	s.root.next.prev = n
	s.root.next = n
}

func (s *tokenBucketShard) popBack() *tokenBucketNode {
	back := s.root.prev
	if back == &s.root {
		return nil
	}
	back.prev.next = &s.root
	s.root.prev = back.prev
	back.prev = nil
	back.next = nil
	return back
}

// TokenBucketLimiter is a high-throughput 32-shard token-bucket rate limiter
// with O(1) per-shard LRU eviction under high-cardinality attacker floods.
type TokenBucketLimiter struct {
	opts    TokenBucketOptions
	shards  [tokenBucketShardCount]*tokenBucketShard
	evicted atomic.Uint64
}

// NewTokenBucketLimiter constructs a sharded TokenBucketLimiter with safe defaults.
func NewTokenBucketLimiter(opts TokenBucketOptions) *TokenBucketLimiter {
	if opts.RatePerSecond <= 0 {
		opts.RatePerSecond = 20
	}
	if opts.Burst <= 0 {
		opts.Burst = 40
	}
	if opts.EntryTTL <= 0 {
		opts.EntryTTL = 15 * time.Minute
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = 65536
	}
	perShard := opts.MaxEntries / tokenBucketShardCount
	if perShard < 16 {
		perShard = 16
	}
	l := &TokenBucketLimiter{opts: opts}
	for i := 0; i < tokenBucketShardCount; i++ {
		sh := &tokenBucketShard{
			items:   make(map[string]*tokenBucketNode, perShard),
			maxSize: perShard,
		}
		sh.root.prev = &sh.root
		sh.root.next = &sh.root
		l.shards[i] = sh
	}
	return l
}

func fnv32aShard(key string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return h & (tokenBucketShardCount - 1)
}

// EvictedCount returns the total number of keys evicted by per-shard LRU or TTL bounds.
func (l *TokenBucketLimiter) EvictedCount() uint64 {
	return l.evicted.Load()
}

// Allow checks whether key is permitted at the current instant using the in-memory sharded buckets.
func (l *TokenBucketLimiter) Allow(key string) (allowed bool, remaining float64, retryAfter time.Duration) {
	allowed, remaining, retryAfter, _ = l.AllowContext(context.Background(), key)
	return allowed, remaining, retryAfter
}

// AllowContext checks whether key is permitted, consulting the optional LimiterStore if configured.
func (l *TokenBucketLimiter) AllowContext(ctx context.Context, key string) (allowed bool, remaining float64, retryAfter time.Duration, err error) {
	if l.opts.Store != nil {
		allowed, remaining, retryAfter, err = l.opts.Store.AllowKey(ctx, key, l.opts.RatePerSecond, l.opts.Burst)
		if err != nil {
			if l.opts.FailOpen {
				return true, float64(l.opts.Burst), 0, nil
			}
			return false, 0, time.Second, err
		}
		return allowed, remaining, retryAfter, nil
	}

	now := time.Now()
	shard := l.shards[fnv32aShard(key)]
	shard.mu.Lock()

	if node, ok := shard.items[key]; ok {
		if now.Sub(node.lastRefill) > l.opts.EntryTTL {
			node.tokens = float64(l.opts.Burst)
		} else {
			elapsed := now.Sub(node.lastRefill).Seconds()
			if elapsed > 0 {
				node.tokens += elapsed * l.opts.RatePerSecond
				if node.tokens > float64(l.opts.Burst) {
					node.tokens = float64(l.opts.Burst)
				}
			}
		}
		node.lastRefill = now
		shard.moveToFront(node)

		if node.tokens >= 1.0 {
			node.tokens -= 1.0
			rem := node.tokens
			shard.mu.Unlock()
			return true, rem, 0, nil
		}
		deficit := 1.0 - node.tokens
		shard.mu.Unlock()
		waitSec := deficit / l.opts.RatePerSecond
		waitDur := time.Duration(math.Ceil(waitSec * float64(time.Second)))
		if waitDur < 100*time.Millisecond {
			waitDur = 100 * time.Millisecond
		}
		return false, 0, waitDur, nil
	}

	initialTokens := float64(l.opts.Burst) - 1.0
	if initialTokens < 0 {
		initialTokens = 0
	}

	// Evict oldest LRU entry in O(1) and reuse its node allocation if shard is at capacity.
	var node *tokenBucketNode
	if len(shard.items) >= shard.maxSize {
		if evictedNode := shard.popBack(); evictedNode != nil {
			delete(shard.items, evictedNode.key)
			l.evicted.Add(1)
			node = evictedNode
		}
	}
	if node == nil {
		node = &tokenBucketNode{}
	}
	node.key = key
	node.tokens = initialTokens
	node.lastRefill = now
	shard.pushFront(node)
	shard.items[key] = node
	shard.mu.Unlock()
	return true, initialTokens, 0, nil
}

func (l *TokenBucketLimiter) extractKey(r *http.Request) string {
	if l.opts.KeyExtractor != nil {
		if k := l.opts.KeyExtractor(r); k != "" {
			return k
		}
	}
	if l.opts.TrustedProxy != nil {
		return l.opts.TrustedProxy.ExtractClientIP(r)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

// Middleware enforces the token bucket rate limit on HTTP requests.
func (l *TokenBucketLimiter) Middleware() func(http.Handler) http.Handler {
	limitHeader := strconv.Itoa(l.opts.Burst)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := l.extractKey(r)
			allowed, remaining, retryAfter, err := l.AllowContext(r.Context(), key)
			w.Header().Set("X-RateLimit-Limit", limitHeader)
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(int(math.Floor(remaining))))

			if err != nil {
				if l.opts.Auditor != nil {
					l.opts.Auditor.Record(SecurityEvent{
						Category:      EventRateLimitDrop,
						Control:       "token_bucket_limiter",
						Outcome:       OutcomeError,
						Mode:          ModeEnforce,
						Reason:        "limiter_store_error_fail_closed",
						Method:        r.Method,
						Path:          r.URL.Path,
						ClientIP:      key,
						TenantID:      TenantIDFromContext(r.Context()),
						CorrelationID: CorrelationIDFromContext(r.Context()),
					})
				}
				w.Header().Set("Retry-After", "1")
				http.Error(w, "service temporarily unavailable", http.StatusServiceUnavailable)
				return
			}

			if !allowed {
				retrySec := int(math.Ceil(retryAfter.Seconds()))
				if retrySec < 1 {
					retrySec = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(retrySec))
				if l.opts.Auditor != nil {
					l.opts.Auditor.Record(SecurityEvent{
						Category:      EventRateLimitDrop,
						Control:       "token_bucket_limiter",
						Outcome:       OutcomeDeny,
						Mode:          ModeEnforce,
						Reason:        "rate_limit_exceeded",
						Method:        r.Method,
						Path:          r.URL.Path,
						ClientIP:      key,
						TenantID:      TenantIDFromContext(r.Context()),
						CorrelationID: CorrelationIDFromContext(r.Context()),
					})
				}
				http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// ConcurrencyLimitOptions configures the in-flight request bulkhead.
type ConcurrencyLimitOptions struct {
	MaxInFlight       int
	MaxPerKey         int
	RetryAfterSeconds int
	TrustedProxy      *TrustedProxyExtractor
	KeyExtractor      func(r *http.Request) string
	Auditor           *SecurityAuditor
}

// ConcurrencyLimiter bounds simultaneous in-flight operations globally and per key.
type ConcurrencyLimiter struct {
	opts     ConcurrencyLimitOptions
	inFlight atomic.Int64
	mu       sync.Mutex
	perKey   map[string]int
}

// NewConcurrencyLimiter constructs an in-flight bulkhead limiter.
func NewConcurrencyLimiter(opts ConcurrencyLimitOptions) *ConcurrencyLimiter {
	if opts.MaxInFlight <= 0 {
		opts.MaxInFlight = 1024
	}
	if opts.RetryAfterSeconds <= 0 {
		opts.RetryAfterSeconds = 1
	}
	return &ConcurrencyLimiter{
		opts:   opts,
		perKey: make(map[string]int),
	}
}

// InFlight returns the current global number of active in-flight operations.
func (c *ConcurrencyLimiter) InFlight() int64 {
	return c.inFlight.Load()
}

// Acquire attempts to reserve an in-flight slot for key.
// If successful, the caller MUST invoke the returned release function exactly once.
func (c *ConcurrencyLimiter) Acquire(key string) (release func(), ok bool) {
	for {
		cur := c.inFlight.Load()
		if int(cur) >= c.opts.MaxInFlight {
			return nil, false
		}
		if c.inFlight.CompareAndSwap(cur, cur+1) {
			break
		}
	}

	if c.opts.MaxPerKey > 0 && key != "" {
		c.mu.Lock()
		curKey := c.perKey[key]
		if curKey >= c.opts.MaxPerKey {
			c.mu.Unlock()
			c.inFlight.Add(-1)
			return nil, false
		}
		c.perKey[key] = curKey + 1
		c.mu.Unlock()
	}

	var released atomic.Bool
	return func() {
		if !released.CompareAndSwap(false, true) {
			return
		}
		if c.opts.MaxPerKey > 0 && key != "" {
			c.mu.Lock()
			if c.perKey[key] <= 1 {
				delete(c.perKey, key)
			} else {
				c.perKey[key]--
			}
			c.mu.Unlock()
		}
		c.inFlight.Add(-1)
	}, true
}

func (c *ConcurrencyLimiter) extractKey(r *http.Request) string {
	if c.opts.KeyExtractor != nil {
		return c.opts.KeyExtractor(r)
	}
	if c.opts.TrustedProxy != nil {
		return c.opts.TrustedProxy.ExtractClientIP(r)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

// Middleware enforces the in-flight concurrency limit on HTTP handlers.
func (c *ConcurrencyLimiter) Middleware() func(http.Handler) http.Handler {
	retryStr := strconv.Itoa(c.opts.RetryAfterSeconds)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := c.extractKey(r)
			release, ok := c.Acquire(key)
			if !ok {
				w.Header().Set("Retry-After", retryStr)
				if c.opts.Auditor != nil {
					c.opts.Auditor.Record(SecurityEvent{
						Category:      EventConcurrencyDrop,
						Control:       "concurrency_limiter",
						Outcome:       OutcomeDeny,
						Mode:          ModeEnforce,
						Reason:        "concurrency_limit_exceeded",
						Method:        r.Method,
						Path:          r.URL.Path,
						ClientIP:      key,
						TenantID:      TenantIDFromContext(r.Context()),
						CorrelationID: CorrelationIDFromContext(r.Context()),
					})
				}
				http.Error(w, "too many in-flight requests", http.StatusTooManyRequests)
				return
			}
			defer release()
			next.ServeHTTP(w, r)
		})
	}
}

type decompressionLimitReader struct {
	r         io.Reader
	maxBytes  int64
	readSoFar int64
}

// NewDecompressionLimitReader wraps a decompressed stream (such as gzip.Reader or zlib.Reader)
// and aborts immediately with ErrDecompressionBomb if the uncompressed payload exceeds maxBytes.
func NewDecompressionLimitReader(r io.Reader, maxBytes int64) io.Reader {
	if maxBytes <= 0 {
		maxBytes = 10 << 20 // 10 MiB default
	}
	return &decompressionLimitReader{
		r:        r,
		maxBytes: maxBytes,
	}
}

func (d *decompressionLimitReader) Read(p []byte) (int, error) {
	if d.readSoFar > d.maxBytes {
		return 0, ErrDecompressionBomb
	}
	remaining := d.maxBytes - d.readSoFar + 1
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := d.r.Read(p)
	d.readSoFar += int64(n)
	if d.readSoFar > d.maxBytes {
		return n, ErrDecompressionBomb
	}
	return n, err
}

// ResponseWriterInspector wraps an http.ResponseWriter to record status code and bytes written
// while preserving http.Flusher, http.Hijacker, and http.ResponseController Unwrap() compatibility.
type ResponseWriterInspector struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
	bytesWrote  int64
}

// WrapResponseWriter wraps w in a ResponseWriterInspector (or returns w if already wrapped).
func WrapResponseWriter(w http.ResponseWriter) *ResponseWriterInspector {
	if rw, ok := w.(*ResponseWriterInspector); ok {
		return rw
	}
	return &ResponseWriterInspector{
		ResponseWriter: w,
		statusCode:     http.StatusOK,
	}
}

// WriteHeader records the response status code and delegates to the underlying ResponseWriter.
func (rw *ResponseWriterInspector) WriteHeader(code int) {
	if !rw.wroteHeader {
		rw.statusCode = code
		rw.wroteHeader = true
	}
	rw.ResponseWriter.WriteHeader(code)
}

// Write writes bytes to the underlying ResponseWriter and tracks total bytes written.
func (rw *ResponseWriterInspector) Write(b []byte) (int, error) {
	if !rw.wroteHeader {
		rw.wroteHeader = true
	}
	n, err := rw.ResponseWriter.Write(b)
	rw.bytesWrote += int64(n)
	return n, err
}

// StatusCode returns the HTTP status code written to the response.
func (rw *ResponseWriterInspector) StatusCode() int {
	return rw.statusCode
}

// BytesWritten returns the total payload bytes written to the response.
func (rw *ResponseWriterInspector) BytesWritten() int64 {
	return rw.bytesWrote
}

// Flush implements http.Flusher if the underlying ResponseWriter supports flushing.
func (rw *ResponseWriterInspector) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack implements http.Hijacker if the underlying ResponseWriter supports connection hijacking.
func (rw *ResponseWriterInspector) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := rw.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, fmt.Errorf("security: underlying ResponseWriter does not implement http.Hijacker")
}

// Unwrap returns the underlying http.ResponseWriter for stdlib http.ResponseController.
func (rw *ResponseWriterInspector) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// RequestBudgetOptions configures per-request body size, header size, and execution deadline guards.
type RequestBudgetOptions struct {
	MaxBodyBytes   int64
	MaxHeaderBytes int
	RequestTimeout time.Duration
	Auditor        *SecurityAuditor
}

// RequestBudgetMiddleware enforces header size budgets, body size caps via http.MaxBytesReader,
// per-request context timeouts, and preserves Flusher/Hijacker on the ResponseWriter.
func RequestBudgetMiddleware(opts RequestBudgetOptions) func(http.Handler) http.Handler {
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 10 << 20 // 10 MiB default
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if opts.MaxHeaderBytes > 0 {
				totalHeaderBytes := 0
				for k, vals := range r.Header {
					totalHeaderBytes += len(k) + 4
					for _, v := range vals {
						totalHeaderBytes += len(v) + 2
					}
				}
				if totalHeaderBytes > opts.MaxHeaderBytes {
					if opts.Auditor != nil {
						opts.Auditor.Record(SecurityEvent{
							Category:      EventPolicyDecision,
							Control:       "request_budget",
							Outcome:       OutcomeDeny,
							Mode:          ModeEnforce,
							Reason:        "request_headers_too_large",
							Method:        r.Method,
							Path:          r.URL.Path,
							TenantID:      TenantIDFromContext(r.Context()),
							CorrelationID: CorrelationIDFromContext(r.Context()),
						})
					}
					http.Error(w, "request header fields too large", http.StatusRequestHeaderFieldsTooLarge)
					return
				}
			}

			if r.ContentLength > opts.MaxBodyBytes {
				if opts.Auditor != nil {
					opts.Auditor.Record(SecurityEvent{
						Category:      EventPolicyDecision,
						Control:       "request_budget",
						Outcome:       OutcomeDeny,
						Mode:          ModeEnforce,
						Reason:        "content_length_exceeds_max_body_bytes",
						Method:        r.Method,
						Path:          r.URL.Path,
						TenantID:      TenantIDFromContext(r.Context()),
						CorrelationID: CorrelationIDFromContext(r.Context()),
					})
				}
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}

			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, opts.MaxBodyBytes)
			}

			ctx := r.Context()
			if opts.RequestTimeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, opts.RequestTimeout)
				defer cancel()
				r = r.WithContext(ctx)
			}

			rw := WrapResponseWriter(w)
			next.ServeHTTP(rw, r)
		})
	}
}
