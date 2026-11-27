package router

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Default complexity and request safety bounds.
const (
	DefaultMaxPatternBytes     = 512
	DefaultMaxPatternSegments  = 32
	DefaultMaxParamsPerRoute   = 16
	DefaultMaxRequestPathBytes = 8192
)

// TrustedHostPolicy controls whether and how proxy host headers (RFC 7239 Forwarded
// and X-Forwarded-Host) may override http.Request.Host during host-aware routing.
//
// By default (zero value), Forwarded and X-Forwarded-Host are completely ignored so
// untrusted clients cannot spoof virtual hosts or tenant subdomains.
type TrustedHostPolicy struct {
	// TrustedProxies lists CIDR prefixes (e.g. 10.0.0.0/8, 127.0.0.1/32, ::1/128)
	// whose RemoteAddr is permitted to supply Forwarded or X-Forwarded-Host headers.
	TrustedProxies []netip.Prefix

	// TrustFunc optionally resolves a trusted host directly from r. When non-nil,
	// if TrustFunc returns ok == true, that host is normalized and used; otherwise
	// Router falls back to r.Host.
	TrustFunc func(r *http.Request) (host string, ok bool)
}

func (p TrustedHostPolicy) isZero() bool {
	return len(p.TrustedProxies) == 0 && p.TrustFunc == nil
}

func resolveEffectiveHost(r *http.Request, policy TrustedHostPolicy) string {
	if r == nil {
		return ""
	}
	if !policy.isZero() {
		if policy.TrustFunc != nil {
			if h, ok := policy.TrustFunc(r); ok {
				return normalizeRequestHost(h)
			}
			return normalizeRequestHost(r.Host)
		}
		if len(policy.TrustedProxies) > 0 && peerInPrefixes(r.RemoteAddr, policy.TrustedProxies) {
			if fwd := extractForwardedHost(r.Header); fwd != "" {
				if norm := normalizeRequestHost(fwd); norm != "" {
					return norm
				}
			}
		}
	}
	return normalizeRequestHost(r.Host)
}

func peerInPrefixes(remoteAddr string, prefixes []netip.Prefix) bool {
	if remoteAddr == "" {
		return false
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	} else {
		host = strings.Trim(host, "[]")
	}
	if zoneIdx := strings.IndexByte(host, '%'); zoneIdx >= 0 {
		host = host[:zoneIdx]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, pfx := range prefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func extractForwardedHost(h http.Header) string {
	if h == nil {
		return ""
	}
	// 1. RFC 7239 Forwarded: host=...
	for _, line := range h.Values("Forwarded") {
		for _, element := range strings.Split(line, ",") {
			for _, param := range strings.Split(element, ";") {
				param = strings.TrimSpace(param)
				if len(param) > 5 && strings.EqualFold(param[:5], "host=") {
					val := strings.TrimSpace(param[5:])
					if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
						val = val[1 : len(val)-1]
					}
					if val != "" {
						return val
					}
				}
			}
		}
	}
	// 2. De-facto X-Forwarded-Host (first hop).
	if xfh := h.Get("X-Forwarded-Host"); xfh != "" {
		if comma := strings.IndexByte(xfh, ','); comma >= 0 {
			xfh = xfh[:comma]
		}
		return strings.TrimSpace(xfh)
	}
	return ""
}

// normalizeRequestHost normalizes an HTTP Host value into canonical lowercase host form:
// - strips :port when present,
// - unwraps bracketed IPv6 literals ([::1]:8080 and [::1] -> "::1"),
// - strips a single trailing FQDN dot ("api.example.com." -> "api.example.com"),
// - rejects control characters, slashes, whitespace, and userinfo ('@').
// Allocation-free when raw is already clean lowercase ASCII (with or without :port).
func normalizeRequestHost(raw string) string {
	if raw == "" {
		return ""
	}
	// Fast trim of outer spaces if any.
	start, end := 0, len(raw)
	for start < end && (raw[start] == ' ' || raw[start] == '\t') {
		start++
	}
	for end > start && (raw[end-1] == ' ' || raw[end-1] == '\t') {
		end--
	}
	s := raw[start:end]
	if s == "" {
		return ""
	}

	// Reject forbidden host characters up front.
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7F && !utf8.ValidString(s) || c == '/' || c == '\\' || c == '?' || c == '#' || c == '@' {
			if c <= 0x20 || c == 0x7F || c == '/' || c == '\\' || c == '?' || c == '#' || c == '@' {
				return ""
			}
		}
	}

	host := s
	if s[0] == '[' {
		closeIdx := strings.IndexByte(s, ']')
		if closeIdx < 2 {
			return ""
		}
		if closeIdx+1 < len(s) {
			if s[closeIdx+1] != ':' || !isDigitsASCII(s[closeIdx+2:]) {
				return ""
			}
		}
		host = s[1:closeIdx]
	} else if firstColon := strings.IndexByte(s, ':'); firstColon >= 0 {
		if strings.IndexByte(s[firstColon+1:], ':') < 0 {
			// Single colon: host:port
			port := s[firstColon+1:]
			if port != "" && !isDigitsASCII(port) {
				return ""
			}
			host = s[:firstColon]
		}
		// Multiple colons without brackets: bare IPv6 literal; leave as-is.
	}

	if host == "" {
		return ""
	}
	// Strip single trailing FQDN dot (RFC 3986 / DNS root dot), rejecting "..".
	if host[len(host)-1] == '.' {
		if len(host) == 1 || host[len(host)-2] == '.' {
			return ""
		}
		host = host[:len(host)-1]
	}

	hasUpper := false
	for i := 0; i < len(host); i++ {
		if host[i] >= 'A' && host[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return host
	}
	buf := make([]byte, len(host))
	for i := 0; i < len(host); i++ {
		c := host[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	return string(buf)
}

// isValidHTTPMethod reports whether m is a valid RFC 9110 HTTP method token (1*tchar).
func isValidHTTPMethod(m string) bool {
	if len(m) == 0 || len(m) > 32 || m == "*" {
		return false
	}
	for i := 0; i < len(m); i++ {
		if !isTChar(m[i]) {
			return false
		}
	}
	return true
}

func isTChar(c byte) bool {
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

type targetStatus uint8

const (
	targetOK targetStatus = iota
	targetAsterisk
	targetBadRequest
	targetTooLong
	targetDotSegment
)

type inspectedTarget struct {
	status             targetStatus
	lookupSource       string
	normPath           string
	hasTrailing        bool
	useRawEscaped      bool
	hasRepeatedSlashes bool
}

func inspectIncomingTarget(
	r *http.Request,
	maxPathBytes int,
	rejectEncSlash bool,
	rejectEncBackslash bool,
	requireUTF8 bool,
) inspectedTarget {
	if r == nil || r.URL == nil {
		return inspectedTarget{status: targetBadRequest}
	}

	if r.Method == http.MethodOptions && (r.RequestURI == "*" || r.URL.Path == "*" || (r.URL.Path == "" && r.URL.Opaque == "*")) {
		return inspectedTarget{status: targetAsterisk}
	}

	rawPath := r.URL.Path
	if rawPath == "" {
		rawPath = "/"
	}
	if maxPathBytes > 0 && (len(rawPath) > maxPathBytes || len(r.URL.RawPath) > maxPathBytes) {
		return inspectedTarget{status: targetTooLong}
	}

	// Reject control characters and NUL bytes in parsed Path (and backslashes when RejectEncodedBackslashes is enabled).
	for i := 0; i < len(rawPath); i++ {
		c := rawPath[i]
		if c <= 0x1F || c == 0x7F {
			return inspectedTarget{status: targetBadRequest}
		}
		if rejectEncBackslash && c == '\\' {
			return inspectedTarget{status: targetBadRequest}
		}
	}
	if requireUTF8 && !utf8.ValidString(rawPath) {
		return inspectedTarget{status: targetBadRequest}
	}

	// Validate RequestURI path escapes when caller populated RequestURI directly.
	if r.RequestURI != "" && r.RequestURI[0] == '/' {
		reqURIPath := r.RequestURI
		if q := strings.IndexByte(reqURIPath, '?'); q >= 0 {
			reqURIPath = reqURIPath[:q]
		}
		if maxPathBytes > 0 && len(reqURIPath) > maxPathBytes {
			return inspectedTarget{status: targetTooLong}
		}
		if !validateEscapedString(reqURIPath, rejectEncSlash, rejectEncBackslash) {
			return inspectedTarget{status: targetBadRequest}
		}
	}

	useRawEscaped := false
	lookupSource := rawPath
	if r.URL.RawPath != "" {
		if !validateEscapedString(r.URL.RawPath, rejectEncSlash, rejectEncBackslash) {
			return inspectedTarget{status: targetBadRequest}
		}
		if rawPathMatchesUnescaped(r.URL.RawPath, r.URL.Path) {
			useRawEscaped = true
			lookupSource = r.URL.RawPath
		}
	} else if rejectEncSlash || rejectEncBackslash {
		// Note: When r.URL.RawPath == "" and r.RequestURI == "", Go's url.URL had no escaped
		// slash (%2F always populates RawPath in url.Parse). Backslash '%5C' decodes to '\' in Path;
		// only check RequestURI above so literal '\' vs '%5C' is handled accurately.
	}

	if lookupSource == "" {
		lookupSource = "/"
	}
	if lookupSource[0] != '/' {
		return inspectedTarget{status: targetBadRequest}
	}

	// Single-pass scan for repeated slashes ("//") and dot segments ("." / "..").
	hasRepeated := false
	for i := 0; i < len(lookupSource); {
		if lookupSource[i] == '/' {
			if i+1 < len(lookupSource) && lookupSource[i+1] == '/' {
				hasRepeated = true
			}
			i++
			continue
		}
		segEnd := i
		for segEnd < len(lookupSource) && lookupSource[segEnd] != '/' {
			segEnd++
		}
		seg := lookupSource[i:segEnd]
		if isDotSegment(seg, useRawEscaped) {
			return inspectedTarget{status: targetDotSegment}
		}
		i = segEnd
	}

	hasTrailing := len(lookupSource) > 1 && lookupSource[len(lookupSource)-1] == '/'
	normPath := lookupSource
	if hasTrailing && !hasRepeated {
		normPath = lookupSource[:len(lookupSource)-1]
	}

	return inspectedTarget{
		status:             targetOK,
		lookupSource:       lookupSource,
		normPath:           normPath,
		hasTrailing:        hasTrailing,
		useRawEscaped:      useRawEscaped,
		hasRepeatedSlashes: hasRepeated,
	}
}

func validateEscapedString(s string, rejectSlash, rejectBackslash bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x1F || c == 0x7F {
			return false
		}
		if c == '%' {
			if i+2 >= len(s) {
				return false
			}
			hi, ok1 := unhexByte(s[i+1])
			lo, ok2 := unhexByte(s[i+2])
			if !ok1 || !ok2 {
				return false
			}
			decoded := (hi << 4) | lo
			if decoded <= 0x1F || decoded == 0x7F {
				return false
			}
			if rejectSlash && decoded == '/' {
				return false
			}
			if rejectBackslash && decoded == '\\' {
				return false
			}
			i += 2
		}
	}
	return true
}

func rawPathMatchesUnescaped(rawPath, path string) bool {
	pi := 0
	for ri := 0; ri < len(rawPath); ri++ {
		if pi >= len(path) {
			return false
		}
		c := rawPath[ri]
		if c == '%' {
			if ri+2 >= len(rawPath) {
				return false
			}
			hi, ok1 := unhexByte(rawPath[ri+1])
			lo, ok2 := unhexByte(rawPath[ri+2])
			if !ok1 || !ok2 {
				return false
			}
			if path[pi] != ((hi << 4) | lo) {
				return false
			}
			ri += 2
			pi++
			continue
		}
		if path[pi] != c {
			return false
		}
		pi++
	}
	return pi == len(path)
}

func isDotSegment(seg string, useRawEscaped bool) bool {
	if seg == "." || seg == ".." {
		return true
	}
	if !useRawEscaped || len(seg) < 3 || len(seg) > 6 {
		return false
	}
	// Check single-decoded form of "%2e", ".%2e", "%2e.", "%2e%2e" without allocating.
	var decoded [2]byte
	n := 0
	for i := 0; i < len(seg); i++ {
		if n >= 2 {
			return false
		}
		c := seg[i]
		if c == '%' {
			if i+2 >= len(seg) {
				return false
			}
			hi, ok1 := unhexByte(seg[i+1])
			lo, ok2 := unhexByte(seg[i+2])
			if !ok1 || !ok2 {
				return false
			}
			decoded[n] = (hi << 4) | lo
			n++
			i += 2
			continue
		}
		decoded[n] = c
		n++
	}
	if n == 1 && decoded[0] == '.' {
		return true
	}
	if n == 2 && decoded[0] == '.' && decoded[1] == '.' {
		return true
	}
	return false
}

func collapseRepeatedSlashes(p string) string {
	if !strings.Contains(p, "//") {
		return p
	}
	var b strings.Builder
	b.Grow(len(p))
	prevSlash := false
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == '/' {
			if prevSlash {
				continue
			}
			prevSlash = true
		} else {
			prevSlash = false
		}
		b.WriteByte(c)
	}
	out := b.String()
	if out == "" {
		return "/"
	}
	return out
}

func unhexByte(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

// sanitizeRedirectTarget ensures redirect destinations are safe local relative paths
// starting with a single '/', neutralizing CRLF/NUL header injection, scheme URIs
// ("javascript:", "https://...", "data:"), and protocol-relative "//" or "/\" targets.
func sanitizeRedirectTarget(dest string) string {
	trimmed := strings.TrimSpace(dest)
	trimmed = strings.Map(func(r rune) rune {
		if r <= 0x1F || r == 0x7F {
			return -1
		}
		return r
	}, trimmed)
	if trimmed == "" {
		return "/"
	}
	if trimmed[0] != '/' {
		// Reject scheme-bearing or relative non-rooted targets ("javascript:...", "https://evil.com", "\\evil.com").
		return "/"
	}
	if len(trimmed) > 1 && (trimmed[1] == '/' || trimmed[1] == '\\') {
		return "/"
	}
	return trimmed
}

func appendQueryIfMissing(target, rawQuery string) string {
	if rawQuery == "" || strings.ContainsRune(target, '?') {
		return target
	}
	return target + "?" + rawQuery
}

// MountPrefixFromContext returns the cumulative mounted prefix (e.g. "/legacy" or "/v1/files")
// recorded at Mount or MountStrip boundaries, or "" when not serving inside a mounted handler.
func MountPrefixFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if s, ok := ctx.Value(mountPrefixCtxKey).(string); ok {
		return s
	}
	return ""
}

func withMountPrefix(r *http.Request, prefix string) *http.Request {
	if prefix == "" || prefix == "/" {
		return r
	}
	prev := MountPrefixFromContext(r.Context())
	combined := prefix
	if prev != "" && prev != "/" {
		combined = strings.TrimRight(prev, "/") + prefix
	}
	return r.WithContext(context.WithValue(r.Context(), mountPrefixCtxKey, combined))
}

// StripPrefixHandler returns an http.Handler that safely strips prefix on a path-segment boundary,
// preserving r.URL.RawPath (without double-decoding), normalizing exact prefix hits to "/",
// preserving r.URL.RawQuery, and recording prefix in MountPrefixFromContext.
func StripPrefixHandler(prefix string, handler http.Handler) http.Handler {
	clean := normalizeMountPrefix(prefix)
	if clean == "/" {
		return handler
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2, ok := stripRequestPrefix(r, clean)
		if !ok {
			http.NotFound(w, r)
			return
		}
		handler.ServeHTTP(w, r2)
	})
}

func stripRequestPrefix(r *http.Request, cleanPrefix string) (*http.Request, bool) {
	if r == nil || r.URL == nil {
		return nil, false
	}
	p := r.URL.Path
	if p != cleanPrefix && !strings.HasPrefix(p, cleanPrefix+"/") {
		return nil, false
	}

	newPath := p[len(cleanPrefix):]
	if newPath == "" {
		newPath = "/"
	}

	var newRawPath string
	if r.URL.RawPath != "" && rawPathMatchesUnescaped(r.URL.RawPath, p) {
		if rawSuffix, ok := stripRawPathPrefix(r.URL.RawPath, cleanPrefix); ok {
			if rawSuffix == "" {
				newRawPath = ""
			} else {
				newRawPath = rawSuffix
			}
		}
	}

	ctx := r.Context()
	prev := MountPrefixFromContext(ctx)
	combined := cleanPrefix
	if prev != "" && prev != "/" {
		combined = strings.TrimRight(prev, "/") + cleanPrefix
	}
	ctx = context.WithValue(ctx, mountPrefixCtxKey, combined)

	r2 := r.Clone(ctx)
	uCopy := *r.URL
	uCopy.Path = newPath
	uCopy.RawPath = newRawPath
	r2.URL = &uCopy
	return r2, true
}

// stripRawPathPrefix advances rawPath across the exact unescaped bytes of cleanPrefix,
// preserving the remaining raw percent-encoded suffix verbatim without re-encoding.
func stripRawPathPrefix(rawPath, cleanPrefix string) (string, bool) {
	pi := 0
	ri := 0
	for ri < len(rawPath) && pi < len(cleanPrefix) {
		c := rawPath[ri]
		if c == '%' {
			if ri+2 >= len(rawPath) {
				return "", false
			}
			hi, ok1 := unhexByte(rawPath[ri+1])
			lo, ok2 := unhexByte(rawPath[ri+2])
			if !ok1 || !ok2 {
				return "", false
			}
			dec := (hi << 4) | lo
			if dec == '/' || dec != cleanPrefix[pi] {
				return "", false
			}
			ri += 3
			pi++
			continue
		}
		if c != cleanPrefix[pi] {
			return "", false
		}
		ri++
		pi++
	}
	if pi != len(cleanPrefix) {
		return "", false
	}
	if ri == len(rawPath) {
		return "", true
	}
	if rawPath[ri] != '/' {
		return "", false
	}
	return rawPath[ri:], true
}

func normalizeMountPrefix(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" || trimmed == "/" {
		return "/"
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	trimmed = strings.TrimRight(trimmed, "/")
	if trimmed == "" {
		return "/"
	}
	return trimmed
}

// Ensure url import is used if needed for URL escaping helpers.
var _ = url.PathEscape

func stripHostPort(hostport string) string {
	return normalizeRequestHost(hostport)
}

func parsePatternSegments(normPattern string) ([]parsedSegment, map[string]string, error) {
	_, _, segs, inline, _, err := parseAndValidateHTTPPattern(normPattern, DefaultMaxPatternBytes, DefaultMaxPatternSegments, DefaultMaxParamsPerRoute)
	return segs, inline, err
}
