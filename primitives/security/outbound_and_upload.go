package security

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var blockedReservedPrefixes = mustParsePrefixes([]string{
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.0.0.0/24",
	"192.0.2.0/24",
	"192.168.0.0/16",
	"198.18.0.0/15",
	"198.51.100.0/24",
	"203.0.113.0/24",
	"224.0.0.0/4",
	"240.0.0.0/4",
	"255.255.255.255/32",
	"::/128",
	"::1/128",
	"100::/64",
	"2001:2::/48",
	"2001:db8::/32",
	"fc00::/7",
	"fe80::/10",
	"ff00::/8",
})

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

func parseCIDROrIP(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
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

// SSRFSafeOptions configures outbound URL, DNS-rebinding, and socket-level SSRF protections.
type SSRFSafeOptions struct {
	AllowedSchemes       []string
	AllowedPorts         []int
	AllowAnyPort         bool
	AllowedHostSuffixes  []string
	AllowLoopback        bool
	AllowPrivateNetworks bool
	AllowedCIDRs         []string
	DeniedCIDRs          []string
	MaxRedirects         int
	Timeout              time.Duration
	Auditor              *SecurityAuditor
}

// SSRFSafePolicy evaluates outbound URLs and resolved IP addresses against SSRF rules.
type SSRFSafePolicy struct {
	allowedSchemes      map[string]struct{}
	allowedPorts        map[int]struct{}
	allowAnyPort        bool
	allowedHostSuffixes []string
	allowLoopback       bool
	allowPrivate        bool
	allowedPrefixes     []netip.Prefix
	deniedPrefixes      []netip.Prefix
	maxRedirects        int
	timeout             time.Duration
	auditor             *SecurityAuditor
}

// NewSSRFSafePolicy validates SSRFSafeOptions and compiles CIDR rules.
func NewSSRFSafePolicy(opts SSRFSafeOptions) (*SSRFSafePolicy, error) {
	schemes := opts.AllowedSchemes
	if len(schemes) == 0 {
		schemes = []string{"http", "https"}
	}
	schemeMap := make(map[string]struct{}, len(schemes))
	for _, s := range schemes {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "http" && s != "https" {
			return nil, fmt.Errorf("%w: unsupported outbound scheme %q", ErrInvalidConfiguration, s)
		}
		schemeMap[s] = struct{}{}
	}

	ports := opts.AllowedPorts
	if len(ports) == 0 && !opts.AllowAnyPort {
		ports = []int{80, 443}
	}
	portMap := make(map[int]struct{}, len(ports))
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return nil, fmt.Errorf("%w: invalid outbound port %d", ErrInvalidConfiguration, p)
		}
		portMap[p] = struct{}{}
	}

	var allowedPrefixes []netip.Prefix
	for _, cidr := range opts.AllowedCIDRs {
		p, err := parseCIDROrIP(cidr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid AllowedCIDR %q: %v", ErrInvalidConfiguration, cidr, err)
		}
		allowedPrefixes = append(allowedPrefixes, p)
	}

	var deniedPrefixes []netip.Prefix
	for _, cidr := range opts.DeniedCIDRs {
		p, err := parseCIDROrIP(cidr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid DeniedCIDR %q: %v", ErrInvalidConfiguration, cidr, err)
		}
		deniedPrefixes = append(deniedPrefixes, p)
	}

	var suffixes []string
	for _, h := range opts.AllowedHostSuffixes {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" {
			suffixes = append(suffixes, h)
		}
	}

	maxRedir := opts.MaxRedirects
	if maxRedir <= 0 {
		maxRedir = 5
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	return &SSRFSafePolicy{
		allowedSchemes:      schemeMap,
		allowedPorts:        portMap,
		allowAnyPort:        opts.AllowAnyPort,
		allowedHostSuffixes: suffixes,
		allowLoopback:       opts.AllowLoopback,
		allowPrivate:        opts.AllowPrivateNetworks,
		allowedPrefixes:     allowedPrefixes,
		deniedPrefixes:      deniedPrefixes,
		maxRedirects:        maxRedir,
		timeout:             timeout,
		auditor:             opts.Auditor,
	}, nil
}

// ValidateIP checks whether a resolved IP address is permitted for outbound connections.
// It unmaps IPv4-mapped IPv6 addresses (e.g., ::ffff:127.0.0.1 -> 127.0.0.1) so attackers
// cannot bypass IPv4 loopback/private filters using IPv6 notation.
func (p *SSRFSafePolicy) ValidateIP(ip net.IP) error {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return fmt.Errorf("%w: invalid IP address", ErrSSRFBlocked)
	}
	addr = addr.Unmap()

	for _, denied := range p.deniedPrefixes {
		if denied.Contains(addr) {
			return fmt.Errorf("%w: IP %s matches explicit denied CIDR %s", ErrSSRFBlocked, addr, denied)
		}
	}

	for _, allowed := range p.allowedPrefixes {
		if allowed.Contains(addr) {
			return nil
		}
	}

	if addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return fmt.Errorf("%w: IP %s is in non-routable or link-local metadata range", ErrSSRFBlocked, addr)
	}

	if addr.IsLoopback() {
		if !p.allowLoopback {
			return fmt.Errorf("%w: loopback IP %s is blocked", ErrSSRFBlocked, addr)
		}
		return nil
	}

	if addr.IsPrivate() {
		if !p.allowPrivate {
			return fmt.Errorf("%w: private network IP %s is blocked", ErrSSRFBlocked, addr)
		}
		return nil
	}

	for _, reserved := range blockedReservedPrefixes {
		if reserved.Contains(addr) {
			return fmt.Errorf("%w: reserved IP %s (%s) is blocked", ErrSSRFBlocked, addr, reserved)
		}
	}

	return nil
}

// ValidateURL verifies scheme, credentials, host allowlist, port allowlist, and literal IP safety.
func (p *SSRFSafePolicy) ValidateURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrSSRFBlocked)
	}
	scheme := strings.ToLower(u.Scheme)
	if _, ok := p.allowedSchemes[scheme]; !ok {
		return nil, fmt.Errorf("%w: disallowed scheme %q", ErrSSRFBlocked, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo credentials in outbound URL are forbidden", ErrSSRFBlocked)
	}

	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return nil, fmt.Errorf("%w: missing hostname", ErrSSRFBlocked)
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		if !p.allowLoopback {
			return nil, fmt.Errorf("%w: localhost target %q is blocked", ErrSSRFBlocked, host)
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

	port := 80
	if scheme == "https" {
		port = 443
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

	if ip := net.ParseIP(host); ip != nil {
		if err := p.ValidateIP(ip); err != nil {
			return nil, err
		}
	}

	return u, nil
}

// NewSSRFSafeDialer returns a net.Dialer whose Control callback validates the resolved socket IP
// immediately prior to connection establishment, preventing DNS rebinding (TOCTOU) attacks.
func NewSSRFSafeDialer(policy *SSRFSafePolicy) *net.Dialer {
	return &net.Dialer{
		Timeout:   policy.timeout,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("%w: invalid dial address %q", ErrSSRFBlocked, address)
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return fmt.Errorf("%w: non-IP dial address %q", ErrSSRFBlocked, address)
			}
			if err := policy.ValidateIP(ip); err != nil {
				if policy.auditor != nil {
					policy.auditor.Record(SecurityEvent{
						Category: EventSSRFBlocked,
						Control:  "ssrf_safe_dialer",
						Outcome:  OutcomeDeny,
						Mode:     ModeEnforce,
						Reason:   err.Error(),
						ClientIP: ip.String(),
					})
				}
				return err
			}
			return nil
		},
	}
}

type ssrfRoundTripper struct {
	policy *SSRFSafePolicy
	base   http.RoundTripper
}

func (rt *ssrfRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, ErrSSRFBlocked
	}
	if _, err := rt.policy.ValidateURL(req.URL.String()); err != nil {
		if rt.policy.auditor != nil {
			rt.policy.auditor.Record(SecurityEvent{
				Category:      EventSSRFBlocked,
				Control:       "ssrf_safe_client",
				Outcome:       OutcomeDeny,
				Mode:          ModeEnforce,
				Reason:        err.Error(),
				Method:        req.Method,
				Path:          req.URL.Redacted(),
				TenantID:      TenantIDFromContext(req.Context()),
				CorrelationID: CorrelationIDFromContext(req.Context()),
			})
		}
		return nil, err
	}
	return rt.base.RoundTrip(req)
}

// NewSSRFSafeHTTPClient builds an *http.Client that validates every outbound request URL,
// every redirect hop, and every resolved IP address at the socket connect boundary.
func NewSSRFSafeHTTPClient(opts SSRFSafeOptions) (*http.Client, error) {
	policy, err := NewSSRFSafePolicy(opts)
	if err != nil {
		return nil, err
	}
	dialer := NewSSRFSafeDialer(policy)
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid address %q", ErrSSRFBlocked, addr)
			}
			port, err := strconv.Atoi(portStr)
			if err != nil || (!policy.allowAnyPort && ! hasPort(policy.allowedPorts, port)) {
				return nil, fmt.Errorf("%w: port %q is not permitted", ErrSSRFBlocked, portStr)
			}
			if len(policy.allowedHostSuffixes) > 0 {
				u := &url.URL{Scheme: "https", Host: net.JoinHostPort(host, portStr)}
				if _, err := policy.ValidateURL(u.String()); err != nil {
					return nil, err
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	client := &http.Client{
		Transport: &ssrfRoundTripper{
			policy: policy,
			base:   transport,
		},
		Timeout: policy.timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= policy.maxRedirects {
				return fmt.Errorf("%w: exceeded max redirects (%d)", ErrSSRFBlocked, policy.maxRedirects)
			}
			if _, err := policy.ValidateURL(req.URL.String()); err != nil {
				if policy.auditor != nil {
					policy.auditor.Record(SecurityEvent{
						Category:      EventSSRFBlocked,
						Control:       "ssrf_redirect_guard",
						Outcome:       OutcomeDeny,
						Mode:          ModeEnforce,
						Reason:        err.Error(),
						Method:        req.Method,
						Path:          req.URL.Redacted(),
						TenantID:      TenantIDFromContext(req.Context()),
						CorrelationID: CorrelationIDFromContext(req.Context()),
					})
				}
				return err
			}
			return nil
		},
	}
	return client, nil
}

func hasPort(m map[int]struct{}, port int) bool {
	_, ok := m[port]
	return ok
}

// ValidateSafeRelativePath ensures p is a clean, strictly relative path free of
// directory traversal (".."), leading slashes, backslashes, Windows drive letters,
// null bytes, control characters, and URL-encoded traversal sequences.
func ValidateSafeRelativePath(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("%w: empty path", ErrUnsafePath)
	}
	for i := 0; i < len(p); i++ {
		ch := p[i]
		if ch < 0x20 || ch == 0x7f || ch == '\\' {
			return "", fmt.Errorf("%w: illegal character or backslash in path", ErrUnsafePath)
		}
	}
	lower := strings.ToLower(p)
	if strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(lower, "%00") {
		return "", fmt.Errorf("%w: encoded traversal sequence in path", ErrUnsafePath)
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") {
		return "", fmt.Errorf("%w: path must be relative", ErrUnsafePath)
	}
	if len(p) >= 2 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' {
		return "", fmt.Errorf("%w: volume or drive prefix forbidden", ErrUnsafePath)
	}

	rawSegments := strings.Split(p, "/")
	for _, seg := range rawSegments {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return "", fmt.Errorf("%w: dot, hidden, or empty path segment forbidden", ErrUnsafePath)
		}
	}

	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: path escapes root", ErrUnsafePath)
	}
	return cleaned, nil
}

// SanitizeUploadFilename strips directory components and unsafe characters from an untrusted
// upload filename, forbidding hidden dotfiles, empty names, and overly long filenames.
func SanitizeUploadFilename(filename string) (string, error) {
	if filename == "" {
		return "", fmt.Errorf("%w: empty filename", ErrUploadPolicyDenied)
	}
	for i := 0; i < len(filename); i++ {
		if filename[i] < 0x20 || filename[i] == 0x7f {
			return "", fmt.Errorf("%w: control character in filename", ErrUploadPolicyDenied)
		}
	}
	// Reject explicit traversal or directory separators in raw upload filename if caller expects clean basename,
	// or extract the final base component safely.
	normalized := strings.ReplaceAll(filename, "\\", "/")
	base := path.Base(normalized)
	if base == "" || base == "." || base == ".." || base == "/" {
		return "", fmt.Errorf("%w: invalid base filename", ErrUploadPolicyDenied)
	}

	var b strings.Builder
	b.Grow(len(base))
	for i := 0; i < len(base); i++ {
		ch := base[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-' || ch == '_' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	safe := strings.TrimLeft(b.String(), ".")
	if safe == "" || len(safe) > 255 {
		return "", fmt.Errorf("%w: sanitized filename is empty or exceeds 255 bytes", ErrUploadPolicyDenied)
	}
	return safe, nil
}

// UploadPolicyOptions configures file upload extension, magic-byte MIME detection, and size checks.
type UploadPolicyOptions struct {
	AllowedExtensions    []string
	AllowedMIMETypes     []string
	RequireDeclaredMatch bool
	RejectEmpty          bool
	MaxBytes             int64
}

var defaultDangerousUploadMIMEs = []string{
	"text/html",
	"application/xhtml+xml",
	"image/svg+xml",
	"text/javascript",
	"application/javascript",
	"application/x-msdownload",
	"application/x-executable",
}

// VerifyUploadContent validates an uploaded file's name, extension, size, declared Content-Type,
// and magic-byte sniffed MIME type against UploadPolicyOptions.
func VerifyUploadContent(filename string, declaredContentType string, sample []byte, opts UploadPolicyOptions) (detectedMIME string, safeFilename string, err error) {
	safeFilename, err = SanitizeUploadFilename(filename)
	if err != nil {
		return "", "", err
	}
	if opts.RejectEmpty && len(sample) == 0 {
		return "", "", fmt.Errorf("%w: empty upload payload is forbidden", ErrUploadPolicyDenied)
	}
	if opts.MaxBytes > 0 && int64(len(sample)) > opts.MaxBytes {
		return "", "", fmt.Errorf("%w: upload exceeds max size of %d bytes", ErrUploadPolicyDenied, opts.MaxBytes)
	}

	ext := strings.ToLower(path.Ext(safeFilename))
	if len(opts.AllowedExtensions) > 0 {
		extAllowed := false
		for _, a := range opts.AllowedExtensions {
			a = strings.ToLower(strings.TrimSpace(a))
			if !strings.HasPrefix(a, ".") {
				a = "." + a
			}
			if ext == a {
				extAllowed = true
				break
			}
		}
		if !extAllowed {
			return "", "", fmt.Errorf("%w: file extension %q is not allowed", ErrUploadPolicyDenied, ext)
		}
	}

	sniffed := http.DetectContentType(sample)
	mediaType, _, parseErr := mime.ParseMediaType(sniffed)
	if parseErr != nil || mediaType == "" {
		mediaType = strings.TrimSpace(strings.Split(sniffed, ";")[0])
	}
	detectedMIME = strings.ToLower(mediaType)

	allowedMIMEMap := make(map[string]struct{}, len(opts.AllowedMIMETypes))
	for _, m := range opts.AllowedMIMETypes {
		mt, _, err := mime.ParseMediaType(m)
		if err != nil || mt == "" {
			mt = strings.ToLower(strings.TrimSpace(m))
		}
		allowedMIMEMap[strings.ToLower(mt)] = struct{}{}
	}

	if len(allowedMIMEMap) > 0 {
		if _, ok := allowedMIMEMap[detectedMIME]; !ok {
			return detectedMIME, safeFilename, fmt.Errorf("%w: detected content type %q is not in AllowedMIMETypes", ErrUploadPolicyDenied, detectedMIME)
		}
	} else {
		// Even when AllowedMIMETypes is not explicitly specified, block active XSS/executable content by default.
		if slices.Contains(defaultDangerousUploadMIMEs, detectedMIME) {
			return detectedMIME, safeFilename, fmt.Errorf("%w: dangerous active content type %q blocked by default", ErrUploadPolicyDenied, detectedMIME)
		}
	}

	if opts.RequireDeclaredMatch && strings.TrimSpace(declaredContentType) != "" {
		declMedia, _, err := mime.ParseMediaType(declaredContentType)
		if err != nil || declMedia == "" {
			return detectedMIME, safeFilename, fmt.Errorf("%w: malformed declared Content-Type %q", ErrUploadPolicyDenied, declaredContentType)
		}
		if !strings.EqualFold(declMedia, detectedMIME) {
			return detectedMIME, safeFilename, fmt.Errorf("%w: declared Content-Type %q does not match magic-byte detected %q", ErrUploadPolicyDenied, declMedia, detectedMIME)
		}
	}

	if errors.Is(err, ErrUploadPolicyDenied) {
		return detectedMIME, safeFilename, err
	}
	return detectedMIME, safeFilename, nil
}
