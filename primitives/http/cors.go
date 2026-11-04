package rawhttp

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CORSConfig defines a Cross-Origin Resource Sharing policy.
//
// Security Note: CORS controls which browser origins may read responses cross-origin;
// it is NOT a substitute for server-side authentication, authorization, or CSRF protection.
type CORSConfig struct {
	AllowedOrigins   []string
	AllowOriginFunc  func(origin string) bool
	AllowedMethods   []string
	AllowedHeaders   []string
	ExposedHeaders   []string
	AllowCredentials bool
	AllowNullOrigin  bool
	MaxAge           time.Duration
}

// CORSPolicy is a validated, compiled CORS policy.
type CORSPolicy struct {
	allowAllOrigins  bool
	allowedOrigins   map[string]bool
	allowOriginFunc  func(origin string) bool
	allowedMethods   map[string]bool
	methodsHeader    string
	allowedHeaders   map[string]bool
	allowAllHeaders  bool
	headersHeader    string
	exposedHeader    string
	allowCredentials bool
	allowNullOrigin  bool
	maxAgeHeader     string
}

// NewCORSPolicy validates CORSConfig and returns a compiled *CORSPolicy.
// Combining wildcard AllowedOrigins ("*") with AllowCredentials: true is rejected with ErrInvalidConfig.
func NewCORSPolicy(cfg CORSConfig) (*CORSPolicy, error) {
	if len(cfg.AllowedOrigins) == 0 && cfg.AllowOriginFunc == nil && !cfg.AllowNullOrigin {
		return nil, fmt.Errorf("%w: CORSConfig requires AllowedOrigins, AllowOriginFunc, or AllowNullOrigin", ErrInvalidConfig)
	}

	p := &CORSPolicy{
		allowedOrigins:   make(map[string]bool),
		allowOriginFunc:  cfg.AllowOriginFunc,
		allowedMethods:   make(map[string]bool),
		allowedHeaders:   make(map[string]bool),
		allowCredentials: cfg.AllowCredentials,
		allowNullOrigin:  cfg.AllowNullOrigin,
	}

	for _, raw := range cfg.AllowedOrigins {
		o := strings.TrimSpace(raw)
		if o == "" {
			continue
		}
		if o == "*" {
			if cfg.AllowCredentials {
				return nil, fmt.Errorf("%w: wildcard AllowedOrigins (\"*\") cannot be combined with AllowCredentials=true", ErrInvalidConfig)
			}
			p.allowAllOrigins = true
			continue
		}
		if strings.EqualFold(o, "null") {
			if cfg.AllowCredentials && !cfg.AllowNullOrigin {
				return nil, fmt.Errorf("%w: \"null\" origin requires explicit AllowNullOrigin=true", ErrInvalidConfig)
			}
			p.allowNullOrigin = true
			continue
		}
		norm, ok := normalizeAndValidateOrigin(o)
		if !ok {
			return nil, fmt.Errorf("%w: malformed AllowedOrigin %q (must be scheme://host[:port] with no path or query)", ErrInvalidConfig, raw)
		}
		p.allowedOrigins[norm] = true
	}

	methods := cfg.AllowedMethods
	if len(methods) == 0 {
		methods = []string{
			http.MethodGet,
			http.MethodHead,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
		}
	}
	var cleanMethods []string
	for _, m := range methods {
		up := strings.ToUpper(strings.TrimSpace(m))
		if up != "" && !p.allowedMethods[up] {
			p.allowedMethods[up] = true
			cleanMethods = append(cleanMethods, up)
		}
	}
	p.methodsHeader = strings.Join(cleanMethods, ", ")

	var cleanHeaders []string
	for _, h := range cfg.AllowedHeaders {
		trimmed := strings.TrimSpace(h)
		if trimmed == "" {
			continue
		}
		if trimmed == "*" {
			if cfg.AllowCredentials {
				return nil, fmt.Errorf("%w: wildcard AllowedHeaders (\"*\") cannot be combined with AllowCredentials=true", ErrInvalidConfig)
			}
			p.allowAllHeaders = true
			continue
		}
		lower := strings.ToLower(trimmed)
		if !p.allowedHeaders[lower] {
			p.allowedHeaders[lower] = true
			cleanHeaders = append(cleanHeaders, http.CanonicalHeaderKey(trimmed))
		}
	}
	// Always permit simple safelisted request headers.
	for _, simple := range []string{"accept", "accept-language", "content-language", "content-type"} {
		if !p.allowedHeaders[simple] {
			p.allowedHeaders[simple] = true
			cleanHeaders = append(cleanHeaders, http.CanonicalHeaderKey(simple))
		}
	}
	p.headersHeader = strings.Join(cleanHeaders, ", ")

	var cleanExposed []string
	for _, eh := range cfg.ExposedHeaders {
		if trimmed := strings.TrimSpace(eh); trimmed != "" {
			cleanExposed = append(cleanExposed, http.CanonicalHeaderKey(trimmed))
		}
	}
	p.exposedHeader = strings.Join(cleanExposed, ", ")

	if cfg.MaxAge > 0 {
		p.maxAgeHeader = strconv.Itoa(int(cfg.MaxAge.Seconds()))
	}

	return p, nil
}

// Middleware returns an http.Handler middleware that enforces the CORSPolicy across
// preflight requests, normal responses, error responses, and unmatched routes.
func (p *CORSPolicy) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawOrigin := strings.TrimSpace(r.Header.Get("Origin"))
			if rawOrigin == "" {
				// Not a cross-origin request; preserve Vary: Origin so shared caches do not
				// serve an un-CORS-decorated response to a later cross-origin client.
				AddVary(w.Header(), "Origin")
				next.ServeHTTP(w, r)
				return
			}

			if isCORSPreflight(r) {
				p.handlePreflight(w, r, rawOrigin)
				return
			}

			AddVary(w.Header(), "Origin")
			allowedOrigin, ok := p.matchOrigin(rawOrigin)
			if !ok {
				// Disallowed or malformed origin: do not set Access-Control-Allow-* headers.
				next.ServeHTTP(w, r)
				return
			}

			h := w.Header()
			h.Set("Access-Control-Allow-Origin", allowedOrigin)
			if p.allowCredentials {
				h.Set("Access-Control-Allow-Credentials", "true")
			}
			if p.exposedHeader != "" {
				h.Set("Access-Control-Expose-Headers", p.exposedHeader)
			}

			next.ServeHTTP(w, r)
		})
	}
}

func (p *CORSPolicy) handlePreflight(w http.ResponseWriter, r *http.Request, rawOrigin string) {
	AddVary(w.Header(), "Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers")

	allowedOrigin, ok := p.matchOrigin(rawOrigin)
	if !ok {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	reqMethod := strings.ToUpper(strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")))
	if reqMethod == "" || !p.allowedMethods[reqMethod] {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	rawReqHeaders := strings.Join(r.Header.Values("Access-Control-Request-Headers"), ",")
	if !p.validateRequestedHeaders(rawReqHeaders) {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	h := w.Header()
	h.Set("Access-Control-Allow-Origin", allowedOrigin)
	h.Set("Access-Control-Allow-Methods", p.methodsHeader)
	if p.allowAllHeaders && strings.TrimSpace(rawReqHeaders) != "" {
		h.Set("Access-Control-Allow-Headers", SanitizeHeaderValue(rawReqHeaders))
	} else if p.headersHeader != "" {
		h.Set("Access-Control-Allow-Headers", p.headersHeader)
	}
	if p.allowCredentials {
		h.Set("Access-Control-Allow-Credentials", "true")
	}
	if p.maxAgeHeader != "" {
		h.Set("Access-Control-Max-Age", p.maxAgeHeader)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *CORSPolicy) matchOrigin(rawOrigin string) (string, bool) {
	if rawOrigin == "null" {
		if p.allowNullOrigin {
			return "null", true
		}
		return "", false
	}
	norm, valid := normalizeAndValidateOrigin(rawOrigin)
	if !valid {
		return "", false
	}
	if p.allowAllOrigins && !p.allowCredentials {
		return "*", true
	}
	if p.allowedOrigins[norm] {
		return rawOrigin, true
	}
	if p.allowOriginFunc != nil && p.allowOriginFunc(norm) {
		return rawOrigin, true
	}
	return "", false
}

func (p *CORSPolicy) validateRequestedHeaders(rawReqHeaders string) bool {
	if strings.TrimSpace(rawReqHeaders) == "" {
		return true
	}
	if p.allowAllHeaders {
		return true
	}
	for _, part := range strings.Split(rawReqHeaders, ",") {
		hdr := strings.ToLower(strings.TrimSpace(part))
		if hdr == "" {
			continue
		}
		if !p.allowedHeaders[hdr] {
			return false
		}
	}
	return true
}

func isCORSPreflight(r *http.Request) bool {
	return r != nil &&
		r.Method == http.MethodOptions &&
		strings.TrimSpace(r.Header.Get("Origin")) != "" &&
		strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")) != ""
}

func normalizeAndValidateOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\r\n\x00 \t") {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if strings.HasSuffix(raw, "/") {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}
