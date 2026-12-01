// Package router implements rawgo-routes: RawGo's zero-dependency HTTP routing
// and transport-agnostic message dispatch primitive.
//
// It preserves first-class native Go net/http interoperability (http.Handler,
// http.HandlerFunc, http.ServeMux, http.Request.PathValue, http.ResponseController,
// context.Context) while offering expressive route groups, parameter constraints,
// host- and version-aware routing, named routes with safe reverse URL generation,
// deterministic conflict detection, commitment-aware error/panic handling,
// low-cardinality observation hooks, and a pure zero-I/O Dispatcher[M] for
// application-defined WebSocket, framed TCP, and decoded UDP messages.
//
// Importing this package starts no goroutines, opens no network listeners, and
// registers no global state.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Sentinel errors returned by route validation, compilation, lookup, and parameter helpers.
var (
	ErrRouteConflict      = errors.New("router: conflicting route registration")
	ErrDuplicateRouteName = errors.New("router: duplicate route name")
	ErrInvalidPattern     = errors.New("router: invalid route pattern")
	ErrInvalidMethod      = errors.New("router: invalid HTTP method")
	ErrRouteNotFound      = errors.New("router: named route not found")
	ErrUnknownMiddleware  = errors.New("router: unknown middleware alias or group")
	ErrParamMissing       = errors.New("router: route parameter not found")
	ErrParamType          = errors.New("router: invalid route parameter format")
)

const methodMountAny = "*"

// SlashPolicy controls how trailing slashes (and repeated slashes on SlashRedirect)
// in HTTP request paths are handled.
type SlashPolicy int

const (
	// SlashNormalize treats "/users" and "/users/" equivalently without redirecting (default).
	// Interior repeated slashes ("/users//42") are never silently collapsed.
	SlashNormalize SlashPolicy = iota
	// SlashStrict requires the request's trailing slash to match the registered pattern exactly.
	SlashStrict
	// SlashRedirect issues a safe 301 (GET/HEAD) or 308 (other methods) redirect when the
	// canonical single-slash or opposite trailing-slash form matches a registered route.
	SlashRedirect
)

// Middleware wraps an http.Handler with cross-cutting behavior.
// Defined as a type alias to standard func(http.Handler) http.Handler for zero-cast
// interoperability with all standard-library and third-party Go HTTP middleware.
type Middleware = func(http.Handler) http.Handler

// Params holds extracted URL path and domain parameters for a request or message.
type Params map[string]string

type ctxKey int

const (
	paramsCtxKey       ctxKey = 1
	routeCtxKey        ctxKey = 2
	paramsRouteCtxKey  ctxKey = 3
	mountPrefixCtxKey  ctxKey = 4
	routeInfoPtrCtxKey ctxKey = 6
)

type paramKV struct {
	key string
	val string
}

type routeContext struct {
	context.Context
	inline   [4]paramKV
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
		case routeInfoPtrCtxKey:
			return rc.info
		case routeCtxKey:
			if rc.info != nil {
				return *rc.info
			}
		}
	}
	return rc.Context.Value(key)
}

// ParamsFromContext returns a fresh copy of all route path and domain parameters in ctx.
// Callers may retain or mutate the returned map freely across goroutines.
func ParamsFromContext(ctx context.Context) Params {
	if ctx == nil {
		return nil
	}
	if p, ok := ctx.Value(paramsCtxKey).(Params); ok {
		return p
	}
	return nil
}

// MatchedRouteFromContext returns metadata about the matched HTTP route when
// Options.RecordMatchedRouteInfo is enabled (or inside route-aware middleware).
func MatchedRouteFromContext(ctx context.Context) (RouteInfo, bool) {
	if ctx == nil {
		return RouteInfo{}, false
	}
	if rc, ok := ctx.(*routeContext); ok {
		if rc.info != nil {
			return *rc.info, true
		}
	}
	if infoPtr, ok := ctx.Value(routeInfoPtrCtxKey).(*RouteInfo); ok && infoPtr != nil {
		return *infoPtr, true
	}
	if info, ok := ctx.Value(routeCtxKey).(RouteInfo); ok {
		return info, true
	}
	return RouteInfo{}, false
}

// LookupParam retrieves a named path or domain parameter from r and reports whether it was present.
// When DisableContextParams is false (default), LookupParam distinguishes an empty string parameter
// (e.g. an empty catch-all suffix) from a missing parameter name.
func LookupParam(r *http.Request, name string) (string, bool) {
	if r == nil || name == "" {
		return "", false
	}
	ctx := r.Context()
	if rc, ok := ctx.Value(paramsRouteCtxKey).(*routeContext); ok {
		if v, found := rc.lookup(name); found {
			return v, true
		}
	}
	if v := r.PathValue(name); v != "" {
		return v, true
	}
	if p, ok := ctx.Value(paramsCtxKey).(Params); ok && p != nil {
		v, found := p[name]
		return v, found
	}
	return "", false
}

// Param retrieves a named path or domain parameter from r.
// It checks native Go r.PathValue(name) first for zero-overhead interoperability,
// falling back to rawgo-routes context parameters when needed.
func Param(r *http.Request, name string) string {
	if r == nil || name == "" {
		return ""
	}
	if v := r.PathValue(name); v != "" {
		return v
	}
	v, _ := LookupParam(r, name)
	return v
}

// ParamInt parses a named route parameter as an int.
func ParamInt(r *http.Request, name string) (int, error) {
	raw, ok := LookupParam(r, name)
	if !ok || raw == "" {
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
	raw, ok := LookupParam(r, name)
	if !ok || raw == "" {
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
	raw, ok := LookupParam(r, name)
	if !ok || raw == "" {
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
	raw, ok := LookupParam(r, name)
	if !ok || raw == "" {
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
	raw, ok := LookupParam(r, name)
	if !ok || raw == "" {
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

// RouteInfo describes a registered HTTP route for programmatic introspection, policy hooks, and diagnostics.
// Calling Router.Routes() never exposes a network endpoint automatically.
type RouteInfo struct {
	ID          string            `json:"id"`
	Method      string            `json:"method"`
	Pattern     string            `json:"pattern"`
	Name        string            `json:"name,omitempty"`
	Domain      string            `json:"domain,omitempty"`
	Version     string            `json:"version,omitempty"`
	IsMount     bool              `json:"is_mount,omitempty"`
	IsDefault   bool              `json:"is_default,omitempty"`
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

func (c paramConstraint) matches(val string) bool {
	if c.fn != nil {
		return c.fn(val)
	}
	if c.re != nil {
		return c.re.MatchString(val)
	}
	return true
}

type domainMatcher struct {
	raw         string
	isIPv6      bool
	segments    []parsedSegment
	specificity int
}

type routeEntry struct {
	id            int
	method        string
	rawPattern    string
	pattern       string
	trailingSlash bool
	segments      []parsedSegment
	paramSet      map[string]struct{}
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
	isMountHelper bool
	isDefault     bool
	invalid       bool
}

// Options configures an HTTP Router instance.
type Options struct {
	MaxBodyBytes             int64 // Request body cap via http.MaxBytesReader (default 10 MiB unless DisableBodyLimit is true)
	DisableBodyLimit         bool  // Disables Router-applied MaxBytesReader when the surrounding server enforces body limits
	MaxPatternBytes          int   // Maximum route pattern byte length (default 512)
	MaxPatternSegments       int   // Maximum path segments per route pattern (default 32)
	MaxParamsPerRoute        int   // Maximum path + domain parameters per route (default 16)
	MaxRequestPathBytes      int   // Maximum incoming request path byte length (default 8192 -> 414 URI Too Long)
	EnableMethodSpoofing     bool  // Allows POST _method / X-HTTP-Method-Override -> PUT/PATCH/DELETE (default true on New())
	SlashPolicy              SlashPolicy
	StrictConflictCheck      bool // Deprecated no-op alias: conflict detection is now enabled by default unless AllowRouteOverwrite is true
	AllowRouteOverwrite      bool // Permits ambiguous/duplicate route registrations instead of failing Compile/Validate with ErrRouteConflict
	DisableAutoOptions       bool // Disables automatic 204 + Allow responses for unhandled OPTIONS requests
	RejectEncodedSlashes     bool // Rejects %2F / %2f in request paths with 400 Bad Request
	RejectEncodedBackslashes bool // Rejects %5C / %5c in request paths with 400 Bad Request
	RequireValidUTF8Path     bool // Rejects invalid UTF-8 byte sequences in request paths with 400 Bad Request
	TrustedHostPolicy        TrustedHostPolicy
	VersionHeader            string // Header checked for route Versioning (default: "X-API-Version")
	RecordMatchedRouteInfo   bool   // Populates MatchedRouteFromContext for all matched routes
	DisableContextParams     bool   // Populates only r.SetPathValue (skipping context.Context clone) when true
	DisablePanicRecovery     bool   // Propagates handler panics to caller instead of recovering
	NotFoundHandler          http.Handler
	MethodNotAllowedHandler  http.Handler
	ErrorHandler             HTTPErrorHandler
	PanicHandler             func(w http.ResponseWriter, r *http.Request, recovered any)
	PanicRecovery            PanicRecoveryFunc
	Observer                 func(RouteEvent)
}

// Router dispatches HTTP requests using a lock-free compiled static + segment-radix dispatch table.
// Concurrent ServeHTTP calls are lock-free; route mutations compile and swap immutable snapshots atomically.
type Router struct {
	mu                       sync.RWMutex
	routes                   []*routeEntry
	named                    map[string]*routeEntry
	duplicateNames           []string
	patternErrors            []error
	middlewares              []Middleware
	mwAliases                map[string]Middleware
	mwGroups                 map[string][]Middleware
	fallbackHandler          http.Handler
	fallbackMW               []Middleware
	maxBodyBytes             int64
	disableBodyLimit         bool
	maxPatternBytes          int
	maxPatternSegments       int
	maxParamsPerRoute        int
	maxRequestPathBytes      int
	enableMethodSpoofing     bool
	slashPolicy              SlashPolicy
	allowRouteOverwrite      bool
	disableAutoOptions       bool
	rejectEncodedSlashes     bool
	rejectEncodedBackslashes bool
	requireValidUTF8Path     bool
	trustedHostPolicy        TrustedHostPolicy
	versionHeader            string
	recordRouteInfo          bool
	disableContextParams     bool
	disablePanicRecovery     bool
	notFoundHandler          http.Handler
	methodNotAllowedHandler  http.Handler
	errorHandler             HTTPErrorHandler
	panicRecovery            PanicRecoveryFunc
	observer                 func(RouteEvent)

	compiled atomic.Pointer[httpCompiled]
}

// New constructs an HTTP Router. With zero arguments, New enables 10 MiB request-body protection,
// HTML form _method spoofing, automatic OPTIONS Allow discovery (without CORS), conflict checking,
// and commitment-aware panic recovery.
func New(opts ...Options) *Router {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	} else {
		o.EnableMethodSpoofing = true
	}
	if !o.DisableBodyLimit && o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = 10 << 20 // 10 MiB default
	}
	if o.MaxPatternBytes <= 0 {
		o.MaxPatternBytes = DefaultMaxPatternBytes
	}
	if o.MaxPatternSegments <= 0 {
		o.MaxPatternSegments = DefaultMaxPatternSegments
	}
	if o.MaxParamsPerRoute <= 0 {
		o.MaxParamsPerRoute = DefaultMaxParamsPerRoute
	}
	if o.MaxRequestPathBytes <= 0 {
		o.MaxRequestPathBytes = DefaultMaxRequestPathBytes
	}
	verHdr := strings.TrimSpace(o.VersionHeader)
	if verHdr == "" {
		verHdr = "X-API-Version"
	}
	nf := o.NotFoundHandler
	if nf == nil {
		nf = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "404 page not found", http.StatusNotFound)
		})
	}
	mna := o.MethodNotAllowedHandler
	if mna == nil {
		mna = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "405 method not allowed", http.StatusMethodNotAllowed)
		})
	}
	errHandler := o.ErrorHandler
	if errHandler == nil {
		errHandler = defaultHTTPErrorHandler
	}
	var pr PanicRecoveryFunc
	switch {
	case o.PanicRecovery != nil:
		pr = o.PanicRecovery
	case o.PanicHandler != nil:
		legacy := o.PanicHandler
		pr = func(w http.ResponseWriter, r *http.Request, recovered any, committed bool) {
			if !committed {
				legacy(w, r, recovered)
			}
		}
	default:
		pr = func(w http.ResponseWriter, _ *http.Request, _ any, committed bool) {
			if !committed {
				http.Error(w, "500 internal server error", http.StatusInternalServerError)
			}
		}
	}

	thp := TrustedHostPolicy{
		TrustedProxies: append([]netip.Prefix(nil), o.TrustedHostPolicy.TrustedProxies...),
		TrustFunc:      o.TrustedHostPolicy.TrustFunc,
	}

	return &Router{
		named:                    make(map[string]*routeEntry),
		mwAliases:                make(map[string]Middleware),
		mwGroups:                 make(map[string][]Middleware),
		maxBodyBytes:             o.MaxBodyBytes,
		disableBodyLimit:         o.DisableBodyLimit,
		maxPatternBytes:          o.MaxPatternBytes,
		maxPatternSegments:       o.MaxPatternSegments,
		maxParamsPerRoute:        o.MaxParamsPerRoute,
		maxRequestPathBytes:      o.MaxRequestPathBytes,
		enableMethodSpoofing:     o.EnableMethodSpoofing,
		slashPolicy:              o.SlashPolicy,
		allowRouteOverwrite:      o.AllowRouteOverwrite,
		disableAutoOptions:       o.DisableAutoOptions,
		rejectEncodedSlashes:     o.RejectEncodedSlashes,
		rejectEncodedBackslashes: o.RejectEncodedBackslashes,
		requireValidUTF8Path:     o.RequireValidUTF8Path,
		trustedHostPolicy:        thp,
		versionHeader:            verHdr,
		recordRouteInfo:          o.RecordMatchedRouteInfo,
		disableContextParams:     o.DisableContextParams,
		disablePanicRecovery:     o.DisablePanicRecovery,
		notFoundHandler:          nf,
		methodNotAllowedHandler:  mna,
		errorHandler:             errHandler,
		panicRecovery:            pr,
		observer:                 o.Observer,
	}
}

func defaultHTTPErrorHandler(w http.ResponseWriter, _ *http.Request, err error, committed bool) {
	if err == nil || committed {
		return
	}
	status := http.StatusInternalServerError
	var sc StatusCoder
	if errors.As(err, &sc) {
		if code := sc.StatusCode(); code >= 400 && code <= 599 {
			status = code
		}
	}
	msg := http.StatusText(status)
	if msg == "" {
		msg = "error"
	}
	http.Error(w, msg, status)
}

func (rt *Router) invalidateCompiled() {
	rt.compiled.Store(nil)
}

// AdaptError converts an ErrorHandlerFunc into a standard net/http.HandlerFunc using
// Router's configured ErrorHandler and commitment tracking.
//
// If fn writes headers, body bytes, flushes a stream, or hijacks the connection before
// returning a non-nil error, ErrorHandler is called with committed=true and default
// error handling never writes duplicate headers or response envelopes.
func (rt *Router) AdaptError(fn ErrorHandlerFunc) http.HandlerFunc {
	if fn == nil {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if existing, ok := w.(trackedWriter); ok {
			err := fn(existing, r)
			if err != nil {
				rt.errorHandler(existing, r, err, existing.core().isCommitted())
			}
			return
		}
		tw, c := acquireResponseTracker(w)
		panicked := true
		defer func() {
			releaseResponseTracker(tw, c, panicked)
		}()
		err := fn(tw, r)
		panicked = false
		if err != nil {
			rt.errorHandler(tw, r, err, c.isCommitted())
		}
	}
}

// Use appends global middlewares executed around every request (including 404, 405,
// automatic OPTIONS, redirects, mounts, and matched routes).
func (rt *Router) Use(mw ...Middleware) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.middlewares = append(rt.middlewares, mw...)
	rt.invalidateCompiled()
}

// AliasMiddleware registers a named middleware alias (e.g., "auth", "csrf").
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
	return rt.registerFull(method, pattern, "", "", handler, nil, mw, nil, false, false)
}

// HandleFunc registers an http.HandlerFunc for method and pattern.
func (rt *Router) HandleFunc(method, pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	var h http.Handler
	if fn != nil {
		h = fn
	}
	return rt.registerFull(method, pattern, "", "", h, nil, mw, nil, false, false)
}

// HandleErr registers an ErrorHandlerFunc for method and pattern.
func (rt *Router) HandleErr(method, pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(method, pattern, rt.AdaptError(fn), mw...)
}

// Get registers a GET route.
func (rt *Router) Get(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodGet, pattern, fn, mw...)
}

// GetErr registers an error-returning GET route.
func (rt *Router) GetErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleErr(http.MethodGet, pattern, fn, mw...)
}

// Post registers a POST route.
func (rt *Router) Post(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodPost, pattern, fn, mw...)
}

// PostErr registers an error-returning POST route.
func (rt *Router) PostErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleErr(http.MethodPost, pattern, fn, mw...)
}

// Put registers a PUT route.
func (rt *Router) Put(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodPut, pattern, fn, mw...)
}

// PutErr registers an error-returning PUT route.
func (rt *Router) PutErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleErr(http.MethodPut, pattern, fn, mw...)
}

// Patch registers a PATCH route.
func (rt *Router) Patch(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodPatch, pattern, fn, mw...)
}

// PatchErr registers an error-returning PATCH route.
func (rt *Router) PatchErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleErr(http.MethodPatch, pattern, fn, mw...)
}

// Delete registers a DELETE route.
func (rt *Router) Delete(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodDelete, pattern, fn, mw...)
}

// DeleteErr registers an error-returning DELETE route.
func (rt *Router) DeleteErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleErr(http.MethodDelete, pattern, fn, mw...)
}

// Head registers an explicit HEAD route.
func (rt *Router) Head(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodHead, pattern, fn, mw...)
}

// Options registers an explicit OPTIONS route.
func (rt *Router) Options(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.HandleFunc(http.MethodOptions, pattern, fn, mw...)
}

// Match registers the same handler across an explicit list of HTTP methods.
func (rt *Router) Match(methods []string, pattern string, fn http.HandlerFunc, mw ...Middleware) []*RouteBuilder {
	if len(methods) == 0 {
		rt.mu.Lock()
		rt.patternErrors = append(rt.patternErrors, fmt.Errorf("%w: Match requires at least one HTTP method for %q", ErrInvalidMethod, pattern))
		rt.invalidateCompiled()
		rt.mu.Unlock()
		return nil
	}
	out := make([]*RouteBuilder, 0, len(methods))
	for _, m := range methods {
		out = append(out, rt.HandleFunc(m, pattern, fn, mw...))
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

// Redirect registers a safe local redirect route (default 302 Found if status is outside 300..399).
// Incoming query parameters are preserved when destination has no query string of its own.
// For 307 and 308 status codes, Redirect registers across all standard HTTP methods so non-GET
// methods preserve their verb; for 301/302/303, Redirect registers GET (and HEAD via fallback).
func (rt *Router) Redirect(fromPattern, destination string, status int, mw ...Middleware) *RouteBuilder {
	return rt.Group("").Redirect(fromPattern, destination, status, mw...)
}

// PermanentRedirect registers a permanent 301 Moved Permanently redirect route.
func (rt *Router) PermanentRedirect(fromPattern, destination string, mw ...Middleware) *RouteBuilder {
	return rt.Redirect(fromPattern, destination, http.StatusMovedPermanently, mw...)
}

// TemporaryRedirect registers a method-preserving 307 Temporary Redirect route across standard HTTP methods.
func (rt *Router) TemporaryRedirect(fromPattern, destination string, mw ...Middleware) *RouteBuilder {
	return rt.Redirect(fromPattern, destination, http.StatusTemporaryRedirect, mw...)
}

// Fallback registers a catch-all HTTP handler invoked when no route matches and no other HTTP
// method matches the path (405 still takes precedence over Fallback).
func (rt *Router) Fallback(fn http.HandlerFunc, mw ...Middleware) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.fallbackHandler = fn
	rt.fallbackMW = append([]Middleware(nil), mw...)
	rt.invalidateCompiled()
}

// Mount attaches a sub-handler (e.g. static server, sub-router, or http.ServeMux) under prefix,
// forwarding all valid HTTP methods (including custom WebDAV/RPC methods), preserving r.URL.Path
// and r.URL.RawPath, and recording prefix via MountPrefixFromContext.
func (rt *Router) Mount(prefix string, handler http.Handler, mw ...Middleware) {
	rt.Group("").Mount(prefix, handler, mw...)
}

// MountStrip attaches handler under prefix and strips prefix on a segment boundary before delegating,
// preserving r.URL.RawPath (without double-decoding), normalizing exact prefix hits to "/",
// preserving r.URL.RawQuery, and recording prefix via MountPrefixFromContext.
func (rt *Router) MountStrip(prefix string, handler http.Handler, mw ...Middleware) {
	rt.Group("").MountStrip(prefix, handler, mw...)
}

// RegisterOnMux mounts this Router onto a standard library *http.ServeMux under prefix
// (use "/" to handle the entire mux subtree; non-root prefixes strip prefix cleanly before routing).
func (rt *Router) RegisterOnMux(mux *http.ServeMux, prefix string) {
	if mux == nil {
		return
	}
	clean := normalizeMountPrefix(prefix)
	if clean == "/" {
		mux.Handle("/", rt)
		return
	}
	stripped := StripPrefixHandler(clean, rt)
	mux.Handle(clean, stripped)
	mux.Handle(clean+"/", stripped)
}

func (rt *Router) registerFull(
	method, pattern, domain, version string,
	handler http.Handler,
	groupMW []Middleware,
	routeMW []Middleware,
	mwAliases []string,
	isMount bool,
	isMountHelper bool,
) *RouteBuilder {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	if handler == nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
		})
	}

	invalid := false
	cleanMethod := strings.ToUpper(strings.TrimSpace(method))
	if isMount && cleanMethod == methodMountAny {
		// Allowed internal wildcard method for Mount / MountStrip.
	} else if !isValidHTTPMethod(cleanMethod) {
		invalid = true
		rt.patternErrors = append(rt.patternErrors, fmt.Errorf("%w: %q", ErrInvalidMethod, method))
	}

	normPattern, hasTrailing, segs, inlineConstraints, paramSet, err := parseAndValidateHTTPPattern(
		pattern,
		rt.maxPatternBytes,
		rt.maxPatternSegments,
		rt.maxParamsPerRoute,
	)
	if err != nil {
		invalid = true
		rt.patternErrors = append(rt.patternErrors, fmt.Errorf("%s %s: %w", cleanMethod, pattern, err))
	}

	constraints := make(map[string]paramConstraint, len(inlineConstraints))
	for k, expr := range inlineConstraints {
		re, rerr := compileAnchoredRegex(expr)
		if rerr != nil {
			invalid = true
			rt.patternErrors = append(rt.patternErrors, fmt.Errorf("%s %s param %q: %w", cleanMethod, pattern, k, rerr))
			continue
		}
		constraints[k] = paramConstraint{expr: expr, re: re}
	}

	var domMatcher *domainMatcher
	cleanDomain := strings.ToLower(strings.TrimSpace(domain))
	if cleanDomain != "" {
		domMatcher, err = parseDomainPattern(cleanDomain, paramSet, rt.maxParamsPerRoute)
		if err != nil {
			invalid = true
			rt.patternErrors = append(rt.patternErrors, fmt.Errorf("domain %q: %w", domain, err))
		} else {
			cleanDomain = domMatcher.raw
		}
	}

	entry := &routeEntry{
		id:            len(rt.routes) + 1,
		method:        cleanMethod,
		rawPattern:    strings.TrimSpace(pattern),
		pattern:       normPattern,
		trailingSlash: hasTrailing,
		segments:      segs,
		paramSet:      paramSet,
		domain:        cleanDomain,
		domainParsed:  domMatcher,
		version:       strings.TrimSpace(version),
		constraints:   constraints,
		baseHandler:   handler,
		groupMW:       append([]Middleware(nil), groupMW...),
		routeMW:       append([]Middleware(nil), routeMW...),
		mwAliases:     append([]string(nil), mwAliases...),
		isMount:       isMount,
		isMountHelper: isMountHelper,
		invalid:       invalid,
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

// Name assigns a stable route name for reverse URL generation via Router.URL / URLQuery / URLHost.
func (rb *RouteBuilder) Name(name string) *RouteBuilder {
	clean := strings.TrimSpace(name)
	if clean != "" && rb.namePrefix != "" {
		clean = rb.namePrefix + clean
	}
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	rb.entry.name = clean
	rb.router.rebuildNamedLocked()
	rb.router.invalidateCompiled()
	return rb
}

// Default marks this route as an overridable starter/framework default route.
// Explicit application routes registered for the same signature or route name take
// precedence over Default routes without triggering ErrRouteConflict or ErrDuplicateRouteName.
func (rb *RouteBuilder) Default() *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	rb.entry.isDefault = true
	rb.router.rebuildNamedLocked()
	rb.router.invalidateCompiled()
	return rb
}

func (rt *Router) rebuildNamedLocked() {
	clear(rt.named)
	rt.duplicateNames = rt.duplicateNames[:0]
	for _, e := range rt.routes {
		if e.invalid || e.isMountHelper || e.name == "" {
			continue
		}
		if existing, exists := rt.named[e.name]; exists && existing != e {
			if existing.isDefault && !e.isDefault {
				rt.named[e.name] = e
				continue
			}
			if !existing.isDefault && e.isDefault {
				continue
			}
			rt.duplicateNames = append(rt.duplicateNames, e.name)
		}
		rt.named[e.name] = e
	}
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
		rb.entry.invalid = true
		rb.router.patternErrors = append(rb.router.patternErrors, fmt.Errorf("route %s Where(%q, %q): %w", rb.entry.pattern, param, regexExpr, err))
		rb.router.invalidateCompiled()
		return rb
	}
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	rb.entry.constraints[param] = paramConstraint{expr: regexExpr, re: re}
	rb.router.invalidateCompiled()
	return rb
}

// WhereFunc constrains a route parameter using a custom Go predicate function.
func (rb *RouteBuilder) WhereFunc(param, label string, fn func(string) bool) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if fn == nil {
		rb.entry.invalid = true
		rb.router.patternErrors = append(rb.router.patternErrors, fmt.Errorf("route %s WhereFunc(%q): nil predicate", rb.entry.pattern, param))
		rb.router.invalidateCompiled()
		return rb
	}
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

// WhereIn constrains param to a non-empty set of allowed literal values.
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
	if len(cleaned) == 0 {
		rb.entry.invalid = true
		rb.router.patternErrors = append(rb.router.patternErrors, fmt.Errorf("route %s WhereIn(%q): empty allowed set", rb.entry.pattern, param))
		rb.router.invalidateCompiled()
		return rb
	}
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

// Domain restricts this route to requests matching domainPattern (e.g., "api.example.com", "{tenant}.example.com", or "[::1]").
func (rb *RouteBuilder) Domain(domainPattern string) *RouteBuilder {
	clean := strings.ToLower(strings.TrimSpace(domainPattern))
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	if clean == "" {
		rb.entry.domain = ""
		rb.entry.domainParsed = nil
		rb.router.invalidateCompiled()
		return rb
	}
	// Copy path-only param set before validating domain params.
	pathParams := make(map[string]struct{}, len(rb.entry.segments))
	for _, seg := range rb.entry.segments {
		if seg.kind != segStatic {
			pathParams[seg.paramName] = struct{}{}
		}
	}
	dm, err := parseDomainPattern(clean, pathParams, rb.router.maxParamsPerRoute)
	if err != nil {
		rb.entry.invalid = true
		rb.router.patternErrors = append(rb.router.patternErrors, fmt.Errorf("route %s domain %q: %w", rb.entry.pattern, domainPattern, err))
	} else {
		rb.entry.domain = dm.raw
		rb.entry.domainParsed = dm
		rb.entry.paramSet = pathParams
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

// Meta attaches structured metadata to the route for programmatic inspection or policy middleware.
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
	prefixErr   error
	namePrefix  string
	domain      string
	version     string
	middlewares []Middleware
	mwAliases   []string
}

// Group creates a route group under prefix with optional group-scoped middlewares.
func (rt *Router) Group(prefix string, mw ...Middleware) *Group {
	clean, err := validateGroupPrefix(prefix)
	if err != nil {
		rt.mu.Lock()
		rt.patternErrors = append(rt.patternErrors, fmt.Errorf("group %q: %w", prefix, err))
		rt.invalidateCompiled()
		rt.mu.Unlock()
	}
	return &Group{
		router:      rt,
		prefix:      clean,
		prefixErr:   err,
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
		prefixErr:   g.prefixErr,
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
	subClean, err := validateGroupPrefix(prefix)
	if err != nil {
		g.router.mu.Lock()
		g.router.patternErrors = append(g.router.patternErrors, fmt.Errorf("group %q: %w", prefix, err))
		g.router.invalidateCompiled()
		g.router.mu.Unlock()
		child.prefixErr = err
	} else if subClean != "" {
		child.prefix = g.prefix + subClean
	}
	child.middlewares = append(child.middlewares, mw...)
	return child
}

func (g *Group) register(method, pattern string, handler http.Handler, mw []Middleware, isMount, isMountHelper bool) *RouteBuilder {
	fullPattern, err := joinValidatedGroupPattern(g.prefix, pattern)
	if err != nil {
		g.router.mu.Lock()
		g.router.patternErrors = append(g.router.patternErrors, fmt.Errorf("%s %s: %w", method, pattern, err))
		g.router.invalidateCompiled()
		g.router.mu.Unlock()
		// Still return a RouteBuilder backed by an invalid entry so fluent .Name/.Where calls never nil-panic.
		rb := g.router.registerFull(method, "/__invalid__", g.domain, g.version, handler, g.middlewares, mw, g.mwAliases, isMount, isMountHelper)
		rb.router.mu.Lock()
		rb.entry.invalid = true
		rb.router.mu.Unlock()
		rb.namePrefix = g.namePrefix
		return rb
	}
	rb := g.router.registerFull(method, fullPattern, g.domain, g.version, handler, g.middlewares, mw, g.mwAliases, isMount, isMountHelper)
	if g.prefixErr != nil {
		g.router.mu.Lock()
		rb.entry.invalid = true
		g.router.mu.Unlock()
	}
	rb.namePrefix = g.namePrefix
	return rb
}

// Handle registers an http.Handler on the group.
func (g *Group) Handle(method, pattern string, handler http.Handler, mw ...Middleware) *RouteBuilder {
	return g.register(method, pattern, handler, mw, false, false)
}

// HandleFunc registers an http.HandlerFunc on the group.
func (g *Group) HandleFunc(method, pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	var h http.Handler
	if fn != nil {
		h = fn
	}
	return g.register(method, pattern, h, mw, false, false)
}

// HandleErr registers an ErrorHandlerFunc on the group.
func (g *Group) HandleErr(method, pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(method, pattern, g.router.AdaptError(fn), mw...)
}

// Get registers a GET route on the group.
func (g *Group) Get(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodGet, pattern, fn, mw...)
}

// GetErr registers an error-returning GET route on the group.
func (g *Group) GetErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleErr(http.MethodGet, pattern, fn, mw...)
}

// Post registers a POST route on the group.
func (g *Group) Post(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodPost, pattern, fn, mw...)
}

// PostErr registers an error-returning POST route on the group.
func (g *Group) PostErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleErr(http.MethodPost, pattern, fn, mw...)
}

// Put registers a PUT route on the group.
func (g *Group) Put(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodPut, pattern, fn, mw...)
}

// PutErr registers an error-returning PUT route on the group.
func (g *Group) PutErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleErr(http.MethodPut, pattern, fn, mw...)
}

// Patch registers a PATCH route on the group.
func (g *Group) Patch(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodPatch, pattern, fn, mw...)
}

// PatchErr registers an error-returning PATCH route on the group.
func (g *Group) PatchErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleErr(http.MethodPatch, pattern, fn, mw...)
}

// Delete registers a DELETE route on the group.
func (g *Group) Delete(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleFunc(http.MethodDelete, pattern, fn, mw...)
}

// DeleteErr registers an error-returning DELETE route on the group.
func (g *Group) DeleteErr(pattern string, fn ErrorHandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.HandleErr(http.MethodDelete, pattern, fn, mw...)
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
	if len(methods) == 0 {
		g.router.mu.Lock()
		g.router.patternErrors = append(g.router.patternErrors, fmt.Errorf("%w: Match requires at least one HTTP method for %q", ErrInvalidMethod, pattern))
		g.router.invalidateCompiled()
		g.router.mu.Unlock()
		return nil
	}
	out := make([]*RouteBuilder, 0, len(methods))
	for _, m := range methods {
		out = append(out, g.HandleFunc(m, pattern, fn, mw...))
	}
	return out
}

// Any registers fn across all standard HTTP methods on the group.
func (g *Group) Any(pattern string, fn http.HandlerFunc, mw ...Middleware) []*RouteBuilder {
	return g.Match(allStandardHTTPMethods, pattern, fn, mw...)
}

// Redirect registers a safe local HTTP redirect within the group, preserving query strings
// when destination has none and preserving HTTP verbs on 307/308 redirects.
func (g *Group) Redirect(fromPattern, destination string, status int, mw ...Middleware) *RouteBuilder {
	if status < 300 || status > 399 {
		status = http.StatusFound
	}
	safeDest := sanitizeRedirectTarget(destination)
	redirFn := func(w http.ResponseWriter, r *http.Request) {
		target := safeDest
		if r != nil && r.URL != nil {
			target = appendQueryIfMissing(safeDest, r.URL.RawQuery)
		}
		http.Redirect(w, r, target, status)
	}
	if status == http.StatusTemporaryRedirect || status == http.StatusPermanentRedirect {
		builders := g.Any(fromPattern, redirFn, mw...)
		if len(builders) > 0 {
			return builders[0]
		}
	}
	return g.Get(fromPattern, redirFn, mw...)
}

// PermanentRedirect registers a 301 redirect within the group.
func (g *Group) PermanentRedirect(fromPattern, destination string, mw ...Middleware) *RouteBuilder {
	return g.Redirect(fromPattern, destination, http.StatusMovedPermanently, mw...)
}

// TemporaryRedirect registers a method-preserving 307 redirect within the group.
func (g *Group) TemporaryRedirect(fromPattern, destination string, mw ...Middleware) *RouteBuilder {
	return g.Redirect(fromPattern, destination, http.StatusTemporaryRedirect, mw...)
}

// Mount attaches a sub-handler under the group's prefix + subPrefix across all HTTP methods
// (including custom methods), preserving r.URL.Path and r.URL.RawPath and recording MountPrefixFromContext.
func (g *Group) Mount(subPrefix string, handler http.Handler, mw ...Middleware) {
	if handler == nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
		})
	}
	fullPrefix, err := joinValidatedGroupPattern(g.prefix, subPrefix)
	if err != nil {
		g.router.mu.Lock()
		g.router.patternErrors = append(g.router.patternErrors, fmt.Errorf("Mount %q: %w", subPrefix, err))
		g.router.invalidateCompiled()
		g.router.mu.Unlock()
		return
	}
	clean := normalizeMountPrefix(fullPrefix)
	mounted := handler
	if clean != "/" {
		mounted = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handler.ServeHTTP(w, withMountPrefix(r, clean))
		})
	}
	if clean == "/" {
		g.router.registerFull(methodMountAny, "/*__mount_rest__", g.domain, g.version, mounted, g.middlewares, mw, g.mwAliases, true, false)
		return
	}
	g.router.registerFull(methodMountAny, clean, g.domain, g.version, mounted, g.middlewares, mw, g.mwAliases, true, false)
	g.router.registerFull(methodMountAny, clean+"/*__mount_rest__", g.domain, g.version, mounted, g.middlewares, mw, g.mwAliases, true, true)
}

// MountStrip attaches handler under the group's prefix + subPrefix and strips that full prefix
// on a segment boundary before delegating, preserving r.URL.RawPath, r.URL.RawQuery, and MountPrefixFromContext.
func (g *Group) MountStrip(subPrefix string, handler http.Handler, mw ...Middleware) {
	if handler == nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotImplemented)
		})
	}
	fullPrefix, err := joinValidatedGroupPattern(g.prefix, subPrefix)
	if err != nil {
		g.router.mu.Lock()
		g.router.patternErrors = append(g.router.patternErrors, fmt.Errorf("MountStrip %q: %w", subPrefix, err))
		g.router.invalidateCompiled()
		g.router.mu.Unlock()
		return
	}
	clean := normalizeMountPrefix(fullPrefix)
	if clean == "/" {
		g.Mount("/", handler, mw...)
		return
	}
	stripped := StripPrefixHandler(clean, handler)
	g.router.registerFull(methodMountAny, clean, g.domain, g.version, stripped, g.middlewares, mw, g.mwAliases, true, false)
	g.router.registerFull(methodMountAny, clean+"/*__mount_rest__", g.domain, g.version, stripped, g.middlewares, mw, g.mwAliases, true, true)
}

// ResourceController defines the 7 RESTful HTML/web resource actions.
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

func (f ResourceFuncs) Index(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.IndexFunc, w, r)
}
func (f ResourceFuncs) Create(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.CreateFunc, w, r)
}
func (f ResourceFuncs) Store(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.StoreFunc, w, r)
}
func (f ResourceFuncs) Show(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.ShowFunc, w, r)
}
func (f ResourceFuncs) Edit(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.EditFunc, w, r)
}
func (f ResourceFuncs) Update(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.UpdateFunc, w, r)
}
func (f ResourceFuncs) Destroy(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.DestroyFunc, w, r)
}

// APIResourceFuncs adapts plain functions to APIResourceController.
type APIResourceFuncs struct {
	IndexFunc   http.HandlerFunc
	StoreFunc   http.HandlerFunc
	ShowFunc    http.HandlerFunc
	UpdateFunc  http.HandlerFunc
	DestroyFunc http.HandlerFunc
}

func (f APIResourceFuncs) Index(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.IndexFunc, w, r)
}
func (f APIResourceFuncs) Store(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.StoreFunc, w, r)
}
func (f APIResourceFuncs) Show(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.ShowFunc, w, r)
}
func (f APIResourceFuncs) Update(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.UpdateFunc, w, r)
}
func (f APIResourceFuncs) Destroy(w http.ResponseWriter, r *http.Request) {
	callOrNotImplemented(f.DestroyFunc, w, r)
}

func callOrNotImplemented(fn http.HandlerFunc, w http.ResponseWriter, r *http.Request) {
	if fn == nil {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	fn(w, r)
}

// ResourceOptions customizes Resource and APIResource route registration.
type ResourceOptions struct {
	Only            []string
	Except          []string
	ParamName       string
	Names           map[string]string
	Middleware      []Middleware
	MiddlewareNames []string
	Where           map[string]string
}

// Resource registers standard RESTful routes (index, create, store, show, edit, update, destroy).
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

// URL builds an escaped relative URL path from a named route and even-length key/value pairs:
//
//	rt.URL("incidents.show", "projectID", "42", "incidentID", "9")
func (rt *Router) URL(name string, keyValues ...string) (string, error) {
	if len(keyValues)%2 != 0 {
		return "", fmt.Errorf("%w: URL keyValues must have even length", ErrParamMissing)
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

// URLQuery builds an escaped relative URL path (and optional query string) from a named route,
// validating required path parameters, regex/predicate constraints, and dot-segment safety.
func (rt *Router) URLQuery(name string, params map[string]string, query url.Values) (string, error) {
	rt.mu.RLock()
	entry, ok := rt.named[name]
	if !ok {
		rt.mu.RUnlock()
		return "", fmt.Errorf("%w: %q", ErrRouteNotFound, name)
	}
	segs := entry.segments
	defaults := entry.defaults
	constraints := entry.constraints
	trailing := entry.trailingSlash && (rt.slashPolicy == SlashStrict || rt.slashPolicy == SlashRedirect)
	rt.mu.RUnlock()

	return buildRoutePathAndQuery(name, segs, defaults, constraints, trailing, params, query)
}

// URLHost builds an absolute URL (including scheme and rendered Domain host when the named route
// declares a Domain pattern such as "{tenant}.api.example.com") with validated host labels,
// escaped path segments, and encoded query parameters.
func (rt *Router) URLHost(scheme, name string, params map[string]string, query url.Values) (string, error) {
	rt.mu.RLock()
	entry, ok := rt.named[name]
	if !ok {
		rt.mu.RUnlock()
		return "", fmt.Errorf("%w: %q", ErrRouteNotFound, name)
	}
	dom := entry.domainParsed
	segs := entry.segments
	defaults := entry.defaults
	constraints := entry.constraints
	trailing := entry.trailingSlash && (rt.slashPolicy == SlashStrict || rt.slashPolicy == SlashRedirect)
	rt.mu.RUnlock()

	pathAndQuery, err := buildRoutePathAndQuery(name, segs, defaults, constraints, trailing, params, query)
	if err != nil {
		return "", err
	}
	if dom == nil {
		return pathAndQuery, nil
	}
	cleanScheme := strings.ToLower(strings.TrimSpace(scheme))
	if cleanScheme == "" {
		cleanScheme = "https"
	}
	if cleanScheme != "http" && cleanScheme != "https" && cleanScheme != "ws" && cleanScheme != "wss" {
		return "", fmt.Errorf("%w: unsupported URL scheme %q", ErrParamType, scheme)
	}

	var hostBuilder strings.Builder
	if dom.isIPv6 {
		hostBuilder.WriteByte('[')
		hostBuilder.WriteString(dom.raw)
		hostBuilder.WriteByte(']')
	} else {
		for i, ds := range dom.segments {
			if i > 0 {
				hostBuilder.WriteByte('.')
			}
			if ds.kind == segStatic {
				hostBuilder.WriteString(ds.literal)
				continue
			}
			val, has := params[ds.paramName]
			if !has && defaults != nil {
				val, has = defaults[ds.paramName]
			}
			if !has || val == "" {
				return "", fmt.Errorf("%w: domain param %q for route %q", ErrParamMissing, ds.paramName, name)
			}
			if !isValidHostLabelValue(val) {
				return "", fmt.Errorf("%w: invalid domain label %q=%q", ErrParamType, ds.paramName, val)
			}
			if c, hasC := constraints[ds.paramName]; hasC && !c.matches(val) {
				return "", fmt.Errorf("%w: domain param %q=%q violates constraint %q", ErrParamType, ds.paramName, val, c.expr)
			}
			hostBuilder.WriteString(strings.ToLower(val))
		}
	}
	return cleanScheme + "://" + hostBuilder.String() + pathAndQuery, nil
}

func buildRoutePathAndQuery(
	name string,
	segs []parsedSegment,
	defaults map[string]string,
	constraints map[string]paramConstraint,
	trailing bool,
	params map[string]string,
	query url.Values,
) (string, error) {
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
			b.WriteString(url.PathEscape(seg.literal))
		case segParam:
			val, has := params[seg.paramName]
			if !has && defaults != nil {
				val, has = defaults[seg.paramName]
			}
			if !has || val == "" {
				return "", fmt.Errorf("%w: param %q for route %q", ErrParamMissing, seg.paramName, name)
			}
			if val == "." || val == ".." || strings.IndexByte(val, 0) >= 0 {
				return "", fmt.Errorf("%w: unsafe segment value %q for param %q", ErrParamType, val, seg.paramName)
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
			if strings.IndexByte(val, 0) >= 0 {
				return "", fmt.Errorf("%w: null byte in wildcard param %q", ErrParamType, seg.paramName)
			}
			trimmed := strings.TrimPrefix(val, "/")
			if trimmed != "" {
				parts := strings.Split(trimmed, "/")
				for _, part := range parts {
					if part == "" || part == "." || part == ".." {
						return "", fmt.Errorf("%w: invalid segment %q in wildcard param %q", ErrParamType, part, seg.paramName)
					}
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

// Routes returns metadata snapshots for all explicitly registered HTTP routes and mounts.
// Synthetic internal mount helper entries and invalid patterns are omitted.
func (rt *Router) Routes() []RouteInfo {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	out := make([]RouteInfo, 0, len(rt.routes))
	for _, r := range rt.routes {
		if r.isMountHelper || r.invalid {
			continue
		}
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
	if e.isMount && pat == "/*__mount_rest__" {
		pat = "/"
	}
	if e.trailingSlash && pat != "/" {
		pat += "/"
	}
	method := e.method
	if e.isMount && method == methodMountAny {
		method = "ANY"
	}
	routeID := e.name
	if routeID == "" {
		if e.domain != "" {
			routeID = method + " " + e.domain + pat
		} else {
			routeID = method + " " + pat
		}
	}
	return RouteInfo{
		ID:          routeID,
		Method:      method,
		Pattern:     pat,
		Name:        e.name,
		Domain:      e.domain,
		Version:     e.version,
		IsMount:     e.isMount,
		IsDefault:   e.isDefault,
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
	strictSlash := rt.slashPolicy == SlashStrict || rt.slashPolicy == SlashRedirect
	for _, e := range rt.routes {
		if e.invalid || e.isMountHelper {
			continue
		}
		sig := e.structuralSignature(strictSlash)
		if prev, exists := seen[sig]; exists {
			if prev.isDefault && !e.isDefault {
				seen[sig] = e
				continue
			}
			if !prev.isDefault && e.isDefault {
				continue
			}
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
	if e.isMount {
		b.WriteString("MOUNT|")
	} else {
		b.WriteString(e.method)
		b.WriteByte('|')
	}
	if e.domainParsed != nil {
		if e.domainParsed.isIPv6 {
			b.WriteByte('[')
			b.WriteString(e.domainParsed.raw)
			b.WriteByte(']')
		} else {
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
	if strictSlash && e.trailingSlash && !e.isMount {
		b.WriteString("/$")
	}
	return b.String()
}

// Validate checks HTTP method tokens, pattern syntax & bounds, middleware alias resolution,
// duplicate route names, and ambiguous route conflicts.
func (rt *Router) Validate() error {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.validateLocked(true)
}

func (rt *Router) validateLocked(forceConflictCheck bool) error {
	if len(rt.patternErrors) > 0 {
		return rt.patternErrors[0]
	}
	if len(rt.duplicateNames) > 0 {
		return fmt.Errorf("%w: %q", ErrDuplicateRouteName, rt.duplicateNames[0])
	}
	for _, e := range rt.routes {
		if _, err := rt.resolveMiddlewareLocked(e.mwAliases); err != nil {
			return fmt.Errorf("route %s %s: %w", e.method, e.pattern, err)
		}
	}
	if forceConflictCheck || !rt.allowRouteOverwrite {
		if conflicts := rt.conflictsLocked(); len(conflicts) > 0 {
			return fmt.Errorf("%w: %s", ErrRouteConflict, conflicts[0])
		}
	}
	return nil
}

// Compile validates patterns, middleware aliases, duplicate names, and conflicts (unless
// Options.AllowRouteOverwrite is true) and atomically publishes an immutable dispatch snapshot.
// In-flight requests already executing continue against their previous immutable snapshot.
func (rt *Router) Compile() error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if err := rt.validateLocked(false); err != nil {
		return err
	}
	comp := rt.buildCompiledLocked()
	rt.compiled.Store(comp)
	return nil
}

// MustCompile calls Validate and Compile, panicking if any validation or compilation error occurs.
func (rt *Router) MustCompile() *Router {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if err := rt.validateLocked(true); err != nil {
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

type compiledRoute struct {
	order         int
	info          RouteInfo
	handler       http.Handler
	trailingSlash bool
	domain        *domainMatcher
	version       string
	defaults      map[string]string
	wildcardParam string
	isMount       bool
	isDefault     bool
}

func compareCompiledRoutes(a, b *compiledRoute) bool {
	// 1. Explicit routes beat wildcard-method Mounts at identical specificity.
	if a.isMount != b.isMount {
		return !a.isMount
	}
	// 1b. Explicit application routes beat Default starter routes at identical specificity.
	if a.isDefault != b.isDefault {
		return !a.isDefault
	}
	// 2. Host specificity: exact domain > parameterized domain > host-agnostic.
	domA, domB := 0, 0
	if a.domain != nil {
		domA = a.domain.specificity
	}
	if b.domain != nil {
		domB = b.domain.specificity
	}
	if domA != domB {
		return domA > domB
	}
	// 3. Version specificity: explicit version > unversioned.
	verA, verB := 0, 0
	if a.version != "" {
		verA = 1
	}
	if b.version != "" {
		verB = 1
	}
	if verA != verB {
		return verA > verB
	}
	// 4. Deterministic registration order tie-breaker.
	return a.order < b.order
}

type paramEdge struct {
	paramName  string
	hasConstr  bool
	constraint paramConstraint
	next       *radixNode
}

type radixNode struct {
	staticChildren      map[string]*radixNode
	constrainedParams   []*paramEdge
	unconstrainedParams []*paramEdge
	wildcardRoutes      []*compiledRoute
	routes              []*compiledRoute
}

type httpCompiled struct {
	staticByMethod  map[string]map[string][]*compiledRoute
	treesByMethod   map[string]*radixNode
	staticMountAny  map[string][]*compiledRoute
	treeMountAny    *radixNode
	methods         []string
	globalAllowStar string
	globalMW        []Middleware
	notFound        http.Handler
	methodNotAllow  http.Handler
	fallback        http.Handler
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
	globalCopy := append([]Middleware(nil), rt.middlewares...)
	comp := &httpCompiled{
		staticByMethod: make(map[string]map[string][]*compiledRoute),
		treesByMethod:  make(map[string]*radixNode),
		staticMountAny: make(map[string][]*compiledRoute),
		globalMW:       globalCopy,
		notFound:       wrapChain(rt.notFoundHandler, globalCopy),
		methodNotAllow: wrapChain(rt.methodNotAllowedHandler, globalCopy),
	}
	if rt.fallbackHandler != nil {
		comp.fallback = wrapChain(rt.fallbackHandler, globalCopy, rt.fallbackMW)
	}

	methodSet := make(map[string]struct{})
	hasGet := false

	for _, e := range rt.routes {
		if e.invalid {
			continue
		}
		aliasMW, err := rt.resolveMiddlewareLocked(e.mwAliases)
		if err != nil {
			continue
		}
		chained := wrapChain(e.baseHandler, globalCopy, e.groupMW, aliasMW, e.routeMW)

		isStaticPath := true
		wildcardName := ""
		for _, seg := range e.segments {
			if seg.kind != segStatic {
				isStaticPath = false
			}
			if seg.kind == segWildcard && !e.isMount {
				wildcardName = seg.paramName
			}
		}

		cr := &compiledRoute{
			order:         e.id,
			info:          e.toRouteInfo(),
			handler:       chained,
			trailingSlash: e.trailingSlash,
			domain:        e.domainParsed,
			version:       e.version,
			defaults:      e.defaults,
			wildcardParam: wildcardName,
			isMount:       e.isMount,
			isDefault:     e.isDefault,
		}

		if e.method == methodMountAny {
			for _, sm := range allStandardHTTPMethods {
				methodSet[sm] = struct{}{}
			}
			if isStaticPath {
				comp.staticMountAny[e.pattern] = append(comp.staticMountAny[e.pattern], cr)
			} else {
				if comp.treeMountAny == nil {
					comp.treeMountAny = &radixNode{}
				}
				insertIntoRadix(comp.treeMountAny, e.segments, e.constraints, cr)
			}
			continue
		}

		methodSet[e.method] = struct{}{}
		if e.method == http.MethodGet {
			hasGet = true
		}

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

	// Deterministically sort all candidate lists by host specificity > version specificity > registration order.
	for _, byPath := range comp.staticByMethod {
		for _, list := range byPath {
			sort.SliceStable(list, func(i, j int) bool { return compareCompiledRoutes(list[i], list[j]) })
		}
	}
	for _, list := range comp.staticMountAny {
		sort.SliceStable(list, func(i, j int) bool { return compareCompiledRoutes(list[i], list[j]) })
	}
	for _, root := range comp.treesByMethod {
		sortRadixTreeCandidates(root)
	}
	if comp.treeMountAny != nil {
		sortRadixTreeCandidates(comp.treeMountAny)
	}

	comp.methods = make([]string, 0, len(methodSet))
	for m := range methodSet {
		comp.methods = append(comp.methods, m)
	}
	sort.Strings(comp.methods)

	if len(comp.methods) > 0 {
		allowSet := make(map[string]struct{}, len(comp.methods)+2)
		for _, m := range comp.methods {
			allowSet[m] = struct{}{}
		}
		if hasGet {
			allowSet[http.MethodHead] = struct{}{}
		}
		if !rt.disableAutoOptions {
			allowSet[http.MethodOptions] = struct{}{}
		}
		starAllow := make([]string, 0, len(allowSet))
		for m := range allowSet {
			starAllow = append(starAllow, m)
		}
		sort.Strings(starAllow)
		comp.globalAllowStar = strings.Join(starAllow, ", ")
	}

	return comp
}

func sortRadixTreeCandidates(node *radixNode) {
	if node == nil {
		return
	}
	if len(node.routes) > 1 {
		sort.SliceStable(node.routes, func(i, j int) bool { return compareCompiledRoutes(node.routes[i], node.routes[j]) })
	}
	if len(node.wildcardRoutes) > 1 {
		sort.SliceStable(node.wildcardRoutes, func(i, j int) bool { return compareCompiledRoutes(node.wildcardRoutes[i], node.wildcardRoutes[j]) })
	}
	for _, ch := range node.staticChildren {
		sortRadixTreeCandidates(ch)
	}
	for _, edge := range node.constrainedParams {
		sortRadixTreeCandidates(edge.next)
	}
	for _, edge := range node.unconstrainedParams {
		sortRadixTreeCandidates(edge.next)
	}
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
			if i == len(segs)-1 {
				curr.wildcardRoutes = append(curr.wildcardRoutes, cr)
				return
			}
		}
	}
	curr.routes = append(curr.routes, cr)
}

// MatchHTTP performs pure route selection and parameter extraction against r without executing
// middlewares, handlers, body wrappers, or ResponseWriters. Useful for testing, policy checks,
// and isolated matching benchmarks.
func (rt *Router) MatchHTTP(r *http.Request) (RouteInfo, Params, bool) {
	if r == nil {
		return RouteInfo{}, nil, false
	}
	target := inspectIncomingTarget(r, rt.maxRequestPathBytes, rt.rejectEncodedSlashes, rt.rejectEncodedBackslashes, rt.requireValidUTF8Path)
	if target.status != targetOK || target.hasRepeatedSlashes {
		return RouteInfo{}, nil, false
	}
	comp := rt.ensureCompiled()
	method := r.Method
	var stackBuf [8]paramKV
	kvs := stackBuf[:0]
	matched, matchedKVs := rt.matchMethodOrMount(comp, method, target.normPath, target.hasTrailing, target.useRawEscaped, r, kvs)
	if matched == nil && method == http.MethodHead {
		matched, matchedKVs = rt.matchMethodOrMount(comp, http.MethodGet, target.normPath, target.hasTrailing, target.useRawEscaped, r, kvs[:0])
	}
	if matched == nil {
		return RouteInfo{}, nil, false
	}
	var out Params
	if len(matchedKVs) > 0 || len(matched.defaults) > 0 {
		out = make(Params, len(matchedKVs)+len(matched.defaults))
		for k, v := range matched.defaults {
			out[k] = v
		}
		for _, kv := range matchedKVs {
			out[kv.key] = kv.val
		}
	}
	return matched.info, out, true
}

// MatchRouteOnly performs zero-map-allocation route selection against r and returns the matched
// RouteInfo when found. Ideal for pure-matching latency and allocation benchmarks.
func (rt *Router) MatchRouteOnly(r *http.Request) (RouteInfo, bool) {
	if r == nil {
		return RouteInfo{}, false
	}
	target := inspectIncomingTarget(r, rt.maxRequestPathBytes, rt.rejectEncodedSlashes, rt.rejectEncodedBackslashes, rt.requireValidUTF8Path)
	if target.status != targetOK || target.hasRepeatedSlashes {
		return RouteInfo{}, false
	}
	comp := rt.ensureCompiled()
	method := r.Method
	var stackBuf [8]paramKV
	kvs := stackBuf[:0]
	matched, _ := rt.matchMethodOrMount(comp, method, target.normPath, target.hasTrailing, target.useRawEscaped, r, kvs)
	if matched == nil && method == http.MethodHead {
		matched, _ = rt.matchMethodOrMount(comp, http.MethodGet, target.normPath, target.hasTrailing, target.useRawEscaped, r, kvs[:0])
	}
	if matched == nil {
		return RouteInfo{}, false
	}
	return matched.info, true
}

// ServeHTTP dispatches an HTTP request with lock-free lookup, capability-exact ResponseWriter
// tracking, single-decode path normalization, commitment-safe panic isolation, and optional observation.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var start time.Time
	hasObserver := rt.observer != nil
	if hasObserver {
		start = time.Now()
	}

	tw, core := acquireResponseTracker(w)
	var (
		outcome   = OutcomeMatched
		matchedID string
		matchedNm string
		matchedPt string
		panicked  bool
	)

	defer func() {
		if !rt.disablePanicRecovery {
			if rec := recover(); rec != nil {
				panicked = true
				outcome = OutcomePanicked
				rt.panicRecovery(tw, r, rec, core.isCommitted())
				if hasObserver {
					method := ""
					if r != nil {
						method = r.Method
					}
					invokeObserverSafely(rt.observer, RouteEvent{
						Method:         method,
						RouteID:        matchedID,
						RouteName:      matchedNm,
						MatchedPattern: matchedPt,
						Status:         core.status,
						BytesWritten:   core.bytes,
						Duration:       time.Since(start),
						Outcome:        outcome,
						Committed:      core.isCommitted(),
						Hijacked:       core.hijacked,
					})
				}
				releaseResponseTracker(tw, core, true)
				return
			}
		}
		if hasObserver {
			method := ""
			if r != nil {
				method = r.Method
			}
			invokeObserverSafely(rt.observer, RouteEvent{
				Method:         method,
				RouteID:        matchedID,
				RouteName:      matchedNm,
				MatchedPattern: matchedPt,
				Status:         core.status,
				BytesWritten:   core.bytes,
				Duration:       time.Since(start),
				Outcome:        outcome,
				Committed:      core.isCommitted(),
				Hijacked:       core.hijacked,
			})
		}
		releaseResponseTracker(tw, core, panicked)
	}()

	comp := rt.ensureCompiled()

	target := inspectIncomingTarget(r, rt.maxRequestPathBytes, rt.rejectEncodedSlashes, rt.rejectEncodedBackslashes, rt.requireValidUTF8Path)
	switch target.status {
	case targetBadRequest:
		outcome = OutcomeBadRequest
		badH := wrapChain(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			http.Error(rw, "400 bad request", http.StatusBadRequest)
		}), comp.globalMW)
		badH.ServeHTTP(tw, r)
		return
	case targetTooLong:
		outcome = OutcomeBadRequest
		longH := wrapChain(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			http.Error(rw, "414 URI too long", http.StatusRequestURITooLong)
		}), comp.globalMW)
		longH.ServeHTTP(tw, r)
		return
	case targetDotSegment:
		// Dot-segments ("." or "..", raw or single-unescaped) never match routes and never fall through to Fallback.
		outcome = OutcomeNotFound
		comp.notFound.ServeHTTP(tw, r)
		return
	case targetAsterisk:
		// RFC 9110 Section 9.3.7 OPTIONS * server-wide capability ping.
		if !rt.disableAutoOptions && comp.globalAllowStar != "" {
			outcome = OutcomeOptions
			optStar := wrapChain(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Allow", comp.globalAllowStar)
				rw.WriteHeader(http.StatusNoContent)
			}), comp.globalMW)
			optStar.ServeHTTP(tw, r)
			return
		}
		outcome = OutcomeBadRequest
		http.Error(tw, "400 bad request", http.StatusBadRequest)
		return
	}

	method := r.Method
	if !isValidHTTPMethod(method) {
		outcome = OutcomeBadRequest
		badM := wrapChain(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			http.Error(rw, "400 invalid HTTP method", http.StatusBadRequest)
		}), comp.globalMW)
		badM.ServeHTTP(tw, r)
		return
	}

	if !rt.disableBodyLimit && rt.maxBodyBytes > 0 && r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(tw, r.Body, rt.maxBodyBytes)
	}

	if rt.enableMethodSpoofing && method == http.MethodPost {
		method = resolveSpoofedMethod(r)
	}

	var stackBuf [8]paramKV
	kvs := stackBuf[:0]

	// Interior or trailing repeated slashes ("//") never match directly; only SlashRedirect canonicalizes them.
	if !target.hasRepeatedSlashes {
		matched, matchedKVs := rt.matchMethodOrMount(comp, method, target.normPath, target.hasTrailing, target.useRawEscaped, r, kvs)
		if matched == nil && method == http.MethodHead {
			matched, matchedKVs = rt.matchMethodOrMount(comp, http.MethodGet, target.normPath, target.hasTrailing, target.useRawEscaped, r, kvs[:0])
		}

		if matched != nil {
			matchedID = matched.info.ID
			matchedNm = matched.info.Name
			matchedPt = matched.info.Pattern
			if len(matchedKVs) > 0 || len(matched.defaults) > 0 || rt.recordRouteInfo {
				r = attachRouteContext(r, matched, matchedKVs, rt.recordRouteInfo, rt.disableContextParams)
			}
			matched.handler.ServeHTTP(tw, r)
			return
		}
	}

	// Canonical redirect policy (trailing-slash flip and/or repeated-slash canonicalization).
	if rt.slashPolicy == SlashRedirect && target.lookupSource != "/" {
		if redirTarget, ok := rt.findCanonicalRedirectTarget(comp, method, target, r, kvs[:0]); ok {
			outcome = OutcomeRedirected
			redirTarget = sanitizeRedirectTarget(redirTarget)
			redirTarget = appendQueryIfMissing(redirTarget, r.URL.RawQuery)
			code := http.StatusPermanentRedirect
			if method == http.MethodGet || method == http.MethodHead {
				code = http.StatusMovedPermanently
			}
			redirH := wrapChain(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				http.Redirect(rw, req, redirTarget, code)
			}), comp.globalMW)
			redirH.ServeHTTP(tw, r)
			return
		}
	}

	// Check whether other HTTP methods match this exact normalized path (for OPTIONS 204 or 405 Allow).
	if !target.hasRepeatedSlashes {
		allowHeader, hasAllowed := rt.collectAllowedHeader(comp, method, target.normPath, target.hasTrailing, target.useRawEscaped, r, kvs[:0])
		if hasAllowed {
			if method == http.MethodOptions && !rt.disableAutoOptions {
				// Automatic OPTIONS response: sets Allow and 204 No Content, NEVER implicit CORS headers.
				outcome = OutcomeOptions
				if len(comp.globalMW) == 0 {
					tw.Header().Set("Allow", allowHeader)
					tw.WriteHeader(http.StatusNoContent)
					return
				}
				optH := wrapChain(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
					rw.Header().Set("Allow", allowHeader)
					rw.WriteHeader(http.StatusNoContent)
				}), comp.globalMW)
				optH.ServeHTTP(tw, r)
				return
			}
			outcome = OutcomeMethodNotAllowed
			tw.Header().Set("Allow", allowHeader)
			comp.methodNotAllow.ServeHTTP(tw, r)
			return
		}
	}

	if comp.fallback != nil {
		outcome = OutcomeFallback
		comp.fallback.ServeHTTP(tw, r)
		return
	}
	outcome = OutcomeNotFound
	comp.notFound.ServeHTTP(tw, r)
}

func (rt *Router) findCanonicalRedirectTarget(
	comp *httpCompiled,
	method string,
	target inspectedTarget,
	r *http.Request,
	kvs []paramKV,
) (string, bool) {
	collapsed := target.lookupSource
	if target.hasRepeatedSlashes {
		collapsed = collapseRepeatedSlashes(target.lookupSource)
	}
	collapsedTrailing := len(collapsed) > 1 && collapsed[len(collapsed)-1] == '/'
	collapsedNorm := collapsed
	if collapsedTrailing {
		collapsedNorm = collapsed[:len(collapsed)-1]
	}

	// If repeated slashes were collapsed, first try the collapsed trailing-slash orientation itself.
	if target.hasRepeatedSlashes {
		if m, _ := rt.matchMethodOrMount(comp, method, collapsedNorm, collapsedTrailing, target.useRawEscaped, r, kvs[:0]); m != nil {
			return collapsed, true
		}
		if method == http.MethodHead {
			if m, _ := rt.matchMethodOrMount(comp, http.MethodGet, collapsedNorm, collapsedTrailing, target.useRawEscaped, r, kvs[:0]); m != nil {
				return collapsed, true
			}
		}
	}

	// Try the opposite trailing-slash orientation.
	if collapsedNorm == "/" {
		return "", false
	}
	altTrailing := !collapsedTrailing
	altMatch, _ := rt.matchMethodOrMount(comp, method, collapsedNorm, altTrailing, target.useRawEscaped, r, kvs[:0])
	if altMatch == nil && method == http.MethodHead {
		altMatch, _ = rt.matchMethodOrMount(comp, http.MethodGet, collapsedNorm, altTrailing, target.useRawEscaped, r, kvs[:0])
	}
	if altMatch != nil {
		if altTrailing {
			return collapsedNorm + "/", true
		}
		return collapsedNorm, true
	}
	return "", false
}

func (rt *Router) collectAllowedHeader(
	comp *httpCompiled,
	currentMethod string,
	normPath string,
	hasTrailing bool,
	useRawEscaped bool,
	r *http.Request,
	kvs []paramKV,
) (string, bool) {
	var buf [12]string
	n := 0
	var overflow []string
	add := func(m string) {
		for i := 0; i < n; i++ {
			if buf[i] == m {
				return
			}
		}
		for _, om := range overflow {
			if om == m {
				return
			}
		}
		if n < len(buf) {
			buf[n] = m
			n++
		} else {
			overflow = append(overflow, m)
		}
	}

	hasGet := false
	for _, candidateMethod := range comp.methods {
		if candidateMethod == currentMethod && currentMethod != http.MethodOptions {
			continue
		}
		if m, _ := rt.matchExplicitMethod(comp, candidateMethod, normPath, hasTrailing, useRawEscaped, r, kvs[:0]); m != nil {
			add(candidateMethod)
			if candidateMethod == http.MethodGet {
				hasGet = true
			}
		}
	}
	if n == 0 && len(overflow) == 0 {
		return "", false
	}
	if hasGet {
		add(http.MethodHead)
	}
	if !rt.disableAutoOptions {
		add(http.MethodOptions)
	}
	if len(overflow) > 0 {
		all := make([]string, 0, n+len(overflow))
		all = append(all, buf[:n]...)
		all = append(all, overflow...)
		sort.Strings(all)
		return strings.Join(all, ", "), true
	}
	// Stack-only insertion sort for <= 12 HTTP methods (zero map/slice heap allocations!).
	items := buf[:n]
	for i := 1; i < len(items); i++ {
		cur := items[i]
		j := i - 1
		for j >= 0 && items[j] > cur {
			items[j+1] = items[j]
			j--
		}
		items[j+1] = cur
	}
	if len(items) == 1 {
		return items[0], true
	}
	totalLen := (len(items) - 1) * 2
	for _, s := range items {
		totalLen += len(s)
	}
	var sb strings.Builder
	sb.Grow(totalLen)
	for i, s := range items {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(s)
	}
	return sb.String(), true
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
	if !disableCtxParams {
		if len(kvs) <= len(rc.inline) {
			rc.inlineN = copy(rc.inline[:], kvs)
		} else {
			rc.inlineN = copy(rc.inline[:], kvs[:len(rc.inline)])
			rc.overflow = append([]paramKV(nil), kvs[len(rc.inline):]...)
		}
	}
	return r.WithContext(rc)
}

func (rt *Router) matchMethodOrMount(
	comp *httpCompiled,
	method string,
	normPath string,
	hasTrailing bool,
	useRawEscaped bool,
	r *http.Request,
	kvs []paramKV,
) (*compiledRoute, []paramKV) {
	if cr, outKVs := rt.matchExplicitMethod(comp, method, normPath, hasTrailing, useRawEscaped, r, kvs); cr != nil {
		return cr, outKVs
	}
	return rt.matchMountAny(comp, normPath, hasTrailing, useRawEscaped, r, kvs[:0])
}

func (rt *Router) matchExplicitMethod(
	comp *httpCompiled,
	method string,
	normPath string,
	hasTrailing bool,
	useRawEscaped bool,
	r *http.Request,
	kvs []paramKV,
) (*compiledRoute, []paramKV) {
	// 1. O(1) static route lookup.
	if !useRawEscaped {
		if byPath, ok := comp.staticByMethod[method]; ok {
			if candidates, exists := byPath[normPath]; exists {
				if cr, outKVs := rt.selectCandidate(candidates, hasTrailing, r, kvs); cr != nil {
					return cr, outKVs
				}
			}
		}
	} else if !containsEncodedSlash(normPath) {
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

func (rt *Router) matchMountAny(
	comp *httpCompiled,
	normPath string,
	hasTrailing bool,
	useRawEscaped bool,
	r *http.Request,
	kvs []paramKV,
) (*compiledRoute, []paramKV) {
	if len(comp.staticMountAny) > 0 {
		if !useRawEscaped {
			if candidates, exists := comp.staticMountAny[normPath]; exists {
				if cr, outKVs := rt.selectCandidate(candidates, hasTrailing, r, kvs); cr != nil {
					return cr, outKVs
				}
			}
		} else if !containsEncodedSlash(normPath) {
			if unescaped, err := url.PathUnescape(normPath); err == nil {
				if candidates, exists := comp.staticMountAny[unescaped]; exists {
					if cr, outKVs := rt.selectCandidate(candidates, hasTrailing, r, kvs); cr != nil {
						return cr, outKVs
					}
				}
			}
		}
	}
	if comp.treeMountAny == nil {
		return nil, kvs
	}
	pos := 0
	if len(normPath) > 0 && normPath[0] == '/' {
		pos = 1
	}
	return rt.walkRadix(comp.treeMountAny, normPath, pos, hasTrailing, useRawEscaped, r, kvs)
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

	// Interior repeated slashes were already screened out in ServeHTTP; do NOT skip extra '/'.
	if path[pos] == '/' {
		return nil, kvs
	}

	segStart := pos
	segEnd := segStart
	for segEnd < len(path) && path[segEnd] != '/' {
		segEnd++
	}
	rawSeg := path[segStart:segEnd]
	segVal := rawSeg
	if useRawEscaped {
		// Single-decode raw segment ONLY when '%' is actually present.
		if strings.IndexByte(rawSeg, '%') >= 0 {
			unesc, err := url.PathUnescape(rawSeg)
			if err != nil || strings.IndexByte(unesc, 0) >= 0 {
				return nil, kvs
			}
			segVal = unesc
		}
	}
	nextPos := segEnd
	if nextPos < len(path) && path[nextPos] == '/' {
		nextPos++
	}

	// Precedence 1: Exact static segment match (only if raw segment did not contain %2F).
	if (!useRawEscaped || !containsEncodedSlash(rawSeg)) && node.staticChildren != nil {
		if child, ok := node.staticChildren[segVal]; ok {
			if cr, outKVs := rt.walkRadix(child, path, nextPos, hasTrailing, useRawEscaped, r, kvs); cr != nil {
				return cr, outKVs
			}
		}
	}

	// Precedence 2: Constrained dynamic parameters (with full backtracking on deeper mismatch).
	baseLen := len(kvs)
	for _, edge := range node.constrainedParams {
		if edge.constraint.matches(segVal) {
			trial := append(kvs[:baseLen], paramKV{key: edge.paramName, val: segVal})
			if cr, outKVs := rt.walkRadix(edge.next, path, nextPos, hasTrailing, useRawEscaped, r, trial); cr != nil {
				return cr, outKVs
			}
		}
	}

	// Precedence 3: Unconstrained dynamic parameters (with full backtracking on deeper mismatch).
	for _, edge := range node.unconstrainedParams {
		trial := append(kvs[:baseLen], paramKV{key: edge.paramName, val: segVal})
		if cr, outKVs := rt.walkRadix(edge.next, path, nextPos, hasTrailing, useRawEscaped, r, trial); cr != nil {
			return cr, outKVs
		}
	}

	// Precedence 4: Terminal catch-all wildcard (*filepath or {filepath...}).
	if len(node.wildcardRoutes) > 0 {
		remainder := path[segStart:]
		if useRawEscaped && strings.IndexByte(remainder, '%') >= 0 {
			unesc, err := url.PathUnescape(remainder)
			if err != nil || strings.IndexByte(unesc, 0) >= 0 {
				return nil, kvs[:baseLen]
			}
			remainder = unesc
		}
		if hasDotTraversalSegment(remainder) {
			return nil, kvs[:baseLen]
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
	if !cr.isMount && (rt.slashPolicy == SlashStrict || rt.slashPolicy == SlashRedirect) && cr.trailingSlash != hasTrailing {
		return nil, kvs
	}
	if cr.version != "" {
		reqVer := extractRequestVersion(r, rt.versionHeader)
		if !strings.EqualFold(reqVer, cr.version) {
			return nil, kvs
		}
	}
	if cr.domain != nil {
		host := resolveEffectiveHost(r, rt.trustedHostPolicy)
		outKVs, ok := cr.domain.match(host, kvs)
		if !ok {
			return nil, kvs
		}
		return cr, outKVs
	}
	return cr, kvs
}

func extractRequestVersion(r *http.Request, versionHeader string) string {
	if r == nil || r.Header == nil {
		return ""
	}
	if v := strings.TrimSpace(r.Header.Get(versionHeader)); v != "" {
		return v
	}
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

func containsEncodedSlash(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '%' && s[i+1] == '2' && (s[i+2] == 'f' || s[i+2] == 'F') {
			return true
		}
	}
	return false
}

func hasDotTraversalSegment(s string) bool {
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
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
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

func validateGroupPrefix(prefix string) (string, error) {
	p := strings.TrimSpace(prefix)
	if p == "" || p == "/" {
		return "", nil
	}
	if p[0] != '/' {
		return "", fmt.Errorf("%w: group prefix %q must start with '/'", ErrInvalidPattern, prefix)
	}
	if strings.ContainsAny(p, "?#\x00\r\n") {
		return "", fmt.Errorf("%w: group prefix %q contains query, fragment, or control characters", ErrInvalidPattern, prefix)
	}
	if strings.Contains(p, "//") {
		return "", fmt.Errorf("%w: group prefix %q contains repeated '//' separators", ErrInvalidPattern, prefix)
	}
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return "", nil
	}
	if _, _, _, _, _, err := parseAndValidateHTTPPattern(p, DefaultMaxPatternBytes, DefaultMaxPatternSegments, DefaultMaxParamsPerRoute); err != nil {
		return "", err
	}
	return p, nil
}

func joinValidatedGroupPattern(cleanGroupPrefix, subPattern string) (string, error) {
	sub := strings.TrimSpace(subPattern)
	if cleanGroupPrefix == "" {
		if sub == "" {
			return "", fmt.Errorf("%w: empty route pattern", ErrInvalidPattern)
		}
		return sub, nil
	}
	if sub == "" || sub == "/" {
		if sub == "/" {
			return cleanGroupPrefix + "/", nil
		}
		return cleanGroupPrefix, nil
	}
	if sub[0] != '/' {
		return "", fmt.Errorf("%w: route pattern %q must start with '/'", ErrInvalidPattern, subPattern)
	}
	if strings.Contains(sub, "//") {
		return "", fmt.Errorf("%w: route pattern %q contains repeated '//' separators", ErrInvalidPattern, subPattern)
	}
	return cleanGroupPrefix + sub, nil
}

func compileAnchoredRegex(expr string) (*regexp.Regexp, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty constraint regex", ErrInvalidPattern)
	}
	anchored := trimmed
	if !strings.HasPrefix(anchored, "^") {
		anchored = "^(?:" + anchored + ")"
	}
	if !strings.HasSuffix(anchored, "$") {
		anchored = anchored + "$"
	}
	re, err := regexp.Compile(anchored)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPattern, err)
	}
	return re, nil
}

func isValidParamIdentifier(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func parseAndValidateHTTPPattern(
	rawPattern string,
	maxBytes int,
	maxSegments int,
	maxParams int,
) (normPattern string, hasTrailing bool, segs []parsedSegment, inline map[string]string, seenParams map[string]struct{}, err error) {
	p := strings.TrimSpace(rawPattern)
	if p == "" {
		return "", false, nil, nil, nil, fmt.Errorf("%w: empty pattern", ErrInvalidPattern)
	}
	if maxBytes > 0 && len(p) > maxBytes {
		return "", false, nil, nil, nil, fmt.Errorf("%w: pattern exceeds MaxPatternBytes (%d)", ErrInvalidPattern, maxBytes)
	}
	if p[0] != '/' {
		return "", false, nil, nil, nil, fmt.Errorf("%w: pattern %q must start with '/'", ErrInvalidPattern, rawPattern)
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c <= 0x1F || c == 0x7F || c == '?' || c == '#' {
			return "", false, nil, nil, nil, fmt.Errorf("%w: pattern %q contains forbidden query, fragment, or control character", ErrInvalidPattern, rawPattern)
		}
	}
	if strings.Contains(p, "//") {
		return "", false, nil, nil, nil, fmt.Errorf("%w: pattern %q contains empty segment '//'", ErrInvalidPattern, rawPattern)
	}

	seenParams = make(map[string]struct{})
	if p == "/" {
		return "/", false, nil, nil, seenParams, nil
	}

	hasTrailing = len(p) > 1 && p[len(p)-1] == '/'
	normPattern = p
	if hasTrailing {
		normPattern = p[:len(p)-1]
	}

	trimmed := normPattern[1:]
	parts := strings.Split(trimmed, "/")
	if maxSegments > 0 && len(parts) > maxSegments {
		return "", false, nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxPatternSegments (%d)", ErrInvalidPattern, rawPattern, maxSegments)
	}
	segs = make([]parsedSegment, 0, len(parts))

	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", false, nil, nil, nil, fmt.Errorf("%w: invalid segment %q in pattern %q", ErrInvalidPattern, part, rawPattern)
		}

		// Colon parameter ":id"
		if strings.HasPrefix(part, ":") {
			name := part[1:]
			if !isValidParamIdentifier(name) {
				return "", false, nil, nil, nil, fmt.Errorf("%w: invalid parameter segment %q in %q", ErrInvalidPattern, part, rawPattern)
			}
			if _, dup := seenParams[name]; dup {
				return "", false, nil, nil, nil, fmt.Errorf("%w: duplicate parameter %q in %q", ErrInvalidPattern, name, rawPattern)
			}
			seenParams[name] = struct{}{}
			if maxParams > 0 && len(seenParams) > maxParams {
				return "", false, nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxParamsPerRoute (%d)", ErrInvalidPattern, rawPattern, maxParams)
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: name})
			continue
		}

		// Star catch-all "*filepath"
		if strings.HasPrefix(part, "*") {
			if i != len(parts)-1 {
				return "", false, nil, nil, nil, fmt.Errorf("%w: catch-all %q must be the final segment in %q", ErrInvalidPattern, part, rawPattern)
			}
			name := part[1:]
			if name == "" {
				name = "wildcard"
			} else if !isValidParamIdentifier(name) {
				return "", false, nil, nil, nil, fmt.Errorf("%w: invalid catch-all parameter %q in %q", ErrInvalidPattern, part, rawPattern)
			}
			if _, dup := seenParams[name]; dup {
				return "", false, nil, nil, nil, fmt.Errorf("%w: duplicate parameter %q in %q", ErrInvalidPattern, name, rawPattern)
			}
			seenParams[name] = struct{}{}
			if maxParams > 0 && len(seenParams) > maxParams {
				return "", false, nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxParamsPerRoute (%d)", ErrInvalidPattern, rawPattern, maxParams)
			}
			segs = append(segs, parsedSegment{kind: segWildcard, paramName: name})
			continue
		}

		// Brace parameter "{id}", "{id:[0-9]+}", or Go 1.22+ catch-all "{filepath...}"
		if strings.ContainsAny(part, "{}") {
			if !strings.HasPrefix(part, "{") || !strings.HasSuffix(part, "}") || len(part) < 3 {
				return "", false, nil, nil, nil, fmt.Errorf("%w: unbalanced or partial brace segment %q in %q", ErrInvalidPattern, part, rawPattern)
			}
			inner := part[1 : len(part)-1]
			if strings.HasSuffix(inner, "...") {
				if i != len(parts)-1 {
					return "", false, nil, nil, nil, fmt.Errorf("%w: catch-all %q must be the final segment in %q", ErrInvalidPattern, part, rawPattern)
				}
				name := strings.TrimSuffix(inner, "...")
				if name == "" {
					name = "wildcard"
				} else if !isValidParamIdentifier(name) {
					return "", false, nil, nil, nil, fmt.Errorf("%w: invalid catch-all parameter %q in %q", ErrInvalidPattern, part, rawPattern)
				}
				if _, dup := seenParams[name]; dup {
					return "", false, nil, nil, nil, fmt.Errorf("%w: duplicate parameter %q in %q", ErrInvalidPattern, name, rawPattern)
				}
				seenParams[name] = struct{}{}
				if maxParams > 0 && len(seenParams) > maxParams {
					return "", false, nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxParamsPerRoute (%d)", ErrInvalidPattern, rawPattern, maxParams)
				}
				segs = append(segs, parsedSegment{kind: segWildcard, paramName: name})
				continue
			}

			paramName := inner
			regexExpr := ""
			if colonIdx := strings.IndexByte(inner, ':'); colonIdx >= 0 {
				paramName = inner[:colonIdx]
				regexExpr = inner[colonIdx+1:]
				if strings.TrimSpace(regexExpr) == "" {
					return "", false, nil, nil, nil, fmt.Errorf("%w: empty inline regex in %q", ErrInvalidPattern, part)
				}
			}
			if !isValidParamIdentifier(paramName) {
				return "", false, nil, nil, nil, fmt.Errorf("%w: invalid brace parameter %q in %q", ErrInvalidPattern, part, rawPattern)
			}
			if _, dup := seenParams[paramName]; dup {
				return "", false, nil, nil, nil, fmt.Errorf("%w: duplicate parameter %q in %q", ErrInvalidPattern, paramName, rawPattern)
			}
			seenParams[paramName] = struct{}{}
			if maxParams > 0 && len(seenParams) > maxParams {
				return "", false, nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxParamsPerRoute (%d)", ErrInvalidPattern, rawPattern, maxParams)
			}
			if regexExpr != "" {
				if inline == nil {
					inline = make(map[string]string)
				}
				inline[paramName] = regexExpr
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: paramName, inlineExpr: regexExpr})
			continue
		}

		// Static segment must not contain stray wildcard '*'
		if strings.ContainsRune(part, '*') {
			return "", false, nil, nil, nil, fmt.Errorf("%w: partial wildcard segment %q is unsupported in %q", ErrInvalidPattern, part, rawPattern)
		}
		segs = append(segs, parsedSegment{kind: segStatic, literal: part})
	}

	return normPattern, hasTrailing, segs, inline, seenParams, nil
}

func parseDomainPattern(domain string, seenParams map[string]struct{}, maxParams int) (*domainMatcher, error) {
	d := strings.ToLower(strings.TrimSpace(domain))
	d = strings.TrimSuffix(d, ".")
	if d == "" {
		return nil, fmt.Errorf("%w: empty domain pattern", ErrInvalidPattern)
	}
	// Bracketed IPv6 literal domain, e.g. "[::1]"
	if strings.HasPrefix(d, "[") && strings.HasSuffix(d, "]") {
		norm := normalizeRequestHost(d)
		if norm == "" {
			return nil, fmt.Errorf("%w: invalid IPv6 domain pattern %q", ErrInvalidPattern, domain)
		}
		return &domainMatcher{
			raw:         norm,
			isIPv6:      true,
			specificity: 2000,
		}, nil
	}

	parts := strings.Split(d, ".")
	segs := make([]parsedSegment, 0, len(parts))
	staticCount := 0
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("%w: empty label in domain pattern %q", ErrInvalidPattern, domain)
		}
		if strings.HasPrefix(p, ":") {
			name := p[1:]
			if !isValidParamIdentifier(name) {
				return nil, fmt.Errorf("%w: invalid domain param %q in %q", ErrInvalidPattern, p, domain)
			}
			if seenParams != nil {
				if _, dup := seenParams[name]; dup {
					return nil, fmt.Errorf("%w: duplicate domain/path parameter %q", ErrInvalidPattern, name)
				}
				seenParams[name] = struct{}{}
				if maxParams > 0 && len(seenParams) > maxParams {
					return nil, fmt.Errorf("%w: domain %q exceeds MaxParamsPerRoute (%d)", ErrInvalidPattern, domain, maxParams)
				}
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: name})
			continue
		}
		if strings.ContainsAny(p, "{}") {
			if !strings.HasPrefix(p, "{") || !strings.HasSuffix(p, "}") || len(p) < 3 {
				return nil, fmt.Errorf("%w: invalid domain brace label %q in %q", ErrInvalidPattern, p, domain)
			}
			name := p[1 : len(p)-1]
			if !isValidParamIdentifier(name) {
				return nil, fmt.Errorf("%w: invalid domain param %q in %q", ErrInvalidPattern, p, domain)
			}
			if seenParams != nil {
				if _, dup := seenParams[name]; dup {
					return nil, fmt.Errorf("%w: duplicate domain/path parameter %q", ErrInvalidPattern, name)
				}
				seenParams[name] = struct{}{}
				if maxParams > 0 && len(seenParams) > maxParams {
					return nil, fmt.Errorf("%w: domain %q exceeds MaxParamsPerRoute (%d)", ErrInvalidPattern, domain, maxParams)
				}
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: name})
			continue
		}
		if !isValidHostLabelValue(p) {
			return nil, fmt.Errorf("%w: invalid static domain label %q in %q", ErrInvalidPattern, p, domain)
		}
		staticCount++
		segs = append(segs, parsedSegment{kind: segStatic, literal: p})
	}

	spec := 100 + staticCount*10 + len(segs)
	if staticCount == len(segs) {
		spec = 1000 + len(segs)*10
	}
	return &domainMatcher{
		raw:         d,
		segments:    segs,
		specificity: spec,
	}, nil
}

func isValidHostLabelValue(s string) bool {
	if len(s) == 0 || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (dm *domainMatcher) match(host string, kvs []paramKV) ([]paramKV, bool) {
	if host == "" {
		return kvs, false
	}
	if dm.isIPv6 {
		return kvs, host == dm.raw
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

// JSON is an optional convenience helper that serializes v as UTF-8 JSON with the given HTTP status.
func JSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	return enc.Encode(v)
}

// ProblemDetails implements RFC 9457 Problem Details for HTTP APIs as an optional helper.
type ProblemDetails struct {
	Type     string              `json:"type"`
	Title    string              `json:"title"`
	Status   int                 `json:"status"`
	Detail   string              `json:"detail,omitempty"`
	Instance string              `json:"instance,omitempty"`
	Errors   map[string][]string `json:"errors,omitempty"`
}

// StatusCode implements StatusCoder so ProblemDetails can be returned directly from ErrorHandlerFunc if desired.
func (p ProblemDetails) StatusCode() int {
	if p.Status >= 400 && p.Status <= 599 {
		return p.Status
	}
	return http.StatusBadRequest
}

// Error implements the standard error interface on ProblemDetails.
func (p ProblemDetails) Error() string {
	if p.Detail != "" {
		return p.Detail
	}
	if p.Title != "" {
		return p.Title
	}
	return http.StatusText(p.StatusCode())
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

// TimeoutMiddleware attaches a cooperative context deadline d to incoming HTTP requests.
//
// In Go, context cancellation is cooperative: downstream operations that observe
// r.Context() (such as database queries, outbound HTTP calls, and streaming loops)
// abort promptly when d elapses, without spawning unsafe background goroutines that
// concurrently mutate http.ResponseWriter.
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
