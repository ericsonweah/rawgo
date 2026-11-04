package microservice

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Sentinel security and protocol errors.
var (
	ErrUnauthenticated      = errors.New("microservice: unauthenticated service request")
	ErrPermissionDenied     = errors.New("microservice: service permission denied")
	ErrReplayDetected       = errors.New("microservice: replayed request nonce detected")
	ErrClockSkewExceeded    = errors.New("microservice: request timestamp outside allowed clock skew")
	ErrInvalidTraceParent   = errors.New("microservice: invalid W3C traceparent header")
	ErrUnsupportedVersion   = errors.New("microservice: unsupported contract version")
	ErrCircuitOpen          = errors.New("microservice: circuit breaker is open")
	ErrBulkheadFull         = errors.New("microservice: bulkhead concurrency limit exceeded")
	ErrRetryBudgetExhausted = errors.New("microservice: retry budget exhausted")
	ErrNoHealthyEndpoints   = errors.New("microservice: no healthy service endpoints available")
)

// Standard HTTP headers used for metadata, tracing, versioning, and service authentication.
const (
	HeaderTraceParent     = "traceparent"
	HeaderRequestID       = "X-Request-ID"
	HeaderCorrelationID   = "X-Correlation-ID"
	HeaderContractVersion = "X-Service-Contract-Version"
	HeaderIdempotencyKey  = "X-Idempotency-Key"
	HeaderDeadlineMillis  = "X-Deadline-Unix-Milli"
	HeaderCallerService   = "X-RawGo-Service-ID"
	HeaderAuthTimestamp   = "X-RawGo-Timestamp"
	HeaderAuthNonce       = "X-RawGo-Nonce"
	HeaderAuthSignature   = "X-RawGo-Signature"
)

// ============================================================================
// W3C Trace Context & Correlation Propagation
// ============================================================================

// TraceContext holds W3C traceparent and correlation identifiers.
type TraceContext struct {
	TraceID       string `json:"trace_id"`
	SpanID        string `json:"span_id"`
	ParentSpanID  string `json:"parent_span_id,omitempty"`
	Flags         byte   `json:"flags"`
	RequestID     string `json:"request_id,omitempty"`
	CorrelationID string `json:"correlation_id,omitempty"`
}

type traceCtxKey struct{}

// WithTraceContext attaches tc to ctx.
func WithTraceContext(ctx context.Context, tc TraceContext) context.Context {
	return context.WithValue(ctx, traceCtxKey{}, tc)
}

// TraceContextFromContext extracts a TraceContext from ctx if present.
func TraceContextFromContext(ctx context.Context) (TraceContext, bool) {
	if ctx == nil {
		return TraceContext{}, false
	}
	tc, ok := ctx.Value(traceCtxKey{}).(TraceContext)
	return tc, ok
}

// NewTraceContext generates a new root W3C TraceContext.
func NewTraceContext() TraceContext {
	var buf [24]byte
	_, _ = rand.Read(buf[:])
	traceID := hex.EncodeToString(buf[:16])
	spanID := hex.EncodeToString(buf[16:24])
	return TraceContext{
		TraceID:       traceID,
		SpanID:        spanID,
		Flags:         0x01,
		RequestID:     "req_" + spanID,
		CorrelationID: traceID,
	}
}

// ChildSpan creates a new child TraceContext preserving TraceID and CorrelationID.
func (tc TraceContext) ChildSpan() TraceContext {
	if len(tc.TraceID) != 32 {
		return NewTraceContext()
	}
	var spanBuf [8]byte
	_, _ = rand.Read(spanBuf[:])
	newSpan := hex.EncodeToString(spanBuf[:])
	reqID := tc.RequestID
	if reqID == "" {
		reqID = "req_" + newSpan
	}
	corrID := tc.CorrelationID
	if corrID == "" {
		corrID = tc.TraceID
	}
	return TraceContext{
		TraceID:       tc.TraceID,
		SpanID:        newSpan,
		ParentSpanID:  tc.SpanID,
		Flags:         tc.Flags,
		RequestID:     reqID,
		CorrelationID: corrID,
	}
}

// TraceParent formats the W3C traceparent header (`00-<trace-id>-<span-id>-<flags>`).
func (tc TraceContext) TraceParent() string {
	traceID := tc.TraceID
	if len(traceID) != 32 {
		traceID = "00000000000000000000000000000001"
	}
	spanID := tc.SpanID
	if len(spanID) != 16 {
		spanID = "0000000000000001"
	}
	return fmt.Sprintf("00-%s-%s-%02x", traceID, spanID, tc.Flags)
}

// ParseTraceParent parses a W3C `traceparent` header string.
func ParseTraceParent(raw string) (TraceContext, error) {
	parts := strings.Split(strings.TrimSpace(raw), "-")
	if len(parts) != 4 || parts[0] != "00" {
		return TraceContext{}, ErrInvalidTraceParent
	}
	traceID := strings.ToLower(parts[1])
	spanID := strings.ToLower(parts[2])
	if len(traceID) != 32 || len(spanID) != 16 {
		return TraceContext{}, ErrInvalidTraceParent
	}
	if traceID == "00000000000000000000000000000000" || spanID == "0000000000000000" {
		return TraceContext{}, ErrInvalidTraceParent
	}
	if _, err := hex.DecodeString(traceID); err != nil {
		return TraceContext{}, ErrInvalidTraceParent
	}
	if _, err := hex.DecodeString(spanID); err != nil {
		return TraceContext{}, ErrInvalidTraceParent
	}
	flagBytes, err := hex.DecodeString(parts[3])
	if err != nil || len(flagBytes) != 1 {
		return TraceContext{}, ErrInvalidTraceParent
	}
	return TraceContext{
		TraceID:       traceID,
		SpanID:        spanID,
		Flags:         flagBytes[0],
		CorrelationID: traceID,
	}, nil
}

// ============================================================================
// Distributed Security: Service Identity, HMAC Keyring, Replay Guard & mTLS
// ============================================================================

// ServicePrincipal represents an authenticated calling service identity.
type ServicePrincipal struct {
	ServiceID  string            `json:"service_id"`
	AuthMethod string            `json:"auth_method"` // "hmac", "mtls", "mtls+hmac"
	SPIFFEID   string            `json:"spiffe_id,omitempty"`
	CommonName string            `json:"common_name,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type principalCtxKey struct{}

// WithServicePrincipal attaches p to ctx.
func WithServicePrincipal(ctx context.Context, p ServicePrincipal) context.Context {
	return context.WithValue(ctx, principalCtxKey{}, p)
}

// ServicePrincipalFromContext retrieves the authenticated ServicePrincipal from ctx.
func ServicePrincipalFromContext(ctx context.Context) (ServicePrincipal, bool) {
	if ctx == nil {
		return ServicePrincipal{}, false
	}
	p, ok := ctx.Value(principalCtxKey{}).(ServicePrincipal)
	return p, ok
}

// AuthorizerFunc evaluates whether an authenticated ServicePrincipal is allowed to invoke endpointName.
type AuthorizerFunc func(ctx context.Context, caller ServicePrincipal, endpointName string) error

// ServiceAuthConfig configures HMAC-SHA256 service-to-service authentication and replay protection.
type ServiceAuthConfig struct {
	ServiceID       string
	PrimarySecret   []byte
	PreviousSecrets [][]byte
	MaxClockSkew    time.Duration
	MaxNonces       int
	AllowedServices []string // Optional allowlist of calling ServiceIDs
	Authorizer      AuthorizerFunc
	Now             func() time.Time
}

// ServiceAuthenticator signs outbound service requests and verifies inbound requests
// with constant-time HMAC-SHA256 keyring verification and bounded nonce replay detection.
type ServiceAuthenticator struct {
	cfg       ServiceAuthConfig
	allowed   map[string]struct{}
	mu        sync.Mutex
	nonces    map[string]time.Time
	nonceList []string
}

// NewServiceAuthenticator constructs a ServiceAuthenticator.
func NewServiceAuthenticator(cfg ServiceAuthConfig) (*ServiceAuthenticator, error) {
	if len(cfg.PrimarySecret) < 16 {
		return nil, errors.New("microservice: ServiceAuthConfig.PrimarySecret must be at least 16 bytes")
	}
	if cfg.MaxClockSkew <= 0 {
		cfg.MaxClockSkew = 2 * time.Minute
	}
	if cfg.MaxNonces <= 0 {
		cfg.MaxNonces = 16384
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	allowed := make(map[string]struct{}, len(cfg.AllowedServices))
	for _, s := range cfg.AllowedServices {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}
	return &ServiceAuthenticator{
		cfg:       cfg,
		allowed:   allowed,
		nonces:    make(map[string]time.Time, 256),
		nonceList: make([]string, 0, 256),
	}, nil
}

// SignRequest signs an outbound HTTP request with caller identity, timestamp, random nonce, and body digest.
func (sa *ServiceAuthenticator) SignRequest(req *http.Request, bodyBytes []byte) error {
	if sa == nil || req == nil {
		return nil
	}
	svcID := strings.TrimSpace(sa.cfg.ServiceID)
	if svcID == "" {
		svcID = "anonymous-service"
	}
	ts := strconv.FormatInt(sa.cfg.Now().UTC().Unix(), 10)
	var nonceBytes [12]byte
	_, _ = rand.Read(nonceBytes[:])
	nonce := hex.EncodeToString(nonceBytes[:])

	sig := computeServiceHMAC(sa.cfg.PrimarySecret, svcID, req.Method, req.URL.RequestURI(), ts, nonce, bodyBytes)
	req.Header.Set(HeaderCallerService, svcID)
	req.Header.Set(HeaderAuthTimestamp, ts)
	req.Header.Set(HeaderAuthNonce, nonce)
	req.Header.Set(HeaderAuthSignature, sig)
	return nil
}

// VerifyRequest authenticates an inbound HTTP request via HMAC signature and/or verified mTLS peer certificate.
func (sa *ServiceAuthenticator) VerifyRequest(r *http.Request, bodyBytes []byte) (ServicePrincipal, error) {
	var principal ServicePrincipal
	hasMTLS := false
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		leaf := r.TLS.PeerCertificates[0]
		hasMTLS = true
		principal.CommonName = leaf.Subject.CommonName
		principal.ServiceID = leaf.Subject.CommonName
		principal.AuthMethod = "mtls"
		for _, uri := range leaf.URIs {
			if uri.Scheme == "spiffe" {
				principal.SPIFFEID = uri.String()
				if parts := strings.Split(uri.Path, "/"); len(parts) > 0 {
					last := parts[len(parts)-1]
					if last != "" {
						principal.ServiceID = last
					}
				}
				break
			}
		}
	}

	if sa == nil {
		if hasMTLS {
			return principal, nil
		}
		return ServicePrincipal{}, ErrUnauthenticated
	}

	callerID := strings.TrimSpace(r.Header.Get(HeaderCallerService))
	tsStr := strings.TrimSpace(r.Header.Get(HeaderAuthTimestamp))
	nonce := strings.TrimSpace(r.Header.Get(HeaderAuthNonce))
	sigHex := strings.TrimSpace(r.Header.Get(HeaderAuthSignature))

	if callerID == "" || tsStr == "" || nonce == "" || sigHex == "" {
		return ServicePrincipal{}, ErrUnauthenticated
	}
	if len(sa.allowed) > 0 {
		if _, ok := sa.allowed[callerID]; !ok {
			return ServicePrincipal{}, fmt.Errorf("%w: caller %q not in allowlist", ErrPermissionDenied, callerID)
		}
	}

	tsSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ServicePrincipal{}, ErrUnauthenticated
	}
	now := sa.cfg.Now().UTC()
	reqTime := time.Unix(tsSec, 0).UTC()
	skew := now.Sub(reqTime)
	if skew < 0 {
		skew = -skew
	}
	if skew > sa.cfg.MaxClockSkew {
		return ServicePrincipal{}, ErrClockSkewExceeded
	}

	// Constant-time verification against PrimarySecret and PreviousSecrets
	validSig := false
	allSecrets := append([][]byte{sa.cfg.PrimarySecret}, sa.cfg.PreviousSecrets...)
	for _, sec := range allSecrets {
		if len(sec) == 0 {
			continue
		}
		expectedHex := computeServiceHMAC(sec, callerID, r.Method, r.URL.RequestURI(), tsStr, nonce, bodyBytes)
		if hmac.Equal([]byte(sigHex), []byte(expectedHex)) {
			validSig = true
			break
		}
	}
	if !validSig {
		return ServicePrincipal{}, ErrUnauthenticated
	}

	// Nonce replay check
	nonceKey := callerID + ":" + nonce
	sa.mu.Lock()
	if exp, exists := sa.nonces[nonceKey]; exists && now.Before(exp) {
		sa.mu.Unlock()
		return ServicePrincipal{}, ErrReplayDetected
	}
	// Evict expired or oldest nonces if capacity reached
	if len(sa.nonces) >= sa.cfg.MaxNonces {
		cutoff := now
		newList := sa.nonceList[:0]
		for _, k := range sa.nonceList {
			if exp, ok := sa.nonces[k]; ok && now.Before(exp) {
				newList = append(newList, k)
			} else {
				delete(sa.nonces, k)
			}
		}
		sa.nonceList = newList
		if len(sa.nonces) >= sa.cfg.MaxNonces && len(sa.nonceList) > 0 {
			oldest := sa.nonceList[0]
			sa.nonceList = sa.nonceList[1:]
			delete(sa.nonces, oldest)
		}
		_ = cutoff
	}
	sa.nonces[nonceKey] = now.Add(sa.cfg.MaxClockSkew * 2)
	sa.nonceList = append(sa.nonceList, nonceKey)
	sa.mu.Unlock()

	principal.ServiceID = callerID
	if hasMTLS {
		principal.AuthMethod = "mtls+hmac"
	} else {
		principal.AuthMethod = "hmac"
	}
	return principal, nil
}

func computeServiceHMAC(secret []byte, serviceID, method, requestURI, ts, nonce string, body []byte) string {
	bodySum := sha256.Sum256(body)
	mac := hmac.New(sha256.New, secret)
	_, _ = io.WriteString(mac, serviceID)
	_, _ = io.WriteString(mac, "\n")
	_, _ = io.WriteString(mac, strings.ToUpper(method))
	_, _ = io.WriteString(mac, "\n")
	_, _ = io.WriteString(mac, requestURI)
	_, _ = io.WriteString(mac, "\n")
	_, _ = io.WriteString(mac, ts)
	_, _ = io.WriteString(mac, "\n")
	_, _ = io.WriteString(mac, nonce)
	_, _ = io.WriteString(mac, "\n")
	_, _ = io.WriteString(mac, hex.EncodeToString(bodySum[:]))
	return hex.EncodeToString(mac.Sum(nil))
}

// GenerateSelfSignedServiceCert generates an in-memory Ed25519 X.509 certificate and CertPool
// with SANs for localhost (`127.0.0.1`, `::1`), `serviceName`, and `spiffe://rawgo.local/service/<serviceName>`.
func GenerateSelfSignedServiceCert(serviceName string, validFor time.Duration) (tls.Certificate, *x509.CertPool, error) {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = "rawgo-service"
	}
	if validFor <= 0 {
		validFor = 24 * time.Hour
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	spiffeURI, _ := url.Parse("spiffe://rawgo.local/service/" + url.PathEscape(serviceName))
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   serviceName,
			Organization: []string{"RawGo Microservice"},
		},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(validFor),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost", serviceName},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	if spiffeURI != nil {
		tmpl.URIs = []*url.URL{spiffeURI}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	parsedCert, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsedCert)
	tlsCert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
		Leaf:        parsedCert,
	}
	return tlsCert, pool, nil
}

// BuildMTLSConfig constructs a hardened TLS 1.3 / 1.2 `*tls.Config` for server and/or client mTLS.
func BuildMTLSConfig(cert tls.Certificate, rootCAs *x509.CertPool, requireClientCert bool) *tls.Config {
	clientAuth := tls.NoClientCert
	if requireClientCert {
		clientAuth = tls.RequireAndVerifyClientCert
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		RootCAs:      rootCAs,
		ClientCAs:    rootCAs,
		ClientAuth:   clientAuth,
		ServerName:   "localhost",
	}
}

// ============================================================================
// Observability, Telemetry & Redacted Structured Logging
// ============================================================================

// EndpointStats captures lock-free call, error, and latency statistics for a single endpoint.
type EndpointStats struct {
	Calls              uint64 `json:"calls"`
	Errors             uint64 `json:"errors"`
	TotalLatencyMicros uint64 `json:"total_latency_micros"`
	MaxLatencyMicros   uint64 `json:"max_latency_micros"`
	BucketUnder1ms     uint64 `json:"bucket_under_1ms"`
	BucketUnder5ms     uint64 `json:"bucket_under_5ms"`
	BucketUnder25ms    uint64 `json:"bucket_under_25ms"`
	BucketUnder100ms   uint64 `json:"bucket_under_100ms"`
	BucketUnder500ms   uint64 `json:"bucket_under_500ms"`
	BucketOver500ms    uint64 `json:"bucket_over_500ms"`
}

type endpointCounter struct {
	calls        atomic.Uint64
	errors       atomic.Uint64
	totalMicros  atomic.Uint64
	maxMicros    atomic.Uint64
	bUnder1ms    atomic.Uint64
	bUnder5ms    atomic.Uint64
	bUnder25ms   atomic.Uint64
	bUnder100ms  atomic.Uint64
	bUnder500ms  atomic.Uint64
	bOver500ms   atomic.Uint64
}

// TelemetrySnapshot represents a point-in-time snapshot of service and client metrics.
type TelemetrySnapshot struct {
	RequestsTotal           uint64                   `json:"requests_total"`
	ErrorsTotal             uint64                   `json:"errors_total"`
	ActiveInFlight          int64                    `json:"active_in_flight"`
	ClientCallsTotal        uint64                   `json:"client_calls_total"`
	ClientErrorsTotal       uint64                   `json:"client_errors_total"`
	RetriesTotal            uint64                   `json:"retries_total"`
	CircuitTripsTotal       uint64                   `json:"circuit_trips_total"`
	BulkheadRejectionsTotal uint64                   `json:"bulkhead_rejections_total"`
	AuthFailuresTotal       uint64                   `json:"auth_failures_total"`
	ReplayBlocksTotal       uint64                   `json:"replay_blocks_total"`
	EventsPublishedTotal    uint64                   `json:"events_published_total"`
	EventsDeliveredTotal    uint64                   `json:"events_delivered_total"`
	EventsDeadLetteredTotal uint64                   `json:"events_dead_lettered_total"`
	Endpoints               map[string]EndpointStats `json:"endpoints"`
}

// TelemetryCollector collects low-overhead lock-free service, client, resilience, and event metrics.
type TelemetryCollector struct {
	requestsTotal           atomic.Uint64
	errorsTotal             atomic.Uint64
	activeInFlight          atomic.Int64
	clientCallsTotal        atomic.Uint64
	clientErrorsTotal       atomic.Uint64
	retriesTotal            atomic.Uint64
	circuitTripsTotal       atomic.Uint64
	bulkheadRejectionsTotal atomic.Uint64
	authFailuresTotal       atomic.Uint64
	replayBlocksTotal       atomic.Uint64
	eventsPublishedTotal    atomic.Uint64
	eventsDeliveredTotal    atomic.Uint64
	eventsDeadLetteredTotal atomic.Uint64

	epMu      sync.RWMutex
	endpoints map[string]*endpointCounter
}

// NewTelemetryCollector creates a new TelemetryCollector.
func NewTelemetryCollector() *TelemetryCollector {
	return &TelemetryCollector{
		endpoints: make(map[string]*endpointCounter),
	}
}

func (tc *TelemetryCollector) getEndpoint(name string) *endpointCounter {
	tc.epMu.RLock()
	ec, ok := tc.endpoints[name]
	tc.epMu.RUnlock()
	if ok {
		return ec
	}
	tc.epMu.Lock()
	defer tc.epMu.Unlock()
	if ec, ok = tc.endpoints[name]; ok {
		return ec
	}
	ec = &endpointCounter{}
	tc.endpoints[name] = ec
	return ec
}

// RecordEndpointCall records an inbound or outbound endpoint invocation and its latency.
func (tc *TelemetryCollector) RecordEndpointCall(endpoint string, dur time.Duration, isErr bool) {
	if tc == nil {
		return
	}
	tc.requestsTotal.Add(1)
	if isErr {
		tc.errorsTotal.Add(1)
	}
	ec := tc.getEndpoint(endpoint)
	ec.calls.Add(1)
	if isErr {
		ec.errors.Add(1)
	}
	micros := uint64(dur.Microseconds())
	ec.totalMicros.Add(micros)
	for {
		curMax := ec.maxMicros.Load()
		if micros <= curMax || ec.maxMicros.CompareAndSwap(curMax, micros) {
			break
		}
	}
	switch {
	case micros < 1000:
		ec.bUnder1ms.Add(1)
	case micros < 5000:
		ec.bUnder5ms.Add(1)
	case micros < 25000:
		ec.bUnder25ms.Add(1)
	case micros < 100000:
		ec.bUnder100ms.Add(1)
	case micros < 500000:
		ec.bUnder500ms.Add(1)
	default:
		ec.bOver500ms.Add(1)
	}
}

// Snapshot returns a consistent TelemetrySnapshot.
func (tc *TelemetryCollector) Snapshot() TelemetrySnapshot {
	if tc == nil {
		return TelemetrySnapshot{}
	}
	tc.epMu.RLock()
	eps := make(map[string]EndpointStats, len(tc.endpoints))
	for k, ec := range tc.endpoints {
		eps[k] = EndpointStats{
			Calls:              ec.calls.Load(),
			Errors:             ec.errors.Load(),
			TotalLatencyMicros: ec.totalMicros.Load(),
			MaxLatencyMicros:   ec.maxMicros.Load(),
			BucketUnder1ms:     ec.bUnder1ms.Load(),
			BucketUnder5ms:     ec.bUnder5ms.Load(),
			BucketUnder25ms:    ec.bUnder25ms.Load(),
			BucketUnder100ms:   ec.bUnder100ms.Load(),
			BucketUnder500ms:   ec.bUnder500ms.Load(),
			BucketOver500ms:    ec.bOver500ms.Load(),
		}
	}
	tc.epMu.RUnlock()

	return TelemetrySnapshot{
		RequestsTotal:           tc.requestsTotal.Load(),
		ErrorsTotal:             tc.errorsTotal.Load(),
		ActiveInFlight:          tc.activeInFlight.Load(),
		ClientCallsTotal:        tc.clientCallsTotal.Load(),
		ClientErrorsTotal:       tc.clientErrorsTotal.Load(),
		RetriesTotal:            tc.retriesTotal.Load(),
		CircuitTripsTotal:       tc.circuitTripsTotal.Load(),
		BulkheadRejectionsTotal: tc.bulkheadRejectionsTotal.Load(),
		AuthFailuresTotal:       tc.authFailuresTotal.Load(),
		ReplayBlocksTotal:       tc.replayBlocksTotal.Load(),
		EventsPublishedTotal:    tc.eventsPublishedTotal.Load(),
		EventsDeliveredTotal:    tc.eventsDeliveredTotal.Load(),
		EventsDeadLetteredTotal: tc.eventsDeadLetteredTotal.Load(),
		Endpoints:               eps,
	}
}

// PrometheusText formats the telemetry snapshot in standard Prometheus/OpenMetrics text format.
func (tc *TelemetryCollector) PrometheusText(serviceName string) string {
	snap := tc.Snapshot()
	var b bytes.Buffer
	fmt.Fprintf(&b, "rawgo_microservice_requests_total{service=%q} %d\n", serviceName, snap.RequestsTotal)
	fmt.Fprintf(&b, "rawgo_microservice_errors_total{service=%q} %d\n", serviceName, snap.ErrorsTotal)
	fmt.Fprintf(&b, "rawgo_microservice_active_in_flight{service=%q} %d\n", serviceName, snap.ActiveInFlight)
	fmt.Fprintf(&b, "rawgo_microservice_client_calls_total{service=%q} %d\n", serviceName, snap.ClientCallsTotal)
	fmt.Fprintf(&b, "rawgo_microservice_client_errors_total{service=%q} %d\n", serviceName, snap.ClientErrorsTotal)
	fmt.Fprintf(&b, "rawgo_microservice_retries_total{service=%q} %d\n", serviceName, snap.RetriesTotal)
	fmt.Fprintf(&b, "rawgo_microservice_circuit_trips_total{service=%q} %d\n", serviceName, snap.CircuitTripsTotal)
	fmt.Fprintf(&b, "rawgo_microservice_bulkhead_rejections_total{service=%q} %d\n", serviceName, snap.BulkheadRejectionsTotal)
	fmt.Fprintf(&b, "rawgo_microservice_auth_failures_total{service=%q} %d\n", serviceName, snap.AuthFailuresTotal)
	fmt.Fprintf(&b, "rawgo_microservice_replay_blocks_total{service=%q} %d\n", serviceName, snap.ReplayBlocksTotal)
	fmt.Fprintf(&b, "rawgo_microservice_events_published_total{service=%q} %d\n", serviceName, snap.EventsPublishedTotal)
	fmt.Fprintf(&b, "rawgo_microservice_events_delivered_total{service=%q} %d\n", serviceName, snap.EventsDeliveredTotal)
	fmt.Fprintf(&b, "rawgo_microservice_events_dead_lettered_total{service=%q} %d\n", serviceName, snap.EventsDeadLetteredTotal)

	names := make([]string, 0, len(snap.Endpoints))
	for k := range snap.Endpoints {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, ep := range names {
		st := snap.Endpoints[ep]
		fmt.Fprintf(&b, "rawgo_microservice_endpoint_calls_total{service=%q,endpoint=%q} %d\n", serviceName, ep, st.Calls)
		fmt.Fprintf(&b, "rawgo_microservice_endpoint_errors_total{service=%q,endpoint=%q} %d\n", serviceName, ep, st.Errors)
	}
	return b.String()
}

// NewRedactingLogger returns a structured `*slog.Logger` that automatically masks sensitive keys
// (`secret`, `password`, `token`, `authorization`, `signature`, `cookie`, `api_key`).
func NewRedactingLogger(w io.Writer, level slog.Level) *slog.Logger {
	if w == nil {
		w = io.Discard
	}
	opts := &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			lower := strings.ToLower(a.Key)
			if strings.Contains(lower, "secret") ||
				strings.Contains(lower, "password") ||
				strings.Contains(lower, "token") ||
				strings.Contains(lower, "authorization") ||
				strings.Contains(lower, "signature") ||
				strings.Contains(lower, "cookie") ||
				strings.Contains(lower, "api_key") {
				return slog.String(a.Key, "[REDACTED]")
			}
			return a
		},
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}
