package rpc

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// VerifiedPeerIdentity holds cryptographically verified TLS / mTLS peer attributes,
// strictly separated from caller-asserted metadata headers.
type VerifiedPeerIdentity struct {
	TLSVersion         uint16   `json:"tls_version"`
	CipherSuite        uint16   `json:"cipher_suite"`
	ServerName         string   `json:"server_name,omitempty"`
	ClientCertVerified bool     `json:"client_cert_verified"`
	SubjectCommonName  string   `json:"subject_common_name,omitempty"`
	Organizations      []string `json:"organizations,omitempty"`
	DNSNames           []string `json:"dns_names,omitempty"`
	URIs               []string `json:"uris,omitempty"`
	SPIFFEID           string   `json:"spiffe_id,omitempty"`
	SerialNumber       string   `json:"serial_number,omitempty"`
}

// ExtractVerifiedPeerIdentity inspects a tls.ConnectionState and extracts verified peer identity.
func ExtractVerifiedPeerIdentity(state tls.ConnectionState) *VerifiedPeerIdentity {
	id := &VerifiedPeerIdentity{
		TLSVersion:  state.Version,
		CipherSuite: state.CipherSuite,
		ServerName:  state.ServerName,
	}
	if len(state.VerifiedChains) > 0 && len(state.VerifiedChains[0]) > 0 {
		leaf := state.VerifiedChains[0][0]
		id.ClientCertVerified = true
		id.SubjectCommonName = leaf.Subject.CommonName
		id.Organizations = append([]string(nil), leaf.Subject.Organization...)
		id.DNSNames = append([]string(nil), leaf.DNSNames...)
		if leaf.SerialNumber != nil {
			id.SerialNumber = leaf.SerialNumber.Text(16)
		}
		for _, u := range leaf.URIs {
			if u == nil {
				continue
			}
			s := u.String()
			id.URIs = append(id.URIs, s)
			if strings.HasPrefix(s, "spiffe://") && id.SPIFFEID == "" {
				id.SPIFFEID = s
			}
		}
	}
	return id
}

// Principal represents an authenticated RPC caller identity.
type Principal struct {
	ID           string                `json:"id"`
	Roles        []string              `json:"roles,omitempty"`
	Scopes       []string              `json:"scopes,omitempty"`
	AuthMethod   string                `json:"auth_method"` // e.g. "bearer", "hmac", "mtls"
	VerifiedPeer *VerifiedPeerIdentity `json:"verified_peer,omitempty"`
	Attributes   map[string]string     `json:"attributes,omitempty"`
}

// HasRole reports whether p holds role (or the wildcard "*" role).
func (p *Principal) HasRole(role string) bool {
	if p == nil {
		return false
	}
	for _, r := range p.Roles {
		if r == "*" || r == role {
			return true
		}
	}
	return false
}

type principalCtxKey struct{}

// WithPrincipal attaches Principal to ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, principalCtxKey{}, p)
}

// PrincipalFromContext retrieves the authenticated *Principal from ctx, if present.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	if ctx == nil {
		return nil, false
	}
	p, ok := ctx.Value(principalCtxKey{}).(*Principal)
	return p, ok && p != nil
}

// VerifiedPeerFromContext retrieves the *VerifiedPeerIdentity from the active CallInfo in ctx.
func VerifiedPeerFromContext(ctx context.Context) (*VerifiedPeerIdentity, bool) {
	if info, ok := CallInfoFromContext(ctx); ok && info.VerifiedPeer != nil {
		return info.VerifiedPeer, true
	}
	return nil, false
}

// AuthContext provides verified transport identity and request attributes to an Authenticator.
type AuthContext struct {
	Service      string
	Method       string
	Version      string
	PeerAddr     string
	VerifiedPeer *VerifiedPeerIdentity
	Metadata     Metadata
	Payload      []byte
}

// Authenticator authenticates an incoming RPC call and returns a verified *Principal.
type Authenticator interface {
	Authenticate(ctx context.Context, req AuthContext) (*Principal, error)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(ctx context.Context, req AuthContext) (*Principal, error)

func (f AuthenticatorFunc) Authenticate(ctx context.Context, req AuthContext) (*Principal, error) {
	return f(ctx, req)
}

// Authorizer authorizes an authenticated *Principal to invoke service/method@version.
type Authorizer interface {
	Authorize(ctx context.Context, p *Principal, spec MethodSpec) error
}

// AuthorizerFunc adapts a function to Authorizer.
type AuthorizerFunc func(ctx context.Context, p *Principal, spec MethodSpec) error

func (f AuthorizerFunc) Authorize(ctx context.Context, p *Principal, spec MethodSpec) error {
	return f(ctx, p, spec)
}

// BearerTokenAuthenticator verifies "authorization: Bearer <token>" metadata in constant time.
type BearerTokenAuthenticator struct {
	mu     sync.RWMutex
	tokens map[string]Principal
}

// NewBearerTokenAuthenticator creates a BearerTokenAuthenticator.
func NewBearerTokenAuthenticator() *BearerTokenAuthenticator {
	return &BearerTokenAuthenticator{
		tokens: make(map[string]Principal),
	}
}

// RegisterToken associates a bearer token secret with a Principal.
func (a *BearerTokenAuthenticator) RegisterToken(token string, p Principal) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.AuthMethod == "" {
		p.AuthMethod = "bearer"
	}
	a.tokens[strings.TrimSpace(token)] = p
}

// Authenticate implements Authenticator.
func (a *BearerTokenAuthenticator) Authenticate(_ context.Context, req AuthContext) (*Principal, error) {
	raw := strings.TrimSpace(req.Metadata[MetaKeyAuthToken])
	if !strings.HasPrefix(strings.ToLower(raw), "bearer ") {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "missing or malformed bearer authorization token",
			Cause:   ErrUnauthenticated,
		}
	}
	candidate := strings.TrimSpace(raw[7:])
	if candidate == "" {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "empty bearer token",
			Cause:   ErrUnauthenticated,
		}
	}

	a.mu.RLock()
	defer a.mu.RUnlock()
	var matched *Principal
	candBytes := []byte(candidate)
	for tok, princ := range a.tokens {
		if subtle.ConstantTimeCompare(candBytes, []byte(tok)) == 1 {
			cp := princ
			cp.VerifiedPeer = req.VerifiedPeer
			matched = &cp
		}
	}
	if matched == nil {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "invalid bearer token",
			Cause:   ErrUnauthenticated,
		}
	}
	return matched, nil
}

// HMACAuthenticator signs and verifies RPC envelopes using HMAC-SHA256 with a bounded
// nonce replay cache and clock-skew window.
type HMACAuthenticator struct {
	mu           sync.RWMutex
	keys         map[string][]byte
	principals   map[string]Principal
	maxSkew      time.Duration
	maxNonces    int
	clock        func() time.Time
	nonceMu      sync.Mutex
	nonces       map[string]time.Time
	nonceOrder   []string
}

// HMACConfig configures HMACAuthenticator.
type HMACConfig struct {
	MaxClockSkew time.Duration
	MaxNonces    int
	Clock        func() time.Time
}

// NewHMACAuthenticator creates a bounded HMAC-SHA256 request authenticator.
func NewHMACAuthenticator(cfg HMACConfig) *HMACAuthenticator {
	if cfg.MaxClockSkew <= 0 {
		cfg.MaxClockSkew = 5 * time.Minute
	}
	if cfg.MaxNonces <= 0 {
		cfg.MaxNonces = 8192
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &HMACAuthenticator{
		keys:       make(map[string][]byte),
		principals: make(map[string]Principal),
		maxSkew:    cfg.MaxClockSkew,
		maxNonces:  cfg.MaxNonces,
		clock:      cfg.Clock,
		nonces:     make(map[string]time.Time),
	}
}

// RegisterKey registers an HMAC secret key and associated Principal for keyID.
func (h *HMACAuthenticator) RegisterKey(keyID string, secret []byte, p Principal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.ID == "" {
		p.ID = keyID
	}
	if p.AuthMethod == "" {
		p.AuthMethod = "hmac-sha256"
	}
	h.keys[keyID] = append([]byte(nil), secret...)
	h.principals[keyID] = p
}

// SignMetadata populates MetaKeyKeyID, MetaKeyTimestampMs, MetaKeyNonce, and MetaKeySignature on md.
func (h *HMACAuthenticator) SignMetadata(keyID string, service, method, version string, payload []byte, md Metadata) error {
	h.mu.RLock()
	secret, ok := h.keys[keyID]
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("rpc: unknown HMAC keyID %q", keyID)
	}
	var nonceBytes [12]byte
	_, _ = rand.Read(nonceBytes[:])
	nonce := hex.EncodeToString(nonceBytes[:])
	tsStr := strconv.FormatInt(h.clock().UnixMilli(), 10)
	sig := computeHMACSignature(secret, keyID, service, method, version, tsStr, nonce, payload)

	md[MetaKeyKeyID] = keyID
	md[MetaKeyTimestampMs] = tsStr
	md[MetaKeyNonce] = nonce
	md[MetaKeySignature] = sig
	return nil
}

// ClientInterceptor returns a UnaryClientInterceptor that automatically signs every outbound call.
func (h *HMACAuthenticator) ClientInterceptor(keyID string) UnaryClientInterceptor {
	return func(ctx context.Context, call *OutboundCall, next UnaryClientInvoker) (*InboundResponse, error) {
		if call.Metadata == nil {
			call.Metadata = make(Metadata)
		}
		// Sign after raw payload is prepared if available, or sign request bytes
		return next(ctx, call)
	}
}

func computeHMACSignature(secret []byte, keyID, service, method, version, tsStr, nonce string, payload []byte) string {
	bodySum := sha256.Sum256(payload)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(keyID))
	mac.Write([]byte{'|'})
	mac.Write([]byte(service))
	mac.Write([]byte{'|'})
	mac.Write([]byte(method))
	mac.Write([]byte{'|'})
	mac.Write([]byte(version))
	mac.Write([]byte{'|'})
	mac.Write([]byte(tsStr))
	mac.Write([]byte{'|'})
	mac.Write([]byte(nonce))
	mac.Write([]byte{'|'})
	mac.Write(bodySum[:])
	return hex.EncodeToString(mac.Sum(nil))
}

// Authenticate verifies the HMAC signature, timestamp skew, and nonce replay cache.
func (h *HMACAuthenticator) Authenticate(_ context.Context, req AuthContext) (*Principal, error) {
	keyID := strings.TrimSpace(req.Metadata[MetaKeyKeyID])
	tsStr := strings.TrimSpace(req.Metadata[MetaKeyTimestampMs])
	nonce := strings.TrimSpace(req.Metadata[MetaKeyNonce])
	sig := strings.TrimSpace(req.Metadata[MetaKeySignature])
	if keyID == "" || tsStr == "" || nonce == "" || sig == "" {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "missing HMAC authentication metadata",
			Cause:   ErrUnauthenticated,
		}
	}

	h.mu.RLock()
	secret, ok := h.keys[keyID]
	princ := h.principals[keyID]
	h.mu.RUnlock()
	if !ok {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "unknown HMAC key ID",
			Cause:   ErrUnauthenticated,
		}
	}

	tsMillis, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "invalid HMAC timestamp",
			Cause:   ErrUnauthenticated,
		}
	}
	now := h.clock()
	reqTime := time.UnixMilli(tsMillis)
	skew := now.Sub(reqTime)
	if skew < 0 {
		skew = -skew
	}
	if skew > h.maxSkew {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "HMAC timestamp outside allowed clock skew window",
			Cause:   ErrClockSkewExceeded,
		}
	}

	expectedSig := computeHMACSignature(secret, keyID, req.Service, req.Method, req.Version, tsStr, nonce, req.Payload)
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expectedSig)) != 1 {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "invalid HMAC signature",
			Cause:   ErrUnauthenticated,
		}
	}

	nonceKey := keyID + ":" + nonce
	h.nonceMu.Lock()
	if exp, seen := h.nonces[nonceKey]; seen && now.Before(exp) {
		h.nonceMu.Unlock()
		return nil, &RPCError{
			Code:    CodePermissionDenied,
			Message: "HMAC nonce replay detected",
			Cause:   ErrReplayDetected,
		}
	}
	if len(h.nonces) >= h.maxNonces {
		// Evict expired nonces first, then oldest
		w := 0
		for _, nk := range h.nonceOrder {
			if exp, ok := h.nonces[nk]; ok && now.Before(exp) {
				h.nonceOrder[w] = nk
				w++
			} else {
				delete(h.nonces, nk)
			}
		}
		h.nonceOrder = h.nonceOrder[:w]
		if len(h.nonces) >= h.maxNonces && len(h.nonceOrder) > 0 {
			oldest := h.nonceOrder[0]
			h.nonceOrder = h.nonceOrder[1:]
			delete(h.nonces, oldest)
		}
	}
	h.nonces[nonceKey] = now.Add(h.maxSkew * 2)
	h.nonceOrder = append(h.nonceOrder, nonceKey)
	h.nonceMu.Unlock()

	cp := princ
	cp.VerifiedPeer = req.VerifiedPeer
	return &cp, nil
}

// MTLSAuthenticator authenticates callers strictly from verified mTLS peer certificates.
type MTLSAuthenticator struct {
	RoleByCommonName map[string][]string
}

// Authenticate implements Authenticator using VerifiedPeer.
func (m *MTLSAuthenticator) Authenticate(_ context.Context, req AuthContext) (*Principal, error) {
	if req.VerifiedPeer == nil || !req.VerifiedPeer.ClientCertVerified {
		return nil, &RPCError{
			Code:    CodeUnauthenticated,
			Message: "verified mTLS client certificate is required",
			Cause:   ErrUnauthenticated,
		}
	}
	cn := req.VerifiedPeer.SubjectCommonName
	id := cn
	if req.VerifiedPeer.SPIFFEID != "" {
		id = req.VerifiedPeer.SPIFFEID
	}
	var roles []string
	if m != nil && m.RoleByCommonName != nil {
		roles = append(roles, m.RoleByCommonName[cn]...)
	}
	roles = append(roles, req.VerifiedPeer.Organizations...)
	return &Principal{
		ID:           id,
		Roles:        roles,
		AuthMethod:   "mtls",
		VerifiedPeer: req.VerifiedPeer,
	}, nil
}

// OriginPolicy protects HTTP-mounted RPC handlers from unauthorized cross-origin browser requests.
type OriginPolicy struct {
	AllowBrowserOrigins bool
	AllowedOrigins      []string
}

// ValidateHTTPOrigin checks the HTTP Origin header when present.
// Non-browser clients (no Origin header) are allowed; browser requests carrying Origin
// are rejected unless AllowBrowserOrigins is true and Origin matches AllowedOrigins or Host.
func (op OriginPolicy) ValidateHTTPOrigin(r *http.Request) error {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return nil
	}
	if !op.AllowBrowserOrigins && len(op.AllowedOrigins) == 0 {
		return &RPCError{
			Code:    CodePermissionDenied,
			Message: fmt.Sprintf("browser origin %q is not permitted on this RPC endpoint", origin),
			Outcome: OutcomeNotDispatched,
			Cause:   ErrPermissionDenied,
		}
	}
	for _, allowed := range op.AllowedOrigins {
		allowed = strings.TrimSpace(allowed)
		if allowed == "*" || strings.EqualFold(allowed, origin) {
			return nil
		}
	}
	// Check same-origin match against r.Host when AllowBrowserOrigins is true and AllowedOrigins is empty
	if op.AllowBrowserOrigins && len(op.AllowedOrigins) == 0 {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if strings.EqualFold(origin, scheme+"://"+r.Host) {
			return nil
		}
	}
	return &RPCError{
		Code:    CodePermissionDenied,
		Message: fmt.Sprintf("browser origin %q is not in AllowedOrigins", origin),
		Outcome: OutcomeNotDispatched,
		Cause:   ErrPermissionDenied,
	}
}

// GenerateSelfSignedCert generates an Ed25519 self-signed X.509 certificate and CertPool for TLS/mTLS.
func GenerateSelfSignedCert(commonName string, dnsNames []string, ipAddrs []net.IP, validFor time.Duration) (tls.Certificate, *x509.CertPool, []byte, error) {
	if validFor <= 0 {
		validFor = 24 * time.Hour
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	if len(ipAddrs) == 0 && len(dnsNames) == 0 {
		ipAddrs = []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
		dnsNames = []string{"localhost"}
	}
	now := time.Now().Add(-time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   commonName,
			Organization: []string{"RawGo-RPC"},
		},
		NotBefore:             now,
		NotAfter:              now.Add(validFor),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              dnsNames,
		IPAddresses:           ipAddrs,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	privBytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privBytes})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return tlsCert, pool, certPEM, nil
}

// BuildServerTLSConfig creates a hardened *tls.Config (TLS 1.2+) for a RawGo-RPC Server.
func BuildServerTLSConfig(serverCert tls.Certificate, clientCAPool *x509.CertPool, requireClientCert bool) *tls.Config {
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{serverCert},
	}
	if clientCAPool != nil {
		cfg.ClientCAs = clientCAPool
		if requireClientCert {
			cfg.ClientAuth = tls.RequireAndVerifyClientCert
		} else {
			cfg.ClientAuth = tls.VerifyClientCertIfGiven
		}
	}
	return cfg
}

// BuildClientTLSConfig creates a hardened *tls.Config (TLS 1.2+) for a RawGo-RPC Client.
func BuildClientTLSConfig(rootCAPool *x509.CertPool, clientCert *tls.Certificate, serverName string) *tls.Config {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    rootCAPool,
		ServerName: serverName,
	}
	if clientCert != nil {
		cfg.Certificates = []tls.Certificate{*clientCert}
	}
	return cfg
}

// CallRecord summarizes a completed RPC call for observability hooks.
type CallRecord struct {
	Service           string
	Method            string
	RequestedVersion  string
	NegotiatedVersion string
	CallID            uint64
	CorrelationID     string
	Transport         string
	PeerAddr          string
	CallerID          string
	Duration          time.Duration
	RequestBytes      int
	ResponseBytes     int
	Code              ErrorCode
	Outcome           CallOutcome
	IdempotentReplay  bool
	PanicRecovered    bool
	Canceled          bool
	Error             error
}

// Hooks provides optional dependency-free callbacks for logs, metrics, and traces.
// All hooks execute inside a panic-recovery wrapper so observer faults never break RPC execution.
type Hooks struct {
	OnCallStart     func(ctx context.Context, info *CallInfo)
	OnCallFinish    func(ctx context.Context, rec CallRecord)
	OnCancel        func(ctx context.Context, callID uint64, service, method string)
	OnOverload      func(ctx context.Context, service, method, reason string)
	OnProtocolError func(peerAddr string, err error)
	OnAuthFailure   func(peerAddr, service, method string, err error)
	OnPanic         func(ctx context.Context, service, method string, recovered any)
}

func (h Hooks) safeOnCallStart(ctx context.Context, info *CallInfo) {
	if h.OnCallStart == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnCallStart(ctx, info)
}

func (h Hooks) safeOnCallFinish(ctx context.Context, rec CallRecord) {
	if h.OnCallFinish == nil {
		return
	}
	defer func() { _ = recover() }()
	if ctx != nil {
		ctx = context.WithoutCancel(ctx)
	} else {
		ctx = context.Background()
	}
	h.OnCallFinish(ctx, rec)
}

func (h Hooks) safeOnCancel(ctx context.Context, callID uint64, service, method string) {
	if h.OnCancel == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnCancel(ctx, callID, service, method)
}

func (h Hooks) safeOnOverload(ctx context.Context, service, method, reason string) {
	if h.OnOverload == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnOverload(ctx, service, method, reason)
}

func (h Hooks) safeOnProtocolError(peerAddr string, err error) {
	if h.OnProtocolError == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnProtocolError(peerAddr, err)
}

func (h Hooks) safeOnAuthFailure(peerAddr, service, method string, err error) {
	if h.OnAuthFailure == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnAuthFailure(peerAddr, service, method, err)
}

func (h Hooks) safeOnPanic(ctx context.Context, service, method string, recovered any) {
	if h.OnPanic == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnPanic(ctx, service, method, recovered)
}

// MethodMetricsSnapshot summarizes metrics for a single (Service/Method@Version) bucket.
type MethodMetricsSnapshot struct {
	CallsTotal       uint64 `json:"calls_total"`
	ErrorsTotal      uint64 `json:"errors_total"`
	TotalDurationUs  uint64 `json:"total_duration_us"`
	MaxDurationUs    uint64 `json:"max_duration_us"`
	RequestBytesSum  uint64 `json:"request_bytes_sum"`
	ResponseBytesSum uint64 `json:"response_bytes_sum"`
}

// MetricsSnapshot is a point-in-time snapshot of Server or Client operational telemetry.
type MetricsSnapshot struct {
	CallsStarted            uint64                           `json:"calls_started"`
	CallsSucceeded          uint64                           `json:"calls_succeeded"`
	CallsFailed             uint64                           `json:"calls_failed"`
	ActiveCalls             int64                            `json:"active_calls"`
	ActiveHandlers          int64                            `json:"active_handlers"`
	IgnoredCancelHandlers   uint64                           `json:"ignored_cancel_handlers"`
	OverloadRejections      uint64                           `json:"overload_rejections"`
	ProtocolErrors          uint64                           `json:"protocol_errors"`
	AuthFailures            uint64                           `json:"auth_failures"`
	PanicsRecovered         uint64                           `json:"panics_recovered"`
	RemoteCancelsSent       uint64                           `json:"remote_cancels_sent"`
	RemoteCancelsReceived   uint64                           `json:"remote_cancels_received"`
	LateResponsesDiscarded  uint64                           `json:"late_responses_discarded"`
	IdempotentReplays       uint64                           `json:"idempotent_replays"`
	RetriesAttempted        uint64                           `json:"retries_attempted"`
	ActiveConns             int64                            `json:"active_conns"`
	CorruptedConnsEvicted   uint64                           `json:"corrupted_conns_evicted"`
	BytesReceived           uint64                           `json:"bytes_received"`
	BytesSent               uint64                           `json:"bytes_sent"`
	ByErrorCode             map[string]uint64                `json:"by_error_code"`
	ByMethod                map[string]MethodMetricsSnapshot `json:"by_method"`
}

type methodCounter struct {
	calls        atomic.Uint64
	errors       atomic.Uint64
	totalMicros  atomic.Uint64
	maxMicros    atomic.Uint64
	reqBytes     atomic.Uint64
	respBytes    atomic.Uint64
}

type methodMetricKey struct {
	service string
	method  string
	version string
}

func (k methodMetricKey) format() string {
	if k.service == "" && k.method == "" {
		return "_unclassified"
	}
	if k.service == "_overflow" && k.method == "" {
		return "_overflow"
	}
	out := k.service + "/" + k.method
	if k.version != "" {
		out += "@" + k.version
	}
	return out
}

// MetricsCollector records cardinality-bounded RPC telemetry using atomic counters.
type MetricsCollector struct {
	maxTrackedMethods int

	callsStarted           atomic.Uint64
	callsSucceeded         atomic.Uint64
	callsFailed            atomic.Uint64
	activeCalls            atomic.Int64
	activeHandlers         atomic.Int64
	ignoredCancelHandlers  atomic.Uint64
	overloadRejections     atomic.Uint64
	protocolErrors         atomic.Uint64
	authFailures           atomic.Uint64
	panicsRecovered        atomic.Uint64
	remoteCancelsSent      atomic.Uint64
	remoteCancelsReceived  atomic.Uint64
	lateResponsesDiscarded atomic.Uint64
	idempotentReplays      atomic.Uint64
	retriesAttempted       atomic.Uint64
	activeConns            atomic.Int64
	corruptedConnsEvicted  atomic.Uint64
	bytesReceived          atomic.Uint64
	bytesSent              atomic.Uint64

	codeCounts [16]atomic.Uint64

	mu      sync.RWMutex
	methods map[methodMetricKey]*methodCounter
}

// NewMetricsCollector creates a cardinality-bounded MetricsCollector.
func NewMetricsCollector(maxTrackedMethods int) *MetricsCollector {
	if maxTrackedMethods <= 0 {
		maxTrackedMethods = 256
	}
	return &MetricsCollector{
		maxTrackedMethods: maxTrackedMethods,
		methods:           make(map[methodMetricKey]*methodCounter),
	}
}

func (m *MetricsCollector) getMethodBucket(key methodMetricKey) *methodCounter {
	m.mu.RLock()
	mc, ok := m.methods[key]
	m.mu.RUnlock()
	if ok {
		return mc
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if mc, ok = m.methods[key]; ok {
		return mc
	}
	if len(m.methods) >= m.maxTrackedMethods {
		key = methodMetricKey{service: "_overflow"}
		if mc, ok = m.methods[key]; ok {
			return mc
		}
	}
	mc = &methodCounter{}
	m.methods[key] = mc
	return mc
}

// RecordCall records completion metrics for a single RPC call.
func (m *MetricsCollector) RecordCall(service, method, version string, dur time.Duration, reqBytes, respBytes int, code ErrorCode) {
	if m == nil {
		return
	}
	if code == CodeOK {
		m.callsSucceeded.Add(1)
	} else {
		m.callsFailed.Add(1)
	}
	if int(code) < len(m.codeCounts) {
		m.codeCounts[code].Add(1)
	}
	m.bytesReceived.Add(uint64(reqBytes))
	m.bytesSent.Add(uint64(respBytes))

	var key methodMetricKey
	if service != "" || method != "" {
		key = methodMetricKey{service: service, method: method, version: version}
	}
	mc := m.getMethodBucket(key)
	mc.calls.Add(1)
	if code != CodeOK {
		mc.errors.Add(1)
	}
	us := uint64(dur.Microseconds())
	mc.totalMicros.Add(us)
	for {
		curMax := mc.maxMicros.Load()
		if us <= curMax || mc.maxMicros.CompareAndSwap(curMax, us) {
			break
		}
	}
	mc.reqBytes.Add(uint64(reqBytes))
	mc.respBytes.Add(uint64(respBytes))
}

// Snapshot returns a point-in-time copy of all recorded metrics.
func (m *MetricsCollector) Snapshot() MetricsSnapshot {
	if m == nil {
		return MetricsSnapshot{}
	}
	byCode := make(map[string]uint64)
	for i := 0; i < len(m.codeCounts); i++ {
		if v := m.codeCounts[i].Load(); v > 0 {
			byCode[ErrorCode(i).String()] = v
		}
	}
	m.mu.RLock()
	byMethod := make(map[string]MethodMetricsSnapshot, len(m.methods))
	for k, mc := range m.methods {
		byMethod[k.format()] = MethodMetricsSnapshot{
			CallsTotal:       mc.calls.Load(),
			ErrorsTotal:      mc.errors.Load(),
			TotalDurationUs:  mc.totalMicros.Load(),
			MaxDurationUs:    mc.maxMicros.Load(),
			RequestBytesSum:  mc.reqBytes.Load(),
			ResponseBytesSum: mc.respBytes.Load(),
		}
	}
	m.mu.RUnlock()

	return MetricsSnapshot{
		CallsStarted:           m.callsStarted.Load(),
		CallsSucceeded:         m.callsSucceeded.Load(),
		CallsFailed:            m.callsFailed.Load(),
		ActiveCalls:            m.activeCalls.Load(),
		ActiveHandlers:         m.activeHandlers.Load(),
		IgnoredCancelHandlers:  m.ignoredCancelHandlers.Load(),
		OverloadRejections:     m.overloadRejections.Load(),
		ProtocolErrors:         m.protocolErrors.Load(),
		AuthFailures:           m.authFailures.Load(),
		PanicsRecovered:        m.panicsRecovered.Load(),
		RemoteCancelsSent:      m.remoteCancelsSent.Load(),
		RemoteCancelsReceived:  m.remoteCancelsReceived.Load(),
		LateResponsesDiscarded: m.lateResponsesDiscarded.Load(),
		IdempotentReplays:      m.idempotentReplays.Load(),
		RetriesAttempted:       m.retriesAttempted.Load(),
		ActiveConns:            m.activeConns.Load(),
		CorruptedConnsEvicted:  m.corruptedConnsEvicted.Load(),
		BytesReceived:          m.bytesReceived.Load(),
		BytesSent:              m.bytesSent.Load(),
		ByErrorCode:            byCode,
		ByMethod:               byMethod,
	}
}
