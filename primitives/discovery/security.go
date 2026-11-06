package discovery

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Operation identifies a control-plane or query action for authorization.
type Operation string

const (
	OpRegister    Operation = "register"
	OpRenew       Operation = "renew"
	OpUpdate      Operation = "update"
	OpDeregister  Operation = "deregister"
	OpResolve     Operation = "resolve"
	OpGet         Operation = "get"
	OpList        Operation = "list"
	OpWatch       Operation = "watch"
	OpDiagnostics Operation = "diagnostics"
)

// Role constants for ScopedAuthorizer.
const (
	RoleAdmin       = "admin"
	RoleRegistrar   = "registrar"
	RoleReader      = "reader"
	RoleDiagnostics = "diagnostics"
)

// Principal represents an authenticated caller identity and its granted scopes.
type Principal struct {
	ID                string            `json:"id"`
	Roles             []string          `json:"roles,omitempty"`
	AllowedNamespaces []string          `json:"allowed_namespaces,omitempty"`
	AllowedServices   []string          `json:"allowed_services,omitempty"`
	Attributes        map[string]string `json:"attributes,omitempty"`
}

// HasRole reports whether p possesses role.
func (p Principal) HasRole(role string) bool {
	for _, r := range p.Roles {
		if strings.EqualFold(strings.TrimSpace(r), role) {
			return true
		}
	}
	return false
}

type principalContextKey struct{}

// WithPrincipal attaches Principal p to ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext extracts a Principal from ctx, if present.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok && strings.TrimSpace(p.ID) != ""
}

// Authenticator authenticates incoming network requests to the discovery Server.
type Authenticator interface {
	Authenticate(ctx context.Context, r *http.Request, body []byte) (Principal, error)
}

// Authorizer authorizes an authenticated Principal to perform op on (namespace, service, instanceID).
type Authorizer interface {
	Authorize(ctx context.Context, p Principal, op Operation, namespace, service, instanceID string) error
}

// ============================================================================
// 1. TokenAuthenticator (Constant-Time Bearer / Header Token Verification)
// ============================================================================

type tokenEntry struct {
	digest    [32]byte
	principal Principal
}

// TokenAuthenticator authenticates requests using Bearer tokens or X-Discovery-Token
// headers compared via constant-time SHA-256 digests.
type TokenAuthenticator struct {
	entries []tokenEntry
}

// NewTokenAuthenticator creates a TokenAuthenticator from a map of rawToken -> Principal.
func NewTokenAuthenticator(tokens map[string]Principal) (*TokenAuthenticator, error) {
	if len(tokens) == 0 {
		return nil, newError(CodeInvalidInput, "at least one token must be configured", ErrInvalidInput)
	}
	entries := make([]tokenEntry, 0, len(tokens))
	for tok, p := range tokens {
		cleanTok := strings.TrimSpace(tok)
		if len(cleanTok) < 8 {
			return nil, newError(CodeInvalidInput, "discovery token must be at least 8 bytes", ErrInvalidInput)
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, newError(CodeInvalidInput, "principal ID is required for token entry", ErrInvalidInput)
		}
		entries = append(entries, tokenEntry{
			digest:    sha256.Sum256([]byte(cleanTok)),
			principal: p,
		})
	}
	return &TokenAuthenticator{entries: entries}, nil
}

func (a *TokenAuthenticator) Authenticate(_ context.Context, r *http.Request, _ []byte) (Principal, error) {
	if r == nil {
		return Principal{}, newError(CodeUnauthorized, "missing HTTP request", ErrUnauthorized)
	}
	raw := strings.TrimSpace(r.Header.Get("X-Discovery-Token"))
	if raw == "" {
		authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(authHdr, "Bearer ") || strings.HasPrefix(authHdr, "bearer ") {
			raw = strings.TrimSpace(authHdr[7:])
		}
	}
	if raw == "" {
		return Principal{}, newError(CodeUnauthorized, "missing Bearer or X-Discovery-Token credential", ErrUnauthorized)
	}
	candidate := sha256.Sum256([]byte(raw))
	var matched Principal
	found := 0
	for _, e := range a.entries {
		if subtle.ConstantTimeCompare(candidate[:], e.digest[:]) == 1 {
			matched = e.principal
			found = 1
		}
	}
	if found == 0 {
		return Principal{}, newError(CodeUnauthorized, "invalid discovery token", ErrUnauthorized)
	}
	return matched, nil
}

// ============================================================================
// 2. HMACAuthenticator (Signed Control-Plane Requests with Replay Nonce Guard)
// ============================================================================

// HMACHeader constants for signed HTTP requests.
const (
	HeaderPrincipal = "X-Discovery-Principal"
	HeaderTimestamp = "X-Discovery-Timestamp"
	HeaderNonce     = "X-Discovery-Nonce"
	HeaderSignature = "X-Discovery-Signature"
)

// HMACPrincipalSpec binds a principal and its shared HMAC-SHA256 secret key.
type HMACPrincipalSpec struct {
	Principal Principal
	Secret    []byte
}

// HMACAuthenticatorConfig configures HMAC-SHA256 request authentication and replay defense.
type HMACAuthenticatorConfig struct {
	Principals []HMACPrincipalSpec
	MaxSkew    time.Duration
	MaxNonces  int
	Clock      func() time.Time
}

// HMACAuthenticator verifies HMAC-SHA256 request signatures and blocks replay attacks
// using a bounded nonce cache.
type HMACAuthenticator struct {
	principals map[string]HMACPrincipalSpec
	maxSkew    time.Duration
	maxNonces  int
	clockFn    func() time.Time

	mu        sync.Mutex
	nonces    map[string]time.Time
	nonceFIFO []string
}

// NewHMACAuthenticator creates a new HMACAuthenticator.
func NewHMACAuthenticator(cfg HMACAuthenticatorConfig) (*HMACAuthenticator, error) {
	if len(cfg.Principals) == 0 {
		return nil, newError(CodeInvalidInput, "at least one HMAC principal is required", ErrInvalidInput)
	}
	pmap := make(map[string]HMACPrincipalSpec, len(cfg.Principals))
	for _, spec := range cfg.Principals {
		id := strings.TrimSpace(spec.Principal.ID)
		if id == "" {
			return nil, newError(CodeInvalidInput, "HMAC principal ID is required", ErrInvalidInput)
		}
		if len(spec.Secret) < 16 {
			return nil, newError(CodeInvalidInput, fmt.Sprintf("HMAC secret for %q must be at least 16 bytes", id), ErrInvalidInput)
		}
		cpSecret := append([]byte(nil), spec.Secret...)
		pmap[id] = HMACPrincipalSpec{
			Principal: spec.Principal,
			Secret:    cpSecret,
		}
	}
	skew := cfg.MaxSkew
	if skew <= 0 {
		skew = 5 * time.Minute
	}
	maxNonces := cfg.MaxNonces
	if maxNonces <= 0 {
		maxNonces = 4096
	}
	clockFn := cfg.Clock
	if clockFn == nil {
		clockFn = time.Now
	}
	return &HMACAuthenticator{
		principals: pmap,
		maxSkew:    skew,
		maxNonces:  maxNonces,
		clockFn:    clockFn,
		nonces:     make(map[string]time.Time),
	}, nil
}

// ComputeHMACSignature computes the canonical request HMAC-SHA256 hex signature.
func ComputeHMACSignature(secret []byte, method, path, rawQuery, timestamp, nonce string, body []byte) string {
	bodySum := sha256.Sum256(body)
	canonical := strings.Join([]string{
		strings.ToUpper(strings.TrimSpace(method)),
		path,
		rawQuery,
		timestamp,
		nonce,
		hex.EncodeToString(bodySum[:]),
	}, "\n")
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignHTTPRequest attaches X-Discovery-Principal, X-Discovery-Timestamp, X-Discovery-Nonce,
// and X-Discovery-Signature headers to r.
func SignHTTPRequest(r *http.Request, principalID string, secret []byte, body []byte, now time.Time) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := strconv.FormatInt(now.UTC().Unix(), 10)
	nonce := randomHex(12)
	sig := ComputeHMACSignature(secret, r.Method, r.URL.Path, r.URL.RawQuery, ts, nonce, body)
	r.Header.Set(HeaderPrincipal, principalID)
	r.Header.Set(HeaderTimestamp, ts)
	r.Header.Set(HeaderNonce, nonce)
	r.Header.Set(HeaderSignature, sig)
}

func (a *HMACAuthenticator) Authenticate(_ context.Context, r *http.Request, body []byte) (Principal, error) {
	if r == nil {
		return Principal{}, newError(CodeUnauthorized, "missing HTTP request", ErrUnauthorized)
	}
	pid := strings.TrimSpace(r.Header.Get(HeaderPrincipal))
	tsStr := strings.TrimSpace(r.Header.Get(HeaderTimestamp))
	nonce := strings.TrimSpace(r.Header.Get(HeaderNonce))
	sigHex := strings.TrimSpace(r.Header.Get(HeaderSignature))
	if pid == "" || tsStr == "" || nonce == "" || sigHex == "" {
		return Principal{}, newError(CodeUnauthorized, "missing HMAC authentication headers", ErrUnauthorized)
	}
	spec, ok := a.principals[pid]
	if !ok {
		return Principal{}, newError(CodeUnauthorized, "unknown HMAC principal", ErrUnauthorized)
	}
	tsSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return Principal{}, newError(CodeUnauthorized, "invalid HMAC timestamp", ErrUnauthorized)
	}
	now := a.clockFn().UTC()
	reqTime := time.Unix(tsSec, 0).UTC()
	diff := now.Sub(reqTime)
	if diff < 0 {
		diff = -diff
	}
	if diff > a.maxSkew {
		return Principal{}, newError(CodeUnauthorized, "HMAC timestamp outside allowed clock skew window", ErrUnauthorized)
	}

	expectedHex := ComputeHMACSignature(spec.Secret, r.Method, r.URL.Path, r.URL.RawQuery, tsStr, nonce, body)
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(sigHex)), []byte(expectedHex)) != 1 {
		return Principal{}, newError(CodeUnauthorized, "HMAC signature verification failed", ErrUnauthorized)
	}

	nonceKey := pid + ":" + nonce
	a.mu.Lock()
	// Purge expired nonces or evict oldest when at capacity
	if exp, seen := a.nonces[nonceKey]; seen && exp.After(now) {
		a.mu.Unlock()
		return Principal{}, newError(CodeUnauthorized, "replayed HMAC nonce rejected", ErrUnauthorized)
	}
	for len(a.nonces) >= a.maxNonces && len(a.nonceFIFO) > 0 {
		oldest := a.nonceFIFO[0]
		a.nonceFIFO = a.nonceFIFO[1:]
		delete(a.nonces, oldest)
	}
	a.nonces[nonceKey] = now.Add(a.maxSkew * 2)
	a.nonceFIFO = append(a.nonceFIFO, nonceKey)
	a.mu.Unlock()

	return spec.Principal, nil
}

// ============================================================================
// 3. MTLSAuthenticator (Mutual TLS Peer Certificate Principal Extraction)
// ============================================================================

// MTLSAuthenticator extracts Principal identities from verified mTLS peer certificates.
type MTLSAuthenticator struct {
	// RequireVerifiedChains requires len(r.TLS.VerifiedChains) > 0 (default true).
	RequireVerifiedChains bool
	// PrincipalMapper maps a peer certificate CommonName / URI SANs / DNS SANs to a Principal.
	PrincipalMapper func(commonName string, uriSANs []string, dnsSANs []string) (Principal, bool)
}

func (a *MTLSAuthenticator) Authenticate(_ context.Context, r *http.Request, _ []byte) (Principal, error) {
	if r == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return Principal{}, newError(CodeUnauthorized, "missing mTLS peer certificate", ErrUnauthorized)
	}
	if a.RequireVerifiedChains && len(r.TLS.VerifiedChains) == 0 {
		return Principal{}, newError(CodeUnauthorized, "unverified mTLS client certificate chain", ErrUnauthorized)
	}
	leaf := r.TLS.PeerCertificates[0]
	cn := strings.TrimSpace(leaf.Subject.CommonName)
	var uris []string
	for _, u := range leaf.URIs {
		if u != nil {
			uris = append(uris, u.String())
		}
	}
	if a.PrincipalMapper != nil {
		if p, ok := a.PrincipalMapper(cn, uris, leaf.DNSNames); ok && strings.TrimSpace(p.ID) != "" {
			return p, nil
		}
		return Principal{}, newError(CodeUnauthorized, "mTLS certificate not mapped to an authorized principal", ErrUnauthorized)
	}
	id := cn
	if id == "" && len(uris) > 0 {
		id = uris[0]
	}
	if id == "" && len(leaf.DNSNames) > 0 {
		id = leaf.DNSNames[0]
	}
	if id == "" {
		return Principal{}, newError(CodeUnauthorized, "mTLS certificate lacks CommonName or SAN identity", ErrUnauthorized)
	}
	return Principal{
		ID:                id,
		Roles:             []string{RoleRegistrar, RoleReader},
		AllowedNamespaces: []string{"*"},
		AllowedServices:   []string{"*"},
	}, nil
}

// ChainAuthenticator attempts multiple Authenticators in order until one succeeds.
type ChainAuthenticator struct {
	Authenticators []Authenticator
}

func (c ChainAuthenticator) Authenticate(ctx context.Context, r *http.Request, body []byte) (Principal, error) {
	var lastErr error
	for _, auth := range c.Authenticators {
		if auth == nil {
			continue
		}
		p, err := auth.Authenticate(ctx, r, body)
		if err == nil {
			return p, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return Principal{}, lastErr
	}
	return Principal{}, newError(CodeUnauthorized, "no authenticator succeeded", ErrUnauthorized)
}

// ============================================================================
// Operation-Level ScopedAuthorizer
// ============================================================================

// ScopedAuthorizer enforces operation-level role permissions and namespace/service
// scope boundaries.
type ScopedAuthorizer struct{}

// NewScopedAuthorizer returns a standard ScopedAuthorizer.
func NewScopedAuthorizer() *ScopedAuthorizer {
	return &ScopedAuthorizer{}
}

func (a *ScopedAuthorizer) Authorize(_ context.Context, p Principal, op Operation, namespace, service, _ string) error {
	if strings.TrimSpace(p.ID) == "" {
		return newError(CodeUnauthorized, "unauthenticated principal", ErrUnauthorized)
	}
	isAdmin := p.HasRole(RoleAdmin)
	isRegistrar := p.HasRole(RoleRegistrar)
	isReader := p.HasRole(RoleReader)
	isDiag := p.HasRole(RoleDiagnostics)

	// 1. Check role permission for operation
	allowedOp := false
	switch op {
	case OpRegister, OpRenew, OpUpdate, OpDeregister:
		allowedOp = isAdmin || isRegistrar
	case OpResolve, OpWatch:
		allowedOp = isAdmin || isRegistrar || isReader || isDiag
	case OpList, OpGet:
		allowedOp = isAdmin || isRegistrar || isReader || isDiag
	case OpDiagnostics:
		allowedOp = isAdmin || isDiag
	}
	if !allowedOp {
		return newError(CodeForbidden,
			fmt.Sprintf("principal %q lacks role permission for operation %q", p.ID, op),
			ErrForbidden)
	}

	// 2. Check namespace boundary
	if namespace != "" && namespace != "*" {
		if !matchesScopePatterns(p.AllowedNamespaces, namespace) {
			return newError(CodeForbidden,
				fmt.Sprintf("principal %q is not authorized for namespace %q", p.ID, namespace),
				ErrForbidden)
		}
	} else if namespace == "*" && !isAdmin && !isDiag {
		if !matchesScopePatterns(p.AllowedNamespaces, "*") {
			return newError(CodeForbidden,
				fmt.Sprintf("principal %q is not authorized for wildcard namespace watch/list", p.ID),
				ErrForbidden)
		}
	}

	// 3. Check service boundary
	if service != "" {
		if !matchesScopePatterns(p.AllowedServices, service) {
			return newError(CodeForbidden,
				fmt.Sprintf("principal %q is not authorized for service %q", p.ID, service),
				ErrForbidden)
		}
	}
	return nil
}

func matchesScopePatterns(patterns []string, target string) bool {
	if len(patterns) == 0 {
		// Default to wildcard if AllowedNamespaces/AllowedServices was left empty on Principal
		return true
	}
	target = strings.ToLower(strings.TrimSpace(target))
	for _, pat := range patterns {
		p := strings.ToLower(strings.TrimSpace(pat))
		if p == "*" || p == target {
			return true
		}
		if strings.HasSuffix(p, "*") {
			prefix := strings.TrimSuffix(p, "*")
			if strings.HasPrefix(target, prefix) {
				return true
			}
		}
	}
	return false
}

// ============================================================================
// SSRF, Redirect & DNS-Rebinding DestinationPolicy
// ============================================================================

// DestinationPolicy enforces deployment-configurable network destination rules
// when active probes dial registered endpoint addresses.
//
// It protects against SSRF, cloud metadata link-local probing (169.254.169.254 / fe80::/10),
// unspecified/multicast/broadcast addresses, DNS rebinding (by resolving IPs once and
// dialing the verified IP literal directly), HTTP redirects, and credential forwarding.
type DestinationPolicy struct {
	// AllowLoopback permits 127.0.0.0/8 and ::1 (useful for local development and tests).
	AllowLoopback bool
	// AllowPrivateNetworks permits RFC 1918 (10/8, 172.16/12, 192.168/16) and RFC 4193 (fc00::/7)
	// private service networks. Link-local 169.254.0.0/16 and fe80::/10 remain blocked.
	AllowPrivateNetworks bool
	// AllowedCIDRs optionally restricts destinations to explicit CIDR blocks (e.g. ["10.20.0.0/16"]).
	AllowedCIDRs []string
	// DeniedCIDRs specifies additional CIDR blocks that are always denied.
	DeniedCIDRs []string
	// AllowedHosts optionally restricts target hostnames to an allowlist (exact or "*.example.internal").
	AllowedHosts []string
	// AllowedPorts optionally restricts target ports; when empty, dangerous infrastructure ports
	// (22, 23, 25, 110, 143, 445, 3306, 5432, 6379, 27017) are blocked unless explicitly listed.
	AllowedPorts []int
	// LookupIP allows deterministic DNS resolution testing (defaults to net.DefaultResolver.LookupIP).
	LookupIP func(ctx context.Context, network, host string) ([]net.IP, error)
}

// DefaultDestinationPolicy returns a policy suitable for private service networks while
// blocking loopback, link-local metadata endpoints, multicast, unspecified, and redirects.
func DefaultDestinationPolicy() DestinationPolicy {
	return DestinationPolicy{
		AllowLoopback:        false,
		AllowPrivateNetworks: true,
	}
}

// LocalDevDestinationPolicy permits loopback and private service networks while still
// blocking link-local cloud metadata (169.254.169.254), unspecified, multicast, and redirects.
func LocalDevDestinationPolicy() DestinationPolicy {
	return DestinationPolicy{
		AllowLoopback:        true,
		AllowPrivateNetworks: true,
	}
}

var defaultBlockedPorts = map[int]bool{
	22:    true, // SSH
	23:    true, // Telnet
	25:    true, // SMTP
	110:   true, // POP3
	143:   true, // IMAP
	445:   true, // SMB
	3306:  true, // MySQL
	5432:  true, // PostgreSQL
	6379:  true, // Redis
	11211: true, // Memcached
	27017: true, // MongoDB
}

// ValidateHostPortAndResolve resolves host, checks every resolved IP and port against p,
// and returns the first verified IP literal to dial (preventing DNS rebinding).
func (p DestinationPolicy) ValidateHostPortAndResolve(ctx context.Context, host string, port int) (net.IP, error) {
	cleanHost := strings.TrimSpace(host)
	if cleanHost == "" {
		return nil, newError(CodeProbeBlocked, "empty probe host", ErrProbeBlocked)
	}
	if port < 1 || port > 65535 {
		return nil, newError(CodeProbeBlocked, fmt.Sprintf("invalid probe port %d", port), ErrProbeBlocked)
	}

	// Check port policy
	if len(p.AllowedPorts) > 0 {
		allowed := false
		for _, ap := range p.AllowedPorts {
			if ap == port {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, newError(CodeProbeBlocked, fmt.Sprintf("probe port %d is not in AllowedPorts", port), ErrProbeBlocked)
		}
	} else if defaultBlockedPorts[port] {
		return nil, newError(CodeProbeBlocked, fmt.Sprintf("probe port %d is blocked by default infrastructure port policy", port), ErrProbeBlocked)
	}

	// Check hostname allowlist if configured
	if len(p.AllowedHosts) > 0 {
		if !matchesScopePatterns(p.AllowedHosts, cleanHost) {
			return nil, newError(CodeProbeBlocked, fmt.Sprintf("probe host %q is not in AllowedHosts", cleanHost), ErrProbeBlocked)
		}
	}

	var ips []net.IP
	if literalIP := net.ParseIP(cleanHost); literalIP != nil {
		ips = []net.IP{literalIP}
	} else {
		lookup := p.LookupIP
		if lookup == nil {
			lookup = net.DefaultResolver.LookupIP
		}
		resolved, err := lookup(ctx, "ip", cleanHost)
		if err != nil || len(resolved) == 0 {
			return nil, newError(CodeProbeBlocked, fmt.Sprintf("DNS resolution failed for probe host %q: %v", cleanHost, err), ErrProbeBlocked)
		}
		ips = resolved
	}

	// Every resolved IP must pass policy validation so a dual-record DNS rebinding response
	// (e.g. [10.0.0.5, 169.254.169.254]) is rejected immediately.
	for _, ip := range ips {
		if err := p.ValidateIP(ip); err != nil {
			return nil, err
		}
	}
	return ips[0], nil
}

// ValidateIP checks a single net.IP against DestinationPolicy.
func (p DestinationPolicy) ValidateIP(ip net.IP) error {
	if ip == nil {
		return newError(CodeProbeBlocked, "nil IP address", ErrProbeBlocked)
	}
	// Always block unspecified (0.0.0.0, ::), multicast, link-local unicast/multicast (169.254.0.0/16, fe80::/10)
	if ip.IsUnspecified() {
		return newError(CodeProbeBlocked, fmt.Sprintf("unspecified IP %s is blocked", ip.String()), ErrProbeBlocked)
	}
	if ip.IsMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsLinkLocalMulticast() {
		return newError(CodeProbeBlocked, fmt.Sprintf("multicast IP %s is blocked", ip.String()), ErrProbeBlocked)
	}
	if ip.IsLinkLocalUnicast() || isIPv4LinkLocal(ip) {
		return newError(CodeProbeBlocked, fmt.Sprintf("link-local/metadata IP %s is blocked", ip.String()), ErrProbeBlocked)
	}
	if v4 := ip.To4(); v4 != nil && (v4[0] == 0 || v4.Equal(net.IPv4bcast)) {
		return newError(CodeProbeBlocked, fmt.Sprintf("broadcast/zero-network IP %s is blocked", ip.String()), ErrProbeBlocked)
	}

	// Check explicit DeniedCIDRs
	for _, cidrStr := range p.DeniedCIDRs {
		if _, netBlock, err := net.ParseCIDR(strings.TrimSpace(cidrStr)); err == nil && netBlock.Contains(ip) {
			return newError(CodeProbeBlocked, fmt.Sprintf("IP %s matched DeniedCIDR %s", ip.String(), cidrStr), ErrProbeBlocked)
		}
	}

	// Check loopback
	if ip.IsLoopback() {
		if !p.AllowLoopback {
			return newError(CodeProbeBlocked, fmt.Sprintf("loopback IP %s is blocked by DestinationPolicy", ip.String()), ErrProbeBlocked)
		}
		return nil
	}

	// Check explicit AllowedCIDRs if specified
	if len(p.AllowedCIDRs) > 0 {
		matched := false
		for _, cidrStr := range p.AllowedCIDRs {
			if _, netBlock, err := net.ParseCIDR(strings.TrimSpace(cidrStr)); err == nil && netBlock.Contains(ip) {
				matched = true
				break
			}
		}
		if !matched {
			return newError(CodeProbeBlocked, fmt.Sprintf("IP %s is outside AllowedCIDRs", ip.String()), ErrProbeBlocked)
		}
	}

	// Check private RFC 1918 / RFC 4193
	if ip.IsPrivate() && !p.AllowPrivateNetworks {
		return newError(CodeProbeBlocked, fmt.Sprintf("private network IP %s is blocked by DestinationPolicy", ip.String()), ErrProbeBlocked)
	}
	return nil
}

func isIPv4LinkLocal(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 169 && v4[1] == 254
}

// SafeDialContext returns a dial function that resolves DNS through DestinationPolicy
// and dials the verified IP literal directly to prevent DNS rebinding.
func (p DestinationPolicy) SafeDialContext(dialTimeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialTimeout <= 0 {
		dialTimeout = 2 * time.Second
	}
	dialer := &net.Dialer{Timeout: dialTimeout}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, newError(CodeProbeBlocked, fmt.Sprintf("invalid probe dial address %q: %v", addr, err), ErrProbeBlocked)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil {
			return nil, newError(CodeProbeBlocked, fmt.Sprintf("invalid probe dial port %q: %v", portStr, err), ErrProbeBlocked)
		}
		verifiedIP, err := p.ValidateHostPortAndResolve(ctx, host, port)
		if err != nil {
			return nil, err
		}
		targetLiteral := net.JoinHostPort(verifiedIP.String(), strconv.Itoa(port))
		return dialer.DialContext(ctx, network, targetLiteral)
	}
}

// NewSafeProbeHTTPClient constructs an *http.Client that enforces DestinationPolicy,
// refuses all HTTP redirects, and never attaches cookies.
func (p DestinationPolicy) NewSafeProbeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	tr := &http.Transport{
		DialContext:           p.SafeDialContext(timeout),
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     true,
		MaxIdleConns:          16,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
