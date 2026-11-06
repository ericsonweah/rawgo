package proxy

import (
	"cmp"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

type compiledRoute struct {
	cfg                   RouteConfig
	id                    string
	priority              int
	hosts                 []compiledHostMatcher
	hostSpecScore         int // 2 = exact, 1 = wildcard, 0 = any
	isExactPath           bool
	pathPattern           string // exact path or normalized prefix
	methods               map[string]struct{}
	headers               []compiledHeaderMatcher
	predicate             func(*http.Request) bool
	poolName              string
	allowWebSocketUpgrade *bool
	flushInterval         time.Duration
	requestTimeout        time.Duration
	maxRequestBodyBytes   int64

	// Atomic route telemetry counters
	matchedTotal  atomic.Uint64
	activeTotal   atomic.Int64
	errorsTotal   atomic.Uint64
	bytesInTotal  atomic.Uint64
	bytesOutTotal atomic.Uint64
}

type compiledHostMatcher struct {
	raw        string
	isAny      bool
	isWildcard bool
	hostPart   string // lowercase hostname or ".example.com" suffix for wildcard
	portPart   string // optional explicit port
}

type compiledHeaderMatcher struct {
	name    string
	exact   string
	prefix  string
	present bool
}

func compileRoutes(routes []RouteConfig) []*compiledRoute {
	out := make([]*compiledRoute, 0, len(routes))
	for _, rc := range routes {
		cr := &compiledRoute{
			cfg:                   rc,
			id:                    strings.TrimSpace(rc.ID),
			priority:              rc.Priority,
			poolName:              strings.TrimSpace(rc.Pool),
			predicate:             rc.Predicate,
			allowWebSocketUpgrade: rc.AllowWebSocketUpgrade,
			flushInterval:         rc.FlushInterval,
			requestTimeout:        rc.RequestTimeout,
			maxRequestBodyBytes:   rc.MaxRequestBodyBytes,
		}

		if rc.PathExact != "" {
			cr.isExactPath = true
			cr.pathPattern = rc.PathExact
		} else {
			cr.isExactPath = false
			cr.pathPattern = normalizeRoutePrefix(rc.PathPrefix)
		}

		if len(rc.Hosts) == 0 {
			cr.hosts = []compiledHostMatcher{{raw: "*", isAny: true}}
			cr.hostSpecScore = 0
		} else {
			for _, h := range rc.Hosts {
				hm := parseHostMatcher(h)
				cr.hosts = append(cr.hosts, hm)
				score := 0
				if !hm.isAny {
					if hm.isWildcard {
						score = 1
					} else {
						score = 2
					}
				}
				if score > cr.hostSpecScore {
					cr.hostSpecScore = score
				}
			}
		}

		if len(rc.Methods) > 0 {
			cr.methods = make(map[string]struct{}, len(rc.Methods))
			for _, m := range rc.Methods {
				cr.methods[strings.ToUpper(strings.TrimSpace(m))] = struct{}{}
			}
		}

		for _, hm := range rc.Headers {
			cr.headers = append(cr.headers, compiledHeaderMatcher{
				name:    http.CanonicalHeaderKey(strings.TrimSpace(hm.Name)),
				exact:   hm.Exact,
				prefix:  hm.Prefix,
				present: hm.Present,
			})
		}

		out = append(out, cr)
	}

	// Sort routes in deterministic precedence order (highest precedence first).
	slices.SortFunc(out, compareCompiledRoutes)
	return out
}

func compareCompiledRoutes(a, b *compiledRoute) int {
	// 1. Explicit priority (higher wins)
	if c := cmp.Compare(b.priority, a.priority); c != 0 {
		return c
	}
	// 2. Host specificity (Exact > Wildcard > Any)
	if c := cmp.Compare(b.hostSpecScore, a.hostSpecScore); c != 0 {
		return c
	}
	// 3. Path match kind (Exact > Prefix)
	if a.isExactPath != b.isExactPath {
		if a.isExactPath {
			return -1
		}
		return 1
	}
	// 4. Path pattern length (longer prefix/path wins)
	if c := cmp.Compare(len(b.pathPattern), len(a.pathPattern)); c != 0 {
		return c
	}
	// 5. Method specificity (restricted methods > any method)
	aHasMethods := len(a.methods) > 0
	bHasMethods := len(b.methods) > 0
	if aHasMethods != bHasMethods {
		if aHasMethods {
			return -1
		}
		return 1
	}
	// 6. Header + predicate constraint count (more specific wins)
	aConstraints := len(a.headers)
	if a.predicate != nil {
		aConstraints++
	}
	bConstraints := len(b.headers)
	if b.predicate != nil {
		bConstraints++
	}
	if c := cmp.Compare(bConstraints, aConstraints); c != 0 {
		return c
	}
	// 7. Deterministic tie-breaker by Route ID
	return cmp.Compare(a.id, b.id)
}

func parseHostMatcher(raw string) compiledHostMatcher {
	h := strings.ToLower(strings.TrimSpace(raw))
	if h == "" || h == "*" {
		return compiledHostMatcher{raw: "*", isAny: true}
	}
	var hostPart, portPart string
	if strings.HasPrefix(h, "*.") {
		rest := strings.TrimPrefix(h, "*.")
		if hp, pp, err := net.SplitHostPort(rest); err == nil {
			hostPart = "." + hp
			portPart = pp
		} else {
			hostPart = "." + rest
		}
		return compiledHostMatcher{
			raw:        h,
			isWildcard: true,
			hostPart:   hostPart,
			portPart:   portPart,
		}
	}
	if hp, pp, err := net.SplitHostPort(h); err == nil {
		hostPart = strings.Trim(hp, "[]")
		portPart = pp
	} else {
		hostPart = strings.Trim(h, "[]")
	}
	return compiledHostMatcher{
		raw:      h,
		hostPart: hostPart,
		portPart: portPart,
	}
}

func (hm compiledHostMatcher) matches(reqHost, reqPort string) bool {
	if hm.isAny {
		return true
	}
	if hm.portPart != "" && hm.portPart != reqPort {
		return false
	}
	if hm.isWildcard {
		// "*.example.com" has hostPart ".example.com".
		// Requires at least one non-empty subdomain label before ".example.com".
		return len(reqHost) > len(hm.hostPart) && strings.HasSuffix(reqHost, hm.hostPart)
	}
	return reqHost == hm.hostPart
}

func matchHostPattern(pattern, host string) bool {
	hm := parseHostMatcher(pattern)
	reqHost, reqPort := splitRequestHostPort(host)
	return hm.matches(reqHost, reqPort)
}

func splitRequestHostPort(rawHost string) (string, string) {
	h := strings.ToLower(strings.TrimSpace(rawHost))
	if h == "" {
		return "", ""
	}
	if hp, pp, err := net.SplitHostPort(h); err == nil {
		return strings.Trim(hp, "[]"), pp
	}
	return strings.Trim(h, "[]"), ""
}

func (cr *compiledRoute) matches(r *http.Request, reqHost, reqPort string) bool {
	// 1. Host match
	hostMatched := false
	for _, hm := range cr.hosts {
		if hm.matches(reqHost, reqPort) {
			hostMatched = true
			break
		}
	}
	if !hostMatched {
		return false
	}

	// 2. Path match (strict segment boundary for prefix)
	reqPath := r.URL.Path
	if reqPath == "" {
		reqPath = "/"
	}
	if cr.isExactPath {
		if reqPath != cr.pathPattern {
			return false
		}
	} else {
		if !matchSegmentPrefix(reqPath, cr.pathPattern) {
			return false
		}
	}

	// 3. Method match
	if len(cr.methods) > 0 {
		if _, ok := cr.methods[r.Method]; !ok {
			return false
		}
	}

	// 4. Header match
	for _, hm := range cr.headers {
		vals := r.Header.Values(hm.name)
		if len(vals) == 0 {
			return false
		}
		matchedVal := false
		for _, v := range vals {
			if hm.exact != "" {
				if v == hm.exact {
					matchedVal = true
					break
				}
			} else if hm.prefix != "" {
				if strings.HasPrefix(v, hm.prefix) {
					matchedVal = true
					break
				}
			} else if hm.present {
				if strings.TrimSpace(v) != "" {
					matchedVal = true
					break
				}
			} else {
				matchedVal = true
				break
			}
		}
		if !matchedVal {
			return false
		}
	}

	// 5. Custom predicate
	if cr.predicate != nil && !cr.predicate(r) {
		return false
	}

	return true
}

// matchSegmentPrefix checks whether reqPath matches prefix on a strict "/" segment boundary.
// For example, prefix "/api" matches "/api", "/api/", and "/api/v1", but never "/apikeys".
func matchSegmentPrefix(reqPath, prefix string) bool {
	if prefix == "/" || prefix == "" {
		return strings.HasPrefix(reqPath, "/")
	}
	norm := strings.TrimRight(prefix, "/")
	if reqPath == norm {
		return true
	}
	if strings.HasPrefix(reqPath, norm) && len(reqPath) > len(norm) && reqPath[len(norm)] == '/' {
		return true
	}
	return false
}

// applyRouteRewrite applies explicit URL path, query, host, and request header rewrites
// to outReq while pinning the outbound network destination to backendURL.
func applyRouteRewrite(inReq, outReq *http.Request, rw RewriteConfig, backendURL *url.URL, maxHeaderBytes int) error {
	if maxHeaderBytes <= 0 {
		maxHeaderBytes = 8192
	}

	// 1. Pin scheme and network authority to the selected backend URL
	outReq.URL.Scheme = backendURL.Scheme
	outReq.URL.Host = backendURL.Host
	outReq.URL.User = nil
	outReq.URL.Fragment = ""

	// 2. Rewrite Path and RawPath preserving escaped characters and trailing slashes
	inPath := inReq.URL.Path
	if inPath == "" {
		inPath = "/"
	}
	inRawPath := inReq.URL.RawPath

	rewrittenPath, rewrittenRawPath := rewritePaths(inPath, inRawPath, rw)

	// Join with backend base path if backendURL has a non-empty base path
	if backendURL.Path != "" && backendURL.Path != "/" {
		baseRaw := backendURL.EscapedPath()
		rewrittenPath, rewrittenRawPath = joinBaseAndPath(backendURL.Path, baseRaw, rewrittenPath, rewrittenRawPath)
	}

	// Security check after path rewriting: prevent scheme-relative "//host" or ".." traversal
	if !strings.HasPrefix(rewrittenPath, "/") {
		rewrittenPath = "/" + rewrittenPath
	}
	for strings.HasPrefix(rewrittenPath, "//") {
		rewrittenPath = "/" + strings.TrimLeft(rewrittenPath, "/")
	}
	if rewrittenRawPath != "" {
		if !strings.HasPrefix(rewrittenRawPath, "/") {
			rewrittenRawPath = "/" + rewrittenRawPath
		}
		for strings.HasPrefix(rewrittenRawPath, "//") {
			rewrittenRawPath = "/" + strings.TrimLeft(rewrittenRawPath, "/")
		}
	}
	if hasDotSegments(rewrittenPath) || hasEncodedDotSegments(rewrittenRawPath) {
		return newError(CodePolicyRejected, ErrPolicyRejected, "rewritten path contains forbidden dot segments")
	}

	outReq.URL.Path = rewrittenPath
	if rewrittenRawPath != "" && rewrittenRawPath != rewrittenPath {
		outReq.URL.RawPath = rewrittenRawPath
	} else {
		outReq.URL.RawPath = ""
	}
	outReq.RequestURI = ""

	// 3. Rewrite Query parameters preserving duplicate values and order
	outReq.URL.RawQuery = rewriteQuery(inReq.URL.RawQuery, rw)

	// 4. Rewrite Host header
	switch {
	case rw.HostOverride != "":
		outReq.Host = rw.HostOverride
	case rw.PreserveHost:
		outReq.Host = inReq.Host
	default:
		outReq.Host = backendURL.Host
	}

	// 5. Rewrite Request Headers
	for _, k := range rw.RemoveRequestHeaders {
		canon := http.CanonicalHeaderKey(strings.TrimSpace(k))
		outReq.Header.Del(canon)
	}
	for k, v := range rw.SetRequestHeaders {
		if len(v) > maxHeaderBytes || !isValidHeaderValue(v) {
			return newError(CodePolicyRejected, ErrPolicyRejected, "rewritten request header value exceeds limit or is invalid")
		}
		outReq.Header.Set(http.CanonicalHeaderKey(strings.TrimSpace(k)), v)
	}
	for k, vv := range rw.AddRequestHeaders {
		canon := http.CanonicalHeaderKey(strings.TrimSpace(k))
		for _, v := range vv {
			if len(v) > maxHeaderBytes || !isValidHeaderValue(v) {
				return newError(CodePolicyRejected, ErrPolicyRejected, "rewritten request header value exceeds limit or is invalid")
			}
			outReq.Header.Add(canon, v)
		}
	}

	return nil
}

func rewritePaths(inPath, inRawPath string, rw RewriteConfig) (string, string) {
	if rw.ReplacePath != "" {
		return rw.ReplacePath, ""
	}

	curPath := inPath
	curRaw := inRawPath

	if rw.StripPrefix != "" {
		prefix := normalizeRoutePrefix(rw.StripPrefix)
		if prefix != "/" && matchSegmentPrefix(curPath, prefix) {
			curPath = curPath[len(prefix):]
			if curPath == "" {
				curPath = "/"
			}
			if curRaw != "" && matchSegmentPrefix(curRaw, prefix) {
				curRaw = curRaw[len(prefix):]
				if curRaw == "" {
					curRaw = "/"
				}
			} else {
				curRaw = ""
			}
		}
	}

	if rw.AddPathPrefix != "" && rw.AddPathPrefix != "/" {
		add := strings.TrimRight(rw.AddPathPrefix, "/")
		if curPath == "/" {
			if strings.HasSuffix(rw.AddPathPrefix, "/") || strings.HasSuffix(inPath, "/") {
				curPath = add + "/"
			} else {
				curPath = add
			}
		} else {
			curPath = add + curPath
		}
		if curRaw != "" {
			if curRaw == "/" {
				if strings.HasSuffix(rw.AddPathPrefix, "/") || strings.HasSuffix(inRawPath, "/") {
					curRaw = add + "/"
				} else {
					curRaw = add
				}
			} else {
				curRaw = add + curRaw
			}
		}
	}

	return curPath, curRaw
}

func joinBaseAndPath(basePath, baseRaw, reqPath, reqRaw string) (string, string) {
	cleanBase := strings.TrimRight(basePath, "/")
	cleanBaseRaw := strings.TrimRight(baseRaw, "/")
	if cleanBaseRaw == "" {
		cleanBaseRaw = cleanBase
	}

	var joinedPath string
	if reqPath == "" || reqPath == "/" {
		if strings.HasSuffix(reqPath, "/") {
			joinedPath = cleanBase + "/"
		} else {
			joinedPath = cleanBase
		}
	} else if strings.HasPrefix(reqPath, "/") {
		joinedPath = cleanBase + reqPath
	} else {
		joinedPath = cleanBase + "/" + reqPath
	}

	var joinedRaw string
	if reqRaw != "" || baseRaw != basePath {
		rRaw := reqRaw
		if rRaw == "" {
			rRaw = reqPath
		}
		if rRaw == "" || rRaw == "/" {
			if strings.HasSuffix(rRaw, "/") {
				joinedRaw = cleanBaseRaw + "/"
			} else {
				joinedRaw = cleanBaseRaw
			}
		} else if strings.HasPrefix(rRaw, "/") {
			joinedRaw = cleanBaseRaw + rRaw
		} else {
			joinedRaw = cleanBaseRaw + "/" + rRaw
		}
	}
	return joinedPath, joinedRaw
}

func rewriteQuery(rawQuery string, rw RewriteConfig) string {
	if rw.StripAllQuery {
		return ""
	}
	if len(rw.DropQueryKeys) == 0 && len(rw.SetQueryParams) == 0 && len(rw.AddQueryParams) == 0 {
		return rawQuery
	}

	dropSet := make(map[string]struct{}, len(rw.DropQueryKeys))
	for _, k := range rw.DropQueryKeys {
		dropSet[k] = struct{}{}
	}

	setTracker := make(map[string]bool, len(rw.SetQueryParams))
	var parts []string

	if rawQuery != "" {
		for token := range strings.SplitSeq(rawQuery, "&") {
			if token == "" {
				continue
			}
			rawKey, _, _ := strings.Cut(token, "=")
			decodedKey, err := url.QueryUnescape(rawKey)
			if err != nil {
				decodedKey = rawKey
			}
			if _, drop := dropSet[decodedKey]; drop {
				continue
			}
			if newVal, toSet := rw.SetQueryParams[decodedKey]; toSet {
				if !setTracker[decodedKey] {
					parts = append(parts, url.QueryEscape(decodedKey)+"="+url.QueryEscape(newVal))
					setTracker[decodedKey] = true
				}
				continue
			}
			// Preserve original raw key=value token (including duplicate values!)
			parts = append(parts, token)
		}
	}

	// Append any SetQueryParams keys that were not already replaced in-place, in sorted key order
	if len(rw.SetQueryParams) > 0 {
		keys := make([]string, 0, len(rw.SetQueryParams))
		for k := range rw.SetQueryParams {
			if !setTracker[k] {
				if _, drop := dropSet[k]; !drop {
					keys = append(keys, k)
				}
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(rw.SetQueryParams[k]))
		}
	}

	// Append AddQueryParams in deterministic sorted key order
	if len(rw.AddQueryParams) > 0 {
		keys := make([]string, 0, len(rw.AddQueryParams))
		for k := range rw.AddQueryParams {
			if _, drop := dropSet[k]; !drop {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			escK := url.QueryEscape(k)
			for _, v := range rw.AddQueryParams[k] {
				parts = append(parts, escK+"="+url.QueryEscape(v))
			}
		}
	}

	return strings.Join(parts, "&")
}

func applyResponseHeaderRewrite(h http.Header, rw RewriteConfig) {
	if h == nil {
		return
	}
	for _, k := range rw.RemoveResponseHeaders {
		h.Del(http.CanonicalHeaderKey(strings.TrimSpace(k)))
	}
	for k, v := range rw.SetResponseHeaders {
		if isValidHeaderName(k) && isValidHeaderValue(v) && !isHopByHopHeaderName(k) {
			h.Set(http.CanonicalHeaderKey(strings.TrimSpace(k)), v)
		}
	}
	for k, vv := range rw.AddResponseHeaders {
		if !isValidHeaderName(k) || isHopByHopHeaderName(k) {
			continue
		}
		canon := http.CanonicalHeaderKey(strings.TrimSpace(k))
		for _, v := range vv {
			if isValidHeaderValue(v) {
				h.Add(canon, v)
			}
		}
	}
}
