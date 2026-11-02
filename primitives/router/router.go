// Package router provides a zero-dependency segment/radix HTTP router with path
// parameters, route groups, middleware chains, named route URL generation,
// HTML form method spoofing (_method), request size limits, and custom error
// handlers compatible with standard net/http.Handler.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Middleware wraps an http.Handler with cross-cutting behavior.
type Middleware func(http.Handler) http.Handler

// Params holds extracted URL path parameters for the active request.
type Params map[string]string

type ctxKey int

const paramsCtxKey ctxKey = 1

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

// Param retrieves a named path parameter from r.
func Param(r *http.Request, name string) string {
	if p := ParamsFromContext(r.Context()); p != nil {
		return p[name]
	}
	return ""
}

// RouteInfo describes a registered HTTP route for introspection and CLI tooling.
type RouteInfo struct {
	Method  string `json:"method"`
	Pattern string `json:"pattern"`
	Name    string `json:"name,omitempty"`
}

type routeEntry struct {
	method   string
	pattern  string
	segments []string
	name     string
	handler  http.Handler
}

// Options configures a Router instance.
type Options struct {
	MaxBodyBytes            int64
	EnableMethodSpoofing    bool
	NotFoundHandler         http.Handler
	MethodNotAllowedHandler http.Handler
	PanicHandler            func(w http.ResponseWriter, r *http.Request, recovered any)
}

// Router dispatches HTTP requests to registered handlers and supports route groups
// and reverse URL generation.
type Router struct {
	mu                      sync.RWMutex
	routes                  []*routeEntry
	named                   map[string]*routeEntry
	middlewares             []Middleware
	maxBodyBytes            int64
	enableMethodSpoofing    bool
	notFoundHandler         http.Handler
	methodNotAllowedHandler http.Handler
	panicHandler            func(w http.ResponseWriter, r *http.Request, recovered any)
}

// New creates a new Router with sensible defaults (10 MiB max body size, HTML _method spoofing enabled).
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
		maxBodyBytes:            o.MaxBodyBytes,
		enableMethodSpoofing:    o.EnableMethodSpoofing,
		notFoundHandler:         nf,
		methodNotAllowedHandler: mna,
		panicHandler:            ph,
	}
}

// Use appends global middlewares to the router.
func (rt *Router) Use(mw ...Middleware) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.middlewares = append(rt.middlewares, mw...)
}

// Handle registers a route for method and pattern.
func (rt *Router) Handle(method, pattern string, handler http.Handler, mw ...Middleware) *RouteBuilder {
	return rt.register(method, pattern, handler, mw...)
}

// HandleFunc registers an http.HandlerFunc for method and pattern.
func (rt *Router) HandleFunc(method, pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.register(method, pattern, fn, mw...)
}

// Get registers a GET route.
func (rt *Router) Get(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.register(http.MethodGet, pattern, fn, mw...)
}

// Post registers a POST route.
func (rt *Router) Post(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.register(http.MethodPost, pattern, fn, mw...)
}

// Put registers a PUT route.
func (rt *Router) Put(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.register(http.MethodPut, pattern, fn, mw...)
}

// Patch registers a PATCH route.
func (rt *Router) Patch(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.register(http.MethodPatch, pattern, fn, mw...)
}

// Delete registers a DELETE route.
func (rt *Router) Delete(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return rt.register(http.MethodDelete, pattern, fn, mw...)
}

// Mount attaches a sub-handler under prefix (matching prefix and all subpaths).
func (rt *Router) Mount(prefix string, handler http.Handler, mw ...Middleware) {
	clean := normalizePattern(prefix)
	wildcard := clean
	if clean == "/" {
		wildcard = "/*filepath"
	} else {
		wildcard = clean + "/*filepath"
	}
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		if clean != "/" {
			rt.register(m, clean, handler, mw...)
		}
		rt.register(m, wildcard, handler, mw...)
	}
}

func (rt *Router) register(method, pattern string, handler http.Handler, mw ...Middleware) *RouteBuilder {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	normPattern := normalizePattern(pattern)
	wrapped := chainMiddlewares(handler, mw)
	entry := &routeEntry{
		method:   strings.ToUpper(strings.TrimSpace(method)),
		pattern:  normPattern,
		segments: splitSegments(normPattern),
		handler:  wrapped,
	}
	rt.routes = append(rt.routes, entry)
	return &RouteBuilder{router: rt, entry: entry}
}

// RouteBuilder allows naming a registered route for reverse URL generation.
type RouteBuilder struct {
	router *Router
	entry  *routeEntry
}

// Name assigns a unique route name for reverse URL lookup via Router.URL.
func (rb *RouteBuilder) Name(name string) *RouteBuilder {
	rb.router.mu.Lock()
	defer rb.router.mu.Unlock()
	rb.entry.name = name
	if name != "" {
		rb.router.named[name] = rb.entry
	}
	return rb
}

// Group represents a route group with a shared path prefix and middleware stack.
type Group struct {
	router      *Router
	prefix      string
	middlewares []Middleware
}

// Group creates a route Group under prefix with optional group-scoped middlewares.
func (rt *Router) Group(prefix string, mw ...Middleware) *Group {
	return &Group{
		router:      rt,
		prefix:      normalizePattern(prefix),
		middlewares: mw,
	}
}

// Group creates a nested sub-group.
func (g *Group) Group(prefix string, mw ...Middleware) *Group {
	combined := make([]Middleware, 0, len(g.middlewares)+len(mw))
	combined = append(combined, g.middlewares...)
	combined = append(combined, mw...)
	return &Group{
		router:      g.router,
		prefix:      joinPatterns(g.prefix, prefix),
		middlewares: combined,
	}
}

func (g *Group) register(method, pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	allMW := make([]Middleware, 0, len(g.middlewares)+len(mw))
	allMW = append(allMW, g.middlewares...)
	allMW = append(allMW, mw...)
	return g.router.register(method, joinPatterns(g.prefix, pattern), fn, allMW...)
}

// Get registers a GET route in the group.
func (g *Group) Get(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.register(http.MethodGet, pattern, fn, mw...)
}

// Post registers a POST route in the group.
func (g *Group) Post(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.register(http.MethodPost, pattern, fn, mw...)
}

// Put registers a PUT route in the group.
func (g *Group) Put(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.register(http.MethodPut, pattern, fn, mw...)
}

// Patch registers a PATCH route in the group.
func (g *Group) Patch(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.register(http.MethodPatch, pattern, fn, mw...)
}

// Delete registers a DELETE route in the group.
func (g *Group) Delete(pattern string, fn http.HandlerFunc, mw ...Middleware) *RouteBuilder {
	return g.register(http.MethodDelete, pattern, fn, mw...)
}

// URL builds a path for the named route by substituting key/value pairs (key1, val1, key2, val2...).
func (rt *Router) URL(name string, keyValues ...string) (string, error) {
	if len(keyValues)%2 != 0 {
		return "", errors.New("router: URL keyValues arguments must be even (key, value pairs)")
	}
	rt.mu.RLock()
	entry, ok := rt.named[name]
	rt.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("router: unknown route name %q", name)
	}
	kv := make(map[string]string, len(keyValues)/2)
	for i := 0; i < len(keyValues); i += 2 {
		kv[keyValues[i]] = keyValues[i+1]
	}
	if len(entry.segments) == 0 {
		return "/", nil
	}
	out := make([]string, 0, len(entry.segments))
	for _, seg := range entry.segments {
		if strings.HasPrefix(seg, ":") {
			paramName := seg[1:]
			val, exists := kv[paramName]
			if !exists || val == "" {
				return "", fmt.Errorf("router: missing parameter %q for route %q", paramName, name)
			}
			out = append(out, url.PathEscape(val))
		} else if strings.HasPrefix(seg, "*") {
			paramName := seg[1:]
			val := kv[paramName]
			out = append(out, strings.TrimPrefix(val, "/"))
		} else {
			out = append(out, seg)
		}
	}
	return "/" + strings.Join(out, "/"), nil
}

// Routes returns a snapshot of all registered routes for CLI and diagnostic inspection.
func (rt *Router) Routes() []RouteInfo {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	out := make([]RouteInfo, len(rt.routes))
	for i, r := range rt.routes {
		out[i] = RouteInfo{
			Method:  r.method,
			Pattern: r.pattern,
			Name:    r.name,
		}
	}
	return out
}

// ServeHTTP implements http.Handler.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			rt.panicHandler(w, r, rec)
		}
	}()

	if rt.maxBodyBytes > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, rt.maxBodyBytes)
	}

	method := r.Method
	if rt.enableMethodSpoofing && method == http.MethodPost {
		override := strings.ToUpper(strings.TrimSpace(r.Header.Get("X-HTTP-Method-Override")))
		if override == "" {
			ct := strings.ToLower(r.Header.Get("Content-Type"))
			if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
				_ = r.ParseForm()
				override = strings.ToUpper(strings.TrimSpace(r.FormValue("_method")))
			}
		}
		if override == http.MethodPut || override == http.MethodPatch || override == http.MethodDelete {
			method = override
			r.Method = override
		}
	}

	reqSegments := splitSegments(normalizePattern(r.URL.Path))

	rt.mu.RLock()
	routes := rt.routes
	globalMW := rt.middlewares
	rt.mu.RUnlock()

	var matchedEntry *routeEntry
	var matchedParams Params
	var allowedMethods []string

	for _, entry := range routes {
		if params, ok := matchSegments(entry.segments, reqSegments); ok {
			if entry.method == method || (method == http.MethodHead && entry.method == http.MethodGet) {
				matchedEntry = entry
				matchedParams = params
				break
			}
			allowedMethods = append(allowedMethods, entry.method)
		}
	}

	var target http.Handler
	if matchedEntry != nil {
		if len(matchedParams) > 0 {
			r = r.WithContext(context.WithValue(r.Context(), paramsCtxKey, matchedParams))
		}
		target = matchedEntry.handler
	} else if len(allowedMethods) > 0 {
		allowSet := make(map[string]bool)
		for _, m := range allowedMethods {
			allowSet[m] = true
			if m == http.MethodGet {
				allowSet[http.MethodHead] = true
			}
		}
		uniq := make([]string, 0, len(allowSet))
		for m := range allowSet {
			uniq = append(uniq, m)
		}
		sort.Strings(uniq)
		target = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Allow", strings.Join(uniq, ", "))
			rt.methodNotAllowedHandler.ServeHTTP(w, r)
		})
	} else {
		target = rt.notFoundHandler
	}

	finalHandler := chainMiddlewares(target, globalMW)
	finalHandler.ServeHTTP(w, r)
}

func chainMiddlewares(h http.Handler, mws []Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		if mws[i] != nil {
			h = mws[i](h)
		}
	}
	return h
}

func normalizePattern(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimRight(p, "/")
}

func joinPatterns(a, b string) string {
	na := normalizePattern(a)
	nb := normalizePattern(b)
	if na == "/" {
		return nb
	}
	if nb == "/" {
		return na
	}
	return na + nb
}

func splitSegments(pattern string) []string {
	trimmed := strings.Trim(pattern, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func matchSegments(routeSegs, reqSegs []string) (Params, bool) {
	var params Params
	for i, rSeg := range routeSegs {
		if strings.HasPrefix(rSeg, "*") {
			if params == nil {
				params = make(Params)
			}
			key := rSeg[1:]
			if key == "" {
				key = "wildcard"
			}
			if i >= len(reqSegs) {
				params[key] = ""
			} else {
				params[key] = strings.Join(reqSegs[i:], "/")
			}
			return params, true
		}
		if i >= len(reqSegs) {
			return nil, false
		}
		if strings.HasPrefix(rSeg, ":") {
			if params == nil {
				params = make(Params)
			}
			unescaped, err := url.PathUnescape(reqSegs[i])
			if err != nil {
				unescaped = reqSegs[i]
			}
			params[rSeg[1:]] = unescaped
			continue
		}
		if rSeg != reqSegs[i] {
			return nil, false
		}
	}
	if len(reqSegs) != len(routeSegs) {
		return nil, false
	}
	return params, true
}

// JSON writes status and encodes v as application/json.
func JSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

// ProblemDetails represents an RFC 9457 Problem Details HTTP API error response.
type ProblemDetails struct {
	Type     string              `json:"type"`
	Title    string              `json:"title"`
	Status   int                 `json:"status"`
	Detail   string              `json:"detail,omitempty"`
	Instance string              `json:"instance,omitempty"`
	Errors   map[string][]string `json:"errors,omitempty"`
}

// WriteProblem writes an RFC 9457 Problem Details response with Content-Type "application/problem+json; charset=utf-8".
func WriteProblem(w http.ResponseWriter, r *http.Request, p ProblemDetails) error {
	if p.Status <= 0 {
		p.Status = http.StatusBadRequest
	}
	if strings.TrimSpace(p.Type) == "" {
		p.Type = "about:blank"
	}
	if strings.TrimSpace(p.Title) == "" {
		p.Title = http.StatusText(p.Status)
	}
	if strings.TrimSpace(p.Instance) == "" && r != nil && r.URL != nil {
		p.Instance = r.URL.Path
	}
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(p.Status)
	return json.NewEncoder(w).Encode(p)
}

// TimeoutMiddleware enforces a per-request context timeout and ResponseController write deadline.
func TimeoutMiddleware(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if d <= 0 {
				next.ServeHTTP(w, r)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			rc := http.NewResponseController(w)
			_ = rc.SetWriteDeadline(time.Now().Add(d))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
