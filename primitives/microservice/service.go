package microservice

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// LifecycleState represents the current execution state of a Service.
type LifecycleState string

const (
	StateCreated  LifecycleState = "created"
	StateStarting LifecycleState = "starting"
	StateRunning  LifecycleState = "running"
	StateDraining LifecycleState = "draining"
	StateStopped  LifecycleState = "stopped"
	StateFailed   LifecycleState = "failed"
)

// ErrorCode classifies distributed service errors across network and local boundaries.
type ErrorCode string

const (
	CodeOK                 ErrorCode = "OK"
	CodeInvalidArgument    ErrorCode = "INVALID_ARGUMENT"
	CodeUnauthenticated    ErrorCode = "UNAUTHENTICATED"
	CodePermissionDenied   ErrorCode = "PERMISSION_DENIED"
	CodeNotFound           ErrorCode = "NOT_FOUND"
	CodeConflict           ErrorCode = "CONFLICT"
	CodeUnsupportedVersion ErrorCode = "UNSUPPORTED_VERSION"
	CodeRateLimited        ErrorCode = "RATE_LIMITED"
	CodeResourceExhausted  ErrorCode = "RESOURCE_EXHAUSTED"
	CodeCanceled           ErrorCode = "CANCELED"
	CodeDeadlineExceeded   ErrorCode = "DEADLINE_EXCEEDED"
	CodeUnavailable        ErrorCode = "UNAVAILABLE"
	CodeInternal           ErrorCode = "INTERNAL"
)

// ContractError is the wire-serializable error contract exchanged between services.
type ContractError struct {
	Code      ErrorCode         `json:"code"`
	Message   string            `json:"message"`
	Service   string            `json:"service,omitempty"`
	Endpoint  string            `json:"endpoint,omitempty"`
	Retryable bool              `json:"retryable"`
	TraceID   string            `json:"trace_id,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
	Cause     error             `json:"-"`
}

func (e *ContractError) Error() string {
	if e == nil {
		return ""
	}
	if e.Service != "" && e.Endpoint != "" {
		return fmt.Sprintf("microservice [%s/%s] %s: %s", e.Service, e.Endpoint, e.Code, e.Message)
	}
	if e.Service != "" {
		return fmt.Sprintf("microservice [%s] %s: %s", e.Service, e.Code, e.Message)
	}
	return fmt.Sprintf("microservice %s: %s", e.Code, e.Message)
}

func (e *ContractError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// HTTPStatus maps the ErrorCode to its standard HTTP status code.
func (e *ContractError) HTTPStatus() int {
	if e == nil {
		return http.StatusOK
	}
	switch e.Code {
	case CodeInvalidArgument:
		return http.StatusBadRequest
	case CodeUnauthenticated:
		return http.StatusUnauthorized
	case CodePermissionDenied:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeConflict:
		return http.StatusConflict
	case CodeUnsupportedVersion:
		return http.StatusNotAcceptable
	case CodeRateLimited, CodeResourceExhausted:
		return http.StatusTooManyRequests
	case CodeCanceled:
		return 499
	case CodeDeadlineExceeded:
		return http.StatusGatewayTimeout
	case CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// NewContractError constructs a structured ContractError.
func NewContractError(code ErrorCode, message string, retryable bool) *ContractError {
	return &ContractError{
		Code:      code,
		Message:   message,
		Retryable: retryable,
	}
}

// ClassifyError converts an arbitrary error into a structured *ContractError.
func ClassifyError(err error, serviceName, endpointName, traceID string) *ContractError {
	if err == nil {
		return nil
	}
	var ce *ContractError
	if errors.As(err, &ce) {
		cp := *ce
		if cp.Service == "" {
			cp.Service = serviceName
		}
		if cp.Endpoint == "" {
			cp.Endpoint = endpointName
		}
		if cp.TraceID == "" {
			cp.TraceID = traceID
		}
		return &cp
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &ContractError{Code: CodeDeadlineExceeded, Message: "request deadline exceeded", Service: serviceName, Endpoint: endpointName, Retryable: true, TraceID: traceID, Cause: err}
	case errors.Is(err, context.Canceled):
		return &ContractError{Code: CodeCanceled, Message: "request canceled", Service: serviceName, Endpoint: endpointName, Retryable: false, TraceID: traceID, Cause: err}
	case errors.Is(err, ErrUnauthenticated), errors.Is(err, ErrClockSkewExceeded):
		return &ContractError{Code: CodeUnauthenticated, Message: err.Error(), Service: serviceName, Endpoint: endpointName, Retryable: false, TraceID: traceID, Cause: err}
	case errors.Is(err, ErrPermissionDenied), errors.Is(err, ErrReplayDetected):
		return &ContractError{Code: CodePermissionDenied, Message: err.Error(), Service: serviceName, Endpoint: endpointName, Retryable: false, TraceID: traceID, Cause: err}
	case errors.Is(err, ErrUnsupportedVersion):
		return &ContractError{Code: CodeUnsupportedVersion, Message: err.Error(), Service: serviceName, Endpoint: endpointName, Retryable: false, TraceID: traceID, Cause: err}
	case errors.Is(err, ErrBulkheadFull):
		return &ContractError{Code: CodeResourceExhausted, Message: err.Error(), Service: serviceName, Endpoint: endpointName, Retryable: true, TraceID: traceID, Cause: err}
	case errors.Is(err, ErrCircuitOpen), errors.Is(err, ErrNoHealthyEndpoints):
		return &ContractError{Code: CodeUnavailable, Message: err.Error(), Service: serviceName, Endpoint: endpointName, Retryable: true, TraceID: traceID, Cause: err}
	default:
		// Never leak raw internal stack details unless explicitly wrapped in ContractError
		return &ContractError{Code: CodeInternal, Message: err.Error(), Service: serviceName, Endpoint: endpointName, Retryable: false, TraceID: traceID, Cause: err}
	}
}

// Validator may be implemented by request or response structs to enforce contract invariants automatically.
type Validator interface {
	Validate() error
}

// EndpointSpec defines a versioned service endpoint contract.
type EndpointSpec struct {
	Name         string        `json:"name"`
	Method       string        `json:"method"`
	Path         string        `json:"path"`
	Version      string        `json:"version"` // Default: "v1"
	Idempotent   bool          `json:"idempotent"`
	RequireAuth  bool          `json:"require_auth"`
	MaxBodyBytes int64         `json:"max_body_bytes"`
	Timeout      time.Duration `json:"timeout"`
	Description  string        `json:"description,omitempty"`
}

// CallMetadata carries contextual metadata for an inbound or local endpoint invocation.
type CallMetadata struct {
	ServiceName     string            `json:"service_name"`
	EndpointName    string            `json:"endpoint_name"`
	ContractVersion string            `json:"contract_version"`
	IdempotencyKey  string            `json:"idempotency_key,omitempty"`
	Trace           TraceContext      `json:"trace"`
	Caller          ServicePrincipal  `json:"caller,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	IsLocalCall     bool              `json:"is_local_call"`
}

// Request represents a structured service request.
type Request struct {
	Metadata CallMetadata      `json:"metadata"`
	Body     []byte            `json:"body,omitempty"`
	Query    map[string]string `json:"query,omitempty"`
}

// DecodeJSON unmarshals r.Body into dst and invokes Validator.Validate() if dst implements Validator.
func (r *Request) DecodeJSON(dst any) error {
	if len(bytes.TrimSpace(r.Body)) == 0 {
		if v, ok := dst.(Validator); ok {
			if err := v.Validate(); err != nil {
				return &ContractError{Code: CodeInvalidArgument, Message: err.Error()}
			}
		}
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(r.Body))
	if err := dec.Decode(dst); err != nil {
		return &ContractError{Code: CodeInvalidArgument, Message: "invalid JSON request payload: " + err.Error()}
	}
	if v, ok := dst.(Validator); ok {
		if err := v.Validate(); err != nil {
			return &ContractError{Code: CodeInvalidArgument, Message: err.Error()}
		}
	}
	return nil
}

// Response represents a structured service response.
type Response struct {
	StatusCode  int               `json:"status_code"`
	ContentType string            `json:"content_type"`
	Headers     map[string]string `json:"headers,omitempty"`
	Body        []byte            `json:"body,omitempty"`
}

// NewJSONResponse serializes v as JSON and validates it if v implements Validator.
func NewJSONResponse(statusCode int, v any) (*Response, error) {
	if val, ok := v.(Validator); ok {
		if err := val.Validate(); err != nil {
			return nil, &ContractError{Code: CodeInternal, Message: "response contract validation failed: " + err.Error()}
		}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, &ContractError{Code: CodeInternal, Message: "marshal JSON response: " + err.Error()}
	}
	if statusCode <= 0 {
		statusCode = http.StatusOK
	}
	return &Response{
		StatusCode:  statusCode,
		ContentType: "application/json; charset=utf-8",
		Body:        raw,
	}, nil
}

// HandlerFunc handles a synchronous request-response endpoint invocation.
type HandlerFunc func(ctx context.Context, req *Request) (*Response, error)

// StreamWriter streams NDJSON items or raw frames to a caller with immediate flushing.
type StreamWriter struct {
	w       io.Writer
	flusher http.Flusher
	mu      sync.Mutex
}

// SendJSON encodes item as a single newline-delimited JSON (NDJSON) frame and flushes immediately.
func (sw *StreamWriter) SendJSON(item any) error {
	if val, ok := item.(Validator); ok {
		if err := val.Validate(); err != nil {
			return &ContractError{Code: CodeInternal, Message: "stream item validation failed: " + err.Error()}
		}
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if _, err := sw.w.Write(raw); err != nil {
		return err
	}
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
	return nil
}

// StreamHandlerFunc handles a server-streaming endpoint invocation.
type StreamHandlerFunc func(ctx context.Context, req *Request, stream *StreamWriter) error

type registeredEndpoint struct {
	spec          EndpointSpec
	handler       HandlerFunc
	streamHandler StreamHandlerFunc
}

// ServiceConfig configures a standalone or integrated microservice instance.
type ServiceConfig struct {
	ID                   string
	Name                 string
	Version              string
	Environment          string
	Zone                 string
	ListenAddr           string // Default "127.0.0.1:0" when started via Start(ctx)
	TLSConfig            *tls.Config
	Metadata             map[string]string
	DefaultMaxBodyBytes  int64
	DefaultTimeout       time.Duration
	MaxConcurrentIn      int // Inbound bulkhead limit (0 = unlimited)
	MaxWaitQueueIn       int
	Authenticator        *ServiceAuthenticator
	Authorizer           AuthorizerFunc
	Registry             ServiceRegistry
	HeartbeatInterval    time.Duration
	InstanceTTL          time.Duration
	InstanceWeight       int
	Telemetry            *TelemetryCollector
	Logger               *slog.Logger
	ShutdownDrainTimeout time.Duration
}

// Service represents a self-contained RawGo microservice with explicit lifecycle ownership,
// versioned endpoint contracts, inbound admission control, and native `http.Handler` compatibility.
type Service struct {
	cfg           ServiceConfig
	id            string
	state         atomic.Value // stores LifecycleState
	telemetry     *TelemetryCollector
	logger        *slog.Logger
	inboundBulk   *Bulkhead

	mu            sync.RWMutex
	byPathMethod  map[string]map[string]*registeredEndpoint // key: "METHOD /path" -> version -> endpoint
	byNameVersion map[string]map[string]*registeredEndpoint // key: endpointName -> version -> endpoint
	liveness      map[string]func(context.Context) error
	readiness     map[string]func(context.Context) error
	dependencies  map[string]func(context.Context) error

	// Cached idempotent responses (IdempotencyKey -> cached *Response)
	idemMu        sync.Mutex
	idemCache     map[string]*Response

	lifecycleMu   sync.Mutex
	listener      net.Listener
	httpServer    *http.Server
	hbStopCh      chan struct{}
	hbDoneCh      chan struct{}
	inFlightWg    sync.WaitGroup
}

// NewService constructs a Service without starting listeners or background goroutines.
func NewService(cfg ServiceConfig) (*Service, error) {
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		return nil, errors.New("microservice: ServiceConfig.Name is required")
	}
	if strings.TrimSpace(cfg.Version) == "" {
		cfg.Version = "v1"
	}
	if strings.TrimSpace(cfg.Environment) == "" {
		cfg.Environment = "production"
	}
	if strings.TrimSpace(cfg.Zone) == "" {
		cfg.Zone = "local"
	}
	if cfg.DefaultMaxBodyBytes <= 0 {
		cfg.DefaultMaxBodyBytes = 4 << 20 // 4 MiB default
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 15 * time.Second
	}
	if cfg.ShutdownDrainTimeout <= 0 {
		cfg.ShutdownDrainTimeout = 5 * time.Second
	}
	if cfg.InstanceWeight <= 0 {
		cfg.InstanceWeight = 1
	}
	if cfg.InstanceTTL <= 0 {
		cfg.InstanceTTL = 15 * time.Second
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 5 * time.Second
	}
	svcID := strings.TrimSpace(cfg.ID)
	if svcID == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		svcID = name + "-" + hex.EncodeToString(b[:])
	}
	tel := cfg.Telemetry
	if tel == nil {
		tel = NewTelemetryCollector()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = NewRedactingLogger(io.Discard, slog.LevelInfo)
	}
	var bulk *Bulkhead
	if cfg.MaxConcurrentIn > 0 {
		bulk = NewBulkhead(cfg.MaxConcurrentIn, cfg.MaxWaitQueueIn)
	}

	s := &Service{
		cfg:           cfg,
		id:            svcID,
		telemetry:     tel,
		logger:        logger,
		inboundBulk:   bulk,
		byPathMethod:  make(map[string]map[string]*registeredEndpoint),
		byNameVersion: make(map[string]map[string]*registeredEndpoint),
		liveness:      make(map[string]func(context.Context) error),
		readiness:     make(map[string]func(context.Context) error),
		dependencies:  make(map[string]func(context.Context) error),
		idemCache:     make(map[string]*Response),
	}
	s.state.Store(StateCreated)
	return s, nil
}

// ID returns the unique instance ID of this service.
func (s *Service) ID() string { return s.id }

// Name returns the logical service name.
func (s *Service) Name() string { return s.cfg.Name }

// Version returns the default service contract version.
func (s *Service) Version() string { return s.cfg.Version }

// State returns the current LifecycleState of the service.
func (s *Service) State() LifecycleState {
	if v := s.state.Load(); v != nil {
		return v.(LifecycleState)
	}
	return StateCreated
}

// Telemetry returns the service's TelemetryCollector.
func (s *Service) Telemetry() *TelemetryCollector { return s.telemetry }

// Addr returns the bound base URL (`http://host:port` or `https://host:port`) once Start(ctx) has succeeded.
func (s *Service) Addr() string {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.listener == nil {
		return ""
	}
	scheme := "http"
	if s.cfg.TLSConfig != nil {
		scheme = "https"
	}
	return scheme + "://" + s.listener.Addr().String()
}

// RegisterLivenessCheck registers a named health check evaluated on `/_ms/healthz`.
func (s *Service) RegisterLivenessCheck(name string, fn func(ctx context.Context) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		s.liveness[strings.TrimSpace(name)] = fn
	}
}

// RegisterReadinessCheck registers a named readiness check evaluated on `/_ms/readyz`.
func (s *Service) RegisterReadinessCheck(name string, fn func(ctx context.Context) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		s.readiness[strings.TrimSpace(name)] = fn
	}
}

// RegisterDependency registers an upstream dependency readiness check that must pass before the service is ready.
func (s *Service) RegisterDependency(name string, fn func(ctx context.Context) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		s.dependencies[strings.TrimSpace(name)] = fn
	}
}

// WaitForDependencies polls all registered dependency checks until all succeed or ctx expires.
func (s *Service) WaitForDependencies(ctx context.Context, pollInterval time.Duration) error {
	if pollInterval <= 0 {
		pollInterval = 20 * time.Millisecond
	}
	for {
		if err := s.checkDependencies(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

func (s *Service) checkDependencies(ctx context.Context) error {
	s.mu.RLock()
	deps := make(map[string]func(context.Context) error, len(s.dependencies))
	for k, v := range s.dependencies {
		deps[k] = v
	}
	s.mu.RUnlock()

	for name, fn := range deps {
		if err := fn(ctx); err != nil {
			return fmt.Errorf("dependency %q not ready: %w", name, err)
		}
	}
	return nil
}

func normalizeEndpointSpec(spec EndpointSpec, defaultVer string, defaultMaxBody int64, defaultTimeout time.Duration) (EndpointSpec, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Method = strings.ToUpper(strings.TrimSpace(spec.Method))
	if spec.Method == "" {
		spec.Method = http.MethodPost
	}
	spec.Path = strings.TrimSpace(spec.Path)
	if spec.Path == "" && spec.Name != "" {
		spec.Path = "/rpc/" + strings.TrimPrefix(spec.Name, "/")
	}
	if !strings.HasPrefix(spec.Path, "/") {
		spec.Path = "/" + spec.Path
	}
	if spec.Name == "" {
		spec.Name = strings.TrimPrefix(spec.Path, "/")
	}
	spec.Version = strings.TrimSpace(spec.Version)
	if spec.Version == "" {
		spec.Version = defaultVer
	}
	if spec.MaxBodyBytes <= 0 {
		spec.MaxBodyBytes = defaultMaxBody
	}
	if spec.Timeout <= 0 {
		spec.Timeout = defaultTimeout
	}
	if spec.Method == http.MethodGet || spec.Method == http.MethodHead || spec.Method == http.MethodPut || spec.Method == http.MethodDelete {
		spec.Idempotent = true
	}
	return spec, nil
}

// RegisterEndpoint registers a synchronous request-response endpoint on the service.
func (s *Service) RegisterEndpoint(spec EndpointSpec, handler HandlerFunc) error {
	if handler == nil {
		return errors.New("microservice: HandlerFunc cannot be nil")
	}
	norm, err := normalizeEndpointSpec(spec, s.cfg.Version, s.cfg.DefaultMaxBodyBytes, s.cfg.DefaultTimeout)
	if err != nil {
		return err
	}
	ep := &registeredEndpoint{spec: norm, handler: handler}

	s.mu.Lock()
	defer s.mu.Unlock()
	routeKey := norm.Method + " " + norm.Path
	if s.byPathMethod[routeKey] == nil {
		s.byPathMethod[routeKey] = make(map[string]*registeredEndpoint)
	}
	s.byPathMethod[routeKey][norm.Version] = ep

	if s.byNameVersion[norm.Name] == nil {
		s.byNameVersion[norm.Name] = make(map[string]*registeredEndpoint)
	}
	s.byNameVersion[norm.Name][norm.Version] = ep
	return nil
}

// RegisterTypedEndpoint registers a strongly-typed JSON endpoint handler with automatic request/response contract validation.
func RegisterTypedEndpoint[Req any, Resp any](s *Service, spec EndpointSpec, fn func(ctx context.Context, req Req, meta CallMetadata) (Resp, error)) error {
	if s == nil {
		return errors.New("microservice: Service is nil")
	}
	if fn == nil {
		return errors.New("microservice: typed handler function cannot be nil")
	}
	return s.RegisterEndpoint(spec, func(ctx context.Context, r *Request) (*Response, error) {
		var in Req
		if err := r.DecodeJSON(&in); err != nil {
			return nil, err
		}
		out, err := fn(ctx, in, r.Metadata)
		if err != nil {
			return nil, err
		}
		return NewJSONResponse(http.StatusOK, out)
	})
}

// RegisterStreamEndpoint registers a server-to-client streaming endpoint (`application/x-ndjson`).
func (s *Service) RegisterStreamEndpoint(spec EndpointSpec, handler StreamHandlerFunc) error {
	if handler == nil {
		return errors.New("microservice: StreamHandlerFunc cannot be nil")
	}
	norm, err := normalizeEndpointSpec(spec, s.cfg.Version, s.cfg.DefaultMaxBodyBytes, s.cfg.DefaultTimeout)
	if err != nil {
		return err
	}
	ep := &registeredEndpoint{spec: norm, streamHandler: handler}

	s.mu.Lock()
	defer s.mu.Unlock()
	routeKey := norm.Method + " " + norm.Path
	if s.byPathMethod[routeKey] == nil {
		s.byPathMethod[routeKey] = make(map[string]*registeredEndpoint)
	}
	s.byPathMethod[routeKey][norm.Version] = ep

	if s.byNameVersion[norm.Name] == nil {
		s.byNameVersion[norm.Name] = make(map[string]*registeredEndpoint)
	}
	s.byNameVersion[norm.Name][norm.Version] = ep
	return nil
}

// CallLocal invokes a registered endpoint in-process (for modular monoliths or hybrid deployments)
// while enforcing contract version matching, request/response validation, timeouts, bulkheads, and telemetry.
func (s *Service) CallLocal(ctx context.Context, endpointName, version string, payload any) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	state := s.State()
	if state == StateDraining || state == StateStopped || state == StateFailed {
		return nil, &ContractError{
			Code:      CodeUnavailable,
			Message:   fmt.Sprintf("service %q is in state %s", s.cfg.Name, state),
			Service:   s.cfg.Name,
			Endpoint:  endpointName,
			Retryable: true,
		}
	}
	ver := strings.TrimSpace(version)
	if ver == "" {
		ver = s.cfg.Version
	}

	s.mu.RLock()
	verMap := s.byNameVersion[strings.TrimSpace(endpointName)]
	var ep *registeredEndpoint
	if verMap != nil {
		ep = verMap[ver]
	}
	s.mu.RUnlock()

	tc, ok := TraceContextFromContext(ctx)
	if !ok {
		tc = NewTraceContext()
	} else {
		tc = tc.ChildSpan()
	}
	ctx = WithTraceContext(ctx, tc)

	if verMap == nil {
		return nil, &ContractError{Code: CodeNotFound, Message: fmt.Sprintf("unknown endpoint %q", endpointName), Service: s.cfg.Name, Endpoint: endpointName, TraceID: tc.TraceID}
	}
	if ep == nil || ep.handler == nil {
		return nil, &ContractError{Code: CodeUnsupportedVersion, Message: fmt.Sprintf("endpoint %q does not support version %q", endpointName, ver), Service: s.cfg.Name, Endpoint: endpointName, TraceID: tc.TraceID}
	}

	started := time.Now()
	s.telemetry.activeInFlight.Add(1)
	defer s.telemetry.activeInFlight.Add(-1)

	if s.inboundBulk != nil {
		release, err := s.inboundBulk.Acquire(ctx)
		if err != nil {
			s.telemetry.bulkheadRejectionsTotal.Add(1)
			ce := ClassifyError(err, s.cfg.Name, ep.spec.Name, tc.TraceID)
			s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), true)
			return nil, ce
		}
		defer release()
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
				return nil, &ContractError{Code: CodeInvalidArgument, Message: err.Error(), Service: s.cfg.Name, Endpoint: ep.spec.Name, TraceID: tc.TraceID}
			}
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, &ContractError{Code: CodeInvalidArgument, Message: err.Error(), Service: s.cfg.Name, Endpoint: ep.spec.Name, TraceID: tc.TraceID}
		}
		bodyBytes = raw
	}

	callCtx := ctx
	var cancel context.CancelFunc
	if ep.spec.Timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, ep.spec.Timeout)
		defer cancel()
	}

	req := &Request{
		Metadata: CallMetadata{
			ServiceName:     s.cfg.Name,
			EndpointName:    ep.spec.Name,
			ContractVersion: ver,
			Trace:           tc,
			IsLocalCall:     true,
		},
		Body: bodyBytes,
	}
	resp, err := ep.handler(callCtx, req)
	dur := time.Since(started)
	if err != nil {
		ce := ClassifyError(err, s.cfg.Name, ep.spec.Name, tc.TraceID)
		s.telemetry.RecordEndpointCall(ep.spec.Name, dur, true)
		return nil, ce
	}
	s.telemetry.RecordEndpointCall(ep.spec.Name, dur, false)
	if resp == nil {
		return nil, nil
	}
	return resp.Body, nil
}

// CallLocalTyped invokes a typed endpoint in-process and unmarshals the response into Resp.
func CallLocalTyped[Req any, Resp any](ctx context.Context, s *Service, endpointName, version string, in Req) (Resp, error) {
	var zero Resp
	raw, err := s.CallLocal(ctx, endpointName, version, in)
	if err != nil {
		return zero, err
	}
	if len(raw) == 0 {
		return zero, nil
	}
	var out Resp
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, &ContractError{Code: CodeInternal, Message: "unmarshal local response: " + err.Error(), Service: s.Name(), Endpoint: endpointName}
	}
	return out, nil
}

// ServeHTTP implements `http.Handler` for the microservice.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Built-in diagnostic endpoints
	switch r.URL.Path {
	case "/_ms/healthz":
		s.handleLiveness(w, r)
		return
	case "/_ms/readyz":
		s.handleReadiness(w, r)
		return
	case "/_ms/info":
		s.handleInfo(w, r)
		return
	case "/_ms/metrics":
		s.handleMetrics(w, r)
		return
	}

	// Parse or create W3C TraceContext
	var tc TraceContext
	if rawTP := r.Header.Get(HeaderTraceParent); rawTP != "" {
		if parsed, err := ParseTraceParent(rawTP); err == nil {
			tc = parsed.ChildSpan()
		} else {
			tc = NewTraceContext()
		}
	} else {
		tc = NewTraceContext()
	}
	if reqID := strings.TrimSpace(r.Header.Get(HeaderRequestID)); reqID != "" {
		tc.RequestID = reqID
	}
	if corrID := strings.TrimSpace(r.Header.Get(HeaderCorrelationID)); corrID != "" {
		tc.CorrelationID = corrID
	}
	w.Header().Set(HeaderTraceParent, tc.TraceParent())
	w.Header().Set(HeaderRequestID, tc.RequestID)
	w.Header().Set(HeaderCorrelationID, tc.CorrelationID)

	// Reject new requests when service is draining or stopped
	st := s.State()
	if st == StateDraining || st == StateStopped || st == StateFailed {
		s.writeContractError(w, &ContractError{
			Code:      CodeUnavailable,
			Message:   fmt.Sprintf("service %q is %s", s.cfg.Name, st),
			Service:   s.cfg.Name,
			Retryable: true,
			TraceID:   tc.TraceID,
		})
		return
	}

	s.inFlightWg.Add(1)
	defer s.inFlightWg.Done()
	s.telemetry.activeInFlight.Add(1)
	defer s.telemetry.activeInFlight.Add(-1)

	routeKey := strings.ToUpper(r.Method) + " " + r.URL.Path
	wantVer := strings.TrimSpace(r.Header.Get(HeaderContractVersion))
	if wantVer == "" {
		wantVer = strings.TrimSpace(r.Header.Get("Accept-Version"))
	}
	if wantVer == "" {
		wantVer = s.cfg.Version
	}

	s.mu.RLock()
	verMap := s.byPathMethod[routeKey]
	var ep *registeredEndpoint
	if verMap != nil {
		ep = verMap[wantVer]
	}
	s.mu.RUnlock()

	if verMap == nil {
		s.writeContractError(w, &ContractError{
			Code:    CodeNotFound,
			Message: fmt.Sprintf("route %s not found on service %s", routeKey, s.cfg.Name),
			Service: s.cfg.Name,
			TraceID: tc.TraceID,
		})
		return
	}
	if ep == nil {
		s.writeContractError(w, &ContractError{
			Code:    CodeUnsupportedVersion,
			Message: fmt.Sprintf("contract version %q is not supported for %s", wantVer, routeKey),
			Service: s.cfg.Name,
			TraceID: tc.TraceID,
		})
		return
	}

	started := time.Now()
	ctx := WithTraceContext(r.Context(), tc)

	// Propagate remaining upstream deadline if header is present
	if dlStr := strings.TrimSpace(r.Header.Get(HeaderDeadlineMillis)); dlStr != "" {
		if dlMillis, err := strconv.ParseInt(dlStr, 10, 64); err == nil {
			dlTime := time.UnixMilli(dlMillis)
			if time.Until(dlTime) <= 0 {
				s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), true)
				s.writeContractError(w, &ContractError{
					Code:      CodeDeadlineExceeded,
					Message:   "upstream deadline already expired before execution",
					Service:   s.cfg.Name,
					Endpoint:  ep.spec.Name,
					Retryable: true,
					TraceID:   tc.TraceID,
				})
				return
			}
			var dlCancel context.CancelFunc
			ctx, dlCancel = context.WithDeadline(ctx, dlTime)
			defer dlCancel()
		}
	}
	if ep.spec.Timeout > 0 {
		var toCancel context.CancelFunc
		ctx, toCancel = context.WithTimeout(ctx, ep.spec.Timeout)
		defer toCancel()
	}

	// Inbound Bulkhead admission control
	if s.inboundBulk != nil {
		release, err := s.inboundBulk.Acquire(ctx)
		if err != nil {
			s.telemetry.bulkheadRejectionsTotal.Add(1)
			ce := ClassifyError(err, s.cfg.Name, ep.spec.Name, tc.TraceID)
			s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), true)
			s.writeContractError(w, ce)
			return
		}
		defer release()
	}

	// Read bounded request body
	maxBytes := ep.spec.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = s.cfg.DefaultMaxBodyBytes
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), true)
		s.writeContractError(w, &ContractError{
			Code:     CodeInvalidArgument,
			Message:  "failed to read request body",
			Service:  s.cfg.Name,
			Endpoint: ep.spec.Name,
			TraceID:  tc.TraceID,
		})
		return
	}
	if int64(len(bodyBytes)) > maxBytes {
		s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), true)
		s.writeContractError(w, &ContractError{
			Code:     CodeInvalidArgument,
			Message:  fmt.Sprintf("request body exceeds maximum allowed size of %d bytes", maxBytes),
			Service:  s.cfg.Name,
			Endpoint: ep.spec.Name,
			TraceID:  tc.TraceID,
		})
		return
	}

	// Authenticate & authorize service caller when required or when Authenticator is configured
	var caller ServicePrincipal
	if ep.spec.RequireAuth || s.cfg.Authenticator != nil {
		p, aerr := s.cfg.Authenticator.VerifyRequest(r, bodyBytes)
		if aerr != nil {
			if errors.Is(aerr, ErrReplayDetected) {
				s.telemetry.replayBlocksTotal.Add(1)
			} else {
				s.telemetry.authFailuresTotal.Add(1)
			}
			ce := ClassifyError(aerr, s.cfg.Name, ep.spec.Name, tc.TraceID)
			s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), true)
			s.writeContractError(w, ce)
			return
		}
		caller = p
		ctx = WithServicePrincipal(ctx, caller)
		authorizer := s.cfg.Authorizer
		if authorizer == nil && s.cfg.Authenticator != nil {
			authorizer = s.cfg.Authenticator.cfg.Authorizer
		}
		if authorizer != nil {
			if err := authorizer(ctx, caller, ep.spec.Name); err != nil {
				s.telemetry.authFailuresTotal.Add(1)
				s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), true)
				s.writeContractError(w, &ContractError{
					Code:     CodePermissionDenied,
					Message:  err.Error(),
					Service:  s.cfg.Name,
					Endpoint: ep.spec.Name,
					TraceID:  tc.TraceID,
				})
				return
			}
		}
	}

	// Check idempotency cache if Idempotency-Key header is provided
	idemKey := strings.TrimSpace(r.Header.Get(HeaderIdempotencyKey))
	if idemKey != "" && ep.streamHandler == nil {
		cacheKey := ep.spec.Name + ":" + wantVer + ":" + idemKey
		s.idemMu.Lock()
		cachedResp, found := s.idemCache[cacheKey]
		s.idemMu.Unlock()
		if found && cachedResp != nil {
			w.Header().Set("X-Idempotent-Replayed", "true")
			s.writeResponse(w, wantVer, cachedResp)
			s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), false)
			return
		}
	}

	hdrMap := make(map[string]string, len(r.Header))
	for k, vals := range r.Header {
		if len(vals) > 0 {
			hdrMap[k] = vals[0]
		}
	}
	qMap := make(map[string]string, len(r.URL.Query()))
	for k, vals := range r.URL.Query() {
		if len(vals) > 0 {
			qMap[k] = vals[0]
		}
	}

	reqObj := &Request{
		Metadata: CallMetadata{
			ServiceName:     s.cfg.Name,
			EndpointName:    ep.spec.Name,
			ContractVersion: wantVer,
			IdempotencyKey:  idemKey,
			Trace:           tc,
			Caller:          caller,
			Headers:         hdrMap,
		},
		Body:  bodyBytes,
		Query: qMap,
	}

	// Execute streaming or request-response handler
	if ep.streamHandler != nil {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set(HeaderContractVersion, wantVer)
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		sw := &StreamWriter{w: w, flusher: flusher}
		err := ep.streamHandler(ctx, reqObj, sw)
		s.telemetry.RecordEndpointCall(ep.spec.Name, time.Since(started), err != nil)
		return
	}

	respObj, herr := ep.handler(ctx, reqObj)
	dur := time.Since(started)
	if herr != nil {
		ce := ClassifyError(herr, s.cfg.Name, ep.spec.Name, tc.TraceID)
		s.telemetry.RecordEndpointCall(ep.spec.Name, dur, true)
		s.writeContractError(w, ce)
		return
	}
	if respObj == nil {
		respObj = &Response{StatusCode: http.StatusNoContent}
	}
	if idemKey != "" {
		cacheKey := ep.spec.Name + ":" + wantVer + ":" + idemKey
		s.idemMu.Lock()
		if len(s.idemCache) >= 4096 {
			s.idemCache = make(map[string]*Response)
		}
		s.idemCache[cacheKey] = respObj
		s.idemMu.Unlock()
	}
	s.telemetry.RecordEndpointCall(ep.spec.Name, dur, false)
	s.writeResponse(w, wantVer, respObj)
}

func (s *Service) writeResponse(w http.ResponseWriter, ver string, resp *Response) {
	for k, v := range resp.Headers {
		w.Header().Set(k, v)
	}
	ct := resp.ContentType
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set(HeaderContractVersion, ver)
	code := resp.StatusCode
	if code <= 0 {
		code = http.StatusOK
	}
	w.WriteHeader(code)
	if len(resp.Body) > 0 {
		_, _ = w.Write(resp.Body)
	}
}

func (s *Service) writeContractError(w http.ResponseWriter, ce *ContractError) {
	if ce == nil {
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(ce.HTTPStatus())
	_ = json.NewEncoder(w).Encode(ce)
}

func (s *Service) handleLiveness(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	checks := make(map[string]func(context.Context) error, len(s.liveness))
	for k, v := range s.liveness {
		checks[k] = v
	}
	s.mu.RUnlock()

	results := make(map[string]string, len(checks))
	healthy := s.State() != StateFailed
	for name, fn := range checks {
		if err := fn(r.Context()); err != nil {
			healthy = false
			results[name] = err.Error()
		} else {
			results[name] = "ok"
		}
	}
	status := http.StatusOK
	if !healthy {
		status = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"service": s.cfg.Name,
		"id":      s.id,
		"state":   s.State(),
		"healthy": healthy,
		"checks":  results,
	})
}

func (s *Service) handleReadiness(w http.ResponseWriter, r *http.Request) {
	st := s.State()
	ready := st == StateRunning || st == StateCreated
	s.mu.RLock()
	checks := make(map[string]func(context.Context) error, len(s.readiness)+len(s.dependencies))
	for k, v := range s.readiness {
		checks["readiness:"+k] = v
	}
	for k, v := range s.dependencies {
		checks["dependency:"+k] = v
	}
	s.mu.RUnlock()

	results := make(map[string]string, len(checks))
	for name, fn := range checks {
		if err := fn(r.Context()); err != nil {
			ready = false
			results[name] = err.Error()
		} else {
			results[name] = "ok"
		}
	}
	status := http.StatusOK
	if !ready {
		status = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"service": s.cfg.Name,
		"id":      s.id,
		"state":   st,
		"ready":   ready,
		"checks":  results,
	})
}

func (s *Service) handleInfo(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	var specs []EndpointSpec
	for _, verMap := range s.byNameVersion {
		for _, ep := range verMap {
			specs = append(specs, ep.spec)
		}
	}
	s.mu.RUnlock()
	sort.Slice(specs, func(i, j int) bool {
		if specs[i].Name == specs[j].Name {
			return specs[i].Version < specs[j].Version
		}
		return specs[i].Name < specs[j].Name
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":          s.id,
		"name":        s.cfg.Name,
		"version":     s.cfg.Version,
		"environment": s.cfg.Environment,
		"zone":        s.cfg.Zone,
		"state":       s.State(),
		"endpoints":   specs,
	})
}

func (s *Service) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.Header.Get("Accept"), "text/plain") || r.URL.Query().Get("format") == "prometheus" {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = io.WriteString(w, s.telemetry.PrometheusText(s.cfg.Name))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(s.telemetry.Snapshot())
}

// Start verifies dependencies, binds the HTTP/TLS listener, registers the instance in the
// configured ServiceRegistry, and transitions the service to `StateRunning`.
func (s *Service) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	cur := s.State()
	if cur == StateRunning {
		return nil
	}
	if cur == StateStopped || cur == StateDraining {
		return errors.New("microservice: cannot restart a stopped service instance")
	}
	s.state.Store(StateStarting)

	if err := s.checkDependencies(ctx); err != nil {
		s.state.Store(StateFailed)
		return err
	}

	addr := strings.TrimSpace(s.cfg.ListenAddr)
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.state.Store(StateFailed)
		return err
	}
	if s.cfg.TLSConfig != nil {
		ln = tls.NewListener(ln, s.cfg.TLSConfig.Clone())
	}
	s.listener = ln
	s.httpServer = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		_ = s.httpServer.Serve(ln)
	}()

	scheme := "http"
	if s.cfg.TLSConfig != nil {
		scheme = "https"
	}
	boundURL := scheme + "://" + ln.Addr().String()

	if s.cfg.Registry != nil {
		inst := &EndpointInstance{
			ID:          s.id,
			ServiceName: s.cfg.Name,
			Version:     s.cfg.Version,
			Addr:        boundURL,
			Weight:      s.cfg.InstanceWeight,
			Healthy:     true,
			Zone:        s.cfg.Zone,
			Metadata:    s.cfg.Metadata,
			TTL:         s.cfg.InstanceTTL,
		}
		if err := s.cfg.Registry.Register(ctx, inst); err != nil {
			_ = ln.Close()
			s.listener = nil
			s.state.Store(StateFailed)
			return err
		}
		s.hbStopCh = make(chan struct{})
		s.hbDoneCh = make(chan struct{})
		go s.heartbeatLoop(s.hbStopCh, s.hbDoneCh)
	}

	s.state.Store(StateRunning)
	s.logger.InfoContext(ctx, "microservice started",
		slog.String("service", s.cfg.Name),
		slog.String("id", s.id),
		slog.String("addr", boundURL),
	)
	return nil
}

func (s *Service) heartbeatLoop(stopCh <-chan struct{}, doneCh chan<- struct{}) {
	defer close(doneCh)
	ticker := time.NewTicker(s.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			if s.cfg.Registry != nil {
				_ = s.cfg.Registry.Heartbeat(context.Background(), s.cfg.Name, s.id)
			}
		}
	}
}

// Shutdown transitions the service to `StateDraining`, deregisters it from the ServiceRegistry,
// waits for in-flight requests to drain, and closes the listener cleanly.
func (s *Service) Shutdown(ctx context.Context) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	cur := s.State()
	if cur == StateStopped {
		return nil
	}
	s.state.Store(StateDraining)

	if s.hbStopCh != nil {
		close(s.hbStopCh)
		<-s.hbDoneCh
		s.hbStopCh = nil
	}
	if s.cfg.Registry != nil {
		_ = s.cfg.Registry.Deregister(ctx, s.cfg.Name, s.id)
	}

	var shutErr error
	if s.httpServer != nil {
		shutCtx := ctx
		if shutCtx == nil {
			var cancel context.CancelFunc
			shutCtx, cancel = context.WithTimeout(context.Background(), s.cfg.ShutdownDrainTimeout)
			defer cancel()
		}
		if err := s.httpServer.Shutdown(shutCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			shutErr = err
		}
	}

	// Wait for any remaining local or HTTP in-flight handlers
	done := make(chan struct{})
	go func() {
		s.inFlightWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		if shutErr == nil {
			shutErr = ctx.Err()
		}
	}

	s.state.Store(StateStopped)
	s.logger.InfoContext(ctx, "microservice stopped",
		slog.String("service", s.cfg.Name),
		slog.String("id", s.id),
	)
	return shutErr
}
