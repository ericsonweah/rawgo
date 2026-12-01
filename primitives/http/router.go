package rawhttp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Routing validation and parameter errors.
var (
	ErrRouteConflict      = errors.New("rawhttp: conflicting route registration")
	ErrDuplicateRouteName = errors.New("rawhttp: duplicate route name")
	ErrInvalidPattern     = errors.New("rawhttp: invalid route pattern")
	ErrRouteNotFound      = errors.New("rawhttp: named route not found")
	ErrParamMissing       = errors.New("rawhttp: route parameter not found")
	ErrParamType          = errors.New("rawhttp: invalid route parameter format")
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

// Params holds extracted URL path and host/subdomain parameters for the active HTTP request.
type Params map[string]string

type routeCtxKey int

const (
	paramsCtxKey    routeCtxKey = 1
	routeInfoCtxKey routeCtxKey = 2
	fastRouteCtxKey routeCtxKey = 3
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
	if k, ok := key.(routeCtxKey); ok {
		switch k {
		case fastRouteCtxKey:
			return rc
		case paramsCtxKey:
			return rc.toParams()
		case routeInfoCtxKey:
			if rc.info != nil {
				return *rc.info
			}
		}
	}
	return rc.Context.Value(key)
}

// ParamsFromContext returns a map copy of all route path and domain parameters in ctx.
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
	if info, ok := ctx.Value(routeInfoCtxKey).(RouteInfo); ok {
		return info, true
	}
	return RouteInfo{}, false
}

// RouteInfo describes a registered HTTP route for introspection, URL generation, and observability.
type RouteInfo struct {
	Method      string            `json:"method"`
	Pattern     string            `json:"pattern"`
	Name        string            `json:"name,omitempty"`
	Host        string            `json:"host,omitempty"`
	Constraints map[string]string `json:"constraints,omitempty"`
	Defaults    map[string]string `json:"defaults,omitempty"`
	Metadata    map[string]any    `json:"metadata,omitempty"`
}

// RouterOptions configures a Router instance.
type RouterOptions struct {
	SlashPolicy              SlashPolicy
	StrictCleanPath          bool
	AllowEncodedSlashInParam bool
	DisableContextParams     bool
	NotFoundHandler          http.Handler
	MethodNotAllowedHandler  func(w http.ResponseWriter, r *http.Request, allow string)
}

type segKind uint8

const (
	segStatic segKind = iota
	segParam
	segWildcard
)

type parsedSegment struct {
	kind       segKind
	literal    string
	paramName  string
	inlineExpr string
}

type paramConstraint struct {
	expr string
	re   *regexp.Regexp
	fn   func(string) bool
}

type hostMatcher struct {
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
	parseErr      error
	name          string
	hostPattern   string
	host          *hostMatcher
	constraints   map[string]paramConstraint
	constraintErr error
	defaults      map[string]string
	metadata      map[string]any
	middlewares   []Middleware
	handler       http.Handler
}

type compiledRoute struct {
	entry         *routeEntry
	info          RouteInfo
	fullLabel     string
	chained       http.Handler
	trailingSlash bool
	host          *hostMatcher
	defaults      map[string]string
}

type compiledParamBranch struct {
	paramName  string
	constraint paramConstraint
	hasConstr  bool
	node       *radixNode
}

type compiledWildcardBranch struct {
	paramName string
	routes    []*compiledRoute
}

type radixNode struct {
	staticChildren      map[string]*radixNode
	constrainedParams   []*compiledParamBranch
	unconstrainedParams []*compiledParamBranch
	wildcards           []*compiledWildcardBranch
	routes              []*compiledRoute
}

type compiledSnapshot struct {
	staticFast  map[string]map[string][]*compiledRoute
	methodTrees map[string]*radixNode
	allMethods  []string
	byName      map[string]*routeEntry
	routeInfos  []RouteInfo
}

var kvSlicePool = sync.Pool{
	New: func() any {
		s := make([]paramKV, 0, 8)
		return &s
	},
}

// Router is RawGo's expressive, lock-free compiled HTTP router supporting static paths,
// constrained parameters, wildcards, route groups, host/subdomain matching, named routes,
// safe URL generation, and full bidirectional net/http interoperability.
type Router struct {
	mu                      sync.RWMutex
	opts                    RouterOptions
	globalMW                []Middleware
	entries                 []*routeEntry
	dirty                   atomic.Bool
	compiled                atomic.Pointer[compiledSnapshot]
	notFoundHandler         http.Handler
	methodNotAllowedHandler func(w http.ResponseWriter, r *http.Request, allow string)
}

// NewRouter creates a new Router with optional RouterOptions.
func NewRouter(opts ...RouterOptions) *Router {
	var o RouterOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	rt := &Router{
		opts:                    o,
		notFoundHandler:         o.NotFoundHandler,
		methodNotAllowedHandler: o.MethodNotAllowedHandler,
	}
	rt.dirty.Store(true)
	return rt
}

// Use registers one or more global middlewares executed on every matched route
// (and unmatched 404/405 responses when wrapped).
func (rt *Router) Use(mw ...Middleware) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, m := range mw {
		if m != nil {
			rt.globalMW = append(rt.globalMW, m)
		}
	}
	rt.dirty.Store(true)
}

// SetNotFoundHandler sets a custom handler for unmatched 404 requests.
func (rt *Router) SetNotFoundHandler(h http.Handler) {
	rt.mu.Lock()
	rt.notFoundHandler = h
	rt.mu.Unlock()
}

// SetMethodNotAllowedHandler sets a custom handler for 405 Method Not Allowed responses.
func (rt *Router) SetMethodNotAllowedHandler(fn func(w http.ResponseWriter, r *http.Request, allow string)) {
	rt.mu.Lock()
	rt.methodNotAllowedHandler = fn
	rt.mu.Unlock()
}

// Handle registers an http.Handler for method and pattern.
func (rt *Router) Handle(method, pattern string, handler http.Handler, mw ...Middleware) *Route {
	return rt.addRoute("", "", method, pattern, handler, mw)
}

// HandleFunc registers an http.HandlerFunc for method and pattern.
func (rt *Router) HandleFunc(method, pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.Handle(method, pattern, fn, mw...)
}

// Get registers a GET route.
func (rt *Router) Get(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.HandleFunc(http.MethodGet, pattern, fn, mw...)
}

// Post registers a POST route.
func (rt *Router) Post(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.HandleFunc(http.MethodPost, pattern, fn, mw...)
}

// Put registers a PUT route.
func (rt *Router) Put(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.HandleFunc(http.MethodPut, pattern, fn, mw...)
}

// Patch registers a PATCH route.
func (rt *Router) Patch(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.HandleFunc(http.MethodPatch, pattern, fn, mw...)
}

// Delete registers a DELETE route.
func (rt *Router) Delete(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.HandleFunc(http.MethodDelete, pattern, fn, mw...)
}

// Head registers an explicit HEAD route.
func (rt *Router) Head(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.HandleFunc(http.MethodHead, pattern, fn, mw...)
}

// Options registers an explicit OPTIONS route.
func (rt *Router) Options(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.HandleFunc(http.MethodOptions, pattern, fn, mw...)
}

// Match registers a handler for multiple explicit HTTP methods.
func (rt *Router) Match(methods []string, pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	var entries []*routeEntry
	for _, m := range methods {
		r := rt.HandleFunc(m, pattern, fn, mw...)
		entries = append(entries, r.entries...)
	}
	return &Route{router: rt, entries: entries}
}

// Any registers a handler for GET, HEAD, POST, PUT, PATCH, DELETE, and OPTIONS.
func (rt *Router) Any(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return rt.Match([]string{
		http.MethodGet, http.MethodHead, http.MethodPost,
		http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions,
	}, pattern, fn, mw...)
}

// Mount attaches a sub-handler at prefix (matching both exact prefix and prefix/*wildcard)
// while keeping the full request path intact.
func (rt *Router) Mount(prefix string, h http.Handler, mw ...Middleware) {
	clean := normalizeGroupPrefix(prefix)
	if clean == "" {
		rt.Any("/*_mount", h.ServeHTTP, mw...)
		rt.Any("/", h.ServeHTTP, mw...)
		return
	}
	rt.Any(clean, h.ServeHTTP, mw...)
	rt.Any(clean+"/*_mount", h.ServeHTTP, mw...)
}

// MountStrip attaches a sub-handler at prefix and strips prefix from r.URL.Path before invoking h.
func (rt *Router) MountStrip(prefix string, h http.Handler, mw ...Middleware) {
	clean := normalizeGroupPrefix(prefix)
	if clean == "" {
		rt.Mount("/", h, mw...)
		return
	}
	stripped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, clean)
		if p == "" || !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		r2 := new(http.Request)
		*r2 = *r
		u2 := new(url.URL)
		*u2 = *r.URL
		u2.Path = p
		u2.RawPath = ""
		r2.URL = u2
		h.ServeHTTP(w, r2)
	})
	rt.Mount(clean, stripped, mw...)
}

// Group creates a RouteGroup with a common path prefix and optional group-scoped middlewares.
func (rt *Router) Group(prefix string, mw ...Middleware) *RouteGroup {
	return &RouteGroup{
		router:      rt,
		prefix:      normalizeGroupPrefix(prefix),
		middlewares: cloneMiddlewares(mw),
	}
}

// Host creates a RouteGroup scoped to a host or parameterized subdomain pattern
// (e.g. "api.example.com" or "{tenant}.example.com").
func (rt *Router) Host(hostPattern string, mw ...Middleware) *RouteGroup {
	return &RouteGroup{
		router:      rt,
		hostPattern: strings.ToLower(strings.TrimSpace(hostPattern)),
		middlewares: cloneMiddlewares(mw),
	}
}

// Domain is an alias for Host.
func (rt *Router) Domain(hostPattern string, mw ...Middleware) *RouteGroup {
	return rt.Host(hostPattern, mw...)
}

func (rt *Router) addRoute(hostPattern, namePrefix, method, rawPattern string, handler http.Handler, mw []Middleware) *Route {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	if handler == nil {
		handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	}
	m := strings.ToUpper(strings.TrimSpace(method))
	rawTrim := strings.TrimSpace(rawPattern)
	hasTrailing := len(rawTrim) > 1 && strings.HasSuffix(rawTrim, "/")
	norm := normalizePattern(rawTrim)
	segs, inlineConstr, parseErr := parsePatternSegments(norm)
	if m == "" {
		parseErr = fmt.Errorf("%w: empty HTTP method for pattern %q", ErrInvalidPattern, rawPattern)
	}

	var hm *hostMatcher
	if hostPattern != "" {
		var err error
		hm, err = parseHostPattern(hostPattern)
		if err != nil && parseErr == nil {
			parseErr = fmt.Errorf("%w: %v", ErrInvalidPattern, err)
		}
	}

	constraints := make(map[string]paramConstraint)
	var constraintErr error
	for pName, expr := range inlineConstr {
		re, err := compileAnchoredRegex(expr)
		if err != nil && constraintErr == nil {
			constraintErr = fmt.Errorf("%w: invalid regex %q for parameter %q: %v", ErrInvalidPattern, expr, pName, err)
		}
		constraints[pName] = paramConstraint{expr: expr, re: re}
	}

	entry := &routeEntry{
		id:            len(rt.entries) + 1,
		method:        m,
		rawPattern:    rawTrim,
		pattern:       norm,
		trailingSlash: hasTrailing,
		segments:      segs,
		parseErr:      parseErr,
		name:          namePrefix,
		hostPattern:   hostPattern,
		host:          hm,
		constraints:   constraints,
		constraintErr: constraintErr,
		defaults:      make(map[string]string),
		metadata:      make(map[string]any),
		middlewares:   cloneMiddlewares(mw),
		handler:       handler,
	}
	rt.entries = append(rt.entries, entry)
	rt.dirty.Store(true)
	return &Route{router: rt, entries: []*routeEntry{entry}, namePrefix: namePrefix}
}

// Route represents one or more registered route entries and provides fluent configuration
// for naming, parameter constraints, defaults, and metadata.
type Route struct {
	router     *Router
	entries    []*routeEntry
	namePrefix string
}

// Name assigns a unique route name (prefixed by any enclosing RouteGroup's NamePrefix).
func (r *Route) Name(name string) *Route {
	r.router.mu.Lock()
	defer r.router.mu.Unlock()
	trimmed := strings.TrimSpace(name)
	for idx, e := range r.entries {
		full := r.namePrefix + trimmed
		if idx > 0 && full != "" {
			full = full + "." + strings.ToLower(e.method)
		}
		e.name = full
	}
	r.router.dirty.Store(true)
	return r
}

// Where constrains parameter param to match regular expression expr.
func (r *Route) Where(param, expr string) *Route {
	r.router.mu.Lock()
	defer r.router.mu.Unlock()
	re, err := compileAnchoredRegex(expr)
	for _, e := range r.entries {
		if err != nil && e.constraintErr == nil {
			e.constraintErr = fmt.Errorf("%w: invalid regex %q for parameter %q: %v", ErrInvalidPattern, expr, param, err)
		}
		e.constraints[param] = paramConstraint{expr: expr, re: re}
	}
	r.router.dirty.Store(true)
	return r
}

// WhereInt constrains the given parameters to base-10 digits ("[0-9]+").
func (r *Route) WhereInt(params ...string) *Route {
	for _, p := range params {
		r.Where(p, `[0-9]+`)
	}
	return r
}

// WhereAlpha constrains the given parameters to ASCII letters ("[A-Za-z]+").
func (r *Route) WhereAlpha(params ...string) *Route {
	for _, p := range params {
		r.Where(p, `[A-Za-z]+`)
	}
	return r
}

// WhereAlphaNumeric constrains the given parameters to ASCII letters and digits ("[A-Za-z0-9]+").
func (r *Route) WhereAlphaNumeric(params ...string) *Route {
	for _, p := range params {
		r.Where(p, `[A-Za-z0-9]+`)
	}
	return r
}

// WhereUUID constrains the given parameters to standard 36-character UUID strings.
func (r *Route) WhereUUID(params ...string) *Route {
	for _, p := range params {
		r.Where(p, `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	}
	return r
}

// WhereIn constrains param to one of the allowed literal values.
func (r *Route) WhereIn(param string, allowed ...string) *Route {
	escaped := make([]string, 0, len(allowed))
	for _, a := range allowed {
		if a != "" {
			escaped = append(escaped, regexp.QuoteMeta(a))
		}
	}
	if len(escaped) == 0 {
		return r
	}
	return r.Where(param, strings.Join(escaped, "|"))
}

// WhereFunc constrains param using a custom predicate function.
func (r *Route) WhereFunc(param, label string, fn func(string) bool) *Route {
	r.router.mu.Lock()
	defer r.router.mu.Unlock()
	if label == "" {
		label = "func"
	}
	for _, e := range r.entries {
		if fn == nil && e.constraintErr == nil {
			e.constraintErr = fmt.Errorf("%w: nil WhereFunc for parameter %q", ErrInvalidPattern, param)
		}
		e.constraints[param] = paramConstraint{expr: "fn:" + label, fn: fn}
	}
	r.router.dirty.Store(true)
	return r
}

// Defaults sets a default parameter value used by URL generation and parameter lookup.
func (r *Route) Defaults(key, val string) *Route {
	r.router.mu.Lock()
	defer r.router.mu.Unlock()
	for _, e := range r.entries {
		e.defaults[key] = val
	}
	r.router.dirty.Store(true)
	return r
}

// WithMeta attaches arbitrary metadata key/value pairs to the route for inspection or middleware policy.
func (r *Route) WithMeta(key string, val any) *Route {
	r.router.mu.Lock()
	defer r.router.mu.Unlock()
	for _, e := range r.entries {
		e.metadata[key] = val
	}
	r.router.dirty.Store(true)
	return r
}

// RouteGroup scopes a collection of routes under a shared prefix, host pattern,
// name prefix, and middleware stack.
type RouteGroup struct {
	router      *Router
	prefix      string
	hostPattern string
	namePrefix  string
	middlewares []Middleware
}

// Use appends middlewares to the group.
func (g *RouteGroup) Use(mw ...Middleware) *RouteGroup {
	for _, m := range mw {
		if m != nil {
			g.middlewares = append(g.middlewares, m)
		}
	}
	return g
}

// NamePrefix returns a child RouteGroup whose routes inherit the given name prefix.
func (g *RouteGroup) NamePrefix(prefix string) *RouteGroup {
	cp := *g
	cp.namePrefix = g.namePrefix + strings.TrimSpace(prefix)
	cp.middlewares = cloneMiddlewares(g.middlewares)
	return &cp
}

// Host returns a child RouteGroup restricted to hostPattern.
func (g *RouteGroup) Host(hostPattern string) *RouteGroup {
	cp := *g
	cp.hostPattern = strings.ToLower(strings.TrimSpace(hostPattern))
	cp.middlewares = cloneMiddlewares(g.middlewares)
	return &cp
}

// Group creates a nested child RouteGroup.
func (g *RouteGroup) Group(prefix string, mw ...Middleware) *RouteGroup {
	combinedMW := make([]Middleware, 0, len(g.middlewares)+len(mw))
	combinedMW = append(combinedMW, g.middlewares...)
	for _, m := range mw {
		if m != nil {
			combinedMW = append(combinedMW, m)
		}
	}
	return &RouteGroup{
		router:      g.router,
		prefix:      normalizeGroupPrefix(joinGroupPatterns(g.prefix, prefix)),
		hostPattern: g.hostPattern,
		namePrefix:  g.namePrefix,
		middlewares: combinedMW,
	}
}

// Handle registers an http.Handler within the RouteGroup.
func (g *RouteGroup) Handle(method, pattern string, h http.Handler, mw ...Middleware) *Route {
	combinedMW := make([]Middleware, 0, len(g.middlewares)+len(mw))
	combinedMW = append(combinedMW, g.middlewares...)
	for _, m := range mw {
		if m != nil {
			combinedMW = append(combinedMW, m)
		}
	}
	fullPattern := joinGroupPatterns(g.prefix, pattern)
	return g.router.addRoute(g.hostPattern, g.namePrefix, method, fullPattern, h, combinedMW)
}

// HandleFunc registers an http.HandlerFunc within the RouteGroup.
func (g *RouteGroup) HandleFunc(method, pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return g.Handle(method, pattern, fn, mw...)
}

// Get registers a GET route in the group.
func (g *RouteGroup) Get(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return g.HandleFunc(http.MethodGet, pattern, fn, mw...)
}

// Post registers a POST route in the group.
func (g *RouteGroup) Post(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return g.HandleFunc(http.MethodPost, pattern, fn, mw...)
}

// Put registers a PUT route in the group.
func (g *RouteGroup) Put(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return g.HandleFunc(http.MethodPut, pattern, fn, mw...)
}

// Patch registers a PATCH route in the group.
func (g *RouteGroup) Patch(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return g.HandleFunc(http.MethodPatch, pattern, fn, mw...)
}

// Delete registers a DELETE route in the group.
func (g *RouteGroup) Delete(pattern string, fn http.HandlerFunc, mw ...Middleware) *Route {
	return g.HandleFunc(http.MethodDelete, pattern, fn, mw...)
}

// Validate checks all registered routes for invalid patterns, bad constraints,
// duplicate route names, or structural route conflicts.
func (rt *Router) Validate() error {
	_, err := rt.Compile()
	return err
}

// MustCompile compiles the routing table and panics if any validation or conflict error exists.
func (rt *Router) MustCompile() *Router {
	if _, err := rt.Compile(); err != nil {
		panic(err)
	}
	return rt
}

// Compile validates all registered routes and builds an immutable, lock-free radix dispatch snapshot.
func (rt *Router) Compile() (*compiledSnapshot, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.compileLocked()
}

func (rt *Router) compileLocked() (*compiledSnapshot, error) {
	snap := &compiledSnapshot{
		staticFast:  make(map[string]map[string][]*compiledRoute),
		methodTrees: make(map[string]*radixNode),
		byName:      make(map[string]*routeEntry),
		routeInfos:  make([]RouteInfo, 0, len(rt.entries)),
	}
	seenConflictKeys := make(map[string]string)
	methodSet := make(map[string]struct{})

	for _, e := range rt.entries {
		if e.parseErr != nil {
			return nil, e.parseErr
		}
		if e.constraintErr != nil {
			return nil, e.constraintErr
		}
		if e.name != "" {
			if prev, exists := snap.byName[e.name]; exists {
				return nil, fmt.Errorf("%w: route name %q registered on both %q and %q",
					ErrDuplicateRouteName, e.name, prev.method+" "+prev.pattern, e.method+" "+e.pattern)
			}
			snap.byName[e.name] = e
		}

		conflictKey := buildConflictSignature(e, rt.opts.SlashPolicy)
		if prevPat, dup := seenConflictKeys[conflictKey]; dup {
			return nil, fmt.Errorf("%w: %s %s conflicts with %s", ErrRouteConflict, e.method, e.rawPattern, prevPat)
		}
		seenConflictKeys[conflictKey] = e.method + " " + e.rawPattern

		constrMap := make(map[string]string, len(e.constraints))
		for k, v := range e.constraints {
			constrMap[k] = v.expr
		}
		defCopy := make(map[string]string, len(e.defaults))
		for k, v := range e.defaults {
			defCopy[k] = v
		}
		metaCopy := make(map[string]any, len(e.metadata))
		for k, v := range e.metadata {
			metaCopy[k] = v
		}

		info := RouteInfo{
			Method:      e.method,
			Pattern:     e.pattern,
			Name:        e.name,
			Host:        e.hostPattern,
			Constraints: constrMap,
			Defaults:    defCopy,
			Metadata:    metaCopy,
		}
		snap.routeInfos = append(snap.routeInfos, info)

		allMW := make([]Middleware, 0, len(rt.globalMW)+len(e.middlewares))
		allMW = append(allMW, rt.globalMW...)
		allMW = append(allMW, e.middlewares...)
		chained := Chain(e.handler, allMW...)

		cr := &compiledRoute{
			entry:         e,
			info:          info,
			fullLabel:     e.method + " " + e.pattern,
			chained:       chained,
			trailingSlash: e.trailingSlash,
			host:          e.host,
			defaults:      defCopy,
		}

		root := snap.methodTrees[e.method]
		if root == nil {
			root = &radixNode{}
			snap.methodTrees[e.method] = root
			methodSet[e.method] = struct{}{}
		}
		insertCompiledRoute(root, e.segments, e.constraints, cr)

		isStatic := true
		for _, seg := range e.segments {
			if seg.kind != segStatic {
				isStatic = false
				break
			}
		}
		if isStatic {
			mMap := snap.staticFast[e.method]
			if mMap == nil {
				mMap = make(map[string][]*compiledRoute)
				snap.staticFast[e.method] = mMap
			}
			mMap[e.pattern] = append(mMap[e.pattern], cr)
		}
	}

	for m := range methodSet {
		snap.allMethods = append(snap.allMethods, m)
	}
	sort.Strings(snap.allMethods)

	rt.compiled.Store(snap)
	rt.dirty.Store(false)
	return snap, nil
}

func (rt *Router) getSnapshot() *compiledSnapshot {
	if !rt.dirty.Load() {
		if snap := rt.compiled.Load(); snap != nil {
			return snap
		}
	}
	snap, err := rt.Compile()
	if err != nil {
		if prev := rt.compiled.Load(); prev != nil {
			return prev
		}
		return &compiledSnapshot{
			methodTrees: make(map[string]*radixNode),
			byName:      make(map[string]*routeEntry),
		}
	}
	return snap
}

// Routes returns metadata for all registered routes in registration order.
func (rt *Router) Routes() []RouteInfo {
	snap := rt.getSnapshot()
	out := make([]RouteInfo, len(snap.routeInfos))
	copy(out, snap.routeInfos)
	return out
}

// URL builds a path for a named route using key/value pairs (e.g. URL("users.show", "id", "42")),
// validating parameter constraints and RFC 3986 path-escaping every segment.
func (rt *Router) URL(name string, pairs ...string) (string, error) {
	if len(pairs)%2 != 0 {
		return "", fmt.Errorf("%w: URL requires even number of key/value arguments", ErrParamMissing)
	}
	params := make(map[string]string, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		params[pairs[i]] = pairs[i+1]
	}
	return rt.URLQuery(name, params, nil)
}

// URLQuery builds a path and optional query string for a named route.
func (rt *Router) URLQuery(name string, params map[string]string, query url.Values) (string, error) {
	snap := rt.getSnapshot()
	e, ok := snap.byName[strings.TrimSpace(name)]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrRouteNotFound, name)
	}

	if len(e.segments) == 0 {
		if len(query) > 0 {
			return "/?" + query.Encode(), nil
		}
		return "/", nil
	}

	var b strings.Builder
	for _, seg := range e.segments {
		b.WriteByte('/')
		switch seg.kind {
		case segStatic:
			b.WriteString(seg.literal)
		case segParam:
			val, found := params[seg.paramName]
			if !found || val == "" {
				val, found = e.defaults[seg.paramName]
			}
			if !found || val == "" {
				return "", fmt.Errorf("%w: missing parameter %q for route %q", ErrParamMissing, seg.paramName, name)
			}
			if c, hasC := e.constraints[seg.paramName]; hasC && !c.matches(val) {
				return "", fmt.Errorf("%w: parameter %q=%q fails constraint %q", ErrParamType, seg.paramName, val, c.expr)
			}
			b.WriteString(url.PathEscape(val))
		case segWildcard:
			val, found := params[seg.paramName]
			if !found || val == "" {
				val, found = e.defaults[seg.paramName]
			}
			if !found {
				return "", fmt.Errorf("%w: missing wildcard %q for route %q", ErrParamMissing, seg.paramName, name)
			}
			parts := strings.Split(strings.TrimPrefix(val, "/"), "/")
			for i, p := range parts {
				if i > 0 {
					b.WriteByte('/')
				}
				b.WriteString(url.PathEscape(p))
			}
		}
	}
	if e.trailingSlash && b.Len() > 1 {
		b.WriteByte('/')
	}
	if len(query) > 0 {
		b.WriteByte('?')
		b.WriteString(query.Encode())
	}
	return b.String(), nil
}

// ServeHTTP dispatches incoming HTTP requests across the compiled routing tree.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.Path
	rawEscaped := r.URL.RawPath
	if rawEscaped == "" && strings.IndexByte(rawPath, '%') >= 0 {
		rawEscaped = rawPath
	}

	// Reject null bytes in decoded or raw path.
	if strings.IndexByte(rawPath, 0) >= 0 || (rawEscaped != "" && containsEncodedNullByte(rawEscaped)) {
		http.Error(w, "Bad Request: invalid path encoding", http.StatusBadRequest)
		return
	}

	// Reject dot-segment path traversal ("/.." or "../") before routing.
	if hasPathTraversalSegment(rawPath) || (rawEscaped != "" && hasPathTraversalSegment(rawEscaped)) {
		http.Error(w, "Bad Request: path traversal not permitted", http.StatusBadRequest)
		return
	}

	// Isolate encoded slashes (%2F / %2f) so they are never silently treated as path separators.
	if !rt.opts.AllowEncodedSlashInParam && rawEscaped != "" && containsEncodedSlash(rawEscaped) {
		rt.serveNotFound(w, r)
		return
	}

	snap := rt.getSnapshot()
	method := r.Method
	hasTrailing := len(rawPath) > 1 && rawPath[len(rawPath)-1] == '/'
	cleanPath := trimTrailingSlashFast(rawPath)

	// Fast O(1) static route lookup before allocating/borrowing parameter slices.
	if mMap := snap.staticFast[method]; mMap != nil {
		if candidates := mMap[cleanPath]; len(candidates) > 0 {
			if len(candidates) == 1 && candidates[0].host == nil &&
				(rt.opts.SlashPolicy == SlashNormalize || candidates[0].trailingSlash == hasTrailing) {
				rt.dispatchMatched(w, r, candidates[0], nil)
				return
			}
			if matched, kvs := rt.selectCandidate(candidates, hasTrailing, r, nil); matched != nil {
				rt.dispatchMatched(w, r, matched, kvs)
				return
			}
		}
	}

	kvsPtr := kvSlicePool.Get().(*[]paramKV)
	kvs := (*kvsPtr)[:0]
	defer func() {
		*kvsPtr = kvs[:0]
		kvSlicePool.Put(kvsPtr)
	}()

	var matched *compiledRoute
	if root := snap.methodTrees[method]; root != nil {
		matched, kvs = rt.matchTree(root, cleanPath, hasTrailing, r, kvs)
	}
	// Automatic HEAD fallback to GET when HEAD is not explicitly registered.
	if matched == nil && method == http.MethodHead {
		if getRoot := snap.methodTrees[http.MethodGet]; getRoot != nil {
			matched, kvs = rt.matchTree(getRoot, cleanPath, hasTrailing, r, kvs[:0])
		}
	}

	if matched != nil {
		rt.dispatchMatched(w, r, matched, kvs)
		return
	}

	// If SlashRedirect is enabled, check whether the opposite trailing-slash form matches.
	if rt.opts.SlashPolicy == SlashRedirect && len(rawPath) > 1 {
		if root := snap.methodTrees[method]; root != nil {
			if alt, _ := rt.matchTree(root, cleanPath, !hasTrailing, r, kvs[:0]); alt != nil {
				target := cleanPath
				if !hasTrailing {
					target = cleanPath + "/"
				}
				// Guard against scheme-relative "//evil.com" open redirect.
				if strings.HasPrefix(target, "//") {
					target = "/" + strings.TrimLeft(target, "/")
				}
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
	}

	// Check if other HTTP methods match this path (for 405 Method Not Allowed or automatic OPTIONS).
	allowed := rt.findAllowedMethods(snap, cleanPath, hasTrailing, r, kvs[:0])
	if len(allowed) > 0 {
		allowHeader := strings.Join(allowed, ", ")
		if method == http.MethodOptions {
			rt.serveAutomaticOptions(w, r, allowHeader)
			return
		}
		rt.serveMethodNotAllowed(w, r, allowHeader)
		return
	}

	rt.serveNotFound(w, r)
}

func (rt *Router) serveAutomaticOptions(w http.ResponseWriter, r *http.Request, allow string) {
	rt.mu.RLock()
	mw := rt.globalMW
	rt.mu.RUnlock()

	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", allow)
		w.WriteHeader(http.StatusNoContent)
	})
	if len(mw) > 0 {
		Chain(h, mw...).ServeHTTP(w, r)
		return
	}
	h.ServeHTTP(w, r)
}

func (rt *Router) dispatchMatched(w http.ResponseWriter, r *http.Request, cr *compiledRoute, kvs []paramKV) {
	for i := range kvs {
		r.SetPathValue(kvs[i].key, kvs[i].val)
	}
	for k, v := range cr.defaults {
		if r.PathValue(k) == "" {
			r.SetPathValue(k, v)
		}
	}
	if !rt.opts.DisableContextParams {
		rCtx := r.Context()
		if src, ok := rCtx.(*serverRequestCtx); ok && src.rc.info == nil {
			src.matchedLabel = cr.fullLabel
			src.rc.defaults = cr.defaults
			src.rc.info = &cr.info
			for i := range kvs {
				if src.rc.inlineN < len(src.rc.inline) {
					src.rc.inline[src.rc.inlineN] = kvs[i]
					src.rc.inlineN++
				} else {
					src.rc.overflow = append(src.rc.overflow, kvs[i])
				}
			}
			cr.chained.ServeHTTP(w, r)
			return
		}
		if src := serverReqCtxFrom(rCtx); src != nil {
			src.matchedLabel = cr.fullLabel
		}
		rc := &routeContext{
			Context:  rCtx,
			defaults: cr.defaults,
			info:     &cr.info,
		}
		for i := range kvs {
			if rc.inlineN < len(rc.inline) {
				rc.inline[rc.inlineN] = kvs[i]
				rc.inlineN++
			} else {
				rc.overflow = append(rc.overflow, kvs[i])
			}
		}
		r = r.WithContext(rc)
	} else if src := serverReqCtxFrom(r.Context()); src != nil {
		src.matchedLabel = cr.fullLabel
	}
	cr.chained.ServeHTTP(w, r)
}

func (rt *Router) findAllowedMethods(snap *compiledSnapshot, cleanPath string, hasTrailing bool, r *http.Request, kvs []paramKV) []string {
	var allowed []string
	hasGet := false
	hasHead := false
	hasOptions := false
	for _, m := range snap.allMethods {
		root := snap.methodTrees[m]
		if root == nil {
			continue
		}
		if matched, _ := rt.matchTree(root, cleanPath, hasTrailing, r, kvs[:0]); matched != nil {
			allowed = append(allowed, m)
			if m == http.MethodGet {
				hasGet = true
			}
			if m == http.MethodHead {
				hasHead = true
			}
			if m == http.MethodOptions {
				hasOptions = true
			}
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	if hasGet && !hasHead {
		allowed = append(allowed, http.MethodHead)
	}
	if !hasOptions {
		allowed = append(allowed, http.MethodOptions)
	}
	sort.Strings(allowed)
	return allowed
}

func (rt *Router) serveNotFound(w http.ResponseWriter, r *http.Request) {
	rt.mu.RLock()
	h := rt.notFoundHandler
	mw := rt.globalMW
	rt.mu.RUnlock()

	if h == nil {
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = WriteProblem(w, r, ProblemDetails{
				Status: http.StatusNotFound,
				Title:  "Not Found",
				Detail: "The requested resource could not be found.",
			})
		})
	}
	if len(mw) > 0 {
		h = Chain(h, mw...)
	}
	h.ServeHTTP(w, r)
}

func (rt *Router) serveMethodNotAllowed(w http.ResponseWriter, r *http.Request, allow string) {
	rt.mu.RLock()
	fn := rt.methodNotAllowedHandler
	mw := rt.globalMW
	rt.mu.RUnlock()

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", allow)
		if fn != nil {
			fn(w, r, allow)
			return
		}
		_ = WriteProblem(w, r, ProblemDetails{
			Status: http.StatusMethodNotAllowed,
			Title:  "Method Not Allowed",
			Detail: fmt.Sprintf("Method %s is not allowed for this resource. Allowed: %s", r.Method, allow),
		})
	})
	if len(mw) > 0 {
		Chain(h, mw...).ServeHTTP(w, r)
		return
	}
	h.ServeHTTP(w, r)
}

func insertCompiledRoute(root *radixNode, segs []parsedSegment, constraints map[string]paramConstraint, cr *compiledRoute) {
	curr := root
	for _, seg := range segs {
		switch seg.kind {
		case segStatic:
			if curr.staticChildren == nil {
				curr.staticChildren = make(map[string]*radixNode)
			}
			next := curr.staticChildren[seg.literal]
			if next == nil {
				next = &radixNode{}
				curr.staticChildren[seg.literal] = next
			}
			curr = next
		case segParam:
			c, hasC := constraints[seg.paramName]
			if hasC {
				var found *compiledParamBranch
				for _, b := range curr.constrainedParams {
					if b.paramName == seg.paramName && b.constraint.expr == c.expr {
						found = b
						break
					}
				}
				if found == nil {
					found = &compiledParamBranch{
						paramName:  seg.paramName,
						constraint: c,
						hasConstr:  true,
						node:       &radixNode{},
					}
					curr.constrainedParams = append(curr.constrainedParams, found)
				}
				curr = found.node
			} else {
				var found *compiledParamBranch
				for _, b := range curr.unconstrainedParams {
					if b.paramName == seg.paramName {
						found = b
						break
					}
				}
				if found == nil {
					found = &compiledParamBranch{
						paramName: seg.paramName,
						node:      &radixNode{},
					}
					curr.unconstrainedParams = append(curr.unconstrainedParams, found)
				}
				curr = found.node
			}
		case segWildcard:
			var found *compiledWildcardBranch
			for _, wb := range curr.wildcards {
				if wb.paramName == seg.paramName {
					found = wb
					break
				}
			}
			if found == nil {
				found = &compiledWildcardBranch{paramName: seg.paramName}
				curr.wildcards = append(curr.wildcards, found)
			}
			found.routes = append(found.routes, cr)
			return
		}
	}
	curr.routes = append(curr.routes, cr)
}

func (rt *Router) matchTree(root *radixNode, cleanPath string, hasTrailing bool, r *http.Request, kvs []paramKV) (*compiledRoute, []paramKV) {
	trimmed := strings.TrimPrefix(cleanPath, "/")
	if trimmed == "" {
		return rt.selectCandidate(root.routes, hasTrailing, r, kvs)
	}
	return rt.matchNode(root, trimmed, hasTrailing, r, kvs)
}

func (rt *Router) matchNode(node *radixNode, rem string, hasTrailing bool, r *http.Request, kvs []paramKV) (*compiledRoute, []paramKV) {
	baseLen := len(kvs)
	if rem == "" {
		if cr, outKVs := rt.selectCandidate(node.routes, hasTrailing, r, kvs); cr != nil {
			return cr, outKVs
		}
		for _, wb := range node.wildcards {
			kvs = append(kvs[:baseLen], paramKV{key: wb.paramName, val: ""})
			if cr, outKVs := rt.selectCandidate(wb.routes, hasTrailing, r, kvs); cr != nil {
				return cr, outKVs
			}
		}
		return nil, kvs[:baseLen]
	}

	var seg, nextRem string
	if slashIdx := strings.IndexByte(rem, '/'); slashIdx >= 0 {
		seg = rem[:slashIdx]
		nextRem = rem[slashIdx+1:]
		if !rt.opts.StrictCleanPath {
			for strings.HasPrefix(nextRem, "/") {
				nextRem = nextRem[1:]
			}
		}
	} else {
		seg = rem
		nextRem = ""
	}

	// 1. Static segment priority
	if node.staticChildren != nil {
		if child := node.staticChildren[seg]; child != nil {
			if cr, outKVs := rt.matchNode(child, nextRem, hasTrailing, r, kvs[:baseLen]); cr != nil {
				return cr, outKVs
			}
		}
	}

	// 2. Constrained parameter priority
	for _, pb := range node.constrainedParams {
		if pb.constraint.matches(seg) {
			kvs = append(kvs[:baseLen], paramKV{key: pb.paramName, val: seg})
			if cr, outKVs := rt.matchNode(pb.node, nextRem, hasTrailing, r, kvs); cr != nil {
				return cr, outKVs
			}
		}
	}

	// 3. Unconstrained parameter priority
	for _, pb := range node.unconstrainedParams {
		kvs = append(kvs[:baseLen], paramKV{key: pb.paramName, val: seg})
		if cr, outKVs := rt.matchNode(pb.node, nextRem, hasTrailing, r, kvs); cr != nil {
			return cr, outKVs
		}
	}

	// 4. Catch-all wildcard priority
	if len(node.wildcards) > 0 && !hasPathTraversalSegment(rem) {
		for _, wb := range node.wildcards {
			kvs = append(kvs[:baseLen], paramKV{key: wb.paramName, val: rem})
			if cr, outKVs := rt.selectCandidate(wb.routes, hasTrailing, r, kvs); cr != nil {
				return cr, outKVs
			}
		}
	}

	return nil, kvs[:baseLen]
}

func (rt *Router) selectCandidate(candidates []*compiledRoute, hasTrailing bool, r *http.Request, kvs []paramKV) (*compiledRoute, []paramKV) {
	baseLen := len(kvs)
	// Prefer host-specific candidates before host-wildcard candidates.
	for _, cr := range candidates {
		if cr.host != nil {
			if matched, outKVs := rt.selectSingleCandidate(cr, hasTrailing, r, kvs[:baseLen]); matched != nil {
				return matched, outKVs
			}
		}
	}
	for _, cr := range candidates {
		if cr.host == nil {
			if matched, outKVs := rt.selectSingleCandidate(cr, hasTrailing, r, kvs[:baseLen]); matched != nil {
				return matched, outKVs
			}
		}
	}
	return nil, kvs[:baseLen]
}

func (rt *Router) selectSingleCandidate(cr *compiledRoute, hasTrailing bool, r *http.Request, kvs []paramKV) (*compiledRoute, []paramKV) {
	if (rt.opts.SlashPolicy == SlashStrict || rt.opts.SlashPolicy == SlashRedirect) && cr.trailingSlash != hasTrailing {
		return nil, kvs
	}
	if cr.host != nil {
		host := stripHostPort(r.Host)
		outKVs, ok := cr.host.match(host, kvs)
		if !ok {
			return nil, kvs
		}
		return cr, outKVs
	}
	return cr, kvs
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

func buildConflictSignature(e *routeEntry, sp SlashPolicy) string {
	var b strings.Builder
	b.WriteString(e.method)
	b.WriteByte('|')
	if e.host != nil {
		for i, hs := range e.host.segments {
			if i > 0 {
				b.WriteByte('.')
			}
			if hs.kind == segStatic {
				b.WriteString(hs.literal)
			} else {
				b.WriteString(":param")
			}
		}
	}
	b.WriteByte('|')
	for _, seg := range e.segments {
		b.WriteByte('/')
		switch seg.kind {
		case segStatic:
			b.WriteString("S:" + seg.literal)
		case segParam:
			if c, ok := e.constraints[seg.paramName]; ok && c.expr != "" {
				b.WriteString("C:" + c.expr)
			} else {
				b.WriteString("P:*")
			}
		case segWildcard:
			b.WriteString("W:*")
		}
	}
	if sp == SlashStrict && e.trailingSlash {
		b.WriteString("/$")
	}
	return b.String()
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

func containsEncodedNullByte(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '%' && s[i+1] == '0' && s[i+2] == '0' {
			return true
		}
	}
	return false
}

func containsEncodedSlash(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '%' && s[i+1] == '2' && (s[i+2] == 'f' || s[i+2] == 'F') {
			return true
		}
	}
	return false
}

func hasPathTraversalSegment(s string) bool {
	if !strings.Contains(s, "..") && !strings.Contains(s, "%2") && !strings.Contains(s, "%2") {
		return false
	}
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
		if seg == ".." || strings.EqualFold(seg, "%2e%2e") {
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
		if strings.HasPrefix(part, ":") {
			name := part[1:]
			if name == "" || strings.ContainsAny(name, ":{}/") {
				return nil, nil, fmt.Errorf("%w: invalid parameter segment %q", ErrInvalidPattern, part)
			}
			if _, dup := seenParams[name]; dup {
				return nil, nil, fmt.Errorf("%w: duplicate parameter %q in pattern %q", ErrInvalidPattern, name, normPattern)
			}
			seenParams[name] = struct{}{}
			segs = append(segs, parsedSegment{kind: segParam, paramName: name})
			continue
		}
		if strings.HasPrefix(part, "*") {
			if i != len(parts)-1 {
				return nil, nil, fmt.Errorf("%w: wildcard %q must be the final segment in %q", ErrInvalidPattern, part, normPattern)
			}
			name := part[1:]
			if name == "" {
				name = "wildcard"
			}
			segs = append(segs, parsedSegment{kind: segWildcard, paramName: name})
			continue
		}
		if strings.HasPrefix(part, "{") || strings.HasSuffix(part, "}") {
			if !strings.HasPrefix(part, "{") || !strings.HasSuffix(part, "}") || len(part) < 3 {
				return nil, nil, fmt.Errorf("%w: unbalanced brace segment %q in %q", ErrInvalidPattern, part, normPattern)
			}
			inner := part[1 : len(part)-1]
			if strings.HasSuffix(inner, "...") {
				if i != len(parts)-1 {
					return nil, nil, fmt.Errorf("%w: catch-all %q must be the final segment in %q", ErrInvalidPattern, part, normPattern)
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
				return nil, nil, fmt.Errorf("%w: empty brace parameter name in %q", ErrInvalidPattern, part)
			}
			if _, dup := seenParams[paramName]; dup {
				return nil, nil, fmt.Errorf("%w: duplicate parameter %q in pattern %q", ErrInvalidPattern, paramName, normPattern)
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

func parseHostPattern(host string) (*hostMatcher, error) {
	parts := strings.Split(host, ".")
	segs := make([]parsedSegment, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("empty label in host pattern %q", host)
		}
		if strings.HasPrefix(p, ":") {
			name := p[1:]
			if name == "" {
				return nil, fmt.Errorf("empty host param in %q", host)
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: name})
			continue
		}
		if strings.HasPrefix(p, "{") || strings.HasSuffix(p, "}") {
			if !strings.HasPrefix(p, "{") || !strings.HasSuffix(p, "}") || len(p) < 3 {
				return nil, fmt.Errorf("invalid host brace label %q", p)
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: p[1 : len(p)-1]})
			continue
		}
		segs = append(segs, parsedSegment{kind: segStatic, literal: p})
	}
	return &hostMatcher{raw: host, segments: segs}, nil
}

func (hm *hostMatcher) match(host string, kvs []paramKV) ([]paramKV, bool) {
	if host == "" {
		return kvs, false
	}
	baseLen := len(kvs)
	pos := 0
	for i, seg := range hm.segments {
		if pos >= len(host) {
			return kvs[:baseLen], false
		}
		dot := strings.IndexByte(host[pos:], '.')
		var label string
		if dot < 0 {
			if i != len(hm.segments)-1 {
				return kvs[:baseLen], false
			}
			label = host[pos:]
			pos = len(host)
		} else {
			if i == len(hm.segments)-1 {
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

func cloneMiddlewares(mw []Middleware) []Middleware {
	var out []Middleware
	for _, m := range mw {
		if m != nil {
			out = append(out, m)
		}
	}
	return out
}
