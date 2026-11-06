package router

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Sentinel errors returned by Dispatcher validation, key inspection, matching, and execution.
var (
	ErrUnknownRoute     = errors.New("router: unknown dispatch route")
	ErrMalformedKey     = errors.New("router: malformed dispatch key")
	ErrMalformedMessage = errors.New("router: malformed dispatch message")
	ErrDispatchPanicked = errors.New("router: dispatch handler panicked")
)

// Default complexity bounds for Dispatcher keys and patterns.
const (
	DefaultMaxDispatchKeyBytes     = 512
	DefaultMaxDispatchPatternBytes = 512
	DefaultMaxDispatchSegments     = 32
	DefaultMaxDispatchCaptures     = 16
)

const dispatchRouteCtxKey ctxKey = 5

// KeyMode specifies how Dispatcher tokenizes route patterns and incoming message keys.
type KeyMode uint8

const (
	// KeyModeHierarchical splits keys on '.' and '/' delimiters (e.g. "orders.create",
	// "rooms.:roomID.send", "rooms/{roomID}/send", "telemetry.*"). Whitespace and control
	// bytes in incoming keys are rejected with ErrMalformedKey.
	KeyModeHierarchical KeyMode = iota

	// KeyModeCommand splits command keys on single ASCII space ' ' and '/' delimiters
	// (e.g. "AUTH :token", "METRIC :clusterID/:metric *value", "CLUSTER STATUS :id *payload").
	// Terminal catch-all segments (*payload or {payload...}) capture the remaining tail
	// intact (including single or multiple arguments) while still rejecting control bytes.
	KeyModeCommand
)

// DispatchHandlerFunc handles a complete, caller-decoded message M under a matched route key.
// Execution is synchronous in the caller's goroutine with cooperative context propagation.
type DispatchHandlerFunc[M any] func(ctx context.Context, msg M) error

// DispatchMiddleware wraps a DispatchHandlerFunc with cross-cutting behavior.
type DispatchMiddleware[M any] func(DispatchHandlerFunc[M]) DispatchHandlerFunc[M]

// DispatchOutcome classifies a completed Dispatcher invocation with bounded cardinality.
type DispatchOutcome string

const (
	DispatchOutcomeMatched   DispatchOutcome = "matched"
	DispatchOutcomeUnknown   DispatchOutcome = "unknown_route"
	DispatchOutcomeMalformed DispatchOutcome = "malformed_input"
	DispatchOutcomeCanceled  DispatchOutcome = "canceled"
	DispatchOutcomeError     DispatchOutcome = "handler_error"
	DispatchOutcomePanicked  DispatchOutcome = "panicked"
)

// DispatchEvent carries low-cardinality telemetry for a completed Dispatcher operation.
// Raw untrusted keys and message payloads are deliberately omitted to prevent high-cardinality
// metric explosions and sensitive payload leaks.
type DispatchEvent struct {
	RouteID        string
	RouteName      string
	MatchedPattern string
	Duration       time.Duration
	Outcome        DispatchOutcome
	Err            error
}

// DispatchRouteInfo describes a registered message/command route for inspection.
type DispatchRouteInfo struct {
	ID          string            `json:"id"`
	Pattern     string            `json:"pattern"`
	Name        string            `json:"name,omitempty"`
	KeyMode     string            `json:"key_mode"`
	Constraints map[string]string `json:"constraints,omitempty"`
	Defaults    map[string]string `json:"defaults,omitempty"`
	Metadata    map[string]any    `json:"metadata,omitempty"`
}

// DispatchOptions configures a transport-agnostic Dispatcher[M].
type DispatchOptions[M any] struct {
	KeyMode                KeyMode
	MaxKeyBytes            int
	MaxPatternBytes        int
	MaxSegments            int
	MaxCaptures            int
	AllowRouteOverwrite    bool
	RecordMatchedRouteInfo bool
	RecoverPanics          bool
	PanicHandler           func(ctx context.Context, key string, recovered any) error
	UnknownHandler         DispatchHandlerFunc[M]
	Observer               func(DispatchEvent)
}

type dispatchContext struct {
	context.Context
	inline   [4]paramKV
	inlineN  int
	overflow []paramKV
	defaults map[string]string
	info     *DispatchRouteInfo
}

func (dc *dispatchContext) lookup(name string) (string, bool) {
	for i := dc.inlineN - 1; i >= 0; i-- {
		if dc.inline[i].key == name {
			return dc.inline[i].val, true
		}
	}
	for i := len(dc.overflow) - 1; i >= 0; i-- {
		if dc.overflow[i].key == name {
			return dc.overflow[i].val, true
		}
	}
	if dc.defaults != nil {
		if v, ok := dc.defaults[name]; ok {
			return v, true
		}
	}
	return "", false
}

func (dc *dispatchContext) toParams() Params {
	total := dc.inlineN + len(dc.overflow) + len(dc.defaults)
	if total == 0 {
		return nil
	}
	p := make(Params, total)
	for k, v := range dc.defaults {
		p[k] = v
	}
	for i := 0; i < dc.inlineN; i++ {
		p[dc.inline[i].key] = dc.inline[i].val
	}
	for _, kv := range dc.overflow {
		p[kv.key] = kv.val
	}
	return p
}

func (dc *dispatchContext) Value(key any) any {
	if k, ok := key.(ctxKey); ok {
		switch k {
		case paramsCtxKey:
			return dc.toParams()
		case dispatchRouteCtxKey:
			if dc.info != nil {
				return *dc.info
			}
		}
	}
	return dc.Context.Value(key)
}

// LookupDispatchParam retrieves a named parameter from a Dispatcher or HTTP Router context
// without allocating a Params map when <= 4 parameters were captured.
func LookupDispatchParam(ctx context.Context, name string) (string, bool) {
	if ctx == nil || name == "" {
		return "", false
	}
	if dc, ok := ctx.Value(dispatchContextLookupKey{}).(*dispatchContext); ok {
		return dc.lookup(name)
	}
	if rc, ok := ctx.Value(paramsRouteCtxKey).(*routeContext); ok {
		return rc.lookup(name)
	}
	if p, ok := ctx.Value(paramsCtxKey).(Params); ok && p != nil {
		v, found := p[name]
		return v, found
	}
	return "", false
}

type dispatchContextLookupKey struct{}

func (dc *dispatchContext) lookupSelf(key any) any {
	if _, ok := key.(dispatchContextLookupKey); ok {
		return dc
	}
	return nil
}

// DispatchParam returns the named route parameter from ctx, or "" if absent.
func DispatchParam(ctx context.Context, name string) string {
	v, _ := LookupDispatchParam(ctx, name)
	return v
}

// MatchedDispatchRouteFromContext returns metadata about the matched DispatchRouteInfo when
// DispatchOptions.RecordMatchedRouteInfo is enabled.
func MatchedDispatchRouteFromContext(ctx context.Context) (DispatchRouteInfo, bool) {
	if ctx == nil {
		return DispatchRouteInfo{}, false
	}
	if info, ok := ctx.Value(dispatchRouteCtxKey).(DispatchRouteInfo); ok {
		return info, true
	}
	return DispatchRouteInfo{}, false
}

type dispatchEntry[M any] struct {
	id          int
	rawPattern  string
	normPattern string
	segments    []parsedSegment
	paramSet    map[string]struct{}
	name        string
	constraints map[string]paramConstraint
	defaults    map[string]string
	meta        map[string]any
	baseHandler DispatchHandlerFunc[M]
	groupMW     []DispatchMiddleware[M]
	routeMW     []DispatchMiddleware[M]
	invalid     bool
}

type compiledDispatchRoute[M any] struct {
	order         int
	info          DispatchRouteInfo
	handler       DispatchHandlerFunc[M]
	defaults      map[string]string
	wildcardParam string
}

type dispatchParamEdge[M any] struct {
	paramName  string
	hasConstr  bool
	constraint paramConstraint
	next       *dispatchRadixNode[M]
}

type dispatchRadixNode[M any] struct {
	staticChildren      map[string]*dispatchRadixNode[M]
	constrainedParams   []*dispatchParamEdge[M]
	unconstrainedParams []*dispatchParamEdge[M]
	wildcardRoute       *compiledDispatchRoute[M]
	route               *compiledDispatchRoute[M]
}

type dispatchCompiled[M any] struct {
	static  map[string]*compiledDispatchRoute[M]
	root    *dispatchRadixNode[M]
	unknown DispatchHandlerFunc[M]
}

// Dispatcher routes caller-framed, caller-decoded application messages of type M by explicit
// operation name, hierarchical topic, or tokenized command pattern.
//
// Dispatcher is a pure synchronous routing engine: it opens no network sockets, performs no wire
// framing or protocol sniffing, spawns no background goroutines, and imposes no serialization format.
type Dispatcher[M any] struct {
	mu                  sync.RWMutex
	keyMode             KeyMode
	maxKeyBytes         int
	maxPatternBytes     int
	maxSegments         int
	maxCaptures         int
	allowOverwrite      bool
	recordRouteInfo     bool
	recoverPanics       bool
	panicHandler        func(ctx context.Context, key string, recovered any) error
	unknownHandler      DispatchHandlerFunc[M]
	unknownMW           []DispatchMiddleware[M]
	observer            func(DispatchEvent)
	middlewares         []DispatchMiddleware[M]
	routes              []*dispatchEntry[M]
	named               map[string]*dispatchEntry[M]
	duplicateNames      []string
	patternErrors       []error
	compiled            atomic.Pointer[dispatchCompiled[M]]
}

// NewDispatcher constructs a pure synchronous message Dispatcher[M].
func NewDispatcher[M any](opts ...DispatchOptions[M]) *Dispatcher[M] {
	var o DispatchOptions[M]
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.KeyMode != KeyModeCommand {
		o.KeyMode = KeyModeHierarchical
	}
	if o.MaxKeyBytes <= 0 {
		o.MaxKeyBytes = DefaultMaxDispatchKeyBytes
	}
	if o.MaxPatternBytes <= 0 {
		o.MaxPatternBytes = DefaultMaxDispatchPatternBytes
	}
	if o.MaxSegments <= 0 {
		o.MaxSegments = DefaultMaxDispatchSegments
	}
	if o.MaxCaptures <= 0 {
		o.MaxCaptures = DefaultMaxDispatchCaptures
	}
	return &Dispatcher[M]{
		keyMode:         o.KeyMode,
		maxKeyBytes:     o.MaxKeyBytes,
		maxPatternBytes: o.MaxPatternBytes,
		maxSegments:     o.MaxSegments,
		maxCaptures:     o.MaxCaptures,
		allowOverwrite:  o.AllowRouteOverwrite,
		recordRouteInfo: o.RecordMatchedRouteInfo,
		recoverPanics:   o.RecoverPanics,
		panicHandler:    o.PanicHandler,
		unknownHandler:  o.UnknownHandler,
		observer:        o.Observer,
		named:           make(map[string]*dispatchEntry[M]),
	}
}

func (d *Dispatcher[M]) invalidateCompiled() {
	d.compiled.Store(nil)
}

func (d *Dispatcher[M]) keyModeLabel() string {
	if d.keyMode == KeyModeCommand {
		return "command"
	}
	return "hierarchical"
}

func (d *Dispatcher[M]) primaryDelimiter() byte {
	if d.keyMode == KeyModeCommand {
		return ' '
	}
	return '.'
}

// Use appends global middlewares applied around every matched route and custom Unknown handler.
func (d *Dispatcher[M]) Use(mw ...DispatchMiddleware[M]) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.middlewares = append(d.middlewares, mw...)
	d.invalidateCompiled()
}

// Unknown registers a custom fallback handler invoked when a well-formed key matches no route.
// When unset, Dispatch returns an error wrapping ErrUnknownRoute.
func (d *Dispatcher[M]) Unknown(fn DispatchHandlerFunc[M], mw ...DispatchMiddleware[M]) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.unknownHandler = fn
	d.unknownMW = append([]DispatchMiddleware[M](nil), mw...)
	d.invalidateCompiled()
}

// Handle registers a message handler for pattern with optional route-scoped middlewares.
func (d *Dispatcher[M]) Handle(pattern string, fn DispatchHandlerFunc[M], mw ...DispatchMiddleware[M]) *DispatchRouteBuilder[M] {
	return d.registerFull(pattern, fn, nil, mw)
}

func (d *Dispatcher[M]) registerFull(
	pattern string,
	fn DispatchHandlerFunc[M],
	groupMW []DispatchMiddleware[M],
	routeMW []DispatchMiddleware[M],
) *DispatchRouteBuilder[M] {
	d.mu.Lock()
	defer d.mu.Unlock()

	invalid := false
	if fn == nil {
		invalid = true
		d.patternErrors = append(d.patternErrors, fmt.Errorf("%w: nil handler for pattern %q", ErrInvalidPattern, pattern))
		fn = func(context.Context, M) error {
			return fmt.Errorf("%w: nil handler", ErrInvalidPattern)
		}
	}

	normPat, segs, inline, seenParams, err := parseDispatchPattern(
		pattern,
		d.keyMode,
		d.maxPatternBytes,
		d.maxSegments,
		d.maxCaptures,
	)
	if err != nil {
		invalid = true
		d.patternErrors = append(d.patternErrors, fmt.Errorf("dispatch pattern %q: %w", pattern, err))
	}

	constraints := make(map[string]paramConstraint, len(inline))
	for k, expr := range inline {
		re, rerr := compileAnchoredRegex(expr)
		if rerr != nil {
			invalid = true
			d.patternErrors = append(d.patternErrors, fmt.Errorf("dispatch pattern %q param %q: %w", pattern, k, rerr))
			continue
		}
		constraints[k] = paramConstraint{expr: expr, re: re}
	}

	entry := &dispatchEntry[M]{
		id:          len(d.routes) + 1,
		rawPattern:  strings.TrimSpace(pattern),
		normPattern: normPat,
		segments:    segs,
		paramSet:    seenParams,
		constraints: constraints,
		baseHandler: fn,
		groupMW:     append([]DispatchMiddleware[M](nil), groupMW...),
		routeMW:     append([]DispatchMiddleware[M](nil), routeMW...),
		invalid:     invalid,
	}
	d.routes = append(d.routes, entry)
	d.invalidateCompiled()
	return &DispatchRouteBuilder[M]{dispatcher: d, entry: entry}
}

// DispatchRouteBuilder configures names, parameter constraints, defaults, metadata, and middlewares
// on a registered Dispatcher route.
type DispatchRouteBuilder[M any] struct {
	dispatcher *Dispatcher[M]
	entry      *dispatchEntry[M]
	namePrefix string
}

// Name assigns a unique route name for inspection and FormatKey reverse key generation.
func (rb *DispatchRouteBuilder[M]) Name(name string) *DispatchRouteBuilder[M] {
	clean := strings.TrimSpace(name)
	if clean != "" && rb.namePrefix != "" {
		clean = rb.namePrefix + clean
	}
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	rb.entry.name = clean
	if clean != "" {
		if prev, exists := rb.dispatcher.named[clean]; exists && prev != rb.entry {
			rb.dispatcher.duplicateNames = append(rb.dispatcher.duplicateNames, clean)
		}
		rb.dispatcher.named[clean] = rb.entry
	}
	rb.dispatcher.invalidateCompiled()
	return rb
}

// Middleware appends route-level middlewares.
func (rb *DispatchRouteBuilder[M]) Middleware(mw ...DispatchMiddleware[M]) *DispatchRouteBuilder[M] {
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	rb.entry.routeMW = append(rb.entry.routeMW, mw...)
	rb.dispatcher.invalidateCompiled()
	return rb
}

// Where constrains param to match anchored regular expression regexExpr.
func (rb *DispatchRouteBuilder[M]) Where(param, regexExpr string) *DispatchRouteBuilder[M] {
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	re, err := compileAnchoredRegex(regexExpr)
	if err != nil {
		rb.entry.invalid = true
		rb.dispatcher.patternErrors = append(rb.dispatcher.patternErrors, fmt.Errorf("dispatch %q Where(%q): %w", rb.entry.rawPattern, param, err))
		rb.dispatcher.invalidateCompiled()
		return rb
	}
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	rb.entry.constraints[param] = paramConstraint{expr: regexExpr, re: re}
	rb.dispatcher.invalidateCompiled()
	return rb
}

// WhereFunc constrains param using a custom predicate function.
func (rb *DispatchRouteBuilder[M]) WhereFunc(param, label string, fn func(string) bool) *DispatchRouteBuilder[M] {
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	if fn == nil {
		rb.entry.invalid = true
		rb.dispatcher.patternErrors = append(rb.dispatcher.patternErrors, fmt.Errorf("dispatch %q WhereFunc(%q): nil predicate", rb.entry.rawPattern, param))
		rb.dispatcher.invalidateCompiled()
		return rb
	}
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	if label == "" {
		label = "custom"
	}
	rb.entry.constraints[param] = paramConstraint{expr: "func:" + label, fn: fn}
	rb.dispatcher.invalidateCompiled()
	return rb
}

// WhereNumber constrains params to ASCII digits ([0-9]+).
func (rb *DispatchRouteBuilder[M]) WhereNumber(params ...string) *DispatchRouteBuilder[M] {
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	for _, p := range params {
		rb.entry.constraints[p] = paramConstraint{expr: "^[0-9]+$", fn: isDigitsASCII}
	}
	rb.dispatcher.invalidateCompiled()
	return rb
}

// WhereAlpha constrains params to ASCII letters ([A-Za-z]+).
func (rb *DispatchRouteBuilder[M]) WhereAlpha(params ...string) *DispatchRouteBuilder[M] {
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	for _, p := range params {
		rb.entry.constraints[p] = paramConstraint{expr: "^[A-Za-z]+$", fn: isAlphaASCII}
	}
	rb.dispatcher.invalidateCompiled()
	return rb
}

// WhereUUID constrains params to canonical 36-character UUID strings.
func (rb *DispatchRouteBuilder[M]) WhereUUID(params ...string) *DispatchRouteBuilder[M] {
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	if rb.entry.constraints == nil {
		rb.entry.constraints = make(map[string]paramConstraint)
	}
	for _, p := range params {
		rb.entry.constraints[p] = paramConstraint{expr: "uuid", fn: isUUIDString}
	}
	rb.dispatcher.invalidateCompiled()
	return rb
}

// WhereIn constrains param to a fixed non-empty set of allowed strings.
func (rb *DispatchRouteBuilder[M]) WhereIn(param string, allowed ...string) *DispatchRouteBuilder[M] {
	set := make(map[string]struct{}, len(allowed))
	cleaned := make([]string, 0, len(allowed))
	for _, v := range allowed {
		if v != "" {
			set[v] = struct{}{}
			cleaned = append(cleaned, v)
		}
	}
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	if len(cleaned) == 0 {
		rb.entry.invalid = true
		rb.dispatcher.patternErrors = append(rb.dispatcher.patternErrors, fmt.Errorf("dispatch %q WhereIn(%q): empty allowed set", rb.entry.rawPattern, param))
		rb.dispatcher.invalidateCompiled()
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
	rb.dispatcher.invalidateCompiled()
	return rb
}

// Defaults sets a default value for a parameter injected into context and FormatKey.
func (rb *DispatchRouteBuilder[M]) Defaults(key, value string) *DispatchRouteBuilder[M] {
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	if rb.entry.defaults == nil {
		rb.entry.defaults = make(map[string]string)
	}
	rb.entry.defaults[key] = value
	rb.dispatcher.invalidateCompiled()
	return rb
}

// Meta attaches arbitrary metadata to the dispatch route for inspection.
func (rb *DispatchRouteBuilder[M]) Meta(key string, value any) *DispatchRouteBuilder[M] {
	rb.dispatcher.mu.Lock()
	defer rb.dispatcher.mu.Unlock()
	if rb.entry.meta == nil {
		rb.entry.meta = make(map[string]any)
	}
	rb.entry.meta[key] = value
	rb.dispatcher.invalidateCompiled()
	return rb
}

// DispatchGroup scopes message routes under a shared prefix, middleware chain, and name prefix.
type DispatchGroup[M any] struct {
	dispatcher  *Dispatcher[M]
	prefix      string
	prefixErr   error
	namePrefix  string
	middlewares []DispatchMiddleware[M]
}

// Group creates a scoped DispatchGroup under prefix (e.g., "orders" or "CLUSTER").
func (d *Dispatcher[M]) Group(prefix string, mw ...DispatchMiddleware[M]) *DispatchGroup[M] {
	clean, err := validateDispatchGroupPrefix(prefix, d.keyMode, d.maxPatternBytes, d.maxSegments, d.maxCaptures)
	if err != nil {
		d.mu.Lock()
		d.patternErrors = append(d.patternErrors, fmt.Errorf("dispatch group %q: %w", prefix, err))
		d.invalidateCompiled()
		d.mu.Unlock()
	}
	return &DispatchGroup[M]{
		dispatcher:  d,
		prefix:      clean,
		prefixErr:   err,
		middlewares: append([]DispatchMiddleware[M](nil), mw...),
	}
}

func (g *DispatchGroup[M]) clone() *DispatchGroup[M] {
	return &DispatchGroup[M]{
		dispatcher:  g.dispatcher,
		prefix:      g.prefix,
		prefixErr:   g.prefixErr,
		namePrefix:  g.namePrefix,
		middlewares: append([]DispatchMiddleware[M](nil), g.middlewares...),
	}
}

// Use appends middlewares to this group in place.
func (g *DispatchGroup[M]) Use(mw ...DispatchMiddleware[M]) *DispatchGroup[M] {
	g.middlewares = append(g.middlewares, mw...)
	return g
}

// NamePrefix returns a child group that prepends prefix to all route names registered within it.
func (g *DispatchGroup[M]) NamePrefix(prefix string) *DispatchGroup[M] {
	child := g.clone()
	child.namePrefix = g.namePrefix + strings.TrimSpace(prefix)
	return child
}

// Group creates a nested sub-group inheriting prefix, middlewares, and name prefix.
func (g *DispatchGroup[M]) Group(subPrefix string, mw ...DispatchMiddleware[M]) *DispatchGroup[M] {
	child := g.clone()
	cleanSub, err := validateDispatchGroupPrefix(
		subPrefix,
		g.dispatcher.keyMode,
		g.dispatcher.maxPatternBytes,
		g.dispatcher.maxSegments,
		g.dispatcher.maxCaptures,
	)
	if err != nil {
		g.dispatcher.mu.Lock()
		g.dispatcher.patternErrors = append(g.dispatcher.patternErrors, fmt.Errorf("dispatch group %q: %w", subPrefix, err))
		g.dispatcher.invalidateCompiled()
		g.dispatcher.mu.Unlock()
		child.prefixErr = err
	} else if cleanSub != "" {
		if child.prefix == "" {
			child.prefix = cleanSub
		} else {
			child.prefix = child.prefix + string(g.dispatcher.primaryDelimiter()) + cleanSub
		}
	}
	child.middlewares = append(child.middlewares, mw...)
	return child
}

// Handle registers a route within g under g's prefix and middleware chain.
func (g *DispatchGroup[M]) Handle(pattern string, fn DispatchHandlerFunc[M], mw ...DispatchMiddleware[M]) *DispatchRouteBuilder[M] {
	sub := strings.TrimSpace(pattern)
	full := sub
	if g.prefix != "" {
		if sub == "" {
			full = g.prefix
		} else {
			sub = trimLeadingDispatchDelimiter(sub, g.dispatcher.keyMode)
			full = g.prefix + string(g.dispatcher.primaryDelimiter()) + sub
		}
	}
	rb := g.dispatcher.registerFull(full, fn, g.middlewares, mw)
	if g.prefixErr != nil {
		g.dispatcher.mu.Lock()
		rb.entry.invalid = true
		g.dispatcher.mu.Unlock()
	}
	rb.namePrefix = g.namePrefix
	return rb
}

func (e *dispatchEntry[M]) toInfo(modeLabel string) DispatchRouteInfo {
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
	id := e.name
	if id == "" {
		id = e.normPattern
	}
	return DispatchRouteInfo{
		ID:          id,
		Pattern:     e.normPattern,
		Name:        e.name,
		KeyMode:     modeLabel,
		Constraints: cs,
		Defaults:    defs,
		Metadata:    meta,
	}
}

func (e *dispatchEntry[M]) structuralSignature() string {
	var b strings.Builder
	for i, seg := range e.segments {
		if i > 0 {
			b.WriteByte('/')
		}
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
	return b.String()
}

// Routes returns metadata snapshots for all valid registered dispatch routes.
func (d *Dispatcher[M]) Routes() []DispatchRouteInfo {
	d.mu.RLock()
	defer d.mu.RUnlock()
	modeLabel := d.keyModeLabel()
	out := make([]DispatchRouteInfo, 0, len(d.routes))
	for _, e := range d.routes {
		if e.invalid {
			continue
		}
		out = append(out, e.toInfo(modeLabel))
	}
	return out
}

// Conflicts returns human-readable descriptions of ambiguous or duplicate dispatch route patterns.
func (d *Dispatcher[M]) Conflicts() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.conflictsLocked()
}

func (d *Dispatcher[M]) conflictsLocked() []string {
	seen := make(map[string]*dispatchEntry[M], len(d.routes))
	var out []string
	for _, e := range d.routes {
		if e.invalid {
			continue
		}
		sig := e.structuralSignature()
		if prev, exists := seen[sig]; exists {
			out = append(out, fmt.Sprintf("dispatch route %q conflicts with earlier route %q", e.rawPattern, prev.rawPattern))
			continue
		}
		seen[sig] = e
	}
	return out
}

// Validate checks pattern syntax, complexity bounds, duplicate names, and route conflicts.
func (d *Dispatcher[M]) Validate() error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.validateLocked(true)
}

func (d *Dispatcher[M]) validateLocked(forceConflicts bool) error {
	if len(d.patternErrors) > 0 {
		return d.patternErrors[0]
	}
	if len(d.duplicateNames) > 0 {
		return fmt.Errorf("%w: %q", ErrDuplicateRouteName, d.duplicateNames[0])
	}
	if forceConflicts || !d.allowOverwrite {
		if conflicts := d.conflictsLocked(); len(conflicts) > 0 {
			return fmt.Errorf("%w: %s", ErrRouteConflict, conflicts[0])
		}
	}
	return nil
}

// Compile validates registered routes and atomically publishes an immutable dispatch snapshot.
func (d *Dispatcher[M]) Compile() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.validateLocked(false); err != nil {
		return err
	}
	d.compiled.Store(d.buildCompiledLocked())
	return nil
}

// MustCompile validates and compiles d, panicking if any error is present.
func (d *Dispatcher[M]) MustCompile() *Dispatcher[M] {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.validateLocked(true); err != nil {
		panic(err)
	}
	d.compiled.Store(d.buildCompiledLocked())
	return d
}

func (d *Dispatcher[M]) ensureCompiled() *dispatchCompiled[M] {
	if c := d.compiled.Load(); c != nil {
		return c
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.compiled.Load(); c != nil {
		return c
	}
	c := d.buildCompiledLocked()
	d.compiled.Store(c)
	return c
}

func wrapDispatchChain[M any](base DispatchHandlerFunc[M], mws ...[]DispatchMiddleware[M]) DispatchHandlerFunc[M] {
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

func (d *Dispatcher[M]) buildCompiledLocked() *dispatchCompiled[M] {
	globalMW := append([]DispatchMiddleware[M](nil), d.middlewares...)
	comp := &dispatchCompiled[M]{
		static: make(map[string]*compiledDispatchRoute[M]),
		root:   &dispatchRadixNode[M]{},
	}
	if d.unknownHandler != nil {
		comp.unknown = wrapDispatchChain(d.unknownHandler, globalMW, d.unknownMW)
	}

	modeLabel := d.keyModeLabel()
	for _, e := range d.routes {
		if e.invalid {
			continue
		}
		chained := wrapDispatchChain(e.baseHandler, globalMW, e.groupMW, e.routeMW)
		isStatic := true
		wcName := ""
		for _, seg := range e.segments {
			if seg.kind != segStatic {
				isStatic = false
			}
			if seg.kind == segWildcard {
				wcName = seg.paramName
			}
		}
		cr := &compiledDispatchRoute[M]{
			order:         e.id,
			info:          e.toInfo(modeLabel),
			handler:       chained,
			defaults:      e.defaults,
			wildcardParam: wcName,
		}
		if isStatic {
			if _, exists := comp.static[e.normPattern]; !exists || d.allowOverwrite {
				comp.static[e.normPattern] = cr
			}
			continue
		}
		d.insertDispatchRadix(comp.root, e.segments, e.constraints, cr)
	}
	return comp
}

func (d *Dispatcher[M]) insertDispatchRadix(
	root *dispatchRadixNode[M],
	segs []parsedSegment,
	constraints map[string]paramConstraint,
	cr *compiledDispatchRoute[M],
) {
	curr := root
	for i, seg := range segs {
		switch seg.kind {
		case segStatic:
			if curr.staticChildren == nil {
				curr.staticChildren = make(map[string]*dispatchRadixNode[M])
			}
			next, ok := curr.staticChildren[seg.literal]
			if !ok {
				next = &dispatchRadixNode[M]{}
				curr.staticChildren[seg.literal] = next
			}
			curr = next
		case segParam:
			c, hasC := constraints[seg.paramName]
			if hasC {
				var matched *dispatchParamEdge[M]
				for _, edge := range curr.constrainedParams {
					if edge.paramName == seg.paramName && edge.constraint.expr == c.expr && edge.constraint.fn == nil && c.fn == nil {
						matched = edge
						break
					}
				}
				if matched == nil {
					matched = &dispatchParamEdge[M]{
						paramName:  seg.paramName,
						hasConstr:  true,
						constraint: c,
						next:       &dispatchRadixNode[M]{},
					}
					curr.constrainedParams = append(curr.constrainedParams, matched)
				}
				curr = matched.next
			} else {
				var matched *dispatchParamEdge[M]
				for _, edge := range curr.unconstrainedParams {
					if edge.paramName == seg.paramName {
						matched = edge
						break
					}
				}
				if matched == nil {
					matched = &dispatchParamEdge[M]{
						paramName: seg.paramName,
						next:      &dispatchRadixNode[M]{},
					}
					curr.unconstrainedParams = append(curr.unconstrainedParams, matched)
				}
				curr = matched.next
			}
		case segWildcard:
			if i == len(segs)-1 {
				if curr.wildcardRoute == nil || d.allowOverwrite {
					curr.wildcardRoute = cr
				}
				return
			}
		}
	}
	if curr.route == nil || d.allowOverwrite {
		curr.route = cr
	}
}

// FormatKey builds a validated message/command key from a named dispatch route and key/value pairs.
func (d *Dispatcher[M]) FormatKey(name string, keyValues ...string) (string, error) {
	if len(keyValues)%2 != 0 {
		return "", fmt.Errorf("%w: FormatKey keyValues must have even length", ErrParamMissing)
	}
	params := make(map[string]string, len(keyValues)/2)
	for i := 0; i < len(keyValues); i += 2 {
		params[keyValues[i]] = keyValues[i+1]
	}

	d.mu.RLock()
	entry, ok := d.named[name]
	if !ok {
		d.mu.RUnlock()
		return "", fmt.Errorf("%w: %q", ErrRouteNotFound, name)
	}
	segs := entry.segments
	defaults := entry.defaults
	constraints := entry.constraints
	delim := d.primaryDelimiter()
	mode := d.keyMode
	d.mu.RUnlock()

	var b strings.Builder
	for i, seg := range segs {
		if i > 0 {
			b.WriteByte(delim)
		}
		switch seg.kind {
		case segStatic:
			b.WriteString(seg.literal)
		case segParam:
			val, has := params[seg.paramName]
			if !has && defaults != nil {
				val, has = defaults[seg.paramName]
			}
			if !has || val == "" {
				return "", fmt.Errorf("%w: param %q for dispatch route %q", ErrParamMissing, seg.paramName, name)
			}
			if containsInvalidDispatchSegmentByte(val, mode, false) {
				return "", fmt.Errorf("%w: param %q=%q contains delimiter or control byte", ErrParamType, seg.paramName, val)
			}
			if c, hasC := constraints[seg.paramName]; hasC && !c.matches(val) {
				return "", fmt.Errorf("%w: param %q=%q violates constraint %q", ErrParamType, seg.paramName, val, c.expr)
			}
			b.WriteString(val)
		case segWildcard:
			val, has := params[seg.paramName]
			if !has && defaults != nil {
				val, has = defaults[seg.paramName]
			}
			if val == "" {
				return "", fmt.Errorf("%w: wildcard param %q for dispatch route %q", ErrParamMissing, seg.paramName, name)
			}
			if containsInvalidDispatchSegmentByte(val, mode, true) {
				return "", fmt.Errorf("%w: wildcard param %q contains control or malformed delimiter byte", ErrParamType, seg.paramName)
			}
			b.WriteString(val)
		}
	}
	return b.String(), nil
}

// Match validates key and returns the matched DispatchRouteInfo and extracted Params without executing handlers.
func (d *Dispatcher[M]) Match(key string) (DispatchRouteInfo, Params, error) {
	normStatic, sameDelim, hasRepeatedDelim, err := validateIncomingDispatchKey(key, d.keyMode, d.maxKeyBytes, d.maxSegments)
	if err != nil {
		return DispatchRouteInfo{}, nil, err
	}
	comp := d.ensureCompiled()
	var stackBuf [8]paramKV
	kvs := stackBuf[:0]
	matched, matchedKVs := d.lookupCompiled(comp, key, normStatic, sameDelim, hasRepeatedDelim, kvs)
	if matched == nil {
		if hasRepeatedDelim {
			return DispatchRouteInfo{}, nil, fmt.Errorf("%w: empty token in key %q", ErrMalformedKey, key)
		}
		return DispatchRouteInfo{}, nil, fmt.Errorf("%w: %q", ErrUnknownRoute, key)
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
	return matched.info, out, nil
}

// MatchRouteOnly validates key and performs zero-map-allocation route selection.
func (d *Dispatcher[M]) MatchRouteOnly(key string) (DispatchRouteInfo, error) {
	normStatic, sameDelim, hasRepeatedDelim, err := validateIncomingDispatchKey(key, d.keyMode, d.maxKeyBytes, d.maxSegments)
	if err != nil {
		return DispatchRouteInfo{}, err
	}
	comp := d.ensureCompiled()
	var stackBuf [8]paramKV
	kvs := stackBuf[:0]
	matched, _ := d.lookupCompiled(comp, key, normStatic, sameDelim, hasRepeatedDelim, kvs)
	if matched == nil {
		if hasRepeatedDelim {
			return DispatchRouteInfo{}, fmt.Errorf("%w: empty token in key %q", ErrMalformedKey, key)
		}
		return DispatchRouteInfo{}, fmt.Errorf("%w: %q", ErrUnknownRoute, key)
	}
	return matched.info, nil
}

// Dispatch validates key, matches the highest-precedence route, attaches extracted parameters to ctx,
// and executes the matched handler synchronously in the caller's goroutine.
//
// Cooperative cancellation: if ctx is already canceled or expired before handler invocation,
// Dispatch returns ctx.Err() immediately without invoking route handlers.
func (d *Dispatcher[M]) Dispatch(ctx context.Context, key string, msg M) (retErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hasObs := d.observer != nil
	var start time.Time
	if hasObs {
		start = time.Now()
	}

	var (
		outcome   = DispatchOutcomeMatched
		matchedID string
		matchedNm string
		matchedPt string
	)

	defer func() {
		if d.recoverPanics || d.panicHandler != nil {
			if rec := recover(); rec != nil {
				outcome = DispatchOutcomePanicked
				if d.panicHandler != nil {
					retErr = d.panicHandler(ctx, key, rec)
				} else {
					retErr = fmt.Errorf("%w: %v", ErrDispatchPanicked, rec)
				}
			}
		}
		if hasObs {
			invokeDispatchObserverSafely(d.observer, DispatchEvent{
				RouteID:        matchedID,
				RouteName:      matchedNm,
				MatchedPattern: matchedPt,
				Duration:       time.Since(start),
				Outcome:        outcome,
				Err:            retErr,
			})
		}
	}()

	if err := ctx.Err(); err != nil {
		outcome = DispatchOutcomeCanceled
		return err
	}

	normStatic, sameDelim, hasRepeatedDelim, keyErr := validateIncomingDispatchKey(key, d.keyMode, d.maxKeyBytes, d.maxSegments)
	if keyErr != nil {
		outcome = DispatchOutcomeMalformed
		return keyErr
	}

	comp := d.ensureCompiled()
	var stackBuf [8]paramKV
	kvs := stackBuf[:0]
	matched, matchedKVs := d.lookupCompiled(comp, key, normStatic, sameDelim, hasRepeatedDelim, kvs)
	if matched == nil {
		if hasRepeatedDelim {
			outcome = DispatchOutcomeMalformed
			return fmt.Errorf("%w: empty token in key %q", ErrMalformedKey, key)
		}
		outcome = DispatchOutcomeUnknown
		if comp.unknown != nil {
			err := comp.unknown(ctx, msg)
			if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				outcome = DispatchOutcomeCanceled
			}
			return err
		}
		return fmt.Errorf("%w: %q", ErrUnknownRoute, key)
	}

	matchedID = matched.info.ID
	matchedNm = matched.info.Name
	matchedPt = matched.info.Pattern

	if len(matchedKVs) > 0 || len(matched.defaults) > 0 || d.recordRouteInfo {
		ctx = attachDispatchContext(ctx, matched, matchedKVs, d.recordRouteInfo)
	}

	err := matched.handler(ctx, msg)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			outcome = DispatchOutcomeCanceled
		} else {
			outcome = DispatchOutcomeError
		}
	}
	return err
}

// DecodeAndDispatch separates caller-owned framing/deserialization from route selection:
// decode extracts the route key and typed message M from raw frame/datagram input; any decode
// error is wrapped with ErrMalformedMessage and reported via Observer without invoking handlers.
func DecodeAndDispatch[Raw any, M any](
	ctx context.Context,
	d *Dispatcher[M],
	raw Raw,
	decode func(Raw) (key string, msg M, err error),
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		if d != nil && d.observer != nil {
			invokeDispatchObserverSafely(d.observer, DispatchEvent{
				Outcome: DispatchOutcomeCanceled,
				Err:     err,
			})
		}
		return err
	}
	if d == nil {
		return fmt.Errorf("%w: nil Dispatcher", ErrInvalidPattern)
	}
	if decode == nil {
		return fmt.Errorf("%w: nil decode function", ErrMalformedMessage)
	}
	var start time.Time
	if d.observer != nil {
		start = time.Now()
	}
	key, msg, err := decode(raw)
	if err != nil {
		wrapped := fmt.Errorf("%w: %w", ErrMalformedMessage, err)
		if d.observer != nil {
			invokeDispatchObserverSafely(d.observer, DispatchEvent{
				Duration: time.Since(start),
				Outcome:  DispatchOutcomeMalformed,
				Err:      wrapped,
			})
		}
		return wrapped
	}
	return d.Dispatch(ctx, key, msg)
}

func invokeDispatchObserverSafely(obs func(DispatchEvent), ev DispatchEvent) {
	defer func() {
		_ = recover()
	}()
	obs(ev)
}

type dispatchLookupWrapper struct {
	*dispatchContext
}

func (w dispatchLookupWrapper) Value(key any) any {
	if self := w.dispatchContext.lookupSelf(key); self != nil {
		return self
	}
	return w.dispatchContext.Value(key)
}

func attachDispatchContext[M any](
	ctx context.Context,
	matched *compiledDispatchRoute[M],
	kvs []paramKV,
	recordInfo bool,
) context.Context {
	dc := &dispatchContext{
		Context:  ctx,
		defaults: matched.defaults,
	}
	if recordInfo {
		dc.info = &matched.info
	}
	if len(kvs) <= len(dc.inline) {
		dc.inlineN = copy(dc.inline[:], kvs)
	} else {
		dc.inlineN = copy(dc.inline[:], kvs[:len(dc.inline)])
		dc.overflow = append([]paramKV(nil), kvs[len(dc.inline):]...)
	}
	return dispatchLookupWrapper{dispatchContext: dc}
}

func (d *Dispatcher[M]) lookupCompiled(
	comp *dispatchCompiled[M],
	rawKey string,
	normStatic string,
	sameDelim bool,
	hasRepeatedDelim bool,
	kvs []paramKV,
) (*compiledDispatchRoute[M], []paramKV) {
	// 1. O(1) static map lookup when key uses primary delimiter (or normalized copy when mixed without repeated delimiters).
	if !hasRepeatedDelim {
		lookupKey := rawKey
		if !sameDelim {
			lookupKey = normStatic
		}
		if cr, ok := comp.static[lookupKey]; ok {
			return cr, kvs
		}
	}
	// 2. Segment radix tree walk with precedence: literal > constrained param > unconstrained param > catch-all.
	return d.walkDispatchRadix(comp.root, rawKey, 0, kvs)
}

func (d *Dispatcher[M]) isDelimiter(b byte) bool {
	if d.keyMode == KeyModeCommand {
		return b == ' ' || b == '/'
	}
	return b == '.' || b == '/'
}

func (d *Dispatcher[M]) walkDispatchRadix(
	node *dispatchRadixNode[M],
	key string,
	pos int,
	kvs []paramKV,
) (*compiledDispatchRoute[M], []paramKV) {
	if pos >= len(key) {
		if node.route != nil {
			return node.route, kvs
		}
		return nil, kvs
	}

	segStart := pos
	segEnd := segStart
	for segEnd < len(key) && !d.isDelimiter(key[segEnd]) {
		segEnd++
	}
	segVal := key[segStart:segEnd]
	if segVal == "" {
		// Repeated delimiters before reaching a terminal wildcard never match empty segments.
		return nil, kvs
	}
	nextPos := segEnd
	if nextPos < len(key) {
		nextPos++
	}

	// Precedence 1: Exact literal segment.
	if node.staticChildren != nil {
		if child, ok := node.staticChildren[segVal]; ok {
			if cr, outKVs := d.walkDispatchRadix(child, key, nextPos, kvs); cr != nil {
				return cr, outKVs
			}
		}
	}

	// Precedence 2: Constrained parameter with backtracking.
	baseLen := len(kvs)
	for _, edge := range node.constrainedParams {
		if edge.constraint.matches(segVal) {
			trial := append(kvs[:baseLen], paramKV{key: edge.paramName, val: segVal})
			if cr, outKVs := d.walkDispatchRadix(edge.next, key, nextPos, trial); cr != nil {
				return cr, outKVs
			}
		}
	}

	// Precedence 3: Unconstrained parameter with backtracking.
	for _, edge := range node.unconstrainedParams {
		trial := append(kvs[:baseLen], paramKV{key: edge.paramName, val: segVal})
		if cr, outKVs := d.walkDispatchRadix(edge.next, key, nextPos, trial); cr != nil {
			return cr, outKVs
		}
	}

	// Precedence 4: Terminal catch-all (*rest or {rest...}) captures non-empty remainder.
	if node.wildcardRoute != nil {
		remainder := key[segStart:]
		if remainder != "" {
			trial := kvs[:baseLen]
			if node.wildcardRoute.wildcardParam != "" {
				trial = append(trial, paramKV{key: node.wildcardRoute.wildcardParam, val: remainder})
			}
			return node.wildcardRoute, trial
		}
	}

	return nil, kvs[:baseLen]
}

// validateIncomingDispatchKey validates key length, control bytes, empty/leading/trailing delimiters,
// and segment count in a single linear scan. When all delimiters already match the mode's primary
// delimiter, sameDelim=true and zero heap allocations occur!
func validateIncomingDispatchKey(key string, mode KeyMode, maxBytes, maxSegments int) (normStatic string, sameDelim bool, hasRepeatedDelim bool, err error) {
	if key == "" {
		return "", false, false, fmt.Errorf("%w: empty key", ErrMalformedKey)
	}
	if maxBytes > 0 && len(key) > maxBytes {
		return "", false, false, fmt.Errorf("%w: key exceeds MaxKeyBytes (%d)", ErrMalformedKey, maxBytes)
	}

	primary := byte('.')
	if mode == KeyModeCommand {
		primary = ' '
	}
	isDelim := func(b byte) bool {
		if mode == KeyModeCommand {
			return b == ' ' || b == '/'
		}
		return b == '.' || b == '/'
	}

	if isDelim(key[0]) || isDelim(key[len(key)-1]) {
		return "", false, false, fmt.Errorf("%w: leading or trailing delimiter in key %q", ErrMalformedKey, key)
	}

	sameDelim = true
	segments := 1
	prevDelim := false
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c == 0 || c == 0x7F || c < 0x20 {
			return "", false, false, fmt.Errorf("%w: control character in key", ErrMalformedKey)
		}
		if mode == KeyModeHierarchical && c == ' ' {
			return "", false, false, fmt.Errorf("%w: unexpected whitespace in hierarchical key", ErrMalformedKey)
		}
		if isDelim(c) {
			if prevDelim && mode == KeyModeHierarchical {
				return "", false, true, fmt.Errorf("%w: empty segment in key %q", ErrMalformedKey, key)
			}
			if prevDelim && mode == KeyModeCommand {
				// Consecutive delimiters are only valid inside a terminal command payload if matched by a wildcard.
				sameDelim = false
				hasRepeatedDelim = true
				continue
			}
			if c != primary {
				sameDelim = false
			}
			segments++
			prevDelim = true
			continue
		}
		prevDelim = false
	}

	if mode == KeyModeHierarchical && maxSegments > 0 && segments > maxSegments {
		return "", false, hasRepeatedDelim, fmt.Errorf("%w: key exceeds MaxSegments (%d)", ErrMalformedKey, maxSegments)
	}
	if mode == KeyModeCommand && maxSegments > 0 && segments > maxSegments*4 {
		return "", false, hasRepeatedDelim, fmt.Errorf("%w: command key exceeds token limit", ErrMalformedKey)
	}

	if !sameDelim && !hasRepeatedDelim {
		var b strings.Builder
		b.Grow(len(key))
		for i := 0; i < len(key); i++ {
			c := key[i]
			if isDelim(c) {
				b.WriteByte(primary)
			} else {
				b.WriteByte(c)
			}
		}
		return b.String(), false, false, nil
	}

	return key, true, hasRepeatedDelim, nil
}

func containsInvalidDispatchSegmentByte(val string, mode KeyMode, isWildcard bool) bool {
	for i := 0; i < len(val); i++ {
		c := val[i]
		if c < 0x20 || c == 0x7F {
			return true
		}
		if !isWildcard {
			if mode == KeyModeCommand && (c == ' ' || c == '/') {
				return true
			}
			if mode == KeyModeHierarchical && (c == '.' || c == '/' || c == ' ') {
				return true
			}
		} else if mode == KeyModeHierarchical && c == ' ' {
			return true
		}
	}
	if isWildcard && mode == KeyModeHierarchical {
		if strings.HasPrefix(val, ".") || strings.HasSuffix(val, ".") || strings.Contains(val, "..") ||
			strings.HasPrefix(val, "/") || strings.HasSuffix(val, "/") || strings.Contains(val, "//") {
			return true
		}
	}
	return false
}

func trimLeadingDispatchDelimiter(s string, mode KeyMode) string {
	for len(s) > 0 {
		if mode == KeyModeCommand && (s[0] == ' ' || s[0] == '/') {
			s = s[1:]
			continue
		}
		if mode == KeyModeHierarchical && (s[0] == '.' || s[0] == '/') {
			s = s[1:]
			continue
		}
		break
	}
	return s
}

func validateDispatchGroupPrefix(prefix string, mode KeyMode, maxBytes, maxSegments, maxCaptures int) (string, error) {
	p := strings.TrimSpace(prefix)
	if p == "" {
		return "", nil
	}
	p = trimLeadingDispatchDelimiter(p, mode)
	for len(p) > 0 {
		last := p[len(p)-1]
		if (mode == KeyModeCommand && (last == ' ' || last == '/')) ||
			(mode == KeyModeHierarchical && (last == '.' || last == '/')) {
			p = p[:len(p)-1]
			continue
		}
		break
	}
	if p == "" {
		return "", nil
	}
	norm, segs, _, _, err := parseDispatchPattern(p, mode, maxBytes, maxSegments, maxCaptures)
	if err != nil {
		return "", err
	}
	for _, s := range segs {
		if s.kind == segWildcard {
			return "", fmt.Errorf("%w: group prefix %q cannot contain a terminal catch-all", ErrInvalidPattern, prefix)
		}
	}
	return norm, nil
}

func parseDispatchPattern(
	rawPattern string,
	mode KeyMode,
	maxBytes int,
	maxSegments int,
	maxCaptures int,
) (normPattern string, segs []parsedSegment, inline map[string]string, seen map[string]struct{}, err error) {
	p := strings.TrimSpace(rawPattern)
	if p == "" {
		return "", nil, nil, nil, fmt.Errorf("%w: empty dispatch pattern", ErrInvalidPattern)
	}
	if maxBytes > 0 && len(p) > maxBytes {
		return "", nil, nil, nil, fmt.Errorf("%w: pattern exceeds MaxPatternBytes (%d)", ErrInvalidPattern, maxBytes)
	}

	isDelim := func(b byte) bool {
		if mode == KeyModeCommand {
			return b == ' ' || b == '/'
		}
		return b == '.' || b == '/'
	}
	primary := byte('.')
	if mode == KeyModeCommand {
		primary = ' '
	}

	if isDelim(p[0]) || isDelim(p[len(p)-1]) {
		return "", nil, nil, nil, fmt.Errorf("%w: leading or trailing delimiter in dispatch pattern %q", ErrInvalidPattern, rawPattern)
	}

	var parts []string
	segStart := 0
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c < 0x20 || c == 0x7F {
			return "", nil, nil, nil, fmt.Errorf("%w: control character in dispatch pattern %q", ErrInvalidPattern, rawPattern)
		}
		if mode == KeyModeHierarchical && c == ' ' {
			return "", nil, nil, nil, fmt.Errorf("%w: whitespace in hierarchical dispatch pattern %q", ErrInvalidPattern, rawPattern)
		}
		if isDelim(c) {
			if i == segStart {
				return "", nil, nil, nil, fmt.Errorf("%w: empty segment in dispatch pattern %q", ErrInvalidPattern, rawPattern)
			}
			parts = append(parts, p[segStart:i])
			segStart = i + 1
		}
	}
	parts = append(parts, p[segStart:])

	if maxSegments > 0 && len(parts) > maxSegments {
		return "", nil, nil, nil, fmt.Errorf("%w: dispatch pattern %q exceeds MaxSegments (%d)", ErrInvalidPattern, rawPattern, maxSegments)
	}

	seen = make(map[string]struct{})
	segs = make([]parsedSegment, 0, len(parts))
	var normBuilder strings.Builder

	for i, part := range parts {
		if i > 0 {
			normBuilder.WriteByte(primary)
		}
		if part == "" {
			return "", nil, nil, nil, fmt.Errorf("%w: empty segment in dispatch pattern %q", ErrInvalidPattern, rawPattern)
		}

		// Colon param ":id"
		if strings.HasPrefix(part, ":") {
			name := part[1:]
			if !isValidParamIdentifier(name) {
				return "", nil, nil, nil, fmt.Errorf("%w: invalid parameter %q in %q", ErrInvalidPattern, part, rawPattern)
			}
			if _, dup := seen[name]; dup {
				return "", nil, nil, nil, fmt.Errorf("%w: duplicate parameter %q in %q", ErrInvalidPattern, name, rawPattern)
			}
			seen[name] = struct{}{}
			if maxCaptures > 0 && len(seen) > maxCaptures {
				return "", nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxCaptures (%d)", ErrInvalidPattern, rawPattern, maxCaptures)
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: name})
			normBuilder.WriteByte(':')
			normBuilder.WriteString(name)
			continue
		}

		// Star catch-all "*" or "*rest"
		if strings.HasPrefix(part, "*") {
			if i != len(parts)-1 {
				return "", nil, nil, nil, fmt.Errorf("%w: catch-all %q must be final segment in %q", ErrInvalidPattern, part, rawPattern)
			}
			name := part[1:]
			if name == "" {
				name = "wildcard"
			} else if !isValidParamIdentifier(name) {
				return "", nil, nil, nil, fmt.Errorf("%w: invalid catch-all %q in %q", ErrInvalidPattern, part, rawPattern)
			}
			if _, dup := seen[name]; dup {
				return "", nil, nil, nil, fmt.Errorf("%w: duplicate parameter %q in %q", ErrInvalidPattern, name, rawPattern)
			}
			seen[name] = struct{}{}
			if maxCaptures > 0 && len(seen) > maxCaptures {
				return "", nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxCaptures (%d)", ErrInvalidPattern, rawPattern, maxCaptures)
			}
			segs = append(segs, parsedSegment{kind: segWildcard, paramName: name})
			normBuilder.WriteByte('*')
			normBuilder.WriteString(name)
			continue
		}

		// Brace param "{id}", "{id:[0-9]+}", or "{rest...}"
		if strings.ContainsAny(part, "{}") {
			if !strings.HasPrefix(part, "{") || !strings.HasSuffix(part, "}") || len(part) < 3 {
				return "", nil, nil, nil, fmt.Errorf("%w: unbalanced brace segment %q in %q", ErrInvalidPattern, part, rawPattern)
			}
			inner := part[1 : len(part)-1]
			if strings.HasSuffix(inner, "...") {
				if i != len(parts)-1 {
					return "", nil, nil, nil, fmt.Errorf("%w: catch-all %q must be final segment in %q", ErrInvalidPattern, part, rawPattern)
				}
				name := strings.TrimSuffix(inner, "...")
				if name == "" {
					name = "wildcard"
				} else if !isValidParamIdentifier(name) {
					return "", nil, nil, nil, fmt.Errorf("%w: invalid catch-all %q in %q", ErrInvalidPattern, part, rawPattern)
				}
				if _, dup := seen[name]; dup {
					return "", nil, nil, nil, fmt.Errorf("%w: duplicate parameter %q in %q", ErrInvalidPattern, name, rawPattern)
				}
				seen[name] = struct{}{}
				if maxCaptures > 0 && len(seen) > maxCaptures {
					return "", nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxCaptures (%d)", ErrInvalidPattern, rawPattern, maxCaptures)
				}
				segs = append(segs, parsedSegment{kind: segWildcard, paramName: name})
				normBuilder.WriteByte('*')
				normBuilder.WriteString(name)
				continue
			}

			paramName := inner
			regexExpr := ""
			if colonIdx := strings.IndexByte(inner, ':'); colonIdx >= 0 {
				paramName = inner[:colonIdx]
				regexExpr = inner[colonIdx+1:]
				if strings.TrimSpace(regexExpr) == "" {
					return "", nil, nil, nil, fmt.Errorf("%w: empty inline regex in %q", ErrInvalidPattern, part)
				}
			}
			if !isValidParamIdentifier(paramName) {
				return "", nil, nil, nil, fmt.Errorf("%w: invalid parameter %q in %q", ErrInvalidPattern, part, rawPattern)
			}
			if _, dup := seen[paramName]; dup {
				return "", nil, nil, nil, fmt.Errorf("%w: duplicate parameter %q in %q", ErrInvalidPattern, paramName, rawPattern)
			}
			seen[paramName] = struct{}{}
			if maxCaptures > 0 && len(seen) > maxCaptures {
				return "", nil, nil, nil, fmt.Errorf("%w: pattern %q exceeds MaxCaptures (%d)", ErrInvalidPattern, rawPattern, maxCaptures)
			}
			if regexExpr != "" {
				if inline == nil {
					inline = make(map[string]string)
				}
				inline[paramName] = regexExpr
			}
			segs = append(segs, parsedSegment{kind: segParam, paramName: paramName, inlineExpr: regexExpr})
			normBuilder.WriteByte(':')
			normBuilder.WriteString(paramName)
			continue
		}

		if strings.ContainsRune(part, '*') {
			return "", nil, nil, nil, fmt.Errorf("%w: partial wildcard segment %q is unsupported in %q", ErrInvalidPattern, part, rawPattern)
		}
		segs = append(segs, parsedSegment{kind: segStatic, literal: part})
		normBuilder.WriteString(part)
	}

	return normBuilder.String(), segs, inline, seen, nil
}

// SortedRouteIDs returns sorted route IDs for deterministic reporting in tests and diagnostics.
func SortedRouteIDs(routes []DispatchRouteInfo) []string {
	out := make([]string, len(routes))
	for i, r := range routes {
		out[i] = r.ID
	}
	sort.Strings(out)
	return out
}
