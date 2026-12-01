package resilience

import (
	"context"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. RateLimiter Configuration & Token-Bucket Reservation
// ============================================================================

// RateLimiterConfig configures a process-local token-bucket RateLimiter.
//
// Scope & Retry Interaction Contract:
//   - Limits apply per RateLimiter instance (or per key in KeyedRateLimiter) within
//     the current OS process. Local state never implies cluster-wide enforcement.
//   - When composed inside a Retryer or Pipeline (Retry -> CircuitBreaker -> RateLimiter
//     -> Bulkhead -> Operation), each retry attempt acquires its own rate token(s)
//     so retry traffic is bounded by both the RateLimiter and the RetryBudget.
type RateLimiterConfig struct {
	// Name identifies this rate limiter in snapshots, errors, and hooks.
	Name string
	// Rate is the token replenishment rate in tokens per second (> 0, finite).
	Rate float64
	// Burst is the maximum number of tokens that can be accumulated and consumed
	// in a single burst (>= 1). Any request for n > Burst tokens is rejected
	// immediately with ErrRateBurstExceeded.
	Burst int
	// MaxWaitDuration is the maximum reservation delay a caller is permitted to wait.
	// 0 means fail-fast (AllowN / non-blocking); if a token is not immediately
	// available, WaitN returns ErrRateLimited without sleeping.
	MaxWaitDuration time.Duration
	// MaxWaiters bounds the number of callers concurrently sleeping on reserved future tokens.
	// 0 defaults to 256 when MaxWaitDuration > 0.
	MaxWaiters int
	// Clock provides time and context-aware sleeping (defaults to SystemClock).
	Clock Clock
	// Hooks receives OnRateWait and OnRateRejected outside internal locks.
	Hooks Hooks
}

// DefaultRateLimiterConfig returns a validated RateLimiterConfig with Rate=100/s, Burst=50, fail-fast.
func DefaultRateLimiterConfig(name string) RateLimiterConfig {
	if name == "" {
		name = "default-rate-limiter"
	}
	return RateLimiterConfig{
		Name:            name,
		Rate:            100.0,
		Burst:           50,
		MaxWaitDuration: 0,
		MaxWaiters:      256,
		Clock:           SystemClock(),
	}
}

// Validate checks RateLimiterConfig and returns an error wrapping ErrInvalidConfig if invalid.
func (cfg *RateLimiterConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil RateLimiterConfig", ErrInvalidConfig)
	}
	if math.IsNaN(cfg.Rate) || math.IsInf(cfg.Rate, 0) || cfg.Rate <= 0 {
		return fmt.Errorf("%w: Rate must be > 0 and finite, got %v", ErrInvalidConfig, cfg.Rate)
	}
	if cfg.Burst < 1 {
		return fmt.Errorf("%w: Burst must be >= 1, got %d", ErrInvalidConfig, cfg.Burst)
	}
	if cfg.MaxWaitDuration < 0 {
		return fmt.Errorf("%w: MaxWaitDuration must be >= 0, got %v", ErrInvalidConfig, cfg.MaxWaitDuration)
	}
	if cfg.MaxWaiters < 0 {
		return fmt.Errorf("%w: MaxWaiters must be >= 0, got %d", ErrInvalidConfig, cfg.MaxWaiters)
	}
	if cfg.MaxWaitDuration > 0 && cfg.MaxWaiters == 0 {
		cfg.MaxWaiters = 256
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.Name == "" {
		cfg.Name = "rate-limiter"
	}
	return nil
}

// Reservation represents a token reservation from a RateLimiter.
type Reservation struct {
	lim        *RateLimiter
	ok         bool
	tokens     int
	reservedAt time.Time
	timeToAct  time.Time
	err        error
	canceled   atomic.Bool
}

// OK reports whether the reservation succeeded within the allowed burst and wait budget.
func (r *Reservation) OK() bool {
	if r == nil {
		return false
	}
	return r.ok
}

// Err returns the rejection error when OK() is false.
func (r *Reservation) Err() error {
	if r == nil {
		return ErrRateLimited
	}
	return r.err
}

// Tokens returns the number of reserved tokens.
func (r *Reservation) Tokens() int {
	if r == nil {
		return 0
	}
	return r.tokens
}

// Delay returns the required wait duration from the limiter's current clock time
// before the caller may act on this reservation.
func (r *Reservation) Delay() time.Duration {
	if r == nil || !r.ok || r.lim == nil {
		return 0
	}
	return r.DelayFrom(r.lim.cfg.Clock.Now())
}

// DelayFrom returns the required wait duration from now before acting.
func (r *Reservation) DelayFrom(now time.Time) time.Duration {
	if r == nil || !r.ok {
		return 0
	}
	d := r.timeToAct.Sub(now)
	if d < 0 {
		return 0
	}
	return d
}

// Cancel restores the unused reserved tokens to the RateLimiter at the limiter's current time.
// It is idempotent.
func (r *Reservation) Cancel() {
	if r == nil || r.lim == nil {
		return
	}
	r.CancelAt(r.lim.cfg.Clock.Now())
}

// CancelAt restores the unused reserved tokens to the RateLimiter at now.
// It is idempotent.
func (r *Reservation) CancelAt(now time.Time) {
	if r == nil || !r.ok || r.lim == nil {
		return
	}
	if !r.canceled.CompareAndSwap(false, true) {
		return
	}
	r.lim.cancelReservation(r, now)
}

// RateLimiterSnapshot captures point-in-time state and metrics for a RateLimiter.
type RateLimiterSnapshot struct {
	Name                string  `json:"name"`
	Rate                float64 `json:"rate"`
	Burst               int     `json:"burst"`
	AvailableTokens     float64 `json:"available_tokens"`
	ActiveWaiters       int     `json:"active_waiters"`
	AllowedImmediate    uint64  `json:"allowed_immediate_total"`
	ReservedDelayed     uint64  `json:"reserved_delayed_total"`
	RejectedTotal       uint64  `json:"rejected_total"`
	CanceledWaitTotal   uint64  `json:"canceled_wait_total"`
}

// RateLimiter implements a concurrency-safe token-bucket rate limiter with support
// for immediate admission (Allow/AllowN), explicit reservations (Reserve/ReserveN),
// and context-aware waiting (Wait/WaitN).
type RateLimiter struct {
	cfg RateLimiterConfig

	mu                sync.Mutex
	closed            bool
	tokens            float64
	lastUpdate        time.Time
	activeWaiters     int
	allowedImmediate  uint64
	reservedDelayed   uint64
	rejectedTotal     uint64
	canceledWaitTotal uint64
}

// NewRateLimiter validates cfg and constructs a RateLimiter starting with Burst tokens.
func NewRateLimiter(cfg RateLimiterConfig) (*RateLimiter, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &RateLimiter{
		cfg:        cfg,
		tokens:     float64(cfg.Burst),
		lastUpdate: cfg.Clock.Now(),
	}, nil
}

// Name returns the limiter's configured name.
func (l *RateLimiter) Name() string {
	return l.cfg.Name
}

func (l *RateLimiter) advanceLocked(now time.Time) {
	if now.Before(l.lastUpdate) {
		return
	}
	elapsed := now.Sub(l.lastUpdate).Seconds()
	if elapsed > 0 {
		l.tokens += elapsed * l.cfg.Rate
		if l.tokens > float64(l.cfg.Burst) {
			l.tokens = float64(l.cfg.Burst)
		}
		l.lastUpdate = now
	}
}

func (l *RateLimiter) cancelReservation(r *Reservation, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advanceLocked(now)
	l.tokens += float64(r.tokens)
	if l.tokens > float64(l.cfg.Burst) {
		l.tokens = float64(l.cfg.Burst)
	}
	l.canceledWaitTotal++
}

// Allow reports whether 1 token is immediately available without waiting (0 allocs/op).
func (l *RateLimiter) Allow() bool {
	return l.AllowN(1)
}

// AllowN reports whether n tokens are immediately available without waiting (0 allocs/op).
func (l *RateLimiter) AllowN(n int) bool {
	if n < 1 {
		return false
	}
	if n > l.cfg.Burst {
		l.mu.Lock()
		l.rejectedTotal++
		l.mu.Unlock()
		if l.cfg.Hooks.OnRateRejected != nil {
			safeCallHook(l.cfg.Hooks.OnRateRejected, RateRejectedEvent{
				LimiterName: l.cfg.Name,
				Tokens:      n,
				Reason:      ErrRateBurstExceeded,
			})
		}
		return false
	}

	now := l.cfg.Clock.Now()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return false
	}
	l.advanceLocked(now)
	needed := float64(n) - l.tokens
	if needed <= 0 {
		l.tokens -= float64(n)
		l.allowedImmediate++
		l.mu.Unlock()
		return true
	}
	l.rejectedTotal++
	rate := l.cfg.Rate
	l.mu.Unlock()

	if l.cfg.Hooks.OnRateRejected != nil {
		waitSec := needed / rate
		var waitDelay time.Duration
		if math.IsNaN(waitSec) || math.IsInf(waitSec, 0) || waitSec*float64(time.Second) >= float64(math.MaxInt64/2) {
			waitDelay = time.Duration(math.MaxInt64 / 2)
		} else {
			waitDelay = time.Duration(math.Ceil(waitSec * float64(time.Second)))
		}
		safeCallHook(l.cfg.Hooks.OnRateRejected, RateRejectedEvent{
			LimiterName: l.cfg.Name,
			Tokens:      n,
			NeededDelay: waitDelay,
			Reason:      ErrRateLimited,
		})
	}
	return false
}

// Reserve reserves 1 token within MaxWaitDuration.
func (l *RateLimiter) Reserve() *Reservation {
	return l.ReserveN(1, l.cfg.MaxWaitDuration)
}

// ReserveN reserves n tokens if the required delay is <= maxWait.
func (l *RateLimiter) ReserveN(n int, maxWait time.Duration) *Reservation {
	return l.reserveInternal(n, maxWait, false)
}

func (l *RateLimiter) reserveInternal(n int, maxWait time.Duration, countAsWaiter bool) *Reservation {
	if n < 1 {
		return &Reservation{
			lim: l,
			ok:  false,
			err: fmt.Errorf("%w: token request n must be >= 1, got %d", ErrInvalidConfig, n),
		}
	}
	if n > l.cfg.Burst {
		l.mu.Lock()
		l.rejectedTotal++
		l.mu.Unlock()
		safeCallHook(l.cfg.Hooks.OnRateRejected, RateRejectedEvent{
			LimiterName: l.cfg.Name,
			Tokens:      n,
			Reason:      ErrRateBurstExceeded,
		})
		return &Reservation{
			lim:    l,
			ok:     false,
			tokens: n,
			err:    fmt.Errorf("%w: requested %d tokens > burst %d", ErrRateBurstExceeded, n, l.cfg.Burst),
		}
	}
	if maxWait < 0 {
		maxWait = 0
	}

	now := l.cfg.Clock.Now()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return &Reservation{lim: l, ok: false, tokens: n, err: ErrClosed}
	}
	l.advanceLocked(now)

	needed := float64(n) - l.tokens
	if needed <= 0 {
		l.tokens -= float64(n)
		l.allowedImmediate++
		l.mu.Unlock()
		return &Reservation{
			lim:        l,
			ok:         true,
			tokens:     n,
			reservedAt: now,
			timeToAct:  now,
		}
	}

	// Calculate required wait duration for `needed` tokens.
	waitSec := needed / l.cfg.Rate
	var waitDelay time.Duration
	if math.IsNaN(waitSec) || math.IsInf(waitSec, 0) || waitSec*float64(time.Second) >= float64(math.MaxInt64/2) {
		waitDelay = time.Duration(math.MaxInt64 / 2)
	} else {
		waitDelay = time.Duration(math.Ceil(waitSec * float64(time.Second)))
	}

	if maxWait == 0 || waitDelay > maxWait {
		l.rejectedTotal++
		l.mu.Unlock()
		rejErr := ErrRateLimited
		if maxWait > 0 {
			rejErr = ErrRateWaitExceeded
		}
		safeCallHook(l.cfg.Hooks.OnRateRejected, RateRejectedEvent{
			LimiterName: l.cfg.Name,
			Tokens:      n,
			NeededDelay: waitDelay,
			Reason:      rejErr,
		})
		return &Reservation{
			lim:    l,
			ok:     false,
			tokens: n,
			err:    rejErr,
		}
	}

	if countAsWaiter && l.cfg.MaxWaiters > 0 && l.activeWaiters >= l.cfg.MaxWaiters {
		l.rejectedTotal++
		l.mu.Unlock()
		safeCallHook(l.cfg.Hooks.OnRateRejected, RateRejectedEvent{
			LimiterName: l.cfg.Name,
			Tokens:      n,
			NeededDelay: waitDelay,
			Reason:      ErrRateLimited,
		})
		return &Reservation{
			lim:    l,
			ok:     false,
			tokens: n,
			err:    ErrRateLimited,
		}
	}

	l.tokens -= float64(n)
	l.reservedDelayed++
	if countAsWaiter {
		l.activeWaiters++
	}
	l.mu.Unlock()

	return &Reservation{
		lim:        l,
		ok:         true,
		tokens:     n,
		reservedAt: now,
		timeToAct:  now.Add(waitDelay),
	}
}

// Wait acquires 1 token, sleeping up to min(MaxWaitDuration, ctx.Deadline) if needed.
func (l *RateLimiter) Wait(ctx context.Context) error {
	return l.WaitN(ctx, 1)
}

// WaitN acquires n tokens, sleeping up to min(MaxWaitDuration, ctx.Deadline) if needed.
// If ctx is canceled while waiting, the reservation is canceled so subsequent callers
// are not delayed by the canceled caller's unused tokens.
func (l *RateLimiter) WaitN(ctx context.Context, n int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		l.mu.Lock()
		l.canceledWaitTotal++
		l.mu.Unlock()
		return err
	}

	maxWait := l.cfg.MaxWaitDuration
	if dl, ok := ctx.Deadline(); ok {
		rem := dl.Sub(l.cfg.Clock.Now())
		if rem <= 0 {
			l.mu.Lock()
			l.rejectedTotal++
			l.mu.Unlock()
			return ctx.Err()
		}
		if maxWait == 0 || rem < maxWait {
			// Note: if l.cfg.MaxWaitDuration == 0, the limiter is configured fail-fast;
			// only shrink maxWait when maxWait > 0.
			if l.cfg.MaxWaitDuration > 0 && rem < maxWait {
				maxWait = rem
			}
		}
	}

	res := l.reserveInternal(n, maxWait, true)
	if !res.ok {
		return res.err
	}

	delay := res.Delay()
	if delay == 0 {
		return nil
	}

	defer func() {
		l.mu.Lock()
		if l.activeWaiters > 0 {
			l.activeWaiters--
		}
		l.mu.Unlock()
	}()

	safeCallHook(l.cfg.Hooks.OnRateWait, RateWaitEvent{
		LimiterName: l.cfg.Name,
		Tokens:      n,
		WaitDelay:   delay,
	})

	if err := l.cfg.Clock.Sleep(ctx, delay); err != nil {
		res.Cancel()
		return err
	}
	return nil
}

// Execute acquires 1 rate token via Wait(ctx) and then executes fn(ctx).
func (l *RateLimiter) Execute(ctx context.Context, fn func(ctx context.Context) error) error {
	if err := l.Wait(ctx); err != nil {
		return err
	}
	return fn(ctx)
}

// Shutdown closes the RateLimiter to new admissions and waits for active waiters to finish.
func (l *RateLimiter) Shutdown(ctx context.Context) error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()

	for {
		l.mu.Lock()
		w := l.activeWaiters
		l.mu.Unlock()
		if w == 0 {
			return nil
		}
		if err := l.cfg.Clock.Sleep(ctx, 2*time.Millisecond); err != nil {
			return err
		}
	}
}

// Snapshot returns an atomic point-in-time snapshot of the RateLimiter.
func (l *RateLimiter) Snapshot() RateLimiterSnapshot {
	now := l.cfg.Clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advanceLocked(now)
	return RateLimiterSnapshot{
		Name:              l.cfg.Name,
		Rate:              l.cfg.Rate,
		Burst:             l.cfg.Burst,
		AvailableTokens:   l.tokens,
		ActiveWaiters:     l.activeWaiters,
		AllowedImmediate:  l.allowedImmediate,
		ReservedDelayed:   l.reservedDelayed,
		RejectedTotal:     l.rejectedTotal,
		CanceledWaitTotal: l.canceledWaitTotal,
	}
}

// isUnconstrained reports whether this limiter has zero active waiters and its
// token bucket has fully replenished to Burst at now.
// Evicting an unconstrained limiter is indistinguishable from creating a fresh
// limiter, guaranteeing eviction never resets active rate protection.
func (l *RateLimiter) isUnconstrained(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advanceLocked(now)
	return l.activeWaiters == 0 && l.tokens >= float64(l.cfg.Burst)
}

// ============================================================================
// 2. Bounded KeyedRateLimiter Registry
// ============================================================================

// KeyedRateLimiterConfig configures a bounded per-key RateLimiter registry.
type KeyedRateLimiterConfig struct {
	// MaxKeys bounds the maximum number of distinct keys tracked in memory (defaults to 4096).
	MaxKeys int
	// IdleTTL is the duration after which an unconstrained key is preferred for eviction (defaults to 10m).
	IdleTTL time.Duration
	// OverflowPolicy governs behavior when MaxKeys is reached and all tracked keys are
	// actively constrained (defaults to OverflowSharedPolicy).
	OverflowPolicy KeyOverflowPolicy
	// Template is the RateLimiterConfig applied to each key.
	Template RateLimiterConfig
}

const keyedLimiterShardCount = 32

type keyedLimiterEntry struct {
	limiter          *RateLimiter
	lastUsedUnixNano atomic.Int64
}

type keyedLimiterStripe struct {
	mu      sync.RWMutex
	entries map[string]*keyedLimiterEntry
	maxKeys int
}

func hashLimiterKey(key string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return h
}

// KeyedRateLimiterSnapshot captures operational statistics for a KeyedRateLimiter.
type KeyedRateLimiterSnapshot struct {
	MaxKeys         int                 `json:"max_keys"`
	ActiveKeys      int                 `json:"active_keys"`
	EvictionsTotal  uint64              `json:"evictions_total"`
	OverflowTotal   uint64              `json:"overflow_total"`
	OverflowLimiter RateLimiterSnapshot `json:"overflow_limiter"`
}

// KeyedRateLimiter enforces per-key token-bucket rate limits within bounded memory.
//
// Active Protection Preservation Guarantee:
//   - Only unconstrained keys (ActiveWaiters == 0 AND AvailableTokens == Burst)
//     are eligible for eviction when MaxKeys is reached.
//   - A key that has depleted tokens or active waiters is NEVER evicted by a flood
//     of new keys, preventing an attacker from resetting their rate limit bucket by
//     cycling through MaxKeys keys.
//   - When all MaxKeys slots are actively constrained, unknown keys are either
//     routed through the shared overflow limiter (OverflowSharedPolicy) or rejected
//     with ErrKeyRegistrySaturated (OverflowReject).
type KeyedRateLimiter struct {
	cfg             KeyedRateLimiterConfig
	closed          atomic.Bool
	stripes         [keyedLimiterShardCount]keyedLimiterStripe
	overflowLimiter *RateLimiter
	evictionsTotal  atomic.Uint64
	overflowTotal   atomic.Uint64
}

// NewKeyedRateLimiter validates cfg and constructs a bounded KeyedRateLimiter.
func NewKeyedRateLimiter(cfg KeyedRateLimiterConfig) (*KeyedRateLimiter, error) {
	if cfg.MaxKeys == 0 {
		cfg.MaxKeys = 4096
	}
	if cfg.MaxKeys < 1 {
		return nil, fmt.Errorf("%w: KeyedRateLimiterConfig.MaxKeys must be >= 1, got %d", ErrInvalidConfig, cfg.MaxKeys)
	}
	if cfg.IdleTTL == 0 {
		cfg.IdleTTL = 10 * time.Minute
	}
	if cfg.IdleTTL < 0 {
		return nil, fmt.Errorf("%w: KeyedRateLimiterConfig.IdleTTL must be >= 0", ErrInvalidConfig)
	}
	switch cfg.OverflowPolicy {
	case "":
		cfg.OverflowPolicy = OverflowSharedPolicy
	case OverflowSharedPolicy, OverflowReject:
	default:
		return nil, fmt.Errorf("%w: unknown KeyOverflowPolicy %q", ErrInvalidConfig, cfg.OverflowPolicy)
	}
	if err := cfg.Template.Validate(); err != nil {
		return nil, err
	}
	ovCfg := cfg.Template
	ovCfg.Name = cfg.Template.Name + ":__overflow__"
	ovLim, err := NewRateLimiter(ovCfg)
	if err != nil {
		return nil, err
	}
	kl := &KeyedRateLimiter{
		cfg:             cfg,
		overflowLimiter: ovLim,
	}
	// Distribute exact MaxKeys budget across stripes so total active keys never exceeds cfg.MaxKeys.
	baseCap := cfg.MaxKeys / keyedLimiterShardCount
	rem := cfg.MaxKeys % keyedLimiterShardCount
	for i := 0; i < keyedLimiterShardCount; i++ {
		c := baseCap
		if i < rem {
			c++
		}
		kl.stripes[i].maxKeys = c
		if c > 0 {
			kl.stripes[i].entries = make(map[string]*keyedLimiterEntry, min(c, 64))
		}
	}
	return kl, nil
}

func (kl *KeyedRateLimiter) selectStripe(key string) *keyedLimiterStripe {
	idx := hashLimiterKey(key) % keyedLimiterShardCount
	if kl.stripes[idx].maxKeys > 0 {
		return &kl.stripes[idx]
	}
	// When MaxKeys < 32, route deterministically across the populated prefix stripes [0..MaxKeys).
	return &kl.stripes[hashLimiterKey(key)%uint32(kl.cfg.MaxKeys)]
}

func (kl *KeyedRateLimiter) getOrCreate(key string) (*RateLimiter, error) {
	if kl.closed.Load() {
		return nil, ErrClosed
	}
	now := kl.cfg.Template.Clock.Now()
	nowNano := now.UnixNano()
	st := kl.selectStripe(key)

	st.mu.RLock()
	ent, ok := st.entries[key]
	st.mu.RUnlock()
	if ok {
		ent.lastUsedUnixNano.Store(nowNano)
		return ent.limiter, nil
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	if kl.closed.Load() {
		return nil, ErrClosed
	}
	if ent, ok = st.entries[key]; ok {
		ent.lastUsedUnixNano.Store(nowNano)
		return ent.limiter, nil
	}

	if len(st.entries) >= st.maxKeys {
		var victimKey string
		var victimNano int64
		idleTTLNs := int64(kl.cfg.IdleTTL)
		for k, e := range st.entries {
			if !e.limiter.isUnconstrained(now) {
				continue
			}
			lu := e.lastUsedUnixNano.Load()
			if idleTTLNs > 0 && nowNano-lu >= idleTTLNs {
				victimKey = k
				break
			}
			if victimKey == "" || lu < victimNano {
				victimKey = k
				victimNano = lu
			}
		}
		if victimKey != "" {
			delete(st.entries, victimKey)
			kl.evictionsTotal.Add(1)
		} else {
			kl.overflowTotal.Add(1)
			if kl.cfg.OverflowPolicy == OverflowReject {
				return nil, ErrKeyRegistrySaturated
			}
			return kl.overflowLimiter, nil
		}
	}

	lCfg := kl.cfg.Template
	if lCfg.Name != "" {
		lCfg.Name = kl.cfg.Template.Name + ":" + key
	}
	lim, err := NewRateLimiter(lCfg)
	if err != nil {
		return nil, err
	}
	newEnt := &keyedLimiterEntry{limiter: lim}
	newEnt.lastUsedUnixNano.Store(nowNano)
	st.entries[key] = newEnt
	return lim, nil
}

// Allow reports whether 1 token is immediately available for key.
func (kl *KeyedRateLimiter) Allow(key string) bool {
	lim, err := kl.getOrCreate(key)
	if err != nil {
		return false
	}
	return lim.Allow()
}

// Wait acquires 1 token for key, waiting up to min(MaxWaitDuration, ctx.Deadline).
func (kl *KeyedRateLimiter) Wait(ctx context.Context, key string) error {
	lim, err := kl.getOrCreate(key)
	if err != nil {
		return err
	}
	return lim.Wait(ctx)
}

// WaitN acquires n tokens for key.
func (kl *KeyedRateLimiter) WaitN(ctx context.Context, key string, n int) error {
	lim, err := kl.getOrCreate(key)
	if err != nil {
		return err
	}
	return lim.WaitN(ctx, n)
}

// Snapshot returns point-in-time registry statistics for the KeyedRateLimiter.
func (kl *KeyedRateLimiter) Snapshot() KeyedRateLimiterSnapshot {
	active := 0
	for i := 0; i < keyedLimiterShardCount; i++ {
		if kl.stripes[i].maxKeys == 0 {
			continue
		}
		kl.stripes[i].mu.RLock()
		active += len(kl.stripes[i].entries)
		kl.stripes[i].mu.RUnlock()
	}
	return KeyedRateLimiterSnapshot{
		MaxKeys:         kl.cfg.MaxKeys,
		ActiveKeys:      active,
		EvictionsTotal:  kl.evictionsTotal.Load(),
		OverflowTotal:   kl.overflowTotal.Load(),
		OverflowLimiter: kl.overflowLimiter.Snapshot(),
	}
}
