package push

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var blockedReservedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // Current network
	netip.MustParsePrefix("100.64.0.0/10"),      // Carrier-Grade NAT (RFC 6598)
	netip.MustParsePrefix("169.254.0.0/16"),     // Link-local / Cloud Metadata (AWS/GCP/Azure)
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),       // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),      // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"),    // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),     // TEST-NET-3
	netip.MustParsePrefix("224.0.0.0/4"),        // IPv4 Multicast
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved for future use
	netip.MustParsePrefix("2001:db8::/32"),      // IPv6 Documentation
	netip.MustParsePrefix("fc00::/7"),           // IPv6 Unique Local (ULA)
	netip.MustParsePrefix("fe80::/10"),          // IPv6 Link-local
	netip.MustParsePrefix("ff00::/8"),           // IPv6 Multicast
	netip.MustParsePrefix("100::/64"),           // IPv6 Discard-Only (RFC 6666)
}

// DestinationPolicyOptions configures outbound endpoint validation, SSRF protection,
// DNS-rebinding defense, redirect handling, and proxy behavior for Web Push requests.
type DestinationPolicyOptions struct {
	// AllowInsecureHTTP permits "http://" endpoints ONLY when explicitly set (for local testing).
	// Production default is false (HTTPS required).
	AllowInsecureHTTP bool

	// AllowLoopback permits 127.0.0.0/8, ::1, and localhost ONLY when explicitly set (for local testing).
	// Production default is false.
	AllowLoopback bool

	// AllowPrivateNetworks permits RFC 1918 private addresses (10/8, 172.16/12, 192.168/16) when explicitly set.
	// Cloud metadata link-local 169.254.0.0/16 and fe80::/10 remain blocked unless explicitly listed in AllowedCIDRs.
	AllowPrivateNetworks bool

	// AllowedPorts restricts outbound destination TCP ports. Defaults to [443] (or [80, 443] if AllowInsecureHTTP).
	AllowedPorts []int

	// AllowAnyPort permits non-standard TCP ports (useful for ephemeral local httptest servers).
	AllowAnyPort bool

	// AllowedHostSuffixes optionally restricts push endpoints to known push-service hostnames or suffixes
	// (e.g., ".googleapis.com", ".push.services.mozilla.com", ".push.apple.com", ".notify.windows.com").
	AllowedHostSuffixes []string

	// AllowedCIDRs explicitly permits specific IP/CIDR prefixes before private/loopback blocks.
	AllowedCIDRs []string

	// DeniedCIDRs explicitly blocks specific IP/CIDR prefixes with highest precedence.
	DeniedCIDRs []string

	// AllowRedirects permits following HTTP 3xx redirects up to MaxRedirects hops (default false).
	// Even when enabled, every redirect target is validated against the policy and Authorization headers
	// are stripped on cross-origin hops.
	AllowRedirects bool

	// MaxRedirects bounds the maximum redirect hops when AllowRedirects is true (default 3).
	MaxRedirects int

	// UseEnvironmentProxy enables http.ProxyFromEnvironment on the default transport (default false).
	UseEnvironmentProxy bool

	// ProxyURL optionally routes outbound requests through an explicit proxy URL.
	ProxyURL *url.URL

	// TLSConfig optionally supplies custom TLS root CAs (e.g. for local httptest.NewTLSServer fixtures).
	// InsecureSkipVerify is rejected unless AllowLoopback is also true.
	TLSConfig *tls.Config

	// DialTimeout bounds TCP socket establishment time (default 5s).
	DialTimeout time.Duration

	// LookupIP is an optional custom DNS resolver hook for deterministic DNS-rebinding testing.
	LookupIP func(ctx context.Context, host string) ([]netip.Addr, error)
}

// DestinationPolicy enforces URL, host, port, IP/CIDR, socket-level DNS-rebinding, and redirect policies.
type DestinationPolicy struct {
	allowInsecureHTTP   bool
	allowLoopback       bool
	allowPrivate        bool
	allowedPorts        map[int]struct{}
	allowAnyPort        bool
	allowedHostSuffixes []string
	allowedPrefixes     []netip.Prefix
	deniedPrefixes      []netip.Prefix
	allowRedirects      bool
	maxRedirects        int
	useEnvProxy         bool
	proxyURL            *url.URL
	tlsConfig           *tls.Config
	dialTimeout         time.Duration
	lookupIP            func(ctx context.Context, host string) ([]netip.Addr, error)
}

// DefaultDestinationPolicy returns the strict production DestinationPolicy:
//   - HTTPS only, port 443 only
//   - Blocks loopback, private, CGNAT, link-local/metadata (169.254.169.254), multicast, and IPv4-mapped IPv6
//   - Blocks all HTTP 3xx redirects
//   - Ignores ambient environment proxies
func DefaultDestinationPolicy() *DestinationPolicy {
	p, _ := NewDestinationPolicy(DestinationPolicyOptions{})
	return p
}

// NewLoopbackTestDestinationPolicy returns a DestinationPolicy tailored for deterministic local
// httptest.NewTLSServer (or httptest.NewServer when allowInsecureHTTP is true) fixtures.
// It permits loopback addresses (127.0.0.1, ::1, localhost) and ephemeral ports while still
// blocking cloud metadata (169.254.0.0/16), RFC 1918 private networks, and redirects.
func NewLoopbackTestDestinationPolicy(allowInsecureHTTP bool, tlsCfg *tls.Config) *DestinationPolicy {
	p, _ := NewDestinationPolicy(DestinationPolicyOptions{
		AllowInsecureHTTP: allowInsecureHTTP,
		AllowLoopback:     true,
		AllowAnyPort:      true,
		TLSConfig:         tlsCfg,
	})
	return p
}

// NewDestinationPolicy validates opts and constructs an immutable DestinationPolicy.
func NewDestinationPolicy(opts DestinationPolicyOptions) (*DestinationPolicy, error) {
	ports := opts.AllowedPorts
	if len(ports) == 0 && !opts.AllowAnyPort {
		if opts.AllowInsecureHTTP {
			ports = []int{80, 443}
		} else {
			ports = []int{443}
		}
	}
	portMap := make(map[int]struct{}, len(ports))
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return nil, fmt.Errorf("%w: invalid allowed port %d", ErrInvalidConfig, p)
		}
		portMap[p] = struct{}{}
	}

	var allowedPrefixes []netip.Prefix
	for _, raw := range opts.AllowedCIDRs {
		pfx, err := parsePrefixOrAddr(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid AllowedCIDR %q: %v", ErrInvalidConfig, raw, err)
		}
		allowedPrefixes = append(allowedPrefixes, pfx)
	}

	var deniedPrefixes []netip.Prefix
	for _, raw := range opts.DeniedCIDRs {
		pfx, err := parsePrefixOrAddr(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid DeniedCIDR %q: %v", ErrInvalidConfig, raw, err)
		}
		deniedPrefixes = append(deniedPrefixes, pfx)
	}

	var suffixes []string
	for _, s := range opts.AllowedHostSuffixes {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			suffixes = append(suffixes, s)
		}
	}

	if opts.TLSConfig != nil && opts.TLSConfig.InsecureSkipVerify && !opts.AllowLoopback {
		return nil, fmt.Errorf("%w: TLS InsecureSkipVerify is forbidden when AllowLoopback is false", ErrInvalidConfig)
	}

	maxRedir := opts.MaxRedirects
	if maxRedir <= 0 {
		maxRedir = 3
	}
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 5 * time.Second
	}

	var clonedTLS *tls.Config
	if opts.TLSConfig != nil {
		clonedTLS = opts.TLSConfig.Clone()
		if clonedTLS.MinVersion == 0 {
			clonedTLS.MinVersion = tls.VersionTLS12
		}
	}

	return &DestinationPolicy{
		allowInsecureHTTP:   opts.AllowInsecureHTTP,
		allowLoopback:       opts.AllowLoopback,
		allowPrivate:        opts.AllowPrivateNetworks,
		allowedPorts:        portMap,
		allowAnyPort:        opts.AllowAnyPort,
		allowedHostSuffixes: suffixes,
		allowedPrefixes:     allowedPrefixes,
		deniedPrefixes:      deniedPrefixes,
		allowRedirects:      opts.AllowRedirects,
		maxRedirects:        maxRedir,
		useEnvProxy:         opts.UseEnvironmentProxy,
		proxyURL:            opts.ProxyURL,
		tlsConfig:           clonedTLS,
		dialTimeout:         dialTimeout,
		lookupIP:            opts.LookupIP,
	}, nil
}

func parsePrefixOrAddr(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "/") {
		pfx, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		addr := pfx.Addr().Unmap()
		return netip.PrefixFrom(addr, pfx.Bits()), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// ValidateAddr validates a resolved netip.Addr against the policy, unmapping IPv4-mapped IPv6
// addresses (e.g. ::ffff:127.0.0.1 -> 127.0.0.1) so IPv4 restrictions cannot be bypassed via IPv6 syntax.
func (p *DestinationPolicy) ValidateAddr(addr netip.Addr) error {
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid IP address", ErrSSRFBlocked)
	}
	unmapped := addr.Unmap()

	for _, denied := range p.deniedPrefixes {
		if denied.Contains(unmapped) {
			return fmt.Errorf("%w: IP %s matches explicit DeniedCIDR %s", ErrSSRFBlocked, unmapped, denied)
		}
	}
	for _, allowed := range p.allowedPrefixes {
		if allowed.Contains(unmapped) {
			return nil
		}
	}

	if unmapped.IsUnspecified() || unmapped.IsMulticast() || unmapped.IsLinkLocalUnicast() || unmapped.IsLinkLocalMulticast() {
		return fmt.Errorf("%w: IP %s is in non-routable or link-local metadata range", ErrSSRFBlocked, unmapped)
	}
	if unmapped.IsLoopback() {
		if !p.allowLoopback {
			return fmt.Errorf("%w: loopback IP %s is blocked", ErrSSRFBlocked, unmapped)
		}
		return nil
	}
	if unmapped.IsPrivate() {
		if !p.allowPrivate {
			return fmt.Errorf("%w: private network IP %s is blocked", ErrSSRFBlocked, unmapped)
		}
		return nil
	}
	for _, reserved := range blockedReservedPrefixes {
		if reserved.Contains(unmapped) {
			return fmt.Errorf("%w: reserved IP %s (%s) is blocked", ErrSSRFBlocked, unmapped, reserved)
		}
	}
	return nil
}

// ValidateIP validates a net.IP against the policy.
func (p *DestinationPolicy) ValidateIP(ip net.IP) error {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return fmt.Errorf("%w: invalid IP address", ErrSSRFBlocked)
	}
	return p.ValidateAddr(addr)
}

// ValidateEndpointURL validates scheme, credentials, host allowlist, port allowlist,
// path presence, and literal IP safety for an outbound Web Push endpoint URL.
func (p *DestinationPolicy) ValidateEndpointURL(rawURL string) (*url.URL, error) {
	u, err := parseAndValidateEndpointStructure(rawURL, p.allowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))

	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		if !p.allowLoopback {
			return nil, fmt.Errorf("%w: local hostname %q is blocked", ErrSSRFBlocked, host)
		}
	}

	if len(p.allowedHostSuffixes) > 0 {
		matched := false
		for _, suffix := range p.allowedHostSuffixes {
			if strings.HasPrefix(suffix, ".") {
				if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
					matched = true
					break
				}
			} else if host == suffix {
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("%w: host %q is not in AllowedHostSuffixes", ErrSSRFBlocked, host)
		}
	}

	port := 443
	if scheme == "http" {
		port = 80
	}
	if portStr := u.Port(); portStr != "" {
		parsedPort, err := strconv.Atoi(portStr)
		if err != nil || parsedPort < 1 || parsedPort > 65535 {
			return nil, fmt.Errorf("%w: invalid port %q", ErrSSRFBlocked, portStr)
		}
		port = parsedPort
	}
	if !p.allowAnyPort {
		if _, ok := p.allowedPorts[port]; !ok {
			return nil, fmt.Errorf("%w: port %d is not permitted", ErrSSRFBlocked, port)
		}
	}

	if addr, err := netip.ParseAddr(host); err == nil {
		if err := p.ValidateAddr(addr); err != nil {
			return nil, err
		}
	}

	return u, nil
}

// buildHTTPTransport constructs a bounded, SSRF-guarded *http.Transport owned by a Sender.
func (p *DestinationPolicy) buildHTTPTransport(maxConns int, maxHeaderBytes int) *http.Transport {
	if maxConns <= 0 {
		maxConns = 32
	}
	dialer := &net.Dialer{
		Timeout:   p.dialTimeout,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("%w: invalid socket address %q", ErrSSRFBlocked, address)
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("%w: non-IP socket address %q", ErrSSRFBlocked, address)
			}
			return p.ValidateAddr(addr)
		},
	}

	var proxyFunc func(*http.Request) (*url.URL, error)
	if p.proxyURL != nil {
		proxyFunc = http.ProxyURL(p.proxyURL)
	} else if p.useEnvProxy {
		proxyFunc = http.ProxyFromEnvironment
	}

	tlsCfg := p.tlsConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}

	return &http.Transport{
		Proxy: proxyFunc,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid dial address %q", ErrSSRFBlocked, addr)
			}
			port, err := strconv.Atoi(portStr)
			if err != nil || (!p.allowAnyPort && !hasAllowedPort(p.allowedPorts, port)) {
				return nil, fmt.Errorf("%w: port %q is not permitted", ErrSSRFBlocked, portStr)
			}

			// If custom LookupIP is configured (or for explicit pre-connect DNS resolution),
			// resolve and validate every candidate IP before dialingthat exact IP literal so
			// DNS rebinding between LookupIP and connect is impossible.
			if p.lookupIP != nil {
				if literalAddr, err := netip.ParseAddr(host); err == nil {
					if err := p.ValidateAddr(literalAddr); err != nil {
						return nil, err
					}
					return dialer.DialContext(ctx, network, net.JoinHostPort(literalAddr.Unmap().String(), portStr))
				}
				addrs, err := p.lookupIP(ctx, host)
				if err != nil || len(addrs) == 0 {
					return nil, fmt.Errorf("%w: DNS lookup failed for %q", ErrTransportFailure, host)
				}
				for _, resolved := range addrs {
					if err := p.ValidateAddr(resolved); err != nil {
						return nil, err
					}
				}
				targetIP := addrs[0].Unmap().String()
				return dialer.DialContext(ctx, network, net.JoinHostPort(targetIP, portStr))
			}

			return dialer.DialContext(ctx, network, addr)
		},
		TLSClientConfig:       tlsCfg,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          maxConns * 2,
		MaxIdleConnsPerHost:   maxConns,
		MaxConnsPerHost:       maxConns * 2,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		MaxResponseHeaderBytes: int64(maxHeaderBytes),
	}
}

func hasAllowedPort(m map[int]struct{}, port int) bool {
	_, ok := m[port]
	return ok
}

// SanitizeProviderErrorBody truncates a push service error response body to maxBytes,
// replaces control characters with spaces, and redacts any embedded capability URLs or tokens.
func SanitizeProviderErrorBody(raw []byte, maxBytes int) string {
	if len(raw) == 0 {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 256
	}
	truncated := false
	if len(raw) > maxBytes {
		raw = raw[:maxBytes]
		truncated = true
	}
	var sb strings.Builder
	sb.Grow(len(raw) + 16)
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b == '\n' || b == '\r' || b == '\t' {
			sb.WriteByte(' ')
		} else if b >= 0x20 && b < 0x7f {
			sb.WriteByte(b)
		} else {
			sb.WriteByte('?')
		}
	}
	cleaned := strings.TrimSpace(sb.String())
	// Redact any http:// or https:// URLs or vapid tokens in provider error text
	fields := strings.Fields(cleaned)
	for i, f := range fields {
		lower := strings.ToLower(f)
		if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
			fields[i] = "[REDACTED_URL]"
		} else if strings.HasPrefix(lower, "t=") || strings.HasPrefix(lower, "eyj") || len(f) > 48 {
			fields[i] = "[REDACTED_TOKEN]"
		}
	}
	res := strings.Join(fields, " ")
	if truncated {
		res += "...[truncated]"
	}
	return res
}
