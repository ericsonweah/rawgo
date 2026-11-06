package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// Reserved / special-purpose IP prefixes blocked by default unless explicitly permitted.
// Adapted from RawGo-owned implementation in primitives/security and primitives/discovery.
var (
	alwaysBlockedPrefixes = mustParsePrefixes([]string{
		"0.0.0.0/8",       // Unspecified IPv4
		"169.254.0.0/16",  // IPv4 link-local / cloud metadata (169.254.169.254)
		"224.0.0.0/4",     // IPv4 multicast
		"240.0.0.0/4",     // IPv4 reserved/broadcast
		"255.255.255.255/32",
		"::/128",          // Unspecified IPv6
		"fe80::/10",       // IPv6 link-local
		"ff00::/8",        // IPv6 multicast
	})

	loopbackPrefixes = mustParsePrefixes([]string{
		"127.0.0.0/8",
		"::1/128",
	})

	privateNetworkPrefixes = mustParsePrefixes([]string{
		"10.0.0.0/8",
		"100.64.0.0/10",
		"172.16.0.0/12",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"100::/64",
		"2001:2::/48",
		"2001:db8::/32",
		"fc00::/7",
	})
)

func mustParsePrefixes(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			panic(err)
		}
		out = append(out, p)
	}
	return out
}

func parseCIDROrIP(raw string) (netip.Prefix, error) {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// DestinationPolicy defines SSRF, DNS-rebinding, host, CIDR, and port restrictions
// enforced at configuration validation time and on every outbound TCP dial (including active probes).
type DestinationPolicy struct {
	// AllowLoopback permits 127.0.0.0/8 and ::1 upstreams (default true for reverse proxies co-located with local services; set DisallowLoopback to block).
	AllowLoopback bool `json:"allow_loopback"`
	// DisallowLoopback explicitly blocks 127.0.0.0/8 and ::1 even if AllowLoopback is true.
	DisallowLoopback bool `json:"disallow_loopback,omitempty"`
	// AllowPrivateNetworks permits RFC 1918 / RFC 6598 / RFC 4193 private internal upstream addresses (default true for internal backend pools; set DisallowPrivateNetworks to block).
	AllowPrivateNetworks bool `json:"allow_private_networks"`
	// DisallowPrivateNetworks explicitly blocks private internal network ranges unless matched by AllowedCIDRs.
	DisallowPrivateNetworks bool `json:"disallow_private_networks,omitempty"`
	// AllowedHosts, if non-empty, restricts upstream backend hosts to exact or "*.suffix" matches in this list.
	AllowedHosts []string `json:"allowed_hosts,omitempty"`
	// AllowedPorts, if non-empty, restricts upstream ports to this explicit list.
	AllowedPorts []int `json:"allowed_ports,omitempty"`
	// AllowAnyPort permits any valid TCP port (1..65535) not in DeniedPorts.
	AllowAnyPort bool `json:"allow_any_port,omitempty"`
	// DeniedPorts blocks specific TCP ports (defaults to dangerous non-HTTP infrastructure ports 22, 23, 25, 110, 143, 445, 3306, 5432, 6379, 11211, 27017 unless explicitly listed in AllowedPorts).
	DeniedPorts []int `json:"denied_ports,omitempty"`
	// AllowedCIDRs explicitly permits specific IP addresses or CIDR ranges (takes precedence over DisallowLoopback / DisallowPrivateNetworks).
	AllowedCIDRs []string `json:"allowed_cidrs,omitempty"`
	// DeniedCIDRs explicitly blocks specific IP addresses or CIDR ranges (takes highest precedence).
	DeniedCIDRs []string `json:"denied_cidrs,omitempty"`
	// Resolver is an optional custom DNS lookup function for testing DNS rebinding scenarios.
	Resolver func(ctx context.Context, host string) ([]netip.Addr, error) `json:"-"`
}

// DefaultDestinationPolicy returns the default DestinationPolicy for reverse-proxy pools:
// allows authorized private and loopback application servers while blocking unspecified (0.0.0.0/::),
// link-local cloud metadata (169.254.0.0/16, fe80::/10), multicast, broadcast, and dangerous non-HTTP ports.
func DefaultDestinationPolicy() DestinationPolicy {
	return DestinationPolicy{
		AllowLoopback:        true,
		AllowPrivateNetworks: true,
		AllowAnyPort:         true,
		DeniedPorts:          []int{22, 23, 25, 110, 143, 445, 3306, 5432, 6379, 11211, 27017},
	}
}

type compiledDestinationPolicy struct {
	allowLoopback    bool
	allowPrivate     bool
	allowAnyPort     bool
	allowedHosts     []string
	allowedPorts     map[int]struct{}
	deniedPorts      map[int]struct{}
	allowedPrefixes  []netip.Prefix
	deniedPrefixes   []netip.Prefix
	resolver         func(ctx context.Context, host string) ([]netip.Addr, error)
}

func compileDestinationPolicy(pol DestinationPolicy) (*compiledDestinationPolicy, error) {
	// If caller passed a zero-value DestinationPolicy, apply DefaultDestinationPolicy defaults
	// unless DisallowLoopback or DisallowPrivateNetworks or explicit CIDRs/Ports/Hosts were set.
	isZero := !pol.AllowLoopback && !pol.DisallowLoopback &&
		!pol.AllowPrivateNetworks && !pol.DisallowPrivateNetworks &&
		!pol.AllowAnyPort && len(pol.AllowedHosts) == 0 &&
		len(pol.AllowedPorts) == 0 && len(pol.DeniedPorts) == 0 &&
		len(pol.AllowedCIDRs) == 0 && len(pol.DeniedCIDRs) == 0 && pol.Resolver == nil
	if isZero {
		pol = DefaultDestinationPolicy()
	}

	allowLoop := pol.AllowLoopback && !pol.DisallowLoopback
	allowPriv := pol.AllowPrivateNetworks && !pol.DisallowPrivateNetworks

	allowedPorts := make(map[int]struct{}, len(pol.AllowedPorts))
	for _, p := range pol.AllowedPorts {
		if p < 1 || p > 65535 {
			return nil, newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid allowed_port %d", p))
		}
		allowedPorts[p] = struct{}{}
	}

	deniedPorts := make(map[int]struct{}, len(pol.DeniedPorts))
	defaultDenied := []int{22, 23, 25, 110, 143, 445, 3306, 5432, 6379, 11211, 27017}
	portsToDeny := pol.DeniedPorts
	if len(portsToDeny) == 0 {
		portsToDeny = defaultDenied
	}
	for _, p := range portsToDeny {
		if p < 1 || p > 65535 {
			return nil, newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid denied_port %d", p))
		}
		if _, explicitlyAllowed := allowedPorts[p]; !explicitlyAllowed {
			deniedPorts[p] = struct{}{}
		}
	}

	var allowedHosts []string
	for _, h := range pol.AllowedHosts {
		nh, err := normalizeHostPattern(h)
		if err != nil {
			return nil, newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid allowed_host %q: %v", h, err))
		}
		allowedHosts = append(allowedHosts, nh)
	}

	var allowedPrefixes []netip.Prefix
	for _, c := range pol.AllowedCIDRs {
		p, err := parseCIDROrIP(c)
		if err != nil {
			return nil, newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid allowed_cidr %q: %v", c, err))
		}
		allowedPrefixes = append(allowedPrefixes, p)
	}

	var deniedPrefixes []netip.Prefix
	for _, c := range pol.DeniedCIDRs {
		p, err := parseCIDROrIP(c)
		if err != nil {
			return nil, newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid denied_cidr %q: %v", c, err))
		}
		deniedPrefixes = append(deniedPrefixes, p)
	}

	return &compiledDestinationPolicy{
		allowLoopback:   allowLoop,
		allowPrivate:    allowPriv,
		allowAnyPort:    pol.AllowAnyPort || len(allowedPorts) == 0,
		allowedHosts:    allowedHosts,
		allowedPorts:    allowedPorts,
		deniedPorts:     deniedPorts,
		allowedPrefixes: allowedPrefixes,
		deniedPrefixes:  deniedPrefixes,
		resolver:        pol.Resolver,
	}, nil
}

func (d *compiledDestinationPolicy) validateConfiguredTarget(scheme, host string, port int) error {
	if scheme != "http" && scheme != "https" {
		return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("scheme %q is not permitted", scheme))
	}
	if err := d.validatePort(port); err != nil {
		return err
	}
	if err := d.validateHost(host); err != nil {
		return err
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if err := d.validateAddr(ip); err != nil {
			return err
		}
	}
	return nil
}

func (d *compiledDestinationPolicy) validatePort(port int) error {
	if port < 1 || port > 65535 {
		return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("port %d is out of range", port))
	}
	if _, denied := d.deniedPorts[port]; denied {
		return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("port %d is blocked by destination policy", port))
	}
	if len(d.allowedPorts) > 0 {
		if _, ok := d.allowedPorts[port]; !ok {
			return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("port %d is not in allowed_ports", port))
		}
	}
	return nil
}

func (d *compiledDestinationPolicy) validateHost(host string) error {
	clean := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if clean == "" {
		return newError(CodeDestinationBlocked, ErrDestinationBlocked, "empty destination host")
	}
	if len(d.allowedHosts) == 0 {
		return nil
	}
	for _, pattern := range d.allowedHosts {
		if matchHostPattern(pattern, clean) {
			return nil
		}
	}
	return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("host %q is not permitted by allowed_hosts", clean))
}

func (d *compiledDestinationPolicy) validateAddr(addr netip.Addr) error {
	if !addr.IsValid() {
		return newError(CodeDestinationBlocked, ErrDestinationBlocked, "invalid IP address")
	}
	addr = addr.Unmap()

	for _, denied := range d.deniedPrefixes {
		if denied.Contains(addr) {
			return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("IP %s matches denied CIDR %s", addr, denied))
		}
	}
	for _, blocked := range alwaysBlockedPrefixes {
		if blocked.Contains(addr) {
			// Check if explicitly overridden in allowedPrefixes (never allow unspecified 0.0.0.0/:: even then)
			if addr.IsUnspecified() {
				return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("unspecified IP %s is always blocked", addr))
			}
			allowed := false
			for _, ap := range d.allowedPrefixes {
				if ap.Contains(addr) {
					allowed = true
					break
				}
			}
			if !allowed {
				return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("IP %s is blocked (link-local/metadata/multicast/reserved)", addr))
			}
		}
	}

	for _, ap := range d.allowedPrefixes {
		if ap.Contains(addr) {
			return nil
		}
	}

	for _, lp := range loopbackPrefixes {
		if lp.Contains(addr) {
			if !d.allowLoopback {
				return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("loopback IP %s is blocked by destination policy", addr))
			}
			return nil
		}
	}

	for _, pp := range privateNetworkPrefixes {
		if pp.Contains(addr) {
			if !d.allowPrivate {
				return newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("private network IP %s is blocked by destination policy", addr))
			}
			return nil
		}
	}

	return nil
}

// safeDialContext returns a DialContext function that enforces DestinationPolicy and prevents DNS rebinding
// by resolving the hostname once, verifying every returned IP address against the policy, and dialing
// the verified IP literal directly.
func (d *compiledDestinationPolicy) safeDialContext(dialTimeout, keepAlive time.Duration, pinnedHost string, pinnedPort int) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialTimeout <= 0 {
		dialTimeout = 3 * time.Second
	}
	if keepAlive <= 0 {
		keepAlive = 30 * time.Second
	}
	baseDialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: keepAlive,
	}

	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, wrapError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("invalid dial address %q", addr), err)
		}
		portNum := 0
		for i := 0; i < len(portStr); i++ {
			if portStr[i] < '0' || portStr[i] > '9' {
				return nil, newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("invalid dial port %q", portStr))
			}
			portNum = portNum*10 + int(portStr[i]-'0')
		}

		// Pinning guarantee: if this transport belongs to a specific backend, disallow dialing any other host or port.
		if pinnedHost != "" && !strings.EqualFold(strings.Trim(host, "[]"), strings.Trim(pinnedHost, "[]")) {
			return nil, newError(CodeDestinationBlocked, ErrDestinationBlocked,
				fmt.Sprintf("dial host %q does not match pinned backend host %q", host, pinnedHost))
		}
		if pinnedPort > 0 && portNum != pinnedPort {
			return nil, newError(CodeDestinationBlocked, ErrDestinationBlocked,
				fmt.Sprintf("dial port %d does not match pinned backend port %d", portNum, pinnedPort))
		}

		if err := d.validatePort(portNum); err != nil {
			return nil, err
		}
		if err := d.validateHost(host); err != nil {
			return nil, err
		}

		// Literal IP fast path
		if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
			if err := d.validateAddr(ip); err != nil {
				return nil, err
			}
			return baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), portStr))
		}

		// Resolve DNS and validate ALL returned IP records to defeat dual-record DNS rebinding
		var resolved []netip.Addr
		if d.resolver != nil {
			resolved, err = d.resolver(ctx, host)
		} else {
			ips, lookupErr := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			err = lookupErr
			resolved = ips
		}
		if err != nil {
			return nil, err
		}
		if len(resolved) == 0 {
			return nil, newError(CodeDestinationBlocked, ErrDestinationBlocked, fmt.Sprintf("no IP addresses resolved for %q", host))
		}
		for _, ip := range resolved {
			if err := d.validateAddr(ip); err != nil {
				return nil, err
			}
		}

		var lastErr error
		for _, ip := range resolved {
			targetAddr := net.JoinHostPort(ip.Unmap().String(), portStr)
			conn, dialErr := baseDialer.DialContext(ctx, network, targetAddr)
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func buildTLSConfig(cfg TLSConfig, defaultServerName string) (*tls.Config, error) {
	minVer := cfg.MinVersion
	if minVer == 0 {
		minVer = tls.VersionTLS12
	}
	if minVer < tls.VersionTLS10 || minVer > tls.VersionTLS13 {
		return nil, fmt.Errorf("unsupported TLS MinVersion 0x%x", minVer)
	}

	serverName := strings.TrimSpace(cfg.ServerName)
	if serverName == "" {
		serverName = strings.TrimSpace(defaultServerName)
	}
	// If serverName is an IP literal, Go's crypto/tls verifies IP SANs automatically when ServerName is the IP or host.

	tlsCfg := &tls.Config{
		MinVersion:         minVer,
		ServerName:         serverName,
		InsecureSkipVerify: cfg.InsecureSkipVerify,
	}

	if cfg.RootCAs != nil {
		tlsCfg.RootCAs = cfg.RootCAs.Clone()
	} else if len(cfg.RootCAPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(cfg.RootCAPEM) {
			return nil, fmt.Errorf("failed to parse RootCAPEM bundle")
		}
		tlsCfg.RootCAs = pool
	}

	if len(cfg.ClientCertificates) > 0 {
		tlsCfg.Certificates = append([]tls.Certificate(nil), cfg.ClientCertificates...)
	}
	if len(cfg.ClientCertPEM) > 0 || len(cfg.ClientKeyPEM) > 0 {
		cert, err := tls.X509KeyPair(cfg.ClientCertPEM, cfg.ClientKeyPEM)
		if err != nil {
			return nil, fmt.Errorf("failed to parse mTLS client key pair: %w", err)
		}
		tlsCfg.Certificates = append(tlsCfg.Certificates, cert)
	}

	return tlsCfg, nil
}

// ============================================================================
// Trusted Proxy & Forwarding Metadata Policy
// ============================================================================

// TrustedProxyPolicy controls whether incoming Forwarded, X-Forwarded-*, and X-Real-IP
// headers from the immediate peer (r.RemoteAddr) are trusted or stripped/overwritten.
type TrustedProxyPolicy struct {
	// TrustLoopback trusts X-Forwarded-* headers when r.RemoteAddr is 127.0.0.0/8 or ::1 (default false).
	TrustLoopback bool `json:"trust_loopback,omitempty"`
	// TrustedCIDRs lists explicit proxy IPs or CIDRs allowed to supply X-Forwarded-* headers.
	TrustedCIDRs []string `json:"trusted_cidrs,omitempty"`
	// EmitForwardedHeader also sets the standardized RFC 7239 "Forwarded" header on outbound requests.
	EmitForwardedHeader bool `json:"emit_forwarded_header,omitempty"`
}

type compiledTrustedProxyPolicy struct {
	trustLoopback bool
	trustedCIDRs  []netip.Prefix
	emitRFC7239   bool
}

func compileTrustedProxyPolicy(pol TrustedProxyPolicy) (*compiledTrustedProxyPolicy, error) {
	prefixes := make([]netip.Prefix, 0, len(pol.TrustedCIDRs))
	for _, raw := range pol.TrustedCIDRs {
		p, err := parseCIDROrIP(raw)
		if err != nil {
			return nil, newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid trusted_cidr %q: %v", raw, err))
		}
		prefixes = append(prefixes, p)
	}
	return &compiledTrustedProxyPolicy{
		trustLoopback: pol.TrustLoopback,
		trustedCIDRs:  prefixes,
		emitRFC7239:   pol.EmitForwardedHeader,
	}, nil
}

func (tp *compiledTrustedProxyPolicy) isTrustedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if tp.trustLoopback && addr.IsLoopback() {
		return true
	}
	for _, p := range tp.trustedCIDRs {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// applyForwardingHeaders sanitizes and populates X-Forwarded-For, X-Forwarded-Proto,
// X-Forwarded-Host, X-Real-IP, and optionally RFC 7239 Forwarded on outReq based on inReq and tp.
// It returns the resolved client IP for affinity/logging.
func (tp *compiledTrustedProxyPolicy) applyForwardingHeaders(inReq, outReq *http.Request) string {
	// Always remove untrusted client-supplied forwarding headers first
	outReq.Header.Del("Forwarded")
	outReq.Header.Del("X-Forwarded-For")
	outReq.Header.Del("X-Forwarded-Host")
	outReq.Header.Del("X-Forwarded-Proto")
	outReq.Header.Del("X-Forwarded-Port")
	outReq.Header.Del("X-Real-IP")

	peerIPStr := extractRemoteIP(inReq.RemoteAddr)
	peerAddr, _ := netip.ParseAddr(peerIPStr)
	peerTrusted := tp != nil && tp.isTrustedAddr(peerAddr)

	clientIP := peerIPStr
	var xffChain []string

	if peerTrusted {
		// Walk prior X-Forwarded-For right-to-left to find the first untrusted client IP
		rawXFF := inReq.Header.Values("X-Forwarded-For")
		var tokens []string
		for _, line := range rawXFF {
			for part := range strings.SplitSeq(line, ",") {
				tok := strings.TrimSpace(part)
				if tok != "" && isValidHeaderValue(tok) {
					if parsed, err := netip.ParseAddr(tok); err == nil {
						tokens = append(tokens, parsed.Unmap().String())
					}
				}
			}
		}
		if len(tokens) > 0 {
			xffChain = append(xffChain, tokens...)
			clientIP = tokens[0]
			for i := len(tokens) - 1; i >= 0; i-- {
				ip, err := netip.ParseAddr(tokens[i])
				if err != nil || !tp.isTrustedAddr(ip) {
					clientIP = tokens[i]
					break
				}
			}
		}
	}

	if peerIPStr != "" {
		xffChain = append(xffChain, peerIPStr)
	}
	if len(xffChain) > 0 {
		outReq.Header.Set("X-Forwarded-For", strings.Join(xffChain, ", "))
	}
	if clientIP != "" {
		outReq.Header.Set("X-Real-IP", clientIP)
	}

	// Resolve scheme
	proto := "http"
	if inReq.TLS != nil {
		proto = "https"
	}
	if peerTrusted {
		if priorProto := strings.ToLower(strings.TrimSpace(inReq.Header.Get("X-Forwarded-Proto"))); priorProto == "http" || priorProto == "https" {
			proto = priorProto
		}
	}
	outReq.Header.Set("X-Forwarded-Proto", proto)

	// Resolve original Host
	fwdHost := inReq.Host
	if peerTrusted {
		if priorHost := strings.TrimSpace(inReq.Header.Get("X-Forwarded-Host")); priorHost != "" && isValidInboundHost(priorHost) {
			fwdHost = priorHost
		}
	}
	if fwdHost != "" {
		outReq.Header.Set("X-Forwarded-Host", fwdHost)
	}

	if tp != nil && tp.emitRFC7239 && peerIPStr != "" {
		forVal := peerIPStr
		if peerAddr.Is6() {
			forVal = `"\[` + peerIPStr + `\]"`
		}
		fwdEntry := fmt.Sprintf("for=%s;proto=%s", forVal, proto)
		if fwdHost != "" {
			fwdEntry += fmt.Sprintf(";host=%q", fwdHost)
		}
		if peerTrusted {
			if priorFwd := strings.TrimSpace(inReq.Header.Get("Forwarded")); priorFwd != "" && isValidHeaderValue(priorFwd) {
				fwdEntry = priorFwd + ", " + fwdEntry
			}
		}
		outReq.Header.Set("Forwarded", fwdEntry)
	}

	return clientIP
}

func extractRemoteIP(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		if ip, pErr := netip.ParseAddr(strings.Trim(host, "[]")); pErr == nil {
			return ip.Unmap().String()
		}
		return host
	}
	if ip, err := netip.ParseAddr(strings.Trim(remoteAddr, "[]")); err == nil {
		return ip.Unmap().String()
	}
	return ""
}

// ============================================================================
// Hop-by-Hop Header Hygiene & HTTP Input Validation
// ============================================================================

var standardHopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Proxy-Connection":    {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

func isHopByHopHeaderName(name string) bool {
	_, ok := standardHopByHopHeaders[http.CanonicalHeaderKey(strings.TrimSpace(name))]
	return ok
}

// stripHopByHopHeaders removes RFC 2616 / RFC 7230 hop-by-hop headers and all
// Connection-nominated headers from h. If preserveWebSocketUpgrade is true and h
// contains a valid "Connection: Upgrade" + "Upgrade: websocket", those two headers
// are retained while any other Connection-nominated headers are still stripped.
func stripHopByHopHeaders(h http.Header, preserveWebSocketUpgrade bool) {
	if h == nil {
		return
	}
	isWS := preserveWebSocketUpgrade && isWebSocketUpgradeHeader(h)

	for _, connVal := range h.Values("Connection") {
		for token := range strings.SplitSeq(connVal, ",") {
			field := textproto.TrimString(token)
			if field == "" {
				continue
			}
			if isWS && strings.EqualFold(field, "Upgrade") {
				continue
			}
			h.Del(field)
		}
	}

	teTrailers := false
	for _, teVal := range h.Values("Te") {
		for token := range strings.SplitSeq(teVal, ",") {
			if strings.EqualFold(textproto.TrimString(token), "trailers") {
				teTrailers = true
			}
		}
	}

	for hdr := range standardHopByHopHeaders {
		if isWS && (hdr == "Connection" || hdr == "Upgrade") {
			continue
		}
		h.Del(hdr)
	}

	if isWS {
		h.Set("Connection", "Upgrade")
		h.Set("Upgrade", "websocket")
	}
	if teTrailers {
		h.Set("Te", "trailers")
	}
}

func isWebSocketUpgradeHeader(h http.Header) bool {
	hasConnUpgrade := false
	for _, connVal := range h.Values("Connection") {
		for token := range strings.SplitSeq(connVal, ",") {
			if strings.EqualFold(textproto.TrimString(token), "Upgrade") {
				hasConnUpgrade = true
				break
			}
		}
	}
	if !hasConnUpgrade {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(h.Get("Upgrade")), "websocket")
}

// isValidWebSocketUpgradeRequest checks if r is a syntactically valid HTTP/1.1 GET WebSocket upgrade request.
func isValidWebSocketUpgradeRequest(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet || r.ProtoMajor != 1 || r.ProtoMinor < 1 {
		return false
	}
	return isWebSocketUpgradeHeader(r.Header)
}

// validateInboundRequest performs defensive HTTP boundary validation against malformed Host headers,
// conflicting framing, open-proxy absolute URIs, CONNECT requests, and NUL/control byte injection.
func validateInboundRequest(r *http.Request) error {
	if r == nil || r.URL == nil {
		return newError(CodePolicyRejected, ErrPolicyRejected, "nil request or URL")
	}
	if r.Method == http.MethodConnect {
		return newError(CodePolicyRejected, ErrPolicyRejected, "CONNECT tunnel requests are not permitted")
	}
	if !isValidHTTPMethod(r.Method) {
		return newError(CodePolicyRejected, ErrPolicyRejected, "invalid HTTP method token")
	}
	// Reject multiple Host headers (RFC 9112 section 3.2 request smuggling vector)
	if len(r.Header.Values("Host")) > 1 {
		return newError(CodePolicyRejected, ErrPolicyRejected, "multiple Host headers are not permitted")
	}
	if r.Host != "" && !isValidInboundHost(r.Host) {
		return newError(CodePolicyRejected, ErrPolicyRejected, "malformed Host header")
	}
	// If request-target was in absolute-form (e.g. GET http://other-host/path), ensure Scheme is http/https
	// and Host in URL (if present) is valid and matches r.Host (prevents open-proxy abuse).
	if r.URL.Scheme != "" {
		s := strings.ToLower(r.URL.Scheme)
		if s != "http" && s != "https" {
			return newError(CodePolicyRejected, ErrPolicyRejected, "unsupported URL scheme in request")
		}
	}
	if r.URL.User != nil {
		return newError(CodePolicyRejected, ErrPolicyRejected, "userinfo in request URL is not permitted")
	}
	if r.URL.Host != "" {
		if !isValidInboundHost(r.URL.Host) {
			return newError(CodePolicyRejected, ErrPolicyRejected, "malformed URL authority")
		}
		if r.Host != "" && !strings.EqualFold(r.URL.Host, r.Host) {
			return newError(CodePolicyRejected, ErrPolicyRejected, "mismatched URL authority and Host header")
		}
	}
	// Reject conflicting Transfer-Encoding and Content-Length headers if both appear in raw header map
	if len(r.Header.Values("Transfer-Encoding")) > 0 && len(r.Header.Values("Content-Length")) > 0 {
		return newError(CodePolicyRejected, ErrPolicyRejected, "conflicting Transfer-Encoding and Content-Length headers")
	}
	if len(r.Header.Values("Content-Length")) > 1 {
		first := strings.TrimSpace(r.Header.Values("Content-Length")[0])
		for _, cl := range r.Header.Values("Content-Length")[1:] {
			if strings.TrimSpace(cl) != first {
				return newError(CodePolicyRejected, ErrPolicyRejected, "conflicting multiple Content-Length headers")
			}
		}
	}
	// Validate path and raw path for null bytes, control chars, backslashes, or dot-segment traversal
	if containsControlOrNull(r.URL.Path) || containsControlOrNull(r.URL.RawPath) || containsControlOrNull(r.URL.RawQuery) {
		return newError(CodePolicyRejected, ErrPolicyRejected, "control characters or null bytes in URL")
	}
	if strings.Contains(r.URL.Path, "\\") || strings.Contains(r.URL.RawPath, "\\") {
		return newError(CodePolicyRejected, ErrPolicyRejected, "backslash in request path is not permitted")
	}
	if containsEncodedNullOrControl(r.URL.RawPath) || containsEncodedNullOrControl(r.URL.RawQuery) {
		return newError(CodePolicyRejected, ErrPolicyRejected, "percent-encoded null or control byte in URL")
	}
	if hasDotSegments(r.URL.Path) || hasEncodedDotSegments(r.URL.RawPath) {
		return newError(CodePolicyRejected, ErrPolicyRejected, "dot-segment path traversal is not permitted")
	}

	return nil
}

func isValidInboundHost(h string) bool {
	if h == "" || len(h) > 255 || containsControlOrNull(h) {
		return false
	}
	if strings.ContainsAny(h, " \t/\\@?#") {
		return false
	}
	host, portStr, err := net.SplitHostPort(h)
	if err != nil {
		if strings.Count(h, ":") > 0 && !strings.HasPrefix(h, "[") {
			return false
		}
		host = strings.Trim(h, "[]")
	} else {
		p, pErr := strconv.Atoi(portStr)
		if pErr != nil || p < 1 || p > 65535 {
			return false
		}
		host = strings.Trim(host, "[]")
	}
	return host != ""
}

func isValidHTTPMethod(m string) bool {
	if m == "" {
		return false
	}
	for i := 0; i < len(m); i++ {
		if !isTokenChar(m[i]) {
			return false
		}
	}
	return true
}

func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isTokenChar(name[i]) {
			return false
		}
	}
	return true
}

func isValidHeaderValue(val string) bool {
	for i := 0; i < len(val); i++ {
		b := val[i]
		if b == 0 || b == '\r' || b == '\n' || (b < 0x20 && b != '\t') || b == 0x7f {
			return false
		}
	}
	return true
}

func isTokenChar(b byte) bool {
	if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

func containsControlOrNull(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			return true
		}
	}
	return false
}

func containsEncodedNullOrControl(raw string) bool {
	for i := 0; i+2 < len(raw); i++ {
		if raw[i] == '%' {
			hi, ok1 := fromHex(raw[i+1])
			lo, ok2 := fromHex(raw[i+2])
			if ok1 && ok2 {
				val := (hi << 4) | lo
				if val < 0x20 || val == 0x7f || val == '\\' {
					return true
				}
			}
		}
	}
	return false
}

func fromHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func hasDotSegments(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func hasEncodedDotSegments(rawPath string) bool {
	if rawPath == "" {
		return false
	}
	lower := strings.ToLower(rawPath)
	for seg := range strings.SplitSeq(lower, "/") {
		decoded := strings.ReplaceAll(seg, "%2e", ".")
		if decoded == "." || decoded == ".." {
			return true
		}
	}
	return false
}

// ============================================================================
// Sensitive Header & Query Redaction
// ============================================================================

var sensitiveQueryKeyNames = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"id_token":      {},
	"api_key":       {},
	"apikey":        {},
	"key":           {},
	"secret":        {},
	"client_secret": {},
	"password":      {},
	"pass":          {},
	"passwd":        {},
	"sig":           {},
	"signature":     {},
	"x-amz-signature": {},
	"code":          {},
}

var sensitiveHeaderNames = map[string]struct{}{
	"Authorization":       {},
	"Proxy-Authorization": {},
	"Cookie":              {},
	"Set-Cookie":          {},
	"X-Api-Key":           {},
	"X-Auth-Token":        {},
	"X-Csrf-Token":        {},
}

// RedactQuery redacts sensitive query parameter values in rawQuery so credentials
// and tokens never leak into logs, observer events, or diagnostic snapshots.
func RedactQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(rawQuery))
	first := true
	for pair := range strings.SplitSeq(rawQuery, "&") {
		if !first {
			b.WriteByte('&')
		}
		first = false
		if pair == "" {
			continue
		}
		k, _, hasEq := strings.Cut(pair, "=")
		lowerKey := strings.ToLower(strings.TrimSpace(k))
		if isSensitiveKey(lowerKey) {
			b.WriteString(k)
			b.WriteString("=[REDACTED]")
		} else if hasEq {
			b.WriteString(pair)
		} else {
			b.WriteString(k)
		}
	}
	return b.String()
}

func isSensitiveKey(lowerKey string) bool {
	if _, ok := sensitiveQueryKeyNames[lowerKey]; ok {
		return true
	}
	for _, substr := range []string{"secret", "password", "token", "api_key", "apikey", "private_key", "credential"} {
		if strings.Contains(lowerKey, substr) {
			return true
		}
	}
	return false
}

// RedactHeaders returns a cloned http.Header with sensitive credential and cookie headers replaced by "[REDACTED]".
func RedactHeaders(h http.Header) http.Header {
	if h == nil {
		return nil
	}
	out := make(http.Header, len(h))
	for k, vv := range h {
		canon := http.CanonicalHeaderKey(k)
		if _, ok := sensitiveHeaderNames[canon]; ok || isSensitiveKey(strings.ToLower(canon)) {
			out[canon] = []string{"[REDACTED]"}
		} else {
			out[canon] = append([]string(nil), vv...)
		}
	}
	return out
}
