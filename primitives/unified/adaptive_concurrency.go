package unified

import (
	"bufio"
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AdaptiveAlgorithm selects the RTT-driven concurrency control law used by AdaptiveConcurrencyLimiter.
type AdaptiveAlgorithm string

const (
	// AlgorithmVegas adjusts concurrency limits using TCP Vegas queue-depth estimation
	// derived from sample RTT relative to calibrated minimum (no-load) RTT.
	AlgorithmVegas AdaptiveAlgorithm = "vegas"

	// AlgorithmGradient2 adjusts concurrency limits using dual fast/slow EWMA RTT gradients,
	// tracking gradual baseline latency shifts while shedding rapidly on sudden congestion spikes.
	AlgorithmGradient2 AdaptiveAlgorithm = "gradient2"
)

const (
	defaultAdaptiveInitialLimit    = 32
	defaultAdaptiveMinLimit        = 4
	defaultAdaptiveMaxLimit        = 512
	defaultAdaptiveQueueTimeout    = 50 * time.Millisecond
	defaultAdaptiveSmoothing       = 0.2
	defaultAdaptiveVegasAlpha      = 3
	defaultAdaptiveVegasBeta       = 6
	defaultAdaptiveRTTResetSamples = uint64(250)
	overloadBackoffFactor          = 0.85
)

// AdaptiveConcurrencyConfig configures an RTT-driven AdaptiveConcurrencyLimiter.
type AdaptiveConcurrencyConfig struct {
	// Algorithm selects AlgorithmVegas (default) or AlgorithmGradient2.
	Algorithm AdaptiveAlgorithm `json:"algorithm"`

	// InitialLimit is the starting concurrency limit (default 32, clamped to [MinLimit, MaxLimit]).
	InitialLimit int `json:"initial_limit"`

	// MinLimit is the lower concurrency bound (default 4).
	MinLimit int `json:"min_limit"`

	// MaxLimit is the upper concurrency bound (default 512).
	MaxLimit int `json:"max_limit"`

	// MaxWaitQueue controls burst queuing when InFlight >= CurrentLimit:
	//   - 0 (default): fail-fast immediate load shedding with ErrAdaptiveConcurrencyOverloaded.
	//   - > 0: bounded FIFO wait queue up to MaxWaitQueue callers bounded by QueueTimeout.
	MaxWaitQueue int `json:"max_wait_queue"`

	// QueueTimeout bounds how long a caller waits in MaxWaitQueue before failing with
	// ErrAdaptiveConcurrencyOverloaded (default 50ms when MaxWaitQueue > 0).
	QueueTimeout time.Duration `json:"queue_timeout"`

	// Smoothing is the EWMA smoothing factor in (0, 1] (default 0.2).
	Smoothing float64 `json:"smoothing"`

	// VegasAlpha is the lower estimated queue threshold below which AlgorithmVegas increments
	// CurrentLimit when utilization is >= 50% (default 3).
	VegasAlpha int `json:"vegas_alpha"`

	// VegasBeta is the upper estimated queue threshold above which AlgorithmVegas decrements
	// CurrentLimit (default 6).
	VegasBeta int `json:"vegas_beta"`

	// RTTResetSamples is the periodic sample window used to recalibrate Vegas minRTT so
	// baseline drift or an early unrepresentative fast sample cannot permanently pin minRTT (default 250).
	RTTResetSamples uint64 `json:"rtt_reset_samples"`
}

// DefaultAdaptiveConcurrencyConfig returns a validated default AdaptiveConcurrencyConfig.
func DefaultAdaptiveConcurrencyConfig() AdaptiveConcurrencyConfig {
	return AdaptiveConcurrencyConfig{
		Algorithm:       AlgorithmVegas,
		InitialLimit:    defaultAdaptiveInitialLimit,
		MinLimit:        defaultAdaptiveMinLimit,
		MaxLimit:        defaultAdaptiveMaxLimit,
		MaxWaitQueue:    0,
		QueueTimeout:    0,
		Smoothing:       defaultAdaptiveSmoothing,
		VegasAlpha:      defaultAdaptiveVegasAlpha,
		VegasBeta:       defaultAdaptiveVegasBeta,
		RTTResetSamples: defaultAdaptiveRTTResetSamples,
	}
}

func normalizeAdaptiveConcurrencyConfig(cfg AdaptiveConcurrencyConfig) AdaptiveConcurrencyConfig {
	switch AdaptiveAlgorithm(strings.ToLower(strings.TrimSpace(string(cfg.Algorithm)))) {
	case AlgorithmGradient2:
		cfg.Algorithm = AlgorithmGradient2
	default:
		cfg.Algorithm = AlgorithmVegas
	}
	if cfg.MinLimit <= 0 {
		cfg.MinLimit = defaultAdaptiveMinLimit
	}
	if cfg.MaxLimit <= 0 {
		cfg.MaxLimit = defaultAdaptiveMaxLimit
	}
	if cfg.MaxLimit < cfg.MinLimit {
		cfg.MaxLimit = cfg.MinLimit
	}
	if cfg.InitialLimit <= 0 {
		cfg.InitialLimit = defaultAdaptiveInitialLimit
	}
	if cfg.InitialLimit < cfg.MinLimit {
		cfg.InitialLimit = cfg.MinLimit
	}
	if cfg.InitialLimit > cfg.MaxLimit {
		cfg.InitialLimit = cfg.MaxLimit
	}
	if cfg.MaxWaitQueue < 0 {
		cfg.MaxWaitQueue = 0
	}
	if cfg.MaxWaitQueue > 0 && cfg.QueueTimeout <= 0 {
		cfg.QueueTimeout = defaultAdaptiveQueueTimeout
	}
	if cfg.Smoothing <= 0 || math.IsNaN(cfg.Smoothing) {
		cfg.Smoothing = defaultAdaptiveSmoothing
	} else if cfg.Smoothing > 1.0 {
		cfg.Smoothing = 1.0
	}
	if cfg.VegasAlpha <= 0 {
		cfg.VegasAlpha = defaultAdaptiveVegasAlpha
	}
	if cfg.VegasBeta <= 0 {
		cfg.VegasBeta = defaultAdaptiveVegasBeta
	}
	if cfg.VegasBeta < cfg.VegasAlpha {
		cfg.VegasBeta = cfg.VegasAlpha * 2
	}
	if cfg.RTTResetSamples == 0 {
		cfg.RTTResetSamples = defaultAdaptiveRTTResetSamples
	}
	return cfg
}

// AdaptiveConcurrencySnapshot reports a lock-free point-in-time view of an AdaptiveConcurrencyLimiter.
type AdaptiveConcurrencySnapshot struct {
	Algorithm             AdaptiveAlgorithm `json:"algorithm"`
	CurrentLimit          int               `json:"current_limit"`
	MinLimit              int               `json:"min_limit"`
	MaxLimit              int               `json:"max_limit"`
	InFlight              int64             `json:"in_flight"`
	Queued                int64             `json:"queued"`
	MinRTTNanos           int64             `json:"min_rtt_nanos"`
	ShortRTTNanos         int64             `json:"short_rtt_nanos"`
	LongRTTNanos          int64             `json:"long_rtt_nanos"`
	Gradient              float64           `json:"gradient"`
	Admitted              uint64            `json:"admitted"`
	Rejected              uint64            `json:"rejected"`
	DroppedOverloadEvents uint64            `json:"dropped_overload_events"`
}

type adaptiveWaiter struct {
	ch      chan struct{}
	granted bool
}

var adaptiveTimerPool = sync.Pool{
	New: func() any {
		t := time.NewTimer(time.Hour)
		t.Stop()
		return t
	},
}

func acquireAdaptiveTimer(d time.Duration) *time.Timer {
	t := adaptiveTimerPool.Get().(*time.Timer)
	t.Reset(d)
	return t
}

func releaseAdaptiveTimer(t *time.Timer) {
	if t == nil {
		return
	}
	t.Stop()
	adaptiveTimerPool.Put(t)
}

type adaptiveReleaseLease struct {
	limiter *AdaptiveConcurrencyLimiter
	done    atomic.Bool
}

// AdaptiveConcurrencyLimiter dynamically adjusts in-flight concurrency limits from observed
// request RTTs and overload signals using either TCP Vegas or Gradient2 control laws.
//
// Construction spawns zero background goroutines; all admission checks and RTT updates execute
// inline with lock-free fast paths.
type AdaptiveConcurrencyLimiter struct {
	// 64-bit atomics placed first for 32-bit architecture alignment.
	inFlight              atomic.Int64
	queued                atomic.Int64
	currentLimit          atomic.Int64
	minRTTAtomic          atomic.Int64
	shortRTTAtomic        atomic.Int64
	longRTTAtomic         atomic.Int64
	gradientBitsAtomic    atomic.Uint64
	admitted              atomic.Uint64
	rejected              atomic.Uint64
	droppedOverloadEvents atomic.Uint64

	cfg AdaptiveConcurrencyConfig

	sampleMu       sync.Mutex
	sampleCount    uint64
	minRTT         float64
	shortRTT       float64
	longRTT        float64
	estimatedLimit float64

	waitMu  sync.Mutex
	waiters []*adaptiveWaiter
}

// NewAdaptiveConcurrencyLimiter constructs an AdaptiveConcurrencyLimiter without starting any goroutines.
func NewAdaptiveConcurrencyLimiter(cfg AdaptiveConcurrencyConfig) *AdaptiveConcurrencyLimiter {
	norm := normalizeAdaptiveConcurrencyConfig(cfg)
	l := &AdaptiveConcurrencyLimiter{
		cfg:            norm,
		estimatedLimit: float64(norm.InitialLimit),
	}
	l.currentLimit.Store(int64(norm.InitialLimit))
	l.gradientBitsAtomic.Store(math.Float64bits(1.0))
	return l
}

// Config returns the normalized configuration of the limiter.
func (l *AdaptiveConcurrencyLimiter) Config() AdaptiveConcurrencyConfig {
	if l == nil {
		return DefaultAdaptiveConcurrencyConfig()
	}
	return l.cfg
}

// Snapshot returns a lock-free point-in-time snapshot of limiter state, RTT estimators, and counters.
func (l *AdaptiveConcurrencyLimiter) Snapshot() AdaptiveConcurrencySnapshot {
	if l == nil {
		return AdaptiveConcurrencySnapshot{}
	}
	return AdaptiveConcurrencySnapshot{
		Algorithm:             l.cfg.Algorithm,
		CurrentLimit:          int(l.currentLimit.Load()),
		MinLimit:              l.cfg.MinLimit,
		MaxLimit:              l.cfg.MaxLimit,
		InFlight:              l.inFlight.Load(),
		Queued:                l.queued.Load(),
		MinRTTNanos:           l.minRTTAtomic.Load(),
		ShortRTTNanos:         l.shortRTTAtomic.Load(),
		LongRTTNanos:          l.longRTTAtomic.Load(),
		Gradient:              math.Float64frombits(l.gradientBitsAtomic.Load()),
		Admitted:              l.admitted.Load(),
		Rejected:              l.rejected.Load(),
		DroppedOverloadEvents: l.droppedOverloadEvents.Load(),
	}
}

func (l *AdaptiveConcurrencyLimiter) tryAcquireSlotFast() bool {
	for {
		cur := l.inFlight.Load()
		lim := l.currentLimit.Load()
		if cur >= lim {
			return false
		}
		if l.inFlight.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (l *AdaptiveConcurrencyLimiter) newReleaseFunc() func(rtt time.Duration, overloadedOrErr bool) {
	lease := &adaptiveReleaseLease{limiter: l}
	return func(rtt time.Duration, overloadedOrErr bool) {
		if !lease.done.CompareAndSwap(false, true) {
			return
		}
		lease.limiter.completeLease(rtt, overloadedOrErr)
	}
}

func (l *AdaptiveConcurrencyLimiter) releaseSlotOnly() {
	l.inFlight.Add(-1)
	l.wakeWaiters()
}

func (l *AdaptiveConcurrencyLimiter) completeLease(rtt time.Duration, overloadedOrErr bool) {
	observedInFlight := l.inFlight.Load()
	l.inFlight.Add(-1)
	if rtt > 0 || overloadedOrErr {
		l.observeSample(rtt, overloadedOrErr, observedInFlight)
	}
	l.wakeWaiters()
}

func (l *AdaptiveConcurrencyLimiter) wakeWaiters() {
	if l.queued.Load() <= 0 {
		return
	}
	l.waitMu.Lock()
	l.wakeWaitersLocked()
	l.waitMu.Unlock()
}

func (l *AdaptiveConcurrencyLimiter) wakeWaitersLocked() {
	for len(l.waiters) > 0 {
		if !l.tryAcquireSlotFast() {
			return
		}
		w := l.waiters[0]
		l.waiters[0] = nil
		l.waiters = l.waiters[1:]
		w.granted = true
		l.queued.Add(-1)
		w.ch <- struct{}{}
	}
}

func (l *AdaptiveConcurrencyLimiter) removeWaiterLocked(target *adaptiveWaiter) bool {
	for i, w := range l.waiters {
		if w == target {
			copy(l.waiters[i:], l.waiters[i+1:])
			l.waiters[len(l.waiters)-1] = nil
			l.waiters = l.waiters[:len(l.waiters)-1]
			l.queued.Add(-1)
			return true
		}
	}
	return false
}

// Acquire attempts to acquire a concurrency slot from l, returning an idempotent release callback.
// When InFlight >= CurrentLimit and MaxWaitQueue == 0 (or MaxWaitQueue is full / QueueTimeout expires),
// Acquire returns ErrAdaptiveConcurrencyOverloaded.
func (l *AdaptiveConcurrencyLimiter) Acquire(ctx context.Context) (release func(rtt time.Duration, overloadedOrErr bool), err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if l == nil {
		return func(time.Duration, bool) {}, nil
	}

	// Lock-free fast path when no callers are queued ahead of us.
	if l.queued.Load() == 0 && l.tryAcquireSlotFast() {
		l.admitted.Add(1)
		return l.newReleaseFunc(), nil
	}

	if l.cfg.MaxWaitQueue <= 0 {
		l.rejected.Add(1)
		return nil, ErrAdaptiveConcurrencyOverloaded
	}

	l.waitMu.Lock()
	if len(l.waiters) == 0 && l.tryAcquireSlotFast() {
		l.waitMu.Unlock()
		l.admitted.Add(1)
		return l.newReleaseFunc(), nil
	}
	if len(l.waiters) >= l.cfg.MaxWaitQueue {
		l.waitMu.Unlock()
		l.rejected.Add(1)
		return nil, ErrAdaptiveConcurrencyOverloaded
	}

	w := &adaptiveWaiter{
		ch: make(chan struct{}, 1),
	}
	l.waiters = append(l.waiters, w)
	l.queued.Add(1)
	// Re-check after incrementing queued so a concurrent release between tryAcquireSlotFast
	// and queued.Add(1) can never strand this waiter.
	l.wakeWaitersLocked()
	l.waitMu.Unlock()

	timer := acquireAdaptiveTimer(l.cfg.QueueTimeout)
	select {
	case <-w.ch:
		releaseAdaptiveTimer(timer)
		if err := ctx.Err(); err != nil {
			l.releaseSlotOnly()
			return nil, err
		}
		l.admitted.Add(1)
		return l.newReleaseFunc(), nil

	case <-ctx.Done():
		releaseAdaptiveTimer(timer)
		l.waitMu.Lock()
		granted := w.granted
		if !granted {
			l.removeWaiterLocked(w)
		}
		l.waitMu.Unlock()
		if granted {
			<-w.ch
			l.releaseSlotOnly()
		}
		return nil, ctx.Err()

	case <-timer.C:
		releaseAdaptiveTimer(timer)
		l.waitMu.Lock()
		granted := w.granted
		if !granted {
			l.removeWaiterLocked(w)
		}
		l.waitMu.Unlock()
		if granted {
			<-w.ch
			l.releaseSlotOnly()
		}
		l.rejected.Add(1)
		return nil, ErrAdaptiveConcurrencyOverloaded
	}
}

// RecordSample feeds an RTT or overload observation directly into the limiter's control loop,
// enabling deterministic unit tests, replay simulations, and external telemetry integration.
func (l *AdaptiveConcurrencyLimiter) RecordSample(rtt time.Duration, overloadedOrErr bool) {
	if l == nil {
		return
	}
	if rtt <= 0 && !overloadedOrErr {
		return
	}
	observedInFlight := l.inFlight.Load()
	if observedInFlight <= 0 {
		// In standalone simulation mode (no active Acquire leases), treat utilization as saturated
		// so control-law growth and contraction respond deterministically to synthetic RTT streams.
		observedInFlight = l.currentLimit.Load()
	}
	l.observeSample(rtt, overloadedOrErr, observedInFlight)
	l.wakeWaiters()
}

func clampFloat64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (l *AdaptiveConcurrencyLimiter) observeSample(rtt time.Duration, overloadedOrErr bool, observedInFlight int64) {
	l.sampleMu.Lock()
	defer l.sampleMu.Unlock()

	curLimit := int(l.currentLimit.Load())
	if overloadedOrErr {
		l.droppedOverloadEvents.Add(1)
		backedOff := int(float64(curLimit) * overloadBackoffFactor)
		if backedOff < l.cfg.MinLimit {
			backedOff = l.cfg.MinLimit
		}
		if backedOff > l.cfg.MaxLimit {
			backedOff = l.cfg.MaxLimit
		}
		l.estimatedLimit = float64(backedOff)
		l.currentLimit.Store(int64(backedOff))
		l.gradientBitsAtomic.Store(math.Float64bits(overloadBackoffFactor))
		return
	}

	if rtt <= 0 {
		return
	}
	sampleNanos := float64(rtt.Nanoseconds())
	if sampleNanos < 1 {
		sampleNanos = 1
	}

	l.sampleCount++
	shortAlpha := l.cfg.Smoothing
	longAlpha := l.cfg.Smoothing * 0.25
	if longAlpha < 0.01 {
		longAlpha = 0.01
	}
	if longAlpha > 0.25 {
		longAlpha = 0.25
	}

	if l.shortRTT <= 0 {
		l.shortRTT = sampleNanos
		l.longRTT = sampleNanos
		l.minRTT = sampleNanos
	} else {
		l.shortRTT = (1.0-shortAlpha)*l.shortRTT + shortAlpha*sampleNanos
		l.longRTT = (1.0-longAlpha)*l.longRTT + longAlpha*sampleNanos
		if sampleNanos < l.minRTT || l.minRTT <= 0 {
			l.minRTT = sampleNanos
		}
	}

	switch l.cfg.Algorithm {
	case AlgorithmGradient2:
		// Maintain minRTT with periodic recalibration for observability parity.
		if l.sampleCount%l.cfg.RTTResetSamples == 0 {
			candidate := math.Min(sampleNanos, l.shortRTT)
			if candidate > l.minRTT {
				l.minRTT = 0.5*l.minRTT + 0.5*candidate
			}
		}

		rawRatio := l.longRTT / l.shortRTT
		gradient := clampFloat64(rawRatio, 0.5, 1.0)
		utilized := observedInFlight*2 >= int64(curLimit)
		queueAllowance := 0.0
		if gradient > 0.5 && (utilized || gradient < 0.95) {
			queueAllowance = math.Sqrt(l.estimatedLimit)
		}
		rawNewLimit := l.estimatedLimit*gradient + queueAllowance
		// Use configured EWMA smoothing during normal/gradual shifts so longRTT tracks steady
		// baseline drift without collapsing CurrentLimit, accelerating shedding on severe (>3x) spikes.
		limitBlend := l.cfg.Smoothing
		if rawRatio < 0.35 {
			limitBlend = clampFloat64(l.cfg.Smoothing*2.5, 0.5, 0.8)
		}
		nextEst := (1.0-limitBlend)*l.estimatedLimit + limitBlend*rawNewLimit
		nextEst = clampFloat64(nextEst, float64(l.cfg.MinLimit), float64(l.cfg.MaxLimit))
		l.estimatedLimit = nextEst
		nextInt := clampInt(int(math.Round(nextEst)), l.cfg.MinLimit, l.cfg.MaxLimit)

		l.currentLimit.Store(int64(nextInt))
		l.minRTTAtomic.Store(int64(l.minRTT))
		l.shortRTTAtomic.Store(int64(l.shortRTT))
		l.longRTTAtomic.Store(int64(l.longRTT))
		l.gradientBitsAtomic.Store(math.Float64bits(gradient))

	default: // AlgorithmVegas
		// Slow upward decay when concurrency is at/below MinLimit (near-zero self-queuing)
		// plus periodic recalibration every RTTResetSamples so minRTT never stays pinned
		// to an unrepresentative early fluke.
		if observedInFlight > 0 && observedInFlight <= int64(l.cfg.MinLimit) && sampleNanos > l.minRTT {
			l.minRTT += (sampleNanos - l.minRTT) * 0.10
		}
		if l.sampleCount%l.cfg.RTTResetSamples == 0 && sampleNanos > l.minRTT {
			candidate := math.Min(sampleNanos, l.shortRTT)
			if curLimit <= l.cfg.MinLimit || curLimit <= l.cfg.VegasBeta || observedInFlight <= int64(l.cfg.MinLimit) {
				l.minRTT = candidate
			} else if candidate > l.minRTT {
				l.minRTT = 0.5*l.minRTT + 0.5*candidate
			}
		}
		if sampleNanos < l.minRTT {
			l.minRTT = sampleNanos
		}

		queueSize := float64(curLimit) * (1.0 - l.minRTT/sampleNanos)
		nextInt := curLimit
		if queueSize < float64(l.cfg.VegasAlpha) && observedInFlight*2 >= int64(curLimit) {
			nextInt = curLimit + 1
		} else if queueSize > float64(l.cfg.VegasBeta) {
			nextInt = curLimit - 1
		}
		nextInt = clampInt(nextInt, l.cfg.MinLimit, l.cfg.MaxLimit)
		l.estimatedLimit = float64(nextInt)

		gradient := clampFloat64(l.minRTT/sampleNanos, 0.5, 1.0)
		l.currentLimit.Store(int64(nextInt))
		l.minRTTAtomic.Store(int64(l.minRTT))
		l.shortRTTAtomic.Store(int64(l.shortRTT))
		l.longRTTAtomic.Store(int64(l.longRTT))
		l.gradientBitsAtomic.Store(math.Float64bits(gradient))
	}
}

type adaptiveStatusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *adaptiveStatusRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status = code
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *adaptiveStatusRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	return r.ResponseWriter.Write(p)
}

func (r *adaptiveStatusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *adaptiveStatusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := r.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("unified: underlying http.ResponseWriter does not support Hijack")
}

func (r *adaptiveStatusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// WrapHTTP wraps next with RTT-driven adaptive admission control:
//   - Returns 429 Too Many Requests (with Retry-After: 1) when Acquire sheds with ErrAdaptiveConcurrencyOverloaded.
//   - Measures handler wall-clock duration via time.Since(start).
//   - Ignores fast client 4xx responses (400..499 except 429) from updating minRTT/RTT estimators while still releasing the slot.
//   - Treats status >= 500 or status == 429 (or handler panic) as overloadedOrErr = true.
func (l *AdaptiveConcurrencyLimiter) WrapHTTP(next http.Handler) http.Handler {
	if next == nil {
		next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	}
	if l == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release, err := l.Acquire(r.Context())
		if err != nil {
			if errors.Is(err, ErrAdaptiveConcurrencyOverloaded) {
				w.Header().Set("Retry-After", "1")
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"adaptive_concurrency_overloaded"}`))
				return
			}
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}

		rec := &adaptiveStatusRecorder{
			ResponseWriter: w,
			status:         http.StatusOK,
		}
		start := time.Now()
		panicked := true
		defer func() {
			if panicked {
				elapsed := time.Since(start)
				if elapsed <= 0 {
					elapsed = time.Nanosecond
				}
				release(elapsed, true)
			}
		}()

		next.ServeHTTP(rec, r)
		panicked = false

		elapsed := time.Since(start)
		if elapsed <= 0 {
			elapsed = time.Nanosecond
		}

		status := rec.status
		switch {
		case status >= 400 && status < 500 && status != http.StatusTooManyRequests:
			// Client 4xx (except 429) fast-rejects must NOT skew minRTT downward; release slot only.
			release(0, false)
		case status >= 500 || status == http.StatusTooManyRequests:
			release(elapsed, true)
		default:
			release(elapsed, false)
		}
	})
}
