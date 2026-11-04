package security

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// CORSOptions configures Cross-Origin Resource Sharing (CORS) enforcement.
type CORSOptions struct {
	AllowedOrigins   []string
	AllowedMethods   []string
	AllowedHeaders   []string
	ExposedHeaders   []string
	AllowCredentials bool
	MaxAgeSeconds    int
	Auditor          *SecurityAuditor
}

// CORSPolicy enforces browser CORS preflight and simple/credentialed request policies.
type CORSPolicy struct {
	allowAllOrigins  bool
	exactOrigins     map[string]bool
	wildcardSuffixes []string // e.g. "https://|.example.com"
	methodsHeader    string
	allowedMethods   map[string]bool
	headersHeader    string
	allowedHeaders   map[string]bool
	exposedHeader    string
	allowCredentials bool
	maxAgeHeader     string
	auditor          *SecurityAuditor
}

// NewCORSPolicy validates opts and constructs a CORSPolicy.
// It rejects insecure combinations such as AllowCredentials=true with wildcard AllowedOrigins=["*"].
func NewCORSPolicy(opts CORSOptions) (*CORSPolicy, error) {
	if len(opts.AllowedOrigins) == 0 {
		return nil, errors.New("security: CORSOptions.AllowedOrigins cannot be empty")
	}
	p := &CORSPolicy{
		exactOrigins:     make(map[string]bool),
		allowedMethods:   make(map[string]bool),
		allowedHeaders:   make(map[string]bool),
		allowCredentials: opts.AllowCredentials,
		auditor:          opts.Auditor,
	}

	for _, rawOrig := range opts.AllowedOrigins {
		o := strings.ToLower(strings.TrimSpace(rawOrig))
		if o == "" {
			continue
		}
		if o == "*" {
			if opts.AllowCredentials {
				return nil, errors.New("security: CORS AllowCredentials=true cannot be combined with wildcard AllowedOrigins=[\"*\"]")
			}
			p.allowAllOrigins = true
			continue
		}
		if strings.Contains(o, "*.") {
			if opts.AllowCredentials && strings.HasSuffix(o, ":*") {
				return nil, errors.New("security: wildcard port with AllowCredentials is not permitted")
			}
			idx := strings.Index(o, "*.")
			schemePrefix := o[:idx]
			domainSuffix := o[idx+1:] // ".example.com"
			if (schemePrefix != "https://" && schemePrefix != "http://") || len(domainSuffix) < 4 {
				return nil, fmt.Errorf("security: invalid wildcard origin pattern %q", rawOrig)
			}
			p.wildcardSuffixes = append(p.wildcardSuffixes, schemePrefix+"|"+domainSuffix)
			continue
		}
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
			return nil, fmt.Errorf("security: invalid CORS origin %q", rawOrig)
		}
		p.exactOrigins[o] = true
	}

	methods := opts.AllowedMethods
	if len(methods) == 0 {
		methods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	}
	normMethods := make([]string, 0, len(methods))
	for _, m := range methods {
		up := strings.ToUpper(strings.TrimSpace(m))
		if up != "" {
			p.allowedMethods[up] = true
			normMethods = append(normMethods, up)
		}
	}
	p.methodsHeader = strings.Join(normMethods, ", ")

	normHeaders := make([]string, 0, len(opts.AllowedHeaders))
	for _, h := range opts.AllowedHeaders {
		clean := strings.TrimSpace(h)
		if clean != "" {
			p.allowedHeaders[strings.ToLower(clean)] = true
			normHeaders = append(normHeaders, clean)
		}
	}
	p.headersHeader = strings.Join(normHeaders, ", ")

	if len(opts.ExposedHeaders) > 0 {
		p.exposedHeader = strings.Join(opts.ExposedHeaders, ", ")
	}
	if opts.MaxAgeSeconds > 0 {
		p.maxAgeHeader = strconv.Itoa(opts.MaxAgeSeconds)
	}
	return p, nil
}

// IsOriginAllowed reports whether origin matches the configured CORS policy.
func (p *CORSPolicy) IsOriginAllowed(origin string) bool {
	clean := strings.ToLower(strings.TrimSpace(origin))
	if clean == "" || clean == "null" {
		return false
	}
	if p.allowAllOrigins {
		return true
	}
	if p.exactOrigins[clean] {
		return true
	}
	for _, pat := range p.wildcardSuffixes {
		sep := strings.IndexByte(pat, '|')
		scheme := pat[:sep]
		suffix := pat[sep+1:]
		if strings.HasPrefix(clean, scheme) && strings.HasSuffix(clean, suffix) {
			rest := clean[len(scheme) : len(clean)-len(suffix)]
			if rest != "" && !strings.ContainsAny(rest, "/:@?") {
				return true
			}
		}
	}
	return false
}

// Middleware returns an http.Handler middleware enforcing the CORSPolicy.
func (p *CORSPolicy) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addVaryHeader(w.Header(), "Origin")
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}

		isPreflight := r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
		if isPreflight {
			addVaryHeader(w.Header(), "Access-Control-Request-Method")
			addVaryHeader(w.Header(), "Access-Control-Request-Headers")
		}

		if !p.IsOriginAllowed(origin) {
			if p.auditor != nil {
				p.auditor.corsRejected.Add(1)
				p.auditor.Record(SecurityEvent{
					Control: "cors",
					Outcome: OutcomeDeny,
					Reason:  "disallowed origin: " + origin,
					Method:  r.Method,
					Path:    r.URL.Path,
				})
			}
			if isPreflight {
				http.Error(w, "Forbidden: origin not allowed by CORS policy", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		if isPreflight {
			reqMethod := strings.ToUpper(strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")))
			if !p.allowedMethods[reqMethod] {
				if p.auditor != nil {
					p.auditor.corsRejected.Add(1)
				}
				http.Error(w, "Forbidden: method not allowed by CORS policy", http.StatusForbidden)
				return
			}
			if reqHdrs := strings.TrimSpace(r.Header.Get("Access-Control-Request-Headers")); reqHdrs != "" && len(p.allowedHeaders) > 0 {
				for _, part := range strings.Split(reqHdrs, ",") {
					hName := strings.ToLower(strings.TrimSpace(part))
					if hName != "" && !p.allowedHeaders[hName] {
						if p.auditor != nil {
							p.auditor.corsRejected.Add(1)
						}
						http.Error(w, "Forbidden: header not allowed by CORS policy", http.StatusForbidden)
						return
					}
				}
			}

			if p.allowAllOrigins && !p.allowCredentials {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			}
			if p.allowCredentials {
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}
			w.Header().Set("Access-Control-Allow-Methods", p.methodsHeader)
			if p.headersHeader != "" {
				w.Header().Set("Access-Control-Allow-Headers", p.headersHeader)
			}
			if p.maxAgeHeader != "" {
				w.Header().Set("Access-Control-Max-Age", p.maxAgeHeader)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if p.allowAllOrigins && !p.allowCredentials {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		} else {
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
		if p.allowCredentials {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		if p.exposedHeader != "" {
			w.Header().Set("Access-Control-Expose-Headers", p.exposedHeader)
		}
		next.ServeHTTP(w, r)
	})
}

func addVaryHeader(h http.Header, token string) {
	existing := h.Values("Vary")
	for _, v := range existing {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}

// TrustedProxyExtractor safely extracts the real client IP address and HTTPS status
// by trusting X-Forwarded-For / X-Forwarded-Proto ONLY when r.RemoteAddr belongs to
// an explicitly configured trusted proxy IP or CIDR range.
type TrustedProxyExtractor struct {
	nets []*net.IPNet
	ips  []net.IP
}

// NewTrustedProxyExtractor parses CIDR blocks and IP literals (e.g. "127.0.0.1", "10.0.0.0/8", "::1/128").
func NewTrustedProxyExtractor(cidrsOrIPs ...string) (*TrustedProxyExtractor, error) {
	tpe := &TrustedProxyExtractor{}
	for _, raw := range cidrsOrIPs {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			_, ipNet, err := net.ParseCIDR(s)
			if err != nil {
				return nil, fmt.Errorf("security: invalid trusted proxy CIDR %q: %w", s, err)
			}
			tpe.nets = append(tpe.nets, ipNet)
		} else {
			ip := net.ParseIP(s)
			if ip == nil {
				return nil, fmt.Errorf("security: invalid trusted proxy IP %q", s)
			}
			tpe.ips = append(tpe.ips, ip)
		}
	}
	return tpe, nil
}

// IsTrustedProxy reports whether ip belongs to the configured trusted proxy list.
func (tpe *TrustedProxyExtractor) IsTrustedProxy(ip net.IP) bool {
	if tpe == nil || ip == nil {
		return false
	}
	for _, allowedIP := range tpe.ips {
		if allowedIP.Equal(ip) {
			return true
		}
	}
	for _, n := range tpe.nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ExtractClientIP returns the trustworthy client IP string for r.
// If r.RemoteAddr is not a trusted proxy, X-Forwarded-For and X-Real-IP are ignored completely.
// If r.RemoteAddr is a trusted proxy, X-Forwarded-For is walked right-to-left until the first
// untrusted hop IP is reached.
func (tpe *TrustedProxyExtractor) ExtractClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	remoteHost := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		remoteHost = h
	}
	remoteIP := net.ParseIP(strings.TrimSpace(remoteHost))
	if remoteIP == nil {
		return remoteHost
	}
	if !tpe.IsTrustedProxy(remoteIP) {
		return remoteIP.String()
	}

	if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
		combined := strings.Join(xff, ",")
		parts := strings.Split(combined, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			cand := net.ParseIP(strings.TrimSpace(parts[i]))
			if cand == nil {
				continue
			}
			if !tpe.IsTrustedProxy(cand) {
				return cand.String()
			}
		}
	}
	if xrip := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); xrip != nil {
		return xrip.String()
	}
	return remoteIP.String()
}

// IsSecureRequest reports whether r arrived over TLS directly or via a trusted HTTPS reverse proxy.
func (tpe *TrustedProxyExtractor) IsSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	remoteHost := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		remoteHost = h
	}
	remoteIP := net.ParseIP(strings.TrimSpace(remoteHost))
	if remoteIP != nil && tpe.IsTrustedProxy(remoteIP) {
		proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
		return proto == "https"
	}
	return false
}

// HostValidationMiddleware validates r.Host against allowedHosts (supporting exact hosts like
// "example.com", "example.com:8443", or subdomain wildcards like "*.example.com").
func HostValidationMiddleware(allowedHosts []string, auditor *SecurityAuditor) func(http.Handler) http.Handler {
	exact := make(map[string]bool, len(allowedHosts))
	var suffixes []string
	for _, h := range allowedHosts {
		clean := strings.ToLower(strings.TrimSpace(h))
		if clean == "" {
			continue
		}
		if strings.HasPrefix(clean, "*.") {
			suffixes = append(suffixes, clean[1:]) // ".example.com"
		} else {
			exact[clean] = true
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawHost := strings.ToLower(strings.TrimSpace(r.Host))
			if rawHost == "" || strings.ContainsAny(rawHost, "/\\@ \t\r\n") {
				if auditor != nil {
					auditor.hostRejected.Add(1)
				}
				http.Error(w, "Bad Request: invalid Host header", http.StatusBadRequest)
				return
			}
			hostOnly := rawHost
			if h, _, err := net.SplitHostPort(rawHost); err == nil {
				hostOnly = h
			}

			allowed := exact[rawHost] || exact[hostOnly]
			if !allowed {
				for _, suf := range suffixes {
					if strings.HasSuffix(hostOnly, suf) && len(hostOnly) > len(suf) {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				if auditor != nil {
					auditor.hostRejected.Add(1)
					auditor.Record(SecurityEvent{
						Control: "host_validation",
						Outcome: OutcomeDeny,
						Reason:  "disallowed host: " + rawHost,
						Method:  r.Method,
						Path:    r.URL.Path,
					})
				}
				http.Error(w, "Bad Request: disallowed Host header", http.StatusBadRequest)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ValidateAndHardenCookie enforces RFC 6265bis cookie security invariants, including
// __Host- and __Secure- prefix rules.
func ValidateAndHardenCookie(ck *http.Cookie, requireSecure bool) error {
	if ck == nil || strings.TrimSpace(ck.Name) == "" {
		return errors.New("security: cookie name cannot be empty")
	}
	if strings.HasPrefix(ck.Name, "__Host-") {
		ck.Secure = true
		ck.Path = "/"
		if ck.Domain != "" {
			return errors.New("security: __Host- cookie must not set Domain attribute")
		}
	} else if strings.HasPrefix(ck.Name, "__Secure-") {
		ck.Secure = true
	} else if requireSecure {
		ck.Secure = true
	}
	if ck.SameSite == http.SameSiteNoneMode && !ck.Secure {
		return errors.New("security: SameSite=None cookie requires Secure=true")
	}
	if ck.SameSite == 0 {
		ck.SameSite = http.SameSiteLaxMode
	}
	return nil
}

// ValidateRedirectTarget verifies that targetURL is either a safe local path (starting with single '/'
// and not '//' or '/\') or an explicitly allowlisted external https:// host.
func ValidateRedirectTarget(targetURL string, allowedExternalHosts ...string) (string, error) {
	trimmed := strings.TrimSpace(targetURL)
	if trimmed == "" {
		return "/", nil
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f || trimmed[i] == '\\' {
			return "", ErrUnsafeRedirect
		}
	}
	if strings.HasPrefix(trimmed, "/") {
		if strings.HasPrefix(trimmed, "//") {
			return "", ErrUnsafeRedirect
		}
		u, err := url.Parse(trimmed)
		if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
			return "", ErrUnsafeRedirect
		}
		return trimmed, nil
	}

	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", ErrUnsafeRedirect
	}
	hostLower := strings.ToLower(u.Hostname())
	for _, allowed := range allowedExternalHosts {
		if strings.ToLower(strings.TrimSpace(allowed)) == hostLower {
			return trimmed, nil
		}
	}
	return "", ErrUnsafeRedirect
}

// SafeRedirect validates targetURL via ValidateRedirectTarget and issues an HTTP redirect,
// or falls back to fallbackPath if targetURL is unsafe.
func SafeRedirect(w http.ResponseWriter, r *http.Request, targetURL, fallbackPath string, status int, allowedExternalHosts ...string) {
	safeTarget, err := ValidateRedirectTarget(targetURL, allowedExternalHosts...)
	if err != nil {
		if fallbackPath == "" {
			fallbackPath = "/"
		}
		safeTarget = fallbackPath
	}
	if status < 300 || status > 308 {
		status = http.StatusSeeOther
	}
	http.Redirect(w, r, safeTarget, status)
}

// VerifyWebSocketOrigin validates browser Origin and Sec-Fetch-Site headers during a WebSocket handshake
// to prevent Cross-Site WebSocket Hijacking (CSWSH).
func VerifyWebSocketOrigin(r *http.Request, trustedOrigins []string, allowMissingOriginForNonBrowser bool) error {
	if r == nil {
		return ErrDisallowedOrigin
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs == "cross-site" && len(trustedOrigins) == 0 {
			return ErrDisallowedOrigin
		}
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		if allowMissingOriginForNonBrowser {
			return nil
		}
		return ErrDisallowedOrigin
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ErrDisallowedOrigin
	}
	if len(trustedOrigins) > 0 {
		for _, allowed := range trustedOrigins {
			if strings.EqualFold(strings.TrimSpace(allowed), origin) {
				return nil
			}
		}
		return ErrDisallowedOrigin
	}
	// Default: require same-origin (Origin host must match r.Host)
	if !strings.EqualFold(u.Host, r.Host) {
		return ErrDisallowedOrigin
	}
	return nil
}
