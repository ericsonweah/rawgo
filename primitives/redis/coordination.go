package redis

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// Cached atomic coordination Lua scripts (executed via EVALSHA with automatic NOSCRIPT -> EVAL fallback).
var (
	luaUnlockIfToken = NewScript(`if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("DEL", KEYS[1]) else return 0 end`)
	luaExtendIfToken = NewScript(`if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("PEXPIRE", KEYS[1], ARGV[2]) else return 0 end`)
	luaCompareAndSet = NewScript(`if redis.call("GET", KEYS[1]) == ARGV[1] then if tonumber(ARGV[3]) > 0 then redis.call("SET", KEYS[1], ARGV[2], "PX", ARGV[3]) else redis.call("SET", KEYS[1], ARGV[2]) end return 1 else return 0 end`)

	// Sliding-window ZSET rate limiter using server TIME to avoid client clock skew.
	luaSlidingWindowRateLimit = NewScript(`
local key = KEYS[1]
local limit = tonumber(ARGV[1])
local window_ms = tonumber(ARGV[2])
local cost = tonumber(ARGV[3])
local uniq = ARGV[4]
local t = redis.call("TIME")
local now_ms = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local cutoff = now_ms - window_ms
redis.call("ZREMRANGEBYSCORE", key, "-inf", cutoff)
local current = redis.call("ZCARD", key)
if current + cost > limit then
  local oldest = redis.call("ZRANGE", key, 0, 0, "WITHSCORES")
  local retry_ms = window_ms
  if oldest ~= nil and #oldest >= 2 then
    local oscore = tonumber(oldest[2])
    if oscore == nil and type(oldest[1]) == "table" then
      oscore = tonumber(oldest[1][2])
    end
    if oscore ~= nil then
      retry_ms = (oscore + window_ms) - now_ms
      if retry_ms < 1 then retry_ms = 1 end
    end
  end
  return {0, limit - current, retry_ms}
end
for i = 1, cost do
  redis.call("ZADD", key, now_ms, uniq .. ":" .. tostring(i))
end
redis.call("PEXPIRE", key, window_ms)
local after = current + cost
return {1, limit - after, window_ms}
`)

	// Token-bucket rate limiter stored in a Hash using server TIME.
	luaTokenBucketRateLimit = NewScript(`
local key = KEYS[1]
local rate_per_sec = tonumber(ARGV[1])
local burst = tonumber(ARGV[2])
local cost = tonumber(ARGV[3])
local t = redis.call("TIME")
local now_ms = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local state = redis.call("HMGET", key, "tokens", "ts")
local tokens = tonumber(state[1])
local last_ts = tonumber(state[2])
if tokens == nil then
  tokens = burst
  last_ts = now_ms
else
  local elapsed = math.max(0, now_ms - last_ts)
  tokens = math.min(burst, tokens + (elapsed * rate_per_sec / 1000.0))
  last_ts = now_ms
end
local allowed = 0
local retry_ms = 0
if tokens >= cost then
  tokens = tokens - cost
  allowed = 1
else
  local deficit = cost - tokens
  retry_ms = math.ceil((deficit / rate_per_sec) * 1000.0)
  if retry_ms < 1 then retry_ms = 1 end
end
local ttl_ms = math.max(1000, math.ceil((burst / rate_per_sec) * 2000.0))
redis.call("HSET", key, "tokens", tostring(tokens), "ts", tostring(last_ts))
redis.call("PEXPIRE", key, ttl_ms)
return {allowed, math.floor(tokens), retry_ms}
`)
)

// ----------------------------------------------------------------------------
// Distributed Lease Lock
// ----------------------------------------------------------------------------

// Lock represents an acquired single-primary Redis lease lock (`SET key token NX PX ttl`).
//
// Safety & Guarantees:
//   - Guarantees mutual exclusion on a single Redis primary while the lease TTL has not expired,
//     and guarantees via Lua Compare-And-Delete that Unlock/Extend never affects another holder's lock.
//   - Limitations: Redis asynchronous primary->replica replication does NOT preserve locks across
//     unclean primary crash/failover, and process pauses longer than TTL allow another client to
//     acquire the lock. When strict storage safety under arbitrary network/GC pauses is required,
//     pair Redis locks with downstream database fencing tokens or conditional optimistic writes.
type Lock struct {
	exec  Executor
	key   string
	token string
	ttl   time.Duration
}

// Key returns the Redis key backing this lock.
func (l *Lock) Key() string { return l.key }

// Token returns the unique 128-bit cryptographic token proving ownership of this lease.
func (l *Lock) Token() string { return l.token }

// Extend atomically refreshes the lock's TTL to ttl ONLY if this Lock still holds ownership.
// Returns ErrLockNotHeld if the lease expired or is held by another token.
func (l *Lock) Extend(ctx context.Context, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = l.ttl
	}
	ms := ttl.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	v, err := luaExtendIfToken.Run(ctx, l.exec, []string{l.key}, l.token, ms)
	if err != nil {
		return err
	}
	ok, err := v.AsBool()
	if err != nil {
		return err
	}
	if !ok {
		return ErrLockNotHeld
	}
	l.ttl = ttl
	return nil
}

// Unlock atomically releases the lock ONLY if this Lock's token still owns it.
// Returns ErrLockNotHeld if the lease already expired or belongs to another holder.
func (l *Lock) Unlock(ctx context.Context) error {
	v, err := luaUnlockIfToken.Run(ctx, l.exec, []string{l.key}, l.token)
	if err != nil {
		return err
	}
	n, err := v.AsInt64()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLockNotHeld
	}
	return nil
}

// TryLock attempts a single non-blocking acquisition of key for ttl.
// Returns (lock, true, nil) if acquired, or (nil, false, nil) if currently held by another caller.
func (c Commands) TryLock(ctx context.Context, key string, ttl time.Duration) (*Lock, bool, error) {
	return TryLockWithToken(ctx, c.exec, key, randomHexToken(), ttl)
}

// TryLockWithToken attempts to acquire key using a caller-supplied unique token.
func TryLockWithToken(ctx context.Context, exec Executor, key, token string, ttl time.Duration) (*Lock, bool, error) {
	if ttl <= 0 {
		ttl = 10 * time.Second
	}
	if token == "" {
		token = randomHexToken()
	}
	cmds := Commands{exec: exec}
	ok, err := cmds.SetNX(ctx, key, token, ttl)
	if err != nil || !ok {
		return nil, false, err
	}
	return &Lock{
		exec:  exec,
		key:   key,
		token: token,
		ttl:   ttl,
	}, true, nil
}

// AcquireLock retries TryLock with bounded jittered backoff until acquired or ctx expires.
func (c Commands) AcquireLock(ctx context.Context, key string, ttl, retryWait time.Duration) (*Lock, error) {
	if retryWait <= 0 {
		retryWait = 20 * time.Millisecond
	}
	token := randomHexToken()
	attempt := 0
	for {
		lock, ok, err := TryLockWithToken(ctx, c.exec, key, token, ttl)
		if err != nil {
			return nil, err
		}
		if ok {
			return lock, nil
		}
		attempt++
		maxWait := retryWait * 4
		if maxWait < 50*time.Millisecond {
			maxWait = 50 * time.Millisecond
		}
		if err := sleepWithJitter(ctx, attempt, retryWait, maxWait); err != nil {
			return nil, err
		}
	}
}

func randomHexToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ----------------------------------------------------------------------------
// Distributed Atomic Rate Limiting
// ----------------------------------------------------------------------------

// RateLimitDecision reports the outcome of a distributed Redis rate-limit check.
type RateLimitDecision struct {
	Allowed    bool          `json:"allowed"`
	Limit      int64         `json:"limit"`
	Remaining  int64         `json:"remaining"`
	ResetAfter time.Duration `json:"reset_after"`
	RetryAfter time.Duration `json:"retry_after"`
}

var rateLimitSeq atomic.Uint64

// AllowSlidingWindow enforces a precise sliding-window limit of `limit` events per `window`
// using Redis server time (immune to client clock drift).
func (c Commands) AllowSlidingWindow(ctx context.Context, key string, limit int64, window time.Duration) (RateLimitDecision, error) {
	return c.AllowSlidingWindowN(ctx, key, limit, window, 1)
}

// AllowSlidingWindowN consumes cost permits from a sliding-window rate limiter.
func (c Commands) AllowSlidingWindowN(ctx context.Context, key string, limit int64, window time.Duration, cost int64) (RateLimitDecision, error) {
	if limit <= 0 {
		limit = 1
	}
	if cost <= 0 {
		cost = 1
	}
	winMS := window.Milliseconds()
	if winMS < 1 {
		winMS = 1000
	}
	uniq := fmt.Sprintf("%s-%d", randomHexToken()[:12], rateLimitSeq.Add(1))
	v, err := luaSlidingWindowRateLimit.Run(ctx, c.exec, []string{key}, limit, winMS, cost, uniq)
	if err != nil {
		return RateLimitDecision{}, err
	}
	return parseRateLimitReply(v, limit, window)
}

// AllowTokenBucket enforces a continuous token-bucket rate limiter replenishing at `ratePerSec`
// up to `burst` capacity, consuming `cost` tokens atomically using server TIME.
func (c Commands) AllowTokenBucket(ctx context.Context, key string, ratePerSec float64, burst, cost int64) (RateLimitDecision, error) {
	if ratePerSec <= 0 {
		ratePerSec = 1
	}
	if burst <= 0 {
		burst = 1
	}
	if cost <= 0 {
		cost = 1
	}
	v, err := luaTokenBucketRateLimit.Run(ctx, c.exec, []string{key}, ratePerSec, burst, cost)
	if err != nil {
		return RateLimitDecision{}, err
	}
	resetDur := time.Duration(float64(burst)/ratePerSec*float64(time.Second))
	return parseRateLimitReply(v, burst, resetDur)
}

func parseRateLimitReply(v Value, limit int64, defaultWindow time.Duration) (RateLimitDecision, error) {
	vals, err := v.AsValues()
	if err != nil || len(vals) < 3 {
		return RateLimitDecision{}, fmt.Errorf("%w: unexpected rate limit script reply", ErrProtocol)
	}
	allowedInt, _ := vals[0].AsInt64()
	rem, _ := vals[1].AsInt64()
	if rem < 0 {
		rem = 0
	}
	ms, _ := vals[2].AsInt64()
	dur := time.Duration(ms) * time.Millisecond
	dec := RateLimitDecision{
		Allowed:    allowedInt == 1,
		Limit:      limit,
		Remaining:  rem,
		ResetAfter: defaultWindow,
	}
	if !dec.Allowed {
		dec.RetryAfter = dur
	}
	return dec, nil
}

// ----------------------------------------------------------------------------
// Atomic Cache & Coordination Building Blocks + Namespaced Keys
// ----------------------------------------------------------------------------

// CompareAndSwap atomically updates key to newVal (with optional ttl) ONLY if its current value equals expectedVal.
func (c Commands) CompareAndSwap(ctx context.Context, key, expectedVal, newVal string, ttl time.Duration) (bool, error) {
	var ttlMS int64
	if ttl > 0 {
		ttlMS = ttl.Milliseconds()
		if ttlMS < 1 {
			ttlMS = 1
		}
	}
	v, err := luaCompareAndSet.Run(ctx, c.exec, []string{key}, expectedVal, newVal, ttlMS)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// DeleteIfEquals atomically deletes key ONLY if its current string value equals expectedVal.
func (c Commands) DeleteIfEquals(ctx context.Context, key, expectedVal string) (bool, error) {
	v, err := luaUnlockIfToken.Run(ctx, c.exec, []string{key}, expectedVal)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// RememberBytes fetches key or computes+stores loader(ctx) with ttl on cache miss.
// Note: Does not hide stampede coalescing or L1 RAM caching inside rawgo-redis; pair with
// rawgo-cache when multi-tier L1+L2 stampede-protected caching is desired.
func (c Commands) RememberBytes(ctx context.Context, key string, ttl time.Duration, loader func(ctx context.Context) ([]byte, error)) ([]byte, error) {
	b, err := c.GetBytes(ctx, key)
	if err == nil {
		return b, nil
	}
	if !errors.Is(err, ErrNil) {
		return nil, err
	}
	fresh, err := loader(ctx)
	if err != nil {
		return nil, err
	}
	_ = c.SetBytes(ctx, key, fresh, ttl)
	return fresh, nil
}

// ScanDeletePrefix safely scans keys matching prefix* via SCAN and deletes them in bounded UNLINK batches
// without blocking the Redis main thread via KEYS.
func (c Commands) ScanDeletePrefix(ctx context.Context, prefix string, batchSize int64) (int64, error) {
	if batchSize <= 0 {
		batchSize = 200
	}
	pattern := prefix + "*"
	var cursor uint64
	var deleted int64
	for {
		nextCur, keys, err := c.Scan(ctx, cursor, pattern, batchSize)
		if err != nil {
			return deleted, err
		}
		if len(keys) > 0 {
			n, err := c.Unlink(ctx, keys...)
			if err != nil {
				return deleted, err
			}
			deleted += n
		}
		if nextCur == 0 {
			break
		}
		cursor = nextCur
	}
	return deleted, nil
}

// Namespace provides explicit keyspace prefixing (e.g., "app:prod:") without hiding Redis command semantics.
type Namespace struct {
	exec   Executor
	cmds   Commands
	prefix string
}

// NewNamespace creates a key-prefixed helper bound to exec. If prefix does not end with ":", ":" is appended.
func NewNamespace(exec Executor, prefix string) *Namespace {
	p := strings.TrimSpace(prefix)
	if p != "" && !strings.HasSuffix(p, ":") {
		p += ":"
	}
	return &Namespace{
		exec:   exec,
		cmds:   Commands{exec: exec},
		prefix: p,
	}
}

// Namespace returns a key-prefixed Namespace bound to Client c.
func (c *Client) Namespace(prefix string) *Namespace {
	return NewNamespace(c, prefix)
}

// Prefix returns the normalized prefix string (including trailing ':').
func (ns *Namespace) Prefix() string { return ns.prefix }

// Key formats k with the namespace prefix.
func (ns *Namespace) Key(k string) string { return ns.prefix + k }

// Strip removes the namespace prefix from fullKey if present.
func (ns *Namespace) Strip(fullKey string) string { return strings.TrimPrefix(fullKey, ns.prefix) }

// Unwrap returns the underlying Executor.
func (ns *Namespace) Unwrap() Executor { return ns.exec }

func (ns *Namespace) Get(ctx context.Context, key string) (string, error) {
	return ns.cmds.Get(ctx, ns.Key(key))
}

func (ns *Namespace) GetBytes(ctx context.Context, key string) ([]byte, error) {
	return ns.cmds.GetBytes(ctx, ns.Key(key))
}

func (ns *Namespace) Set(ctx context.Context, key string, val any, ttl time.Duration) error {
	return ns.cmds.Set(ctx, ns.Key(key), val, ttl)
}

func (ns *Namespace) SetNX(ctx context.Context, key string, val any, ttl time.Duration) (bool, error) {
	return ns.cmds.SetNX(ctx, ns.Key(key), val, ttl)
}

func (ns *Namespace) Del(ctx context.Context, keys ...string) (int64, error) {
	prefixed := make([]string, len(keys))
	for i, k := range keys {
		prefixed[i] = ns.Key(k)
	}
	return ns.cmds.Del(ctx, prefixed...)
}

func (ns *Namespace) Exists(ctx context.Context, keys ...string) (int64, error) {
	prefixed := make([]string, len(keys))
	for i, k := range keys {
		prefixed[i] = ns.Key(k)
	}
	return ns.cmds.Exists(ctx, prefixed...)
}

func (ns *Namespace) Incr(ctx context.Context, key string) (int64, error) {
	return ns.cmds.Incr(ctx, ns.Key(key))
}

func (ns *Namespace) Expire(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return ns.cmds.Expire(ctx, ns.Key(key), ttl)
}

func (ns *Namespace) HSet(ctx context.Context, key string, pairs ...any) (int64, error) {
	return ns.cmds.HSet(ctx, ns.Key(key), pairs...)
}

func (ns *Namespace) HGetAll(ctx context.Context, key string) (map[string]string, error) {
	return ns.cmds.HGetAll(ctx, ns.Key(key))
}

func (ns *Namespace) TryLock(ctx context.Context, key string, ttl time.Duration) (*Lock, bool, error) {
	return ns.cmds.TryLock(ctx, ns.Key(key), ttl)
}

func (ns *Namespace) AllowSlidingWindow(ctx context.Context, key string, limit int64, window time.Duration) (RateLimitDecision, error) {
	return ns.cmds.AllowSlidingWindow(ctx, ns.Key(key), limit, window)
}

func (ns *Namespace) ClearNamespace(ctx context.Context, batchSize int64) (int64, error) {
	return ns.cmds.ScanDeletePrefix(ctx, ns.prefix, batchSize)
}
