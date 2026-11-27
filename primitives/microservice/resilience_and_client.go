package microservice

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. Bulkhead (Concurrency Admission Control & Bounded Waiting Queue)
// ============================================================================

// Bulkhead limits concurrent in-flight executions and bounds the number of callers waiting for a slot.
type Bulkhead struct {
	sem        chan struct{}
	maxWaiters int64
	waiters    atomic.Int64
}

// NewBulkhead creates a Bulkhead with maxConcurrent active slots and maxWaitQueue waiting slots.
func NewBulkhead(maxConcurrent, maxWaitQueue int) *Bulkhead {
	if maxConcurrent <= 0 {
		maxConcurrent = 64
	}
	if maxWaitQueue < 0 {
		maxWaitQueue = 0
	}
	return &Bulkhead{
		sem:        make(chan struct{}, maxConcurrent),
		maxWaiters: int64(maxWaitQueue),
	}
}

// Acquire claims an execution slot or returns ErrBulkheadFull / ctx.Err().
// Callers must invoke the returned release function when done.
func (b *Bulkhead) Acquire(ctx context.Context) (func(), error) {
	if b == nil {
		return func() {}, nil
	}
	// Fast path: non-blocking acquire if a slot is immediately free
	select {
	case b.sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-b.sem })
		}, nil
	default:
	}

	if b.maxWaiters == 0 {
		return nil, ErrBulkheadFull
	}
	curWait := b.waiters.Add(1)
	if curWait > b.maxWaiters {
		b.waiters.Add(-1)
		return nil, ErrBulkheadFull
	}
	defer b.waiters.Add(-1)

	select {
	case b.sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-b.sem })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Active returns the number of currently occupied execution slots.
func (b *Bulkhead) Active() int {
	if b == nil {
		return 0
	}
	return len(b.sem)
}

// ============================================================================
// 2. CircuitBreaker (Closed -> Open -> Half-Open State Machine)
// ============================================================================

// CircuitState represents the state of a CircuitBreaker.
type CircuitState string

const (
	CircuitClosed   CircuitState = "closed"
	CircuitOpen     CircuitState = "open"
	CircuitHalfOpen CircuitState = "half_open"
)

// CircuitBreakerConfig configures a CircuitBreaker.
type CircuitBreakerConfig struct {
	FailureThreshold int
	SuccessThreshold int
	OpenTimeout      time.Duration
	HalfOpenMaxCalls int
	OnStateChange    func(name string, from, to CircuitState)
	Now              func() time.Time
}

// CircuitBreaker isolates failing downstream services and probes recovery in Half-Open state.
type CircuitBreaker struct {
	name             string
	cfg              CircuitBreakerConfig
	mu               sync.Mutex
	state            CircuitState
	consecutiveFails int
	consecutiveSuccs int
	halfOpenInFlight int
	openedAt         time.Time
}

// NewCircuitBreaker constructs a CircuitBreaker with safe defaults.
func NewCircuitBreaker(name string, cfg CircuitBreakerConfig) *CircuitBreaker {
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 5
	}
	if cfg.SuccessThreshold <= 0 {
		cfg.SuccessThreshold = 2
	}
	if cfg.OpenTimeout <= 0 {
		cfg.OpenTimeout = 5 * time.Second
	}
	if cfg.HalfOpenMaxCalls <= 0 {
		cfg.HalfOpenMaxCalls = 1
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &CircuitBreaker{
		name:  name,
		cfg:   cfg,
		state: CircuitClosed,
	}
}

// State returns the current CircuitState (advancing Open -> HalfOpen if OpenTimeout has elapsed).
func (cb *CircuitBreaker) State() CircuitState {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == CircuitOpen && cb.cfg.Now().Sub(cb.openedAt) >= cb.cfg.OpenTimeout {
		cb.transitionLocked(CircuitHalfOpen)
	}
	return cb.state
}

// Allow checks whether a call is permitted by the circuit breaker.
func (cb *CircuitBreaker) Allow() error {
	if cb == nil {
		return nil
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()

	now := cb.cfg.Now()
	if cb.state == CircuitOpen {
		if now.Sub(cb.openedAt) >= cb.cfg.OpenTimeout {
			cb.transitionLocked(CircuitHalfOpen)
		} else {
			return ErrCircuitOpen
		}
	}
	if cb.state == CircuitHalfOpen {
		if cb.halfOpenInFlight >= cb.cfg.HalfOpenMaxCalls {
			return ErrCircuitOpen
		}
		cb.halfOpenInFlight++
	}
	return nil
}

// RecordResult updates the circuit breaker after an invocation completes.
func (cb *CircuitBreaker) RecordResult(success bool) {
	if cb == nil {
		return
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if cb.state == CircuitHalfOpen && cb.halfOpenInFlight > 0 {
		cb.halfOpenInFlight--
	}

	if success {
		cb.consecutiveFails = 0
		if cb.state == CircuitHalfOpen {
			cb.consecutiveSuccs++
			if cb.consecutiveSuccs >= cb.cfg.SuccessThreshold {
				cb.transitionLocked(CircuitClosed)
			}
		}
		return
	}

	cb.consecutiveSuccs = 0
	cb.consecutiveFails++
	if cb.state == CircuitHalfOpen || cb.consecutiveFails >= cb.cfg.FailureThreshold {
		cb.openedAt = cb.cfg.Now()
		cb.transitionLocked(CircuitOpen)
	}
}

func (cb *CircuitBreaker) transitionLocked(to CircuitState) {
	from := cb.state
	if from == to {
		return
	}
	cb.state = to
	cb.consecutiveFails = 0
	cb.consecutiveSuccs = 0
	cb.halfOpenInFlight = 0
	if cb.cfg.OnStateChange != nil {
		cb.cfg.OnStateChange(cb.name, from, to)
	}
}

// ============================================================================
// 3. RetryPolicy & Token-Bucket RetryBudget
// ============================================================================

// RetryBudget prevents retry amplification storms by bounding the ratio of retries to initial calls.
type RetryBudget struct {
	mu          sync.Mutex
	tokens      float64
	maxTokens   float64
	depositPerReq float64
	costPerRetry  float64
}

// NewRetryBudget creates a RetryBudget allowing up to retryRatio (e.g. 0.2 = 20%) retries over normal traffic,
// with a burst capacity of burstRetries.
func NewRetryBudget(retryRatio float64, burstRetries int) *RetryBudget {
	if retryRatio <= 0 || retryRatio > 1.0 {
		retryRatio = 0.2
	}
	if burstRetries <= 0 {
		burstRetries = 10
	}
	return &RetryBudget{
		tokens:        float64(burstRetries),
		maxTokens:     float64(burstRetries),
		depositPerReq: retryRatio,
		costPerRetry:  1.0,
	}
}

// RecordInitialRequest deposits retry budget tokens for a first-attempt request.
func (rb *RetryBudget) RecordInitialRequest() {
	if rb == nil {
		return
	}
	rb.mu.Lock()
	rb.tokens += rb.depositPerReq
	if rb.tokens > rb.maxTokens {
		rb.tokens = rb.maxTokens
	}
	rb.mu.Unlock()
}

// AllowRetry attempts to withdraw 1 retry token from the budget.
func (rb *RetryBudget) AllowRetry() bool {
	if rb == nil {
		return true
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if rb.tokens >= rb.costPerRetry {
		rb.tokens -= rb.costPerRetry
		return true
	}
	return false
}

// RetryPolicy configures idempotency-safe retries with exponential backoff and full jitter.
type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	DisableJitter bool
	Budget      *RetryBudget
}

// DefaultRetryPolicy returns a conservative 3-attempt retry policy with 25ms base backoff and full jitter.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts: 3,
		BaseDelay:   25 * time.Millisecond,
		MaxDelay:    500 * time.Millisecond,
		Budget:      NewRetryBudget(0.25, 20),
	}
}

func (rp RetryPolicy) backoffDuration(attempt int) time.Duration {
	base := rp.BaseDelay
	if base <= 0 {
		base = 20 * time.Millisecond
	}
	maxD := rp.MaxDelay
	if maxD <= 0 {
		maxD = time.Second
	}
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 10 {
		shift = 10
	}
	ceil := base * time.Duration(1<<shift)
	if ceil > maxD || ceil <= 0 {
		ceil = maxD
	}
	if rp.DisableJitter {
		return ceil
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	rnd := binary.LittleEndian.Uint64(b[:])
	// Full jitter between [ceil/2, ceil]
	half := uint64(ceil) / 2
	if half == 0 {
		return ceil
	}
	return time.Duration(half + (rnd % (half + 1)))
}

// ============================================================================
// 4. Pooled Service-to-Service Client
// ============================================================================

// ClientConfig configures a distributed microservice Client.
type ClientConfig struct {
	CallerService       string
	Resolver            Resolver
	LoadBalancer        LoadBalancer
	DefaultTimeout      time.Duration
	MaxResponseBytes    int64
	RetryPolicy         RetryPolicy
	CircuitBreakerCfg   CircuitBreakerConfig
	MaxConcurrentOut    int
	MaxWaitQueueOut     int
	Authenticator       *ServiceAuthenticator
	TLSConfig           *tls.Config
	MaxIdleConns        int
	MaxIdleConnsPerHost int
	IdleConnTimeout     time.Duration
	Telemetry           *TelemetryCollector
}

// CallOptions customizes an individual outbound service call.
type CallOptions struct {
	Version        string
	Idempotent     bool
	IdempotencyKey string
	Timeout        time.Duration
	Headers        map[string]string
	Query          map[string]string
	MaxAttempts    int // Overrides ClientConfig.RetryPolicy.MaxAttempts if > 0
	Fallback       func(ctx context.Context, err error) (*Response, error)
}

// Client performs resilient, load-balanced, traced, and authenticated service-to-service calls.
type Client struct {
	cfg          ClientConfig
	httpClient   *http.Client
	transport    *http.Transport
	resolver     Resolver
	lb           LoadBalancer
	outboundBulk *Bulkhead
	telemetry    *TelemetryCollector

	cbMu         sync.RWMutex
	breakers     map[string]*CircuitBreaker
}

// NewClient constructs a pooled microservice Client.
func NewClient(cfg ClientConfig) (*Client, error) {
	if cfg.Resolver == nil {
		return nil, errors.New("microservice: ClientConfig.Resolver is required")
	}
	lb := cfg.LoadBalancer
	if lb == nil {
		lb = NewRoundRobinBalancer()
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 10 * time.Second
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = 10 << 20 // 10 MiB default
	}
	if cfg.MaxIdleConns <= 0 {
		cfg.MaxIdleConns = 128
	}
	if cfg.MaxIdleConnsPerHost <= 0 {
		cfg.MaxIdleConnsPerHost = 32
	}
	if cfg.IdleConnTimeout <= 0 {
		cfg.IdleConnTimeout = 90 * time.Second
	}
	tel := cfg.Telemetry
	if tel == nil {
		tel = NewTelemetryCollector()
	}
	var bulk *Bulkhead
	if cfg.MaxConcurrentOut > 0 {
		bulk = NewBulkhead(cfg.MaxConcurrentOut, cfg.MaxWaitQueueOut)
	}

	origChange := cfg.CircuitBreakerCfg.OnStateChange
	cfg.CircuitBreakerCfg.OnStateChange = func(name string, from, to CircuitState) {
		if to == CircuitOpen {
			tel.circuitTripsTotal.Add(1)
		}
		if origChange != nil {
			origChange(name, from, to)
		}
	}

	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   3 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          cfg.MaxIdleConns,
		MaxIdleConnsPerHost:   cfg.MaxIdleConnsPerHost,
		IdleConnTimeout:       cfg.IdleConnTimeout,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if cfg.TLSConfig != nil {
		tr.TLSClientConfig = cfg.TLSConfig.Clone()
	}

	return &Client{
		cfg:          cfg,
		httpClient:   &http.Client{Transport: tr},
		transport:    tr,
		resolver:     cfg.Resolver,
		lb:           lb,
		outboundBulk: bulk,
		telemetry:    tel,
		breakers:     make(map[string]*CircuitBreaker),
	}, nil
}

// Telemetry returns the Client's TelemetryCollector.
func (c *Client) Telemetry() *TelemetryCollector { return c.telemetry }

// CloseIdleConnections closes any idle keep-alive connections in the underlying HTTP transport pool.
func (c *Client) CloseIdleConnections() {
	if c != nil && c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

// BreakerState returns the current CircuitState for a target serviceName.
func (c *Client) BreakerState(serviceName string) CircuitState {
	cb := c.getBreaker(strings.TrimSpace(serviceName))
	return cb.State()
}

func (c *Client) getBreaker(key string) *CircuitBreaker {
	c.cbMu.RLock()
	cb, ok := c.breakers[key]
	c.cbMu.RUnlock()
	if ok {
		return cb
	}
	c.cbMu.Lock()
	defer c.cbMu.Unlock()
	if cb, ok = c.breakers[key]; ok {
		return cb
	}
	cb = NewCircuitBreaker(key, c.cfg.CircuitBreakerCfg)
	c.breakers[key] = cb
	return cb
}

func isMethodNaturallyIdempotent(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

// Call performs a synchronous request-response call to serviceName with discovery, load balancing,
// bulkhead admission, circuit breaking, idempotency-safe retries, and optional fallback.
func (c *Client) Call(ctx context.Context, serviceName, method, path string, payload any, opts CallOptions) (*Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	svc := strings.TrimSpace(serviceName)
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodPost
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	c.telemetry.clientCallsTotal.Add(1)
	if c.cfg.RetryPolicy.Budget != nil {
		c.cfg.RetryPolicy.Budget.RecordInitialRequest()
	}

	var bodyBytes []byte
	switch v := payload.(type) {
	case nil:
	case []byte:
		bodyBytes = v
	case string:
		bodyBytes = []byte(v)
	default:
		if val, ok := payload.(Validator); ok {
			if err := val.Validate(); err != nil {
				c.telemetry.clientErrorsTotal.Add(1)
				return nil, &ContractError{Code: CodeInvalidArgument, Message: err.Error(), Service: svc, Endpoint: path}
			}
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			c.telemetry.clientErrorsTotal.Add(1)
			return nil, &ContractError{Code: CodeInvalidArgument, Message: err.Error(), Service: svc, Endpoint: path}
		}
		bodyBytes = raw
	}

	if c.outboundBulk != nil {
		release, err := c.outboundBulk.Acquire(ctx)
		if err != nil {
			c.telemetry.bulkheadRejectionsTotal.Add(1)
			c.telemetry.clientErrorsTotal.Add(1)
			ce := ClassifyError(err, svc, path, "")
			if opts.Fallback != nil {
				return opts.Fallback(ctx, ce)
			}
			return nil, ce
		}
		defer release()
	}

	cb := c.getBreaker(svc)
	if err := cb.Allow(); err != nil {
		c.telemetry.clientErrorsTotal.Add(1)
		ce := ClassifyError(err, svc, path, "")
		if opts.Fallback != nil {
			return opts.Fallback(ctx, ce)
		}
		return nil, ce
	}

	isIdempotent := opts.Idempotent || opts.IdempotencyKey != "" || isMethodNaturallyIdempotent(method)
	maxAttempts := c.cfg.RetryPolicy.MaxAttempts
	if opts.MaxAttempts > 0 {
		maxAttempts = opts.MaxAttempts
	}
	if maxAttempts <= 0 || !isIdempotent {
		maxAttempts = 1
	}

	candidates, err := c.resolver.Resolve(ctx, svc)
	if err != nil {
		cb.RecordResult(false)
		c.telemetry.clientErrorsTotal.Add(1)
		ce := ClassifyError(err, svc, path, "")
		if opts.Fallback != nil {
			return opts.Fallback(ctx, ce)
		}
		return nil, ce
	}

	var lastErr error
	triedIDs := make(map[string]bool, len(candidates))

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			lastErr = ClassifyError(err, svc, path, "")
			break
		}
		if attempt > 1 {
			if c.cfg.RetryPolicy.Budget != nil && !c.cfg.RetryPolicy.Budget.AllowRetry() {
				lastErr = ClassifyError(ErrRetryBudgetExhausted, svc, path, "")
				break
			}
			c.telemetry.retriesTotal.Add(1)
			delay := c.cfg.RetryPolicy.backoffDuration(attempt - 1)
			select {
			case <-ctx.Done():
				lastErr = ClassifyError(ctx.Err(), svc, path, "")
				break
			case <-time.After(delay):
			}
		}

		// Filter out already-tried failing instances on retry when alternative healthy instances exist
		avail := make([]*EndpointInstance, 0, len(candidates))
		for _, inst := range candidates {
			if !triedIDs[inst.ID] && inst.Healthy {
				avail = append(avail, inst)
			}
		}
		if len(avail) == 0 {
			avail = candidates
		}
		inst, selErr := c.lb.Select(svc, avail)
		if selErr != nil {
			lastErr = ClassifyError(selErr, svc, path, "")
			break
		}
		triedIDs[inst.ID] = true

		resp, callErr := c.invokeInstanceOnce(ctx, inst, method, path, bodyBytes, opts)
		if callErr == nil {
			cb.RecordResult(true)
			return resp, nil
		}
		lastErr = callErr

		var ce *ContractError
		if errors.As(callErr, &ce) {
			// Only trip circuit breaker on 5xx / Unavailable / DeadlineExceeded, never on 4xx client errors
			if ce.Code == CodeUnavailable || ce.Code == CodeDeadlineExceeded || ce.Code == CodeInternal || ce.Code == CodeResourceExhausted {
				cb.RecordResult(false)
			} else {
				cb.RecordResult(true)
			}
			if !ce.Retryable || !isIdempotent {
				break
			}
		} else {
			cb.RecordResult(false)
			if !isIdempotent {
				break
			}
		}
	}

	c.telemetry.clientErrorsTotal.Add(1)
	if opts.Fallback != nil {
		return opts.Fallback(ctx, lastErr)
	}
	return nil, lastErr
}

func (c *Client) invokeInstanceOnce(ctx context.Context, inst *EndpointInstance, method, path string, bodyBytes []byte, opts CallOptions) (*Response, error) {
	inst.ActiveRequests.Add(1)
	defer inst.ActiveRequests.Add(-1)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = c.cfg.DefaultTimeout
	}
	callCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	tc, ok := TraceContextFromContext(callCtx)
	if !ok {
		tc = NewTraceContext()
	} else {
		tc = tc.ChildSpan()
	}

	targetURL := strings.TrimRight(inst.Addr, "/") + path
	if len(opts.Query) > 0 {
		var qParts []string
		for k, v := range opts.Query {
			qParts = append(qParts, k+"="+v)
		}
		targetURL += "?" + strings.Join(qParts, "&")
	}

	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(callCtx, method, targetURL, bodyReader)
	if err != nil {
		return nil, ClassifyError(err, inst.ServiceName, path, tc.TraceID)
	}

	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set(HeaderTraceParent, tc.TraceParent())
	req.Header.Set(HeaderRequestID, tc.RequestID)
	req.Header.Set(HeaderCorrelationID, tc.CorrelationID)
	if opts.Version != "" {
		req.Header.Set(HeaderContractVersion, opts.Version)
	}
	if opts.IdempotencyKey != "" {
		req.Header.Set(HeaderIdempotencyKey, opts.IdempotencyKey)
	}
	if dl, hasDL := callCtx.Deadline(); hasDL {
		req.Header.Set(HeaderDeadlineMillis, strconv.FormatInt(dl.UnixMilli(), 10))
	}
	for k, v := range opts.Headers {
		req.Header.Set(k, v)
	}
	if c.cfg.Authenticator != nil {
		if err := c.cfg.Authenticator.SignRequest(req, bodyBytes); err != nil {
			return nil, ClassifyError(err, inst.ServiceName, path, tc.TraceID)
		}
	}

	started := time.Now()
	httpResp, err := c.httpClient.Do(req)
	dur := time.Since(started)
	if err != nil {
		c.telemetry.RecordEndpointCall(inst.ServiceName+":"+path, dur, true)
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return nil, &ContractError{
				Code:      CodeDeadlineExceeded,
				Message:   "downstream call timed out: " + err.Error(),
				Service:   inst.ServiceName,
				Endpoint:  path,
				Retryable: true,
				TraceID:   tc.TraceID,
				Cause:     context.DeadlineExceeded,
			}
		}
		if errors.Is(err, context.Canceled) || errors.Is(callCtx.Err(), context.Canceled) {
			return nil, &ContractError{
				Code:      CodeCanceled,
				Message:   "downstream call canceled",
				Service:   inst.ServiceName,
				Endpoint:  path,
				Retryable: false,
				TraceID:   tc.TraceID,
				Cause:     context.Canceled,
			}
		}
		return nil, &ContractError{
			Code:      CodeUnavailable,
			Message:   "transport error calling " + inst.Addr + ": " + err.Error(),
			Service:   inst.ServiceName,
			Endpoint:  path,
			Retryable: true,
			TraceID:   tc.TraceID,
			Cause:     err,
		}
	}
	defer httpResp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(httpResp.Body, c.cfg.MaxResponseBytes+1))
	if err != nil {
		c.telemetry.RecordEndpointCall(inst.ServiceName+":"+path, dur, true)
		return nil, &ContractError{
			Code:      CodeUnavailable,
			Message:   "failed reading response body: " + err.Error(),
			Service:   inst.ServiceName,
			Endpoint:  path,
			Retryable: true,
			TraceID:   tc.TraceID,
			Cause:     err,
		}
	}
	if int64(len(respBytes)) > c.cfg.MaxResponseBytes {
		c.telemetry.RecordEndpointCall(inst.ServiceName+":"+path, dur, true)
		return nil, &ContractError{
			Code:      CodeResourceExhausted,
			Message:   "downstream response exceeded MaxResponseBytes",
			Service:   inst.ServiceName,
			Endpoint:  path,
			Retryable: false,
			TraceID:   tc.TraceID,
		}
	}

	if httpResp.StatusCode >= 400 {
		c.telemetry.RecordEndpointCall(inst.ServiceName+":"+path, dur, true)
		var ce ContractError
		if json.Unmarshal(respBytes, &ce) == nil && ce.Code != "" {
			if ce.Service == "" {
				ce.Service = inst.ServiceName
			}
			if ce.Endpoint == "" {
				ce.Endpoint = path
			}
			return nil, &ce
		}
		retryable := httpResp.StatusCode == http.StatusTooManyRequests || httpResp.StatusCode >= 500
		code := CodeInternal
		switch httpResp.StatusCode {
		case http.StatusBadRequest:
			code = CodeInvalidArgument
		case http.StatusUnauthorized:
			code = CodeUnauthenticated
		case http.StatusForbidden:
			code = CodePermissionDenied
		case http.StatusNotFound:
			code = CodeNotFound
		case http.StatusConflict:
			code = CodeConflict
		case http.StatusNotAcceptable:
			code = CodeUnsupportedVersion
		case http.StatusTooManyRequests:
			code = CodeRateLimited
		case http.StatusServiceUnavailable:
			code = CodeUnavailable
		case http.StatusGatewayTimeout:
			code = CodeDeadlineExceeded
		}
		return nil, &ContractError{
			Code:      code,
			Message:   strings.TrimSpace(string(respBytes)),
			Service:   inst.ServiceName,
			Endpoint:  path,
			Retryable: retryable,
			TraceID:   tc.TraceID,
		}
	}

	c.telemetry.RecordEndpointCall(inst.ServiceName+":"+path, dur, false)
	hdrs := make(map[string]string, len(httpResp.Header))
	for k, vals := range httpResp.Header {
		if len(vals) > 0 {
			hdrs[k] = vals[0]
		}
	}
	return &Response{
		StatusCode:  httpResp.StatusCode,
		ContentType: httpResp.Header.Get("Content-Type"),
		Headers:     hdrs,
		Body:        respBytes,
	}, nil
}

// CallTyped invokes a typed JSON endpoint on serviceName and unmarshals the response into Resp.
func CallTyped[Req any, Resp any](ctx context.Context, c *Client, serviceName, method, path string, in Req, opts CallOptions) (Resp, error) {
	var zero Resp
	resp, err := c.Call(ctx, serviceName, method, path, in, opts)
	if err != nil {
		return zero, err
	}
	if resp == nil || len(bytes.TrimSpace(resp.Body)) == 0 {
		return zero, nil
	}
	var out Resp
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return zero, &ContractError{
			Code:     CodeInternal,
			Message:  "unmarshal typed response: " + err.Error(),
			Service:  serviceName,
			Endpoint: path,
		}
	}
	if val, ok := any(&out).(Validator); ok {
		if err := val.Validate(); err != nil {
			return zero, &ContractError{
				Code:     CodeInternal,
				Message:  "response failed contract validation: " + err.Error(),
				Service:  serviceName,
				Endpoint: path,
			}
		}
	}
	return out, nil
}

// CallStream invokes a streaming NDJSON endpoint on serviceName and delivers each frame to onFrame.
func (c *Client) CallStream(ctx context.Context, serviceName, method, path string, payload any, opts CallOptions, onFrame func(frame []byte) error) error {
	if onFrame == nil {
		return errors.New("microservice: onFrame callback is required")
	}
	svc := strings.TrimSpace(serviceName)
	candidates, err := c.resolver.Resolve(ctx, svc)
	if err != nil {
		return ClassifyError(err, svc, path, "")
	}
	inst, err := c.lb.Select(svc, candidates)
	if err != nil {
		return ClassifyError(err, svc, path, "")
	}
	inst.ActiveRequests.Add(1)
	defer inst.ActiveRequests.Add(-1)

	var bodyBytes []byte
	if payload != nil {
		raw, merr := json.Marshal(payload)
		if merr != nil {
			return merr
		}
		bodyBytes = raw
	}

	targetURL := strings.TrimRight(inst.Addr, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/x-ndjson")
	if opts.Version != "" {
		req.Header.Set(HeaderContractVersion, opts.Version)
	}
	if c.cfg.Authenticator != nil {
		_ = c.cfg.Authenticator.SignRequest(req, bodyBytes)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return ClassifyError(err, svc, path, "")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var ce ContractError
		if json.Unmarshal(raw, &ce) == nil && ce.Code != "" {
			return &ce
		}
		return &ContractError{Code: CodeUnavailable, Message: string(raw), Service: svc, Endpoint: path}
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		cp := make([]byte, len(line))
		copy(cp, line)
		if err := onFrame(cp); err != nil {
			return err
		}
	}
	return scanner.Err()
}
