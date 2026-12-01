// Package sdspa provides RawGo's zero-dependency, production-grade Server-Driven
// Single Page Application (SDSPA) primitive.
//
// It extends Go's standard net/http facilities and native browser APIs with seamless
// same-origin navigation, multi-outlet & out-of-band HTML fragment updates, progressive
// form submissions, asset/head/version lifecycle management, Cache-Control-compliant
// intent & viewport prefetching, directional View Transitions, accessible focus/announcement
// routing, and optional Server-Sent Events (SSE) out-of-band invalidation/updates—without
// requiring client-side frameworks, frontend bundlers, WebSockets, or sibling RawGo primitives.
package sdspa

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Canonical SDSPA HTTP request and response headers.
const (
	// Request headers sent by the SDSPA browser runtime.
	HeaderSPA          = "X-RawGo-SPA"
	HeaderLegacySPA    = "X-RawNode-SPA"
	HeaderOutlets      = "X-RawGo-SPA-Outlets"
	HeaderLayout       = "X-RawGo-SPA-Layout"
	HeaderVersion      = "X-RawGo-SPA-Version"
	HeaderPrefetch     = "X-RawGo-Prefetch"
	HeaderFragment     = "X-RawGo-Fragment"
	HeaderRequestSeq   = "X-RawGo-SPA-Seq"
	HeaderFormSubmit   = "X-RawGo-SPA-Form"
	HeaderSessionEpoch = "X-RawGo-SPA-Epoch"

	// Response headers returned by the server to orchestrate SDSPA updates.
	HeaderURL            = "X-RawGo-SPA-URL"
	HeaderTitle          = "X-RawGo-SPA-Title"
	HeaderReload         = "X-RawGo-SPA-Reload"
	HeaderLocation       = "X-RawGo-SPA-Location"
	HeaderCache          = "X-RawGo-SPA-Cache"
	HeaderRetarget       = "X-RawGo-SPA-Retarget"
	HeaderReswap         = "X-RawGo-SPA-Reswap"
	HeaderPushHistory    = "X-RawGo-SPA-Push-URL"
	HeaderReplaceHistory = "X-RawGo-SPA-Replace-URL"
	HeaderAnnounce       = "X-RawGo-SPA-Announce"
	HeaderScroll         = "X-RawGo-SPA-Scroll"
	HeaderExtracted      = "X-RawGo-SPA-Partial"
)

// SwapMode specifies how an HTML fragment updates a target region in the browser DOM.
type SwapMode string

const (
	SwapMorph   SwapMode = "morph"
	SwapInner   SwapMode = "innerHTML"
	SwapOuter   SwapMode = "outerHTML"
	SwapAppend  SwapMode = "append"
	SwapPrepend SwapMode = "prepend"
	SwapDelete  SwapMode = "delete"
	SwapNone    SwapMode = "none"
)

// CachePolicy controls whether the SDSPA client may store a GET response in its bounded navigation cache.
type CachePolicy string

const (
	CacheAuto    CachePolicy = ""
	CacheAllow   CachePolicy = "allow"
	CacheNoStore CachePolicy = "no-store"
)

// ScrollMode controls post-navigation scroll positioning.
type ScrollMode string

const (
	ScrollAuto     ScrollMode = ""
	ScrollTop      ScrollMode = "top"
	ScrollPreserve ScrollMode = "preserve"
)

// HistoryMode controls browser History API state transitions.
type HistoryMode string

const (
	HistoryAuto    HistoryMode = ""
	HistoryPush    HistoryMode = "push"
	HistoryReplace HistoryMode = "replace"
	HistoryNone    HistoryMode = "none"
)

// Security and protocol errors.
var (
	ErrUnsafeURL           = errors.New("sdspa: unsafe or disallowed navigation URL")
	ErrCrossSiteForbidden  = errors.New("sdspa: cross-site SDSPA subrequest forbidden")
	ErrUnauthorizedTopic   = errors.New("sdspa: unauthorized SSE topic subscription")
	ErrEngineClosed        = errors.New("sdspa: engine is shut down")
	ErrHeaderCRLFInjection = errors.New("sdspa: header value contains forbidden CR/LF characters")
)

func containsFoldASCIISDSPA(s, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := lowerNeedle[0]
	for i := 0; i <= len(s)-n; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			cj := s[i+j]
			if cj >= 'A' && cj <= 'Z' {
				cj += 'a' - 'A'
			}
			if cj != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func firstSDSPAHeader(h http.Header, canonicalKey string) string {
	if vals := h[canonicalKey]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

// IsSPARequest reports whether r was initiated by the RawGo SDSPA browser runtime.
func IsSPARequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.TrimSpace(firstSDSPAHeader(r.Header, "X-Rawgo-Spa")) != "" ||
		strings.TrimSpace(firstSDSPAHeader(r.Header, "X-Rawnode-Spa")) != ""
}

// IsPrefetchRequest reports whether r is a speculative SDSPA prefetch request.
func IsPrefetchRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.TrimSpace(firstSDSPAHeader(r.Header, "X-Rawgo-Prefetch")) != "" {
		return true
	}
	if sp := firstSDSPAHeader(r.Header, "Sec-Purpose"); sp != "" {
		return strings.Contains(strings.ToLower(strings.TrimSpace(sp)), "prefetch")
	}
	return false
}

// RequestedOutlets returns the ordered list of named outlets requested by the SDSPA client
// (from X-RawGo-SPA-Outlets or X-RawGo-Fragment). Returns nil when full-outlet discovery applies.
func RequestedOutlets(r *http.Request) []string {
	if r == nil {
		return nil
	}
	raw := strings.TrimSpace(r.Header.Get(HeaderOutlets))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get(HeaderFragment))
	}
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		name := strings.TrimSpace(p)
		if name == "" || len(name) > 128 || containsControlChars(name) {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// ActiveLayout returns the layout identifier currently mounted in the client document
// (sent via X-RawGo-SPA-Layout), or "" on initial full-page loads.
func ActiveLayout(r *http.Request) string {
	if r == nil {
		return ""
	}
	l := strings.TrimSpace(r.Header.Get(HeaderLayout))
	if containsControlChars(l) || len(l) > 128 {
		return ""
	}
	return l
}

// ClientVersion returns the client's booted application/asset version from X-RawGo-SPA-Version.
func ClientVersion(r *http.Request) string {
	if r == nil {
		return ""
	}
	v := strings.TrimSpace(r.Header.Get(HeaderVersion))
	if containsControlChars(v) || len(v) > 128 {
		return ""
	}
	return v
}

// ShouldRenderShell reports whether the server handler should render the full outer HTML document shell
// (`<!DOCTYPE html>...layout...`). It returns false ONLY when:
//  1. r is an SDSPA request (`X-RawGo-SPA: 1`),
//  2. r is not a version-mismatched request, and
//  3. layout is non-empty and matches the client's currently mounted `X-RawGo-SPA-Layout`.
//
// Handlers using ShouldRenderShell can skip expensive layout queries and outer chrome rendering
// on same-layout navigations while preserving 100% full-page rendering for direct loads, crawlers,
// refreshes, and cross-layout transitions.
func ShouldRenderShell(r *http.Request, layout, serverVersion string) bool {
	if !IsSPARequest(r) {
		return true
	}
	if serverVersion != "" {
		if cv := ClientVersion(r); cv != "" && cv != serverVersion {
			return true
		}
	}
	if strings.TrimSpace(layout) == "" {
		return true
	}
	return ActiveLayout(r) != strings.TrimSpace(layout)
}

// ValidateSafeNavigationURL validates a target URL for redirects, Location headers, or history updates.
// When allowExternalHTTPS is false, only relative same-origin paths (starting with "/" and NOT "//" or "/\")
// or URLs matching r's scheme+host are permitted. Dangerous schemes (`javascript:`, `data:`, `vbscript:`,
// `file:`, `blob:`) and control characters are unconditionally rejected.
func ValidateSafeNavigationURL(raw string, r *http.Request, allowExternalHTTPS bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrUnsafeURL
	}
	if containsControlChars(trimmed) {
		return "", ErrHeaderCRLFInjection
	}

	// Reject protocol-relative URLs (`//evil.com`) and backslash tricks (`/\evil.com`)
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, `/\`) || strings.HasPrefix(trimmed, `\`) {
		return "", ErrUnsafeURL
	}

	// Fast path for clean same-origin relative path/query/fragment (`/...`)
	if strings.HasPrefix(trimmed, "/") {
		u, err := url.Parse(trimmed)
		if err != nil || u.Scheme != "" || u.Host != "" {
			return "", ErrUnsafeURL
		}
		return trimmed, nil
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", ErrUnsafeURL
	}

	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
		if u.Host == "" {
			return "", ErrUnsafeURL
		}
		if r != nil && r.Host != "" && strings.EqualFold(u.Host, r.Host) {
			out := u.EscapedPath()
			if out == "" {
				out = "/"
			}
			if u.RawQuery != "" {
				out += "?" + u.RawQuery
			}
			if u.Fragment != "" {
				out += "#" + u.Fragment
			}
			return out, nil
		}
		if allowExternalHTTPS && (scheme == "https" || scheme == "http") {
			return u.String(), nil
		}
		return "", ErrUnsafeURL
	default:
		// Blocks javascript:, data:, vbscript:, file:, blob:, mailto: in redirect targets, or relative paths not starting with /
		return "", ErrUnsafeURL
	}
}

// ValidateFetchMetadata enforces browser Fetch Metadata (`Sec-Fetch-Site`) isolation on SDSPA
// subrequests and state-changing requests. Standard top-level browser GET navigations (`Sec-Fetch-Mode: navigate`)
// are always permitted so external links into the application work normally.
func ValidateFetchMetadata(r *http.Request, allowSameSite bool) error {
	if r == nil {
		return nil
	}
	site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if site == "" {
		// Older user agents or Go httptest clients omit Sec-Fetch-Site; verify Origin if present.
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" && r.Host != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				return ErrCrossSiteForbidden
			}
		}
		return nil
	}

	if site == "same-origin" || site == "none" {
		return nil
	}
	if allowSameSite && site == "same-site" {
		return nil
	}

	mode := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")))
	dest := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")))
	// Permit ordinary top-level cross-site link clicks (non-SPA GET/HEAD navigation).
	if !IsSPARequest(r) && !IsPrefetchRequest(r) &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		mode == "navigate" && dest != "object" && dest != "embed" {
		return nil
	}

	return ErrCrossSiteForbidden
}

// SanitizeHeaderValue strips CR/LF and control characters so server headers can never suffer response splitting.
func SanitizeHeaderValue(v string) string {
	if !containsControlChars(v) {
		return v
	}
	var b strings.Builder
	b.Grow(len(v))
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c >= 0x20 && c != 0x7f {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func containsControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// AppendVary ensures all specified header names appear in w's Vary response header without duplicates.
func AppendVary(h http.Header, names ...string) {
	if h == nil || len(names) == 0 {
		return
	}
	existing := h.Values("Vary")
	seen := make(map[string]struct{}, len(existing)+len(names))
	merged := make([]string, 0, len(existing)+len(names))
	for _, raw := range existing {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			key := strings.ToLower(p)
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
				merged = append(merged, p)
			}
		}
	}
	for _, n := range names {
		p := strings.TrimSpace(n)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			merged = append(merged, p)
		}
	}
	if len(merged) > 0 {
		h.Set("Vary", strings.Join(merged, ", "))
	}
}
