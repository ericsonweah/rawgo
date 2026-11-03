// Package router implements rawgo-routes: RawGo's zero-dependency, polymorphic
// routing system for HTTP, WebSocket, TCP, and UDP.
//
// It preserves 100% native Go interoperability (http.Handler, http.HandlerFunc,
// http.ServeMux, http.Request.PathValue, context.Context, net.Conn, net.Listener,
// net.PacketConn) alongside expressive Laravel-inspired MVC routing (named routes,
// nested groups, middleware aliases/groups, regex & typed parameter constraints,
// host/domain & API-version constraints, RESTful resource/controller dispatch,
// redirects, fallbacks, conflict detection, and reverse URL generation).
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Common routing errors returned by validation, compilation, and typed parameter helpers.
var (
	ErrRouteConflict      = errors.New("router: conflicting route registration")
	ErrDuplicateRouteName = errors.New("router: duplicate route name")
	ErrInvalidPattern     = errors.New("router: invalid route pattern")
	ErrUnknownMiddleware  = errors.New("router: unknown middleware alias or group")
	ErrParamMissing       = errors.New("router: route parameter not found")
	ErrParamType          = errors.New("router: invalid route parameter format")
)

// SlashPolicy controls how trailing slashes in HTTP request paths are handled.
type SlashPolicy int

const (
	// SlashNormalize treats "/users" and "/users/" equivalently without redirecting (default).
	SlashNormalize SlashPolicy = iota
	// SlashStrict requires the request's trailing slash to match the registered pattern.
	SlashStrict
	// SlashRedirect issues a 301 (GET/HEAD) or 308 (other methods) redirect when the
	// opposite trailing-slash form matches a registered route.
	SlashRedirect
)

// Middleware wraps an http.Handler with cross-cutting behavior.
// Defined as a type alias to standard func(http.Handler) http.Handler for zero-cast
// interoperability with all third-party and standard-library Go HTTP middlewares.
type Middleware = func(http.Handler) http.Handler

// Params holds extracted URL path and domain parameters for the active HTTP request.
type Params map[string]string

type ctxKey int

const (
	paramsCtxKey      ctxKey = 1
	routeCtxKey       ctxKey = 2
	paramsRouteCtxKey ctxKey = 3
)

type routeContext struct {
	context.Context
	inline   [2]paramKV
	inlineN  int
	overflow []paramKV
	defaults map[string]string
	info     *RouteInfo
}

func (rc *routeContext) lookup(name string) (string, bool) {
	for i := rc.inlineN - 1; i >= 0; i-- {
		if rc.inline[i].key == name {
			return rc.inline[i].val, true
		}
	}
	for i := len(rc.overflow) - 1; i >= 0; i-- {
		if rc.overflow[i].key == name {
			return rc.overflow[i].val, true
		}
	}
	if rc.defaults != nil {
		if v, ok := rc.defaults[name]; ok {
			return v, true
		}
	}
	return "", false
}

func (rc *routeContext) toParams() Params {
	total := rc.inlineN + len(rc.overflow) + len(rc.defaults)
	if total == 0 {
		return nil
	}
	p := make(Params, total)
	for k, v := range rc.defaults {
		p[k] = v
	}
	for i := 0; i < rc.inlineN; i++ {
		p[rc.inline[i].key] = rc.inline[i].val
	}
	for _, kv := range rc.overflow {
		p[kv.key] = kv.val
	}
	return p
}

func (rc *routeContext) Value(key any) any {
	if k, ok := key.(ctxKey); ok {
		switch k {
		case paramsRouteCtxKey:
			return rc
		case paramsCtxKey:
			return rc.toParams()
		case routeCtxKey:
			if rc.info != nil {
				return *rc.info
			}
		}
	}
	return rc.Context.Value(key)
}

// ParamsFromContext returns the route path parameters stored in ctx.
func ParamsFromContext(ctx context.Context) Params {
	if ctx == nil {
		return nil
	}
	if p, ok := ctx.Value(paramsCtxKey).(Params); ok {
		return p
	}
	return nil
}

// MatchedRouteFromContext returns metadata about the matched HTTP route, if any.
func MatchedRouteFromContext(ctx context.Context) (RouteInfo, bool) {
	if ctx == nil {
		return RouteInfo{}, false
	}
	if info, ok := ctx.Value(routeCtxKey).(RouteInfo); ok {
		return info, true
	}
	return RouteInfo{}, false
}

// Param retrieves a named path or domain parameter from r.
// It checks native Go 1.22+ r.PathValue(name) first (zero context allocation lookup),
// falling back to rawgo-routes context parameters if needed.
func Param(r *http.Request, name string) string {
	if r == nil {
		return ""
	}
	if v := r.PathValue(name); v != "" {
		return v
	}
	ctx := r.Context()
	if rc, ok := ctx.Value(paramsRouteCtxKey).(*routeContext); ok {
		if v, found := rc.lookup(name); found {
			return v
		}
	}
	if p, ok := ctx.Value(paramsCtxKey).(Params); ok && p != nil {
		return p[name]
	}
	return ""
}

// ParamInt parses a named route parameter as an int.
func ParamInt(r *http.Request, name string) (int, error) {
	raw := Param(r, name)
	if raw == "" {
		return 0, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamInt64 parses a named route parameter as an int64.
func ParamInt64(r *http.Request, name string) (int64, error) {
	raw := Param(r, name)
	if raw == "" {
		return 0, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamUint64 parses a named route parameter as a uint64.
func ParamUint64(r *http.Request, name string) (uint64, error) {
	raw := Param(r, name)
	if raw == "" {
		return 0, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamBool parses a named route parameter as a bool.
func ParamBool(r *http.Request, name string) (bool, error) {
	raw := Param(r, name)
	if raw == "" {
		return false, fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%w: %q=%q (%v)", ErrParamType, name, raw, err)
	}
	return v, nil
}

// ParamUUID validates and returns a canonical lowercase RFC 4122 / RFC 9562 UUID parameter.
func ParamUUID(r *http.Request, name string) (string, error) {
	raw := Param(r, name)
	if raw == "" {
		return "", fmt.Errorf("%w: %q", ErrParamMissing, name)
	}
	if !isUUIDString(raw) {
		return "", fmt.Errorf("%w: %q is not a valid UUID", ErrParamType, name)
	}
	return strings.ToLower(raw), nil
}

func isUUIDString(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// RouteInfo describes a registered HTTP route for CLI introspection, diagnostics, and policy hooks.
type RouteInfo struct {
	Method      string            `json:"method"`
	Pattern     string            `json:"pattern"`
	Name        string            `json:"name,omitempty"`
	Domain      string            `json:"domain,omitempty"`
	Version     string            `json:"version,omitempty"`
	Constraints map[string]string `json:"constraints,omitempty"`
	Defaults    map[string]string `json:"defaults,omitempty"`
	Metadata    map[string]any    `json:"metadata,omitempty"`
}

type segmentKind uint8

const (
	segStatic segmentKind = iota
	segParam
	segWildcard
)

type parsedSegment struct {
	kind       segmentKind
	literal    string
	paramName  string
	inlineExpr string
}

type paramConstraint struct {
	expr string
	re   *regexp.Regexp
	fn   func(string) bool
}

type domainMatcher struct {
	raw      string
	segments []parsedSegment
}

type routeEntry struct {
	id            int
	method        string
	rawPattern    string
	pattern       string
	trailingSlash bool
	segments      []parsedSegment
	name          string
	domain        string
	domainParsed  *domainMatcher
	version       string
	constraints   map[string]paramConstraint
	defaults      map[string]string
	meta          map[string]any
	baseHandler   http.Handler
	groupMW       []Middleware
	routeMW       []Middleware
	mwAliases     []string
	isMount       bool
}

// Options configures an HTTP Router instance.
type Options struct {
	MaxBodyBytes            int64
	EnableMethodSpoofing    bool
	SlashPolicy             SlashPolicy
	StrictConflictCheck     bool
	VersionHeader           string // Header checked for route Versioning (default: "X-API-Version")
	RecordMatchedRouteInfo  bool   // Stores RouteInfo in request context when true
	DisableContextParams    bool   // Populates only r.SetPathValue (skipping context.Context clone) when true
	NotFoundHandler         http.Handler
	MethodNotAllowedHandler http.Handler
	PanicHandler            func(w http.ResponseWriter, r *http.Request, recovered any)
}

// Router dispatches HTTP requests using a lock-free compiled static + segment-radix dispatch table.
// It supports both native Go http.Handler / http.ServeMux patterns and fluent Laravel-style MVC routing.
type Router struct {
	mu                      sync.RWMutex
	routes                  []*routeEntry
	named                   map[string]*routeEntry
	duplicateNames          []string
	patternErrors           []error
	middlewares             []Middleware
	mwAliases               map[string]Middleware
	mwGroups                map[string][]Middleware
	fallbackHandler         http.Handler
	fallbackMW              []Middleware
	maxBodyBytes            int64
	enableMethodSpoofing    bool
	slashPolicy             SlashPolicy
	strictConflictCheck     bool
	versionHeader           string
	recordRouteInfo         bool
	disableContextParams    bool
	notFoundHandler         http.Handler
	methodNotAllowedHandler http.Handler
	panicHandler            func(w http.ResponseWriter, r *http.Request, recovered any)

	compiled atomic.Pointer[httpCompiled]
}

// New creates a new HTTP Router with sensible defaults (10 MiB max body size, HTML _method spoofing enabled).
func New(opts ...Options) *Router {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	} else {
		o.EnableMethodSpoofing = true
	}
	if o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = 10 << 20 // 10 MiB default
	}
	verHdr := strings.TrimSpace(o.VersionHeader)
	if verHdr == "" {
		verHdr = "X-API-Version"
	}
	nf := o.NotFoundHandler
	if nf == nil {
		nf = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "404 page not found", http.StatusNotFound)
		})
	}
	mna := o.MethodNotAllowedHandler
	if mna == nil {
		mna = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "405 method not allowed", http.StatusMethodNotAllowed)
		})
	}
	ph := o.PanicHandler
	if ph == nil {
		ph = func(w http.ResponseWriter, r *http.Request, recovered any) {
			http.Error(w, "500 internal server error", http.StatusInternalServerError)
		}
	}
	return &Router{
		named:                   make(map[string]*routeEntry),
		mwAliases:               make(map[string]Middleware),
		mwGroups:                make(map[string][]Middleware),
		maxBodyBytes:            o.MaxBodyBytes,
		enableMethodSpoofing:    o.EnableMethodSpoofing,
		slashPolicy:             o.SlashPolicy,
		strictConflictCheck:     o.StrictConflictCheck,
		versionHeader:           verHdr,
		recordRouteInfo:         o.RecordMatchedRouteInfo,
		disableContextParams:    o.DisableContextParams,
		notFoundHandler:         nf,
		methodNotAllowedHandler: mna,
		panicHandler:            ph,
	}
}

func (rt *Router) invalidateCompiled() {
	rt.compiled.Store(nil)
}

// Use appends global middlewares to the router.
func (rt *Router) Use(mw ...Middleware) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.middlewares = append(rt.middlewares, mw...)
	rt.invalidateCompiled()
}

// AliasMiddleware registers a named middleware alias (e.g., "auth", "verified", "csrf")
// that can be referenced by RouteBuilder.Middleware("auth") or Group.WithMiddleware("auth").
func (rt *Router) AliasMiddleware(name string, mw Middleware) {
	clean := strings.TrimSpace(name)
	if clean == "" || mw == nil {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.mwAliases[clean] = mw
	rt.invalidateCompiled()
}

// MiddlewareGroup defines a named ordered bundle of middlewares (e.g., "web", "api").
func (rt *Router) MiddlewareGroup(name string, mw ...Middleware) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	copied := make([]Middleware, 0, len(mw))
	for _, m := range mw {
		if m != nil {
			copied = append(copied, m)
		}
	}
	rt.mwGroups[clean] = copied
	rt.invalidateCompiled()
}

// ResolveMiddleware expands middleware alias or group names into concrete Middleware functions.
func (rt *Router) ResolveMiddleware(names ...string) ([]Middleware, error) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.resolveMiddlewareLocked(names)
}

func (rt *Router) resolveMiddlewareLocked(names []string) ([]Middleware, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var out []Middleware
	for _, n := range names {
		clean := strings.TrimSpace(n)
		if clean == "" {
			continue
		}
		if grp, ok := rt.mwGroups[clean]; ok {
			out = append(out, grp...)
			continue
		}
		if single, ok := rt.mwAliases[clean]; ok {
			out = append(out, single)
			continue
		}
		return nil, fmt.Errorf("%w: %q", ErrUnknownMiddleware, clean)
	}
	return out, nil
}

// Handle registers a route for method and pattern using a standard http.Handler.
func (rt *Router) Handle(method, pattern string, handler http.Handler, mw ...Middleware) *RouteBuilder {
	return rt.registerFull(method, pattern, "", "", handler, nil, mw, nil, false)
}

// HandleFunc registers an http.HandlerFunc for method and pattern.
func (rt *Router) HandleFunc(method, pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.registerFull(method, pattern, "", "", fn, nil, mw, nil, false)
}

// Get registers a GET route.
func (rt *Router) Get(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodGet, pattern, fn, mw...)
}

// Post registers a POST route.
func (rt *Router) Post(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodPost, pattern, fn, mw...)
}

// Put registers a PUT route.
func (rt *Router) Put(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodPut, pattern, fn, mw...)
}

// Patch registers a PATCH route.
func (rt *Router) Patch(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodPatch, pattern, fn, mw...)
}

// Delete registers a DELETE route.
func (rt *Router) Delete(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodDelete, pattern, fn, mw...)
}

// Head registers an explicit HEAD route.
func (rt *Router) Head(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodHead, pattern, fn, mw...)
}

// Options registers an OPTIONS route.
func (rt *Router) Options(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodOptions, pattern, fn, mw...)
}

// Match registers the same handler across an explicit list of HTTP methods.
func (rt *Router) Match(methods []string, pattern string, fn http.HandlerFunc, mw ...Middleware) []*RouteBuilder {
	out := make([]*RouteBuilder, 0, len(methods))
	for _, m := range methods {
		if trimmed := strings.TrimSpace(m); trimmed != "" {
			out = append(out, rt.HandleFunc(trimmed, pattern, fn, mw...))
		}
	}
	return out
}

// Any registers a handler for GET, HEAD, POST, PUT, PATCH, DELETE, and OPTIONS.
func (rt *Router) Any(pattern string, fn http.HandlerFunc, mw ...Middleware) []*RouteBuilder {
	return rt.Match(allStandardHTTPMethods, pattern, fn, mw...)
}

var allStandardHTTPMethods = []string{
	http.MethodGet,
	http.MethodHead,
	http.MethodPost,
	http.MethodPut,
	http.MethodPatch,
	http.MethodDelete,
	http.MethodOptions,
}

// Redirect registers a safe redirect route (default 302 Found if status invalid).
func (rt *Router) Redirect(fromPattern, destination string, status int, mw ...Middleware) *RouteBuilder {
	if status < 300 || status > 399 {
		status = http.StatusFound
	}
	safeDest := sanitizeRedirectTarget(destination)
	return rt.Get(fromPattern, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, safeDest, status)
	}, mw...)
}

// PermanentRedirect registers a permanent 301 Moved Permanently redirect route.
func (rt *Router) PermanentRedirect(fromPattern, destination string, mw ...Middleware) *RouteBuilder {
	return rt.Redirect(fromPattern, destination, http.StatusMovedPermanently, mw...)
}

func sanitizeRedirectTarget(dest string) string {
	trimmed := strings.TrimSpace(dest)
	trimmed = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, trimmed)
	if trimmed == "" {
		return "/"
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "vbscript:") {
		return "/"
	}
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, `/\`) {
		return "/"
	}
	return trimmed
}

// Fallback registers a catch-all fallback HTTP handler invoked when no route matches
// (unlike NotFoundHandler, Fallback executes with optional route-specific middlewares).
func (rt *Router) Fallback(fn http.HandlerFunc, mw ...Middleware) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.fallbackHandler = fn
	rt.fallbackMW = append([]Middleware(nil), mw...)
	rt.invalidateCompiled()
}

// Mount attaches a sub-handler (e.g. static server, sub-router, or http.ServeMux) under prefix,
// preserving the full r.URL.Path.
func (rt *Router) Mount(prefix string, handler http.Handler, mw ...Middleware) {
	clean := normalizePattern(prefix)
	wildcard := clean + "/*filepath"
	if clean == "/" {
		wildcard = "/*filepath"
	}
	for _, m := range allStandardHTTPMethods {
		if clean != "/" {
			rt.registerFull(m, clean, "", "", handler, nil, mw, nil, true)
		}
		rt.registerFull(m, wildcard, "", "", handler, nil, mw, nil, true)
	}
}

// MountStrip attaches handler under prefix and strips prefix from r.URL.Path before delegating,
// making it natural to mount a standard net/http.ServeMux that registers relative routes.
func (rt *Router) MountStrip(prefix string, handler http.Handler, mw ...Middleware) {
	clean := normalizePattern(prefix)
	if clean == "/" {
		rt.Mount("/", handler, mw...)
		return
	}
	stripped := http.StripPrefix(clean, handler)
	rt.Mount(clean, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == clean {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			handler.ServeHTTP(w, r2)
			return
		}
		stripped.ServeHTTP(w, r)
	}), mw...)
}

// RegisterOnMux mounts this Router onto an existing standard library *http.ServeMux under prefix
// (use "/" to handle the entire mux subtree).
func (rt *Router) RegisterOnMux(mux *http.ServeMux, prefix string) {
	if mux == nil {
		return
	}
	clean := normalizePattern(prefix)
	if clean == "/" {
		mux.Handle("/", rt)
		return
	}
	mux.Handle(clean, rt)
	mux.Handle(clean+"/", rt)
}

func (rt *Router) registerFull(
	method, pattern, domain, version string,
	handler http.Handler,
	groupMW []Middleware,
	routeMW []Middleware,
	mwAliases []string,
	isMount bool,
) *RouteBuilder {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	if handler == nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
		})
	}

	rawTrimmed := strings.TrimSpace(pattern)
	hasTrailing := len(rawTrimmed) > 1 && strings.HasSuffix(rawTrimmed, "/")
	normPattern := normalizePattern(rawTrimmed)

	segs, inlineConstraints, err := parsePatternSegments(normPattern)
	if err != nil {
		rt.patternErrors = append(rt.patternErrors, fmt.Errorf("%s %s: %w", method, pattern, err))
	}

	constraints := make(map[string]paramConstraint, len(inlineConstraints))
	for k, expr := range inlineConstraints {
		re, rerr := compileAnchoredRegex(expr)
		if rerr != nil {
			rt.patternErrors = append(rt.patternErrors, fmt.Errorf("%s %s param %q: %w", method, pattern, k, rerr))
			continue
		}
		constraints[k] = paramConstraint{expr: expr, re: re}
	}

	var domMatcher *domainMatcher
	cleanDomain := strings.ToLower(strings.TrimSpace(domain))
	if cleanDomain != "" {
		domMatcher, err = parseDomainPattern(cleanDomain)
		if err != nil {
			rt.patternErrors = append(rt.patternErrors, fmt.Errorf("domain %q: %w", domain, err))
		}
	}

	entry := &routeEntry{
		id:            len(rt.routes) + 1,
		method:        strings.ToUpper(strings.TrimSpace(method)),
		rawPattern:    rawTrimmed,
		pattern:       normPattern,
		trailingSlash: hasTrailing,
		segments:      segs,
		domain:        cleanDomain,
		domainParsed:  domMatcher,
		version:       strings.TrimSpace(version),
		constraints:   constraints,
		baseHandler:   handler,
		groupMW:       append([]Middleware(nil), groupMW...),
		routeMW:       append([]Middleware(nil), routeMW...),
		mwAliases:     append([]string(nil), mwAliases...),
		isMount:       isMount,
	}
	rt.routes = append(rt.routes, entry)
	rt.invalidateCompiled()
	return &RouteBuilder{router: rt, entry: entry}
}

// RouteBuilder configures constraints, names, host/version rules, metadata, and middlewares on a registered route.
type RouteBuilder struct {
	router     *Router
	entry      *routeEntry
	namePrefix string
}

// Name assigns a route name for reverse URL generation via Router.URL.
func (rb *RouteBuilder) Name(name string) *RouteBuilder {
	clean := strings.TrimSpace(name)
	if clean != "" && rb.namePrefix != "" {
		clean = rb.namePrefix + clean
	}
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	rb.entry.name = clean
	if clean != "" {
		if existing, exists := rb.router.named[clean]; exists && existing != rb.entry {
			rb.router.duplicateNames = append(rb.router.duplicateNames, clean)
		}
		rb.router.named[clean] = rb.entry
	}
	rb.router.invalidateCompiled()
	return rb
}

// Middleware attaches additional Middleware functions to this route.
func (rb *RouteBuilder) Middleware(mw ...Middleware) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	rb.entry.routeMW = append(rb.entry.routeMW, mw...)
	rb.router.invalidateCompiled()
	return rb
}

// MiddlewareNames attaches registered middleware aliases or middleware groups by name.
func (rb *RouteBuilder) MiddlewareNames(names ...string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	rb.entry.mwAliases = append(rb.entry.mwAliases, names...)
	rb.router.invalidateCompiled()
	return rb
}

// Where constrains a route parameter using a regular expression (automatically anchored to the segment).
func (rb *RouteBuilder) Where(param, regexExpr string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	re, err := compileAnchoredRegex(regexExpr)
	if err != nil {
		rb.router.patternErrors = append(rb.router.patternErrors, fmt.Errorf("route %s Where(%q, %q): %w", rb.entry.pattern, param, regexExpr, err))
		return rb
	}
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	rb.entry.constraints[param] = paramConstraint{expr: regexExpr, re: re}
	rb.router.invalidateCompiled()
	return rb
}

// WhereFunc constrains a route parameter using a fast custom Go predicate function.
func (rb *RouteBuilder) WhereFunc(param, label string, fn func(string) bool) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	if label == "" {
		label = "custom"
	}
	rb.entry.constraints[param] = paramConstraint{expr: "func:" + label, fn: fn}
	rb.router.invalidateCompiled()
	return rb
}

// WhereNumber constrains one or more parameters to ASCII digits ([0-9]+).
func (rb *RouteBuilder) WhereNumber(params ...string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	for _, p := range params {
		rb.entry.constraints[p] = paramConstraint{expr: "^[0-9]+$", fn: isDigitsASCII}
	}
	rb.router.invalidateCompiled()
	return rb
}

// WhereAlpha constrains one or more parameters to ASCII letters ([A-Za-z]+).
func (rb *RouteBuilder) WhereAlpha(params ...string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	for _, p := range params {
		rb.entry.constraints[p] = paramConstraint{expr: "^[A-Za-z]+$", fn: isAlphaASCII}
	}
	rb.router.invalidateCompiled()
	return rb
}

// WhereAlphaNumeric constrains one or more parameters to ASCII letters and digits ([A-Za-z0-9]+).
func (rb *RouteBuilder) WhereAlphaNumeric(params ...string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	for _, p := range params {
		rb.entry.constraints[p] = paramConstraint{expr: "^[A-Za-z0-9]+$", fn: isAlphaNumASCII}
	}
	rb.router.invalidateCompiled()
	return rb
}

// WhereUUID constrains one or more parameters to canonical 36-character UUID strings.
func (rb *RouteBuilder) WhereUUID(params ...string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	for _, p := range params {
		rb.entry.constraints[p] = paramConstraint{expr: "uuid", fn: isUUIDString}
	}
	rb.router.invalidateCompiled()
	return rb
}

// WhereIn constrains param to a fixed set of allowed literal values.
func (rb *RouteBuilder) WhereIn(param string, allowed ...string) *RouteBuilder {
	set := make(map[string]struct{}, len(allowed))
	cleaned := make([]string, 0, len(allowed))
	for _, v := range allowed {
		if v != "" {
			set[v] = struct{}{}
			cleaned = append(cleaned, v)
		}
	}
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	rb.entry.constraints[param] = paramConstraint{
		expr: "in:" + strings.Join(cleaned, "|"),
		fn: func(s string) bool {
			_, ok := set[s]
			return ok
		},
	}
	rb.router.invalidateCompiled()
	return rb
}

// Domain restricts this route to requests matching domainPattern (e.g., "api.example.com" or "{tenant}.example.com").
func (rb *RouteBuilder) Domain(domainPattern string) *RouteBuilder {
	clean := strings.ToLower(strings.TrimSpace(domainPattern))
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	rb.entry.domain = clean
	if clean == "" {
		rb.entry.domainParsed = nil
	} else {
		dm, err := parseDomainPattern(clean)
		if err != nil {
			rb.router.patternErrors = append(rb.router.patternErrors, fmt.Errorf("route %s domain %q: %w", rb.entry.pattern, domainPattern, err))
		} else {
			rb.entry.domainParsed = dm
		}
	}
	rb.router.invalidateCompiled()
	return rb
}

// Version restricts this route to requests matching API version ver (via VersionHeader or Accept version parameter).
func (rb *RouteBuilder) Version(ver string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	rb.entry.version = strings.TrimSpace(ver)
	rb.router.invalidateCompiled()
	return rb
}

// Defaults sets default parameter values injected into Params and used during reverse URL generation.
func (rb *RouteBuilder) Defaults(key, value string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if rb.entry.defaults == nil {
		rb.entry.defaults = make(map[string]string)
	}
	rb.entry.defaults[key] = value
	rb.router.invalidateCompiled()
	return rb
}

// Meta attaches arbitrary structured metadata to the route for CLI inspection, policy hooks, or OpenAPI generation.
func (rb *RouteBuilder) Meta(key string, value any) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if rb.entry.meta == nil {
		rb.entry.meta = make(map[string]any)
	}
	rb.entry.meta[key] = value
	rb.router.invalidateCompiled()
	return rb
}

func isDigitsASCII(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isAlphaASCII(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func isAlphaNumASCII(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// Group scopes routes under a shared URL prefix, middleware stack, middleware aliases,
// route-name prefix, host/domain constraint, and API version constraint.
type Group struct {
	router      *Router
	prefix      string
	namePrefix  string
	domain      string
	version     string
	middlewares []Middleware
	mwAliases   []string
}

// Group creates a route group under prefix with optional group-scoped middlewares.
func (rt *Router) Group(prefix string, mw ...Middleware) *Group {
	return &Group{
		router:      rt,
		prefix:      normalizeGroupPrefix(prefix),
		middlewares: append([]Middleware(nil), mw...),
	}
}

// Domain starts a route group constrained to domainPattern (e.g., "{tenant}.example.com").
func (rt *Router) Domain(domainPattern string) *Group {
	return &Group{
		router: rt,
		domain: strings.ToLower(strings.TrimSpace(domainPattern)),
	}
}

// Version starts a route group constrained to API version ver (e.g., "v1").
func (rt *Router) Version(ver string) *Group {
	return &Group{
		router:  rt,
		version: strings.TrimSpace(ver),
	}
}

// WithMiddleware starts a route group applying named middleware aliases or middleware groups.
func (rt *Router) WithMiddleware(names ...string) *Group {
	return &Group{
		router:    rt,
		mwAliases: append([]string(nil), names...),
	}
}

func (g *Group) clone() *Group {
	return &Group{
		router:      g.router,
		prefix:      g.prefix,
		namePrefix:  g.namePrefix,
		domain:      g.domain,
		version:     g.version,
		middlewares: append([]Middleware(nil), g.middlewares...),
		mwAliases:   append([]string(nil), g.mwAliases...),
	}
}

// Use appends middlewares to this group in place and returns g for chaining.
func (g *Group) Use(mw ...Middleware) *Group {
	g.middlewares = append(g.middlewares, mw...)
	return g
}

// WithMiddleware returns a child group with additional middleware aliases or group names.
func (g *Group) WithMiddleware(names ...string) *Group {
	child := g.clone()
	child.mwAliases = append(child.mwAliases, names...)
	return child
}

// Domain returns a child group constrained to domainPattern.
func (g *Group) Domain(domainPattern string) *Group {
	child := g.clone()
	child.domain = strings.ToLower(strings.TrimSpace(domainPattern))
	return child
}

// Version returns a child group constrained to API version ver.
func (g *Group) Version(ver string) *Group {
	child := g.clone()
	child.version = strings.TrimSpace(ver)
	return child
}

// NamePrefix returns a child group that prepends prefix to all route names registered within it.
func (g *Group) NamePrefix(prefix string) *Group {
	child := g.clone()
	child.namePrefix = g.namePrefix + strings.TrimSpace(prefix)
	return child
}

// Group creates a nested sub-group inheriting parent prefix, middlewares, aliases, domain, version, and name prefix.
func (g *Group) Group(prefix string, mw ...Middleware) *Group {
	child := g.clone()
	child.prefix = joinGroupPatterns(g.prefix, prefix)
	child.middlewares = append(child.middlewares, mw...)
	return child
}

func (g *Group) register(method, pattern string, handler http.Handler, mw []Middleware, isMount bool) *RouteBuilder {
	fullPattern := joinGroupPatterns(g.prefix, pattern)
	rb := g.router.registerFull(method, fullPattern, g.domain, g.version, handler, g.middlewares, mw, g.mwAliases, isMount)
	if g.namePrefix != "" {
		// Store namePrefix on builder helper if Name() is called later? Wait: RouteBuilder needs group namePrefix!
		rb.namePrefix = g.namePrefix
	}
	return rb
}

// Handle registers an http.Handler on the group.
func (g *Group) Handle(method, pattern string, handler http.Handler, mw ...Middleware) *RouteBuilder {
	return g.register(method, pattern, handler, mw, false)
}

// HandleFunc registers an http.HandlerFunc on the group.
func (g *Group) HandleFunc(method, pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.register(method, pattern, fn, mw, false)
}

// Get registers a GET route on the group.
func (g *Group) Get(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodGet, pattern, fn, mw...)
}

// Post registers a POST route on the group.
func (g *Group) Post(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodPost, pattern, fn, mw...)
}

// Put registers a PUT route on the group.
func (g *Group) Put(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodPut, pattern, fn, mw...)
}

// Patch registers a PATCH route on the group.
func (g *Group) Patch(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodPatch, pattern, fn, mw...)
}

// Delete registers a DELETE route on the group.
func (g *Group) Delete(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodDelete, pattern, fn, mw...)
}

// Head registers a HEAD route on the group.
func (g *Group) Head(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodHead, pattern, fn, mw...)
}

// Options registers an OPTIONS route on the group.
func (g *Group) Options(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodOptions, pattern, fn, mw...)
}

// Match registers fn for each HTTP method in methods on the group.
func (g *Group) Match(methods []string, pattern string, fn http.HandlerFunc, mw ...Middleware) []*RouteBuilder {
	out := make([]*RouteBuilder, 0, len(methods))
	for _, m := range methods {
		if trimmed := strings.TrimSpace(m); trimmed != "" {
			out = append(out, g.HandleFunc(trimmed, pattern, fn, mw...))
		}
	}
	return out
}

// Any registers fn across all standard HTTP methods on the group.
func (g *Group) Any(pattern string, fn http.HandlerFunc, mw ...Middleware) []*RouteBuilder {
	return g.Match(allStandardHTTPMethods, pattern, fn, mw...)
}

// Redirect registers a safe HTTP redirect within the group.
func (g *Group) Redirect(fromPattern, destination string, status int, mw ...Middleware) *RouteBuilder {
	if status < 300 || status > 399 {
		status = http.StatusFound
	}
	safeDest := sanitizeRedirectTarget(destination)
	return g.Get(fromPattern, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, safeDest, status)
	}, mw...)
}

// PermanentRedirect registers a 301 redirect within the group.
func (g *Group) PermanentRedirect(fromPattern, destination string, mw ...Middleware) *RouteBuilder {
	return g.Redirect(fromPattern, destination, http.StatusMovedPermanently, mw...)
}

// Mount attaches a sub-handler under the group's prefix + subPrefix.
func (g *Group) Mount(subPrefix string, handler http.Handler, mw ...Middleware) {
	clean := joinGroupPatterns(g.prefix, subPrefix)
	wildcard := clean + "/*filepath"
	if clean == "/" {
		wildcard = "/*filepath"
	}
	for _, m := range allStandardHTTPMethods {
		if clean != "/" {
			g.router.registerFull(m, clean, g.domain, g.version, handler, g.middlewares, mw, g.mwAliases, true)
		}
		g.router.registerFull(m, wildcard, g.domain, g.version, handler, g.middlewares, mw, g.mwAliases, true)
	}
}

// MountStrip attaches handler under the group's prefix + subPrefix and strips that full prefix before delegating.
func (g *Group) MountStrip(subPrefix string, handler http.Handler, mw ...Middleware) {
	clean := joinGroupPatterns(g.prefix, subPrefix)
	if clean == "/" {
		g.Mount("/", handler, mw...)
		return
	}
	stripped := http.StripPrefix(clean, handler)
	g.Mount(subPrefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == clean {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			handler.ServeHTTP(w, r2)
			return
		}
		stripped.ServeHTTP(w, r)
	}), mw...)
}

// ResourceController defines the 7 Laravel-style RESTful HTML/web resource actions.
type ResourceController interface {
	Index(w http.ResponseWriter, r *http.Request)
	Create(w http.ResponseWriter, r *http.Request)
	Store(w http.ResponseWriter, r *http.Request)
	Show(w http.ResponseWriter, r *http.Request)
	Edit(w http.ResponseWriter, r *http.Request)
	Update(w http.ResponseWriter, r *http.Request)
	Destroy(w http.ResponseWriter, r *http.Request)
}

// APIResourceController defines the 5 stateless RESTful API resource actions (excluding Create and Edit forms).
type APIResourceController interface {
	Index(w http.ResponseWriter, r *http.Request)
	Store(w http.ResponseWriter, r *http.Request)
	Show(w http.ResponseWriter, r *http.Request)
	Update(w http.ResponseWriter, r *http.Request)
	Destroy(w http.ResponseWriter, r *http.Request)
}

// ResourceFuncs adapts plain functions to ResourceController without requiring a custom struct type.
type ResourceFuncs struct {
	IndexFunc   http.HandlerFunc
	CreateFunc  http.HandlerFunc
	StoreFunc   http.HandlerFunc
	ShowFunc    http.HandlerFunc
	EditFunc    http.HandlerFunc
	UpdateFunc  http.HandlerFunc
	DestroyFunc http.HandlerFunc
}

func (f ResourceFuncs) Index(w http.ResponseWriter, r *http.Request)   { callOrNotImplemented(f.IndexFunc, w, r) }
func (f ResourceFuncs) Create(w http.ResponseWriter, r *http.Request)  { callOrNotImplemented(f.CreateFunc, w, r) }
func (f ResourceFuncs) Store(w http.ResponseWriter, r *http.Request)   { callOrNotImplemented(f.StoreFunc, w, r) }
func (f ResourceFuncs) Show(w http.ResponseWriter, r *http.Request)    { callOrNotImplemented(f.ShowFunc, w, r) }
func (f ResourceFuncs) Edit(w http.ResponseWriter, r *http.Request)    { callOrNotImplemented(f.EditFunc, w, r) }
func (f ResourceFuncs) Update(w http.ResponseWriter, r *http.Request)  { callOrNotImplemented(f.UpdateFunc, w, r) }
func (f ResourceFuncs) Destroy(w http.ResponseWriter, r *http.Request) { callOrNotImplemented(f.DestroyFunc, w, r) }

// APIResourceFuncs adapts plain functions to APIResourceController.
type APIResourceFuncs struct {
	IndexFunc   http.HandlerFunc
	StoreFunc   http.HandlerFunc
	ShowFunc    http.HandlerFunc
	UpdateFunc  http.HandlerFunc
	DestroyFunc http.HandlerFunc
}

func (f APIResourceFuncs) Index(w http.ResponseWriter, r *http.Request)   { callOrNotImplemented(f.IndexFunc, w, r) }
func (f APIResourceFuncs) Store(w http.ResponseWriter, r *http.Request)   { callOrNotImplemented(f.StoreFunc, w, r) }
func (f APIResourceFuncs) Show(w http.ResponseWriter, r *http.Request)    { callOrNotImplemented(f.ShowFunc, w, r) }
func (f APIResourceFuncs) Update(w http.ResponseWriter, r *http.Request)  { callOrNotImplemented(f.UpdateFunc, w, r) }
func (f APIResourceFuncs) Destroy(w http.ResponseWriter, r *http.Request) { callOrNotImplemented(f.DestroyFunc, w, r) }

func callOrNotImplemented(fn http.HandlerFunc, w http.ResponseWriter, r *http.Request) {
	if fn == nil {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	fn(w, r)
}

// ResourceOptions customizes Resource and APIResource route registration.
type ResourceOptions struct {
	Only            []string          // Restrict to specific actions: "index", "create", "store", "show", "edit", "update", "destroy"
	Except          []string          // Exclude specific actions
	ParamName       string            // Override singular route parameter name (default: singularized resource name)
	Names           map[string]string // Override generated route names per action
	Middleware      []Middleware      // Extra middlewares for all generated resource routes
	MiddlewareNames []string          // Extra middleware aliases/groups for all generated resource routes
	Where           map[string]string // Regex constraints applied to resource parameters
}

// Resource registers standard Laravel-style RESTful routes (index, create, store, show, edit, update, destroy).
func (rt *Router) Resource(name string, ctrl ResourceController, opts ...ResourceOptions) []*RouteBuilder {
	return rt.Group("").Resource(name, ctrl, opts...)
}

// APIResource registers stateless RESTful API routes (index, store, show, update, destroy).
func (rt *Router) APIResource(name string, ctrl APIResourceController, opts ...ResourceOptions) []*RouteBuilder {
	return rt.Group("").APIResource(name, ctrl, opts...)
}

// Resource registers standard RESTful routes within g.
func (g *Group) Resource(name string, ctrl ResourceController, opts ...ResourceOptions) []*RouteBuilder {
	var o ResourceOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	return g.registerResourceRoutes(name, ctrl, false, o)
}

// APIResource registers stateless RESTful API routes within g.
func (g *Group) APIResource(name string, ctrl APIResourceController, opts ...ResourceOptions) []*RouteBuilder {
	var o ResourceOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	adapted := ResourceFuncs{
		IndexFunc:   ctrl.Index,
		StoreFunc:   ctrl.Store,
		ShowFunc:    ctrl.Show,
		UpdateFunc:  ctrl.Update,
		DestroyFunc: ctrl.Destroy,
	}
	return g.registerResourceRoutes(name, adapted, true, o)
}

func (g *Group) registerResourceRoutes(name string, ctrl ResourceController, apiOnly bool, opts ResourceOptions) []*RouteBuilder {
	cleanResource := strings.Trim(strings.TrimSpace(name), "/")
	if cleanResource == "" {
		cleanResource = "resource"
	}
	lastSeg := cleanResource
	if idx := strings.LastIndexByte(cleanResource, '/'); idx >= 0 {
		lastSeg = cleanResource[idx+1:]
	}
	param := strings.TrimSpace(opts.ParamName)
	if param == "" {
		param = singularizeResourceName(lastSeg)
	}
	basePath := "/" + cleanResource
	itemPath := basePath + "/:" + param
	nameBase := strings.ReplaceAll(cleanResource, "/", ".")

	allowed := func(action string) bool {
		if apiOnly && (action == "create" || action == "edit") {
			return false
		}
		if len(opts.Only) > 0 {
			found := false
			for _, a := range opts.Only {
				if strings.EqualFold(strings.TrimSpace(a), action) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		for _, ex := range opts.Except {
			if strings.EqualFold(strings.TrimSpace(ex), action) {
				return false
			}
		}
		return true
	}

	routeNameFor := func(action string) string {
		if opts.Names != nil {
			if custom, ok := opts.Names[action]; ok {
				return custom
			}
		}
		return nameBase + "." + action
	}

	decorate := func(rb *RouteBuilder, action string, assignName bool) *RouteBuilder {
		if assignName {
			rb.Name(routeNameFor(action))
		}
		if len(opts.MiddlewareNames) > 0 {
			rb.MiddlewareNames(opts.MiddlewareNames...)
		}
		for p, expr := range opts.Where {
			rb.Where(p, expr)
		}
		rb.Meta("resource", cleanResource).Meta("action", action)
		return rb
	}

	var builders []*RouteBuilder
	if allowed("index") {
		builders = append(builders, decorate(g.Get(basePath, ctrl.Index, opts.Middleware...), "index", true))
	}
	if allowed("create") {
		builders = append(builders, decorate(g.Get(basePath+"/create", ctrl.Create, opts.Middleware...), "create", true))
	}
	if allowed("store") {
		builders = append(builders, decorate(g.Post(basePath, ctrl.Store, opts.Middleware...), "store", true))
	}
	if allowed("show") {
		builders = append(builders, decorate(g.Get(itemPath, ctrl.Show, opts.Middleware...), "show", true))
	}
	if allowed("edit") {
		builders = append(builders, decorate(g.Get(itemPath+"/edit", ctrl.Edit, opts.Middleware...), "edit", true))
	}
	if allowed("update") {
		builders = append(builders, decorate(g.Put(itemPath, ctrl.Update, opts.Middleware...), "update", true))
		builders = append(builders, decorate(g.Patch(itemPath, ctrl.Update, opts.Middleware...), "update", false))
	}
	if allowed("destroy") {
		builders = append(builders, decorate(g.Delete(itemPath, ctrl.Destroy, opts.Middleware...), "destroy", true))
	}
	return builders
}

func singularizeResourceName(s string) string {
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "ies") && len(s) > 3:
		return s[:len(s)-3] + "y"
	case (strings.HasSuffix(lower, "ses") || strings.HasSuffix(lower, "xes") || strings.HasSuffix(lower, "zes") || strings.HasSuffix(lower, "ches") || strings.HasSuffix(lower, "shes")) && len(s) > 3:
		return s[:len(s)-2]
	case strings.HasSuffix(lower, "s") && !strings.HasSuffix(lower, "ss") && len(s) > 1:
		return s[:len(s)-1]
	default:
		return s
	}
}

// ControllerGroup binds routes to named methods/actions from a controller action map.
type ControllerGroup struct {
	group   *Group
	actions map[string]http.HandlerFunc
}

// Controller scopes a block of route registrations to named controller actions.
func (rt *Router) Controller(actions map[string]http.HandlerFunc, fn func(c *ControllerGroup)) {
	rt.Group("").Controller(actions, fn)
}

// Controller scopes a block of route registrations within g to named controller actions.
func (g *Group) Controller(actions map[string]http.HandlerFunc, fn func(c *ControllerGroup)) {
	if fn == nil {
		return
	}
	fn(&ControllerGroup{group: g, actions: actions})
}

func (cg *ControllerGroup) resolve(action string) http.HandlerFunc {
	if cg.actions != nil {
		if fn, ok := cg.actions[action]; ok && fn != nil {
			return fn
		}
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, fmt.Sprintf("controller action %q not registered", action), http.StatusNotImplemented)
	}
}

func (cg *ControllerGroup) Get(pattern, action string, mw ...Middleware) *RouteBuilder {
	return cg.group.Get(pattern, cg.resolve(action), mw...).Meta("action", action)
}
func (cg *ControllerGroup) Post(pattern, action string, mw ...Middleware) *RouteBuilder {
	return cg.group.Post(pattern, cg.resolve(action), mw...).Meta("action", action)
}
func (cg *ControllerGroup) Put(pattern, action string, mw ...Middleware) *RouteBuilder {
	return cg.group.Put(pattern, cg.resolve(action), mw...).Meta("action", action)
}
func (cg *ControllerGroup) Patch(pattern, action string, mw ...Middleware) *RouteBuilder {
	return cg.group.Patch(pattern, cg.resolve(action), mw...).Meta("action", action)
}
func (cg *ControllerGroup) Delete(pattern, action string, mw ...Middleware) *RouteBuilder {
	return cg.group.Delete(pattern, cg.resolve(action), mw...).Meta("action", action)
}

// URL builds a path from a named route and even-length key/value pairs:
//
//	rt.URL("incidents.show", "projectID", "42", "incidentID", "9")
func (rt *Router) URL(name string, keyValues ...string) (string, error) {
	if len(keyValues)%2 != 0 {
		return "", errors.New("router: URL keyValues must have even length")
	}
	params := make(map[string]string, len(keyValues)/2)
	for i := 0; i < len(keyValues); i += 2 {
		params[keyValues[i]] = keyValues[i+1]
	}
	return rt.URLQuery(name, params, nil)
}

// MustURL builds a URL from a named route or panics if the route or parameters are invalid.
func (rt *Router) MustURL(name string, keyValues ...string) string {
	u, err := rt.URL(name, keyValues...)
	if err != nil {
		panic(err)
	}
	return u
}

// URLQuery builds a URL path (and optional query string) from a named route, parameter map, and query values.
func (rt *Router) URLQuery(name string, params map[string]string, query url.Values) (string, error) {
	rt.mu.RLock()
	entry, ok := rt.named[name]
	if !ok {
		rt.mu.RUnlock()
		return "", fmt.Errorf("router: named route %q not found", name)
	}
	segs := entry.segments
	defaults := entry.defaults
	constraints := entry.constraints
	trailing := entry.trailingSlash && rt.slashPolicy == SlashStrict
	rt.mu.RUnlock()

	if len(segs) == 0 {
		out := "/"
		if len(query) > 0 {
			out += "?" + query.Encode()
		}
		return out, nil
	}

	var b strings.Builder
	for _, seg := range segs {
		switch seg.kind {
		case segStatic:
			b.WriteByte('/')
			b.WriteString(seg.literal)
		case segParam:
			val, has := params[seg.paramName]
			if !has && defaults != nil {
				val, has = defaults[seg.paramName]
			}
			if !has || val == "" {
				return "", fmt.Errorf("router: missing param %q for route %q", seg.paramName, name)
			}
			if c, hasC := constraints[seg.paramName]; hasC && !c.matches(val) {
				return "", fmt.Errorf("%w: param %q=%q violates constraint %q on route %q", ErrParamType, seg.paramName, val, c.expr, name)
			}
			b.WriteByte('/')
			b.WriteString(url.PathEscape(val))
		case segWildcard:
			val, has := params[seg.paramName]
			if !has && defaults != nil {
				val, has = defaults[seg.paramName]
			}
			trimmed := strings.TrimPrefix(val, "/")
			if trimmed != "" {
				for _, part := range strings.Split(trimmed, "/") {
					b.WriteByte('/')
					b.WriteString(url.PathEscape(part))
				}
			}
		}
	}
	out := b.String()
	if out == "" {
		out = "/"
	} else if trailing && !strings.HasSuffix(out, "/") {
		out += "/"
	}
	if len(query) > 0 {
		out += "?" + query.Encode()
	}
	return out, nil
}

// Routes returns metadata snapshots for all explicitly registered HTTP routes (excluding synthetic mount wildcards).
func (rt *Router) Routes() []RouteInfo {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	out := make([]RouteInfo, 0, len(rt.routes))
	for _, r := range rt.routes {
		out = append(out, r.toRouteInfo())
	}
	return out
}

func (e *routeEntry) toRouteInfo() RouteInfo {
	var cs map[string]string
	if len(e.constraints) > 0 {
		cs = make(map[string]string, len(e.constraints))
		for k, v := range e.constraints {
			cs[k] = v.expr
		}
	}
	var defs map[string]string
	if len(e.defaults) > 0 {
		defs = make(map[string]string, len(e.defaults))
		for k, v := range e.defaults {
			defs[k] = v
		}
	}
	var meta map[string]any
	if len(e.meta) > 0 {
		meta = make(map[string]any, len(e.meta))
		for k, v := range e.meta {
			meta[k] = v
		}
	}
	pat := e.pattern
	if e.trailingSlash && pat != "/" {
		pat += "/"
	}
	return RouteInfo{
		Method:      e.method,
		Pattern:     pat,
		Name:        e.name,
		Domain:      e.domain,
		Version:     e.version,
		Constraints: cs,
		Defaults:    defs,
		Metadata:    meta,
	}
}

// Conflicts inspects all registered routes and returns human-readable descriptions of ambiguous/duplicate routes.
func (rt *Router) Conflicts() []string {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.conflictsLocked()
}

func (rt *Router) conflictsLocked() []string {
	seen := make(map[string]*routeEntry, len(rt.routes))
	var conflicts []string
	for _, e := range rt.routes {
		if e.isMount {
			continue
		}
		sig := e.structuralSignature(rt.slashPolicy == SlashStrict)
		if prev, exists := seen[sig]; exists {
			conflicts = append(conflicts, fmt.Sprintf(
				"%s %s (domain=%q version=%q) conflicts with earlier route %s",
				e.method, e.rawPattern, e.domain, e.version, prev.rawPattern,
			))
			continue
		}
		seen[sig] = e
	}
	return conflicts
}

func (e *routeEntry) structuralSignature(strictSlash bool) string {
	var b strings.Builder
	b.WriteString(e.method)
	b.WriteByte('|')
	if e.domainParsed != nil {
		for i, ds := range e.domainParsed.segments {
			if i > 0 {
				b.WriteByte('.')
			}
			if ds.kind == segStatic {
				b.WriteString(ds.literal)
			} else {
				b.WriteString("{*}")
			}
		}
	}
	b.WriteByte('|')
	b.WriteString(e.version)
	b.WriteByte('|')
	for _, seg := range e.segments {
		b.WriteByte('/')
		switch seg.kind {
		case segStatic:
			b.WriteString("S:")
			b.WriteString(seg.literal)
		case segParam:
			if c, ok := e.constraints[seg.paramName]; ok {
				b.WriteString("C:")
				b.WriteString(c.expr)
			} else {
				b.WriteString("P:*")
			}
		case segWildcard:
			b.WriteString("W:*")
		}
	}
	if strictSlash && e.trailingSlash {
		b.WriteString("/$")
	}
	return b.String()
}

// Validate checks pattern syntax, middleware alias resolution, duplicate route names, and route conflicts.
func (rt *Router) Validate() error {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.validateLocked()
}

func (rt *Router) validateLocked() error {
	if len(rt.patternErrors) > 0 {
		return fmt.Errorf("%w: %v", ErrInvalidPattern, rt.patternErrors[0])
	}
	if len(rt.duplicateNames) > 0 {
		return fmt.Errorf("%w: %q", ErrDuplicateRouteName, rt.duplicateNames[0])
	}
	for _, e := range rt.routes {
		if _, err := rt.resolveMiddlewareLocked(e.mwAliases); err != nil {
			return fmt.Errorf("route %s %s: %w", e.method, e.pattern, err)
		}
	}
	if conflicts := rt.conflictsLocked(); len(conflicts) > 0 {
		return fmt.Errorf("%w: %s", ErrRouteConflict, conflicts[0])
	}
	return nil
}

// Compile validates (when StrictConflictCheck is enabled) and atomically publishes the lock-free dispatch table.
func (rt *Router) Compile() error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.strictConflictCheck {
		if err := rt.validateLocked(); err != nil {
			return err
		}
	} else {
		if len(rt.patternErrors) > 0 {
			return fmt.Errorf("%w: %v", ErrInvalidPattern, rt.patternErrors[0])
		}
		for _, e := range rt.routes {
			if _, err := rt.resolveMiddlewareLocked(e.mwAliases); err != nil {
				return fmt.Errorf("route %s %s: %w", e.method, e.pattern, err)
			}
		}
	}
	comp := rt.buildCompiledLocked()
	rt.compiled.Store(comp)
	return nil
}

// MustCompile calls Validate and Compile, panicking if any validation or compilation error occurs.
func (rt *Router) MustCompile() *Router {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if err := rt.validateLocked(); err != nil {
		panic(err)
	}
	rt.compiled.Store(rt.buildCompiledLocked())
	return rt
}

func (rt *Router) ensureCompiled() *httpCompiled {
	if c := rt.compiled.Load(); c != nil {
		return c
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if c := rt.compiled.Load(); c != nil {
		return c
	}
	c := rt.buildCompiledLocked()
	rt.compiled.Store(c)
	return c
}

type paramKV struct {
	key string
	val string
}

func (c paramConstraint) matches(val string) bool {
	if c.fn != nil {
		return c.fn(val)
	}
	if c.re != nil {
		return c.re.MatchString(val)
	}
	return true
}

type compiledRoute struct {
	info          RouteInfo
	handler       http.Handler
	trailingSlash bool
	domain        *domainMatcher
	version       string
	defaults      map[string]string
	hasStaticOnly bool
	wildcardParam string
}

type paramEdge struct {
	paramName   string
	hasConstr   bool
	constraint  paramConstraint
	next        *radixNode
}

type radixNode struct {
	staticChildren      map[string]*radixNode
	constrainedParams   []*paramEdge
	unconstrainedParams []*paramEdge
	wildcardRoutes      []*compiledRoute
	routes              []*compiledRoute
}

type httpCompiled struct {
	staticByMethod map[string]map[string][]*compiledRoute
	treesByMethod  map[string]*radixNode
	methods        []string
	notFound       http.Handler
	methodNotAllow http.Handler
	fallback       http.Handler
}

func wrapChain(base http.Handler, mws ...[]Middleware) http.Handler {
	h := base
	for g := len(mws) - 1; g >= 0; g-- {
		slice := mws[g]
		for i := len(slice) - 1; i >= 0; i-- {
			if slice[i] != nil {
				h = slice[i](h)
			}
		}
	}
	return h
}

func (rt *Router) buildCompiledLocked() *httpCompiled {
	comp := &httpCompiled{
		staticByMethod: make(map[string]map[string][]*compiledRoute),
		treesByMethod:  make(map[string]*radixNode),
		notFound:       wrapChain(rt.notFoundHandler, rt.middlewares),
		methodNotAllow: wrapChain(rt.methodNotAllowedHandler, rt.middlewares),
	}
	if rt.fallbackHandler != nil {
		comp.fallback = wrapChain(rt.fallbackHandler, rt.middlewares, rt.fallbackMW)
	}

	methodSet := make(map[string]struct{})
	for _, e := range rt.routes {
		aliasMW, _ := rt.resolveMiddlewareLocked(e.mwAliases)
		chained := wrapChain(e.baseHandler, rt.middlewares, e.groupMW, aliasMW, e.routeMW)

		isStaticPath := true
		wildcardName := ""
		for _, seg := range e.segments {
			if seg.kind != segStatic {
				isStaticPath = false
			}
			if seg.kind == segWildcard {
				wildcardName = seg.paramName
			}
		}

		cr := &compiledRoute{
			info:          e.toRouteInfo(),
			handler:       chained,
			trailingSlash: e.trailingSlash,
			domain:        e.domainParsed,
			version:       e.version,
			defaults:      e.defaults,
			hasStaticOnly: isStaticPath && (e.domainParsed == nil || e.domainParsed.isStaticOnly()) && len(e.defaults) == 0,
			wildcardParam: wildcardName,
		}

		methodSet[e.method] = struct{}{}
		if isStaticPath {
			byPath, ok := comp.staticByMethod[e.method]
			if !ok {
				byPath = make(map[string][]*compiledRoute)
				comp.staticByMethod[e.method] = byPath
			}
			byPath[e.pattern] = append(byPath[e.pattern], cr)
			continue
		}

		root, ok := comp.treesByMethod[e.method]
		if !ok {
			root = &radixNode{}
			comp.treesByMethod[e.method] = root
		}
		insertIntoRadix(root, e.segments, e.constraints, cr)
	}

	comp.methods = make([]string, 0, len(methodSet))
	for m := range methodSet {
		comp.methods = append(comp.methods, m)
	}
	sort.Strings(comp.methods)
	return comp
}

func insertIntoRadix(root *radixNode, segs []parsedSegment, constraints map[string]paramConstraint, cr *compiledRoute) {
	curr := root
	for i, seg := range segs {
		switch seg.kind {
		case segStatic:
			if curr.staticChildren == nil {
				curr.staticChildren = make(map[string]*radixNode)
			}
			next, ok := curr.staticChildren[seg.literal]
			if !ok {
				next = &radixNode{}
				curr.staticChildren[seg.literal] = next
			}
			curr = next
		case segParam:
			c, hasC := constraints[seg.paramName]
			if hasC {
				var matchedEdge *paramEdge
				for _, edge := range curr.constrainedParams {
					if edge.paramName == seg.paramName && edge.constraint.expr == c.expr && edge.constraint.fn == nil && c.fn == nil {
						matchedEdge = edge
						break
					}
				}
				if matchedEdge == nil {
					matchedEdge = &paramEdge{
						paramName:  seg.paramName,
						hasConstr:  true,
						constraint: c,
						next:       &radixNode{},
					}
					curr.constrainedParams = append(curr.constrainedParams, matchedEdge)
				}
				curr = matchedEdge.next
			} else {
				var matchedEdge *paramEdge
				for _, edge := range curr.unconstrainedParams {
					if edge.paramName == seg.paramName {
						matchedEdge = edge
						break
					}
				}
				if matchedEdge == nil {
					matchedEdge = &paramEdge{
						paramName: seg.paramName,
						next:      &radixNode{},
					}
					curr.unconstrainedParams = append(curr.unconstrainedParams, matchedEdge)
				}
				curr = matchedEdge.next
			}
		case segWildcard:
			// Wildcard consumes remaining path segments (including 0 remaining segments when mounted).
			if i == len(segs)-1 {
				curr.wildcardRoutes = append(curr.wildcardRoutes, cr)
				return
			}
		}
	}
	curr.routes = append(curr.routes, cr)
}

// ServeHTTP dispatches an HTTP request with lock-free lookup, zero-split segment scanning,
// panic isolation, optional method spoofing, and request body size protection.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			rt.panicHandler(w, r, rec)
		}
	}()

	rawPath := r.URL.Path
	if rawPath == "" {
		rawPath = "/"
	}
	if strings.IndexByte(rawPath, 0) >= 0 || (r.URL.RawPath != "" && strings.Contains(strings.ToLower(r.URL.RawPath), "%00")) {
		http.Error(w, "400 bad request", http.StatusBadRequest)
		return
	}

	if rt.maxBodyBytes > 0 && r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, rt.maxBodyBytes)
	}

	method := r.Method
	if rt.enableMethodSpoofing && method == http.MethodPost {
		method = resolveSpoofedMethod(r)
	}

	comp := rt.ensureCompiled()

	hasTrailing := len(rawPath) > 1 && rawPath[len(rawPath)-1] == '/'
	useRawEscaped := r.URL.RawPath != ""
	lookupSource := rawPath
	if useRawEscaped {
		lookupSource = r.URL.RawPath
		hasTrailing = len(lookupSource) > 1 && lookupSource[len(lookupSource)-1] == '/'
	}
	normPath := trimTrailingSlashFast(lookupSource)

	var stackBuf [8]paramKV
	kvs := stackBuf[:0]

	matched, matchedKVs := rt.matchMethod(comp, method, normPath, hasTrailing, useRawEscaped, r, kvs)
	if matched == nil && method == http.MethodHead {
		matched, matchedKVs = rt.matchMethod(comp, http.MethodGet, normPath, hasTrailing, useRawEscaped, r, kvs[:0])
	}

	if matched != nil {
		if len(matchedKVs) > 0 || len(matched.defaults) > 0 || rt.recordRouteInfo {
			r = attachRouteContext(r, matched, matchedKVs, rt.recordRouteInfo, rt.disableContextParams)
		}
		matched.handler.ServeHTTP(w, r)
		return
	}

	// Trailing-slash redirect policy (301 for GET/HEAD, 308 for stateful methods).
	if rt.slashPolicy == SlashRedirect && rawPath != "/" {
		altMatch, _ := rt.matchMethod(comp, method, normPath, !hasTrailing, useRawEscaped, r, kvs[:0])
		if altMatch == nil && method == http.MethodHead {
			altMatch, _ = rt.matchMethod(comp, http.MethodGet, normPath, !hasTrailing, useRawEscaped, r, kvs[:0])
		}
		if altMatch != nil {
			target := normPath
			if !hasTrailing {
				target = normPath + "/"
			}
			target = sanitizeRedirectTarget(target)
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			code := http.StatusPermanentRedirect
			if method == http.MethodGet || method == http.MethodHead {
				code = http.StatusMovedPermanently
			}
			http.Redirect(w, r, target, code)
			return
		}
	}

	// Cold path: check if another HTTP method matches to return accurate 405 Allow header.
	var allowed []string
	hasGet := false
	hasHead := false
	for _, candidateMethod := range comp.methods {
		if candidateMethod == method {
			continue
		}
		if m, _ := rt.matchMethod(comp, candidateMethod, normPath, hasTrailing, useRawEscaped, r, kvs[:0]); m != nil {
			allowed = append(allowed, candidateMethod)
			if candidateMethod == http.MethodGet {
				hasGet = true
			}
			if candidateMethod == http.MethodHead {
				hasHead = true
			}
		}
	}
	if len(allowed) > 0 {
		if hasGet && !hasHead && method != http.MethodHead {
			allowed = append(allowed, http.MethodHead)
			sort.Strings(allowed)
		}
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		comp.methodNotAllow.ServeHTTP(w, r)
		return
	}

	if comp.fallback != nil {
		comp.fallback.ServeHTTP(w, r)
		return
	}
	comp.notFound.ServeHTTP(w, r)
}

func attachRouteContext(r *http.Request, matched *compiledRoute, kvs []paramKV, recordInfo, disableCtxParams bool) *http.Request {
	for k, v := range matched.defaults {
		r.SetPathValue(k, v)
	}
	for _, kv := range kvs {
		r.SetPathValue(kv.key, kv.val)
	}
	if disableCtxParams && !recordInfo {
		return r
	}
	rc := &routeContext{
		Context:  r.Context(),
		defaults: matched.defaults,
	}
	if recordInfo {
		rc.info = &matched.info
	}
	if len(kvs) <= len(rc.inline) {
		rc.inlineN = copy(rc.inline[:], kvs)
	} else {
		rc.inlineN = copy(rc.inline[:], kvs[:len(rc.inline)])
		rc.overflow = append([]paramKV(nil), kvs[len(rc.inline):]...)
	}
	return r.WithContext(rc)
}

func (rt *Router) matchMethod(
	comp *httpCompiled,
	method string,
	normPath string,
	hasTrailing bool,
	useRawEscaped bool,
	r *http.Request,
	kvs []paramKV,
) (*compiledRoute, []paramKV) {
	// 1. O(1) static route lookup (only when no raw percent-encoding ambiguity exists).
	if !useRawEscaped {
		if byPath, ok := comp.staticByMethod[method]; ok {
			if candidates, exists := byPath[normPath]; exists {
				if cr, outKVs := rt.selectCandidate(candidates, hasTrailing, r, kvs); cr != nil {
					return cr, outKVs
				}
			}
		}
	} else {
		// Unescape static path safely if no encoded slash exists; if %2F exists, static multi-segment routes must NOT match!
		if !containsEncodedSlash(normPath) {
			if unescaped, err := url.PathUnescape(normPath); err == nil {
				if byPath, ok := comp.staticByMethod[method]; ok {
					if candidates, exists := byPath[unescaped]; exists {
						if cr, outKVs := rt.selectCandidate(candidates, hasTrailing, r, kvs); cr != nil {
							return cr, outKVs
						}
					}
				}
			}
		}
	}

	// 2. Segment radix tree traversal with deterministic precedence & backtracking.
	root, ok := comp.treesByMethod[method]
	if !ok {
		return nil, kvs
	}
	pos := 0
	if len(normPath) > 0 && normPath[0] == '/' {
		pos = 1
	}
	return rt.walkRadix(root, normPath, pos, hasTrailing, useRawEscaped, r, kvs)
}

func (rt *Router) walkRadix(
	node *radixNode,
	path string,
	pos int,
	hasTrailing bool,
	useRawEscaped bool,
	r *http.Request,
	kvs []paramKV,
) (*compiledRoute, []paramKV) {
	if pos >= len(path) {
		if len(node.routes) > 0 {
			if cr, outKVs := rt.selectCandidate(node.routes, hasTrailing, r, kvs); cr != nil {
				return cr, outKVs
			}
		}
		if len(node.wildcardRoutes) > 0 {
			for _, wc := range node.wildcardRoutes {
				trial := kvs
				if wc.wildcardParam != "" {
					trial = append(trial, paramKV{key: wc.wildcardParam, val: ""})
				}
				if cr, outKVs := rt.selectSingleCandidate(wc, hasTrailing, r, trial); cr != nil {
					return cr, outKVs
				}
			}
		}
		return nil, kvs
	}

	// Scan next non-empty segment without allocating a slice.
	segStart := pos
	for segStart < len(path) && path[segStart] == '/' {
		segStart++
	}
	if segStart >= len(path) {
		return rt.walkRadix(node, path, len(path), hasTrailing, useRawEscaped, r, kvs)
	}
	segEnd := segStart
	for segEnd < len(path) && path[segEnd] != '/' {
		segEnd++
	}
	rawSeg := path[segStart:segEnd]
	segVal := rawSeg
	if useRawEscaped {
		unesc, err := url.PathUnescape(rawSeg)
		if err != nil || strings.IndexByte(unesc, 0) >= 0 {
			return nil, kvs
		}
		segVal = unesc
	}
	nextPos := segEnd
	if nextPos < len(path) && path[nextPos] == '/' {
		nextPos++
	}

	// Precedence 1: Exact static segment match (only if segment did not hide an encoded slash %2F).
	if (!useRawEscaped || !containsEncodedSlash(rawSeg)) && node.staticChildren != nil {
		if child, ok := node.staticChildren[segVal]; ok {
			if cr, outKVs := rt.walkRadix(child, path, nextPos, hasTrailing, useRawEscaped, r, kvs); cr != nil {
				return cr, outKVs
			}
		}
	}

	// Precedence 2: Constrained dynamic parameters.
	baseLen := len(kvs)
	for _, edge := range node.constrainedParams {
		if edge.constraint.matches(segVal) {
			trial := append(kvs[:baseLen], paramKV{key: edge.paramName, val: segVal})
			if cr, outKVs := rt.walkRadix(edge.next, path, nextPos, hasTrailing, useRawEscaped, r, trial); cr != nil {
				return cr, outKVs
			}
		}
	}

	// Precedence 3: Unconstrained dynamic parameters.
	for _, edge := range node.unconstrainedParams {
		trial := append(kvs[:baseLen], paramKV{key: edge.paramName, val: segVal})
		if cr, outKVs := rt.walkRadix(edge.next, path, nextPos, hasTrailing, useRawEscaped, r, trial); cr != nil {
			return cr, outKVs
		}
	}

	// Precedence 4: Catch-all wildcard (*filepath or {filepath...}).
	if len(node.wildcardRoutes) > 0 {
		remainder := path[segStart:]
		if useRawEscaped {
			unesc, err := url.PathUnescape(remainder)
			if err != nil || strings.IndexByte(unesc, 0) >= 0 {
				return nil, kvs
			}
			remainder = unesc
		}
		if hasWildcardDotTraversal(remainder) {
			return nil, kvs
		}
		for _, wc := range node.wildcardRoutes {
			trial := kvs[:baseLen]
			if wc.wildcardParam != "" {
				trial = append(trial, paramKV{key: wc.wildcardParam, val: remainder})
			}
			if cr, outKVs := rt.selectSingleCandidate(wc, hasTrailing, r, trial); cr != nil {
				return cr, outKVs
			}
		}
	}

	return nil, kvs[:baseLen]
}

func (rt *Router) selectCandidate(candidates []*compiledRoute, hasTrailing bool, r *http.Request, kvs []paramKV) (*compiledRoute, []paramKV) {
	baseLen := len(kvs)
	for _, cr := range candidates {
		if matched, outKVs := rt.selectSingleCandidate(cr, hasTrailing, r, kvs[:baseLen]); matched != nil {
			return matched, outKVs
		}
	}
	return nil, kvs[:baseLen]
}

func (rt *Router) selectSingleCandidate(cr *compiledRoute, hasTrailing bool, r *http.Request, kvs []paramKV) (*compiledRoute, []paramKV) {
	if (rt.slashPolicy == SlashStrict || rt.slashPolicy == SlashRedirect) && cr.trailingSlash != hasTrailing {
		return nil, kvs
	}
	if cr.version != "" {
		reqVer := extractRequestVersion(r, rt.versionHeader)
		if !strings.EqualFold(reqVer, cr.version) {
			return nil, kvs
		}
	}
	if cr.domain != nil {
		host := stripHostPort(r.Host)
		outKVs, ok := cr.domain.match(host, kvs)
		if !ok {
			return nil, kvs
		}
		return cr, outKVs
	}
	return cr, kvs
}

func extractRequestVersion(r *http.Request, versionHeader string) string {
	if v := strings.TrimSpace(r.Header.Get(versionHeader)); v != "" {
		return v
	}
	// Check Accept header vendor parameter: e.g. "application/json; version=v2"
	accept := r.Header.Get("Accept")
	if idx := strings.Index(accept, "version="); idx >= 0 {
		rest := accept[idx+len("version="):]
		end := strings.IndexAny(rest, ";, ")
		if end >= 0 {
			rest = rest[:end]
		}
		return strings.Trim(rest, `"`)
	}
	return ""
}

func stripHostPort(hostport string) string {
	if hostport == "" {
		return ""
	}
	if strings.IndexByte(hostport, ':') >= 0 {
		if h, _, err := net.SplitHostPort(hostport); err == nil {
			return strings.ToLower(h)
		}
	}
	return strings.ToLower(hostport)
}

func containsEncodedSlash(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '%' && s[i+1] == '2' && (s[i+2] == 'f' || s[i+2] == 'F') {
			return true
		}
	}
	return false
}

func hasWildcardDotTraversal(s string) bool {
	for start := 0; start < len(s); {
		end := strings.IndexByte(s[start:], '/')
		var seg string
		if end < 0 {
			seg = s[start:]
			start = len(s)
		} else {
			seg = s[start : start+end]
			start += end + 1
		}
		if seg == ".." {
			return true
		}
	}
	return false
}

func trimTrailingSlashFast(p string) string {
	if len(p) <= 1 {
		if p == "" {
			return "/"
		}
		return p
	}
	end := len(p)
	for end > 1 && p[end-1] == '/' {
		end--
	}
	if p[0] != '/' {
		return "/" + p[:end]
	}
	return p[:end]
}

func resolveSpoofedMethod(r *http.Request) string {
	if override := strings.ToUpper(strings.TrimSpace(r.Header.Get("X-HTTP-Method-Override"))); isSpoofableMethod(override) {
		return override
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err == nil {
			if m := strings.ToUpper(strings.TrimSpace(r.FormValue("_method"))); isSpoofableMethod(m) {
				return m
			}
		}
	}
	return http.MethodPost
}

func isSpoofableMethod(m string) bool {
	return m == http.MethodPut || m == http.MethodPatch || m == http.MethodDelete
}

func normalizePattern(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
		if p == "" {
			return "/"
		}
	}
	return p
}

func normalizeGroupPrefix(p string) string {
	clean := normalizePattern(p)
	if clean == "/" {
		return ""
	}
	return clean
}

func joinGroupPatterns(prefix, pattern string) string {
	rawTrim := strings.TrimSpace(pattern)
	hasTrailing := len(rawTrim) > 1 && strings.HasSuffix(rawTrim, "/")
	base := normalizePattern(prefix + "/" + rawTrim)
	if hasTrailing && base != "/" {
		return base + "/"
	}
	return base
}

func compileAnchoredRegex(expr string) (*regexp.Regexp, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, errors.New("empty constraint regex")
	}
	anchored := trimmed
	if !strings.HasPrefix(anchored, "^") {
		anchored = "^(?:" + anchored + ")"
	}
	if !strings.HasSuffix(anchored, "$") {
		anchored = anchored + "$"
	}
	return regexp.Compile(anchored)
}

func parsePatternSegments(normPattern string) ([]parsedSegment, map[string]string, error) {
	if normPattern == "" || normPattern == "/" {
		return nil, nil, nil
	}
	trimmed := strings.TrimPrefix(normPattern, "/")
	parts := strings.Split(trimmed, "/")
	segs := make([]parsedSegment, 0, len(parts))
	var inline map[string]string
	seenParams := make(map[string]struct{})

	for i, part := range parts {
		if part == "" {
			continue
		}
		// Colon parameter ":id"
		if strings.HasPrefix(part, ":") {
			name := part[1:]
			if name == "" || strings.ContainsAny(name, ":{}/") {
				return nil, nil, fmt.Errorf("invalid parameter segment %q", part)
			}
			if _, dup := seenParams[name]; dup {
				return nil, nil, fmt.Errorf("duplicate parameter %q in pattern %q", name, normPattern)
			}
			seenParams[name] = struct{}{}
			segs = append(segs, parsedSegment{kind: segParam, paramName: name})
			continue
		}
		// Star catch-all "*filepath"
		if strings.HasPrefix(part, "*") {
			if i != len(parts)-1 {
				return nil, nil, fmt.Errorf("wildcard %q must be the final segment in %q", part, normPattern)
			}
			name := part[1:]
			if name == "" {
				name = "wildcard"
			}
			segs = append(segs, parsedSegment{kind: segWildcard, paramName: name})
			continue
		}
		// Brace parameter "{id}", "{id:[0-9]+}", or Go 1.22 catch-all "{filepath...}"
		if strings.HasPrefix(part, "{") || strings.HasSuffix(part, "}") {
			if !strings.HasPrefix(part, "{") || !strings.HasSuffix(part, "}") || len(part) < 3 {
				return nil, nil, fmt.Errorf("unbalanced brace segment %q in %q", part, normPattern)
			}
			inner := part[1 : len(part)-1]
			if strings.HasSuffix(inner, "...") {
				if i != len(parts)-1 {
					return nil, nil, fmt.Errorf("catch-all %q must be the final segment in %q", part, normPattern)
				}
				name := strings.TrimSuffix(inner, "...")
				if name == "" {
					name = "wildcard"
				}
				segs = append(segs, parsedSegment{kind: segWildcard, paramName: name})
				continue
			}
			paramName := inner
			regexExpr := ""
			if colonIdx := strings.IndexByte(inner, ':'); colonIdx >= 0 {
				paramName = inner[:colonIdx]
				regexExpr = inner[colonIdx+1:]
			}
			if paramName == "" {
				return nil, nil, fmt.Errorf("empty brace parameter name in %q", part)
			}
			if _, dup := seenParams[paramName]; dup {
				return nil, nil, fmt.Errorf("duplicate parameter %q in pattern %q", paramName, normPattern)
			}
			seenParams[paramName] = struct{}{}
			if regexExpr != "" {
				if inline == nil {
					inline = make(map[string]string)
				}
				inline[paramName] = regexExpr
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: paramName, inlineExpr: regexExpr})
			continue
		}
		segs = append(segs, parsedSegment{kind: segStatic, literal: part})
	}
	return segs, inline, nil
}

func parseDomainPattern(domain string) (*domainMatcher, error) {
	parts := strings.Split(domain, ".")
	segs := make([]parsedSegment, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("empty label in domain pattern %q", domain)
		}
		if strings.HasPrefix(p, ":") {
			name := p[1:]
			if name == "" {
				return nil, fmt.Errorf("empty domain param in %q", domain)
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: name})
			continue
		}
		if strings.HasPrefix(p, "{") || strings.HasSuffix(p, "}") {
			if !strings.HasPrefix(p, "{") || !strings.HasSuffix(p, "}") || len(p) < 3 {
				return nil, fmt.Errorf("invalid domain brace label %q", p)
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: p[1 : len(p)-1]})
			continue
		}
		segs = append(segs, parsedSegment{kind: segStatic, literal: p})
	}
	return &domainMatcher{raw: domain, segments: segs}, nil
}

func (dm *domainMatcher) isStaticOnly() bool {
	for _, s := range dm.segments {
		if s.kind != segStatic {
			return false
		}
	}
	return true
}

func (dm *domainMatcher) match(host string, kvs []paramKV) ([]paramKV, bool) {
	if host == "" {
		return kvs, false
	}
	baseLen := len(kvs)
	pos := 0
	for i, seg := range dm.segments {
		if pos >= len(host) {
			return kvs[:baseLen], false
		}
		dot := strings.IndexByte(host[pos:], '.')
		var label string
		if dot < 0 {
			if i != len(dm.segments)-1 {
				return kvs[:baseLen], false
			}
			label = host[pos:]
			pos = len(host)
		} else {
			if i == len(dm.segments)-1 {
				return kvs[:baseLen], false
			}
			label = host[pos : pos+dot]
			pos += dot + 1
		}
		if label == "" {
			return kvs[:baseLen], false
		}
		if seg.kind == segStatic {
			if label != seg.literal {
				return kvs[:baseLen], false
			}
		} else {
			kvs = append(kvs, paramKV{key: seg.paramName, val: label})
		}
	}
	if pos != len(host) {
		return kvs[:baseLen], false
	}
	return kvs, true
}

// JSON serializes v as UTF-8 JSON with the given HTTP status code.
func JSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	return enc.Encode(v)
}

// ProblemDetails implements RFC 9457 Problem Details for HTTP APIs.
type ProblemDetails struct {
	Type     string              `json:"type"`
	Title    string              `json:"title"`
	Status   int                 `json:"status"`
	Detail   string              `json:"detail,omitempty"`
	Instance string              `json:"instance,omitempty"`
	Errors   map[string][]string `json:"errors,omitempty"`
}

// WriteProblem writes an RFC 9457 application/problem+json response.
func WriteProblem(w http.ResponseWriter, r *http.Request, p ProblemDetails) error {
	if p.Status == 0 {
		p.Status = http.StatusBadRequest
	}
	if p.Type == "" {
		p.Type = "about:blank"
	}
	if p.Title == "" {
		p.Title = http.StatusText(p.Status)
	}
	if p.Instance == "" && r != nil && r.URL != nil {
		p.Instance = r.URL.Path
	}
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(p.Status)
	return json.NewEncoder(w).Encode(p)
}

// TimeoutMiddleware attaches a context deadline d to incoming HTTP requests.
func TimeoutMiddleware(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if d <= 0 {
				next.ServeHTTP(w, r)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

