package resilience

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. Deliberate Policy Composition (Pipeline)
// ============================================================================

// PipelineOrder defines the nesting order of policies in a composed Pipeline.
type PipelineOrder string

const (
	// OrderStandard is the default, recommended outer-to-inner composition order:
	//   1. TotalBudget (overall context deadline across all attempts, waits, and sleeps)
	//   2. Retryer (manages attempt loop, retry budget, replay authorization, and backoff sleeps)
	//   3. CircuitBreaker (per-attempt fast-fail check and per-attempt downstream health accounting)
	//   4. RateLimiter (per-attempt rate token acquisition; retries consume rate capacity)
	//   5. Bulkhead (per-attempt concurrency slot acquired right before execution and
	//      released immediately when the attempt finishes — NEVER held during backoff sleeps)
	//   6. AttemptTimeout (per-attempt execution deadline)
	//   7. Protected Operation
	OrderStandard PipelineOrder = "standard"

	// OrderOuterIsolation is an explicit alternative composition order:
	//   1. TotalBudget
	//   2. Bulkhead (outermost concurrency slot held across the entire retry sequence)
	//   3. RateLimiter (acquired once for the logical call)
	//   4. Retryer
	//   5. CircuitBreaker (per-attempt fast-fail and health accounting)
	//   6. AttemptTimeout
	//   7. Protected Operation
	OrderOuterIsolation PipelineOrder = "outer_isolation"
)

// PipelineConfig configures a composed resilience Pipeline.
type PipelineConfig struct {
	Name             string
	Order            PipelineOrder
	TotalBudget      time.Duration
	AttemptTimeout   time.Duration
	Retryer          *Retryer
	AdaptiveThrottle *AdaptiveThrottle
	CircuitBreaker   *CircuitBreaker
	RateLimiter      *RateLimiter
	Bulkhead         *Bulkhead
	AIMDBulkhead     *AIMDBulkhead
	Clock            Clock
}

// Validate checks PipelineConfig and returns an error wrapping ErrInvalidConfig if invalid.
func (cfg *PipelineConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil PipelineConfig", ErrInvalidConfig)
	}
	if cfg.TotalBudget < 0 {
		return fmt.Errorf("%w: PipelineConfig.TotalBudget must be >= 0, got %v", ErrInvalidConfig, cfg.TotalBudget)
	}
	if cfg.AttemptTimeout < 0 {
		return fmt.Errorf("%w: PipelineConfig.AttemptTimeout must be >= 0, got %v", ErrInvalidConfig, cfg.AttemptTimeout)
	}
	if cfg.TotalBudget > 0 && cfg.AttemptTimeout > cfg.TotalBudget {
		return fmt.Errorf("%w: PipelineConfig.AttemptTimeout (%v) cannot exceed TotalBudget (%v)",
			ErrInvalidConfig, cfg.AttemptTimeout, cfg.TotalBudget)
	}
	switch cfg.Order {
	case "":
		cfg.Order = OrderStandard
	case OrderStandard, OrderOuterIsolation:
	default:
		return fmt.Errorf("%w: unknown PipelineOrder %q", ErrInvalidConfig, cfg.Order)
	}
	if cfg.Clock == nil {
		if cfg.Retryer != nil && cfg.Retryer.cfg.Clock != nil {
			cfg.Clock = cfg.Retryer.cfg.Clock
		} else if cfg.AdaptiveThrottle != nil && cfg.AdaptiveThrottle.cfg.Clock != nil {
			cfg.Clock = cfg.AdaptiveThrottle.cfg.Clock
		} else if cfg.CircuitBreaker != nil && cfg.CircuitBreaker.cfg.Clock != nil {
			cfg.Clock = cfg.CircuitBreaker.cfg.Clock
		} else if cfg.RateLimiter != nil && cfg.RateLimiter.cfg.Clock != nil {
			cfg.Clock = cfg.RateLimiter.cfg.Clock
		} else if cfg.Bulkhead != nil && cfg.Bulkhead.cfg.Clock != nil {
			cfg.Clock = cfg.Bulkhead.cfg.Clock
		} else if cfg.AIMDBulkhead != nil && cfg.AIMDBulkhead.cfg.Clock != nil {
			cfg.Clock = cfg.AIMDBulkhead.cfg.Clock
		} else {
			cfg.Clock = SystemClock()
		}
	}
	if cfg.Name == "" {
		cfg.Name = "resilience-pipeline"
	}
	return nil
}

// PipelineSnapshot captures the snapshots of all policies composed in a Pipeline.
type PipelineSnapshot struct {
	Name             string                    `json:"name"`
	Order            PipelineOrder             `json:"order"`
	Retry            *RetrySnapshot            `json:"retry,omitempty"`
	AdaptiveThrottle *AdaptiveThrottleSnapshot `json:"adaptive_throttle,omitempty"`
	CircuitBreaker   *BreakerSnapshot          `json:"circuit_breaker,omitempty"`
	RateLimiter      *RateLimiterSnapshot      `json:"rate_limiter,omitempty"`
	Bulkhead         *BulkheadSnapshot         `json:"bulkhead,omitempty"`
	AIMDBulkhead     *AIMDBulkheadSnapshot     `json:"aimd_bulkhead,omitempty"`
}

// Pipeline coordinates multiple resilience policies in an explicit, deterministic order.
type Pipeline struct {
	cfg    PipelineConfig
	closed atomic.Bool
}

// NewPipeline validates cfg and constructs a composed Pipeline.
func NewPipeline(cfg PipelineConfig) (*Pipeline, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Pipeline{cfg: cfg}, nil
}

// Name returns the pipeline's configured name.
func (p *Pipeline) Name() string {
	return p.cfg.Name
}

// Order returns the pipeline's configured policy execution order.
func (p *Pipeline) Order() PipelineOrder {
	return p.cfg.Order
}

// Execute runs fn through the composed Pipeline.
func (p *Pipeline) Execute(ctx context.Context, fn func(ctx context.Context) error, opts ...CallOption) error {
	_, err := ExecutePipelineValue(p, ctx, func(execCtx context.Context) (struct{}, error) {
		return struct{}{}, fn(execCtx)
	}, opts...)
	return err
}

// ExecutePipelineValue runs a typed callback fn through the composed Pipeline.
func ExecutePipelineValue[T any](p *Pipeline, ctx context.Context, fn func(ctx context.Context) (T, error), opts ...CallOption) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	if p.closed.Load() {
		return zero, ErrClosed
	}

	// Merge pipeline-level TotalBudget and AttemptTimeout as default CallOptions if not overridden.
	mergedOpts := make([]CallOption, 0, len(opts)+3)
	mergedOpts = append(mergedOpts, WithOperationName(p.cfg.Name))
	if p.cfg.TotalBudget > 0 {
		mergedOpts = append(mergedOpts, WithTotalBudget(p.cfg.TotalBudget))
	}
	if p.cfg.AttemptTimeout > 0 {
		mergedOpts = append(mergedOpts, WithAttemptTimeout(p.cfg.AttemptTimeout))
	}
	mergedOpts = append(mergedOpts, opts...)

	if p.cfg.Order == OrderOuterIsolation {
		return executePipelineOuterIsolation(p, ctx, fn, mergedOpts)
	}
	return executePipelineStandard(p, ctx, fn, mergedOpts)
}

func executePipelineStandard[T any](
	p *Pipeline,
	ctx context.Context,
	fn func(ctx context.Context) (T, error),
	opts []CallOption,
) (T, error) {
	var zero T

	// Inner per-attempt stage: AdaptiveThrottle -> CircuitBreaker -> RateLimiter -> AIMDBulkhead/Bulkhead -> fn
	runAttempt := func(attemptCtx context.Context) (T, error) {
		RecordAttemptNotStarted(attemptCtx)

		// 0. Client-side AdaptiveThrottle check (sheds locally with EffectNotStarted before touching breaker/permits)
		if p.cfg.AdaptiveThrottle != nil {
			if !p.cfg.AdaptiveThrottle.Allow() {
				return zero, MarkNotStarted(ErrAdaptiveThrottled)
			}
		}
		var throttleRecorded bool
		defer func() {
			if p.cfg.AdaptiveThrottle != nil && !throttleRecorded {
				p.cfg.AdaptiveThrottle.releaseNeutralPending()
			}
		}()

		// 1. CircuitBreaker check
		var lease *BreakerLease
		if p.cfg.CircuitBreaker != nil {
			var err error
			lease, err = p.cfg.CircuitBreaker.Acquire(attemptCtx)
			if err != nil {
				return zero, MarkNotStarted(err)
			}
		}

		// Ensure lease is always released even if RateLimiter or Bulkhead rejects before fn runs.
		var leaseHandled bool
		defer func() {
			if lease != nil && !leaseHandled {
				lease.Release(MarkNotStarted(ErrBulkheadFull))
			}
		}()

		// 2. RateLimiter token acquisition (retries consume rate tokens; local rate failure
		// happens prior to downstream dispatch and does NOT count as a downstream breaker failure).
		if p.cfg.RateLimiter != nil {
			if err := p.cfg.RateLimiter.Wait(attemptCtx); err != nil {
				notStartedErr := MarkNotStarted(err)
				if lease != nil {
					leaseHandled = true
					lease.Release(notStartedErr)
				}
				return zero, notStartedErr
			}
		}

		// 3. Bulkhead / AIMDBulkhead concurrency slot acquisition (acquired immediately before fn and
		// released as soon as fn returns — never held during retry backoff sleeps!).
		execInner := func(innerCtx context.Context) (T, error) {
			if p.cfg.AIMDBulkhead != nil {
				return ExecuteAIMDBulkheadValue(p.cfg.AIMDBulkhead, innerCtx, func(aimdCtx context.Context) (T, error) {
					RecordAttemptDispatched(aimdCtx, "")
					return fn(aimdCtx)
				})
			}
			RecordAttemptDispatched(innerCtx, "")
			return fn(innerCtx)
		}

		var val T
		var callErr error
		if p.cfg.Bulkhead != nil {
			val, callErr = ExecuteBulkheadValue(p.cfg.Bulkhead, attemptCtx, execInner)
			// If Bulkhead rejected admission before invoking fn, mark EffectNotStarted.
			if errors.Is(callErr, ErrBulkheadFull) || errors.Is(callErr, ErrAdmissionTimeout) {
				callErr = MarkNotStarted(callErr)
			}
		} else {
			val, callErr = execInner(attemptCtx)
		}

		if p.cfg.AdaptiveThrottle != nil {
			throttleRecorded = true
			if callErr == nil || (p.cfg.AdaptiveThrottle.cfg.IsAccept != nil && p.cfg.AdaptiveThrottle.cfg.IsAccept(callErr)) {
				p.cfg.AdaptiveThrottle.RecordAccept()
			} else if errors.Is(callErr, context.Canceled) && ctx.Err() == context.Canceled {
				p.cfg.AdaptiveThrottle.releaseNeutralPending()
			} else if errors.Is(callErr, ErrBulkheadFull) || errors.Is(callErr, ErrAdmissionTimeout) {
				// Rejected locally before leaving client
				p.cfg.AdaptiveThrottle.releaseNeutralPending()
			} else {
				p.cfg.AdaptiveThrottle.RecordReject()
			}
		}

		if lease != nil {
			leaseHandled = true
			effectiveErr := callErr
			if callErr != nil && attemptCtx.Err() == context.Canceled && ctx.Err() == context.Canceled {
				effectiveErr = context.Canceled
			}
			lease.Release(effectiveErr)
		}
		return val, callErr
	}

	if p.cfg.Retryer != nil {
		return ExecuteValue(p.cfg.Retryer, ctx, runAttempt, opts...)
	}

	// No Retryer configured: apply TotalBudget and AttemptTimeout directly.
	execCtx := ctx
	var cancel context.CancelFunc
	var deadline time.Time
	now := p.cfg.Clock.Now()
	if p.cfg.TotalBudget > 0 {
		deadline = now.Add(p.cfg.TotalBudget)
	}
	if p.cfg.AttemptTimeout > 0 {
		cand := now.Add(p.cfg.AttemptTimeout)
		if deadline.IsZero() || cand.Before(deadline) {
			deadline = cand
		}
	}
	if !deadline.IsZero() {
		execCtx, cancel = clockWithDeadline(p.cfg.Clock, ctx, deadline)
		defer cancel()
	}
	return runAttempt(execCtx)
}

func executePipelineOuterIsolation[T any](
	p *Pipeline,
	ctx context.Context,
	fn func(ctx context.Context) (T, error),
	opts []CallOption,
) (T, error) {
	var zero T
	execCtx := ctx
	var cancelBudget context.CancelFunc
	if p.cfg.TotalBudget > 0 {
		execCtx, cancelBudget = clockWithDeadline(p.cfg.Clock, ctx, p.cfg.Clock.Now().Add(p.cfg.TotalBudget))
		defer cancelBudget()
	}

	var permit *BulkheadPermit
	if p.cfg.Bulkhead != nil {
		var err error
		permit, err = p.cfg.Bulkhead.Acquire(execCtx)
		if err != nil {
			return zero, MarkNotStarted(err)
		}
		defer permit.Release()
	}

	if p.cfg.RateLimiter != nil {
		if err := p.cfg.RateLimiter.Wait(execCtx); err != nil {
			return zero, MarkNotStarted(err)
		}
	}

	runAttempt := func(attemptCtx context.Context) (T, error) {
		if p.cfg.CircuitBreaker != nil {
			return ExecuteBreakerValue(p.cfg.CircuitBreaker, attemptCtx, func(cbCtx context.Context) (T, error) {
				RecordAttemptDispatched(cbCtx, "")
				return fn(cbCtx)
			})
		}
		RecordAttemptDispatched(attemptCtx, "")
		return fn(attemptCtx)
	}

	if p.cfg.Retryer != nil {
		return ExecuteValue(p.cfg.Retryer, execCtx, runAttempt, opts...)
	}
	return runAttempt(execCtx)
}

// Shutdown cleanly shuts down all policies attached to the Pipeline.
func (p *Pipeline) Shutdown(ctx context.Context) error {
	p.closed.Store(true)
	var errs []error
	if p.cfg.Retryer != nil {
		if err := p.cfg.Retryer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.cfg.AdaptiveThrottle != nil {
		if err := p.cfg.AdaptiveThrottle.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.cfg.Bulkhead != nil {
		if _, err := p.cfg.Bulkhead.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.cfg.AIMDBulkhead != nil {
		if err := p.cfg.AIMDBulkhead.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.cfg.RateLimiter != nil {
		if err := p.cfg.RateLimiter.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.cfg.CircuitBreaker != nil {
		if err := p.cfg.CircuitBreaker.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Snapshot returns point-in-time snapshots of all policies configured in the Pipeline.
func (p *Pipeline) Snapshot() PipelineSnapshot {
	snap := PipelineSnapshot{
		Name:  p.cfg.Name,
		Order: p.cfg.Order,
	}
	if p.cfg.Retryer != nil {
		rSnap := p.cfg.Retryer.Snapshot()
		snap.Retry = &rSnap
	}
	if p.cfg.AdaptiveThrottle != nil {
		atSnap := p.cfg.AdaptiveThrottle.Snapshot()
		snap.AdaptiveThrottle = &atSnap
	}
	if p.cfg.CircuitBreaker != nil {
		cbSnap := p.cfg.CircuitBreaker.Snapshot()
		snap.CircuitBreaker = &cbSnap
	}
	if p.cfg.RateLimiter != nil {
		rlSnap := p.cfg.RateLimiter.Snapshot()
		snap.RateLimiter = &rlSnap
	}
	if p.cfg.Bulkhead != nil {
		bhSnap := p.cfg.Bulkhead.Snapshot()
		snap.Bulkhead = &bhSnap
	}
	if p.cfg.AIMDBulkhead != nil {
		aimdSnap := p.cfg.AIMDBulkhead.Snapshot()
		snap.AIMDBulkhead = &aimdSnap
	}
	return snap
}

// ============================================================================
// 2. Standard-Library Outbound & Inbound HTTP Integration
// ============================================================================

// HTTPStatusError represents an HTTP response status classified as an error
// during resilient outbound execution.
type HTTPStatusError struct {
	Method     string
	URL        string
	StatusCode int
	Status     string
	RetryAfter time.Duration
}

func (e *HTTPStatusError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("resilience: HTTP %s %s returned %d (%s, retry_after=%v)",
			e.Method, e.URL, e.StatusCode, e.Status, e.RetryAfter)
	}
	return fmt.Sprintf("resilience: HTTP %s %s returned %d (%s)", e.Method, e.URL, e.StatusCode, e.Status)
}

// ParseRetryAfter parses an RFC 9110 §10.2.3 Retry-After header value (either
// delta-seconds or an HTTP-date) relative to now.
func ParseRetryAfter(headerValue string, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(headerValue)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs < 0 {
			return 0, false
		}
		if secs > 86400*365 {
			secs = 86400 * 365
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// IsIdempotentHTTPMethod reports whether method is safe to replay under RFC 9110
// semantics (GET, HEAD, OPTIONS, TRACE, plus PUT and DELETE when allowPutDelete is true).
func IsIdempotentHTTPMethod(method string, allowPutDelete bool) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	case http.MethodPut, http.MethodDelete:
		return allowPutDelete
	default:
		return false
	}
}

type httpReplayContextKey struct{}

type httpReplayOverride struct {
	hasMode       bool
	mode          ReplayMode
	dedupContract DeduplicationContract
	reconcileHint string
}

// WithHTTPReplayMode attaches an explicit ReplayMode to an *http.Request context.
func WithHTTPReplayMode(ctx context.Context, mode ReplayMode) context.Context {
	var cur httpReplayOverride
	if existing, ok := ctx.Value(httpReplayContextKey{}).(httpReplayOverride); ok {
		cur = existing
	}
	cur.hasMode = true
	cur.mode = mode
	return context.WithValue(ctx, httpReplayContextKey{}, cur)
}

// WithHTTPDeduplicationContract attaches an explicit verified DeduplicationContract
// to an *http.Request context, authorizing retry replay for non-idempotent methods
// (such as POST or PATCH) when contract.IsValid() is true.
func WithHTTPDeduplicationContract(ctx context.Context, contract DeduplicationContract, reconcileHint string) context.Context {
	return context.WithValue(ctx, httpReplayContextKey{}, httpReplayOverride{
		hasMode:       true,
		mode:          ReplayDeduplicated,
		dedupContract: contract,
		reconcileHint: reconcileHint,
	})
}

// HTTPConfig configures an outbound HTTPRoundTripper.
//
// Interaction with net/http.Transport Retries:
//   - Standard library *http.Transport may internally retry certain idempotent requests
//     when a pooled keep-alive connection breaks before any bytes are written.
//   - HTTPRoundTripper operates above BaseTransport and enforces explicit attempt limits,
//     ReplayMode authorization, GetBody verification, Retry-After minimum delays, and
//     bounded discarded-response draining. To prevent transport-level double retries,
//     callers can supply an *http.Transport with DisableKeepAlives or rely on
//     HTTPRoundTripper's TotalBudget which bounds both transport and library retries.
type HTTPConfig struct {
	// Pipeline is the composed resilience pipeline protecting outbound HTTP requests.
	Pipeline *Pipeline
	// BaseTransport is the underlying http.RoundTripper (defaults to http.DefaultTransport).
	BaseTransport http.RoundTripper
	// MaxDiscardDrainBytes bounds the maximum number of bytes drained from a discarded
	// retryable HTTP response body before closing it (defaults to 4096 bytes; max 1 MiB).
	MaxDiscardDrainBytes int64
	// AllowIdempotentPutDelete treats PUT and DELETE as idempotent for retry replay (default true).
	AllowIdempotentPutDelete bool
	// Retry500OnIdempotent treats HTTP 500 Internal Server Error as retry-eligible for
	// idempotent methods (GET, HEAD, OPTIONS, TRACE, and PUT/DELETE when enabled).
	Retry500OnIdempotent bool
	// Treat429AsRejectedNoSideEffects classifies HTTP 429 Too Many Requests responses as
	// EffectRejectedNoSideEffects (since the upstream rate limiter rejected admission prior
	// to executing the handler).
	Treat429AsRejectedNoSideEffects bool
	// Clock provides time for Retry-After HTTP-date parsing (defaults to SystemClock).
	Clock Clock
}

// DefaultHTTPConfig returns a validated HTTPConfig wrapping pipeline with safe defaults:
//   - MaxDiscardDrainBytes: 4096 (4 KiB bounded drain before Close)
//   - AllowIdempotentPutDelete: true
//   - Retry500OnIdempotent: true
//   - Treat429AsRejectedNoSideEffects: true
func DefaultHTTPConfig(pipeline *Pipeline) HTTPConfig {
	var clk Clock = SystemClock()
	if pipeline != nil && pipeline.cfg.Clock != nil {
		clk = pipeline.cfg.Clock
	}
	return HTTPConfig{
		Pipeline:                        pipeline,
		BaseTransport:                   http.DefaultTransport,
		MaxDiscardDrainBytes:            4096,
		AllowIdempotentPutDelete:        true,
		Retry500OnIdempotent:            true,
		Treat429AsRejectedNoSideEffects: true,
		Clock:                           clk,
	}
}

// Validate checks HTTPConfig and returns an error wrapping ErrInvalidConfig if invalid.
func (cfg *HTTPConfig) Validate() error {
	if cfg == nil {
		return fmt.Errorf("%w: nil HTTPConfig", ErrInvalidConfig)
	}
	if cfg.Pipeline == nil {
		return fmt.Errorf("%w: HTTPConfig.Pipeline is required", ErrInvalidConfig)
	}
	if cfg.MaxDiscardDrainBytes < 0 || cfg.MaxDiscardDrainBytes > (1<<20) {
		return fmt.Errorf("%w: MaxDiscardDrainBytes must be in [0, 1048576], got %d",
			ErrInvalidConfig, cfg.MaxDiscardDrainBytes)
	}
	if cfg.MaxDiscardDrainBytes == 0 {
		cfg.MaxDiscardDrainBytes = 4096
	}
	if cfg.BaseTransport == nil {
		cfg.BaseTransport = http.DefaultTransport
	}
	if cfg.Clock == nil {
		cfg.Clock = cfg.Pipeline.cfg.Clock
		if cfg.Clock == nil {
			cfg.Clock = SystemClock()
		}
	}
	return nil
}

// HTTPSnapshot captures outbound HTTP resilience statistics.
type HTTPSnapshot struct {
	RequestsTotal            uint64           `json:"requests_total"`
	DiscardedResponsesClosed uint64           `json:"discarded_responses_closed"`
	DiscardedBytesDrained    uint64           `json:"discarded_bytes_drained"`
	RetryAfterHonoredTotal   uint64           `json:"retry_after_honored_total"`
	BodyReplayRefusedTotal   uint64           `json:"body_replay_refused_total"`
	Pipeline                 PipelineSnapshot `json:"pipeline"`
}

// HTTPRoundTripper implements net/http.RoundTripper using a composed Pipeline.
type HTTPRoundTripper struct {
	cfg                      HTTPConfig
	requestsTotal            atomic.Uint64
	discardedResponsesClosed atomic.Uint64
	discardedBytesDrained    atomic.Uint64
	retryAfterHonoredTotal   atomic.Uint64
	bodyReplayRefusedTotal   atomic.Uint64
}

// NewHTTPRoundTripper validates cfg and constructs a resilient net/http.RoundTripper.
func NewHTTPRoundTripper(cfg HTTPConfig) (*HTTPRoundTripper, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &HTTPRoundTripper{cfg: cfg}, nil
}

// NewHTTPClient constructs a standard *http.Client whose Transport is backed by
// NewHTTPRoundTripper(cfg).
func NewHTTPClient(cfg HTTPConfig) (*http.Client, *HTTPRoundTripper, error) {
	rt, err := NewHTTPRoundTripper(cfg)
	if err != nil {
		return nil, nil, err
	}
	return &http.Client{Transport: rt}, rt, nil
}

// Snapshot returns point-in-time outbound HTTP and pipeline statistics.
func (rt *HTTPRoundTripper) Snapshot() HTTPSnapshot {
	return HTTPSnapshot{
		RequestsTotal:            rt.requestsTotal.Load(),
		DiscardedResponsesClosed: rt.discardedResponsesClosed.Load(),
		DiscardedBytesDrained:    rt.discardedBytesDrained.Load(),
		RetryAfterHonoredTotal:   rt.retryAfterHonoredTotal.Load(),
		BodyReplayRefusedTotal:   rt.bodyReplayRefusedTotal.Load(),
		Pipeline:                 rt.cfg.Pipeline.Snapshot(),
	}
}

func (rt *HTTPRoundTripper) drainAndCloseResponse(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	if rt.cfg.MaxDiscardDrainBytes > 0 {
		n, _ := io.CopyN(io.Discard, resp.Body, rt.cfg.MaxDiscardDrainBytes)
		if n > 0 {
			rt.discardedBytesDrained.Add(uint64(n))
		}
	}
	_ = resp.Body.Close()
	rt.discardedResponsesClosed.Add(1)
}

func (rt *HTTPRoundTripper) isRetryableStatus(method string, code int) bool {
	switch code {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	case http.StatusInternalServerError:
		return rt.cfg.Retry500OnIdempotent && IsIdempotentHTTPMethod(method, rt.cfg.AllowIdempotentPutDelete)
	default:
		return false
	}
}

type trackingReadCloser struct {
	rc          io.ReadCloser
	readStarted *atomic.Bool
}

func (t *trackingReadCloser) Read(p []byte) (int, error) {
	t.readStarted.Store(true)
	return t.rc.Read(p)
}

func (t *trackingReadCloser) Close() error {
	return t.rc.Close()
}

// RoundTrip executes a single HTTP transaction under the configured resilience Pipeline.
func (rt *HTTPRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil *http.Request", ErrInvalidConfig)
	}
	rt.requestsTotal.Add(1)

	ctx := req.Context()
	origBody := req.Body
	hasBody := origBody != nil && origBody != http.NoBody
	if hasBody && req.GetBody != nil {
		// Close caller's original Body when RoundTrip finishes because attempts use GetBody().
		defer func() { _ = origBody.Close() }()
	}

	// Determine ReplayMode and DeduplicationContract for this HTTP request.
	replayMode := ReplayOnlyIfNotStarted
	var dedupContract DeduplicationContract
	var reconcileHint string

	if IsIdempotentHTTPMethod(req.Method, rt.cfg.AllowIdempotentPutDelete) {
		replayMode = ReplayIdempotent
	}
	if ov, ok := ctx.Value(httpReplayContextKey{}).(httpReplayOverride); ok && ov.hasMode {
		replayMode = ov.mode
		dedupContract = ov.dedupContract
		reconcileHint = ov.reconcileHint
	}

	var opts []CallOption
	opts = append(opts,
		WithOperationName(req.Method+" "+req.URL.Redacted()),
		WithReplayMode(replayMode),
	)
	if replayMode == ReplayDeduplicated {
		opts = append(opts, WithDeduplicationContract(dedupContract))
	}
	if reconcileHint != "" {
		opts = append(opts, WithReconciliationHint(reconcileHint))
	}

	var firstBodyUsed atomic.Bool
	var firstBodyReadStarted atomic.Bool

	resp, err := ExecutePipelineValue(rt.cfg.Pipeline, ctx, func(attemptCtx context.Context) (*http.Response, error) {
		// Derive a request context anchored to caller ctx that is canceled if attemptCtx
		// expires DURING RoundTrip, or when resp.Body is closed on success.
		reqCtx, cancelReq := context.WithCancel(ctx)
		stopProp := context.AfterFunc(attemptCtx, func() {
			// Only propagate attemptCtx cancellation if attemptCtx timed out or parent canceled,
			// not when Retryer cleans up attemptCtx after a successful return.
			if attemptCtx.Err() == context.DeadlineExceeded || ctx.Err() != nil {
				cancelReq()
			}
		})

		cloned := req.Clone(reqCtx)
		if hasBody {
			if req.GetBody != nil {
				bodyCopy, bErr := req.GetBody()
				if bErr != nil {
					stopProp()
					cancelReq()
					RecordAttemptNotStarted(attemptCtx)
					return nil, MarkNonRetryable(bErr, EffectNotStarted)
				}
				cloned.Body = bodyCopy
			} else {
				// No GetBody on request: first attempt can consume origBody, but any
				// subsequent retry attempt is refused with ErrBodyNotReplayable!
				if !firstBodyUsed.CompareAndSwap(false, true) {
					stopProp()
					cancelReq()
					rt.bodyReplayRefusedTotal.Add(1)
					RecordAttemptNotStarted(attemptCtx)
					return nil, ErrBodyNotReplayable
				}
				cloned.Body = &trackingReadCloser{
					rc:          origBody,
					readStarted: &firstBodyReadStarted,
				}
			}
		}

		RecordAttemptDispatched(attemptCtx, reconcileHint)
		r, trErr := rt.cfg.BaseTransport.RoundTrip(cloned)
		if trErr != nil {
			stopProp()
			cancelReq()
			// If request had a non-replayable body, prevent retry from attempting a second send.
			if hasBody && req.GetBody == nil {
				rt.bodyReplayRefusedTotal.Add(1)
				eff := EffectUncertain
				if !firstBodyReadStarted.Load() && errors.Is(trErr, context.Canceled) {
					eff = EffectNotStarted
				}
				return nil, fmt.Errorf("%w (after transport error: %v): %w",
					ErrBodyNotReplayable, trErr, MarkEffect(trErr, eff))
			}
			return nil, trErr
		}

		// Successful 1xx/2xx/3xx response
		if r.StatusCode < 400 {
			r.Body = &cancelOnCloseBody{
				ReadCloser: r.Body,
				stopProp:   stopProp,
				cancel:     cancelReq,
			}
			return r, nil
		}

		// Check if this HTTP status is retry-eligible.
		if !rt.isRetryableStatus(req.Method, r.StatusCode) {
			if r.StatusCode >= 500 {
				// 5xx on a non-idempotent method (e.g., POST 500): counts as a downstream
				// breaker failure AND is EffectUncertain + non-retryable without replay auth!
				rt.drainAndCloseResponse(r)
				stopProp()
				cancelReq()
				statusErr := &HTTPStatusError{
					Method:     req.Method,
					URL:        req.URL.Redacted(),
					StatusCode: r.StatusCode,
					Status:     r.Status,
				}
				return nil, MarkRetryable(statusErr, EffectUncertain)
			}
			// 4xx client response (400, 401, 403, 404, 422): not a downstream breaker failure,
			// return response to caller directly without retrying.
			r.Body = &cancelOnCloseBody{
				ReadCloser: r.Body,
				stopProp:   stopProp,
				cancel:     cancelReq,
			}
			return r, nil
		}

		// Retryable status code (408, 429, 502, 503, 504, or 500 on idempotent method):
		// Bounded-drain and close the discarded response body immediately BEFORE backoff!
		var retryAfter time.Duration
		if raVal := r.Header.Get("Retry-After"); raVal != "" {
			if parsed, ok := ParseRetryAfter(raVal, rt.cfg.Clock.Now()); ok {
				retryAfter = parsed
				rt.retryAfterHonoredTotal.Add(1)
			}
		}

		statusErr := &HTTPStatusError{
			Method:     req.Method,
			URL:        req.URL.Redacted(),
			StatusCode: r.StatusCode,
			Status:     r.Status,
			RetryAfter: retryAfter,
		}

		rt.drainAndCloseResponse(r)
		stopProp()
		cancelReq()

		// Determine EffectKnowledge for this status code:
		eff := EffectUncertain
		if IsIdempotentHTTPMethod(req.Method, rt.cfg.AllowIdempotentPutDelete) {
			eff = EffectRejectedNoSideEffects
		} else if r.StatusCode == http.StatusTooManyRequests && rt.cfg.Treat429AsRejectedNoSideEffects {
			eff = EffectRejectedNoSideEffects
		}

		// If the request body is not replayable, mark with ErrBodyNotReplayable so
		// no second attempt is scheduled.
		if hasBody && req.GetBody == nil {
			rt.bodyReplayRefusedTotal.Add(1)
			return nil, fmt.Errorf("%w: %w", ErrBodyNotReplayable, MarkEffect(statusErr, eff))
		}

		annotated := MarkRetryable(statusErr, eff)
		if retryAfter > 0 {
			annotated = WithRetryAfterDelay(annotated, retryAfter)
		}
		return nil, annotated
	}, opts...)

	if err != nil {
		return nil, err
	}
	return resp, nil
}

type cancelOnCloseBody struct {
	io.ReadCloser
	stopProp func() bool
	cancel   context.CancelFunc
	closed   atomic.Bool
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	if b.closed.CompareAndSwap(false, true) {
		if b.stopProp != nil {
			b.stopProp()
		}
		if b.cancel != nil {
			b.cancel()
		}
	}
	return err
}

// DoHTTP executes req using rt (or a temporary HTTPRoundTripper wrapping http.DefaultTransport)
// with optional per-call CallOptions.
func DoHTTP(ctx context.Context, rt *HTTPRoundTripper, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil *http.Request", ErrInvalidConfig)
	}
	if rt == nil {
		return nil, fmt.Errorf("%w: nil *HTTPRoundTripper", ErrInvalidConfig)
	}
	if ctx != nil && ctx != req.Context() {
		req = req.WithContext(ctx)
	}
	return rt.RoundTrip(req)
}

// ============================================================================
// 3. Inbound HTTP Admission Middleware (RateLimiter & Bulkhead Only — Never Replays)
// ============================================================================

// HTTPAdmissionConfig configures inbound HTTP request rate and concurrency isolation.
//
// Inbound Safety Contract:
//   - Inbound middleware enforces local rate control and concurrency isolation BEFORE
//     invoking the downstream http.Handler.
//   - It NEVER retries inbound handlers or replays partially committed HTTP responses.
type HTTPAdmissionConfig struct {
	RateLimiter       *RateLimiter
	KeyedRateLimiter  *KeyedRateLimiter
	Bulkhead          *Bulkhead
	KeyedBulkheads    *KeyedBulkheads
	AIMDBulkhead      *AIMDBulkhead
	KeyExtractor      func(r *http.Request) string
	RetryAfterSeconds int
}

// HTTPAdmissionMiddleware returns a standard net/http middleware that applies
// local rate limiting (429 Too Many Requests) and bulkhead concurrency isolation
// (503 Service Unavailable) to inbound requests without ever rerunning handlers.
func HTTPAdmissionMiddleware(cfg HTTPAdmissionConfig) func(http.Handler) http.Handler {
	extractKey := cfg.KeyExtractor
	if extractKey == nil {
		extractKey = func(r *http.Request) string {
			return r.RemoteAddr
		}
	}
	return func(next http.Handler) http.Handler {
		if cfg.AIMDBulkhead != nil {
			next = cfg.AIMDBulkhead.HTTPMiddleware(cfg.RetryAfterSeconds)(next)
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			key := extractKey(r)

			if cfg.RateLimiter != nil {
				if err := cfg.RateLimiter.Wait(ctx); err != nil {
					writeInboundAdmissionRejection(w, http.StatusTooManyRequests, cfg.RetryAfterSeconds, "429 too many requests")
					return
				}
			}
			if cfg.KeyedRateLimiter != nil {
				if err := cfg.KeyedRateLimiter.Wait(ctx, key); err != nil {
					writeInboundAdmissionRejection(w, http.StatusTooManyRequests, cfg.RetryAfterSeconds, "429 too many requests")
					return
				}
			}

			if cfg.Bulkhead != nil {
				permit, err := cfg.Bulkhead.Acquire(ctx)
				if err != nil {
					writeInboundAdmissionRejection(w, http.StatusServiceUnavailable, cfg.RetryAfterSeconds, "503 service unavailable (bulkhead full)")
					return
				}
				defer permit.Release()
			}
			if cfg.KeyedBulkheads != nil {
				bh, err := cfg.KeyedBulkheads.getOrCreate(key)
				if err != nil {
					writeInboundAdmissionRejection(w, http.StatusServiceUnavailable, cfg.RetryAfterSeconds, "503 service unavailable")
					return
				}
				permit, err := bh.Acquire(ctx)
				if err != nil {
					writeInboundAdmissionRejection(w, http.StatusServiceUnavailable, cfg.RetryAfterSeconds, "503 service unavailable (bulkhead full)")
					return
				}
				defer permit.Release()
			}

			next.ServeHTTP(w, r)
		})
	}
}

func writeInboundAdmissionRejection(w http.ResponseWriter, status int, retryAfterSecs int, msg string) {
	if retryAfterSecs > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSecs))
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg)
}
